package codegen

import (
	"encoding/binary"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// A type initializer consists mostly of constant stores into the literal
// segment. Bake those stores into the segment and retain only relocations for
// the loader-selected literal and callback bases. Unknown instructions leave
// the initializer untouched; this pass never approximates a runtime value.
type metadataValue struct {
	bits, mask uint64
	base       int // global index + 1; zero denotes a constant
	wide       bool
	xor        bool
}

type metadataFixup struct {
	offset int
	value  metadataValue
}

type metadataTable struct {
	value         metadataValue
	offset, count int
}

func metadataSigned(code []byte, at *int) (uint64, bool) {
	var value uint64
	for shift := uint(0); shift < 70; shift += 7 {
		if *at >= len(code) {
			return 0, false
		}
		b := code[*at]
		*at++
		value |= uint64(b&127) << shift
		if b&128 == 0 {
			if shift < 57 && b&64 != 0 {
				value |= ^uint64(0) << (shift + 7)
			}
			return value, true
		}
	}
	return 0, false
}

func metadataIndex(code []byte, at *int) (int, bool) {
	x, n := binary.Uvarint(code[*at:])
	if n <= 0 || n > 5 || x > 1<<32-1 {
		return 0, false
	}
	*at += n
	return int(x), true
}

func (p *program) compactMetadata() {
	if !p.guest || len(p.typeInit) == 0 {
		return
	}
	code := p.typeInit
	var stack []metadataValue
	type write struct {
		offset, size int
		value        metadataValue
	}
	var writes []write
	pop := func() (metadataValue, bool) {
		if len(stack) == 0 {
			return metadataValue{}, false
		}
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		return v, true
	}
	for at := 0; at < len(code); {
		op := code[at]
		at++
		switch op {
		case wasm.I32Const, wasm.I64Const:
			bits, ok := metadataSigned(code, &at)
			if !ok {
				return
			}
			if op == wasm.I32Const {
				bits = uint64(uint32(bits))
			}
			stack = append(stack, metadataValue{bits: bits, wide: op == wasm.I64Const})
		case wasm.F32Const, wasm.F64Const:
			n := 4
			if op == wasm.F64Const {
				n = 8
			}
			if at+n > len(code) {
				return
			}
			bits := uint64(binary.LittleEndian.Uint32(code[at:]))
			if n == 8 {
				bits = binary.LittleEndian.Uint64(code[at:])
			}
			at += n
			stack = append(stack, metadataValue{bits: bits, wide: n == 8})
		case wasm.GlobalGet:
			index, ok := metadataIndex(code, &at)
			if !ok || index != p.literalGlobal && index != tableBase && index != dataBase {
				return
			}
			stack = append(stack, metadataValue{base: index + 1})
		case wasm.I64ExtendI32U:
			v, ok := pop()
			if !ok || v.wide {
				return
			}
			v.wide = true
			stack = append(stack, v)
		case wasm.I32Add, wasm.I32Or, wasm.I64Xor:
			b, ok := pop()
			if !ok {
				return
			}
			a, ok := pop()
			if !ok || a.wide != b.wide || a.base != 0 && b.base != 0 {
				return
			}
			if b.base != 0 {
				a, b = b, a
			}
			switch op {
			case wasm.I32Add:
				if a.wide || a.mask != 0 || a.xor {
					return
				}
				a.bits = uint64(uint32(a.bits + b.bits))
			case wasm.I32Or:
				if a.wide || a.xor {
					return
				}
				if a.base == 0 {
					a.bits |= b.bits
				} else {
					a.mask |= b.bits
				}
			case wasm.I64Xor:
				if !a.wide || a.mask != 0 || a.base != 0 && a.bits != 0 && !a.xor {
					return
				}
				a.bits ^= b.bits
				a.xor = a.base != 0
			}
			stack = append(stack, a)
		case wasm.I32Store, wasm.I64Store, wasm.F32Store, wasm.F64Store:
			_, ok := metadataIndex(code, &at) // alignment
			if !ok {
				return
			}
			offset, ok := metadataIndex(code, &at)
			if !ok {
				return
			}
			value, ok := pop()
			if !ok {
				return
			}
			addr, ok := pop()
			if !ok || addr.base != p.literalGlobal+1 || addr.wide || addr.mask != 0 || addr.xor {
				return
			}
			n := 4
			if op == wasm.I64Store || op == wasm.F64Store {
				n = 8
			}
			offset += int(addr.bits)
			if offset < 0 || offset > len(p.module.Data)-n || value.wide != (n == 8) {
				return
			}
			writes = append(writes, write{offset, n, value})
		default:
			return
		}
	}
	if len(stack) != 0 {
		return
	}
	fixups := make(map[int]metadataValue)
	for _, w := range writes {
		// Repeated stores to a type's descriptor pointer are common when it
		// gains an interface method set. Preserve the last store exactly.
		for off := max(0, w.offset-7); off < w.offset+w.size; off++ {
			v, ok := fixups[off]
			if !ok {
				continue
			}
			n := 4
			if v.wide {
				n = 8
			}
			if off < w.offset+w.size && w.offset < off+n {
				delete(fixups, off)
			}
		}
		if w.size == 8 {
			binary.LittleEndian.PutUint64(p.module.Data[w.offset:], w.value.bits)
		} else {
			binary.LittleEndian.PutUint32(p.module.Data[w.offset:], uint32(w.value.bits))
		}
		if w.value.base != 0 {
			fixups[w.offset] = w.value
		}
	}
	p.typeInit = nil
	var ordered []metadataFixup
	for off, value := range fixups {
		ordered = append(ordered, metadataFixup{off, value})
	}
	slices.SortFunc(ordered, func(a, b metadataFixup) int { return a.offset - b.offset })
	groups := make(map[metadataValue][]int)
	var order []metadataValue
	for _, fix := range ordered {
		kind := fix.value
		kind.bits = 0
		if _, ok := groups[kind]; !ok {
			order = append(order, kind)
		}
		groups[kind] = append(groups[kind], fix.offset)
	}
	e := emitter{program: p}
	for _, kind := range order {
		offsets := groups[kind]
		data := make([]byte, 4*len(offsets))
		for i, off := range offsets {
			binary.LittleEndian.PutUint32(data[4*i:], uint32(off))
		}
		p.metadataTables = append(p.metadataTables, metadataTable{kind, e.literal(data), len(offsets)})
	}
}

// emitMetadataFixups uses one loop per relocation expression. The table stores
// offsets, not pointers, so it can be reused when a guest is detached/reloaded.
func (e *emitter) emitMetadataFixups() {
	for _, table := range e.metadataTables {
		kind := table.value
		cursor, end, addr := e.scratch(), e.scratch(), e.scratch()
		e.address(table.offset)
		e.local(wasm.LocalTee, cursor)
		e.i32(4 * table.count)
		e.Code.Op(wasm.I32Add)
		e.local(wasm.LocalSet, end)
		e.Code.Op(wasm.Loop, wasm.Empty)
		e.local(wasm.LocalGet, cursor)
		e.Code.Mem(wasm.I32Load, 2, 0)
		e.Code.Op(wasm.GlobalGet)
		e.Code.Index(e.literalGlobal)
		e.Code.Op(wasm.I32Add)
		e.local(wasm.LocalTee, addr)
		e.local(wasm.LocalGet, addr)
		load, store, align := byte(wasm.I32Load), byte(wasm.I32Store), 2
		operation := byte(wasm.I32Add)
		if kind.wide {
			load, store, align = wasm.I64Load, wasm.I64Store, 3
			operation = wasm.I64Add
			if kind.xor {
				operation = wasm.I64Xor
			}
		}
		e.Code.Mem(load, align, 0)
		e.Code.Op(wasm.GlobalGet)
		e.Code.Index(kind.base - 1)
		if kind.wide {
			e.Code.Op(wasm.I64ExtendI32U)
		}
		e.Code.Op(operation)
		if kind.mask != 0 {
			e.integer(wasm.I32, int64(kind.mask))
			e.Code.Op(wasm.I32Or)
		}
		e.Code.Mem(store, align, 0)
		e.local(wasm.LocalGet, cursor)
		e.i32(4)
		e.Code.Op(wasm.I32Add)
		e.local(wasm.LocalTee, cursor)
		e.local(wasm.LocalGet, end)
		e.Code.Op(wasm.I32LtU, wasm.BrIf, 0, wasm.End)
	}
}
