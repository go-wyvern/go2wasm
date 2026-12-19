package main

import (
	"syscall/js"
	"testing"
)

// The Go test harness itself runs in Wasm. Hand the generated module directly
// to the JavaScript engine, without wasm_exec.js glue for the generated code.
func TestWebAssembly(t *testing.T) {
	module := compileExample(t)
	data := js.Global().Get("Uint8Array").New(len(module))
	js.CopyBytesToJS(data, module)
	api := js.Global().Get("WebAssembly")
	if !api.Call("validate", data).Bool() {
		t.Fatal("engine rejected generated WebAssembly")
	}
	ctor := api.Get("Module")
	compiled := ctor.New(data)
	if ctor.Call("imports", compiled).Length() != 0 {
		t.Fatal("unexpected imports")
	}
	exports := api.Get("Instance").New(compiled).Get("exports")
	exports.Call("main")
	checkExports(t, module, func(name string, n int32) int32 {
		return int32(exports.Call(name, n).Int())
	})
}
