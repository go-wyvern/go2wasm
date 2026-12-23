// Package frontend type checks in-memory Go packages and builds their SSA.
package frontend

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"strings"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/stdlib"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ast/astutil"
	"golang.org/x/tools/go/ssa"
)

// ConsolePath is reserved for the print and println implementation.
const ConsolePath = "internal/console"

// EventPath names the event intrinsics shared by type checking and lowering.
const EventPath = "github.com/go-wyvern/go2wasm/event"

const eventAPI = `package event
func Wait(id uint32) float64
func Once(id uint32, fn func())
func On(id uint32, fn func())
`

// Build uses the wasm32 data model throughout type checking and code generation.
func Build(sources map[string][]byte) (*ssa.Package, error) {
	return BuildPackage(sources, nil, "", "")
}

// BuildStandalone allows the entry package to declare functions supplied by
// the embedding Wasm host. Dependencies and linked packages still require
// bodies so a source override cannot introduce new runtime intrinsics.
func BuildStandalone(files map[string][]byte, packages map[string]map[string][]byte) (*ssa.Package, error) {
	i := newImporter(packages)
	i.externRoot = true
	return i.root(files, false)
}

func BuildStandaloneModel(files map[string][]byte, packages map[string]map[string][]byte, model abi.Model) (*ssa.Package, error) {
	i := newImporter(packages)
	i.model = model
	i.externRoot = true
	return i.root(files, false)
}

// BuildRuntime accepts body-less declarations for the private Wasm intrinsics.
func BuildRuntime(sources map[string][]byte) (*ssa.Package, error) {
	return newImporter(nil).root(sources, true)
}

// BuildGuest exposes a saved host's declarations without compiling its source.
func BuildGuest(sources map[string][]byte, api string) (*ssa.Package, error) {
	if api == "" {
		return nil, fmt.Errorf("missing host declarations")
	}
	return BuildPackage(sources, nil, "host", api)
}

// BuildPackage resolves only the selected sources and compiler-supplied APIs.
// One import path corresponds to one types.Package and one SSA package per build.
func BuildPackage(files map[string][]byte, packages map[string]map[string][]byte, hostPath, hostAPI string) (*ssa.Package, error) {
	return BuildPackageModel(files, packages, hostPath, hostAPI, abi.Model{})
}

func BuildPackageModel(files map[string][]byte, packages map[string]map[string][]byte, hostPath, hostAPI string, model abi.Model) (*ssa.Package, error) {
	i, err := importerForBuildModel(packages, hostPath, hostAPI, nil, model)
	if err != nil {
		return nil, err
	}
	return i.root(files, false)
}

func importerForBuild(packages map[string]map[string][]byte, hostPath, hostAPI string, snapshot *[]dependency) (*importer, error) {
	return importerForBuildModel(packages, hostPath, hostAPI, snapshot, abi.Model{})
}

func importerForBuildModel(packages map[string]map[string][]byte, hostPath, hostAPI string, snapshot *[]dependency, model abi.Model) (*importer, error) {
	i := newImporter(packages)
	i.model = model
	i.snapshot = snapshot
	if hostAPI != "" {
		if hostPath == "" {
			hostPath = "host"
		}
		if _, exists := packages[hostPath]; exists || hostPath == "runtime" || hostPath == EventPath || hostPath == ConsolePath {
			return nil, fmt.Errorf("conflicting host import path %q", hostPath)
		}
		if _, err := i.declarations(hostPath, hostAPI); err != nil {
			return nil, fmt.Errorf("invalid host declarations: %w", err)
		}
	}
	return i, nil
}

func PrepareGuestModel(packages map[string]map[string][]byte, hostPath, hostAPI string, imports []string, model abi.Model) (func(map[string][]byte) (*ssa.Package, error), error) {
	i, err := importerForBuildModel(packages, hostPath, hostAPI, nil, model)
	if err != nil {
		return nil, err
	}
	if err := i.prepare(imports); err != nil {
		return nil, err
	}
	return func(files map[string][]byte) (*ssa.Package, error) { return i.root(files, false) }, nil
}

