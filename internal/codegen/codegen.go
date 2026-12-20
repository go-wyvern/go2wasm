// Package codegen lowers Go SSA to WebAssembly instructions.
package codegen

import (
	"encoding/json"
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"sync"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

type program struct {
	promoted                  map[promotedKey]*ssa.Function
	reflectFlags              uint8
	reflectEdges              []int
	typeDirectory             int
	smallFrames               int // first fixed-size shadow frame helper in a linked host
	smallBoxes                map[*types.Basic]int
	constantBoxes             map[boxKey]int
	hostSymbols               map[*types.Package][]string
	validatedStorage          map[types.Type]int
	fieldOffsets              map[*types.Struct][]int64
	mountRoot, deferredStart  bool
	profile                   bool
	finalizerShapes           map[string]wasm.Function
	finalizerAdapters         map[string]int
	profileAddr               int
	jsSweep                   int // import index plus one, zero for programs without syscall/js
	recursive                 bool
	globalsEnd                int
	reflectList               int
	typeFactory               bool
	reflectedValues           map[types.Type]bool
	reflectCalls              map[string]reflectCall
	finalize                  *ssa.Function
	observeHeap               bool
	trace                     *traceInfo
	root                      *ssa.Package
	hostAPI                   *ssa.Package // guest-visible package, nil outside host builds
	drainExit                 *ssa.Function
	panicFn                   *ssa.Function
	deferSites                map[*ssa.Function][]*ssa.Defer
	hostPath                  string
	linkedPackages            []string
	bundleSymbols             []string
	table                     bool
	exports                   map[*ssa.Function]string
	extern                    map[string]*ssa.Function
	inits                     []*ssa.Function
	suspends                  map[*ssa.Function]bool
	spawns                    []*ssa.Go
	tasks                     map[*ssa.Go]int
	module                    *wasm.Module
	guest                     bool
	firstType                 int // first extra signature for indirect calls
	indices                   map[*ssa.Function]int
	globals                   map[*ssa.Global]int
	localTypeIDs              map[*types.TypeName]int
	helpers                   map[string]int
	intrinsics                bool
	values                    bool // needs string, map or dynamic equality helpers
	literals                  map[string]int
	literalGlobal             int
	reflection                map[string]*typeRecord
	typeInit                  wasm.Buf
	initParts                 []wasm.Buf
	staticRefs                []staticRef
	wantPointers, wantMethods bool
	stringHeaders             []int
	console                   *ssa.Global
	consoleAddr               int
	zeroBase, zeroSize        int // shared immutable zero value for aggregate constants
}

type library struct {
	functions []wasm.Function
	names     map[string]int
}

// Wasm numbers imports before definitions. The embedded runtime contains
// direct calls, so cache one lowering per import count instead of patching
// variable-length indices in its binary instruction stream.
var (
	runtimeLibrary         = runtimeCache(runtime.Sources)
	valueLibrary           = runtimeCache(runtime.ValueSources)
	hostLibrary            = runtimeCache(func() map[string][]byte { return runtime.HostSources(runtime.GroupSize) })
	standaloneTableLibrary = runtimeCache(func() map[string][]byte { return runtime.HostSources(runtime.DefaultGroupSize) })
)

func runtimeCache(sources func() map[string][]byte) func(int, int) (*library, error) {
	var byOffset sync.Map
	return func(offset, jsSweep int) (*library, error) {
		// Modules with the same import count can use different services.
		load, _ := byOffset.LoadOrStore([2]int{offset, jsSweep}, sync.OnceValues(func() (*library, error) {
			return buildRuntime(sources(), offset, jsSweep)
		}))
		return load.(func() (*library, error))()
	}
}

func buildRuntime(sources map[string][]byte, offset, jsSweep int) (*library, error) {
	pkg, err := frontend.BuildRuntime(sources)
	if err != nil {
		return nil, err
	}
	p := program{intrinsics: true, root: pkg, jsSweep: jsSweep}
	var funcs []*ssa.Function
	names := make(map[string]int)
	for _, name := range slices.Sorted(maps.Keys(pkg.Members)) {
		if fn := pkg.Func(name); fn != nil && fn.Blocks != nil && name != "init" {
			names[name] = offset + len(funcs)
			funcs = append(funcs, fn)
		}
	}
	m := wasm.Module{Imports: make([]wasm.Function, offset)}
	if err := p.emit(&m, funcs); err != nil {
		return nil, err
	}
	return &library{functions: m.Functions, names: names}, nil
}

// Lower shares the same emitter across all three build modes.
func Lower(pkg, hostAPI *ssa.Package, contract linker.Contract, mountRoot bool) (wasm.Module, error) {
	var m wasm.Module
	p := program{root: pkg, hostAPI: hostAPI, mountRoot: mountRoot, hostPath: contract.Path, table: contract.Kind != "", indices: make(map[*ssa.Function]int), globals: make(map[*ssa.Global]int), guest: contract.Kind == linker.Guest}
	if len(contract.API) > 0 && contract.API[0] == '{' {
		b, err := frontend.ReadBundle(contract.API)
		if err != nil {
			return m, err
		}
		p.linkedPackages, p.bundleSymbols = b.Paths, b.Symbols
		if p.guest {
			contract.API = ""
		}
	}
	if contract.Kind != "" {
		m.TableSize = runtime.TableSize
		m.MaxMemoryPages = contract.MaxMemoryPages
		p.reflectFlags = contract.ReflectFlags
		p.wantPointers = p.reflectFlags&reflectPointers != 0
		p.wantMethods = p.reflectFlags&reflectMethods != 0
	}
	packages := p.packages()
	// Host and guest may pass interface values to a module using reflect.
	if p.hostPath != "" || pkg.Prog.ImportedPackage("reflect") != nil {
		p.reflection = make(map[string]*typeRecord)
		p.reflectedValues = make(map[types.Type]bool)
	}
	funcs, err := p.functions(packages)
	if err != nil {
		return m, err
	}
	if contract.Kind == linker.Host {
		p.reflectFlags = p.hostReflection(funcs)
		contract = contract.WithReflection(p.reflectFlags)
	}
	if contract.Kind != "" {
		m.Contract, err = json.Marshal(contract)
		if err != nil {
			return m, err
		}
	}
	if len(p.exports) == 0 && contract.Kind != linker.Host {
		return m, fmt.Errorf("package has no exported function or main entry point")
	}
	funcs, err = p.services(&m, funcs)
	if err != nil {
		return m, err
	}
	if p.hostPath == "" {
		if err := p.importFunctions(&m, wasm.ExternModule); err != nil {
			return m, err
		}
	}
	end := runtime.StaticBase
	maxBytes := abi.MaxBytes
	if contract.Kind != "" {
		maxBytes = m.MemoryLimit() * wasm.PageSize
	}
	if p.table {
		if contract.Kind == "" {
			m.TableSize = (runtime.MaxGuests + 1) * runtime.DefaultGroupSize
		}
		end += runtime.RegistryBytes
		p.findSuspensions(funcs)
	}
	if p.guest {
		end = runtime.QueueBytes
	}
	memory := p.table || p.profile
	var emptyGlobals, rawGlobals []*ssa.Global
	for _, unit := range packages {
		for _, dep := range unit.Pkg.Imports() {
			if dep.Path() == "runtime" {
				memory = true
			}
		}
		for _, name := range slices.Sorted(maps.Keys(unit.Members)) {
			v, ok := unit.Members[name].(*ssa.Global)
			if !ok {
				continue
			}
			size, err := p.storageSize(v.Type().Underlying().(*types.Pointer).Elem())
			if err != nil {
				return m, fmt.Errorf("%s: %s: %w", pkg.Prog.Fset.Position(v.Pos()), name, err)
			}
			if size > maxBytes-end-runtime.ShadowBytes {
				return m, fmt.Errorf("static data exceeds linear memory limit")
			}
			if unit.Pkg.Path() == "reflect" && name == "knownTypes" && p.typeFactory {
				p.reflectList = end
			}
			if unit.Pkg.Path() == frontend.ConsolePath && name == "buf" {
				p.console = v
				p.consoleAddr = end
			}
			memory = true
			if size == 0 {
				emptyGlobals = append(emptyGlobals, v)
				continue
			}
			if pointerFree(v.Type().Underlying().(*types.Pointer).Elem()) {
				rawGlobals = append(rawGlobals, v)
				continue
			}
			p.globals[v] = end
			end += (size + 7) &^ 7
		}
	}
	// A host without print can still invoke a callback that prints.
	// Reserve a slice header in its traced static region for the group.
	if contract.Kind == linker.Host && p.console == nil {
		p.consoleAddr = end
		end += 16
	}
	for _, fn := range funcs {
		if p.needsMemory(fn) {
			memory = true
		}
		if p.values {
			break
		}
	}
	if memory {
		if m.TableSize != 0 {
			if err := p.link(&m, contract); err != nil {
				return m, err
			}
		} else {
			library := runtimeLibrary
			if p.values {
				library = valueLibrary
			}
			lib, err := library(len(m.Imports), p.jsSweep)
			if err != nil {
				return m, fmt.Errorf("compile standalone runtime: %w", err)
			}
			m.Functions = append(m.Functions, lib.functions...)
			p.helpers = lib.names
		}
		// Partition globals by pointer content so bulk static data does
		// not conservatively pin allocations or dominate scan time.
		p.globalsEnd = end
		if p.jsSweep != 0 {
			end += runtime.JSMarkBytes
		}
		// Sample records contain encoded PCs and counters, never GC roots.
		if p.profile {
			p.profileAddr = end
			end += runtime.ProfileBytes
		}
		for _, g := range rawGlobals {
			size := abi.Size(g.Type().Underlying().(*types.Pointer).Elem())
			if size > maxBytes-end-runtime.ShadowBytes {
				return m, fmt.Errorf("static data exceeds linear memory limit")
			}
			p.globals[g] = end
			end += (size + 7) &^ 7
		}
		p.zeroBase = end
		// Go uses one aligned, non-nil address for empty globals and new(T)
		// when T occupies no storage. The immutable zero region suffices.
		for _, g := range emptyGlobals {
			p.globals[g] = p.zeroBase
			p.zeroSize = 1
		}
	}
	if err := p.emit(&m, funcs); err != nil {
		return wasm.Module{}, err
	}
	p.prepareTypeDirectory()
	if memory || len(p.inits) > 0 {
		end += (p.zeroSize + 7) &^ 7
		end += len(m.Data)
		if end > maxBytes-p.shadowBytes() {
			return wasm.Module{}, fmt.Errorf("static data exceeds linear memory limit")
		}
		p.start(&m, end, memory)
	}
	return m, nil
}

func serviceFunc(f *ssa.Function, path, name string) bool {
	return f.Pkg != nil && f.Pkg.Pkg.Path() == path && f.Name() == name && f.Signature.Recv() == nil
}

// Replace reachable private service stubs by typed Wasm imports. The
// ordinary offline runtime keeps its real fallback bodies and zero imports.
func (p *program) services(m *wasm.Module, funcs []*ssa.Function) ([]*ssa.Function, error) {
	defined := funcs[:0]
	for _, fn := range funcs {
		var module, name string
		switch {
		case serviceFunc(fn, "syscall/js", "hostCall"):
			module, name = wasm.JSModule, "call"
			p.deferredStart = true
		case serviceFunc(fn, "crypto/internal/sysrand", "hostRandom"):
			module, name = wasm.RandomModule, "fill"
			p.deferredStart = true
		case p.mountRoot && serviceFunc(fn, "os", "hostFS"):
			module, name = wasm.FSModule, "read"
		default:
			defined = append(defined, fn)
			continue
		}
		// Guests import exclusively from their application host. Only the
		// owner of memory can bind external services before initialization.
		if p.guest {
			return nil, fmt.Errorf("%s requires a standalone or host module", fn.Pkg.Pkg.Path())
		}
		if p.hostPath != "" && module == wasm.FSModule {
			return nil, fmt.Errorf("%s requires a standalone module", fn.Pkg.Pkg.Path())
		}
		f, err := p.signature(fn.Signature)
		if err != nil {
			return nil, err
		}
		f.Module, f.Export = module, name
		p.indices[fn] = len(m.Imports)
		m.Imports = append(m.Imports, f)
		if module == wasm.JSModule {
			m.Imports = append(m.Imports, wasm.Function{Module: module, Export: "sweep", Params: []byte{wasm.I32}})
			p.jsSweep = len(m.Imports)
			m.Imports = append(m.Imports, wasm.Function{Module: module, Export: "traceGC", Params: []byte{wasm.I32}})
		}
	}
	return defined, nil
}

func isExport(fn *ssa.Function) bool {
	return token.IsExported(fn.Name()) || (fn.Name() == "main" && fn.Pkg.Pkg.Name() == "main")
}

// A map or string operation always has an operand or a result of that
// type. Comparing an array or struct can also need the contained types.
func needsValues(t types.Type) bool {
	switch u := t.Underlying().(type) {
	case *types.Map, *types.Interface:
		return true
	case *types.Array:
		return needsValues(u.Elem())
	case *types.Struct:
		for i := range u.NumFields() {
			if needsValues(u.Field(i).Type()) {
				return true
			}
		}
	}
	return isString(t)
}

func (p *program) needsMemory(fn *ssa.Function) bool {
	memory := false
	check := func(t types.Type) {
		if reference(t) || isFunc(t) {
			memory = true
			p.values = p.values || needsValues(t)
		}
	}
	for _, param := range fn.Params {
		check(param.Type())
	}
	results := fn.Signature.Results()
	for i := 0; i < results.Len(); i++ {
		check(results.At(i).Type())
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if v, ok := inst.(ssa.Value); ok {
				check(v.Type())
			}
			var ops [6]*ssa.Value
			for _, operand := range inst.Operands(ops[:0]) {
				if *operand != nil {
					check((*operand).Type())
				}
			}
		}
	}
	return memory
}

