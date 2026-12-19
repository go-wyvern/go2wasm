// Package engine instantiates standalone modules using a pure Go interpreter.
package engine

import (
	"context"
	"fmt"
	"slices"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Call invokes one export and releases the instance on return.
func Call(ctx context.Context, module []byte, name string, args ...uint64) ([]uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().WithCloseOnContextDone(true))
	defer rt.Close(ctx)
	mod, err := rt.InstantiateWithConfig(ctx, module, wazero.NewModuleConfig().WithStartFunctions())
	if err != nil {
		return nil, err
	}
	fn := mod.ExportedFunction(name)
	if fn == nil {
		return nil, fmt.Errorf("wasm: missing export %q", name)
	}
	params := fn.Definition().ParamTypes()
	if len(params) != len(args) {
		return nil, fmt.Errorf("wasm: %s expects %d arguments, got %d", name, len(params), len(args))
	}
	args = slices.Clone(args)
	for i, t := range params {
		if t == api.ValueTypeI32 || t == api.ValueTypeF32 {
			args[i] = uint64(uint32(args[i]))
		}
	}
	return fn.Call(ctx, args...)
}
