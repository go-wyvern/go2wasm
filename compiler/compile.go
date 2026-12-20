// Package compiler builds standalone and linked WebAssembly modules from Go source.
// It has no dependency on an execution engine.
package compiler

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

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
	// Packages maps import paths to their selected input files.
	Packages map[string]map[string][]byte
	// HostPath defaults to "host".
	HostPath string
	// PortableGuestArgs accepts generated code targeting wider words. Only
	// signed integer literals in guest calls are adapted: preserve them as
	// int64 for empty interfaces and saturate arguments of type int to the
	// wasm32 range. The default rejects overflows using ordinary Go rules.
	PortableGuestArgs bool
	// GOROOT enables the read-only /goroot service when nonempty.
	// The execution environment supplies the files.
	GOROOT string
}

// New returns an engine with default options. The zero value is usable.
func New() *Engine { return &Engine{} }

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
	pkg, err := frontend.BuildStandalone(files, e.Packages)
	if err != nil {
		return nil, err
	}
	return emit(pkg, nil, linker.Contract{}, e.GOROOT != "")
}

// CompileHost builds an independent host with a versioned public API.
func (e *Engine) CompileHost(files map[string][]byte) ([]byte, error) {
	pkg, err := frontend.BuildPackage(files, e.Packages, "", "")
	if err != nil {
		return nil, err
	}
	path := e.HostPath
	if path == "" {
		path = linker.Host
	}
	return emitHost(pkg, pkg, path)
}

// CompileHostPackage builds an application host exposing one of its imported
// packages to guests. The application must import path directly or transitively.
// Exported application functions remain callable from Wasm, but only the
// selected package determines the guest ABI. Their export names must be disjoint.
// Use a guest Engine without a source override for path when compiling scripts.
func (e *Engine) CompileHostPackage(files map[string][]byte, path string) ([]byte, error) {
	root, err := frontend.BuildPackage(files, e.Packages, "", "")
	if err != nil {
		return nil, err
	}
	public := root.Prog.ImportedPackage(path)
	if public == nil {
		return nil, fmt.Errorf("host does not import package %q", path)
	}
	return emitHost(root, public, path)
}

func emitHost(root, public *ssa.Package, path string) ([]byte, error) {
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
	return emit(root, public, linker.NewHost(path, api), false)
}

// CompileHostPackages exposes imported packages using Go export data.
// The first path is the primary host import. Select the defining packages
// of methods needed through embedded types and aliases as well. This format
// lets shared memory grow to 1 GiB without increasing the initial allocation.
// CompileHost and CompileHostPackage retain their 256 MiB maximum.
func (e *Engine) CompileHostPackages(files map[string][]byte, paths ...string) ([]byte, error) {

	if len(paths) == 0 {
		return nil, fmt.Errorf("missing host packages")
	}
	root, err := frontend.BuildPackage(files, e.Packages, "", "")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var symbols []string
	for _, path := range paths {
		if err := module.CheckImportPath(path); err != nil {
			return nil, err
		}
		if seen[path] || path == "runtime" || path == "unsafe" || path == frontend.ConsolePath || path == frontend.EventPath {
			return nil, fmt.Errorf("duplicate or reserved host path %q", path)
		}
		seen[path] = true
		pkg := root.Prog.ImportedPackage(path)
		if pkg == nil {
			return nil, fmt.Errorf("host does not import package %q", path)
		}
		symbols = append(symbols, codegen.PackageSymbols(pkg.Pkg)...)
	}
	slices.Sort(symbols)
	api, err := frontend.ExportBundle(root, paths, symbols)
	if err != nil {
		return nil, err
	}
	return emit(root, root.Prog.ImportedPackage(paths[0]), linker.NewHost(paths[0], api).WithMemoryLimit(wasm.MaxMemoryPages), false)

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
	root, err := frontend.PrepareGuest(e.Packages, c.Path, c.API, imports, e.PortableGuestArgs)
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
		return emit(pkg, nil, c.Guest(), false)
	}, nil
}

// PrepareGuests prepares a reusable compiler for guests of one host. It
// parses and type checks the named dependencies and their transitive imports
// once. Each call gets independent SSA and may import additional packages.
// Calls are serialized. Keep Engine.Packages immutable while using the compiler.
func (e *Engine) PrepareGuests(host []byte, imports ...string) (func(map[string][]byte) ([]byte, error), error) {
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		return nil, err
	}
	root, err := frontend.PrepareGuests(e.Packages, c.Path, c.API, imports, e.PortableGuestArgs)
	if err != nil {
		return nil, err
	}
	var mu sync.Mutex
	return func(files map[string][]byte) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		pkg, err := root(files)
		if err != nil {
			return nil, err
		}
		return emit(pkg, nil, c.Guest(), false)
	}, nil
}

// HostImportPath returns the Go import path embedded in a saved host.
func HostImportPath(host []byte) (string, error) {
	c, err := linker.Read(host, linker.Host)
	return c.Path, err
}

func emit(pkg, public *ssa.Package, c linker.Contract, mountRoot bool) ([]byte, error) {
	module, err := codegen.Lower(pkg, public, c, mountRoot)
	if err != nil {
		return nil, err
	}
	return wasm.Encode(module), nil
}
