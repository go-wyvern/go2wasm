package frontend

import (
	"go/constant"
	"go/token"
	"go/types"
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
type Unused struct{}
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
	for _, typ := range []string{"map[int]chan [99999999]float64", "func(int) chan [99999999]float64", "*[99999999]float64"} {
		p, err := Build(map[string][]byte{"api.go": []byte("package p\nfunc Export(x " + typ + ") {}")})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := HostAPI(p); err == nil || !strings.Contains(err.Error(), "host.Export") {
			t.Errorf("type %s: got %v", typ, err)
		}
	}
	for _, decl := range []string{"package wrong", "package host; var hidden int", "package host; var X = 1", "package host; const hidden = 1", "package host; func X() {}", "package host; func X(Missing)"} {
		if _, err := BuildGuest(map[string][]byte{"guest.go": []byte("package guest")}, decl); err == nil {
			t.Errorf("accepted %s", decl)
		}
	}
}

func TestHostConstants(t *testing.T) {
	const src = `package library
type mode uint8
type Label string
const (
    hidden = 99
    Enabled = true
    Text = "hello\x00世界"
    Integer = 1 << 100
    Rune = '世'
    NegativeRune = '\x00' - 1
    Floating = 1.0
    Fraction = 1.0 / 3
    Huge = 1e1000
    Tiny = 1e-1000
    Imaginary = 2i / 3
    Complex = (1.0 / 3) + (2i / 7)
    Unsigned uint64 = 1<<64 - 1
    Signed int64 = -1 << 63
    Float32 float32 = 1.0 / 3
    Float64 float64 = 1.0 / 7
    Complex64 complex64 = 1.0/3 + 2i/7
    Complex128 complex128 = 1.0/3 + 2i/7
    Selected mode = 7
    Name Label = "label"
)
func Accept(mode) {}
`
	host, err := Build(source(src))
	if err != nil {
		t.Fatal(err)
	}
	api, err := HostAPI(host)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := BuildGuest(source(`package guest
import "host"
func Run(){host.Accept(host.Selected)}
`), api)
	if err != nil {
		t.Fatalf("guest type check: %v\n%s", err, api)
	}
	imported := guest.Prog.ImportedPackage("host").Pkg.Scope()
	for _, name := range host.Pkg.Scope().Names() {
		original, ok := host.Pkg.Scope().Lookup(name).(*types.Const)
		if !ok {
			continue
		}
		if !original.Exported() {
			if imported.Lookup(name) != nil {
				t.Errorf("private constant %s exported", name)
			}
			continue
		}
		got, ok := imported.Lookup(name).(*types.Const)
		if !ok {
			t.Errorf("constant %s absent from host declarations", name)
			continue
		}
		if !constant.Compare(original.Val(), token.EQL, got.Val()) {
			t.Errorf("%s changed from %s to %s", name, original.Val().ExactString(), got.Val().ExactString())
		}
		qualifier := func(*types.Package) string { return "" }
		if before, after := types.TypeString(original.Type(), qualifier), types.TypeString(got.Type(), qualifier); before != after {
			t.Errorf("%s type changed from %s to %s", name, before, after)
		}
	}
	if changed := hostAPI(t, "changed.go", strings.Replace(src, "Selected mode = 7", "Selected mode = 8", 1)); changed == api {
		t.Fatal("constant value change did not affect host ABI")
	}
}

func TestHostVariables(t *testing.T) {
	api := hostAPI(t, "host.go", `package library
type count int32
var Counter count = 42
var Queue chan int
var Lookup map[string][]byte
var hidden int
`)
	const guest = `package guest
import "host"
func Run() {
    host.Counter++
    _ = &host.Counter
    host.Queue = make(chan int, 1)
    host.Lookup = map[string][]byte{"ok": {1}}
}`
	if _, err := BuildGuest(source(guest), api); err != nil {
		t.Fatalf("guest type check: %v\n%s", err, api)
	}
	if strings.Contains(api, "hidden") || strings.Contains(api, "= 42") {
		t.Fatalf("private variable or initializer leaked into declarations:\n%s", api)
	}
	if _, err := BuildGuest(source(`package guest; import "host"; var p = host.hidden`), api); err == nil {
		t.Fatal("guest resolved private host variable")
	}
}

