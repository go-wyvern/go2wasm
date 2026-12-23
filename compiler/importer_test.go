package compiler

import (
	"bytes"
	"go/types"
	"slices"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/codegen"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
)

func TestHostImporter(t *testing.T) {
	e := New()
	e.Packages = map[string]map[string][]byte{
		"example.org/a": {"a.go": []byte("package a; type T struct{X int}")},
		"example.org/b": {"b.go": []byte(`package b; import "example.org/a"; func New() a.T{return a.T{}}`)},
	}
	host, err := e.CompileHostPackages(map[string][]byte{"main.go": []byte(`package main; import _ "example.org/b"; func main(){}`)}, "example.org/b")
	if err != nil {
		t.Fatal(err)
	}
	api, err := HostInterface(host)
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{host, api} {
		i, err := NewHostImporter(data, nil)
		if err != nil {
			t.Fatal(err)
		}
		b, err := i.Import("example.org/b")
		if err != nil {
			t.Fatal(err)
		}
		a, err := i.Import("example.org/a")
		if err != nil {
			t.Fatal(err)
		}
		typ := b.Scope().Lookup("New").Type().(*types.Signature).Results().At(0).Type()
		if !types.Identical(typ, a.Scope().Lookup("T").Type()) {
			t.Fatal("different type identities")
		}
		if again, err := i.Import("example.org/b"); err != nil || again != b {
			t.Fatalf("repeated import %v %v", again, err)
		}
		if _, err := i.Import("example.org/unknown"); err == nil {
			t.Fatal("accepted missing package")
		}
	}
	if _, err := NewHostImporter([]byte("bad"), nil); err == nil {
		t.Fatal("accepted malformed host")
	}
}

// Reuse the same path as a running host, then compare each result with
// a cold build that has no prepared declarations or method indexes.
func TestPreparedHostEdits(t *testing.T) {
	const base, dep = "example.org/base", "example.org/value"
	file := func(s string) map[string][]byte { return map[string][]byte{"main.go": []byte(s)} }
	e := New()
	e.Packages = map[string]map[string][]byte{
		dep: file(`package value; type V int; func New() V { return 4 }`),
		base: file(`package base
import "example.org/value"
type Counter struct{N value.V}
func(c *Counter) Read() int {return int(c.N)}
func Read(r interface{Read() int})int{return r.Read()}`),
	}
	host, err := e.CompileHostPackages(file(`package main; import _ "example.org/base"; func main(){}`), base)
	if err != nil {
		t.Fatal(err)
	}
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Roots, []string{base}) || !slices.Contains(c.Paths, dep) || len(c.Guest().Roots) != 0 {
		t.Fatalf("host roots %v, paths %v", c.Roots, c.Paths)
	}
	var loads []string
	model := abi.Model{IntBits: c.GoIntBits}
	linked, err := frontend.PrepareLinkedGuests(c.Paths, c.Roots, func(path string) ([]byte, error) {
		loads = append(loads, path)
		return c.Packages[path], nil
	}, model)
	if err != nil {
		t.Fatal(err)
	}
	lower := codegen.PrepareGuest(c.Guest(), linked.Roots, model)
	if !slices.Equal(loads, []string{base}) {
		t.Fatalf("initial loads %v", loads)
	}
	const before = `package main
import "example.org/base"
type Intermediate struct { *base.Counter }
type Outer struct { *Intermediate }
func Value() int {return base.Read(&Outer{&Intermediate{&base.Counter{N:42}}})}
func main(){println(Value())}`
	const after = `package main
import ("example.org/base"; "example.org/value")
type Outer struct { Padding int64; *base.Counter }
func (Outer) Read() int {return 5}
func Value() int {return base.Read(Outer{9,&base.Counter{N:value.New()}})}
func main(){println(Value())}`
	const calls = `package main
import "example.org/base"
func Value() int {c:=base.Counter{N:4};return c.Read()+c.Read()+base.Read(&c)}
func main(){}`
	const empty = `package main; func main(){}`
	for j, src := range []string{empty, before, calls, after, empty, calls, before} {
		pkg, err := linked.Build(file(src))
		if err != nil || pkg == nil {
			t.Fatalf("edit %d: %v", j, err)
		}
		if j == 0 && pkg.Prog.ImportedPackage(base) != nil {
			t.Fatal("unimported root installed")
		}
		got, err := encodeModule(lower(pkg))
		if err != nil {
			t.Fatal(err)
		}
		want, err := New().CompileGuest(file(src), host)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("edit %d differs from isolated compilation", j)
		}
		if j == 1 {
			if _, err := linked.Build(file(before + "\nfunc Broken(){missing()}")); err == nil {
				t.Fatal("accepted type error")
			}
		}
	}
	if !slices.Equal(loads, []string{base, dep}) {
		t.Fatalf("loads %v", loads)
	}
}
