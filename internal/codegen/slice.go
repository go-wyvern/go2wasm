package codegen

import (
	"fmt"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// Word offsets in the in-memory slice header are data=0, len=4, cap=8.
func (e *emitter) sliceWord(v ssa.Value, offset int) error {
	if err := e.load(v); err != nil {
		return err
	}
	e.Code.Mem(wasm.I32Load, 2, offset)
	return nil
}

func (e *emitter) makeSlice(x *ssa.MakeSlice) error {
	if err := e.checkedCount(x.Len, runtime.FaultMakeSlice); err != nil {
		return err
	}
	if err := e.checkedCount(x.Cap, runtime.FaultMakeSliceCap); err != nil {
		return err
	}
	e.i32(abi.Size(x.Type().Underlying().(*types.Slice).Elem()))
	e.helper("makeSlice")
	return nil
}

func (e *emitter) slice(x *ssa.Slice) error {
	if e.appendTemps[x] {
		e.local(wasm.LocalGet, e.frame)
		e.local(wasm.LocalGet, e.locals[x.X])
		e.Code.Mem(wasm.I32Store, 2, e.appendOffset)
		for _, offset := range []int{4, 8} {
			e.local(wasm.LocalGet, e.frame)
			e.i32(1)
			e.Code.Mem(wasm.I32Store, 2, e.appendOffset+offset)
		}
		e.appendAddress(0)
		return nil
	}
	if isString(x.X.Type()) {
		return e.subString(x)
	}
	// x/tools lowers make([]T, n, constant) to slicing a new array.
	// Check n before that operation to preserve makeslice diagnostics.
	if a, ok := x.X.(*ssa.Alloc); ok && a.Comment == "makeslice" && x.High != nil && x.Low == nil {
		if err := e.checkedCount(x.High, runtime.FaultMakeSlice); err != nil {
			return err
		}
		e.i32(0)
		e.Code.Op(wasm.I32LtS)
		e.guard(runtime.FaultMakeSlice)
		if err := e.boundIndex(x.High); err != nil {
			return err
		}
		e.i32(int(a.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array).Len()))
		e.Code.Op(wasm.I32GtU)
		e.guard(runtime.FaultMakeSliceCap)
	}
	var array *types.Array
	switch u := x.X.Type().Underlying().(type) {
	case *types.Pointer:
		array = u.Elem().Underlying().(*types.Array)
		if err := e.checkedPointer(x.X); err != nil {
			return err
		}
		e.i32(int(array.Len()))
	case *types.Slice:
		if err := e.sliceWord(x.X, 0); err != nil {
			return err
		}
		if err := e.sliceWord(x.X, 8); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported slice of %s", x.X.Type())
	}
	for i, bound := range []ssa.Value{x.Low, x.High, x.Max} {
		switch {
		case bound != nil:
			if err := e.boundIndex(bound); err != nil {
				return err
			}
		case i == 0:
			e.i32(0)
		case array != nil:
			e.i32(int(array.Len()))
		default:
			if err := e.sliceWord(x.X, 4*i); err != nil {
				return err
			}
		}
	}
	e.i32(abi.Size(x.Type().Underlying().(*types.Slice).Elem()))
	e.helper("subSlice")
	return e.sliceFault(x)
}

func (e *emitter) sliceToArray(x *ssa.SliceToArrayPointer) error {
	if err := e.load(x.X); err != nil {
		return err
	}
	n := int(x.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array).Len())
	e.i32(n)
	e.helper("asArray")
	if e.fn == nil {
		return nil
	}
	// The shared helper reports a bounds fault. Consume it here, while
	// both lengths are available, without extending the host/guest ABI.
	e.checkFault = false
	e.word(runtime.Fault)
	e.Code.Op(wasm.If, wasm.Empty)
	e.clearWord(runtime.Fault)
	e.i32(runtime.Pending)
	if err := e.sliceWord(x.X, 4); err != nil {
		return err
	}
	e.i32(n)
	e.Code.Op(wasm.Call)
	e.Code.Index(e.indices[e.panicFn.Pkg.Func("newArrayPanic")])
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.acceptPanic(1)
	e.Code.Op(wasm.End)
	return nil
}

