// This file is compiled into the standalone module using the scalar Go subset.
// The compiler replaces the memory primitives with Wasm instructions.
package runtime

func addCounter(addr, n uint32) {
	store64(addr, load64(addr)+uint64(n))
}

func initHeap(staticEnd uint32) {
	initHeapLayout(staticEnd, staticEnd, heapStack)
}

func initHeapLayout(staticEnd, globalsEnd, stackSize uint32) {
	if globalsEnd < heapStatic || globalsEnd > staticEnd || stackSize > heapMax || staticEnd > heapMax-stackSize || staticEnd&7 != 0 {
		trap()
	}
	base := staticEnd + stackSize
	if !heapEnsure(base) {
		trap()
	}
	store(heapShadow, staticEnd)
	store(heapBase, base)
	store(heapEnd, base)
	store(heapBudget, heapPage)
	store(heapGCPercent, 100)
	store(profileRate, 512<<10)
	store(heapLimit, 0xffffffff)
	store(heapLimit+4, 0x7fffffff)
	store(shadowLimit, stackSize)
	store(shadowCapacity, stackSize)
	store(staticRoots, globalsEnd)
	store(weakHead, 3) // weak pointers + bubbles; record addresses are aligned
}

func heapEnsure(end uint32) bool {
	if end > heapMax {
		return false
	}
	need := (end + heapPage - 1) / heapPage
	have := pages()
	if need <= have {
		return true
	}
	// Growing memory invalidates the embedder's views. On large heaps
	// amortize small bumps over 1/8 of the current memory (up to 8 MiB).
	// Retry exactly when the module or embedder has a tighter limit.
	step := have >> 3
	if step > 128 {
		step = 128
	}
	if have >= 256 && need-have < step && have <= heapMax/heapPage-step && grow(step) >= 0 {
		return true
	}
	return grow(need-have) >= 0
}

// Each block has an aligned byte size (including this header) plus three flag
// bits at offset 0. Offset 4 is a link in the free list or the mark worklist.
// A scratch index above heapEnd reserves one word per physical block. The
// collector can always build its index, even when memory.grow has failed.
func alloc(n uint32) uint32 {
	// Small allocations can take an exact match or split a single free
	// span in place. Both paths preserve class ordering. On a miss, use
	// the bump cursor only when no free block can satisfy the request.
	if n <= 4096 && load(profileBase) == 0 {
		size := (n + heapHeader + 7) &^ 7
		if size < heapMinBlock {
			size = heapMinBlock
		}
		budget := load(heapBudget)
		if budget < size {
			return allocSlow(n)
		}
		end := load(heapEnd)
		count := load(heapCount) + 1
		block := end
		if size <= load(heapFreeLimit) {
			block = load(heapFree)
			if block == 0 {
				return allocSlow(n)
			}
			span := load(block)
			if span == size {
				next := load(block + 4)
				if next == 0 {
					next = load(block + 8)
				} else {
					store(next+8, load(block+8))
				}
				store(heapFree, next)
			} else if span >= size+heapMinBlock && load(block+4) == 0 && end+4*count <= pages()*heapPage {
				rest := block + size
				store64(rest, uint64(span-size))
				store(rest+8, load(block+8))
				store(rest+12, span-size)
				store(heapFree, rest)
				store(heapCount, count)
			} else {
				return allocSlow(n)
			}
		} else {
			if end+size+4*count > pages()*heapPage {
				return allocSlow(n)
			}
			store(heapEnd, end+size)
			store(heapCount, count)
		}
		store(heapBudget, budget-size)
		store(heapAllocated, load(heapAllocated)+size)
		store64(heapTotal, load64(heapTotal)+uint64(size))
		store64(heapMallocs, load64(heapMallocs)+1)
		store(block, size|heapUsed)
		store64(block+8, 0)
		if size >= 24 {
			store64(block+16, 0)
			if size >= 32 {
				store64(block+24, 0)
				if size > 32 {
					zero(block+32, size-32)
				}
			}
		}
		return block + heapHeader
	}
	return allocSlow(n)
}