func PrepareGuestsModel(packages map[string]map[string][]byte, hostPath, hostAPI string, imports []string, model abi.Model) (func(map[string][]byte) (*ssa.Package, error), error) {
	var deps []dependency
	first, err := importerForBuildModel(packages, hostPath, hostAPI, &deps, model)
	if err != nil {
		return nil, err
	}
	if err := first.prepare(imports); err != nil {
		return nil, err
	}
	first.snapshot = nil
	var positions []*token.File
	first.prog.Fset.Iterate(func(f *token.File) bool { positions = append(positions, f); return true })
	checked := maps.Clone(first.checked)
	return func(files map[string][]byte) (*ssa.Package, error) {
		i := first
		first = nil
		if i == nil {
			i = newImporter(packages)
			i.model = model
			i.prog.Fset.AddExistingFiles(positions...)
			i.checked = maps.Clone(checked)
			for _, d := range deps {
				i.register(d, true)
			}
		}
		return i.root(files, false)
	}, nil
}

// PrepareGuest builds selected dependencies without requiring the guest's
// source. Keep the same FileSet, types and SSA program for the eventual root.
// The returned function is private to one build, just like importer.root.
func PrepareGuest(packages map[string]map[string][]byte, hostPath, hostAPI string, imports []string) (func(map[string][]byte) (*ssa.Package, error), error) {
	i, err := importerForBuild(packages, hostPath, hostAPI, nil)
	if err != nil {
		return nil, err
	}
	if err := i.prepare(imports); err != nil {
		return nil, err
	}
	return func(files map[string][]byte) (*ssa.Package, error) {
		return i.root(files, false)
	}, nil
}

func (i *importer) prepare(imports []string) error {
	for _, path := range imports {
		if _, err := i.Import(path); err != nil {
			return err
		}
	}
	for _, pkg := range i.order {
		pkg.Build()
	}
	i.order = nil // root will build any additional imports
	return nil
}

// A typed dependency can be installed in a new SSA program without parsing or
// checking it again. Never share an SSA program across roots: it owns generated
// wrappers, generic instances and all the root packages it has ever seen.
type dependency struct {
	pkg   *types.Package
	files []*ast.File
	info  *types.Info
}

// PrepareGuests keeps only the inputs to SSA construction for the fixed
// packages. The first call also gets the already-built SSA program.
func PrepareGuests(packages map[string]map[string][]byte, hostPath, hostAPI string, imports []string) (func(map[string][]byte) (*ssa.Package, error), error) {
	var deps []dependency
	first, err := importerForBuild(packages, hostPath, hostAPI, &deps)
	if err != nil {
		return nil, err
	}
	if err := first.prepare(imports); err != nil {
		return nil, err
	}
	first.snapshot = nil
	// Snapshot before the first root adds source files or on-demand imports.
	var positions []*token.File
	first.prog.Fset.Iterate(func(f *token.File) bool {
		positions = append(positions, f)
		return true
	})
	checked := maps.Clone(first.checked)
	return func(files map[string][]byte) (*ssa.Package, error) {
		i := first
		first = nil
		if i == nil {
			i = newImporter(packages)
			i.prog.Fset.AddExistingFiles(positions...)
			i.checked = maps.Clone(checked)
			for _, d := range deps {
				i.register(d, true)
			}
		}
		return i.root(files, false)
	}, nil
}

type importer struct {
	model      abi.Model
	externRoot bool
	prog       *ssa.Program
	sources    map[string]map[string][]byte
	checked    map[string]*types.Package // nil entry marks an import in progress
	order      []*ssa.Package
	snapshot   *[]dependency
}

