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

// Dense marking shares scratch storage with the sweep index. Include an
// allocation spanning many intervals, unaligned interiors, and free holes.
func TestDenseInteriorRoots(t *testing.T) {
	testHeap(t, 7)
	const n = 512
	store(heapShadow, 256+n*4)
	for i := uint32(0); i < n; i++ {
		size := 8 + 8*(i%5)
		if i == 11 {
			size = 4096
		}
		p := alloc(size)
		store(256+4*i, p+size-1)
	}
	collect()
	if live := load(heapLive); live != n {
		t.Fatalf("live = %d, want %d", live, n)
	}
	for i := uint32(0); i < n; i += 2 {
		store(256+4*i, 0)
	}
	collect()
	collect()
	if live := load(heapLive); live != n/2 {
		t.Fatalf("live after freeing alternate blocks = %d", live)
	}
}

// Pointer-shaped integers in scalar storage and the literal pool must not
// retain allocations. Real interior pointers to the scalar block still do.
func TestHeapScalarRoots(t *testing.T) {
	testHeap(t, 6)
	initHeapLayout(288, 264, heapStack)
	for range 2 {
		data, scalar, literal := allocRaw(32), alloc(8), alloc(8)
		store(256, data+8)
		store(data, scalar)
		store(272, literal)
		collect()
		if load(heapLive) != 1 || load(data) != scalar {
			t.Fatal("non-pointer data retained another allocation")
		}
		collect()
		if load(heapLive) != 1 {
			t.Fatal("lost scalar backing block")
		}
	}
}

func TestHeapFreeClasses(t *testing.T) {
	testHeap(t, 8)
	// Separate each hole by a live allocation. Only the second large
	// class can fit the first request.
	sizes := []uint32{8, 16, 256, 8, 512, 40}
	var ptrs []uint32
	for i, n := range sizes {
		ptrs = append(ptrs, alloc(n))
		store(heapStatic+4*uint32(i), alloc(8))
	}
	store(heapShadow, heapStatic+4*uint32(len(sizes)))
	collect()
	if alloc(400) != ptrs[4] || alloc(40) != ptrs[5] || alloc(256) != ptrs[2] {
		t.Fatal("allocation lost a neighbor after splitting a non-head hole")
	}
	if alloc(8) != ptrs[0] || alloc(8) != ptrs[3] || alloc(16) != ptrs[1] {
		t.Fatal("small blocks lost or returned in the wrong order")
	}
	if alloc(100) != ptrs[4]+408 {
		t.Fatal("split remainder missing from smaller size class")
	}
	store(heapShadow, heapStatic)
	collect()
	if load(heapCount) != 0 || load(heapFree) != 0 || load(heapFreeLimit) != 0 {
		t.Fatal("free lists survived a full trim")
	}
}

func TestHeapNearbySpans(t *testing.T) {
	testHeap(t, 8)
	// All three spans lie in [512,576). Skip the first block and
	// split the second one into a used block and a new small class.
	var blocks []uint32
	for i, n := range []uint32{504, 560, 528, 584} {
		blocks = append(blocks, alloc(n))
		store(heapStatic+uint32(i)*4, alloc(8))
	}
	store(heapShadow, heapStatic+16)
	collect()
	if alloc(536) != blocks[1] || alloc(16) != blocks[1]+544 ||
		alloc(528) != blocks[2] || alloc(504) != blocks[0] || alloc(584) != blocks[3] {
		t.Fatal("split or removal corrupted a neighboring free list")
	}
}

func TestScalarSliceRoots(t *testing.T) {
	for _, width := range []uint32{1, 2} {
		testHeap(t, 6)
		buf := makeSlice(8, 8, width)
		address := alloc(8)
		store(load(buf), address)
		store(heapStatic, load(buf)+3)
		store(heapShadow, heapStatic+4)
		collect()
		if load(heapLive) != 1 || load(load(buf)) != address {
			t.Fatal("scalar data retained a block or lost its own backing array")
		}
	}
}

