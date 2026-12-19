package go2wasm

import (
	"bytes"
	"context"
	"errors"
	stdruntime "runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm/internal/runtime"
)

// Exercise both directions of object ownership and a real guest → host →
// guest indirect call. The host can outlive the guest that created a Cell.
const hostSource = `package services
import "runtime"
type Cell struct { Value int32 }
var saved *Cell
var callback func(*Cell,int32) int32
var total int32
func NewCell() *Cell { return &Cell{Value:1} }
func Hold(c *Cell) { saved=c }
func Read() int32 { runtime.GC(); return saved.Value }
func Forget() { saved=nil; runtime.GC() }
func Total() int32 { return total }
func Apply(fn func(*Cell,int32) int32,c *Cell,n int32) int32 {
    callback=fn
    runtime.GC()
    total+=n
    return fn(c,n)
}
func Fire(n int32) int32 {return callback(saved,n)}
func Twice(n int64) int64 {return n*2}
func Transform() func(int64) int64 { return Twice }
`
const guestSource = `package main
import ("host"; "runtime")
var local=host.NewCell()
var own host.Cell
func advance(c *host.Cell, n int32) int32 {
    runtime.GC()
    c.Value+=n
    return c.Value
}
func Step(n int32) int32 { return host.Apply(advance,local,n) }
func Pin(n int32) { own.Value=n; host.Hold(&own) }
func Wide(n int64) int64 {f:=host.Transform(); return f(n)}
func main() {}
`

func files(src string) map[string][]byte { return map[string][]byte{"main.go": []byte(src)} }

func buildPair(t *testing.T) ([]byte, []byte) {
	t.Helper()
	e := New()
	host, err := e.CompileHost(files(hostSource))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(guestSource), host)
	if err != nil {
		t.Fatal(err)
	}
	return host, guest
}
func openHost(t *testing.T, b []byte) *Host {
	t.Helper()
	h, err := New().NewHost(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { h.Close(context.Background()) })
	return h
}
func loadGuest(t *testing.T, h *Host, b []byte) *Guest {
	t.Helper()
	g, err := h.Load(t.Context(), b)
	if err != nil {
		t.Fatal(err)
	}
	return g
}

type caller interface {
	Call(context.Context, string, ...uint64) ([]uint64, error)
}

func checkCall(t *testing.T, c caller, name string, want uint64, args ...uint64) {
	t.Helper()
	got, err := c.Call(t.Context(), name, args...)
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("%s%v = %v, %v, want %d", name, args, got, err, want)
	}
}

func TestLink(t *testing.T) {
	ctx := t.Context()
	host, guest := buildPair(t)
	h := openHost(t, host)
	a, b := loadGuest(t, h, guest), loadGuest(t, h, guest)
	if a.mod.ExportedMemory("memory") != h.mod.Memory() || b.mod.ExportedMemory("memory") != h.mod.Memory() {
		t.Fatal("guests do not share host memory")
	}
	checkCall(t, a, "Step", 6, 5)
	checkCall(t, b, "Step", 8, 7)
	checkCall(t, a, "Step", 9, 3)
	checkCall(t, b, "Wide", 1<<40, 1<<39)
	checkCall(t, h, "Total", 15)
	if _, err := a.Call(ctx, "Pin", 42); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Call(ctx, "Step", 1); err == nil {
		t.Fatal("closed guest still callable")
	}
	checkCall(t, h, "Read", 42)
	// The replacement uses a different implementation. B's local pointer
	// and the escaped address in A's old globals must both stay valid.
	src := strings.Replace(guestSource, "c.Value+=n", "c.Value+=n*10", 1)
	replacement, err := New().CompileGuest(files(src), host)
	if err != nil {
		t.Fatal(err)
	}
	c := loadGuest(t, h, replacement)
	checkCall(t, c, "Step", 21, 2)
	checkCall(t, b, "Step", 10, 2)
	checkCall(t, h, "Total", 19)
	checkCall(t, h, "Read", 42)
	if err := b.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Call(ctx, "Forget"); err != nil {
		t.Fatal(err)
	}
	if live, _ := h.mod.Memory().ReadUint32Le(runtime.LiveBlocks); live != 0 {
		t.Fatalf("leaked %d blocks after unload", live)
	}
}

func TestLinkStaleCallback(t *testing.T) {
	host, guest := buildPair(t)
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	if _, err := g.Call(t.Context(), "Pin", 10); err != nil {
		t.Fatal(err)
	}
	checkCall(t, g, "Step", 4, 3)
	checkCall(t, h, "Fire", 11, 1)
	if err := g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Occupy the same table range. An old callback must not reach the new guest.
	other := loadGuest(t, h, guest)
	if _, err := h.Call(t.Context(), "Fire", 1); err == nil {
		t.Fatal("retired callback invoked a replacement guest")
	}
	if _, err := other.Call(t.Context(), "Step", 1); err == nil {
		t.Fatal("trap did not invalidate shared state")
	}
}

