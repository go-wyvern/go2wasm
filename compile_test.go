package go2wasm_test

import (
	"bytes"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

func ExampleEngine_Compile() {
	e := go2wasm.New()
	m, err := e.Compile("calc.go", []byte(`package calc
func Add(x, y int32) int32 { return x+y }`))
	if err != nil {
		panic(err)
	}
	got, err := e.Call(context.Background(), m, "Add", 20, 22)
	if err != nil {
		panic(err)
	}
	fmt.Println(got[0])
	// Output: 42
}

func TestCompileFiles(t *testing.T) {
	// Remove tools from PATH. Compilation and execution both run in process.
	t.Setenv("PATH", t.TempDir())
	sources := map[string][]byte{
		"z.go": []byte("package calc\nfunc twice(x int) int { return 2*x }"),
		"a.go": []byte("package calc\nfunc Evaluate(x int) int { return twice(x)+1 }"),
	}
	e := go2wasm.New()
	module, err := e.CompileFiles(sources)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(module, []byte("\x00asm\x01\x00\x00\x00")) {
		t.Fatal("missing Wasm v1 header")
	}
	again, err := e.CompileFiles(sources)
	if err != nil || !bytes.Equal(module, again) {
		t.Fatal("non-deterministic compilation", err)
	}
	got, err := e.Call(t.Context(), module, "Evaluate", 20)
	if err != nil || len(got) != 1 || got[0] != 41 {
		t.Fatalf("got %v, %v", got, err)
	}
	if err := e.Run(module); err == nil {
		t.Fatal("expected missing main error")
	}
	if _, err := e.Call(t.Context(), module, "Evaluate"); err == nil {
		t.Fatal("expected arity error")
	}
	if err := e.Run([]byte("invalid wasm")); err == nil {
		t.Fatal("accepted invalid Wasm")
	}
}

// Exercise indices, counts and block lengths that need more than one LEB byte.
func TestLargeModule(t *testing.T) {
	var src strings.Builder
	src.WriteString("package large\n")
	for i := range 130 {
		fmt.Fprintf(&src, "func F%03d(x int) int { return x+%d }\n", i, i)
	}
	src.WriteString("func Z(x int) int {\n")
	for i := range 130 {
		fmt.Fprintf(&src, "x=F%03d(x)\n", i)
	}
	src.WriteString("return x }")
	e := go2wasm.New()
	module, err := e.Compile("large.go", []byte(src.String()))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Call(t.Context(), module, "Z", 1)
	if err != nil || len(got) != 1 || got[0] != 1+129*130/2 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestUnsupportedPrograms(t *testing.T) {
	e := go2wasm.New()
	if _, err := e.CompileFiles(nil); err == nil {
		t.Fatal("accepted empty input")
	}
	for _, src := range []string{
		"func Test(",
		"func Test() int { return missing }",
		"func Test() int { return 1<<32 }",
		"func Test(c <-chan int) { c<-1 }",
		"func Test(c chan<- int) { select { case <-c: default: } }",
		"func Test() { println(1) }",
		"func init() { println(1) }",
		"import \"fmt\"",
	} {
		if m, err := e.Compile("case.go", []byte("package test\n"+src+"\nfunc OK() {}")); err == nil || m != nil {
			t.Errorf("unexpected success for %s", src)
		}
	}
}

func TestNestedControlFlow(t *testing.T) {
	const src = `package sample
func Count(n int32) int32 {
	var count int32
	for i := int32(0); i < n; i++ {
		if i%2 == 0 { continue }
		for j := int32(0); j < i; j++ {
			if j == 4 { break }
			count++
		}
	}
	return count
}
func Odd(n int32) bool { return n != 0 && even(n-1) }
func even(n int32) bool { return n == 0 || Odd(n-1) }
`
	e := go2wasm.New()
	m, err := e.Compile("flow.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		arg, want uint64
	}{
		{"Count", 0, 0}, {"Count", 10, 16},
		{"Odd", 0, 0}, {"Odd", 27, 1}, {"Odd", 52, 0},
	} {
		got, err := e.Call(t.Context(), m, tc.name, tc.arg)
		if err != nil || len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s(%d) got %v, %v, want %d", tc.name, tc.arg, got, err, tc.want)
		}
	}
}

func TestScalarSemantics(t *testing.T) {
	const src = `package sample

func Trunc(x float64)int32{return int32(x)}
func ToFloat(x uint64)float32{return float32(x)}
func Unsigned(x float32)uint64{return uint64(x)}
func ToDouble(x int32)float64{return float64(x)}
func Min(x,y float64)float64{return min(x,y)}
func Max(x,y,z uint64)uint64{return max(x,y,z)}
func Clip(x int32)int32{return min(max(x,-5),5)}
func Div(x, y int32) int32 { return x / y }
func Rem(x, y int32) int32 { return x % y }
func Div64(x, y int64) int64 { return x / y }
func Left(x uint32, n int64) uint32 { return x << n }
func Right(x int32, n uint64) int32 { return x >> n }
func Logical(x uint64, n uint32) uint64 { return x >> n }
func Widen(x int32) int64 { return int64(x) }
func Extend(x uint32) uint64 { return uint64(x) }
func Narrow(x uint64) uint32 { return uint32(x) }
func Neg(x float32) float32 { return -x }
func Mean(x, y float64) float64 { return (x + y) / 2 }
func Safe(x int32) bool { return x != 0 && 12/x > 1 }
func Constant(x int) uint32 {
	if true { return ^uint32(x) &^ 4 }
	return 0
}
func Large() uint64 { return 0xffffffffffffffff }
func Compare(x float64) bool { return !(float32(x) < 0.5) }
func pair(x, y uint32) uint32 { return x*10 + y }
func Swap(n uint32) uint32 {
	x, y := uint32(3), uint32(7)
	for i := uint32(0); i < n; i++ { x, y = y, x }
	return pair(x, y)
}
`
	engine := go2wasm.New()
	wasm, err := engine.Compile("sample.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, want uint64, args ...uint64) {
		t.Helper()
		got, err := engine.Call(t.Context(), wasm, name, args...)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("%s%v = %v, %v, want [%d]", name, args, got, err, want)
		}
	}
	bits := func(x int32) uint64 { return uint64(uint32(x)) }

	// Go wraps MinInt / -1, while Wasm's signed division traps.
	for _, p := range [][2]int32{{-17, 3}, {17, -3}, {math.MinInt32, -1}} {
		x, y := p[0], p[1]
		check("Div", bits(x/y), bits(x), bits(y))
		check("Rem", bits(x%y), bits(x), bits(y))
	}
	min, negOne := int64(math.MinInt64), int64(-1)
	check("Div64", uint64(min/negOne), uint64(min), uint64(negOne))
	if _, err := engine.Call(t.Context(), wasm, "Div", 1, 0); err == nil {
		t.Error("division by zero succeeded")
	}

	// Wasm masks shift counts modulo the operand width. Go does not.
	for _, n := range []uint64{1, 32, 33, 1 << 32} {
		check("Left", uint64(uint32(3)<<n), 3, n)
		check("Right", bits(int32(-15)>>n), bits(-15), n)
	}
	for _, n := range []uint32{32, 64, 65} {
		check("Logical", uint64(math.MaxUint64)>>n, math.MaxUint64, uint64(n))
	}
	if _, err := engine.Call(t.Context(), wasm, "Left", 1, uint64(negOne)); err == nil {
		t.Error("negative shift succeeded")
	}

	check("Trunc", bits(-5), math.Float64bits(-5.99))
	check("ToFloat", uint64(math.Float32bits(float32(math.MaxUint64))), math.MaxUint64)
	check("Unsigned", 1<<40, uint64(math.Float32bits(1<<40)))
	check("ToDouble", math.Float64bits(-32), bits(-32))
	check("Min", 1<<63, 0, 1<<63)
	check("Max", math.MaxUint64, 0, math.MaxUint64, 2)
	check("Clip", bits(-5), bits(-12))
	check("Widen", math.MaxUint64, math.MaxUint32)
	check("Extend", math.MaxUint32, math.MaxUint32)
	check("Narrow", 42, 1<<40|42)
	zero := float32(0)
	check("Neg", uint64(math.Float32bits(-zero)), 0)
	check("Mean", math.Float64bits(1.25), math.Float64bits(-1), math.Float64bits(3.5))
	check("Safe", 0, 0)
	check("Safe", 1, 3)
	check("Constant", uint64(^uint32(8)&^4), 8)
	check("Large", math.MaxUint64)
	check("Compare", 0, math.Float64bits(0.25))
	check("Compare", 1, math.Float64bits(0.5))

	// Back-edge phi assignments must happen in parallel.
	check("Swap", 37, 0)
	check("Swap", 73, 3)
	check("Swap", 37, 4)
}

