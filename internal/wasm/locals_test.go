package wasm

import (
	"bytes"
	"testing"

	"github.com/tetratelabs/wazero"
)

func TestCompactLocals(t *testing.T) {
	// A conditional write must not alias the preceding temporary. A
	// loop-carried local must survive reuse of the two short-lived ones.
	types := bytes.Repeat([]byte{I32}, 136)
	types[2] = I64
	var b Buf
	b.Op(I32Const, 17, LocalSet)
	b.Index(135)
	b.Op(LocalGet)
	b.Index(135)
	b.Op(Drop, LocalGet, 0, If, Empty, I32Const, 5, LocalSet, 1, End)
	b.Op(I64Const, 11, LocalTee, 3, Drop, Loop, Empty)
	b.Op(LocalGet, 2, I32Const, 1, I32Add, LocalSet, 2)
	b.Op(I32Const, 3, LocalSet, 4, LocalGet, 2, LocalGet, 4, I32LtU, BrIf, 0, End)
	b.Op(LocalGet, 3, I32WrapI64, LocalGet, 1, I32Add, LocalGet, 2, I32Add, End)
	fn := Function{Export: "f", Params: []byte{I32}, Results: []byte{I32}, Locals: types, Code: b}
	CompactLocals(&fn)
	if len(fn.Locals) != 4 {
		t.Fatalf("expected 4 locals, got %v", fn.Locals)
	}
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	m, err := rt.Instantiate(ctx, Encode(Module{Functions: []Function{fn}}))
	if err != nil {
		t.Fatal(err)
	}
	for arg, want := range []uint64{14, 19} {
		got, err := m.ExportedFunction("f").Call(ctx, uint64(arg))
		if err != nil || len(got) != 1 || got[0] != want {
			t.Fatalf("f(%d)=%v,%v, want %d", arg, got, err, want)
		}
	}
}

func TestCompactLocalsUnsupported(t *testing.T) {
	for _, b := range []Buf{{LocalGet, 16, End}, {LocalSet, 0x80}, {LocalTee, 0, 0xff, End}} {
		fn := Function{Locals: bytes.Repeat([]byte{I32}, 16), Code: bytes.Clone(b)}
		CompactLocals(&fn)
		if len(fn.Locals) != 16 || !bytes.Equal(fn.Code, b) {
			t.Fatal("modified unrecognized code")
		}
	}
}

func TestCompactLocalsStoreReload(t *testing.T) {
	for _, tt := range []struct {
		name       string
		body, want Buf
	}{
		{"last read", Buf{I32Const, 4, LocalSet, 7, LocalGet, 7, End}, Buf{I32Const, 4, End}},
		{"used again", Buf{I32Const, 4, LocalSet, 7, LocalGet, 7, LocalGet, 7, I32Add, End}, Buf{I32Const, 4, LocalTee, 0, LocalGet, 0, I32Add, End}},
		{"back edge", Buf{Loop, Empty, LocalGet, 7, I32Const, 1, I32Add, LocalSet, 7, LocalGet, 7, BrIf, 0, End, End}, Buf{Loop, Empty, LocalGet, 0, I32Const, 1, I32Add, LocalTee, 0, BrIf, 0, End, End}},
		{"different registers", Buf{I32Const, 4, LocalSet, 7, LocalGet, 8, End}, Buf{I32Const, 4, LocalSet, 0, LocalGet, 1, End}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := Function{Locals: bytes.Repeat([]byte{I32}, 16), Code: tt.body}
			CompactLocals(&f)
			if !bytes.Equal(f.Code, tt.want) {
				t.Fatalf("code %x, want %x", f.Code, tt.want)
			}
		})
	}
}

func TestCompactModuleLocalsIndependentBodies(t *testing.T) {
	// Exercise both sizes of the scratch space and a partial scan that
	// rejects an instruction after seeing an otherwise valid local access.
	var funcs []Function
	for i, count := range []int{18, 130, 16, 32, 130, 16} {
		body := Buf{I32Const, 2, LocalSet, 10, LocalGet, 10, End}
		if i == 1 {
			body = Buf{LocalGet, 10, Drop, 0xff}
		} else if i%2 == 0 {
			body = Buf{LocalGet, 10, LocalSet, 8, LocalGet, 8, End}
		}
		funcs = append(funcs, Function{Locals: bytes.Repeat([]byte{I32}, count), Code: body})
	}
	want := append([]Function(nil), funcs...)
	for i := range want {
		CompactLocals(&want[i])
	}
	CompactModuleLocals(funcs)
	for i, f := range funcs {
		if !bytes.Equal(f.Locals, want[i].Locals) || !bytes.Equal(f.Code, want[i].Code) {
			t.Fatalf("state carried into function %d: locals %x, instructions %x", i, f.Locals, f.Code)
		}
	}
}
