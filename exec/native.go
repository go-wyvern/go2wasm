//go:build !js || !wasm

package exec

import (
	"context"

	"github.com/go-wyvern/go2wasm"
)

// NewContext runs programs on an existing host. module is the host binary
// or its type interface. ctx governs guest loading and execution.
func NewContext(ctx context.Context, host *go2wasm.Host, module []byte, compiler Compiler) *Context {
	return NewContextWithEntry(ctx, host, module, compiler, "main", nil)
}

// NewContextWithEntry adds the given source to compiled guests and invokes
// its exported entry point instead of main. Precompiled modules supply the
// same export themselves. The source must remain unchanged during use.
func NewContextWithEntry(ctx context.Context, host *go2wasm.Host, module []byte, compiler Compiler, entry string, src []byte) *Context {
	return &Context{compiler: compiler, host: module, entry: src, load: func(wasm []byte) (*Interp, error) {
		g, err := host.Load(ctx, wasm)
		if err != nil {
			return nil, err
		}
		return &Interp{
			run:   func() error { _, err := g.Call(ctx, entry); return err },
			close: func() error { return g.Close(context.Background()) },
		}, nil
	}}
}
