// Package wasm encodes import-free WebAssembly modules directly in binary form.
package wasm

// Function is one Wasm function before section encoding.
type Function struct {
	Export                  string // empty for a private function
	Params, Results, Locals []byte
	Code                    Buf // instruction stream including the final end
}

// Module defines an import-free module. Functions are indexed in slice order.
// A zero MemoryPages omits linear memory entirely. Start, if present, is the
// index of a no-argument, no-result initializer run once per instance.
type Module struct {
	Functions   []Function
	MemoryPages int
	Start       *int
}

const (
	PageSize       = 64 << 10
	MaxMemoryPages = 4096 // 256 MiB for the standalone runtime
)
