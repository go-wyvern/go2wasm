package frontend

import (
	"go/types"
	"slices"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/abi"
)

func TestLinkedGuestImports(t *testing.T) {
	data := exportedGraph(t)
	const a, b = "example.org/a", "example.org/b"
	var loaded []string
	linked, err := PrepareLinkedGuests([]string{a, b, "example.org/unrelated"}, nil, func(path string) ([]byte, error) {
		loaded = append(loaded, path)
		return data[path], nil
	}, abi.Model{})
	if err != nil {
		t.Fatal(err)
	}
	build := linked.Build
	if len(loaded) != 0 {
		t.Fatalf("prepared %v", loaded)
	}
	if _, err := build(source("package main; func main() {}")); err != nil {
		t.Fatal(err)
	}
	// An import-free build and full-frontend fallbacks need no host exports.
	for _, fallback := range []string{
		"package p; import _ \"runtime\"",
		"package p; import _ \"example.org/extra\"",
		"package p\nimport _ \"unsafe\"\n//go:linkname copy runtime.memmove\nfunc copy()",
	} {
		if pkg, err := build(source(fallback)); err != nil || pkg != nil {
			t.Errorf("expected full frontend, got %v, %v", pkg, err)
		}
	}
	const guest = `package p
import "example.org/a"
func Value() int32 { return a.Current.Read() }
`
	if len(loaded) != 0 {
		t.Fatalf("unused exports loaded: %v", loaded)
	}
	first, err := build(source(guest))
	if err != nil {
		t.Fatal(err)
	}
	if first.Prog.ImportedPackage(b) == nil || !slices.Equal(loaded, []string{a}) {
		t.Fatal("private dependencies should come from a's export")
	}
	if _, err := build(source(guest + "func Bad(){ missing() }")); err == nil {
		t.Fatal("accepted invalid source")
	}
	next, err := build(source(guest))
	if err != nil {
		t.Fatal(err)
	}
	if first.Prog == next.Prog || first.Prog.ImportedPackage(a).Pkg != next.Prog.ImportedPackage(a).Pkg {
		t.Fatal("expected shared declarations and distinct SSA programs")
	}
	const both = `package p
import ("example.org/a";"example.org/b")
func Value() int32 { a.Current=b.New(); return a.Current.Read() + b.Shared.Link.Read() }
`
	bothPkg, err := build(source(both))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(loaded, []string{a, b}) {
		t.Fatalf("loaded %v", loaded)
	}
	if !bothPkg.Prog.ImportedPackage(b).Pkg.Complete() {
		t.Fatal("used partial package for direct import")
	}
	if _, err := build(source(guest)); err != nil {
		t.Fatal(err)
	}
}

func TestLinkedRuntimeDeclarations(t *testing.T) {
	i := newImporter(nil)
	real, err := i.Import("runtime")
	if err != nil {
		t.Fatal(err)
	}
	decls := panicDeclarations()
	if !slices.IsSorted(SharedPanicFunctions) {
		t.Fatal("runtime functions must be sorted")
	}
	for _, name := range SharedPanicFunctions {
		actual := real.Scope().Lookup(name)
		stub := decls.Scope().Lookup(name)
		if actual == nil || stub == nil || !types.Identical(actual.Type(), stub.Type()) {
			t.Errorf("runtime signature mismatch for %s: %v, %v", name, actual, stub)
		}
	}
}

func TestPreparedPartialSSA(t *testing.T) {
	const a, b = "example.org/a", "example.org/b"
	data := exportedGraph(t)
	for _, direct := range []bool{false, true} {
		var loaded []string
		g, err := PrepareLinkedGuests([]string{a, b}, []string{a}, func(path string) ([]byte, error) {
			loaded = append(loaded, path)
			return data[path], nil
		}, abi.Model{})
		if err != nil {
			t.Fatal(err)
		}
		prepared := g.first.prog.ImportedPackage(b)
		original := g.first.prog.ImportedPackage(a)
		if prepared == nil || prepared.Pkg.Complete() || !slices.Equal(loaded, []string{a}) {
			t.Fatal("expected only the root's partial dependency")
		}
		src := `package p; import "example.org/a"; func Read()int32{return a.Current.Read()}`
		if direct {
			src = `package p; import("example.org/a";"example.org/b");func Read()int32{return a.Current.Read()+b.New().Read()}`
		}
		root, err := g.Build(source(src))
		if err != nil {
			t.Fatal(err)
		}
		if root.Prog.ImportedPackage(a) != original {
			t.Fatal("rebuilt an unchanged root")
		}
		dep := root.Prog.ImportedPackage(b)
		if direct {
			if dep == prepared || dep.Func("New") == nil || !slices.Equal(loaded, []string{a, b}) {
				t.Fatal("used a stale SSA dependency")
			}
		} else if dep != prepared {
			t.Fatal("rebuilt a stable SSA dependency")
		}
	}
}
