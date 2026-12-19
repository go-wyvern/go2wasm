package wasm

import (
	"bytes"
	"math"
	"testing"
)

func TestSignedLEB128(t *testing.T) {
	for _, tc := range []struct {
		n    int64
		want []byte
	}{
		{-65, []byte{0xbf, 0x7f}},
		{-64, []byte{0x40}},
		{-1, []byte{0x7f}},
		{0, []byte{0}},
		{63, []byte{0x3f}},
		{64, []byte{0xc0, 0}},
		{math.MinInt32, []byte{0x80, 0x80, 0x80, 0x80, 0x78}},
		{math.MaxInt64, []byte{0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0}},
	} {
		var b Buf
		b.Int(tc.n)
		if !bytes.Equal(b, tc.want) {
			t.Errorf("Int(%d) = %x, want %x", tc.n, b, tc.want)
		}
	}
}

func TestLocalGroups(t *testing.T) {
	var b Buf
	b.locals([]byte{I32, I32, F64, I32, I32, I32})
	want := []byte{3, 2, I32, 1, F64, 3, I32}
	if !bytes.Equal(b, want) {
		t.Fatalf("got %x, want %x", b, want)
	}
}
