package frontend

import (
	"encoding/binary"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// EmbedPrefix separates package-relative assets from source files. A .go
// file may be selected as both source and data, or as data alone.
const EmbedPrefix = "//embed/"

type embedBinding struct {
	spec     *ast.ValueSpec
	patterns []string
}

// EmbedPatterns returns the paths a single-file CLI build must resolve.
func EmbedPatterns(fset *token.FileSet, f *ast.File) ([]string, error) {
	bindings, err := embeds(fset, f)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, b := range bindings {
		out = append(out, b.patterns...)
	}
	return out, nil
}

func embeds(fset *token.FileSet, f *ast.File) ([]embedBinding, error) {
	var out []embedBinding
	seen := make(map[*ast.Comment]bool)
	for _, decl := range f.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			v := spec.(*ast.ValueSpec)
			doc := v.Doc
			if !gen.Lparen.IsValid() {
				doc = gen.Doc
			}
			if doc == nil {
				continue
			}
			var patterns []string
			for _, c := range doc.List {
				args, ok := embedDirective(c.Text)
				if !ok {
					continue
				}
				seen[c] = true
				p, err := splitPatterns(args)
				if err != nil {
					return nil, fmt.Errorf("%s: go:embed: %w", fset.Position(c.Pos()), err)
				}
				patterns = append(patterns, p...)
			}
			if len(patterns) > 0 {
				if len(v.Names) != 1 || v.Type == nil || len(v.Values) > 0 {
					return nil, fmt.Errorf("%s: go:embed requires a single uninitialized variable with an explicit type", fset.Position(v.Pos()))
				}
				out = append(out, embedBinding{v, patterns})
			}
		}
	}
	for _, group := range f.Comments {
		for _, c := range group.List {
			if _, ok := embedDirective(c.Text); ok && !seen[c] {
				return nil, fmt.Errorf("%s: misplaced go:embed directive", fset.Position(c.Pos()))
			}
		}
	}
	return out, nil
}

func embedDirective(s string) (string, bool) {
	s, ok := strings.CutPrefix(s, "//go:embed")
	return s, ok && (s == "" || s[0] == ' ' || s[0] == '\t')
}

// Go accepts raw and interpreted string literals as well as unquoted paths.
func splitPatterns(args string) ([]string, error) {
	var patterns []string
	for args = strings.TrimSpace(args); args != ""; args = strings.TrimSpace(args) {
		var p string
		if args[0] == '"' || args[0] == '`' {
			prefix, err := strconv.QuotedPrefix(args)
			if err != nil {
				return nil, err
			}
			p, err = strconv.Unquote(prefix)
			if err != nil {
				return nil, err
			}
			args = args[len(prefix):]
			if args != "" && strings.IndexFunc(args, unicode.IsSpace) != 0 {
				return nil, fmt.Errorf("missing space after %s", prefix)
			}
		} else if n := strings.IndexFunc(args, unicode.IsSpace); n >= 0 {
			p, args = args[:n], args[n:]
		} else {
			p, args = args, ""
		}
		pattern := strings.TrimPrefix(p, "all:")
		if _, err := path.Match(pattern, ""); err != nil || pattern == "." || !fs.ValidPath(pattern) {
			return nil, fmt.Errorf("invalid pattern %q", p)
		}
		patterns = append(patterns, p)
	}
	if len(patterns) == 0 {
		return nil, fmt.Errorf("missing pattern")
	}
	return patterns, nil
}

// A pattern can name a file directly or name an ancestor directory. The
// hidden-file rule applies only when recursing under a matched directory.
func matchesAsset(pattern, name string) bool {
	pattern, all := strings.CutPrefix(pattern, "all:")
	for part := name; part != "."; part = path.Dir(part) {
		if ok, _ := path.Match(pattern, part); ok {
			return true
		}
		if base := path.Base(part); !all && (base[0] == '.' || base[0] == '_') {
			return false
		}
	}
	return false
}

func resolveAssets(sources map[string][]byte, patterns []string) (map[string][]byte, error) {
	found := make(map[string][]byte)
	for _, p := range patterns {
		match := false
		for key, data := range sources {
			name, ok := strings.CutPrefix(key, EmbedPrefix)
			if ok && name != "." && fs.ValidPath(name) && matchesAsset(p, name) {
				found[name] = data
				match = true
			}
		}
		if !match {
			return nil, fmt.Errorf("pattern %s: no matching files", p)
		}
	}
	return found, nil
}

