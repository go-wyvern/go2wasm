// Package engine instantiates Wasm modules using a pure Go interpreter.
package engine

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"slices"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Call invokes one export and releases the instance on return.
func Call(ctx context.Context, out io.Writer, module []byte, name string, args ...uint64) ([]uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rt := NewRuntime(ctx)
	defer rt.Close(ctx)
	mod, err := rt.InstantiateWithConfig(ctx, module, wazero.NewModuleConfig().WithStartFunctions())
	if err != nil {
		return nil, err
	}
	fn, params, err := Prepare(mod, name, args)
	if err != nil {
		return nil, err
	}
	result, err := fn.Call(ctx, params...)
	if err == nil {
		err = Flush(ctx, mod, out)
	}
	return result, err
}

// NewRuntime creates an isolated, interruptible interpreter.
func NewRuntime(ctx context.Context) wazero.Runtime {
	return wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().WithCloseOnContextDone(true))
}

// Prepare reports lookup and argument errors before starting execution.
func Prepare(mod api.Module, name string, args []uint64) (api.Function, []uint64, error) {
	fn := mod.ExportedFunction(name)
	if fn == nil {
		return nil, nil, fmt.Errorf("wasm: missing export %q", name)
	}
	params := fn.Definition().ParamTypes()
	if len(params) != len(args) {
		return nil, nil, fmt.Errorf("wasm: %s expects %d arguments, got %d", name, len(params), len(args))
	}
	args = slices.Clone(args)
	for i, t := range params {
		if t == api.ValueTypeI32 || t == api.ValueTypeF32 {
			args[i] = uint64(uint32(args[i]))
		}
	}
	return fn, args, nil
}

// Flush drains the optional console slice. Only the length is reset so
// successive calls can reuse the module's own GC-managed storage.
func Flush(ctx context.Context, mod api.Module, out io.Writer) error {
	fn := mod.ExportedFunction(linker.Output)
	if fn == nil {
		return nil
	}
	result, err := fn.Call(ctx)
	if err != nil {
		return err
	}
	mem := mod.ExportedMemory("memory")
	if len(result) != 1 || mem == nil {
		return fmt.Errorf("wasm: invalid console export")
	}
	addr := uint32(result[0])
	header, ok := mem.Read(addr, 12)
	if !ok {
		return fmt.Errorf("wasm: invalid console address")
	}
	length := binary.LittleEndian.Uint32(header[4:])
	if length == 0 {
		return nil
	}
	data, ok := mem.Read(binary.LittleEndian.Uint32(header), length)
	if !ok || length > binary.LittleEndian.Uint32(header[8:]) {
		return fmt.Errorf("wasm: invalid console length")
	}
	if out != nil {
		n, err := out.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
	}
	binary.LittleEndian.PutUint32(header[4:], 0)
	return nil
}