func TestMemorySemantics(t *testing.T) {
	const src = `package sample
import "runtime"
type item struct {
    tag int8
    price float64
    weight float32
    count uint16
    code int16
    ok bool
    data [2]int64
    link *int
}
func update(x item) (item,*int) {
    x.data[1]++
    x.tag++
    x.code--
    *x.link += 3
    return x, x.link
}
func Values() (int,int,int,int,int64,int64,float32,float64,bool) {
    p := new(int)
    xs := [2]item{{}, {127, 2.5, -1.25, 65535, -32768, true, [2]int64{1,1<<40},p}}
    y, link := update(xs[1])
    saved := xs
    xs[1] = item{}
    runtime.GC()
    return int(saved[1].tag),int(y.tag),int(y.code),int(saved[1].count),saved[1].data[1],
        y.data[1],y.weight,y.price,y.ok && link==p && *link==3 && xs[1].link==nil && xs[1].data[1]==0
}
func Equal(x float64) bool {
    type record struct{ flag bool; a [2][3]float64; ptr *int }
    a:=[3]record{}
    a[2].a[1][2]=x
    b:=a
    if x!=x {return a!=b}
    b[2].a[1][2]=0
    if a!=b {return false}
    b[2].ptr=new(int)
    return a!=b && a==[3]record{}
}
func reset(a [100]int32) int32 {
    a[99] = 99
    var empty [100]int32
    a = empty
    return a[0]+a[99]
}
func Zero() int32 { return reset([100]int32{}) }
func Nil() bool {
    var s []int
    empty := make([]int,0)
    return s==nil && s[:]==nil && len(s)==0 && cap(s)==0 && empty!=nil &&
        empty[:]!=nil && []int{}!=nil && append(s, s...)==nil && copy(s,empty)==0
}
func Slices(n int) (int,int,int,int,int,int) {
    a := make([]int, n, n+3)
    for i := range a { a[i] = i+1 }
    b := append(a, 4, 5)
    c := b[1:3:3]
    d := append(c, 9)
    d[0] = 10
    copied := copy(b[1:], b)
    // b is now [1,1,2,3,4]. d has a separate array.
    b = append(b[:1], b[1:4]...)
    clear(b[1:3])
    var sum int
    for _, v := range b { sum += v }
    return a[1],cap(c),d[0]+d[1]+d[2],copied,sum,len(b)
}
func Grow(n int) (int,int,int) {
    var a []uint8
    for i:=0;i<n;i++ { a=append(a,uint8(i)) }
    p:=(*[2]uint8)(a[254:])
    p[1]++
    return len(a),int(a[254]),int(a[255])
}
func Nested(n int) int {
    a := make([][]int,n)
    a[0]=[]int{3,4}
    b := append(a, a...)
    runtime.GC()
    b[n][1]++
    return a[0][1]
}
func Empty(n int) bool {
    a := make([]struct{}, n)
    a = append(a, struct{}{})
    return a!=nil && len(a)==n+1 && &a[n]!=nil
}
`
	e := go2wasm.New()
	m, err := e.Compile("memory.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, want []uint64, args ...uint64) {
		t.Helper()
		got, err := e.Call(t.Context(), m, name, args...)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s%v = %v, %v, want %v", name, args, got, err, want)
		}
	}
	check("Values", []uint64{127, 1<<32 - 128, 32767, 65535, 1 << 40, 1<<40 + 1, uint64(math.Float32bits(-1.25)), math.Float64bits(2.5), 1})
	check("Equal", []uint64{1}, math.Float64bits(math.Copysign(0, -1)))
	check("Equal", []uint64{1}, math.Float64bits(math.NaN()))
	check("Equal", []uint64{0}, math.Float64bits(1.5))
	check("Zero", []uint64{0})
	check("Nil", []uint64{1})
	check("Slices", []uint64{0, 2, 22, 4, 4, 4}, 3)
	check("Grow", []uint64{260, 254, 0}, 260)
	check("Nested", []uint64{5}, 3)
	check("Empty", []uint64{1}, 4)
}

