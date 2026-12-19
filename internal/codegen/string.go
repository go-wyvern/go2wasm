package codegen

import (
	"encoding/binary"
	"go/constant"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Keep records requiring pointer fixups separate from raw bytes even when
// their initial contents happen to match a complex value or a key descriptor.
func (e *emitter) intern(data []byte, header bool) int {
	if e.literals == nil {
		e.literals = make(map[string]int)
		e.literalGlobal = e.module.Globals
		e.module.Globals++
	}
	key := "\x00" + string(data)
	if header {
		key = "\x01" + string(data)
	}
	if off, ok := e.literals[key]; ok {
		return off
	}
	off := ^len(e.module.Data)
	e.literals[key] = off
	e.module.Data = append(e.module.Data, data...)
	for len(e.module.Data)%8 != 0 {
		e.module.Data = append(e.module.Data, 0)
	}
	if header {
		e.stringHeaders = append(e.stringHeaders, off)
	}
	return off
}

func (e *emitter) literal(data []byte) int { return e.intern(data, false) }

func (e *emitter) stringConst(c *ssa.Const) error {
	if c.Value == nil {
		e.i32(0)
		return nil
	}
	s := constant.StringVal(c.Value)
	if len(s) == 0 {
		e.i32(0)
		return nil
	}
	data := make([]byte, 8+len(s))
	binary.LittleEndian.PutUint32(data[4:], uint32(len(s)))
	copy(data[8:], s)
	e.address(e.intern(data, true))
	return nil
}

func (e *emitter) stringBinary(x *ssa.BinOp) error {
	if err := e.load(x.X); err != nil {
		return err
	}
	if err := e.load(x.Y); err != nil {
		return err
	}
	if x.Op == token.ADD {
		e.helper("concatString")
	} else {
		e.helper("compareString")
		e.i32(0)
		e.Code.Op(opcode(x.Op, wasm.I32, false))
	}
	return nil
}

func (e *emitter) subString(x *ssa.Slice) error {
	if err := e.load(x.X); err != nil {
		return err
	}
	if x.Low == nil {
		e.i32(0)
	} else if err := e.checkedCount(x.Low, runtime.FaultSlice); err != nil {
		return err
	}
	if x.High != nil {
		if err := e.checkedCount(x.High, runtime.FaultSlice); err != nil {
			return err
		}
	} else if err := e.sliceWord(x.X, 4); err != nil {
		return err
	}
	e.helper("subString")
	return nil
}

func (e *emitter) stringConvert(v ssa.Value, target types.Type) error {
	if err := e.load(v); err != nil {
		return err
	}
	src, dst := v.Type().Underlying(), target.Underlying()
	if isString(src) && isString(dst) {
		return nil
	}
	s, fromSlice := src.(*types.Slice)
	if !fromSlice {
		s, _ = dst.(*types.Slice)
	}
	if s != nil {
		switch {
		case s.Elem().Underlying().(*types.Basic).Kind() == types.Uint8:
			e.helper("cloneBytes")
		case fromSlice:
			e.helper("stringFromRunes")
		default:
			e.helper("runesFromString")
		}
		return nil
	}
	// Check the entire integer before narrowing. An invalid scalar must not
	// wrap to an ASCII code point, even when its low 32 bits look valid.
	if kind, err := scalar(src); err != nil {
		return err
	} else if kind == wasm.I64 {
		e.integer(wasm.I64, 0x10ffff)
		e.Code.Op(wasm.I64GtU, wasm.If, wasm.I32)
		e.i32(0xfffd)
		e.Code.Op(wasm.Else)
		if err := e.load(v); err != nil {
			return err
		}
		e.Code.Op(wasm.I32WrapI64, wasm.End)
	}
	e.helper("runeString")
	return nil
}
