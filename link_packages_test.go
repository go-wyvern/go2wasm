package go2wasm

import (
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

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

func TestLinkHostConstants(t *testing.T) {
	const hostSource = `package host
type mode int32
const Start mode = 40
const Offset = 2
const Fraction = 1.0 / 3
const Complex = 1.0/3 + 2i/7
const Rune = '世'
const Label = "hello\x00世界"
const Enabled = true
func Value(m mode) int32 {return int32(m)}
`
	e := New()
	host, err := e.CompileHost(files(hostSource))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "host"
func Result() int32 {return host.Value(host.Start) + host.Offset}
func Check() bool {
    var value any = host.Rune
    _, ok := value.(rune)
    return ok && host.Enabled && host.Fraction == 1.0/3 && host.Complex == 1.0/3+2i/7 && host.Label == "hello\x00世界"
}`), host)
	if err != nil {
		t.Fatal(err)
	}
	g := loadGuest(t, openHost(t, host), guest)
	checkCall(t, g, "Result", 42)
	checkCall(t, g, "Check", 1)
}

func TestLinkHostGlobals(t *testing.T) {
	const service = `package service
import "runtime"
type state struct { Value int32; Next *state }
var Counter int32 = 1
var State = state{Value: 10}
var Values = []int32{2, 3}
var Lookup = map[string]int32{"score": 4}
var Queue = make(chan int32, 1)
var Callback = Increment
var Empty struct{}
var Saved any
var private int32
func init() { private++; Counter += private }
func Increment() int32 { Counter++; return Counter }
func CounterAddress() *int32 { return &Counter }
func EmptyAddress() *struct{} { return &Empty }
func Read() int32 {
    runtime.GC()
    return Counter + State.Value + State.Next.Value + Values[0] + Lookup["score"] + Saved.([]int32)[0]
}
func Receive() int32 { return <-Queue }
`
	// The concrete type of State is private to the host package. Guests can
	// still copy it, select its exported fields, and allocate through helpers.
	const guest = `package game
import ("host"; "runtime")
var initial = host.Counter
func Initial() int32 { return initial }
func Update() int32 {
    if &host.Counter != host.CounterAddress() || &host.Empty != host.EmptyAddress() {
        panic("host variable address changed")
    }
    host.Counter += 5
    host.State.Value++
    next := host.State
    next.Value = 12
    host.State.Next = &next
    host.Values = append(host.Values, 9)
    host.Values[0] = 20
    host.Lookup["score"] = 40
    host.Saved = []int32{6}
    host.Queue <- 42
    runtime.GC()
    return host.Callback()
}
func Observe() int32 { runtime.GC(); return host.Read() }
`
	e := New()
	host, err := e.CompileHost(files(service))
	if err != nil {
		t.Fatal(err)
	}
	wasm, err := e.CompileGuest(files(guest), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	a, b := loadGuest(t, h, wasm), loadGuest(t, h, wasm)
	checkCall(t, a, "Initial", 2)
	checkCall(t, b, "Initial", 2)
	checkCall(t, a, "Update", 8)
	checkCall(t, h, "Receive", 42)
	checkCall(t, b, "Observe", 97)
	if err := a.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 97)
	checkCall(t, b, "Observe", 97)
	checkCall(t, loadGuest(t, h, wasm), "Initial", 8)
}

func TestLinkApplicationHostGlobals(t *testing.T) {
	const path = "example.org/shared"
	e := New()
	e.Packages = map[string]map[string][]byte{
		path: files(`package shared
var Values = []int32{40}
var Count int32
func init() { Count++ }
`),
	}
	host, err := e.CompileHostPackage(files(`package main
import "example.org/shared"
func Read() int32 { return shared.Values[0] + shared.Count }
`), path)
	if err != nil {
		t.Fatal(err)
	}
	// Compiling through the saved declarations requires no package sources.
	wasm, err := New().CompileGuest(files(`package game
import "example.org/shared"
func Update() { shared.Values = append(shared.Values, 1); shared.Values[0]++; shared.Count++ }
`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	g := loadGuest(t, h, wasm)
	checkCall(t, h, "Read", 41)
	if _, err := g.Call(t.Context(), "Update"); err != nil {
		t.Fatal(err)
	}
	if err := g.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	checkCall(t, h, "Read", 43)
}

func TestLinkHostGenericInstances(t *testing.T) {
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			const path = "example.org/generic"
			builder := New()
			builder.IntBits = bits
			builder.Packages = map[string]map[string][]byte{path: files(`package generic
func Echo[T any](v T) T { return v }
func Add[T ~int32 | ~int64](a, b T) T { return a+b }
type Box[T any] struct { Value T }
func (b Box[T]) Read() T { return b.Value }
func (b *Box[T]) Set(v T) { b.Value = v }
func Prepared() int32 { return Echo[int32](1) + Add[int32](2, 3) + (Box[int32]{4}).Read() }
`)}
			host, err := builder.CompileHostPackages(files(`package main
import "example.org/generic"
func main() { _ = generic.Prepared() }
`), path)
			if err != nil {
				t.Fatal(err)
			}
			e := New()
			guest, err := e.CompileGuest(files(`package main
import ("example.org/generic"; "reflect")
func Run() int32 {
	identity := generic.Echo[int32]
	box := generic.Box[int32]{Value: 22}
	read := box.Read
	return generic.Add(identity(20), read())
}
func Interface() int32 {
	box := &generic.Box[int32]{Value: 41}
	box.Set(42)
	var value interface{Read() int32} = box
	return value.Read()
}
func Expression() int32 {
	fn := (*generic.Box[int32]).Read
	return fn(&generic.Box[int32]{Value:42})
}
func NilExpression() (ok bool) {
	defer func(){ok=recover()!=nil}()
	fn := (*generic.Box[int32]).Read
	fn(nil)
	return false
}
func Reflected() int32 {
	return int32(reflect.ValueOf(&generic.Box[int32]{Value:42}).MethodByName("Read").Call(nil)[0].Int())
}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			g := loadGuest(t, openHost(t, host), guest)
			for _, name := range []string{"Run", "Interface", "Expression", "Reflected"} {
				checkCall(t, g, name, 42)
			}
			checkCall(t, g, "NilExpression", 1)
			_, err = e.CompileGuest(files(`package main
import "example.org/generic"
func Run() int64 { return generic.Echo[int64](42) }
`), host)
			if err == nil || !strings.Contains(err.Error(), "host does not provide generic specialization") {
				t.Fatalf("missing specialization = %v", err)
			}
			_, err = e.CompileGuest(files(`package main
import "example.org/generic"
type Local int32
func Run() Local { return generic.Echo[Local](42) }
`), host)
			if err == nil || !strings.Contains(err.Error(), "guest-owned type arguments") {
				t.Fatalf("guest specialization = %v", err)
			}
		})
	}
}

