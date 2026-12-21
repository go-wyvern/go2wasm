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