func TestMemoryTraps(t *testing.T) {
	const src = `package sample
type pair struct{ a,b int }
func Field() int { var p *pair; return p.b }
func Store() { var p *int; *p=3 }
func Array() []int { var p *[2]int; return p[:] }
func Index(i uint64) int { a := [3]int{7,8,9}; return a[i] }
func Bounds(i,j,k int) int { a:=make([]int,2,4); return len(a[i:j:k]) }
func Make(n,c int) int { return len(make([]int64,n,c)) }
func Cast(n int) int { p:=(*[2]int)(make([]int,n)); return p[1] }
`
	e := go2wasm.New()
	m, err := e.Compile("traps.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	// First validate the module, so invalid Wasm cannot mask a missing trap.
	if v, err := e.Call(t.Context(), m, "Index", 1); err != nil || len(v) != 1 || v[0] != 8 {
		t.Fatalf("Index(1) = %v, %v", v, err)
	}
	trap := func(name string, args ...uint64) {
		t.Helper()
		if _, err := e.Call(t.Context(), m, name, args...); err == nil {
			t.Errorf("%s%v did not trap", name, args)
		}
	}
	trap("Field")
	trap("Store")
	trap("Array")
	trap("Index", 3)
	trap("Index", 1<<32)
	trap("Bounds", 2, 1, 3)
	trap("Bounds", 0, 3, 2)
	trap("Bounds", 0, 1, 5)
	trap("Bounds", math.MaxUint32, 1, 2)
	trap("Make", 3, 2)
	trap("Make", math.MaxUint32, 2)
	trap("Make", 1, 1<<30)
	trap("Cast", 1)
}

func TestCompileInterfaces(t *testing.T) {
	const src = `package sample
import "runtime"
type Reader interface{ Read() int32 }
type Counter interface{ Read() int32; Add(int32) }
type Other interface{ Read() int64 }
type Cell struct { N int32 }
func (c Cell) Read() int32 {return c.N}
func (c *Cell) Add(delta int32) {c.N+=delta}
type Holder struct { Cell }
type Number int64
func (n Number) Read() int32 {return int32(n)}
type Weight float64
func (w Weight) Scale(x float64) (float64,int) {return float64(w)*x,7}
func narrow(c Counter) Reader {return c}
func read(r Reader) int32 {runtime.GC();return r.Read()}
func Step() int32 {
    var x any=&Holder{Cell{40}}
    c,ok:=x.(Counter)
    if !ok{return 0}
    c.Add(2)
    return read(narrow(c))
}
func Value() bool {
    var x any=Cell{42}
    v,ok:=x.(Cell)
    _,wrong:=x.(Other)
    z,missing:=x.(Holder)
    return ok && !missing && z.N==0 && !wrong && read(x.(Reader))==v.N
}
func Nil() bool {
    var p *Cell
    var x any=p
    v,ok:=x.(*Cell)
    var y any
    _,present:=y.(any)
    return x!=nil && ok && v==nil && y==nil && !present && x!=y
}
func Numeric() bool {
    var w interface{Scale(float64)(float64,int)}=Weight(21)
    a,b:=w.Scale(2)
    var x,y,z any=int32(23),int32(23),uint32(23)
    return a==42 && b==7 && x==y && x!=z && read(Number(42))==42
}
func Bad() int32 {var x any=Cell{};return x.(int32)}
`
	e := go2wasm.New()
	module, err := e.Compile("iface.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]uint64{"Step": 42, "Value": 1, "Nil": 1, "Numeric": 1} {
		got, err := e.Call(t.Context(), module, name)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("%s() = %v, %v, want %d", name, got, err, want)
		}
	}
	if _, err := e.Call(t.Context(), module, "Bad"); err == nil {
		t.Error("failed type assertion did not trap")
	}
}

