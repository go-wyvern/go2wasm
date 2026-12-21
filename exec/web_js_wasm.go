package exec

import (
	"errors"
	"fmt"
	"syscall/js"

	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// instantiateHost makes this binding available only during package init.
// Each host has its own Go globals, including when main runs much later.
var currentHost = js.Global().Get("Reflect").Call("get", js.Global(),
	js.Global().Get("Symbol").Call("for", "go2wasm.host"))

// NewContext binds to the running WebAssembly host. Pass a nil compiler
// when only loading precompiled guests.
func NewContext(compiler Compiler) (*Context, error) {
	if currentHost.IsUndefined() || currentHost.IsNull() {
		return nil, errors.New("exec: missing host, use instantiateHost with javascript enabled")
	}
	var hostData []byte
	if compiler != nil {
		module := js.Global().Get("WebAssembly").Get("Module")
		sections := module.Call("customSections", currentHost.Get("module"), wasm.ContractName)
		if sections.Length() != 1 {
			return nil, errors.New("exec: expected one host link section")
		}
		section := js.Global().Get("Uint8Array").New(sections.Index(0))
		contract := make([]byte, section.Length())
		js.CopyBytesToGo(contract, section)
		hostData = wasm.Encode(wasm.Module{Contract: contract})
	}
	return NewWebContext(currentHost.Get("exports"), hostData, compiler), nil
}

// NewWebContext uses the exports of an already running WebAssembly.Instance.
// The host must share this package with its guests. hostData is the matching
// type interface and may be nil when loading only precompiled guests.
// Each guest sees os.Args starting with "main.go" and its own flag.CommandLine.
// Serialize guest initialization and execution across contexts on this host.
func NewWebContext(host js.Value, hostData []byte, compiler Compiler) *Context {
	return &Context{compiler: compiler, host: hostData, entry: []byte(WebEntry), load: func(wasm []byte) (*Instance, error) {
		return loadWithCommandLine(func() (*Instance, error) { return loadWeb(host, wasm) })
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
