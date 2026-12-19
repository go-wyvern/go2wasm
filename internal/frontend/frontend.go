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

	"golang.org/x/tools/go/ssa"
)

// Build uses the wasm32 data model throughout type checking and code generation.
// Reject package initialization until the backend can preserve its effects.
func Build(sources map[string][]byte) (*ssa.Package, error) {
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
			case *ast.GenDecl:
				if d.Tok == token.IMPORT || d.Tok == token.VAR {
					return nil, fmt.Errorf("%s: unsupported package-level %s", fset.Position(d.Pos()), d.Tok)
				}
			case *ast.FuncDecl:
				var feature string
				switch {
				case d.Recv != nil:
					feature = "methods"
				case d.Type.TypeParams != nil:
					feature = "generic functions"
				case d.Body == nil:
					feature = "external declarations"
				case d.Name.Name == "init":
					feature = "package initializers"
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
	conf := types.Config{Sizes: &types.StdSizes{WordSize: 4, MaxAlign: 8}}
	pkg, err := conf.Check(files[0].Name.Name, fset, files, info)
	if err != nil {
		return nil, err
	}
	prog := ssa.NewProgram(fset, ssa.BareInits)
	p := prog.CreatePackage(pkg, files, info, false)
	p.Build()
	return p, nil
}
