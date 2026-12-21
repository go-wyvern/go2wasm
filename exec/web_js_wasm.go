package exec

import (
	"errors"
	"fmt"
	"syscall/js"
)

// NewWebContext uses the exports of an already running WebAssembly.Instance.
// The host must share this package with its guests. hostData is the matching
// type interface and may be nil when loading only precompiled guests.
func NewWebContext(host js.Value, hostData []byte, compiler Compiler) *Context {
	return &Context{compiler: compiler, host: hostData, entry: []byte(WebEntry), load: func(wasm []byte) (*Instance, error) {
		return loadWeb(host, wasm)
	}}
}

func loadWeb(host js.Value, wasm []byte) (result *Instance, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("WebAssembly: %v", p)
		}
	}()
	data := js.Global().Get("Uint8Array").New(len(wasm))
	js.CopyBytesToJS(data, wasm)
	web := js.Global().Get("WebAssembly")
	module := web.Get("Module").New(data)
	guest := web.Get("Instance").New(module, map[string]any{"host": host}).Get("exports")
	if guest.Get("__go2wasm_close").Type() != js.TypeFunction {
		return nil, errors.New("missing guest close export")
	}
	closeGuest := func() error { guest.Call("__go2wasm_close"); return nil }
	defer func() {
		if result == nil {
			closeGuest()
		}
	}()
	for _, key := range []string{"memory", "__indirect_function_table"} {
		if !host.Get(key).Equal(guest.Get(key)) {
			return nil, fmt.Errorf("host/guest mismatch: %s", key)
		}
	}
	if guest.Get("Go2WasmStart").Type() != js.TypeFunction {
		return nil, errors.New("missing Go2WasmStart")
	}
	entry := registerGuest(func() { guest.Call("Go2WasmStart") })
	if entry == nil {
		return nil, errors.New("guest did not register main")
	}
	return &Instance{run: func() error { entry(); return nil }, close: closeGuest}, nil
}
