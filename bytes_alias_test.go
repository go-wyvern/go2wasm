package go2wasm_test

import "testing"

func TestByteViewLifetimes(t *testing.T) {
	m := gcModule(t, `package probe

import "runtime"

func prefix(a, b []byte) bool {
	return len(a) >= len(b) && string(a[:len(b)]) == string(b)
}

func first(b []byte) byte { return b[0] }
func forward(b []byte) byte { return first(b) }
func capacity(b []byte) int { return cap(b) }
func mutate(b []byte) { b[0] = '!' }

var held []byte

func keep(b []byte) { held = b }
func save(s string) string {
	runtime.GC()
	return s
}

func Check() bool {
	s := "alpha"
	data := []byte(s)
	if !prefix(data, []byte("al")) || prefix(data, []byte("zz")) ||
		forward([]byte(s)) != 'a' || capacity([]byte(s)) < len(s) {
		return false
	}
	mutate([]byte(s))
	keep([]byte(s))
	held[0] = '?'
	saved := save(string(data[1:3]))
	data[1] = '!'
	runtime.GC()
	return s[0] == 'a' && held[0] == '?' && saved == "lp" &&
		string(data[2:]) == "pha" && string(data[:1]) != "z"
}
`)
	gcCheck(t, m, "Check", 1)
}
