package go2wasm

import "testing"

func TestModel64(t *testing.T) {
	for name, src := range map[string]string{
		"debugsettings": `func Check()bool{
    limit:=debug.SetMemoryLimit(64<<20)
    old:=debug.SetGCPercent(200)
    kept:=debug.SetMemoryLimit(-1)==64<<20
    runtime.GC()
    var before,after runtime.MemStats
    runtime.ReadMemStats(&before)
    stack:=debug.SetMaxStack(64<<10)
    runtime.ReadMemStats(&after)
    debug.SetMaxStack(stack)
    debug.SetGCPercent(old)
    debug.SetMemoryLimit(limit)
    return old==100&&kept&&before.LastGC==after.LastGC
}`,
		"buffers": `var cached []int
type buffer struct{Values []float32}
var cache buffer
func sum(values []int)int{var total int;for _,v:=range values{total+=v};return total}
func Check()bool{
    cached=append(cached,1,2,3)
    cached=cached[:0]
    cached=append(cached,5)
    cache.Values=append(cache.Values,10,20)
    cache.Values=cache.Values[:0]
    cache.Values=append(cache.Values,30)
    x:=[]int{1<<40}
    x=append(x,2,3)
    return len(cached)==1&&cached[0]==5&&len(cache.Values)==1&&cache.Values[0]==30&&sum([]int{1<<40,2,3})==1<<40+5&&len(x)==3&&x[2]==3
}`,
		"bits": `func Check() bool {
    x:=uint(0xffffffff00000000)
    return bits.UintSize==64&&bits.Len(x)==64&&bits.LeadingZeros(x)==0&&bits.TrailingZeros(x)==32&&bits.OnesCount(x)==32&&bits.RotateLeft(uint(1),-1)==uint(1)<<63&&bits.LeadingZeros(0)==64&&bits.TrailingZeros(0)==64
}`,
		"scalar":    `func Check() bool {var x int=1<<40;var y uint=1<<63; return x+2==1099511627778 && y>>63==1 && ^uint(0)>1<<63}`,
		"layout":    `func Check() bool {type R struct{A byte; B int; C *int}; var r R; return unsafe.Sizeof(int(0))==8 && unsafe.Sizeof(uintptr(0))==4 && unsafe.Sizeof(&r)==4 && unsafe.Offsetof(r.B)==8 && unsafe.Sizeof(r)==24 && unsafe.Sizeof([]int{})==24 && unsafe.Sizeof("")==16}`,
		"slice":     `func Check() bool {s:=make([]int,2,4);s[0]=1<<40;s[1]=2;s=append(s,3);d:=make([]int,3);n:=copy(d,s);return len(s)==3&&cap(s)==4&&n==3&&d[0]==1<<40&&d[2]==3}`,
		"string":    `func Check() bool {s:="世"+"界"; b:=[]byte(s); r:=[]rune(s); return len(s)==6&&len(b)==6&&len(r)==2&&string(b)==s&&string(r)==s&&s[0]==228&&s[3:]=="界"}`,
		"struct":    `func Check() bool {type R struct{A int; B int32}; r:=&R{1<<40,42};r.A++;return r.A==1099511627777&&r.B==42}`,
		"map":       `func Check() bool {m:=map[int]int{1<<40:1<<50};m[4]=5;return len(m)==2&&m[1<<40]==1<<50}`,
		"channel":   `func Check() bool {c:=make(chan int,2);c<-1<<40;return len(c)==1&&cap(c)==2&&<-c==1<<40}`,
		"interface": `func Check() bool {var a any=int(1<<40);v,ok:=a.(int);_,bad:=a.(int64);return ok&&!bad&&v==1<<40}`,
		"range":     `func Check() bool {sum:=int(0);for i,v:=range []int{1<<40,2}{sum+=i+v};for i,r:=range "世a"{sum+=i+int(r)};return sum==1099511627776+3+19990+100}`,
		"recover":   `func Check()(ok bool){defer func(){ok=recover()!=nil}();s:=make([]int,1);i:=int(1<<40);_=s[i];return false}`,
		"select":    `func Check()bool{c:=make(chan int,1);c<-1<<40;var v int;select{case v=<-c:default:};return v==1<<40}`,
		"reflect":   `func Check()bool{v:=int(1<<40);r:=reflect.ValueOf(&v).Elem();r.SetInt(1<<45);t:=reflect.TypeOf(struct{A byte;B int}{});return r.Int()==1<<45&&v==1<<45&&t.Field(1).Offset==8&&t.Size()==16&&reflect.TypeOf(v).Bits()==64&&reflect.TypeOf([]int{}).Size()==24}`,
		"headers":   `func Check()bool{s:=[]int{1<<40,2};h:=(*reflect.SliceHeader)(unsafe.Pointer(&s));str:="hello";sh:=(*reflect.StringHeader)(unsafe.Pointer(&str));return h.Len==2&&h.Cap==2&&unsafe.Pointer(h.Data)==unsafe.Pointer(unsafe.SliceData(s))&&sh.Len==5&&unsafe.Pointer(sh.Data)==unsafe.Pointer(unsafe.StringData(str))}`,
		"fmt":       `func Check()bool{return fmt.Sprint(int(1<<40))=="1099511627776"}`,
		"reflectcollections": `func Check()bool{
    m:=reflect.MakeMapWithSize(reflect.TypeOf(map[int]int{}),2)
    m.SetMapIndex(reflect.ValueOf(int(1<<40)),reflect.ValueOf(int(1<<45)))
    c:=reflect.MakeChan(reflect.TypeOf(make(chan int)),3)
    c.Send(reflect.ValueOf(int(1<<40)))
    i,v,ok:=reflect.Select([]reflect.SelectCase{{Dir:reflect.SelectRecv,Chan:c}})
    s:=reflect.MakeSlice(reflect.TypeOf([]int{}),2,4)
    return m.Len()==1&&m.MapIndex(reflect.ValueOf(int(1<<40))).Int()==1<<45&&i==0&&ok&&v.Int()==1<<40&&c.Len()==0&&c.Cap()==3&&s.Len()==2&&s.Cap()==4&&s.Type().Size()==24
}`,
		"omittedrange": `func Check()bool{n:=0;for range "世a"{n++};m:=map[int]int{1:2,3:4};for range m{n++};for k:=range m{n+=k};return n==8}`,
		"closure":      `func Check() bool {x:=int(1<<40);f:=func()int{x++;return x};return f()==1099511627777&&f()==1099511627778}`,
	} {
		t.Run(name, func(t *testing.T) {
			e := New()
			e.IntBits = 64
			prefix := "package main\n"
			if name == "debugsettings" {
				prefix += "import (\"runtime\";\"runtime/debug\")\n"
			}
			if name == "bits" {
				prefix += "import \"math/bits\"\n"
			}
			if name == "layout" {
				prefix += "import \"unsafe\"\n"
			}
			if name == "fmt" {
				prefix += "import \"fmt\"\n"
			}
			if name == "reflectcollections" {
				prefix += "import \"reflect\"\n"
			}
			if name == "reflect" {
				prefix += "import \"reflect\"\n"
			}
			if name == "headers" {
				prefix += "import (\"unsafe\";\"reflect\")\n"
			}
			module, err := e.Compile("model.go", []byte(prefix+src))
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("Check=%v,%v", got, err)
			}
		})
	}
}