func TestCompilePackages(t *testing.T) {
	e := go2wasm.New()
	e.Packages = map[string]map[string][]byte{
		"sample/base": {"value.go": []byte(`package base
     var N int32
     func init(){ N++ }
     func Counter() (func(int32),func()int32) {
        n:=N
        return func(x int32){ n+=x },func()int32{return n}
     }`)},
		"sample/left": {"value.go": []byte(`package left
     import "sample/base"
     var N=base.N
     func init(){ base.N+=10 }`)},
		"sample/right": {"value.go": []byte(`package right
     import "sample/base"
     var N=base.N
     func init(){ base.N+=20 }`)},
	}
	src := []byte(`package root
    import ("sample/right"; "sample/left"; "sample/base";"runtime")
    func Run() int32 {
       add,read:=base.Counter()
       runtime.GC()
       add(left.N)
       runtime.GC()
       add(right.N)
       return read()
    }`)
	var prev []byte
	for range 3 {
		mod, err := e.Compile("main.go", src)
		if err != nil {
			t.Fatal(err)
		}
		if prev != nil && !bytes.Equal(prev, mod) {
			t.Fatal("package traversal changed generated module")
		}
		prev = mod
	}
	// base.init once, then left and right in import path order.
	got, err := e.Call(t.Context(), prev, "Run")
	if err != nil || len(got) != 1 || got[0] != 31+1+11 {
		t.Fatalf("Run = %v, %v", got, err)
	}
}

