package go2wasm

import (
	"context"
	"testing"
	"time"

	"github.com/go-wyvern/go2wasm/internal/wasm"
	"github.com/tetratelabs/wazero"
)

func TestWallClockAdvancesWithinCall(t *testing.T) {
	const source = `package main
import "time"
func Advances()bool{
    start:=time.Now()
    for i:=0;i<1000000;i++{if time.Since(start)>=time.Millisecond{return true}}
    return false
}
func Stamp()int64{return time.Now().UnixNano()}
`
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits, e.WallClock = bits, true
		module, err := e.Compile("clock.go", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		result, err := e.Call(ctx, module, "Advances")
		if err != nil || len(result) != 1 || result[0] != 1 {
			t.Fatalf("model%d clock did not advance inside a call: %v, %v", bits, result, err)
		}
		before := time.Now().UnixNano()
		result, err = e.Call(ctx, module, "Stamp")
		after := time.Now().UnixNano()
		if err != nil || len(result) != 1 || int64(result[0]) < before || int64(result[0]) > after {
			t.Fatalf("model%d clock sample outside wall interval: %v, %v", bits, result, err)
		}
	}
}

func TestWallClockAfterTimerJump(t *testing.T) {
	const source = `package main
import "time"
func Advances() bool {
    start := time.Now()
    time.Sleep(time.Hour)
    after := time.Now()
    if after.Sub(start) < time.Hour {return false}
    for i := 0; i < 1000000; i++ {
        if time.Since(after) >= time.Millisecond {return true}
    }
    return false
}`
	for _, bits := range []int{32, 64} {
		e := New()
		e.IntBits, e.WallClock = bits, true
		module, err := e.Compile("jump.go", []byte(source))
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		result, err := e.Call(ctx, module, "Advances")
		cancel()
		if err != nil || len(result) != 1 || result[0] != 1 {
			t.Fatalf("model%d clock stopped after Sleep: %v, %v", bits, result, err)
		}
	}
}

func TestLinkWallClockCapability(t *testing.T) {
	e := New()
	e.WallClock = true
	// The host need not itself import time to offer its clock to guests.
	host, err := e.CompileHost(files("package host"))
	if err != nil {
		t.Fatal(err)
	}
	guest, err := New().CompileGuest(files(`package main
import "time"
func Stamp()int64{return time.Now().UnixNano()}
`), host)
	if err != nil {
		t.Fatal(err)
	}
	rt := wazero.NewRuntime(t.Context())
	defer rt.Close(t.Context())
	compiled, err := rt.CompileModule(t.Context(), guest)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range compiled.ImportedFunctions() {
		module, _, _ := fn.Import()
		if module != "host" {
			t.Fatalf("guest added external service import %q", module)
		}
	}
	h := openHost(t, host)
	g := loadGuest(t, h, guest)
	before := time.Now().UnixNano()
	result, err := g.Call(t.Context(), "Stamp")
	if err != nil || len(result) != 1 || int64(result[0]) < before || int64(result[0]) > time.Now().UnixNano() {
		t.Fatalf("guest clock sample outside wall interval: %v, %v", result, err)
	}
}

func TestDefaultClockHasNoServiceImport(t *testing.T) {
	module, err := New().Compile("clock.go", []byte(`package clock
import "time"
func Stamp()int64{return time.Now().UnixNano()}
`))
	if err != nil {
		t.Fatal(err)
	}
	rt := wazero.NewRuntime(t.Context())
	defer rt.Close(t.Context())
	compiled, err := rt.CompileModule(t.Context(), module)
	if err != nil {
		t.Fatal(err)
	}
	for _, fn := range compiled.ImportedFunctions() {
		name, _, _ := fn.Import()
		if name == wasm.ClockModule {
			t.Fatal("default virtual clock added a system service")
		}
	}
}
