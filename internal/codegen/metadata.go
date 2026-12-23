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

// pc is the byte position between two initializer instructions.
type metadataRef struct{ pc, offset, target int }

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

// All absolute pointers must be finalized before compressing a host. Resolve
// the original static data first, then replay the initializer's stores in order.
func (p *program) finalizeStaticData(base int) {
	e := emitter{program: p}
	for _, ref := range p.staticRefs {
		e.metaWord(ref.off, base+(^ref.target))
	}
	for _, off := range p.stringHeaders {
		e.metaWord(off, base+(^off)+p.layout.StringSize())
	}
	if p.hostPath != "" && len(p.typeInit) != 0 {
		p.compactStores(base)
	}
}

func (p *program) compactMetadata() {
	if !p.guest || len(p.typeInit) == 0 && len(p.metadataRefs) == 0 {
		return
	}
	p.compactStores(0)
	if len(p.typeInit) != 0 && len(p.metadataRefs) != 0 {
		// An unrecognized expression requires the original initializer.
		// Restore the deferred stores at their exact positions.
		e := emitter{program: p}
		start := 0
		for _, ref := range p.metadataRefs {
			e.Code = append(e.Code, p.typeInit[start:ref.pc]...)
			e.address(^ref.offset)
			e.address(^ref.target)
			e.Code.Mem(wasm.I32Store, 2, 0)
			start = ref.pc
		}
		p.typeInit = append(e.Code, p.typeInit[start:]...)
	}
	p.metadataRefs = nil
}

func (p *program) compactStores(literalBase int) {
	code := p.typeInit
	// Initializers generated here only need a handful of operands. An
	// unfamiliar expression can always run in its original Wasm form.
	var stack [8]metadataValue
	depth := 0
	type write struct {
		offset, size int
		value        metadataValue
	}
	// The number of deferred references is exact. Fill their slots in
	// place instead of copying a wide expression record per pointer.
	writes := make([]write, 0, len(p.metadataRefs)+len(code)/12)
	stride := 4
	next := 0
	for at := 0; ; {
		for next < len(p.metadataRefs) && p.metadataRefs[next].pc == at {
			ref := &p.metadataRefs[next]
			if ref.offset%4 != 0 {
				stride = 1
			}
			if len(writes) == cap(writes) {
				writes = slices.Grow(writes, len(p.metadataRefs)-next)
			}
			writes = writes[:len(writes)+1]
			w := &writes[len(writes)-1]
			w.offset, w.size = ref.offset, 4
			w.value.base, w.value.bits = p.literalGlobal+1, uint64(ref.target)
			next++
		}
		if at == len(code) {
			break
		}
		if depth == len(stack) {
			return
		}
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
			stack[depth] = metadataValue{bits: bits, wide: op == wasm.I64Const}
			depth++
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
			stack[depth] = metadataValue{bits: bits, wide: n == 8}
			depth++
		case wasm.GlobalGet:
			index, ok := metadataIndex(code, &at)
			if !ok || index != p.literalGlobal && index != tableBase && index != dataBase {
				return
			}
			stack[depth] = metadataValue{base: index + 1}
			depth++
		case wasm.I64ExtendI32U:
			if depth == 0 || stack[depth-1].wide {
				return
			}
			stack[depth-1].wide = true
		case wasm.I32Add, wasm.I32Or, wasm.I64Xor:
			if depth < 2 {
				return
			}
			depth--
			a, b := stack[depth-1], stack[depth]
			if a.wide != b.wide || a.base != 0 && b.base != 0 {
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
			stack[depth-1] = a
		case wasm.I32Store, wasm.I64Store, wasm.F32Store, wasm.F64Store:
			_, ok := metadataIndex(code, &at) // alignment
			if !ok {
				return
			}
			offset, ok := metadataIndex(code, &at)
			if !ok {
				return
			}
			if depth < 2 {
				return
			}
			depth -= 2
			addr, value := stack[depth], stack[depth+1]
			if addr.base != p.literalGlobal+1 || addr.wide || addr.mask != 0 || addr.xor {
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
			if offset%4 != 0 {
				stride = 1
			}
			if !p.guest && value.base != 0 {
				if value.base != p.literalGlobal+1 || value.wide {
					return
				}
				value.bits = uint64(uint32(literalBase)+uint32(value.bits)) | value.mask
				value.base = 0
			}
			writes = append(writes, write{offset, n, value})
		default:
			return
		}
	}
	if depth != 0 || next != len(p.metadataRefs) {
		return
	}
	if !p.guest {
		// Every value is absolute. No runtime relocation tables are needed.
		for _, w := range writes {
			if w.size == 8 {
				binary.LittleEndian.PutUint64(p.module.Data[w.offset:], w.value.bits)
			} else {
				binary.LittleEndian.PutUint32(p.module.Data[w.offset:], uint32(w.value.bits))
			}
		}
		p.typeInit = nil
		return
	}
	// Track the last relocation by index. Sort offsets only, avoiding
	// copies of large expression records during the sort.
	// Use a direct index for dense metadata and retain a sparse
	// fallback when the literal segment is dominated by unrelated data.
	var dense []uint32
	var fixups map[int]int
	if len(p.module.Data)/stride <= 8*len(writes) {
		dense = make([]uint32, len(p.module.Data)/stride)
	} else {
		fixups = make(map[int]int, len(writes))
	}
	for i := range writes {
		w := &writes[i]
		// Repeated stores to a type's descriptor pointer are common when it
		// gains an interface method set. Preserve the last store exactly.
		// When all stores are word aligned, only word boundaries can hold
		// the start of a previously written relocation.
		for off := max(0, w.offset-8+stride); off < w.offset+w.size; off += stride {
			if dense != nil {
				slot := off / stride
				if index := dense[slot]; index != 0 && off+writes[index-1].size > w.offset {
					dense[slot] = 0
				}
				continue
			}
			j, ok := fixups[off]
			if !ok {
				continue
			}
			n := writes[j].size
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
			if dense != nil {
				dense[w.offset/stride] = uint32(i + 1)
			} else {
				fixups[w.offset] = i
			}
		}
	}
	p.typeInit = nil
	// Adjacent offsets usually share one relocation expression. Keep the
	// current group handy and write offsets directly in their table format.
	type group struct {
		kind metadataValue
		data []byte
	}
	var order []*group
	groups := make(map[metadataValue]*group)
	var current *group
	record := func(off, index int) {
		kind := writes[index].value
		kind.bits = 0
		if current == nil || current.kind != kind {
			current = groups[kind]
			if current == nil {
				current = &group{kind: kind}
				groups[kind] = current
				order = append(order, current)
			}
		}
		current.data = binary.LittleEndian.AppendUint32(current.data, uint32(off))
	}
	if dense != nil {
		for slot, index := range dense {
			if index != 0 {
				record(slot*stride, int(index-1))
			}
		}
	} else {
		ordered := make([]int, 0, len(fixups))
		for off := range fixups {
			ordered = append(ordered, off)
		}
		slices.Sort(ordered)
		for _, off := range ordered {
			record(off, fixups[off])
		}
	}
	e := emitter{program: p}
	for _, g := range order {
		p.metadataTables = append(p.metadataTables, metadataTable{g.kind, e.literal(g.data), len(g.data) / 4})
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
