package go2wasm

import (
	"strconv"
	"strings"
	"testing"
)

// Restoring the literal image must precede package initialization, reflection,
// and GC. Reattaching the same module must relocate pointers and local type IDs
// for the new instance rather than retaining the prior instance's addresses.
func TestLinkPackedLiterals(t *testing.T) {
	text := strings.Repeat("\x00\xffλ\nbackward copies and literal bytes\x01", 300)
	for _, bits := range []int{32, 64} {
		t.Run(strconv.Itoa(bits), func(t *testing.T) {
			e := New()
			e.IntBits = bits
			host, err := e.CompileHost(files(`package host
import ("reflect"; "runtime")
var saved any
func Save(v any) { saved=v }
func Same(v any) bool { return reflect.TypeOf(saved)==reflect.TypeOf(v) }
func Read(v any) string { return reflect.ValueOf(v).MethodByName("Read").Call(nil)[0].String() }
func Collect() { runtime.GC() }
`))
			if err != nil {
				t.Fatal(err)
			}
			guest, err := New().CompileGuest(files(`package main
import "host"
const text = `+strconv.Quote(text)+`
type Item struct { Value int32 }
func (v Item) Read() string { if v.Value!=42 { panic("receiver") }; return text }
var initial = []byte(text)
func Check() uint32 {
    if string(initial)!=text || host.Read(Item{42})!=text { panic("literal image") }
    var sum uint32
    for _, b := range initial { sum=sum*33+uint32(b) }
    return sum
}
func Save() { host.Save(Item{42}) }
func Same() bool { return host.Same(Item{42}) }
`), host)
			if err != nil {
				t.Fatal(err)
			}
			var checksum uint32
			for _, b := range []byte(text) {
				checksum = checksum*33 + uint32(b)
			}
			h := openHost(t, host)
			for range 3 {
				g := loadGuest(t, h, guest)
				checkCall(t, g, "Check", uint64(checksum))
				checkCall(t, g, "Same", 0)
				if _, err := g.Call(t.Context(), "Save"); err != nil {
					t.Fatal(err)
				}
				checkCall(t, g, "Same", 1)
				if _, err := h.Call(t.Context(), "Collect"); err != nil {
					t.Fatal(err)
				}
				checkCall(t, g, "Check", uint64(checksum))
				if err := g.Close(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}
