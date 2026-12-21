package frontend

import (
	"bytes"
	"go/constant"
	"go/token"
	"go/types"
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
)

func exportedGraph(t *testing.T) map[string][]byte {
	t.Helper()
	packages := map[string]map[string][]byte{
		"example.org/b": source(`package b
type hidden struct { Value int32; private int; Next *hidden }
func (v *hidden) Read() int32 { return v.Value }
func (v *hidden) marker() {}
func New() *hidden { return &hidden{Value: 21} }
type Marker interface { marker() }
type Public struct { Link *hidden }
type Alias = Public
type Box[T any] struct { Value T }
func (b Box[T]) Get() T { return b.Value }
const Third = 1.0 / 3
var Shared = Public{Link: New()}
`),
		"example.org/a": source(`package a
import "example.org/b"
var Current = b.New()
type Public struct { b.Public; Box b.Box[int32] }
func Identity[T ~int32](v T) T { return v }
func Take(v b.Alias) b.Public { return v }
`),
	}
	root, err := BuildPackage(source(`package main
import("example.org/a"; "example.org/b")
func Value() int32 { return a.Current.Read() + b.Shared.Link.Read() }
`), packages, "", "")
	if err != nil {
		t.Fatal(err)
	}
	a, b := root.Prog.ImportedPackage("example.org/a"), root.Prog.ImportedPackage("example.org/b")
	data, err := ExportPackages(nil, []*types.Package{a.Pkg, b.Pkg})
	if err != nil {
		t.Fatal(err)
	}
	reversed, err := ExportPackages(nil, []*types.Package{b.Pkg, a.Pkg, a.Pkg})
	if err != nil {
		t.Fatal(err)
	}
	for path, original := range data {
		if !bytes.Equal(original, reversed[path]) {
			t.Fatalf("package order changed type export for %s", path)
		}
	}
	return data
}

func TestExportPackageGraph(t *testing.T) {
	data := exportedGraph(t)
	decoded, err := ReadExportPackages(token.NewFileSet(), data, nil)
	if err != nil {
		t.Fatal(err)
	}
	a, b := decoded["example.org/a"], decoded["example.org/b"]
	current := a.Scope().Lookup("Current").Type()
	newResult := b.Scope().Lookup("New").Type().(*types.Signature).Results().At(0).Type()
	if !types.Identical(current, newResult) {
		t.Fatalf("private cross-package return type lost identity: %v and %v", current, newResult)
	}
	hidden := current.(*types.Pointer).Elem().(*types.Named)
	if hidden.Obj().Name() != "hidden" || hidden.Obj().Pkg() != b {
		t.Fatalf("private type belongs to %v", hidden.Obj())
	}
	if b.Scope().Lookup("hidden") != hidden.Obj() {
		t.Fatal("reachable private named type is absent from imported package scope")
	}
	structure := hidden.Underlying().(*types.Struct)
	if structure.Field(1).Pkg() != b || structure.Field(1).Exported() {
		t.Fatal("private field lost declaring package identity")
	}
	if !types.Identical(structure.Field(2).Type(), current) {
		t.Fatal("recursive pointer lost identity")
	}
	methods := types.NewMethodSet(current)
	if method := methods.Lookup(b, "Read"); method == nil || method.Obj().Pkg() != b {
		t.Fatal("private named type lost its exported method")
	}
	marker := b.Scope().Lookup("Marker").Type().Underlying().(*types.Interface)
	if !types.Implements(current, marker) {
		t.Fatal("private method lost its package identity or method-set membership")
	}
	if !types.Identical(b.Scope().Lookup("Alias").Type(), b.Scope().Lookup("Public").Type()) {
		t.Fatal("alias lost type identity")
	}
	box := b.Scope().Lookup("Box").Type().(*types.Named)
	instance, err := types.Instantiate(nil, box, []types.Type{types.Typ[types.Int32]}, true)
	if err != nil {
		t.Fatal(err)
	}
	if field := instance.Underlying().(*types.Struct).Field(0); field.Type() != types.Typ[types.Int32] {
		t.Fatalf("generic field type is %v", field.Type())
	}
	if a.Scope().Lookup("Identity").Type().(*types.Signature).TypeParams().Len() != 1 {
		t.Fatal("generic function signature lost type parameters")
	}
	third := b.Scope().Lookup("Third").(*types.Const)
	if !constant.Compare(third.Val(), token.EQL, constant.BinaryOp(constant.MakeFloat64(1), token.QUO, constant.MakeInt64(3))) {
		t.Fatal("fractional constant lost precision")
	}
}

func TestPrepareGuestPackages(t *testing.T) {
	data := exportedGraph(t)
	const guest = `package game
import("example.org/a"; "example.org/b")
func Value() int32 {
    a.Current.Value++
    var v b.Alias = b.Shared
    var box b.Box[int32]
    return a.Current.Read() + v.Link.Read() + box.Value
}
`
	for _, reusable := range []bool{false, true} {
		var build func(map[string][]byte) (*ssa.Package, error)
		var err error
		if reusable {
			build, err = PrepareGuestsPackages(nil, data, []string{"example.org/a"})
		} else {
			build, err = PrepareGuestPackages(nil, data, []string{"example.org/a"})
		}
		if err != nil {
			t.Fatal(err)
		}
		first, err := build(source(guest))
		if err != nil {
			t.Fatal(err)
		}
		if first.Prog.ImportedPackage("example.org/a").Func("Take").Blocks != nil {
			t.Fatal("host declaration unexpectedly has a guest body")
		}
		if reusable {
			second, err := build(source(guest))
			if err != nil {
				t.Fatal(err)
			}
			if first.Prog == second.Prog {
				t.Fatal("reusable preparation retained one SSA program")
			}
			if first.Prog.ImportedPackage("example.org/a").Pkg != second.Prog.ImportedPackage("example.org/a").Pkg {
				t.Fatal("reusable preparation did not reuse checked package types")
			}
		}
	}
}

