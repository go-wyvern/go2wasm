package go2wasm_test

import (
	"math"
	"slices"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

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
