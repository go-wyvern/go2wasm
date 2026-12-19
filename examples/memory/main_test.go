package main

import (
	_ "embed"
	"testing"

	"github.com/go-wyvern/go2wasm"
	memrt "github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/tetratelabs/wazero"
)

//go:embed main.go
var src []byte

func compileExample(t *testing.T) []byte {
	t.Helper()
	module, err := go2wasm.New().Compile("main.go", src)
	if err != nil {
		t.Fatal(err)
	}
	return module
}

// Reuse the same instance so resetting linear memory between calls cannot
// conceal a leak. Each call allocates at least 72 KiB of sample buffers.
func TestMemory(t *testing.T) {
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	m, err := rt.Instantiate(ctx, compileExample(t))
	if err != nil {
		t.Fatal(err)
	}
	mem := m.ExportedMemory("memory")
	if mem == nil {
		t.Fatal("missing memory export")
	}
	const steps, runs = 8, 6
	want := Simulate(steps)
	simulate := m.ExportedFunction("Simulate")
	stack, _ := mem.ReadUint32Le(memrt.ShadowTop)
	var warm uint32
	for run := 0; run < runs; run++ {
		got, err := simulate.Call(ctx, steps)
		if err != nil || len(got) != 1 || int32(got[0]) != want {
			t.Fatalf("run %d: Simulate(%d) = %v, %v, want %d", run, steps, got, err, want)
		}
		if top, _ := mem.ReadUint32Le(memrt.ShadowTop); top != stack {
			t.Fatalf("run %d leaked a shadow stack frame: %d -> %d", run, stack, top)
		}
		if run == 0 {
			warm = mem.Size()
		}
	}
	// Heap metadata reserved by the standalone runtime.
	collections, _ := mem.ReadUint32Le(memrt.Collections)
	live, _ := mem.ReadUint32Le(memrt.LiveBlocks)
	reclaimed, _ := mem.ReadUint32Le(memrt.Reclaimed)
	t.Logf("collections=%d live=%d reclaimed=%d bytes=%d -> %d", collections, live, reclaimed, warm, mem.Size())
	if collections < runs*steps || live < 8 || reclaimed < runs*(steps-1)*8 {
		t.Fatal("expected collection, retention of live samples and reclamation of old ones")
	}
	if mem.Size() > warm+65536 {
		t.Fatal("heap grew by more than one Wasm page after warmup")
	}
}

func TestBounds(t *testing.T) {
	ctx := t.Context()
	rt := wazero.NewRuntimeWithConfig(ctx, wazero.NewRuntimeConfigInterpreter())
	defer rt.Close(ctx)
	module := compileExample(t)
	for _, i := range []int32{-1, 2} {
		// A Wasm trap can bypass normal stack cleanup. Use a fresh instance.
		m, err := rt.Instantiate(ctx, module)
		if err != nil {
			t.Fatal(err)
		}
		at := m.ExportedFunction("At")
		got, err := at.Call(ctx, 1)
		if err != nil || len(got) != 1 || int32(got[0]) != At(1) {
			t.Fatalf("At(1) = %v, %v", got, err)
		}
		if _, err := at.Call(ctx, uint64(uint32(i))); err == nil {
			t.Errorf("At(%d) should trap", i)
		}
		m.Close(ctx)
	}
}
