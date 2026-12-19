package main

import (
	"bytes"
	_ "embed"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

//go:embed main.go
var src []byte

func TestWalk(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	engine := go2wasm.New()
	module, err := engine.Compile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	again, err := engine.Compile("main.go", src)
	if err != nil || !bytes.Equal(module, again) {
		t.Fatal("unstable compilation", err)
	}
	for _, n := range []int32{0, 1, 2, 42, 1000} {
		got, err := engine.Call(t.Context(), module, "Walk", uint64(n))
		if want := Walk(n); err != nil || len(got) != 1 || int32(got[0]) != want {
			t.Fatalf("Walk(%d) = %v, %v, want %d", n, got, err, want)
		}
	}
}
