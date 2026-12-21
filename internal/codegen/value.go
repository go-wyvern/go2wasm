package codegen

import (
	"encoding/binary"
	"fmt"
	"go/constant"
	"go/types"
	"math"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func (p *program) scalar(t types.Type) (byte, error) {
	if b, ok := t.Underlying().(*types.Basic); ok {
		if p.layout.Wide() && (b.Kind() == types.Int || b.Kind() == types.Uint || b.Kind() == types.UntypedInt || b.Kind() == types.UntypedRune) {
			return wasm.I64, nil
		}
		switch b.Kind() {
		// The inner expression in x << (1 << n) can retain
		// its untyped integer kind until SSA converts the shift count.
		case types.UntypedInt, types.UntypedRune, types.Bool, types.UntypedBool, types.Int, types.Uint, types.Uintptr, types.Int8, types.Uint8, types.Int16, types.Uint16, types.Int32, types.Uint32, types.UnsafePointer, types.UntypedNil:
			return wasm.I32, nil
		case types.Int64, types.Uint64:
			return wasm.I64, nil
		case types.Float32:
			return wasm.F32, nil
		case types.Float64:
			return wasm.F64, nil
		}
	}
	return 0, fmt.Errorf("unsupported type %s", t)
}

func unsigned(t types.Type) bool {
	// Only concrete basic types have an unsigned integer representation.
	b, ok := types.Unalias(t).Underlying().(*types.Basic)
	return ok && b.Info()&types.IsUnsigned != 0
}

func (e *emitter) load(v ssa.Value) error {
	if id, ok := e.locals[v]; ok {
		// Deferred calls replace SSA locals with their already-evaluated
		// captured arguments. Prefer those frozen values to rematerializing
		// an expression from the registration's original operands.
		e.local(wasm.LocalGet, id)
		return nil
	}
	if e.inlineScalars[v] {
		if err := e.value(v); err != nil {
			return err
		}
		e.normalize(v.Type())
		return nil
	}
	if fn, ok := v.(*ssa.Function); ok {
		return e.callback(fn)
	}
	if g, ok := v.(*ssa.Global); ok {
		if accessor, ok := e.externalGlobals[g]; ok {
			e.Code.Op(wasm.Call)
			e.Code.Index(accessor)
			return nil
		}
		if g.Pkg.Pkg.Path() == "runtime" && g.Name() == "MemProfileRate" {
			e.i32(runtime.ProfileRate)
			return nil
		}
		if g == e.console {
			e.consoleAddress()
			return nil
		}
		addr, defined := e.globals[g]
		if !defined {
			return fmt.Errorf("unknown global %v", g)
		}
		e.address(addr)
		return nil
	}
	c, ok := v.(*ssa.Const)
	if !ok {
		return fmt.Errorf("unsupported operand %s", v)
	}
	if isString(c.Type()) {
		return e.stringConst(c)
	}
	if isComplex(c.Type()) {
		return e.complexConst(c)
	}
	// SSA may leave both operands of unsafe.Pointer(nil) == nil untyped.
	if c.IsNil() || (c.Type() == types.Typ[types.UntypedNil] && c.Value == nil) {
		e.i32(0)
		return nil
	}
	// SSA represents zero structs and arrays as constants without a
	// go/constant value. Stores always copy their bytes out of this region.
	if c.Value == nil && aggregate(c.Type()) {
		size, err := e.storageSize(c.Type())
		if err != nil {
			return err
		}
		e.zeroSize = max(e.zeroSize, size, 1)
		e.address(e.zeroBase)
		return nil
	}
	t, err := e.scalar(c.Type())
	if err != nil {
		return err
	}
	switch t {
	case wasm.I32, wasm.I64:
		var n int64
		switch {
		case c.Value.Kind() == constant.Bool:
			if constant.BoolVal(c.Value) {
				n = 1
			}
		case unsigned(c.Type()):
			n = int64(c.Uint64())
		default:
			n = c.Int64()
		}
		e.integer(t, n)
	case wasm.F32:
		e.Code.Op(wasm.F32Const)
		f, _ := constant.Float32Val(c.Value)
		e.Code = binary.LittleEndian.AppendUint32(e.Code, math.Float32bits(f))
	case wasm.F64:
		e.Code.Op(wasm.F64Const)
		e.Code = binary.LittleEndian.AppendUint64(e.Code, math.Float64bits(c.Float64()))
	}
	return nil
}

func (e *emitter) integer(t byte, n int64) {
	if t == wasm.I32 {
		e.Code.Op(wasm.I32Const)
		n = int64(int32(n))
	} else {
		e.Code.Op(wasm.I64Const)
	}
	e.Code.Int(n)
}

func (e *emitter) convert(v ssa.Value, target types.Type) error {
	// The type checker permits conversions between unsafe.Pointer and
	// typed pointers or uintptr. All three are wasm32 addresses.
	if isUnsafePointer(v.Type()) || isUnsafePointer(target) {
		return e.load(v)
	}
	if isString(v.Type()) || isString(target) {
		return e.stringConvert(v, target)
	}
	if isComplex(v.Type()) || isComplex(target) {
		return e.complexConvert(v, target)
	}
	if err := e.load(v); err != nil {
		return err
	}
	src, err := e.scalar(v.Type())
	if err != nil {
		return err
	}
	dst, err := e.scalar(target)
	if err != nil {
		return err
	}
	switch {
	case src == dst:
	case src == wasm.I64 && dst == wasm.I32:
		e.Code.Op(wasm.I32WrapI64)
	case src == wasm.I32 && dst == wasm.I64:
		if unsigned(v.Type()) {
			e.Code.Op(wasm.I64ExtendI32U)
		} else {
			e.Code.Op(wasm.I64ExtendI32S)
		}
	case src == wasm.I32 || src == wasm.I64:
		ops := [4]byte{wasm.F32ConvertI32S, wasm.F32ConvertI32U, wasm.F32ConvertI64S, wasm.F32ConvertI64U}
		if dst == wasm.F64 {
			ops = [4]byte{wasm.F64ConvertI32S, wasm.F64ConvertI32U, wasm.F64ConvertI64S, wasm.F64ConvertI64U}
		}
		index := 0
		if src == wasm.I64 {
			index = 2
		}
		if unsigned(v.Type()) {
			index++
		}
		e.Code.Op(ops[index])
	case dst == wasm.I32 || dst == wasm.I64:
		// Go truncates toward zero. Out-of-range results are implementation
		// dependent and must not cause a Wasm conversion trap.
		var sub byte
		if dst == wasm.I64 {
			sub += 4
		}
		if src == wasm.F64 {
			sub += 2
		}
		if unsigned(target) {
			sub++
		}
		e.Code.Op(wasm.TruncSat, sub)
	case src == wasm.F64 && dst == wasm.F32:
		e.Code.Op(wasm.F32DemoteF64)
	case src == wasm.F32 && dst == wasm.F64:
		e.Code.Op(wasm.F64PromoteF32)
	default:
		return fmt.Errorf("unsupported conversion from %s to %s", v.Type(), target)
	}
	return nil
}

// Integer locals are at least 32 bits in Wasm. Canonicalize short results
// immediately so subsequent comparisons and widening conversions see Go values.
func narrow(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && (b.Kind() == types.Int8 || b.Kind() == types.Uint8 || b.Kind() == types.Int16 || b.Kind() == types.Uint16)
}

func (e *emitter) normalize(t types.Type) {
	if !narrow(t) {
		return
	}
	width := 8
	if k := t.Underlying().(*types.Basic).Kind(); k == types.Int16 || k == types.Uint16 {
		width = 16
	}
	if unsigned(t) {
		e.i32(1<<width - 1)
		e.Code.Op(wasm.I32And)
	} else {
		e.i32(32 - width)
		e.Code.Op(wasm.I32Shl)
		e.i32(32 - width)
		e.Code.Op(wasm.I32ShrS)
	}
}

func (e *emitter) widenInt() {
	if e.layout.Wide() {
		e.Code.Op(wasm.I64ExtendI32U)
	}
}

func (e *emitter) goInt(n int) {
	if e.layout.Wide() {
		e.integer(wasm.I64, int64(n))
	} else {
		e.i32(n)
	}
}
