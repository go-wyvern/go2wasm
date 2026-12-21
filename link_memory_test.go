package go2wasm

import (
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

func TestLinkMemoryLimit(t *testing.T) {
	const source = `package host
import "unsafe"
func Read(p uintptr) byte { return *(*byte)(unsafe.Pointer(p)) }
`
	for _, pages := range []int{0, wasm.MaxMemoryPages} {
		e := New()
		e.MaxMemoryPages = pages
		host, err := e.CompileHost(files(source))
		if err != nil {
			t.Fatal(err)
		}
		contract, err := linker.Read(host, linker.Host)
		if err != nil || contract.MaxMemoryPages != pages {
			t.Fatalf("memory contract: %+v, %v", contract, err)
		}
		guest, err := New().CompileGuest(files(`package main
import ("host"; "unsafe")
func Poke(p uintptr) byte { *(*byte)(unsafe.Pointer(p)) = 42; return host.Read(p) }
`), host)
		if err != nil {
			t.Fatal(err)
		}
		h := openHost(t, host)
		g := loadGuest(t, h, guest)
		memory := h.mod.Memory()
		// Grow only virtual pages, then touch one byte beyond the legacy cap.
		// The guest must import the host's actual maximum to attach at all.
		const beyondLegacy = wasm.LinkedMemoryPages + 1
		current, _ := memory.Grow(0)
		_, grew := memory.Grow(beyondLegacy - current)
		if grew != (pages != 0) {
			t.Fatalf("pages=%d: growth beyond 256 MiB = %v", pages, grew)
		}
		if grew {
			checkCall(t, g, "Poke", 42, wasm.LinkedMemoryPages*wasm.PageSize)
		}
	}
	for _, pages := range []int{-1, wasm.MaxMemoryPages + 1} {
		e := New()
		e.MaxMemoryPages = pages
		if _, err := e.CompileHost(files(source)); err == nil || !strings.Contains(err.Error(), "maximum memory pages") {
			t.Fatalf("invalid limit %d: %v", pages, err)
		}
	}
}
