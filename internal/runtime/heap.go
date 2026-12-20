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
	if staticEnd < heapStatic || staticEnd > heapMax-heapStack || staticEnd&7 != 0 {
		trap()
	}
	base := staticEnd + heapStack
	if !heapEnsure(base) {
		trap()
	}
	store(heapShadow, staticEnd)
	store(heapBase, base)
	store(heapEnd, base)
	store(heapBudget, heapPage)
	store(heapGCPercent, 100)
	store(heapLimit, 0xffffffff)
	store(heapLimit+4, 0x7fffffff)
	store(shadowLimit, heapStack)
}

func heapEnsure(end uint32) bool {
	if end > heapMax {
		return false
	}
	need := (end + heapPage - 1) / heapPage
	have := pages()
	return need <= have || grow(need-have) >= 0
}

// Each block has an aligned byte size (including this header) plus two flag
// bits at offset 0. Offset 4 is a link in the free list or the mark worklist.
// A scratch index above heapEnd reserves one word per physical block. The
// collector can always build its index, even when memory.grow has failed.
func alloc(n uint32) uint32 {
	if n > heapMax-heapHeader-7 {
		trap()
	}
	size := (n + heapHeader + 7) &^ 7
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
			zero(block+heapHeader, span-heapHeader)
			return block + heapHeader
		}
		if collected {
			trap()
		}
		collect()
		collected = true
	}
}

// First fit. If a split would exhaust the scratch index, consume the full
// free block. A failed bump allocation leaves all metadata untouched.
func heapReserve(size uint32) uint32 {
	end := load(heapEnd)
	count := load(heapCount)
	indexBytes := (count + 1) * 4
	link := uint32(heapFree)
	for load(link) != 0 {
		block := load(link)
		span := load(block)
		if span >= size {
			next := load(block + 4)
			if span-size >= heapMinBlock && end+indexBytes <= pages()*heapPage {
				store(block, size)
				store(block+size, span-size)
				store(block+size+4, next)
				next = block + size
				store(heapCount, count+1)
			}
			store(link, next)
			return block
		}
		link = block + 4
	}
	if !heapEnsure(end + size + indexBytes) {
		return 0
	}
	store(heapCount, count+1)
	store(heapEnd, end+size)
	store(end, size)
	return end
}

// The index contains every block start in address order. Find the last
// header at or below ptr so references to fields and subslices keep their
// entire backing allocation alive.
func heapOwner(index, ptr uint32) uint32 {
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
		if ptr >= base+heapHeader && ptr < top {
			block := heapOwner(top, ptr)
			header := load(block)
			if ptr >= block+heapHeader && header&7 == heapUsed {
				store(block, header|heapMarked)
				store(block+4, pending)
				pending = block
			}
		}
	}
	return pending
}

func collect() {
	base := load(heapBase)
	top := load(heapEnd)
	roots := load(heapShadow)
	if roots < heapStatic || roots > base {
		trap()
	}
	index := top
	for p := base; p < top; p += load(p) &^ 7 {
		store(index, p)
		index += 4
	}
	pending := heapScan(heapStatic, roots, 0)
	// Keep cleanup closures and arguments strong, even if they retain
	// their subject. The subject itself is stored complemented.
	pending = heapScan(cleanupHead, cleanupHead+4, pending)
	for pending != 0 {
		block := pending
		pending = heapScan(block+heapHeader, block+(load(block)&^7), load(block+4))
	}
	if load(finalizerHead) != 0 {
		heapFinalizers(top)
	}
	// Run after finalizer marking. Cleanups never resurrect the subject,
	// so all registrations on unreachable cycles are eligible together.
	for f := load(cleanupHead); f != 0; f = load(f) {
		if weak := load(f + 4); weak != 0 && load(heapOwner(top, ^weak))&heapMarked == 0 {
			store(f+4, 0)
		}
	}
	heapSweep(top)
}

// Sweep backwards using the scratch index. Trim a free suffix, coalesce
// neighboring holes, and rebuild a free list in increasing address order.
func heapSweep(index uint32) {
	end := index
	freed := load(heapFreed)
	var head, live, holes, bytes uint32
	for i := load(heapCount); i != 0; i-- {
		block := load(index + (i-1)*4)
		header := load(block)
		size := header &^ 7
		if header&heapMarked != 0 {
			store(block, size|heapUsed)
			live++
			bytes += size
			continue
		}
		if header&heapUsed != 0 {
			freed++
		}
		if block+size == end {
			end = block
			continue
		}
		if block+size == head {
			size += load(head)
			head = load(head + 4)
			holes--
		}
		store(block, size)
		store(block+4, head)
		head = block
		holes++
	}
	store(heapEnd, end)
	store(heapFree, head)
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
		growth := uint64(bytes) * uint64(percent) / 100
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
	table := load(finalizerHead)
	pending := heapScan(finalizerHead, finalizerHead+4, 0)
	for i := uint32(0); i < finalizerBuckets; i++ {
		for f := load(table + 4*i); f != 0; f = load(f) {
			ptr := ^load(f + 4)
			block := heapOwner(top, ptr)
			if load(block)&heapMarked == 0 {
				pending = heapScan(block+heapHeader, block+(load(block)&^7), pending)
			}
		}
	}
	for pending != 0 {
		block := pending
		pending = heapScan(block+heapHeader, block+(load(block)&^7), load(block+4))
	}
	for i := uint32(0); i < finalizerBuckets; i++ {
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
