package go2wasm_test

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm"
	memrt "github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/testdata/stdlib"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

func TestCancelLoop(t *testing.T) {
	e := go2wasm.New()
	m, err := e.Compile("loop.go", []byte("package loop\nfunc Spin(){ for {} }"))
	if err != nil {
		t.Fatal(err)
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if _, err = e.Call(cancelled, m, "Spin"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled context, got %v", err)
	}
	if runtime.GOARCH == "wasm" {
		// A busy Wasm loop may prevent the cancellation goroutine from running.
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	_, err = e.Call(ctx, m, "Spin")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected interrupted loop, got %v", err)
	}
}

func gcModule(t *testing.T, src string) api.Module {
	t.Helper()
	code, err := go2wasm.New().Compile("gc.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	rt := wazero.NewRuntimeWithConfig(t.Context(), wazero.NewRuntimeConfigInterpreter())
	t.Cleanup(func() { rt.Close(context.Background()) })
	m, err := rt.Instantiate(t.Context(), code)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func gcCheck(t *testing.T, m api.Module, name string, want uint64) {
	t.Helper()
	got, err := m.ExportedFunction(name).Call(t.Context())
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("%s() = %v, %v, want %d", name, got, err, want)
	}
}

func TestGCGlobalCycle(t *testing.T) {
	const src = `package cycle
import "runtime"
type node struct { next *node; value int32 }
var root = &node{value: 40}
var starts int32
func init() {
	starts++
	root.next = &node{next: root, value: 2}
}
func Collect() int32 { runtime.GC(); return starts }
func Visit() int32 {
	root.value++
	return root.next.value + root.next.next.value
}
func Release() int32 { root = nil; return starts }
`
	m := gcModule(t, src)
	mem := m.Memory()
	gcCheck(t, m, "Collect", 1)
	gcCheck(t, m, "Visit", 43)
	gcCheck(t, m, "Collect", 1)
	gcCheck(t, m, "Visit", 44)
	before, _ := mem.ReadUint32Le(memrt.Reclaimed)
	gcCheck(t, m, "Release", 1)
	gcCheck(t, m, "Collect", 1)
	live, _ := mem.ReadUint32Le(memrt.LiveBlocks)
	freed, _ := mem.ReadUint32Le(memrt.Reclaimed)
	t.Logf("after release: live=%d, reclaimed=%d", live, freed-before)
	if live != 0 || freed < before+2 {
		t.Fatal("unreachable cycle was not collected")
	}
}

func TestGCAutomatic(t *testing.T) {
	const src = `package escape
type buffer [1024]int32
var current = new(buffer)
func advance(prev *buffer) *buffer {
	var next buffer
	next[1023] = prev[1023] + 1
	return &next
}
func Churn() int32 {
	for i := 0; i < 128; i++ {
		current = advance(current)
	}
	return current[1023]
}
`
	m := gcModule(t, src)
	mem := m.Memory()
	// Each call allocates 512 KiB. The escaped buffer survives each return.
	gcCheck(t, m, "Churn", 128)
	warm := mem.Size()
	gcCheck(t, m, "Churn", 256)
	gcCheck(t, m, "Churn", 384)
	cycles, _ := mem.ReadUint32Le(memrt.Collections)
	freed, _ := mem.ReadUint32Le(memrt.Reclaimed)
	t.Logf("cycles=%d, reclaimed=%d, bytes=%d -> %d", cycles, freed, warm, mem.Size())
	if cycles < 2 || freed < 256 || mem.Size() > warm+65536 {
		t.Fatal("automatic GC did not reclaim and reuse enough memory")
	}
}

func TestMap(t *testing.T) {
	const src = `package maps
type Table map[int]int
func Empty() int {
	var m Table
	delete(m, 1)
	clear(m)
	for range m { return 1 }
	if x, ok := m[1]; ok || x != 0 || m != nil { return 2 }
	return len(m)
}
func NilWrite() {
	var m Table
	m[0] = 1
}
func Change() int {
	m := Table{2:21, 3:22}
	alias := m
	alias[2]++
	delete(m, 3)
	delete(m, 99)
	if n,ok := alias[2]; !ok || n != 22 || len(alias) != 1 { return 1 }
	clear(alias)
	if m == nil || len(m) != 0 { return 2 }
	m[2] = 42
	return alias[2]
}
func Iterate() int {
	m := make(Table, int64(8))
	for i:=0; i<8; i++ { m[i] = i }
	n, sum := 0, 0
	for k,v := range m {
		if k<8 { n++; sum += v }
		if n==1 {
			for i:=8; i<100; i++ { m[i] = i }
		}
	}
	if n!=8 || sum!=28 { return -1 }
	n = 0
	for k := range m {
		for j := range m { if k!=j { delete(m,j) } }
		n++
	}
	if n!=1 || len(m)!=1 { return -2 }
	m[42] = 4
	m[43] = 5
	n = 0
	for range m { clear(m); n++ }
	return n + len(m)
}
func WideKeys() int {
	type key uint64
	m := make(map[key]int64)
	for i:=1; i<=128; i++ { m[key(i)<<32] = int64(i)<<40 }
	for k := range m {
		if k>>32 % 2 == 0 { delete(m, k) }
	}
	sum := 0
	for i:=1; i<=128; i++ {
		v, ok := m[key(i)<<32]
		if ok != (i%2 == 1) || ok && v != int64(i)<<40 { return -1 }
		sum += int(v>>40)
	}
	return sum
}
func FloatKeys() int {
	z := 0.0
	nan := z/z
	m := map[float64]int{-z: 1, nan: 1}
	m[z] = 42
	m[nan]++
	if _,ok := m[nan]; ok || len(m)!=3 { return 1 }
	return m[-z]
}
func Composite() int {
	type part struct { b int8; name string; f float32 }
	type key [2]part
	type val struct { a [64]int; b []int }
	f := float32(0)
	s := "xy"
	k := key{{-2, s[1:], -f}}
	v := val{b: []int{40}}
	v.a[63] = 2
	m := map[key]val{k: v}
	k[0].b = -1
	v.a[63] = 0
	if x,ok := m[k]; ok || x.a[63] != 0 || x.b != nil { return 1 }
	got,ok := m[key{{-2, "y", f}}]
	if !ok { return 2 }
	return got.a[63] + got.b[0]
}
`
	m := gcModule(t, src)
	gcCheck(t, m, "Empty", 0)
	gcCheck(t, m, "Change", 42)
	gcCheck(t, m, "Iterate", 1)
	gcCheck(t, m, "WideKeys", 4096)
	gcCheck(t, m, "FloatKeys", 42)
	gcCheck(t, m, "Composite", 42)
	if _, err := m.ExportedFunction("NilWrite").Call(t.Context()); err == nil {
		t.Fatal("write to nil map succeeded")
	}
}

func TestMapInterfaces(t *testing.T) {
	const src = `package maps
type item struct { x [2]string; y any }
func Lookup() int {
	s := "xy"
	a := item{[2]string{s[:1], "y"}, 2}
	b := item{[2]string{"x", s[1:]}, 2}
	m := map[any]int{a:20, nil:1, "x":4, int32(1):5, int(1):6, 2+3i:6}
	if any(a) != any(b) || len(m)!=6 { return 1 }
	return m[b] + m[nil] + m[s[:1]] + m[int32(1)] + m[1] + m[2+3i]
}
func ComplexKeys() bool {
	type small complex64
	f := float64(0)
	x := complex(-f, 2)
	z := small(complex(3, -float32(f)))
	nan := complex(f/f, 0)
	m := map[small]complex128{z:x}
	n := map[any]int{z:1, x:2, nan:3}
	n[nan] = 4
	return m[3] == 2i && n[small(3)] == 1 && n[2i] == 2 &&
		len(n) == 4 && n[nan] == 0 && any(nan) != any(nan)
}
func BadKey() int {
	var m map[any]int
	return m[[]int{}]
}
`
	m := gcModule(t, src)
	gcCheck(t, m, "Lookup", 42)
	gcCheck(t, m, "ComplexKeys", 1)
	if _, err := m.ExportedFunction("BadKey").Call(t.Context()); err == nil {
		t.Fatal("lookup using an unhashable dynamic key succeeded")
	}
}

func TestMapGC(t *testing.T) {
	const src = `package maps
import "runtime"
var m = make(map[*int]*int)
func Fill() int {
	for i:=0; i<2000; i++ {
		k,v := new(int),new(int)
		*k,*v = i, i+1
		m[k] = v
	}
	return len(m)
}
func Check() int {
	runtime.GC()
	total := 0
	for k,v := range m {
		if *v != *k+1 || m[k] != v { return 1 }
		total += *v
	}
	return total
}
func Clear() int { clear(m); return len(m) }
func Release() int { m=nil; return len(m) }
`
	m := gcModule(t, src)
	gcCheck(t, m, "Fill", 2000)
	gcCheck(t, m, "Check", 2001000)
	gcCheck(t, m, "Clear", 0)
	gcCheck(t, m, "Check", 0)
	if live, _ := m.Memory().ReadUint32Le(memrt.LiveBlocks); live > 2 {
		t.Fatalf("cleared map retained dead entries: %d live allocations", live)
	}
	gcCheck(t, m, "Release", 0)
	gcCheck(t, m, "Check", 0)
	if live, _ := m.Memory().ReadUint32Le(memrt.LiveBlocks); live != 0 {
		t.Fatalf("released map retained %d live allocations", live)
	}
}

// A panic recovered in a nested call leaves its caller's panic active.
// A second panic that escapes that call supersedes the original one.
func TestNestedPanic(t *testing.T) {
	m := gcModule(t, `package test
func inner(n *int) {
    defer func(){ if recover()=="inner" { *n+=10 } }()
    panic("inner")
}
func Restored() (n int) {
    defer func(){ if recover()=="outer" { n++ } }()
    defer inner(&n)
    panic("outer")
}
func NestedBuiltin(first bool) (n int) {
    defer func(){ if recover()==2 {n++} }()
    defer func(){
        if !first {defer recover()}
        defer func(){if recover()==3 {n+=2}}()
        if first {defer recover()}
        panic(3)
    }()
    panic(2)
}
func Replaced() (n int) {
    defer func(){ if recover()==nil { n++ } }()
    defer func(){ if recover()=="new" { n+=20 } }()
    defer func(){ panic("new") }()
    panic("old")
}
func recurse(i int, trace *int) {
    defer func(){ *trace=*trace*10+i }()
    if i==1 { panic(40) }
    recurse(i-1,trace)
    *trace=99
}
func repanic(trace *int) {
    defer func(){ panic(recover().(int)+2) }()
    recurse(3,trace)
}
func AcrossFrames() (n int) {
    defer func(){ n=n*100+recover().(int) }()
    repanic(&n)
    return 99
}`)
	gcCheck(t, m, "Restored", 11)
	for first, want := range []uint64{2, 3} {
		got, err := m.ExportedFunction("NestedBuiltin").Call(t.Context(), uint64(first))
		if err != nil || len(got) != 1 || got[0] != want {
			t.Fatalf("nested defer recover(%d) = %v, %v, want %d", first, got, err, want)
		}
	}
	gcCheck(t, m, "Replaced", 21)
	gcCheck(t, m, "AcrossFrames", 12342)
}

func TestPanicGC(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"
type fault struct { msg string; code int }
func fail() { panic(fault{string([]byte("失效")),42}) }
func add(n *int, x *int){ *n+=*x }
func Unwind() (n int) {
    defer func(){
        runtime.GC()
        f,ok:=recover().(fault)
        if ok && f.msg=="失效" { n+=f.code }
    }()
    for i:=1;i<=12;i++ {
        p:=new(int)
        *p=i
        defer add(&n,p)
    }
    defer runtime.GC()
    fail()
    return 99
}
func Clean() bool { runtime.GC(); return recover()==nil }`)
	mem := m.Memory()
	gcCheck(t, m, "Clean", 1)
	top, _ := mem.ReadUint32Le(memrt.ShadowTop)
	live, _ := mem.ReadUint32Le(memrt.LiveBlocks)
	for range 3 {
		gcCheck(t, m, "Unwind", 120)
		gcCheck(t, m, "Clean", 1)
		if got, _ := mem.ReadUint32Le(memrt.ShadowTop); got != top {
			t.Fatalf("shadow stack after recovery = %d, want %d", got, top)
		}
		if got, _ := mem.ReadUint32Le(memrt.LiveBlocks); got != live {
			t.Fatalf("live heap blocks after recovery = %d, want %d", got, live)
		}
	}
}

func TestUncaughtPanic(t *testing.T) {
	// Inspect the raw memory once, without reentering a trapped instance.
	raw := gcModule(t, `package main
var trace uint32
func Address()*uint32{return &trace}
func mark(n uint32){trace=trace*10+n}
func fail(){defer mark(2);panic("boom")}
func main(){defer mark(1);fail();trace=99}`)
	addr, err := raw.ExportedFunction("Address").Call(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := raw.ExportedFunction("main").Call(t.Context()); err == nil {
		t.Fatal("missing trap")
	}
	if got, ok := raw.Memory().ReadUint32Le(uint32(addr[0])); !ok || got != 21 {
		t.Fatalf("cleanup trace = %d, want 21", got)
	}
	e := go2wasm.New()
	m, err := e.Compile("main.go", []byte(`package main
func main(){ defer func(){}(); panic("uncaught") }
func Clean() bool { return recover()==nil }`))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(m); err == nil {
		t.Fatal("uncaught panic returned successfully")
	}
	if got, err := e.Call(t.Context(), m, "Clean"); err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("new instance after panic: %v, %v", got, err)
	}
}

func TestRuntimeRecovery(t *testing.T) {
	const src = `package test
import "runtime"
func fail(which,x int) {
    switch which {
    case 0: _=[]int{1}[x+1]
    case 1: var p *int; *p=1
    case 2: _=1/x
    case 3: var f func(); f()
    case 4: m:=map[any]int{}; m[[]int{1}]=1
    case 5: var v any=true; _=v.(string)
    case 6: var m map[int]int; m[1]=1
    case 7: _=1<<(x-1)
    case 8: _=make([]int,x-1)
    case 9: s:="hi"; _=s[x:3]
    case 10: s:=[]int{1}; _=s[0:x+2]
    case 11: s:=[]int{1}; _=(*[2]int)(s)
    case 12: a:=any([]int{1}); _=a==a
    case 13: var f interface{ M() }; f.M()
    case 14: var f interface{ M() }; defer f.M(); panic(42)
    case 15: s:="x"; _=s[uint64(x)+1<<32]
    }
}
func Check(which int) (ok bool) {
    defer func(){
        e,yes:=recover().(runtime.Error)
        ok=yes && len(e.Error())>0
        if which==5 { _,ok=e.(*runtime.TypeAssertionError) }
    }()
    fail(which,0)
    return false
}
func DeferredNil() (stage int) {
    defer func(){ if _,ok:=recover().(error); ok && stage==1 { stage=2 } }()
    var f func()
    defer f()
    stage=1
    return
}`
	m := gcModule(t, src)
	for i, kind := range []string{"index", "nil pointer", "integer division", "nil call", "unhashable key", "type assertion", "nil map write", "negative shift", "negative make", "string bounds", "slice bounds", "slice-to-array", "uncomparable interface", "nil invoke", "nil deferred receiver", "wide index"} {
		got, err := m.ExportedFunction("Check").Call(t.Context(), uint64(i))
		if err != nil || len(got) != 1 || got[0] != 1 {
			t.Fatalf("%s recovery = %v, %v", kind, got, err)
		}
	}
	gcCheck(t, m, "DeferredNil", 2)
}

//go:embed testdata/stdlib/library.go
var librarySource string

func TestLibraryCompatibility(t *testing.T) {
	m := gcModule(t, librarySource)
	for _, probe := range []struct {
		name   string
		native func() uint32
	}{
		{"Binary", stdlib.Binary},
		{"Records", stdlib.Records},
		{"Checksums", stdlib.Checksums},
		{"Patterns", stdlib.Patterns},
		{"Parse", stdlib.Parse},
		{"Durations", stdlib.Durations},
		{"Text", stdlib.Text},

		{"Unicode", stdlib.Unicode},
		{"Collections", stdlib.Collections},
		{"Iterators", stdlib.Iterators},
		{"Errors", stdlib.Errors},
		{"Streams", stdlib.Streams},
		{"Numbers", stdlib.Numbers},
		{"Paths", stdlib.Paths},
		{"Encodings", stdlib.Encodings},
		{"Complex", stdlib.Complex},
		{"Synchronization", stdlib.Synchronization},
		{"ReadWriteLock", stdlib.ReadWriteLock},
		{"Condition", stdlib.Condition},
		{"Once", stdlib.Once},
		{"SharedMap", stdlib.SharedMap},
		{"Containers", stdlib.Containers},
	} {
		t.Run(probe.name, func(t *testing.T) {
			want := probe.native()
			if want == 0 {
				t.Fatal("native reference failed")
			}
			gcCheck(t, m, probe.name, uint64(want))
		})
	}
}

func TestPortableLibraryIO(t *testing.T) {
	m := gcModule(t, `package probe
import ("encoding/binary"; "os")
func Links() bool {
    if os.Mkdir("/tmp/d",0700)!=nil || os.Symlink("d","/tmp/dir")!=nil ||
        os.Symlink("../file","/tmp/dir/link")!=nil { return false }
    name:="/tmp/dir/link"
    if _,err:=os.Stat(name); !os.IsNotExist(err) { return false }
    if os.WriteFile(name,[]byte("hello"),0600)!=nil { return false }
    d,err:=os.Readlink("/tmp/d/link")
    if err!=nil || d!="../file" { return false }
    st,err:=os.Stat(name)
    if err!=nil || st.Name()!="link" || !st.Mode().IsRegular() {return false}
    st,err=os.Lstat(name)
    if err!=nil || st.Mode()&os.ModeSymlink==0 {return false}
    if _,err:=os.OpenFile(name,os.O_CREATE|os.O_EXCL,0600); !os.IsExist(err) {return false}
    if os.Remove(name)!=nil || os.Symlink("loop","/tmp/loop")!=nil {return false}
    if _,err:=os.Stat("/tmp/loop"); err==nil {return false}
    b,err:=os.ReadFile("/tmp/file")
    return err==nil && string(b)=="hello"
}
func Directories() bool {
    os.Clearenv()
    if _,err:=os.UserCacheDir();err==nil {return false}
    os.Setenv("HOME","/home/user")
    if p,err:=os.UserCacheDir();err!=nil || p!="/home/user/.cache" {return false}
    if p,err:=os.UserConfigDir();err!=nil || p!="/home/user/.config" {return false}
    os.Setenv("XDG_CACHE_HOME","/tmp/cache")
    os.Setenv("XDG_CONFIG_HOME","relative")
    if p,err:=os.UserCacheDir();err!=nil || p!="/tmp/cache" {return false}
    _,err:=os.UserConfigDir()
    return err!=nil
}
func Packed() bool {
    type record struct { Tag byte; _ uint16; Vector [2]int32; Temp float64 }
    x:=record{Tag:5,Vector:[2]int32{-1,42},Temp:3.5}
    data,err:=binary.Append(nil,binary.BigEndian,x)
    if err!=nil || binary.Size(x)!=19 || len(data)!=19 || data[0]!=5 || data[1]!=0 || data[2]!=0 || data[10]!=42 {return false}
    var y record
    n,err:=binary.Decode(data,binary.BigEndian,&y)
    return err==nil && n==len(data) && x==y && binary.Size(struct{ S string }{})==-1
}`)
	for _, name := range []string{"Links", "Directories", "Packed"} {
		gcCheck(t, m, name, 1)
	}
}

func TestPortableNetwork(t *testing.T) {
	m := gcModule(t, `package probe
import ("net"; "io"; "os"; "errors"; "time")
func Transfer() bool {
    l,err:=net.Listen("tcp6","[::1]:0")
    if err!=nil {return false}
    a:=l.Addr().String()
    if _,err=net.Listen("tcp",a);err==nil{return false}
    client,err:=net.Dial("tcp",a)
    if err!=nil{return false}
    defer client.Close()
    server,err:=l.Accept()
    if err!=nil{return false}
    defer server.Close()
    if server.RemoteAddr().String()!=client.LocalAddr().String(){return false}
    if l.Close()!=nil {return false}
    if _,err=l.Accept();!errors.Is(err,net.ErrClosed){return false}
    if _,err=net.Dial("tcp",a);err==nil{return false}
    go func(){client.Write([]byte("hello"))}()
    var b [5]byte
    if _,err=io.ReadFull(server,b[:]);err!=nil || string(b[:])!="hello"{return false}
    server.SetReadDeadline(time.Now())
    _,err=server.Read(b[:])
    if !errors.Is(err,os.ErrDeadlineExceeded){return false}
    if server.SetReadDeadline(time.Time{})!=nil{return false}
    go func(){client.Write([]byte("world"))}()
    _,err=io.ReadFull(server,b[:])
    return err==nil && string(b[:])=="world"
}
func Isolated() bool {
    if _,err:=net.Dial("tcp","192.0.2.1:80");!errors.Is(err,errors.ErrUnsupported){return false}
    if _,err:=net.Listen("tcp","example.invalid:80");!errors.Is(err,errors.ErrUnsupported){return false}
    _,network,err:=net.ParseCIDR("192.0.2.1/24")
    return err==nil && network.String()=="192.0.2.0/24" && network.Contains(net.ParseIP("192.0.2.9"))
}`)
	gcCheck(t, m, "Transfer", 1)
	gcCheck(t, m, "Isolated", 1)
}

func TestPortableStandardLibrary(t *testing.T) {
	for _, tc := range []struct{ name, program string }{
		{"metrics", `package main
import ("runtime"; "runtime/metrics")
func main() {
	var list []metrics.Sample
	for _, d := range metrics.All() {
		list = append(list, metrics.Sample{Name:d.Name})
	}
	list = append(list, metrics.Sample{Name:"/unknown:count"})
	metrics.Read(list)
	found := false
	for i, d := range metrics.All() {
		v := list[i].Value
		if v.Kind()!=d.Kind { panic(d.Name) }
		if d.Name=="/sched/goroutines:goroutines" {
			found = v.Uint64()==uint64(runtime.NumGoroutine())
		}
	}
	if !found || list[len(list)-1].Value.Kind()!=metrics.KindBad { panic("metrics") }
}`},
		{"public key", `package main
import ("crypto/rsa"; "crypto/x509"; "math/big")
func main(){
	p:=&rsa.PublicKey{N:big.NewInt(3233), E:17}
	b,err:=x509.MarshalPKIXPublicKey(p)
	if err!=nil { panic(err) }
	got,err:=x509.ParsePKIXPublicKey(b)
	if err!=nil || !p.Equal(got) {panic("round trip")}
	if _,err=x509.ParsePKIXPublicKey(append(b,0));err==nil {panic("trailing data")}
}`},
		{"template", `package main
import ("bytes"; "html/template"; "reflect")
type Text struct { Message string }
type Page struct { *Text }
func main() {
	if _,err:=reflect.ValueOf(Page{}).FieldByIndexErr([]int{0,0});err==nil {panic("nil embedded pointer")}
	var out bytes.Buffer
	t,err:=template.New("page").Parse("{{.Message}}")
	if err!=nil {panic(err)}
	err=t.Execute(&out,Page{&Text{"<go>"}})
	if err!=nil {panic(err)}
	if out.String()!="&lt;go&gt;" {panic(out.String())}
}`},
		{"source importer", `package main
import ("go/importer"; "go/token"; "go/types"; "os")
func main(){
	if err:=os.MkdirAll("/tmp/adder",0755);err!=nil {panic(err)}
	if err:=os.WriteFile("/tmp/adder/adder.go",[]byte("package adder; const Answer = 42"),0644);err!=nil {panic(err)}
	im:=importer.ForCompiler(token.NewFileSet(),"source",nil)
	p,err:=im.(types.ImporterFrom).ImportFrom("./adder","/tmp",0)
	if err!=nil {panic(err)}
	if p.Scope().Lookup("Answer").(*types.Const).Val().String()!="42" {panic("missing const")}
}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := go2wasm.New()
			b, err := e.Compile("main.go", []byte(tc.program))
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			if _, err := e.Call(ctx, b, "main"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPortableHTTP(t *testing.T) {
	// multipart.NewWriter obtains a random boundary through the SDK.
	e := go2wasm.New()
	module, err := e.Compile("http.go", []byte(`package main
import (
    "bufio"
    "bytes"
    "context"
    "io"
    "mime/multipart"
    "net/http"
    "net/http/cookiejar"
    "net/http/httptest"
    "net/http/httptrace"
    "net/http/httputil"
    "strings"
)
type loopback struct{}
func (loopback) RoundTrip(r *http.Request) (*http.Response,error) {
    rr:=httptest.NewRecorder()
    if r.URL.Path=="/from" {
        http.Redirect(rr,r,"/to",http.StatusFound)
    } else {
        rr.WriteString(r.URL.Path)
    }
    return rr.Result(),nil
}
func Client() bool {
    c:=http.Client{Transport:loopback{}}
    res,err:=c.Get("http://example.org/from")
    if err!=nil{return false}
    body,err:=io.ReadAll(res.Body)
    res.Body.Close()
    if err!=nil||string(body)!="/to"{return false}
    c.CheckRedirect=func(*http.Request,[]*http.Request)error{return http.ErrUseLastResponse}
    res,err=c.Get("http://example.org/from")
    if err!=nil||res.StatusCode!=302{return false}
    res.Body.Close()
    _,err=http.Get("http://example.org/")
    return err!=nil
}
func Request() bool {
    var fields int
    trace:=&httptrace.ClientTrace{WroteHeaderField:func(name string,values []string){fields++}}
    ctx:=httptrace.WithClientTrace(context.Background(),trace)
    req,err:=http.NewRequestWithContext(ctx,"POST","http://example.org/user/n?item=3",strings.NewReader("v=25"))
    if err!=nil{return false}
    req.Header.Set("content-type","application/x-www-form-urlencoded")
    req.SetBasicAuth("me","pw")
    var msg bytes.Buffer
    if err:=req.Write(&msg);err!=nil||fields==0{return false}
    req,err=http.ReadRequest(bufio.NewReader(&msg))
    if err!=nil{return false}
    u,p,ok:=req.BasicAuth()
    return ok && u=="me" && p=="pw" && req.FormValue("v")=="25" && req.FormValue("item")=="3"
}
func Handler() bool {
    mux:=http.NewServeMux()
    mux.HandleFunc("GET /user/{name}",func(w http.ResponseWriter,r *http.Request) {
        http.SetCookie(w,&http.Cookie{Name:"sid",Value:"123",Path:"/user"})
        w.Header().Set("X-Test","yes")
        w.WriteHeader(http.StatusCreated)
        io.WriteString(w,r.PathValue("name"))
    })
    r:=httptest.NewRequest("GET","http://example.org/user/pat",nil)
    rr:=httptest.NewRecorder()
    mux.ServeHTTP(rr,r)
    res:=rr.Result()
    dump,err:=httputil.DumpResponse(res,true)
    if err!=nil||!strings.HasSuffix(string(dump),"pat"){return false}
    b,err:=io.ReadAll(res.Body)
    if err!=nil||res.StatusCode!=201||res.Header.Get("x-test")!="yes"||string(b)!="pat"{return false}
    jar,err:=cookiejar.New(nil)
    if err!=nil{return false}
    jar.SetCookies(r.URL,res.Cookies())
    c:=jar.Cookies(r.URL)
    if len(c)!=1||c[0].Value!="123"{return false}
    r.URL.Path="/other"
    return len(jar.Cookies(r.URL))==0
}
func Multipart() bool {
    var body bytes.Buffer
    writer:=multipart.NewWriter(&body)
    if writer.WriteField("k","value")!=nil{return false}
    file,err:=writer.CreateFormFile("file","hello.txt")
    if err!=nil{return false}
    if _,err:=io.WriteString(file,"hello");err!=nil||writer.Close()!=nil{return false}
    m,err:=http.NewRequest("POST","http://example.org/",&body)
    if err!=nil{return false}
    m.Header.Set("Content-Type",writer.FormDataContentType())
    if m.FormValue("k")!="value"{return false}
    f,h,err:=m.FormFile("file")
    if err!=nil{return false}
    defer f.Close()
    b,err:=io.ReadAll(f)
    return err==nil && h.Filename=="hello.txt" && string(b)=="hello"
}
func main(){
    if !Client(){panic("client")}
    if !Request(){panic("request")}
    if !Handler(){panic("handler")}
    if !Multipart(){panic("multipart")}
}`))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if _, err := e.Call(ctx, module, "main"); err != nil {
		t.Fatal(err)
	}
}

func TestPortableRPC(t *testing.T) {
	m := gcModule(t, `package probe
import ("net";"net/rpc";"net/rpc/jsonrpc")
type Calculator int
type Args struct{ A,B int }
func (Calculator) Add(a Args,out *int)error{ *out=a.A+a.B;return nil }
func check(json bool)bool{
    server:=rpc.NewServer()
    if err:=server.Register(Calculator(0));err!=nil{return false}
    a,b:=net.Pipe()
    var client *rpc.Client
    if json{
        go server.ServeCodec(jsonrpc.NewServerCodec(a))
        client=jsonrpc.NewClient(b)
    }else{
        go server.ServeConn(a)
        client=rpc.NewClient(b)
    }
    var n int
    if err:=client.Call("Calculator.Add",Args{12,30},&n);err!=nil{return false}
    return client.Close()==nil && n==42
}
func Gob()bool{return check(false)}
func JSON()bool{return check(true)}`)
	gcCheck(t, m, "Gob", 1)
	gcCheck(t, m, "JSON", 1)
}

func TestUnsafe(t *testing.T) {
	m := gcModule(t, `package test
import ("runtime"; "unsafe")
type rec struct { tag byte; value int32 }
type ptr unsafe.Pointer
var root ptr
func Layout() bool {
    var r rec
    return unsafe.Sizeof(unsafe.Pointer(nil))==4 && unsafe.Sizeof(uintptr(0))==4 &&
        unsafe.Alignof(r)==4 && unsafe.Offsetof(r.value)==4 && unsafe.Sizeof(r)==8
}
type inner[T any] struct { x T; tail byte }
type outer[T any] struct { tag int32; inner[T] }
func layout[T any](p *outer[T], f func() T) uintptr {
    return unsafe.Sizeof(f())+unsafe.Alignof(p.x)+unsafe.Offsetof(p.tail)+unsafe.Offsetof(p.inner.tail)
}
func GenericLayout() bool {
    return layout[uint16](nil,func() uint16 { panic("evaluated layout operand") })==2+2+6+2 &&
        layout[uint32](nil,func() uint32 { panic("evaluated layout operand") })==4+4+8+4
}
func Pointer() bool {
    a:=[2]int32{3,3}
    p:=unsafe.Pointer(&a[1])
    off:=int64(-4)
    q:=unsafe.Add(p,off)
    m:=map[unsafe.Pointer]int{p:1,q:2}
    return p!=q && q==unsafe.Pointer(&a[0]) && m[p]==1 && m[q]==2 &&
        unsafe.Pointer(uintptr(q)+unsafe.Sizeof(a[0]))==p &&
        unsafe.Pointer(nil)==nil && unsafe.Pointer(uintptr(0))==nil
}
func save() {
    r:=&rec{value:42}
    root=ptr(unsafe.Add(unsafe.Pointer(r),unsafe.Offsetof(r.value)))
}
func Interior() bool {
    save()
    runtime.GC()
    return *(*int32)(root)==42
}
func Views() bool {
    b:=[]byte("boat")
    a:=unsafe.Slice(&b[1],uint64(2))
    a[1]='o'
    s:=unsafe.String(unsafe.SliceData(b),uint16(len(b)))
    runtime.GC()
    return s=="boot" && unsafe.StringData(s)==&b[0] && len(a)==2 && cap(a)==2 &&
        unsafe.SliceData(a)==&b[1] && string(unsafe.Slice(unsafe.StringData(s),len(s)))==s
}
func EmptySuffix() bool {
    s:=string([]byte("hello"))[1:][2:]
    end:=s[len(s):]
    runtime.GC()
    return end=="" && unsafe.StringData(end)==unsafe.StringData(s) &&
        unsafe.StringData(end[:])==unsafe.StringData(s)
}
func Empty() bool {
    z:=unsafe.Slice(new(struct{}),3)
    return len(z)==3 && cap(z)==3 && unsafe.SliceData(z)!=nil &&
        unsafe.Slice((*byte)(nil),0)==nil && unsafe.SliceData([]byte(nil))==nil &&
        unsafe.SliceData([]byte{})!=nil && unsafe.String(nil,0)==""
}`)
	for _, name := range []string{"Layout", "GenericLayout", "Pointer", "Interior", "Views", "Empty", "EmptySuffix"} {
		gcCheck(t, m, name, 1)
	}
}

func TestSliceLengthRecovery(t *testing.T) {
	m := gcModule(t, `package test
import ("runtime"; "unsafe")
func reason(which int, n int64) (msg string) {
    defer func() { if err,ok:=recover().(runtime.Error); ok { msg=err.Error() } }()
    switch which {
    case 0: _=make([]byte,n)
    case 1: _=make([]byte,1,n)
    case 2: _=unsafe.Slice(new(uint32),n)
    case 3: _=unsafe.String(new(byte),n)
    case 4: _=unsafe.Slice((*struct{})(nil),n)
    case 5: _=unsafe.String(nil,n)
    case 6: _=(*[120]byte)(make([]byte,n))
    case 7: _=[120]byte([]byte(nil))
    }
    return ""
}
func Check() bool {
    const prefix="runtime error: "
    for _,n:=range []int64{-1,1<<32} {
        if reason(0,n)!=prefix+"makeslice: len out of range" ||
            reason(1,n)!=prefix+"makeslice: cap out of range" ||
            reason(2,n)!=prefix+"unsafe.Slice: len out of range" ||
            reason(3,n)!=prefix+"unsafe.String: len out of range" { return false }
    }
    return reason(1,0)==prefix+"makeslice: cap out of range" &&
        reason(2,1<<30)==prefix+"unsafe.Slice: len out of range" &&
        reason(4,1)==prefix+"unsafe.Slice: ptr is nil and len is not zero" &&
        reason(5,1)==prefix+"unsafe.String: ptr is nil and len is not zero" &&
        reason(6,11)==prefix+"cannot convert slice with length 11 to array or pointer to array with length 120" &&
        reason(7,0)==prefix+"cannot convert slice with length 0 to array or pointer to array with length 120" &&
        reason(6,120)==""
}`)
	gcCheck(t, m, "Check", 1)
}

func TestChannelSchedule(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"
func reply(in <-chan int64, out chan<- int64) {
    defer close(out)
    for v:=range in { out<-v+1 }
}
func Relay() int64 {
    in,out:=make(chan int64),make(chan int64)
    go reply(in,out)
    var sum int64
    for i:=int64(0);i<8;i++ {
        in<-(1<<40)+i
        sum+=<-out
    }
    close(in)
    if _,ok:=<-out;ok {return 0}
    return sum
}
func Buffered() int {
    q,started:=make(chan int,1),make(chan struct{},1)
    q<-1
    go func() {
        started<-struct{}{}
        q<-2
        q<-3
        close(q)
    }()
    <-started
    n:=0
    for v:=range q { n=n*10+v }
    return n
}
func Broadcast() int {
    stop:=make(chan struct{})
    done:=make(chan int)
    for i:=0;i<4;i++ {
        go func() {
            _,ok:=<-stop
            if ok {done<-0} else {done<-1}
        }()
    }
    go close(stop)
    total:=0
    for i:=0;i<4;i++ { total+=<-done }
    return total
}
func Unwind() int {
    handshake,result:=make(chan int),make(chan int)
    go func() {
        defer func(){
            handshake<-1
            <-handshake
            result<-recover().(int)
        }()
        panic(42)
    }()
    <-handshake
    runtime.GC()
    handshake<-2
    return <-result
}
func Yield() int {
    out:=make(chan int,3)
    go func(yield func()){
        out<-1
        yield()
        out<-3
    }(runtime.Gosched)
    go func(){out<-2}()
    runtime.Gosched()
    runtime.GC()
    return 100*<-out+10*<-out+<-out
}
func SelectOnce() int {
    winner,other:=make(chan int),make(chan int)
    go func(){ winner<-40 }()
    // Self-matching is forbidden. Exactly one duplicate receive can win.
    count,x:=0,0
    value:=func() int {count++;return count}
    select {
    case other<-value(): return -1
    case <-other: return -2
    case x=<-winner:
    case x=<-winner:
    }
    // The losing registrations must disappear before we can communicate again.
    select {
    case winner<-1: return -3
    case other<-1: return -4
    case <-other: return -5
    default: return x+count
    }
}`)
	gcCheck(t, m, "Relay", 8<<40+36)
	gcCheck(t, m, "Buffered", 123)
	gcCheck(t, m, "Broadcast", 4)
	gcCheck(t, m, "Unwind", 42)
	gcCheck(t, m, "SelectOnce", 41)
	gcCheck(t, m, "Yield", 123)
}

// Bound both polling loops so missing scheduler safe points fail rather
// than hanging the test. Both the worker and caller need to yield.
func TestChannelPoll(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"
func Poll() int {
    inbox,reply:=make(chan int), make(chan int)
    go func(){
        for i:=0;i<512;i++ {
            select {
            case v:=<-inbox: reply<-v+2; return
            default:
            }
        }
        reply<-0
    }()
    go func(){ inbox<-40 }()
    for i:=0;i<1024;i++ {
        select { case n:=<-reply: return n; default: }
    }
    return -1
}
func Burst() int {
    q:=make(chan int,256)
    done:=make(chan int)
    go func(){
        for i:=1;i<=256;i++ { q<-i }
        sum:=0
        for i:=1;i<=256;i++ {
            select { case v:=<-q: sum+=v; default: sum=-100000 }
        }
        done<-sum
    }()
    go func(){ runtime.GC() }()
    return <-done
}
func Buffered() int {
    q:=make(chan int,1)
    total:=0
    for i:=0;i<2048;i++ { q<-1; total+=<-q }
    return total
}`)
	mem := m.Memory()
	before, _ := mem.ReadUint32Le(memrt.ShadowTop)
	cycles, _ := mem.ReadUint32Le(memrt.Collections)
	gcCheck(t, m, "Buffered", 2048)
	if current, _ := mem.ReadUint32Le(memrt.Collections); current != cycles {
		t.Fatal("immediate channel operations exhausted the allocation budget")
	}
	gcCheck(t, m, "Poll", 42)
	gcCheck(t, m, "Burst", 256*257/2)
	if after, _ := mem.ReadUint32Le(memrt.ShadowTop); after != before {
		t.Fatalf("channel operations leaked shadow roots: %d -> %d", before, after)
	}
}

// Retain a channel across calls. A losing select case must not keep its
// task, continuation, or payload reachable from that channel after wakeup.
func TestChannelGC(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"
var idle=make(chan *int)
var queue=make(chan *int,1)
func Collect() int { runtime.GC(); return len(idle)+len(queue) }
func Fill() int {
    p:=new(int)
    *p=42
    queue<-p
    return len(queue)
}
func Drain() int { return *<-queue }
func Transfer() int {
    send,done:=make(chan *int),make(chan struct{})
    var answer int
    go func() {
        defer close(done)
        runtime.GC()
        p:=<-send
        runtime.GC()
        answer=*p+2
    }()
    p:=new(int)
    *p=40
    select {
    case idle<-p: return -1
    case send<-p:
    }
    <-done
    return answer
}`)
	gcCheck(t, m, "Collect", 0)
	live, _ := m.Memory().ReadUint32Le(memrt.LiveBlocks)
	for range 4 {
		gcCheck(t, m, "Fill", 1)
		gcCheck(t, m, "Collect", 1)
		gcCheck(t, m, "Drain", 42)
		gcCheck(t, m, "Transfer", 42)
		gcCheck(t, m, "Collect", 0)
		if n, _ := m.Memory().ReadUint32Le(memrt.LiveBlocks); n != live {
			t.Fatalf("after select and collection: %d live blocks, want %d", n, live)
		}
	}
}

func TestChannelRecovery(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"
func Check(which,n int) (ok bool) {
    defer func(){
        var e runtime.Error
        e,ok=recover().(runtime.Error)
        if !ok { return }
        switch which {
        case 0: ok=e.Error()=="close of nil channel"
        case 1,6: ok=e.Error()=="close of closed channel"
        case 2,3: ok=e.Error()=="send on closed channel"
        case 4,5: ok=e.Error()=="makechan: size out of range"
        }
    }()
    var c chan int
    if which==0 {close(c)}
    c=make(chan int,1)
    close(c)
    switch which {
    case 1: close(c)
    case 2: c<-1
    case 3: select {case c<-1: default:}
    case 4: _=make(chan int,n-1)
    case 5: _=make(chan int,uint64(n)+1<<32)
    case 6: defer close(c)
    }
    return false
}
func NilReceiver() (n int) {
    defer func(){ if recover()!=nil { n=42 } }()
    var x interface{ Save() }
    go x.Save()
    return 0
}
func Isolate() (n int) {
    c:=make(chan bool,1)
    go func(){ c<-recover()!=nil }()
    defer func(){
        if recover()==42 { n=42 }
        if <-c { n+=100 }
    }()
    defer runtime.Gosched()
    panic(42)
}
func WakeSender() int {
    ch,result:=make(chan int),make(chan int)
    go func(){
        defer func() {
            if _,ok:=recover().(runtime.Error);ok { result<-42 } else { result<-0 }
        }()
        ch<-1
    }()
    go close(ch)
    return <-result
}`)
	for i, kind := range []string{"close nil", "double close", "send closed", "select send closed", "negative capacity", "wide capacity", "deferred close"} {
		got, err := m.ExportedFunction("Check").Call(t.Context(), uint64(i), 0)
		if err != nil || len(got) != 1 || got[0] != 1 {
			t.Fatalf("%s recovery = %v, %v, want true", kind, got, err)
		}
	}
	gcCheck(t, m, "WakeSender", 42)
	gcCheck(t, m, "Isolate", 42)
	gcCheck(t, m, "NilReceiver", 42)
}

func TestChannelDeadlock(t *testing.T) {
	e := go2wasm.New()
	m, err := e.Compile("wait.go", []byte(`package test
func Wait(which int) {
    defer func(){recover()}()
    var nilCh chan int
    switch which {
    case 0: <-nilCh
    case 1: nilCh<-1
    case 2: select{}
    case 3: c:=make(chan int,1); c<-1; c<-2
    case 4: c:=make(chan int); select {case c<-1: case <-c:}
    }
}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call(t.Context(), m, "Wait", 5); err != nil {
		t.Fatalf("unblocked call: %v", err)
	}
	for i, kind := range []string{"receive nil", "send nil", "empty select", "full buffer", "self select"} {
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		_, err := e.Call(ctx, m, "Wait", uint64(i))
		cancel()
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s: got %v, want immediate trap", kind, err)
		}
	}
}

func TestRuntimeDiagnostics(t *testing.T) {
	m := gcModule(t, `package probe
import "runtime"
func call() bool {
    here,source,where,ok:=runtime.Caller(0)
    if !ok || source!="gc.go" || where!=4 || runtime.FuncForPC(here).Name()!="probe.call" { return false }
    var top [2]uintptr
    if runtime.Callers(0,top[:])!=2 {return false}
    frames:=runtime.CallersFrames(top[:])
    first,more:=frames.Next()
    second,last:=frames.Next()
    if !more || last || first.Function!="runtime.Callers" || second.Function!="probe.call" || second.Line!=7 {return false}
    pc,file,line,ok:=runtime.Caller(1)
    if !ok || file!="gc.go" || line<=0 || runtime.FuncForPC(pc).Name()!="probe.Trace" { return false }
    var buf [8]uintptr
    n:=runtime.Callers(1,buf[:])
    it:=runtime.CallersFrames(buf[:n])
    a,more:=it.Next()
    b,_:=it.Next()
    return more && a.Function=="probe.call" && b.PC==pc && b.Line==line
}
func Trace() bool { return call() }
func fault() {
    defer func(){}()
    i:=2
//line probe.go:42
    _="x"[i]
}
func Unwind() (ok bool) {
    defer func(){
        if recover()==nil{return}
        var buf [8]uintptr
        n:=runtime.Callers(1,buf[:])
        frames:=runtime.CallersFrames(buf[:n])
        for {
            f,more:=frames.Next()
            if f.Function=="probe.fault" && f.Line==42 { ok=true;return }
            if !more{return}
        }
    }()
    fault()
    return false
}
func invoke(f func()){ f() }
func Stats() bool {
    var before,after runtime.MemStats
    runtime.ReadMemStats(&before)
    buf:=make([]byte,4096)
    invoke(runtime.GC)
    runtime.ReadMemStats(&after)
    runtime.KeepAlive(buf)
    return after.Mallocs>before.Mallocs && after.HeapAlloc>=4096 &&
        after.TotalAlloc>=before.TotalAlloc+4096 && after.NumForcedGC==before.NumForcedGC+1 &&
        after.Mallocs-after.Frees==after.HeapObjects
}`)
	gcCheck(t, m, "Trace", 1)
	gcCheck(t, m, "Unwind", 1)
	gcCheck(t, m, "Stats", 1)

	// Only the external main export enters through runtime.main. A call
	// from Go to main itself should not create a second startup frame.
	entry := gcModule(t, `package main
import "runtime"
var nested, matched bool
func main() {
    if !nested {
        nested = true
        main()
        nested = false
        return
    }
    var pcs [8]uintptr
    n:=runtime.Callers(1,pcs[:])
    it:=runtime.CallersFrames(pcs[:n])
    a,moreA:=it.Next()
    b,moreB:=it.Next()
    c,_:=it.Next()
    matched=moreA && moreB && a.Function=="main.main" && b.Function=="main.main" &&
        c.Function=="runtime.main" && c.Line>0
}
func Check() bool {
    _,_,_,parent:=runtime.Caller(1)
    return matched && !parent
}`)
	if _, err := entry.ExportedFunction("main").Call(t.Context()); err != nil {
		t.Fatal(err)
	}
	gcCheck(t, entry, "Check", 1)
}

func TestRuntimeFinalizers(t *testing.T) {
	m := gcModule(t, `package probe
import "runtime"
var total int
type item struct{ next *item; n int }
func record(x *item) {total=10*total+x.n}
func Register() int {
    child:=&item{nil,2}
    parent:=&item{child,1}
    canceled:=&item{nil,3}
    runtime.SetFinalizer(child,record)
    runtime.SetFinalizer(parent,record)
    runtime.SetFinalizer(canceled,record)
    runtime.SetFinalizer(canceled,nil)
    runtime.GC()
    runtime.KeepAlive(parent)
    return total
}
func Collect() int { runtime.GC(); return total }`)
	gcCheck(t, m, "Register", 0)
	gcCheck(t, m, "Collect", 1)
	gcCheck(t, m, "Collect", 12)
	gcCheck(t, m, "Collect", 12)

	m = gcModule(t, `package cleanup
import "runtime"
type node struct { next *node }
var total int
var handle runtime.Cleanup
func inc(n int) { total+=n }
func Setup() int {
    a,b:=new(node),new(node)
    a.next=b
    b.next=a
    handle=runtime.AddCleanup(a,inc,2)
    runtime.AddCleanup(a,inc,4)
    runtime.AddCleanup(b,inc,8)
    h:=runtime.AddCleanup(a,inc,1)
    h.Stop()
    h.Stop()
    runtime.GC()
    runtime.KeepAlive(b)
    return total
}
func Collect() int { runtime.GC(); return total }
func Invalid() (ok bool) {
    defer func(){ok=recover()!=nil}()
    p:=new(node)
    runtime.AddCleanup(p,func(*node){},p)
    return false
}`)
	gcCheck(t, m, "Setup", 0)
	gcCheck(t, m, "Collect", 14)
	gcCheck(t, m, "Collect", 14)
	gcCheck(t, m, "Invalid", 1)
}

func TestFormatAndScan(t *testing.T) {
	m := gcModule(t, `package probe
import (
    "fmt"
    "io"
    "os"
    "strings"
)
type custom int
func (custom) String() string { return "String fallback" }
func (x custom) Format(s fmt.State, verb rune) {
    switch verb {
    case 'C':
        fmt.Fprintf(s,"<%d>",int(x))
    case 'Q':
        panic("oops")
    default:
        io.WriteString(s,fmt.FormatString(s,verb))
    }
}
func Format() bool {
    x:=custom(7)
    return fmt.Sprint(x)=="%v" && fmt.Sprintf("%+ #08.3X",x)=="% +#08.3X" &&
        fmt.Sprintf("%*.*d",0,0,x)=="%0.0d" && fmt.Sprintf("%0*d",-7,x)=="%-7d" &&
        fmt.Sprintf("%C",x)=="<7>" && fmt.Sprintf("%Q",x)=="%!Q(PANIC=Format method: oops)"
}
type word string
func (w *word) Scan(s fmt.ScanState, verb rune) error {
    width,ok:=s.Width()
    if !ok || width!=3 || verb!='v' {return io.ErrUnexpectedEOF}
    b,err:=s.Token(true,nil)
    *w=word(b)
    return err
}
type tiny int8
func Scan() bool {
    var w word
    var r rune
    var x tiny
    var f float64
    n,err:=fmt.Sscanf("ab1中","%3v%c",&w,&r)
    if n!=2 || err!=nil || w!="ab1" || r!='中' { return false }
    n,err=fmt.Fscanln(strings.NewReader("-7 2.5\n"),&x,&f)
    if n!=2 || err!=nil || x != -7 || f!=2.5 { return false }
    n,err=fmt.Sscan("16 128",&x,&x)
    if n!=1 || err==nil || x!=16 { return false }
    n,err=fmt.Sscanln("17 18",&x)
    return n==1 && err!=nil && x==17
}
func Stdin() bool {
    var a,b int
    var s string
    if n,err:=fmt.Scan(&a); n!=0 || err!=io.EOF {return false}
    if os.WriteFile("/tmp/input",[]byte("42\nabc\n7 9\n"),0600)!=nil {return false}
    f,err:=os.Open("/tmp/input")
    if err!=nil { return false }
    os.Stdin=f
    if n,err:=fmt.Scanln(&a); n!=1 || err!=nil || a!=42 {return false}
    if n,err:=fmt.Scanf("%s\n",&s); n!=1 || err!=nil || s!="abc" {return false}
    n,err:=fmt.Scan(&a,&b)
    return n==2 && err==nil && a==7 && b==9
}`)
	for _, name := range []string{"Format", "Scan", "Stdin"} {
		gcCheck(t, m, name, 1)
	}
}

func TestVirtualTime(t *testing.T) {
	m := gcModule(t, `package probe
import "time"
func Limits()bool{
    a:=time.Unix(0,999999999)
    b:=time.Unix(1,0)
    const max time.Duration=1<<63-1
    c:=a.Add(max)
    return a.Sub(b)==-1 && b.Sub(a)==1 && c.Sub(a)==max &&
           c.Add(1).Sub(a)==max && a.Sub(c.Add(2))==-max-1
}
func Zones() bool {
    loc,err:=time.LoadLocation("Europe/Zurich")
    if err!=nil {return false}
    start,err:=time.ParseInLocation("2006-01-02 15:04","2023-03-25 12:00",loc)
    if err!=nil {return false}
    end:=start.AddDate(0,0,1)
    if end.Sub(start)!=23*time.Hour || !end.IsDST() {return false}
    data,err:=end.MarshalBinary()
    if err!=nil {return false}
    var un time.Time
    return un.UnmarshalBinary(data)==nil && un.Equal(end) &&
        end.UTC().Format(time.RFC3339)=="2023-03-26T10:00:00Z" &&
        time.Unix(0,-1).UnixNano()==-1
}
func Timers() bool {
    start:=time.Now()
    slow:=time.NewTimer(time.Hour)
    select {
    case <-slow.C: return false
    case <-time.After(time.Millisecond):
    }
    if !slow.Stop() || slow.Stop() || slow.Reset(time.Millisecond) {return false}
    if (<-slow.C).Sub(start)!=2*time.Millisecond || slow.Stop() {return false}
    done:=make(chan bool)
    cb:=time.AfterFunc(time.Second,func(){done<-true})
    if !<-done || cb.Stop() {return false}
    immediate:=time.NewTimer(0)
    if !immediate.Stop() {return false}
    select { case <-immediate.C: return false; default: }
    return time.Since(start)==time.Second+2*time.Millisecond
}
func Ticks() bool {
    start:=time.Now()
    t:=time.NewTicker(time.Nanosecond)
    time.Sleep(time.Hour)
    if time.Since(start)!=time.Hour || (<-t.C).Sub(start)!=time.Nanosecond {return false}
    t.Reset(time.Millisecond)
    when:=<-t.C
    t.Stop()
    return when.Sub(start)==time.Hour+time.Millisecond && time.Tick(0)==nil
}`)
	for _, name := range []string{"Zones", "Timers", "Ticks", "Limits"} {
		gcCheck(t, m, name, 1)
	}
}

func TestDecimalFloatParsing(t *testing.T) {
	m := gcModule(t, `package probe
import ("strconv"; "math")
func Parse()bool{
    for _, bits:=range []int{32,64}{
        for s,want:=range map[string]float64{"000005":5,"9999999":9999999,"1.5e2":150,"0x1p1":2}{
            if got,err:=strconv.ParseFloat(s,bits); err!=nil || got!=want{return false}
        }
        for _,s:=range []string{"","2a"," 5","5/"}{
            if _,err:=strconv.ParseFloat(s,bits);err==nil{return false}
        }
        if n,err:=strconv.ParseFloat("-0",bits);err!=nil || !math.Signbit(n){return false}
    }
    return true
}`)
	gcCheck(t, m, "Parse", 1)
}

func TestReflectedImportedField(t *testing.T) {
	e := go2wasm.New()
	e.Packages = map[string]map[string][]byte{
		"model": {"model.go": []byte(`package model
type Status int
func (Status) String() string { return "ready" }
type Record struct { State Status }`)},
	}
	module, err := e.Compile("probe.go", []byte(`package probe
import ("reflect"; "model")
func Check() bool {
    field := reflect.ValueOf(model.Record{}).Field(0).Interface()
    s, ok := field.(interface{ String() string })
    return ok && s.String() == "ready"
}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.Call(t.Context(), module, "Check"); err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("reflected field lost its method: %v, %v", got, err)
	}
}

func TestReflectedStorage(t *testing.T) {
	m := gcModule(t, `package probe
import ("fmt";"reflect";"runtime";"unsafe")
type Node struct{
    Value int16 "json:\"value\""
    next *Node
}
type note string
func(n note)String()string{return "<"+string(n)+">"}
func BoxedResult()bool{
    type pair struct{ A,B int }
    x:=pair{1,2}
    fn:=reflect.MakeFunc(reflect.TypeOf((func()any)(nil)),func([]reflect.Value)[]reflect.Value{
        return []reflect.Value{reflect.ValueOf(&x).Elem()}
    }).Interface().(func()any)
    v:=fn()
    x.A=100
    runtime.GC()
    return v.(pair)==(pair{1,2}) && fn().(pair)==x
}
func Layout()bool{
    t:=reflect.TypeFor[Node]()
    f,ok:=t.FieldByName("Value")
    if !ok || f.Tag.Get("json")!="value" || f.Type!=reflect.TypeOf(int16(0)) || t.Name()!="Node" || t.Size()!=unsafe.Sizeof(Node{}){return false}
    x:=reflect.New(t)
    v:=x.Elem()
    if v.Field(1).CanInterface() || !v.Field(0).CanSet() {return false}
    v.Field(0).SetInt(-12)
    snapshot:=v.Interface().(Node)
    v.Field(0).SetInt(9)
    runtime.GC()
    return snapshot.Value==-12 && x.Interface().(*Node).Value==9 && v.Addr().Interface()==x.Interface()
}
func Cyclic()bool{
    x,y:=&Node{},&Node{}
    x.next=x;y.next=y
    a:=map[string][]any{"x":{x, []int{}, "yes"}}
    b:=map[string][]any{"x":{y, []int{}, "yes"}}
    if !reflect.DeepEqual(a,b)||reflect.DeepEqual([]int{},[]int(nil)){return false}
    y.Value=1
    return !reflect.DeepEqual(a,b)
}
var finalized bool
func released(*Node){finalized=true}
func reflectedSlice(view bool)reflect.Value{
    v:=reflect.MakeSlice(reflect.TypeOf([]*Node{}),3,4)
    p:=&Node{Value:42}
    runtime.SetFinalizer(p,released)
    v.Index(1).Set(reflect.ValueOf(p))
    if view {return v.Slice3(1,2,3)}
    return v
}
func SliceRoots()bool{
    x,y:=reflectedSlice(false),reflectedSlice(true)
    runtime.GC()
    runtime.GC()
    return !finalized && x.Index(1).Elem().Field(0).Int()==42 && y.Index(0).Elem().Field(0).Int()==42
}
func Collections()bool{
    v:=reflect.MakeSlice(reflect.TypeOf([]int{}),1,3)
    v.Index(0).SetInt(5)
    u:=reflect.Append(v,reflect.ValueOf(4))
    w:=reflect.AppendSlice(u,reflect.ValueOf([]int{7}))
    reflect.Swapper(w.Interface())(0,2)
    return reflect.DeepEqual(w.Interface(),[]int{7,4,5}) && v.Index(0).Int()==7
}
func Format()bool{
    return fmt.Sprintf("%+v %v %v %q",struct{N int}{3},map[int]string{12:"x",2:"y"},[]note{"p"},[][]byte{[]byte("go")})=="{N:3} map[2:y 12:x] [<p>] [\"go\"]"
}`)
	for _, name := range []string{"Layout", "Cyclic", "Collections", "Format", "BoxedResult", "SliceRoots"} {
		gcCheck(t, m, name, 1)
	}
}

func TestReflectedConversions(t *testing.T) {
	m := gcModule(t, `package probe
import "reflect"
type small int8
type flag bool
type text string
type other struct {X int}
type record struct {X int "json:\"value\""}
type marker interface {Mark() int}
func (x small) Mark() int {return int(x)}
func Numbers() bool {
    v:=reflect.ValueOf(255)
    n:=v.Convert(reflect.TypeFor[small]())
    z:=reflect.ValueOf(complex64(3+4i))
    return n.Int()==-1 && n.Interface().(small)==-1 && !n.CanSet() &&
        n.Convert(reflect.TypeFor[uint16]()).Uint()==65535 &&
        v.Convert(reflect.TypeFor[float64]()).Float()==255 &&
        reflect.ValueOf(-3.5).Convert(reflect.TypeFor[int16]()).Int()==-3 &&
        reflect.ValueOf(true).Convert(reflect.TypeFor[flag]()).Bool() &&
        z.Convert(reflect.TypeFor[complex128]()).Complex()==3+4i &&
        !v.CanConvert(z.Type())
}
func Text() bool {
    v:=reflect.ValueOf(text("a中"))
    b:=v.Convert(reflect.TypeFor[[]byte]())
    r:=v.Convert(reflect.TypeFor[[]rune]())
    return b.Len()==4 && r.Len()==2 && r.Index(1).Int()=='中' &&
        r.Convert(v.Type()).String()=="a中" && b.Convert(v.Type()).String()=="a中" &&
        reflect.ValueOf(uint64(1<<32+65)).Convert(v.Type()).String()=="\uFFFD"
}
func Arrays() bool {
    a:=[]int{1,2}
    v:=reflect.ValueOf(a)
    t:=reflect.TypeFor[[3]int]()
    if !v.Type().ConvertibleTo(t) || v.CanConvert(t) {return false}
    snapshot:=v.Convert(reflect.TypeFor[[2]int]())
    ptr:=v.Convert(reflect.TypeFor[*[2]int]())
    ptr.Elem().Index(0).SetInt(9)
    return a[0]==9 && snapshot.Index(0).Int()==1 && !snapshot.CanSet()
}
func Names() bool {
    x:=other{5}
    p:=reflect.ValueOf(&x)
    p.Convert(reflect.TypeFor[*record]()).Elem().Field(0).SetInt(7)
    i:=reflect.ValueOf(small(9)).Convert(reflect.TypeFor[marker]())
    return x.X==7 && i.Kind()==reflect.Interface && i.Elem().Int()==9 &&
        i.Convert(reflect.TypeFor[any]()).Interface().(small)==9
}`)
	for _, name := range []string{"Numbers", "Text", "Arrays", "Names"} {
		gcCheck(t, m, name, 1)
	}
}

func TestRuntimeFunctionPC(t *testing.T) {
	m := gcModule(t, `package probe
import ("reflect"; "runtime")
func f() uintptr {
    pc,_,_,_:=runtime.Caller(0)
    return runtime.FuncForPC(pc).Entry()
}
func g(v *int) int { return *v }
func Inspect() bool {
    x,y:=reflect.ValueOf(f).Pointer(),reflect.ValueOf(g).Pointer()
    a,b:=runtime.FuncForPC(x),runtime.FuncForPC(y)
    if x==y || a==nil || b==nil || a.Name()!="probe.f" || b.Name()!="probe.g" {return false}
    file,line:=a.FileLine(x)
    n:=1
    fn:=func() int{return n}
    c:=runtime.FuncForPC(reflect.ValueOf(fn).Pointer())
    return a.Entry()==x && b.Entry()==y && f()==x && file=="gc.go" && line==3 &&
        c!=nil && c.Name()=="probe.Inspect.func1" && runtime.FuncForPC(0)==nil
}`)
	gcCheck(t, m, "Inspect", 1)
}

func TestRuntimeTypes(t *testing.T) {
	m := gcModule(t, `package probe
import("reflect";"runtime")
func Known() bool {
    a:=reflect.ArrayOf(3,reflect.TypeFor[int]())
    value:=reflect.New(a).Elem()
    value.Index(1).SetInt(7)
    raw:=value.Interface().([3]int)
    r:=reflect.StructOf([]reflect.StructField{{Name:"X",Type:a}})
    s:=reflect.SliceOf(r)
    return raw[1]==7 && s==reflect.TypeFor[[]struct{X [3]int}]() &&
        reflect.MapOf(a,r)==reflect.TypeOf(map[[3]int]struct{X [3]int}{})
}
func Dynamic(n int) bool {
    a:=reflect.ArrayOf(n,reflect.TypeFor[string]())
    t:=reflect.StructOf([]reflect.StructField{{Name:"Items",Type:a}})
    key:=reflect.New(t).Elem()
    key.FieldByName("Items").Index(n-1).SetString("saved")
    data:=reflect.MakeMap(reflect.MapOf(t,reflect.TypeOf(0)))
    data.SetMapIndex(key,reflect.ValueOf(8))
    runtime.GC()
    k:=reflect.ValueOf(key.Interface())
    return data.MapIndex(k).Int()==8 && reflect.ArrayOf(n,reflect.TypeOf(""))==a &&
        reflect.ArrayOf(n+1,reflect.TypeOf(""))!=a
}`)
	gcCheck(t, m, "Known", 1)
	vals, err := m.ExportedFunction("Dynamic").Call(t.Context(), 17)
	if err != nil || len(vals) != 1 || vals[0] != 1 {
		t.Fatalf("dynamic layout: %v, %v", vals, err)
	}
}

func TestRuntimePanicFrames(t *testing.T) {
	m := gcModule(t, `package probe
import ("runtime";"reflect")
type number int
var value int
func (number) Check() {
    if recover()!=12 {panic("indirect recovery")}
    value++
}
func method() {
    fn:=reflect.ValueOf(number(0)).MethodByName("Check").Interface().(func())
    defer fn()
    panic(12)
}
func closure(){
    fn:=reflect.MakeFunc(reflect.TypeOf(func(){}),func([]reflect.Value) []reflect.Value{
        if recover()!=13 {panic("missing recovery")}
        value++
        return nil
    }).Interface().(func())
    defer fn()
    panic(13)
}
func fail() {
    defer func(){
        _,file,line,ok:=runtime.Caller(2)
        if ok && file=="panic.go" && line==41 && recover()==42 {value++}
    }()
//line panic.go:41
    panic(42)
}
func Run() int {method();closure();fail();return value}`)
	gcCheck(t, m, "Run", 3)
}

// Different faults and nested calls in the same dispatch loop share exit
// blocks. Each branch must unwind exactly one frame and leave the next call
// with no pending panic.
func TestSharedFaultExits(t *testing.T) {
	const src = `package probe
func bad() int { panic(17) }
func leaf(i int, next *int, xs []int, n int, v any) int {
    for j := 0; j < 2; j++ {
        if j == 0 { continue }
        switch i {
        case 0: return *next
        case 1: return 1 / n
        case 2: return xs[n]
        case 3: return v.(int)
        case 4: return bad()
        case 5: panic(17)
        }
    }
    return 91
}
func Check(i int) (out int) {
    defer func(){
        p := recover()
        if i < 4 {
            if _,ok := p.(error); ok { out = i + 1 }
        } else if p == 17 { out = i + 1 }
    }()
    return leaf(i, nil, nil, 0, true)
}`
	m := gcModule(t, src)
	f := m.ExportedFunction("Check")
	for _, i := range []uint64{0, 6, 1, 6, 2, 3, 4, 5, 6} {
		want := i + 1
		if i == 6 {
			want = 91
		}
		got, err := f.Call(t.Context(), i)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Fatalf("Check(%d) = %v, %v, want %d", i, got, err, want)
		}
	}
}

func TestRuntimePanicTypes(t *testing.T) {
	const src = `package probe
type T struct{}
func (T) F(){}
type F interface{F()}
type FG interface{F();G()}
func Kind(i int) (s bool) {
    var v any=T{}
    defer func(){
        got:=recover().(error).Error()
        s=got==[]string{
            "interface conversion: interface {} is probe.T, not int",
            "interface conversion: probe.T is not probe.FG: missing method G",
            "value method probe.T.F called using nil *T pointer",
            "runtime error: hash of unhashable type []int",
        }[i]
    }()
    switch i {
    case 0:_=v.(int)
    case 1:_=v.(FG)
    case 2:var p F=(*T)(nil);p.F()
    case 3: _=map[any]bool{}[[]int{}]
    }
    return
}`
	for _, imports := range []string{"", "\nimport _ \"reflect\""} {
		m := gcModule(t, strings.Replace(src, "package probe", "package probe"+imports, 1))
		for i := range 4 {
			values, err := m.ExportedFunction("Kind").Call(t.Context(), uint64(i))
			if err != nil || len(values) != 1 || values[0] != 1 {
				t.Fatalf("Kind(%d) with %q = %v, %v", i, imports, values, err)
			}
		}
	}
}

func TestRuntimeGoexit(t *testing.T) {
	src := []byte(`package main
import "runtime"
var done = make(chan int)
var n int

func exit() {
    defer func() {
        if recover()!=nil { panic("exit recovered") }
        runtime.Gosched()
        n=n*10+2
    }()
    n=1
    runtime.Goexit()
    panic("exit returned")
}
func inner() {
    defer func(){panic(7)}()
    runtime.Goexit()
}
func worker() {
    defer func(){done<-n}()
    defer func(){
        if recover()!=nil { panic("outer exit recovered") }
        n=n*10+4
    }()
    defer func(){
        if recover()!=7 { panic("missing deferred panic") }
        n=n*10+3
    }()
    defer inner()
    exit()
    panic("continued after exit")
}
func main() {
    go worker()
    if <-done!=1234 {panic("wrong sequence")}
    c:=make(chan bool)
    go func() {
        defer func(){c<-recover()==nil}()
        defer runtime.Goexit()
        panic(9)
    }()
    if !<-c {panic("original panic survived exit")}
    go runtime.Goexit()
    runtime.Gosched()
    println("continued")
}`)
	e := go2wasm.New()
	var out bytes.Buffer
	e.Output = &out
	wasm, err := e.Compile("exit.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Run(wasm); err != nil || out.String() != "continued\n" {
		t.Fatalf("Goexit: %v, output %q", err, out.String())
	}

	// A main goroutine can exit during init. Its defers still run, and
	// remaining goroutines can explicitly finish the program.
	out.Reset()
	wasm, err = e.Compile("init.go", []byte(`package main
import ("runtime";"os")
func init(){
    c:=make(chan int,1)
    go func(){ v:=<-c;println(v);os.Exit(0) }()
    defer func(){c<-42}()
    runtime.Goexit()
}
func init(){panic("continued initialization")}
func main(){panic("continued main")}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Run(wasm); err != nil || out.String() != "42\n" {
		t.Fatalf("Goexit in init: %v, output %q", err, out.String())
	}
}

func TestContextAndLog(t *testing.T) {
	const source = `package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log"
	"time"
)

func Fatal() {
	defer fmt.Println("returned")
	log.SetFlags(0)
	log.Fatalf("fatal %d", 7)
}

func main() {
	type key struct{}
	ctx, cancel := context.WithCancelCause(context.WithValue(context.Background(), key{}, 42))
	child, stop := context.WithCancel(ctx)
	defer stop()
	detached := context.WithoutCancel(child)
	done := make(chan error, 1)
	unhook := context.AfterFunc(child, func() { done <- context.Cause(child) })
	never := context.AfterFunc(child, func() { panic("stopped callback") })
	if !never() || never() {
		panic("stop must run once")
	}
	cause := errors.New("aborted")
	cancel(cause)
	<-child.Done()
	fmt.Println(child.Err() == context.Canceled, context.Cause(child) == cause, <-done, unhook())
	fmt.Println(detached.Done() == nil, detached.Err(), context.Cause(detached), detached.Value(key{}))
	timed, release := context.WithTimeoutCause(context.TODO(), time.Second, errors.New("late"))
	defer release()
	deadline, ok := timed.Deadline()
	fmt.Println(ok, time.Until(deadline))
	<-timed.Done()
	fmt.Println(timed.Err(), context.Cause(timed))

	var out bytes.Buffer
	logger := log.New(&out, "test: ", log.Lshortfile|log.Lmsgprefix)
	wrapper := func() { logger.Output(2, "source") }
//line library.go:123
	wrapper()
	log.SetOutput(&out)
	log.SetPrefix("default: ")
	log.SetFlags(0)
	log.Printf("%s=%d", "number", 42)
	defer func() { fmt.Print(out.String()); fmt.Println("recovered", recover()) }()
	log.Panicln("stop")
}`
	const want = "true true aborted false\ntrue <nil> <nil> 42\ntrue 1s\ncontext deadline exceeded late\n" +
		"library.go:123: test: source\ndefault: number=42\ndefault: stop\nrecovered stop\n\n"
	var out bytes.Buffer
	e := go2wasm.New()
	e.Output = &out
	wasm, err := e.Compile("main.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call(t.Context(), wasm, "main"); err != nil || out.String() != want {
		t.Fatalf("context/log: %v, got %q, want %q", err, out.String(), want)
	}
	out.Reset()
	_, err = e.Call(t.Context(), wasm, "Fatal")
	status, ok := err.(interface{ ExitCode() int })
	if !ok || status.ExitCode() != 1 || out.String() != "fatal 7\n" {
		t.Fatalf("log.Fatal: %v, output %q", err, out.String())
	}
}

func TestTraceAnnotations(t *testing.T) {
	const source = `package main

import (
	"context"
	"os"
	"runtime/trace"
	"time"
)

func main() {
	if trace.IsEnabled() || trace.Start(os.Stdout) != nil || trace.Start(os.Stdout) == nil {
		panic("start")
	}
	ctx, task := trace.NewTask(context.Background(), "session")
	trace.WithRegion(ctx, "work", func() {
		finished := make(chan struct{})
		go func() {
			defer close(finished)
			time.Sleep(time.Second)
			trace.Logf(ctx, "worker", "done %d", 7)
		}()
		<-finished
	})
	task.End()
	trace.Stop()
	if trace.IsEnabled() {
		panic("stop")
	}
}`
	e := go2wasm.New()
	var out bytes.Buffer
	e.Output = &out
	wasm, err := e.Compile("main.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call(t.Context(), wasm, "main"); err != nil {
		t.Fatal(err)
	}
	b := out.Bytes()
	if !bytes.HasPrefix(b, []byte("go 1.26 trace\x00\x00\x00")) || b[len(b)-1] != 52 {
		t.Fatalf("bad trace framing: %q", b)
	}
	for _, s := range []string{"session", "work", "worker", "done 7"} {
		if !bytes.Contains(b, []byte(s)) {
			t.Errorf("missing trace string %q", s)
		}
	}
}

func TestFlagAndRand(t *testing.T) {
	const source = `package main

import (
	"flag"
	"fmt"
	"math/rand"
	"os"
)

func main() {
	f := flag.NewFlagSet("test", flag.ContinueOnError)
	seed := f.Int64("seed", 0, "random seed")
	if err := f.Parse([]string{"-seed=42", "tail"}); err != nil {
		panic(err)
	}
	r := rand.New(rand.NewSource(*seed))
	fmt.Println(f.Arg(0), r.Int63(), r.Uint32(), r.Float64())
	os.Setenv("GODEBUG", "randseednop=0")
	rand.Seed(*seed)
	fmt.Println(rand.Uint64() == rand.New(rand.NewSource(*seed)).Uint64())
}`
	const want = "tail 3440579354231278675 283469975 0.604093851558642\ntrue\n"
	var out bytes.Buffer
	e := go2wasm.New()
	e.Output = &out
	wasm, err := e.Compile("main.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call(t.Context(), wasm, "main"); err != nil || out.String() != want {
		t.Fatalf("flag/rand: %v, got %q, want %q", err, out.String(), want)
	}
}

func TestRuntimeDebug(t *testing.T) {
	m := gcModule(t, `package probe
import ("runtime"; "runtime/debug"; "strings"; "time")
func Inspect() bool {
    if !strings.Contains(string(debug.Stack()),"probe.Inspect") { return false }
    stack:=debug.SetMaxStack(1<<16)
    if stack!=256<<10 || debug.SetMaxStack(stack)!=1<<16 {return false}
    limit:=debug.SetMemoryLimit(16<<20)
    if debug.SetMemoryLimit(-1)!=16<<20 || debug.SetMemoryLimit(limit)!=16<<20 {return false}
    rate:=debug.SetGCPercent(-1)
    if rate!=100 ||debug.SetGCPercent(25)!=-1||debug.SetGCPercent(rate)!=25{return false}
    var stats debug.GCStats
    debug.ReadGCStats(&stats)
    n:=stats.NumGC
    time.Sleep(5*time.Millisecond)
    debug.FreeOSMemory()
    debug.ReadGCStats(&stats)
    var mem runtime.MemStats
    runtime.ReadMemStats(&mem)
    return stats.NumGC>n && stats.NumGC==int64(mem.NumGC) && stats.LastGC.Equal(time.Now())
}
func Parse() bool {
    b,err:=debug.ParseBuildInfo("path\texample/app\nmod\texample/app\tv1.0.0\n")
    return err==nil && b.Path=="example/app" && b.Main.Version=="v1.0.0"
}
func Progress() bool {
    ch:=make(chan bool)
    go func(){ for { runtime.GC() } }()
    go func(){ ch<-true }()
    return <-ch
}`)
	gcCheck(t, m, "Inspect", 1)
	gcCheck(t, m, "Parse", 1)
	gcCheck(t, m, "Progress", 1)
}

func TestBoundsDiagnostics(t *testing.T) {
	m := gcModule(t, `package probe
func fault(i int, n uint64, a []byte) (text string) {
    defer func(){ text=recover().(error).Error() }()
    switch i {
    case 0: _=a[n]
    case 1: _=a[:int64(n)]
    case 2: _=a[0:0:n]
    case 3: _=make([]int,int(n),1)
    }
    return
}
func Ranges() bool {
    a:=make([]byte,1,3)
    var p *[4]int
    k:=0
    for range (*p) { k++ }
    return k==4 &&
        fault(0,^uint64(0),a)=="runtime error: index out of range [18446744073709551615] with length 1" &&
        fault(1,^uint64(0),a)=="runtime error: slice bounds out of range [:-1]" &&
        fault(2,1<<32,a)=="runtime error: slice bounds out of range [::4294967296] with capacity 3" &&
        fault(3,2,a)=="runtime error: makeslice: cap out of range"
}`)
	gcCheck(t, m, "Ranges", 1)
}

// Last-use analysis must transfer roots across direct calls, Phi copies
// and deferred cleanup without making weak registrations into strong roots.
func TestRuntimeRootLifetimes(t *testing.T) {
	m := gcModule(t, `package probe
import ("runtime"; "unsafe")
type data struct { value int; pad [24]byte }
var sum int
func object(n int) *data {
    p:=&data{value:n}
    extra:=n+1
    runtime.SetFinalizer(p,func(x *data) (int64,[2]int){
        sum+=x.value+extra
        return 8,[2]int{1,2}
    })
    return p
}
func lifetime(p *data, retain bool) bool {
    var q *data
    if retain {q=p}
    runtime.GC()
    if q==nil {return sum==11}
    if sum!=0 || q.value!=5 {return false}
    runtime.GC()
    return sum==11
}
func Observe() bool {
    sum=0
    if !lifetime(object(5),true) {return false}
    sum=0
    return lifetime(object(5),false)
}
func duringDefer(p *data) (ok bool) {
    defer func(){
        runtime.GC()
        ok=recover()!=nil && sum==9
    }()
    runtime.GC()
    if sum!=0 || p.value!=4 {return false}
    panic("unwind")
}
func Unwind() bool {sum=0;return duringDefer(object(4))}
//go:uintptrescapes
func inside(p uintptr) bool {
    // GC yields in a goroutine. Let pending finalizers run after it resumes.
    runtime.GC()
    runtime.Gosched()
    return sum==0
}
func Resume() bool {
    done:=make(chan bool)
    go func(){done<-Escape()}()
    return <-done
}
func Escape() bool {
    sum=0
    if !inside(uintptr(unsafe.Pointer(object(6)))) {return false}
    runtime.GC()
    runtime.Gosched()
    return sum==13
}
func Backing(n int) bool {
    sum=0
    s:=make([]byte,n)
    s[0]=7
    p:=unsafe.SliceData(s)
    runtime.SetFinalizer(p,func(x *byte){sum=int(*x)})
    runtime.GC()
    if sum!=0 || *p!=7 {return false}
    runtime.GC()
    return sum==7
}
func Rehash() bool {
    sum=0
    for i:=0;i<540;i++ {
        p:=new(data)
        runtime.SetFinalizer(p,func(*data){sum++})
        if i%3==0 {runtime.SetFinalizer(p,nil)}
    }
    runtime.GC()
    return sum==360
}`)
	for _, name := range []string{"Observe", "Unwind", "Escape", "Resume", "Rehash"} {
		gcCheck(t, m, name, 1)
	}
	got, err := m.ExportedFunction("Backing").Call(t.Context(), 100)
	if err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("dynamic backing array: %v, %v", got, err)
	}
}

func TestRuntimeRecursiveFrames(t *testing.T) {
	m := gcModule(t, `package probe
import ("runtime"; "runtime/debug")
type node struct { next *node; n int }
func descend(n int,tail *node) int {
    if n>0 {
        x:=&node{tail,n}
        return descend(n-1,x)+x.n
    }
    runtime.GC()
    total:=0
    for ;tail!=nil;tail=tail.next {total+=tail.n}
    return total
}
func Check() bool {
    var m runtime.MemStats
    runtime.ReadMemStats(&m)
    old:=debug.SetMaxStack(128<<10)
    debug.SetMaxStack(old)
    return m.StackSys==uint64(old) && old>256<<10 && descend(400,nil)==400*401
}`)
	gcCheck(t, m, "Check", 1)
}

// Values used after a retry, including the operands of a blocking operation,
// must survive even when adjacent temporaries have no continuation slot.
func TestRuntimeSuspendedLocals(t *testing.T) {
	m := gcModule(t, `package main
import "runtime"
func pair(i int) (int64, float64) { return int64(i)<<36, float64(i)+0.5 }
func Check() (ok bool) {
    c:=make(chan int)
    defer func(){ ok=ok && <-c==99 }()
    go func(){
        for i:=1;i<=6;i++ { runtime.GC(); c<-i }
        c<-99
    }()
    a,b:=1,2
    for i:=1;i<=6;i++ {
        x,y:=pair((a+b)*i)
        item:=&[2]int{a,b}
        v,open:=<-c
        if !open || v!=i || x!=int64(3*v)<<36 || y!=float64(3*v)+0.5 { return false }
        if item[0]!=a || item[1]!=b {return false}
        a,b=b,a
    }
    return a==1 && b==2
}`)
	gcCheck(t, m, "Check", 1)
}

func TestRuntimeAllocationProfile(t *testing.T) {
	m := gcModule(t, `package main
import "runtime"
var root *[193]byte
func makeBuffer(){root=new([193]byte)}
func usage() (int64,int64,bool) {
    n,ok:=runtime.MemProfile(nil,true)
    if ok || n==0 {return 0,0,false}
    records:=make([]runtime.MemProfileRecord,n+8)
    n,ok=runtime.MemProfile(records,true)
    if !ok {return 0,0,false}
    for _,r:=range records[:n] {
        frames:=runtime.CallersFrames(r.Stack())
        frame,_:=frames.Next()
        if frame.Function=="main.makeBuffer" {
            return r.InUseBytes(),r.InUseObjects(),r.AllocObjects==1
        }
    }
    return 0,0,false
}
func Profile() bool {
    runtime.MemProfileRate=1
    makeBuffer()
    runtime.GC()
    runtime.MemProfileRate=0
    b,o,ok:=usage()
    if !ok || b!=193 || o!=1 {return false}
    root=nil
    runtime.GC()
    b,o,ok=usage()
    return ok && b==0 && o==0
}
func main(){}`)
	gcCheck(t, m, "Profile", 1)
}

func TestPortableCodecs(t *testing.T) {
	m := gcModule(t, `package main
import("encoding/json"; "encoding/xml"; "reflect")
type Item[T any] struct { Title string; Contents []T }
func Raw() bool {
    var x struct{ Body json.RawMessage }
    if json.Unmarshal([]byte("{\"Body\":[1,2]}"),&x)!=nil { return false }
    b,err:=json.Marshal(x)
    return err==nil && string(x.Body)=="[1,2]" && string(b)=="{\"Body\":[1,2]}"
}
func RoundTrip() bool {
    item:=Item[int]{"one & two",[]int{-1,2,5}}
    b,err:=json.Marshal(item)
    if err!=nil {return false}
    var x Item[int]
    if json.Unmarshal(b,&x)!=nil || !reflect.DeepEqual(x,item) {return false}
    b,err=xml.Marshal(x)
    var y Item[int]
    return err==nil && xml.Unmarshal(b,&y)==nil && reflect.DeepEqual(item,y)
}
func Bounds() bool {
    var b []byte
    v:=reflect.ValueOf(&b).Elem()
    v.SetBytes([]byte{1,2,3})
    v.SetLen(1)
    v.Grow(32)
    if len(b)!=1 || cap(b)<33 || b[:3][2]!=3 {return false}
    n,ok:=reflect.TypeAssert[int8](reflect.ValueOf(int8(-33)))
    return ok && n==-33 && reflect.TypeOf(n).OverflowInt(128) &&
         !reflect.TypeOf(n).OverflowInt(-128) && reflect.TypeOf(uint16(0)).OverflowUint(1<<16) &&
         reflect.TypeOf(float32(0)).OverflowFloat(1e100)
}
func main(){}`)
	gcCheck(t, m, "RoundTrip", 1)
	gcCheck(t, m, "Raw", 1)
	gcCheck(t, m, "Bounds", 1)
}

func TestPortableProcessAndProfile(t *testing.T) {
	m := gcModule(t, `package main
import("bytes";"context";"errors";"os";"os/exec";"runtime";"runtime/pprof";"strings")
func Commands() bool {
    if err:=exec.Command("missing").Run(); !errors.Is(err,exec.ErrNotFound){return false}
    if os.WriteFile("/tmp/tool",[]byte("data"),0755)!=nil || os.Setenv("PATH","/tmp")!=nil {return false}
    cmd:=exec.Command("tool","argument")
    if cmd.Path!="/tmp/tool" || !errors.Is(cmd.Run(),errors.ErrUnsupported){return false}
    ctx,cancel:=context.WithCancel(context.Background())
    cancel()
    return errors.Is(exec.CommandContext(ctx,"tool").Run(),context.Canceled)
}
func Truncated() bool {
    var buf [2048]byte
    var trace string
    for size:=len(buf);size>=0;size-- {
        if size<len(buf) {buf[size]=0xff}
        n:=runtime.Stack(buf[:size],false)
        if size==len(buf) {
            trace=string(buf[:n])
            if n==size || !strings.HasPrefix(trace,"goroutine 1 [running]:\n") ||
               !strings.Contains(trace,"main.Truncated()\n\t") || !strings.HasSuffix(trace," +0x0\n") {return false}
            size=n
        } else if n!=size || buf[n]!=0xff || string(buf[:n])!=trace[:n] {return false}
    }
    return true
}
func Stack() bool {
    p:=pprof.Lookup("goroutine")
    var b bytes.Buffer
    if p==nil || p.Count()!=1 || p.WriteTo(&b,2)!=nil {return false}
    return strings.Contains(b.String(),"main.Stack") && errors.Is(p.WriteTo(&b,0),errors.ErrUnsupported)
}
func main(){}`)
	gcCheck(t, m, "Commands", 1)
	gcCheck(t, m, "Stack", 1)
	gcCheck(t, m, "Truncated", 1)
}

func TestPrintWideConstants(t *testing.T) {
	e := go2wasm.New()
	var out bytes.Buffer
	e.Output = &out
	m, err := e.Compile("print.go", []byte(`package main
func main(){const wide=1<<32-1; println(wide,-1<<63,1<<64-1)}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(m); err != nil || out.String() != "4294967295 -9223372036854775808 18446744073709551615\n" {
		t.Fatalf("got %q, %v", out.String(), err)
	}
	for _, src := range []string{
		"var tooWide int = 1<<32; func main(){}",
		"func println(i int){}; func main(){println(1<<32)}",
		"func main(){print(1<<64)}",
	} {
		if _, err := e.Compile("bad.go", []byte("package main; "+src)); err == nil {
			t.Errorf("accepted %s", src)
		}
	}
}

func TestMountedGOROOT(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("GOROOT mounts require a native host")
	}
	dir := t.TempDir()
	root := filepath.Join(dir, "sdk")
	if err := os.MkdirAll(filepath.Join(root, "src"), 0755); err != nil {
		t.Fatal(err)
	}
	// Exercise a directory listing larger than the guest's first buffer.
	for i := range 80 {
		if err := os.WriteFile(filepath.Join(root, "src", fmt.Sprintf("sample-%02d", i)), []byte("abcde"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "outside"), []byte("private"), 0644); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink("../outside", filepath.Join(root, "escape")); err != nil {
			t.Fatal(err)
		}
	}
	const source = `package probe
import ("runtime"; "os"; "io"; "io/fs")
func Check() int {
	root:=runtime.GOROOT()
	if root!="/goroot" { return 1 }
	if _,err:=os.ReadFile(root+"/escape");err==nil { return 2 }
	if err:=os.Chdir(root+"/src");err!=nil { return 3 }
	dir,err:=os.Open(".")
	if err!=nil { return 4 }
	names,err:=dir.Readdirnames(2)
	if err!=nil || len(names)!=2 || names[0]!="sample-00" || names[1]!="sample-01" { return 5 }
	rest,err:=dir.ReadDir(-1)
	if err!=nil || len(rest)!=78 || rest[77].Name()!="sample-79" { return 6 }
	info,err:=rest[77].Info()
	if err!=nil || info.IsDir() || info.Size()!=5 || info.ModTime().IsZero() {return 7}
	name:="sample-79"
	f,err:=os.Open(name)
	if err!=nil {return 8}
	fi,err:=f.Stat()
	if err!=nil || !os.SameFile(fi,info) {return 9}
	if off,err:=f.Seek(-2,io.SeekEnd);err!=nil || off!=3 { return 10 }
	b:=make([]byte,3)
	if n,err:=f.Read(b);n!=2 || err!=nil || string(b[:2])!="de" {return 11}
	if n,err:=f.ReadAt(b,1);n!=3 || err!=nil || string(b)!="bcd" {return 12}
	if !os.IsPermission(f.Chmod(0600)) || !os.IsPermission(os.WriteFile(name,nil,0600)) ||
	   !os.IsPermission(os.MkdirAll("new",0700)) || !os.IsPermission(os.RemoveAll(root)) ||
	   !os.IsPermission(os.Rename(name,"/tmp/x")) {return 13}
	if os.WriteFile("/tmp/x",b,0600)!=nil || !os.IsPermission(os.Rename("/tmp/x",name)) {return 14}
	data,err:=fs.ReadFile(os.DirFS(root),"src/"+name)
	if err!=nil || string(data)!="abcde" {return 15}
	return 0
}`
	e := go2wasm.New()
	e.GOROOT = root
	code, err := e.Compile("probe.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(code, []byte(root)) {
		t.Fatal("host path embedded in module")
	}
	if _, err := go2wasm.New().Call(t.Context(), code, "Check"); err == nil {
		t.Fatal("mounted module ran without an explicit GOROOT")
	}
	got, err := e.Call(t.Context(), code, "Check")
	if err != nil || len(got) != 1 || got[0] != 0 {
		t.Fatalf("mounted GOROOT: %v, %v", got, err)
	}
	plain := go2wasm.New()
	code, err = plain.Compile("plain.go", []byte(`package main
import ("runtime";"os")
func main() {
	if runtime.GOROOT()!="" || os.Mkdir("/goroot",0700)!=nil { panic("implicit mount") }
}`))
	if err != nil {
		t.Fatal(err)
	}
	if err = plain.Run(code); err != nil {
		t.Fatal(err)
	}
}

func TestJavaScriptBridge(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("the Web SDK tests JavaScript access in the execution Worker")
	}
	const src = `package main
import ("math";"os";"runtime";"syscall/js")
var function=js.Global().Get("Function")
var relay=function.New("f","x","return f.call({base: 11},x)")
func throws(f func())(ok bool){
	defer func(){if x:=recover();x!=nil{_,ok=x.(js.Error)}}()
	f()
	return
}
func Nested() int{
	if !js.Global().Get("visits").IsUndefined(){return -1}
	js.Global().Set("visits",1)
	inner:=js.FuncOf(func(this js.Value,args []js.Value)any{
		runtime.GC()
		return this.Get("base").Int()+args[0].Int()
	})
	out:=make(chan int,1)
	outer:=js.FuncOf(func(_ js.Value,args []js.Value)any{
		n:=relay.Invoke(inner,args[0]).Int()
		out<-n
		return n
	})
	runtime.GC()
	x:=outer.Invoke(10).Int()
	inner.Release()
	outer.Release()
	if !throws(func(){outer.Invoke(7)}){return -2}
	return x+<-out
}
var saved [2]js.Value
func Retain() bool {
	obj:=js.Global().Get("Object")
	saved[0]=obj.New()
	saved[0].Set("n",33)
	values:=[]js.Value{obj.New(),js.ValueOf("saved")}
	values[0].Set("other",saved[0])
	gc:=js.FuncOf(func(js.Value,[]js.Value)any{runtime.GC();return nil})
	defer gc.Release()
	getter:=function.New("gc","return {get f(){gc();return function(x){return x.n}}}").Invoke(gc)
	if getter.Call("f",map[string]any{"n":42}).Int()!=42{return false}
	var caught js.Error
	func(){
		defer func(){caught=recover().(js.Error)}()
		function.New("throw new Error('kept')").Invoke()
	}()
	for n:=0;n<8;n++ {
		for i:=0;i<128;i++ { saved[1]=js.ValueOf(i+128*n) }
		runtime.GC()
	}
	return values[0].Get("other").Equal(saved[0]) && saved[0].Get("n").Int()==33 &&
		values[1].String()=="saved" && saved[1].Int()==1023 && caught.Get("message").String()=="kept"
}
func Values() bool{
	echo:=function.New("x","return x")
	v:=echo.Invoke(map[string]any{"s":"\ufeffhello 水","b":true})
	if v.Get("s").String()!="\ufeffhello 水"||!v.Get("b").Bool()||!v.Truthy(){return false}
	v.Delete("b")
	v.Set("a",[]any{1,2,nil})
	a:=v.Get("a")
	a.SetIndex(1,42)
	if !v.Get("b").IsUndefined() || a.Length()!=3 || !a.Index(1).Equal(js.ValueOf(42)) || !a.Index(2).IsNull(){return false}
	if !echo.Invoke(math.NaN()).IsNaN()||!math.Signbit(echo.Invoke(math.Copysign(0,-1)).Float()){return false}
	ctor:=js.Global().Get("Uint8ClampedArray")
	dst:=ctor.New(6)
	if !dst.InstanceOf(ctor)||js.CopyBytesToJS(dst.Call("subarray",1,4),[]byte{1,13,211,4})!=3{return false}
	var data [6]byte
	if js.CopyBytesToGo(data[:],dst)!=6||data!=[6]byte{0,1,13,211}{return false}
	return throws(func(){js.Global().Get("JSON").Call("parse","?")})&&
		throws(func(){function.New("throw new Error('bad')").Invoke()})
}
func Exit(){
	cb:=js.FuncOf(func(js.Value,[]js.Value)any {os.Exit(37);return nil})
	function.New("cb","try {cb()} catch (e) {}").Invoke(cb)
	panic("exit returned")
}
func Spin(){function.New("for (;;) {}").Invoke()}
func main(){}`
	e := go2wasm.New()
	code, err := e.Compile("bridge.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	// A saved module gets a fresh JS realm for each standalone call.
	for _, test := range []struct {
		name string
		want uint64
	}{{"Nested", 42}, {"Nested", 42}, {"Values", 1}, {"Retain", 1}} {
		v, err := e.Call(t.Context(), code, test.name)
		if err != nil || len(v) != 1 || v[0] != test.want {
			t.Fatalf("%s: got %v, %v", test.name, v, err)
		}
	}
	var exit interface{ ExitCode() int }
	if _, err = e.Call(t.Context(), code, "Exit"); !errors.As(err, &exit) || exit.ExitCode() != 37 {
		t.Fatalf("callback exit: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err = e.Call(ctx, code, "Spin"); err == nil || ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("JS cancellation: %v (%v)", err, ctx.Err())
	}
}

func TestRandomService(t *testing.T) {
	const src = `package sample
import ("bytes"; "crypto/rand"; "math/big")
var token = rand.Text()
func Check() bool {
	if len(token) < 26 || token == rand.Text() { return false }
	if n,err:=rand.Read(nil); n!=0 || err!=nil {return false}
	b:=make([]byte,65536+32)
	if n,err:=rand.Reader.Read(b); n!=len(b) || err!=nil || bytes.Equal(b[65536:],make([]byte,32)){return false}
	v,err:=rand.Int(bytes.NewReader([]byte{7}),big.NewInt(13))
	if err!=nil || v.Int64()!=7 {return false}
	rand.Reader = bytes.NewReader([]byte{4,2})
	n,err:=rand.Read(b[:2])
	return n==2 && err==nil && b[0]==4 && b[1]==2
}
func FailedReader() {
	defer func(){ recover() }()
	rand.Reader = bytes.NewReader(nil)
	rand.Read(make([]byte,1))
}`
	ctx := t.Context()
	e := go2wasm.New()
	code, err := e.Compile("random.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	rt := wazero.NewRuntime(ctx)
	defer rt.Close(ctx)
	m, err := rt.CompileModule(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	if imports := m.ImportedFunctions(); len(imports) != 1 {
		t.Fatalf("want one entropy service, got %d imports", len(imports))
	} else if mod, name, _ := imports[0].Import(); mod != "go2wasm.random" || name != "fill" {
		t.Fatalf("unexpected import %s.%s", mod, name)
	}
	if _, err := rt.InstantiateModule(ctx, m, wazero.NewModuleConfig()); err == nil {
		t.Fatal("loaded without an entropy provider")
	}
	if got, err := e.Call(ctx, code, "Check"); err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("crypto/rand: %v, %v", got, err)
	}
	if _, err := e.Call(ctx, code, "FailedReader"); err == nil {
		t.Fatal("recovered a failed random read")
	}
	randomHost, err := e.CompileHost(map[string][]byte{"random.go": []byte(src)})
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.NewHost(ctx, randomHost)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(ctx)
	if got, err := h.Call(ctx, "Check"); err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("host crypto/rand: %v, %v", got, err)
	}
	// cipher also provides random-nonce GCM. Merely importing it must
	// leave unrelated modules free of the entropy service.
	host, err := e.CompileHost(map[string][]byte{"host.go": []byte(`package host
import _ "crypto/cipher"
func Value() int { return 1 }`)})
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(host, []byte("go2wasm.random")) {
		t.Fatal("host imported unused entropy service")
	}
	if _, err := e.CompileGuest(map[string][]byte{"random.go": []byte(src)}, randomHost); err == nil || !strings.Contains(err.Error(), "standalone or host") {
		t.Fatalf("unexpected guest result: %v", err)
	}
}

func TestCombinedServices(t *testing.T) {
	if runtime.GOOS == "js" {
		t.Skip("native host services")
	}
	e := go2wasm.New()
	host, err := e.CompileHost(map[string][]byte{"host.go": []byte(`package host
import ("syscall/js"; "crypto/rand")
var token = rand.Text()
var size = js.Global().Get("Number").Invoke(len(token)).Int()
func Size() int {
    if token == rand.Text() { return -1 }
    return size
}`)})
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.NewHost(t.Context(), host)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(t.Context())
	if got, err := h.Call(t.Context(), "Size"); err != nil || len(got) != 1 || got[0] != 26 {
		t.Fatalf("combined host imports: %v, %v", got, err)
	}

	e.GOROOT = t.TempDir()
	code, err := e.Compile("services.go", []byte(`package main
import ("syscall/js";"runtime";"os";"crypto/rand")
var token = rand.Text()
func Read() int {
	if len(token)<26 {panic("entropy")}
	b,err:=os.ReadFile(runtime.GOROOT()+"/number")
	if err!=nil{panic(err)}
	return js.Global().Get("Number").Invoke(string(b)).Int()
}
func main(){}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{12, 42} {
		e.GOROOT = t.TempDir()
		if err := os.WriteFile(filepath.Join(e.GOROOT, "number"), []byte(strconv.Itoa(n)), 0600); err != nil {
			t.Fatal(err)
		}
		got, err := e.Call(t.Context(), code, "Read")
		if err != nil || len(got) != 1 || int(got[0]) != n {
			t.Fatalf("got %v, %v, want %d", got, err, n)
		}
	}
}

func TestBorrowedHeaders(t *testing.T) {
	m := gcModule(t, `package test

type buffer struct { data []int; elem any }
func reset(b *buffer) { b.data = b.data[:0] }
func resetAddr(p *[]int) { *p = (*p)[:0] }
func selectValue(b *buffer) int {
    switch x:=b.elem.(type){
    case string: return len(x)
    case int: return x
    }
    return -1
}
func replace(b *buffer) { b.elem = "replacement" }
func Check() bool {
    b:=buffer{[]int{1,2,3},7}
    initial:=b.data
    reset(&b)
    if len(b.data)!=0 || cap(b.data)!=3 || len(initial)!=3 {return false}
    b.data=append(b.data,8)
    if initial[0]!=8 {return false}
    resetAddr(&b.data)
    if len(b.data)!=0 || cap(b.data)!=3 {return false}
    b.data=nil
    reset(&b)
    if b.data!=nil || selectValue(&b)!=7 {return false}
    before:=b.elem
    replace(&b)
    return before.(int)==7 && selectValue(&b)==11
}
func Panic() (ok bool) {
    defer func(){ok=recover()!=nil}()
    reset(nil)
    return false
}`)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "Panic", 1)
}

func TestScalarStructLocals(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"
type point struct { x int8; y float64; n int64 }
type ref struct { data []int }
func wrap(s []int) ref { return ref{s} }
func addr(p *point) *int8 { return &p.x }
func run(i int) int64 {
    var p point
    if i%2==0 {p.x=int8(i)}
    p.y=float64(i)+0.5
    p.n=int64(i)<<36
    return p.n+int64(p.x)+int64(p.y)
}
func Check() bool {
    a:=wrap(nil)
    if a.data!=nil {return false}
    v:=[]int{1,2}
    r:=wrap(v)
    v=v[:1]
    var p point
    *addr(&p)=7
    if len(r.data)!=2 || p.x!=7{return false}
    var before,after runtime.MemStats
    runtime.ReadMemStats(&before)
    for i:=0;i<256;i++{
        var q point
        if i&1==0 { q.x=int8(i) }
        if run(i)!=int64(i)<<36+int64(q.x)+int64(i) || i&1!=0 && q.x!=0 {return false}
    }
    runtime.ReadMemStats(&after)
    return after.Mallocs==before.Mallocs
}`)
	gcCheck(t, m, "Check", 1)
}

func TestStructSnapshots(t *testing.T) {
	m := gcModule(t, `package example
import "runtime"
type box struct { data any }
type pair struct { a, b int32 }
func wrap(v any) box { return box{v} }
func (b box) read() any { return b.data }
func (b box) write(v int32) box { b.data=v; return b }
func addr(b box) *any { return &b.data }
func initPair(i int32) pair { return pair{i,i+1} }
func snapshots(p *pair) pair {
    old := *p
    p.b = 7
    return old
}
func Check() bool {
    v:=int32(42)
    b:=wrap(&v)
    p:=addr(b)
    *p=nil
    next:=b.write(9)
    a:=initPair(2)
    first:=snapshots(&a)
    runtime.GC()
    return *b.read().(*int32)==42 && next.read().(int32)==9 && *p==nil &&
            wrap(nil).read()==nil && a.b==7 && first.a==2 && first.b==3
}`)
	gcCheck(t, m, "Check", 1)
}

func TestNonEscapingHeaders(t *testing.T) {
	m := gcModule(t, `package example
import "runtime"
type cell struct{ value any }
func (c cell) Value() any {return c.value}
func (c cell) Escape() *any {return &c.value}
type buffer struct{ s []int }
func position(v int) int { return v-1 }
func index(v int) int {return position(v)}
func reset(b *buffer) int { b.s=[]int{99}; return 0 }
func alias(b *buffer) int { return reset(b) }
func recursive(n int,b *buffer) int { if n>0 {return recursive(n-1,b)}; return reset(b) }
func NoCopies() bool {
    c:=cell{42}
    b:=buffer{[]int{44}}
    var before,after runtime.MemStats
    runtime.ReadMemStats(&before)
    for i:=0;i<128;i++ {
        if c.Value().(int)!=42 || b.s[index(1)]!=44 {return false}
    }
    runtime.ReadMemStats(&after)
    return after.Mallocs-before.Mallocs<16
}
func Check() bool {
    n:=42
    c:=cell{&n}
    old:=c.Value()
    *c.Escape()=nil
    if c.Value()==nil {return false}
    c.value=nil
    runtime.GC()
    if *old.(*int)!=42 {return false}
    b:=buffer{make([]int,1,4)}
    b.s[0]=7
    b.s=append(b.s,index(10))
    if b.s[index(1)]!=7 || b.s[index(2)]!=9 {return false}
    saved:=b.s
    if b.s[alias(&b)]!=7 || b.s[0]!=99 {return false}
    b.s=saved
    b.s=append(b.s,alias(&b))
    if len(b.s)!=3 || b.s[0]!=7 || b.s[1]!=9 || b.s[2]!=0 {return false}
    if b.s[recursive(3,&b)]!=7 || b.s[0]!=99 {return false}
    return true
}`)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "NoCopies", 1)
}

func TestPrivateCellsAndConfinedArguments(t *testing.T) {
	m := gcModule(t, `package example
import "runtime"

type pair struct { x, y int }
func add(p *int, n int){ *p += n }
func change(p *pair) { add(&p.y, p.x+1) }
func update(x, y *int) int { *x = 41; *y++; return *x }
func NoAlloc() bool {
    var stats runtime.MemStats
    runtime.ReadMemStats(&stats)
    before:=stats.Mallocs
    for i:=0;i<256;i++ {
        p:=pair{x:i}
        change(&p)
        if p.y!=i+1 {return false}
        var a [2]int
        add(&a[1], i)
        if a[0]!=0 || a[1]!=i {return false}
        if update(&a[0], &a[0])!=42 {return false}
    }
    runtime.ReadMemStats(&stats)
    return stats.Mallocs==before
}
func save(p *pair) *int { return &p.y }
func leaked(n int) *int { p:=pair{y:n}; return save(&p) }
func sub(a []byte) []byte {return a[1:]}
func retained(n byte) []byte {var a [4]byte;a[1]=n;return sub(a[:])}
var saved *int
func put(a *int) { saved=a }
func capture() { i:=21; put(&i) }
func escape() bool {
    a:=leaked(11); b:=leaked(17); c:=retained(5); d:=retained(12)
    capture()
    runtime.GC()
    return *a==11 && *b==17 && *saved==21 && c[0]==5 && d[0]==12
}
func pause(ch chan int) { <-ch; runtime.GC() }
func delayed(ch chan int, p *int) (out *int) {
    defer pause(ch)
    return p
}
func Check() bool {
    ch:=make(chan int)
    go func(){runtime.GC();ch<-1}()
    n:=42
    return *delayed(ch,&n)==42 && escape()
}
`)
	gcCheck(t, m, "NoAlloc", 1)
	gcCheck(t, m, "Check", 1)
}

func TestRawAddressCellsDoNotPinObjects(t *testing.T) {
	m := gcModule(t, `package example
import ("runtime";"unsafe")
type address uintptr
func ref() address {
    b:=new([200000]byte)
    return address(uintptr(unsafe.Pointer(&b[0])))
}
func verify(q *address) bool {return *q!=0}
var hold []byte
func Check() bool {
    var cell struct { list [1]address }
    cell.list[0]=ref()
    for i:=0;i<70;i++ {hold=make([]byte,40000)}
    var m runtime.MemStats
    runtime.ReadMemStats(&m)
    return verify(&cell.list[0]) && m.NumGC>0 && m.HeapAlloc<200000
}`)
	gcCheck(t, m, "Check", 1)
}

func TestNonEscapingSliceArguments(t *testing.T) {
	m := gcModule(t, `package example
import "runtime"

func sum(nums ...int) int {
    total:=0
    for _,n:=range nums{total+=n}
    return total
}
func forward(nums ...int) int {return sum(nums...)}
func read(args ...any) int {return args[0].(int) + args[1].(int)}
func NoAlloc() bool {
    var stats runtime.MemStats
    runtime.ReadMemStats(&stats)
    before:=stats.Mallocs
    for i:=0;i<256;i++ {
        if forward(i,i+1,i+2)!=3*i+3 || sum([]int{1,2,3}...)!=6 || read(20,22)!=42 {return false}
    }
    runtime.ReadMemStats(&stats)
    return stats.Mallocs==before
}
// The three variadic calls share one 20-byte temporary per frame.
// Reserving roots for the stack addresses would add 24 bytes per frame.
func nested(n int) int {
    if n == 0 {return 0}
    return sum(1,2)+nested(n-1)+sum(3,4)+sum(5,6)
}
func Deep() int { return nested(128) }
func checkPtrs(s ...*int) *int {
    runtime.GC()
    if sum(1,2,3)!=6 || *s[1]!=12 {return nil}
    return s[0]
}
func newInt(n int)*int{return &n}
func slice(s ...int) []int {return s}
func retain(s ...int) []int {return slice(s...)}
func addr(s ...int) *int {return &s[1]}
func recursive(n int,s ...int) []int {if n>0{return recursive(n-1,s...)};return s}
func wait(ch chan int, args ...*int) int {
    <-ch
    runtime.GC()
    return *args[1]
}
func Suspended() bool {
    ch:=make(chan int)
    go func(){runtime.GC();ch<-1}()
    return wait(ch,newInt(4),newInt(8))==8
}
func Check() bool {
    p:=checkPtrs(newInt(9),newInt(12))
    a:=retain(1,2)
    b:=addr(3,4)
    c:=recursive(2,5,6)
    runtime.GC()
    return sum(8,9)==17 && *p==9 && a[0]==1 && *b==4 && c[1]==6
}
`)
	gcCheck(t, m, "NoAlloc", 1)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "Suspended", 1)
	if !m.Memory().WriteUint32Le(memrt.ShadowLimit, 4096) {
		t.Fatal("cannot constrain shadow stack")
	}
	for range 3 {
		gcCheck(t, m, "Deep", 128*21)
	}
}

func TestSingleAppend(t *testing.T) {
	m := gcModule(t, `package test
import "runtime"

type pair struct { a, b *int }
var list []int
var edits int
func destination() []int {return list}
func replace() int {
    edits++
    list=[]int{12}
    runtime.GC()
    return 7
}
func Check() bool {
    list=make([]int,1,2)
    list[0]=5
    saved:=list[:2]
    list=append(destination(),replace())
    if edits!=1 || len(list)!=2 || list[0]!=5 || list[1]!=7 || saved[1]!=7{return false}
    list=append(list[:1],list[1])
    if list[1]!=7{return false}
    var p []pair
    var boxed []any
    for i:=0;i<1024;i++{
        a:=new(int)
        *a=i
        p=append(p,pair{a,a})
        boxed=append(boxed,a)
    }
    runtime.GC()
    for i,x:=range p {
        if *x.a!=i || x.a!=x.b || x.a!=boxed[i].(*int){return false}
    }
    return true
}
`)
	gcCheck(t, m, "Check", 1)
}

func TestAppendTemporaries(t *testing.T) {
	m := gcModule(t, `package test
 import "runtime"
 type buffer []byte
 func(b *buffer) put(x int) { *b=append(*b,byte(x),byte(x+1)) }
 func mutate(b *buffer) byte { *b=buffer{99};runtime.GC();return 7 }
 func Check() bool {
    var b buffer
    for i:=0;i<100;i++ { b.put(i) }
    for i:=0;i<100;i++ { if b[2*i]!=byte(i)||b[2*i+1]!=byte(i+1){return false} }
    saved:=b
    b=append(b,mutate(&b))
    if len(b)!=201||b[0]!=0||b[200]!=7||len(saved)!=200 {return false}
    b=append(b[:1],b[:3]...)
    if len(b)!=4||b[1]!=0||b[2]!=1||b[3]!=1 {return false}
    var refs []any
    for i:=0;i<30;i++ {v:=i;refs=append(refs,&v)}
    runtime.GC()
    for i,v:=range refs {if *v.(*int)!=i{return false}}
    return true
 }`)
	gcCheck(t, m, "Check", 1)
}

func TestBorrowedByteConversions(t *testing.T) {
	m := gcModule(t, `package main
import ("runtime"; "bytes")
func sum(s string) int {
    total:=0
    for _,v:=range []byte(s) { total+=int(v) }
    return total
}
func Check() bool {
    b:=[]byte("Go")
    c:=[]byte("Go")
    table:=map[string]int{"Go": 7}
    var m runtime.MemStats
    runtime.ReadMemStats(&m)
    before:=m.Mallocs
    for i:=0;i<20;i++ {
        if !bytes.Equal(b,c) || string(b)!="Go" || table[string(b)]!=7 ||
           sum("Go")!=182 || len(string(b))!=2 || []byte("Go")[0]!='G' {return false}
        runtime.KeepAlive(b)
        runtime.KeepAlive(float64(i))
    }
    runtime.ReadMemStats(&m)
    return before==m.Mallocs
}
func mutate(b []byte)string{b[0]='X';return "Go"}
func Snapshots() bool {
    b:=[]byte("Go")
    m:=map[string]int{}
    m[string(b)]=1
    saved:=string(b)+""
    if string(b)!=mutate(b) || m["Go"]!=1 || saved!="Go" {return false}
    runtime.GC()
    s:=string(b)
    c:=[]byte(s)
    c[0]='Y'
    empty:=[]byte("")
    return s=="Xo" && cap(c)>=2 && c[0]=='Y' && empty!=nil && string([]byte(nil))==""
}`)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "Snapshots", 1)
}

func TestLocalInterfaces(t *testing.T) {
	m := gcModule(t, `package local
import "runtime"
type number int64
func take(v any) bool { return v.(string)=="constant" }
func NoAlloc() bool {
    var stats runtime.MemStats
    runtime.ReadMemStats(&stats)
    n:=stats.Mallocs
    for i:=0;i<200;i++ {
        a:=any(number(i))
        v,ok:=a.(number)
        zero,bad:=a.(int64)
        if !ok || bad || zero!=0 || int(v)!=i || a==nil || !take("constant") || any(float64(i)).(float64)!=float64(i) { return false }
    }
    runtime.ReadMemStats(&stats)
    return n==stats.Mallocs
}
func box() any {
    p:=new(int)
    *p=42
    return *p
}
func Check() bool {
    var p *int
    var a any=p
    if nil==a || !(a!=nil) || a.(*int)!=nil { return false }
    data:=[]int{1,2}
    b:=any(data)
    data[1]=9
    data=nil
    runtime.GC()
    v,ok:=b.([2]int)
    return !ok && v==[2]int{} && b.([]int)[1]==9 && box().(int)==42
}
func Panic() (ok bool) {
    defer func(){ok=recover()!=nil}()
    _=any(number(42)).(int64)
    return false
}`)
	gcCheck(t, m, "NoAlloc", 1)
	gcCheck(t, m, "Check", 1)
	gcCheck(t, m, "Panic", 1)
}

func TestNumericInterfaceBoxes(t *testing.T) {
	m := gcModule(t, `package main
import ("runtime";"math";_ "reflect")
type index int
func boxInt(v int) any {return v}
func boxFloat(v float64) any {return v}
func boxIndex(v index) any {return v}
func Check() bool {
    var m runtime.MemStats
    runtime.ReadMemStats(&m)
    n:=m.Mallocs
    for i:=0;i<128;i++{
        if boxInt(i%16).(int)!=i%16 || boxFloat(float64(i%16)).(float64)!=float64(i%16) {return false}
    }
    runtime.ReadMemStats(&m)
    if m.Mallocs!=n{return false}
    x:=boxIndex(3)
    if _,ok:=x.(int);ok || x.(index)!=3{return false}
    for _,v:=range []float64{math.Copysign(0,-1),math.NaN(),math.Inf(1),math.Inf(-1),0.5,-1,16,1e100}{
        if math.Float64bits(boxFloat(v).(float64))!=math.Float64bits(v){return false}
    }
    return boxInt(-1).(int)==-1 && boxInt(16).(int)==16
}`)
	gcCheck(t, m, "Check", 1)
}

func TestClosureStorage(t *testing.T) {
	m := gcModule(t, `package captures
import "runtime"
func makeRead(p *int, n int) func()int {
    return func()int {runtime.GC();return *p+n}
}
func makeWrite(n int) func()int {
    return func()int {n++;return n}
}
func makeAddress(n int)func()*int {
    return func()*int{return &n}
}
func registrations(p *int) {
    for i:=0;i<4;i++{
        n:=i+2
        defer func(j int){runtime.GC();*p=*p*10+j+n}(i)
    }
    runtime.GC()
}
func caught(n int)(result int) {
    defer func(){
        runtime.GC()
        if recover()!=nil {result=n}
    }()
    panic(42)
}
func Check() bool {
    value:=new(int)
    *value=1234
    read:=makeRead(value,33)
    write:=makeWrite(10)
    addr:=makeAddress(41)
    p:=addr()
    *p=42
    var total int
    registrations(&total)
    runtime.GC()
    return read()==1267 && write()==11 && write()==12 && *addr()==42 && addr()==p && total==8642 && caught(-1)==-1
}`)
	gcCheck(t, m, "Check", 1)
}

func TestPortableFastPaths(t *testing.T) {
	m := gcModule(t, `package probe
import ("time"; "strings"; "strconv"; "fmt"; "math")
type named int
func (n named) String() string {return "named"}
func Format()bool{
    if fmt.Sprint(named(3))!="named"||fmt.Sprint(int64(-9223372036854775808))!="-9223372036854775808" ||fmt.Sprint(uint64(18446744073709551615))!="18446744073709551615" {return false}
    n,err:=strconv.ParseUint("9999999999999999999",10,64)
    if err!=nil||n!=9999999999999999999{return false}
    _,err=strconv.ParseUint("18446744073709551616",10,64)
    if err==nil{return false}
    _,err=strconv.ParseUint("12345x",10,64)
    return err!=nil
}
func Trimming()bool{
    seq:=""
    trim:=func(r rune)bool{ seq+=string(r);return r==' '||r=='界' }
    if strings.TrimFunc(" 界a界 ",trim)!="a" || seq!=" 界a 界a" {return false}
    seq=""
    if strings.TrimFunc("a",trim)!="a"||seq!="aa"{return false}
    return strings.TrimFunc("",nil)==""
}
func Clock()bool{
    const max time.Duration=1<<63-1
    now:=time.Now()
    for _,d:=range []time.Duration{0,1,-1,max,-max,-max-1}{
        then:=now.Add(d)
        if time.Since(then)!=now.Sub(then) || then.Before(now)!=(d<0) {return false}
    }
    return math.Float64bits(math.Abs(math.Float64frombits(1<<63)))==0
}`)
	for _, name := range []string{"Format", "Trimming", "Clock"} {
		gcCheck(t, m, name, 1)
	}
}

func TestPhiRootsAcrossSuspension(t *testing.T) {
	m := gcModule(t, `package main
import "runtime"
type box struct{ n int }
func pick(flag bool) *box {
    var value *box
    if flag { value = &box{11} } else { value = &box{22} }
    runtime.GC()
    return value
}
func Check() bool {
    ch := make(chan bool)
    go func(){
        a,b:=pick(true),pick(false)
        for i:=0;i<7;i++ {
            a,b=b,a
            runtime.GC()
            runtime.Gosched()
        }
        ch<-a.n==22 && b.n==11
    }()
    return <-ch
}`)
	gcCheck(t, m, "Check", 1)
}
