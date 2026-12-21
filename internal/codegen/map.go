package codegen

import (
	"encoding/binary"
	"fmt"
	"go/types"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"golang.org/x/tools/go/ssa"
)

func (e *emitter) makeMap(x *ssa.MakeMap) error {
	if x.Reserve == nil {
		e.i32(0)
	} else if err := e.mapHint(x.Reserve); err != nil {
		return err
	}
	e.helper("makeMap")
	return nil
}

// The map capacity hint does not limit its eventual size. Match makeMap's
// handling of negative and unrepresentable hints without wrapping a wide
// integer into a small, unrelated allocation request.
func (e *emitter) mapHint(v ssa.Value) error {
	if err := e.load(v); err != nil {
		return err
	}
	if kind, err := e.scalar(v.Type()); err != nil {
		return err
	} else if kind == wasm.I64 {
		e.integer(wasm.I64, 1<<32-1)
		e.Code.Op(wasm.I64GtU, wasm.If, wasm.I32)
		e.i32(-1)
		e.Code.Op(wasm.Else)
		if err := e.load(v); err != nil {
			return err
		}
		e.Code.Op(wasm.I32WrapI64, wasm.End)
	}
	return nil
}

// A scalar kind fits in one immediate. For composite keys pass a pointer to
// a static layout shared by hashing and equality, including boxed values.
func (e *emitter) mapKeyKind(t types.Type) error {
	kind, data, err := e.keyLayout(t)
	if err != nil {
		return err
	}
	if data == nil {
		e.i32(kind)
	} else {
		e.address(e.literal(data))
	}
	return nil
}

func (p *program) keyLayout(t types.Type) (int, []byte, error) {
	type field struct {
		offset, count, stride int
		typ                   types.Type
	}
	var fields []field
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.String:
			return runtime.MapString, nil, nil
		case types.Complex64:
			return runtime.MapComplex64, nil, nil
		case types.Complex128:
			return runtime.MapComplex128, nil, nil
		case types.Float32:
			return runtime.MapF32, nil, nil
		case types.Float64:
			return runtime.MapF64, nil, nil
		}
		switch p.layout.Size(t) {
		case 1:
			return runtime.MapByte, nil, nil
		case 2:
			return runtime.MapShort, nil, nil
		case 4:
			return runtime.MapWord, nil, nil
		case 8:
			return runtime.MapWide, nil, nil
		}
		return 0, nil, fmt.Errorf("invalid map key %s", t)
	case *types.Pointer, *types.Chan:
		return runtime.MapWord, nil, nil
	case *types.Interface:
		return runtime.MapInterface, nil, nil
	case *types.Struct:
		for i := range u.NumFields() {
			if f := u.Field(i); f.Name() != "_" {
				fields = append(fields, field{p.layout.FieldOffset(u, i), 1, 0, f.Type()})
			}
		}
	case *types.Array:
		if p.layout.Size(t) != 0 {
			fields = append(fields, field{0, int(u.Len()), p.layout.Size(u.Elem()), u.Elem()})
		}
	default:
		return 0, nil, fmt.Errorf("unsupported map key %s", t)
	}
	// Keep nested offsets relative, so the same bytes work in a dynamically
	// relocated guest. Array lengths affect the trip count and never code size.
	layout := make([]byte, 4+16*len(fields))
	binary.LittleEndian.PutUint32(layout, uint32(len(fields)))
	for i, f := range fields {
		kind, sub, err := p.keyLayout(f.typ)
		if err != nil {
			return 0, nil, err
		}
		if sub != nil {
			kind = runtime.MapComposite + len(layout)
			layout = append(layout, sub...)
		}
		for j, v := range []int{f.offset, f.count, f.stride, kind} {
			binary.LittleEndian.PutUint32(layout[4+16*i+4*j:], uint32(v))
		}
	}
	return runtime.MapComposite, layout, nil
}

// The runtime compares the key by address. Put the SSA slot in a temporary
// shadow frame so insertion and growth can collect without losing the key.
func (e *emitter) mapSlot(m, key ssa.Value, op int) error {
	kind, err := e.representation(key.Type())
	if err != nil {
		return err
	}
	slot := e.scratch()
	e.i32(8)
	e.helper("enterFrame")
	e.local(wasm.LocalTee, slot)
	if err := e.load(key); err != nil {
		return err
	}
	_, store, align := slotOps(kind)
	e.Code.Mem(store, align, 0)
	if err := e.load(m); err != nil {
		return err
	}
	e.local(wasm.LocalGet, slot)
	if err := e.mapKeyKind(key.Type()); err != nil {
		return err
	}
	e.i32(op)
	e.helper("mapSlot")
	e.i32(runtime.ShadowTop)
	e.local(wasm.LocalGet, slot)
	e.Code.Mem(wasm.I32Store, 2, 0)
	e.faultGuard()
	return nil
}

