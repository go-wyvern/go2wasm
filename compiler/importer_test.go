package compiler

import (
	"go/types"
	"testing"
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
