package codegen

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/wasm"
)

func TestLiteralRelocationOrder(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		p := &program{guest: true, module: &wasm.Module{Data: make([]byte, 64)}, literalGlobal: 3}
		e := emitter{program: p}
		want := emitter{program: p}
		emit := func(dst *emitter, target int) {
			dst.address(^8)
			dst.address(^target)
			dst.Code.Mem(wasm.I32Store, 2, 0)
		}
		e.metaRef(^8, ^16)
		emit(&want, 16)
		// An unrelated emitter may write to the same word between two
		// literal references. The last write must win on both paths.
		emit(&e, 24)
		emit(&want, 24)
		p.typeInit = append(p.typeInit, e.Code...)
		e.metaRef(^8, ^32)
		emit(&want, 32)
		if fallback {
			p.typeInit.Op(wasm.I32Const, 0, wasm.Drop)
			want.Code.Op(wasm.I32Const, 0, wasm.Drop)
		}
		p.compactMetadata()
		if fallback {
			if !bytes.Equal(p.typeInit, want.Code) || len(p.metadataTables) != 0 {
				t.Fatal("fallback lost or reordered an initializer")
			}
		} else if len(p.typeInit) != 0 || len(p.metadataTables) != 1 || p.metadataTables[0].count != 1 ||
			binary.LittleEndian.Uint32(p.module.Data[8:]) != 32 {
			t.Fatal("compacted initializer did not retain just the last relocation")
		}
	}
}

func TestHostStaticData(t *testing.T) {
	for _, fallback := range []bool{false, true} {
		p := &program{hostPath: "example.org/p", module: &wasm.Module{Data: make([]byte, 8192)}, literalGlobal: 0}
		e := emitter{program: p}
		e.metaRef(^8, ^16)
		e.address(^8)
		e.address(^32)
		e.Code.Mem(wasm.I32Store, 2, 0)
		if fallback {
			e.Code.Op(wasm.I32Const, 0, wasm.Drop)
		}
		p.typeInit = e.Code
		p.stringHeaders = []int{^64}
		const base = 0x10000
		p.finalizeStaticData(base)
		want := uint32(base + 32)
		if fallback {
			want = base + 16
			if !bytes.Equal(e.Code, p.typeInit) {
				t.Fatal("fallback lost the original code")
			}
		} else if len(p.typeInit) != 0 || len(p.metadataTables) != 0 {
			t.Fatal("absolute host pointers should need no runtime fixups")
		}
		if binary.LittleEndian.Uint32(p.module.Data[8:]) != want ||
			binary.LittleEndian.Uint32(p.module.Data[64:]) != uint32(base+64+p.layout.StringSize()) {
			t.Fatal("incorrect host data addresses")
		}
		p.packLiteralSegment()
		if len(p.packedLiterals) == 0 || len(p.packedLiterals) >= len(p.module.Data) {
			t.Fatal("host did not pack its literal segment")
		}
	}
}
