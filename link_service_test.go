package go2wasm

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
)

// A shared package's long-lived workers should be started by the host before
// guests use them. A later guest call to sync.Once must see the same service,
// and detaching a caller must preserve the host worker's pending receive.
func TestLinkHostServiceSurvivesGuestUnload(t *testing.T) {
	for _, tc := range []struct {
		name string
		bits int
	}{{"wasm32", 32}, {"int64-pointer32", 64}} {
		t.Run(tc.name, func(t *testing.T) {
			e := New()
			e.IntBits = tc.bits
			e.Packages = map[string]map[string][]byte{"example.org/service": files(`package service
import "sync"
var once sync.Once
var requests chan func()
var starts, total int32
func Initialize() {
    once.Do(func(){
        starts++
        requests=make(chan func(),1)
        go func(){for f:=range requests{f()}}()
    })
}

func Submit(f func()){Initialize();requests<-f}
func Add(n int32){total+=n}
func Starts()int32{return starts}
func Total()int32{return total}
`)}
			host, err := e.CompileHostPackages(files(`package main
import "example.org/service"
func Setup(){service.Initialize()}
func Starts()int32{return service.Starts()}
func Total()int32{return service.Total()}
func Submit(n int32){service.Submit(func(){service.Add(n)})}
`), "example.org/service")
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import "example.org/service"
func Submit(n int32){service.Submit(func(){service.Add(n)})}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			if _, err := h.Call(t.Context(), "Setup"); err != nil {
				t.Fatal(err)
			}
			for i := uint64(1); i <= 2; i++ {
				g := loadGuest(t, h, guest)
				if _, err := g.Call(t.Context(), "Submit", i); err != nil {
					t.Fatal(err)
				}
				if err := h.Dispatch(t.Context(), 0, 0); err != nil {
					t.Fatal(err)
				}
				checkCall(t, h, "Total", i*(i+1)/2)
				checkCall(t, h, "Starts", 1)
				if err := g.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.Call(t.Context(), "Submit", 10); err != nil {
				t.Fatal(err)
			}
			if err := h.Dispatch(t.Context(), 0, 0); err != nil {
				t.Fatal(err)
			}
			checkCall(t, h, "Total", 13)
			checkCall(t, h, "Starts", 1)
		})
	}
}

func TestLinkCrossQueueChannelCycle(t *testing.T) {
	for _, tc := range []struct {
		name string
		bits int
	}{{"wasm32", 32}, {"int64-pointer32", 64}} {
		t.Run(tc.name, func(t *testing.T) {
			e := New()
			e.IntBits = tc.bits
			host, err := e.CompileHost(files(`package host
var request=make(chan int32)
var toHost=make(chan int32)
var toGuest=make(chan int32)
var reply=make(chan int32)
func Setup(){go func(){for n:=range toHost{toGuest<-n+1}}()}
func Request()<-chan int32{return request}
func Send(n int32){toHost<-n}
func Receive()int32{return <-toGuest}
func Reply(n int32){reply<-n}
func RoundTrip(n int32)int32{request<-n;return <-reply}
func Waiting()bool{select{case request<-0:return true;default:return false}}
`))
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import "host"
func Setup(){go func(){for n:=range host.Request(){host.Send(n+1);host.Reply(host.Receive()+1)}}()}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			if _, err := h.Call(t.Context(), "Setup"); err != nil {
				t.Fatal(err)
			}
			for turn := 0; turn < 2; turn++ {
				g := loadGuest(t, h, guest)
				if _, err := g.Call(t.Context(), "Setup"); err != nil {
					t.Fatal(err)
				}
				// Only the host is entered. Its synchronous request must pump
				// both owners, including the Host -> Guest -> Host reply cycle.
				checkCall(t, h, "RoundTrip", 42, 39)
				if err := g.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
				// The suspended guest receive must have been unlinked. An old
				// channel cannot wake it after its function table was detached.
				checkCall(t, h, "Waiting", 0)
			}
		})
	}
}

func TestLinkSharedPackageSuspensionEffects(t *testing.T) {
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits = bits
		e.Packages = map[string]map[string][]byte{
			"example.org/first": files(`package first; func Value()int32{return 1}`),
			"example.org/second": files(`package second
import "github.com/go-wyvern/go2wasm/event"
func Wait()int32{event.Wait(6);return 42}
func Echo(n int32)int32{return n}
`),
		}
		host, err := e.CompileHostPackages(files(`package main
import (_ "example.org/first"; _ "example.org/second")
func main(){}
`), "example.org/first", "example.org/second")
		if err != nil {
			t.Fatal(err)
		}
		c, err := linker.Read(host, linker.Host)
		if err != nil {
			t.Fatal(err)
		}
		var wait, echo bool
		for name, mayWait := range c.Suspends {
			if strings.HasSuffix(name, "example.org/second.Wait") {
				wait = mayWait
			}
			if strings.HasSuffix(name, "example.org/second.Echo") {
				echo = !mayWait
			}
		}
		if !wait || !echo {
			t.Fatal("host must distinguish blocking and nonblocking package calls")
		}
		guest, err := New().CompileGuest(files(`package main
import("example.org/second";"github.com/go-wyvern/go2wasm/event")
var value int32
func Setup(){event.Once(1,func(){value=second.Wait()+second.Echo(1)})}
func Value()int32{return value}
`), host)
		if err != nil {
			t.Fatal(err)
		}
		g := loadGuest(t, openHost(t, host), guest)
		if _, err := g.Call(t.Context(), "Setup"); err != nil {
			t.Fatal(err)
		}
		if err := g.Dispatch(t.Context(), 1, 0); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "Value", 0)
		if err := g.Dispatch(t.Context(), 6, 0); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "Value", 43)
	}
}

