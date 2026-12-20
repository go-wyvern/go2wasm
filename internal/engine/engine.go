// Package engine instantiates Wasm modules using wazero.
package engine

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Call invokes one export and releases the instance on return.
func Call(ctx context.Context, out io.Writer, module []byte, name string, args ...uint64) ([]uint64, error) {
	return CallWithRoot(ctx, out, "", module, name, args...)
}

// CallWithRoot provisions only the services actually imported by the
// module. Compiled bytes never confer filesystem access on their own.
func CallWithRoot(ctx context.Context, out io.Writer, root string, module []byte, name string, args ...uint64) ([]uint64, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rt := NewRuntime(ctx)
	defer rt.Close(ctx)
	code, err := rt.CompileModule(ctx, module)
	if err != nil {
		return nil, err
	}
	defer code.Close(ctx)
	var js, fs bool
	for _, fn := range code.ImportedFunctions() {
		mod, _, _ := fn.Import()
		switch mod {
		case wasm.JSModule:
			js = true
		case wasm.FSModule:
			fs = true
		}
	}
	if fs {
		if root == "" {
			return nil, fmt.Errorf("module requires a read-only GOROOT mount")
		}
		mount, err := MountGOROOT(ctx, rt, root)
		if err != nil {
			return nil, err
		}
		defer mount.Close()
	}
	cfg := wazero.NewModuleConfig().WithStartFunctions()
	if js {
		cleanup, err := InstallJS(ctx, rt)
		if err != nil {
			return nil, err
		}
		defer cleanup()
		cfg = cfg.WithStartFunctions(wasm.JSStart)
	}
	mod, err := rt.InstantiateModule(ctx, code, cfg)
	if err != nil {
		return nil, err
	}
	fn, params, err := Prepare(mod, name, args)
	if err != nil {
		return nil, err
	}
	SyncClock(mod)
	result, err := Invoke(ctx, fn, params)
	if exit := Exit(ctx, mod, err); exit != nil {
		return nil, exit.Flush(ctx, mod, out)
	}
	if err == nil {
		err = Flush(ctx, mod, out)
	}
	return result, err
}

// SyncClock samples the wall clock only at SDK boundaries. A timer may
// have advanced virtual time farther. Never wind the shared clock back.
func SyncClock(mod api.Module) {
	if mem := mod.ExportedMemory("memory"); mem != nil {
		if data, ok := mem.Read(228, 12); ok && binary.LittleEndian.Uint32(data) == 0x54494d45 {
			now := uint64(time.Now().UnixNano())
			if binary.LittleEndian.Uint64(data[4:]) < now {
				binary.LittleEndian.PutUint64(data[4:], now)
			}
		}
	}
}

// ExitError carries os.Exit's signed wasm32 status without terminating the
// embedding process. Callers can use errors.As with interface{ ExitCode() int }.
type ExitError struct{ code int }

func (e *ExitError) ExitCode() int { return e.code }
func (e *ExitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// Exit recognizes the two reserved words written by the bundled os.Exit
// immediately before its trap. Ordinary traps and cancellation pass through.
func Exit(ctx context.Context, mod api.Module, err error) *ExitError {
	if err == nil || ctx.Err() != nil || mod == nil || mod.IsClosed() {
		return nil
	}
	mem := mod.ExportedMemory("memory")
	if mem == nil {
		return nil
	}
	record, ok := mem.Read(248, 8)
	if !ok || binary.LittleEndian.Uint32(record) != 0x45584954 {
		return nil
	}
	return &ExitError{int(int32(binary.LittleEndian.Uint32(record[4:])))}
}

func (e *ExitError) Flush(ctx context.Context, mod api.Module, out io.Writer) error {
	if err := Flush(ctx, mod, out); err != nil {
		return err
	}
	if e.code == 0 {
		return nil
	}
	return e
}

// NewRuntime creates an isolated, interruptible engine. Let wazero use its
// native backend on supported targets and the interpreter elsewhere.
func NewRuntime(ctx context.Context) wazero.Runtime {
	return wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfig().WithCloseOnContextDone(true))
}

// Invoke canonicalizes 32-bit results. Some native ABIs only write the
// low half of a result slot, leaving bits of a previous argument above it.
func Invoke(ctx context.Context, fn api.Function, params []uint64) ([]uint64, error) {
	values, err := fn.Call(ctx, params...)
	if err == nil {
		for i, t := range fn.Definition().ResultTypes() {
			if t == api.ValueTypeI32 || t == api.ValueTypeF32 {
				values[i] = uint64(uint32(values[i]))
			}
		}
	}
	return values, err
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
