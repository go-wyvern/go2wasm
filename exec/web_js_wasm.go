package exec

import (
	"errors"
	"fmt"
	"syscall/js"
	"unsafe"

	"github.com/go-wyvern/go2wasm/internal/hostview"
	wasmrt "github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// NewContext binds to the running WebAssembly host. Pass a nil compiler
// when only loading precompiled guests.
func NewContext(compiler Compiler) (*Context, error) {
	if hostview.Current.IsUndefined() || hostview.Current.IsNull() {
		return nil, errors.New("exec: missing host, use instantiateHost with javascript enabled")
	}
	var hostData []byte
	if compiler != nil {
		var err error
		hostData, err = hostview.Interface()
		if err != nil {
			return nil, err
		}

	}
	return NewWebContext(hostview.Current.Get("exports"), hostData, compiler), nil
}

// NewWebContext uses the exports of an already running WebAssembly.Instance.
// hostData is the matching type interface and may be nil when loading
// only precompiled guests.
// Each guest sees os.Args starting with "main.go" and its own flag.CommandLine.
// Serialize guest initialization and execution across contexts on this host.
func NewWebContext(host js.Value, hostData []byte, compiler Compiler) *Context {
	return &Context{compiler: compiler, host: hostData, load: func(wasm []byte) (*Instance, error) {
		return loadWithCommandLine(func() (*Instance, error) { return loadWeb(host, wasm) })
	}}
}

func loadWeb(host js.Value, code []byte) (result *Instance, err error) {
	wasmrt.EndBurst()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("WebAssembly: %v", p)
		}
	}()
	data := js.Global().Get("Uint8Array").New(len(code))
	js.CopyBytesToJS(data, code)
	web := js.Global().Get("WebAssembly")
	module := web.Get("Module").New(data)
	guest := web.Get("Instance").New(module, map[string]any{"host": host}).Get("exports")
	return NewWebInstance(host, guest)
}

// NewWebInstance wraps an already-instantiated Guest that was linked against
// host. It is useful for environments such as native mini-program runtimes
// whose WebAssembly API performs instantiation asynchronously outside Go.
// The Guest must expose the normal go2wasm close function and main handle.
func NewWebInstance(host js.Value, guest js.Value) (result *Instance, err error) {
	wasmrt.EndBurst()
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("WebAssembly: %v", p)
		}
	}()
	if guest.Get("__go2wasm_close").Type() != js.TypeFunction {
		return nil, errors.New("missing guest close export")
	}
	web := js.Global().Get("WebAssembly")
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
	global := guest.Get(wasm.GuestMain)
	if global.Type() != js.TypeObject || !global.InstanceOf(web.Get("Global")) {
		return nil, errors.New("missing guest main handle, rebuild the guest with go2wasm")
	}
	// A go2wasm named function is a tagged i32, even with 64-bit Go ints.
	// Calling it from Go lets main suspend on the caller's goroutine.
	handle := int32(global.Get("value").Int())
	if handle >= 0 || unsafe.Sizeof(handle) != unsafe.Sizeof((func())(nil)) {
		return nil, errors.New("invalid guest main handle")
	}
	entry := *(*func())(unsafe.Pointer(&handle))
	return &Instance{run: func() error { entry(); return nil }, close: closeGuest}, nil
}
