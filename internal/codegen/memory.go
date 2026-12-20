package codegen

import (
	"fmt"
	"go/token"
	"go/types"
	"math"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

// The collector may omit scalar arrays and structs, but not strings,
// interfaces or function values. uintptr is an integer, not a GC root.
func pointerFree(t types.Type) bool {
	return rawCell(t, false)
}

// On the heap, raw data is never scanned. A shadow frame is scanned
// conservatively, so keep uintptr storage there from retaining old pointers.
func rawCell(t types.Type, shadow bool) bool {
	switch u := t.Underlying().(type) {
	case *types.Basic:
		return u.Info()&types.IsString == 0 && u.Kind() != types.UnsafePointer && (!shadow || u.Kind() != types.Uintptr)
	case *types.Array:
		return rawCell(u.Elem(), shadow)
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if !rawCell(u.Field(i).Type(), shadow) {
				return false
			}
		}
		return true
	}
	return false
}

func isString(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsString != 0
}

func isComplex(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Info()&types.IsComplex != 0
}

func isMap(t types.Type) bool {
	_, ok := t.Underlying().(*types.Map)
	return ok
}

func isChan(t types.Type) bool {
	_, ok := t.Underlying().(*types.Chan)
	return ok
}

// Aggregate SSA locals hold addresses of immutable snapshots.
// Pointers, maps and channels denote shared mutable storage.
func aggregate(t types.Type) bool {
	switch t.Underlying().(type) {
	case *types.Struct, *types.Array, *types.Slice, *types.Interface:
		return true
	}
	return isString(t) || isComplex(t)
}

// Raw pointers, including SSA's internal defer stack, must stay rooted.
// A uintptr is an integer and does not keep the allocation alive.
func isUnsafePointer(t types.Type) bool {
	b, ok := t.Underlying().(*types.Basic)
	return ok && b.Kind() == types.UnsafePointer
}

func reference(t types.Type) bool {
	_, ptr := t.Underlying().(*types.Pointer)
	return ptr || isMap(t) || isChan(t) || aggregate(t) || isUnsafePointer(t)
}

func isFunc(t types.Type) bool {
	_, ok := t.Underlying().(*types.Signature)
	return ok
}

// A local, parameter or captured variable can repeatedly refer to the same
// recursive type graph. Share the successful traversal within one lowering.
// Drop the entire traversal on failure, including partially visited cycles.
func (p *program) localRepresentation(t types.Type) (byte, error) {
	if !reference(t) && !isFunc(t) {
		return scalar(t)
	}
	if err := p.validateStorage(t); err != nil {
		return 0, err
	}
	return wasm.I32, nil
}

func (p *program) validateStorage(t types.Type) error {
	if p.validatedStorage == nil {
		p.validatedStorage = make(map[types.Type]int)
	}
	if err := checkStorage(t, p.validatedStorage); err != nil {
		p.validatedStorage = nil
		return err
	}
	return nil
}

func (p *program) representation(t types.Type) (byte, error) {
	if reference(t) || isFunc(t) {
		_, err := p.storageSize(t)
		return wasm.I32, err
	}
	return scalar(t)
}

// Reject unsupported element types even in an otherwise unused zero value.
// Recursive types are valid through pointers, slices, maps and channels.
func (p *program) storageSize(t types.Type) (int, error) {
	if err := p.validateStorage(t); err != nil {
		return 0, err
	}
	return p.validatedStorage[t], nil
}

// A heap array may have a valid wasm32 length and byte count but exceed
// this runtime's memory limit. Keep that limit for static data and values
// copied by value. A pointer and its array's stride are still representable,
// so the allocator can check the full request if execution reaches it.
func largeHeapArray(t types.Type) (elem types.Type, size int) {
	a, ok := t.Underlying().(*types.Array)
	if !ok || a.Len() > math.MaxInt32 {
		return nil, 0
	}
	stride := abi.Size(a.Elem())
	if stride <= 0 || a.Len() <= abi.MaxBytes/int64(stride) || a.Len() > math.MaxInt32/int64(stride) {
		return nil, 0
	}
	return a.Elem(), int(a.Len()) * stride
}

func (p *program) allocationSize(t types.Type) (int, error) {
	if elem, size := largeHeapArray(t); elem != nil {
		return size, p.validateStorage(elem)
	}
	if err := p.validateStorage(t); err != nil {
		return 0, err
	}
	return p.validatedStorage[t], nil
}

