package go2wasm

import (
	"context"
	"testing"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

// Values passed through direct pointer helpers remain independent snapshots.
// The same proof must reject retained addresses and preserve suspended calls.
func TestAggregateSnapshotLifetimes(t *testing.T) {
	const source = `package example
import "runtime"
type pair struct{ a,b int64 }
type nested struct{ p pair; more [2]pair }
type marked struct{n int64;ref *int}
type markedWrapper struct{value marked}
type pairWrapper struct{value pair}
var marker=3
var sample=marked{n:7,ref:&marker}
func same(a,b marked)bool{return a.n==b.n&&a.ref==b.ref}
func identity(a marked)marked{return a}
func wrapMarked(a marked)markedWrapper{return markedWrapper{a}}
func wrapPair(a pair)pairWrapper{return pairWrapper{a}}
var source=pair{a:11,b:19}
var retained *pair
func inspect(p *pair)int64 {runtime.GC();return p.a+p.b}
func (p pair) Read()int64 {return inspect(&p)}
func simple(p *pair)int64{return p.a+p.b}
func (p pair) Sum()int64{return simple(&p)}
func alter(p *pair)int64 {source=pair{71,91};runtime.GC();return p.a+p.b}
func (p pair) Alter()int64 {return alter(&p)}
func keep(p *pair){retained=p}
func (p pair) Keep(){keep(&p)}
func (p pair) Capture()func()int64{return func()int64{runtime.GC();return p.a+p.b}}
func forward(p pair)pair{return p}
func snapshot()pair{return forward(source)}
func (v nested) Pair()pair{return v.p}
func returned(v *nested)pair{return v.Pair()}
func copyInto(p pair,dst *pair){*dst=p}
func sum(p pair)int64{return p.a+p.b}
func loop()bool{
    var value pair
    var total int64
    for i:=int64(0);i<32;i++{
        value=pair{i,i+1}
        var copied pair
        copyInto(value,&copied)
        total+=sum(copied)
        if copied.a!=i||copied.b!=i+1{return false}
    }
    return total==1024
}

func projected(v *nested)int64{
    first:=v.p
    second:=v.more[1]
    v.p=pair{90,91}
    v.more[1]=pair{92,93}
    runtime.GC()
    return sum(first)+sum(second)
}
func wait(p *pair,ch chan bool)int64{<-ch;runtime.GC();return p.a+p.b}
func (p pair) Wait(ch chan bool)int64{return wait(&p,ch)}
type headers struct{ items []*int; dynamic any }
var current headers
func populate(){
    i,j:=42,73
    current=headers{[]*int{&i}, &j}
}
func replace()int{ current=headers{}; runtime.GC(); return 0 }
func Headers()bool{
    populate()
    p:=current.dynamic
    // The header load precedes the call which discards its original
    // storage. The saved interface and slice both own live references.
    q:=current.items[replace()]
    runtime.GC()
    return *p.(*int)==73 && *q==42
}
func Ranges()bool{
    total:=0
    for n:=0;n<3;n++{
        for i,r:=range string([]byte{'a',0xc3,0xa9,0xff}){
            runtime.GC()
            if i==0&&r!='a'||i==1&&r!='é'||i==3&&r!=0xfffd{return false}
            total+=i
        }
    }
    return total==12
}
func Check()bool{
    source=pair{11,19}
    if source.Read()!=30||source.Alter()!=30||source.a!=71{return false}
    source=pair{13,23}
    source.Keep()
    captured:=source.Capture()
    saved:=snapshot()
    source=pair{101,103}
    _=source.Read()
    runtime.GC()
    if retained.a!=13||retained.b!=23||captured()!=36||sum(saved)!=36{return false}
    n:=nested{p:pair{1,2},more:[2]pair{{3,4},{5,6}}}
    old:=returned(&n)
    return projected(&n)==14&&sum(old)==3&&n.p.a==90&&n.more[1].a==92&&loop()
}
func NoCopies()bool{
    source=pair{31,37}
    var before,after runtime.MemStats
    runtime.ReadMemStats(&before)
    for i:=0;i<256;i++{if source.Sum()!=68||!same(sample,sample){return false}}
    runtime.ReadMemStats(&after)
    return after.Mallocs==before.Mallocs
}
func Returned()bool{
    sample=marked{n:7,ref:&marker}
    old:=identity(sample)
    wrapped:=wrapMarked(sample)
    source=pair{13,17}
    scalar:=wrapPair(source)
    sample.n=41
    source=pair{19,23}
    _=wrapPair(source)
    runtime.GC()
    return old.n==7&&sample.n==41&&old.ref==&marker&&wrapped.value.n==7&&scalar.value.a==13
}
func SliceCopies()bool{
    src:=[]int{1,2,3,4,5}
    var dest []int
    dest=append(src[:1],src[2:4]...)
    runtime.GC()
    if len(dest)!=3 || cap(dest)!=5 || src[1]!=3 || src[2]!=4{return false}
    dest=append(dest[:3:3],src...)
    runtime.GC()
    if len(dest)!=8 || dest[3]!=1 || dest[7]!=5{return false}
    dest[0]=9
    var nils []int
    nils=append(nils,nils...)
    return src[0]==1 && nils==nil
}
func writeBack(dst *[]int, src []int){*dst=append(*dst,src...)}
func extend(dst *[]int)[]int{return append(*dst,5,6,7)}
func WriteBack()bool{
    a:=make([]int,2,5)
    a[0],a[1]=8,9
    writeBack(&a,nil)
    writeBack(&a,a)
    if len(a)!=4||a[0]!=8||a[3]!=9{return false}
    b:=extend(&a)
    a=nil
    runtime.GC()
    return len(b)==7&&b[2]==8&&b[4]==5&&b[6]==7
}
func Suspended()bool{
    source=pair{17,29}
    ch:=make(chan bool)
    go func(){source=pair{107,109};runtime.GC();ch<-true}()
    return source.Wait(ch)==46&&source.a==107
}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "wasm32", 64: "int64-pointer32"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			module, err := e.Compile("snapshots.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"Check", "NoCopies", "Returned", "Suspended", "Headers", "Ranges", "SliceCopies", "WriteBack"} {
				got, err := e.Call(t.Context(), module, name)
				if err != nil || len(got) != 1 || got[0] != 1 {
					t.Fatalf("%s=%v,%v", name, got, err)
				}
			}
		})
	}
}

func TestLinkAggregateSnapshotLifetimes(t *testing.T) {
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "wasm32", 64: "int64-pointer32"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			e.Packages = map[string]map[string][]byte{"example.org/pairs": files(`package pairs
import "runtime"
type Pair struct{A,B int64}
var Current=Pair{17,29}
func Reset(){Current=Pair{17,29}}
func read(p *Pair)int64{Current=Pair{101,103};runtime.GC();return p.A+p.B}
func (p Pair)Read()int64{return read(&p)}
func (p Pair)Keep()*int64{return &p.A}
`)}
			host, err := e.CompileHostPackages(files(`package main
import "example.org/pairs"
func Reset(){pairs.Reset()}
`), "example.org/pairs")
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import("runtime";"example.org/pairs")
func Check()bool{
    pairs.Reset()
    if pairs.Current.Read()!=46||pairs.Current.A!=101{return false}
    pairs.Reset()
    saved:=pairs.Current.Keep()
    _=pairs.Current.Read()
    runtime.GC()
    return *saved==17&&pairs.Current.A==101
}

`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			g := loadGuest(t, h, guest)
			checkCall(t, g, "Check", 1)
		})
	}
}

