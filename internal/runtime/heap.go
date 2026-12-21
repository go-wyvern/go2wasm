// This file is compiled into the standalone module using the scalar Go subset.
// The compiler replaces the memory primitives with Wasm instructions.
package runtime

func addCounter(addr, n uint32) {
	old := load(addr)
	store(addr, old+n)
	if old+n < old {
		store(addr+4, load(addr+4)+1)
	}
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
	return need <= have || grow(need-have) >= 0
}

// Each block has an aligned byte size (including this header) plus three flag
// bits at offset 0. Offset 4 is a link in the free list or the mark worklist.
// A scratch index above heapEnd reserves one word per physical block. The
// collector can always build its index, even when memory.grow has failed.
func alloc(n uint32) uint32 {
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

// Keep one chain per small size, plus a final first-fit chain for large
// spans. Only the first block in a chain has a link to the next size
// class. It lives in the unused payload, not in the allocated header.
// The number of classes is bounded independently of the number of holes.
const largeSpan = 256

func insertFree(block, size uint32) {
	store(block, size)
	link := uint32(heapFree)
	for load(link) != 0 {
		first := load(link)
		n := load(first)
		if n == size || n >= largeSpan && size >= largeSpan {
			store(block+4, first)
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
	store(link, block)
}

func takeFree(size uint32, split bool) uint32 {
	class := uint32(heapFree)
	for load(class) != 0 {
		first := load(class)
		if load(first) < size && load(first) < largeSpan {
			class = first + 8
			continue
		}
		link := class
		for load(link) != 0 {
			block := load(link)
			span := load(block)
			if span >= size {
				// A large remainder stays in the same size class. Relink
				// it in place instead of looking up that class again.
				if span-size >= largeSpan && split {
					rest := block + size
					store(rest, span-size)
					store(rest+4, load(block+4))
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
		if block := takeFree(size, end+indexBytes <= pages()*heapPage); block != 0 {
			return block
		}
	}
	if !heapEnsure(end + size + indexBytes) {
		return 0
	}
	store(heapCount, count+1)
	store(heapEnd, end+size)
	store(end, size)
	return end
}

// Reuse the scratch area for a denser lookup table while marking heaps
// of many small objects. Each entry points to the block containing the
// start of a 128-byte interval. The low bit on the first entry tags the
// format. Even the smallest blocks occupy 16 bytes, bounding the scan.
const ownerSpan = 128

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
func heapScan(begin, end, pending uint32) uint32 {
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
	// Stay within the existing one-word-per-block scratch reservation.
	count := load(heapCount)
	dense := count >= 256 && (top-base+ownerSpan-1)/ownerSpan <= count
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
	} else {
		heapIndexBlocks(base, top)
	}
	// The immutable zero/literal pool between globals and frames
	// cannot point at heap storage. Incidental words in long literals
	// can otherwise retain entire backing arrays.
	clearJS()
	pending := heapScan(heapStatic, load(staticRoots), 0)
	pending = heapScan(base-load(shadowCapacity), roots, pending)
	// Keep cleanup closures and arguments strong, even if they retain
	// their subject. The subject itself is stored complemented.
	pending = heapScan(cleanupHead, cleanupHead+4, pending)
	for pending != 0 {
		block := pending
		pending = heapScan(block+heapHeader, block+(load(block)&^7), load(block+4))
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
	heapSweep(base, top)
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
// size classes still return low addresses first. No sweep index is needed.
func heapSweep(base, top uint32) {
	end := base
	freed := load(heapFreed)
	var head, live, holes, bytes, largest uint32
	profile := load(profileBase)
	for block := base; block < top; {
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
	store(heapEnd, end)
	store(heapFree, 0)
	for head != 0 {
		next := load(head + 4)
		insertFree(head, load(head))
		head = next
	}
	store(heapFreeLimit, largest)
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
}

// Scan every weak subject's outgoing references before choosing any
// finalizers, so A -> B finalizes A first and cycles remain conservative.
// A queued subject stays alive even if another GC precedes dispatch.
func heapFinalizers(top uint32) {
	meta := load(finalizerHead)
	table, count := load(meta), load(meta+valueLenOffset)
	pending := heapScan(finalizerHead, finalizerHead+4, 0)
	for i := uint32(0); i < count; i++ {
		for f := load(table + 4*i); f != 0; f = load(f) {
			ptr := ^load(f + 4)
			block := heapOwner(top, ptr)
			if load(block)&(heapMarked|heapNoScan) == 0 {
				pending = heapScan(block+heapHeader, block+(load(block)&^7), pending)
			}
		}
	}
	for pending != 0 {
		block := pending
		pending = heapScan(block+heapHeader, block+(load(block)&^7), load(block+4))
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
