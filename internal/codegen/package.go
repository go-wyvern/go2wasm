package codegen

import (
	"fmt"
	"go/types"
	"maps"
	"slices"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Source packages share one symbol space. A dependency's initialization
// must precede its importers and run only once in a diamond.
func (p *program) packages() []*ssa.Package {
	seen := map[*types.Package]bool{}
	var order []*ssa.Package
	var visit func(*types.Package)
	visit = func(pkg *types.Package) {
		if seen[pkg] {
			return
		}
		seen[pkg] = true
		if pkg.Path() == frontend.EventPath {
			p.table = true
			return
		}
		if pkg == types.Unsafe || pkg.Path() == "runtime" || (p.guest && p.sharedPackage(pkg.Path())) {
			return
		}
		deps := slices.Clone(pkg.Imports())
		slices.SortFunc(deps, func(a, b *types.Package) int {
			if a.Path() < b.Path() {
				return -1
			}
			if a.Path() > b.Path() {
				return 1
			}
			return 0
		})
		for _, d := range deps {
			visit(d)
		}
		order = append(order, p.root.Prog.Package(pkg))
	}
	visit(p.root.Pkg)
	return order
}

func symbol(f *types.Func) string {
	recv := f.Signature().Recv()
	if recv == nil {
		return f.Name()
	}
	t := types.Unalias(recv.Type())
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}
	return linker.Prefix + "method." + t.(*types.Named).Obj().Name() + "." + f.Name()
}

// A pointer can call a value method via a compiler-generated wrapper,
// and promoted methods may need to traverse several embedded fields.
// A wrapper for a host receiver must outlive the guest that boxes it.
func adapterSymbol(sel *types.Selection) (*types.Package, string) {
	if !sel.Obj().Exported() || sel.Obj().(*types.Func).Signature().TypeParams().Len() != 0 {
		return nil, ""
	}
	recv := types.Unalias(sel.Recv())
	prefix := ""
	if ptr, ok := recv.(*types.Pointer); ok {
		prefix = "*"
		recv = types.Unalias(ptr.Elem())
	}
	n, ok := recv.(*types.Named)
	if !ok || n.Obj().Pkg() == nil {
		return nil, ""
	}
	if len(sel.Index()) == 1 {
		declared := sel.Obj().Type().(*types.Signature).Recv().Type()
		if types.Identical(declared, sel.Recv()) {
			return nil, "" // ordinary method, already exported
		}
	} else if !n.Obj().Exported() {
		// Private types with only promoted methods need not be present
		// in the host's public API.
		return nil, ""
	}
	name := linker.Prefix + "wrapper." + prefix + n.Obj().Name() + "." + sel.Obj().Name()
	if args := n.TypeArgs(); args.Len() != 0 {
		parts := make([]string, args.Len())
		for i := range parts {
			parts[i] = genericTypeName(args.At(i))
		}
		name += "[" + strings.Join(parts, ",") + "]"
	}
	return n.Obj().Pkg(), name
}

func adapters(n *types.Named, add func(string, *types.Selection)) {
	for _, t := range []types.Type{n, types.NewPointer(n)} {
		set := types.NewMethodSet(t)
		for i := range set.Len() {
			sel := set.At(i)
			if _, name := adapterSymbol(sel); name != "" {
				add(name, sel)
			}
		}
	}
}

// Determine ownership before formatting wrapper names. Most promoted
// methods of a guest type reuse a host function without a host wrapper.
func (p *program) hostWrapper(sel *types.Selection) (*types.Package, string) {
	if p.guest {
		t := types.Unalias(sel.Recv())
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		if named, ok := t.(*types.Named); ok && named.Obj().Pkg() != nil && p.sharedPackage(named.Obj().Pkg().Path()) {
			return adapterSymbol(sel)
		}
	}
	return nil, ""
}

func (p *program) hostMethod(sel *types.Selection) *ssa.Function {
	if !p.guest {
		return nil
	}
	fn := sel.Obj().(*types.Func)
	if hit, ok := p.importedMethods[fn]; ok {
		return hit
	}
	if p.importedMethods == nil {
		p.importedMethods = make(map[*types.Func]*ssa.Function)
	}
	value := p.findHostMethod(fn)
	p.importedMethods[fn] = value
	return value
}

