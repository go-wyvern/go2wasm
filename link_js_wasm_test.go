package go2wasm

import (
	"syscall/js"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// Exercise the native JS engine separately from the Go interpreter. The
// file suffix isolates syscall/js from builds on other platforms.
func TestLinkWebAssembly(t *testing.T) {
	host, guest := buildPair(t)
	api := js.Global().Get("WebAssembly")
	compile := func(code []byte) js.Value {
		data := js.Global().Get("Uint8Array").New(len(code))
		js.CopyBytesToJS(data, code)
		return api.Get("Module").New(data)
	}
	instantiate := func(module js.Value, imports map[string]any) js.Value {
		return api.Get("Instance").New(module, imports).Get("exports")
	}
	h := instantiate(compile(host), map[string]any{})
	table, mem := h.Get(wasm.TableName), h.Get(wasm.MemoryName)
	if n := table.Get("length").Int(); n != runtime.TableSize {
		t.Fatalf("host function table length = %d, want %d", n, runtime.TableSize)
	}
	m := compile(guest)
	load := func() js.Value {
		g := instantiate(m, map[string]any{"host": h})
		if !mem.Equal(g.Get(wasm.MemoryName)) || !table.Equal(g.Get(wasm.TableName)) {
			t.Fatal("memory and table must be the host's own objects")
		}
		return g
	}
	a, b := load(), load()
	if a.Call("Step", 2).Int() != 3 || b.Call("Step", 4).Int() != 5 || a.Call("Step", 5).Int() != 8 {
		t.Fatal("callback or guest globals diverged")
	}
	a.Call(linker.Close)
	a.Call(linker.Close)
	if b.Call("Step", 1).Int() != 6 {
		t.Fatal("unload damaged the other guest")
	}
	c := load()
	if c.Call("Step", 1).Int() != 2 || h.Call("Total").Int() != 13 {
		t.Fatal("unexpected state after reload")
	}
	b.Call(linker.Close)
	c.Call(linker.Close)
	// A JS reference to an old export must not access a recycled block.
	defer func() {
		err, ok := recover().(js.Error)
		if !ok || !err.Value.InstanceOf(api.Get("RuntimeError")) {
			t.Error("stale export did not trap")
		}
	}()
	a.Call("Step", 1)
}

func TestLinkWebAssemblyEvents(t *testing.T) {
	host, guest := buildEvents(t)
	api := js.Global().Get("WebAssembly")
	instantiate := func(b []byte, imports map[string]any) js.Value {
		data := js.Global().Get("Uint8Array").New(len(b))
		js.CopyBytesToJS(data, b)
		return api.Get("Instance").New(api.Get("Module").New(data), imports).Get("exports")
	}
	h := instantiate(host, map[string]any{})
	g := instantiate(guest, map[string]any{"host": h})
	g.Call("Setup", 5)
	g.Call(linker.Dispatch, 0, 0)
	for i, want := range []int{10, 20, 36, 36} {
		if got := h.Call("Total").Int(); got != want {
			t.Fatalf("frame %d total = %d, want %d", i, got, want)
		}
		h.Call("Collect")
		g.Call(linker.Dispatch, 1, 0.125)
	}
	if g.Call("Elapsed").Float() != 0.25 || g.Call("Count").Int() != 1 {
		t.Fatal("unexpected replay or delta")
	}
	g.Call(linker.Close)
}