// Exercise several methods sharing a lowered signature, with both native
// receivers and a suspended callback provided by a guest.
func TestLinkedInterfaceDispatch(t *testing.T) {
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits = bits
		e.Packages = map[string]map[string][]byte{"example.org/dispatch": files(`package dispatch
type I interface { First(int32) (float64,int32); Second(int32) (float64,int32) }
type Number float64
func (n Number) First(x int32)(float64,int32){return float64(n),x}
func (n Number) Second(x int32)(float64,int32){return float64(n)*2,x+1}
type Outer struct{ *Number }
func Use(v I) int32 {
	a,b:=v.First(3)
	c,d:=v.Second(4)
	return int32(a)+b+int32(c)+d
}
func Local() int32 {
	n:=Number(7)
	return Use(Outer{&n})+Use(n)
}
func Broken(mode int32)(out int32) {
	defer func(){if recover()!=nil {out+=10}}()
	defer func(){out++}()
	var none I
	switch mode {
	case 0: return Use(none)
	case 1: return Use(Outer{})
	case 2: return int32(*(*int)(nil))
	case 3: var s []int32;return s[mode]
	case 4: var f func(); f()
	case 5: panic("boom")
	case 6: defer func(){panic("later")}()
	}
	return Use(Number(7))
}
`)}
		host, err := e.CompileHostPackages(files(`package main
import _ "example.org/dispatch"
func main(){}
`), "example.org/dispatch")
		if err != nil {
			t.Fatal(err)
		}
		guest, err := New().CompileGuest(files(`package main
import ("example.org/dispatch";"github.com/go-wyvern/go2wasm/event")
type T int64
var called,answer int32
func (v T) First(x int32)(float64,int32){ called++;event.Wait(3);return float64(v),x }
func (v T) Second(x int32)(float64,int32){return float64(v)*2,x+1}
func Setup(){event.Once(1,func(){answer=dispatch.Use(T(7))+called})}
func Value()int32{return answer}
func Local() int32 {return dispatch.Local()}
func Check()int32 {
	for i:=int32(0);i<6;i++{if dispatch.Broken(i)!=11{return i}}
	if dispatch.Broken(6)!=40{return 6}
	return dispatch.Broken(7)
}
`), host)
		if err != nil {
			t.Fatal(err)
		}
		g := loadGuest(t, openHost(t, host), guest)
		checkCall(t, g, "Local", 58)
		checkCall(t, g, "Check", 30)
		if _, err := g.Call(t.Context(), "Setup"); err != nil {
			t.Fatal(err)
		}
		for _, step := range []struct{ event, want int }{{1, 0}, {3, 30}} {
			if err := g.Dispatch(t.Context(), uint32(step.event), 0); err != nil {
				t.Fatal(err)
			}
			checkCall(t, g, "Value", uint64(step.want))
		}
	}
}

