package codegen

import (
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Only the private, bodyless functions in the bundled math sources are
// intrinsic. Public wrappers remain ordinary Go functions, including when
// passed as callbacks, and supplied Go source with a body takes precedence.
var mathInstructions = map[string]map[string]byte{
	"math": {
		"float32bits":     wasm.I32ReinterpretF32,
		"float32frombits": wasm.F32ReinterpretI32,
		"float64bits":     wasm.I64ReinterpretF64,
		"float64frombits": wasm.F64ReinterpretI64,
		"abs":             wasm.F64Abs,
		"ceil":            wasm.F64Ceil,
		"floor":           wasm.F64Floor,
		"trunc":           wasm.F64Trunc,
		"nearest":         wasm.F64Nearest,
		"sqrt":            wasm.F64Sqrt,
		"copysign":        wasm.F64Copysign,
	},
	"math/bits": {
		"clz32":    wasm.I32Clz,
		"clz64":    wasm.I64Clz,
		"ctz32":    wasm.I32Ctz,
		"ctz64":    wasm.I64Ctz,
		"popcnt32": wasm.I32Popcnt,
		"popcnt64": wasm.I64Popcnt,
		"rotl32":   wasm.I32Rotl,
		"rotl64":   wasm.I64Rotl,
	},
}

func (e *emitter) mathIntrinsic(fn *ssa.Function, args []ssa.Value) (bool, error) {
	if fn.Pkg == nil || fn.Blocks != nil {
		return false, nil
	}
	if fn.Pkg.Pkg.Path() == "crypto/internal/constanttime" && fn.Name() == "boolToUint8" {
		// Comparisons already return i32 0 or 1. Keep the conversion branchless.
		return true, e.load(args[0])
	}
	op, ok := mathInstructions[fn.Pkg.Pkg.Path()][fn.Name()]
	if !ok {
		return false, nil
	}
	for _, v := range args {
		if err := e.load(v); err != nil {
			return true, err
		}
	}
	e.Code.Op(op)
	return true, nil
}

// Only a call lowered to a Wasm instruction has no panic, allocation or
// suspension effects. Keep the checks on imports and ordinary Go bodies.
func (e *emitter) scalarWrapper(x *ssa.Call) bool {
	fn, ok := x.Call.Value.(*ssa.Function)
	if !ok || fn.Pkg == nil || mathInstructions[fn.Pkg.Pkg.Path()] == nil {
		return false
	}
	id, known := e.indices[fn]
	if !known {
		return len(fn.Blocks) == 0 && mathInstructions[fn.Pkg.Pkg.Path()][fn.Name()] != 0
	}
	return id >= len(e.module.Imports) && len(x.Call.Args) == len(fn.Params) && e.mathWrapper(fn) != nil
}

// A direct call to a Go wrapper that forwards its parameters to a single
// intrinsic has exactly the same result. Function values still use the
// ordinary entry and table slot. Never bypass a user-provided definition.
func (e *emitter) mathWrapper(fn *ssa.Function) *ssa.Function {
	if len(fn.Blocks) != 1 || len(fn.Blocks[0].Instrs) != 2 {
		return nil
	}
	body := fn.Blocks[0].Instrs
	op, ok := body[0].(*ssa.Call)
	if !ok || len(op.Call.Args) != len(fn.Params) {
		return nil
	}
	inner, ok := op.Call.Value.(*ssa.Function)
	if !ok || inner.Pkg == nil || inner.Blocks != nil || mathInstructions[inner.Pkg.Pkg.Path()][inner.Name()] == 0 {
		return nil
	}
	if _, defined := e.indices[inner]; defined {
		return nil
	}
	ret, ok := body[1].(*ssa.Return)
	if !ok || len(ret.Results) != 1 || ret.Results[0] != op {
		return nil
	}
	for i, arg := range op.Call.Args {
		if arg != fn.Params[i] {
			return nil
		}
	}
	return inner
}