func TestExportRuntimeTypeIdentity(t *testing.T) {
	root, err := BuildPackage(source(`package p
import "runtime"
func Stats() runtime.MemStats { var stats runtime.MemStats; return stats }
`), nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	data, err := ExportPackages(nil, []*types.Package{root.Pkg})
	if err != nil {
		t.Fatal(err)
	}
	data["example.org/stats"] = data[root.Pkg.Path()]
	delete(data, root.Pkg.Path())
	build, err := PrepareGuestPackages(nil, data, nil)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := build(source(`package game
import (p "example.org/stats"; "runtime")
func Stats() runtime.MemStats { return p.Stats() }
`))
	if err != nil {
		t.Fatal(err)
	}
	runtimePackage := guest.Prog.ImportedPackage("runtime")
	if runtimePackage.Func("memmove") == nil || runtimePackage.Func("memmove").Blocks == nil {
		t.Fatal("exported runtime type replaced the compiler's runtime implementation")
	}
}

func TestExportPackageStabilityAndPaths(t *testing.T) {
	encode := func(sourceText string) map[string][]byte {
		t.Helper()
		root, err := Build(source(sourceText))
		if err != nil {
			t.Fatal(err)
		}
		result, err := ExportPackages(nil, []*types.Package{root.Pkg})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := encode("package service\ntype Item struct { Next *Item }\nfunc Read(v *Item) *Item { return v }")
	second := encode("package service\n\n\ntype Item struct { Next *Item }\nfunc Read(v *Item) *Item { return nil }")
	if !bytes.Equal(first["go2wasm.root"], second["go2wasm.root"]) {
		t.Fatal("body or source position affected position-free export data")
	}
	decoded, err := ReadExportPackages(nil, map[string][]byte{"example.org/service": first["go2wasm.root"]}, nil)
	if err != nil {
		t.Fatal(err)
	}
	pkg := decoded["example.org/service"]
	if pkg.Path() != "example.org/service" || pkg.Name() != "service" {
		t.Fatalf("remapped package is %v", pkg)
	}
	if named := pkg.Scope().Lookup("Item").Type().(*types.Named); named.Obj().Pkg() != pkg {
		t.Fatal("remapped declaration retained its synthetic package identity")
	}
}

func TestExportPackageErrors(t *testing.T) {
	if _, err := ExportPackages(nil, []*types.Package{nil}); err == nil {
		t.Fatal("accepted nil export package")
	}
	if _, err := ReadExportPackages(nil, map[string][]byte{"example.org/bad": []byte("bad")}, nil); err == nil {
		t.Fatal("accepted invalid export data")
	}
	data := exportedGraph(t)
	if _, err := PrepareGuestPackages(map[string]map[string][]byte{"example.org/a": source("package a")}, data, nil); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("source override error is %v", err)
	}
	delete(data, "example.org/b")
	if _, err := PrepareGuestPackages(nil, data, nil); err == nil || !strings.Contains(err.Error(), "example.org/b") {
		t.Fatalf("missing dependency error is %v", err)
	}
}

func TestExportGenericFunctionInstance(t *testing.T) {
	build, err := PrepareGuestPackages(nil, exportedGraph(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := build(source(`package game
import "example.org/a"
func Value() int32 { return a.Identity(int32(7)) }
`))
	if err != nil {
		t.Fatal(err)
	}
	var instance *ssa.Function
	for _, block := range guest.Func("Value").Blocks {
		for _, instruction := range block.Instrs {
			if call, ok := instruction.(*ssa.Call); ok {
				instance = call.Call.StaticCallee()
			}
		}
	}
	if instance == nil || len(instance.TypeArgs()) != 1 || instance.TypeArgs()[0] != types.Typ[types.Int32] {
		t.Fatalf("generic instance is %v", instance)
	}
	if instance.Blocks != nil {
		t.Fatal("type metadata unexpectedly supplied a generic function body")
	}
}

func TestExportConstantValues(t *testing.T) {
	root, err := Build(source(`package values
type private uint8
const (
    Huge = 1e1000
    Tiny = 1e-1000
    Complex = 1.0/3 + 2i/7
    Rune = '世'
    Label = "hello\x00世界"
    Flag = true
    Selected private = 7
)
`))
	if err != nil {
		t.Fatal(err)
	}
	data, err := ExportPackages(nil, []*types.Package{root.Pkg})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := ReadExportPackages(nil, data, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range root.Pkg.Scope().Names() {
		original, ok := root.Pkg.Scope().Lookup(name).(*types.Const)
		if !ok {
			continue
		}
		got := decoded[root.Pkg.Path()].Scope().Lookup(name).(*types.Const)
		if !constant.Compare(original.Val(), token.EQL, got.Val()) {
			t.Errorf("constant %s changed from %v to %v", name, original.Val(), got.Val())
		}
		qualifier := func(*types.Package) string { return "" }
		if types.TypeString(original.Type(), qualifier) != types.TypeString(got.Type(), qualifier) {
			t.Errorf("constant %s changed type from %v to %v", name, original.Type(), got.Type())
		}
	}
}
