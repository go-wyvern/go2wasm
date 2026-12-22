package go2wasm

import "testing"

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
