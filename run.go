package go2wasm

import (
	"context"

	"github.com/go-wyvern/go2wasm/internal/engine"
)

// Run instantiates a standalone Wasm module and calls its exported main.
func (e *Engine) Run(wasm []byte) error {
	_, err := e.Call(context.Background(), wasm, "main")
	return err
}

// Call invokes an export in a fresh instance. Arguments and results are raw
// Wasm bits. Values of type i32 and f32 occupy the low word of a uint64.
// On native targets, cancel ctx to interrupt a running call.
func (e *Engine) Call(ctx context.Context, module []byte, name string, args ...uint64) ([]uint64, error) {
	return engine.CallWithRoot(ctx, e.Output, e.GOROOT, module, name, args...)
}
