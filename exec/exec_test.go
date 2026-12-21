//go:build !js

package exec

import (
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
	if _, err := c.LoadFile("bad.go", []byte("invalid Go")); err == nil {
		t.Fatal("accepted invalid Go")
	}
	p, err := c.LoadFile("main.go", []byte(`package main;import "host";func main(){host.Add(42)}`))
	if err != nil {
		t.Fatal(err)
	}
	precompiled := NewContext(t.Context(), h, nil, nil)
	if _, err := precompiled.LoadFile("main.go", nil); err == nil {
		t.Fatal("missing compiler")
	}
	if _, err := precompiled.NewInterp(&Package{}); err == nil {
		t.Fatal("accepted empty guest")
	}
	for j, ctx := range []*Context{c, precompiled} {
		program, err := ctx.NewInterp(p)
		if err != nil {
			t.Fatal(err)
		}
		check(uint64(j) * 42)
		if code, err := ctx.RunInterp(program); code != 0 || err != nil {
			t.Fatalf("run: %d %v", code, err)
		}
		check(uint64(j+1) * 42)
		if _, err := ctx.RunInterp(program); err == nil {
			t.Fatal("ran released guest")
		}
		if err := program.Close(); err != nil {
			t.Fatal(err)
		}
	}
	another, err := c.LoadFiles(map[string][]byte{
		"main.go":   []byte("package main;func main(){update()}"),
		"update.go": []byte(`package main; import "host";func update(){host.Add(1)}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	i, err := c.NewInterp(another)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := precompiled.RunInterp(i); err == nil {
		t.Fatal("wrong context")
	}
	if err := i.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.RunInterp(i); err == nil {
		t.Fatal("ran discarded guest")
	}
	check(84)
	exit, err := c.LoadFile("main.go", []byte(`package main;import "os";func main(){os.Exit(7)}`))
	if err != nil {
		t.Fatal(err)
	}
	i, err = c.NewInterp(exit)
	if err != nil {
		t.Fatal(err)
	}
	if status, err := c.RunInterp(i); status != 7 || err != nil {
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
