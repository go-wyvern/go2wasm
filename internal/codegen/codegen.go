// Package codegen lowers Go SSA to WebAssembly instructions.
package codegen

import (
	"fmt"
	"go/token"
	"go/types"
	"maps"
	"slices"
	"sync"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

type program struct {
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
	pkg, err := frontend.BuildRuntime(runtime.Sources())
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
})

// Lower preserves the compact, memory-free format for scalar-only modules.
func Lower(pkg *ssa.Package) (wasm.Module, error) {
	var m wasm.Module
	p := program{globals: make(map[*ssa.Global]int)}
	var funcs []*ssa.Function
	end := runtime.StaticBase // nil guard and heap metadata
	hasExport := false
	memory := len(pkg.Pkg.Imports()) > 0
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
	if !hasExport {
		return m, fmt.Errorf("package has no exported function or main entry point")
	}
	init := pkg.Func("init")
	hasInit := len(init.Blocks) > 1 || len(init.Blocks[0].Instrs) > 1
	if hasInit {
		funcs = append(funcs, init)
		memory = memory || needsMemory(init)
	}
	if memory {
		lib, err := runtimeLibrary()
		if err != nil {
			return m, fmt.Errorf("compile standalone runtime: %w", err)
		}
		p.helpers = lib.names
		p.zeroBase = end
		m.Functions = append(m.Functions, lib.functions...)
	}
	if err := p.emit(&m, funcs); err != nil {
		return wasm.Module{}, err
	}
	if memory || hasInit {
		var code wasm.Buf
		if memory {
			end += (p.zeroSize + 7) &^ 7
			if end > abi.MaxBytes-runtime.ShadowBytes {
				return wasm.Module{}, fmt.Errorf("static data exceeds linear memory limit")
			}
			m.MemoryPages = (end + runtime.ShadowBytes + wasm.PageSize - 1) / wasm.PageSize
			code.Op(wasm.I32Const)
			code.Int(int64(end))
			code.Op(wasm.Call)
			code.Index(p.helpers["initHeap"])
		}
		if hasInit {
			code.Op(wasm.Call)
			code.Index(p.indices[init])
		}
		code.Op(wasm.End)
		start := len(m.Functions)
		m.Start = &start
		m.Functions = append(m.Functions, wasm.Function{Code: code})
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
	p.indices = make(map[*ssa.Function]int, len(funcs))
	for i, fn := range funcs {
		p.indices[fn] = len(m.Functions) + i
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
