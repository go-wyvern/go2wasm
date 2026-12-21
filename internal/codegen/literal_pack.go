package codegen

import (
	"encoding/binary"

	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// packLiterals encodes immutable bytes using literal runs and backward
// copies. This is an internal data-segment encoding, not a different Wasm
// format: the module restores its ordinary memory image before initialization.
// Literal commands encode 1..128 bytes. Short copies encode 4..130 bytes;
// command 255 uses explicit 32-bit length and distance for long copies.
func packLiterals(src []byte) []byte {
	if len(src) < 4 {
		return nil
	}
	positions := make([]int, 4<<16)
	for i := range positions {
		positions[i] = -1
	}
	hash := func(at int) int {
		return int((binary.LittleEndian.Uint32(src[at:]) * 2654435761) >> 16)
	}
	var out []byte
	flush := func(start, end int) {
		for start < end {
			n := min(128, end-start)
			out = append(out, byte(n-1))
			out = append(out, src[start:start+n]...)
			start += n
		}
	}
	anchor, at := 0, 0
	for at+4 <= len(src) {
		h := hash(at) * 4
		candidates := [4]int{positions[h], positions[h+1], positions[h+2], positions[h+3]}
		copy(positions[h+1:h+4], positions[h:h+3])
		positions[h] = at
		prev, n := -1, 0
		for _, candidate := range candidates {
			if candidate < 0 || binary.LittleEndian.Uint32(src[candidate:]) != binary.LittleEndian.Uint32(src[at:]) {
				continue
			}
			length := 4
			for length < min(1<<20, len(src)-at) && src[candidate+length] == src[at+length] {
				length++
			}
			if at-candidate > 65535 && length < 12 {
				continue
			}
			if length > n {
				prev, n = candidate, length
			}
		}
		if prev < 0 {
			at++
			continue
		}
		flush(anchor, at)
		distance := at - prev
		if distance > 65535 || n >= 260 {
			out = append(out, 255)
			out = binary.LittleEndian.AppendUint32(out, uint32(n))
			out = binary.LittleEndian.AppendUint32(out, uint32(distance))
		} else {
			n = min(n, 130)
			out = append(out, 128|byte(n-4), byte(distance), byte(distance>>8))
		}
		end := at + n
		at++
		// A distance-one match repeats one byte. Every interior four-byte
		// window has the same hash, so the final four windows completely
		// replace its history. Keep those plus the three boundary windows;
		// skipping earlier updates leaves the hash table exactly unchanged.
		if distance == 1 && n > 8 {
			at = end - 7
		}
		for ; at < end && at+4 <= len(src); at++ {
			h := hash(at) * 4
			copy(positions[h+1:h+4], positions[h:h+3])
			positions[h] = at
		}
		at, anchor = end, end
	}
	flush(anchor, len(src))
	return out
}

func (p *program) packLiteralSegment() {
	if !p.guest || len(p.module.Data) < 1024 {
		return
	}
	packed := packLiterals(p.module.Data)
	// Include the inline decoder and allocation/clearing code in the decision.
	if len(packed)+512 < len(p.module.Data) {
		p.packedLiterals = packed
	}
}

func (p *program) packedScratch() int {
	return (len(p.packedLiterals) + 7) &^ 7
}

// The compressed source occupies a temporary tail of the guest allocation.
// Clear it before Go initializers run, so compressed words cannot retain heap
// objects during a later conservative GC. The passive bytes remain reusable
// when the same module is attached again.
func (e *emitter) unpackLiteralSegment(end int) {
	src, limit, dst := e.scratch(), e.scratch(), e.scratch()
	token, length, from := e.scratch(), e.scratch(), e.scratch()
	e.address(end)
	e.local(wasm.LocalTee, src)
	e.i32(len(e.packedLiterals))
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, limit)
	e.Code.Op(wasm.GlobalGet)
	e.Code.Index(e.literalGlobal)
	e.local(wasm.LocalSet, dst)
	e.Code.Op(wasm.Loop, wasm.Empty)
	e.local(wasm.LocalGet, src)
	e.Code.Mem(wasm.I32Load8U, 0, 0)
	e.local(wasm.LocalSet, token)
	e.local(wasm.LocalGet, src)
	e.i32(1)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, src)
	e.local(wasm.LocalGet, token)
	e.i32(128)
	e.Code.Op(wasm.I32LtU, wasm.If, wasm.Empty)
	e.local(wasm.LocalGet, token)
	e.i32(1)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, length)
	e.local(wasm.LocalGet, dst)
	e.local(wasm.LocalGet, src)
	e.local(wasm.LocalGet, length)
	e.Code.Copy()
	e.local(wasm.LocalGet, src)
	e.local(wasm.LocalGet, length)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, src)
	e.local(wasm.LocalGet, dst)
	e.local(wasm.LocalGet, length)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, dst)
	e.Code.Op(wasm.Else)
	e.local(wasm.LocalGet, token)
	e.i32(255)
	e.Code.Op(wasm.I32Eq, wasm.If, wasm.Empty)
	e.local(wasm.LocalGet, src)
	e.Code.Mem(wasm.I32Load, 0, 0)
	e.local(wasm.LocalSet, length)
	e.local(wasm.LocalGet, dst)
	e.local(wasm.LocalGet, src)
	e.Code.Mem(wasm.I32Load, 0, 4)
	e.Code.Op(wasm.I32Sub)
	e.local(wasm.LocalSet, from)
	e.local(wasm.LocalGet, src)
	e.i32(8)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, src)
	e.Code.Op(wasm.Else)
	e.local(wasm.LocalGet, token)
	e.i32(127)
	e.Code.Op(wasm.I32And)
	e.i32(4)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, length)
	e.local(wasm.LocalGet, dst)
	e.local(wasm.LocalGet, src)
	e.Code.Mem(wasm.I32Load16U, 0, 0)
	e.Code.Op(wasm.I32Sub)
	e.local(wasm.LocalSet, from)
	e.local(wasm.LocalGet, src)
	e.i32(2)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, src)
	e.Code.Op(wasm.End)
	// Backward copies deliberately allow overlap, including a one-byte run.
	// memory.copy uses memmove semantics and cannot perform this expansion.
	e.Code.Op(wasm.Loop, wasm.Empty)
	e.local(wasm.LocalGet, dst)
	e.local(wasm.LocalGet, from)
	e.Code.Mem(wasm.I32Load8U, 0, 0)
	e.Code.Mem(wasm.I32Store8, 0, 0)
	e.local(wasm.LocalGet, dst)
	e.i32(1)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, dst)
	e.local(wasm.LocalGet, from)
	e.i32(1)
	e.Code.Op(wasm.I32Add)
	e.local(wasm.LocalSet, from)
	e.local(wasm.LocalGet, length)
	e.i32(1)
	e.Code.Op(wasm.I32Sub)
	e.local(wasm.LocalTee, length)
	e.Code.Op(wasm.BrIf, 0, wasm.End, wasm.End)
	e.local(wasm.LocalGet, src)
	e.local(wasm.LocalGet, limit)
	e.Code.Op(wasm.I32LtU, wasm.BrIf, 0, wasm.End)
	e.address(end)
	e.i32(0)
	e.i32(e.packedScratch())
	e.Code.Fill()
}