func TestHostBooleanConstantWithShadowedName(t *testing.T) {
	api := hostAPI(t, "host.go", `package library
type true bool
type false bool
const Yes true = 0 == 0
const No false = 0 != 0
`)
	if _, err := BuildGuest(source(`package guest
import "host"
func Run() bool {return bool(host.Yes) && !bool(host.No)}`), api); err != nil {
		t.Fatalf("guest type check: %v\n%s", err, api)
	}
}

func TestHostCollections(t *testing.T) {
	api := hostAPI(t, "types.go", `package types
type Index int32
type Lookup map[Index][]complex64
func Transform(x Lookup) map[complex128]Lookup { return nil }`)
	const guest = `package guest
import "host"
func Run() complex64 {
    z:=host.Transform(nil)
    return z[1+2i][host.Index(3)][4]
}`
	if _, err := BuildGuest(source(guest), api); err != nil {
		t.Fatalf("guest type check: %v\n%s", err, api)
	}
}

func TestHostChannels(t *testing.T) {
	api := hostAPI(t, "api.go", `package types
type Queue chan Queue
type Token = uint16
func Route(in <-chan Token, out chan<- Token) chan (<-chan Token) { return nil }
func New() map[int]chan Queue { return nil }`)
	const guest = `package guest
import "host"
var route func(<-chan uint16, chan<- uint16) chan (<-chan uint16) = host.Route
func Run(q host.Queue) { host.New()[0] <- q }`
	if _, err := BuildGuest(source(guest), api); err != nil {
		t.Fatalf("guest type check: %v\n%s", err, api)
	}
}

func TestGenericHostDeclarations(t *testing.T) {
	for _, decl := range []string{
		"func Identity[T any](x T) T {return x}",
		"type Box[T any] struct{ Value T }",
		"type Slice[T any] = []T",
		"type box[T any] struct{Value T}; func Set(x box[int32]){}",
	} {
		pkg, err := Build(source("package p\n" + decl))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := HostAPI(pkg); err == nil || !strings.Contains(err.Error(), "generic") {
			t.Errorf("host declaration %q: %v", decl, err)
		}
	}
	for _, decl := range []string{"type Foo[T any] struct{}", "func Export[T any](x T)"} {
		_, err := BuildGuest(source("package guest"), "package host\n"+decl)
		if err == nil || !strings.Contains(err.Error(), "generic") {
			t.Errorf("guest import of %q: %v", decl, err)
		}
	}
}

func source(src string) map[string][]byte {
	return map[string][]byte{"main.go": []byte(src)}
}

func TestBuildPackage(t *testing.T) {
	// Both sides of a diamond must see the very same named type and global.
	packages := map[string]map[string][]byte{
		"go2wasm.root": source(`package shared
type ID int32
var Counter ID
func init(){Counter++}
`),
		"a": source(`package a
import "go2wasm.root"
func Get() shared.ID { return shared.Counter }
`),
		"b": source(`package b
import "go2wasm.root"
func Set(id shared.ID) { shared.Counter = id }
`),
		"unused": source("invalid source"),
	}
	pkg, err := BuildPackage(source(`package main
import ("a";"b")
func main(){ b.Set(a.Get()) }`), packages, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Pkg.Path() == "go2wasm.root" || len(pkg.Prog.AllPackages()) != 4 {
		t.Fatalf("unexpected package graph %v", pkg.Prog.AllPackages())
	}
	shared := pkg.Prog.ImportedPackage("go2wasm.root")
	if shared == nil || len(shared.Func("init").Blocks) == 0 {
		t.Fatal("missing transitive dependency initializer")
	}
	for _, dep := range pkg.Pkg.Imports() {
		if pkg.Prog.Package(dep) == nil || len(dep.Imports()) != 1 || dep.Imports()[0] != shared.Pkg {
			t.Fatalf("%s doesn't share resolved dependency", dep.Path())
		}
	}
	files := source(`package main; import _ "x"`)
	for want, deps := range map[string]map[string]map[string][]byte{
		"no source":    nil,
		"import cycle": {"x": source(`package x; import _ "y"`), "y": source(`package y; import _ "x"`)},
	} {
		if _, err := BuildPackage(files, deps, "", ""); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("expected %q, got %v", want, err)
		}
	}
}