func (e *emitter) mapUpdate(x *ssa.MapUpdate) error {
	if err := e.mapSlot(x.Map, x.Key, runtime.MapUpdate); err != nil {
		return err
	}
	if err := e.load(x.Value); err != nil {
		return err
	}
	kind, err := e.representation(x.Value.Type())
	if err != nil {
		return err
	}
	_, store, align := slotOps(kind)
	e.Code.Mem(store, align, runtime.MapValueOffset)
	return nil
}

func (e *emitter) mapRead(entry, offset int, t types.Type) error {
	kind, err := e.representation(t)
	if err != nil {
		return err
	}
	load, _, align := slotOps(kind)
	// A missing entry points at the reserved zero words at address 0.
	// Structs and arrays can be larger and need a full-size zero snapshot.
	e.local(wasm.LocalGet, entry)
	switch t.Underlying().(type) {
	case *types.Struct, *types.Array:
		e.Code.Op(wasm.If, wasm.I32)
		e.local(wasm.LocalGet, entry)
		e.Code.Mem(load, align, offset)
		e.Code.Op(wasm.Else)
		if err := e.load(ssa.NewConst(nil, t)); err != nil {
			return err
		}
		e.Code.Op(wasm.End)
	default:
		e.Code.Mem(load, align, offset)
	}
	return nil
}

func (e *emitter) mapLookup(x *ssa.Lookup) error {
	if err := e.mapSlot(x.X, x.Index, runtime.MapLookup); err != nil {
		return err
	}
	entry := e.scratch()
	e.local(wasm.LocalSet, entry)
	if err := e.mapRead(entry, runtime.MapValueOffset, x.X.Type().Underlying().(*types.Map).Elem()); err != nil {
		return err
	}
	if x.CommaOk {
		e.local(wasm.LocalGet, entry)
		e.Code.Op(wasm.I32Eqz, wasm.I32Eqz)
	}
	return nil
}

func (e *emitter) mapBuiltin(name string, args []ssa.Value) error {
	if name == "delete" {
		if err := e.mapSlot(args[0], args[1], runtime.MapDelete); err != nil {
			return err
		}
		e.Code.Op(wasm.Drop)
		return nil
	}
	if err := e.load(args[0]); err != nil {
		return err
	}
	switch name {
	case "len":
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.widenInt()
	case "clear":
		e.helper("clearMap")
	default:
		return fmt.Errorf("unsupported map builtin %s", name)
	}
	return nil
}

func (e *emitter) mapRange(x *ssa.Range) error {
	if err := e.load(x.X); err != nil {
		return err
	}
	e.helper("mapRange")
	return nil
}

// SSA records an omitted range key or value as an invalid type. These
// unused results still need locals. String iteration returns an int key and
// a rune value; mapRead emits an i32 placeholder for unused components.
func nextTuple(x *ssa.Next) *types.Tuple {
	tuple := x.Type().(*types.Tuple)
	k, v := tuple.At(1), tuple.At(2)
	if k.Type() == types.Typ[types.Invalid] {
		t := types.Typ[types.Uint32]
		if x.IsString {
			t = types.Typ[types.Int]
		}
		k = types.NewVar(k.Pos(), k.Pkg(), k.Name(), t)
	}
	if v.Type() == types.Typ[types.Invalid] {
		v = types.NewVar(v.Pos(), v.Pkg(), v.Name(), types.Typ[types.Int32])
	}
	return types.NewTuple(tuple.At(0), k, v)
}

func (e *emitter) mapNext(x *ssa.Next) error {
	if err := e.load(x.Iter); err != nil {
		return err
	}
	entry := e.scratch()
	e.helper("mapNext")
	e.local(wasm.LocalTee, entry)
	e.Code.Op(wasm.I32Eqz, wasm.I32Eqz)
	tuple := x.Type().(*types.Tuple)
	for i, offset := range []int{runtime.MapKeyOffset, runtime.MapValueOffset} {
		t := tuple.At(i + 1).Type()
		if t == types.Typ[types.Invalid] {
			e.i32(0)
			continue
		}
		if err := e.mapRead(entry, offset, t); err != nil {
			return err
		}
	}
	return nil
}
