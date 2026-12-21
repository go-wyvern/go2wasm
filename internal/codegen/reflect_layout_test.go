package codegen

import (
	"go/types"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/frontend"
)

func TestReflectAppendedLayout(t *testing.T) {
	for _, bits := range []int{32, 64} {
		model := abi.Model{IntBits: bits}
		root, err := frontend.BuildPackageModel(map[string][]byte{"main.go": []byte(`package main; import "reflect";func Check(){_ = reflect.TypeOf(1)}`)}, nil, "", "", model)
		if err != nil {
			t.Fatal(err)
		}
		typ := root.Prog.ImportedPackage("reflect").Pkg.Scope().Lookup("rtype").Type()
		structure := typ.Underlying().(*types.Struct)
		fields := make([]*types.Var, structure.NumFields())
		for i := range fields {
			fields[i] = structure.Field(i)
		}
		offsets := model.Sizes().Offsetsof(fields)
		e := emitter{program: &program{layout: model}}
		for i, field := range fields {
			want := -1
			switch field.Name() {
			case "next":
				want = e.reflectOffset(128)
			case "canonicalKey":
				want = e.reflectOffset(132)
			case "generation":
				want = e.reflectOffset(140)
			}
			if want >= 0 && offsets[i] != int64(want) {
				t.Fatalf("int%d %s offset=%d, want%d", bits, field.Name(), offsets[i], want)
			}
		}
		if got := model.Size(typ); got != e.reflectSize() {
			t.Fatalf("int%d size=%d, want%d", bits, got, e.reflectSize())
		}
	}
}