// Exercise the real call chain across modules, including the code before
// and after a wait inside a host method.
func buildEvents(t *testing.T) ([]byte, []byte) {
	t.Helper()
	e := New()
	e.HostPath = "example.org/stage"
	e.Packages = map[string]map[string][]byte{
		"example.org/game/rules": files(`package rules
     var Factor int32
     func init(){Factor=2}
     func Double(n int32)int32{return n*Factor}`),
	}
	host, err := e.CompileHost(files(`package stage
 import ("runtime"; "github.com/go-wyvern/go2wasm/event")
 type Stage struct{ Score int32 }
 var current Stage
 var calls, returns int32
 func Current()*Stage {return &current}
 func (s *Stage) OnStart(f func()) {event.Once(0,func(){ f() })}
 func (s *Stage) Add(n int32) {s.Score+=n}
 func (s *Stage) WaitNextFrame()float64 {
     calls++
     dt := event.Wait(1)
     returns++
     return dt
 }
 func Status()int32 {return calls*100+returns}
 func Total()int32 {return current.Score}
 func Collect(){runtime.GC()}`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
 import ("example.org/stage";"example.org/game/rules"; "github.com/go-wyvern/go2wasm/event"; "runtime")
 type screen interface { WaitNextFrame()float64; Add(int32) }
 func wait(s screen, depth int32)float64{
     if depth>0 {return wait(s,depth-1)}
     return s.WaitNextFrame()
 }
 var elapsed float64
 var count int32
 func run(s screen,n int32) {
    temp:=new([256]int32)
    temp[100]=n
    s.Add(n)
    for i:=int32(0);i<2;i++ {
        elapsed+=wait(s,2)
        runtime.GC()
        s.Add(temp[100]+i)
    }
 }
 func Setup(n int32)int32{
     s:=stage.Current()
     add:=s.Add
     v:=rules.Double(n)
     s.OnStart(func(){
         run(s,v)
         add(n)
         count++
     })
     return v
 }
 func Elapsed()float64{return elapsed}
 func Count()int32{return count}
 func Listen() {
    event.On(1,func(){
        count++
        event.Wait(1)
        count+=10
    })
    event.Once(0,func(){
        event.On(1,func(){count+=100})
    })
 }
 func Bad(){event.Wait(1)}
 func main(){}`), host)
	if err != nil {
		t.Fatal(err)
	}
	return host, guest
}

func TestLinkSuspend(t *testing.T) {
	ctx := t.Context()
	host, guest := buildEvents(t)
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	collect := func() { t.Helper(); _, err := h.Call(ctx, "Collect"); must(err) }
	checkCall(t, g, "Setup", 10, 5)
	collect()
	must(g.Dispatch(ctx, 0, 0))
	must(g.Dispatch(ctx, 0, 0))
	checkCall(t, h, "Total", 10)
	checkCall(t, h, "Status", 100)
	for _, dt := range []float64{math.Inf(1), math.NaN()} {
		if g.Dispatch(ctx, 1, dt) == nil {
			t.Fatal("invalid event payload accepted")
		}
	}
	collect()
	must(g.Dispatch(ctx, 1, 0.25))
	checkCall(t, h, "Total", 20)
	checkCall(t, h, "Status", 201)
	checkCall(t, g, "Elapsed", math.Float64bits(.25))
	checkCall(t, g, "Count", 0)
	collect()
	must(g.Dispatch(ctx, 1, 0.125))
	must(g.Dispatch(ctx, 1, 1))
	checkCall(t, h, "Total", 36)
	checkCall(t, h, "Status", 202)
	checkCall(t, g, "Elapsed", math.Float64bits(.375))
	checkCall(t, g, "Count", 1)
	// Drop the guest with a live continuation. Its replacement cannot
	// inherit that continuation even when the VM reuses a table group.
	checkCall(t, g, "Setup", 6, 3)
	must(g.Dispatch(ctx, 0, 0))
	must(g.Close(ctx))
	collect()
	if n, _ := h.mod.Memory().ReadUint32Le(runtime.LiveBlocks); n != 0 {
		t.Fatalf("%d live blocks after unload", n)
	}
	other := loadGuest(t, h, guest)
	if g.Dispatch(ctx, 1, 1) == nil {
		t.Fatal("detached guest resumed")
	}
	must(other.Dispatch(ctx, 1, 1))
	checkCall(t, h, "Total", 42)
	checkCall(t, other, "Count", 0)
}

func TestLinkFrameListeners(t *testing.T) {
	ctx := t.Context()
	host, guest := buildEvents(t)
	h := openHost(t, host)
	a, b := loadGuest(t, h, guest), loadGuest(t, h, guest)
	for _, g := range []*Guest{a, b} {
		if _, err := g.Call(ctx, "Listen"); err != nil {
			t.Fatal(err)
		}
		if err := g.Dispatch(ctx, 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []uint64{101, 211, 312, 422} {
		if err := a.Dispatch(ctx, 1, 0); err != nil {
			t.Fatal(err)
		}
		checkCall(t, a, "Count", want)
	}
	checkCall(t, b, "Count", 0)
	if err := b.Dispatch(ctx, 1, 1); err != nil {
		t.Fatal(err)
	}
	checkCall(t, b, "Count", 101)
	if _, err := b.Call(ctx, "Bad"); err == nil {
		t.Fatal("wait outside callback must trap")
	}
}

func TestLinkGoTasks(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
 import ("runtime"; "github.com/go-wyvern/go2wasm/event")
 var hits int32
 func Init(){ event.On(9,func(){hits++}) }
 func Hits()int32 { return hits }
 func Collect(){ runtime.GC() }
 func Wait(id uint32)float64{return event.Wait(id)}`))
	if err != nil {
		t.Fatal(err)
	}
	script, err := e.CompileGuest(files(`package main
 import ("host";"github.com/go-wyvern/go2wasm/event")
 type worker interface { Run(int32) int32 }
 type W struct { n int32 }
 var total int32
 func(w *W)Run(n int32)int32{
    total+=n
    delta:=host.Wait(42)
    if delta == -7.5 { total+=w.n }
    return total
 }
 func launch(w worker,n int32){go w.Run(n)}
 func after(n int32){total+=n}
 func Setup(){
   v:=int32(2)
   launch(&W{n:100},v)
   go func(x int32){
      total+=x
      event.Wait(7)
      total+=v
      go after(1000)
   }(v)
   v=10
 }
 func Total()int32{return total}
 func main(){}`), host)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	h := openHost(t, host)
	g := loadGuest(t, h, script)
	if _, err := h.Call(ctx, "Init"); err != nil {
		t.Fatal(err)
	}
	if _, err := g.Call(ctx, "Setup"); err != nil {
		t.Fatal(err)
	}
	checkCall(t, g, "Total", 0)
	for _, step := range []struct {
		id    uint32
		value float64
		want  uint64
	}{
		{9, 0, 4}, {8, 1, 4}, {42, -7.5, 104}, {42, -7.5, 104}, {7, 0, 114}, {9, 0, 1114}, {9, 0, 1114},
	} {
		if _, err := h.Call(ctx, "Collect"); err != nil {
			t.Fatal(err)
		}
		if err := g.Dispatch(ctx, step.id, step.value); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "Total", step.want)
	}
	checkCall(t, h, "Hits", 0)
	if err := h.Dispatch(ctx, 9, 1); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Hits", 1)
}