func TestNestedDispatch(t *testing.T) {
	testHeap(t, 8)
	q1, q2 := alloc(QueueBytes), alloc(QueueBytes)
	store(Owner, q1)
	store(enqueue(1, Once), Named|1)
	store(Owner, q2)
	store(enqueue(2, Once), Named|2)
	store(Owner, 0)
	t.Cleanup(func() { invokeEvent = nil })
	invokeEvent = func(index uint32) {
		switch index {
		case 1:
			outer := load(ActiveTask)
			expectTrap(t, func() { runTasks(q1, 1) })
			runTasks(q2, 2)
			if load(ActiveTask) != outer || load(Owner) != q1 {
				t.Fatal("outer task was not restored")
			}
		case 2:
			expectTrap(t, func() { runTasks(q1, 1) })
			expectTrap(t, func() { runTasks(q2, 2) })
		}
	}
	runTasks(q1, 1)
	if load(q1) != 0 || load(q2) != 0 || load(Owner) != 0 || load(ActiveTask) != 0 {
		t.Fatal("nested dispatch retained a completed task")
	}
}

func TestGuestContinuationLifetime(t *testing.T) {
	testHeap(t, 8)
	// Simulate an older v4 emitter that copies its locals out of a
	// continuation without clearing their slots.
	queue := alloc(QueueBytes)
	store(heapStatic, queue)
	store(heapShadow, heapStatic+4)
	store(Owner, queue)
	ptr := enqueue(1, Repeat)
	store(ptr, Named|1)
	task := load(queue)
	store(Owner, 0)
	t.Cleanup(func() { invokeEvent = nil })
	invokeEvent = func(uint32) {
		obj := alloc(16)
		f := pushFrame(48, 3)
		store(f+40, obj)
		if popFrame() != f {
			t.Fatal("wrong frame")
		}
		g := pushFrame(16, 4)
		if g != f || load(g+40) != 0 {
			t.Fatal("stale root in reused frame")
		}
		store(g+8, obj)
		popFrame()
	}
	runTask(task)
	collect()
	if load(heapLive) != 2 || load(task+taskCacheBytes) != 0 || load(task+taskSpare) != 0 {
		t.Fatal("completed guest handler retained an old continuation")
	}
}

func TestLargeFreeRemainder(t *testing.T) {
	testHeap(t, 8)
	// A split at the head of the large class, then another at a
	// non-head block. Both remainders must stay reachable.
	first := alloc(640)
	store(heapStatic, alloc(8))
	second := alloc(1536)
	store(heapStatic+4, alloc(8))
	store(heapShadow, heapStatic+8)
	collect()
	if alloc(256) != first || alloc(768) != second ||
		alloc(256) != first+264 || alloc(640) != second+776 {
		t.Fatal("split lost a large free span or changed class order")
	}
}

func TestSmallObjectGrowth(t *testing.T) {
	testHeap(t, 64)
	const count = 4096
	for i := range uint32(count) {
		store(heapStatic+4*i, alloc(8))
	}
	store(heapShadow, heapStatic+4*count)
	check := func(percent int32, want uint32) {
		t.Helper()
		store(heapGCPercent, uint32(percent))
		collect()
		if got := load(heapBudget); got != want {
			t.Fatalf("GOGC %d, budget %d, want %d", percent, got, want)
		}
	}
	check(100, 16*heapPage)
	check(10, 16*heapPage/10)
	check(0, heapPage)
	check(-1, heapMax)
	store(heapLimit+4, 0)
	store(heapLimit, load(heapBase)+load(heapAllocated)+2*heapPage)
	check(100, 2*heapPage)
	check(-1, 2*heapPage)
	store(heapLimit+4, 1)
	store(heapStatic+4*count, alloc(17*heapPage))
	store(heapShadow, heapStatic+4*(count+1))
	check(100, 18*heapPage+heapHeader)
}

