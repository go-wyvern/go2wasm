package compiler

import (
	"bytes"
	"fmt"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"golang.org/x/tools/go/gcexportdata"
)

// NewHostImporter exposes the declarations of a CompileHostPackages module to
// source generators. host can also be the result of HostInterface. Imports
// share type identity within this importer. Use it from one goroutine at a time.
func NewHostImporter(host []byte, fset *token.FileSet) (types.Importer, error) {
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		return nil, err
	}
	if len(c.Packages) == 0 {
		return nil, fmt.Errorf("host has no package export data")
	}
	if fset == nil {
		fset = token.NewFileSet()
	}
	return &hostImporter{fset, c.Packages, map[string]*types.Package{"unsafe": types.Unsafe}}, nil
}

type hostImporter struct {
	fset    *token.FileSet
	exports map[string][]byte
	cache   map[string]*types.Package
}

func (i *hostImporter) Import(path string) (*types.Package, error) {
	if p := i.cache[path]; p != nil && p.Complete() {
		return p, nil
	}
	data, ok := i.exports[path]
	if !ok {
		return nil, fmt.Errorf("host does not provide package %q", path)
	}
	return gcexportdata.Read(bytes.NewReader(data), i.fset, i.cache, path)
}
