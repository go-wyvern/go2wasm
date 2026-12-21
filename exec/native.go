//go:build !js || !wasm

package exec

import (
	"context"

	"github.com/go-wyvern/go2wasm"
)

// NewContext runs programs on an existing host. hostData is the host binary
// or its type interface. ctx governs guest loading and execution. Cancelling
// an in-flight Wasm call closes the shared host and all its guests.
func NewContext(ctx context.Context, host *go2wasm.Host, hostData []byte, compiler Compiler) *Context {
	return NewContextWithEntry(ctx, host, hostData, compiler, "main", nil)
}

// NewContextWithEntry adds the given source to compiled guests and invokes
// its exported entry point instead of main. Precompiled modules supply the
// same export themselves. The source must remain unchanged during use.
func NewContextWithEntry(ctx context.Context, host *go2wasm.Host, hostData []byte, compiler Compiler, entry string, src []byte) *Context {
	return &Context{compiler: compiler, host: hostData, entry: src, load: func(wasm []byte) (*Instance, error) {
		g, err := host.Load(ctx, wasm)
		if err != nil {
			return nil, err
		}
		return &Instance{
			run:   func() error { _, err := g.Call(ctx, entry); return err },
			close: func() error { return g.Close(context.Background()) },
		}, nil
	}}
}
