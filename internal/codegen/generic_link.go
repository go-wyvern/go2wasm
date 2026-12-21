package codegen

import (
	"fmt"
	"go/types"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"golang.org/x/tools/go/ssa"
)

// functionName identifies concrete generic instances independently of source
// aliases and local import names. Ordinary functions keep their existing ABI.
func (p *program) functionName(fn *ssa.Function) string {
	obj, _ := fn.Object().(*types.Func)
	if obj != nil && fn.Synthetic != "" && len(fn.FreeVars) == 0 && (strings.Contains(fn.Synthetic, "wrapper") || strings.Contains(fn.Synthetic, "thunk")) {
		var recv types.Type
		if r := fn.Signature.Recv(); r != nil {
			recv = r.Type()
		} else if fn.Signature.Params().Len() != 0 {
			recv = fn.Signature.Params().At(0).Type()
		}
		if recv != nil && obj.Signature().Recv() != nil {
			for _, sel := range p.interfaceMethods(recv) {
				if (&emitter{program: p}).methodRecordKey(sel.Obj().(*types.Func)) == (&emitter{program: p}).methodRecordKey(obj) {
					if pkg, name := adapterSymbol(sel); name != "" {
						return p.packageSymbol(pkg.Path(), name)
					}
				}
			}
		}
	}
	if obj != nil && strings.HasSuffix(fn.Name(), "$bound") && obj.Signature().Recv() != nil {
		recv := types.Unalias(obj.Signature().Recv().Type())
		if ptr, ok := recv.(*types.Pointer); ok {
			recv = types.Unalias(ptr.Elem())
		}
		if named, ok := recv.(*types.Named); ok {
			name := p.packageSymbol(named.Obj().Pkg().Path(), linker.Prefix+"method."+named.Obj().Name()+"."+strings.TrimSuffix(fn.Name(), "$bound"))
			if args := named.TypeArgs(); args.Len() != 0 {
				parts := make([]string, args.Len())
				for i := range parts {
					parts[i] = genericTypeName(args.At(i))
				}
				return name + "[" + strings.Join(parts, ",") + "]"
			}
			return name
		}
	}
	if obj == nil {
		if origin := fn.Origin(); origin != nil {
			obj, _ = origin.Object().(*types.Func)
		}
	}
	if obj == nil {
		// Generated wrappers have their own ordinary code and are not
		// declarations imported from another package.
		return fn.RelString(nil)
	}
	name := p.functionSymbol(obj)
	if len(p.sharedPaths) == 0 {
		return name
	}
	args := genericArguments(fn)
	if len(args) == 0 && obj.Signature().Recv() != nil {
		recv := types.Unalias(obj.Signature().Recv().Type())
		if ptr, ok := recv.(*types.Pointer); ok {
			recv = types.Unalias(ptr.Elem())
		}
		if named, ok := recv.(*types.Named); ok && named.TypeArgs().Len() != 0 {
			args = make([]types.Type, named.TypeArgs().Len())
			for i := range args {
				args[i] = named.TypeArgs().At(i)
			}
		}
	}
	if len(args) == 0 {
		return name
	}
	parts := make([]string, len(args))
	for i, arg := range args {
		parts[i] = genericTypeName(arg)
	}
	return name + "[" + strings.Join(parts, ",") + "]"
}

