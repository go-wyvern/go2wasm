package go2wasm

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	stdruntime "runtime"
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

func TestLinkedMemoryLimits(t *testing.T) {
	check := func(host, guest []byte, pages uint32) {
		t.Helper()
		h := openHost(t, host)
		if max, ok := h.mod.Memory().Definition().Max(); !ok || max != pages {
			t.Fatalf("host maximum = %d, %v, want %d", max, ok, pages)
		}
		if h.mod.Memory().Size() >= wasm.LinkedMemoryPages*wasm.PageSize {
			t.Fatal("expanded memory maximum should not increase initial memory")
		}
		g := loadGuest(t, h, guest)
		if max, ok := g.compiled.ImportedMemories()[0].Max(); !ok || max != pages {
			t.Fatalf("guest import maximum = %d, %v, want %d", max, ok, pages)
		}
	}
	legacy, script := buildPair(t)
	check(legacy, script, 4096)

	const path = "example.org/service"
	builder := New()
	builder.Packages = map[string]map[string][]byte{path: files("package service; func Add(x int) int { return x+1 }")}
	app := files(`package main; import _ "example.org/service";func main(){}`)
	host, err := builder.CompileHostPackages(app, path)
	if err != nil {
		t.Fatal(err)
	}
	entry := files(`package main; import "example.org/service";func Step() int{return service.Add(1)}`)
	guest, err := New().CompileGuest(entry, host)
	if err != nil {
		t.Fatal(err)
	}
	check(host, guest, 16384)

	// A new compiler must still accept package bundles published without
	// a memory maximum and produce guests for their original 256 MiB ABI.
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(c linker.Contract) []byte {
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		return wasm.Encode(wasm.Module{Contract: raw})
	}
	c.MaxMemoryPages = 0
	if _, err := New().CompileGuest(entry, encode(c)); err == nil || !strings.Contains(err.Error(), "fingerprint") {
		t.Fatalf("changed memory limit accepted with stale fingerprint: %v", err)
	}
	old := linker.NewHost(path, c.API).WithReflection(c.ReflectFlags)
	oldGuest, err := New().CompileGuest(entry, encode(old))
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	if _, err := h.Load(t.Context(), oldGuest); err == nil {
		t.Fatal("guest with a smaller memory import attached to new host")
	}
	module, err := h.rt.CompileModule(t.Context(), oldGuest)
	if err != nil {
		t.Fatal(err)
	}
	defer module.Close(t.Context())
	if max, ok := module.ImportedMemories()[0].Max(); !ok || max != 4096 {
		t.Fatalf("old guest import maximum = %d, %v", max, ok)
	}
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

// The application and the exposed service share one implementation. Extra
// entry points cannot renumber callbacks or change the ABI of existing guests.
func TestCompileHostPackage(t *testing.T) {
	const path = "example.org/service"
	const service = `package service
type Cell struct{ N int32 }
func (c Cell) Value() int32 {return c.N}
type Wrapper struct{ Cell }
type Reader interface{ Value() int32 }
var saved Reader
var total int32 = 10
func Save(r Reader){saved=r}
func Read() int32 {return saved.Value()}
func Box() any {return &Cell{N:40}}
func Bump(n int32) int32 {total+=n;return total}
func Apply(f func(int32) int32, n int32) int32 {return f(n)}
`
	const script = `package main
import "example.org/service"
func Step() int32 {return service.Apply(service.Bump,2)}
func Pin(){service.Save(service.Box().(*service.Cell))}
func Promote(){service.Save(&service.Wrapper{Cell:service.Cell{N:42}})}
`
	const app = `package main
import "example.org/service"
type Cell struct{ N int32 }
func (c Cell) Value() int32 {return -1}
func init(){service.Bump(2)}
func Advance() int32 {return service.Bump(3)}
func Distinct() bool {_,ok:=service.Box().(*Cell);return !ok}
`
	e := New()
	e.HostPath = path
	original, err := e.CompileHost(files(service))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(script), original)
	if err != nil {
		t.Fatal(err)
	}
	builder := New()
	builder.Packages = map[string]map[string][]byte{path: files(service)}
	merged, err := builder.CompileHostPackage(files(app), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.CompileGuest(files(`package main
import "example.org/service"
func main(){service.Advance()}`), merged); err == nil {
		t.Fatal("application entry point visible through service")
	}
	h := openHost(t, merged)
	checkCall(t, h, "Distinct", 1)
	checkCall(t, h, "Advance", 15)
	g := loadGuest(t, h, guest)
	checkCall(t, g, "Step", 17)
	if _, err := g.Call(t.Context(), "Pin"); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 40)
	if _, err := g.Call(t.Context(), "Promote"); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 42)
}

