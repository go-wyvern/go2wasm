package codegen

import (
	"fmt"
	"go/types"
	"maps"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/abi"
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
		if pkg == types.Unsafe || pkg.Path() == "runtime" || (p.guest && p.linkedPath(pkg.Path())) {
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

func (p *program) linkedPath(path string) bool {
	return path == p.hostPath || slices.Contains(p.linkedPackages, path)
}
func (p *program) publicPackage(pkg *ssa.Package) bool {
	return pkg == p.hostAPI || (!p.guest && len(p.linkedPackages) > 0 && p.linkedPath(pkg.Pkg.Path()))
}
func qualified(f *types.Func) string {
	return linker.Prefix + "pkg." + f.Pkg().Path() + "." + symbol(f)
}
func (p *program) publicName(f *types.Func) string {
	if len(p.linkedPackages) != 0 {
		return qualified(f)
	}
	return symbol(f)
}

// PackageSymbols includes private methods: embedding a type can promote a
// sealed method that the guest cannot name directly.
func PackageSymbols(pkg *types.Package) []string {
	var names []string
	scope := pkg.Scope()
	for _, name := range scope.Names() {
		switch obj := scope.Lookup(name).(type) {
		case *types.Func:
			if obj.Exported() && obj.Signature().TypeParams().Len() == 0 {
				names = append(names, qualified(obj))
			}
		case *types.TypeName:
			if n, ok := obj.Type().(*types.Named); ok && !obj.IsAlias() && !types.IsInterface(n) && n.TypeParams().Len() == 0 {
				for i := range n.NumMethods() {
					f := n.Method(i)
					if f.Signature().TypeParams().Len() == 0 {
						names = append(names, qualified(f))
					}
				}
			}
		}
	}
	return names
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
	return n.Obj().Pkg(), linker.Prefix + "wrapper." + prefix + n.Obj().Name() + "." + sel.Obj().Name()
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

func (p *program) importedAdapter(sel *types.Selection) (*types.Package, string) {
	if p.guest && len(p.linkedPackages) == 0 {
		if pkg, name := adapterSymbol(sel); pkg != nil && pkg.Path() == p.hostPath {
			return pkg, name
		}
	}
	return nil, ""
}

// Stable table positions for public host functions and concrete methods.
// The synthetic package and the defining package see the same set.
func (p *program) publicSymbols(pkg *types.Package) []string {
	if len(p.linkedPackages) != 0 {
		return p.bundleSymbols
	}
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
				names = append(names, name)
			}
		case *types.TypeName:
			if n, ok := obj.Type().(*types.Named); ok && !types.IsInterface(n) && n.TypeParams().Len() == 0 {
				adapters(n, func(name string, _ *types.Selection) { names = append(names, name) })
				for i := range n.NumMethods() {
					if f := n.Method(i); f.Exported() && f.Signature().TypeParams().Len() == 0 {
						names = append(names, symbol(f))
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
	set := p.root.Prog.MethodSets.MethodSet(t)
	var methods []*types.Selection
	for i := range set.Len() {
		sel := set.At(i)
		if sel.Obj().(*types.Func).Signature().TypeParams().Len() == 0 {
			methods = append(methods, sel)
		}
	}
	return methods
}

func (p *program) functions(packages []*ssa.Package) ([]*ssa.Function, error) {
	p.extern = make(map[string]*ssa.Function)
	p.exports = make(map[*ssa.Function]string)
	links := make(map[*ssa.Function]*ssa.Function)
	seen := map[*ssa.Function]bool{}
	var funcs []*ssa.Function
	add := func(fn *ssa.Function) {
		if fn == nil || seen[fn] {
			return
		}
		seen[fn] = true
		if fn.Blocks == nil {
			if p.hostPath == "" && fn.Pkg == p.root && fn.Name() != "_" {
				// RelString includes the receiver of a method. A package may
				// declare several methods and a function with the same name.
				p.extern[fn.RelString(p.root.Pkg)] = fn
			} else if p.guest && fn.Pkg != nil && p.linkedPath(fn.Pkg.Pkg.Path()) {
				p.extern[p.publicName(fn.Object().(*types.Func))] = fn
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
			if pkg != p.root && !p.publicPackage(pkg) && name != "init" {
				continue
			}
			switch m := pkg.Members[name].(type) {
			case *ssa.Function:
				// The package contains generic declarations with free type
				// parameters. Concrete instances are discovered below from
				// the operands of calls, closures and function values.
				if m.TypeParams().Len() != 0 {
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
					if p.publicPackage(pkg) && len(p.linkedPackages) != 0 {
						name = p.publicName(pkg.Pkg.Scope().Lookup(name).(*types.Func))
					}
					if prev, ok := p.exports[m]; ok && prev != name {
						return nil, fmt.Errorf("cannot export %s as both %s and %s", m, prev, name)
					}
					p.exports[m] = name
				}
			case *ssa.Type:
				n, ok := m.Type().(*types.Named)
				if !ok || types.IsInterface(n) || n.TypeParams().Len() != 0 {
					continue
				}
				if pkg == p.hostAPI && len(p.linkedPackages) == 0 {
					adapters(n, func(name string, sel *types.Selection) {
						f := pkg.Prog.MethodValue(sel)
						add(f)
						p.exports[f] = name
					})
				}
				for i := range n.NumMethods() {
					method := n.Method(i)
					if method.Signature().TypeParams().Len() != 0 {
						continue
					}
					f := pkg.Prog.FuncValue(method)
					add(f)
					if p.publicPackage(pkg) && (method.Exported() || len(p.linkedPackages) != 0) {
						p.exports[f] = p.publicName(method)
					}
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
			pkg, err := frontend.PanicRuntime(p.root.Prog)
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
			if arrayConversion {
				add(pkg.Func("newArrayPanic"))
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
		for _, b := range fn.Blocks {
			for _, inst := range b.Instrs {
				if usesScheduler(inst) {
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
					p.table = true
					if p.reflection != nil {
						p.retainReflected(x.X.Type(), add)
					}
					for _, sel := range p.interfaceMethods(x.X.Type()) {
						if _, name := p.importedAdapter(sel); name == "" {
							add(p.methodValue(sel))
						}
					}
				}
				if c, ok := inst.(*ssa.Call); ok && (c.Common().IsInvoke() || c.Common().StaticCallee() == nil && c.Common().Value != nil) {
					if _, builtin := c.Common().Value.(*ssa.Builtin); !builtin {
						p.table = true
					}
				}
				var ops [6]*ssa.Value
				for _, op := range inst.Operands(ops[:0]) {
					if f, ok := (*op).(*ssa.Function); ok {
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
							case "ReadMemStats":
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
	}
	return funcs, nil
}

// For promoted methods on *T the SSA wrapper dereferences the receiver,
// follows the embedded field path, then invokes the declared method. If
// the first field has the same offset and type, the outer pointer type
// is erased at the Wasm ABI. Never share wrappers for values (which copy
// the outer object) or between different embedded receiver types.
type promotedKey struct {
	indirect bool
	field    types.Type
	offset   int64
	method   types.Object
}

func (p *program) methodValue(sel *types.Selection) *ssa.Function {
	ptr, ok := types.Unalias(sel.Recv()).(*types.Pointer)
	if len(sel.Index()) < 2 {
		return p.root.Prog.MethodValue(sel)
	}
	if !ok {
		// Boxed structs are already passed by address. If the first hop
		// loads an embedded pointer, the wrapper can only access that
		// pointer, never modify or take the address of the enclosing value.
		st, structValue := sel.Recv().Underlying().(*types.Struct)
		if structValue {
			if _, viaPointer := types.Unalias(st.Field(sel.Index()[0]).Type()).(*types.Pointer); viaPointer {
				m := p.root.Prog.MethodSets.MethodSet(types.NewPointer(sel.Recv())).Lookup(sel.Obj().Pkg(), sel.Obj().Name())
				if m != nil && m.Obj() == sel.Obj() {
					return p.methodValue(m)
				}
			}
		}
		return p.root.Prog.MethodValue(sel)
	}
	s, ok := ptr.Elem().Underlying().(*types.Struct)
	if !ok {
		return p.root.Prog.MethodValue(sel)
	}
	index := sel.Index()[0]
	var offset int64
	if index != 0 {
		fields := make([]*types.Var, index+1)
		for i := range fields {
			fields[i] = s.Field(i)
		}
		offset = abi.Sizes.Offsetsof(fields)[index]
	}
	field := types.Unalias(s.Field(index).Type())
	pt, indirect := field.(*types.Pointer)
	if indirect {
		field = types.Unalias(pt.Elem())
	}
	k := promotedKey{indirect, field, offset, sel.Obj()}
	if fn := p.promoted[k]; fn != nil {
		return fn
	}
	if p.promoted == nil {
		p.promoted = map[promotedKey]*ssa.Function{}
	}
	fn := p.root.Prog.MethodValue(sel)
	p.promoted[k] = fn
	return fn
}
