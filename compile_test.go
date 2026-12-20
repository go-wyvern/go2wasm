package go2wasm_test

import (
	"bytes"
	"context"
	"crypto"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/sha512"
	"fmt"
	"math"
	"math/bits"
	randv2 "math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm"
	"github.com/go-wyvern/go2wasm/compiler"
	"github.com/tetratelabs/wazero"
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

func TestCompileExternalDeclarations(t *testing.T) {
	src := []byte(`package example
type Scale int32
func (Scale) Add(int32) int32
func Add(int32) (int32, int64)
func _()
func _()
func Apply(x int32) int64 {
	n, y := Add(x)
	var v interface{ Add(int32) int32 } = Scale(n)
	return y + int64(v.Add(x))
}`)
	ctx := t.Context()
	e := go2wasm.New()
	m, err := e.Compile("extern.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Call(ctx, m, "Apply", 5); err == nil || !strings.Contains(err.Error(), "go2wasm.extern") {
		t.Fatalf("expected unresolved import, got %v", err)
	}
	if _, err := e.CompileHost(map[string][]byte{"host.go": src}); err == nil {
		t.Fatal("allowed unresolved symbols in a linked host")
	}
	rt := wazero.NewRuntime(ctx)
	defer rt.Close(ctx)
	code, err := rt.CompileModule(ctx, m)
	if err != nil {
		t.Fatal(err)
	}
	if len(code.ImportedFunctions()) != 2 || code.ExportedFunctions()["Add"] == nil {
		t.Fatal("expected a function, its re-export and a distinct method import")
	}
	host := rt.NewHostModuleBuilder("go2wasm.extern")
	host.NewFunctionBuilder().WithFunc(func(x int32) (int32, int64) { return x + 2, 30 }).Export("Add")
	host.NewFunctionBuilder().WithFunc(func(n, x int32) int32 { return n + x }).Export("(Scale).Add")
	if _, err := host.Instantiate(ctx); err != nil {
		t.Fatal(err)
	}
	instance, err := rt.InstantiateModule(ctx, code, wazero.NewModuleConfig())
	if err != nil {
		t.Fatal(err)
	}
	if got, err := instance.ExportedFunction("Apply").Call(ctx, 5); err != nil || !slices.Equal(got, []uint64{42}) {
		t.Fatalf("external call returned %v, %v", got, err)
	}
}

func TestCompileLargeArrayAllocation(t *testing.T) {
	const src = `package arrays
import "reflect"
var sink []byte
func Layout() (uintptr, int, uintptr) {
	t := reflect.TypeOf((*[1<<30+1]byte)(nil)).Elem()
	u := reflect.TypeOf((*[1<<29+1]uint16)(nil)).Elem()
	return t.Size(), t.Len(), u.Size()
}
func Allocate(request bool) int {
	if request {
		sink = []byte{1 << 30: 1}
	}
	return len(sink)
}
func Zero(request bool) {
	if request {
		var data [1<<30]byte
		data = [1<<30]byte{}
		sink = data[:]
	}
}
func Clear() byte {
	data := [128]byte{0:1, 127:2}
	data = [128]byte{}
	return data[0] + data[127]
}`
	e := go2wasm.New()
	m, err := e.Compile("arrays.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.Call(t.Context(), m, "Layout"); err != nil || !slices.Equal(got, []uint64{1<<30 + 1, 1<<30 + 1, 1<<30 + 2}) {
		t.Fatalf("large array metadata returned %v, %v", got, err)
	}
	if got, err := e.Call(t.Context(), m, "Clear"); err != nil || !slices.Equal(got, []uint64{0}) {
		t.Fatalf("cleared array returned %v, %v", got, err)
	}
	for _, name := range []string{"Allocate", "Zero"} {
		if _, err := e.Call(t.Context(), m, name, 0); err != nil {
			t.Fatal("unused allocation reserved static space", err)
		}
		if _, err := e.Call(t.Context(), m, name, 1); err == nil {
			t.Fatal("allocation exceeded the runtime memory limit")
		}
	}
	for _, decl := range []string{
		"var Global [1<<30+1]byte",
		"func Oversize() *[1<<31]byte { return nil }",
		"func Oversize() *[1<<30]uint32 { return nil }",
	} {
		if _, err := e.Compile("large.go", []byte("package arrays\nfunc OK() {}\n"+decl)); err == nil {
			t.Fatalf("accepted unrepresentable layout %s", decl)
		}
	}
}

func TestUnsupportedPrograms(t *testing.T) {
	e := go2wasm.New()
	if _, err := e.Compile("hidden.go", []byte("package p; func hidden(){println(1)}")); err == nil {
		t.Fatal("accepted private console accessor as an entry point")
	}
	if _, err := e.CompileFiles(nil); err == nil {
		t.Fatal("accepted empty input")
	}
	for _, src := range []string{
		"func Test(",
		"func Test() int { return missing }",
		"func Test() int { return 1<<32 }",
		"func Test(c <-chan int) { c<-1 }",
		"func Test(c chan<- int) { select { case <-c: default: } }",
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
func Join(n int32) int32 {
	x, y := n, n+1
	if n&1 != 0 { x, y = y, x }
	if x > 2 { y += x }
	return 10*x + y
}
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
		{"Join", 0, 1}, {"Join", 1, 21}, {"Join", 3, 47},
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
func forward(use bool) int {
    n:=5
    if use {
        ch:=make(chan int)
        go put(ch,7)
        n=<-ch
    }
    return n
}
func Forward() bool { return forward(false)==5 && forward(true)==7 }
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
	for _, name := range []string{"Identity", "Values", "Empty", "Forward"} {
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

// The portable math routines can differ from native assembly by a few
// ulps. Check signs of zero, infinities, and the NaN class separately.
func TestCompileMath(t *testing.T) {
	unary := map[string]func(float64) float64{
		"Abs": math.Abs, "Acos": math.Acos, "Acosh": math.Acosh,
		"Asin": math.Asin, "Asinh": math.Asinh, "Atan": math.Atan, "Atanh": math.Atanh,
		"Cbrt": math.Cbrt, "Ceil": math.Ceil, "Cos": math.Cos, "Cosh": math.Cosh,
		"Erf": math.Erf, "Erfc": math.Erfc, "Erfcinv": math.Erfcinv, "Erfinv": math.Erfinv,
		"Exp": math.Exp, "Exp2": math.Exp2, "Expm1": math.Expm1, "Floor": math.Floor, "Gamma": math.Gamma,
		"J0": math.J0, "J1": math.J1, "Log": math.Log, "Log10": math.Log10, "Log1p": math.Log1p,
		"Log2": math.Log2, "Logb": math.Logb, "Round": math.Round, "RoundToEven": math.RoundToEven,
		"Sin": math.Sin, "Sinh": math.Sinh, "Sqrt": math.Sqrt, "Tan": math.Tan, "Tanh": math.Tanh,
		"Trunc": math.Trunc, "Y0": math.Y0, "Y1": math.Y1,
	}
	binary := map[string]func(float64, float64) float64{
		"Atan2": math.Atan2, "Copysign": math.Copysign, "Dim": math.Dim, "Hypot": math.Hypot,
		"Max": math.Max, "Min": math.Min, "Mod": math.Mod, "Nextafter": math.Nextafter,
		"Pow": math.Pow, "Remainder": math.Remainder,
	}
	var src strings.Builder
	src.WriteString(`package test
import "math"
func Other(x float64) (float64,float64,float64,float64,float64,float64,float64,float64,float64,float64) {
    f,n:=math.Frexp(x)
    l,s:=math.Lgamma(x)
    a,b:=math.Sincos(x)
    i,r:=math.Modf(x)
    return math.Ldexp(f,n),float64(math.Ilogb(x)),l,float64(s),a,b,i,r,math.Jn(4,x),math.Yn(4,x)
}
func Apply(f func(float64)float64,x float64)float64{return f(x)}
func Special() bool {
    inf,nan:=math.Inf(1),math.NaN()
    return math.MaxInt==2147483647 && math.MaxUint==4294967295 &&
        math.IsInf(math.Max(nan,inf),1) && math.IsNaN(nan) &&
        math.Signbit(math.Copysign(0,-1)) && math.Pow10(3)==1000 &&
        math.Float32bits(math.Nextafter32(0,1))==1 && Apply(math.Sqrt,9)==3 &&
        math.FMA(1+0x1p-40,1-0x1p-40,-1)==-0x1p-80
}
func Raw(x uint64) (uint64,uint32){
    return math.Float64bits(math.Float64frombits(x)), math.Float32bits(math.Float32frombits(uint32(x)))
}
`)
	for name := range unary {
		fmt.Fprintf(&src, "func %s(x float64) float64 { return math.%s(x) }\n", name, name)
	}
	for name := range binary {
		fmt.Fprintf(&src, "func %s(x,y float64) float64 { return math.%s(x,y) }\n", name, name)
	}
	m := gcModule(t, src.String())
	gcCheck(t, m, "Special", 1)
	for _, x := range []uint64{0x8000000080000000, 0x7ff800007fc000ad, 0x0123456789abcdef} {
		got, err := m.ExportedFunction("Raw").Call(t.Context(), x)
		if err != nil || !slices.Equal(got, []uint64{x, uint64(uint32(x))}) {
			t.Fatalf("Raw(%x) = %x, %v", x, got, err)
		}
	}
	check := func(name string, args []float64, want ...float64) {
		t.Helper()
		var params []uint64
		for _, x := range args {
			params = append(params, math.Float64bits(x))
		}
		got, err := m.ExportedFunction(name).Call(t.Context(), params...)
		if err != nil || len(got) != len(want) {
			t.Fatalf("%s%v = %v, %v", name, args, got, err)
		}
		for i, x := range want {
			y := math.Float64frombits(got[i])
			if got[i] == math.Float64bits(x) || math.IsNaN(x) && math.IsNaN(y) {
				continue
			}
			if x == 0 || math.IsInf(x, 0) || !(math.Abs(x-y) <= math.Abs(x)*1e-13) {
				t.Errorf("%s%v[%d] = %g, want %g", name, args, i, y, x)
			}
		}
	}
	for _, x := range []float64{math.Copysign(0, -1), 0.5, -2.5, 3.5, math.Inf(1), math.NaN()} {
		for name, f := range unary {
			check(name, []float64{x}, f(x))
		}
		for name, f := range binary {
			check(name, []float64{x, 1.25}, f(x, 1.25))
		}
		l, s := math.Lgamma(x)
		a, b := math.Sincos(x)
		i, r := math.Modf(x)
		check("Other", []float64{x}, x, float64(math.Ilogb(x)), l, float64(s), a, b, i, r, math.Jn(4, x), math.Yn(4, x))
	}
	for _, x := range []float64{math.SmallestNonzeroFloat64, 1e100, math.MaxFloat64} {
		check("Sin", []float64{x}, math.Sin(x))
		check("Logb", []float64{x}, math.Logb(x))
	}
}

func TestCompileMathBits(t *testing.T) {
	m := gcModule(t, `package test
import ("math/bits";"runtime")
func Widths(v uint) bool {
    x,y,z:=uint8(v),uint16(v),uint32(v)
    h,l:=bits.Mul(v,13)
    q,r:=bits.Div(h,l,13)
    sum,c:=bits.Add(v,^v,1)
    diff,b:=bits.Sub(sum,1,0)
    return bits.UintSize==32 && bits.LeadingZeros(v)==bits.LeadingZeros32(z) &&
        bits.TrailingZeros(v)==bits.TrailingZeros32(z) && bits.OnesCount(v)==bits.OnesCount32(z) &&
        bits.Len(v)==bits.Len32(z) && bits.RotateLeft(v,-7)==uint(bits.RotateLeft32(z,-7)) &&
        bits.Reverse(v)==uint(bits.Reverse32(z)) && bits.ReverseBytes(v)==uint(bits.ReverseBytes32(z)) &&
        bits.Len8(x)+bits.LeadingZeros8(x)==8 && bits.Len16(y)+bits.LeadingZeros16(y)==16 &&
        bits.TrailingZeros8(x)==bits.LeadingZeros8(bits.Reverse8(x)) &&
        bits.TrailingZeros16(y)==bits.LeadingZeros16(bits.Reverse16(y)) &&
        bits.OnesCount8(x)==bits.OnesCount32(uint32(x)) && bits.OnesCount16(y)==bits.OnesCount32(uint32(y)) &&
        bits.RotateLeft8(x,-4)==x<<4|x>>4 && bits.RotateLeft16(y,-8)==bits.ReverseBytes16(y) &&
        q==v && r==0 && bits.Rem(h,l,13)==0 && c==1 && b==1 && diff==^uint(0)
}
func Wide(x uint64,k int) (int,int,int,int,uint64,uint64,uint64) {
    return bits.Len64(x),bits.LeadingZeros64(x),bits.TrailingZeros64(x),bits.OnesCount64(x),
        bits.RotateLeft64(x,k),bits.Reverse64(x),bits.ReverseBytes64(x)
}
func Arithmetic(x,y uint64)(uint64,uint64,uint64,uint64,uint64,uint64,uint64,uint64,uint64){
    sum,c:=bits.Add64(x,y,1)
    diff,b:=bits.Sub64(x,y,1)
    h,l:=bits.Mul64(x,y)
    q,r:=bits.Div64(h,l+1,y)
    return sum,c,diff,b,h,l,q,r,bits.Rem64(x,y,113)
}
func Bad(y uint64)(caught bool){
    defer func(){ _,caught=recover().(runtime.Error) }()
    bits.Div64(5,0,y)
    return false
}`)
	check := func(name string, args []uint64, want ...uint64) {
		t.Helper()
		got, err := m.ExportedFunction(name).Call(t.Context(), args...)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s(%x) = %x, %v, want %x", name, args, got, err, want)
		}
	}
	for _, x := range []uint64{0, 1, 0x0123456789abcdef, 1 << 63, math.MaxUint64} {
		check("Widths", []uint64{uint64(uint32(x))}, 1)
		check("Wide", []uint64{x, math.MaxUint32 - 6}, uint64(bits.Len64(x)), uint64(bits.LeadingZeros64(x)),
			uint64(bits.TrailingZeros64(x)), uint64(bits.OnesCount64(x)), bits.RotateLeft64(x, -7), bits.Reverse64(x), bits.ReverseBytes64(x))
		const y = uint64(0x123456789abcdef)
		sum, c := bits.Add64(x, y, 1)
		diff, b := bits.Sub64(x, y, 1)
		h, l := bits.Mul64(x, y)
		q, r := bits.Div64(h, l+1, y)
		check("Arithmetic", []uint64{x, y}, sum, c, diff, b, h, l, q, r, bits.Rem64(x, y, 113))
	}
	check("Bad", []uint64{0}, 1)
	check("Bad", []uint64{5}, 1)
	check("Bad", []uint64{6}, 0)
}

func TestCompileMathOverride(t *testing.T) {
	e := go2wasm.New()
	e.Packages = map[string]map[string][]byte{
		"math": {"custom.go": []byte(`package math
func sqrt(x int)int { return x+1 }
func Sqrt(x int)int { return sqrt(x) }`)},
	}
	src := []byte(`package test
import "math"
func Run() int { return math.Sqrt(41) }`)
	mod, err := e.Compile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := e.Call(t.Context(), mod, "Run"); err != nil || !slices.Equal(got, []uint64{42}) {
		t.Fatalf("explicit math package returned %v, %v", got, err)
	}
	e.Packages["math"]["custom.go"] = []byte(`package math
func sqrt(float64) float64
func Sqrt(x int)int { return int(sqrt(float64(x))) }`)
	if _, err := e.Compile("main.go", src); err == nil || !strings.Contains(err.Error(), "external declarations") {
		t.Fatalf("allowed bodyless declaration in user math package: %v", err)
	}
}

func TestCompileAtomic(t *testing.T) {
	const src = `package test
import ("runtime"; "sync/atomic")
func Concurrent() uint32 {
    var counter atomic.Uint32
    done := make(chan bool)
    for range 7 {
        go func() {
            for range 10 {
                counter.Add(1)
                runtime.Gosched()
            }
            done <- true
        }()
    }
    for range 7 { <-done }
    return counter.Load()
}
func Scalars() bool {
    var b atomic.Bool
    var x atomic.Int64
    x.Store(1<<60)
    return !b.Load() && !b.Swap(true) && b.CompareAndSwap(true,false) &&
        x.Add(-1)==1<<60-1 && x.And(255)==1<<60-1 && x.Or(256)==255 && x.Swap(42)==511 &&
        !x.CompareAndSwap(43,22) && x.CompareAndSwap(42,12) && x.Load()==12
}
func Pointers() bool {
    var p atomic.Pointer[int]
    var v atomic.Value
    var nilPtr *int
    i,j:=5,7
    p.Store(&i)
    v.Store(nilPtr)
    runtime.GC()
    return p.Load()==&i && *p.Swap(&j)==5 && p.CompareAndSwap(&j,nil) && p.Load()==nil &&
        v.Load()!=nil && v.Load().(*int)==nil && !v.CompareAndSwap(nil,nilPtr) &&
        v.CompareAndSwap(nilPtr,&i) && v.Swap(nilPtr)==&i
}
func Values() bool {
    var s,v atomic.Value
    s.Store([]int{42})
    if s.Swap([]int{4}).([]int)[0]!=42 || s.Load().([]int)[0]!=4 {return false}
    return v.Load()==nil && !v.CompareAndSwap("","new") && v.CompareAndSwap(nil,"a") &&
        !v.CompareAndSwap("b","b") && v.CompareAndSwap("a","b") && v.Swap("done")=="b" && v.Load()=="done"
}
func Invalid(n int) (caught bool) {
    defer func() { caught = recover()!=nil }()
    var v atomic.Value
    v.Store(1)
    switch n {
    case 0: v.Store(nil)
    case 1: v.Store("wrong")
    case 2: v.CompareAndSwap(1,"wrong")
    case 3: v.CompareAndSwap("wrong","wrong")
    case 4: v.Swap(nil)
    case 5: v.Swap("wrong")
    case 6: v.CompareAndSwap(1,nil)
    case 7:
        var z atomic.Value
        z.Store([]int{1})
        z.CompareAndSwap([]int{1},[]int{2})
    }
    return
}
`
	var source strings.Builder
	source.WriteString(src)
	widths := []string{"Int32", "Uint32", "Int64", "Uint64", "Uintptr"}
	for _, name := range widths {
		fmt.Fprintf(&source, `func Check%[1]s() bool {
    var p %[2]s
    atomic.Store%[1]s(&p,3)
    return atomic.Load%[1]s(&p)==3 && atomic.Swap%[1]s(&p,12)==3 &&
        !atomic.CompareAndSwap%[1]s(&p,1,2) && atomic.CompareAndSwap%[1]s(&p,12,24) &&
        atomic.Add%[1]s(&p,5)==29 && atomic.And%[1]s(&p,15)==29 &&
        atomic.Or%[1]s(&p,16)==13 && p==29
}
`, name, strings.ToLower(name))
	}
	m := gcModule(t, source.String())
	for _, name := range widths {
		gcCheck(t, m, "Check"+name, 1)
	}
	for _, name := range []string{"Scalars", "Pointers", "Values"} {
		gcCheck(t, m, name, 1)
	}
	for i := range 8 {
		got, err := m.ExportedFunction("Invalid").Call(t.Context(), uint64(i))
		if err != nil || !slices.Equal(got, []uint64{1}) {
			t.Fatalf("expected recovered panic in Invalid(%d), got %v, %v", i, got, err)
		}
	}
	gcCheck(t, m, "Concurrent", 70)
}

func TestCompileVirtualOS(t *testing.T) {
	t.Setenv("GO2WASM_PRIVATE_TEST", "host-only")
	e := go2wasm.New()
	m, err := e.Compile("sandbox.go", []byte(`package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
)

func check(ok bool) {
	if !ok {
		panic("os check failed")
	}
}
func main() {
	_, present := os.LookupEnv("GO2WASM_PRIVATE_TEST")
	check(!present)
	check(os.Setenv("GO2WASM_PRIVATE_TEST", "local") == nil)
	check(os.ExpandEnv("$GO2WASM_PRIVATE_TEST") == "local")
	check(os.Mkdir("/work", 0700) == nil)
	check(os.WriteFile("/work/a", []byte("go"), 0600) == nil)
	f, err := os.OpenFile("/work/a", os.O_RDWR|os.O_APPEND, 0)
	check(err == nil)
	_, err = f.WriteString("2wasm")
	check(err == nil)
	_, err = f.Seek(0, io.SeekStart)
	check(err == nil)
	b, err := io.ReadAll(f)
	check(err == nil && string(b) == "go2wasm")
	check(f.Close() == nil)
	_, err = f.Read(b)
	check(errors.Is(err, os.ErrClosed))
	root := os.DirFS("/work")
	_, err = fs.ReadFile(root, "../a")
	check(errors.Is(err, os.ErrInvalid))
	check(os.Rename("/work/a", "/work/b") == nil)
	list, err := fs.ReadDir(root, ".")
	check(err == nil && len(list) == 1 && list[0].Name() == "b")
	check(os.RemoveAll("/work") == nil)
	_, err = os.Stat("/work/b")
	check(errors.Is(err, os.ErrNotExist))
	check(os.Mkdir("/work", 0700) == nil)
}
`))
	if err != nil {
		t.Fatal(err)
	}
	// The second instance must see neither the first one's directory nor its environment.
	for range 2 {
		if err := e.Run(m); err != nil {
			t.Fatal(err)
		}
	}
	if os.Getenv("GO2WASM_PRIVATE_TEST") != "host-only" {
		t.Fatal("Wasm mutated the host environment")
	}
}

func TestCompileProcessExit(t *testing.T) {
	e := go2wasm.New()
	var output bytes.Buffer
	e.Output = &output
	m, err := e.Compile("exit.go", []byte(`package main

import "os"

func Stop(code int) {
	defer func() { println("defer"); recover() }()
	os.Stdout.WriteString("out")
	os.Stderr.WriteString("err")
	os.Exit(code)
	println("returned")
}
func Trap() { panic("ordinary panic") }
`))
	if err != nil {
		t.Fatal(err)
	}
	for _, code := range []int{0, 7} {
		output.Reset()
		_, err = e.Call(t.Context(), m, "Stop", uint64(code))
		if code == 0 && err != nil {
			t.Fatal(err)
		}
		if code != 0 {
			status, ok := err.(interface{ ExitCode() int })
			if !ok || status.ExitCode() != code {
				t.Fatalf("Exit(%d): %v", code, err)
			}
		}
		if got := output.String(); got != "outerr" {
			t.Fatalf("Exit(%d) wrote %q", code, got)
		}
	}
	_, err = e.Call(t.Context(), m, "Trap")
	if _, exit := err.(interface{ ExitCode() int }); err == nil || exit {
		t.Fatalf("ordinary panic reported as exit: %v", err)
	}
}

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

func TestCompilePortablePackages(t *testing.T) {
	abc := []byte("abc")
	long := bytes.Repeat(abc, 50)
	mac := hmac.New(crypto.SHA3_256.New, long)
	mac.Write(abc)
	key, err := hkdf.Key(sha3.New256, long, abc, "context", 42)
	if err != nil {
		t.Fatal(err)
	}
	derived, err := pbkdf2.Key(sha256.New, "password", long, 2, 48)
	if err != nil {
		t.Fatal(err)
	}
	pcg := randv2.NewPCG(1, 2)
	stream := randv2.NewChaCha8([32]byte{42})
	for range 127 {
		stream.Uint64()
	}
	for _, tc := range []struct{ name, src, want string }{
		{"maphash", `package main
import "hash/maphash"
func main() {
	seed:=maphash.MakeSeed()
	var h maphash.Hash
	h.SetSeed(seed)
	h.WriteString("abc")
	h.Write([]byte("def"))
	println(h.Sum64()==maphash.String(seed,"abcdef"))
	type pair struct { A int; B string }
	p:=pair{12,"abc"}
	h.Reset()
	maphash.WriteComparable(&h,p)
	println(h.Sum64()==maphash.Comparable(seed,p))
}`, "true\ntrue\n"},
		{"signal", `package main
import ("context"; "os"; "os/signal"; "syscall")
func main() {
	println(os.Interrupt==syscall.SIGINT,os.Kill==syscall.SIGKILL)
	c:=make(chan os.Signal,1)
	signal.Notify(c,os.Interrupt)
	signal.Ignore(os.Interrupt)
	signal.Reset()
	signal.Stop(c)
	ctx,stop:=signal.NotifyContext(context.Background(),os.Interrupt)
	println(ctx.Err()==nil)
	stop()
	println(ctx.Err()==context.Canceled)
	defer func(){println(recover()!=nil)}()
	signal.Ignored(os.Interrupt)
}`, "true true\ntrue\ntrue\ntrue\n"},
		{"coverage", `package main
import ("bytes";"runtime/coverage")
func main() {
	var b bytes.Buffer
	println(coverage.WriteMeta(nil).Error())
	println(coverage.WriteCounters(nil).Error())
	println(coverage.WriteMeta(&b).Error())
	println(coverage.WriteCounters(&b).Error())
	println(coverage.WriteMetaDir(".").Error()==coverage.WriteMeta(&b).Error())
	println(coverage.WriteCountersDir(".").Error())
	println(coverage.ClearCounters().Error(),b.Len())
}`, `error: nil writer in WriteMeta
error: nil writer in WriteCounters
error: no meta-data available (binary not built with -cover?)
WriteCounters invoked for program built with -covermode=<invalid> (please use -covermode=atomic)
true
WriteCountersDir invoked for program built with -covermode=<invalid> (please use -covermode=atomic)
program not built with -cover 0
`},
		{"slog", `package main
import ("bytes"; "encoding/json"; "log"; "log/slog"; "testing/slogtest")
func main(){
	var b bytes.Buffer
	log.SetOutput(&b)
	log.SetFlags(0)
	slog.Info("hello","id",42)
	print(b.String())
	b.Reset()
	err:=slogtest.TestHandler(slog.NewJSONHandler(&b,nil),func() []map[string]any{
		var records []map[string]any
		for _,line:=range bytes.Split(bytes.TrimSpace(b.Bytes()),[]byte{'\n'}) {
			var record map[string]any
			if err:=json.Unmarshal(line,&record);err!=nil {panic(err)}
			records=append(records,record)
		}
		return records
	})
	if err!=nil {panic(err)}
}`, "INFO hello id=42\n"},
		{"user", `package main
import ("os";"os/user")
func main(){
	if err:=os.MkdirAll("/etc",0755);err!=nil {panic(err)}
	if err:=os.WriteFile("/etc/passwd",[]byte("sam:x:42:9:Sam:/home/sam:/bin/sh\n"),0644);err!=nil {panic(err)}
	if err:=os.WriteFile("/etc/group",[]byte("users:x:9:sam\n"),0644);err!=nil {panic(err)}
	u,err:=user.Lookup("sam")
	if err!=nil {panic(err)}
	g,err:=user.LookupGroupId(u.Gid)
	if err!=nil {panic(err)}
	println(u.Uid,u.HomeDir,g.Name)
}`, "42 /home/sam users\n"},
		{"wasm_platform", `package main
import ("plugin"; _ "runtime/race"; "time"; _ "time/tzdata")
func main(){
	_,err:=plugin.Open("native.so")
	println(err.Error())
	loc,err:=time.LoadLocation("America/New_York")
	if err!=nil {panic(err)}
	for _,month:=range []time.Month{time.January,time.July} {
		name,offset:=time.Date(2025,month,1,12,0,0,0,loc).Zone()
		println(name,offset)
	}
}`, "plugin: not implemented\nEST -18000\nEDT -14400\n"},
		{"randv2", `package main
import "math/rand/v2"
func main(){
	pcg:=rand.NewPCG(1,2)
	r:=rand.NewChaCha8([32]byte{42})
	for range 127 { r.Uint64() }
	data,err:=r.MarshalBinary()
	if err!=nil { panic(err) }
	var other rand.ChaCha8
	if err:=other.UnmarshalBinary(data); err!=nil { panic(err) }
	x:=r.Uint64()
	if x!=other.Uint64() || rand.IntN(7)>=7 { panic("state") }
	println(pcg.Uint64(),x)
}`, fmt.Sprintf("%d %d\n", pcg.Uint64(), stream.Uint64())},
		{"sql", `package main
import ("context"; "database/sql"; "database/sql/driver"; "errors"; "io")
type db struct{}
type rows struct{ done bool }
func (db) Open(string)(driver.Conn,error){ return db{},nil }
func (db) Close()error { return nil }
func (db) Begin()(driver.Tx,error){ return nil,errors.New("no transactions") }
func (db) Prepare(string)(driver.Stmt,error){ return nil,errors.New("no statements") }
func (db) QueryContext(ctx context.Context, q string, args []driver.NamedValue)(driver.Rows,error){
	if q!="select ?" || args[0].Value!=int64(42) { return nil,errors.New("query") }
	return new(rows),nil
}
func (*rows) Columns()[]string {return []string{"number","name"}}
func (*rows) Close()error {return nil}
func (r *rows) Next(values []driver.Value) error {
	if r.done { return io.EOF }
	r.done=true
	values[0],values[1]=int64(42),nil
	return nil
}
func main(){
	sql.Register("memory",db{})
	c,err:=sql.Open("memory","")
	if err!=nil { panic(err) }
	defer c.Close()
	var number int
	var name sql.NullString
	if err:=c.QueryRow("select ?",42).Scan(&number,&name); err!=nil { panic(err) }
	println(number,name.Valid,c.Stats().InUse)
}`, "42 false 0\n"},
		{"cipher", `package main
import ("bytes"; "crypto/aes"; "crypto/cipher"; "crypto/des"; "encoding/hex"; "fmt")
func decode(s string) []byte {
	b,err:=hex.DecodeString(s)
	if err!=nil {panic(err)}
	return b
}
func check(c cipher.Block, err error, p []byte) {
	if err!=nil {panic(err)}
	buf:=make([]byte,len(p))
	c.Encrypt(buf,p)
	fmt.Printf("%x\n",buf)
	c.Decrypt(buf,buf)
	if !bytes.Equal(buf,p) {panic("block round trip")}
}
func main() {
	a,err:=aes.NewCipher(decode("000102030405060708090a0b0c0d0e0f"))
	check(a,err,decode("00112233445566778899aabbccddeeff"))
	d,err:=des.NewCipher(decode("133457799bbcdff1"))
	check(d,err,decode("0123456789abcdef"))
	block,err:=aes.NewCipher(make([]byte,16))
	if err!=nil {panic(err)}
	g,err:=cipher.NewGCM(block)
	if err!=nil {panic(err)}
	p,nonce:=make([]byte,16),make([]byte,12)
	sealed:=g.Seal(nil,nonce,p,nil)
	fmt.Printf("%x\n",sealed)
	sealed[0]^=1
	if _,err=g.Open(nil,nonce,sealed,nil); err==nil {panic("accepted altered ciphertext")}
	random,err:=cipher.NewGCMWithRandomNonce(block)
	if err!=nil {panic(err)}
	sealed=random.Seal(nil,nil,p,nil)
	got,err:=random.Open(nil,nil,sealed,nil)
	if err!=nil || !bytes.Equal(got,p) {panic("random nonce round trip")}
}`, "69c4e0d86a7b0430d8cdb78070b4c55a\n85e813540f0ab405\n0388dace60b6a392f328c2b971b2fe78ab6e47d42cec13bdf53a67b21257bddf\n"},
		{"macs", `package main
import ("bytes"; "crypto"; "crypto/hkdf"; "crypto/hmac"; "crypto/pbkdf2"; "crypto/sha256"; "crypto/sha3"; "fmt")
func main() {
	b:=[]byte("abc")
	long:=bytes.Repeat(b,50)
	fmt.Printf("%x %x\n",sha3.Sum256(long),sha3.SumSHAKE128(b,32))
	m:=hmac.New(crypto.SHA3_256.New,long)
	m.Write(b)
	tag:=m.Sum(nil)
	m.Reset()
	m.Write(b)
	if !hmac.Equal(m.Sum(nil),tag) || hmac.Equal(tag,b) {panic("invalid MAC")}
	k,err:=hkdf.Key(sha3.New256,long,b,"context",42)
	if err!=nil {panic(err)}
	d,err:=pbkdf2.Key(sha256.New,"password",long,2,48)
	if err!=nil {panic(err)}
	fmt.Printf("%x %x %x\n",tag,k,d)
}`, fmt.Sprintf("%x %x\n%x %x %x\n", sha3.Sum256(long), sha3.SumSHAKE128(abc, 32), mac.Sum(nil), key, derived)},
		{"subtle", `package main
import ("crypto/subtle"; "crypto/rc4"; "fmt")
func main() {
	src, dst := []byte{1,2,3,4,5}, make([]byte,5)
	subtle.WithDataIndependentTiming(func(){ subtle.ConstantTimeCopy(1,dst,src) })
	if subtle.ConstantTimeCompare(dst,src)!=1 || subtle.ConstantTimeLessOrEq(1,1)!=1 ||
		subtle.ConstantTimeSelect(0,4,7)!=7 || subtle.ConstantTimeEq(4,-4)!=0 { panic("compare") }
	if subtle.XORBytes(dst,src,dst)!=5 || subtle.ConstantTimeCompare(dst,src)!=0 || subtle.ConstantTimeByteEq(dst[4],0)!=1 { panic("xor") }
	c,err:=rc4.NewCipher([]byte("Key"))
	if err!=nil { panic(err) }
	p:=[]byte("Plaintext")
	c.XORKeyStream(p,p)
	fmt.Printf("%x\n",p)
}`, "bbf316e8d940af0ad3\n"},
		{"hashes", `package main
import ("crypto"; "crypto/sha1"; "crypto/sha256"; "crypto/sha512"; "fmt"; "os")
func main() {
	b:=[]byte("abc")
	fmt.Printf("%x %x %x\n", sha1.Sum(b), sha256.Sum256(b), sha512.Sum512(b))
	for _, id:=range []crypto.Hash{crypto.SHA1, crypto.SHA224, crypto.SHA256, crypto.SHA384, crypto.SHA512, crypto.SHA512_224, crypto.SHA512_256} {
		if !id.Available() {panic("missing registration")}
		h:=id.New()
		for i:=0; i<50; i++ {h.Write(b)}
		fmt.Printf("%x\n", h.Sum(nil))
	}
	os.Setenv("GODEBUG","fips140=on")
	defer func(){ if recover()==nil { panic("accepted unsupported FIPS mode") } }()
	sha256.Sum256(b)
}`, fmt.Sprintf("%x %x %x\n%x\n%x\n%x\n%x\n%x\n%x\n%x\n",
			sha1.Sum(abc), sha256.Sum256(abc), sha512.Sum512(abc),
			sha1.Sum(long), sha256.Sum224(long), sha256.Sum256(long), sha512.Sum384(long),
			sha512.Sum512(long), sha512.Sum512_224(long), sha512.Sum512_256(long))},
		{"numbers", `package main
import ("crypto/md5"; "encoding/hex"; "fmt"; "math/big")
func main(){
	v := new(big.Int).Lsh(big.NewInt(1),100)
	d := big.NewRat(22,7)
	f := new(big.Float).SetPrec(160).SetRat(d)
	fmt.Println(v.String(),f.Text('f',5))
	h:=md5.New()
	h.Write([]byte("a"))
	h.Write([]byte("bc"))
	fmt.Println(hex.EncodeToString(h.Sum(nil)))
}`, "1267650600228229401496703205376 3.14286\n900150983cd24fb0d6963f7d28e17f72\n"},
		{"syntax", `package main
import ("go/ast"; "go/scanner"; "go/token")
func main(){
	fs:=token.NewFileSet()
	file:=fs.AddFile("x.go",-1,4)
	var s scanner.Scanner
	s.Init(file,[]byte("x+20"),nil,0)
	pos,tok,name:=s.Scan()
	if tok!=token.IDENT || file.Offset(pos)!=0 { panic("identifier") }
	lhs:=ast.NewIdent(name)
	lhs.NamePos=pos
	opPos,op,_:=s.Scan()
	numPos,kind,text:=s.Scan()
	expr:=&ast.BinaryExpr{X:lhs, Op:op, OpPos:opPos, Y:&ast.BasicLit{ValuePos:numPos,Kind:kind,Value:text}}
	n:=0
	ast.Inspect(expr,func(node ast.Node)bool { if node!=nil {n++}; return true })
	println(n,lhs.Name,op.String(),file.Offset(expr.End()))
}`, "3 x + 4\n"},
		{"filesystem", `package main
import ("errors";"io";"io/ioutil";"os";"path/filepath";"syscall")
func main(){
	base,err:=ioutil.TempDir("","files-")
	if err!=nil {panic(err)}
	defer os.RemoveAll(base)
	for _,s:=range []string{"z","a"} {
		if err:=ioutil.WriteFile(filepath.Join(base,s),[]byte(s),0600);err!=nil{panic(err)}
	}
	list,err:=ioutil.ReadDir(base)
	if err!=nil||len(list)!=2||list[0].Name()!="a"{panic("listing")}
	f,err:=os.Open(base)
	if err!=nil {panic(err)}
	defer f.Close()
	names,_:=f.Readdirnames(1)
	files,_:=f.Readdir(1)
	_,err=f.ReadDir(1)
	if err!=io.EOF {panic("cursor")}
	pattern:=filepath.Join(base,"[az]")
	found,err:=filepath.Glob(pattern)
	if err!=nil {panic(err)}
	println(names[0],files[0].Name(),len(found),errors.Is(syscall.Kill(syscall.Getpid(),syscall.SIGINT),errors.ErrUnsupported))
}`, "a z 2 true\n"},
		{"testing", `package main
import ("testing";"os")
var saved *int
func check(t *testing.T) {
	order:=0
	ok:=t.Run("nested",func(t *testing.T){
		t.Cleanup(func(){order*=2})
		t.Cleanup(func(){order++})
		t.Setenv("NAME","child")
		defer func(){order=4}()
		t.SkipNow()
		t.Error("unreachable")
	})
	if !ok||order!=10||os.Getenv("NAME")!="" { t.Fatal("nested cleanup",ok,order) }
	n:=testing.AllocsPerRun(100,func(){saved=new(int)})
	if n!=1 {t.Errorf("allocs: %v",n)}
}
func main(){testing.Main(nil,[]testing.InternalTest{{Name:"case",F:check}},nil,nil)}
`, "PASS\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var output bytes.Buffer
			e := go2wasm.New()
			e.Output = &output
			m, err := e.Compile("main.go", []byte(tc.src))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = e.Call(t.Context(), m, "main"); err != nil || output.String() != tc.want {
				t.Fatalf("got %q, want %q, error %v", output.String(), tc.want, err)
			}
		})
	}
}

func TestCompilerHostInterface(t *testing.T) {
	c := compiler.New()
	host, err := c.CompileHost(map[string][]byte{"host.go": []byte("package host; func Answer() int {return 42}")})
	if err != nil {
		t.Fatal(err)
	}
	api, err := compiler.HostInterface(host)
	if err != nil || len(api) >= len(host) {
		t.Fatalf("interface size %d/%d: %v", len(api), len(host), err)
	}
	files := map[string][]byte{"guest.go": []byte(`package main; import "host"; func main(){println(host.Answer())}`)}
	want, err := go2wasm.New().CompileGuest(files, host)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.CompileGuest(files, api)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("guest mismatch: %v", err)
	}
	if _, err := compiler.HostInterface(got); err == nil {
		t.Fatal("accepted a guest as a host")
	}
}

func TestLinkname(t *testing.T) {
	e := go2wasm.New()
	e.Packages = map[string]map[string][]byte{
		"example.org/core.v2": {"core.go": []byte(`package core
type Node struct{ value int }
type state struct{ next *state; n int }
func (p *Node) bump(args []*state) int {
	p.value += args[0].next.n
	return p.value
}
func offset(n int) int { return n+1 }
func (p Node) read() int { return p.value }
`)},
		"bridge": {"bridge.go": []byte(`package bridge
import ("example.org/core.v2"; _ "unsafe")
type mirror struct{ next *mirror; n int }
//go:linkname update example.org/core.v2.(*Node).bump
func update(*core.Node, []*mirror) int
//go:linkname lookup example.org/core.v2.Node.read
func lookup(core.Node) int
//go:linkname increment example.org/core.v2.offset
func increment(int) int
func Apply(n int) int {
	var p core.Node
	f:=increment
	update(&p, []*mirror{{next:&mirror{n:f(n)}}})
	return lookup(p)
}
`)},
	}
	m, err := e.Compile("main.go", []byte(`package main
import "bridge"
func Run(n int) int { return bridge.Apply(n) }`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Call(t.Context(), m, "Run", 41)
	if err != nil || len(got) != 1 || got[0] != 42 {
		t.Fatalf("Run = %v, %v", got, err)
	}
	const src = `package main
import ("example.org/core.v2"; _ "unsafe")
//go:linkname Read example.org/core.v2.(*Node).bump
func Read(*core.Node, []int) int`
	for _, tc := range []struct{ from, to, message string }{
		{"[]int", "[]int", "incompatible signature"},
		{"; _ \"unsafe\"", "", "requires importing unsafe"},
		{"(*Node).bump", "Node.bump", "no imported Go definition"},
		{"core.v2.(*Node).bump", "missing.hidden", "no imported Go definition"},
		{"linkname Read", "linkname Wrong", "invalid go:linkname"},
	} {
		_, err := e.Compile("main.go", []byte(strings.Replace(src, tc.from, tc.to, 1)))
		if err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("replacement %q: got %v, want %q", tc.to, err, tc.message)
		}
	}
}

func TestErrorTargets(t *testing.T) {
	e := go2wasm.New()
	m, err := e.Compile("main.go", []byte(`package main
import ("errors";"os";"os/exec")
type timed interface{Timeout()bool}
func matchAny(err error, target any)bool{return errors.As(err, target)}
func Test()bool{
    e:=os.NewSyscallError("start",errors.New("stopped"))
    var wrapped *os.SyscallError
    var cmd *exec.ExitError
    var t timed
    if !matchAny(errors.Join(errors.New("other"),e),&wrapped)||wrapped.Syscall!="start" || wrapped.Err.Error()!="stopped"{return false}
    if matchAny(e,&cmd)||!matchAny(e,&t)||t.Timeout(){return false}
    return os.NewSyscallError("start",nil)==nil && errors.Unwrap(e)==wrapped.Err
}
`))
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Call(t.Context(), m, "Test")
	if err != nil || len(got) != 1 || got[0] != 1 {
		t.Fatalf("%v %v", got, err)
	}
}
