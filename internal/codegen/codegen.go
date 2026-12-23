// Package codegen lowers Go SSA to WebAssembly instructions.
package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

type program struct {
	prepared    *preparedHost
	layout      abi.Model
	wallClock   bool
	clockImport int // system clock import index plus one

	guestEnter, guestPanic    int // private helpers shared by larger guests
	smallFrames               int // first fixed-size shadow frame helper in a linked host
	invokeAdapters            map[string]int
	smallBoxes                map[*types.Basic]int
	constantBoxes             map[boxKey]int
	wrapperBoxes              map[*typeRecord]int
	literalLimit              int
	hostSymbols               map[*types.Package][]string
	methodValues              map[string]*ssa.Function
	selectedMethods           map[*types.Selection]*ssa.Function
	interfaceMethodSets       map[methodReceiver]*dispatchSet
	embeddings                map[*types.Named][]*embeddedMethods
	genericReceivers          map[string]bool
	sharedConcreteTypes       []types.Type
	receiverPaths             map[string]int
	receiverSelections        map[*types.Selection]int
	validatedStorage          map[types.Type]int
	concreteTypes             map[types.Type]bool
	referencedLayouts         map[types.Type]bool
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
	reflectHead               int // last host type in the prelinked knownTypes list
	typeFactory               bool
	reflectedValues           map[types.Type]bool
	boxSites                  map[*ssa.Function][]*ssa.MakeInterface
	reflectCalls              map[string]reflectCall
	sharedReflectCalls        map[string]linker.ReflectCall
	sharedSuspends            map[string]bool
	typeMetadata              int
	sharedRuntimeFunctions    []string
	runtimeFunctions          []string
	finalize                  *ssa.Function
	observeHeap               bool
	trace                     *traceInfo
	root                      *ssa.Package
	hostAPI                   *ssa.Package // guest-visible package, nil outside host builds
	drainExit                 *ssa.Function
	panicFn                   *ssa.Function
	deferSites                map[*ssa.Function][]*ssa.Defer
	hostPath                  string
	sharedPaths               []string
	sharedSet                 map[string]bool
	hostCallbacks             []string
	lookupSymbol              func(string) (int, bool)
	importedMethods           map[*types.Func]*ssa.Function
	sharedTypes               map[string]linker.Type
	lookupType                func(string) (linker.Type, bool)
	lookupSuspend             func(string) (bool, bool)
	table                     bool
	exports                   map[*ssa.Function]string
	extern                    map[string]*ssa.Function
	externAliases             map[*ssa.Function]string
	inits                     []*ssa.Function
	suspends                  map[*ssa.Function]bool
	spawns                    []*ssa.Go
	tasks                     map[*ssa.Go]int
	module                    *wasm.Module
	guest                     bool
	firstType                 int // first extra signature for indirect calls
	indices                   map[*ssa.Function]int
	resultCells               map[*ssa.Function]*resultCellPlan
	resultCellOrder           []*ssa.Function
	globals                   map[*ssa.Global]int
	externalGlobals           map[*ssa.Global]int // host address accessors used by a guest
	localTypeIDs              map[*types.TypeName]int
	typeKeys                  map[types.Type]typeKey
	helpers                   map[string]int
	intrinsics                bool
	values                    bool // needs string, map or dynamic equality helpers
	literals                  map[string]int
	stringOffsets             map[string]int
	literalGlobal             int
	reflection                map[string]*typeRecord
	reflectMethods            map[string]int // interned immutable rtype method arrays
	reflectionCopies          []reflectionCopy
	reflectionCopyTable       int
	hostMethodRecords         map[*types.Named]*methodRecords
	methodRecordKeys          map[*types.Func]string
	recentReceivers           [2]embeddedReceiver
	ancestorSelections        map[*types.Selection]*sharedAncestor
	descriptorCopies          []descriptorCopy
	descriptorCopyTable       int
	typeInit                  wasm.Buf
	metadataTables            []metadataTable
	metadataRefs              []metadataRef
	packedLiterals            []byte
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
	wideRuntimeLibrary    = runtimeCache(func() map[string][]byte { return runtime.WithIntBits(runtime.Sources(), 64) })
	wideValueLibrary      = runtimeCache(func() map[string][]byte { return runtime.WithIntBits(runtime.ValueSources(), 64) })
	wideHostLibrary       = runtimeCache(func() map[string][]byte { return runtime.WithIntBits(runtime.HostSources(runtime.GroupSize), 64) })
	wideStandaloneLibrary = runtimeCache(func() map[string][]byte {
		return runtime.WithIntBits(runtime.HostSources(runtime.DefaultGroupSize), 64)
	})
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
	model := abi.Model{}
	if bytes.Contains(sources["strings.go"], []byte("uint64(i)")) {
		model.IntBits = 64
	}
	if bytes.Contains(sources["values.go"], []byte("valueIntBytes = 8")) {
		model.IntBits = 64
	}
	if bytes.Contains(sources["strings.go"], []byte("uint64(i)")) {
		model.IntBits = 64
	}
	p := program{layout: model, intrinsics: true, root: pkg, jsSweep: jsSweep}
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
	return LowerModel(pkg, hostAPI, contract, mountRoot, abi.Model{})
}
func LowerModel(pkg, hostAPI *ssa.Package, contract linker.Contract, mountRoot bool, model abi.Model, clock ...bool) (wasm.Module, error) {
	return lowerModel(pkg, hostAPI, contract, mountRoot, model, nil, clock...)
}

