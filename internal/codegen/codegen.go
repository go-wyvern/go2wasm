// Package codegen lowers Go SSA to WebAssembly instructions.
package codegen

import (
	"fmt"
	"go/token"
	"maps"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Lower generates all functions in deterministic order. Assigning the
// indices up front allows forward references, including mutual recursion.
func Lower(pkg *ssa.Package) ([]wasm.Function, error) {
	var funcs []*ssa.Function
	indices := make(map[*ssa.Function]int)
	for _, name := range slices.Sorted(maps.Keys(pkg.Members)) {
		fn := pkg.Func(name)
		if fn != nil && name != "init" {
			indices[fn] = len(funcs)
			funcs = append(funcs, fn)
		}
	}
	out := make([]wasm.Function, len(funcs))
	hasExport := false
	for i, fn := range funcs {
		e := emitter{indices: indices, locals: make(map[ssa.Value]int)}
		if token.IsExported(fn.Name()) || (fn.Name() == "main" && pkg.Pkg.Name() == "main") {
			e.Export = fn.Name()
			hasExport = true
		}
		if err := e.function(fn); err != nil {
			return nil, fmt.Errorf("%s: %s: %w", pkg.Prog.Fset.Position(fn.Pos()), fn.Name(), err)
		}
		out[i] = e.Function
	}
	if !hasExport {
		return nil, fmt.Errorf("package has no exported function or main entry point")
	}
	return out, nil
}