// An external service replaces its fallback body and may reenter Wasm. A
// source snapshot must survive host-side mutation during argument consumption.
func TestAggregateSnapshotAcrossHostService(t *testing.T) {
	const source = `package example
import(_ "time";_ "unsafe")
//go:linkname now time.wallNow
func now()int64
type marked struct{n int64;ref *int}
var marker int
var sample=marked{7,&marker}
func consume(v marked)int64{now();return v.n}
func Mutate(){sample.n=41}
func Check()bool{sample.n=7;return consume(sample)==7&&sample.n==41}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "wasm32", 64: "int64-pointer32"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			e.WallClock = true
			code, err := e.Compile("service.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			r := wazero.NewRuntime(t.Context())
			t.Cleanup(func() { r.Close(context.Background()) })
			var instance api.Module
			_, err = r.NewHostModuleBuilder("go2wasm.clock").NewFunctionBuilder().WithFunc(func(ctx context.Context) int64 {
				if instance != nil {
					if _, callErr := instance.ExportedFunction("Mutate").Call(ctx); callErr != nil {
						panic(callErr)
					}
				}
				return 123456789
			}).Export("now").Instantiate(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			instance, err = r.Instantiate(t.Context(), code)
			if err != nil {
				t.Fatal(err)
			}
			got, err := instance.ExportedFunction("Check").Call(t.Context())
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("Check=%v,%v", got, err)
			}
		})
	}
}

func TestCallerOwnedAggregateResults(t *testing.T) {
	const source = `package example
import("runtime";"weak")
type Item struct{N int64;P *int}
func makeItem(n int64,p *int)Item{return Item{N:n,P:p}}
func forward(n int64,p *int)Item{return makeItem(n,p)}
func sum(v Item)int64{return v.N+int64(*v.P)}
func newInt(n int)*int{return &n}
func readAfterGC(v Item)int64{runtime.GC();return sum(v)}
func mutateCopy(v Item)int64{v.N++;runtime.GC();return sum(v)}
func NoCopies()bool{
    x:=19
    var before,after runtime.MemStats
    runtime.ReadMemStats(&before)
    for i:=int64(0);i<128;i++{if sum(forward(i,&x))!=i+19{return false}}
    runtime.ReadMemStats(&after)
    return after.Mallocs==before.Mallocs
}
func Check()bool{
    a:=forward(5,newInt(9))
    if readAfterGC(a)!=14||mutateCopy(a)!=15||sum(a)!=14{return false}
    b:=forward(11,newInt(13))
    runtime.GC()
    return sum(a)==14&&sum(b)==24
}
func newItem(n int)Item{return Item{N:7,P:newInt(n)}}
func panicItem(p *int)Item{return Item{N:int64(*p),P:p}}
func Panic()(ok bool){defer func(){ok=recover()!=nil}();var p *int;_=panicItem(p);return false}
func discard(v Item)int{return *v.P}
func Drop()bool{
    v:=newItem(42)
    w:=weak.Make(v.P)
    if discard(v)!=42{return false}
    runtime.GC()
    return w.Value()==nil
}
var indirect=forward
func Indirect()bool{
    a:=indirect(17,newInt(19))
    b:=indirect(23,newInt(29))
    runtime.GC()
    return sum(a)==36&&sum(b)==52
}
func wait(v Item,ch chan bool)int64{<-ch;runtime.GC();return sum(v)}
func Suspended()bool{
    ch:=make(chan bool)
    go func(){runtime.GC();ch<-true}()
    return wait(forward(31,newInt(37)),ch)==68
}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "wasm32", 64: "int64-pointer32"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			code, err := e.Compile("result.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			for _, name := range []string{"NoCopies", "Check", "Drop", "Indirect", "Suspended", "Panic"} {
				got, err := e.Call(t.Context(), code, name)
				if err != nil || len(got) != 1 || got[0] != 1 {
					t.Fatalf("%s=%v,%v", name, got, err)
				}
			}
		})
	}
}

