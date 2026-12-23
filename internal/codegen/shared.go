package codegen

import (
	"go/types"
	"maps"
	"slices"
	"strconv"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// HostPackageSymbols fixes callback positions before the host is lowered.
// The same list accompanies type metadata when compiling future guests.
func HostPackageSymbols(root *ssa.Package, paths []string) []string {
	p := program{root: root, sharedPaths: paths}
	var symbols []string
	for _, path := range paths {
		if pkg := root.Prog.ImportedPackage(path); pkg != nil {
			symbols = append(symbols, p.publicSymbols(pkg.Pkg)...)
		}
	}
	slices.Sort(symbols)
	return slices.Compact(symbols)
}

func sharedPaths(paths []string) map[string]bool {
	set := make(map[string]bool, len(paths))
	for _, path := range paths {
		set[path] = true
	}
	return set
}

func (p *program) sharedPackage(path string) bool {
	if len(p.sharedPaths) != 0 {
		if p.sharedSet == nil {
			p.sharedSet = sharedPaths(p.sharedPaths)
		}
		return p.sharedSet[path]
	}
	return p.hostPath != "" && path == p.hostPath
}

func (p *program) publicPackage(pkg *ssa.Package) bool {
	if pkg == nil || pkg == p.hostAPI {
		return pkg != nil
	}
	if p.guest || len(p.sharedPaths) == 0 {
		return false
	}
	return p.sharedPackage(pkg.Pkg.Path())
}

func (p *program) apiPackages() []*ssa.Package {
	if p.guest {
		return nil
	}
	if len(p.sharedPaths) == 0 {
		if p.hostAPI != nil {
			return []*ssa.Package{p.hostAPI}
		}
		return nil
	}
	var packages []*ssa.Package
	for _, path := range p.sharedPaths {
		if pkg := p.root.Prog.ImportedPackage(path); pkg != nil {
			packages = append(packages, pkg)
		}
	}
	return packages
}

func (p *program) packageSymbol(path, name string) string {
	if len(p.sharedPaths) != 0 {
		return linker.Prefix + "package." + strconv.Itoa(len(path)) + "." + path + "." + name
	}
	return name
}

func (p *program) functionSymbol(fn *types.Func) string {
	if p.prepared != nil {
		if name := p.prepared.names[fn]; name != "" {
			return name
		}
	}
	return p.packageSymbol(fn.Pkg().Path(), symbol(fn))
}

func (p *program) globalSymbol(g *ssa.Global) string {
	return p.packageSymbol(g.Pkg.Pkg.Path(), linker.Prefix+"global."+g.Name())
}

func (p *program) callbackSlot(pkg *types.Package, name string) (int, bool) {
	if len(p.sharedPaths) == 0 {
		i, ok := slices.BinarySearch(p.publicSymbols(pkg), name)
		return i + 1, ok
	}
	i, ok := p.symbolIndex(name)
	return i + 1, ok
}

func functionPackage(fn *ssa.Function) *types.Package {
	if fn == nil {
		return nil
	}
	if fn.Pkg != nil {
		return fn.Pkg.Pkg
	}
	if obj, ok := fn.Object().(*types.Func); ok {
		return obj.Pkg()
	}
	if origin := fn.Origin(); origin != nil {
		if obj, ok := origin.Object().(*types.Func); ok {
			return obj.Pkg()
		}
	}
	return nil
}

func (p *program) sharedType(key string) (linker.Type, bool) {
	if p.lookupType != nil {
		return p.lookupType(key)
	}
	t, ok := p.sharedTypes[key]
	return t, ok
}
func (p *program) sharedSuspend(name string) (bool, bool) {
	if p.lookupSuspend != nil {
		return p.lookupSuspend(name)
	}
	v, ok := p.sharedSuspends[name]
	return v, ok
}

func (p *program) symbolIndex(name string) (int, bool) {
	if p.lookupSymbol != nil {
		return p.lookupSymbol(name)
	}
	return slices.BinarySearch(p.hostCallbacks, name)
}

type preparedHost struct {
	payload                    []byte
	err                        error
	imports                    map[*types.Signature]wasm.Function
	names                      map[*types.Func]string
	helpers                    []wasm.Function
	baseIndices, helperIndices map[string]int
	concreteTypes              map[types.Type]bool
	referencedLayouts          map[types.Type]bool
	validatedStorage           map[types.Type]int
	sharedSet                  map[string]bool
	hostMethodRecords          map[*types.Named]*methodRecords
}

// prepareImports records the Wasm calling convention of concrete Host
// declarations. No symbol is imported until a Guest actually references it.
// Unrepresentable signatures use the normal error path on first use.
func (h *preparedHost) prepareImports(roots []*types.Package, paths []string, model abi.Model) {
	p := program{layout: model, sharedPaths: paths}
	h.imports = make(map[*types.Signature]wasm.Function)
	h.names = make(map[*types.Func]string)
	add := func(fn *types.Func) {
		sig := fn.Signature()
		if sig.TypeParams().Len() != 0 || sig.RecvTypeParams().Len() != 0 {
			return
		}
		if f, err := p.importSignature(sig); err == nil {
			h.imports[sig] = f
			h.names[fn] = p.functionSymbol(fn)
		}
	}
	for _, pkg := range roots {
		scope := pkg.Scope()
		for _, name := range scope.Names() {
			switch obj := scope.Lookup(name).(type) {
			case *types.Func:
				if obj.Exported() {
					add(obj)
				}
			case *types.TypeName:
				n, ok := obj.Type().(*types.Named)
				if !ok || obj.IsAlias() || n.TypeParams().Len() != 0 || types.IsInterface(n) {
					continue
				}
				for i := range n.NumMethods() {
					add(n.Method(i))
				}
			}
		}
	}
	h.validatedStorage, h.concreteTypes, h.referencedLayouts = p.validatedStorage, p.concreteTypes, p.referencedLayouts
}

// PrepareGuest indexes the immutable part of the host's ABI and method tables.
// Per-build additions, SSA values and receiver paths belong to the guest.
func PrepareGuest(contract linker.Contract, roots []*types.Package, model abi.Model) func(*ssa.Package) (wasm.Module, error) {
	prepared := preparedHost{sharedSet: sharedPaths(contract.Paths)}
	prepared.payload, prepared.err = linkPayload(contract)
	prepared.prepareImports(roots, contract.Paths, model)
	prepared.helperIndices = make(map[string]int)
	for i, list := range [][]runtimeHelper{sharedHelpers, valueHelpers} {
		if i == 1 {
			prepared.baseIndices = maps.Clone(prepared.helperIndices)
		}
		for _, helper := range list {
			prepared.helperIndices[helper.name] = len(prepared.helpers)
			prepared.helpers = append(prepared.helpers, helper.signature(contract, model.Wide()))
		}
	}
	// Use the same key encoder as lowering without retaining its temporary
	// type-key cache in the reusable compiler.
	p := program{sharedTypes: contract.Types, lookupType: contract.LookupType}
	if contract.TypeMetadata >= linker.TypeMetadataAncestors {
		for _, pkg := range roots {
			for _, name := range pkg.Scope().Names() {
				obj, ok := pkg.Scope().Lookup(name).(*types.TypeName)
				if !ok || !obj.Exported() || obj.IsAlias() {
					continue
				}
				named, ok := obj.Type().(*types.Named)
				if !ok || named.TypeParams().Len() != 0 || types.IsInterface(named) {
					continue
				}
				ptr := types.NewPointer(named)
				key := interfaceKey{emitter: &emitter{program: &p}}
				key.typ(ptr)
				meta, ok := p.sharedType(key.String())
				if !ok || meta.Info <= 0 || !meta.Boxed || len(meta.Methods) == 0 {
					continue
				}
				if prepared.hostMethodRecords == nil {
					prepared.hostMethodRecords = make(map[*types.Named]*methodRecords)
				}
				prepared.hostMethodRecords[named] = newMethodRecords(ptr, meta, interfaceMethods(types.NewMethodSet(ptr)))
			}
		}
	}
	return func(pkg *ssa.Package) (wasm.Module, error) {
		return lowerModel(pkg, nil, contract, false, model, &prepared)
	}
}