func newImporter(packages map[string]map[string][]byte) *importer {
	// BareInits leaves dependency initialization to the module start function.
	return &importer{
		prog:    ssa.NewProgram(token.NewFileSet(), ssa.BareInits|ssa.InstantiateGenerics),
		sources: packages,
		checked: make(map[string]*types.Package),
	}
}

func (i *importer) root(files map[string][]byte, runtime bool) (*ssa.Package, error) {
	path := "go2wasm.root"
	for {
		_, exists := i.sources[path]
		if !exists && i.checked[path] == nil {
			break
		}
		path += "_"
	}
	root, err := i.source(path, files, runtime, false)
	if err != nil {
		return nil, err
	}
	for _, pkg := range i.order {
		pkg.Build()
	}
	return root, nil
}

func (i *importer) Import(path string) (*types.Package, error) {
	if pkg, ok := i.checked[path]; ok {
		if pkg == nil {
			return nil, fmt.Errorf("import cycle involving %q", path)
		}
		return pkg, nil
	}
	switch path {
	case "unsafe":
		i.checked[path] = types.Unsafe
		i.register(dependency{pkg: types.Unsafe}, true)
		return types.Unsafe, nil
	case "runtime":
		pkg, err := i.source(path, runtime.PublicSources(), true, true)
		if err != nil {
			return nil, err
		}
		i.checked[path] = pkg.Pkg
		return pkg.Pkg, nil
	case EventPath:
		return i.declarations(path, eventAPI)
	}
	files, provided := i.sources[path]
	if path == ConsolePath && provided {
		return nil, fmt.Errorf("reserved import path %q", path)
	}
	if !provided {
		files = stdlib.Files(path)
	}
	if files == nil {
		return nil, fmt.Errorf("no source for import %q", path)
	}
	i.checked[path] = nil
	private := !provided && (path == "math" || path == "math/bits" || path == "reflect" || path == "crypto/internal/constanttime")
	pkg, err := i.source(path, files, private, true)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	i.checked[path] = pkg.Pkg
	return pkg.Pkg, nil
}

func (i *importer) declarations(path, api string) (*types.Package, error) {
	fset := i.prog.Fset
	file, err := parser.ParseFile(fset, path+".go", api, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	if path == "host" && file.Name.Name != "host" {
		return nil, fmt.Errorf("expected package host")
	}
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			if d.Tok == token.TYPE {
				for _, spec := range d.Specs {
					if t := spec.(*ast.TypeSpec); t.TypeParams != nil {
						return nil, fmt.Errorf("unsupported generic host type %s", t.Name)
					}
				}
				continue
			}
			if d.Tok == token.CONST || d.Tok == token.VAR {
				for _, spec := range d.Specs {
					value := spec.(*ast.ValueSpec)
					if d.Tok == token.VAR && len(value.Values) != 0 {
						return nil, fmt.Errorf("host variable initializer at %v", fset.Position(value.Pos()))
					}
					for _, name := range value.Names {
						if !name.IsExported() {
							return nil, fmt.Errorf("unexported host %s %s", d.Tok, name)
						}
					}
				}
				continue
			}
		case *ast.FuncDecl:
			if d.Type.TypeParams != nil {
				return nil, fmt.Errorf("unsupported generic host function %s", d.Name)
			}
			if d.Body == nil && d.Name.IsExported() {
				continue
			}
		}
		return nil, fmt.Errorf("invalid declaration at %v", fset.Position(decl.Pos()))
	}
	conf := types.Config{Sizes: i.model.Sizes()}
	pkg, err := conf.Check(path, fset, []*ast.File{file}, nil)
	if err != nil {
		return nil, err
	}
	i.register(dependency{pkg: pkg}, true)
	i.checked[path] = pkg
	return pkg, nil
}