// After resolving aliases and named types, add initializers before SSA is
// built so other package variables see the embedded values during init.
func lowerEmbeds(fset *token.FileSet, files []*ast.File, info *types.Info, sources map[string][]byte) (bool, error) {
	changed := false
	for _, f := range files {
		if len(f.Comments) == 0 {
			continue
		}
		bindings, err := embeds(fset, f)
		if err != nil {
			return false, err
		}
		if len(bindings) == 0 {
			continue
		}
		var imp *ast.ImportSpec
		for _, spec := range f.Imports {
			if s, _ := strconv.Unquote(spec.Path.Value); s == "embed" {
				imp = spec
				break
			}
		}
		if imp == nil {
			return false, fmt.Errorf("%s: go:embed requires importing embed", fset.Position(f.Pos()))
		}
		for _, b := range bindings {
			assets, err := resolveAssets(sources, b.patterns)
			if err == nil {
				err = initAsset(b.spec, info.TypeOf(b.spec.Type), imp, assets)
			}
			if err != nil {
				return false, fmt.Errorf("%s: go:embed: %w", fset.Position(b.spec.Pos()), err)
			}
			changed = true
		}
	}
	return changed, nil
}

func initAsset(v *ast.ValueSpec, t types.Type, imp *ast.ImportSpec, assets map[string][]byte) error {
	at := v.Pos()
	literal := func(s string) ast.Expr {
		return &ast.BasicLit{Kind: token.STRING, ValuePos: at, Value: strconv.Quote(s)}
	}
	if obj, ok := types.Unalias(t).(*types.Named); ok && obj.Obj().Pkg() != nil && obj.Obj().Pkg().Path() == "embed" && obj.Obj().Name() == "FS" {
		pkg := "embed"
		if imp.Name != nil {
			if imp.Name.Name == "_" {
				imp.Name.Name = "_go2wasmEmbed"
			}
			pkg = imp.Name.Name
		}
		name := &ast.Ident{Name: "Go2wasmFS", NamePos: at}
		var fn ast.Expr = name
		if pkg != "." {
			fn = &ast.SelectorExpr{X: &ast.Ident{Name: pkg, NamePos: at}, Sel: name}
		}
		count, table := packAssets(assets)
		n := &ast.BasicLit{Kind: token.INT, ValuePos: at, Value: strconv.Itoa(count)}
		v.Values = []ast.Expr{&ast.CallExpr{Fun: fn, Lparen: at, Rparen: at, Args: []ast.Expr{n, literal(table)}}}
		return nil
	}
	if len(assets) != 1 {
		return fmt.Errorf("multiple files for %s", t)
	}
	for _, data := range assets {
		if t.Underlying() == types.Typ[types.String] {
			v.Values = []ast.Expr{literal(string(data))}
			return nil
		}
		if s, ok := t.Underlying().(*types.Slice); ok && types.Identical(s.Elem(), types.Typ[types.Byte]) {
			v.Values = []ast.Expr{&ast.CallExpr{Fun: v.Type, Lparen: at, Rparen: at, Args: []ast.Expr{literal(string(data))}}}
			return nil
		}
	}
	return fmt.Errorf("invalid variable type %s", t)
}

// One packed literal keeps initializer size independent of the number of
// files. embed.FS binary-searches by parent directory, then base name.
func packAssets(assets map[string][]byte) (int, string) {
	for name := range assets {
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			assets[dir+"/"] = nil
		}
	}
	names := slices.Collect(maps.Keys(assets))
	slices.SortFunc(names, func(a, b string) int {
		a, b = strings.TrimSuffix(a, "/"), strings.TrimSuffix(b, "/")
		if cmp := strings.Compare(path.Dir(a), path.Dir(b)); cmp != 0 {
			return cmp
		}
		return strings.Compare(path.Base(a), path.Base(b))
	})
	var data []byte
	for _, name := range names {
		content := assets[name]
		data = binary.LittleEndian.AppendUint32(data, uint32(len(name)))
		data = append(data, name...)
		data = binary.LittleEndian.AppendUint32(data, uint32(len(content)))
		data = append(data, content...)
	}
	return len(names), string(data)
}
