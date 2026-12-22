// Package engine instantiates Wasm modules using wazero.
package engine

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// CompileModule creates a runtime and translates the first module. The caller
// owns the returned runtime even on failure. No user code runs here.
func CompileModule(ctx context.Context, module []byte) (wazero.Runtime, wazero.CompiledModule, error) {
	rt := NewRuntime(ctx)
	code, err := rt.CompileModule(ctx, module)
	// A valid Wasm function can exceed wazero's native branch displacement
	// limit on arm64. Retry that translation failure with the portable Wasm
	// engine, before installing services or running any user code.
	if err != nil && strings.Contains(err.Error(), "ssa->machine code: function size exceeds the limit:") && ctx.Err() == nil {
		rt.Close(ctx)
		rt = wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().WithCloseOnContextDone(true))
		code, err = rt.CompileModule(ctx, module)
	}
	return rt, code, err
}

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
	rt, code, err := CompileModule(ctx, module)
	defer rt.Close(ctx)
	if err != nil {
		return nil, err
	}
	defer code.Close(ctx)
	for _, fn := range code.ImportedFunctions() {
		if mod, _, _ := fn.Import(); mod != wasm.FSModule {
			continue
		}
		if root == "" {
			return nil, fmt.Errorf("module requires a read-only GOROOT mount")
		}
		mount, err := MountGOROOT(ctx, rt, root)
		if err != nil {
			return nil, err
		}
		defer mount.Close()
		break
	}
	cfg, activate, err := InstallServices(ctx, rt, code, wazero.NewModuleConfig().WithStartFunctions())
	if err != nil {
		return nil, err
	}
	if activate != nil {
		defer activate(ctx)()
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

// InstallServices binds the JS and entropy imports shared by hosts and
// standalone modules. Both need access to exported memory during package
// initialization, so request exactly one start after instantiation.
func InstallServices(ctx context.Context, rt wazero.Runtime, code wazero.CompiledModule, cfg wazero.ModuleConfig) (wazero.ModuleConfig, func(context.Context) func(), error) {
	var js, random, clock bool
	for _, fn := range code.ImportedFunctions() {
		mod, _, _ := fn.Import()
		switch mod {
		case wasm.JSModule:
			js = true
		case wasm.RandomModule:
			random = true
		case wasm.ClockModule:
			clock = true
		}
	}
	if clock {
		if _, err := rt.NewHostModuleBuilder(wasm.ClockModule).NewFunctionBuilder().
			WithFunc(func() int64 { return time.Now().UnixNano() }).Export("now").Instantiate(ctx); err != nil {
			return nil, nil, err
		}
	}
	if random {
		if _, err := rt.NewHostModuleBuilder(wasm.RandomModule).NewFunctionBuilder().
			WithFunc(fillRandom).Export("fill").Instantiate(ctx); err != nil {
			return nil, nil, err
		}
	}
	var activate func(context.Context) func()
	if js {
		var err error
		activate, err = InstallJS(ctx, rt)
		if err != nil {
			return nil, nil, err
		}
	}
	if js || random {
		cfg = cfg.WithStartFunctions(wasm.ServiceStart)
	}
	return cfg, activate, nil
}

// fillRandom writes directly into the calling module's memory. Keep large
// requests interruptible, and trap on failure rather than return partial data.
func fillRandom(ctx context.Context, mod api.Module, ptr, n uint32) {
	mem := mod.ExportedMemory(wasm.MemoryName)
	if mem == nil {
		panic("crypto/rand: missing memory")
	}
	b, ok := mem.Read(ptr, n)
	if !ok {
		panic("crypto/rand: memory out of bounds")
	}
	for len(b) > 0 {
		if err := ctx.Err(); err != nil {
			panic(err)
		}
		size := min(len(b), 65536)
		if got, err := rand.Read(b[:size]); err != nil || got != size {
			panic("crypto/rand: incomplete random read")
		}
		b = b[size:]
	}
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
	word := uint32(4)
	if bits := mod.ExportedFunction(linker.IntBits); bits != nil {
		v, err := bits.Call(ctx)
		if err != nil {
			return err
		}
		if len(v) != 1 || v[0] != 64 {
			return fmt.Errorf("wasm: invalid integer model")
		}
		word = 8
	}
	header, ok := mem.Read(addr, 3*word)
	if !ok {
		return fmt.Errorf("wasm: invalid console address")
	}
	length := binary.LittleEndian.Uint32(header[word:])
	if length == 0 {
		return nil
	}
	data, ok := mem.Read(binary.LittleEndian.Uint32(header), length)
	if !ok || length > binary.LittleEndian.Uint32(header[2*word:]) {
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
	binary.LittleEndian.PutUint32(header[word:], 0)
	return nil
}
