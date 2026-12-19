package abi

import (
	"go/token"
	"go/types"
	"math"
	"testing"
)

func record(ts ...types.Type) *types.Struct {
	fields := make([]*types.Var, len(ts))
	for i, t := range ts {
		fields[i] = types.NewField(token.NoPos, nil, "_", t, false)
	}
	return types.NewStruct(fields, nil)
}

func TestLayout(t *testing.T) {
	b := types.Typ[types.Byte]
	i := types.Typ[types.Int]
	x := types.Typ[types.Float64]
	empty := record()
	padded := record(x, b)
	for _, tc := range []struct {
		typ   types.Type
		size  int
		align int64
	}{
		{types.Typ[types.Bool], 1, 1},
		{types.Typ[types.Uint16], 2, 2},
		{i, 4, 4},
		{types.Typ[types.Uintptr], 4, 4},
		{types.NewPointer(x), 4, 4},
		{types.NewChan(types.SendRecv, padded), 4, 4},
		{types.NewChan(types.RecvOnly, x), 4, 4},
		{types.NewChan(types.SendOnly, empty), 4, 4},
		{types.NewSlice(x), 12, 4},
		{types.Typ[types.Int64], 8, 8},
		{padded, 16, 8},
		{types.NewArray(padded, 3), 48, 8},
		{types.NewArray(x, 0), 0, 8},
		{empty, 0, 1},
		{record(i, empty), 8, 4},
		{record(empty, empty), 0, 1},
		{record(b, types.NewArray(x, 0)), 16, 8},
	} {
		if n, a := Size(tc.typ), Sizes.Alignof(tc.typ); n != tc.size || a != tc.align {
			t.Errorf("%v has size %d, alignment %d, want %d and %d", tc.typ, n, a, tc.size, tc.align)
		}
	}
}

func TestFieldOffset(t *testing.T) {
	byteType := types.Typ[types.Byte]
	row := record(types.Typ[types.Int64], byteType)
	s := record(byteType, types.NewArray(row, 2), types.NewSlice(byteType), types.NewPointer(row), byteType)
	for i, want := range []int{0, 8, 40, 52, 56} {
		if got := FieldOffset(s, i); got != want {
			t.Errorf("field %d offset = %d, want %d", i, got, want)
		}
	}
	if Size(s) != 64 || FieldOffset(s, -1) != -1 || FieldOffset(s, s.NumFields()) != -1 {
		t.Fatal("unexpected struct size or out-of-range field")
	}
}

func TestInvalidSize(t *testing.T) {
	b := types.Typ[types.Byte]
	if Size(types.NewArray(b, MaxBytes)) != MaxBytes {
		t.Fatal("declared address space limit must be representable")
	}
	huge := types.NewArray(types.NewArray(types.Typ[types.Int64], 1<<29), 1<<30)
	for _, typ := range []types.Type{
		record(huge, huge),
		types.NewTypeParam(types.NewTypeName(token.NoPos, nil, "T", nil), types.NewInterfaceType(nil, nil)),
		types.NewTuple(types.NewVar(token.NoPos, nil, "", b)),
		nil,
		types.Typ[types.Invalid],
		types.Typ[types.UntypedInt],
		types.NewArray(b, MaxBytes+1),
		types.NewArray(b, -1),
		types.NewArray(types.Typ[types.Uint64], math.MaxInt64),
		record(b, types.NewArray(b, MaxBytes)),
	} {
		if Size(typ) != -1 {
			t.Errorf("accepted invalid or oversized type %v", typ)
		}
	}
}
