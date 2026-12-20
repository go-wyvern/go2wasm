package go2wasm

import (
	"fmt"

	"github.com/go-wyvern/go2wasm/internal/codegen"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/mod/module"
	"golang.org/x/tools/go/ssa"
)

// Compile builds one Go source file into a standalone Wasm module.
func (e *Engine) Compile(filename string, src []byte) ([]byte, error) {
	return e.CompileFiles(map[string][]byte{filename: src})
}

// CompileFiles builds all supplied Go files as one package. Callers are
// responsible for selecting files, including any build constraints.
func (e *Engine) CompileFiles(files map[string][]byte) ([]byte, error) {
	pkg, err := frontend.BuildPackage(files, e.Packages, "", "")
	if err != nil {
		return nil, err
	}
	return emit(pkg, linker.Contract{}, e.GOROOT != "")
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
	if err := module.CheckImportPath(path); err != nil {
		return nil, err
	}
	if path == "runtime" || path == frontend.EventPath {
		return nil, fmt.Errorf("reserved host path %q", path)
	}
	api, err := frontend.HostAPIFor(pkg, path)
	if err != nil {
		return nil, err
	}
	return emit(pkg, linker.NewHost(path, api), false)
}

// CompileGuest checks imports of the Go package declared by the saved host.
// The result imports the host's memory, function table and runtime.
func (e *Engine) CompileGuest(files map[string][]byte, host []byte) ([]byte, error) {
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		return nil, err
	}
	pkg, err := frontend.BuildPackage(files, e.Packages, c.Path, c.API)
	if err != nil {
		return nil, err
	}
	return emit(pkg, c.Guest(), false)
}

// HostImportPath returns the Go import path embedded in a saved host.
func HostImportPath(host []byte) (string, error) {
	c, err := linker.Read(host, linker.Host)
	return c.Path, err
}

func emit(pkg *ssa.Package, c linker.Contract, mountRoot bool) ([]byte, error) {
	module, err := codegen.Lower(pkg, c, mountRoot)
	if err != nil {
		return nil, err
	}
	return wasm.Encode(module), nil
}
