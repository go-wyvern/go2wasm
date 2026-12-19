// Package go2wasm compiles a scalar subset of Go directly to WebAssembly.
package go2wasm

// Engine compiles Go source and runs standalone Wasm. It retains no module state.
type Engine struct{}

// New creates an engine. Compilation does not instantiate a Wasm runtime.
func New() *Engine { return &Engine{} }