func (p *program) findHostMethod(fn *types.Func) *ssa.Function {
	recv := fn.Signature().Recv()
	if recv == nil {
		return nil
	}
	t := types.Unalias(recv.Type())
	if ptr, ok := t.(*types.Pointer); ok {
		t = types.Unalias(ptr.Elem())
	}
	if named, ok := t.(*types.Named); ok && named.Obj().Pkg() != nil && p.sharedPackage(named.Obj().Pkg().Path()) && !types.IsInterface(named) {
		return p.root.Prog.FuncValue(fn)
	}
	return nil
}

func (p *program) hasImportedAdapter(sel *types.Selection) bool {
	if p.hostMethod(sel) != nil {
		return true
	}
	pkg, _ := p.hostWrapper(sel)
	return pkg != nil
}

func (p *program) importedAdapter(sel *types.Selection) (*types.Package, string) {
	if pkg, name := p.hostWrapper(sel); pkg != nil {
		return pkg, p.packageSymbol(pkg.Path(), name)
	}
	if value := p.hostMethod(sel); value != nil {
		return sel.Obj().Pkg(), p.functionName(value)
	}
	return nil, ""
}

// Stable table positions for public host functions and concrete methods.
// The synthetic package and the defining package see the same set.
func (p *program) publicSymbols(pkg *types.Package) []string {
	if names, ok := p.hostSymbols[pkg]; ok {
		return names
	}
	if p.hostSymbols == nil {
		p.hostSymbols = make(map[*types.Package][]string)
	}
	var names []string
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		switch obj := scope.Lookup(name).(type) {
		case *types.Func:
			if obj.Exported() && obj.Signature().TypeParams().Len() == 0 {
				names = append(names, p.packageSymbol(pkg.Path(), name))
			}
		case *types.TypeName:
			if n, ok := obj.Type().(*types.Named); ok && !types.IsInterface(n) && n.TypeParams().Len() == 0 {
				adapters(n, func(name string, _ *types.Selection) { names = append(names, p.packageSymbol(pkg.Path(), name)) })
				for i := range n.NumMethods() {
					if f := n.Method(i); (f.Exported() || len(p.sharedPaths) != 0) && f.Signature().TypeParams().Len() == 0 {
						names = append(names, p.functionSymbol(f))
					}
				}
			}
		}
	}
	slices.Sort(names)
	p.hostSymbols[pkg] = names
	return names
}

// A parameterized method can be called at a concrete instantiation,
// but cannot satisfy an interface method. Do not allocate a table entry
// for its uninstantiated declaration when boxing the receiver.
func (p *program) interfaceMethods(t types.Type) []*types.Selection {
	return p.methodsFor(t).all
}

func (p *program) localMethods(t types.Type) []*types.Selection {
	return p.methodsFor(t).local
}

func interfaceMethods(set *types.MethodSet) []*types.Selection {
	methods := make([]*types.Selection, 0, set.Len())
	for i := range set.Len() {
		sel := set.At(i)
		if sel.Obj().(*types.Func).Signature().TypeParams().Len() == 0 {
			methods = append(methods, sel)
		}
	}
	return methods
}

// go/types may produce equivalent fresh pointer selections while describing
// aliases and recursive field graphs. Retain one exact SSA wrapper for each
// receiver/method identity so late descriptor emission cannot create a new
// wrapper after function indices have already been assigned.
func (p *program) methodValue(sel *types.Selection) *ssa.Function {
	if fn := p.selectedMethods[sel]; fn != nil {
		return fn
	}
	if p.selectedMethods == nil {
		p.selectedMethods = make(map[*types.Selection]*ssa.Function)
	}
	key := interfaceKey{emitter: &emitter{program: p}}
	key.typ(sel.Recv())
	key.WriteByte('.')
	key.method(sel.Obj().(*types.Func))
	if fn := p.methodValues[key.String()]; fn != nil {
		p.selectedMethods[sel] = fn
		return fn
	}
	fn := p.root.Prog.MethodValue(sel)
	if p.methodValues == nil {
		p.methodValues = make(map[string]*ssa.Function)
	}
	p.methodValues[key.String()] = fn
	p.selectedMethods[sel] = fn
	return fn
}