// The package export graph preserves private named types and aliases across
// packages without replacing the selected source with public declaration stubs.
func TestLinkPackagesExternalTypes(t *testing.T) {
	builder := New()
	builder.Packages = map[string]map[string][]byte{
		"example.org/clock": files(`package clock
type stamp struct { Value int32 }
func (s stamp) Read() int32 { return s.Value }
type Stamp = stamp
func New(v int32) Stamp { return stamp{v} }
`),
		"example.org/service": files(`package service
import "example.org/clock"
func New(v int32) clock.Stamp { return clock.New(v) }
func Box(v int32) any { return clock.New(v) }
`),
	}
	host, err := builder.CompileHostPackages(files(`package main
import "example.org/service"
func main() { _ = service.New(1) }
`), "example.org/service", "example.org/clock")
	if err != nil {
		t.Fatal(err)
	}
	e := New()
	guest, err := e.CompileGuest(files(`package main
import ("example.org/service"; "example.org/clock"; "reflect")
func Run() int32 {
	v := service.New(20)
	read := v.Read
	other := service.Box(22).(clock.Stamp)
	return read() + other.Read()
}
func Reflected() int32 {
	v := service.New(42)
	return int32(reflect.ValueOf(v).MethodByName("Read").Call(nil)[0].Int())
}
func Identity() bool {
	return reflect.TypeOf(service.Box(1)) == reflect.TypeOf(clock.Stamp{})
}
`), host)
	if err != nil {
		t.Fatal(err)
	}
	g := loadGuest(t, openHost(t, host), guest)
	checkCall(t, g, "Run", 42)
	checkCall(t, g, "Reflected", 42)
	checkCall(t, g, "Identity", 1)
}

// The declaring package need not be a selected root or imported by the guest:
// the host's interface payload still carries a complete callable method set.
func TestLinkTransitiveReturnedReflect(t *testing.T) {
	builder := New()
	builder.Packages = map[string]map[string][]byte{
		"example.org/clock": files(`package clock
type Clock struct { Value int32 }
func (c Clock) Read() int32 { return c.Value }
`),
		"example.org/service": files(`package service
import "example.org/clock"
func Box(v int32) any { return clock.Clock{v} }
`),
	}
	host, err := builder.CompileHostPackages(files(`package main
import "example.org/service"
func main() { _ = service.Box(1) }
`), "example.org/service")
	if err != nil {
		t.Fatal(err)
	}
	guest, err := New().CompileGuest(files(`package main
import ("example.org/service"; "reflect")
func Run() int32 {
	v := reflect.ValueOf(service.Box(42))
	return int32(v.MethodByName("Read").Call(nil)[0].Int())
}
`), host)
	if err != nil {
		t.Fatal(err)
	}
	checkCall(t, loadGuest(t, openHost(t, host), guest), "Run", 42)
}

