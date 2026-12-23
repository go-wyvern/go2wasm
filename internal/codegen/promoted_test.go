package codegen

import (
	"go/types"
	"slices"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
)

func TestPromotedMethodSets(t *testing.T) {
	const path = "example.org/shared"
	src := func(text string) map[string][]byte { return map[string][]byte{"a.go": []byte(text)} }
	root, err := frontend.BuildPackageModel(src(`package main
 import "example.org/shared"
 type Extra struct{}
 func (*Extra) Local(){}
 type A struct{shared.Base; *Extra; X int}
 type B struct{shared.Base; *Extra; Show int}
 func (*B) Hide(){}
 func (B) private(){}
 type C struct{shared.Base; Pad int; *Extra}
 type D struct{shared.Base; *D}
 type E struct{shared.Base; Extra}
 type F struct{shared.Base; *Extra; X string}
 func (F) Local(){}
 func (F) Alpha(){}
 func (F) ABD(){}
 func (F) ABE2(){}
 func (F) Zulu(){}
 `), map[string]map[string][]byte{path: src(`package shared
 type Base struct{}
 func (Base) ABC(){}
 func (Base) ABD(){}
 func (Base) ABE(){}
 func (Base) ABF(){}
 func (Base) Show(){}
 func (Base) Hide(){}
 func (*Base) Pointer(){}
 func (Base) private(){}
 `)}, "", "", abi.Model{IntBits: 64})
	if err != nil {
		t.Fatal(err)
	}
	base := root.Prog.ImportedPackage(path).Pkg.Scope().Lookup("Base").Type().(*types.Named)
	ptr := types.NewPointer(base)
	entries := interfaceMethods(types.NewMethodSet(ptr))
	meta := linker.Type{Info: 1, Descriptor: 2, Boxed: true}
	for i := range entries {
		meta.Methods = append(meta.Methods, i+1)
	}
	p := program{guest: true, root: root, hostPath: path, typeMetadata: linker.TypeMetadataAncestors,
		sharedReflectCalls: map[string]linker.ReflectCall{"shape": {}},
		hostMethodRecords:  map[*types.Named]*methodRecords{base: newMethodRecords(ptr, meta, entries)}}
	for _, name := range []string{"A", "B", "C", "D", "E", "F"} {
		n := root.Pkg.Scope().Lookup(name).Type()
		if p.methodsFor(types.NewPointer(n)) != p.methodsFor(types.NewPointer(n)) {
			t.Fatalf("duplicate pointer set for %s", name)
		}
		for _, typ := range []types.Type{n, types.NewPointer(n)} {
			got := p.methodsFor(typ)
			want := interfaceMethods(types.NewMethodSet(typ))
			if len(got.all) != len(want) {
				t.Fatalf("%s: got %d methods, want %d", typ, len(got.all), len(want))
			}
			// A direct declaration both hides ABD and inserts ABE2.
			// Neither a source gap nor a local method may be copied over.
			covered := make([]bool, len(got.all))
			for _, run := range got.runs {
				for j := range run.count {
					i := run.start + j
					sel := got.all[i]
					a := p.ancestorSelections[sel]
					first := got.all[run.start]
					if covered[i] || a == nil || a.records != run.source.records || a.index != run.source.index+j ||
						!slices.Equal(sel.Index()[:a.depth], first.Index()[:run.source.depth]) {
						t.Fatalf("%s: invalid copy at %d in %+v", typ, i, run)
					}
					covered[i] = true
				}
			}
			if name == "A" && (len(got.runs) == 0 || got.runs[0].count < 4) {
				t.Fatalf("lost consecutive methods for %s", typ)
			}
			for i, sel := range got.all {
				if slices.Contains(got.local, sel) == covered[i] {
					t.Fatalf("%s: incorrect copy coverage for %s", typ, sel)
				}
				if sel.Obj() != want[i].Obj() || !slices.Equal(sel.Index(), want[i].Index()) || sel.Indirect() != want[i].Indirect() {
					t.Fatalf("%s method %d: got %v, want %v", typ, i, sel, want[i])
				}
				if slices.Contains(got.local, sel) {
					if !types.Identical(sel.Recv(), typ) {
						t.Fatalf("wrong SSA receiver %s for %s", sel.Recv(), typ)
					}
				} else if sel.Obj().Pkg() != base.Obj().Pkg() || p.ancestorSelections[sel] == nil {
					t.Fatalf("cannot share %s", sel)
				}
			}
		}
	}
	if len(p.embeddings[base]) != 3 {
		t.Fatalf("expected A, B and F to share a prefix and C to fall back, got %d prefixes", len(p.embeddings[base]))
	}
}
