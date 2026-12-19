package main

import (
	_ "embed"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

//go:embed main.go
var src []byte

func TestPipeline(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	engine := go2wasm.New()
	module, err := engine.Compile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int32{0, 1, 2, 4, 5, 10, 1000, 1001} {
		want := Pipeline(n)
		got, err := engine.Call(t.Context(), module, "Pipeline", uint64(n))
		if err != nil || len(got) != 1 || int32(got[0]) != want {
			t.Fatalf("Pipeline(%d) = %v, %v, want %d", n, got, err, want)
		}
	}
}
