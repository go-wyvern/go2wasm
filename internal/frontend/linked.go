package frontend

import (
	"bytes"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"golang.org/x/tools/go/ssa"
)

// Hosts exporting these helpers already contain the panic implementations.
// A guest without an explicit runtime dependency needs only their signatures.
var SharedPanicFunctions = []string{"newArrayPanic", "newAssertionPanic", "newBoundsPanic", "newFault", "newMethodPanic", "newPanic"}

// These runtime declarations have no bodies in the guest. Install them
// directly instead of parsing and checking a synthetic source file for each
// compilation. The signatures are checked against the runtime in tests.
func panicDeclarations() *types.Package {
	pkg := types.NewPackage("runtime", "runtime")
	anyType := types.Universe.Lookup("any").Type()
	result := types.NewTuple(types.NewVar(token.NoPos, pkg, "", types.NewPointer(anyType)))
	declare := func(name string, params ...types.Type) {
		args := make([]*types.Var, len(params))
		for j, t := range params {
			args[j] = types.NewVar(token.NoPos, pkg, "", t)
		}
		sig := types.NewSignatureType(nil, nil, nil, types.NewTuple(args...), result, false)
		pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, name, sig))
	}
	i, u, s := types.Typ[types.Int], types.Typ[types.Uint64], types.Typ[types.String]
	declare("newArrayPanic", i, i)
	declare("newAssertionPanic", s, s, s, s)
	declare("newBoundsPanic", i, u, u, u, i)
	declare("newFault", i, s)
	declare("newMethodPanic", s)
	declare("newPanic", anyType, i)
	pkg.MarkComplete()
	return pkg
}

// LinkedGuests uses the self-contained exports of the packages imported
// directly by the guest. Referenced named types from other packages are
// already in those exports. Install their partial scopes for SSA as well.
// A source dependency or a reference to runtime types needs the full importer.
func LinkedGuests(paths []string, load func(string) ([]byte, error), model abi.Model) (func(map[string][]byte) (*ssa.Package, error), error) {
	// Decode only the declarations the source imports. Preparing a host does
	// not need a speculative package graph or any SSA method sets.
	var previous []string
	var checked map[string]*types.Package
	var positions []*token.File
	return func(files map[string][]byte) (*ssa.Package, error) {
		var imports []string
		for _, name := range slices.Sorted(maps.Keys(files)) {
			data := files[name]
			if strings.HasPrefix(name, EmbedPrefix) {
				continue
			}
			// Linkname can reference runtime.memmove without an explicit import.
			if bytes.Contains(data, []byte("//go:linkname")) {
				return nil, nil
			}
			file, err := parser.ParseFile(token.NewFileSet(), name, data, parser.ImportsOnly|parser.SkipObjectResolution)
			if err != nil {
				return nil, err
			}
			for _, spec := range file.Imports {
				path, err := strconv.Unquote(spec.Path.Value)
				if err != nil {
					return nil, err
				}
				if path == "unsafe" {
					continue
				}
				if _, ok := slices.BinarySearch(paths, path); !ok {
					return nil, nil
				}
				imports = append(imports, path)
			}
		}
		slices.Sort(imports)
		imports = slices.Compact(imports)
		i := newImporter(nil)
		i.model = model
		if checked == nil || !slices.Equal(previous, imports) {
			exports := make(map[string][]byte, len(imports))
			for _, path := range imports {
				data, err := load(path)
				if err != nil {
					return nil, err
				}
				exports[path] = data
			}
			pkgs, err := ReadExportPackages(i.prog.Fset, exports, nil)
			if err != nil {
				return nil, err
			}
			if pkgs["runtime"] != nil || pkgs[EventPath] != nil {
				return nil, nil
			}
			positions = nil
			i.prog.Fset.Iterate(func(f *token.File) bool { positions = append(positions, f); return true })
			previous, checked = imports, pkgs
		} else {
			i.prog.Fset.AddExistingFiles(positions...)
		}
		i.checked = maps.Clone(checked)
		for _, path := range slices.Sorted(maps.Keys(checked)) {
			if i.prog.Package(checked[path]) == nil {
				i.register(dependency{pkg: checked[path]}, true)
			}
		}
		i.register(dependency{pkg: panicDeclarations()}, true)
		return i.root(files, false)
	}, nil
}
