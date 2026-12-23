package frontend

import (
	"bytes"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"golang.org/x/tools/go/ssa"
)

// Hosts exporting these helpers already contain the panic implementations.
// A guest without an explicit runtime dependency needs only their signatures.
var SharedPanicFunctions = []string{"newArrayPanic", "newAssertionPanic", "newBoundsPanic", "newFault", "newMethodPanic", "newPanic"}

// These runtime declarations have no bodies in the guest. Install them
// directly instead of parsing and checking a synthetic source file for each
// compilation. The signatures are checked against the runtime in tests.
func panicDeclarations() *types.Package {
	pkg := types.NewPackage("runtime", "runtime")
	anyType := types.Universe.Lookup("any").Type()
	result := types.NewTuple(types.NewVar(token.NoPos, pkg, "", types.NewPointer(anyType)))
	declare := func(name string, params ...types.Type) {
		args := make([]*types.Var, len(params))
		for j, t := range params {
			args[j] = types.NewVar(token.NoPos, pkg, "", t)
		}
		sig := types.NewSignatureType(nil, nil, nil, types.NewTuple(args...), result, false)
		pkg.Scope().Insert(types.NewFunc(token.NoPos, pkg, name, sig))
	}
	i, u, s := types.Typ[types.Int], types.Typ[types.Uint64], types.Typ[types.String]
	declare("newArrayPanic", i, i)
	declare("newAssertionPanic", s, s, s, s)
	declare("newBoundsPanic", i, u, u, u, i)
	declare("newFault", i, s)
	declare("newMethodPanic", s)
	declare("newPanic", anyType, i)
	pkg.MarkComplete()
	return pkg
}

// LinkedGuests retains host declarations, never guest files, SSA wrappers
// or concrete instances from a previous build. The caller serializes builds.
type LinkedGuests struct {
	Roots     []*types.Package
	paths     []string
	model     abi.Model
	load      func(string) ([]byte, error)
	checked   map[string]*types.Package
	files     *token.FileSet
	positions []*token.File
	panicPkg  *types.Package
	first     *importer
	// Incomplete declarations can expand on a later direct import.
	partial map[*types.Package]int
}

// PrepareLinkedGuests loads only the host's explicit shared roots and the
// declarations reachable in their export data. A partial package may need
// more declarations if a later guest imports it directly.
func PrepareLinkedGuests(paths, roots []string, load func(string) ([]byte, error), model abi.Model) (*LinkedGuests, error) {
	g := &LinkedGuests{
		paths:    paths,
		model:    model,
		load:     load,
		checked:  map[string]*types.Package{"unsafe": types.Unsafe},
		files:    token.NewFileSet(),
		panicPkg: panicDeclarations(),
	}
	if err := g.complete(roots); err != nil {
		return nil, err
	}
	// The initial program has no guest and can be consumed exactly once.
	// Subsequent edits reuse the declarations, never a populated SSA graph.
	g.first = g.newProgram()
	for _, path := range roots {
		pkg := g.checked[path]
		if g.first.prog.Package(pkg) == nil {
			g.Roots = append(g.Roots, pkg)
			g.first.register(dependency{pkg: pkg}, true)
		}
	}
	// Every use of the prepared program imports all roots. Their
	// referenced packages are already present in the export data, even
	// when only a subset of a package's declarations has been decoded.
	// Build the same SSA stubs as Build, without reading another export.
	for _, pkg := range g.Roots {
		for _, dep := range pkg.Imports() {
			if dep.Path() == "runtime" || dep.Path() == EventPath || g.first.prog.Package(dep) != nil {
				continue
			}
			g.first.register(dependency{pkg: dep}, true)
			if !dep.Complete() {
				if g.partial == nil {
					g.partial = make(map[*types.Package]int)
				}
				g.partial[dep] = dep.Scope().Len()
			}
		}
	}
	return g, nil
}

func (g *LinkedGuests) newProgram() *importer {
	i := newImporter(nil)
	i.model = g.model
	i.register(dependency{pkg: g.panicPkg}, true)
	return i
}

func (g *LinkedGuests) complete(imports []string) error {
	var exports map[string][]byte
	for _, path := range imports {
		if pkg := g.checked[path]; pkg != nil && pkg.Complete() {
			continue
		}
		data, err := g.load(path)
		if err != nil {
			return err
		}
		if exports == nil {
			exports = make(map[string][]byte)
		}
		exports[path] = data
	}
	if len(exports) == 0 {
		return nil
	}
	pkgs, err := ReadExportPackages(g.files, exports, g.checked)
	if err != nil {
		// A failed read may have modified a partial package.
		g.first, g.partial = nil, nil
		return err
	}
	// Re-register an expanded binary package before the first source
	// package is created. CreatePackage replaces both SSA indexes. At
	// this point there are no bodies or wrappers referring to the old
	// stubs, and already decoded type declarations keep their identity.
	for dep, size := range g.partial {
		if dep.Complete() || dep.Scope().Len() != size {
			g.first.register(dependency{pkg: dep}, true)
			if dep.Complete() {
				delete(g.partial, dep)
			} else {
				g.partial[dep] = dep.Scope().Len()
			}
		}
	}
	g.checked = pkgs
	g.positions = g.positions[:0]
	g.files.Iterate(func(f *token.File) bool { g.positions = append(g.positions, f); return true })
	return nil
}

// Build returns nil without an error when the full frontend is required.
func (g *LinkedGuests) Build(files map[string][]byte) (*ssa.Package, error) {
	var imports []string
	for _, name := range slices.Sorted(maps.Keys(files)) {
		data := files[name]
		if strings.HasPrefix(name, EmbedPrefix) {
			continue
		}
		// Linkname can reference runtime.memmove without an explicit import.
		if bytes.Contains(data, []byte("//go:linkname")) {
			return nil, nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), name, data, parser.ImportsOnly|parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		for _, spec := range file.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return nil, err
			}
			if path == "unsafe" {
				continue
			}
			if _, ok := slices.BinarySearch(g.paths, path); !ok {
				return nil, nil
			}
			imports = append(imports, path)
		}
	}
	slices.Sort(imports)
	imports = slices.Compact(imports)
	if err := g.complete(imports); err != nil {
		return nil, err
	}
	// Keep the prepared SSA program for the first guest that uses all
	// roots. A guest with fewer imports must not see unused SSA packages.
	i := g.first
	if i != nil {
		for _, pkg := range g.Roots {
			if _, ok := slices.BinarySearch(imports, pkg.Path()); !ok {
				i = nil
				break
			}
		}
	}
	if i == nil {
		i = g.newProgram()
	} else {
		g.first, g.partial = nil, nil
	}
	i.prog.Fset.AddExistingFiles(g.positions...)
	// Export data lists every referenced package, including partial ones.
	// Do not expose a dependency merely because a previous guest imported it.
	i.checked["unsafe"] = types.Unsafe
	for _, path := range imports {
		pkg := g.checked[path]
		i.checked[path] = pkg
		for _, dep := range pkg.Imports() {
			i.checked[dep.Path()] = dep
		}
	}
	if i.checked["runtime"] != nil || i.checked[EventPath] != nil {
		return nil, nil
	}
	for _, path := range slices.Sorted(maps.Keys(i.checked)) {
		pkg := i.checked[path]
		if i.prog.Package(pkg) == nil {
			i.register(dependency{pkg: pkg}, true)
		}
	}
	return i.root(files, false)
}