func (p *program) emit(m *wasm.Module, funcs []*ssa.Function) error {
	p.module = m
	// Only a linked host amortizes these helpers across multiple guests.
	// Keep standalone and guest binaries on the compact runtime call.
	if !p.guest && p.hostPath != "" {
		p.smallFrames = len(m.Imports) + len(m.Functions)
		for size := 4; size <= smallFrameLimit; size += 4 {
			e := emitter{}
			e.Results = []byte{wasm.I32}
			e.Locals = []byte{wasm.I32}
			e.smallFrame(size)
			e.local(wasm.LocalGet, 0)
			e.Code.Op(wasm.End)
			m.Functions = append(m.Functions, e.Function)
		}
	}
	funcs = p.prepareTrace(funcs)
	if p.reflection != nil {
		if err := p.prepareNumericBoxes(funcs); err != nil {
			return err
		}
	}
	for _, fn := range p.extern {
		// A traced entry point may use a wrapper instead of re-exporting main.
		m.Imports[p.indices[fn]].ReExport = p.exports[fn] != ""
	}
	if p.indices == nil {
		p.indices = make(map[*ssa.Function]int)
	}
	first := len(m.Imports) + len(m.Functions)
	// Linked modules append a start function, guests also append close.
	p.firstType = first + len(funcs) + len(p.spawns) + 1
	if m.TableSize != 0 {
		p.firstType++ // event dispatch
	}
	if p.consoleAddr != 0 {
		p.firstType++ // console accessor
	}
	if p.guest {
		p.firstType++
	}
	p.firstType += len(p.finalizerShapes)
	if err := p.prepareReflectCalls(funcs); err != nil {
		return err
	}
	p.prepareFinalizers()
	first = len(m.Imports) + len(m.Functions)
	for i, fn := range funcs {
		p.indices[fn] = first + i
	}
	p.tasks = make(map[*ssa.Go]int, len(p.spawns))
	for i, call := range p.spawns {
		p.tasks[call] = first + len(funcs) + i
	}
	if p.hostPath != "" && !p.guest {
		byName := make(map[string]int)
		for fn, n := range p.exports {
			if _, exists := byName[n]; exists {
				return fmt.Errorf("duplicate host export %q", n)
			}
			byName[n] = p.indices[fn]
		}
		// The table prefix must match the synthetic package seen by guests.
		// Application entry points never shift guest-visible callback slots.
		for _, name := range p.publicSymbols(p.hostAPI.Pkg) {
			if len(m.Declared) >= runtime.TableSize-runtime.GroupSize-1 {
				return fmt.Errorf("host exports exceed %d function slots", runtime.TableSize-runtime.GroupSize-1)
			}
			idx, ok := byName[name]
			if !ok {
				return fmt.Errorf("missing host method %s", name)
			}
			m.Declared = append(m.Declared, idx)
		}
	}
	for _, fn := range funcs {
		// Allocate from the function's SSA size once. Instruction emission
		// still grows these buffers for calls and complex control flow.
		n := len(fn.Params) + len(fn.FreeVars)
		for _, block := range fn.Blocks {
			n += len(block.Instrs)
		}
		e := emitter{program: p, locals: make(map[ssa.Value]int, n), tuples: make(map[ssa.Value][]int), roots: make(map[int]int, n/3)}
		e.Locals = make([]byte, 0, n)
		e.Code = make(wasm.Buf, 0, 24*n)
		e.Export = p.exports[fn]
		if p.mountRoot && serviceFunc(fn, "runtime", "hasGOROOT") {
			e.Results = []byte{wasm.I32}
			e.i32(1)
			e.Code.Op(wasm.End)
		} else if err := e.function(fn); err != nil {
			return fmt.Errorf("%s: %s: %w", fn.Prog.Fset.Position(fn.Pos()), fn.Name(), err)
		}
		m.Functions = append(m.Functions, e.Function)
	}
	for _, call := range p.spawns {
		e := emitter{program: p, locals: make(map[ssa.Value]int)}
		if err := e.taskEntry(call); err != nil {
			return fmt.Errorf("%s: go: %w", call.Parent().Prog.Fset.Position(call.Pos()), err)
		}
		m.Functions = append(m.Functions, e.Function)
	}
	return nil
}
