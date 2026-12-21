package go2wasm_test

import (
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

func TestLinknameMemmove(t *testing.T) {
	const source = `package main
import "unsafe"
//go:linkname move runtime.memmove
func move(dst, src unsafe.Pointer, n uintptr)
func Check() bool {
	a := [6]byte{1, 2, 3, 4, 5, 6}
	move(unsafe.Pointer(&a[1]), unsafe.Pointer(&a[0]), 5)
	if a != [6]byte{1, 1, 2, 3, 4, 5} { return false }
	f := move
	f(unsafe.Pointer(&a[0]), unsafe.Pointer(&a[1]), 5)
	if a != [6]byte{1, 2, 3, 4, 5, 5} { return false }
	move(nil, nil, 0)
	move(unsafe.Pointer(&a[0]), nil, 0)
	move(nil, unsafe.Pointer(&a[0]), 0)
	move(unsafe.Pointer(&a[0]), unsafe.Pointer(&a[0]), uintptr(len(a)))
	return a == [6]byte{1, 2, 3, 4, 5, 5}
}`
	files := map[string][]byte{"main.go": []byte(source)}
	e := go2wasm.New()
	t.Run("standalone", func(t *testing.T) {
		module, err := e.CompileFiles(files)
		if err != nil {
			t.Fatal(err)
		}
		got, err := e.Call(t.Context(), module, "Check")
		if err != nil || len(got) != 1 || got[0] != 1 {
			t.Fatalf("Check = %v, %v", got, err)
		}
	})
	t.Run("linked", func(t *testing.T) {
		host, err := e.CompileHost(map[string][]byte{"host.go": []byte("package host; func Ready() bool { return true }")})
		if err != nil {
			t.Fatal(err)
		}
		guest, err := e.CompileGuest(files, host)
		if err != nil {
			t.Fatal(err)
		}
		h, err := e.NewHost(t.Context(), host)
		if err != nil {
			t.Fatal(err)
		}
		defer h.Close(t.Context())
		g, err := h.Load(t.Context(), guest)
		if err != nil {
			t.Fatal(err)
		}
		got, err := g.Call(t.Context(), "Check")
		if err != nil || len(got) != 1 || got[0] != 1 {
			t.Fatalf("Check = %v, %v", got, err)
		}
	})
	t.Run("signature", func(t *testing.T) {
		_, err := e.Compile("main.go", []byte(strings.ReplaceAll(source, "uintptr", "uint32")))
		if err == nil || !strings.Contains(err.Error(), "incompatible signature") {
			t.Fatalf("unexpected error %v", err)
		}
	})
}
