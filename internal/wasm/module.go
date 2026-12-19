// Package wasm encodes import-free WebAssembly modules directly in binary form.
package wasm

// Function is one Wasm function before section encoding.
type Function struct {
	Export                  string // empty for a private function
	Params, Results, Locals []byte
	Code                    Buf // instruction stream including the final end
}
