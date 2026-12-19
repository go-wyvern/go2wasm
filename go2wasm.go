// Package go2wasm compiles a subset of Go directly to WebAssembly.
package go2wasm

// Engine compiles Go source and runs Wasm. Live instances belong to the caller.
type Engine struct {
	// Packages contains selected Go files keyed by import path, then filename.
	// Dependency packages are shared within one compilation.
	Packages map[string]map[string][]byte
	// HostPath names the package exposed by CompileHost. It defaults to "host".
	HostPath string
}

// New creates an engine. Compilation does not instantiate a Wasm runtime.
func New() *Engine { return &Engine{} }
