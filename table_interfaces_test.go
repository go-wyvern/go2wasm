package go2wasm

import "testing"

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