// A channel retains its buffered payload after the creating guest unloads.
// Type identity includes the direction and element type, but not aliases.
func TestLinkSharedChannel(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package service
import "runtime"
type Packet struct { Label string; Code int32 }
type Message = Packet
var saved <-chan *Packet
func Save(c chan *Message) any { saved = c; return c }
func Read() int32 {
    runtime.GC()
    if len(saved) != 1 || cap(saved) != 2 { return -1 }
    p := <-saved
    if p.Label != "guest" { return -2 }
    if v, ok := <-saved; ok || v != nil { return -3 }
    return p.Code
}`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "host"
func Store() bool {
    c := make(chan *host.Packet, 2)
    box := host.Save(c)
    ch, ok := box.(chan *host.Packet)
    _, send := box.(chan<- *host.Packet)
    _, recv := box.(<-chan *host.Packet)
    _, other := box.(chan host.Packet)
    if !ok || send || recv || other || ch != c { return false }
    keys := map[any]bool{c:true}
    if !keys[box] || keys[(<-chan *host.Packet)(c)] { return false }
    var out chan<- *host.Packet = ch
    out <- &host.Packet{Label:"guest", Code:42}
    close(out)
    return true
}`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	checkCall(t, g, "Store", 1)
	if err := g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 42)
}

// A guest can suspend inside host code. A later event in the same dispatch
// wakes the receiver. Closing the guest must unlink every pending select arm.
func TestLinkChannelWake(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package service
import "runtime"
var a, b = make(chan int32), make(chan int32)
func Read() int32 {
    select { case x := <-a: return x; case y := <-b: return y+1 }
}
func Send(out chan<- int32, x int32) { out <- x }
func B() chan int32 { return b }
func Waiting() bool {
    runtime.GC()
    select { case a <- 1: case b <- 2: default: return false }
    return true
}
func Collect() { runtime.GC() }`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import ("host"; "github.com/go-wyvern/go2wasm/event")
var total int32
func Setup() {
    go func() { total += host.Read() }()
    event.Once(7, func() { host.Send(host.B(), 41) })
}
func Total() int32 { return total }
func RoundTrip(n int32) int32 {
    go host.Send(host.B(), n)
    return host.Read()
}`), host)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	checkCall(t, g, "RoundTrip", 10, 9)
	park := func() {
		t.Helper()
		if _, err := g.Call(ctx, "Setup"); err != nil {
			t.Fatal(err)
		}
		if err := g.Dispatch(ctx, 0, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := h.Call(ctx, "Collect"); err != nil {
			t.Fatal(err)
		}
	}
	park()
	checkCall(t, g, "Total", 0)
	if err := g.Dispatch(ctx, 7, 0); err != nil {
		t.Fatal(err)
	}
	checkCall(t, g, "Total", 42)
	checkCall(t, h, "Waiting", 0)
	park()
	if err := g.Close(ctx); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Waiting", 0)
}