func (e *emitter) builtin(name string, args []ssa.Value) error {
	if len(args) == 0 {
		return fmt.Errorf("unsupported builtin %s", name)
	}
	switch name {
	case "Sizeof", "Alignof", "Offsetof":
		return e.unsafeLayout(name, args)
	case "Add":
		return e.unsafeAdd(args[0], args[1])
	case "StringData", "SliceData":
		return e.sliceWord(args[0], 0)
	case "String", "Slice":
		return e.unsafeView(name, args[0], args[1])
	}
	if name == "complex" || name == "real" || name == "imag" {
		return e.complexBuiltin(name, args)
	}
	if isChan(args[0].Type()) {
		return e.channelBuiltin(name, args[0])
	}
	if isMap(args[0].Type()) {
		return e.mapBuiltin(name, args)
	}
	if name == "len" && isString(args[0].Type()) {
		return e.sliceWord(args[0], 4)
	}
	if name == "min" || name == "max" {
		return e.minMax(name, args)
	}
	t, ok := args[0].Type().Underlying().(*types.Slice)
	if !ok {
		return fmt.Errorf("unsupported builtin %s on %s", name, args[0].Type())
	}
	switch name {
	case "len":
		return e.sliceWord(args[0], 4)
	case "cap":
		return e.sliceWord(args[0], 8)
	case "copy", "append", "clear":
		for _, v := range args {
			if err := e.load(v); err != nil {
				return err
			}
		}
		e.i32(abi.Size(t.Elem()))
		e.helper(name + "Slice")
		if name == "append" && len(args) == 2 && e.appendTemps[args[1]] {
			// Do not keep copied pointers alive past the append.
			e.appendAddress(12)
			e.i32(0)
			e.i32(abi.Size(t.Elem()))
			e.Code.Fill()
		}
		return nil
	}
	return fmt.Errorf("unsupported builtin %s", name)
}

// The frontend passes the unevaluated operand's type on a typed nil
// pointer. Field indices include the path through promoted fields.
func (e *emitter) unsafeLayout(name string, args []ssa.Value) error {
	t := args[0].Type().Underlying().(*types.Pointer).Elem()
	n, err := storageSize(t)
	if err != nil {
		return err
	}
	switch name {
	case "Alignof":
		n = int(abi.Sizes.Alignof(t))
	case "Offsetof":
		n = 0
		for _, index := range args[1:] {
			s := t.Underlying().(*types.Struct)
			i := int(index.(*ssa.Const).Int64())
			n += abi.FieldOffset(s, i)
			t = s.Field(i).Type()
		}
	}
	e.i32(n)
	return nil
}

// unsafe.Add accepts signed offsets, including negative displacements.
// Narrow only to the target's pointer width.
func (e *emitter) unsafeAdd(p, offset ssa.Value) error {
	if err := e.load(p); err != nil {
		return err
	}
	if err := e.load(offset); err != nil {
		return err
	}
	if abi.Size(offset.Type()) == 8 {
		e.Code.Op(wasm.I32WrapI64)
	}
	e.Code.Op(wasm.I32Add)
	return nil
}

