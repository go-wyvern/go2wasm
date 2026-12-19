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
		"func Test(x string) int { return len(x) }",
		"func Test() (int, string) { panic(0) }",
		"func Test(n int) int { return int(float64(n)) }",
		"func Test(n []string) int { return len(n) }",
		"func Test() { println(1) }",
		"func Test[T any]() {}",
		"func init() { println(1) }",
		"var x = make(map[int]int)",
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
