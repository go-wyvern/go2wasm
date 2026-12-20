package go2wasm

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"math"
	"slices"
	"strings"
	"sync"

	"github.com/go-wyvern/go2wasm/internal/engine"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Host owns one Wasm runtime, linear memory, function table and collector.
// Only link mutually trusted code. Calls and lifecycle operations are serialized.
type Host struct {
	mu         sync.Mutex
	output     io.Writer
	rt         wazero.Runtime
	mod        api.Module
	contract   linker.Contract
	guests     map[*Guest]struct{}
	guestLimit int
	idle       instance
	activateJS func(context.Context) func()
}

// Guest is one live script. Loading identical bytes twice creates two
// independent sets of globals and callbacks in the same host.
type Guest struct {
	host *Host
	instance
}

type instance struct {
	id       [32]byte
	mod      api.Module
	compiled wazero.CompiledModule
}

// NewHost instantiates a saved host. Package initialization runs once.
func (e *Engine) NewHost(ctx context.Context, module []byte) (*Host, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c, err := linker.Read(module, linker.Host)
	if err != nil {
		return nil, err
	}
	rt := engine.NewRuntime(ctx)
	code, err := rt.CompileModule(ctx, module)
	if err != nil {
		rt.Close(ctx)
		return nil, err
	}
	cfg := wazero.NewModuleConfig().WithName(linker.Host).WithStartFunctions()
	var activateJS func(context.Context) func()
	for _, fn := range code.ImportedFunctions() {
		if from, _, _ := fn.Import(); from != wasm.JSModule {
			continue
		}
		activateJS, err = engine.InstallJS(ctx, rt)
		if err != nil {
			rt.Close(ctx)
			return nil, err
		}
		defer activateJS(ctx)()
		cfg = cfg.WithStartFunctions(wasm.ServiceStart)
		break
	}
	mod, err := rt.InstantiateModule(ctx, code, cfg)
	if err != nil {
		rt.Close(ctx)
		return nil, err
	}
	mem := mod.ExportedMemory(wasm.MemoryName)
	if mem == nil || mod.ExportedFunction(c.Symbol("attach")) == nil {
		rt.Close(ctx)
		return nil, fmt.Errorf("host ABI does not match its runtime")
	}
	if err := engine.Flush(ctx, mod, e.Output); err != nil {
		rt.Close(ctx)
		return nil, err
	}
	// A large host can own the first few groups in the registry. Detect
	// reservations after initialization so Load can reject an excess guest
	// before attach would trap and take down every live instance.
	limit := runtime.MaxGuests
	for i := range runtime.MaxGuests {
		owner, ok := mem.ReadUint32Le(uint32(runtime.RegistryBase + i*runtime.RegistryStride))
		if !ok {
			rt.Close(ctx)
			return nil, fmt.Errorf("invalid host guest registry")
		}
		if owner != runtime.HostReservation {
			break
		}
		limit--
	}
	return &Host{
		output: e.Output, activateJS: activateJS, rt: rt, mod: mod, contract: c,
		guests: make(map[*Guest]struct{}), guestLimit: limit,
	}, nil
}

