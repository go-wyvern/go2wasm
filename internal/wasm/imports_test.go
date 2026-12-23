package wasm

import (
	"bytes"
	"testing"

	"github.com/tetratelabs/wazero"
)

func TestCompactImportsLinkedIndices(t *testing.T) {
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	_, err := rt.NewHostModuleBuilder("service").NewFunctionBuilder().
		WithFunc(func(value uint32) uint32 { return value + 1 }).Export("inc").Instantiate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	start := 7
	var call Buf
	call.Op(Block)
	call.Int(0) // retain unused import zero's () -> i32 type as a block type
	call.Op(F64Const, 0x10, 0, 0xd2, 0, 0x11, 0, 0xff, 0x3f, Drop)
	call.Op(I32Const, 0, CallIndirect, 0, 0, I32Const, 1, CallIndirect, 4, 0, End, End)
	m := Module{
		TableSize: 4, Start: &start, Declared: []int{6, 4},
		Imports: []Function{
			{Module: "service", Export: "absent-type-only", Results: []byte{I32}},
			{Module: "service", Export: "inc", ReExport: true, ReExportName: "$public", Params: []byte{I32}, Results: []byte{I32}},
			{Module: "service", Export: "absent"},
			{Module: "service", Export: "also-absent"},
			{Module: "service", Export: "inc", Params: []byte{I32}, Results: []byte{I32}},
		},
		Functions: []Function{
			{Export: "Check", Results: []byte{I32}, Code: call},
			{Results: []byte{I32}, Code: Buf{I32Const, 41, End}},
			{Code: Buf{I32Const, 0, RefFunc, 6, TableSet, 0, I32Const, 1, RefFunc, 4, TableSet, 0, End}},
		},
	}
	CompactImports(&m)
	if len(m.Imports) != 2 {
		t.Fatalf("imports=%d, want only the re-export and the table target", len(m.Imports))
	}
	instance, err := rt.Instantiate(ctx, Encode(m))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Check", "$public"} {
		var args []uint64
		if name == "$public" {
			args = []uint64{41}
		}
		got, err := instance.ExportedFunction(name).Call(ctx, args...)
		if err != nil || len(got) != 1 || got[0] != 42 {
			t.Fatalf("%s=%v,%v", name, got, err)
		}
	}
	if instance.ExportedFunction("inc") != nil {
		t.Fatal("import alias changed the public export name")
	}
}

func TestCompactImportsLargeCallAndImportedStart(t *testing.T) {
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	starts := 0
	builder := rt.NewHostModuleBuilder("service")
	builder.NewFunctionBuilder().WithFunc(func() { starts++ }).Export("start")
	builder.NewFunctionBuilder().WithFunc(func() uint32 { return 42 }).Export("read")
	if _, err := builder.Instantiate(ctx); err != nil {
		t.Fatal(err)
	}
	imports := make([]Function, 132)
	for i := range imports {
		imports[i] = Function{Module: "service", Export: "absent"}
	}
	imports[130] = Function{Module: "service", Export: "start"}
	imports[131] = Function{Module: "service", Export: "read", Results: []byte{I32}}
	start := 130
	var call Buf
	call.Op(Call)
	call.Index(131)
	call.Op(End)
	m := Module{Imports: imports, Start: &start, Functions: []Function{{Export: "Read", Results: []byte{I32}, Code: call}}}
	CompactImports(&m)
	instance, err := rt.Instantiate(ctx, Encode(m))
	if err != nil {
		t.Fatal(err)
	}
	got, err := instance.ExportedFunction("Read").Call(ctx)
	if err != nil || len(got) != 1 || got[0] != 42 || starts != 1 {
		t.Fatalf("Read=%v,%v starts=%d", got, err, starts)
	}
}

func TestCompactImportsUnknownInstructions(t *testing.T) {
	m := Module{Imports: []Function{{Module: "service", Export: "kept"}}, Functions: []Function{{Code: Buf{0xfd, 0x0c}}}}
	before := Encode(m)
	CompactImports(&m)
	if after := Encode(m); !bytes.Equal(before, after) {
		t.Fatal("an unsupported instruction changed the module")
	}
}

func TestCompactGuestReferenceOffsets(t *testing.T) {
	// Exercise both positive and negative deltas. Encounter high numbered
	// locals first, forcing local 0 into a two-byte slot. A store/reload
	// and a typed block then change the positions of the remaining calls.
	build := func() Module {
		var b Buf
		b.Op(Call)
		b.Index(130)
		for i := 129; i >= 0; i-- {
			b.Op(LocalGet)
			b.Index(i)
			b.Op(Drop)
		}
		b.Op(RefFunc)
		b.Index(131)
		b.Op(Drop, I32Const, 1, LocalSet)
		b.Index(129)
		b.Op(LocalGet)
		b.Index(129)
		b.Op(Drop, Block)
		b.Int(128)
		b.Op(I32Const, 0, CallIndirect)
		b.Index(128)
		b.Op(0, End, LocalGet, 0, Drop, Call)
		b.Index(130)
		b.Op(End)
		f := Function{Locals: bytes.Repeat([]byte{I32}, 130), Code: b}
		return Module{Imports: make([]Function, 131), Functions: []Function{f, f, {Code: Buf{Call, 0, End}}}, Declared: []int{131}}
	}
	want, got := build(), build()
	CompactImports(&want)
	ShareBodies(&want)
	CompactModuleLocals(want.Functions)
	CompactGuest(&got)
	if len(got.Imports) != 2 || len(got.Types) != 1 || len(got.Functions[1].Locals) != 0 || !bytes.Equal(Encode(got), Encode(want)) {
		t.Fatal("fused scan changed the compacted module")
	}
}

func TestCompactGuestWithoutRemap(t *testing.T) {
	for n := 0; n <= 1; n++ {
		m := Module{Imports: make([]Function, n), Functions: []Function{{Locals: bytes.Repeat([]byte{I32}, 16), Code: Buf{I32Const, 7, LocalSet, 15, LocalGet, 15, Drop, End}}}}
		if n > 0 {
			m.Imports[0].ReExport = true
		}
		CompactGuest(&m)
		if len(m.Imports) != n || !bytes.Equal(m.Functions[0].Code, Buf{I32Const, 7, Drop, End}) {
			t.Fatalf("local folding skipped with %d imports", n)
		}
	}
}
