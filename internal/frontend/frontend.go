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

	"github.com/go-wyvern/go2wasm/internal/abi"
	"golang.org/x/tools/go/ssa"
)

// Build uses the wasm32 data model throughout type checking and code generation.
func Build(sources map[string][]byte) (*ssa.Package, error) {
	return build(sources, false)
}

// BuildRuntime accepts body-less declarations for the private Wasm intrinsics.
func BuildRuntime(sources map[string][]byte) (*ssa.Package, error) {
	return build(sources, true)
}

func build(sources map[string][]byte, runtime bool) (*ssa.Package, error) {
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
	conf := types.Config{Sizes: abi.Sizes, Importer: &runtimeImporter{}}
	pkg, err := conf.Check(files[0].Name.Name, fset, files, info)
	if err != nil {
		return nil, err
	}
	prog := ssa.NewProgram(fset, ssa.BareInits)
	for _, dep := range pkg.Imports() {
		prog.CreatePackage(dep, nil, nil, true)
	}
	p := prog.CreatePackage(pkg, files, info, false)
	p.Build()
	return p, nil
}

// Only the GC entry point is available. The target never imports the host
// Go runtime or reads export data from the developer's machine.
type runtimeImporter struct{ pkg *types.Package }

func (i *runtimeImporter) Import(path string) (*types.Package, error) {
	if path != "runtime" {
		return nil, fmt.Errorf("unsupported import %q", path)
	}
	if i.pkg == nil {
		i.pkg = types.NewPackage(path, path)
		sig := types.NewSignatureType(nil, nil, nil, nil, nil, false)
		i.pkg.Scope().Insert(types.NewFunc(token.NoPos, i.pkg, "GC", sig))
		i.pkg.MarkComplete()
	}
	return i.pkg, nil
}
