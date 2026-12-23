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

func TestDescriptorCopyBoundaries(t *testing.T) {
	p := new(program)
	p.addDescriptorCopy(-16, 100, 2, -8, 1)
	p.addDescriptorCopy(-32, 100, 3, -8, 1)
	p.addDescriptorCopy(-48, 100, 4, -16, 1)
	p.addDescriptorCopy(-64, 200, 5, -16, 1)
	p.addDescriptorCopy(-80, 200, 7, -16, 1)
	p.addDescriptorCopy(-112, 200, 8, -16, 3)
	p.addDescriptorCopy(-160, 200, 11, -16, 2)
	want := []descriptorCopy{
		{-16, 100, 2, -8, 2},
		{-48, 100, 4, -16, 1},
		{-64, 200, 5, -16, 1},
		{-80, 200, 7, -16, 1},
		{-112, 200, 8, -16, 5},
	}
	if len(p.descriptorCopies) != len(want) {
		t.Fatalf("copies %v", p.descriptorCopies)
	}
	for i, c := range want {
		if p.descriptorCopies[i] != c {
			t.Fatalf("copy %d: got %+v, want %+v", i, p.descriptorCopies[i], c)
		}
	}
}

func TestRelocationGroupsPreserveOrder(t *testing.T) {
	p := &program{guest: true, module: &wasm.Module{Globals: 3, Data: make([]byte, 64)}}
	e := emitter{program: p}
	e.literal(nil)
	e.metaRef(^8, ^16)
	e.address(^12)
	e.Code.Op(wasm.GlobalGet)
	e.Code.Index(tableBase)
	e.Code.Mem(wasm.I32Store, 2, 0)
	p.typeInit = e.Code
	e.metaRef(^16, ^32)
	p.compactMetadata()
	if len(p.typeInit) != 0 || len(p.metadataTables) != 2 {
		t.Fatalf("unexpected metadata tables: %+v", p.metadataTables)
	}
	a, b := p.metadataTables[0], p.metadataTables[1]
	data := p.module.Data
	if a.value.base != p.literalGlobal+1 || b.value.base != tableBase+1 || a.count != 2 || b.count != 1 ||
		binary.LittleEndian.Uint32(data[^a.offset:]) != 8 || binary.LittleEndian.Uint32(data[(^a.offset)+4:]) != 16 ||
		binary.LittleEndian.Uint32(data[^b.offset:]) != 12 {
		t.Fatalf("wrong or reordered relocation groups: %+v", p.metadataTables)
	}
}

func TestBodyBufferReuse(t *testing.T) {
	e := &emitter{}
	for _, id := range []int{0, 5, 18, 61} {
		e.roots.add(id)
	}
	e.roots.remove(5)
	e.roots.remove(100)
	e.roots.compact()
	if e.roots.bytes != 12 || e.roots.has(5) || e.roots.offset(0) != 0 || e.roots.offset(18) != 4 || e.roots.offset(61) != 8 {
		t.Fatalf("compacted roots: %+v", e.roots)
	}
	e.live = append(e.live, savedLocal{id: 1})
	e.faultExits = append(e.faultExits, 2)
	next := emitter{bodyBuffers: e.releaseBuffers()}
	next.roots.add(62)
	if next.roots.bytes != 4 || next.roots.has(61) || next.roots.has(0) || next.roots.offset(62) != 0 || len(next.live) != 0 || len(next.faultExits) != 0 {
		t.Fatalf("stale body state: %+v", next.bodyBuffers)
	}
}

func TestLiteralKeySeparation(t *testing.T) {
	for _, first := range []bool{false, true} {
		e := emitter{program: &program{module: &wasm.Module{}}}
		if first {
			e.stringLiteral("abc")
		}
		data := make([]byte, e.layout.StringSize()+3)
		binary.LittleEndian.PutUint32(data[e.layout.LenOffset():], 3)
		copy(data[e.layout.StringSize():], "abc")
		raw := e.literal(data)
		e.stringLiteral("abc")
		e.stringLiteral("abc")
		if len(e.stringHeaders) != 1 || e.stringHeaders[0] == raw || e.literal(data) != raw || e.module.Globals != 1 {
			t.Fatalf("raw offset %d, headers %v, globals %d", raw, e.stringHeaders, e.module.Globals)
		}
	}
}
