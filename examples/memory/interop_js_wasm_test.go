package main

import (
	"syscall/js"
	"testing"

	memrt "github.com/go-wyvern/go2wasm/internal/runtime"
)

// TestWebAssembly runs the compiler in Wasm, then passes its output directly
// to the JavaScript engine without supplying an allocator or GC via imports.
func TestWebAssembly(t *testing.T) {
	module := compileExample(t)
	data := js.Global().Get("Uint8Array").New(len(module))
	js.CopyBytesToJS(data, module)
	api := js.Global().Get("WebAssembly")
	ctor := api.Get("Module")
	compiled := ctor.New(data)
	if ctor.Call("imports", compiled).Length() != 0 {
		t.Fatal("expected a standalone module")
	}
	exports := api.Get("Instance").New(compiled).Get("exports")
	steps := [...]int32{0, 4, 8, 10}
	var want [len(steps)]int32
	for i, n := range steps {
		want[i] = Simulate(n)
	}
	memory := exports.Get("memory")
	before := memory.Get("buffer").Get("byteLength").Int()
	for round := 0; round < 100; round++ {
		for i, n := range steps {
			if got := exports.Call("Simulate", n).Int(); got != int(want[i]) {
				t.Fatalf("round %d: Simulate(%d) = %d, want %d", round, n, got, want[i])
			}
		}
	}
	// memory.grow can replace the ArrayBuffer. Read a fresh view.
	view := js.Global().Get("DataView").New(memory.Get("buffer"))
	after := view.Get("byteLength").Int()
	cycles := view.Call("getUint32", memrt.Collections, true).Int()
	freed := view.Call("getUint32", memrt.Reclaimed, true).Int()
	t.Logf("400 calls: cycles=%d reclaimed=%d bytes=%d -> %d", cycles, freed, before, after)
	if cycles < 2200 || freed < 100*22*8 || after > before+65536 {
		t.Fatal("expected repeated collection and bounded memory use")
	}
	defer func() {
		err, ok := recover().(js.Error)
		if !ok || !err.Value.InstanceOf(api.Get("RuntimeError")) {
			t.Error("At(2) should trap with WebAssembly.RuntimeError")
		}
	}()
	exports.Call("At", 2)
}