func (i *importer) source(path string, sources map[string][]byte, runtime, importable bool) (*ssa.Package, error) {
	fset := i.prog.Fset
	var files, rangeFiles []*ast.File
	var mayPrint bool
	for _, name := range slices.Sorted(maps.Keys(sources)) {
		if strings.HasPrefix(name, EmbedPrefix) {
			continue
		}
		mode := parser.SkipObjectResolution
		if bytes.Contains(sources[name], []byte("//go:embed")) || bytes.Contains(sources[name], []byte("//go:linkname")) {
			mode |= parser.ParseComments
		}
		f, err := parser.ParseFile(fset, name, sources[name], mode)
		if err != nil {
			return nil, err
		}
		for _, decl := range f.Decls {
			if d, ok := decl.(*ast.FuncDecl); ok && d.Body == nil && !runtime {
				if err := checkExternal(f, d, !importable && i.externRoot); err != nil {
					return nil, fmt.Errorf("%s: %w", fset.Position(d.Pos()), err)
				}
			}
		}
		files = append(files, f)
		// Lowering the print builtins otherwise walks the entire Uses
		// map. Their spelling must occur literally in some input file.
		mayPrint = mayPrint || bytes.Contains(sources[name], []byte("print"))
		// The SSA workaround for constant-length ranges only applies to
		// files containing the range keyword. Comments can cause a harmless
		// extra walk. Neither print lowering nor embed introduces a range.
		if bytes.Contains(sources[name], []byte("range")) {
			rangeFiles = append(rangeFiles, f)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no Go source files")
	}
	// Avoid growing and rehashing the two largest type-checker maps in
	// big packages. Cap the hint so comments cannot inflate it arbitrarily.
	hint := 0
	for _, f := range files {
		hint = min(16384, hint+int(f.End()-f.Pos())/12)
	}
	// SSA uses the objects and their own scopes. Omit the optional
	// AST node to scope index.
	newInfo := func() *types.Info {
		return &types.Info{
			Types:        make(map[ast.Expr]types.TypeAndValue, hint),
			Defs:         make(map[*ast.Ident]types.Object),
			Uses:         make(map[*ast.Ident]types.Object, hint/2),
			Implicits:    make(map[ast.Node]types.Object),
			Instances:    make(map[*ast.Ident]types.Instance),
			Selections:   make(map[*ast.SelectorExpr]*types.Selection, hint/8),
			FileVersions: make(map[*ast.File]string),
		}
	}
	info := newInfo()
	conf := types.Config{Sizes: i.model.Sizes(), Importer: i}
	pkg, err := conf.Check(path, fset, files, info)
	if err != nil && !runtime {
		// Only the implementation-defined print builtins accept untyped
		// integers wider than int. Do not relax assignment/argument rules.
		info = newInfo()
		probe := conf
		probe.Error = func(error) {}
		partial, _ := probe.Check(path, fset, files, info)
		if widenPrint(fset, partial, files, info) {
			info = newInfo()
			pkg, err = conf.Check(path, fset, files, info)
		}
	}
	if err != nil {
		return nil, err
	}
	embedded, err := lowerEmbeds(fset, files, info, sources)
	if err != nil {
		return nil, err
	}
	// Resolve builtins before lowering so local declarations named print or
	// println retain normal Go semantics. Let go/types and SSA build the
	// variadic argument slice, including for go and deferred calls.
	if mayPrint && lowerPrint(fset, files, info) || embedded {
		info = newInfo()
		pkg, err = conf.Check(path, fset, files, info)
		if err != nil {
			return nil, err
		}
	}
	prepareArrayRanges(rangeFiles, info)
	if slices.Contains(pkg.Imports(), types.Unsafe) {
		prepareLayouts(info)
	}
	return i.register(dependency{pkg, files, info}, importable), nil
}

func (i *importer) register(d dependency, importable bool) *ssa.Package {
	if i.snapshot != nil {
		*i.snapshot = append(*i.snapshot, d)
	}
	result := i.prog.CreatePackage(d.pkg, d.files, d.info, importable)
	if d.info != nil {
		i.order = append(i.order, result)
	}
	return result
}

// PanicRuntime shares type identities with any explicit import of runtime.
// Programs without exceptions or a runtime import skip this package entirely.
func PanicRuntime(prog *ssa.Program, models ...abi.Model) (*ssa.Package, error) {
	if pkg := prog.ImportedPackage("runtime"); pkg != nil {
		return pkg, nil
	}
	i := newImporter(nil)
	i.prog = prog
	if len(models) > 0 {
		i.model = models[0]
	}
	pkg, err := i.source("runtime", runtime.PanicSources(), true, true)
	if err != nil {
		return nil, err
	}
	pkg.Build()
	return pkg, nil
}

// HostAPI exposes the default synthetic package named "host".
func HostAPI(pkg *ssa.Package) (string, error) {
	return HostAPIFor(pkg, "host")
}

// HostAPIFor describes the host's public API. Parameter names, function
// bodies and source locations do not participate in ABI compatibility.
func HostAPIFor(pkg *ssa.Package, hostPath string) (string, error) {
	name := pkg.Pkg.Name()
	if hostPath == "" || hostPath == "host" {
		name = "host"
	}
	decls := declarations{pkg: pkg.Pkg, types: make(map[string]string)}
	scope := pkg.Pkg.Scope()
	var funcs strings.Builder
	var constants strings.Builder
	var variables strings.Builder
	var methods []string
	for _, n := range scope.Names() {
		switch obj := scope.Lookup(n).(type) {
		case *types.Func:
			if !obj.Exported() {
				continue
			}
			sig, err := decls.signature(obj.Signature())
			if err != nil {
				return "", fmt.Errorf("%s.%s: %w", name, n, err)
			}
			fmt.Fprintf(&funcs, "func %s%s\n", n, sig)
		case *types.TypeName:
			if obj.Exported() {
				if _, err := decls.expr(obj.Type()); err != nil {
					return "", fmt.Errorf("%s.%s: %w", name, n, err)
				}
			}
			named, ok := obj.Type().(*types.Named)
			if !ok || named.TypeParams().Len() != 0 {
				continue
			}
			for i := range named.NumMethods() {
				method := named.Method(i)
				if !method.Exported() {
					continue
				}
				fn := method.Signature()
				recv, err := decls.expr(fn.Recv().Type())
				if err != nil {
					return "", fmt.Errorf("%s.%s.%s: %w", name, n, method.Name(), err)
				}
				sig, err := decls.signature(fn)
				if err != nil {
					return "", fmt.Errorf("%s.%s.%s: %w", name, n, method.Name(), err)
				}
				methods = append(methods, "func ("+recv+") "+method.Name()+sig+"\n")
			}
		case *types.Const:
			if !obj.Exported() {
				continue
			}
			typ := ""
			if basic, ok := obj.Type().(*types.Basic); !ok || basic.Info()&types.IsUntyped == 0 {
				value, err := decls.expr(obj.Type())
				if err != nil {
					return "", fmt.Errorf("%s.%s: %w", name, n, err)
				}
				typ = " " + value
			}
			value := constantExpression(obj.Val())
			if obj.Type() == types.Typ[types.UntypedRune] {
				value = "('\\x00' + " + value + ")"
			}
			fmt.Fprintf(&constants, "const %s%s = %s\n", n, typ, value)
		case *types.Var:
			if !obj.Exported() {
				continue
			}
			typ, err := decls.expr(obj.Type())
			if err != nil {
				return "", fmt.Errorf("%s.%s: %w", name, n, err)
			}
			fmt.Fprintf(&variables, "var %s %s\n", n, typ)
		}
	}
	var api strings.Builder
	fmt.Fprintf(&api, "package %s\n", name)
	for _, n := range slices.Sorted(maps.Keys(decls.types)) {
		fmt.Fprintf(&api, "type %s %s\n", n, decls.types[n])
	}
	api.WriteString(constants.String())
	api.WriteString(variables.String())
	api.WriteString(funcs.String())
	slices.Sort(methods)
	for _, method := range methods {
		api.WriteString(method)
	}
	return api.String(), nil
}

// ExactString may render a floating constant as an integer fraction. Keep
// floating operands so rechecking the declaration preserves both its value
// and its untyped kind instead of applying integer division.
func constantExpression(value constant.Value) string {
	switch value.Kind() {
	case constant.Bool:
		// A private named type in the API may shadow true or false.
		if constant.BoolVal(value) {
			return "(0 == 0)"
		}
		return "(0 != 0)"
	case constant.Float:
		if numerator := constant.Num(value); numerator.Kind() != constant.Unknown {
			return "(" + numerator.ExactString() + ".0 / " + constant.Denom(value).ExactString() + ".0)"
		}
	case constant.Complex:
		return "(" + constantExpression(constant.Real(value)) + " + (" + constantExpression(constant.Imag(value)) + ") * 1i)"
	}
	return value.ExactString()
}

type declarations struct {
	pkg   *types.Package
	types map[string]string
}

func (d declarations) signature(sig *types.Signature) (string, error) {
	if sig.TypeParams().Len() != 0 {
		return "", fmt.Errorf("unsupported generic function %s", sig)
	}
	var b strings.Builder
	for i, tuple := range []*types.Tuple{sig.Params(), sig.Results()} {
		if i == 1 {
			if tuple.Len() == 0 {
				break
			}
			b.WriteByte(' ')
		}
		b.WriteByte('(')
		for j := range tuple.Len() {
			if j > 0 {
				b.WriteString(", ")
			}
			t := tuple.At(j).Type()
			if i == 0 && sig.Variadic() && j == tuple.Len()-1 {
				b.WriteString("...")
				t = t.(*types.Slice).Elem()
			}
			value, err := d.expr(t)
			if err != nil {
				return "", err
			}
			b.WriteString(value)
		}
		b.WriteByte(')')
	}
	return b.String(), nil
}

// Reserve each name before descending into its definition. Recursive
// pointers, slices, channels and callbacks can then refer back to a pending type.
func (d declarations) define(name *types.TypeName, rhs types.Type, prefix string) (string, error) {
	n := name.Name()
	if name.Pkg() == nil { // predeclared any or error
		return n, nil
	}
	if name.Pkg() != d.pkg {
		return "", fmt.Errorf("host API cannot expose type %s from %q", n, name.Pkg().Path())
	}
	if _, ok := d.types[n]; !ok {
		d.types[n] = ""
		value, err := d.expr(rhs)
		if err != nil {
			return "", err
		}
		d.types[n] = prefix + value
	}
	return n, nil
}

func (d declarations) expr(t types.Type) (string, error) {
	// The host contract has declarations but no Go bodies for a guest
	// to specialize. Private generics are compiled within the host.
	if g, ok := t.(interface{ TypeParams() *types.TypeParamList }); ok && g.TypeParams().Len() > 0 {
		return "", fmt.Errorf("unsupported generic host type %s", t)
	}
	if n := abi.Size(t); n < 0 || n > wasm.LinkedMemoryPages*wasm.PageSize {
		return "", fmt.Errorf("invalid or oversized wasm32 type %s", t)
	}
	switch u := t.(type) {
	case *types.Named:
		return d.define(u.Obj(), u.Underlying(), "")
	case *types.Alias:
		return d.define(u.Obj(), u.Rhs(), "= ")
	case *types.Basic:
		if u.Info()&(types.IsBoolean|types.IsNumeric|types.IsString) != 0 {
			return u.Name(), nil
		}
	case *types.Pointer:
		el, err := d.expr(u.Elem())
		return "*" + el, err
	case *types.Slice:
		el, err := d.expr(u.Elem())
		return "[]" + el, err
	case *types.Chan:
		el, err := d.expr(u.Elem())
		switch u.Dir() {
		case types.SendOnly:
			return "chan<- " + el, err
		case types.RecvOnly:
			return "<-chan " + el, err
		}
		// Without parentheses the arrow would bind to the outer chan.
		if strings.HasPrefix(el, "<-chan ") {
			el = "(" + el + ")"
		}
		return "chan " + el, err
	case *types.Map:
		key, err := d.expr(u.Key())
		if err != nil {
			return "", err
		}
		el, err := d.expr(u.Elem())
		return "map[" + key + "]" + el, err
	case *types.Array:
		if u.Len() > 1<<31-1 {
			return "", fmt.Errorf("array length overflows int")
		}
		el, err := d.expr(u.Elem())
		return fmt.Sprintf("[%d]%s", u.Len(), el), err
	case *types.Struct:
		fields := make([]string, u.NumFields())
		for i := range fields {
			f := u.Field(i)
			field, err := d.expr(f.Type())
			if err != nil {
				return "", err
			}
			if !f.Embedded() {
				field = f.Name() + " " + field
			}
			if tag := u.Tag(i); tag != "" {
				field += fmt.Sprintf(" %q", tag)
			}
			fields[i] = field
		}
		return "struct{" + strings.Join(fields, "; ") + "}", nil
	case *types.Interface:
		if !u.IsMethodSet() {
			return "", fmt.Errorf("unsupported type constraint %s", u)
		}
		var members []string
		for i := range u.NumEmbeddeds() {
			embedded, err := d.expr(u.EmbeddedType(i))
			if err != nil {
				return "", err
			}
			members = append(members, embedded)
		}
		for i := range u.NumExplicitMethods() {
			method := u.ExplicitMethod(i)
			sig, err := d.signature(method.Signature())
			if err != nil {
				return "", err
			}
			members = append(members, method.Name()+sig)
		}
		slices.Sort(members)
		return "interface{" + strings.Join(members, "; ") + "}", nil
	case *types.Signature:
		sig, err := d.signature(u)
		return "func" + sig, err
	}
	return "", fmt.Errorf("unsupported host type %s", t)
}

// Resolve each constant in the lexical scope of its call, without the
// implicit int conversion applied to a variadic builtin argument.
func widenPrint(fset *token.FileSet, pkg *types.Package, files []*ast.File, info *types.Info) bool {
	changed := false
	for _, file := range files {
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, _ := ast.Unparen(call.Fun).(*ast.Ident)
			b, ok := info.Uses[id].(*types.Builtin)
			if !ok || b.Name() != "print" && b.Name() != "println" {
				return true
			}
			for i, arg := range call.Args {
				expr := &types.Info{Types: make(map[ast.Expr]types.TypeAndValue)}
				if types.CheckExpr(fset, pkg, arg.Pos(), arg, expr) != nil {
					continue
				}
				tv := expr.Types[arg]
				if tv.Type != types.Typ[types.UntypedInt] || tv.Value == nil {
					continue
				}
				name := "int64"
				if x, ok := constant.Int64Val(tv.Value); ok {
					if x == int64(int32(x)) {
						continue
					}
				} else if _, ok := constant.Uint64Val(tv.Value); ok {
					name = "uint64"
				} else {
					continue
				}
				if scope := pkg.Scope().Innermost(arg.Pos()); scope != nil {
					if _, obj := scope.LookupParent(name, arg.Pos()); obj != types.Universe.Lookup(name) {
						continue
					}
				}
				call.Args[i] = &ast.CallExpr{Fun: &ast.Ident{Name: name, NamePos: arg.Pos()}, Lparen: arg.Pos(), Args: []ast.Expr{arg}, Rparen: arg.End() - 1}
				changed = true
			}
			return true
		})
	}
	return changed
}

