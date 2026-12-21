package codegen

import (
	"fmt"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func (e *emitter) unary(x *ssa.UnOp) error {
	t, err := e.scalar(x.X.Type())
	if err != nil {
		return err
	}
	if x.Op == token.SUB && (t == wasm.I32 || t == wasm.I64) {
		e.integer(t, 0)
	}
	if err := e.load(x.X); err != nil {
		return err
	}
	switch x.Op {
	case token.NOT:
		e.Code.Op(wasm.I32Eqz)
	case token.SUB:
		switch t {
		case wasm.F32:
			e.Code.Op(wasm.F32Neg)
		case wasm.F64:
			e.Code.Op(wasm.F64Neg)
		default:
			e.Code.Op(opcode(token.SUB, t, false))
		}
	case token.XOR:
		e.integer(t, -1)
		e.Code.Op(opcode(token.XOR, t, false))
	default:
		return fmt.Errorf("unsupported unary operation %s", x.Op)
	}
	return nil
}

// Each column gives the Wasm instruction for one operand kind. Zero means
// the opcode is unavailable. Comparisons use the input type, not the result.
type opcodes struct{ i32, u32, i64, u64, f32, f64 byte }

var operators = map[token.Token]opcodes{
	token.EQL: {wasm.I32Eq, wasm.I32Eq, wasm.I64Eq, wasm.I64Eq, wasm.F32Eq, wasm.F64Eq},
	token.NEQ: {wasm.I32Ne, wasm.I32Ne, wasm.I64Ne, wasm.I64Ne, wasm.F32Ne, wasm.F64Ne},
	token.LSS: {wasm.I32LtS, wasm.I32LtU, wasm.I64LtS, wasm.I64LtU, wasm.F32Lt, wasm.F64Lt},
	token.GTR: {wasm.I32GtS, wasm.I32GtU, wasm.I64GtS, wasm.I64GtU, wasm.F32Gt, wasm.F64Gt},
	token.LEQ: {wasm.I32LeS, wasm.I32LeU, wasm.I64LeS, wasm.I64LeU, wasm.F32Le, wasm.F64Le},
	token.GEQ: {wasm.I32GeS, wasm.I32GeU, wasm.I64GeS, wasm.I64GeU, wasm.F32Ge, wasm.F64Ge},
	token.ADD: {wasm.I32Add, wasm.I32Add, wasm.I64Add, wasm.I64Add, wasm.F32Add, wasm.F64Add},
	token.SUB: {wasm.I32Sub, wasm.I32Sub, wasm.I64Sub, wasm.I64Sub, wasm.F32Sub, wasm.F64Sub},
	token.MUL: {wasm.I32Mul, wasm.I32Mul, wasm.I64Mul, wasm.I64Mul, wasm.F32Mul, wasm.F64Mul},
	token.QUO: {wasm.I32DivS, wasm.I32DivU, wasm.I64DivS, wasm.I64DivU, wasm.F32Div, wasm.F64Div},
	token.REM: {wasm.I32RemS, wasm.I32RemU, wasm.I64RemS, wasm.I64RemU, 0, 0},
	token.AND: {wasm.I32And, wasm.I32And, wasm.I64And, wasm.I64And, 0, 0},
	token.OR:  {wasm.I32Or, wasm.I32Or, wasm.I64Or, wasm.I64Or, 0, 0},
	token.XOR: {wasm.I32Xor, wasm.I32Xor, wasm.I64Xor, wasm.I64Xor, 0, 0},
	token.SHL: {wasm.I32Shl, wasm.I32Shl, wasm.I64Shl, wasm.I64Shl, 0, 0},
	token.SHR: {wasm.I32ShrS, wasm.I32ShrU, wasm.I64ShrS, wasm.I64ShrU, 0, 0},
}

func opcode(op token.Token, t byte, u bool) byte {
	codes := operators[op]
	switch t {
	case wasm.I32:
		if u {
			return codes.u32
		}
		return codes.i32
	case wasm.I64:
		if u {
			return codes.u64
		}
		return codes.i64
	case wasm.F32:
		return codes.f32
	case wasm.F64:
		return codes.f64
	}
	return 0
}

func (e *emitter) binary(x *ssa.BinOp) error {
	if reference(x.X.Type()) || isFunc(x.X.Type()) {
		if x.Op != token.EQL && x.Op != token.NEQ {
			return fmt.Errorf("unsupported pointer operation %s", x.Op)
		}
		for _, v := range []ssa.Value{x.X, x.Y} {
			switch v.Type().Underlying().(type) {
			case *types.Slice:
				if err := e.sliceWord(v, 0); err != nil {
					return err
				}
			case *types.Pointer, *types.Signature, *types.Map, *types.Chan, *types.Basic: // unsafe.Pointer
				if err := e.load(v); err != nil {
					return err
				}
			default:
				return e.compareValues(x)
			}
		}
		e.Code.Op(opcode(x.Op, wasm.I32, false))
		return nil
	}
	t, err := e.scalar(x.X.Type())
	if err != nil {
		return err
	}
	u := unsigned(x.X.Type())
	op := x.Op
	if e.fn != nil && (op == token.QUO || op == token.REM) && (t == wasm.I32 || t == wasm.I64) {
		if err := e.load(x.Y); err != nil {
			return err
		}
		e.integer(t, 0)
		e.Code.Op(opcode(token.EQL, t, false))
		e.guard(runtime.FaultDivide)
	}
	switch op {
	case token.SHL, token.SHR:
		return e.shift(x, t, u)
	case token.QUO:
		if !u && (t == wasm.I32 || t == wasm.I64) {
			return e.divSigned(x, t)
		}
	case token.AND_NOT:
		op = token.AND
	}
	code := opcode(op, t, u)
	if code == 0 {
		return fmt.Errorf("unsupported binary operation %s", x.Op)
	}
	if err := e.load(x.X); err != nil {
		return err
	}
	if err := e.load(x.Y); err != nil {
		return err
	}
	if x.Op == token.AND_NOT {
		e.integer(t, -1)
		e.Code.Op(opcode(token.XOR, t, u))
	}
	e.Code.Op(code)
	return nil
}

// Wasm div_s traps on MinInt / -1. Go requires wrapping negation.
func (e *emitter) divSigned(x *ssa.BinOp, t byte) error {
	if err := e.load(x.Y); err != nil {
		return err
	}
	e.integer(t, -1)
	e.Code.Op(opcode(token.EQL, t, false), wasm.If, t)
	e.integer(t, 0)
	if err := e.load(x.X); err != nil {
		return err
	}
	e.Code.Op(opcode(token.SUB, t, false), wasm.Else)
	if err := e.load(x.X); err != nil {
		return err
	}
	if err := e.load(x.Y); err != nil {
		return err
	}
	e.Code.Op(opcode(token.QUO, t, false), wasm.End)
	return nil
}

// Wasm masks the shift count. Check it at its original width before narrowing.
func (e *emitter) shift(x *ssa.BinOp, t byte, u bool) error {
	count, err := e.scalar(x.Y.Type())
	if err != nil {
		return err
	}
	width := int64(32)
	if t == wasm.I64 {
		width = 64
	}
	if !unsigned(x.Y.Type()) {
		if err := e.load(x.Y); err != nil {
			return err
		}
		e.integer(count, 0)
		e.Code.Op(opcode(token.LSS, count, false))
		e.guard(runtime.FaultShift)
	}
	if err := e.load(x.Y); err != nil {
		return err
	}
	e.integer(count, width)
	e.Code.Op(opcode(token.GEQ, count, true), wasm.If, t)
	if x.Op == token.SHR && !u {
		if err := e.load(x.X); err != nil {
			return err
		}
		e.integer(t, width-1)
		e.Code.Op(opcode(token.SHR, t, false))
	} else {
		e.integer(t, 0)
	}
	e.Code.Op(wasm.Else)
	if err := e.load(x.X); err != nil {
		return err
	}
	if err := e.load(x.Y); err != nil {
		return err
	}
	if t != count {
		if t == wasm.I64 {
			e.Code.Op(wasm.I64ExtendI32U)
		} else {
			e.Code.Op(wasm.I32WrapI64)
		}
	}
	e.Code.Op(opcode(x.Op, t, u), wasm.End)
	return nil
}

// Use Wasm's floating-point min/max to preserve NaNs and signed zero.
// The SSA operands are already evaluated, so selecting an integer winner
// must only read each operand, never call the original expressions again.
func (e *emitter) minMax(name string, args []ssa.Value) error {
	t := args[0].Type()
	k, err := e.representation(t)
	if err != nil {
		return err
	}
	if err := e.load(args[0]); err != nil {
		return err
	}
	if k == wasm.F32 || k == wasm.F64 {
		op, maximum := wasm.F32Min, wasm.F32Max
		if k == wasm.F64 {
			op, maximum = wasm.F64Min, wasm.F64Max
		}
		if name == "max" {
			op = maximum
		}
		for _, arg := range args[1:] {
			if err := e.load(arg); err != nil {
				return err
			}
			e.Code.Op(op)
		}
		return nil
	}
	cmp := token.LSS
	if name == "max" {
		cmp = token.GTR
	}
	a, b := e.temp(k), e.temp(k)
	for _, arg := range args[1:] {
		e.local(wasm.LocalTee, a)
		if err := e.load(arg); err != nil {
			return err
		}
		e.local(wasm.LocalTee, b)
		e.local(wasm.LocalGet, a)
		e.local(wasm.LocalGet, b)
		if isString(t) {
			e.helper("compareString")
			e.i32(0)
		}
		e.Code.Op(opcode(cmp, k, unsigned(t)), wasm.Select)
	}
	return nil
}
