// Package go2wasm compiles a subset of Go directly to WebAssembly.
package go2wasm

// Engine compiles Go source and runs Wasm. Live instances belong to the caller.
type Engine struct{}

// New creates an engine. Compilation does not instantiate a Wasm runtime.
func New() *Engine { return &Engine{} }
