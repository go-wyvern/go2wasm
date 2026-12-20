package frontend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/types"
	"slices"

	"golang.org/x/tools/go/gcexportdata"
	"golang.org/x/tools/go/ssa"
)

// Bundle stores export data rather than approximating package declarations
// with generated source. All packages share one type graph when decoded.
type Bundle struct {
	Paths   []string
	Data    [][]byte
	Symbols []string
}

func ExportBundle(root *ssa.Package, paths, symbols []string) (string, error) {
	b := Bundle{Paths: paths, Symbols: symbols}
	for _, path := range paths {
		var buf bytes.Buffer
		if err := gcexportdata.Write(&buf, root.Prog.Fset, root.Prog.ImportedPackage(path).Pkg); err != nil {
			return "", fmt.Errorf("export %s: %w", path, err)
		}
		b.Data = append(b.Data, buf.Bytes())
	}
	data, err := json.Marshal(b)
	return string(data), err
}

func ReadBundle(api string) (Bundle, error) {
	var b Bundle
	if err := json.Unmarshal([]byte(api), &b); err != nil {
		return b, err
	}
	if len(b.Paths) == 0 || len(b.Paths) != len(b.Data) || !slices.IsSorted(b.Symbols) {
		return b, fmt.Errorf("invalid host package bundle")
	}
	return b, nil
}

func (i *importer) installBundle(api string, packages map[string]map[string][]byte) error {
	b, err := ReadBundle(api)
	if err != nil {
		return err
	}
	imports := make(map[string]*types.Package)
	for n, path := range b.Paths {
		if _, exists := packages[path]; exists || i.checked[path] != nil || path == "" || path == "unsafe" || path == "runtime" || path == EventPath || path == ConsolePath {
			return fmt.Errorf("conflicting host import path %q", path)
		}
		pkg, err := gcexportdata.Read(bytes.NewReader(b.Data[n]), i.prog.Fset, imports, path)
		if err != nil {
			return fmt.Errorf("import %s: %w", path, err)
		}
		i.checked[path] = pkg
	}
	for _, path := range b.Paths {
		i.register(dependency{pkg: i.checked[path]}, true)
	}
	return nil
}