// Lower only references resolved to the two universe builtins. Keep the
// argument expressions in their original order and evaluate each once.
func lowerPrint(fset *token.FileSet, files []*ast.File, info *types.Info) bool {
	builtins := map[*ast.Ident]string{}
	for id, obj := range info.Uses {
		if b, ok := obj.(*types.Builtin); ok && (b.Name() == "print" || b.Name() == "println") {
			builtins[id] = "P" + b.Name()[1:]
		}
	}
	if len(builtins) == 0 {
		return false
	}
	used := map[string]bool{}
	for id := range info.Defs {
		used[id.Name] = true
	}
	for id := range info.Uses {
		used[id.Name] = true
	}
	name := "_go2wasmConsole"
	for used[name] {
		name += "_"
	}
	for _, f := range files {
		needed := false
		ast.Inspect(f, func(n ast.Node) bool {
			c, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			id, _ := ast.Unparen(c.Fun).(*ast.Ident)
			method := builtins[id]
			if method == "" {
				return true
			}
			needed = true
			selector := func(n string) ast.Expr {
				return &ast.SelectorExpr{X: &ast.Ident{Name: name, NamePos: id.Pos()}, Sel: &ast.Ident{Name: n, NamePos: id.Pos()}}
			}
			c.Fun = selector(method)
			// Preserve statically known header shapes before boxing as any.
			// A nil map, a nil interface and a nil slice print differently.
			for i, arg := range c.Args {
				t := info.TypeOf(arg)
				if tuple, ok := t.(*types.Tuple); ok {
					c.Args[i] = printTuple(arg, tuple, selector)
					continue
				}
				c.Args[i] = printArg(arg, t, selector)
			}
			return true
		})
		if needed {
			astutil.AddNamedImport(fset, f, name, ConsolePath)
		}
	}
	return true
}

