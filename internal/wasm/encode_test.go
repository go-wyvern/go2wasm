package wasm

import (
	"bytes"
	"math"
	"testing"

	"github.com/tetratelabs/wazero"
)

func TestSignedLEB128(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want []byte
	}{
		{-65, []byte{0xbf, 0x7f}},
		{-64, []byte{0x40}},
		{-1, []byte{0x7f}},
		{0, []byte{0}},
		{63, []byte{0x3f}},
		{64, []byte{0xc0, 0}},
		{math.MinInt32, []byte{0x80, 0x80, 0x80, 0x80, 0x78}},
		{math.MaxInt64, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0}},
	} {
		var b Buf
		b.Int(tc.n)
		if !bytes.Equal(b, tc.want) {
			t.Errorf("Int(%d) = %x, want %x", tc.n, b, tc.want)
		}
	}
}

func TestLocalGroups(t *testing.T) {
	var b Buf
	b.locals([]byte{I32, I32, F64, I32, I32, I32})
	want := []byte{3, 2, I32, 1, F64, 3, I32}
	if !bytes.Equal(b, want) {
		t.Fatalf("got %x, want %x", b, want)
	}
}

// A function-only module retains its original shape with no memory or start.
func TestScalarModule(t *testing.T) {
	m := Module{Functions: []Function{{Export: "f", Code: Buf{End}}}}
	want := []byte{
		0, 'a', 's', 'm', 1, 0, 0, 0,
		1, 4, 1, 0x60, 0, 0,
		3, 2, 1, 0,
		7, 5, 1, 1, 'f', 0, 0,
		10, 4, 1, 2, 0, End,
	}
	if b := Encode(m); !bytes.Equal(b, want) {
		t.Fatalf("got %x, want %x", b, want)
	}
}

func TestMemoryAndStart(t *testing.T) {
	// Initialize two words in the start function, then use the exported
	// function to read one. Offset 128 exercises a multi-byte memarg.
	var init, get Buf
	init.Op(I32Const, 0, I32Const, 7, I32Const, 8)
	init.Fill()
	init.Op(I32Const, 0, I32Const, 42)
	init.Mem(I32Store, 2, 128)
	init.Op(I32Const, 4, I32Const)
	init.Int(128)
	init.Op(I32Const, 4)
	init.Copy()
	init.Op(End)
	get.Op(I32Const, 0)
	get.Mem(I32Load, 2, 128)
	get.Op(End)
	start := 1
	b := Encode(Module{MemoryPages: 2, Start: &start, Functions: []Function{
		{Export: "read", Results: []byte{I32}, Code: get},
		{Code: init},
	}})
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	mod, err := rt.Instantiate(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	mem := mod.ExportedMemory("memory")
	if mem == nil || mem.Size() != 2*PageSize {
		t.Fatal("missing or incorrectly sized memory")
	}
	if max, ok := mem.Definition().Max(); !ok || max != MaxMemoryPages {
		t.Fatalf("memory maximum = %d, present = %t", max, ok)
	}
	if data, ok := mem.Read(0, 8); !ok || !bytes.Equal(data, []byte{7, 7, 7, 7, 42, 0, 0, 0}) {
		t.Fatalf("unexpected memory after start: %v", data)
	}
	result, err := mod.ExportedFunction("read").Call(ctx)
	if err != nil || len(result) != 1 || result[0] != 42 {
		t.Fatalf("read = %v, %v", result, err)
	}
}