func TestCompileGenerics(t *testing.T) {
	e := go2wasm.New()
	e.Packages = map[string]map[string][]byte{
		"example.org/numbers": {"numbers.go": []byte(`package numbers
type Box[T any] struct { Value T }
func (b Box[T]) Read() T {return b.Value}
func (b *Box[T]) Set(v T) {b.Value = v}
func Get[T any, B interface{ Read() T }](b B) T {return b.Read()}
func Sum[T ~int32 | ~int64](values ...T) T {
    var s T
    for _, v := range values {s += v}
    return s
}
func Step[T ~int32](v T) func() T {return func() T {v++; return v}}
func At[K comparable, V any](m map[K]V, key K) (V, bool) {
    v, ok := m[key]
    return v, ok
}
`)},
	}
	const src = `package test
import "example.org/numbers"
type Count int32
type Alias[T any] = numbers.Box[T]
func Fact[T ~int32 | ~int64](x T) T {
    if x < 2 {return 1}
    return x * Fact(x-1)
}
func Recursive() int64 {return int64(Fact[int32](5)) + Fact[int64](6)}
func Callback() Count {
    next := numbers.Step(Count(20))
    add := numbers.Sum[Count]
    return add(next(), next())
}
func Methods() Count {
    var b Alias[Count]
    b.Set(20)
    read := b.Read
    b.Set(22)
    return read() + numbers.Get(&b)
}
func Lookup() int32 {
    key := numbers.Box[string]{Value:"item"}
    v, ok := numbers.At(map[numbers.Box[string]]complex128{key:40+2i}, key)
    if !ok {return -1}
    return int32(real(v) + imag(v))
}
func local[T any]() any {
    type key struct{ Value int32 }
    return key{42}
}
func Distinct() bool {
    return local[int32]() == local[int32]() && local[int32]() != local[int64]()
}
func Boxed() int32 {
    var v any = numbers.Box[int32]{Value:42}
    if _, ok := v.(numbers.Box[Count]); ok {return -1}
    return v.(interface{Read() int32}).Read()
}
`
	module, err := e.Compile("generics.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	again, err := e.Compile("generics.go", []byte(src))
	if err != nil || !bytes.Equal(module, again) {
		t.Fatalf("non-deterministic specialization: %v", err)
	}
	for name, want := range map[string]uint64{"Recursive": 840, "Callback": 43, "Methods": 42, "Lookup": 42, "Distinct": 1, "Boxed": 42} {
		got, err := e.Call(t.Context(), module, name)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("%s() = %v, %v, want %d", name, got, err, want)
		}
	}
	if _, err := e.Call(t.Context(), module, "Fact"); err == nil {
		t.Error("uninstantiated generic function was exported")
	}

	host, err := e.CompileHost(map[string][]byte{"host.go": []byte(`package p
func twice[T ~int32](v T) T {return v+v}
func Twice(v int32) int32 {return twice(v)}
type Item struct { Value int32 }
func Feed(s interface{ M(any) }, v Item) {s.M(v)}`)})
	if err != nil {
		t.Fatal(err)
	}
	guest, err := e.CompileGuest(map[string][]byte{"guest.go": []byte(`package main
import ("host";"example.org/numbers")
func apply[T any](x T, f func(T) T) T {return f(x)}
type Sink[T any] struct { Last T }
func (s *Sink[T]) M(value any) { s.Last = value.(T) }
func Run() int32 {
    v := apply(numbers.Sum[int32](1,20),host.Twice)
    var s Sink[host.Item]
    host.Feed(&s, host.Item{Value:v})
    return s.Last.Value
}
func main(){}`)}, host)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	h, err := e.NewHost(ctx, host)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(ctx)
	g, err := h.Load(ctx, guest)
	if err != nil {
		t.Fatal(err)
	}
	got, err := g.Call(ctx, "Run")
	if err != nil || len(got) != 1 || got[0] != 42 {
		t.Fatalf("guest Run() = %v, %v", got, err)
	}
}

