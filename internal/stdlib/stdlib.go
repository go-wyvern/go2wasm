// Package stdlib supplies portable Go sources to the in-memory importer.
// The CLI and the browser embed exactly the same packages.
package stdlib

import (
	"embed"
	"io/fs"
	"strings"
)

//go:embed src
var sources embed.FS

// Has reports whether the source resolver can skip looking in GOROOT.
func Has(path string) bool {
	if path == "unsafe" {
		return true
	}
	if !fs.ValidPath(path) || path == "." {
		return false
	}
	entries, _ := sources.ReadDir("src/" + path)
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".go") {
			return true
		}
	}
	return false
}

// Files leaves selection of explicit SDK packages to the caller.
func Files(path string) map[string][]byte {
	var files map[string][]byte
	if !Has(path) {
		return nil
	}
	dir := "src/" + path
	entries, _ := sources.ReadDir(dir)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".go") {
			continue
		}
		if files == nil {
			files = make(map[string][]byte)
		}
		files[entry.Name()], _ = sources.ReadFile(dir + "/" + entry.Name())
	}
	return files
}
