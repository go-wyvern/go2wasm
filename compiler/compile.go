// Package compiler builds standalone and linked WebAssembly modules from Go source.
// It has no dependency on an execution engine.
package compiler

import (
	"fmt"
	"go/types"
	"maps"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/codegen"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/mod/module"
	"golang.org/x/tools/go/ssa"
)

// EmbedPrefix marks an asset in a source map. Supply go list EmbedFiles as
// EmbedPrefix + the slash-separated package-relative path. A .go file used
// as both source and data must also have a separate unprefixed source entry.
const EmbedPrefix = frontend.EmbedPrefix

// Engine selects sources and compile-time options.
type Engine struct {
	IntBits int

	// WallClock binds time.Now to the optional system-clock service.
	WallClock bool

	// MaxMemoryPages overrides the linear memory maximum in 64 KiB pages.
	// Zero keeps the default: 1 GiB standalone, 256 MiB for linked modules.
	// A guest always inherits its host's maximum.
	MaxMemoryPages int

	// Packages maps import paths to their selected input files.
	Packages map[string]map[string][]byte
	// HostPath defaults to "host".
	HostPath string
	// GOROOT enables the read-only /goroot service when nonempty.
	// The execution environment supplies the files.
	GOROOT string
}

// New returns an engine with default options. The zero value is usable.
func New() *Engine { return &Engine{} }

func (e *Engine) validateMemoryPages() error {
	if e.MaxMemoryPages < 0 || e.MaxMemoryPages > wasm.MaxMemoryPages {
		return fmt.Errorf("unsupported maximum memory pages %d (limit %d)", e.MaxMemoryPages, wasm.MaxMemoryPages)
	}
	return nil
}

// HostInterface extracts just the public type and link metadata of a host.
// Pass the result to CompileGuest or PrepareGuests when the compiler runs
// separately. Instantiation still requires the original executable host.
func HostInterface(host []byte) ([]byte, error) {
	if _, err := linker.Read(host, linker.Host); err != nil {
		return nil, err
	}
	payload, err := wasm.ReadContract(host)
	if err != nil {
		return nil, err
	}
	return wasm.Encode(wasm.Module{Contract: payload}), nil
}

// Compile builds one Go source file into a standalone Wasm module.
func (e *Engine) Compile(filename string, src []byte) ([]byte, error) {
	return e.CompileFiles(map[string][]byte{filename: src})
}

// CompileFiles builds all supplied Go files as one package. Callers are
// responsible for selecting files, including any build constraints.
// Bodyless declarations in this package become typed "go2wasm.extern"
// imports. A Wasm host must provide them before instantiation. The built-in
// runner does not supply implementations of external declarations.
func (e *Engine) CompileFiles(files map[string][]byte) ([]byte, error) {
	if err := e.validateMemoryPages(); err != nil {
		return nil, err
	}
	if e.IntBits != 0 && e.IntBits != 32 && e.IntBits != 64 {
		return nil, fmt.Errorf("unsupported Go integer width %d", e.IntBits)
	}
	model := abi.Model{IntBits: e.IntBits}
	pkg, err := frontend.BuildStandaloneModel(files, e.Packages, model)
	if err != nil {
		return nil, err
	}
	m, err := codegen.LowerModel(pkg, nil, linker.Contract{}, e.GOROOT != "", model, e.WallClock)
	if err != nil {
		return nil, err
	}
	if e.MaxMemoryPages != 0 && m.MemoryPages > e.MaxMemoryPages {
		return nil, fmt.Errorf("initial memory requires %d pages, maximum is %d", m.MemoryPages, e.MaxMemoryPages)
	}
	m.MaxMemoryPages = e.MaxMemoryPages
	return wasm.Encode(m), nil
}

// CompileHost builds an independent host with a versioned public API.
func (e *Engine) CompileHost(files map[string][]byte) ([]byte, error) {
	if err := e.validateMemoryPages(); err != nil {
		return nil, err
	}
	pkg, err := frontend.BuildPackageModel(files, e.Packages, "", "", abi.Model{IntBits: e.IntBits})
	if err != nil {
		return nil, err
	}
	path := e.HostPath
	if path == "" {
		path = linker.Host
	}
	return emitHost(pkg, pkg, path, abi.Model{IntBits: e.IntBits}, e.WallClock, e.MaxMemoryPages)
}

