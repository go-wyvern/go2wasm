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

const panicImports = `package runtime
func newArrayPanic(have, want int) *any
func newAssertionPanic(source, concrete, target, missing string) *any
func newBoundsPanic(limit int, lo, hi, max uint64, flags int) *any
func newFault(code int, name string) *any
func newMethodPanic(message string) *any
func newPanic(value any, code int) *any
`

// LinkedGuests uses the self-contained exports of the packages imported
// directly by the guest. Referenced named types from other packages are
// already in those exports. Install their partial scopes for SSA as well.
// A source dependency or a reference to runtime types needs the full importer.
func LinkedGuests(primary string, paths []string, load func(string) ([]byte, error), model abi.Model) (func(map[string][]byte) (*ssa.Package, error), error) {
	// The primary package is the host API selected by the builder. Prepare
	// its public declarations once. Other imports depend on guest source.
	first := newImporter(nil)
	first.model = model
	fset := first.prog.Fset
	data, err := load(primary)
	if err != nil {
		return nil, err
	}
	base, err := ReadExportPackages(fset, map[string][]byte{primary: data}, nil)
	if err != nil {
		return nil, err
	}
	if base["runtime"] != nil || base[EventPath] != nil {
		return nil, nil
	}
	first.register(dependency{pkg: base[primary]}, true)
	// Prepare the primary API's concrete method sets once. Guest types
	// that embed the API use these same method sets during linking.
	scope := base[primary].Scope()
	for _, name := range scope.Names() {
		obj, ok := scope.Lookup(name).(*types.TypeName)
		if !ok || !obj.Exported() {
			continue
		}
		if n, ok := obj.Type().(*types.Named); ok && n.TypeParams().Len() == 0 && !types.IsInterface(n) && n.NumMethods() > 0 {
			first.prog.MethodSets.MethodSet(n)
		}
	}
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
		// Keep the prepared primary package for its first actual importer.
		// An import-free program must not evict these declarations.
		var i *importer
		var initial map[string]*types.Package
		if first != nil && slices.Contains(imports, primary) {
			i, initial = first, base
			first, base = nil, nil
		} else {
			i = newImporter(nil)
			i.model = model
		}
		if checked == nil || !slices.Equal(previous, imports) {
			exports := make(map[string][]byte, len(imports))
			for _, path := range imports {
				if initial != nil && path == primary {
					continue
				}
				data, err := load(path)
				if err != nil {
					return nil, err
				}
				exports[path] = data
			}
			pkgs, err := ReadExportPackages(i.prog.Fset, exports, initial)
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
		if _, err := i.source("runtime", map[string][]byte{"panic.go": []byte(panicImports)}, true, true); err != nil {
			return nil, err
		}
		return i.root(files, false)
	}, nil
}
