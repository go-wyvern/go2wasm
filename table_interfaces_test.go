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
