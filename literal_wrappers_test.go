package go2wasm

import "testing"

func TestInterfaceWrapperLifetime(t *testing.T) {
	const source = `package probe
import "runtime"
type box struct { V any }
type other struct { V any }
func wrap(b box) any { return b }
func Check() bool {
	var a [64]any
	var b box
	if wrap(b).(box).V != nil { return false }
	for i:=range a {
		b.V = i
		a[i] = wrap(b)
	}
	b.V = "first"
	first := wrap(b)
	alt := any(other{b.V})
	b.V = new(int)
	*b.V.(*int) = 45
	last := wrap(b)
	b.V = nil
	runtime.GC()
	for i,v := range a {
		if v.(box).V.(int) != i { return false }
	}
	if _,ok := alt.(box); ok { return false }
	return first.(box).V == "first" && alt.(other).V == "first" && *last.(box).V.(*int) == 45
}
`
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits = bits
		module, err := e.Compile("box.go", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.Call(t.Context(), module, "Check")
		if err != nil || len(got) != 1 || got[0] != 1 {
			t.Fatalf("int%d standalone=%v,%v", bits, got, err)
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
	}
}

func TestTextConversionBoundaries(t *testing.T) {
	const src = `package probe
import ("strings"; "unicode"; "unicode/utf16")
func Check() bool {
	r := []rune("aZ\xff€😀")
	if len(r)!=5 || r[0]!='a'||r[1]!='Z'|| r[2]!='�'||r[3]!='€'||r[4]!='😀'{return false}
	u := utf16.Encode(append(r,0x110000))
	if len(u)!=7 || u[4]!=0xd83d || u[5]!=0xde00 || u[6]!=0xfffd{return false}
	tab := &unicode.RangeTable{R16:[]unicode.Range16{{2,8,3},{20,24,2}}}
	if unicode.Is(tab,-1)||unicode.Is(tab,1)||!unicode.Is(tab,2)||unicode.Is(tab,3)||!unicode.Is(tab,8)||!unicode.Is(tab,22){return false}
	return strings.TrimFunc("", func(rune)bool{panic("unexpected")})==""
}
`
	e := New()
	module, err := e.Compile("text.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Call(t.Context(), module, "Check")
	if err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("text conversions=%v,%v", got, err)
	}
}