func TestCompileHostPackageSelection(t *testing.T) {
	const path = "example.org/service"
	e := New()
	e.Packages = map[string]map[string][]byte{
		path: files(`package service
func Value() int32 {return 42}`),
		"bridge": files(`package bridge
import _ "example.org/service"`),
	}
	merged, err := e.CompileHostPackage(files(`package main
import _ "bridge"`), path)
	if err != nil {
		t.Fatal(err)
	}
	checkCall(t, openHost(t, merged), "Value", 42)
	if _, err := e.CompileHostPackage(files(`package main`), path); err == nil {
		t.Fatal("selected an unused package")
	}
	if _, err := e.CompileHostPackage(files(`package main
import _ "example.org/service"
func Value() {}`), path); err == nil || !strings.Contains(err.Error(), `duplicate host export "Value"`) {
		t.Fatalf("unexpected name collision result: %v", err)
	}
}

func TestCompileHostPackages(t *testing.T) {
	const a, b = "example.org/first", "example.org/second"
	builder := New()
	builder.Packages = map[string]map[string][]byte{
		a: files(`package first
type Value struct{N int32}
func (v *Value) private() int32 {return v.N}
type Sealed interface{private() int32;Extra() int32}
func Read(s Sealed) int32{return s.private()+s.Extra()}
func Add(v int32) int32{return v+7}
`),
		b: files(`package second
import "example.org/first"
type Alias = first.Value
func Add(v int32)int32{return v+10}
func Run(f func(int32) int32) int32{return f(20)}
func Create() Alias {return Alias{N:2}}`),
	}
	app := files(`package main; import _ "example.org/second";func main(){}`)
	for _, paths := range [][]string{nil, {a, a}, {"example.org/missing"}} {
		if _, err := builder.CompileHostPackages(app, paths...); err == nil {
			t.Fatal(paths)
		}
	}
	for _, paths := range [][]string{{a, b}, {b, a}} {
		host, err := builder.CompileHostPackages(app, paths...)
		if err != nil {
			t.Fatal(err)
		}
		h := openHost(t, host)
		build, err := New().PrepareGuests(host)
		if err != nil {
			t.Fatal(err)
		}
		for range 2 {
			script, err := build(files(`package main
import "example.org/first"
import "example.org/second"
type Box struct{second.Alias}
func(b *Box) Extra() int32{return first.Add(second.Run(second.Add))}
func Step() int32{return first.Read(&Box{second.Create()})}`))
			if err != nil {
				t.Fatal(err)
			}
			g := loadGuest(t, h, script)
			checkCall(t, g, "Step", 39)
			if err := g.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// The guest does not import reflect. The host constructs a new value of
// its previously unknown type, populates an embedded host object, invokes
// a guest-defined method and calls back through an ordinary Go interface.
func TestLinkReflectedGuest(t *testing.T) {
	const path = "example.org/service"
	const service = `package service
import ("reflect"; "runtime")
type Base struct { Count int32 }
func (b *Base) Add(v int32) int32 {b.Count+=v; return b.Count}
type Worker interface { Run() int32; Add(int32) int32 }
var previous reflect.Type
func Check(w Worker) int32 {
 t:=reflect.TypeOf(w).Elem()
 if t==previous{return -1}
 previous=t
 field:=t.Field(0)
 if !field.Anonymous || field.Type!=reflect.TypeFor[Base]() ||
    !field.Type.AssignableTo(reflect.TypeOf(Base{})) {return -2}
 clone:=reflect.New(t)
 base:=clone.Elem().Field(0).Addr()
 b,ok:=base.Interface().(*Base)
 if !ok{return -3}
 b.Count=10
 base.MethodByName("Add").Call([]reflect.Value{reflect.ValueOf(int32(2))})
 state:=clone.Elem().Field(1).Addr()
 m,ok:=state.Type().MethodByName("InitFrom")
 if !ok || m.Type==nil || !m.Func.IsValid() || m.Type.NumIn()!=2 ||
    m.Type.In(1)!=state.Type() {return -4}
 src:=reflect.ValueOf(w).Elem().Field(1).Addr()
 state.Method(m.Index).Call([]reflect.Value{src})
 runtime.GC()
 out:=clone.Interface().(Worker)
 return out.Run()
}
`
	const script = `package main
import "example.org/service"
type State struct { N int32 }
func (s *State) InitFrom(src *State) {s.N=src.N+1}
type Item struct {service.Base; State}
func (i *Item) Run() int32 { return i.Add(i.N) }
func CheckGuest() int32 {return service.Check(&Item{State:State{N:29}})}
`
	e := New()
	e.Packages = map[string]map[string][]byte{path: files(service)}
	host, err := e.CompileHostPackage(files(`package main
import _ "example.org/service"`), path)
	if err != nil {
		t.Fatal(err)
	}
	guest, err := New().CompileGuest(files(script), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	for range 2 {
		g := loadGuest(t, h, guest)
		checkCall(t, g, "CheckGuest", 42)
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

// The signature is only present in the guest. Both the typed call and
// the adapter returned by MakeFunc must use the shared function table.
func TestLinkReflectFunction(t *testing.T) {
	const service = `package service
import "reflect"
func Wrap(f any)any{
 v:=reflect.ValueOf(f)
 return reflect.MakeFunc(v.Type(),func(args []reflect.Value) []reflect.Value{return v.Call(args)}).Interface()
}`
	const guest = `package main
import "host"
func Run()int32{
 factor:=int32(6)
 f:=host.Wrap(func(n float64,k int32)int32{return int32(n)*k*factor}).(func(float64,int32)int32)
 return f(7,1)
}`
	e := New()
	host, err := e.CompileHost(files(service))
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.CompileGuest(files(guest), host)
	if err != nil {
		t.Fatal(err)
	}
	checkCall(t, loadGuest(t, openHost(t, host), g), "Run", 42)
	basic, err := e.CompileHost(files("package service\nfunc Wrap(f any)any{return f}"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openHost(t, basic).Load(t.Context(), g); err == nil {
		t.Fatal("loaded a guest into a host with a different reflection contract")
	}
}

// Entering guest code must not strand a host-created child on a queue
// that the waiting host task cannot drive.
func TestLinkNestedGoroutines(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
 var result int32
 var entry func()
 var done=make(chan int32)
 func Set(fn func()){entry=fn}
 func Start(){go func(){entry(); result=<-done}()}
 func Spawn(){go func(){done<-42}()}
 func Result()int32{return result}`))
	if err != nil {
		t.Fatal(err)
	}
	script, err := e.CompileGuest(files(`package main
 import "host"
 func init(){host.Set(func(){host.Spawn()})}
 func main(){}`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	g := loadGuest(t, h, script)
	if _, err = h.Call(t.Context(), "Start"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err = h.Dispatch(t.Context(), 0, 0); err != nil {
			t.Fatal(err)
		}
	}
	checkCall(t, h, "Result", 42)
	if err = g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestGeneratedGuestIntegerArguments(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
 func At(x int) int {return x}
 func Box(values ...any) int64 {return values[0].(int64)}`))
	if err != nil {
		t.Fatal(err)
	}
	script := files(`package main
 import "host"
 func Check() int32 {
  if host.At(190000000000000000)==2147483647 && host.At(-3333333333)==-2147483648 && host.Box(109017817990)==109017817990{return 1}
  return 0
 }`)
	if _, err = e.CompileGuest(script, host); err == nil {
		t.Fatal("accepted int overflow by default")
	}
	e.PortableGuestArgs = true
	for _, prepare := range []func([]byte, ...string) (func(map[string][]byte) ([]byte, error), error){e.PrepareGuest, e.PrepareGuests} {
		build, err := prepare(host)
		if err != nil {
			t.Fatal(err)
		}
		code, err := build(script)
		if err != nil {
			t.Fatal(err)
		}
		h := openHost(t, host)
		g := loadGuest(t, h, code)
		checkCall(t, g, "Check", 1)
	}
	for _, body := range []string{"var x int = 109017817990", "func main(){_ = int(109017817990)}", "func f(n int32){};func main(){f(109017817990)}"} {
		if _, err := e.CompileGuest(files("package main;"+body), host); err == nil {
			t.Fatal("accepted invalid assignment or conversion", body)
		}
	}
}
