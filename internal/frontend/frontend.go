// Package frontend builds Go SSA from an in-memory, single-package source set.
package frontend

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"golang.org/x/tools/go/ssa"
)

// Build uses the wasm32 data model throughout type checking and code generation.
func Build(sources map[string][]byte) (*ssa.Package, error) {
	return build(sources, false, nil)
}

// BuildRuntime accepts body-less declarations for the private Wasm intrinsics.
func BuildRuntime(sources map[string][]byte) (*ssa.Package, error) {
	return build(sources, true, nil)
}

// BuildGuest exposes the host's declarations to go/types without loading its
// source or compiling a second copy of the host package.
func BuildGuest(sources map[string][]byte, api string) (*ssa.Package, error) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "host.go", api, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("invalid host declarations: %w", err)
	}
	if file.Name.Name != "host" {
		return nil, fmt.Errorf("expected package host in host declarations")
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.TYPE {
				continue
			}
		case *ast.FuncDecl:
			if d.Recv == nil && d.Body == nil && d.Name.IsExported() {
				continue
			}
		}
		return nil, fmt.Errorf("invalid host declaration at %v", fset.Position(decl.Pos()))
	}
	conf := types.Config{Sizes: abi.Sizes}
	host, err := conf.Check("host", fset, []*ast.File{file}, nil)
	if err != nil {
		return nil, fmt.Errorf("invalid host declarations: %w", err)
	}
	return build(sources, false, host)
}

