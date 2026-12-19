package frontend

import (
	"strings"
	"testing"

	"golang.org/x/tools/go/ssa"
)

func hostAPI(t *testing.T, file, src string) string {
	t.Helper()
	host, err := Build(map[string][]byte{file: []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	api, err := HostAPI(host)
	if err != nil {
		t.Fatal(err)
	}
	return api
}

func TestHostAPI(t *testing.T) {
	const src = `package library
type Node struct { mark bool; Next *Node; Data [2][]Word }
type Word = uint16
type Unused struct{}
var hidden int
func secret() {}
func init() {}
func Read(x *Node, cb func(n Word) Word) (result Word) { return cb(x.Data[0][0]) }
`
	api := hostAPI(t, "a.go", src)
	const want = `package host
type Node struct{mark bool; Next *Node; Data [2][]Word}
type Word = uint16
func Read(*Node, func(Word) (Word)) (Word)
`
	if api != want {
		t.Fatalf("declarations:\n%s\nwant:\n%s", api, want)
	}
	changed := strings.NewReplacer("package library", "package moved", "x *Node", "data *Node", "n Word)", "w Word)", "result Word", "res Word", "return cb(x.Data[0][0])", "return 5").Replace(src)
	if got := hostAPI(t, "other.go", changed); got != api {
		t.Errorf("body or parameter names affected ABI:\n%s", got)
	}
	if got := hostAPI(t, "a.go", strings.Replace(src, "mark bool", "mark float64", 1)); got == api {
		t.Fatal("missed private layout change")
	}
	const guest = `package main
import "host"
import "runtime"
func twice(n host.Word) host.Word {return n+n}
func Run() host.Word {
    p:=new(host.Node)
    p.Next=p
    p.Data[0]=[]host.Word{21}
    runtime.GC()
    return host.Read(p.Next, twice)
}
`
	files := map[string][]byte{"main.go": []byte(guest)}
	if _, err := Build(files); err == nil {
		t.Fatal("standalone unexpectedly imported host")
	}
	pkg, err := BuildGuest(files, api)
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range pkg.Func("init").Blocks {
		for _, inst := range b.Instrs {
			if _, ok := inst.(*ssa.Call); ok {
				t.Fatalf("unexpected call in guest init: %v", inst)
			}
		}
	}
	for _, name := range []string{"Missing", "secret", "hidden"} {
		files["main.go"] = []byte(strings.Replace(guest, "host.Read", "host."+name, 1))
		if _, err := BuildGuest(files, api); err == nil {
			t.Errorf("guest resolved host.%s", name)
		}
	}
}

func TestHostDeclarationErrors(t *testing.T) {
	for _, typ := range []string{"map[int]int", "[]string", "func(int) chan bool", "*[99999999]float64"} {
		p, err := Build(map[string][]byte{"api.go": []byte("package p\nfunc Export(x " + typ + ") {}")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := HostAPI(p); err == nil || !strings.Contains(err.Error(), "host.Export") {
			t.Errorf("type %s: got %v", typ, err)
		}
	}
	for _, decl := range []string{"package wrong", "package host; var X int", "package host; func X() {}", "package host; func X(Missing)"} {
		if _, err := BuildGuest(map[string][]byte{"guest.go": []byte("package guest")}, decl); err == nil {
			t.Errorf("accepted %s", decl)
		}
	}
}