// CompileHostPackage builds an application host exposing one of its imported
// packages to guests. The application must import path directly or transitively.
// Exported application functions remain callable from Wasm, but only the
// selected package determines the guest ABI. Their export names must be disjoint.
// Use a guest Engine without a source override for path when compiling scripts.
func (e *Engine) CompileHostPackage(files map[string][]byte, path string) ([]byte, error) {
	if err := e.validateMemoryPages(); err != nil {
		return nil, err
	}
	root, err := frontend.BuildPackageModel(files, e.Packages, "", "", abi.Model{IntBits: e.IntBits})
	if err != nil {
		return nil, err
	}
	public := root.Prog.ImportedPackage(path)
	if public == nil {
		return nil, fmt.Errorf("host does not import package %q", path)
	}
	return emitHost(root, public, path, abi.Model{IntBits: e.IntBits}, e.WallClock, e.MaxMemoryPages)
}

func (e *Engine) CompileHostPackages(files map[string][]byte, paths ...string) ([]byte, error) {
	if err := e.validateMemoryPages(); err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("host requires at least one shared package")
	}
	root, err := frontend.BuildPackageModel(files, e.Packages, "", "", abi.Model{IntBits: e.IntBits})
	if err != nil {
		return nil, err
	}
	shared := make(map[string]*types.Package)
	var visit func(*types.Package) error
	visit = func(pkg *types.Package) error {
		path := pkg.Path()
		if pkg == types.Unsafe || path == "runtime" || path == frontend.EventPath || path == frontend.ConsolePath {
			return nil
		}
		if _, ok := shared[path]; ok {
			return nil
		}
		if err := module.CheckImportPath(path); err != nil {
			return err
		}
		shared[path] = pkg
		for _, dep := range pkg.Imports() {
			if err := visit(dep); err != nil {
				return err
			}
		}
		return nil
	}
	for _, path := range paths {
		pkg := root.Prog.ImportedPackage(path)
		if pkg == nil {
			return nil, fmt.Errorf("host does not import package %q", path)
		}
		if err := visit(pkg.Pkg); err != nil {
			return nil, err
		}
	}
	sharedPaths := slices.Sorted(maps.Keys(shared))
	packages := make([]*types.Package, 0, len(shared))
	for _, path := range sharedPaths {
		packages = append(packages, shared[path])
	}
	exports, err := frontend.ExportPackages(nil, packages)
	if err != nil {
		return nil, err
	}
	// Every imported declaration supplied by the host must have the same
	// executable ownership, including functions taken as values by guests.
	contract := linker.NewHostPackages(paths[0], exports, codegen.HostPackageSymbols(root, sharedPaths)).WithMaxMemoryPages(e.MaxMemoryPages).WithSymbolEncoding(1).WithTypeMetadata(linker.TypeMetadataAncestors)
	for _, path := range paths {
		if shared[path] != nil {
			contract.Roots = append(contract.Roots, path)
		}
	}
	slices.Sort(contract.Roots)
	contract.Roots = slices.Compact(contract.Roots)
	return emitModel(root, nil, contract, false, abi.Model{IntBits: e.IntBits}, e.WallClock)
}

func emitHost(root, public *ssa.Package, path string, model abi.Model, wallClock bool, maxMemoryPages int) ([]byte, error) {
	if err := module.CheckImportPath(path); err != nil {
		return nil, err
	}
	if path == "runtime" || path == frontend.EventPath || path == frontend.ConsolePath || path == "unsafe" {
		return nil, fmt.Errorf("reserved host path %q", path)
	}
	api, err := frontend.HostAPIFor(public, path)
	if err != nil {
		return nil, err
	}
	return emitModel(root, public, linker.NewHost(path, api).WithMaxMemoryPages(maxMemoryPages), false, model, wallClock)
}

// CompileGuest checks imports of the Go package declared by the saved host.
// The result imports the host's memory, function table and runtime.
func (e *Engine) CompileGuest(files map[string][]byte, host []byte) ([]byte, error) {
	build, err := e.PrepareGuest(host)
	if err != nil {
		return nil, err
	}
	return build(files)
}