// A continuously polling task must return control to the host so a
// later event can stop it. No event handler runs twice in a single turn.
func TestLinkChannelBudget(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files("package host; func Value() int32 {return 1}"))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "github.com/go-wyvern/go2wasm/event"
var ticks,stopped int32
func Setup(){
    stop:=make(chan struct{})
    event.On(1,func(){ticks++})
    event.Once(2,func(){close(stop)})
    go func(){
        for i:=0;i<200000;i++ {
            select {case <-stop: stopped=1;return; default:}
        }
        stopped=-1
    }()
}
func State() int32 { return ticks*10+stopped }`), host)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	if _, err := g.Call(ctx, "Setup"); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][2]uint32{{1, 10}, {2, 11}, {1, 21}} {
		if err := g.Dispatch(ctx, step[0], 0); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "State", uint64(step[1]))
	}
}

// Iterators and their backing data must survive both suspension and GC.
func TestLinkRangeResume(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
import "runtime"
func Collect(){runtime.GC()}`))
	if err != nil {
		t.Fatal(err)
	}
	script, err := e.CompileGuest(files(`package main
import "github.com/go-wyvern/go2wasm/event"
var total int32
func count[T comparable](a []T)map[T]int32{
	m:=make(map[T]int32)
	for _,x:=range a{m[x]++}
	return m
}
func main(){
	go func(){
		s:=string([]byte("水a水"))
		m:=count([]rune(s))
		for _,r:=range s{
			event.Wait(1)
			total+=m[r]
		}
		for k,v:=range m{
			event.Wait(2)
			if m[k]==v{total+=10}
		}
	}()
}
func Total() int32{return total}`), host)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	h := openHost(t, host)
	g := loadGuest(t, h, script)
	if _, err := g.Call(ctx, "main"); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][2]uint32{{0, 0}, {1, 2}, {1, 3}, {1, 5}, {2, 15}, {2, 25}, {2, 25}} {
		if _, err := h.Call(ctx, "Collect"); err != nil {
			t.Fatal(err)
		}
		if err := g.Dispatch(ctx, step[0], 0); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "Total", uint64(step[1]))
	}
}