func TestModel64LargeOffsets(t *testing.T) {
	// The upstream issue6036 compile-only fixture requires a 64-bit language
	// int, even though each physical pointer and memory access remains wasm32.
	const source = `package main
type T struct { Large [1<<31]byte; A, B int }
func F(t *T) { t.B=t.A }
type T2 [1<<31+2]byte
func F2(t *T2) { t[1<<31+1]=42 }
type T3 [1<<15+1][1<<15+1]int
func F3(t *T3) { t[1<<15][1<<15]=42 }
type S struct { A, B int32 }
type T4 [1<<29+1]S
func F4(t *T4) { t[1<<29].B=42 }
`
	if _, err := New().Compile("issue6036.go", []byte(source)); err == nil {
		t.Fatal("default wasm32 model accepted an array length overflowing int")
	}
	e := New()
	e.IntBits = 64
	module, err := e.Compile("issue6036.go", []byte(source))
	if err != nil {
		t.Fatal(err)
	}
	// A nil argument must trap before an unrepresentable offset can wrap and
	// touch unrelated linear memory. Call also validates all Wasm functions.
	for _, name := range []string{"F", "F2", "F3", "F4"} {
		if _, err := e.Call(t.Context(), module, name, 0); err == nil {
			t.Fatalf("%s(nil) succeeded", name)
		}
	}
}