func TestLinkGuestReflectedByHost(t *testing.T) {
	e := New()
	host, err := e.CompileHost(files(`package host
import "reflect"
func Read(v any) int32 {
	return int32(reflect.ValueOf(v).MethodByName("Read").Call(nil)[0].Int())
}
`))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(files(`package main
import "host"
type Item struct { Value int32 }
func (v Item) Read() int32 { return v.Value }
func Run() int32 { return host.Read(Item{42}) }
`), host)
	if err != nil {
		t.Fatal(err)
	}
	checkCall(t, loadGuest(t, openHost(t, host), guest), "Run", 42)
}

func TestLinkPromotedHostMethod(t *testing.T) {
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			const path = "example.org/base"
			builder := New()
			builder.IntBits = bits
			builder.Packages = map[string]map[string][]byte{path: files(`package base
import ("reflect"; "runtime")
var savedFunc, savedArg any
func Save(f, v any) { savedFunc, savedArg = f, v }
func Saved() any { return savedFunc }
func Collect() { runtime.GC() }
func SavedCall() int32 { return int32(reflect.ValueOf(savedFunc).Call([]reflect.Value{reflect.ValueOf(savedArg)})[0].Int()) }
type Cell struct { Value int32 }
func (c Cell) Read() int32 { return c.Value }
func (c Cell) hidden() int32 { return c.Value }
func Hidden(v interface{hidden() int32}) int32 { return v.hidden() }
func (c Cell) Add(v int32) int32 { return c.Value + v }
func (c Cell) Sum(v ...int32) int32 { return c.Value }
func (c Cell) Count(v []int32) int32 { return int32(len(v)) }
type Scale struct { Factor int32 }
func (s *Scale) Gain() int32 { return s.Factor }
func (s *Scale) Half() int32 { return s.Factor / 2 }
type Alt struct { Cell }
func (Alt) Read() int32 { return 77 }
func Read(v interface{Read() int32}) int32 { return v.Read() }
func ReflectRead(v any) int32 {
	return int32(reflect.ValueOf(v).MethodByName("Read").Call(nil)[0].Int())
}
func ReflectAdd(v any) int32 {
	return int32(reflect.ValueOf(v).MethodByName("Add").Call([]reflect.Value{reflect.ValueOf(int32(2))})[0].Int())
}
`)}
			host, err := builder.CompileHostPackages(files(`package main
import "example.org/base"
func main() { _ = base.Cell{} }
func Collect() { base.Collect() }
func SavedCall() int32 { return base.SavedCall() }
`), path)
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import ("example.org/base"; "reflect")
type Middle struct { Padding int64; *base.Cell }
type Outer struct { Padding int64; *Middle }
func item() *Outer { return &Outer{99, &Middle{98, &base.Cell{42}}} }
func Direct() int32 { return item().Read() }
func Hidden() int32 { return base.Hidden(item()) }
func Interface() int32 { return base.Read(item()) }
func Reflected() int32 { return base.ReflectRead(item()) }
func ReflectedAdd() int32 { return base.ReflectAdd(item()) - 2 }
func Identity() bool {
	outer := reflect.PointerTo(reflect.TypeOf(Outer{}))
	if outer != reflect.TypeOf((*Outer)(nil)) || reflect.PointerTo(reflect.TypeOf(base.Cell{})) != reflect.TypeOf((*base.Cell)(nil)) { return false }
	sum, ok := outer.MethodByName("Sum")
	if !ok || sum.Type != reflect.TypeOf((func(*Outer, ...int32) int32)(nil)) { return false }
	count, ok := outer.MethodByName("Count")
	if !ok || count.Type != reflect.TypeOf((func(*Outer, []int32) int32)(nil)) { return false }
	inner, ok := reflect.TypeOf((*Middle)(nil)).MethodByName("Sum")
	if !ok || inner.Type != reflect.TypeOf((func(*Middle, ...int32) int32)(nil)) { return false }
	m, ok := reflect.TypeOf((*Outer)(nil)).MethodByName("Read")
	if !ok || m.Type != reflect.TypeOf(func(*Outer) int32 { return 0 }) { return false }
	if m.Func.Interface().(func(*Outer) int32)(item()) != 42 { return false }
	fn := reflect.MakeFunc(m.Type, func(args []reflect.Value) []reflect.Value {
		return []reflect.Value{reflect.ValueOf(int32(42))}
	}).Interface().(func(*Outer) int32)
	return fn(item()) == 42
}
func Store() { m, _ := reflect.TypeOf((*Outer)(nil)).MethodByName("Read"); base.Save(m.Func.Interface(), item()) }
func DistinctSaved() bool { _, ok := base.Saved().(func(*Outer) int32); return !ok }
type ValueOuter struct { Padding int64; base.Cell }
func ByValue() int32 { return base.Read(ValueOuter{99,base.Cell{42}}) }
type Override struct { base.Alt }
func Shadowed() int32 { return base.ReflectRead(Override{}) }
type A struct { base.Cell }
type B struct { base.Cell }
type Ambiguous struct { A; B }
func NoAmbiguousMethod() bool { _, ok := any(Ambiguous{}).(interface{Read() int32}); return !ok }
// The sorted method list switches from Cell to Scale and back.
type Mixed struct { Pad int64; base.Cell; *base.Scale }
func MixedPaths() int32 {
 v := &Mixed{99, base.Cell{10}, &base.Scale{20}}
 gain := reflect.ValueOf(v).MethodByName("Gain").Call(nil)[0].Int()
 half := reflect.ValueOf(v).MethodByName("Half").Call(nil)[0].Int()
 return base.ReflectAdd(v) + int32(gain + half)
}
// The first field index is the same for both paths. The next step
// distinguishes a value from a pointer with a different adjustment.
type Nested struct { *Mixed }
func NestedPaths() int32 {
 v := &Nested{&Mixed{99, base.Cell{10}, &base.Scale{20}}}
 gain := reflect.ValueOf(v).MethodByName("Gain").Call(nil)[0].Int()
 half := reflect.ValueOf(v).MethodByName("Half").Call(nil)[0].Int()
 return base.ReflectAdd(v) + int32(gain + half)
}
// These types share an embedded prefix. Only host method records can
// be copied across them, never the concrete receiver or local wrappers.
type Local struct{ N int32 }
func (v *Local) Twice() int32 { return v.N*2 }
type First struct { base.Cell; *Local; X int64 }
type Second struct { base.Cell; *Local; Read int32 }
func (v *Second) Add(n int32) int32 { return v.Read + n }
func (Second) hidden() int32 { return -1 }
func CheckPrefix() bool {
 a := First{base.Cell{40}, &Local{21}, 1}
 b := Second{base.Cell{42}, &Local{21}, 40}
 if base.ReflectAdd(a)!=42 || base.ReflectAdd(&b)!=42 || base.Hidden(b)!=42 { return false }
 if _,ok:=any(b).(interface{Read() int32});ok{return false}
 if _,ok:=any(b).(interface{Add(int32) int32});ok{return false}
 if _,ok:=reflect.TypeOf(&b).MethodByName("Read");ok{return false}
 m,ok:=reflect.TypeOf(a).MethodByName("Add")
 if !ok || m.Type!=reflect.TypeOf(func(First,int32)int32{return 0}){return false}
 n,ok:=reflect.TypeOf(&b).MethodByName("Twice")
 return ok && n.Func.Interface().(func(*Second)int32)(&b)==42 && any(a).(interface{Twice() int32}).Twice()==42
}
type Collision struct { base.Cell; base.Alt }
type Recur struct { base.Cell; *Recur }
func CheckEmbeddedPaths() bool {
 if _,ok:=any(&Collision{}).(interface{Read() int32});ok{return false}
 return base.Read(&Recur{Cell:base.Cell{42}})==42
}
type NilOuter struct { *base.Cell }
func NilInterface() (ok bool) { defer func(){ok=recover()!=nil}();base.Read(&NilOuter{});return false }
func NilReflect() (ok bool) { defer func(){ok=recover()!=nil}();base.ReflectRead(&NilOuter{});return false }
`), host)
			if err != nil {
				t.Fatal(err)
			}
			h := openHost(t, host)
			g := loadGuest(t, h, guest)
			for _, name := range []string{"Direct", "Interface", "Reflected", "ReflectedAdd", "ByValue", "Hidden", "MixedPaths", "NestedPaths"} {
				checkCall(t, g, name, 42)
			}
			checkCall(t, g, "Identity", 1)
			checkCall(t, g, "Shadowed", 77)
			for _, name := range []string{"NoAmbiguousMethod", "NilInterface", "NilReflect", "CheckPrefix", "CheckEmbeddedPaths"} {
				checkCall(t, g, name, 1)
			}
			if _, err := g.Call(t.Context(), "Store"); err != nil {
				t.Fatal(err)
			}
			other := loadGuest(t, h, guest)
			checkCall(t, other, "Identity", 1)
			checkCall(t, other, "DistinctSaved", 1)
			if err := g.Close(t.Context()); err != nil {
				t.Fatal(err)
			}
			if _, err := h.Call(t.Context(), "Collect"); err != nil {
				t.Fatal(err)
			}
			checkCall(t, h, "SavedCall", 42)

		})
	}
}

func TestLinkSharedReflectCalls(t *testing.T) {
	const path = "example.org/service"
	builder := New()
	builder.Packages = map[string]map[string][]byte{path: files(`package service
func Apply(f func(int32) int32, v int32) int32 { return f(v) }
`)}
	host, err := builder.CompileHostPackages(files(`package main
import "example.org/service"
func main() { _ = service.Apply(func(v int32) int32 { return v }, 1) }
`), path)
	if err != nil {
		t.Fatal(err)
	}
	contract, err := linker.Read(host, linker.Host)
	if err != nil {
		t.Fatal(err)
	}
	existing := string([]byte{wasm.I32}) + ">" + string([]byte{wasm.I32})
	if call := contract.ReflectCalls[existing]; call.Invoke == 0 || call.Adapter == 0 {
		t.Fatalf("missing shared reflection shape: %+v", call)
	}
	novel := string([]byte{wasm.F64}) + ">" + string([]byte{wasm.I64})
	if _, found := contract.ReflectCalls[novel]; found {
		t.Fatal("test requires a shape not provided by its host")
	}
	guest, err := New().CompileGuest(files(`package main
import "reflect"
func Run() int64 {
	bias := int32(2)
	typ := reflect.TypeOf(func(int32) int32 { return 0 })
	fn := reflect.MakeFunc(typ, func(args []reflect.Value) []reflect.Value {
		return []reflect.Value{reflect.ValueOf(int32(args[0].Int()) + bias)}
	}).Interface().(func(int32) int32)
	if fn(40) != 42 { return -1 }
	other := reflect.ValueOf(func(v float64) int64 { return int64(v) + 2 })
	return other.Call([]reflect.Value{reflect.ValueOf(float64(40))})[0].Int()
}
`), host)
	if err != nil {
		t.Fatal(err)
	}
	h := openHost(t, host)
	for range 2 {
		g := loadGuest(t, h, guest)
		checkCall(t, g, "Run", 42)
		if err := g.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLinkPromotedScalarReceiver(t *testing.T) {
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			builder := New()
			builder.IntBits = bits
			builder.Packages = map[string]map[string][]byte{"example.org/scalar": files(`package scalar
import "reflect"
type Count int64
func (v Count) Read() int64 { return int64(v) }
func Read(v interface { Read() int64 }) int64 { return v.Read() }
func Reflected(v any) int64 { return reflect.ValueOf(v).MethodByName("Read").Call(nil)[0].Int() }
`)}
			host, err := builder.CompileHostPackages(files(`package main
import "example.org/scalar"
func main() { _ = scalar.Count(0) }
`), "example.org/scalar")
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import "example.org/scalar"
type Outer struct { Padding int64; scalar.Count }
func Run() int64 {
	v := &Outer{99, 1<<40}
	return scalar.Read(v) + scalar.Reflected(v)
}
`), host)
			if err != nil {
				t.Fatal(err)
			}
			checkCall(t, loadGuest(t, openHost(t, host), guest), "Run", 1<<41)
		})
	}
}
