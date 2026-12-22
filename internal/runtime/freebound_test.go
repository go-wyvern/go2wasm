package runtime

import "testing"

func TestSkipInsufficientSpansInOneClass(t *testing.T) {
	testHeap(t, 32)
	base := load(heapBase)
	const count = 256
	large := base + count*512
	if !heapEnsure(large + 4096) {
		t.Fatal("missing test memory")
	}
	insertFree(large, 600)
	for i := range uint32(count) {
		insertFree(base+i*512, 512)
	}
	// A request for 568 bytes shares a class with every 512-byte
	// hole but must skip that chain without traversing its members.
	orig := load
	reads := 0
	load = func(p uint32) uint32 { reads++; return orig(p) }
	hit := takeFree(568, false)
	load = orig
	t.Logf("reads=%d", reads)
	if hit != large || reads > 48 {
		t.Fatalf("block=%d want=%d loads=%d", hit, large, reads)
	}
	// Insert a suitable block, then a smaller head. The new head must
	// not hide the usable interior span. Splitting leaves a new class.
	insertFree(large+600, 568)
	insertFree(large+1168, 512)
	if takeFree(544, true) != large+600 || takeFree(24, false) != large+600+544 ||
		takeFree(512, false) != large+1168 {
		t.Fatal("incorrect free span selection after re-insertion or split")
	}
}