// Load checks the contract and imports before any guest initializer runs.
func (h *Host) Load(ctx context.Context, module []byte) (*Guest, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.rt == nil {
		return nil, fmt.Errorf("host is closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(h.guests) >= h.guestLimit {
		return nil, fmt.Errorf("host guest limit reached (%d)", h.guestLimit)
	}
	id := sha256.Sum256(module)
	var inst instance
	if h.idle.mod != nil && h.idle.id == id {
		inst, h.idle = h.idle, instance{}
	} else {
		var err error
		inst, err = h.instantiate(ctx, module)
		if err != nil {
			return nil, err
		}
		inst.id = id
	}
	if _, err := h.invoke(ctx, inst.mod, inst.mod.ExportedFunction(linker.Open), nil); err != nil {
		return nil, err
	}
	g := &Guest{host: h, instance: inst}
	h.guests[g] = struct{}{}
	return g, nil
}

func (h *Host) instantiate(ctx context.Context, module []byte) (instance, error) {
	c, err := linker.Read(module, linker.Guest)
	if err != nil {
		return instance{}, err
	}
	if c.ID != h.contract.ID || c.Path != h.contract.Path {
		return instance{}, fmt.Errorf("guest ABI mismatch: rebuild against this host")
	}
	deferred, err := wasm.DeferStart(module)
	if err != nil {
		return instance{}, err
	}
	code, err := h.rt.CompileModule(ctx, deferred)
	if err != nil {
		return instance{}, err
	}
	if err := h.checkImports(code); err != nil {
		code.Close(ctx)
		return instance{}, err
	}
	mod, err := h.rt.InstantiateModule(ctx, code, wazero.NewModuleConfig().WithName("").WithStartFunctions())
	if err != nil {
		code.Close(ctx)
		return instance{}, err
	}
	return instance{mod: mod, compiled: code}, nil
}

func (h *Host) checkImports(code wazero.CompiledModule) error {
	attached := false
	for _, fn := range code.ImportedFunctions() {
		from, name, _ := fn.Import()
		target := h.mod.ExportedFunction(name)
		if from != linker.Host || target == nil {
			return fmt.Errorf("missing host import %s.%s", from, name)
		}
		def := target.Definition()
		if !slices.Equal(fn.ParamTypes(), def.ParamTypes()) || !slices.Equal(fn.ResultTypes(), def.ResultTypes()) {
			return fmt.Errorf("incompatible signature for host.%s", name)
		}
		if name == h.contract.Symbol("attach") {
			attached = true
		}
	}
	for _, name := range []string{linker.Open, linker.Close} {
		fn := code.ExportedFunctions()[name]
		if fn == nil || len(fn.ParamTypes())+len(fn.ResultTypes()) != 0 {
			return fmt.Errorf("invalid guest lifecycle export %s", name)
		}
	}
	if !attached || len(code.ImportedMemories()) != 1 {
		return fmt.Errorf("incomplete guest ABI")
	}
	return nil
}

// Call invokes a host export, preserving state between calls. An execution
// trap invalidates the entire shared group. Argument errors do not.
func (h *Host) Call(ctx context.Context, name string, args ...uint64) ([]uint64, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.call(ctx, h.mod, name, args)
}

// Call invokes an export with the same raw Wasm arguments as Engine.Call.
func (g *Guest) Call(ctx context.Context, name string, args ...uint64) ([]uint64, error) {
	h := g.host
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.call(ctx, g.mod, name, args)
}

func (h *Host) call(ctx context.Context, mod api.Module, name string, args []uint64) ([]uint64, error) {
	if h.rt == nil || mod == nil {
		return nil, fmt.Errorf("module is closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.HasPrefix(name, linker.Prefix) {
		return nil, fmt.Errorf("reserved runtime export %q", name)
	}
	fn, params, err := engine.Prepare(mod, name, args)
	if err != nil {
		return nil, err
	}
	return h.invoke(ctx, mod, fn, params)
}

// The executing instruction may be in a different module from the entry
// function. Interrupt the entire group on cancellation, and join the hook
// before releasing the host lock so it cannot cancel a later call.
func (h *Host) invoke(ctx context.Context, mod api.Module, fn api.Function, params []uint64) ([]uint64, error) {
	var stop func() bool
	var done chan struct{}
	if ctx.Done() != nil {
		done = make(chan struct{})
		rt := h.rt
		stop = context.AfterFunc(ctx, func() {
			rt.Close(context.Background())
			close(done)
		})
	}
	if h.activateJS != nil {
		defer h.activateJS(ctx)()
	}
	engine.SyncClock(h.mod)
	result, err := engine.Invoke(ctx, fn, params)
	exit := engine.Exit(ctx, h.mod, err)
	if exit != nil {
		// All linked modules share the console, exit record and lifetime.
		err = exit.Flush(ctx, h.mod, h.output)
		if err == nil {
			// A module that exited in its initializer cannot be loaded.
			for _, name := range fn.Definition().ExportNames() {
				if name == linker.Open {
					err = exit
				}
			}
		}
	} else if err == nil {
		err = engine.Flush(ctx, h.mod, h.output)
	}
	if err == nil && mod != nil && mod != h.mod {
		err = engine.Flush(ctx, mod, h.output)
	}
	if stop != nil && !stop() {
		<-done
		err = ctx.Err()
	}
	if err != nil && ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil || exit != nil {
		h.close(context.Background())
	}
	return result, err
}

// Close removes table entries and the guest root and invalidates the handle.
// Objects still reachable from the host or another guest survive collection.
func (g *Guest) Close(ctx context.Context) error {
	h := g.host
	h.mu.Lock()
	defer h.mu.Unlock()
	if g.mod == nil || h.rt == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := h.invoke(ctx, nil, g.mod.ExportedFunction(linker.Close), nil); err != nil {
		return err
	}
	delete(h.guests, g)
	// wazero retains table participants for the table's lifetime. Reuse
	// the most recently detached VM on identical reloads. Its next open
	// allocates fresh globals, installs new handles and runs package init.
	old := h.idle
	h.idle, g.instance = g.instance, instance{}
	if old.mod != nil {
		err := old.mod.Close(ctx)
		codeErr := old.compiled.Close(ctx)
		if err != nil {
			return err
		}
		return codeErr
	}
	return nil
}

// Close releases the host and all guests, including attached callbacks.
func (h *Host) Close(ctx context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.close(ctx)
}

func (h *Host) close(ctx context.Context) error {
	if h.rt == nil {
		return nil
	}
	err := h.rt.Close(ctx)
	// Closed handles may be retained by the caller. Drop all references
	// to compiled functions, tables and linear memory even on a trap.
	for g := range h.guests {
		g.mod = nil
		g.compiled = nil
	}
	h.guests = nil
	h.idle = instance{}
	h.rt = nil
	h.activateJS = nil
	h.mod = nil
	return err
}

// Dispatch delivers an application-defined event to the guest. Matching
// registrations run at most once. The scheduler can take additional turns
// to resume tasks communicating over channels.
func (g *Guest) Dispatch(ctx context.Context, id uint32, value float64) error {
	h := g.host
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dispatch(ctx, g.mod, id, value)
}

// Dispatch delivers an event to tasks registered by the host itself.
func (h *Host) Dispatch(ctx context.Context, id uint32, value float64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.dispatch(ctx, h.mod, id, value)
}

func (h *Host) dispatch(ctx context.Context, mod api.Module, id uint32, value float64) error {
	if h.rt == nil || mod == nil {
		return fmt.Errorf("module is closed")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fmt.Errorf("invalid event value %g", value)
	}
	fn, params, err := engine.Prepare(mod, linker.Dispatch, []uint64{uint64(id), math.Float64bits(value)})
	if err != nil {
		return err
	}
	_, err = h.invoke(ctx, mod, fn, params)
	return err
}
