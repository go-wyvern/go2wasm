package go2wasm_test

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"go/build"
	"go/doc"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm"
	memrt "github.com/go-wyvern/go2wasm/internal/runtime"
	bundled "github.com/go-wyvern/go2wasm/internal/stdlib"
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

// TestUpstreamExamples uses the Go distribution's own example programs and
// output comments. Each playable example with a reference result goes
// through the standalone SDK exactly as synthesized by go/doc.
func TestUpstreamExamples(t *testing.T) {
	if os.Getenv("GO2WASM_EXAMPLES") != "1" {
		t.Skip("set GO2WASM_EXAMPLES=1 to check bundled packages against Go examples")
	}
	if runtime.Version() != "go1.26.0" {
		t.Fatal("set GOTOOLCHAIN=go1.26.0 for the reference library")
	}
	target := build.Default
	target.GOOS, target.GOARCH, target.CgoEnabled = "js", "wasm", false
	target.ToolTags = nil
	packages := []string{"runtime", "unsafe"}
	err := fs.WalkDir(os.DirFS("internal/stdlib/src"), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "internal" {
			return fs.SkipDir
		}
		if entry.IsDir() && bundled.Has(path) {
			packages = append(packages, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(packages)
	counts := map[string]int{}
	var rows [][]string
	for _, pkg := range packages {
		dir := filepath.Join(runtime.GOROOT(), "src", pkg)
		files, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
		if err != nil {
			t.Fatal(err)
		}
		oldTotal, oldPassed := len(rows), counts["PASS"]
		for _, path := range files {
			match, err := target.MatchFile(dir, filepath.Base(path))
			if err != nil {
				t.Fatal(err)
			}
			if !match {
				continue
			}
			fset := token.NewFileSet()
			f, err := parser.ParseFile(fset, path, nil, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			for _, ex := range doc.Examples(f) {
				status, reason := runUpstreamExample(t, fset, ex)
				rows = append(rows, []string{pkg, "Example" + ex.Name, status, reason})
				counts[status]++
				if status != "PASS" {
					t.Logf("%-10s %s.Example%s %s", status, pkg, ex.Name, reason)
				}
			}
		}
		t.Logf("%-20s PASS=%d TOTAL=%d", pkg, counts["PASS"]-oldPassed, len(rows)-oldTotal)
	}
	writeUpstreamReport(t, "examples.csv", rows)
	t.Logf("Go 1.26.0 examples PACKAGES=%d TOTAL=%d NO_OUTPUT=%d NO_PLAY=%d IMPORT=%d COMPILE=%d PANIC=%d TRAP=%d TIMEOUT=%d MISMATCH=%d PASS=%d",
		len(packages), len(rows), counts["NO_OUTPUT"], counts["NO_PLAY"], counts["IMPORT"], counts["COMPILE"], counts["PANIC"], counts["TRAP"], counts["TIMEOUT"], counts["MISMATCH"], counts["PASS"])
	// Allow newly supported packages to add examples and expose more gaps.
	const baseline = 392
	if counts["PASS"] < baseline {
		t.Errorf("matched %d examples, want at least %d", counts["PASS"], baseline)
	}
}

func runUpstreamExample(t *testing.T, fset *token.FileSet, ex *doc.Example) (status, detail string) {
	t.Helper()
	defer func() {
		if v := recover(); v != nil {
			status, detail = "PANIC", fmt.Sprint(v)
		}
	}()
	if ex.Output == "" && !ex.EmptyOutput {
		return "NO_OUTPUT", ""
	}
	if ex.Play == nil {
		return "NO_PLAY", ""
	}
	var src, output bytes.Buffer
	if err := printer.Fprint(&src, fset, ex.Play); err != nil {
		t.Fatal(err)
	}
	// Synthesized ast.Files can have a nil Imports field. Inspect the
	// actual Go program that the frontend receives.
	file, err := parser.ParseFile(token.NewFileSet(), "example.go", src.Bytes(), parser.ImportsOnly)
	if err != nil {
		t.Fatal(err)
	}
	for _, imp := range file.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatal(err)
		}
		if path != "runtime" && !bundled.Has(path) {
			return "IMPORT", path
		}
	}
	engine := go2wasm.New()
	engine.Output = &output
	wasm, err := engine.Compile("example.go", src.Bytes())
	if err != nil {
		return "COMPILE", err.Error()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := engine.Call(ctx, wasm, "main"); err != nil {
		if ctx.Err() != nil {
			return "TIMEOUT", ctx.Err().Error()
		}
		line, _, _ := strings.Cut(err.Error(), "\n")
		return "TRAP", line
	}
	got, want := strings.TrimSpace(output.String()), strings.TrimSpace(ex.Output)
	if ex.Unordered {
		got = strings.Join(slices.Sorted(strings.SplitSeq(got, "\n")), "\n")
		want = strings.Join(slices.Sorted(strings.SplitSeq(want, "\n")), "\n")
	}
	if got != want {
		return "MISMATCH", fmt.Sprintf("got %.140q, want %.140q", got, want)
	}
	return "PASS", ""
}