// The first allocation and the trailing suffix die in the same sweep.
// A previous hole and newly dead neighbors form one reusable span.
func TestSweepFreeRuns(t *testing.T) {
	testHeap(t, 6)
	first := alloc(8)
	middle := alloc(8)
	for i := uint32(0); i < 4; i++ {
		store(heapStatic+4*i, alloc(8))
	}
	last := load(heapStatic + 12)
	alloc(8)
	store(heapShadow, heapStatic+16)
	store(heapStatic+4, 0)
	collect()
	if load(heapFreed) != 4 || load(heapEnd) != last+8 {
		t.Fatal("failed to trim the free suffix")
	}
	store(heapStatic, 0)
	store(heapStatic+8, 0)
	collect()
	if load(heapFreed) != 6 || load(heapCount) != 2 || load(heapFreeLimit) != 80 {
		t.Fatal("failed to coalesce old and new holes")
	}
	if alloc(8) != first || alloc(56) != middle {
		t.Fatal("first-fit order changed")
	}
}

func TestSmallBlockReuse(t *testing.T) {
	testHeap(t, 6)
	for _, size := range []uint32{8, 16, 24} {
		first := alloc(size)
		for i := uint32(0); i < size; i += 4 {
			store(first+i, 0x12345678)
		}
		keep := alloc(8)
		store(keep, 42)
		store(heapStatic, keep)
		store(heapShadow, heapStatic+4)
		collect()
		if p := alloc(size); p != first || load(keep) != 42 {
			t.Fatal("failed to reuse block or overwrote its neighbor")
		}
		for i := uint32(0); i < size; i += 4 {
			if load(first+i) != 0 {
				t.Fatal("uncleared word in reused block")
			}
		}
		store(heapShadow, heapStatic)
		collect()
	}
}

func TestWeakRegistryPrunesUnheldRecords(t *testing.T) {
	testHeap(t, 6)
	subject := alloc(8)
	record := alloc(8)
	store(record, ^uint32(0))
	store(record+4, ^subject)
	store(weakHead, record|1)
	store(heapStatic, subject)
	store(heapShadow, heapStatic+4)
	collect()
	if load(weakHead) != 1 || load(heapLive) != 1 {
		t.Fatal("unheld weak record retained by registry")
	}
	record = alloc(8)
	store(record, ^uint32(0))
	store(record+4, ^subject)
	store(weakHead, record|1)
	store(heapStatic+4, record)
	store(heapShadow, heapStatic+8)
	collect()
	if load(weakHead) != record|1 || load(record+4) != ^subject {
		t.Fatal("held weak record or live subject was lost")
	}
	store(heapStatic, 0)
	collect()
	if load(weakHead) != 1 || load(record+4) != 0 || load(heapLive) != 1 {
		t.Fatal("weak subject was retained or record identity lost")
	}
}

func TestInlineStringData(t *testing.T) {
	testHeap(t, 6)
	// The arbitrary bytes in a new string must not keep objects alive.
	// Conversely, reflect allocates typed storage in pointer-sized words.
	keep := alloc(8)
	drop := alloc(8)
	store(keep, 42)
	buf := makeSlice(2, 2, 4)
	store(load(buf), keep)
	store(heapStatic, buf)
	a, b := makeString(4), makeString(4)
	store(load(a), drop)
	store(load(b), 23)
	before := load(heapTotal)
	text := concatString(a, b)
	if load(heapTotal)-before != heapHeader+8+8 || load(text+4) != 8 {
		t.Fatal("string does not have a compact header")
	}
	store(heapStatic+4, load(text)+7)
	store(heapShadow, heapStatic+8)
	for range 2 {
		collect()
		if load(heapLive) != 3 || load(heapFreed) != 3 || load(keep) != 42 || load(load(text)+4) != 23 {
			t.Fatal("string bytes or reflected storage traced incorrectly")
		}
	}
}