func build(sources map[string][]byte, runtime bool, host *types.Package) (*ssa.Package, error) {
	if len(sources) == 0 {
		return nil, fmt.Errorf("no Go source files")
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		f, err := parser.ParseFile(fset, name, sources[name], parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, decl := range f.Decls {
			switch d := decl.(type) {
			case *ast.FuncDecl:
				var feature string
				switch {
				case d.Recv != nil:
					feature = "methods"
				case d.Type.TypeParams != nil:
					feature = "generic functions"
				case d.Body == nil && !runtime:
					feature = "external declarations"
				}
				if feature != "" {
					return nil, fmt.Errorf("%s: %s: %s are unsupported", fset.Position(d.Pos()), d.Name, feature)
				}
			}
		}
		files = append(files, f)
	}
	info := &types.Info{
		Types:        make(map[ast.Expr]types.TypeAndValue),
		Defs:         make(map[*ast.Ident]types.Object),
		Uses:         make(map[*ast.Ident]types.Object),
		Implicits:    make(map[ast.Node]types.Object),
		Instances:    make(map[*ast.Ident]types.Instance),
		Scopes:       make(map[ast.Node]*types.Scope),
		Selections:   make(map[*ast.SelectorExpr]*types.Selection),
		FileVersions: make(map[*ast.File]string),
	}
	conf := types.Config{Sizes: abi.Sizes, Importer: &importer{host: host}}
	path := files[0].Name.Name
	if host != nil {
		path = "guest"
	}
	pkg, err := conf.Check(path, fset, files, info)
	if err != nil {
		return nil, err
	}
	// The host has already been initialized by its own Wasm start function.
	// BareInits keeps the guest initializer local to the guest package.
	prog := ssa.NewProgram(fset, ssa.BareInits)
	for _, dep := range pkg.Imports() {
		prog.CreatePackage(dep, nil, nil, true)
	}
	p := prog.CreatePackage(pkg, files, info, false)
	p.Build()
	return p, nil
}

// Import only synthetic declarations, never local Go export data.
type importer struct{ host, runtime *types.Package }

func (i *importer) Import(path string) (*types.Package, error) {
	if path == "host" && i.host != nil {
		return i.host, nil
	}
	if path != "runtime" {
		return nil, fmt.Errorf("unsupported import %q", path)
	}
	if i.runtime == nil {
		i.runtime = types.NewPackage(path, path)
		sig := types.NewSignatureType(nil, nil, nil, nil, nil, false)
		i.runtime.Scope().Insert(types.NewFunc(token.NoPos, i.runtime, "GC", sig))
		i.runtime.MarkComplete()
	}
	return i.runtime, nil
}

// HostAPI describes the exported functions and the types needed to call them.
// Names of parameters and results, source locations, and private implementation
// details are deliberately absent so body-only changes preserve the contract.
func HostAPI(pkg *ssa.Package) (string, error) {
	decls := make(declarations)
	scope := pkg.Pkg.Scope()
	var funcs strings.Builder
	for _, name := range scope.Names() {
		fn, ok := scope.Lookup(name).(*types.Func)
		if !ok || !fn.Exported() {
			continue
		}
		sig, err := decls.signature(fn.Signature())
		if err != nil {
			return "", fmt.Errorf("host.%s: %w", name, err)
		}
		fmt.Fprintf(&funcs, "func %s%s\n", name, sig)
	}
	var api strings.Builder
	api.WriteString("package host\n")
	for _, name := range slices.Sorted(maps.Keys(decls)) {
		fmt.Fprintf(&api, "type %s %s\n", name, decls[name])
	}
	api.WriteString(funcs.String())
	return api.String(), nil
}

type declarations map[string]string

func (d declarations) signature(sig *types.Signature) (string, error) {
	if sig.TypeParams().Len() != 0 {
		return "", fmt.Errorf("unsupported generic function %s", sig)
	}
	var b strings.Builder
	for i, tuple := range []*types.Tuple{sig.Params(), sig.Results()} {
		if i == 1 {
			if tuple.Len() == 0 {
				break
			}
			b.WriteByte(' ')
		}
		b.WriteByte('(')
		for j := range tuple.Len() {
			if j > 0 {
				b.WriteString(", ")
			}
			t := tuple.At(j).Type()
			if i == 0 && sig.Variadic() && j == tuple.Len()-1 {
				b.WriteString("...")
				t = t.(*types.Slice).Elem()
			}
			value, err := d.expr(t)
			if err != nil {
				return "", err
			}
			b.WriteString(value)
		}
		b.WriteByte(')')
	}
	return b.String(), nil
}

// Reserve each name before descending into its definition. Recursive
// pointers, slices and callbacks can then refer back to a pending type.
func (d declarations) define(name *types.TypeName, rhs types.Type, prefix string) (string, error) {
	n := name.Name()
	if _, ok := d[n]; !ok {
		d[n] = ""
		value, err := d.expr(rhs)
		if err != nil {
			return "", err
		}
		d[n] = prefix + value
	}
	return n, nil
}

func (d declarations) expr(t types.Type) (string, error) {
	if abi.Size(t) < 0 {
		return "", fmt.Errorf("invalid or oversized wasm32 type %s", t)
	}
	switch u := t.(type) {
	case *types.Named:
		if u.TypeParams().Len() == 0 {
			return d.define(u.Obj(), u.Underlying(), "")
		}
	case *types.Alias:
		if u.TypeParams().Len() == 0 {
			return d.define(u.Obj(), u.Rhs(), "= ")
		}
	case *types.Basic:
		if u.Info()&(types.IsBoolean|types.IsInteger|types.IsFloat) != 0 {
			return u.Name(), nil
		}
	case *types.Pointer:
		el, err := d.expr(u.Elem())
		return "*" + el, err
	case *types.Slice:
		el, err := d.expr(u.Elem())
		return "[]" + el, err
	case *types.Array:
		if u.Len() > 1<<31-1 {
			return "", fmt.Errorf("array length overflows int")
		}
		el, err := d.expr(u.Elem())
		return fmt.Sprintf("[%d]%s", u.Len(), el), err
	case *types.Struct:
		fields := make([]string, u.NumFields())
		for i := range fields {
			f := u.Field(i)
			field, err := d.expr(f.Type())
			if err != nil {
				return "", err
			}
			if !f.Embedded() {
				field = f.Name() + " " + field
			}
			if tag := u.Tag(i); tag != "" {
				field += fmt.Sprintf(" %q", tag)
			}
			fields[i] = field
		}
		return "struct{" + strings.Join(fields, "; ") + "}", nil
	case *types.Signature:
		sig, err := d.signature(u)
		return "func" + sig, err
	}
	return "", fmt.Errorf("unsupported host type %s", t)
}
