package go2wasm_test

import (
	"bytes"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

func TestCompileReflectionCalls(t *testing.T) {
	e := go2wasm.New()
	var output bytes.Buffer
	e.Output = &output
	module, err := e.Compile("reflect.go", []byte(`package main

import (
	"reflect"
	"runtime"
)

type count int
func (n count) Add(d float64) float64 { return float64(n) + d }

func total(n int8, rest ...int16) int {
	sum := int(n)
	for _, x := range rest { sum += int(x) }
	return sum
}

func main() {
	in := reflect.ValueOf
	x := in(count(2))
	method, _ := x.Type().MethodByName("Add")
	r := method.Func.Call([]reflect.Value{x, in(3.5)})
	println(r[0].Float() == 5.5)
	bound := x.MethodByName("Add").Interface().(func(float64) float64)
	println(bound(6.25) == 8.25)

	sum := in(total)
	println(sum.Call([]reflect.Value{in(int8(-5)), in(int16(13)), in(int16(-3))})[0].Int())
	println(sum.CallSlice([]reflect.Value{in(int8(-5)), in([]int16{13, -3})})[0].Int())

	type pair struct{ name string; offset int64 }
	d := int64(7)
	f := reflect.MakeFunc(reflect.TypeFor[func(pair) (string, int64)](), func(args []reflect.Value) []reflect.Value {
		runtime.GC()
		p := args[0].Interface().(pair)
		return []reflect.Value{in(p.name + "!"), in(p.offset + d)}
	})
	g := f.Interface().(func(pair) (string, int64))
	runtime.GC()
	a, b := g(pair{"direct", 1<<40})
	println(a, b)
	r = f.Call([]reflect.Value{in(pair{"nested", 9})})
	println(r[0].String(), r[1].Int())

	defer func() { println(recover() != nil) }()
	sum.Call([]reflect.Value{in("not an integer")})
}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(module); err != nil {
		t.Fatal(err)
	}
	const want = "true\ntrue\n5\n5\ndirect! 1099511627783\nnested! 16\ntrue\n"
	if got := output.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestCompileReflectMaps(t *testing.T) {
	e := go2wasm.New()
	module, err := e.Compile("maps.go", []byte(`package main

import (
	"reflect"
	"runtime"
)

type key struct { name string; index int16 }
type payload [129]byte
func check(ok bool) { if !ok { panic("reflect map check failed") } }
func boxed() any {
	return reflect.ValueOf(map[int]int{7:42}).Interface()
}
func rejected(f func()) (failed bool) {
	defer func() { failed = recover() != nil }()
	f()
	return
}

func main() {
	nested := boxed()
	runtime.GC()
	check(nested.(map[int]int)[7] == 42)
	v := reflect.ValueOf
	m := reflect.MakeMapWithSize(reflect.TypeFor[map[key]payload](), 1)
	raw := m.Interface().(map[key]payload)
	var data payload
	for i := 0; i < 50; i++ {
		data[128] = byte(i)
		m.SetMapIndex(v(key{"k", int16(i)}), v(&data).Elem())
	}
	runtime.GC()
	k := key{"k", 17}
	check(raw[k][128] == 17)
	saved := m.MapIndex(v(k))
	raw[k] = payload{3}
	check(saved.Index(128).Uint() == 17 && m.MapIndex(v(k)).Index(0).Uint() == 3)
	m.SetMapIndex(v(k), reflect.Value{})
	check(len(raw) == 49 && !m.MapIndex(v(k)).IsValid())
	check(rejected(func() { m.SetMapIndex(v(k), v(99)) }) && len(raw) == 49)
	it := m.MapRange()
	check(it.Next())
	m.Clear()
	check(len(raw) == 0 && !it.Next())

	a := reflect.MakeMap(reflect.TypeFor[map[any]any]())
	a.SetMapIndex(v("name"), v(-8))
	check(a.Interface().(map[any]any)["name"] == -8)
	check(rejected(func() { a.SetMapIndex(v([]int{1}), v(1)) }))
	var nilMap map[int]int
	check(rejected(func() { v(nilMap).SetMapIndex(v(2), v(5)) }))
	s := []string{"a", "b", "c"}
	v(s[:2]).Clear()
	check(s[0] == "" && s[1] == "" && s[2] == "c")
}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(module); err != nil {
		t.Fatal(err)
	}
}

func TestCompileReflectChannels(t *testing.T) {
	e := go2wasm.New()
	module, err := e.Compile("channels.go", []byte(`package main

import (
	"reflect"
	"runtime"
	"runtime/debug"
)

type item struct {
	N       int
	Text    string
	Payload [32]int64
}

func check(ok bool, step int) {
	if !ok {
		panic(step)
	}
}
func rejected(f func()) (failed bool) {
	defer func() { failed = recover() != nil }()
	f()
	return
}
func main() {
	v := reflect.ValueOf
	t := reflect.ChanOf(reflect.BothDir, reflect.TypeOf(item{}))
	check(t == reflect.TypeFor[chan item](), 1)
	rv := reflect.MakeChan(t, 1)
	c := rv.Interface().(chan item)
	check(rv.IsValid() && rv.Len() == 0 && rv.Cap() == 1, 2)
	x, ok := rv.TryRecv()
	check(!ok && !x.IsValid(), 3)
	a := item{N: 7, Text: "saved"}
	a.Payload[31] = 1 << 55
	check(rv.TrySend(v(&a).Elem()) && !rv.TrySend(v(a)), 4)
	a.N = 19
	runtime.GC()
	y := <-c
	check(y.N == 7 && y.Text == "saved" && y.Payload[31] == 1<<55, 5)
	c <- a
	x, ok = rv.TryRecv()
	check(ok && x.Interface().(item) == a, 6)
	rv.Close()
	x, ok = rv.TryRecv()
	check(!ok && x.IsValid() && x.Interface().(item) == (item{}), 7)
	check(rejected(func() { rv.Close() }) && rejected(func() { rv.TrySend(v(a)) }), 8)
	d := make(chan int8)
	var send chan<- int8 = d
	var recv <-chan int8 = d
	check(rejected(func() { v(send).TryRecv() }) && rejected(func() { v(recv).TrySend(v(int8(1))) }) && rejected(func() { v(recv).Close() }), 9)
	check(rejected(func() { reflect.MakeChan(v(send).Type(), 1) }) && rejected(func() { v(d).TrySend(v(1)) }), 10)
	var nilCh chan int8
	x, ok = v(nilCh).TryRecv()
	check(!ok && !x.IsValid() && !v(nilCh).TrySend(v(int8(1))), 11)
	cases := []reflect.SelectCase{{Dir: reflect.SelectRecv, Chan: v(nilCh)}, {Dir: reflect.SelectDefault}, {Dir: reflect.SelectSend}, {Dir: reflect.SelectRecv, Chan: v(recv)}}
	i, x, ok := reflect.Select(cases)
	check(i == 1 && !ok && !x.IsValid(), 12)
	check(rejected(func() { reflect.Select(append(cases, cases[1])) }), 13)
	cases[1] = reflect.SelectCase{Dir: reflect.SelectRecv, Chan: v(nilCh)}
	go func() { v(send).Send(v(int8(-12))); runtime.GC() }()
	i, x, ok = reflect.Select(cases)
	check(i == 3 && ok && x.Int() == -12, 14)
	done := make(chan bool)
	go func() {
		i, x, ok := reflect.Select([]reflect.SelectCase{{Dir: reflect.SelectRecv, Chan: v(recv)}, {Dir: reflect.SelectRecv, Chan: v(recv)}})
		done <- (i == 0 || i == 1) && ok && x.Int() == 34
	}()
	runtime.Gosched()
	runtime.GC()
	d <- 34
	check(<-done, 15)
	check(!v(send).TrySend(v(int8(1))), 16)
	go func() {
		i, x, ok := reflect.Select([]reflect.SelectCase{{Dir: reflect.SelectSend, Chan: v(send), Send: v(int8(-34))}})
		done <- i == 0 && !ok && !x.IsValid()
	}()
	runtime.Gosched()
	runtime.GC()
	check(<-d == -34 && <-done, 17)
	close(d)
	i, x, ok = reflect.Select(cases)
	check(i == 3 && !ok && x.IsValid() && x.Int() == 0, 18)
	z := reflect.MakeChan(reflect.TypeOf((chan struct{})(nil)), 3)
	z.Send(v(struct{}{}))
	x, ok = z.Recv()
	check(ok && x.Interface() == struct{}{}, 19)
	anyChan := make(chan any, 1)
	v(anyChan).Send(v("through interface"))
	runtime.GC()
	check(<-anyChan == "through interface", 20)

	wait := make(chan int)
	go func() {
	    done <- rejected(func(){ v(wait).Send(v(5)) })
	}()
	runtime.Gosched()
	close(wait)
	check(<-done,21)

	// The runtime can park a large dynamic select on the heap. Its
	// index and result must survive GC and switching between tasks.
	big := make([]reflect.SelectCase, 8192)
	for j := range big { big[j].Dir = reflect.SelectRecv }
	input := make(chan string)
	big[len(big)-1].Chan = v(input)
	go func(){
	    runtime.GC()
	    input <- "ready"
	}()
	i,x,ok = reflect.Select(big)
	check(i==len(big)-1 && ok && x.String()=="ready",22)

	// The case array fits in the physical shadow stack, but exceeds
	// the configured limit. The runtime must still use a heap record.
	before := debug.SetMaxStack(64 << 10)
	big[2999] = reflect.SelectCase{Dir:reflect.SelectDefault}
	i,_,_ = reflect.Select(big[:3000])
	debug.SetMaxStack(before)
	check(i == 2999, 23)
}
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(module); err != nil {
		t.Fatal(err)
	}
}

func TestCompileReflectedValues(t *testing.T) {
	e := go2wasm.New()
	var output bytes.Buffer
	e.Output = &output
	module, err := e.Compile("values.go", []byte(`package main

import (
    "fmt"
    "reflect"
)

type number int
func (n number) String() string { return "non-nil" }
type status int
func (s *status) String() string { if s==nil{return "empty"}; return "set" }
type result struct{ n int }
func (*result) Read(p []byte) (result,error) {
    if p!=nil { panic("unexpected slice") }
    return result{13},nil
}
func nested[A any]() string {
    type leaf[B any] int
    type branch[B any] int
    return reflect.TypeOf(branch[leaf[A]](0)).String()
}
var zero [0]int
func main() {
    count:=0
    inc:=func() int {count++; return count}
    data:=struct{_,n int}{inc(),inc()}
    println(count,reflect.ValueOf(data).Field(0).Int(), data.n)
    println(new([0]int)==&zero)
    pair:=func() (number,bool){count++; return number(count),true}
    defer println(pair())
    println(count)
    fmt.Println((*number)(nil),(*status)(nil))
    println(nested[int]())
    read:=reflect.ValueOf(&result{}).MethodByName("Read").Interface().(func([]byte)(result,error))
    v,err:=read(nil)
    println(v.n,err==nil)
}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Run(module); err != nil {
		t.Fatal(err)
	}
	const want = "2 0 2\ntrue\n3\n<nil> empty\nmain.branch[int;main.leaf[int;int]·1]\n13 true\n3 true\n"
	if got := output.String(); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestReflectedImportedField(t *testing.T) {
	e := go2wasm.New()
	e.Packages = map[string]map[string][]byte{
		"model": {"model.go": []byte(`package model
type Status int
func (Status) String() string { return "ready" }
type Record struct { State Status }`)},
	}
	module, err := e.Compile("probe.go", []byte(`package probe
import ("reflect"; "model")
func Check() bool {
    field := reflect.ValueOf(model.Record{}).Field(0).Interface()
    s, ok := field.(interface{ String() string })
    return ok && s.String() == "ready"
}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.Call(t.Context(), module, "Check"); err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("reflected field lost its method: %v, %v", got, err)
	}
}

func TestReflectedStorage(t *testing.T) {
	m := gcModule(t, `package probe
import ("fmt";"reflect";"runtime";"unsafe")
type Node struct{
    Value int16 "json:\"value\""
    next *Node
}
type note string
func(n note)String()string{return "<"+string(n)+">"}
func BoxedResult()bool{
    type pair struct{ A,B int }
    x:=pair{1,2}
    fn:=reflect.MakeFunc(reflect.TypeOf((func()any)(nil)),func([]reflect.Value)[]reflect.Value{
        return []reflect.Value{reflect.ValueOf(&x).Elem()}
    }).Interface().(func()any)
    v:=fn()
    x.A=100
    runtime.GC()
    return v.(pair)==(pair{1,2}) && fn().(pair)==x
}
func Layout()bool{
    t:=reflect.TypeFor[Node]()
    f,ok:=t.FieldByName("Value")
    if !ok || f.Tag.Get("json")!="value" || f.Type!=reflect.TypeOf(int16(0)) || t.Name()!="Node" || t.Size()!=unsafe.Sizeof(Node{}){return false}
    x:=reflect.New(t)
    v:=x.Elem()
    if v.Field(1).CanInterface() || !v.Field(0).CanSet() {return false}
    v.Field(0).SetInt(-12)
    snapshot:=v.Interface().(Node)
    v.Field(0).SetInt(9)
    runtime.GC()
    return snapshot.Value==-12 && x.Interface().(*Node).Value==9 && v.Addr().Interface()==x.Interface()
}
func Cyclic()bool{
    x,y:=&Node{},&Node{}
    x.next=x;y.next=y
    a:=map[string][]any{"x":{x, []int{}, "yes"}}
    b:=map[string][]any{"x":{y, []int{}, "yes"}}
    if !reflect.DeepEqual(a,b)||reflect.DeepEqual([]int{},[]int(nil)){return false}
    y.Value=1
    return !reflect.DeepEqual(a,b)
}
var finalized bool
func released(*Node){finalized=true}
func reflectedSlice(view bool)reflect.Value{
    v:=reflect.MakeSlice(reflect.TypeOf([]*Node{}),3,4)
    p:=&Node{Value:42}
    runtime.SetFinalizer(p,released)
    v.Index(1).Set(reflect.ValueOf(p))
    if view {return v.Slice3(1,2,3)}
    return v
}
func SliceRoots()bool{
    x,y:=reflectedSlice(false),reflectedSlice(true)
    runtime.GC()
    runtime.GC()
    return !finalized && x.Index(1).Elem().Field(0).Int()==42 && y.Index(0).Elem().Field(0).Int()==42
}
func Collections()bool{
    v:=reflect.MakeSlice(reflect.TypeOf([]int{}),1,3)
    v.Index(0).SetInt(5)
    u:=reflect.Append(v,reflect.ValueOf(4))
    w:=reflect.AppendSlice(u,reflect.ValueOf([]int{7}))
    reflect.Swapper(w.Interface())(0,2)
    return reflect.DeepEqual(w.Interface(),[]int{7,4,5}) && v.Index(0).Int()==7
}
func Format()bool{
    return fmt.Sprintf("%+v %v %v %q",struct{N int}{3},map[int]string{12:"x",2:"y"},[]note{"p"},[][]byte{[]byte("go")})=="{N:3} map[2:y 12:x] [<p>] [\"go\"]"
}`)
	for _, name := range []string{"Layout", "Cyclic", "Collections", "Format", "BoxedResult", "SliceRoots"} {
		gcCheck(t, m, name, 1)
	}
}

func TestReflectImplements(t *testing.T) {
	m := gcModule(t, `package probe
import (
    "reflect"
    "runtime"
)

type T int
func (T) A(int) bool { return true }
func (*T) Z() {}
type Value interface { A(int) bool }
type Both interface { Z(); A(int) bool }
type Missing interface { A(int) bool; B() }
type Wrong interface { A(int) int }
type Outer struct { *T }

func MethodSets() bool {
    v, p := reflect.TypeFor[T](), reflect.TypeFor[*T]()
    both := reflect.TypeFor[Both]()
    return v.Implements(reflect.TypeFor[Value]()) && !v.Implements(both) &&
        p.Implements(both) && reflect.TypeFor[Outer]().Implements(both) &&
        !p.Implements(reflect.TypeFor[Missing]()) && !v.Implements(reflect.TypeFor[Wrong]()) &&
        v.Implements(reflect.TypeFor[any]()) && p.AssignableTo(both)
}

func MethodScanAllocs() uint64 {
    p, both := reflect.TypeFor[*T](), reflect.TypeFor[Both]()
    var before, after runtime.MemStats
    runtime.ReadMemStats(&before)
    if !p.Implements(both) {
        panic("missing methods")
    }
    runtime.ReadMemStats(&after)
    return after.Mallocs - before.Mallocs
}`)
	gcCheck(t, m, "MethodSets", 1)
	gcCheck(t, m, "MethodScanAllocs", 0)
}

func TestReflectedConversions(t *testing.T) {
	m := gcModule(t, `package probe
import "reflect"
type small int8
type flag bool
type text string
type other struct {X int}
type record struct {X int "json:\"value\""}
type marker interface {Mark() int}
func (x small) Mark() int {return int(x)}
func Numbers() bool {
    v:=reflect.ValueOf(255)
    n:=v.Convert(reflect.TypeFor[small]())
    z:=reflect.ValueOf(complex64(3+4i))
    return n.Int()==-1 && n.Interface().(small)==-1 && !n.CanSet() &&
        n.Convert(reflect.TypeFor[uint16]()).Uint()==65535 &&
        v.Convert(reflect.TypeFor[float64]()).Float()==255 &&
        reflect.ValueOf(-3.5).Convert(reflect.TypeFor[int16]()).Int()==-3 &&
        reflect.ValueOf(true).Convert(reflect.TypeFor[flag]()).Bool() &&
        z.Convert(reflect.TypeFor[complex128]()).Complex()==3+4i &&
        !v.CanConvert(z.Type())
}
func Text() bool {
    v:=reflect.ValueOf(text("a中"))
    b:=v.Convert(reflect.TypeFor[[]byte]())
    r:=v.Convert(reflect.TypeFor[[]rune]())
    return b.Len()==4 && r.Len()==2 && r.Index(1).Int()=='中' &&
        r.Convert(v.Type()).String()=="a中" && b.Convert(v.Type()).String()=="a中" &&
        reflect.ValueOf(uint64(1<<32+65)).Convert(v.Type()).String()=="\uFFFD"
}
func Arrays() bool {
    a:=[]int{1,2}
    v:=reflect.ValueOf(a)
    t:=reflect.TypeFor[[3]int]()
    if !v.Type().ConvertibleTo(t) || v.CanConvert(t) {return false}
    snapshot:=v.Convert(reflect.TypeFor[[2]int]())
    ptr:=v.Convert(reflect.TypeFor[*[2]int]())
    ptr.Elem().Index(0).SetInt(9)
    return a[0]==9 && snapshot.Index(0).Int()==1 && !snapshot.CanSet()
}
func Names() bool {
    x:=other{5}
    p:=reflect.ValueOf(&x)
    p.Convert(reflect.TypeFor[*record]()).Elem().Field(0).SetInt(7)
    i:=reflect.ValueOf(small(9)).Convert(reflect.TypeFor[marker]())
    return x.X==7 && i.Kind()==reflect.Interface && i.Elem().Int()==9 &&
        i.Convert(reflect.TypeFor[any]()).Interface().(small)==9
}`)
	for _, name := range []string{"Numbers", "Text", "Arrays", "Names"} {
		gcCheck(t, m, name, 1)
	}
}

func TestReflectConstructedTypesSurviveFunctionLookup(t *testing.T) {
	m := gcModule(t, `package probe

import (
	"reflect"
	"runtime"
)

type Token struct{ Number int32 }

func seed() {
	reflect.PointerTo(reflect.TypeOf(Token{}))
	for i := 1; i <= 64; i++ {
		reflect.ArrayOf(i, reflect.TypeOf(Token{}))
	}
	// Look up a static signature after constructing heap types.
	reflect.TypeOf((func(func(uint64)))(nil)).In(0)
}

var objects [][]byte

func Check() bool {
	seed()
	runtime.GC()
	for i := 0; i < 128; i++ {
		data := make([]byte, 160)
		for j := range data {
			data[j] = byte(i + 1)
		}
		objects = append(objects, data)
	}
	runtime.GC()
	elem := reflect.TypeOf(Token{})
	ptr := reflect.PointerTo(elem)
	if ptr.Kind() != reflect.Pointer || ptr.Elem() != elem {
		return false
	}
	for i := 1; i <= 64; i++ {
		a := reflect.ArrayOf(i, elem)
		if a.Len() != i || a.Elem() != elem {
			return false
		}
	}
	return true
}
`)
	gcCheck(t, m, "Check", 1)
}

func TestCanonicalSignaturesAcrossGC(t *testing.T) {
	m := gcModule(t, `package probe
import ("reflect"; "runtime")
type X int
func (x X) Add(n int) int {return int(x)+n}
func (x X) Other(n int) string {return "ok"}
func Check() bool {
	t:=reflect.TypeOf(X(0))
	a:=reflect.TypeOf(X.Add)
	b:=reflect.TypeOf(X.Other)
	for i:=1;i<=20;i++ {
		reflect.ArrayOf(i,t)
		ma:=t.Method(0)
		mb:=t.Method(1)
		runtime.GC()
		if ma.Type!=a || mb.Type!=b || t.Method(0).Type!=a || t.Method(1).Type!=b {return false}
		if reflect.ValueOf(X(i)).Method(0).Call([]reflect.Value{reflect.ValueOf(1)})[0].Int()!=int64(i+1) {return false}
	}
	return true
}`)
	gcCheck(t, m, "Check", 1)
}

func TestReflectPointerIdentityAcrossGC(t *testing.T) {
	m := gcModule(t, `package probe
import ("reflect"; "runtime")
type A struct{ N int }
type B struct{ N int }
type Named *A
type Alias = A
func Check() bool {
	a, b := reflect.TypeOf(A{}), reflect.TypeOf(B{})
	ptr := reflect.PointerTo(a)
	if ptr != reflect.TypeOf((*Alias)(nil)) || ptr == reflect.TypeOf(Named(nil)) || ptr == reflect.PointerTo(b) {
		return false
	}
	pa := reflect.PointerTo(reflect.ArrayOf(7, a))
	pb := reflect.PointerTo(reflect.ArrayOf(7, b))
	runtime.GC()
	return pa != pb && pa == reflect.PointerTo(reflect.ArrayOf(7, a)) &&
		pb == reflect.PointerTo(reflect.ArrayOf(7, b)) && pa.Elem().Elem() == a && pb.Elem().Elem() == b
}`)
	gcCheck(t, m, "Check", 1)
}
