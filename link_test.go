package go2wasm

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	stdruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
	"github.com/go-wyvern/go2wasm/testdata/compat"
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

func TestHostJavaScript(t *testing.T) {
	e := New()
	host, err := e.CompileHost(map[string][]byte{"host.go": []byte(`package host
import ("syscall/js"; "runtime")
var total=js.Global().Get("Number").Invoke("40").Int()
var cb=js.FuncOf(func(this js.Value, args []js.Value) any {
	total+=args[0].Int()
	return total
})
func Plus(v int32) int32 { runtime.GC(); return int32(cb.Invoke(v).Int()) }
func Spin() { js.Global().Get("Function").New("for(;;){}").Invoke() }
`)})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.CompileGuest(map[string][]byte{"bad.go": []byte(`package main
import "syscall/js"
func main() { js.Global().Call("alert") }
`)}, host)
	if err == nil || !strings.Contains(err.Error(), "syscall/js requires") {
		t.Fatalf("direct guest syscall/js import: %v", err)
	}
	guest, err := e.CompileGuest(map[string][]byte{"guest.go": []byte(`package main
import "host"
func Step(v int32) int32 { return host.Plus(v) }
func main() {}
`)}, host)
	if err != nil {
		t.Fatal(err)
	}
	if stdruntime.GOOS == "js" {
		return // The browser SDK uses its own JavaScript bridge.
	}
	ctx, cancel := context.WithCancel(t.Context())
	h, err := e.NewHost(ctx, host)
	cancel() // The registered callback must outlive its initial context.
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(t.Context())
	for _, want := range []uint64{42, 44} {
		g, err := h.Load(t.Context(), guest)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := g.Call(t.Context(), "Step", 2); err != nil || len(got) != 1 || got[0] != want {
			t.Fatalf("callback returned %v, %v; want %d", got, err, want)
		}
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel = context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := h.Call(ctx, "Spin"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("JS cancellation: %v", err)
	}
}

// The dynamic value belongs to the host even if a guest constructed the
// interface. Its pointer-to-value and promoted method wrappers must too.
func TestLinkHostInterfaceAfterUnload(t *testing.T) {
	const service = `package service
import "runtime"
type Item struct { Value int32 }
func (i Item) Read() int32 { return i.Value }
type Holder struct { Item }
type Reader interface { Read() int32 }
var saved Reader
func New() any { return &Item{40} }
func Hold(v Reader) { saved=v }
func Read() int32 { runtime.GC(); return saved.Read() }
`
	const script = `package main
import "host"
func Pin() {
    v:=host.New().(*host.Item)
    host.Hold(v)
    v.Value+=2
}
func Promote() { host.Hold(&host.Holder{Item:host.Item{Value:43}}) }
`
	e := New()
	host, err := e.CompileHost(files(service))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(script), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	for name, want := range map[string]uint64{"Pin": 42, "Promote": 43} {
		g := loadGuest(t, h, guest)
		if _, err := g.Call(t.Context(), name); err != nil {
			t.Fatal(err)
		}
		checkCall(t, h, "Read", want)
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		checkCall(t, h, "Read", want)
	}
}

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

func TestPrepareGuest(t *testing.T) {
	e := New()
	host, err := e.CompileHost(map[string][]byte{"host.go": []byte(hostSource)})
	if err != nil {
		t.Fatal(err)
	}
	e.Packages = map[string]map[string][]byte{
		"lib": {"lib.go": []byte(`package lib
import ("host"; "math")
func Twice(n int64) int64 { return host.Twice(int64(math.Abs(float64(n)))) }`)},
		"extra": {"extra.go": []byte(`package extra
func Value() int64 { return -21 }`)},
	}
	files := map[string][]byte{"main.go": []byte(`package main
import ("lib"; "extra")
func Answer() int64 { return lib.Twice(extra.Value()) }`)}
	want, err := e.CompileGuest(files, host)
	if err != nil {
		t.Fatal(err)
	}
	compile, err := e.PrepareGuest(host, "lib", "lib")
	if err != nil {
		t.Fatal(err)
	}
	got, err := compile(files)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("prepared and direct builds differ: %v", err)
	}
	if _, err := compile(files); err == nil {
		t.Fatal("reused a completed guest build")
	}
	if _, err := e.PrepareGuest(host, "missing"); err == nil {
		t.Fatal("prepared a missing dependency")
	}
	bad, err := e.PrepareGuest(host)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bad(nil); err == nil {
		t.Fatal("accepted an empty guest")
	}
	if _, err := bad(files); err == nil {
		t.Fatal("reused a failed guest build")
	}
}