func allocSlow(n uint32) uint32 {
	extra := profileFooter()
	if n > heapMax-heapHeader-7-extra {
		trap()
	}
	size := (n + heapHeader + extra + 7) &^ 7
	if size < heapMinBlock {
		size = heapMinBlock
	}
	collected := false
	if load(heapBudget) == 0 {
		collect()
		collected = true
	}
	for {
		block := heapReserve(size)
		if block != 0 {
			span := load(block)
			budget := load(heapBudget)
			if span >= budget {
				store(heapBudget, 0)
			} else {
				store(heapBudget, budget-span)
			}
			store(heapAllocated, load(heapAllocated)+span)
			addCounter(heapTotal, span)
			addCounter(heapMallocs, 1)
			store(block, span|heapUsed)
			// Small fixed spans can skip the bulk memory.fill call.
			if span <= 24 {
				store(block+8, 0)
				store(block+12, 0)
				if span == 24 {
					store(block+16, 0)
					store(block+20, 0)
				}
			} else {
				zero(block+heapHeader, span-heapHeader)
			}
			if extra != 0 {
				sampleAlloc(block+span-4, n)
			}
			return block + heapHeader
		}
		if collected {
			trap()
		}
		collect()
		collected = true
	}
}

// Scalar backing arrays are never a source of Go pointers. Their
// contents (for example Unicode ranges) can look like interior addresses.
func allocRaw(n uint32) uint32 {
	p := alloc(n)
	store(p-heapHeader, load(p-heapHeader)|heapNoScan)
	return p
}

// Keep one chain per small size and group larger spans by their leading
// bits. A request can skip entire chains of smaller holes. Only the first
// block in a chain has a link to the next class, in its unused payload.
const largeSpan = 256

func sameClass(a, b uint32) bool {
	if a == b {
		return true
	}
	if a < largeSpan || b < largeSpan {
		return false
	}
	// Eight classes per doubling, starting with [256, 288).
	return (a^b)>>(28-leadingZeros(a)) == 0
}

// The fourth word fits in the payload of any free block, including
// heapMinBlock. Bound the largest available span from this block to
// the tail of its class. Removing or shrinking a block can only lower
// the bound. A new head must account for the whole existing chain.
func insertFree(block, size uint32) {
	store(block, size)
	link := uint32(heapFree)
	for load(link) != 0 {
		first := load(link)
		n := load(first)
		if sameClass(n, size) {
			store(block+4, first)
			bound := load(first + 12)
			if size > bound {
				bound = size
			}
			store(block+12, bound)
			store(block+8, load(first+8))
			store(link, block)
			return
		}
		if n > size {
			break
		}
		link = first + 8
	}
	store(block+4, 0)
	store(block+8, load(link))
	store(block+12, size)
	store(link, block)
}

func takeFree(size uint32, split bool) uint32 {
	class := uint32(heapFree)
	for load(class) != 0 {
		first := load(class)
		if load(first+12) < size {
			class = first + 8
			continue
		}
		link := class
		for load(link) != 0 {
			block := load(link)
			span := load(block)
			if span >= size {
				// Relink a remainder in place only if its class is unchanged.
				if split && sameClass(span, span-size) {
					rest := block + size
					store(rest, span-size)
					store(rest+4, load(block+4))
					store(rest+12, load(block+12))
					if link == class {
						store(rest+8, load(block+8))
					}
					store(link, rest)
					store(block, size)
					store(heapCount, load(heapCount)+1)
					return block
				}
				next := load(block + 4)
				if link == class {
					if next != 0 {
						store(next+8, load(first+8))
					} else {
						next = load(first + 8)
					}
				}
				store(link, next)
				if span-size >= heapMinBlock && split {
					store(block, size)
					insertFree(block+size, span-size)
					store(heapCount, load(heapCount)+1)
				}
				return block
			}
			link = block + 4
		}
		// Tighten a stale upper bound after an unsuccessful search.
		store(first+12, size-1)
		class = first + 8
	}
	// Splitting and removing cannot grow any hole between sweeps.
	store(heapFreeLimit, size-1)
	return 0
}

