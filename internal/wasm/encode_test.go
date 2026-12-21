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

func TestImportedFunctionExportAlias(t *testing.T) {
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	_, err := rt.NewHostModuleBuilder("service").NewFunctionBuilder().
		WithFunc(func(value uint32) uint32 { return value + 1 }).Export("original").Instantiate(ctx)
	if err != nil {
		t.Fatal(err)
	}
	module, err := rt.Instantiate(ctx, Encode(Module{Imports: []Function{{
		Module: "service", Export: "original", ReExport: true, ReExportName: "$1",
		Params: []byte{I32}, Results: []byte{I32},
	}}}))
	if err != nil {
		t.Fatal(err)
	}
	result, err := module.ExportedFunction("$1").Call(ctx, 41)
	if err != nil || len(result) != 1 || result[0] != 42 {
		t.Fatalf("aliased import = %v, %v", result, err)
	}
	if module.ExportedFunction("original") != nil {
		t.Fatal("service name leaked as a second public export")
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

func TestLinkedModules(t *testing.T) {
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	// Host writes a word, then calls a guest function of type () -> i32
	// at table slot 1. Its type is appended after the two host functions.
	inc := Function{Export: "inc", Params: []byte{I32}, Results: []byte{I32}}
	host := Module{
		MemoryPages: 2, TableSize: 8,
		Types: []Function{{Results: []byte{I32}}},
		Functions: []Function{
			inc,
			{Export: "dispatch", Params: []byte{I32}, Results: []byte{I32}, Code: Buf{
				I32Const, 16, LocalGet, 0, I32Store, 2, 0,
				I32Const, 1, CallIndirect, 2, 0, End,
			}},
		},
	}
	host.Functions[0].Code = Buf{LocalGet, 0, I32Const, 1, I32Add, End}
	h, err := rt.InstantiateWithConfig(ctx, Encode(host), wazero.NewModuleConfig().WithName("host"))
	if err != nil {
		t.Fatal(err)
	}

	// Function 0 is imported. The guest registers function 1 in its
	// initializer and reads host storage at an offset in a private global.
	start := 2
	guest := Module{
		ImportFrom: "host", Imports: []Function{inc}, TableSize: 8, Globals: 1,
		Declared: []int{1}, Start: &start,
		Functions: []Function{
			{Results: []byte{I32}, Code: Buf{GlobalGet, 0, I32Load, 2, 0, Call, 0, End}},
			{Code: Buf{
				I32Const, 16, GlobalSet, 0,
				I32Const, 1, RefFunc, 1, TableSet, 0, End,
			}},
			{Export: "clear", Code: Buf{I32Const, 1, RefNull, FuncRef, TableSet, 0, End}},
		},
	}
	g, err := rt.Instantiate(ctx, Encode(guest))
	if err != nil {
		t.Fatal(err)
	}
	if g.ExportedMemory(MemoryName) != h.ExportedMemory(MemoryName) {
		t.Fatal("guest memory differs from host memory")
	}
	call := h.ExportedFunction("dispatch")
	if got, err := call.Call(ctx, 41); err != nil || len(got) != 1 || got[0] != 42 {
		t.Fatalf("dispatch(41) = %v, %v", got, err)
	}
	if _, err := g.ExportedFunction("clear").Call(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := call.Call(ctx, 1); err == nil {
		t.Fatal("cleared table slot remained callable")
	}
}

func TestReadContract(t *testing.T) {
	payload := bytes.Repeat([]byte("link"), 64)
	module := Buf(Encode(Module{Contract: payload}))
	module.section(0, Buf{1, 'x', 0, 1, 2})
	module = module[:len(module):len(module)]
	if got, err := ReadContract(module); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("ReadContract = %q, %v", got, err)
	}
	var link Buf
	link.vector([]byte(ContractName))
	standalone := Buf(Encode(Module{}))
	standalone.section(0, link)
	duplicate := module[:len(module):len(module)]
	duplicate.section(0, append(link, 1))
	for name, invalid := range map[string][]byte{
		"bad header":      module[1:],
		"missing":         Encode(Module{}),
		"empty":           standalone,
		"duplicate":       duplicate,
		"trailing data":   module[:len(module)-1],
		"truncated name":  append(module, 0, 1, 1),
		"invalid UTF-8":   append(module, 0, 2, 1, 0xff),
		"length overflow": append(module, 0, 0xff, 0xff, 0xff, 0xff, 0x7f),
		"overlong length": append(module, 0, 0x81, 0x80, 0x80, 0x80, 0x80, 0, 0),
	} {
		if _, err := ReadContract(invalid); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}

func BenchmarkEncode(b *testing.B) {
	code := Buf(bytes.Repeat([]byte{LocalGet, 0, Drop}, 512))
	code.Op(End)
	m := Module{MemoryPages: 1, Data: make([]byte, 32768), Functions: make([]Function, 256)}
	for i := range m.Functions {
		m.Functions[i] = Function{Locals: []byte{I32, I32, I64, F64, I32}, Code: code}
	}
	b.ReportAllocs()
	b.SetBytes(int64(len(Encode(m))))
	for b.Loop() {
		Encode(m)
	}
}

func TestEncodeLargeSections(t *testing.T) {
	// Cross both LEB128 boundaries in the body, local declarations,
	// function count, and trailing data/contract section lengths.
	m := Module{
		Functions: make([]Function, 128), MemoryPages: 1,
		Data:     bytes.Repeat([]byte{0x5a}, 16384),
		Contract: bytes.Repeat([]byte{0x7e}, 128),
	}
	for i := range m.Functions {
		m.Functions[i].Code = Buf{End}
	}
	m.Functions[0].Locals = bytes.Repeat([]byte{I32, F64}, 64)
	last := &m.Functions[len(m.Functions)-1]
	last.Locals = bytes.Repeat([]byte{I64}, 128)
	last.Code = append(bytes.Repeat([]byte{I32Const, 1, Drop}, 5500), End)
	bin := Encode(m)
	got, err := ReadContract(bin)
	if err != nil || !bytes.Equal(got, m.Contract) {
		t.Fatalf("contract after large sections: %x, %v", got, err)
	}
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	if _, err := rt.CompileModule(ctx, bin); err != nil {
		t.Fatal(err)
	}
}

// Late initializers must keep previously emitted call_indirect type indices
// unchanged. The indirect call is type-checked but its table slot is empty.
func TestLateInitializerSignatures(t *testing.T) {
	code := Encode(Module{
		TableSize: 1,
		Types:     []Function{{Results: []byte{I32}}},
		Functions: []Function{
			{Export: "run", Code: Buf{Call, 1, Return, I32Const, 0, CallIndirect, 1, 0, Drop, End}},
			{Code: Buf{Call, 2, End}},
			{Code: Buf{End}},
		},
		Tail: 2,
	})
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	mod, err := rt.Instantiate(ctx, code)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mod.ExportedFunction("run").Call(ctx); err != nil {
		t.Fatal(err)
	}
}
