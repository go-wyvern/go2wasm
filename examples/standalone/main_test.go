package main

import (
	"context"
	_ "embed"
	"testing"

	"github.com/go-wyvern/go2wasm"
	"github.com/tetratelabs/wazero"
)

//go:embed main.go
var src []byte

func compileExample(tb testing.TB) []byte {
	tb.Helper()
	module, err := go2wasm.New().Compile("main.go", src)
	if err != nil {
		tb.Fatal(err)
	}
	return module
}

func newInterpreter(ctx context.Context) wazero.Runtime {
	return wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter().WithCloseOnContextDone(true))
}

func TestStandalone(t *testing.T) {
	module := compileExample(t)
	ctx := t.Context()
	rt := newInterpreter(ctx)
	defer rt.Close(ctx)
	m, err := rt.CompileModule(ctx, module)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.ImportedFunctions()) != 0 || len(m.ImportedMemories()) != 0 {
		t.Fatal("standalone module requires a host")
	}
	if len(m.ExportedFunctions()) != 3 || m.ExportedFunctions()["square"] != nil {
		t.Fatalf("unexpected exports: %v", m.ExportedFunctions())
	}
	checkExports(t, module, nil)
}

// Compare the same Wasm bytes in both engines against Go's own compiler.
func checkExports(t *testing.T, module []byte, jsCall func(string, int32) int32) {
	t.Helper()
	engine := go2wasm.New()
	if err := engine.Run(module); err != nil {
		t.Fatal(err)
	}
	for name, native := range map[string]func(int32) int32{"Fib": Fib, "SumSquares": SumSquares} {
		for _, n := range []int32{-1, 0, 1, 2, 10, 15} {
			want := native(n)
			got, err := engine.Call(t.Context(), module, name, uint64(n))
			if err != nil || len(got) != 1 || int32(got[0]) != want {
				t.Errorf("Go engine %s(%d) got %v, %v, want %d", name, n, got, err, want)
			}
			if jsCall != nil {
				if got := jsCall(name, n); got != want {
					t.Errorf("JS engine %s(%d) got %d, want %d", name, n, got, want)
				}
			}
		}
	}
}

// BenchmarkCompile includes parsing, type checking, SSA construction and encoding.
func BenchmarkCompile(b *testing.B) {
	engine := go2wasm.New()
	b.ReportAllocs()
	var module []byte
	for b.Loop() {
		var err error
		module, err = engine.Compile("main.go", src)
		if err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(module)), "bytes/module")
}

// BenchmarkStartup creates, loads and closes a fresh interpreter without calling an export.
func BenchmarkStartup(b *testing.B) {
	module := compileExample(b)
	ctx := b.Context()
	b.ReportAllocs()
	for b.Loop() {
		rt := newInterpreter(ctx)
		if _, err := rt.Instantiate(ctx, module); err != nil {
			b.Fatal(err)
		}
		rt.Close(ctx)
	}
}

// BenchmarkInstantiate validates, instantiates and closes the module in a reused interpreter.
func BenchmarkInstantiate(b *testing.B) {
	module := compileExample(b)
	ctx := b.Context()
	rt := newInterpreter(ctx)
	defer rt.Close(ctx)
	b.ReportAllocs()
	for b.Loop() {
		m, err := rt.Instantiate(ctx, module)
		if err != nil {
			b.Fatal(err)
		}
		m.Close(ctx)
	}
}

// BenchmarkInvoke calls SumSquares(10) on an already instantiated module.
func BenchmarkInvoke(b *testing.B) {
	module := compileExample(b)
	ctx := b.Context()
	rt := newInterpreter(ctx)
	defer rt.Close(ctx)
	m, err := rt.Instantiate(ctx, module)
	if err != nil {
		b.Fatal(err)
	}
	fn := m.ExportedFunction("SumSquares")
	b.ReportAllocs()
	for b.Loop() {
		if _, err := fn.Call(ctx, 10); err != nil {
			b.Fatal(err)
		}
	}
}