// linkGenericInstances publishes reachable host specializations and checks
// guest references against that exact set. Type export data carries their
// signatures, while the executable host supplies their implementations.
func (p *program) linkGenericInstances(funcs []*ssa.Function) ([]string, error) {
	if len(p.sharedPaths) == 0 {
		return nil, nil
	}
	if p.guest {
		for _, name := range slices.Sorted(maps.Keys(p.extern)) {
			fn := p.extern[name]
			if len(genericArguments(fn)) == 0 {
				continue
			}
			if !p.sharedGenericArguments(fn) {
				return nil, fmt.Errorf("generic specialization %s requires a body for guest-owned type arguments", fn)
			}
			if _, exists := slices.BinarySearch(p.hostCallbacks, p.functionName(fn)); !exists {
				return nil, fmt.Errorf("host does not provide generic specialization %s", fn)
			}
		}
		return nil, nil
	}
	byName := make(map[string]*ssa.Function)
	var names []string
	for _, fn := range funcs {
		obj, _ := fn.Object().(*types.Func)
		if obj == nil || obj.Pkg() == nil || !p.sharedPackage(obj.Pkg().Path()) || len(genericArguments(fn)) == 0 || fn.Blocks == nil {
			continue
		}
		if !obj.Exported() && fn.Signature.Recv() == nil {
			continue
		}
		if !p.sharedGenericArguments(fn) {
			continue
		}
		name := p.functionName(fn)
		if prior := byName[name]; prior != nil {
			if !types.Identical(prior.Signature, fn.Signature) {
				return nil, fmt.Errorf("incompatible generic specialization %s", name)
			}
			continue
		}
		byName[name] = fn
		p.exports[fn] = name
		names = append(names, name)
	}
	slices.Sort(names)
	return names, nil
}

func (p *program) sharedGenericArguments(fn *ssa.Function) bool {
	seen := make(map[types.Type]bool)
	var shareable func(types.Type) bool
	shareable = func(t types.Type) bool {
		t = types.Unalias(t)
		if seen[t] {
			return true
		}
		seen[t] = true
		switch u := t.(type) {
		case *types.Basic:
			return u.Kind() != types.Invalid && u.Info()&types.IsUntyped == 0
		case *types.Named:
			obj := u.Obj()
			if pkg := obj.Pkg(); pkg != nil {
				if obj.Parent() != pkg.Scope() || !p.sharedPackage(pkg.Path()) && pkg.Path() != "runtime" && pkg.Path() != frontend.EventPath {
					return false
				}
			}
			for i := range u.TypeArgs().Len() {
				if !shareable(u.TypeArgs().At(i)) {
					return false
				}
			}
			return true
		case *types.Pointer:
			return shareable(u.Elem())
		case *types.Slice:
			return shareable(u.Elem())
		case *types.Array:
			return shareable(u.Elem())
		case *types.Chan:
			return shareable(u.Elem())
		case *types.Map:
			return shareable(u.Key()) && shareable(u.Elem())
		case *types.Struct:
			for i := range u.NumFields() {
				field := u.Field(i)
				if !field.Exported() && field.Pkg() != nil && !p.sharedPackage(field.Pkg().Path()) || !shareable(field.Type()) {
					return false
				}
			}
			return true
		case *types.Interface:
			if !u.IsMethodSet() {
				return false
			}
			for i := range u.NumMethods() {
				method := u.Method(i)
				if !method.Exported() && method.Pkg() != nil && !p.sharedPackage(method.Pkg().Path()) || !shareable(method.Type()) {
					return false
				}
			}
			return true
		case *types.Signature:
			return u.TypeParams().Len() == 0 && shareable(u.Params()) && shareable(u.Results())
		case *types.Tuple:
			for i := range u.Len() {
				if !shareable(u.At(i).Type()) {
					return false
				}
			}
			return true
		}
		return false
	}
	for _, arg := range genericArguments(fn) {
		if !shareable(arg) {
			return false
		}
	}
	return true
}

func genericArguments(fn *ssa.Function) []types.Type {
	if args := fn.TypeArgs(); len(args) != 0 {
		return args
	}
	if recv := fn.Signature.Recv(); recv != nil {
		t := types.Unalias(recv.Type())
		if ptr, ok := t.(*types.Pointer); ok {
			t = types.Unalias(ptr.Elem())
		}
		if named, ok := t.(*types.Named); ok && named.TypeArgs().Len() != 0 {
			args := make([]types.Type, named.TypeArgs().Len())
			for i := range args {
				args[i] = named.TypeArgs().At(i)
			}
			return args
		}
	}
	return nil
}