// unsafe.Slice and unsafe.String borrow existing storage. Reuse subSlice
// for the header, whose first two words also represent a string. The base
// stays rooted across allocation and a nil pointer with zero length gives
// a nil slice or the empty string.
func (e *emitter) unsafeView(name string, p, length ssa.Value) error {
	stride := 1
	badLen, badNil := runtime.FaultUnsafeStringLen, runtime.FaultUnsafeStringNil
	if name == "Slice" {
		stride = abi.Size(p.Type().Underlying().(*types.Pointer).Elem())
		badLen, badNil = runtime.FaultUnsafeSliceLen, runtime.FaultUnsafeSliceNil
	}
	if err := e.checkedCount(length, badLen); err != nil {
		return err
	}
	n, base := e.scratch(), e.scratch()
	e.local(wasm.LocalTee, n)
	e.i32(0)
	e.Code.Op(wasm.I32LtS)
	e.guard(badLen)
	if err := e.load(p); err != nil {
		return err
	}
	e.local(wasm.LocalTee, base)
	e.Code.Op(wasm.I32Eqz)
	e.local(wasm.LocalGet, n)
	e.Code.Op(wasm.I32Eqz, wasm.I32Eqz, wasm.I32And)
	e.guard(badNil)
	if stride != 0 {
		// Check before multiplying to avoid wrapping a wasm32 address.
		e.local(wasm.LocalGet, n)
		e.i32(0)
		e.local(wasm.LocalGet, base)
		e.Code.Op(wasm.I32Sub)
		if stride != 1 {
			e.i32(stride)
			e.Code.Op(wasm.I32DivU)
		}
		e.Code.Op(wasm.I32GtU)
		e.guard(badLen)
	}
	e.local(wasm.LocalGet, base)
	e.local(wasm.LocalGet, n)
	e.i32(0)
	e.local(wasm.LocalGet, n)
	e.local(wasm.LocalGet, n)
	e.i32(stride)
	e.helper("subSlice")
	return nil
}

// Preserve an invalid high word as an out-of-range wasm32 index instead
// of truncating it. The slow path reloads the original full-width operand.
func (e *emitter) boundIndex(v ssa.Value) error {
	if err := e.load(v); err != nil {
		return err
	}
	if t, _ := scalar(v.Type()); t == wasm.I64 {
		e.Code.Op(wasm.I32WrapI64)
		e.i32(-1)
		if err := e.load(v); err != nil {
			return err
		}
		e.integer(wasm.I64, 1<<31-1)
		e.Code.Op(wasm.I64LeU, wasm.Select)
	}
	return nil
}

func (e *emitter) sliceFault(x *ssa.Slice) error {
	if x.Max != nil {
		return e.boundsFault(x.X, x.Low, x.High, x.Max)
	}
	return e.boundsFault(x.X, x.Low, x.High)
}

// Report a recoverable bounds error with the source operands. Only
// runtime helpers without an unwind path use the generic trap.
func (e *emitter) boundsFault(v ssa.Value, indices ...ssa.Value) error {
	if e.fn == nil {
		e.faultGuard()
		return nil
	}
	e.checkFault = false
	e.word(runtime.Fault)
	e.Code.Op(wasm.If, wasm.Empty)
	e.clearWord(runtime.Fault)
	if !e.handles() {
		e.rememberFault()
	}
	e.i32(runtime.Pending)
	t := v.Type().Underlying()
	if p, ok := t.(*types.Pointer); ok {
		t = p.Elem().Underlying()
	}
	arr, _ := t.(*types.Array)
	loadSize := func(offset int) error {
		if arr != nil {
			e.i32(int(arr.Len()))
			return nil
		}
		return e.sliceWord(v, offset)
	}
	flags := len(indices)
	if _, ok := t.(*types.Slice); ok && len(indices) > 1 {
		flags |= 4
		if err := loadSize(8); err != nil {
			return err
		}
	} else if err := loadSize(4); err != nil {
		return err
	}
	for i := 0; i < 3; i++ {
		if i >= len(indices) || indices[i] == nil {
			if i == 1 && len(indices) > 1 {
				if err := loadSize(4); err != nil {
					return err
				}
				e.Code.Op(wasm.I64ExtendI32U)
			} else {
				e.integer(wasm.I64, 0)
			}
			continue
		}
		b := indices[i]
		if err := e.load(b); err != nil {
			return err
		}
		signed := !unsigned(b.Type())
		if signed {
			flags |= 8 << i
		}
		if bt, _ := scalar(b.Type()); bt == wasm.I32 {
			if signed {
				e.Code.Op(wasm.I64ExtendI32S)
			} else {
				e.Code.Op(wasm.I64ExtendI32U)
			}
		}
	}
	e.i32(flags)
	e.Code.Op(wasm.Call)
	e.Code.Index(e.indices[e.panicFn.Pkg.Func("newBoundsPanic")])
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.acceptPanic(1)
	e.Code.Op(wasm.End)
	return nil
}