func (p *program) functions(packages []*ssa.Package) ([]*ssa.Function, error) {
	p.extern = make(map[string]*ssa.Function)
	p.externAliases = make(map[*ssa.Function]string)
	p.exports = make(map[*ssa.Function]string)
	links := make(map[*ssa.Function]*ssa.Function)
	seen := map[*ssa.Function]bool{}
	var funcs []*ssa.Function
	var add func(*ssa.Function)
	add = func(fn *ssa.Function) {
		if fn == nil || seen[fn] {
			return
		}
		seen[fn] = true
		if p.guest && fn.Pkg != nil && fn.Pkg.Pkg.Path() == "runtime" {
			if _, shared := slices.BinarySearch(p.sharedRuntimeFunctions, fn.Name()); shared {
				name := linker.Prefix + "runtime." + fn.Name()
				p.extern[name] = fn
				p.externAliases[fn] = name
				return
			}
		}
		// A generic declaration with free type parameters has no concrete
		// storage or operation types to lower. SSA may expose the origin beside
		// a concrete call instance; only emit the latter.
		if fn.TypeParams().Len() != 0 && len(fn.TypeArgs()) == 0 {
			return
		}
		p.retainGenericReceiver(fn, add)
		// go/ssa materializes an instantiated generic imported from a host as
		// a body-bearing clone with Pkg == nil.  It must still be resolved as a
		// host import; emitting the clone in the guest would duplicate the
		// package implementation and leaves the call without an ABI index.
		if p.guest && len(fn.TypeArgs()) != 0 && p.sharedFunction(fn) {
			name := p.functionName(fn)
			p.extern[name] = fn
			p.externAliases[fn] = name
			return
		}
		if fn.Blocks == nil {
			if p.hostPath != "" {
				if obj, ok := fn.Object().(*types.Func); ok && obj.Signature().Recv() != nil {
					if target := fn.Prog.FuncValue(obj); target != nil && target != fn {
						add(target)
					}
				}
			}
			if len(fn.TypeArgs()) != 0 && fn.Origin() != nil {
				fn = fn.Origin()
			}
			if p.hostPath == "" && fn.Pkg == p.root && fn.Name() != "_" {
				// RelString includes the receiver of a method. A package may
				// declare several methods and a function with the same name.
				p.extern[fn.RelString(p.root.Pkg)] = fn
			} else if p.guest && p.sharedFunction(fn) {
				name := p.functionName(fn)
				p.extern[name] = fn
				p.externAliases[fn] = name
			}
			return
		}
		funcs = append(funcs, fn)
	}
	for _, pkg := range packages {
		for _, name := range slices.Sorted(maps.Keys(pkg.Members)) {
			// Resolve imported linknames before the reachability walk. The
			// target body must participate in all analyses, including GC
			// and suspension propagation, like an ordinary direct call.
			if f, ok := pkg.Members[name].(*ssa.Function); ok && f.Blocks == nil {
				target, err := frontend.LinkTarget(f)
				if err != nil {
					return nil, err
				}
				if target != f {
					links[f] = target
				}
			}
			// A dependency contributes its initializer and the functions
			// reachable from SSA operands, including methods used via
			// interfaces. Its other exports are not Wasm entry points.
			if pkg != p.root && !p.sharedPackage(pkg.Pkg.Path()) && !p.publicPackage(pkg) && name != "init" {
				continue
			}
			switch m := pkg.Members[name].(type) {
			case *ssa.Function:
				// The package contains generic declarations with free type
				// parameters. Concrete instances are discovered below from
				// the operands of calls, closures and function values.
				if m.TypeParams().Len() != 0 && len(m.TypeArgs()) == 0 {
					continue
				}
				if name == "init" {
					if len(m.Blocks) == 1 && len(m.Blocks[0].Instrs) == 1 {
						continue
					}
					p.inits = append(p.inits, m)
				}
				exported := isExport(m)
				if target, ok := links[m]; ok {
					m = target
				}
				add(m)
				if (pkg == p.root || p.publicPackage(pkg)) && exported {
					export := name
					if p.publicPackage(pkg) {
						export = p.packageSymbol(pkg.Pkg.Path(), name)
					}
					if prev, ok := p.exports[m]; ok && prev != export {
						return nil, fmt.Errorf("cannot export %s as both %s and %s", m, prev, export)
					}
					p.exports[m] = export
				}
			case *ssa.Type:
				n, ok := m.Type().(*types.Named)
				if !ok || types.IsInterface(n) || n.TypeParams().Len() != 0 {
					continue
				}
				if p.publicPackage(pkg) {
					adapters(n, func(name string, sel *types.Selection) {
						f := p.methodValue(sel)
						add(f)
						p.exports[f] = p.packageSymbol(pkg.Pkg.Path(), name)
					})
				}
				for i := range n.NumMethods() {
					method := n.Method(i)
					if method.Signature().TypeParams().Len() != 0 {
						continue
					}
					f := pkg.Prog.FuncValue(method)
					add(f)
					if p.publicPackage(pkg) && (method.Exported() || len(p.sharedPaths) != 0) {
						p.exports[f] = p.functionSymbol(method)
					}
				}
			}
		}
	}
	// The host publishes complete descriptors for shared named types, including
	// aliases that have no separate SSA member. Discover their exact pointer
	// and value wrappers before assigning any executable or callback indices.
	for _, pkg := range p.apiPackages() {
		for _, name := range pkg.Pkg.Scope().Names() {
			obj, ok := pkg.Pkg.Scope().Lookup(name).(*types.TypeName)
			if !ok {
				continue
			}
			named, ok := types.Unalias(obj.Type()).(*types.Named)
			if !ok || named.TypeParams().Len() != 0 || types.IsInterface(named) {
				continue
			}
			for _, typ := range []types.Type{named, types.NewPointer(named)} {
				for _, sel := range p.interfaceMethods(typ) {
					add(p.methodValue(sel))
				}
			}
		}
	}
	// Discover lexical closures, bound method wrappers and method sets
	// reachable only through boxing a value into an interface.
	unwind := p.hostPath != ""
	arrayConversion := false
	for i := 0; ; i++ {
		if i == len(funcs) {
			if !unwind || p.panicFn != nil {
				break
			}
			pkg, err := frontend.PanicRuntime(p.root.Prog, p.layout)
			if err != nil {
				return nil, err
			}
			p.panicFn = pkg.Func("newPanic")
			p.table = true
			add(p.panicFn)
			add(pkg.Func("newFault"))
			add(pkg.Func("newAssertionPanic"))
			add(pkg.Func("newMethodPanic"))
			add(pkg.Func("newBoundsPanic"))
			if arrayConversion || !p.guest && len(p.sharedPaths) != 0 {
				add(pkg.Func("newArrayPanic"))
			}
			if !p.guest && len(p.sharedPaths) != 0 {
				for _, name := range frontend.SharedPanicFunctions {
					p.exports[pkg.Func(name)] = linker.Prefix + "runtime." + name
					p.runtimeFunctions = append(p.runtimeFunctions, name)
				}
			}
			if i == len(funcs) {
				break
			}
		}
		fn := funcs[i]
		if serviceFunc(fn, "syscall/js", "FuncOf") {
			if dispatch := fn.Pkg.Func("dispatch"); dispatch != nil {
				add(dispatch)
				p.exports[dispatch] = wasm.JSCallback
			}
		}
		if fn.Pkg != nil && fn.Pkg.Pkg.Path() == "reflect" && fn.Name() == "internType" {
			p.typeFactory = true
		}
		for _, child := range fn.AnonFuncs {
			add(child)
			p.table = true
		}
		for _, param := range fn.Params {
			if isFunc(param.Type()) {
				p.table = true
			}
		}
		var ops [6]*ssa.Value
		var lastBoxed types.Type
		// Index conversions once for numeric helpers and reflect trampolines.
		var boxes []*ssa.MakeInterface
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if !p.table && usesScheduler(inst) {
					p.table = true
				}
				switch x := inst.(type) {
				case *ssa.SliceToArrayPointer:
					arrayConversion = true
				case *ssa.Panic, *ssa.Defer:
					unwind = true
				case ssa.CallInstruction:
					if m := x.Common().Method; p.reflection != nil && m != nil && (m.Name() == "Method" || m.Name() == "MethodByName" || m.Name() == "Methods") {
						p.wantMethods = true
					}
					if b, ok := x.Common().Value.(*ssa.Builtin); ok && (b.Name() == "recover" || b.Name() == "panic") {
						unwind = true
					}
				}
				if x, ok := inst.(*ssa.Go); ok {
					p.table = true
					p.spawns = append(p.spawns, x)
				}
				if x, ok := inst.(*ssa.MakeInterface); ok {
					t := x.X.Type()
					if p.reflection != nil {
						// Constant conversions of a previously seen type add
						// neither a new reflect shape nor a numeric helper.
						if _, constant := x.X.(*ssa.Const); !constant || lastBoxed != t {
							boxes = append(boxes, x)
						}
					}
					if t != lastBoxed {
						lastBoxed = t
						p.table = true
						if p.reflection != nil {
							p.retainReflected(t, add)
						}
						for _, sel := range p.localMethods(t) {
							if !p.hasImportedAdapter(sel) {
								add(p.methodValue(sel))
							}
						}
					}
				}
				if c, ok := inst.(*ssa.Call); !p.table && ok && (c.Common().IsInvoke() || c.Common().StaticCallee() == nil && c.Common().Value != nil) {
					if _, builtin := c.Common().Value.(*ssa.Builtin); !builtin {
						p.table = true
					}
				}

				for _, op := range inst.Operands(ops[:0]) {
					// Discover guest accessors along with reachable functions.
					// Only a global used by reachable code needs a host import.
					if g, ok := (*op).(*ssa.Global); ok && p.guest && p.sharedPackage(g.Pkg.Pkg.Path()) {
						if p.externalGlobals == nil {
							p.externalGlobals = make(map[*ssa.Global]int)
						}
						p.externalGlobals[g] = -1
					}
					if f, ok := (*op).(*ssa.Function); ok {
						if f.Pkg == nil {
							if obj, ok := f.Object().(*types.Func); ok {
								if p.hostPath != "" && obj.Signature().Recv() != nil {
									if target := f.Prog.FuncValue(obj); target != nil {
										// SSA uses bodyless thunk values for method
										// expressions. Normalize the operand as well as
										// adding the declaring method, otherwise the
										// emitter looks up the thunk and cannot find the
										// linked function index.
										add(target)
									}
								}
							}
						}
						if target, ok := links[f]; ok {
							f = target
							*op = target
						}
						add(f)
						if p.reflection != nil && (fn.Pkg == nil || fn.Pkg.Pkg.Path() != "reflect") {
							if f.Pkg != nil && f.Pkg.Pkg.Path() == "reflect" {
								switch f.Name() {
								case "New", "PointerTo", "PtrTo", "Addr", "NewAt":
									p.wantPointers = true
								case "Method", "MethodByName", "Methods":
									p.wantMethods = true
								}
							}
							if f.Name() == "Method$thunk" || f.Name() == "MethodByName$thunk" {
								p.wantMethods = true
							}
						}
						if f.Pkg != nil && f.Pkg.Pkg.Path() == "runtime" {
							switch f.Name() {
							case "Goexit":
								unwind = true
								p.drainExit = f.Pkg.Func("drainGoexit")
								add(p.drainExit)
							case "MemProfile":
								if p.hostPath != "" {
									return nil, fmt.Errorf("runtime.MemProfile requires a standalone module")
								}
								p.profile = true
								p.observeHeap = true
							case "ReadMemStats", "RegisterWeakPointer", "MakeStrongFromWeak":
								p.observeHeap = true
							case "NumGoroutine":
								p.table = true
							case "SetFinalizer", "registerCleanup":
								if p.hostPath != "" {
									return nil, fmt.Errorf("runtime finalizers and cleanups require a standalone module")
								}
								if f.Name() == "SetFinalizer" {
									add(f.Pkg.Func("bindFinalizer"))
									if call, ok := inst.(ssa.CallInstruction); ok && op == &call.Common().Value {
										if err := p.reserveFinalizer(call.Common()); err != nil {
											return nil, err
										}
									}
								}
								p.finalize = f.Pkg.Func("runFinalizers")
								add(p.finalize)
								p.table = true
							}
						}
						if c, ok := inst.(*ssa.Call); !ok || op != &c.Call.Value {
							p.table = true
						}
					}
				}
			}
		}
		if len(boxes) != 0 {
			p.boxSites[fn] = boxes
		}
	}
	return funcs, nil
}

func (p *program) sharedFunction(fn *ssa.Function) bool {
	if fn == nil {
		return false
	}
	if len(fn.FreeVars) != 0 || strings.HasSuffix(fn.Name(), "$bound") {
		return false
	}
	if fn.Pkg != nil {
		return p.sharedPackage(fn.Pkg.Pkg.Path())
	}
	if recv := fn.Signature.Recv(); recv != nil {
		t := types.Unalias(recv.Type())
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		if n, ok := t.(*types.Named); ok && n.Obj().Pkg() != nil {
			return p.sharedPackage(n.Obj().Pkg().Path())
		}
	}
	if obj, ok := fn.Object().(*types.Func); ok && obj.Pkg() != nil {
		return p.sharedPackage(obj.Pkg().Path())
	}
	if origin := fn.Origin(); origin != nil {
		if obj, ok := origin.Object().(*types.Func); ok && obj.Pkg() != nil {
			return p.sharedPackage(obj.Pkg().Path())
		}
	}
	return false
}
