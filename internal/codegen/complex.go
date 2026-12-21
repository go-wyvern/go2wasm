package codegen

import (
	"encoding/binary"
	"fmt"
	"go/constant"
	"go/token"
	"go/types"
	"math"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// A complex value has the same layout as [2]float32 or [2]float64:
// real first, imaginary second. Like other aggregates, its SSA representation
// is a pointer to an immutable snapshot.
func componentKind(t types.Type) byte {
	if t.Underlying().(*types.Basic).Kind() == types.Complex64 {
		return wasm.F32
	}
	return wasm.F64
}

func (e *emitter) complexConst(c *ssa.Const) error {
	v := c.Value
	if v == nil {
		v = constant.MakeInt64(0)
	}
	k := componentKind(c.Type())
	var data []byte
	for _, part := range []constant.Value{constant.Real(v), constant.Imag(v)} {
		if k == wasm.F32 {
			f, _ := constant.Float32Val(part)
			data = binary.LittleEndian.AppendUint32(data, math.Float32bits(f))
		} else {
			f, _ := constant.Float64Val(part)
			data = binary.LittleEndian.AppendUint64(data, math.Float64bits(f))
		}
	}
	e.address(e.literal(data))
	return nil
}

func (e *emitter) component(v ssa.Value, i int) error {
	if err := e.load(v); err != nil {
		return err
	}
	load, _, align := slotOps(componentKind(v.Type()))
	e.Code.Mem(load, align, i<<align)
	return nil
}

// All operands are already evaluated and rooted. emit only loads the SSA
// values or performs scalar arithmetic, so no allocation can precede the
// publication of the new snapshot in the caller's shadow frame.
func (e *emitter) complexValue(kind byte, emit func(int) error) error {
	_, store, align := slotOps(kind)
	base := e.scratch()
	e.i32(2 << align)
	e.helper("alloc")
	e.local(wasm.LocalSet, base)
	for i := range 2 {
		e.local(wasm.LocalGet, base)
		if err := emit(i); err != nil {
			return err
		}
		e.Code.Mem(store, align, i<<align)
	}
	e.local(wasm.LocalGet, base)
	return nil
}

func (e *emitter) complexBuiltin(name string, args []ssa.Value) error {
	switch name {
	case "real":
		return e.component(args[0], 0)
	case "imag":
		return e.component(args[0], 1)
	case "complex":
		k, err := e.scalar(args[0].Type())
		if err != nil {
			return err
		}
		return e.complexValue(k, func(i int) error { return e.load(args[i]) })
	}
	return fmt.Errorf("unsupported complex builtin %q", name)
}

func (e *emitter) complexUnary(x *ssa.UnOp) error {
	if x.Op != token.SUB {
		return fmt.Errorf("unsupported complex unary operation %s", x.Op)
	}
	k := componentKind(x.Type())
	return e.complexValue(k, func(i int) error {
		if err := e.component(x.X, i); err != nil {
			return err
		}
		if k == wasm.F32 {
			e.Code.Op(wasm.F32Neg)
		} else {
			e.Code.Op(wasm.F64Neg)
		}
		return nil
	})
}

func (e *emitter) complexConvert(v ssa.Value, target types.Type) error {
	src, dst := componentKind(v.Type()), componentKind(target)
	if src == dst {
		return e.load(v)
	}
	return e.complexValue(dst, func(i int) error {
		if err := e.component(v, i); err != nil {
			return err
		}
		if dst == wasm.F32 {
			e.Code.Op(wasm.F32DemoteF64)
		} else {
			e.Code.Op(wasm.F64PromoteF32)
		}
		return nil
	})
}

func (e *emitter) complexBinary(x *ssa.BinOp) error {
	k := componentKind(x.X.Type())
	switch x.Op {
	case token.EQL, token.NEQ:
		// A component's numeric equality handles signed zero and NaNs.
		return e.compareValues(x)
	case token.ADD, token.SUB:
		return e.complexValue(k, func(i int) error {
			if err := e.component(x.X, i); err != nil {
				return err
			}
			if err := e.component(x.Y, i); err != nil {
				return err
			}
			e.Code.Op(opcode(x.Op, k, false))
			return nil
		})
	case token.MUL, token.QUO:
		// Go evaluates the products and quotients of complex64 operands in
		// double precision, then rounds each final component once.
		var v [4]int
		for i, z := range []ssa.Value{x.X, x.X, x.Y, x.Y} {
			if err := e.component(z, i%2); err != nil {
				return err
			}
			if k == wasm.F32 {
				e.Code.Op(wasm.F64PromoteF32)
			}
			v[i] = e.temp(wasm.F64)
			e.local(wasm.LocalSet, v[i])
		}
		a, b, c, d := v[0], v[1], v[2], v[3]
		var q [2]int
		if x.Op == token.QUO {
			q = e.complexQuotient(a, b, c, d)
		}
		return e.complexValue(k, func(i int) error {
			switch {
			case x.Op == token.QUO:
				e.local(wasm.LocalGet, q[i])
			case i == 0:
				e.crossProducts(a, c, b, d, wasm.F64Sub)
			default:
				e.crossProducts(a, d, b, c, wasm.F64Add)
			}
			if k == wasm.F32 {
				e.Code.Op(wasm.F32DemoteF64)
			}
			return nil
		})
	}
	return fmt.Errorf("unsupported complex operation %s", x.Op)
}

func (e *emitter) crossProducts(a, b, c, d int, op byte) {
	for _, pair := range [][2]int{{a, b}, {c, d}} {
		e.local(wasm.LocalGet, pair[0])
		e.local(wasm.LocalGet, pair[1])
		e.Code.Op(wasm.F64Mul)
	}
	e.Code.Op(op)
}

// Smith's algorithm scales by the larger divisor component. Squaring both
// components first would overflow or underflow for otherwise finite results.
func (e *emitter) complexQuotient(a, b, c, d int) [2]int {
	result := [2]int{e.temp(wasm.F64), e.temp(wasm.F64)}
	ratio, denom := e.temp(wasm.F64), e.temp(wasm.F64)
	get := func(id int) { e.local(wasm.LocalGet, id) }
	set := func(id int) { e.local(wasm.LocalSet, id) }
	abs := func(id int) { get(id); e.Code.Op(wasm.F64Abs) }
	calc := func(x, y, scale, small int, imaginary bool) {
		get(small)
		get(scale)
		e.Code.Op(wasm.F64Div)
		set(ratio)
		get(scale)
		get(ratio)
		get(small)
		e.Code.Op(wasm.F64Mul, wasm.F64Add)
		set(denom)
		get(x)
		get(y)
		get(ratio)
		e.Code.Op(wasm.F64Mul, wasm.F64Add)
		get(denom)
		e.Code.Op(wasm.F64Div)
		set(result[0])
		if imaginary {
			get(x)
			get(ratio)
			e.Code.Op(wasm.F64Mul)
			get(y)
		} else {
			get(y)
			get(x)
			get(ratio)
			e.Code.Op(wasm.F64Mul)
		}
		e.Code.Op(wasm.F64Sub)
		get(denom)
		e.Code.Op(wasm.F64Div)
		set(result[1])
	}
	abs(c)
	abs(d)
	e.Code.Op(wasm.F64Ge, wasm.If, wasm.Empty)
	calc(a, b, c, d, false)
	e.Code.Op(wasm.Else)
	calc(b, a, d, c, true)
	e.Code.Op(wasm.End)

	// Recover signs for zero and infinite divisors and infinite numerators
	// when both preliminary components are NaN (C99 Annex G).
	number := func(x float64) {
		e.Code.Op(wasm.F64Const)
		e.Code = binary.LittleEndian.AppendUint64(e.Code, math.Float64bits(x))
	}
	inf := math.Inf(1)
	zero := func(x int) { get(x); number(0); e.Code.Op(wasm.F64Eq) }
	infinite := func(x int) { abs(x); number(inf); e.Code.Op(wasm.F64Eq) }
	finite := func(x int) { abs(x); number(inf); e.Code.Op(wasm.F64Lt) }
	normalize := func(x int) {
		number(1)
		number(0)
		infinite(x)
		e.Code.Op(wasm.Select)
		get(x)
		e.Code.Op(wasm.F64Copysign)
		set(x)
	}
	fix := func(scale float64) {
		number(scale)
		e.crossProducts(a, c, b, d, wasm.F64Add)
		e.Code.Op(wasm.F64Mul)
		set(result[0])
		number(scale)
		e.crossProducts(b, c, a, d, wasm.F64Sub)
		e.Code.Op(wasm.F64Mul)
		set(result[1])
	}
	for _, x := range result {
		get(x)
		get(x)
		e.Code.Op(wasm.F64Ne)
	}
	e.Code.Op(wasm.I32And, wasm.If, wasm.Empty)
	zero(c)
	zero(d)
	e.Code.Op(wasm.I32And, wasm.If, wasm.Empty)
	for i, x := range []int{a, b} {
		number(inf)
		get(c)
		e.Code.Op(wasm.F64Copysign)
		get(x)
		e.Code.Op(wasm.F64Mul)
		set(result[i])
	}
	e.Code.Op(wasm.Else)
	infinite(a)
	infinite(b)
	e.Code.Op(wasm.I32Or)
	finite(c)
	finite(d)
	e.Code.Op(wasm.I32And, wasm.I32And, wasm.If, wasm.Empty)
	normalize(a)
	normalize(b)
	fix(inf)
	e.Code.Op(wasm.Else)
	infinite(c)
	infinite(d)
	e.Code.Op(wasm.I32Or)
	finite(a)
	finite(b)
	e.Code.Op(wasm.I32And, wasm.I32And, wasm.If, wasm.Empty)
	normalize(c)
	normalize(d)
	fix(0)
	e.Code.Op(wasm.End, wasm.End, wasm.End, wasm.End)
	return result
}
