package codegen

import (
	"encoding/binary"
	"go/constant"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Raw literals and strings with relocatable headers have separate key
// spaces. Use the string itself as the key, so a hit needs no temporary
// header, byte conversion or discriminator prefix.
func (e *emitter) initLiterals() {
	if e.literals == nil {
		e.literals = make(map[string]int)
		e.literalGlobal = e.module.Globals
		e.module.Globals++
	}
}

func (e *emitter) literal(data []byte) int { return e.literalString(string(data)) }

func (e *emitter) literalString(key string) int {
	if off, ok := e.literals[key]; ok {
		return off
	}
	e.initLiterals()
	off := ^len(e.module.Data)
	e.literals[key] = off
	e.module.Data = append(e.module.Data, key...)
	for len(e.module.Data)%8 != 0 {
		e.module.Data = append(e.module.Data, 0)
	}
	return off
}

func (e *emitter) stringConst(c *ssa.Const) error {
	if c.Value == nil {
		e.i32(0)
		return nil
	}
	e.stringLiteral(constant.StringVal(c.Value))
	return nil
}

func (e *emitter) stringLiteral(s string) {
	if len(s) == 0 {
		e.i32(0)
		return
	}
	if off, ok := e.stringOffsets[s]; ok {
		e.address(off)
		return
	}
	e.initLiterals()
	if e.stringOffsets == nil {
		e.stringOffsets = make(map[string]int)
	}
	// Allocate the aligned, zeroed header and payload directly in the pool.
	off := e.typeStorage(e.layout.StringSize() + len(s))
	data := e.module.Data[^off:]
	binary.LittleEndian.PutUint32(data[e.layout.LenOffset():], uint32(len(s)))
	copy(data[e.layout.StringSize():], s)
	e.stringOffsets[s] = off
	e.stringHeaders = append(e.stringHeaders, off)
	e.address(off)
}

func (e *emitter) stringBinary(x *ssa.BinOp) error {
	// Reject equality against literals of a different length before
	// looking at data. A zero-length string can have a non-nil header.
	if x.Op == token.EQL || x.Op == token.NEQ {
		v, c := x.X, x.Y
		if _, ok := c.(*ssa.Const); !ok {
			v, c = c, v
		}
		if lit, ok := c.(*ssa.Const); ok && lit.Value != nil {
			n := len(constant.StringVal(lit.Value))
			if err := e.sliceWord(v, 4); err != nil {
				return err
			}
			if n == 0 {
				e.Code.Op(wasm.I32Eqz)
			} else {
				e.i32(n)
				e.Code.Op(wasm.I32Eq, wasm.If, wasm.I32)
				if err := e.load(v); err != nil {
					return err
				}
				e.stringLiteral(constant.StringVal(lit.Value))
				e.helper("compareString")
				e.Code.Op(wasm.I32Eqz, wasm.Else)
				e.i32(0)
				e.Code.Op(wasm.End)
			}
			if x.Op == token.NEQ {
				e.Code.Op(wasm.I32Eqz)
			}
			return nil
		}
	}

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
	} else if err := e.boundIndex(x.Low); err != nil {
		return err
	}
	if x.High != nil {
		if err := e.boundIndex(x.High); err != nil {
			return err
		}
	} else if err := e.sliceWord(x.X, 4); err != nil {
		return err
	}
	e.helper("subString")
	return e.sliceFault(x)
}

// A string and a byte slice start with identical data and length words.
// Only reuse those words if no use can observe capacity, nilness, a pointer
// identity or a change to the source bytes.
func (e *emitter) borrowBytes(x *ssa.Convert, tail []ssa.Instruction) bool {
	if isString(x.X.Type()) && byteSlice(x.Type()) {
		budget := 48
		return e.readOnlyBytes(x, &budget)
	}
	if !isString(x.Type()) || !byteSlice(x.X.Type()) || len(*x.Referrers()) != 1 || len(tail) == 0 {
		return false
	}
	// A byte slice can change. Only allow immediate readers, including
	// the paired conversions in string(a) == string(b). Never borrow for
	// concatenation (which can return its operand) or map insertion.
	if y, ok := tail[0].(*ssa.Convert); ok && isString(y.Type()) && byteSlice(y.X.Type()) {
		tail = tail[1:]
	}
	if len(tail) == 0 || tail[0] != (*x.Referrers())[0] {
		return false
	}
	switch u := tail[0].(type) {
	case *ssa.BinOp:
		return u.Op != token.ADD
	case *ssa.Lookup:
		return u.Index == x
	case *ssa.Index:
		return u.X == x
	case *ssa.Call:
		b, ok := u.Call.Value.(*ssa.Builtin)
		return ok && (b.Name() == "len" || b.Name() == "delete")
	}
	return false
}

func byteSlice(t types.Type) bool {
	s, ok := t.Underlying().(*types.Slice)
	if !ok {
		return false
	}
	b, ok := s.Elem().Underlying().(*types.Basic)
	return ok && b.Kind() == types.Uint8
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
	if kind, err := e.scalar(src); err != nil {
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

// A borrowed string header has no capacity field. Follow only direct
// in-module calls that cannot inspect capacity, retain or modify the view.
// Bound the work even for recursive functions.
func (e *emitter) readOnlyBytes(v ssa.Value, budget *int) bool {
	if v.Referrers() == nil {
		return false
	}
	for _, ref := range *v.Referrers() {
		*budget--
		if *budget < 0 {
			return false
		}
		switch u := ref.(type) {
		case *ssa.IndexAddr:
			if !readOnlyAfter(u, nil) {
				return false
			}
		case *ssa.Convert:
			if !isString(u.Type()) {
				return false
			}
		case *ssa.Call:
			if b, ok := u.Call.Value.(*ssa.Builtin); ok {
				if b.Name() != "len" {
					return false
				}
				continue
			}
			fn, ok := u.Call.Value.(*ssa.Function)
			if !ok || len(fn.Blocks) == 0 || len(fn.Params) != len(u.Call.Args) || e.suspends[fn] {
				return false
			}
			if id, ok := e.indices[fn]; !ok || id < len(e.module.Imports) {
				return false
			}
			for i, arg := range u.Call.Args {
				if arg == v && !e.readOnlyBytes(fn.Params[i], budget) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
