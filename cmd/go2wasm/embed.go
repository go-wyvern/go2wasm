package main

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/frontend"
	"golang.org/x/mod/module"
)

// Resolve the selected package's assets offline. Reject symlinks and module
// crossings, including those in an explicitly matched path's parents.
func readAssets(dir string, files map[string][]byte, patterns []string) error {
	if len(patterns) == 0 {
		return nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	tree := root.FS()
	for _, p := range patterns {
		pat, all := strings.CutPrefix(p, "all:")
		if !fs.ValidPath(pat) || pat == "." {
			return fmt.Errorf("invalid go:embed pattern %q", p)
		}
		matches, err := fs.Glob(tree, pat)
		if err != nil {
			return fmt.Errorf("go:embed %q: %w", p, err)
		}
		if len(matches) == 0 {
			return fmt.Errorf("go:embed %q: no matching files", p)
		}
		for _, name := range matches {
			for at := name; at != "."; at = path.Dir(at) {
				entry, err := fs.Lstat(tree, at)
				if err != nil {
					return err
				}
				if badAsset(entry.Name()) || (!entry.IsDir() && !entry.Mode().IsRegular()) {
					return fmt.Errorf("invalid go:embed path %q", at)
				}
				if entry.IsDir() {
					if _, err := fs.Stat(tree, at+"/go.mod"); err == nil {
						return fmt.Errorf("go:embed %q crosses module boundary", name)
					}
				}
			}
			count := 0
			err = fs.WalkDir(tree, name, func(rel string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if rel != name {
					base := d.Name()
					if badAsset(base) || (!all && (base[0] == '.' || base[0] == '_')) {
						if d.IsDir() {
							return fs.SkipDir
						}
						return nil
					}
					if d.IsDir() {
						if _, err := fs.Stat(tree, rel+"/go.mod"); err == nil {
							return fs.SkipDir
						}
					}
				}
				if !d.Type().IsRegular() {
					return nil
				}
				count++
				key := frontend.EmbedPrefix + rel
				if _, ok := files[key]; ok {
					return nil
				}
				data, err := fs.ReadFile(tree, rel)
				if err != nil {
					return err
				}
				files[key] = data
				return nil
			})
			if err != nil {
				return err
			}
			if count == 0 {
				return fmt.Errorf("go:embed %q: no embeddable files in %s", p, name)
			}
		}
	}
	return nil
}

func badAsset(name string) bool {
	switch name {
	case ".git", ".svn", ".hg", ".bzr":
		return true
	}
	return module.CheckFilePath(name) != nil
}