func TestLinkCallerOwnedAggregateResults(t *testing.T) {
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "wasm32", 64: "int64-pointer32"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			host, err := e.CompileHost(files(`package host
import "runtime"
type Item struct{N int64;P *int}
func Make(n int64,p *int)Item{return Item{n,p}}
func Forward(n int64,p *int)Item{return Make(n,p)}
func local(v Item)int64{return v.N+int64(*v.P)}
func Sum(n int64)int64{x:=int(7);return local(Forward(n,&x))}
func Apply(f func(Item)int64,n int64)int64{x:=int(11);v:=Forward(n,&x);runtime.GC();return f(v)}
`))
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import("runtime";"host")
func Check()bool{
    x:=13
    a:=host.Forward(17,&x)
    b:=host.Forward(19,&x)
    runtime.GC()
    return a.N==17&&b.N==19&&a.P==&x&&host.Sum(23)==30&&host.Apply(func(v host.Item)int64{return v.N+int64(*v.P)},29)==40
}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			g := loadGuest(t, h, guest)
			checkCall(t, g, "Check", 1)
		})
	}
}

func TestScalarLifetimes(t *testing.T) {
	const src = `package sample
 import ("runtime"; "sync"; "unsafe";"path/filepath")
 type Pair struct{ X,Y float64 }
 type Array [2]float64
 func (p *Pair) array() Array {return *(*Array)(unsafe.Pointer(p))}
 func from(a Array) Pair {return *(*Pair)(unsafe.Pointer(&a))}
 func copyPair(p *Pair) Pair {return *p}
 func sum(p Pair) float64{return p.X+p.Y}
 func change(a Array) Array {a[0]++;return a}
 func Check()bool{
   p:=Pair{3,4}
   a:=p.array()
   after:=change(a)
   q:=copyPair(&p)
   p.X=99
   runtime.GC()
   if a[0]!=3 || after[0]!=4 || sum(from(a))!=7||sum(q)!=7 {return false}
   var m sync.Map
   m.Store(uint64(10),p)
   if !m.CompareAndSwap(uint64(10),p,q){return false}
   m.Range(func(k,v any) bool {m.Store("second",7);m.Delete(k);return true})
   if _,ok:=m.Load(uint64(10));ok {return false}
   if v,ok:=m.Load("second");!ok||v.(int)!=7{return false}
   m.Clear()
   if v,ok:=m.LoadOrStore(42,nil);ok||v!=nil{return false}
   if v,ok:=m.LoadAndDelete(42);!ok||v!=nil{return false}
   m.Store(42,p)
   if !m.CompareAndDelete(42,p){return false}
   c:=make(chan struct{},1)
   for i:=0;i<32;i++ {select{case <-c:return false;default:}}
   c<-struct{}{}
   select {case _,ok:=<-c:if !ok{return false};default:return false}
   close(c)
   select {case _,ok:=<-c:if ok{return false};default:return false}
   return filepath.Clean("/a/b.c")=="/a/b.c" && filepath.Clean("a/../b/./c/")=="b/c" && filepath.Clean("//") == "/" && filepath.Clean("")=="."
 }
 func Fault()(ok bool) {defer func(){ok=recover()!=nil}();return sum(copyPair(nil))==0}
 func captures(n int32)(func()int32,func()int32){
    p:=new(int32)
    *p=n
    read:=func() int32{return *p+n}
    runtime.Gosched()
    if n>0 {*p++}
    return read,func()int32{runtime.GC();return *p-n}
 }
 func Captures()bool{
    a,b:=captures(3)
    x:=int32(3)
    read:=func()int32{return x}
    write:=func(){x++}
    write()
    return read()==4 && b()==1 && a()==7
 }
 func IDs()bool{
    id:=runtime.GoroutineID()
    c:=make(chan uint64)
    go func(){a:=runtime.GoroutineID();runtime.Gosched();if a!=runtime.GoroutineID(){a=0}; c<-a}()
    other:=<-c
    return other!=0 && other!=id && id!=0 && runtime.GoroutineID()==id
 }`
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits = bits
		code, err := e.Compile("check.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"Check", "Fault", "IDs", "Captures"} {
			got, err := e.Call(t.Context(), code, name)
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("int%d %s = %v, %v", bits, name, got, err)
			}
		}
	}
}