// Panic payloads, pending arguments and named results can belong to
// different modules. Exercise both directions on the same shared heap.
func TestLinkUnwind(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
import "runtime"
type Fault struct { Code int32 }
func Collect(){ runtime.GC() }
func Fail(code int32){
    defer Collect()
    panic(&Fault{code})
}
func Catch(callback func()) (code int32) {
    defer func(){
        runtime.GC()
        code = recover().(*Fault).Code
    }()
    callback()
    return -1
}`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import ("host"; "github.com/go-wyvern/go2wasm/event")
var trace int32
func Trace() int32 { return trace }
func FromHost(code int32) (n int32) {
    defer func(){ n++ }()
    defer func(){
        host.Collect()
        n = recover().(*host.Fault).Code
    }()
    host.Fail(code)
    return -1
}
func FromCallback(code int32) int32 {
    return host.Catch(func(){
        defer host.Collect()
        panic(&host.Fault{Code:code})
    }) + 1
}
func mark(n *int32) { trace = trace*10 + *n }
func record() {
    host.Collect()
    trace = recover().(*host.Fault).Code
}
func Setup(){
    event.Once(1,func(){
        n:=int32(2)
        defer mark(&n)
        defer record()
        host.Fail(int32(event.Wait(2)))
        trace = -1
    })
}
func Fail(){ host.Fail(7) }`), host)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	top, _ := h.mod.Memory().ReadUint32Le(runtime.ShadowTop)
	checkCall(t, g, "FromHost", 42, 41)
	checkCall(t, g, "FromCallback", 43, 42)
	if _, err := g.Call(ctx, "Setup"); err != nil {
		t.Fatal(err)
	}
	// A yield must keep both deferred calls pending. An unrelated event
	// cannot trigger them, and resuming a completed task cannot repeat them.
	for _, step := range [][2]uint32{{1, 0}, {9, 0}, {2, 42}, {2, 42}} {
		if _, err := h.Call(ctx, "Collect"); err != nil {
			t.Fatal(err)
		}
		if err := g.Dispatch(ctx, step[0], 4); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "Trace", uint64(step[1]))
	}
	if after, _ := h.mod.Memory().ReadUint32Le(runtime.ShadowTop); after != top {
		t.Fatalf("unwind leaked a shadow frame: %d -> %d", top, after)
	}
	if err := g.Close(ctx); err != nil {
		t.Fatal(err)
	}
	other := loadGuest(t, h, guest)
	checkCall(t, other, "Trace", 0)
	checkCall(t, other, "FromHost", 45, 44)
	if _, err := other.Call(ctx, "Fail"); err == nil || h.rt != nil || other.mod != nil {
		t.Fatalf("uncaught panic did not close the shared group: %v", err)
	}
}

