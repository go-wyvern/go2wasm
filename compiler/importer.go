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
	_, load, err := runningHost(host, true)
	if err != nil {
		return nil, err
	}
	if load == nil {
		c, err := linker.Read(host, linker.Host)
		if err != nil {
			return nil, err
		}
		if len(c.Packages) == 0 {
			return nil, fmt.Errorf("host has no package export data")
		}
		load = func(path string) ([]byte, error) {
			data, ok := c.Packages[path]
			if !ok {
				return nil, fmt.Errorf("host does not provide package %q", path)
			}
			return data, nil
		}
	}
	if fset == nil {
		fset = token.NewFileSet()
	}
	return &hostImporter{fset, load, map[string]*types.Package{"unsafe": types.Unsafe}}, nil
}

type hostImporter struct {
	fset  *token.FileSet
	load  func(string) ([]byte, error)
	cache map[string]*types.Package
}

func (i *hostImporter) Import(path string) (*types.Package, error) {
	if p := i.cache[path]; p != nil && p.Complete() {
		return p, nil
	}
	data, err := i.load(path)
	if err != nil {
		return nil, err
	}
	return gcexportdata.Read(bytes.NewReader(data), i.fset, i.cache, path)
}