func TestLinkCompatibility(t *testing.T) {
	ctx := t.Context()
	host, guest := buildPair(t)
	e := New()
	if _, err := e.CompileGuest(files(`package bad; import "host"; func F(){host.Missing()}`), host); err == nil {
		t.Fatal("missing host symbol")
	}
	if _, err := e.CompileGuest(files(guestSource), guest); err == nil {
		t.Fatal("accepted guest as host")
	}
	// Preserve the raw i32 signatures but change the layout behind *Cell.
	other, err := e.CompileHost(files(strings.Replace(hostSource, "Value int32", "Extra int64; Value int32", 1)))
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, other)
	if _, err := h.Load(ctx, guest); err == nil {
		t.Fatal("accepted incompatible struct layout")
	}
	// An implementation change alone must not invalidate the same guest.
	updated, err := e.CompileHost(files(strings.Replace(hostSource, "Value:1", "Value:100", 1)))
	if err != nil {
		t.Fatal(err)
	}
	h = openHost(t, updated)
	// Simulate a missing function import with an otherwise intact contract.
	bad := bytes.Replace(guest, []byte("NewCell"), []byte("OldCell"), 1)
	if _, err := h.Load(ctx, bad); err == nil {
		t.Fatal("missing import reached initialization")
	}
	for _, name := range []string{"memory", "__indirect_function_table"} {
		broken := bytes.Replace(guest, []byte(name), bytes.Repeat([]byte{'?'}, len(name)), 1)
		if _, err := h.Load(ctx, broken); err == nil {
			t.Fatalf("bad %s import accepted", name)
		}
	}
	g := loadGuest(t, h, guest)
	if _, err := g.Call(ctx, "Step"); err == nil {
		t.Fatal("wrong arity")
	}
	if _, err := g.Call(ctx, "__go2wasm_close"); err == nil {
		t.Fatal("internal export available through SDK")
	}
	checkCall(t, g, "Step", 105, 5)
	if err := h.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if g.mod != nil || g.compiled != nil {
		t.Fatal("closed guest retains the host memory or compiled code")
	}
	if _, err := g.Call(ctx, "Step", 1); err == nil {
		t.Fatal("guest usable after host close")
	}
}

func TestLinkRepeatedUnload(t *testing.T) {
	host, guest := buildPair(t)
	h := openHost(t, host)
	mem := h.mod.Memory()
	initial := mem.Size()
	for i := 0; i < 100; i++ {
		previous := h.idle.mod
		g := loadGuest(t, h, guest)
		if i != 0 && previous != g.mod {
			t.Fatal("identical guest reload retained another VM")
		}
		checkCall(t, g, "Step", 2, 1)
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	checkCall(t, h, "Total", 100)
	cycles, _ := mem.ReadUint32Le(runtime.Collections)
	live, _ := mem.ReadUint32Le(runtime.LiveBlocks)
	t.Logf("100 reloads: cycles=%d live=%d bytes=%d -> %d", cycles, live, initial, mem.Size())
	if cycles < 300 || live != 0 || initial != mem.Size() {
		t.Fatal("expected collection and memory reuse across unloads")
	}
}

func TestLinkHostCallbackLifetime(t *testing.T) {
	ctx := t.Context()
	e := New()
	host, err := e.CompileHost(files(`package service
var current func(int32) int32
func Set(fn func(int32) int32){ current=fn }
func Inc(x int32)int32{return x+1}
func Fire()int32{return current(2)}
`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "host"
func Install(){host.Set(host.Inc)}
`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	if _, err := g.Call(ctx, "Install"); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(ctx); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Fire", 3)
}

func TestLinkCancelCallback(t *testing.T) {
	if stdruntime.GOARCH == "wasm" {
		t.Skip("a CPU-bound Wasm loop blocks JS timers")
	}
	e := New()
	host, err := e.CompileHost(files(`package host
func Apply(f func()){f()}`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "host"
func loop(){for{}}
func Run(){host.Apply(loop)}`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	if _, err := g.Call(ctx, "Run"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("cancel callback: %v", err)
	}
}

func TestLinkSharedSlice(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package service
import "runtime"
type Item struct { Kind byte; Score int64 }
var keep []Item
func Save(items []Item) {
    keep=items[1:]
    runtime.GC()
    keep[0].Score++
}
func Read() int64 {runtime.GC();return keep[0].Score+int64(keep[0].Kind)}
`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "host"
func Store() int64 {
    items:=make([]host.Item,2)
    items[1]=host.Item{Kind:2,Score:39}
    host.Save(items)
    return items[1].Score
}
`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	checkCall(t, g, "Store", 40)
	if err := g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 42)
}

func TestLinkCapacity(t *testing.T) {
	ctx := t.Context()
	e := New()
	host, err := e.CompileHost(files("package host"))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files("package main; var n int; func Next() int {n++;return n}"), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	active := make([]*Guest, runtime.MaxGuests)
	for i := range active {
		active[i] = loadGuest(t, h, guest)
	}
	if _, err := h.Load(ctx, guest); err == nil {
		t.Fatal("too many guests accepted")
	}
	checkCall(t, active[0], "Next", 1)
	checkCall(t, active[1], "Next", 1)
	if err := active[0].Close(ctx); err != nil {
		t.Fatal(err)
	}
	checkCall(t, loadGuest(t, h, guest), "Next", 1)
	checkCall(t, active[1], "Next", 2)
}