func TestDeferredScalarArguments(t *testing.T) {
	const source = `package probe
type state struct { offset int }
func deferred(s *state) (got int) {
	defer func(n int){got=n}(s.offset-1)
	s.offset=99
	return
}
func suspended(s *state) (got int) {
	ready:=make(chan bool,1)
	ready<-true
	defer func(n int){<-ready;got=n}(s.offset*3+1)
	s.offset=111
	return
}
func Check() bool {return deferred(&state{offset:9})==8 && suspended(&state{offset:7})==22}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			module, err := e.Compile("defer.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("Check=%v,%v", got, err)
			}
		})
	}
}

func TestInterfaceWrapperLifetime(t *testing.T) {
	const source = `package probe
import "runtime"
type box struct { V any }
type other struct { V any }
func wrap(b box) any { return b }
func Check() bool {
	var a [64]any
	var b box
	if wrap(b).(box).V != nil { return false }
	for i:=range a {
		b.V = i
		a[i] = wrap(b)
	}
	b.V = "first"
	first := wrap(b)
	alt := any(other{b.V})
	b.V = new(int)
	*b.V.(*int) = 45
	last := wrap(b)
	b.V = nil
	runtime.GC()
	for i,v := range a {
		if v.(box).V.(int) != i { return false }
	}
	if _,ok := alt.(box); ok { return false }
	return first.(box).V == "first" && alt.(other).V == "first" && *last.(box).V.(*int) == 45
}
`
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits = bits
		module, err := e.Compile("box.go", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.Call(t.Context(), module, "Check")
		if err != nil || len(got) != 1 || got[0] != 1 {
			t.Fatalf("int%d standalone=%v,%v", bits, got, err)
		}
		host, err := e.CompileHost(files("package host"))
		if err != nil {
			t.Fatal(err)
		}
		guest, err := e.CompileGuest(files(source), host)
		if err != nil {
			t.Fatal(err)
		}
		checkCall(t, loadGuest(t, openHost(t, host), guest), "Check", 1)
	}
}

func TestTemporaryRootsAcrossSafePoints(t *testing.T) {
	const source = `package probe
import ("runtime";"unsafe")
type node struct { next *node; items [2]*node; value int }
func makeNode(v int) *node { return &node{value:v} }
func immediate(p *node) int {
	p.next.value += p.items[1].value
	return p.next.value
}
func retained() int {
	p:=makeNode(3)
	p.next=makeNode(17)
	q:=p.next
	p=nil
	runtime.GC()
	return q.value
}
func fromAddress(address uintptr) int {
	runtime.GC()
	for i:=0;i<8;i++ { p:=makeNode(i);runtime.KeepAlive(p) }
	return (*node)(unsafe.Pointer(address)).value
}
func addressRoot() int { return fromAddress(uintptr(unsafe.Pointer(makeNode(91)))) }
func snapshot() int {
	p:=makeNode(2)
	p.next=makeNode(29)
	copy:=*p
	p=nil
	runtime.GC()
	return copy.next.value
}
func acrossBlocks(flag bool) int {
	p:=makeNode(37)
	q:=p
	if flag { runtime.GC();q=makeNode(q.value+4) }
	runtime.GC()
	return q.value
}
func acrossSuspend() int {
	p:=makeNode(43)
	done:=make(chan bool)
	go func(){runtime.GC();done<-true}()
	<-done
	return p.value
}
func Check() bool {
	p:=&node{next:makeNode(5)}
	p.items[1]=makeNode(7)
	return immediate(p)==12 && retained()==17 && addressRoot()==91 && snapshot()==29 && acrossBlocks(true)==41 && acrossBlocks(false)==37 && acrossSuspend()==43
}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			module, err := e.Compile("roots.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("standalone=%v,%v", got, err)
			}
			e.Packages = map[string]map[string][]byte{"example.org/shared": files(`package shared
import "runtime"
type Node struct { value int }
func New(n int) *Node {return &Node{value:n}}
func Read(p *Node,n int) bool {runtime.GC();return p.value==n}
func Invoke(f func() bool) bool {runtime.GC();return f()}
`)}
			host, err := e.CompileHostPackages(files("package host\nimport _ \"example.org/shared\""), "example.org/shared")
			if err != nil {
				t.Fatal(err)
			}
			guestSource := files(source)
			guestSource["shared.go"] = []byte(`package probe
import "example.org/shared"
func CheckHostRoots() bool {
	p:=makeNode(59)
	return shared.Read(shared.New(61),61) && shared.Invoke(func()bool{return p.value==59})
}
`)
			guest, err := New().CompileGuest(guestSource, host)
			if err != nil {
				t.Fatal(err)
			}
			instance := loadGuest(t, openHost(t, host), guest)
			checkCall(t, instance, "Check", 1)
			checkCall(t, instance, "CheckHostRoots", 1)
		})
	}
}
