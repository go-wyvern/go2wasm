package runtime

import "testing"

func TestInterfaceSnapshot(t *testing.T) {
	testHeap(t, 6)
	box, variable := alloc(16), alloc(8)
	store(box, box+8)
	store(box+4, 1234)
	store(box+8, 42)
	store64(variable, load64(box))
	count := load(heapMallocs)
	saved := snapshotInterface(variable)
	if saved != box || load(heapMallocs) != count {
		t.Fatal("allocated a copy of the immutable box")
	}
	store64(variable, 0)
	if load(load(saved)) != 42 || load64(snapshotInterface(variable)) != 0 {
		t.Fatal("assignment changed the saved value")
	}
	// A separate slot (as in reflect.Value.Interface) must not be
	// mistaken for an inline box, even if the descriptor matches.
	slot := alloc(8)
	store(slot, 73)
	store(variable, slot)
	store(variable+4, 1234)
	copy := snapshotInterface(variable)
	store64(variable, 0)
	store(heapStatic, copy)
	store(heapShadow, heapStatic+4)
	collect()
	if load(load(copy)) != 73 || load(copy+4) != 1234 || load(heapLive) != 2 {
		t.Fatal("lost reflected interface across collection")
	}
}
