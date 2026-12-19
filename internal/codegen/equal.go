package codegen

import (
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Comparing raw bytes would include padding and get NaNs and signed zero
// wrong. Walk the typed fields and exit on the first unequal component.
func (e *emitter) compareValues(x *ssa.BinOp) error {
	result := e.scratch()
	e.i32(0)
	e.local(wasm.LocalSet, result)
	e.Code.Op(wasm.Block, wasm.Empty)
	if err := e.compareParts(x, x.X.Type(), 0, nil); err != nil {
		return err
	}
	e.i32(1)
	e.local(wasm.LocalSet, result)
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, result)
	if x.Op == token.NEQ {
		e.Code.Op(wasm.I32Eqz)
	}
	return nil
}

// Each nested array adds an offset local and one loop label. This keeps
// emitted code size independent of array length.
func (e *emitter) compareParts(x *ssa.BinOp, t types.Type, off int, offsets []int) error {
	switch u := t.Underlying().(type) {
	case *types.Struct:
		for i := range u.NumFields() {
			if u.Field(i).Name() == "_" {
				continue
			}
			if err := e.compareParts(x, u.Field(i).Type(), off+abi.FieldOffset(u, i), offsets); err != nil {
				return err
			}
		}
	case *types.Array:
		size := abi.Size(u)
		if size == 0 {
			return nil
		}
		idx := e.scratch()
		e.i32(0)
		e.local(wasm.LocalSet, idx)
		e.Code.Op(wasm.Loop, wasm.Empty)
		if err := e.compareParts(x, u.Elem(), off, append(offsets, idx)); err != nil {
			return err
		}
		e.local(wasm.LocalGet, idx)
		e.i32(abi.Size(u.Elem()))
		e.Code.Op(wasm.I32Add)
		e.local(wasm.LocalTee, idx)
		e.i32(size)
		e.Code.Op(wasm.I32LtU, wasm.BrIf, 0, wasm.End)
	default:
		kind, err := representation(t)
		if err != nil {
			return err
		}
		op, _, align := access(t)
		for _, v := range []ssa.Value{x.X, x.Y} {
			if err := e.load(v); err != nil {
				return err
			}
			for _, idx := range offsets {
				e.local(wasm.LocalGet, idx)
				e.Code.Op(wasm.I32Add)
			}
			e.Code.Mem(op, align, off)
		}
		e.Code.Op(opcode(token.NEQ, kind, false), wasm.BrIf)
		e.Code.Index(len(offsets))
	}
	return nil
}

func (e *emitter) scratch() int {
	id := len(e.Params) + len(e.Locals)
	e.Locals = append(e.Locals, wasm.I32)
	return id
}
