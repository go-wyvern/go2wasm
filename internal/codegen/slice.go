package codegen

import (
	"fmt"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func isGenericSequence(t types.Type) bool {
	if _, ok := t.(*types.TypeParam); !ok {
		return false
	}
	r := genericRepresentative(t)
	if isString(r) {
		return true
	}
	_, ok := r.Underlying().(*types.Slice)
	return ok
}

// Word offsets in the in-memory slice header are data=0, len=4, cap=8.
func (e *emitter) sliceWord(v ssa.Value, offset int) error {
	if e.layout.Wide() {
		switch v.Type().Underlying().(type) {
		case *types.Slice:
			if offset == 4 {
				offset = e.layout.LenOffset()
			} else if offset == 8 {
				offset = e.layout.CapOffset()
			}
		case *types.Basic:
			if isString(v.Type()) && offset == 4 {
				offset = e.layout.LenOffset()
			}
		case *types.TypeParam:
			// Generic string and slice headers use the same length/capacity
			// offsets in both models. The concrete instantiation supplies the
			// actual data pointer while the generic body keeps a TypeParam.
			if offset == 4 {
				offset = e.layout.LenOffset()
			} else if offset == 8 {
				offset = e.layout.CapOffset()
			}
		}
	}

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
	e.i32(e.layout.Size(x.Type().Underlying().(*types.Slice).Elem()))
	e.helper("makeSlice")
	return nil
}

// sliceArgument proves the full slice of this fresh array has one user,
// the immediately following call. Only append can consume the raw array.
// Guests retain the existing shared helper ABI.
func (e *emitter) directAppendSource(s *ssa.Slice) bool {
	if e.guest || e.sliceTemps[s] == nil {
		return false
	}
	call := (*s.Referrers())[0].(*ssa.Call)
	return appendSource(s, call)
}

func (e *emitter) slice(x *ssa.Slice) error {
	if array := e.sliceTemps[x]; array != nil {
		if e.directAppendSource(x) {
			return e.load(x.X)
		}
		e.local(wasm.LocalGet, e.frame)
		e.local(wasm.LocalGet, e.locals[x.X])
		e.Code.Mem(wasm.I32Store, 2, e.tempOffset)
		for _, offset := range []int{e.layout.LenOffset(), e.layout.CapOffset()} {
			e.local(wasm.LocalGet, e.frame)
			if e.layout.Wide() {
				e.integer(wasm.I64, array.Len())
				e.Code.Mem(wasm.I64Store, 3, e.tempOffset+offset)
			} else {
				e.i32(int(array.Len()))
				e.Code.Mem(wasm.I32Store, 2, e.tempOffset+offset)
			}
		}
		e.tempAddress(0)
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
	e.i32(e.layout.Size(x.Type().Underlying().(*types.Slice).Elem()))
	if e.currentSnapshot != 0 {
		e.tempAddress(-e.currentSnapshot)
		e.helper("subSliceInto")
	} else {
		e.helper("subSlice")
	}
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
	e.widenInt()
	e.goInt(n)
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
	if name == "len" && (isString(args[0].Type()) || isGenericSequence(args[0].Type())) {

		if err := e.sliceWord(args[0], 4); err != nil {
			return err
		}
		e.widenInt()
		return nil
	}
	if name == "min" || name == "max" {
		return e.minMax(name, args)
	}
	t, ok := args[0].Type().Underlying().(*types.Slice)
	if !ok {
		if _, generic := args[0].Type().Underlying().(*types.TypeParam); generic && name == "cap" {
			if err := e.sliceWord(args[0], 8); err != nil {
				return err
			}
			e.widenInt()
			return nil
		}
	}
	if !ok {
		return fmt.Errorf("unsupported builtin %s on %s", name, args[0].Type())
	}
	switch name {
	case "len":
		if err := e.sliceWord(args[0], 4); err != nil {
			return err
		}
		e.widenInt()
		return nil
	case "cap":
		if err := e.sliceWord(args[0], 8); err != nil {
			return err
		}
		e.widenInt()
		return nil
	case "copy", "append", "clear":
		for _, v := range args {
			if err := e.load(v); err != nil {
				return err
			}
		}
		if name == "append" && len(args) == 2 {
			if src, ok := args[1].(*ssa.Slice); ok && e.directAppendSource(src) {
				e.i32(int(e.sliceTemps[src].Len()))
				e.i32(e.layout.Size(t.Elem()))
				if e.currentSnapshot != 0 {
					e.tempAddress(-e.currentSnapshot)
				} else {
					e.i32(0)
				}
				e.helper("appendData")
				return nil
			}
		}
		e.i32(e.layout.Size(t.Elem()))
		if name == "append" && e.currentSnapshot != 0 {
			e.tempAddress(-e.currentSnapshot)
			e.helper("appendSliceInto")
		} else {
			e.helper(name + "Slice")
		}
		if name == "copy" {
			e.widenInt()
		}
		return nil
	}
	return fmt.Errorf("unsupported builtin %s", name)
}

// The frontend passes the unevaluated operand's type on a typed nil
// pointer. Field indices include the path through promoted fields.
func (e *emitter) unsafeLayout(name string, args []ssa.Value) error {
	t := args[0].Type().Underlying().(*types.Pointer).Elem()
	n, err := e.storageSize(t)
	if err != nil {
		return err
	}
	switch name {
	case "Alignof":
		n = int(e.layout.Alignof(t))
	case "Offsetof":
		n = 0
		for _, index := range args[1:] {
			s := t.Underlying().(*types.Struct)
			i := int(index.(*ssa.Const).Int64())
			n += e.layout.FieldOffset(s, i)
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
	if e.layout.Size(offset.Type()) == 8 {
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
		stride = e.layout.Size(p.Type().Underlying().(*types.Pointer).Elem())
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
	if e.currentSnapshot != 0 && name == "Slice" {
		e.tempAddress(-e.currentSnapshot)
		e.helper("subSliceInto")
	} else {
		e.helper("subSlice")
	}
	return nil
}

// Preserve an invalid high word as an out-of-range wasm32 index instead
// of truncating it. The slow path reloads the original full-width operand.
func (e *emitter) boundIndex(v ssa.Value) error {
	if err := e.load(v); err != nil {
		return err
	}
	if t, _ := e.scalar(v.Type()); t == wasm.I64 {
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
	return e.emitBoundsPanic(v, indices...)
}

func (e *emitter) emitBoundsPanic(v ssa.Value, indices ...ssa.Value) error {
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
	e.widenInt()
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
		if bt, _ := e.scalar(b.Type()); bt == wasm.I32 {
			if signed {
				e.Code.Op(wasm.I64ExtendI32S)
			} else {
				e.Code.Op(wasm.I64ExtendI32U)
			}
		}
	}
	e.goInt(flags)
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

const maxTempBytes = 160

// Only a straight-line, fully initialized array followed immediately by
// a single full slice and call may use the shared shadow-stack slot. This
// includes the interface conversions inserted for variadic arguments.
func sliceArgument(a *ssa.Alloc, rest []ssa.Instruction) (*ssa.Slice, *ssa.Call) {
	arr, ok := a.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array)
	if !ok || arr.Len() < 1 || arr.Len() > maxTempBytes || int64(len(*a.Referrers())) != arr.Len()+1 {
		return nil, nil
	}
	for i := range arr.Len() {
		if len(rest) < 3 {
			return nil, nil
		}
		index, ok := rest[0].(*ssa.IndexAddr)
		if !ok || index.X != a || len(*index.Referrers()) != 1 {
			return nil, nil
		}
		n, ok := index.Index.(*ssa.Const)
		if !ok || n.Int64() != i {
			return nil, nil
		}
		rest = rest[1:]
		if _, ok := rest[0].(*ssa.MakeInterface); ok {
			rest = rest[1:]
		}
		store, ok := rest[0].(*ssa.Store)
		if !ok || store.Addr != index {
			return nil, nil
		}
		rest = rest[1:]
	}
	if len(rest) < 2 {
		return nil, nil
	}
	s, ok := rest[0].(*ssa.Slice)
	if !ok || s.X != a || s.Low != nil || s.High != nil || s.Max != nil || len(*s.Referrers()) != 1 {
		return nil, nil
	}
	call, ok := rest[1].(*ssa.Call)
	if !ok || (*s.Referrers())[0] != call {
		return nil, nil
	}
	return s, call
}

// append always copies elements out of its source. Its destination can escape.
func appendSource(s *ssa.Slice, call *ssa.Call) bool {
	if len(call.Call.Args) != 2 || call.Call.Args[1] != s {
		return false
	}
	b, ok := call.Call.Value.(*ssa.Builtin)
	return ok && b.Name() == "append"
}

// Prove that neither a slice nor an interior address can outlive a direct
// call. Loading an element by value is safe even if the value is retained.
// Reject indirect calls, suspension, unknown bodies, stores, reslices and
// escaping addresses. Bound the traversal even on recursive call graphs.
func (e *emitter) readsSlice(call *ssa.Call, arg ssa.Value, budget *int) bool {
	c := &call.Call
	if b, ok := c.Value.(*ssa.Builtin); ok {
		return b.Name() == "len" || b.Name() == "cap" || b.Name() == "copy" || (b.Name() == "append" && len(c.Args) == 2 && c.Args[1] == arg && c.Args[0] != arg)
	}
	fn, ok := c.Value.(*ssa.Function)
	if !ok || len(fn.Blocks) == 0 || e.suspends[fn] || len(fn.Params) != len(c.Args) {
		return false
	}
	for i, v := range c.Args {
		if v != arg {
			continue
		}
		param := fn.Params[i]
		for _, use := range *param.Referrers() {
			*budget--
			if *budget < 0 {
				return false
			}
			switch x := use.(type) {
			case *ssa.IndexAddr:
				if !readOnlyAfter(x, nil) {
					return false
				}
			case *ssa.Call:
				if !e.readsSlice(x, param, budget) {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// Bound the extra stack space per activation. The complete initializer
// and immediate call let all eligible sites in a function reuse one slot.
func (e *emitter) matchSliceTemp(a *ssa.Alloc, rest []ssa.Instruction) {
	s, call := sliceArgument(a, rest)
	if s == nil {
		return
	}
	array := a.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Array)
	size := e.layout.Size(array)
	if size <= 0 || size > maxTempBytes {
		return
	}
	budget := 64
	borrow := e.jsArguments(call, s)
	if !borrow && !appendSource(s, call) && !e.readsSlice(call, s, &budget) {
		return
	}
	if e.sliceTemps == nil {
		e.sliceTemps = make(map[ssa.Value]*types.Array)
	}
	// Every index is in bounds and its only use is a store. Fold the
	// constant offset directly into that store, without an address local.
	for _, ref := range *a.Referrers() {
		if index, ok := ref.(*ssa.IndexAddr); ok {
			e.sliceTemps[index] = array
		}
	}
	e.sliceTemps[a], e.sliceTemps[s], e.sliceTemps[call] = array, array, array
	if borrow && e.reflection != nil {
		// The caller owns the payload as well as the temporary interface array.
		// Only the immediate use in this exact initializer is eligible.
		for i, inst := range rest {
			if inst == s {
				break
			}
			box, ok := inst.(*ssa.MakeInterface)
			if !ok || i == 0 || len(*box.Referrers()) != 1 {
				continue
			}
			idx, ok := rest[i-1].(*ssa.IndexAddr)
			if !ok || idx.X != a {
				continue
			}
			store, ok := rest[i+1].(*ssa.Store)
			if !ok || store.Addr != idx || store.Val != box {
				continue
			}
			if _, constant := box.X.(*ssa.Const); constant {
				continue
			}
			if e.tempBoxes == nil {
				e.tempBoxes = make(map[*ssa.MakeInterface]int)
				e.tempLengths = make(map[*ssa.Call]int)
			}
			offset := e.layout.Size(array) + 16*int(idx.Index.(*ssa.Const).Int64())
			e.tempBoxes[box] = e.layout.SliceSize() + offset
			size = max(size, offset+16)
			e.tempLengths[call] = size
		}
	}
	e.tempSize = max(e.tempSize, e.layout.SliceSize()+(size+3)&^3)
}

func (e *emitter) tempAddress(off int) {
	e.local(wasm.LocalGet, e.frame)
	e.i32(e.tempOffset + off)
	e.Code.Op(wasm.I32Add)
}

// The synchronous syscall/js bridge converts the argument vector before
// dispatch and never publishes Go interface slots to the JavaScript realm.
func (e *emitter) jsArguments(call *ssa.Call, s *ssa.Slice) bool {
	fn, ok := call.Call.Value.(*ssa.Function)
	if !ok || fn.Pkg == nil || fn.Pkg.Pkg.Path() != "syscall/js" || fn.Signature.Recv() == nil || e.canSuspend(call) || len(fn.Blocks) == 0 || e.guest {
		return false
	}
	switch fn.Name() {
	case "Invoke", "Call", "New":
		return call.Call.Args[len(call.Call.Args)-1] == s
	}
	return false
}
