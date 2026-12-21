package go2wasm

import "testing"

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
