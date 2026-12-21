package stdlib_test

import (
	"testing"

	"github.com/go-wyvern/go2wasm"
)

func TestWeakPointerGC(t *testing.T) {
	const source = `package main
import("runtime";"weak")
type object struct { data [128]byte; next *object }
func dead() weak.Pointer[object] {
    p:=new(object);p.data[0]=7
    return weak.Make(p)
}
func finalized(done chan *object) weak.Pointer[object] {
    p:=new(object);p.data[0]=9
    runtime.SetFinalizer(p,func(p *object){done<-p})
    return weak.Make(p)
}
func main(){
    var zero weak.Pointer[object]
    if zero!=weak.Make[object](nil)||zero.Value()!=nil {panic("nil weak pointer")}
    live:=new(object);live.data[0]=42
    a,b:=weak.Make(live),weak.Make(live)
    x,y:=weak.Make(&live.data[0]),weak.Make(&live.data[1])
    if a!=b||x==y||x!=weak.Make(&live.data[0]) {panic("canonical weak identity")}
    runtime.GC()
    if a.Value()!=live||*x.Value()!=42||y.Value()!=&live.data[1] {panic("live or interior weak pointer")}
    runtime.KeepAlive(live)
    w:=dead();copy:=w
    runtime.GC()
    if w.Value()!=nil||w!=copy {panic("dead weak pointer retained target or lost identity")}
    fresh:=new(object)
    if w==weak.Make(fresh) {panic("weak identity reused")}
    runtime.KeepAlive(fresh)
    done:=make(chan *object,1)
    old:=finalized(done)
    runtime.GC()
    resurrected:=<-done
    if old.Value()!=nil||resurrected.data[0]!=9 {panic("weak target survived finalizer queue")}
    current:=weak.Make(resurrected)
    if current==old||current.Value()!=resurrected {panic("resurrection reused old weak identity")}
    runtime.KeepAlive(resurrected)
    // Registration allocates and can itself trigger GC. Keep identities but
    // no subjects alive across enough allocations to exercise that path.
    many:=make([]weak.Pointer[object],1024)
    for i:=range many {many[i]=dead()}
    runtime.GC()
    for _,entry:=range many {if entry.Value()!=nil {panic("automatic GC retained weak subject")}}
}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := go2wasm.New()
			e.IntBits = bits
			module, err := e.Compile("main.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Run(module); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWeakPointerRequiresRuntimeCapability(t *testing.T) {
	const source = `package main
import("weak";"unsafe")
type object struct{Data [128]byte}
func main(){
    capability:=(*uint32)(unsafe.Pointer(uintptr(40)))
    // Emulate an older ABI-v4 host with no weak collector support.
    *capability=0
    weak.Make(new(object))
}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := go2wasm.New()
			e.IntBits = bits
			module, err := e.Compile("main.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Run(module); err == nil {
				t.Fatal("weak reference accepted without collector capability")
			}
		})
	}
}

func TestWeakPointerGuestUnload(t *testing.T) {
	const hostSource = `package cache
import("runtime";"weak")
type Object struct{Data [128]byte}
var held weak.Pointer[Object]
func Hold(p *Object){held=weak.Make(p)}
func Read()int32{p:=held.Value();if p==nil{return -1};return int32(p.Data[0])}
func Collect(){runtime.GC()}
`
	const guestSource = `package main
import "host"
var object *host.Object
func Setup(){object=new(host.Object);object.Data[0]=37;host.Hold(object)}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := go2wasm.New()
			e.IntBits = bits
			host, err := e.CompileHost(map[string][]byte{"host.go": []byte(hostSource)})
			if err != nil {
				t.Fatal(err)
			}
			guest, err := go2wasm.New().CompileGuest(map[string][]byte{"main.go": []byte(guestSource)}, host)
			if err != nil {
				t.Fatal(err)
			}
			h, err := e.NewHost(t.Context(), host)
			if err != nil {
				t.Fatal(err)
			}
			defer h.Close(t.Context())
			g, err := h.Load(t.Context(), guest)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := g.Call(t.Context(), "Setup"); err != nil {
				t.Fatal(err)
			}
			if _, err := h.Call(t.Context(), "Collect"); err != nil {
				t.Fatal(err)
			}
			result, err := h.Call(t.Context(), "Read")
			if err != nil || len(result) != 1 || result[0] != 37 {
				t.Fatalf("live guest object: %v %v", result, err)
			}
			if err := g.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := h.Call(t.Context(), "Collect"); err != nil {
				t.Fatal(err)
			}
			result, err = h.Call(t.Context(), "Read")
			if err != nil || len(result) != 1 || uint32(result[0]) != ^uint32(0) {
				t.Fatalf("unloaded guest object retained: %v %v", result, err)
			}
		})
	}
}
