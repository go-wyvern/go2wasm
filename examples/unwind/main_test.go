package main

import (
	_ "embed"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

//go:embed main.go
var src []byte

func TestTimeout(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	engine := go2wasm.New()
	module, err := engine.Compile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	for _, seconds := range []int32{-1, 0, 1, 2, 60, 61} {
		want := Timeout(seconds)
		got, err := engine.Call(t.Context(), module, "Timeout", uint64(uint32(seconds)))
		if err != nil || len(got) != 1 || int32(got[0]) != want {
			t.Fatalf("Timeout(%d) = %v, %v, want %d", seconds, got, err, want)
		}
	}
}