func TestLinkInitGoexit(t *testing.T) {
	e := New()
	aborted, err := e.CompileHost(files(`package host
import "runtime"
func init(){ runtime.Goexit() }
func Value() int32 {return 1}`))
	if err != nil {
		t.Fatal(err)
	}
	if h, err := e.NewHost(t.Context(), aborted); err == nil {
		h.Close(t.Context())
		t.Fatal("published a host whose initializer called Goexit")
	}
	host, err := e.CompileHost(files("package host; func Value() int32 {return 1}"))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import ("host"; "runtime")
func init(){ runtime.Goexit() }
func Value() int32 {return host.Value()}`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	if _, err := h.Load(t.Context(), guest); err == nil || h.rt != nil {
		t.Fatalf("guest init Goexit did not close the shared group: %v", err)
	}
}

func TestLinkInitPanic(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files("package host; func Fail(){ panic(9) }"))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "host"
func init(){host.Fail()}
func main(){}`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	if _, err := h.Load(t.Context(), guest); err == nil || h.rt != nil {
		t.Fatalf("uncaught initializer panic did not close the shared group: %v", err)
	}
}

// A panic may be parked in a deferred call while another event runs.
// Resuming must not call the deferred function from the beginning.
func TestLinkSuspendDuringUnwind(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
import ("runtime"; "github.com/go-wyvern/go2wasm/event")
func Collect(){runtime.GC()}
func Pause(){event.Wait(2)}
func Catch(callback func()) (v int32){
	defer func(){
		Pause()
		runtime.GC()
		v=recover().(int32)
	}()
	callback()
	return -1
}`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import ("host"; "github.com/go-wyvern/go2wasm/event")
var n int32
func Value() int32{return n}
func Setup(){
	event.Once(1,func(){
		defer func(){n++}()
		defer func(){
			n+=10
			event.Wait(4)
			host.Collect()
			n+=recover().(int32)
		}()
		n=host.Catch(func(){panic(int32(7))})
		panic(int32(80))
	})
	event.On(3,func(){
		defer func(){if recover()!=nil{n=-1}}()
		n++
	})
}`), host)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	if _, err := g.Call(ctx, "Setup"); err != nil {
		t.Fatal(err)
	}
	for _, step := range [][2]uint32{{1, 0}, {3, 1}, {2, 17}, {3, 18}, {4, 99}, {4, 99}} {
		if _, err := h.Call(ctx, "Collect"); err != nil {
			t.Fatal(err)
		}
		if err := g.Dispatch(ctx, step[0], 0); err != nil {
			t.Fatal(err)
		}
		checkCall(t, g, "Value", uint64(step[1]))
		for _, addr := range []uint32{runtime.Handlers, runtime.Recovering, runtime.Pending, runtime.Fault} {
			if v, _ := h.mod.Memory().ReadUint32Le(addr); v != 0 {
				t.Fatalf("event %d left %d at %d", step[0], v, addr)
			}
		}
	}
}

