// Package codegen lowers Go SSA to WebAssembly instructions.
package codegen

import (
	"encoding/json"
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"sync"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

type program struct {
	module             *wasm.Module
	guest              bool
	firstType          int // first extra signature for indirect calls
	indices            map[*ssa.Function]int
	globals            map[*ssa.Global]int
	helpers            map[string]int
	intrinsics         bool
	zeroBase, zeroSize int // shared immutable zero value for aggregate constants
}

type library struct {
	functions []wasm.Function
	names     map[string]int
}

// Lower the allocator and collector once with the scalar backend itself.
// Keeping the library at index zero makes its internal calls relocatable
// across user programs without patching any instruction bytes.
var runtimeLibrary = sync.OnceValues(func() (*library, error) {
	return buildRuntime(runtime.Sources())
})

var hostLibrary = sync.OnceValues(func() (*library, error) {
	return buildRuntime(runtime.HostSources())
})

func buildRuntime(sources map[string][]byte) (*library, error) {
	pkg, err := frontend.BuildRuntime(sources)
	if err != nil {
		return nil, err
	}
	p := program{intrinsics: true}
	var funcs []*ssa.Function
	names := make(map[string]int)
	for _, name := range slices.Sorted(maps.Keys(pkg.Members)) {
		if fn := pkg.Func(name); fn != nil && fn.Blocks != nil && name != "init" {
			names[name] = len(funcs)
			funcs = append(funcs, fn)
		}
	}
	var m wasm.Module
	if err := p.emit(&m, funcs); err != nil {
		return nil, err
	}
	return &library{functions: m.Functions, names: names}, nil
}

// Lower shares the same emitter across all three build modes.
func Lower(pkg *ssa.Package, contract linker.Contract) (wasm.Module, error) {
	var m wasm.Module
	p := program{indices: make(map[*ssa.Function]int), globals: make(map[*ssa.Global]int), guest: contract.Kind == linker.Guest}
	if contract.Kind != "" {
		var err error
		m.Contract, err = json.Marshal(contract)
		if err != nil {
			return m, err
		}
		m.TableSize = runtime.TableSize
	}
	var funcs []*ssa.Function
	end := runtime.StaticBase // nil guard and heap metadata
	hasExport := false
	memory := m.TableSize != 0 || len(pkg.Pkg.Imports()) > 0
	if p.guest {
		end = 0 // offsets relative to the block allocated during guest start
	} else if m.TableSize != 0 {
		end += runtime.RegistryBytes
	}
	for _, name := range slices.Sorted(maps.Keys(pkg.Members)) {
		switch v := pkg.Members[name].(type) {
		case *ssa.Global:
			t := v.Type().Underlying().(*types.Pointer).Elem()
			size, err := storageSize(t)
			if err != nil {
				return m, fmt.Errorf("%s: %s: %w", pkg.Prog.Fset.Position(v.Pos()), name, err)
			}
			if size > abi.MaxBytes-end-runtime.ShadowBytes {
				return m, fmt.Errorf("static data exceeds linear memory limit")
			}
			p.globals[v] = end
			end += (max(1, size) + 7) &^ 7
			memory = true
		case *ssa.Function:
			if name == "init" {
				continue
			}
			if isExport(v) {
				hasExport = true
			}
			memory = memory || needsMemory(v)
			funcs = append(funcs, v)
		}
	}
	if !hasExport && contract.Kind != linker.Host {
		return m, fmt.Errorf("package has no exported function or main entry point")
	}
	init := pkg.Func("init")
	hasInit := len(init.Blocks) > 1 || len(init.Blocks[0].Instrs) > 1
	if hasInit {
		funcs = append(funcs, init)
		memory = memory || needsMemory(init)
	}
	if memory {
		if m.TableSize != 0 {
			if err := p.link(&m, funcs, contract); err != nil {
				return m, err
			}
		} else {
			lib, err := runtimeLibrary()
			if err != nil {
				return m, fmt.Errorf("compile standalone runtime: %w", err)
			}
			m.Functions = append(m.Functions, lib.functions...)
			p.helpers = lib.names
		}
		p.zeroBase = end
	}
	if err := p.emit(&m, funcs); err != nil {
		return wasm.Module{}, err
	}
	if memory || hasInit {
		end += (p.zeroSize + 7) &^ 7
		if end > abi.MaxBytes-runtime.ShadowBytes {
			return wasm.Module{}, fmt.Errorf("static data exceeds linear memory limit")
		}
		p.start(&m, end, memory, init)
	}
	return m, nil
}

func isExport(fn *ssa.Function) bool {
	return token.IsExported(fn.Name()) || (fn.Name() == "main" && fn.Pkg.Pkg.Name() == "main")
}

func needsMemory(fn *ssa.Function) bool {
	for _, p := range fn.Params {
		if reference(p.Type()) {
			return true
		}
	}
	results := fn.Signature.Results()
	for i := 0; i < results.Len(); i++ {
		if reference(results.At(i).Type()) {
			return true
		}
	}
	for _, b := range fn.Blocks {
		for _, inst := range b.Instrs {
			if v, ok := inst.(ssa.Value); ok && reference(v.Type()) {
				return true
			}
			var ops [6]*ssa.Value
			for _, operand := range inst.Operands(ops[:0]) {
				if *operand != nil && reference((*operand).Type()) {
					return true
				}
			}
		}
	}
	return false
}

func (p *program) emit(m *wasm.Module, funcs []*ssa.Function) error {
	p.module = m
	if p.indices == nil {
		p.indices = make(map[*ssa.Function]int)
	}
	first := len(m.Imports) + len(m.Functions)
	// Linked modules append a start function, guests also append close.
	p.firstType = first + len(funcs) + 1
	if p.guest {
		p.firstType++
	}
	for i, fn := range funcs {
		p.indices[fn] = first + i
		// Reserve host-owned callback slots in declaration-name order.
		// A guest can pass a host export back to the host as a function value.
		if m.TableSize != 0 && !p.guest && token.IsExported(fn.Name()) {
			if len(m.Declared) >= runtime.GroupSize-1 {
				return fmt.Errorf("host exports exceed %d function slots", runtime.GroupSize-1)
			}
			m.Declared = append(m.Declared, first+i)
		}
	}
	for _, fn := range funcs {
		e := emitter{program: p, locals: make(map[ssa.Value]int), tuples: make(map[ssa.Value][]int), roots: make(map[int]int)}
		if !p.intrinsics && isExport(fn) {
			e.Export = fn.Name()
		}
		if err := e.function(fn); err != nil {
			return fmt.Errorf("%s: %s: %w", fn.Prog.Fset.Position(fn.Pos()), fn.Name(), err)
		}
		m.Functions = append(m.Functions, e.Function)
	}
	return nil
}