func (p *program) retainGenericReceiver(fn *ssa.Function, add func(*ssa.Function)) {
	if p.guest || len(p.sharedPaths) == 0 || fn.Signature.Recv() == nil {
		return
	}
	receiver := types.Unalias(fn.Signature.Recv().Type())
	if ptr, ok := receiver.(*types.Pointer); ok {
		receiver = types.Unalias(ptr.Elem())
	}
	named, ok := receiver.(*types.Named)
	if !ok || named.TypeArgs().Len() == 0 || named.Obj().Pkg() == nil || !p.sharedPackage(named.Obj().Pkg().Path()) || !p.sharedGenericArguments(fn) {
		return
	}
	key := genericTypeName(named)
	if p.genericReceivers[key] {
		return
	}
	if p.genericReceivers == nil {
		p.genericReceivers = make(map[string]bool)
	}
	p.genericReceivers[key] = true
	for _, typ := range []types.Type{named, types.NewPointer(named)} {
		p.sharedConcreteTypes = append(p.sharedConcreteTypes, typ)
		for _, sel := range p.interfaceMethods(typ) {
			method := p.methodValue(sel)
			add(method)
			name := p.functionName(method)
			if pkg, adapter := adapterSymbol(sel); adapter != "" {
				name = p.packageSymbol(pkg.Path(), adapter)
			}
			p.exports[method] = name
		}
	}
}

// A canonical spelling follows Go type identity, including the declaring
// package of private fields and methods. Alias spellings and parameter names
// do not affect it. Named types stop recursion through their definitions.
func genericTypeName(t types.Type) string {
	switch u := types.Unalias(t).(type) {
	case *types.Basic:
		if u.Kind() == types.UnsafePointer {
			return "unsafe.Pointer"
		}
		return types.Typ[u.Kind()].Name()
	case *types.Named:
		obj := u.Obj()
		name := obj.Name()
		if obj.Pkg() != nil {
			name = obj.Pkg().Path() + "." + name
		}
		if args := u.TypeArgs(); args.Len() > 0 {
			parts := make([]string, args.Len())
			for i := range parts {
				parts[i] = genericTypeName(args.At(i))
			}
			name += "[" + strings.Join(parts, ",") + "]"
		}
		return name
	case *types.Pointer:
		return "*" + genericTypeName(u.Elem())
	case *types.Slice:
		return "[]" + genericTypeName(u.Elem())
	case *types.Array:
		return "[" + strconv.FormatInt(u.Len(), 10) + "]" + genericTypeName(u.Elem())
	case *types.Map:
		return "map[" + genericTypeName(u.Key()) + "]" + genericTypeName(u.Elem())
	case *types.Chan:
		return "chan" + strconv.Itoa(int(u.Dir())) + "(" + genericTypeName(u.Elem()) + ")"
	case *types.Struct:
		var fields []string
		for i := range u.NumFields() {
			field := u.Field(i)
			name := genericObjectName(field)
			if field.Embedded() {
				name = "embedded:" + name
			}
			fields = append(fields, name+":"+genericTypeName(field.Type())+strconv.Quote(u.Tag(i)))
		}
		return "struct{" + strings.Join(fields, ";") + "}"
	case *types.Interface:
		var methods []string
		for i := range u.NumMethods() {
			method := u.Method(i)
			methods = append(methods, genericObjectName(method)+genericTypeName(method.Type()))
		}
		slices.Sort(methods)
		return "interface{" + strings.Join(methods, ";") + "}"
	case *types.Signature:
		prefix := "func"
		if u.Variadic() {
			prefix += "..."
		}
		return prefix + genericTypeName(u.Params()) + genericTypeName(u.Results())
	case *types.Tuple:
		var parts []string
		for i := range u.Len() {
			parts = append(parts, genericTypeName(u.At(i).Type()))
		}
		return "(" + strings.Join(parts, ",") + ")"
	default:
		return types.TypeString(t, func(pkg *types.Package) string { return pkg.Path() })
	}
}

func genericObjectName(obj types.Object) string {
	if !obj.Exported() && obj.Pkg() != nil {
		return obj.Pkg().Path() + "." + obj.Name()
	}
	return obj.Name()
}
