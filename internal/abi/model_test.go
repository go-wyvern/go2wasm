package abi

import (
	"go/token"
	"go/types"
	"testing"
)

func TestModelsRejectUninstantiatedLayouts(t *testing.T) {
	parameter := types.NewTypeParam(types.NewTypeName(token.NoPos, nil, "T", nil), types.NewInterfaceType(nil, nil))
	fields := []*types.Var{types.NewField(token.NoPos, nil, "Value", parameter, false)}
	for _, model := range []Model{{}, {IntBits: 64}} {
		for _, typ := range []types.Type{parameter, types.NewStruct(fields, nil), types.NewArray(parameter, 2)} {
			if got := model.LayoutSize(typ); got != -1 {
				t.Errorf("%+v layout of %v = %d", model, typ, got)
			}
			if got := model.Alignof(typ); got != -1 {
				t.Errorf("%+v alignment of %v = %d", model, typ, got)
			}
		}
		if got := model.Offsetsof(fields); len(got) != 1 || got[0] != -1 {
			t.Errorf("%+v unresolved offsets = %v", model, got)
		}
	}
}

func TestWideLayout(t *testing.T) {
	s := wideSizes{}
	for _, typ := range types.Typ[types.Bool : types.UnsafePointer+1] {
		a, n := Sizes.Alignof(typ), Sizes.Sizeof(typ)
		switch typ.Kind() {
		case types.Int, types.Uint:
			a, n = 8, 8
		case types.String:
			a, n = 8, 16
		}
		if s.Alignof(typ) != a || s.Sizeof(typ) != n {
			t.Errorf("%v: got %d/%d, want %d/%d", typ, s.Alignof(typ), s.Sizeof(typ), a, n)
		}
	}
	empty := types.NewStruct(nil, nil)
	fields := []*types.Var{
		types.NewField(0, nil, "A", types.Typ[types.Byte], false),
		types.NewField(0, nil, "B", types.Typ[types.Int], false),
		types.NewField(0, nil, "C", empty, false),
	}
	if n := s.Sizeof(types.NewStruct(fields, nil)); n != 24 {
		t.Fatalf("struct with trailing empty field has size %d", n)
	}
	// Repeatedly sizing the last field makes nested records exponential.
	var nested types.Type = types.Typ[types.Int64]
	for i := 0; i < 30; i++ {
		nested = types.NewStruct([]*types.Var{types.NewField(0, nil, "X", nested, false)}, nil)
	}
	if n := s.Sizeof(nested); n != 8 {
		t.Fatalf("nested type has size %d", n)
	}
}
