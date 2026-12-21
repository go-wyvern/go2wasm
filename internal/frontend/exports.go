package frontend

import (
	"bytes"
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"golang.org/x/tools/go/gcexportdata"
	"golang.org/x/tools/go/ssa"
)

// ExportPackages encodes each package under its original import path. The
// data contains types and declarations, including private types reachable
// through the public API. It does not contain generic function bodies.
// A nil fset omits source positions, so moving declarations or changing
// function bodies does not affect the result. Parameter names remain encoded.
func ExportPackages(fset *token.FileSet, packages []*types.Package) (map[string][]byte, error) {
	byPath := make(map[string]*types.Package, len(packages))
	for _, pkg := range packages {
		if pkg == nil || pkg.Path() == "" || pkg == types.Unsafe || !pkg.Complete() {
			return nil, fmt.Errorf("invalid package for type export")
		}
		if old := byPath[pkg.Path()]; old != nil && old != pkg {
			return nil, fmt.Errorf("conflicting type export package %q", pkg.Path())
		}
		byPath[pkg.Path()] = pkg
	}
	result := make(map[string][]byte, len(byPath))
	for _, path := range slices.Sorted(maps.Keys(byPath)) {
		var out bytes.Buffer
		if err := gcexportdata.Write(&out, fset, byPath[path]); err != nil {
			return nil, fmt.Errorf("export package %q: %w", path, err)
		}
		result[path] = out.Bytes()
	}
	return result, nil
}

// ReadExportPackages reads a package graph using one shared package cache.
// imports may supply compiler-owned packages such as runtime and unsafe.
// The returned map also includes packages referenced by the data. Every
// supplied data entry is fully imported. Referenced packages without their
// own data can remain incomplete and need a definition before ordinary use.
// The imports map is copied, while its package objects retain their identity.
func ReadExportPackages(fset *token.FileSet, data map[string][]byte, imports map[string]*types.Package) (map[string]*types.Package, error) {
	if fset == nil {
		fset = token.NewFileSet()
	}
	cache := maps.Clone(imports)
	if cache == nil {
		cache = make(map[string]*types.Package)
	}
	cache["unsafe"] = types.Unsafe
	for _, path := range slices.Sorted(maps.Keys(data)) {
		if path == "" || path == "unsafe" {
			return nil, fmt.Errorf("invalid type export path %q", path)
		}
		if pkg := imports[path]; pkg != nil && pkg.Complete() {
			return nil, fmt.Errorf("type export conflicts with initialized package %q", path)
		}
		if _, err := gcexportdata.Read(bytes.NewReader(data[path]), fset, cache, path); err != nil {
			return nil, fmt.Errorf("import package %q: %w", path, err)
		}
	}
	return cache, nil
}

// PrepareGuestPackages installs the host's package declarations without
// compiling their sources. A caller may prepare additional guest-owned
// imports before the entry package is available. The returned build is
// private to one guest, matching PrepareGuest's frontend behavior.
func PrepareGuestPackages(packages map[string]map[string][]byte, exports map[string][]byte, imports []string) (func(map[string][]byte) (*ssa.Package, error), error) {
	return PrepareGuestPackagesModel(packages, exports, imports, abi.Model{})
}

func PrepareGuestPackagesModel(packages map[string]map[string][]byte, exports map[string][]byte, imports []string, model abi.Model) (func(map[string][]byte) (*ssa.Package, error), error) {
	i, err := importerForPackagesModel(packages, exports, nil, model)
	if err != nil {
		return nil, err
	}
	if err := i.prepare(imports); err != nil {
		return nil, err
	}
	return func(files map[string][]byte) (*ssa.Package, error) {
		return i.root(files, false)
	}, nil
}

// PrepareGuestsPackages reuses checked declarations and selected guest
// dependencies, creating an independent SSA program for each guest.
func PrepareGuestsPackages(packages map[string]map[string][]byte, exports map[string][]byte, imports []string) (func(map[string][]byte) (*ssa.Package, error), error) {
	return PrepareGuestsPackagesModel(packages, exports, imports, abi.Model{})
}

func PrepareGuestsPackagesModel(packages map[string]map[string][]byte, exports map[string][]byte, imports []string, model abi.Model) (func(map[string][]byte) (*ssa.Package, error), error) {
	var deps []dependency
	first, err := importerForPackagesModel(packages, exports, &deps, model)
	if err != nil {
		return nil, err
	}
	if err := first.prepare(imports); err != nil {
		return nil, err
	}
	first.snapshot = nil
	var positions []*token.File
	first.prog.Fset.Iterate(func(f *token.File) bool {
		positions = append(positions, f)
		return true
	})
	checked := maps.Clone(first.checked)
	return func(files map[string][]byte) (*ssa.Package, error) {
		i := first
		first = nil
		if i == nil {
			i = newImporter(packages)
			i.model = model
			i.prog.Fset.AddExistingFiles(positions...)
			i.checked = maps.Clone(checked)
			for _, d := range deps {
				i.register(d, true)
			}
		}
		return i.root(files, false)
	}, nil
}

func importerForPackages(packages map[string]map[string][]byte, exports map[string][]byte, snapshot *[]dependency) (*importer, error) {
	return importerForPackagesModel(packages, exports, snapshot, abi.Model{})
}

func importerForPackagesModel(packages map[string]map[string][]byte, exports map[string][]byte, snapshot *[]dependency, model abi.Model) (*importer, error) {
	i := newImporter(packages)
	i.model = model
	i.snapshot = snapshot
	for path := range exports {
		if _, conflict := packages[path]; conflict || path == "runtime" || path == EventPath || path == ConsolePath || path == "unsafe" {
			return nil, fmt.Errorf("conflicting host import path %q", path)
		}
	}
	// Exported declarations may refer to compiler-owned runtime types.
	// Install their real definitions before decoding those references.
	for _, path := range []string{"unsafe", "runtime", EventPath} {
		if _, err := i.Import(path); err != nil {
			return nil, err
		}
	}
	decoded, err := ReadExportPackages(i.prog.Fset, exports, i.checked)
	if err != nil {
		return nil, err
	}
	seen := make(map[*types.Package]bool)
	var install func(*types.Package) error
	install = func(pkg *types.Package) error {
		if seen[pkg] {
			return nil
		}
		seen[pkg] = true
		if i.prog.Package(pkg) != nil {
			return nil
		}
		if !pkg.Complete() {
			return fmt.Errorf("missing host type export for package %q", pkg.Path())
		}
		for _, dep := range pkg.Imports() {
			if err := install(dep); err != nil {
				return err
			}
		}
		i.register(dependency{pkg: pkg}, true)
		i.checked[pkg.Path()] = pkg
		return nil
	}
	for _, path := range slices.Sorted(maps.Keys(exports)) {
		if err := install(decoded[path]); err != nil {
			return nil, err
		}
	}
	return i, nil
}
