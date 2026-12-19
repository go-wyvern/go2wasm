package go2wasm_test

import (
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm"
	memrt "github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
)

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

func gcModule(t *testing.T, src string) api.Module {
	t.Helper()
	code, err := go2wasm.New().Compile("gc.go", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	rt := wazero.NewRuntimeWithConfig(t.Context(), wazero.NewRuntimeConfigInterpreter())
	t.Cleanup(func() { rt.Close(context.Background()) })
	m, err := rt.Instantiate(t.Context(), code)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func gcCheck(t *testing.T, m api.Module, name string, want uint64) {
	t.Helper()
	got, err := m.ExportedFunction(name).Call(t.Context())
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatalf("%s() = %v, %v, want %d", name, got, err, want)
	}
}

func TestGCGlobalCycle(t *testing.T) {
	const src = `package cycle
import "runtime"
type node struct { next *node; value int32 }
var root = &node{value: 40}
var starts int32
func init() {
	starts++
	root.next = &node{next: root, value: 2}
}
func Collect() int32 { runtime.GC(); return starts }
func Visit() int32 {
	root.value++
	return root.next.value + root.next.next.value
}
func Release() int32 { root = nil; return starts }
`
	m := gcModule(t, src)
	mem := m.Memory()
	gcCheck(t, m, "Collect", 1)
	gcCheck(t, m, "Visit", 43)
	gcCheck(t, m, "Collect", 1)
	gcCheck(t, m, "Visit", 44)
	before, _ := mem.ReadUint32Le(memrt.Reclaimed)
	gcCheck(t, m, "Release", 1)
	gcCheck(t, m, "Collect", 1)
	live, _ := mem.ReadUint32Le(memrt.LiveBlocks)
	freed, _ := mem.ReadUint32Le(memrt.Reclaimed)
	t.Logf("after release: live=%d, reclaimed=%d", live, freed-before)
	if live != 0 || freed < before+2 {
		t.Fatal("unreachable cycle was not collected")
	}
}

func TestGCAutomatic(t *testing.T) {
	const src = `package escape
type buffer [1024]int32
var current = new(buffer)
func advance(prev *buffer) *buffer {
	var next buffer
	next[1023] = prev[1023] + 1
	return &next
}
func Churn() int32 {
	for i := 0; i < 128; i++ {
		current = advance(current)
	}
	return current[1023]
}
`
	m := gcModule(t, src)
	mem := m.Memory()
	// Each call allocates 512 KiB. The escaped buffer survives each return.
	gcCheck(t, m, "Churn", 128)
	warm := mem.Size()
	gcCheck(t, m, "Churn", 256)
	gcCheck(t, m, "Churn", 384)
	cycles, _ := mem.ReadUint32Le(memrt.Collections)
	freed, _ := mem.ReadUint32Le(memrt.Reclaimed)
	t.Logf("cycles=%d, reclaimed=%d, bytes=%d -> %d", cycles, freed, warm, mem.Size())
	if cycles < 2 || freed < 256 || mem.Size() > warm+65536 {
		t.Fatal("automatic GC did not reclaim and reuse enough memory")
	}
}