// Repeated handoffs should reuse saved frames after a task resumes.
// Recursion at alternating depths also exercises different spare lists.
func TestLinkChannelFrameReuse(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
func Identity(x int) int { return x }`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import ("runtime";"host")
func send(c chan int, n, depth int) {
    if depth > 0 { send(c,n,depth-1); return }
    c <- host.Identity(n)
}
func Check() bool {
    ch := make(chan int)
    go func(){
        for i:=0; i<512; i++ { send(ch,i,i%3) }
    }()
    for i:=0;i<512;i++ {
        if i%47==0 {runtime.GC()}
        if <-ch!=i {return false}
    }
    return true
}
func Reuse() bool {
    ch := make(chan int)
    go func(){
        for i:=0; i<512; i++ { send(ch,i,2) }
    }()
    var m runtime.MemStats
    runtime.ReadMemStats(&m)
    before := m.Mallocs
    for i:=0; i<512; i++ {
        if <-ch != i {return false}
    }
    runtime.ReadMemStats(&m)
    // A stable call chain needs only the initial frames and wait record.
    return m.Mallocs-before < 16
}
var words = []int{7}
func change() int {words=[]int{9}; return 0}
func get(i int) byte { var z [512]byte; return z[i] }
func Values() bool {
    var z [512]byte
    z[33]=42
    _ = new([512]byte)
    return get(33)==0 && z[33]==42 && words[change()]==7 && words[0]==9
}`), host)
	if err != nil {
		t.Fatal(err)
	}
	g := loadGuest(t, openHost(t, host), guest)
	checkCall(t, g, "Check", 1)
	checkCall(t, g, "Values", 1)
	checkCall(t, g, "Reuse", 1)
}

// Each branch owns different live pointers and tuple values when the receive
// suspends. The back edge swaps two values and carries a third through the phi.
func TestLinkDisjointSuspendedLocals(t *testing.T) {
	var branches strings.Builder
	for i := 0; i < 16; i++ {
		fmt.Fprintf(&branches, `
        case %d:
            x, y := pair(a, b+%d)
            p := cell(x + y)
            v, ok := <-ch
            if !ok || v != i || *p != a+b+i || x != a || y != b+i {return -1}
            sum += *p + v`, i, i)
	}
	for _, bits := range []int{32, 64} {
		t.Run(fmt.Sprint(bits), func(t *testing.T) {
			e := New()
			e.IntBits = bits
			host, err := e.CompileHost(files(`package service
import "runtime"
func cell(x int32) *int32 {return &x}
func pair(x,y int32) (int32,int32) {return x,y}
func Run() int32 {
    ch := make(chan int32)
    go func(){for i:=int32(0); i<16; i++ {runtime.GC(); ch<-i}}()
    a, b, sum := int32(2), int32(5), int32(0)
    for i:=int32(0); i<16; i++ {
        switch i {` + branches.String() + `
        }
        a,b=b,a
    }
    return sum
}`))
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import "host"
func Check() int32 {return host.Run()}`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			g := loadGuest(t, h, guest)
			checkCall(t, g, "Check", 16*7+2*120)
		})
	}
}

func TestSharedRuntimePanicFunctions(t *testing.T) {
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			builder := New()
			builder.IntBits = bits
			builder.Packages = map[string]map[string][]byte{"example.org/service": files(`package service
import ("reflect";"runtime")
var saved runtime.Error
func Capture(fn func()) (ok bool) {
	defer func(){
		err,yes:=recover().(runtime.Error)
		if yes { saved=err;ok=reflect.TypeOf(err).PkgPath()=="runtime" }
	}()
	fn()
	return false
}
func Saved() bool {
	runtime.GC()
	return saved!=nil && saved.Error()=="runtime error: index out of range [1] with length 0"
}
`)}
			host, err := builder.CompileHostPackages(files(`package main
import "example.org/service"
func main(){}
func Saved() bool {return service.Saved()}
`), "example.org/service")
			if err != nil {
				t.Fatal(err)
			}
			contract, err := linker.Read(host, linker.Host)
			if err != nil {
				t.Fatal(err)
			}
			if len(contract.RuntimeFunctions) != 6 {
				t.Fatalf("runtime functions=%v", contract.RuntimeFunctions)
			}
			guest, err := New().CompileGuest(files(`package main
import ("example.org/service";"runtime")
func fault() {var data []byte;_ = data[1]}
func Run() bool {return service.Capture(fault)}
func Trace() (ok bool) {
	defer func(){
		_,file,line,yes:=runtime.Caller(2)
		ok=yes && file=="guest-panic.go" && line==41 && recover()=="trace"
	}()
//line guest-panic.go:41
	panic("trace")
}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			g := loadGuest(t, h, guest)
			checkCall(t, g, "Run", 1)
			checkCall(t, g, "Trace", 1)
			if err := g.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			checkCall(t, h, "Saved", 1)
		})
	}
}
