package go2wasm_test

import (
	"math"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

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