func TestCompileComplex(t *testing.T) {
	const src = `package arithmetic
import "runtime"
type small complex64
type pair struct{ z [2]small }
var offset = complex128(1 + 2i)
func Values(a,b float32) bool {
	z := small(complex(a,b))
	p := pair{[2]small{z, -3i}}
	s := []pair{p}
	p.z[0] = 0
	w := -(complex128(z) + offset) - 1i
	runtime.GC()
	return s[0] == (pair{[2]small{3+4i,-3i}}) && s[0] != p &&
	    w == -4-7i && small(w) != z && small(complex128(z)) == z &&
	    z / (1+2i) == small(2.2-0.4i)
}
func Equal(y float64) bool {
	z := complex(1.0,y)
	return z == z && z == 1
}
func Product(a,b,c,d float32) (float32,float32) {
	z := complex(a,b)*complex(c,d)
	return real(z),imag(z)
}
func Divide(a,b,c,d float64) (float64,float64) {
	z := complex(a,b)/complex(c,d)
	return real(z),imag(z)
}`
	e := go2wasm.New()
	mod, err := e.Compile("arithmetic.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	f32 := func(x float32) uint64 { return uint64(math.Float32bits(x)) }
	if got, err := e.Call(t.Context(), mod, "Values", f32(3), f32(4)); err != nil || !slices.Equal(got, []uint64{1}) {
		t.Fatalf("values = %v, %v", got, err)
	}
	for _, tc := range []struct {
		y    float64
		want uint64
	}{{math.NaN(), 0}, {math.Copysign(0, -1), 1}, {1, 0}} {
		got, err := e.Call(t.Context(), mod, "Equal", math.Float64bits(tc.y))
		if err != nil || !slices.Equal(got, []uint64{tc.want}) {
			t.Errorf("Equal(%g) = %v, %v", tc.y, got, err)
		}
	}
	// Single precision intermediate products would cancel to zero.
	got, err := e.Call(t.Context(), mod, "Product", f32(1+0x1p-14), f32(1), f32(1-0x1p-14), f32(1))
	if err != nil || !slices.Equal(got, []uint64{f32(-0x1p-28), f32(2)}) {
		t.Fatalf("product = %v, %v", got, err)
	}
	for _, v := range [][4]float64{
		{3, 4, 1, 2}, {3, 4, 2, 1}, {1e275, 2e275, 1e275, -1e275},
		{1e-250, 2e-250, 1e-250, 2e-250}, {1, -3, math.Copysign(0, -1), 0},
		{math.Inf(1), math.NaN(), 1, 2}, {1, -2, math.Inf(-1), math.Inf(1)},
	} {
		want := complex(v[0], v[1]) / complex(v[2], v[3])
		got, err := e.Call(t.Context(), mod, "Divide", math.Float64bits(v[0]), math.Float64bits(v[1]), math.Float64bits(v[2]), math.Float64bits(v[3]))
		if err != nil || len(got) != 2 {
			t.Fatalf("Divide%v = %v, %v", v, got, err)
		}
		for i, x := range []float64{real(want), imag(want)} {
			if got[i] != math.Float64bits(x) && !(math.IsNaN(x) && math.IsNaN(math.Float64frombits(got[i]))) {
				t.Errorf("Divide%v component %d = %g, want %g", v, i, math.Float64frombits(got[i]), x)
			}
		}
	}
}

func TestCompileStrings(t *testing.T) {
	const src = `package test
import "runtime"
type Text string
type row struct { S Text; X complex64; V any }
var prefix = Text("Go\x00")
func Check(r int32) bool {
	s:=prefix+Text(string(r))+"!"
	runtime.GC()
	b:=[]byte(s)
	t:=Text(b)
	b[0]='x'
	if t!=s || t[:len(prefix)]!=prefix || s[2]!=0 || t[len(s)-1:]!="!" {return false}
	buf:=make([]byte,10)
	n:=copy(buf,s)
	if Text(buf[:n])!=s||Text(append(buf[:0],s...))!=s{return false}
	u:=[]rune(s)
	v:=Text(u)
	u[0]=0
	if v!=s||len(u)!=5||u[3]!=r{return false}
	if !(s>prefix && s<"Hi" && min(s,"Hi",prefix)==prefix && max(s,prefix)==s){return false}
	a:=row{s,1+2i,string(s)}
	z:=row{v,1+2i,string(t)}
	if a!=z || any(a)!=any(z) || any(s)==any(string(s)) || any(v)!=any(s){return false}
	z.S="!"
	if a==z || any(a)==any(z){return false}
	_,ok:=any(r).(string)
	if ok{return false}
	empty,ok:=any(s).(string)
	return !ok && empty=="" && []byte(empty)!=nil && []rune(empty)!=nil
}
func Wide(i uint64) bool { return string(i)=="\ufffd" }
func Invalid() bool {
	s:=string([]byte{0xff,0xc1,0x81,0xed,0xa0,0x80,0xf4,0x90,0x80,0x80,0xe3})
	var n int
	for i,r:=range s {
		if i!=n || r!='\ufffd'{return false}
		n++
	}
	for range s {n--}
	return n==0 && len([]rune(s))==len(s) && string([]rune{-1,0xd800,0x110000})=="���"
}
func Indices() int {
	s:="aé世🙂!"
	score:=0
	for i,r:=range s {
		runtime.GC()
		score+=i*int(r)
	}
	for i:=range s {score+=i}
	return score
}
func Bounds(i uint64) byte { return prefix[i] }
func Slice(i int) int { return len(prefix[i:]) }
`
	e := go2wasm.New()
	m, err := e.Compile("text.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, want uint64, args ...uint64) {
		t.Helper()
		got, err := e.Call(t.Context(), m, name, args...)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Fatalf("%s(%v) = %v, %v, want %v", name, args, got, err, want)
		}
	}
	for _, r := range []rune{0, 'g', 0x7f, 0x80, 0x7ff, 0x800, '字', 0xffff, 0x10000, 0x10ffff} {
		check("Check", 1, uint64(r))
	}
	for _, i := range []uint64{0xd800, 0x110000, 1<<32 + 65, 1<<64 - 1} {
		check("Wide", 1, i)
	}
	var score int
	for i, r := range "aé世🙂!" {
		score += i * (int(r) + 1)
	}
	check("Invalid", 1)
	check("Indices", uint64(score))
	check("Slice", 0, 3)
	check("Bounds", 'G', 0)
	for fn, i := range map[string]uint64{"Bounds": 1 << 32, "Slice": 4} {
		if _, err := e.Call(t.Context(), m, fn, i); err == nil {
			t.Errorf("%s(%d) should trap", fn, i)
		}
	}
}