func checkStorage(t types.Type, seen map[types.Type]int) error {
	if _, ok := seen[t]; ok {
		return nil
	}
	size := abi.Size(t)
	if size < 0 {
		return fmt.Errorf("invalid or oversized wasm32 type %s", t)
	}
	seen[t] = size
	switch u := t.Underlying().(type) {
	case *types.Map:
		if err := checkStorage(u.Key(), seen); err != nil {
			return err
		}
		return checkStorage(u.Elem(), seen)
	case *types.Array:
		if u.Len() > 1<<31-1 {
			return fmt.Errorf("array length overflows int")
		}
		return checkStorage(u.Elem(), seen)
	case *types.Chan:
		return checkStorage(u.Elem(), seen)
	case *types.Slice:
		return checkStorage(u.Elem(), seen)
	case *types.Pointer:
		if elem, _ := largeHeapArray(u.Elem()); elem != nil {
			return checkStorage(elem, seen)
		}
		return checkStorage(u.Elem(), seen)
	case *types.Interface:
		return nil
	case *types.Signature:
		for _, tuple := range []*types.Tuple{u.Params(), u.Results()} {
			for i := range tuple.Len() {
				if err := checkStorage(tuple.At(i).Type(), seen); err != nil {
					return err
				}
			}
		}
		return nil
	case *types.Struct:
		for i := 0; i < u.NumFields(); i++ {
			if err := checkStorage(u.Field(i).Type(), seen); err != nil {
				return err
			}
		}
		return nil
	default:
		if isString(t) || isComplex(t) || isUnsafePointer(t) {
			return nil
		}
		_, err := scalar(t)
		return err
	}
}

func (e *emitter) i32(n int) { e.integer(wasm.I32, int64(n)) }

// Linear memory at zero is readable. Explicit checks preserve Go's nil traps.
func (e *emitter) checkedPointer(v ssa.Value) error {
	if err := e.load(v); err != nil {
		return err
	}
	if e.fn == nil {
		e.helper("nonnull")
		return nil
	}
	e.Code.Op(wasm.I32Eqz)
	e.guard(runtime.FaultNil)
	return e.load(v)
}

func access(t types.Type) (load, store byte, align int) {
	if b, ok := t.Underlying().(*types.Basic); ok {
		switch b.Kind() {
		case types.Bool, types.Uint8:
			return wasm.I32Load8U, wasm.I32Store8, 0
		case types.Int8:
			return wasm.I32Load8S, wasm.I32Store8, 0
		case types.Int16:
			return wasm.I32Load16S, wasm.I32Store16, 1
		case types.Uint16:
			return wasm.I32Load16U, wasm.I32Store16, 1
		case types.Int64, types.Uint64:
			return wasm.I64Load, wasm.I64Store, 3
		case types.Float32:
			return wasm.F32Load, wasm.F32Store, 2
		case types.Float64:
			return wasm.F64Load, wasm.F64Store, 3
		}
	}
	return wasm.I32Load, wasm.I32Store, 2
}

// read consumes an address. The original SSA operand remains in its shadow
// slot while snapshot may collect, even when reading an interior field.
func (e *emitter) read(t types.Type) error {
	if aggregate(t) {
		e.i32(abi.Size(t))
		e.helper("snapshot")
	} else {
		op, _, align := access(t)
		e.Code.Mem(op, align, 0)
	}
	return nil
}

func (e *emitter) store(x *ssa.Store) error {
	// A positional literal must evaluate the initializer for a blank
	// field but must leave the field zero. SSA has evaluated x.Val already.
	if a, ok := x.Addr.(*ssa.FieldAddr); ok {
		typ := a.X.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Struct)
		if typ.Field(a.Field).Name() == "_" {
			return nil
		}
	}
	if idx, ok := x.Addr.(*ssa.IndexAddr); ok && e.sliceTemps[idx] != nil {
		e.tempAddress(12 + int(idx.Index.(*ssa.Const).Int64())*abi.Size(e.sliceTemps[idx].Elem()))
	} else if err := e.checkedPointer(x.Addr); err != nil {
		return err
	}
	t := x.Addr.Type().Underlying().(*types.Pointer).Elem()
	if c, ok := x.Val.(*ssa.Const); ok && c.Value == nil && aggregate(t) {
		// Zero stores need no source bytes. In particular, do not reserve
		// a second array of the same size in the static zero pool.
		size, err := e.allocationSize(t)
		if err != nil {
			return err
		}
		e.i32(0)
		e.i32(size)
		e.Code.Fill()
		return nil
	}
	if err := e.load(x.Val); err != nil {
		return err
	}
	if aggregate(t) {
		e.i32(abi.Size(t))
		e.Code.Copy()
	} else {
		_, op, align := access(t)
		e.Code.Mem(op, align, 0)
	}
	return nil
}

