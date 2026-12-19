package go2wasm

import (
	"github.com/go-wyvern/go2wasm/internal/codegen"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Compile builds one Go source file into an import-free Wasm module.
func (e *Engine) Compile(filename string, src []byte) ([]byte, error) {
	return e.CompileFiles(map[string][]byte{filename: src})
}

// CompileFiles builds all supplied Go files as one package. Callers are
// responsible for selecting files, including any build constraints.
func (*Engine) CompileFiles(files map[string][]byte) ([]byte, error) {
	pkg, err := frontend.Build(files)
	if err != nil {
		return nil, err
	}
	return emit(pkg, linker.Contract{})
}

// CompileHost builds an independent host with a versioned public API.
func (*Engine) CompileHost(files map[string][]byte) ([]byte, error) {
	pkg, err := frontend.Build(files)
	if err != nil {
		return nil, err
	}
	api, err := frontend.HostAPI(pkg)
	if err != nil {
		return nil, err
	}
	return emit(pkg, linker.NewHost(api))
}

// CompileGuest type checks import "host" against a saved host binary.
// The result imports the host's memory, function table and runtime.
func (*Engine) CompileGuest(files map[string][]byte, host []byte) ([]byte, error) {
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		return nil, err
	}
	pkg, err := frontend.BuildGuest(files, c.API)
	if err != nil {
		return nil, err
	}
	return emit(pkg, c.Guest())
}

func emit(pkg *ssa.Package, c linker.Contract) ([]byte, error) {
	module, err := codegen.Lower(pkg, c)
	if err != nil {
		return nil, err
	}
	return wasm.Encode(module), nil
}
