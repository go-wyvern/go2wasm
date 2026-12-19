package runtime

import (
	"encoding/binary"
	"testing"
)

// Run the embedded allocator itself against a bounded, zero-initialized
// imitation of Wasm memory. The hooks are package-wide, so tests are serial.
func testHeap(t *testing.T, maxPages uint32) {
	t.Helper()
	mem := make([]byte, heapPage)
	load = func(p uint32) uint32 { return binary.LittleEndian.Uint32(mem[p:]) }
	store = func(p, v uint32) { binary.LittleEndian.PutUint32(mem[p:], v) }
	pages = func() uint32 { return uint32(len(mem)) / heapPage }
	grow = func(n uint32) int32 {
		prev := pages()
		if n > maxPages-prev {
			return -1
		}
		mem = append(mem, make([]byte, n*heapPage)...)
		return int32(prev)
	}
	move = func(dst, src, n uint32) { copy(mem[dst:dst+n], mem[src:src+n]) }
	zero = func(p, n uint32) { clear(mem[p : p+n]) }
	trap = func() { panic("heap trap") }
	t.Cleanup(func() { load, store, pages, grow, move, zero, trap = nil, nil, nil, nil, nil, nil, nil })
	initHeap(256)
}

func expectTrap(t *testing.T, run func()) {
	t.Helper()
	defer func() {
		if recover() != "heap trap" {
			t.Fatal("expected heap trap")
		}
	}()
	run()
}

func TestHeapLimits(t *testing.T) {
	testHeap(t, 5)
	expectTrap(t, func() { initHeap(257) })
	expectTrap(t, func() { initHeap(2 * heapPage) })
	expectTrap(t, func() { alloc(heapMax - 16) })
	store(heapShadow, load(heapBase)+4)
	expectTrap(t, collect)
}

func TestSkipSmallHole(t *testing.T) {
	testHeap(t, 6)
	small, a, large, b := alloc(8), alloc(8), alloc(48), alloc(8)
	store(256, a)
	store(260, b)
	store(heapShadow, 264)
	collect()
	if alloc(48) != large || alloc(8) != small {
		t.Fatal("first fit failed to preserve a smaller free block")
	}
}

func TestInteriorRootsAndCycles(t *testing.T) {
	testHeap(t, 6)
	a, b := alloc(19), alloc(21)
	if a == 0 || a%8 != 0 || b%8 != 0 {
		t.Fatalf("unaligned allocations %d, %d", a, b)
	}
	store(a+4, b+13)
	store(b, a)
	store(256, a+17)
	store(heapShadow, 260)
	collect()
	if load(heapLive) != 2 || load(a+4) != b+13 || load(b) != a {
		t.Fatal("lost a reachable cycle")
	}
	// Pop the frame. A stale word beyond the shadow stack is not a root.
	store(heapShadow, 256)
	collect()
	if load(heapLive) != 0 || load(heapFreed) != 2 || load(heapEnd) != load(heapBase) {
		t.Fatal("unreachable cycle or free suffix retained")
	}
}

func TestCoalesceSplitAndClear(t *testing.T) {
	testHeap(t, 6)
	a, b, tail := alloc(24), alloc(16), alloc(8)
	store(a, 123)
	store(b, 456)
	store(256, tail)
	store(heapShadow, 260)
	collect()
	// Two neighboring holes coalesce into a 56-byte span.
	if load(heapCount) != 2 || load(heapFree) != a-heapHeader || load(a-heapHeader) != 56 {
		t.Fatal("failed to coalesce neighboring holes")
	}
	x, y := alloc(0), alloc(32)
	if x != a || y != a+16 || load(heapFree) != 0 || load(heapCount) != 3 {
		t.Fatal("did not split and reuse the coalesced span")
	}
	if load(x) != 0 || load(b) != 0 || load(tail) != 0 {
		t.Fatal("reused memory was not cleared")
	}
}

func TestAutomaticCollection(t *testing.T) {
	testHeap(t, 6)
	keep := alloc(8)
	store(keep, 42)
	store(256, keep)
	store(heapShadow, 260)
	for range 3000 {
		store(alloc(1024), 1)
	}
	if load(heapCycles) == 0 || load(heapFreed) == 0 || load(keep) != 42 {
		t.Fatal("automatic collection did not reclaim garbage and preserve the root")
	}
}

func TestDeepList(t *testing.T) {
	testHeap(t, 32)
	store(heapShadow, 260)
	const count = 20000
	for range count {
		p := alloc(4)
		store(p, load(256))
		store(256, p)
	}
	collect()
	if load(heapLive) != count || load(heapFreed) != 0 {
		t.Fatal("lost a node in a deep list")
	}
}

func TestFullMemory(t *testing.T) {
	testHeap(t, 5)
	store(heapShadow, 260)
	hole := alloc(32)
	tail := alloc(65224)
	store(256, tail)
	// Only the eight bytes required for two scratch entries are left.
	collect()
	if alloc(8) != hole || load(heapCount) != 2 {
		t.Fatal("split a hole without reserving room for the new scratch entry")
	}
	store(260, hole)
	store(heapShadow, 264)
	for _, n := range []uint32{1, heapMax, ^uint32(0)} {
		expectTrap(t, func() { alloc(n) })
	}
	// Failure must preserve the heap, including the ability to collect it.
	store(heapShadow, 256)
	if alloc(40) != hole || load(heapFreed) != 3 {
		t.Fatal("failed to reclaim memory after memory.grow failed")
	}
}
