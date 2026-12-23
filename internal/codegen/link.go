package codegen

import (
	"bytes"
	"fmt"
	"go/types"
	"maps"
	"slices"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Linked runtime ABI v4 passes wasm32 words. Verify the signatures when
// building the host so guest builds never need to compile the runtime.
type runtimeHelper struct {
	name            string
	params, results int
}

var sharedHelpers = []runtimeHelper{
	{"alloc", 1, 1}, {"collect", 0, 0}, {"enterFrame", 1, 1}, {"nonnull", 1, 1},
	{"index", 4, 1}, {"snapshot", 2, 1}, {"makeSlice", 3, 1}, {"subSlice", 6, 1},
	{"asArray", 2, 1}, {"copySlice", 3, 1}, {"clearSlice", 2, 0}, {"appendSlice", 3, 1},
	{"makeChan", 2, 1}, {"closeChan", 1, 0}, {"beginComm", 1, 1}, {"communicate", 2, 1}, {"gosched", 0, 0},
	{"enqueue", 2, 1}, {"runTasks", 2, 0}, {"waitEvent", 1, 1}, {"pushFrame", 2, 1}, {"popFrame", 0, 1}, {"target", 1, 1},
	{"attach", 1, 2}, {"slot", 1, 1}, {"detach", 1, 0},
}

// Hosts expose all helpers. Older guests still use the original ABI, and
// guests with only the original value types need no additional imports.
var valueHelpers = []runtimeHelper{
	{"compareString", 2, 1}, {"concatString", 2, 1}, {"subString", 3, 1},
	{"cloneBytes", 1, 1}, {"runesFromString", 1, 1}, {"stringFromRunes", 1, 1},
	{"runeString", 1, 1}, {"stringRange", 1, 1}, {"stringNext", 1, 3},
	{"makeMap", 1, 1}, {"mapSlot", 4, 1}, {"clearMap", 1, 0}, {"mapRange", 1, 1}, {"mapNext", 1, 1},
	{"interfaceEqual", 2, 1},
}

func (h runtimeHelper) signature(c linker.Contract, wide bool) wasm.Function {
	words := func(n int) []byte { return bytes.Repeat([]byte{wasm.I32}, n) }
	f := wasm.Function{Export: c.Symbol(h.name), Params: words(h.params), Results: words(h.results)}
	if h.name == "waitEvent" {
		f.Results = []byte{wasm.F64}
	}
	if wide && h.name == "stringNext" {
		f.Results = []byte{wasm.I32, wasm.I64, wasm.I32}
	}
	return f
}

func (p *program) link(m *wasm.Module, c linker.Contract) error {
	if !p.guest {
		library := hostLibrary
		if p.layout.Wide() {
			library = wideHostLibrary
		}
		if p.hostPath == "" && runtime.GroupSize != runtime.DefaultGroupSize {
			library = standaloneTableLibrary
			if p.layout.Wide() {
				library = wideStandaloneLibrary
			}
		}
		lib, err := library(len(m.Imports), p.jsSweep)
		if err != nil {
			return fmt.Errorf("compile host runtime: %w", err)
		}
		m.Functions = append(m.Functions, lib.functions...)
		p.helpers = lib.names
		if p.hostPath == "" {
			// A standalone module owns the entire table. Its handles are
			// raw indices, without shared group generations. call_indirect
			// still checks bounds, nil entries and function signatures.
			m.Functions[p.helpers["slot"]-len(m.Imports)].Code = wasm.Buf{wasm.LocalGet, 0, wasm.End}
		}
	} else {
		m.ImportFrom = linker.Host
		m.Globals = 2 // relocated static base and generation-tagged table base
	}
	if p.prepared != nil && p.guest && len(m.Imports) == 0 {
		// The helper slots are fixed until CompactGuest prunes imports.
		// Copy descriptors only: each module can rewrite its own exports.
		p.helpers = p.prepared.baseIndices
		n := len(sharedHelpers)
		if p.values {
			n = len(p.prepared.helpers)
			p.helpers = p.prepared.helperIndices
		}
		m.Imports = make([]wasm.Function, n, n+len(p.extern)+len(p.externalGlobals))
		copy(m.Imports, p.prepared.helpers[:n])
	} else {
		if p.guest {
			p.helpers = make(map[string]int)
		}
		helpers := sharedHelpers
		if !p.guest || p.values {
			helpers = slices.Concat(sharedHelpers, valueHelpers)
		}
		for _, helper := range helpers {
			name := helper.name
			f := helper.signature(c, p.layout.Wide())
			if p.guest {
				p.helpers[name] = len(m.Imports)
				m.Imports = append(m.Imports, f)
				continue
			}
			idx, ok := p.helpers[name]
			idx -= len(m.Imports)
			if !ok || !bytes.Equal(m.Functions[idx].Params, f.Params) || !bytes.Equal(m.Functions[idx].Results, f.Results) {
				return fmt.Errorf("incompatible runtime helper %s", name)
			}
			m.Functions[idx].Export = f.Export
		}
	}
	if !p.guest {
		return nil
	}

	// Only reference host functions used by this guest. Include functions
	// taken as values as well as direct call targets.
	if err := p.importFunctions(m, m.ImportFrom); err != nil {
		return err
	}
	globals := slices.SortedFunc(maps.Keys(p.externalGlobals), func(a, b *ssa.Global) int {
		return strings.Compare(p.globalSymbol(a), p.globalSymbol(b))
	})
	for _, g := range globals {
		p.externalGlobals[g] = len(m.Imports)
		m.Imports = append(m.Imports, wasm.Function{Export: p.globalSymbol(g), Results: []byte{wasm.I32}})
	}
	return nil
}

// Standalone externals and guest imports use the same calling convention,
// including the explicit receiver argument and multi-value results.
func (p *program) importFunctions(m *wasm.Module, module string) error {
	used := p.extern
	byName := make(map[string]int, len(used))
	for _, name := range slices.Sorted(maps.Keys(used)) {
		fn := used[name]
		var f wasm.Function
		var cached bool
		if p.prepared != nil {
			f, cached = p.prepared.imports[fn.Signature]
		}
		if !cached {
			var err error
			f, err = p.importSignature(fn.Signature)
			if err != nil {
				return fmt.Errorf("import %s.%s: %w", module, name, err)
			}
		}
		f.Module, f.Export = module, name
		p.indices[fn] = len(m.Imports)
		byName[name] = len(m.Imports)
		m.Imports = append(m.Imports, f)
	}
	for fn, name := range p.externAliases {
		if index, ok := byName[name]; ok {
			p.indices[fn] = index
		}
	}
	return nil
}

func (p *program) importSignature(sig *types.Signature) (wasm.Function, error) {
	f, err := p.signature(sig)
	if err == nil && sig.Recv() != nil {
		var k byte
		k, err = p.representation(sig.Recv().Type())
		if err == nil {
			f.Params = append([]byte{k}, f.Params...)
		}
	}
	return f, err
}

func (p *program) signature(sig *types.Signature) (wasm.Function, error) {
	var fn wasm.Function
	for i, t := range []*types.Tuple{sig.Params(), sig.Results()} {
		out := &fn.Params
		if i == 1 {
			out = &fn.Results
		}
		for j := range t.Len() {
			kind, err := p.representation(t.At(j).Type())
			if err != nil {
				return fn, err
			}
			*out = append(*out, kind)
		}
	}
	return fn, nil
}

func (e *emitter) signature(sig *types.Signature) (wasm.Function, error) {
	return e.program.signature(sig)
}

func globalSymbol(g *ssa.Global) string { return linker.Prefix + "global." + g.Name() }

const (
	dataBase    = 0
	tableBase   = 1
	hostAddress = 1 << 30
)

// Self-recursive entry packages can build up many live shadow frames.
// Reserve extra room for these modules without inflating small scripts.
// This does not change the Wasm engine's own call stack limit.
func (p *program) shadowBytes() int {
	if p.recursive && p.hostPath == "" {
		return 4 * runtime.ShadowBytes
	}
	return runtime.ShadowBytes
}

// start installs callbacks before init can pass them across modules. The
// host's attach operation publishes the static root before any guest code.
func (p *program) start(m *wasm.Module, end int, memory bool) error {
	e := emitter{program: p}
	if p.guest {
		// Browsers use this as the automatic start. The Go loader can
		// reattach a detached instance of exactly the same binary.
		e.Export = linker.Open
		e.Code.Op(wasm.GlobalGet, dataBase, wasm.If, wasm.Empty, wasm.Return, wasm.End)
	}
	if memory {
		if p.guest {
			e.i32(end + p.packedScratch())
			e.helper("attach")
			e.Code.Op(wasm.GlobalSet, tableBase, wasm.GlobalSet, dataBase)
		} else {
			m.MemoryPages = (end + max(p.shadowBytes(), p.packedScratch()) + wasm.PageSize - 1) / wasm.PageSize
			e.i32(end)
			e.i32(p.globalsEnd)
			e.i32(p.shadowBytes())
			e.helper("initHeapLayout")
			if p.profileAddr != 0 {
				e.i32(runtime.ProfileBase)
				e.i32(p.profileAddr)
				e.Code.Mem(wasm.I32Store, 2, 0)
			}
		}
	}
	if p.consoleAddr != 0 && !p.guest && p.hostPath != "" {
		e.i32(runtime.Console)
		e.i32(p.consoleAddr)
		e.Code.Mem(wasm.I32Store, 2, 0)
	}
	if len(m.Data) > 0 {
		e.address(end - len(m.Data))
		e.Code.Op(wasm.GlobalSet)
		e.Code.Index(p.literalGlobal)
		if p.packedLiterals != nil {
			e.address(end)
		} else {
			e.Code.Op(wasm.GlobalGet)
			e.Code.Index(p.literalGlobal)
		}
		e.i32(0)
		if p.packedLiterals != nil {
			e.i32(len(p.packedLiterals))
		} else {
			e.i32(len(m.Data))
		}
		// Keep the passive segment for subsequent guest reattachments.
		e.Code.Init()
		if p.packedLiterals != nil {
			e.unpackLiteralSegment(end)
		}
		if p.guest {
			for _, off := range p.stringHeaders {
				e.address(off)
				e.address(off)
				e.i32(p.layout.StringSize())
				e.Code.Op(wasm.I32Add)
				e.Code.Mem(wasm.I32Store, 2, 0)
			}
		} else if p.reflectHead != 0 {
			e.address(p.reflectList)
			e.address(p.reflectHead)
			e.Code.Mem(wasm.I32Store, 2, 0)
		}
	}
	// Publish the Go function value for this attachment. Its table base
	// includes the generation and changes when a guest is reloaded.
	mainGlobal := -1
	if fn := p.root.Func("main"); p.guest && fn != nil && isExport(fn) {
		if err := e.callback(fn); err != nil {
			return err
		}
		mainGlobal = m.Globals
		m.Globals++
		m.GlobalExports = map[int]string{mainGlobal: wasm.GuestMain}
		e.Code.Op(wasm.GlobalSet)
		e.Code.Index(mainGlobal)
	}
	e.linkTrace()
	e.emitMetadataFixups()
	e.Code = append(e.Code, p.typeInit...)
	e.emitReflectionCopies()
	// Keep the original table encoding for guests. Reserve any extra
	// groups occupied by host callbacks before running package initializers.
	if p.hostPath != "" && !p.guest {
		for group := 1; group <= len(m.Declared)/runtime.GroupSize; group++ {
			e.i32(runtime.RegistryBase + (group-1)*runtime.RegistryStride)
			e.i32(runtime.HostReservation)
			e.Code.Mem(wasm.I32Store, 2, 0)
		}
	}
	// A guest owns one generation of a contiguous group. The link-time
	// slot limit keeps the full range in that group. Validate the generation
	// once, then install the passive element segment in declaration order.
	if p.guest && len(m.Declared) > 0 {
		e.tableIndex(1)
		e.i32(0)
		e.i32(len(m.Declared))
		e.Code.TableInit()
	} else {
		for i, id := range m.Declared {
			e.tableIndex(i + 1)
			e.Code.Op(wasm.RefFunc)
			e.Code.Index(id)
			e.Code.Op(wasm.TableSet, 0)
		}
	}
	for _, init := range p.inits {
		id := p.indices[init]
		e.Code.Op(wasm.Call)
		e.Code.Index(id)
		if p.hostPath != "" {
			// An aborted initializer cannot publish a partially initialized
			// host or guest. Never leave its exit in another module's queue.
			e.word(runtime.Pending)
			e.Code.Op(wasm.If, wasm.Empty, wasm.Unreachable, wasm.End)
		} else if p.drainExit != nil {
			// For standalone modules the first SDK call can drain surviving
			// tasks after instantiation, without exposing shared state.
			e.word(runtime.Pending)
			e.Code.Op(wasm.If, wasm.Empty, wasm.Return, wasm.End)
		}
	}
	e.Code.Op(wasm.End)
	start := len(m.Imports) + len(m.Functions)
	if p.deferredStart {
		// Browser service adapters need the instance's memory before
		// package initializers may call JavaScript or request randomness.
		e.Export = wasm.ServiceStart
	} else {
		m.Start = &start
	}
	m.Functions = append(m.Functions, e.Function)
	if p.consoleAddr != 0 {
		output := emitter{program: p}
		output.Export = linker.Output
		output.Results = []byte{wasm.I32}
		output.consoleAddress()
		output.Code.Op(wasm.End)
		m.Functions = append(m.Functions, output.Function)
	}
	if p.guest {
		close := emitter{program: p}
		close.Export = linker.Close
		close.Code.Op(wasm.GlobalGet, dataBase, wasm.I32Eqz, wasm.If, wasm.Empty, wasm.Return, wasm.End)
		if len(m.Declared) > 0 {
			close.tableIndex(1)
			close.Code.Op(wasm.RefNull, wasm.FuncRef)
			close.i32(len(m.Declared))
			close.Code.TableFill()
		}
		close.Code.Op(wasm.GlobalGet, tableBase)
		close.helper("detach")
		close.Code.Op(wasm.I32Const, 0, wasm.GlobalSet, dataBase, wasm.I32Const, 0, wasm.GlobalSet, tableBase)
		if mainGlobal >= 0 {
			close.Code.Op(wasm.I32Const, 0, wasm.GlobalSet)
			close.Code.Index(mainGlobal)
		}
		close.helper("collect")
		close.Code.Op(wasm.End)
		m.Functions = append(m.Functions, close.Function)
	}
	if m.TableSize != 0 {
		d := emitter{program: p}
		d.Export = linker.Dispatch
		d.Params = []byte{wasm.I32, wasm.F64}
		d.i32(runtime.Payload)
		d.local(wasm.LocalGet, 1)
		d.Code.Mem(wasm.F64Store, 3, 0)
		if p.guest {
			d.Code.Op(wasm.GlobalGet, dataBase)
		} else {
			d.i32(runtime.StaticBase)
		}
		d.local(wasm.LocalGet, 0)
		d.helper("runTasks")
		d.Code.Op(wasm.End)
		m.Functions = append(m.Functions, d.Function)
	}
	return nil
}

// Literals follow the zero region, whose final size is known only after
// lowering. A negative offset encodes a reference relative to this pool.
func (e *emitter) address(off int) {
	if off >= hostAddress {
		e.i32(off - hostAddress)
		return
	}
	if off < 0 {
		e.Code.Op(wasm.GlobalGet)
		e.Code.Index(e.literalGlobal)
		e.i32(^off)
		e.Code.Op(wasm.I32Add)
		return
	}
	e.i32(off)
	if e.guest {
		e.Code.Op(wasm.GlobalGet, dataBase, wasm.I32Add)
	}
}

func (e *emitter) tableIndex(n int) {
	e.i32(n)
	if e.guest {
		e.Code.Op(wasm.GlobalGet, tableBase, wasm.I32Add)
		e.helper("slot")
	}
}

func (e *emitter) callback(fn *ssa.Function) error {
	if err := e.rawCallback(fn); err != nil {
		return err
	}
	e.integer(wasm.I32, runtime.Named)
	e.Code.Op(wasm.I32Or)
	return nil
}

func (e *emitter) rawCallback(fn *ssa.Function) error {
	// Runtime functions can also be passed to a goroutine as func().
	if name := runtimeHelperName(fn); name != "" {
		return e.tableHandle(e.helpers[name])
	}
	if e.guest && len(e.program.sharedPaths) != 0 && e.program.sharedFunction(fn) {
		name := e.functionName(fn)
		if slot, ok := e.callbackSlot(functionPackage(fn), name); ok {
			e.i32(slot)
			return nil
		}
		return fmt.Errorf("unknown host callback %s", fn)
	}
	id, ok := e.indices[fn]
	if !ok && fn != nil && fn.Pkg == nil && len(fn.Blocks) == 0 && len(fn.FreeVars) == 0 {
		if obj, exists := fn.Object().(*types.Func); exists {
			if target := fn.Prog.FuncValue(obj); target != nil {
				id, ok = e.indices[target]
			}
			if !ok && obj.Signature().Recv() != nil {
				set := e.program.root.Prog.MethodSets.MethodSet(obj.Signature().Recv().Type())
				for i := 0; i < set.Len(); i++ {
					sel := set.At(i)
					if sel.Obj() == obj {
						target := fn.Prog.MethodValue(sel)
						id, ok = e.indices[target]
						if ok {
							break
						}
					}
				}
			}
			if !ok {
				for candidate, index := range e.indices {
					if candidate.Object() == obj || candidate.String() == fn.String() {
						id, ok = index, true
						break
					}
				}
			}
		}
	}
	if !ok || e.module.TableSize == 0 {
		return fmt.Errorf("function value %s requires a linked package function (pkg=%v origin=%v args=%v)", fn, fn.Pkg, fn.Origin(), fn.TypeArgs())
	}
	if e.guest && id < len(e.module.Imports) {
		// The synthetic package contains the same sorted public functions
		// as the host. Their handles remain valid across guest unloads.
		name := symbol(fn.Object().(*types.Func))
		if slot, ok := e.callbackSlot(functionPackage(fn), name); ok {
			e.i32(slot)
			return nil
		}
		return fmt.Errorf("unknown host callback %s", fn)
	}
	if err := e.tableHandle(id); err != nil {
		return fmt.Errorf("%s: %w", fn, err)
	}
	return nil
}

func (e *emitter) tableHandle(id int) error {
	i := slices.Index(e.module.Declared, id)
	if i < 0 {
		i = len(e.module.Declared)
		limit := runtime.GroupSize
		if e.hostPath == "" {
			limit = e.module.TableSize
		} else if !e.guest {
			limit = runtime.TableSize - runtime.GroupSize // leave room for a guest
		}
		if i+1 >= limit {
			return fmt.Errorf("too many callbacks in one module: need %d usable slots, limit %d (group size %d)", i+1, limit-1, runtime.GroupSize)
		}
		e.module.Declared = append(e.module.Declared, id)
	}
	e.i32(i + 1)
	if e.guest {
		e.Code.Op(wasm.GlobalGet, tableBase, wasm.I32Add)
	}
	return nil
}

func (e *emitter) indirect(c *ssa.CallCommon) error {
	if c.IsInvoke() || e.module.TableSize == 0 {
		return fmt.Errorf("unsupported indirect call")
	}
	typ, err := e.program.signature(c.Signature())
	if err != nil {
		return err
	}
	for _, v := range c.Args {
		if err := e.load(v); err != nil {
			return err
		}
	}
	if err := e.load(c.Value); err != nil {
		return err
	}
	if e.fn != nil {
		e.Code.Op(wasm.I32Eqz)
		e.guard(runtime.FaultNilFunc)
		if err := e.load(c.Value); err != nil {
			return err
		}
	}
	e.helper("target")
	e.Code.Op(wasm.CallIndirect)
	e.Code.Index(e.firstType + len(e.module.Types))
	e.Code.Index(0)
	e.module.Types = append(e.module.Types, typ)
	return nil
}

// Host and guests append to one buffer in program order, even when a call
// crosses several module boundaries. On a pre-console host, a guest falls
// back to its own static header, which is traced while it is attached.
func (e *emitter) consoleAddress() {
	if !e.guest {
		e.i32(e.consoleAddr)
		return
	}
	e.word(runtime.Console)
	e.Code.Op(wasm.If, wasm.I32)
	e.word(runtime.Console)
	e.Code.Op(wasm.Else)
	e.address(e.consoleAddr)
	e.Code.Op(wasm.End)
}

// switchOwner leaves the previous owner on the operand stack.
func (e *emitter) switchOwner() {
	e.word(runtime.Owner)
	e.i32(runtime.Owner)
	e.Code.Op(wasm.GlobalGet, dataBase)
	e.Code.Mem(wasm.I32Store, 2, 0)
}

// Share the stale-reference guard, owner switch and last-handler check
// without exporting helpers or changing the host ABI.
func (p *program) addGuestHelpers(m *wasm.Module) {
	p.guestEnter = len(m.Imports) + len(m.Functions)
	enter := emitter{program: p}
	enter.Results = []byte{wasm.I32}
	enter.Code.Op(wasm.GlobalGet, dataBase)
	enter.helper("nonnull")
	enter.Code.Op(wasm.Drop)
	enter.switchOwner()
	enter.Code.Op(wasm.End)
	m.Functions = append(m.Functions, enter.Function)

	p.guestPanic = len(m.Imports) + len(m.Functions)
	check := emitter{program: p}
	check.checkUnhandled()
	check.Code.Op(wasm.End)
	m.Functions = append(m.Functions, check.Function)
}