// Truncating a slice in its own variable only changes the length word.
// Require adjacent operands so no side effect can replace the header.
// Preserve both pointer checks, including the field address computation.
func truncateInPlace(s *ssa.Slice, ins []ssa.Instruction) bool {
	if len(ins) < 3 {
		return false
	}
	load, ok := ins[0].(*ssa.UnOp)
	if !ok || load.Op != token.MUL || len(*load.Referrers()) != 1 {
		return false
	}

	if _, ok := s.Type().Underlying().(*types.Slice); !ok {
		return false
	}
	if s.X != load || s.Low != nil || s.Max != nil || len(*s.Referrers()) != 1 {
		return false
	}
	high, ok := s.High.(*ssa.Const)
	if !ok || high.Uint64() != 0 {
		return false
	}
	addr := load.X
	if field, ok := ins[2].(*ssa.FieldAddr); ok && len(ins) > 3 {
		original, ok := addr.(*ssa.FieldAddr)
		if !ok || field.Field != original.Field || field.X != original.X {
			return false
		}
		addr = field
		ins = ins[1:]
	}
	dst, ok := ins[2].(*ssa.Store)
	if !ok || dst.Val != s || dst.Addr != addr {
		return false
	}
	return true
}

// A single variadic append may use a scratch slice in the scanned shadow
// frame. Require a complete initializer and immediate consumption with no
// intervening calls, side exits or other uses of either address.
func singleAppend(a *ssa.Alloc, rest []ssa.Instruction) (*ssa.Slice, int) {
	if len(rest) < 4 || len(*a.Referrers()) != 2 {
		return nil, 0
	}
	arr, ok := a.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array)
	if !ok || arr.Len() != 1 {
		return nil, 0
	}
	index, ok := rest[0].(*ssa.IndexAddr)
	if !ok || index.X != a || len(*index.Referrers()) != 1 {
		return nil, 0
	}
	n, ok := index.Index.(*ssa.Const)
	if !ok || n.Uint64() != 0 {
		return nil, 0
	}
	store, ok := rest[1].(*ssa.Store)
	if !ok || store.Addr != index {
		return nil, 0
	}
	s, ok := rest[2].(*ssa.Slice)
	if !ok || s.X != a || s.Low != nil || s.High != nil || s.Max != nil || len(*s.Referrers()) != 1 {
		return nil, 0
	}
	call, ok := rest[3].(*ssa.Call)
	if !ok || len(call.Call.Args) != 2 || call.Call.Args[1] != s {
		return nil, 0
	}
	b, ok := call.Call.Value.(*ssa.Builtin)
	if !ok || b.Name() != "append" {
		return nil, 0
	}
	// Share one aligned slot across appends, bounding the extra stack
	// space for recursive functions, even for large element types.
	size := abi.Size(arr)
	if size <= 0 || size > 32 {
		return nil, 0
	}
	return s, size
}

func (e *emitter) matchAppend(a *ssa.Alloc, rest []ssa.Instruction) {
	s, size := singleAppend(a, rest)
	if s == nil {
		return
	}
	if e.appendTemps == nil {
		e.appendTemps = make(map[ssa.Value]bool)
	}
	e.appendTemps[a] = true
	e.appendTemps[s] = true
	e.appendSize = max(e.appendSize, 12+(size+3)&^3)
}

func (e *emitter) appendAddress(off int) {
	e.local(wasm.LocalGet, e.frame)
	e.i32(e.appendOffset + off)
	e.Code.Op(wasm.I32Add)
}
