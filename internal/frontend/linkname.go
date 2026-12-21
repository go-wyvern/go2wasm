package frontend

import (
	"fmt"
	"go/ast"
	"go/types"
	"strconv"
	"strings"

	"golang.org/x/tools/go/ssa"
)

// A two-argument linkname declaration can refer to a Go function or method
// in an imported package. Never resolve Wasm imports or private intrinsics.
func linkname(decl *ast.FuncDecl) (string, error) {
	if decl.Doc == nil {
		return "", nil
	}
	target := ""
	for _, comment := range decl.Doc.List {
		if !strings.HasPrefix(comment.Text, "//go:linkname") {
			continue
		}
		fields := strings.Fields(comment.Text)
		if fields[0] != "//go:linkname" {
			continue
		}
		if len(fields) != 3 || fields[1] != decl.Name.Name || decl.Recv != nil || target != "" {
			return "", fmt.Errorf("invalid go:linkname for %s", decl.Name.Name)
		}
		target = fields[2]
	}
	return target, nil
}

func checkExternal(f *ast.File, d *ast.FuncDecl, extern bool) error {
	target, err := linkname(d)
	if err != nil {
		return err
	}
	if target == "" {
		if !extern {
			return fmt.Errorf("%s: external declarations are unsupported", d.Name)
		}
		return nil
	}
	for _, imp := range f.Imports {
		if s, _ := strconv.Unquote(imp.Path.Value); s == "unsafe" {
			return nil
		}
	}
	return fmt.Errorf("go:linkname requires importing unsafe")
}

// LinkTarget looks up a bare declaration before lowering. A method's first
// argument is the explicit receiver in the declaring function's signature.
func LinkTarget(fn *ssa.Function) (*ssa.Function, error) {
	d, ok := fn.Syntax().(*ast.FuncDecl)
	if !ok || d.Body != nil {
		return fn, nil
	}
	remote, err := linkname(d)
	if err != nil || remote == "" {
		return fn, err
	}
	var owner *types.Package
	for _, pkg := range fn.Pkg.Pkg.Imports() {
		if strings.HasPrefix(remote, pkg.Path()+".") && (owner == nil || len(pkg.Path()) > len(owner.Path())) {
			owner = pkg
		}
	}
	var target *ssa.Function
	if remote == "runtime.memmove" {
		pkg, err := PanicRuntime(fn.Prog)
		if err != nil {
			return nil, err
		}
		target = pkg.Func("memmove")
	} else if owner != nil && owner != types.Unsafe && owner.Path() != "runtime" && owner.Path() != EventPath && owner.Path() != ConsolePath {
		target = lookupLink(fn.Prog.Package(owner), remote[len(owner.Path())+1:])
	}
	if target == nil || target.Blocks == nil || target.TypeParams().Len() != 0 || target.Name() == "init" {
		return nil, fmt.Errorf("go:linkname %s: no imported Go definition for %s", fn.Name(), remote)
	}
	if !linkSignature(fn.Signature, target.Signature) {
		return nil, fmt.Errorf("go:linkname %s: incompatible signature for %s", fn.Name(), remote)
	}
	return target, nil
}

// Use only declared methods. A promoted method needs a wrapper that
// adjusts the receiver before making the call.
func lookupLink(pkg *ssa.Package, name string) *ssa.Function {
	recv, method, ok := strings.Cut(name, ".")
	if !ok {
		return pkg.Func(name)
	}
	ptr := strings.HasPrefix(recv, "(*") && strings.HasSuffix(recv, ")")
	if ptr {
		recv = recv[2 : len(recv)-1]
	}
	t := pkg.Type(recv)
	if t == nil {
		return nil
	}
	n, ok := t.Type().(*types.Named)
	if !ok || n.TypeParams().Len() != 0 {
		return nil
	}
	for i := range n.NumMethods() {
		m := n.Method(i)
		_, pointer := m.Signature().Recv().Type().(*types.Pointer)
		if m.Name() == method && pointer == ptr {
			return pkg.Prog.FuncValue(m)
		}
	}
	return nil
}

func linkSignature(local, remote *types.Signature) bool {
	params := remote.Params()
	if remote.Recv() != nil {
		all := []*types.Var{remote.Recv()}
		for i := range params.Len() {
			all = append(all, params.At(i))
		}
		params = types.NewTuple(all...)
	}
	pairs := make(map[[2]types.Type]bool)
	return local.Variadic() == remote.Variadic() && linkType(local.Params(), params, pairs) && linkType(local.Results(), remote.Results(), pairs)
}

// Go packages may mirror private types. Check their layout recursively,
// preserving pointer positions and distinguishing pointer and scalar fields.
func linkType(a, b types.Type, seen map[[2]types.Type]bool) bool {
	if types.Identical(a, b) {
		return true
	}
	a, b = a.Underlying(), b.Underlying()
	if types.Identical(a, b) {
		return true
	}
	key := [2]types.Type{a, b}
	if seen[key] {
		return true
	}
	seen[key] = true
	switch a := a.(type) {
	case *types.Tuple:
		t, ok := b.(*types.Tuple)
		if !ok || a.Len() != t.Len() {
			return false
		}
		for i := range a.Len() {
			if !linkType(a.At(i).Type(), t.At(i).Type(), seen) {
				return false
			}
		}
		return true
	case *types.Struct:
		t, ok := b.(*types.Struct)
		if !ok || a.NumFields() != t.NumFields() {
			return false
		}
		for i := range a.NumFields() {
			if !linkType(a.Field(i).Type(), t.Field(i).Type(), seen) {
				return false
			}
		}
		return true
	case *types.Array:
		t, ok := b.(*types.Array)
		return ok && t.Len() == a.Len() && linkType(a.Elem(), t.Elem(), seen)
	case *types.Pointer:
		t, ok := b.(*types.Pointer)
		return ok && linkType(a.Elem(), t.Elem(), seen)
	case *types.Slice:
		t, ok := b.(*types.Slice)
		return ok && linkType(a.Elem(), t.Elem(), seen)
	}
	return false
}