func TestCompileDefers(t *testing.T) {
	const src = `package test
import "runtime"
func digit(dst *int32, n int32) int32 { *dst = *dst*10+n; return n }
func Order(n int32) (seq, calls int32) {
    next := func() int32 { calls++; return calls }
    for i:=int32(0); i<n; i++ { defer digit(&seq,next()) }
    if calls!=n { return 0,99 }
    return
}
type count int32
func (c count) Save(p *int32) { digit(p,int32(c)) }
func (c *count) Current(p *int32) { digit(p,int32(*c)) }
func Methods() (n int32) {
    c:=count(1)
    defer c.Save(&n)
    c=2
    defer c.Current(&n)
    var w interface{ Save(*int32) }=c
    defer w.Save(&n)
    c,w=3,count(4)
    return
}
func set[T any](dst *T, value T) { *dst=value }
func Snapshot() (n int32, wide int64) {
    x:=int32(1)
    f:=func(v int32) { n=n*10+x+v }
    defer f(x)
    f=func(v int32){ n=99 }
    x=3
    defer set(&wide,int64(1<<42))
    return 2,0
}
func Collections() (ok bool) {
    b:=[]byte("abc")
    m:=map[int]int{1:1}
    defer func(){ ok=b[0]=='z' && b[1]==0 && len(m)==0 }()
    defer delete(m,1)
    defer copy(b, "z")
    defer clear(b)
    return
}
type handler struct{ ok *bool }
func (h handler) Catch(){ *h.ok=recover()=="caught" }
func Bound() (ok bool) {
    catch:=handler{&ok}.Catch
    defer catch()
    panic("caught")
}
func Ordinary() bool { return recover()==nil }
func indirect() any { return recover() }
func Direct() (ok bool) {
    defer func() {
        ok=indirect()==nil && recover()=="payload" && recover()==nil
    }()
    defer recover()
    panic("payload")
}
func Pair(fail bool) (int32,int64) {
    defer func(){ recover() }()
    if fail { panic(0) }
    return 7,9
}
func DuringReturn() (x int32,y int64) {
    defer func(){ if recover()=="after" { x++; y*=2 } }()
    defer panic("after")
    return 4,1<<40
}
func Nil() (ok bool) {
    defer func(){
        p,yes:=recover().(*runtime.PanicNilError)
        ok=yes && p!=nil && recover()==nil
    }()
    panic(nil)
}
func TypedNil() (ok bool) {
    defer func(){ p,yes:=recover().(*int); ok=yes && p==nil }()
    panic((*int)(nil))
}
`
	e := go2wasm.New()
	m, err := e.Compile("defers.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	check := func(name string, want []uint64, args ...uint64) {
		t.Helper()
		got, err := e.Call(t.Context(), m, name, args...)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s%v = %v, %v, want %v", name, args, got, err, want)
		}
	}
	order := func(n int32) (seq, calls int32) {
		next := func() int32 { calls++; return calls }
		for range n {
			defer func(d int32) { seq = seq*10 + d }(next())
		}
		return
	}
	for _, n := range []int32{0, 1, 4, 9} {
		seq, calls := order(n)
		check("Order", []uint64{uint64(seq), uint64(calls)}, uint64(n))
	}
	check("Methods", []uint64{231})
	check("Snapshot", []uint64{24, 1 << 42})
	check("Pair", []uint64{7, 9}, 0)
	check("Pair", []uint64{0, 0}, 1)
	check("DuringReturn", []uint64{5, 1 << 41})
	for _, name := range []string{"Ordinary", "Direct", "Bound", "Nil", "TypedNil", "Collections"} {
		check(name, []uint64{1})
	}
}

// The synthetic yield function uses the enclosing function's defer list.
func TestCompileRangeDefers(t *testing.T) {
	const src = `package test
import "runtime"
func items(yield func(int)bool){for n:=1;n<=3;n++{if !yield(n){return}}}
func digit(d *int,v int){*d=*d*10+v}
func Range() (ret int) {
	defer digit(&ret,1)
	for n:=range items {
		defer digit(&ret,n)
		if n==2{break}
	}
	defer digit(&ret,5)
	runtime.GC()
	return
}
func Nested() (ret int) {
	for i:=range items{
		defer digit(&ret,i)
		for j:=range items{
			defer func(){ digit(&ret,j) }()
			if i==j {break}
		}
	}
	return
}
func Failed() (ret int) {
	for n:=range items{
		defer func(i int){
			if recover()!=nil{ret=9}
			digit(&ret,i)
		}(n)
		if n==2 {panic(n)}
	}
	return
}`
	e := go2wasm.New()
	m, err := e.Compile("range.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]uint64{"Range": 5211, "Failed": 921, "Nested": 321321211} {
		got, err := e.Call(t.Context(), m, name)
		if err != nil || len(got) != 1 || got[0] != want {
			t.Fatalf("%s = %v, %v, want %d", name, got, err, want)
		}
	}
}

