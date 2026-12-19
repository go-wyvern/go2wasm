package go2wasm_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm"
)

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

func TestCancelLoop(t *testing.T) {
	e := go2wasm.New()
	m, err := e.Compile("loop.go", []byte("package loop\nfunc Spin(){ for {} }"))
	if err != nil {
		t.Fatal(err)
	}
	cancelled, stop := context.WithCancel(t.Context())
	stop()
	if _, err = e.Call(cancelled, m, "Spin"); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled context, got %v", err)
	}
	if runtime.GOARCH == "wasm" {
		// A busy Wasm loop may prevent the cancellation goroutine from running.
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	_, err = e.Call(ctx, m, "Spin")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected interrupted loop, got %v", err)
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
