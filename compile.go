package go2wasm

import (
	"github.com/go-wyvern/go2wasm/internal/codegen"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/wasm"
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
	functions, err := codegen.Lower(pkg)
	if err != nil {
		return nil, err
	}
	return wasm.Encode(functions), nil
}