func printArg(arg ast.Expr, t types.Type, selector func(string) ast.Expr) ast.Expr {
	var format string

	if _, generic := types.Unalias(t).(*types.TypeParam); generic {
		return arg
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		if u.Kind() == types.UnsafePointer {
			format = "Address"
		} else if _, ok := types.Unalias(t).(*types.Named); ok {
			format = strings.ToUpper(u.Name()[:1]) + u.Name()[1:]
		} else {
			return arg
		}
	case *types.Slice:
		format = "Slice"
	case *types.Chan, *types.Signature, *types.Pointer, *types.Map:
		format = "Address"
	case *types.Interface:
		format = "Interface"
	default:
		return arg
	}

	return &ast.CallExpr{Fun: selector(format), Lparen: arg.Pos(), Args: []ast.Expr{arg}, Rparen: arg.End() - 1}
}

// Evaluate a multi-result call once, without naming potentially private
// types. The conversions occur before boxing, including for deferred prints.
func printTuple(arg ast.Expr, tuple *types.Tuple, selector func(string) ast.Expr) ast.Expr {
	pos := arg.Pos()
	assign := &ast.AssignStmt{TokPos: pos, Tok: token.DEFINE, Rhs: []ast.Expr{arg}}
	ret := &ast.ReturnStmt{Return: pos}
	results := &ast.FieldList{Opening: pos, Closing: pos}
	changed := false
	for i := range tuple.Len() {
		name := fmt.Sprintf("_v%d", i)
		assign.Lhs = append(assign.Lhs, &ast.Ident{Name: name, NamePos: pos})
		id := &ast.Ident{Name: name, NamePos: pos}
		val := printArg(id, tuple.At(i).Type(), selector)
		changed = changed || val != id
		ret.Results = append(ret.Results, val)
		results.List = append(results.List, &ast.Field{Type: &ast.InterfaceType{Interface: pos, Methods: &ast.FieldList{Opening: pos, Closing: pos}}})
	}
	if !changed {
		return arg
	}
	fn := &ast.FuncLit{
		Type: &ast.FuncType{Func: pos, Params: &ast.FieldList{Opening: pos, Closing: pos}, Results: results},
		Body: &ast.BlockStmt{Lbrace: pos, List: []ast.Stmt{assign, ret}, Rbrace: arg.End() - 1},
	}
	return &ast.CallExpr{Fun: fn, Lparen: pos, Rparen: arg.End() - 1}
}