// PrepareGuest reads the host contract and builds the named Go dependencies
// and their transitive imports before the guest source is available. A caller
// can overlap this work with fetching or generating the guest files.
//
// The returned function compiles one guest. Each preparation owns a fresh SSA
// program, including on compilation failure. Do not change Engine.Packages or
// its contents until the build finishes. Other imports are resolved on demand.
func (e *Engine) PrepareGuest(host []byte, imports ...string) (func(map[string][]byte) ([]byte, error), error) {
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		return nil, err
	}
	var root func(map[string][]byte) (*ssa.Package, error)
	if len(c.Packages) != 0 {
		root, err = frontend.PrepareGuestPackagesModel(e.Packages, c.Packages, imports, abi.Model{IntBits: c.GoIntBits})
	} else {
		root, err = frontend.PrepareGuestModel(e.Packages, c.Path, c.API, imports, abi.Model{IntBits: e.IntBits})
	}
	if err != nil {
		return nil, err
	}
	var used atomic.Bool
	return func(files map[string][]byte) ([]byte, error) {
		if used.Swap(true) {
			return nil, fmt.Errorf("prepared guest has already been used")
		}
		pkg, err := root(files)
		root = nil // release the importer even if the caller retains the function
		if err != nil {
			return nil, err
		}
		return emitModel(pkg, nil, c.Guest(), false, abi.Model{IntBits: c.GoIntBits}, c.WallClock)
	}, nil
}

// PrepareGuests prepares a reusable compiler for guests of one host. It
// parses and type checks the named dependencies and their transitive imports
// once. Each call gets independent SSA and may import additional packages.
// The running browser host also warms its own Wasm code once using an
// isolated, import-free Go program. No user source participates in preparation.
// Calls are serialized. Keep Engine.Packages immutable while using the compiler.
func (e *Engine) PrepareGuests(host []byte, imports ...string) (func(map[string][]byte) ([]byte, error), error) {
	if len(imports) == 0 && len(e.Packages) == 0 {
		if build, err := e.prepareRunning(host); build != nil || err != nil {
			return build, err
		}
	}
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		return nil, err
	}
	var root func(map[string][]byte) (*ssa.Package, error)
	if len(c.Packages) != 0 {
		root, err = frontend.PrepareGuestsPackagesModel(e.Packages, c.Packages, imports, abi.Model{IntBits: c.GoIntBits})
	} else {
		root, err = frontend.PrepareGuestsModel(e.Packages, c.Path, c.API, imports, abi.Model{IntBits: e.IntBits})
	}
	if err != nil {
		return nil, err
	}
	// Decoding multi-package exports constructs a large temporary graph.
	// Reclaim it before returning the reusable compiler on bounded Wasm heaps.
	if runtime.GOARCH == "wasm" && len(c.Packages) != 0 {
		runtime.GC()
	}
	var mu sync.Mutex
	return func(files map[string][]byte) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		pkg, err := root(files)
		if err != nil {
			return nil, err
		}
		return emitModel(pkg, nil, c.Guest(), false, abi.Model{IntBits: c.GoIntBits}, c.WallClock)
	}, nil
}

// HostImportPath returns the Go import path embedded in a saved host.
func HostImportPath(host []byte) (string, error) {
	c, err := linker.Read(host, linker.Host)
	return c.Path, err
}

func emit(pkg, public *ssa.Package, c linker.Contract, mountRoot bool) ([]byte, error) {
	return emitModel(pkg, public, c, mountRoot, abi.Model{})
}

func emitModel(pkg, public *ssa.Package, c linker.Contract, mountRoot bool, model abi.Model, clock ...bool) ([]byte, error) {
	return encodeModule(codegen.LowerModel(pkg, public, c, mountRoot, model, clock...))
}

func encodeModule(module wasm.Module, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	if module.MaxMemoryPages != 0 && module.MemoryPages > module.MaxMemoryPages {
		return nil, fmt.Errorf("initial memory requires %d pages, maximum is %d", module.MemoryPages, module.MaxMemoryPages)
	}
	return wasm.Encode(module), nil
}
