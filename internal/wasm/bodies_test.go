package wasm

import (
	"bytes"
	"testing"
)

func TestShareBodies(t *testing.T) {
	// Identical instructions can still have different signatures and locals.
	body := append(Buf(bytes.Repeat([]byte{0x01}, 32)), LocalGet, 0, End)
	f := Function{Params: []byte{I32}, Results: []byte{I32}, Code: body}
	m := Module{Imports: make([]Function, 129), Functions: []Function{f, f, f, f}, Declared: []int{129, 130}}
	m.Functions[1].Export = "another"
	m.Functions[2].Locals = []byte{I64}
	m.Functions[3].Params = []byte{I64}
	m.Functions[3].Results = []byte{I64}
	ShareBodies(&m)
	if len(m.Functions) != 4 || m.Declared[0] != 129 || m.Declared[1] != 130 || m.Functions[1].Export != "another" ||
		!bytes.Equal(m.Functions[1].Code, []byte{LocalGet, 0, Call, 0x81, 1, End}) {
		t.Fatal("invalid forwarding function")
	}
	for _, i := range []int{0, 2, 3} {
		if !bytes.Equal(m.Functions[i].Code, body) {
			t.Fatalf("changed function %d", i)
		}
	}
}