// If a split would exhaust the scratch index, consume the full
// free block. A failed bump allocation leaves all metadata untouched.
func heapReserve(size uint32) uint32 {
	end := load(heapEnd)
	count := load(heapCount)
	indexBytes := (count + 1) * 4
	if size <= load(heapFreeLimit) {
		// Grow the scratch index before splitting a span. Only consume
		// the whole span if memory really is at its limit.
		split := end+indexBytes <= pages()*heapPage || heapEnsure(end+indexBytes)
		// A lone span in the smallest class can shrink without
		// disturbing any other chain, even across class boundaries.
		first := load(heapFree)
		if split && first != 0 && load(first+4) == 0 && load(first) >= size+heapMinBlock {
			rest := first + size
			store(rest, load(first)-size)
			store(rest+4, 0)
			store(rest+8, load(first+8))
			store(rest+12, load(rest))
			store(heapFree, rest)
			store(first, size)
			store(heapCount, count+1)
			return first
		}
		if block := takeFree(size, split); block != 0 {
			return block
		}
	}
	if !heapEnsure(end + size + indexBytes) {
		// A tight module limit overrides the locality preference from
		// sweep. Re-enable ordinary reuse for subsequent allocations.
		if size > load(heapFreeLimit) && load(heapFree) != 0 {
			store(heapFreeLimit, heapMax)
			return takeFree(size, end+indexBytes <= pages()*heapPage)
		}
		return 0
	}
	store(heapCount, count+1)
	store(heapEnd, end+size)
	store(end, size)
	return end
}

// Reuse the scratch area for a denser lookup table while marking heaps
// of many small objects. Each entry points to the block containing the
// start of a 256-byte interval, matching the sweep bitmap granularity.
// This leaves space for both indexes at up to 128 bytes per block on
// average. Each lookup walks at most 16 blocks. The first low bit tags
// the format without changing the aligned address.
const ownerSpan = 256