func (e *emitter) field(v ssa.Value, field int, addr bool) error {
	t := v.Type()
	if addr {
		t = t.Underlying().(*types.Pointer).Elem()
		if err := e.checkedPointer(v); err != nil {
			return err
		}
	} else if err := e.load(v); err != nil {
		return err
	}
	s := t.Underlying().(*types.Struct)
	// Resolve the entire struct once, not a fresh prefix per selector.
	offsets := e.fieldOffsets[s]
	if offsets == nil {
		if err := e.validateStorage(s); err != nil {
			return err
		}
		fields := make([]*types.Var, s.NumFields())
		for i := range fields {
			fields[i] = s.Field(i)
		}
		offsets = abi.Sizes.Offsetsof(fields)
		if e.fieldOffsets == nil {
			e.fieldOffsets = make(map[*types.Struct][]int64)
		}
		e.fieldOffsets[s] = offsets
	}
	if off := int(offsets[field]); off != 0 {
		e.i32(off)
		e.Code.Op(wasm.I32Add)
	}
	if !addr {
		return e.read(s.Field(field).Type())
	}
	return nil
}

// Check the full-width index before narrowing. In particular, 1<<32 must
// never alias index zero. The unsigned comparison also rejects negatives.
func (e *emitter) count(v ssa.Value) error {
	return e.checkedCount(v, runtime.FaultBounds)
}

func (e *emitter) checkedCount(v ssa.Value, fault int) error {
	t, err := scalar(v.Type())
	if err != nil {
		return err
	}
	if err := e.load(v); err != nil {
		return err
	}
	if t == wasm.I64 {
		e.integer(wasm.I64, 1<<31-1)
		e.Code.Op(wasm.I64GtU)
		e.guard(fault)
		if err := e.load(v); err != nil {
			return err
		}
		e.Code.Op(wasm.I32WrapI64)
	}
	return nil
}

func (e *emitter) index(v, i ssa.Value, addr bool) error {
	t := v.Type().Underlying()
	if p, ok := t.(*types.Pointer); ok {
		if err := e.checkedPointer(v); err != nil {
			return err
		}
		t = p.Elem().Underlying()
	} else if err := e.load(v); err != nil {
		return err
	}
	var elem types.Type
	switch a := t.(type) {
	case *types.Array:
		elem = a.Elem()
		e.i32(int(a.Len()))
	case *types.Slice, *types.Basic:
		if s, ok := a.(*types.Slice); ok {
			elem = s.Elem()
		} else if isString(v.Type()) {
			elem = types.Typ[types.Byte]
		} else {
			return fmt.Errorf("unsupported index of %s", v.Type())
		}
		e.Code.Mem(wasm.I32Load, 2, 0)
		if err := e.sliceWord(v, 4); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported index of %s", v.Type())
	}
	if err := e.boundIndex(i); err != nil {
		return err
	}
	e.i32(abi.Size(elem))
	e.helper("index")
	if err := e.boundsFault(v, i); err != nil {
		return err
	}
	if !addr {
		return e.read(elem)
	}
	return nil
}

// promoteFields replaces a private struct with Wasm locals. Prove
// non-escape from all uses, including aliases of each field address.
// An address passed to another instruction needs real storage. A
// suspension would also need to save these extra locals.
func (e *emitter) promoteFields(a *ssa.Alloc) bool {
	t, ok := a.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Struct)
	if !ok || len(*a.Referrers()) == 0 || e.validateStorage(t) != nil {
		return false
	}
	for _, r := range *a.Referrers() {
		f, ok := r.(*ssa.FieldAddr)
		if !ok {
			return false
		}
		field := t.Field(f.Field)
		if field.Name() == "_" || aggregate(field.Type()) || reference(field.Type()) || isFunc(field.Type()) {
			return false
		}
		if _, err := scalar(field.Type()); err != nil {
			return false
		}
		for _, use := range *f.Referrers() {
			switch x := use.(type) {
			case *ssa.UnOp:
				if x.Op != token.MUL {
					return false
				}
			case *ssa.Store:
				if x.Addr != f {
					return false
				}
			default:
				return false
			}
		}
	}
	if e.fields == nil {
		e.fields = make(map[*ssa.FieldAddr]int)
		e.resets = make(map[*ssa.Alloc][]*ssa.FieldAddr)
	}
	slots := make(map[int]int)
	for _, r := range *a.Referrers() {
		f := r.(*ssa.FieldAddr)
		id, ok := slots[f.Field]
		if !ok {
			id, _ = e.addLocal(t.Field(f.Field).Type())
			slots[f.Field] = id
			// The allocation may be in a loop, so each execution must
			// start with fresh zero values, even on a partial write.
			e.resets[a] = append(e.resets[a], f)
		}
		e.fields[f] = id
	}
	return true
}

