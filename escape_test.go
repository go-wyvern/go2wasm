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