func heapOwner(index, ptr uint32) uint32 {
	if load(index)&1 != 0 {
		slot := (ptr - load(heapBase)) / ownerSpan
		p := load(index+slot*4) &^ 1
		for {
			next := p + (load(p) &^ 7)
			if next > ptr {
				return p
			}
			p = next
		}
	}
	// Sparse heaps retain the per-block index for binary search.
	lo := uint32(0)
	hi := load(heapCount)
	for lo < hi {
		mid := (lo + hi) >> 1
		if load(index+mid*4) <= ptr {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return load(index + (lo-1)*4)
}

// Conservative, non-moving mark. All pointer slots are 4-byte aligned,
// although the addresses they contain can point at individual bytes.
func heapScan(begin, end, pending, marks uint32) uint32 {
	base := load(heapBase)
	top := load(heapEnd)
	for p := begin; p < end; p += 4 {
		ptr := load(p)
		// A self-reference cannot make a block reachable. In particular,
		// makeSlice's header points into its own storage, which otherwise
		// permanently pins an unreachable finalizer on SliceData/StringData.
		markJS(ptr)
		if ptr >= base+heapHeader && ptr < top && (ptr < begin || ptr >= end) {
			block := heapOwner(top, ptr)
			header := load(block)
			if ptr >= block+heapHeader && header&(heapUsed|heapMarked) == heapUsed {
				store(block, header|heapMarked)
				if marks != 0 {
					off := block - base
					at := marks + (off/256)*4
					store(at, load(at)|(0x80000000>>((off/8)&31)))
				}
				if header&heapNoScan != 0 {
					continue
				}
				store(block+4, pending)
				pending = block
			}
		}
	}
	return pending
}

func collect() {
	traceGC(0)
	base := load(heapBase)
	top := load(heapEnd)
	roots := load(heapShadow)
	if roots < heapStatic || roots > base {
		trap()
	}
	// The collector owns the unused tail while the mutator is stopped.
	// Use committed slack for the dense owner index and mark bitmap, never
	// grow memory for them. The per-block index always fits on a tight heap.
	count := load(heapCount)
	limit := pages() * heapPage
	dense := count >= 256 && (top-base+ownerSpan-1)/ownerSpan <= (limit-top)/4
	var marks uint32
	if dense {
		index, boundary := top, base
		for p := base; p < top; {
			next := p + (load(p) &^ 7)
			for boundary < next {
				store(index, p)
				index += 4
				boundary += ownerSpan
			}
			p = next
		}
		store(top, base|1)
		// On a heap of small objects with low survival, the remaining
		// scratch reservation can hold one live bit per aligned address.
		// Sweep just the marked headers. Profiling needs each dead footer,
		// and finalizers can mark additional objects after the main trace.
		words := (top - base + 255) / 256
		if index+4*words <= limit && load(heapLive) < count/4 && load(profileBase) == 0 && load(finalizerHead) == 0 {
			marks = index
			zero(marks, 4*words)
		}
	} else {
		heapIndexBlocks(base, top)
	}
	// The immutable zero/literal pool between globals and frames
	// cannot point at heap storage. Incidental words in long literals
	// can otherwise retain entire backing arrays.
	clearJS()
	pending := heapScan(heapStatic, load(staticRoots), 0, marks)
	pending = heapScan(base-load(shadowCapacity), roots, pending, marks)
	// Keep cleanup closures and arguments strong, even if they retain
	// their subject. The subject itself is stored complemented.
	pending = heapScan(cleanupHead, cleanupHead+4, pending, marks)
	for pending != 0 {
		block := pending
		pending = heapScan(block+heapHeader, block+(load(block)&^7), load(block+4), marks)
	}
	heapWeak(top)
	if load(finalizerHead) != 0 {
		heapFinalizers(top)
	}
	// Include references held by resurrectable objects.
	sweepJS()
	// Run after finalizer marking. Cleanups never resurrect the subject,
	// so all registrations on unreachable cycles are eligible together.
	for f := load(cleanupHead); f != 0; f = load(f) {
		if weak := load(f + 4); weak != 0 && load(heapOwner(top, ^weak))&heapMarked == 0 {
			store(f+4, 0)
		}
	}
	heapSweep(base, top, marks)
	traceGC(1)
}

// Actual weak values mark their identity record during the ordinary root
// traversal. The registry links themselves are complemented, so an unused
// record can be removed even while its subject remains live. Clear subjects
// before finalizer marking: a queued or resurrectable object must not make an
// existing weak reference strong again.
func heapWeak(top uint32) {
	base := load(heapBase)
	var previous uint32
	for record := load(weakHead) &^ 7; record != 0; {
		next := ^load(record)
		keep := load(heapOwner(top, record))&heapMarked != 0
		if encoded := load(record + 4); keep && encoded != 0 {
			ptr := ^encoded
			if ptr >= base && ptr < top {
				block := heapOwner(top, ptr)
				header := load(block)
				if ptr < block+heapHeader || header&(heapUsed|heapMarked) != heapUsed|heapMarked {
					store(record+4, 0)
					keep = false
				}
			}
		}
		if keep {
			previous = record
		} else {
			if previous == 0 {
				store(weakHead, next|load(weakHead)&7)
			} else {
				store(previous, ^next)
			}
			store(record, ^uint32(0))
		}
		record = next
	}
}

func heapIndexBlocks(base, top uint32) {
	index := top
	for p := base; p < top; p += load(p) &^ 7 {
		store(index, p)
		index += 4
	}
}

// Walk the headers once in address order. Each live block closes the
// preceding free run, if any. Link the coalesced holes backwards so the
// size classes still return low addresses first. A zero marks address selects the full walk.
func heapSweep(base, top, marks uint32) {
	end := base
	freed := load(heapFreed)
	var head, live, holes, bytes, largest uint32
	profile := load(profileBase)
	var bits, group uint32
	cursor := marks
	for block := base; block < top; {
		if marks != 0 {
			for bits == 0 && group < top-base {
				bits = load(cursor)
				cursor += 4
				group += 256
			}
			if bits == 0 {
				break
			}
			shift := leadingZeros(bits)
			block = base + (group - 256) + shift*8
			bits &^= 0x80000000 >> shift
		}
		header := load(block)
		size := header &^ 7
		if header&heapMarked != 0 {
			if block != end {
				span := block - end
				if span > largest {
					largest = span
				}
				store(end, span)
				store(end+4, head)
				head = end
				holes++
			}
			store(block, header&^heapMarked)
			live++
			bytes += size
			end = block + size
		} else if header&heapUsed != 0 {
			if profile != 0 {
				sampleFree(block + size - 4)
			}
			freed++
		}
		block += size
	}
	if marks != 0 {
		// At most heapMax/heapMinBlock objects can die in one pass.
		// The low word difference therefore also handles counter wrap.
		freed = load(heapMallocs) - live
	}
	store(heapEnd, end)
	store(heapFree, 0)
	for head != 0 {
		next := load(head + 4)
		insertFree(head, load(head))
		head = next
	}
	priorCount := load(heapCount)
	store(heapCount, live+holes)
	store(heapCycles, load(heapCycles)+1)
	store(heapLive, live)
	if freed < load(heapFreed) {
		store(heapFreedHigh, load(heapFreedHigh)+1)
	}
	store(heapFreed, freed)
	store(heapAllocated, bytes)
	store(heapLastGC, load(wallClock))
	store(heapLastGC+4, load(wallClock+4))
	// Leave at least a page between scans to bound collector overhead.
	// Negative GOGC disables growth-based collection, not the soft limit.
	budget := uint32(heapMax)
	if percent := int32(load(heapGCPercent)); percent >= 0 {
		// Many small, long-lived objects take more time to trace per
		// byte than a few buffers. Amortize that cost by allowing up
		// to one small size class range per live object, capped at
		// four MiB. This scales with the live set, not the total
		// number allocated since the last collection. Small heaps
		// still start at one page. Apply GOGC and the limit below.
		allowance := uint32(64 * heapPage)
		if live < allowance/largeSpan {
			allowance = live * largeSpan
		}
		if bytes > allowance {
			allowance = bytes
			// On large heaps the cost of scanning the object graph grows
			// independently of its payload bytes. Reserve a bounded amount
			// of allocation work per live object before the next full pass.
			if live > 64*heapPage/largeSpan {
				objectCost := uint64(live) * 64
				if objectCost > heapMax/4 {
					objectCost = heapMax / 4
				}
				allowance += uint32(objectCost)
			}
		}
		// Bound pause length when a few large buffers dominate the live
		// bytes but the program creates many small transient objects.
		// Permit up to 48 minimum-size blocks per survivor, with a
		// 12 MiB floor to amortize scanning fixed roots.
		const perObject = 48 * heapMinBlock
		const minimum = 12 << 20
		if allowance > minimum && live < allowance/perObject && priorCount > 16*live {
			allowance = live * perObject
			if allowance < minimum {
				allowance = minimum
			}
		}
		// Amortize tracing large survivor sets during sustained churn.
		// Apply the user's GC percentage and memory limit below.
		if live > 8192 && priorCount > 8*live && bytes > 8<<20 && allowance < 48<<20 {
			allowance = 48 << 20
		}
		growth := uint64(allowance) * uint64(percent) / 100
		if growth < heapMax {
			budget = uint32(growth)
		}
	}
	if load(heapLimit+4) == 0 {
		limit := load(heapLimit)
		used := load(heapBase) + bytes
		if limit <= used {
			budget = 0
		} else if budget > limit-used {
			budget = limit - used
		}
	}
	if budget < heapPage {
		budget = heapPage
	}
	store(heapBudget, budget)
	// When one allocation cycle has room to grow contiguously, avoid
	// chasing many scattered small spans. Keep the free chains intact for
	// a failed memory.grow, and never defer more than a cycle of reuse.
	// Respect explicit limits and keep at least half of the address space
	// available before preferring locality.
	const fragmented = 1 << 16
	if holes >= fragmented && end-base-bytes <= budget && end <= heapMax/2 && budget <= heapMax-end && load(heapLimit+4) != 0 {
		largest = 0
	}
	store(heapFreeLimit, largest)
}

// Scan every weak subject's outgoing references before choosing any
// finalizers, so A -> B finalizes A first and cycles remain conservative.
// A queued subject stays alive even if another GC precedes dispatch.
func heapFinalizers(top uint32) {
	meta := load(finalizerHead)
	table, count := load(meta), load(meta+valueLenOffset)
	pending := heapScan(finalizerHead, finalizerHead+4, 0, 0)
	for i := uint32(0); i < count; i++ {
		for f := load(table + 4*i); f != 0; f = load(f) {
			ptr := ^load(f + 4)
			block := heapOwner(top, ptr)
			if load(block)&(heapMarked|heapNoScan) == 0 {
				pending = heapScan(block+heapHeader, block+(load(block)&^7), pending, 0)
			}
		}
	}
	for pending != 0 {
		block := pending
		pending = heapScan(block+heapHeader, block+(load(block)&^7), load(block+4), 0)
	}
	for i := uint32(0); i < count; i++ {
		for f := load(table + 4*i); f != 0; f = load(f) {
			ptr := ^load(f + 4)
			block := heapOwner(top, ptr)
			if load(block)&heapMarked == 0 {
				store(f+8, ptr)
				store(block, load(block)|heapMarked)
			}
		}
	}
}