func TestCompileChannels(t *testing.T) {
	const src = `package test
import "runtime"
type queue chan int
type inbox = <-chan int
func put[T any](dst chan<- T, v T) { dst <- v }
func drain(src inbox) int {
    n:=0
    for v:=range src { n=n*10+v }
    return n
}
func FIFO(size uint64) int {
    var empty queue
    if empty!=nil || cap(empty)!=0 || len(empty)!=0 {return -1}
    q:=make(queue,size)
    alias:=q
    var in inbox=q
    var out chan<- int=q
    if q==nil || in!=q || out!=alias || make(queue,size)==alias {return -2}
    put(out,1)
    alias<-2
    if cap(out)!=2 || len(in)!=2 || <-in!=1 {return -3}
    q<-3
    close(out)
    if len(in)!=2 {return -4}
    n:=drain(alias)
    v,ok:=<-in
    if ok || v!=0 || len(q)!=0 || cap(q)!=2 {return -5}
    return n
}
func Identity() bool {
    ch:=make(chan int)
    var input <-chan int=ch
    m:=map[chan int]int{ch:42}
    v:=any(ch)
    return m[v.(chan int)]==42 && v==any(ch) && v!=any(input)
}
type item struct { seq int64; data [2]int; ref *int; weight float64 }
func Values() bool {
    ch:=make(chan item,1)
    x:=item{1<<42,[2]int{2,3},new(int),2.5}
    ch<-x
    x.data[0]=8
    *x.ref=7
    x=item{}
    runtime.GC()
    close(ch)
    got,ok:=<-ch
    zero,more:=<-ch
    return ok && !more && zero==item{} && got.seq==1<<42 &&
        got.data[0]==2 && *got.ref==7 && got.weight==2.5
}
func Empty() bool {
    ch:=make(chan struct{},2)
    ch<-struct{}{}
    ch<-struct{}{}
    close(ch)
    n:=len(ch)
    for range ch {n--}
    return n==0 && cap(ch)==2
}`
	e := go2wasm.New()
	m, err := e.Compile("channels.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.Call(t.Context(), m, "FIFO", 2); err != nil || !slices.Equal(got, []uint64{23}) {
		t.Fatalf("FIFO(2) = %v, %v, want 23", got, err)
	}
	for _, name := range []string{"Identity", "Values", "Empty"} {
		if got, err := e.Call(t.Context(), m, name); err != nil || !slices.Equal(got, []uint64{1}) {
			t.Errorf("%s() = %v, %v, want true", name, got, err)
		}
	}
}

func TestCompileSelect(t *testing.T) {
	const src = `package test
func Operands() int {
    var disabled chan int
    var a [1]int
    n:=0
    mark:=func(d int) int { n=n*10+d; return 0 }
    channel:=func(d int) chan int { mark(d); return disabled }
    select {
    case a[mark(9)]=<-channel(1):
        return -1
    case channel(2)<-mark(3):
        return -2
    default:
        return n+a[0]
    }
}
func Ready() bool {
    a,b,c:=make(chan float64),make(chan int64,1),make(chan string,1)
    select {
    case a<-1: return false
    case b<-1<<40:
    default: return false
    }
    select {
    case <-a: return false
    case c<-"full":
    default: return false
    }
    select {
    case b<-4: return false
    case <-a: return false
    case v,ok:=<-c: if !ok || v!="full" {return false}
    default: return false
    }
    select {
    case v,ok:=<-b: if !ok || v!=1<<40 {return false}
    case <-c: return false
    }
    close(c)
    select {
    case <-a: return false
    case s,ok:=<-c: return !ok && s==""
    default: return false
    }
}
func Choice() int {
    a,b:=make(chan int),make(chan int)
    close(a)
    close(b)
    mask:=0
    for i:=0;i<128;i++ {
        select {
        case <-a: mask|=1
        case <-b: mask|=2
        }
    }
    return mask
}`
	m := gcModule(t, src)
	gcCheck(t, m, "Operands", 123)
	gcCheck(t, m, "Ready", 1)
	// Both cases are always ready. Catch a fixed source-order preference
	// without imposing a particular sequence or ratio on the scheduler.
	gcCheck(t, m, "Choice", 3)
}
