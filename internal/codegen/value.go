package codegen

import (
	"encoding/binary"
	"fmt"
	"go/constant"
	"go/types"
	"math"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func scalar(t types.Type) (byte, error) {
	if b, ok := t.Underlying().(*types.Basic); ok {
		switch b.Kind() {
		case types.Bool, types.UntypedBool, types.Int, types.Uint, types.Int32, types.Uint32:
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
	return t.Underlying().(*types.Basic).Info()&types.IsUnsigned != 0
}

func (e *emitter) load(v ssa.Value) error {
	if id, ok := e.locals[v]; ok {
		e.local(wasm.LocalGet, id)
		return nil
	}
	c, ok := v.(*ssa.Const)
	if !ok {
		return fmt.Errorf("unsupported operand %s", v)
	}
	t, err := scalar(c.Type())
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
	if err := e.load(v); err != nil {
		return err
	}
	src, err := scalar(v.Type())
	if err != nil {
		return err
	}
	dst, err := scalar(target)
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
	case src == wasm.F64 && dst == wasm.F32:
		e.Code.Op(wasm.F32DemoteF64)
	case src == wasm.F32 && dst == wasm.F64:
		e.Code.Op(wasm.F64PromoteF32)
	default:
		return fmt.Errorf("unsupported conversion from %s to %s", v.Type(), target)
	}
	return nil
}