func TestPrepareGuests(t *testing.T) {
	e := New()
	host, err := e.CompileHost(map[string][]byte{"host.go": []byte(hostSource)})
	if err != nil {
		t.Fatal(err)
	}
	e.Packages = map[string]map[string][]byte{
		"lib": {"lib.go": []byte(`package lib
import ("host"; "unsafe")
var X = host.Twice(2)
func Add[T ~int64](n T) int64 { return int64(n) + X + int64(unsafe.Sizeof(n)) }`)},
		"extra": {"extra.go": []byte("package extra; const Value = 12")},
	}
	if _, err := e.PrepareGuests(host, "missing"); err == nil {
		t.Fatal("accepted invalid dependency")
	}
	if _, err := e.PrepareGuests(nil); err == nil {
		t.Fatal("accepted invalid host")
	}
	compile, err := e.PrepareGuests(host, "lib", "github.com/go-wyvern/go2wasm/event")
	if err != nil {
		t.Fatal(err)
	}
	a := `package main; import "lib"; func Answer() int64 {return lib.Add(int64(3))}`
	b := `package main; import ("extra"; "lib"); func Answer() int64 {return lib.Add(int64(extra.Value))}`
	bad := `package main; import _ "bad"`
	for _, src := range []string{a, b, bad, a, b} {
		files := map[string][]byte{"main.go": []byte(src)}
		want, expected := e.CompileGuest(files, host)
		got, err := compile(files)
		if (expected == nil) != (err == nil) || !bytes.Equal(got, want) {
			t.Fatalf("build %q differs from direct compile: %v vs %v", src, err, expected)
		}
		if (expected != nil) != (src == bad) {
			t.Fatalf("unexpected result for %q: %v", src, expected)
		}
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

func TestLinkGuestMain(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
func Invoke(f func()) { f() }
`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
var calls int32
func main() { calls++ }
func Calls() int32 { return calls }
`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	handle := func(g *Guest) uint64 {
		t.Helper()
		global := g.mod.ExportedGlobal(wasm.GuestMain)
		if global == nil || global.Get()&runtime.Named == 0 {
			t.Fatal("expected a named function handle for main")
		}
		return global.Get()
	}
	a, b := loadGuest(t, h, guest), loadGuest(t, h, guest)
	old := handle(a)
	checkCall(t, a, "Calls", 0)
	if _, err := h.Call(t.Context(), "Invoke", handle(b)); err != nil {
		t.Fatal(err)
	}
	checkCall(t, b, "Calls", 1)
	checkCall(t, a, "Calls", 0)
	global := a.mod.ExportedGlobal(wasm.GuestMain)
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if global.Get() != 0 {
		t.Fatal("detached guest retained its main handle")
	}
	reloaded := loadGuest(t, h, guest)
	if _, err := h.Call(t.Context(), "Invoke", handle(reloaded)); err != nil {
		t.Fatal(err)
	}
	checkCall(t, reloaded, "Calls", 1)
	if _, err := h.Call(t.Context(), "Invoke", old); err == nil {
		t.Fatal("retired main handle reached the reloaded guest")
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
	// A v3 participant lacks channel wait queues and scheduler helpers.
	legacy := func(m []byte) []byte {
		return bytes.Replace(m, []byte(`"version":4`), []byte(`"version":3`), 1)
	}
	if _, err := e.CompileGuest(files(guestSource), legacy(host)); err == nil || !strings.Contains(err.Error(), "ABI v4") {
		t.Fatalf("old host contract: %v", err)
	}
	if _, err := h.Load(ctx, legacy(guest)); err == nil || !strings.Contains(err.Error(), "ABI v4") {
		t.Fatalf("old guest contract: %v", err)
	}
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

// Exercise two live guests with 2048 distinct callbacks under go2wasm_wide.
// The compiler also emits internal callbacks, which share this budget.
func TestLinkCallbackCapacity(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files("package host; func Call(f func() int32) int32 { return f() }"))
	if err != nil {
		t.Fatal(err)
	}
	var src strings.Builder
	src.WriteString(`package main
import "host"
var bias int32
`)
	const n = runtime.GroupSize / 2
	add := func(start int) {
		for i := range n {
			fmt.Fprintf(&src, "func F%d(add int32) int32 { bias += add; return host.Call(func() int32 { return bias + %d }) }\n", start+i, start+i)
		}
	}
	add(0)
	guest, err := e.CompileGuest(files(src.String()), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	a, b := loadGuest(t, h, guest), loadGuest(t, h, guest)
	last := fmt.Sprintf("F%d", n-1)
	checkCall(t, a, last, n, 1)
	checkCall(t, b, last, n+1, 2)
	checkCall(t, a, "F0", 1, 0)
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, b, last, n+1, 0)
	add(n)
	if _, err := e.CompileGuest(files(src.String()), host); err == nil || !strings.Contains(err.Error(), "too many callbacks") {
		t.Fatalf("expected callback limit, got %v", err)
	}
}

// Fill the first two host slots that a guest would otherwise claim. A
// guest must be able to pass both host callbacks and its own to the host.
func TestLinkLargeHost(t *testing.T) {
	var src strings.Builder
	src.WriteString(`package host
func Invoke(f func() int32) int32 {return f()}
func Private() int32 {return Invoke(func() int32 {return 9})}
`)
	const n = runtime.GroupSize
	for i := 1; i <= n+1; i++ {
		fmt.Fprintf(&src, "func F%05d() int32 {return %d}\n", i, i)
	}
	e := New()
	host, err := e.CompileHost(files(src.String()))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(fmt.Sprintf(`package main
import "host"
var count int32
func Step() int32 {
	return host.Invoke(host.F%05d) + host.Invoke(host.F%05d) +
		host.Invoke(func() int32 {count++;return count})
}
`, n, n+1)), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	first := loadGuest(t, h, guest)
	checkCall(t, first, "Step", 2*n+2)
	other := loadGuest(t, h, guest)
	for i := 2; i < runtime.MaxGuests-1; i++ {
		loadGuest(t, h, guest)
	}
	if _, err := h.Load(t.Context(), guest); err == nil || !strings.Contains(err.Error(), "guest limit") {
		t.Fatalf("reserved group counted as free: %v", err)
	}
	checkCall(t, first, "Step", 2*n+3)
	if err := first.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Private", 9)
	checkCall(t, loadGuest(t, h, guest), "Step", 2*n+2)
	checkCall(t, other, "Step", 2*n+2)
}

func TestLinkGroupSizeContract(t *testing.T) {
	host, guest := buildPair(t)
	h := openHost(t, host)
	other := func(module []byte, kind string) []byte {
		c, err := linker.Read(module, kind)
		if err != nil {
			t.Fatal(err)
		}
		if runtime.GroupSize == runtime.DefaultGroupSize {
			if c.GroupSize != 0 {
				t.Fatal("default v4 contract unexpectedly changed")
			}
			c.GroupSize = 4096
		} else {
			if c.GroupSize != 4096 {
				t.Fatalf("wide group size = %d", c.GroupSize)
			}
			c.GroupSize = 0
		}
		data, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return wasm.Encode(wasm.Module{Contract: data})
	}
	if _, err := New().CompileGuest(files(guestSource), other(host, linker.Host)); err == nil || !strings.Contains(err.Error(), "group size") {
		t.Fatalf("incompatible host layout: %v", err)
	}
	if _, err := h.Load(t.Context(), other(guest, linker.Guest)); err == nil || !strings.Contains(err.Error(), "group size") {
		t.Fatalf("incompatible guest layout: %v", err)
	}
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

func TestLinkMemoryLimit(t *testing.T) {
	const source = `package host
import "unsafe"
func Read(p uintptr) byte { return *(*byte)(unsafe.Pointer(p)) }
`
	for _, pages := range []int{0, wasm.MaxMemoryPages} {
		e := New()
		e.MaxMemoryPages = pages
		host, err := e.CompileHost(files(source))
		if err != nil {
			t.Fatal(err)
		}
		contract, err := linker.Read(host, linker.Host)
		if err != nil || contract.MaxMemoryPages != pages {
			t.Fatalf("memory contract: %+v, %v", contract, err)
		}
		guest, err := New().CompileGuest(files(`package main
import ("host"; "unsafe")
func Poke(p uintptr) byte { *(*byte)(unsafe.Pointer(p)) = 42; return host.Read(p) }
`), host)
		if err != nil {
			t.Fatal(err)
		}
		h := openHost(t, host)
		g := loadGuest(t, h, guest)
		memory := h.mod.Memory()
		// Grow only virtual pages, then touch one byte beyond the legacy cap.
		// The guest must import the host's actual maximum to attach at all.
		const beyondLegacy = wasm.LinkedMemoryPages + 1
		current, _ := memory.Grow(0)
		_, grew := memory.Grow(beyondLegacy - current)
		if grew != (pages != 0) {
			t.Fatalf("pages=%d: growth beyond 256 MiB = %v", pages, grew)
		}
		if grew {
			checkCall(t, g, "Poke", 42, wasm.LinkedMemoryPages*wasm.PageSize)
		}
	}
	for _, pages := range []int{-1, wasm.MaxMemoryPages + 1} {
		e := New()
		e.MaxMemoryPages = pages
		if _, err := e.CompileHost(files(source)); err == nil || !strings.Contains(err.Error(), "maximum memory pages") {
			t.Fatalf("invalid limit %d: %v", pages, err)
		}
	}
}

// Guest literals live in the guest's relocated data segment. A string held
// by the host must keep its bytes alive even if another guest takes the slot.
func TestLinkGuestLiterals(t *testing.T) {
	const service = `package service
import "runtime"
var label string
var value complex128
func Save(s string, z complex128) complex64 {
    label, value = s, z
    runtime.GC()
    return complex64(value)
}
func Label() string { runtime.GC(); return label }
func Read() int32 {
    runtime.GC()
    if label != "alpha\x00水" { return -1 }
    return int32(real(value) + imag(value))
}
`
	const script = `package main
import ("host"; "runtime")
func Store() bool {
    z := host.Save("alpha\x00水", 40+2i)
    runtime.GC()
    return z == 40+2i
}
func Check() bool {
    s := host.Label()
    runtime.GC()
    return s == "alpha\x00水"
}
`
	e := New()
	host, err := e.CompileHost(files(service))
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	for i, src := range []string{script, strings.Replace(script, "alpha", "omega", 1)} {
		guest, err := e.CompileGuest(files(src), host)
		if err != nil {
			t.Fatal(err)
		}
		g := loadGuest(t, h, guest)
		if i == 0 {
			checkCall(t, g, "Store", 1)
		}
		checkCall(t, g, "Check", 1)
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		checkCall(t, h, "Read", 42)
	}
}

// Restoring the literal image must precede package initialization, reflection,
// and GC. Reattaching the same module must relocate pointers and local type IDs
// for the new instance rather than retaining the prior instance's addresses.
func TestLinkPackedLiterals(t *testing.T) {
	text := strings.Repeat("\x00\xffλ\nbackward copies and literal bytes\x01", 300)
	for _, bits := range []int{32, 64} {
		t.Run(strconv.Itoa(bits), func(t *testing.T) {
			e := New()
			e.IntBits = bits
			host, err := e.CompileHost(files(`package host
import ("reflect"; "runtime")
var saved any
func Save(v any) { saved=v }
func Same(v any) bool { return reflect.TypeOf(saved)==reflect.TypeOf(v) }
func Read(v any) string { return reflect.ValueOf(v).MethodByName("Read").Call(nil)[0].String() }
func Collect() { runtime.GC() }
`))
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import "host"
const text = `+strconv.Quote(text)+`
type Item struct { Value int32 }
func (v Item) Read() string { if v.Value!=42 { panic("receiver") }; return text }
var initial = []byte(text)
func Check() uint32 {
    if string(initial)!=text || host.Read(Item{42})!=text { panic("literal image") }
    var sum uint32
    for _, b := range initial { sum=sum*33+uint32(b) }
    return sum
}
func Save() { host.Save(Item{42}) }
func Same() bool { return host.Same(Item{42}) }
`), host)
			if err != nil {
				t.Fatal(err)
			}
			var checksum uint32
			for _, b := range []byte(text) {
				checksum = checksum*33 + uint32(b)
			}
			h := openHost(t, host)
			for range 3 {
				g := loadGuest(t, h, guest)
				checkCall(t, g, "Check", uint64(checksum))
				checkCall(t, g, "Same", 0)
				if _, err := g.Call(t.Context(), "Save"); err != nil {
					t.Fatal(err)
				}
				checkCall(t, g, "Same", 1)
				if _, err := h.Call(t.Context(), "Collect"); err != nil {
					t.Fatal(err)
				}
				checkCall(t, g, "Check", uint64(checksum))
				if err := g.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestLinkSharedMap(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package service
import "runtime"
type Values map[string]complex128
var saved Values
func Keep(x Values) {
    saved = x
    runtime.GC()
    saved["origin"] += 1i
}
func Fetch() Values { runtime.GC(); return saved }
func Read() int32 {
    runtime.GC()
    if saved["literal"] != 5+8i { return -1 }
    z := saved["origin"]
    if len(saved) == 3 { z = saved["origin/next"] }
    return int32(real(z) + imag(z))
}
`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import ("host"; "runtime")
func Store() bool {
    x := host.Values{"origin": 39+1i, "literal": 5+8i}
    host.Keep(x)
    return x["origin"] == 39+2i
}
func insert(x host.Values, key string) { x[key+"/next"] = x[key] + 1 }
func Update() int {
    x := host.Fetch()
    insert(x, "origin")
    runtime.GC()
    return len(x)
}
`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	checkCall(t, g, "Store", 1)
	if err := g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 41)
	g = loadGuest(t, h, guest)
	checkCall(t, g, "Update", 3)
	if err := g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 42)
}

func TestSharedScalarKeys(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
import "runtime"
func ID()uint64{return runtime.GoroutineID()}
func Box(n uint64)any{return n}
func Pick(m map[any]int,k uint64)int{return m[k]}
`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := New().CompileGuest(files(`package main
 import("host";"runtime")
 func Check()bool {
  if host.ID()!=runtime.GoroutineID(){return false}
  m:=map[any]int{}
  for i:=0;i<350;i++ {m[host.Box(uint64(i)<<32)]=i+1}
  runtime.GC()
  for i:=0;i<350;i++ {k:=uint64(i)<<32;if m[k]!=i+1||host.Pick(m,k)!=i+1{return false}}
  return true
 }`), host)
	if err != nil {
		t.Fatal(err)
	}
	checkCall(t, loadGuest(t, openHost(t, host), guest), "Check", 1)
}

//go:embed testdata/compat/language.go
var languageSource []byte

// Compile exactly the source used by Go to build the reference functions.
// Compare the low word, including negative values. Each standalone call
// starts fresh, while all guest calls share one persistent runtime.
func TestLinkLanguageCompatibility(t *testing.T) {
	e := New()
	module, err := e.Compile("language.go", languageSource)
	if err != nil {
		t.Fatal("standalone compile: ", err)
	}
	host, err := e.CompileHost(files("package host"))
	if err != nil {
		t.Fatal("host compile: ", err)
	}
	guest, err := e.CompileGuest(map[string][]byte{"language.go": languageSource}, host)
	if err != nil {
		t.Fatal("guest compile: ", err)
	}
	g := loadGuest(t, openHost(t, host), guest)
	for _, probe := range []struct {
		name   string
		native func() int32
	}{
		{"Initialization", compat.Initialization},
		{"NestedShift", compat.NestedShift},
		{"Constants", compat.Constants},
		{"ShortCircuit", compat.ShortCircuit},
		{"NarrowArithmetic", compat.NarrowArithmetic},
		{"WideArithmetic", compat.WideArithmetic},
		{"BitClear", compat.BitClear},
		{"FloatConversion", compat.FloatConversion},
		{"ComplexNumbers", compat.ComplexNumbers},
		{"BuiltinBounds", compat.BuiltinBounds},
		{"ParallelAssignments", compat.ParallelAssignments},
		{"LabeledControl", compat.LabeledControl},
		{"Goto", compat.Goto},
		{"SwitchInit", compat.SwitchInit},
		{"LoopBindings", compat.LoopBindings},
		{"RangeBindings", compat.RangeBindings},
		{"RangeFunction", compat.RangeFunction},
		{"RangeReturn", compat.RangeReturn},
		{"RangeString", compat.RangeString},
		{"ConvertedStrings", compat.ConvertedStrings},
		{"NewExpression", compat.NewExpression},
		{"SliceToArray", compat.SliceToArray},
		{"SharedBacking", compat.SharedBacking},
		{"Overlap", compat.Overlap},
		{"ByteCopy", compat.ByteCopy},
		{"ArrayRange", compat.ArrayRange},
		{"TaggedStructs", compat.TaggedStructs},
		{"AggregateComparison", compat.AggregateComparison},
		{"MapOperations", compat.MapOperations},
		{"NilValues", compat.NilValues},
		{"MethodValues", compat.MethodValues},
		{"PromotedMethods", compat.PromotedMethods},
		{"TypeSwitch", compat.TypeSwitch},
		{"TypedNil", compat.TypedNil},
		{"GenericAlias", compat.GenericAlias},
		{"GenericFunctionValue", compat.GenericFunctionValue},
		{"GenericIdentity", compat.GenericIdentity},
		{"Variadic", compat.Variadic},
		{"TupleCalls", compat.TupleCalls},
		{"RecursiveClosure", compat.RecursiveClosure},
		{"NamedResult", compat.NamedResult},
		{"Recovery", compat.Recovery},
		{"ChannelRange", compat.ChannelRange},
		{"ChannelSelect", compat.ChannelSelect},
	} {
		t.Run(probe.name, func(t *testing.T) {
			want := uint64(uint32(probe.native()))
			got, err := e.Call(t.Context(), module, probe.name)
			if err != nil || len(got) != 1 || got[0] != want {
				t.Errorf("standalone = %v, %v, Go = %d", got, err, want)
			}
			checkCall(t, g, probe.name, want)
		})
	}
}

// Use Go literals for values whose types survive a %#v round trip. This
// exercises the guest's portable fmt against the Go toolchain running the test.
func TestLinkFormatCompatibility(t *testing.T) {
	cases := []struct {
		format string
		args   []any
	}{
		{"%+07d/%#x/%#O/%08b", []any{-456, 42, 8, 5}},
		{"%#U/%+q/%05c", []any{'猫', "猫", 65}},
		{"%-5.2s/%q/%# X", []any{"a🐱b", "a\n", []byte{0, 13, 255}}},
		{"%[1]*.[2]*[3]f/%%", []any{8, 3, 4.125}},
		{"%#x/%.3g/%+.2f", []any{2.5, 0.0006321, 1.25 - 3i}},
		{"%v/%#v/%q", []any{[]int{1, -2}, []any{"x", nil, true}, []string{"x", "y"}}},
		{"%T/%#v", []any{[]byte("hi"), []byte{1, 255}}},
		{"%d/%t/%s", []any{true, false}},
	}
	var src strings.Builder
	src.WriteString(`package main
import ("fmt"; "errors")
type writer struct{ b []byte }
func (w *writer) Write(p []byte) (int, error) {w.b=append(w.b,p...); return len(p),nil}
type label int
func (label) String() string {return "ok"}
func Writer() bool {
    var w writer
    n,err:=fmt.Fprintf(&w,"[%s]",label(0))
    return n==4 && err==nil && string(w.b)=="[ok]"
}
func Wrap() bool {
    a,b:=errors.New("a"),errors.New("b")
    err:=fmt.Errorf("%w: %w",a,b)
    return err.Error()=="a: b" && errors.Is(err,a) && errors.Is(err,b)
}
`)
	for i, c := range cases {
		want := fmt.Sprintf(c.format, c.args...)
		fmt.Fprintf(&src, "func Case%d() bool { return fmt.Sprintf(%q, %#v...) == %q }\n", i, c.format, c.args, want)
	}
	e := New()
	host, err := e.CompileHost(files("package host"))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(src.String()), host)
	if err != nil {
		t.Fatal(err)
	}
	g := loadGuest(t, openHost(t, host), guest)
	for i, c := range cases {
		t.Run(c.format, func(t *testing.T) {
			checkCall(t, g, fmt.Sprintf("Case%d", i), 1)
		})
	}
	checkCall(t, g, "Writer", 1)
	checkCall(t, g, "Wrap", 1)
}

func TestLinkConstantTables(t *testing.T) {
	const src = `package main
import "runtime"
type pair [2]int16
type keyed struct { A,B,C uint16 }
var sparseRows = [4]keyed{1:{A:0xbad, C:0xcafe}, 3:{B:0x8123}}
type row struct { Tag byte; Wide uint64; Delta pair; Valid bool }
var rows = []row{
    {7,0xfedcba9876543210,pair{-1, 0x1234},true},
    {9,0x123456789abcdef0,pair{-3,-4},false},
}
func makeTable() []uint32 {return []uint32{0x12345678,0x9abcdef0,0xfedcba98,0x76543210}}
var a = makeTable()
var b = []uint32{0x12345678,0x9abcdef0,0xfedcba98,0x76543210}
func Check() bool {
    a[0]++
    c := makeTable()
    runtime.GC()
    return sparseRows[0]==(keyed{}) && sparseRows[1].B==0 && sparseRows[1].C==0xcafe && sparseRows[3].B==0x8123 && a[0] == 0x12345679 && b[0] == 0x12345678 && c[0] == b[0] && &c[0] != &b[0] &&
        rows[0].Valid && rows[0].Delta[0] == -1 && rows[0].Delta[1] == 0x1234 &&
        rows[1].Tag == 9 && rows[1].Wide == 0x123456789abcdef0 && !rows[1].Valid
}
func change(a *[3]int) { a[0]+=10 }
func Fallback() bool {
    a:=new([3]int)
    p:=&a[0]
    *p=1
    a[1]=2
    a[2]=3
    *p=7
    b:=new([3]int)
    b[0]=1
    change(b)
    b[1]=2
    b[2]=3
    sparse:=[5]int{3:4,0:2}
    return a[0]==7 && b[0]==11 && sparse[0]==2 && sparse[1]==0 && sparse[3]==4
}
`
	e := New()
	host, err := e.CompileHost(files("package host"))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(src), host)
	if err != nil {
		t.Fatal(err)
	}
	// Uncompressed table templates appear once, including struct padding.
	// A compressed passive segment may encode the pattern entirely as copy
	// commands. The calls below verify its restored values and distinct storage.
	for _, pattern := range [][]byte{
		{0xad, 0x0b, 0, 0, 0xfe, 0xca, 0, 0, 0, 0, 0, 0, 0, 0, 0x23, 0x81},
		{0x78, 0x56, 0x34, 0x12, 0xf0, 0xde, 0xbc, 0x9a, 0x98, 0xba, 0xdc, 0xfe, 0x10, 0x32, 0x54, 0x76},
		{7, 0, 0, 0, 0, 0, 0, 0, 0x10, 0x32, 0x54, 0x76, 0x98, 0xba, 0xdc, 0xfe, 0xff, 0xff, 0x34, 0x12, 1, 0, 0, 0, 9},
	} {
		if n := bytes.Count(guest, pattern); n > 1 {
			t.Fatalf("literal %x appears %d times, want at most once", pattern, n)
		}
	}
	h := openHost(t, host)
	for range 2 {
		g := loadGuest(t, h, guest)
		checkCall(t, g, "Check", 1)
		checkCall(t, g, "Fallback", 1)
	}
}

func TestConstantInterfaceTables(t *testing.T) {
	const source = `package probe
import "runtime"
type label int64
func (label) String() string { return "label" }
func values() []any { return []any{int(7), int64(1<<40), float64(1.25), "text", label(9), true, complex(2,3)} }
var calls int
func side() any { calls++; return calls }
func Check() bool {
	a,b := values(),values()
	a[0] = nil
	a[3] = "other"
	runtime.GC()
	if b[0].(int)!=7 || b[1].(int64)!=1<<40 || b[2].(float64)!=1.25 || b[3].(string)!="text" { return false }
	if b[4].(label)!=9 || b[4].(interface{String()string}).String()!="label" || !b[5].(bool) || b[6].(complex128)!=2+3i { return false }
	mixed := []any{1, side(), 2}
	return mixed[0].(int)==1 && mixed[1].(int)==1 && mixed[2].(int)==2 && calls==1
}
`
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := New()
			e.IntBits = bits
			module, err := e.Compile("table.go", []byte(source))
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("standalone=%v,%v", got, err)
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
		})
	}
}

func TestStaticNumericPayloads(t *testing.T) {
	const src = `package probe
import ("runtime"; "reflect")
type unit float32
func (v unit) Get() float32 { return float32(v) }
func values() []any {
 return []any{int8(-2), uint64(0xffffffffffffffff), float32(0x1.0000010000001p0), float64(-1.25), unit(3.5), false, 1i, "ok"}
}
func entries() [3]float32 { return [3]float32{0x1.0000010000001p0, -2.25, 0x1p-149} }
func Check() bool {
 a, b := values(), values()
 a[0]=42
 f:=entries()
 f[1]=88
 v:=entries()
 r:=[3]float64{-1.25,0x1p-1074,0x1.fffffffffffffp1023}
 runtime.GC()
 return b[0].(int8)==-2 && b[1].(uint64)==^uint64(0) &&
 b[2].(float32)==0x1.000002p0 && b[3].(float64)==-1.25 &&
 reflect.TypeOf(b[4])!=reflect.TypeOf(b[2]) && b[4].(interface{Get()float32}).Get()==3.5 &&
 !b[5].(bool) && b[6].(complex128)==1i && b[7].(string)=="ok" &&
 v[0]==0x1.000002p0 && v[1]==-2.25 && v[2]>0 && f[1]==88 &&
 r[0]==-1.25 && r[1]>0 && r[2]==0x1.fffffffffffffp1023
}`
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits = bits
		m, err := e.Compile("scalars.go", []byte(src))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := e.Call(t.Context(), m, "Check"); err != nil || len(got) != 1 || got[0] != 1 {
			t.Fatalf("standalone %d: %v, %v", bits, got, err)
		}
		h, err := e.CompileHost(files(`package host
import "reflect"
func Kind(v any) int {return int(reflect.TypeOf(v).Kind())}
`))
		if err != nil {
			t.Fatal(err)
		}
		m, err = e.CompileGuest(files(src), h)
		if err != nil {
			t.Fatal(err)
		}
		host := openHost(t, h)
		for range 2 {
			guest := loadGuest(t, host, m)
			checkCall(t, guest, "Check", 1)
			if err := guest.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestLinkStringTables(t *testing.T) {
	// Lowering each address and temporary in these rows separately would
	// require over 50,000 Wasm locals for the package initializer.
	var src strings.Builder
	src.WriteString(`package main
import "runtime"
type label string
type row struct { Name label; Kind, Version int8; Note string }
var tables = map[string][]row{"large": {
`)
	for i := range 9000 {
		fmt.Fprintf(&src, "{%q,1,-3,%q},\n", fmt.Sprintf("entry%04d", i), "same")
	}
	src.WriteString(`}}
var sparse = [4][2]string{1:{"a","b"},3:{"c","d"}}
func names() []string { return []string{"abc","xyz",""} }
var other = []string{"123","456",""}
var calls int
func text() string { calls++; return "dynamic" }
var mixed = []string{"constant", text(), "rest"}
func Check() bool {
    a := names()
    a[0] = "mutated"
    b := names()
    runtime.GC()
    r := tables["large"]
    return r[0].Name=="entry0000" && r[8999]==(row{"entry8999",1,-3,"same"}) &&
        sparse[0][0]=="" && sparse[1][1]=="b" && sparse[3][0]=="c" &&
        a[0]=="mutated" && b[0]=="abc" && b[1]=="xyz" && b[2]=="" &&
        other[0]=="123" && other[1]=="456" && calls==1 && mixed[1]=="dynamic"
}
`)
	e := New()
	host, err := e.CompileHost(files("package host"))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(src.String()), host)
	if err != nil {
		t.Fatal(err)
	}
	if len(guest) > 1<<20 {
		t.Fatalf("expected compact string tables, guest is %d bytes", len(guest))
	}
	h := openHost(t, host)
	for range 2 {
		checkCall(t, loadGuest(t, h, guest), "Check", 1)
	}
}

func TestLinkConsole(t *testing.T) {
	var out bytes.Buffer
	e := &Engine{Output: &out}
	host, err := e.CompileHost(files(`package host
        func init(){println("ready")}
        func Send(x int){println(x)}
        var cb func()
        func Register(f func()){cb=f}
        func Fire(){cb()}`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
        import ("host"; "fmt"; "runtime")
        func init(){fmt.Print("loaded\n")}
        func Send(n int){print("[");host.Send(n);print("]");host.Register(func(){fmt.Print("callback")})}
        func Echo(n int){fmt.Printf("echo %d\n",n);runtime.GC()}`), host)
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.NewHost(t.Context(), host)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(t.Context())
	for range 2 {
		g := loadGuest(t, h, guest)
		for _, name := range []string{"Send", "Echo", "Echo"} {
			if _, err := g.Call(t.Context(), name, 3); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := h.Call(t.Context(), "Fire"); err != nil {
			t.Fatal(err)
		}
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if want := "ready\n" + strings.Repeat("loaded\n[3\n]echo 3\necho 3\ncallback", 2); out.String() != want {
		t.Fatalf("got %q, want %q", out.String(), want)
	}
}

//go:embed examples/arcade/host/flight.go
var flightHost string

//go:embed examples/arcade/gather/stars.go
var gatherGuest string

//go:embed examples/arcade/weave/gates.go
var weaveGuest string

// Switching the two playable examples must keep the same pilot and session
// total, while scores, lives and targets start afresh on each round.
func TestLinkArcade(t *testing.T) {
	e := New()
	e.HostPath = "github.com/go-wyvern/go2wasm/examples/arcade/host"
	host, err := e.CompileHost(files(flightHost))
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	for i, src := range []string{gatherGuest, weaveGuest, gatherGuest} {
		module, err := e.CompileGuest(files(src), host)
		if err != nil {
			t.Fatal(err)
		}
		g := loadGuest(t, h, module)
		call := func(name string, args ...uint64) {
			t.Helper()
			if _, err := g.Call(t.Context(), name, args...); err != nil {
				t.Fatal(err)
			}
		}
		call("Start")
		checkCall(t, h, "Score", 0)
		checkCall(t, h, "Lives", 3)
		checkCall(t, h, "Total", uint64(i))
		for range 90 {
			call("Step", 225)
		}
		checkCall(t, h, "Score", 1)
		// Fly above all the remaining targets and miss three.
		for range 400 {
			call("Step", 0)
		}
		checkCall(t, h, "Lives", 0)
		checkCall(t, h, "Total", uint64(i+1))
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLinkGuestConstantBox(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package service
import "runtime"
var retained any
func Save(v any){ retained=v }
func Check() bool { runtime.GC(); return retained.(string)=="guest literal" }
`))
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	const src = `package main
import "host"
func Store() bool { host.Save("guest literal");return true }
`
	// The only reference back into the first guest is the boxed string.
	// Its data and type record must survive GC and instance slot reuse.
	for i, code := range []string{src, strings.Replace(src, "guest literal", "other literal", 1)} {
		blob, err := e.CompileGuest(files(code), host)
		if err != nil {
			t.Fatal(err)
		}
		g := loadGuest(t, h, blob)
		if i == 0 {
			checkCall(t, g, "Store", 1)
		}
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
		checkCall(t, h, "Check", 1)
	}
}
