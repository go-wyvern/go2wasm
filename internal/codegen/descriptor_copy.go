package codegen

import (
	"encoding/binary"

	"github.com/go-wyvern/go2wasm/internal/wasm"
)

type descriptorCopy struct {
	destination, sourceDescriptor, sourceIndex, path, count int
}

// Keep only runs, even while emitting a descriptor. Large embedded method
// sets often occupy just a few consecutive ranges in the same host table.
func (p *program) addDescriptorCopy(destination, sourceDescriptor, sourceIndex, path, count int) {
	if n := len(p.descriptorCopies); n != 0 {
		last := &p.descriptorCopies[n-1]
		if last.sourceDescriptor == sourceDescriptor && last.sourceIndex+last.count == sourceIndex &&
			last.destination-16*last.count == destination && last.path == path {
			last.count += count
			return
		}
	}
	p.descriptorCopies = append(p.descriptorCopies, descriptorCopy{destination, sourceDescriptor, sourceIndex, path, count})
}

func (p *program) prepareDescriptorCopies() {
	runs := p.descriptorCopies
	if len(runs) == 0 {
		return
	}
	// Keep equal fields together for the literal compressor. Destination
	// deltas retain small strides even when two embedded method sets interleave.
	data := make([]byte, 20*len(runs))
	previous := uint32(0)
	for i, copy := range runs {
		destination := uint32(^copy.destination)
		columns := [...]uint32{destination - previous, uint32(copy.sourceDescriptor), uint32(copy.sourceIndex), uint32(copy.count), uint32(^copy.path)}
		for column, value := range columns {
			binary.LittleEndian.PutUint32(data[4*(column*len(runs)+i):], value)
		}
		previous = destination
	}
	e := emitter{program: p}
	p.descriptorCopyTable = e.literal(data)
}

func (e *emitter) emitDescriptorCopies() {
	if len(e.descriptorCopies) == 0 {
		return
	}
	cursor, end, destination := e.scratch(), e.scratch(), e.scratch()
	count, index, path := e.scratch(), e.scratch(), e.scratch()
	e.address(e.descriptorCopyTable)
	e.local(wasm.LocalTee, cursor)
	e.i32(4 * len(e.descriptorCopies))
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, end)
	e.Code.Op(wasm.GlobalGet)
	e.Code.Index(e.literalGlobal)
	e.local(wasm.LocalSet, destination)
	e.Code.Op(wasm.Loop, wasm.Empty)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 12*len(e.descriptorCopies))
	e.local(wasm.LocalSet, count)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 16*len(e.descriptorCopies))
	e.Code.Op(wasm.GlobalGet)
	e.Code.Index(e.literalGlobal)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, path)
	e.local(wasm.LocalGet, destination)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 0)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalTee, destination)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 4*len(e.descriptorCopies))
	e.i32(16)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalGet, cursor)
	e.Code.Mem(wasm.I32Load, 2, 8*len(e.descriptorCopies))
	e.i32(16)
	e.Code.Op(wasm.I32Mul, wasm.I32Add)
	e.local(wasm.LocalGet, count)
	e.i32(16)
	e.Code.Op(wasm.I32Mul)
	e.Code.Copy()
	e.i32(0)
	e.local(wasm.LocalSet, index)
	e.Code.Op(wasm.Loop, wasm.Empty)
	e.local(wasm.LocalGet, destination)
	e.local(wasm.LocalGet, index)
	e.i32(16)
	e.Code.Op(wasm.I32Mul, wasm.I32Add)
	e.local(wasm.LocalGet, path)
	e.Code.Mem(wasm.I32Store, 2, 12)
	e.local(wasm.LocalGet, index)
	e.i32(1)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalTee, index)
	e.local(wasm.LocalGet, count)
	e.Code.Op(wasm.I32LtU, wasm.BrIf, 0, wasm.End)
	e.local(wasm.LocalGet, cursor)
	e.i32(4)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalTee, cursor)
	e.local(wasm.LocalGet, end)
	e.Code.Op(wasm.I32LtU, wasm.BrIf, 0, wasm.End)
}