func linkPayload(payload linker.Contract) ([]byte, error) {
	if payload.Kind == linker.Guest {
		payload.Paths, payload.Symbols, payload.Types, payload.ReflectCalls, payload.Suspends = nil, nil, nil, nil, nil
		payload.RuntimeFunctions = nil
	}
	return json.Marshal(payload)
}

func lowerModel(pkg, hostAPI *ssa.Package, contract linker.Contract, mountRoot bool, model abi.Model, prepared *preparedHost, clock ...bool) (wasm.Module, error) {
	m := wasm.Module{MaxMemoryPages: contract.MaxMemoryPages}
	p := program{layout: model, root: pkg, hostAPI: hostAPI, mountRoot: mountRoot, hostPath: contract.Path, table: contract.Kind != "", indices: make(map[*ssa.Function]int), globals: make(map[*ssa.Global]int), guest: contract.Kind == linker.Guest}
	p.sharedPaths, p.hostCallbacks = contract.Paths, contract.Symbols
	if prepared != nil {
		p.prepared = prepared
		p.sharedSet = prepared.sharedSet
		p.hostMethodRecords = maps.Clone(prepared.hostMethodRecords)
	}
	p.lookupSymbol = contract.LookupSymbol
	p.sharedTypes = contract.Types
	p.lookupType, p.lookupSuspend = contract.LookupType, contract.LookupSuspend
	p.sharedReflectCalls = contract.ReflectCalls
	p.sharedSuspends = contract.Suspends
	p.typeMetadata = contract.TypeMetadata
	p.sharedRuntimeFunctions = contract.RuntimeFunctions
	// Either linked module may reflect values originating in the other one.
	// Emit callable method signatures even when this module's source never
	// imports reflect; names alone would yield invalid zero method values.
	if contract.Kind != "" {
		p.wantMethods = true
	}
	if contract.Kind != "" {
		m.TableSize = runtime.TableSize
	}
	p.wallClock = contract.WallClock || len(clock) != 0 && clock[0]
	packages := p.packages()
	// Host and guest may pass interface values to a module using reflect.
	if p.hostPath != "" || pkg.Prog.ImportedPackage("reflect") != nil {
		p.reflection = make(map[string]*typeRecord)
		p.reflectedValues = make(map[types.Type]bool)
		p.boxSites = make(map[*ssa.Function][]*ssa.MakeInterface)
	}
	funcs, err := p.functions(packages)
	if err != nil {
		return m, err
	}
	instances, err := p.linkGenericInstances(funcs)
	if err != nil {
		return m, err
	}
	if contract.Kind == linker.Host && len(p.sharedPaths) != 0 {
		symbols := slices.Concat(contract.Symbols, instances)
		slices.Sort(symbols)
		roots := contract.Roots
		contract = linker.NewHostPackages(contract.Path, contract.Packages, slices.Compact(symbols)).WithMaxMemoryPages(contract.MaxMemoryPages).WithSymbolEncoding(contract.SymbolEncoding).WithIntBits(model.IntBits).WithWallClock(p.wallClock).WithTypeMetadata(contract.TypeMetadata).WithRuntimeFunctions(p.runtimeFunctions)
		contract.Roots = roots
		p.hostCallbacks = contract.Symbols
	}
	if contract.Kind == linker.Host && len(p.sharedPaths) == 0 {
		contract = contract.WithIntBits(model.IntBits).WithWallClock(p.wallClock)
	}
	if prepared != nil {
		m.Contract, err = prepared.payload, prepared.err
	} else if contract.Kind != "" {
		m.Contract, err = linkPayload(contract)
	}
	if err != nil {
		return m, err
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
		maxBytes = contract.MemoryLimitPages() * wasm.PageSize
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
	// The runtime is excluded from package initialization. Its diagnostic
	// scratch data is zero-initialized and belongs to the calling module.
	for _, fn := range funcs {
		if serviceFunc(fn, "runtime", "Stack") {
			packages = append(packages, fn.Pkg)
			break
		}
	}
	for _, unit := range packages {
		for _, dep := range unit.Pkg.Imports() {
			if dep.Path() == "runtime" {
				memory = true
			}
		}
		for _, name := range slices.Sorted(maps.Keys(unit.Members)) {
			v, ok := unit.Members[name].(*ssa.Global)
			if !ok || (unit.Pkg.Path() == "runtime" && name == "MemProfileRate") {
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
			if p.layout.Wide() {
				library = wideRuntimeLibrary
			}
			if p.values {
				library = valueLibrary
				if p.layout.Wide() {
					library = wideValueLibrary
				}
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
			size := p.layout.Size(g.Type().Underlying().(*types.Pointer).Elem())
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
	reflectCalls, err := p.exportReflectCalls()
	if err != nil {
		return wasm.Module{}, err
	}
	p.prepareReflectionCopies()
	if p.literalLimit != 0 {
		e := emitter{program: &p}
		e.metaWord(p.literalLimit, len(m.Data))
	}
	if memory || len(p.inits) > 0 {
		end += (p.zeroSize + 7) &^ 7
		if p.guest {
			p.compactMetadata()
		} else {
			p.finalizeStaticData(end)
		}
		end += len(m.Data)
		if end > maxBytes-p.shadowBytes() {
			return wasm.Module{}, fmt.Errorf("static data exceeds linear memory limit")
		}
		p.packLiteralSegment()
		available := maxBytes - end
		if p.guest {
			available -= p.shadowBytes()
		}
		if p.packedScratch() > available {
			// Compression may use temporary scratch bytes, but must not reject
			// an otherwise representable module close to the memory limit.
			p.packedLiterals = nil
		}
		if err := p.start(&m, end, memory); err != nil {
			return wasm.Module{}, err
		}
	}
	if contract.Kind == linker.Host && len(p.sharedPaths) != 0 {
		types := make(map[string]linker.Type)
		for key, record := range p.reflection {
			if record.external {
				continue
			}
			address := func(off int) int {
				if off < 0 {
					return end - len(m.Data) + (^off)
				}
				return off
			}
			types[key] = linker.Type{Info: address(record.info), Descriptor: address(record.desc), Boxed: record.boxed, Methods: record.methods}
		}
		contract = contract.WithTypes(types).WithReflectCalls(reflectCalls)
		contract = contract.WithSuspends(p.exportSuspensions())
		m.Contract, err = contract.EncodeHost()
		if err != nil {
			return wasm.Module{}, err
		}
		// Attach is the one runtime symbol carrying the finalized contract ID.
		for i := range m.Functions {
			if strings.HasPrefix(m.Functions[i].Export, linker.Prefix+"attach_") {
				m.Functions[i].Export = contract.Symbol("attach")
			}
		}
	}
	if p.packedLiterals != nil {
		m.Data = p.packedLiterals
	}
	if p.guest {
		wasm.CompactGuest(&m)
	}
	p.compactSymbols(&m, contract)
	if contract.Kind == linker.Host {
		wasm.CompactModuleLocals(m.Functions)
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
	clockIndex := -1
	if p.wallClock && !p.guest {
		clockIndex = len(m.Imports)
		f := wasm.Function{Module: wasm.ClockModule, Export: "now", Results: []byte{wasm.I64}}
		m.Imports = append(m.Imports, f)
		p.clockImport = clockIndex + 1
	}
	for _, fn := range funcs {
		var module, name string
		switch {
		case serviceFunc(fn, "syscall/js", "hostCall"):
			module, name = wasm.JSModule, "call"
			p.deferredStart = true
		case serviceFunc(fn, "crypto/internal/sysrand", "hostRandom"):
			module, name = wasm.RandomModule, "fill"
			p.deferredStart = true
		case p.wallClock && serviceFunc(fn, "time", "wallNow"):
			if !p.guest {
				p.indices[fn] = clockIndex
				continue
			}
			module, name = linker.Host, linker.Prefix+"clock_now"
		case p.mountRoot && serviceFunc(fn, "os", "hostFS"):
			module, name = wasm.FSModule, "read"
		default:
			defined = append(defined, fn)
			continue
		}
		// Guests import exclusively from their application host. Only the
		// owner of memory can bind external services before initialization.
		if p.guest && module != linker.Host {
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
	var ops [6]*ssa.Value
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if v, ok := inst.(ssa.Value); ok {
				check(v.Type())
			}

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
	if p.clockImport != 0 && p.hostPath != "" {
		e := emitter{}
		e.Export = linker.Prefix + "clock_now"
		e.Results = []byte{wasm.I64}
		e.Code.Op(wasm.Call)
		e.Code.Index(p.clockImport - 1)
		e.Code.Op(wasm.End)
		m.Functions = append(m.Functions, e.Function)
	}
	if p.layout.Wide() && !p.intrinsics {
		e := emitter{program: p}
		e.Export = linker.IntBits
		e.Results = []byte{wasm.I32}
		e.i32(64)
		e.Code.Op(wasm.End)
		m.Functions = append(m.Functions, e.Function)
	}
	// Address accessors expose the host's actual storage. Emit them before
	// assigning function and indirect-call type indices.
	for _, api := range p.apiPackages() {
		for _, name := range slices.Sorted(maps.Keys(api.Members)) {
			g, ok := api.Members[name].(*ssa.Global)
			if !ok || !token.IsExported(name) {
				continue
			}
			e := emitter{program: p}
			e.Export = p.globalSymbol(g)
			e.Results = []byte{wasm.I32}
			e.address(p.globals[g])
			e.Code.Op(wasm.End)
			m.Functions = append(m.Functions, e.Function)
		}
	}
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
	if p.guest && len(funcs) >= 8 {
		p.addGuestHelpers(m)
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
	p.prepareResultCells(funcs)
	first := len(m.Imports) + len(m.Functions)
	// Linked modules append a start function, guests also append close.
	p.firstType = first + len(funcs) + len(p.resultCellOrder) + len(p.spawns) + 1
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
	adapters, err := p.reserveInvokes(funcs)
	if err != nil {
		return err
	}
	if err := p.prepareReflectCalls(funcs); err != nil {
		return err
	}
	for _, sig := range adapters {
		f, err := p.invokeAdapter(sig)
		if err != nil {
			return err
		}
		p.invokeAdapters[reflectShape(sig)] = len(m.Imports) + len(m.Functions)
		m.Functions = append(m.Functions, f)
	}
	p.prepareFinalizers()
	first = len(m.Imports) + len(m.Functions)
	for i, fn := range funcs {
		p.indices[fn] = first + i
	}
	for i, fn := range p.resultCellOrder {
		p.resultCells[fn].index = first + len(funcs) + i
	}
	p.tasks = make(map[*ssa.Go]int, len(p.spawns))
	for i, call := range p.spawns {
		p.tasks[call] = first + len(funcs) + len(p.resultCellOrder) + i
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
		callbacks := p.hostCallbacks
		if len(p.sharedPaths) == 0 {
			callbacks = p.publicSymbols(p.hostAPI.Pkg)
		}
		for _, name := range callbacks {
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
	if len(p.sharedPaths) != 0 && !p.guest {
		e := emitter{program: p}
		for _, pkg := range p.apiPackages() {
			for _, name := range pkg.Pkg.Scope().Names() {
				obj, ok := pkg.Pkg.Scope().Lookup(name).(*types.TypeName)
				if !ok {
					continue
				}
				n, ok := types.Unalias(obj.Type()).(*types.Named)
				if !ok || n.TypeParams().Len() != 0 || types.IsInterface(n) {
					continue
				}
				for _, typ := range []types.Type{n, types.NewPointer(n)} {
					if _, err := e.reflectType(typ, true); err != nil {
						return err
					}
				}
			}
		}
		for _, typ := range p.sharedConcreteTypes {
			if _, err := e.reflectType(typ, true); err != nil {
				return err
			}
		}
	}
	if p.guest {
		// Discovery has already counted the methods that need guest
		// descriptors. Reserve their fixed-size entries together to avoid
		// moving the literal pool for each successive table.
		entries, runs := 0, 0
		for _, set := range p.interfaceMethodSets {
			if len(set.runs) != 0 {
				entries += len(set.all)
				runs += len(set.runs)
			}
		}
		if runs > 0 {
			// Both copy tables use five uint32 columns per run. Allocate
			// directly: growing by appending a zero slice also allocates the
			// temporary slice when this compiler runs on Wasm.
			reserve := entries*16 + runs*20
			if len(p.descriptorCopies) == 0 {
				p.descriptorCopies = make([]descriptorCopy, 0, runs)
			}
			if p.wantMethods {
				e := emitter{program: p}
				reserve += entries*e.reflectMethodSize() + runs*20
				if len(p.reflectionCopies) == 0 {
					p.reflectionCopies = make([]reflectionCopy, 0, runs)
				}
			}
			if cap(m.Data)-len(m.Data) < reserve {
				data := make([]byte, len(m.Data), len(m.Data)+reserve)
				copy(data, m.Data)
				m.Data = data
			}
		}
	}
	m.Functions = slices.Grow(m.Functions, len(funcs)+len(p.resultCellOrder)+len(p.spawns))
	var buffers bodyBuffers
	for _, fn := range funcs {
		// Allocate from the function's SSA size once. Instruction emission
		// still grows these buffers for calls and complex control flow.
		n := len(fn.Params) + len(fn.FreeVars)
		for _, block := range fn.Blocks {
			n += len(block.Instrs)
		}
		e := emitter{program: p, locals: make(map[ssa.Value]int, n), bodyBuffers: buffers}
		e.Locals = make([]byte, 0, n)
		e.Code = make(wasm.Buf, 0, 24*n)
		e.Export = p.exports[fn]
		originalSignature := fn.Signature
		if p.mountRoot && serviceFunc(fn, "runtime", "hasGOROOT") {
			e.Results = []byte{wasm.I32}
			e.i32(1)
			e.Code.Op(wasm.End)
		} else if plan := p.resultCells[fn]; plan != nil {
			if err := e.resultCellWrapper(fn, plan); err != nil {
				return fmt.Errorf("%s: %s: %w", fn.Prog.Fset.Position(fn.Pos()), fn.Name(), err)
			}
		} else if err := e.function(fn); err != nil {
			return fmt.Errorf("%s: %s: %w", fn.Prog.Fset.Position(fn.Pos()), fn.Name(), err)
		}
		buffers = e.releaseBuffers()
		fn.Signature = originalSignature
		m.Functions = append(m.Functions, e.Function)
	}
	for _, fn := range p.resultCellOrder {
		e := emitter{program: p, resultPlan: p.resultCells[fn], locals: make(map[ssa.Value]int), bodyBuffers: buffers}
		if err := e.function(fn); err != nil {
			return fmt.Errorf("%s: %s result cell: %w", fn.Prog.Fset.Position(fn.Pos()), fn.Name(), err)
		}
		buffers = e.releaseBuffers()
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