func TestHostMethods(t *testing.T) {
	const path = "example.com/app/runtime"
	const host = `package objects
type Body struct{V int32}
type point struct{ X int32 }
type Reader interface {Label() string}
type Object interface {Reader; Move(int32)}
func (b *Body) Move(x int32) {b.V+=x}
func (Body) Label() string {return "body"}
func (b Body) Location() point {return point{b.V}}
func (Body) hidden(){}
`
	h, err := Build(source(host))
	if err != nil {
		t.Fatal(err)
	}
	api, err := HostAPIFor(h, path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(api, "hidden") || !strings.Contains(api, "type point struct") {
		t.Fatalf("unexpected host API:\n%s", api)
	}
	const client = `package main
import "example.com/app/runtime"
import "github.com/go-wyvern/go2wasm/event"
import "runtime"
func start(){}
func frame(){ var dt float64 = event.Wait(1); if dt>0 { runtime.GC() } }
func Run() string {
    event.Once(0,start)
    event.On(1,frame)
    b:=&objects.Body{}
    var o objects.Object = b
    o.Move(2)
    b.Move(b.Location().X)
    return b.Label()
}
`
	g, err := BuildPackage(source(client), nil, path, api)
	if err != nil {
		t.Fatalf("guest compile: %v\n%s", err, api)
	}
	var direct, invoke int
	for _, block := range g.Func("Run").Blocks {
		for _, inst := range block.Instrs {
			c, ok := inst.(*ssa.Call)
			if !ok {
				continue
			}
			if c.Call.IsInvoke() {
				invoke++
				continue
			}
			if fn := c.Call.StaticCallee(); fn != nil && fn.Signature.Recv() != nil {
				if fn.Pkg == nil || fn.Pkg.Pkg.Path() != path || fn.Blocks != nil {
					t.Fatalf("bad external method: %s", fn)
				}
				direct++
			}
		}
	}
	if direct != 3 || invoke != 1 {
		t.Fatalf("got %d direct methods, %d interface calls", direct, invoke)
	}
	if _, err := BuildPackage(source(client), map[string]map[string][]byte{path: source(host)}, path, api); err == nil {
		t.Fatal("allowed a source package to override host declarations")
	}
}

func TestHostExternalType(t *testing.T) {
	h, err := BuildPackage(source(`package objs; import "dep"; func Use(dep.External){}`), map[string]map[string][]byte{"dep": source("package dep; type External int")}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HostAPI(h); err == nil || !strings.Contains(err.Error(), "External") {
		t.Fatalf("expected external type diagnostic, got %v", err)
	}
}

func TestEmbed(t *testing.T) {
	files := map[string][]byte{
		"lib.go": []byte(`package lib
import . "embed"
type Text string
type Data []byte
//go:embed hello
var S Text
//go:embed binary
var B Data
//go:embed hello binary
//go:embed more/*.go
var Assets FS
`),
		EmbedPrefix + "hello":        []byte("ok"),
		EmbedPrefix + "binary":       {0, 255},
		EmbedPrefix + "more/note.go": []byte("not a source file"),
	}
	if _, err := Build(files); err != nil {
		t.Fatal(err)
	}
	if _, err := Build(map[string][]byte{EmbedPrefix + "data": {1}}); err == nil {
		t.Fatal("compiled without Go files")
	}
	for _, tc := range []struct{ decl, msg string }{
		{"//go:embed missing\nvar A string", "no matching files"},
		{"//go:embed *\nvar A []byte", "multiple files"},
		{"//go:embed ../hello\nvar A string", "invalid pattern"},
		{"//go:embed hello\nvar A int", "invalid variable type"},
		{"//go:embed hello\nvar A,B string", "single uninitialized"},
		{"//go:embed hello\nvar A = 1", "single uninitialized"},
		{"//go:embed hello\nfunc f(){}", "misplaced"},
		{"//go:embed\nvar A string", "missing pattern"},
		{"//go:embed \"hello\"binary\nvar A string", "missing space"},
	} {
		files["lib.go"] = []byte("package lib\nimport _ \"embed\"\n" + tc.decl)
		if _, err := Build(files); err == nil || !strings.Contains(err.Error(), tc.msg) {
			t.Errorf("%s: got %v, want %s", tc.decl, err, tc.msg)
		}
	}
	files["lib.go"] = []byte("package lib\n//go:embed hello\nvar A string")
	if _, err := Build(files); err == nil || !strings.Contains(err.Error(), "importing embed") {
		t.Errorf("missing embed import: %v", err)
	}
}
