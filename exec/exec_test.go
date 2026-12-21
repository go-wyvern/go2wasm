//go:build !js

package exec

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/go-wyvern/go2wasm"
	"github.com/go-wyvern/go2wasm/compiler"
)

func TestGuestLifecycle(t *testing.T) {
	e := go2wasm.New()
	host, err := e.CompileHost(map[string][]byte{"host.go": []byte("package host; var n int; func Add(x int){n+=x};func Total()int{return n}")})
	if err != nil {
		t.Fatal(err)
	}
	h, err := e.NewHost(t.Context(), host)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close(t.Context())
	api, err := compiler.HostInterface(host)
	if err != nil {
		t.Fatal(err)
	}
	c := NewContext(t.Context(), h, api, e)
	check := func(want uint64) {
		t.Helper()
		n, err := h.Call(t.Context(), "Total")
		if err != nil || len(n) != 1 || n[0] != want {
			t.Fatalf("Total=%v err=%v want %d", n, err, want)
		}
	}
	if _, err := c.CompileFile("bad.go", []byte("invalid Go")); err == nil {
		t.Fatal("accepted invalid Go")
	}
	wasm, err := c.CompileFile("main.go", []byte(`package main;import "host";func main(){host.Add(42)}`))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(wasm, []byte("\x00asm")) {
		t.Fatal("CompileFile did not return raw Wasm bytes")
	}
	precompiled := NewContext(t.Context(), h, nil, nil)
	if _, err := precompiled.CompileFile("main.go", nil); err == nil {
		t.Fatal("missing compiler")
	}
	if _, err := precompiled.Instantiate(nil); err == nil {
		t.Fatal("accepted empty guest")
	}
	for j, ctx := range []*Context{c, precompiled} {
		program, err := ctx.Instantiate(wasm)
		if err != nil {
			t.Fatal(err)
		}
		check(uint64(j) * 42)
		if code, err := program.Run(); code != 0 || err != nil {
			t.Fatalf("run: %d %v", code, err)
		}
		check(uint64(j+1) * 42)
		if _, err := program.Run(); err == nil {
			t.Fatal("ran released guest")
		}
		if err := program.Close(); err != nil {
			t.Fatal(err)
		}
	}
	another, err := c.CompileFiles(map[string][]byte{
		"main.go":   []byte("package main;func main(){update()}"),
		"update.go": []byte(`package main; import "host";func update(){host.Add(1)}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	i, err := c.Instantiate(another)
	if err != nil {
		t.Fatal(err)
	}
	if err := i.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := i.Run(); err == nil {
		t.Fatal("ran discarded guest")
	}
	check(84)

	// Cancelling after linking but before Run must prevent the entry point
	// from running. The guest must still be released and the host usable.
	ctx, cancel := context.WithCancel(t.Context())
	cancelled := NewContext(ctx, h, nil, nil)
	i, err = cancelled.Instantiate(another)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cancel()
	if code, err := i.Run(); code != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled Run = %d, %v", code, err)
	}
	if err := i.Close(); err != nil {
		t.Fatal(err)
	}
	check(84)

	// Reuse the same bytes after cancellation with the live context.
	i, err = c.Instantiate(another)
	if err != nil {
		t.Fatal(err)
	}
	if code, err := i.Run(); code != 0 || err != nil {
		t.Fatalf("run after cancellation: %d %v", code, err)
	}
	check(85)

	exit, err := c.CompileFile("main.go", []byte(`package main;import "os";func main(){os.Exit(7)}`))
	if err != nil {
		t.Fatal(err)
	}
	i, err = c.Instantiate(exit)
	if err != nil {
		t.Fatal(err)
	}
	if status, err := i.Run(); status != 7 || err != nil {
		t.Fatalf("exit status=%d error=%v", status, err)
	}
}

func TestRegistrationDoesNotStartTheGuest(t *testing.T) {
	calls := 0
	for j := 0; j < 2; j++ {
		main := registerGuest(func() { Register(func() { calls++ }) })
		if main == nil || calls != j || registering != nil {
			t.Fatal("registration must only capture main")
		}
		main()
	}
	if calls != 2 {
		t.Fatal("guest did not start")
	}
}