func TestDenseHeapPacing(t *testing.T) {
	testHeap(t, 128)
	const count = 1 << 15
	for i := range uint32(count) {
		store(heapStatic+4*i, alloc(4))
		store(heapShadow, heapStatic+4*(i+1))
	}
	collect()
	if got := load(heapBudget); got != 4<<20 {
		t.Fatalf("dense heap budget %d", got)
	}
	// The allowance is neither a floor for sparse heaps nor a way to
	// exceed an explicit memory limit.
	store(heapLimit+4, 0)
	store(heapLimit, load(heapBase)+load(heapAllocated)+2*heapPage)
	collect()
	if got := load(heapBudget); got != 2*heapPage {
		t.Fatalf("limited budget %d", got)
	}
	store(heapShadow, heapStatic)
	collect()
	if load(heapBudget) != heapPage || load(heapLive) != 0 {
		t.Fatal("empty heap retained dense budget")
	}
}

// A sparse set of survivors exercises the optional mark bitmap. Include
// unaligned interior references and addresses on either side of bit words.
func TestHeapSparseSurvivors(t *testing.T) {
	testHeap(t, 64)
	store(heapGCPercent, 0xffffffff)
	store(heapBudget, heapMax)
	const objects = 4096
	var keep []uint32
	for i := 0; i < objects; i++ {
		p := alloc(uint32(8 + i%3*8))
		if i%127 == 0 || i == objects-1 {
			store(p, uint32(len(keep)+1))
			store(heapStatic+4*uint32(len(keep)), p+3)
			keep = append(keep, p)
		}
	}
	store(heapShadow, heapStatic+4*uint32(len(keep)))
	collect()
	if load(heapLive) != uint32(len(keep)) || load(heapFreed) != objects-uint32(len(keep)) {
		t.Fatalf("live %d, freed %d", load(heapLive), load(heapFreed))
	}
	for i, p := range keep {
		if load(p) != uint32(i+1) {
			t.Fatalf("lost block %d", i)
		}
	}
	for i := 0; i < 512; i++ {
		alloc(8)
	}
	collect()
	if load(heapFreed) != objects+512-uint32(len(keep)) {
		t.Fatalf("reused blocks counted twice: %d", load(heapFreed))
	}
	store(heapShadow, heapStatic)
	collect()
	if load(heapEnd) != load(heapBase) || load(heapFreed) != objects+512 {
		t.Fatal("dead blocks were retained")
	}
}

func TestHeapDeferredReuseAtLimit(t *testing.T) {
	testHeap(t, 5)
	hole := alloc(32)
	store(heapStatic, alloc(8))
	store(heapShadow, heapStatic+4)
	collect()
	// A deferred free chain must still be usable after a failed grow.
	store(heapFreeLimit, 0)
	store(heapBudget, heapMax)
	available := pages()*heapPage - load(heapEnd) - 4*(load(heapCount)+1)
	alloc((available &^ 7) - heapHeader)
	if got := alloc(32); got != hole {
		t.Fatalf("missed free block at memory limit: got %d, want %d", got, hole)
	}
}

func TestFragmentedHeapRespectsLimit(t *testing.T) {
	testHeap(t, 96)
	store(heapBudget, heapMax)
	const count = 1 << 16
	var first uint32
	for i := range uint32(count) {
		p := alloc(8)
		if i == 0 {
			first = p
		}
		store(heapStatic+4*i, alloc(8))
	}
	store(heapShadow, heapStatic+count*4)
	collect()
	if load(heapLive) != count || load(heapFree) == 0 || load(heapFreeLimit) != 0 {
		t.Fatal("fragmented heap did not preserve the deferred chains")
	}
	if p := alloc(8); p < first+count*32 {
		t.Fatal("expected consecutive allocation above the live set")
	}
	store(heapLimit+4, 0)
	store(heapLimit, load(heapBase)+load(heapAllocated)+heapPage)
	collect()
	if p := alloc(8); p != first {
		t.Fatal("explicit limit must prefer reuse")
	}
}

func TestBurstBudget(t *testing.T) {
	const maxLimit = 1<<63 - 1
	for _, tc := range []struct {
		used, remaining, percent uint32
		limit                    uint64
		want                     uint32
	}{
		{32, 16, 100, maxLimit, 96},
		{64, 64, 100, maxLimit, 64},
		{64, 70, 100, maxLimit, 70},
		{129, 3, 100, maxLimit, 3},
		{20, 1, 100, 128, 1},
		{20, 1, 0, maxLimit, 1},
		{20, 1, 200, maxLimit, 1},
		{20, 1, ^uint32(0), maxLimit, 1},
	} {
		if got := burstBudget(tc.used, tc.remaining, tc.percent, tc.limit, 128); got != tc.want {
			t.Errorf("%+v got %d", tc, got)
		}
	}
}

