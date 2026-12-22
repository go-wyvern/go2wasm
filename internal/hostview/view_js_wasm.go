// Package hostview binds the compiler to its own running WebAssembly module.
package hostview

import (
	"errors"
	"syscall/js"

	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// The loader publishes the binding only during package initialization.
var Current = js.Global().Get("Reflect").Call("get", js.Global(),
	js.Global().Get("Symbol").Call("for", "go2wasm.host"))

var api []byte

// Interface is the read-only interface of this instance. There can be
// multiple contexts for the same host.
func Interface() ([]byte, error) {
	if api == nil {
		module := js.Global().Get("WebAssembly").Get("Module")
		sections := module.Call("customSections", Current.Get("module"), wasm.ContractName)
		if sections.Length() != 1 {
			return nil, errors.New("exec: expected one host link section")
		}
		section := js.Global().Get("Uint8Array").New(sections.Index(0))
		contract := make([]byte, section.Length())
		js.CopyBytesToGo(contract, section)
		api = wasm.Encode(wasm.Module{Contract: contract})
	}
	return api, nil
}

// Only the read-only interface issued by this instance can use the loader's
// already parsed manifest. Never select it by ID for caller-supplied bytes.
func Matches(data []byte) bool {
	return len(data) > 0 && len(data) == len(api) && &data[0] == &api[0]
}
