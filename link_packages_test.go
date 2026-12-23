package go2wasm

import (
	"testing"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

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
