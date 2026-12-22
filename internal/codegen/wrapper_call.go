package codegen

import (
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Recognize a value constructor and its inverse. Only handle the exact
// one-field layout, with no intervening calls, conversions or mutations.
func (e *emitter) identityWrapper(x *ssa.Call) bool {
	fn, ok := x.Call.Value.(*ssa.Function)
	if !ok || len(fn.Blocks) != 1 || len(fn.Params) != 1 || len(x.Call.Args) != 1 || len(fn.FreeVars) != 0 || e.suspends[fn] || e.intrinsics {
		return false
	}
	if id, ok := e.indices[fn]; !ok || id < len(e.module.Imports) || e.resultCalls[x].size != 0 || e.resultPlan != nil && e.resultPlan.tails[x] != nil {
		return false
	}
	body := fn.Blocks[0].Instrs
	if len(body) != 5 {
		return false
	}
	cell, ok := body[0].(*ssa.Alloc)
	if !ok || cell.Heap {
		return false
	}
	obj, ok := cell.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Struct)
	if !ok || obj.NumFields() != 1 || obj.Field(0).Name() == "_" || !types.IsInterface(obj.Field(0).Type()) || e.layout.Size(obj) != e.layout.Size(obj.Field(0).Type()) {
		return false
	}
	load, ok := body[3].(*ssa.UnOp)
	if !ok || load.Op != token.MUL {
		return false
	}
	ret, ok := body[4].(*ssa.Return)
	if !ok || len(ret.Results) != 1 || ret.Results[0] != load {
		return false
	}
	if field, ok := body[1].(*ssa.FieldAddr); ok {
		put, ok := body[2].(*ssa.Store)
		return ok && field.X == cell && field.Field == 0 && put.Addr == field && put.Val == fn.Params[0] && load.X == cell
	}
	put, ok := body[1].(*ssa.Store)
	field, isField := body[2].(*ssa.FieldAddr)
	if !ok || !isField || field.X != cell || field.Field != 0 || put.Addr != cell || put.Val != fn.Params[0] || load.X != field {
		return false
	}
	// A concrete assertion reads a stable box payload (or the immutable
	// zero value on failure). Never borrow an arbitrary caller's frame.
	arg := x.Call.Args[0]
	if get, ok := arg.(*ssa.Extract); ok && get.Index == 0 {
		arg = get.Tuple
	}
	test, ok := arg.(*ssa.TypeAssert)
	return ok && !types.IsInterface(test.AssertedType)
}

func (e *emitter) wrapperAddress(v ssa.Value) error {
	// Nil interfaces and slices use address zero. A struct must
	// still have an address on which field selection is valid.
	if err := e.load(v); err != nil {
		return err
	}
	n, err := e.allocationSize(v.Type())
	if err != nil {
		return err
	}
	e.zeroSize = max(e.zeroSize, n, 1)
	e.address(e.zeroBase)
	if err := e.load(v); err != nil {
		return err
	}
	e.Code.Op(wasm.Select)
	return nil
}
