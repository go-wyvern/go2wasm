package go2wasm_test

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm"
	memrt "github.com/go-wyvern/go2wasm/internal/runtime"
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