// After initializedStruct has proved the initializer is the only write,
// a struct wrapping one immutable aggregate parameter can reuse its
// snapshot directly. Never forward an address into mutable storage.
func wrapperInit(a *ssa.Alloc, after []ssa.Instruction) *ssa.Store {
	t, ok := a.Type().Underlying().(*types.Pointer).Elem().Underlying().(*types.Struct)
	if !ok || t.NumFields() != 1 || t.Field(0).Name() == "_" || len(*a.Referrers()) != 2 {
		return nil
	}
	s := after[1].(*ssa.Store)
	if _, ok := s.Val.(*ssa.Parameter); !ok || !aggregate(s.Val.Type()) || abi.Size(t) != abi.Size(s.Val.Type()) {
		return nil
	}
	return s
}

// SSA keeps some private result cells addressable across defer and recover.
// If all uses are loads and stores of the cell itself, use a typed Wasm local.
// Its shadow root and suspend/resume slot then track the value directly.
func scalarCell(a *ssa.Alloc) bool {
	if aggregate(a.Type().Underlying().(*types.Pointer).Elem()) || len(*a.Referrers()) == 0 {
		return false
	}
	for _, use := range *a.Referrers() {
		switch x := use.(type) {
		case *ssa.UnOp:
			if x.Op != token.MUL {
				return false
			}
		case *ssa.Store:
			if x.Addr != a || x.Val == a {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// The stack slot belongs to this invocation. Require a non-suspending caller
// and a closed set of uses, including subaddresses and direct call arguments.
// Restrict stack growth per function and avoid retaining stale pointer fields.
func (e *emitter) frameCell(a *ssa.Alloc) bool {
	if e.intrinsics || len(*a.Referrers()) == 0 || e.frameBytes >= maxTempBytes {
		return false
	}
	t := a.Type().Underlying().(*types.Pointer).Elem()
	n := abi.Size(t)
	if n <= 0 || n > maxTempBytes-e.frameBytes || !rawCell(t, true) || readOnlyAfter(a, nil) {
		return false
	}
	budget := 96
	if !e.confinedAddress(a, &budget) {
		return false
	}
	if e.frameCells == nil {
		e.frameCells = make(map[*ssa.Alloc]int)
	}
	e.frameBytes += (n + 3) &^ 3
	e.frameCells[a] = e.frameBytes
	return true
}

// Loading through a pointer takes a value snapshot. Storing the pointer,
// passing it to unknown code, or carrying it through a phi can extend its
// lifetime beyond the slot. Bound work across the entire call tree.
func (e *emitter) confinedAddress(v ssa.Value, budget *int) bool {
	for _, use := range *v.Referrers() {
		*budget--
		if *budget < 0 {
			return false
		}
		switch x := use.(type) {
		case *ssa.UnOp:
			if x.Op != token.MUL {
				return false
			}
		case *ssa.Store:
			if x.Addr != v || x.Val == v {
				return false
			}
		case *ssa.FieldAddr, *ssa.IndexAddr, *ssa.Slice:
			if !e.confinedAddress(use.(ssa.Value), budget) {
				return false
			}
		case *ssa.Convert:
			if !isString(x.Type()) {
				return false
			}
		case *ssa.Call:
			if b, ok := x.Call.Value.(*ssa.Builtin); ok {
				switch b.Name() {
				case "len", "cap", "copy", "clear":
					continue
				}
				return false
			}
			fn, ok := x.Call.Value.(*ssa.Function)
			if !ok || len(fn.Blocks) == 0 || e.suspends[fn] || len(fn.Params) != len(x.Call.Args) {
				return false
			}
			for i, arg := range x.Call.Args {
				if arg == v && !e.confinedAddress(fn.Params[i], budget) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

// initializedStruct deliberately forwards the address of its source.
// Allow it on the stack only if every use copies the bytes to new storage.
func copiedSnapshot(load *ssa.UnOp) bool {
	for _, ref := range *load.Referrers() {
		if store, ok := ref.(*ssa.Store); !ok || store.Val != load {
			return false
		}
	}
	return true
}
