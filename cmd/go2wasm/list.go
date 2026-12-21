package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/frontend"
)

// Module resolution is opt-in. Let the Go tool select versions, replacements,
// sources and embed assets together, using the input's module and GOFLAGS.
func (opts sourceOptions) listSources(input string) (map[string][]byte, map[string]map[string][]byte, error) {
	info, err := os.Stat(input)
	if err != nil {
		return nil, nil, err
	}
	dir, pattern := input, "."
	if !info.IsDir() {
		if filepath.Ext(input) != ".go" {
			return nil, nil, fmt.Errorf("expected a .go file or directory, got %q", input)
		}
		dir, pattern = filepath.Dir(input), "./"+filepath.Base(input)
	}
	args := []string{"list", "-mod=" + opts.mod, "-deps", "-json=ImportPath,Dir,GoFiles,EmbedFiles,Standard,DepOnly"}
	if opts.tags != "" {
		args = append(args, "-tags="+opts.tags)
	}
	cmd := exec.Command("go", append(args, pattern)...)
	cmd.Dir = dir
	cmd.Env = append(cmd.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	data, err := cmd.Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			// main propagates guest exit codes silently. Keep go list diagnostics visible.
			return nil, nil, fmt.Errorf("go list: %v: %s", err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, nil, err
	}
	var app map[string][]byte
	packages := make(map[string]map[string][]byte)
	dec := json.NewDecoder(bytes.NewReader(data))
	for {
		var pkg struct {
			ImportPath, Dir     string
			GoFiles, EmbedFiles []string
			Standard, DepOnly   bool
		}
		if err := dec.Decode(&pkg); err == io.EOF {
			break
		} else if err != nil {
			return nil, nil, fmt.Errorf("decode go list: %w", err)
		}
		if pkg.Standard && pkg.DepOnly {
			continue
		}
		files, err := readGoFiles(pkg.Dir, pkg.GoFiles)
		if err != nil {
			return nil, nil, err
		}
		for _, name := range pkg.EmbedFiles {
			data, err := os.ReadFile(filepath.Join(pkg.Dir, name))
			if err != nil {
				return nil, nil, err
			}
			files[frontend.EmbedPrefix+filepath.ToSlash(name)] = data
		}
		if pkg.DepOnly {
			packages[pkg.ImportPath] = files
		} else {
			app = files
		}
	}
	if app == nil {
		return nil, nil, fmt.Errorf("go list found no entry package for %q", input)
	}
	return app, packages, nil
}