func TestSnapshotCopiesAllBytes(t *testing.T) {
	testHeap(t, 16)
	for size := uint32(0); size <= 33; size++ {
		p := alloc(40)
		for i := uint32(0); i < 40; i += 4 {
			store(p+i, i+0x12345678)
		}
		q := snapshot(p, size)
		zero(p, 40)
		for i := uint32(0); i < size; i++ {
			if got := byte(load(q + i)); got != byte((0x12345678+i&^3)>>(8*(i%4))) {
				t.Fatalf("snapshot(%d) at %d got %x", size, i, got)
			}
		}
	}
}

// These blocks straddle the dense index and bitmap boundaries. The next
// collection must find interior pointers in both the first and last slots.
func TestOwnerSpanBoundaries(t *testing.T) {
	testHeap(t, 16)
	store(heapBudget, heapMax)
	base := load(heapBase)
	var kept []uint32
	for i := 0; i < 2048; i++ {
		p := alloc(8)
		store(p, uint32(i))
		if off := (p - heapHeader - base) % ownerSpan; off == 0 || off == ownerSpan-heapMinBlock {
			store(heapStatic+4*uint32(len(kept)), p+7)
			kept = append(kept, p)
		}
	}
	store(heapShadow, heapStatic+4*uint32(len(kept)))
	collect()
	if load(heapLive) != uint32(len(kept)) {
		t.Fatalf("lost blocks on index boundary: %d survivors", load(heapLive))
	}
	for _, p := range kept {
		if got, want := load(p), (p-heapHeader-base)/heapMinBlock; got != want {
			t.Fatalf("at %d got %d, want %d", p, got, want)
		}
	}
}

// A few wide blocks can make the owner index larger than the minimum
// scratch reservation. Reuse already committed pages without growing.
func TestHeapCommittedIndexSpace(t *testing.T) {
	testHeap(t, 32)
	store(heapBudget, heapMax)
	var last uint32
	for i := 0; i < 512; i++ {
		last = alloc(512)
	}
	store(last, 42)
	store(heapStatic, last+511)
	store(heapShadow, heapStatic+4)
	top := load(heapEnd)
	if !heapEnsure(top + heapPage) {
		t.Fatal("reserve")
	}
	before := pages()
	collect()
	if pages() != before || load(top)&1 == 0 || load(heapLive) != 1 || load(last) != 42 {
		t.Fatalf("pages %d -> %d, index %d, survivors %d", before, pages(), load(top), load(heapLive))
	}
}

// A cached hash is scalar data in an otherwise pointer-bearing map entry.
// Choose a key whose untagged hash would retain an unrelated block.
func TestMapHashDoesNotRootHeap(t *testing.T) {
	testHeap(t, 6)
	initHeapLayout(288, 264, heapStack)
	m := makeMap(0)
	store(256, m)
	dead := alloc(8192)
	live := alloc(8)
	store(live, 42)
	// The old stored hash for this key was 262536, inside dead.
	const key = 2498500
	h := mapMix(0, key)
	h ^= h >> 16
	if h < dead || h >= dead+8192 {
		t.Fatalf("test hash %d does not point into block at %d", h, dead)
	}
	const slot = 272
	store(slot, key)
	entry := mapSlot(m, slot, MapWord, MapUpdate)
	store(entry+MapValueOffset, live)
	collect()
	if n := load(heapLive); n != 3 {
		t.Fatalf("expected map, entry and value to survive, got %d blocks", n)
	}
	if got := mapSlot(m, slot, MapWord, MapLookup); got != entry || load(load(got+MapValueOffset)) != 42 {
		t.Fatal("lost a reachable map value")
	}
}
