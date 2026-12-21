// Package go2wasm compiles a subset of Go directly to WebAssembly.
package go2wasm

import "io"

// Engine compiles Go source and runs Wasm. Live instances belong to the caller.
type Engine struct {
	IntBits int

	// WallClock makes time.Now sample the system clock during Wasm execution.
	// It adds an optional go2wasm.clock service import; the default uses the
	// shared virtual clock and retains import-free standalone execution.
	WallClock bool

	// MaxMemoryPages overrides the maximum linear memory in 64 KiB pages.
	// Zero uses the mode's default. Guests inherit their host's maximum.
	MaxMemoryPages int

	// GOROOT optionally maps a trusted directory read-only at /goroot.
	// Set it for both standalone compilation and execution. The generated
	// module contains neither the host path nor the directory contents.
	GOROOT string
	// Output receives buffered print and fmt output after successful calls.
	// A nil writer discards it. NewHost captures the writer at creation.
	Output io.Writer
	// Packages contains selected Go files keyed by import path, then filename.
	// Dependency packages are shared within one compilation.
	Packages map[string]map[string][]byte
	// HostPath names the package exposed by CompileHost. It defaults to "host".
	HostPath string
	// PortableGuestArgs accepts generated code targeting wider words. Only
	// signed integer literals in guest calls are adapted: preserve them as
	// int64 for empty interfaces and saturate arguments of type int to the
	// wasm32 range. The default rejects overflows using ordinary Go rules.
	PortableGuestArgs bool
}

// New creates an engine. Compilation does not instantiate a Wasm runtime.
func New() *Engine { return &Engine{} }
