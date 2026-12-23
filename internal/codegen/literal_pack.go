package codegen

import (
	"encoding/binary"
	"runtime"
	"unsafe"

	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// The compressor visits overlapping windows at almost every byte. Read by
// index so the self-hosted compiler doesn't allocate a subslice per window.
func literalWord(src []byte, i int) uint32 {
	// WebAssembly permits unaligned little-endian loads. Every caller
	// has already established that this four-byte window fits.
	if runtime.GOARCH == "wasm" {
		return *(*uint32)(unsafe.Pointer(&src[i]))
	}
	return uint32(src[i]) | uint32(src[i+1])<<8 | uint32(src[i+2])<<16 | uint32(src[i+3])<<24
}

// Positions are one-based so an empty bucket needs no initialization.
func insertLiteralPosition(positions []uint32, h, at int) {
	positions[h+3] = positions[h+2]
	positions[h+2] = positions[h+1]
	positions[h+1] = positions[h]
	positions[h] = uint32(at + 1)
}

func appendLiteralRun(out, src []byte, start, end int) []byte {
	for start < end {
		n := min(128, end-start)
		out = append(out, byte(n-1))
		out = append(out, src[start:start+n]...)
		start += n
	}
	return out
}

// packLiterals encodes immutable bytes using literal runs and backward
// copies. This is an internal data-segment encoding, not a different Wasm
// format: the module restores its ordinary memory image before initialization.
// Literal commands encode 1..128 bytes. Short copies encode 4..130 bytes;
// command 255 uses explicit 32-bit length and distance for long copies.
func packLiterals(src []byte) []byte {
	if len(src) < 4 {
		return nil
	}
	bits := uint(16)
	for bits > 8 && 1<<(bits-1) >= len(src) {
		bits--
	}
	// A Wasm32 data segment has 32-bit offsets even on wide hosts.
	positions := make([]uint32, 4<<bits)
	out := make([]byte, 0, len(src)/2)
	anchor, at := 0, 0
	for at+4 <= len(src) {
		word := literalWord(src, at)
		h := int((word*2654435761)>>(32-bits)) * 4
		prev, n := -1, 0
		limit := min(1<<20, len(src)-at)
		for i := 0; i < 4; i++ {
			candidate := int(positions[h+i]) - 1
			if candidate < 0 {
				break
			}
			if (n >= 4 && src[candidate+n] != src[at+n]) || literalWord(src, candidate) != word {
				continue
			}
			length := 4
			if runtime.GOARCH == "wasm" {
				for length+8 <= limit && *(*uint64)(unsafe.Pointer(&src[candidate+length])) == *(*uint64)(unsafe.Pointer(&src[at+length])) {
					length += 8
				}
			}
			for length < limit && src[candidate+length] == src[at+length] {
				length++
			}
			if at-candidate > 65535 && length < 12 {
				continue
			}
			if length > n {
				prev, n = candidate, length
				if n == limit {
					break
				}
			}
		}
		insertLiteralPosition(positions, h, at)
		if prev < 0 {
			at++
			continue
		}
		out = appendLiteralRun(out, src, anchor, at)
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
		// Interior windows of a match already occur in the dictionary.
		// Index the tail and the windows crossing into the next run.
		if n > 8 {
			at = end - 7
		}
		for ; at < end && at+4 <= len(src); at++ {
			h := int((literalWord(src, at)*2654435761)>>(32-bits)) * 4
			insertLiteralPosition(positions, h, at)
		}
		at, anchor = end, end
	}
	out = appendLiteralRun(out, src, anchor, len(src))
	return out
}

func (p *program) packLiteralSegment() {
	if p.hostPath == "" || len(p.module.Data) < 1024 {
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

// The compressed source occupies the tail of a guest allocation, or borrows
// the host's unused shadow stack and heap before the first Go initializer.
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
	// Large hosts contain many non-overlapping matches and zero runs.
	// Avoid a byte loop for those without inflating small guest decoders.
	if !e.guest {
		e.local(wasm.LocalGet, dst)
		e.local(wasm.LocalGet, from)
		e.Code.Op(wasm.I32Sub)
		e.local(wasm.LocalGet, length)
		e.Code.Op(wasm.I32GeU, wasm.If, wasm.Empty)
		e.local(wasm.LocalGet, dst)
		e.local(wasm.LocalGet, from)
		e.local(wasm.LocalGet, length)
		e.Code.Copy()
		e.Code.Op(wasm.Else)
		e.local(wasm.LocalGet, dst)
		e.local(wasm.LocalGet, from)
		e.Code.Op(wasm.I32Sub)
		e.i32(1)
		e.Code.Op(wasm.I32Eq, wasm.If, wasm.Empty)
		e.local(wasm.LocalGet, dst)
		e.local(wasm.LocalGet, from)
		e.Code.Mem(wasm.I32Load8U, 0, 0)
		e.local(wasm.LocalGet, length)
		e.Code.Fill()
		e.Code.Op(wasm.Else)
	}
	// Overlapping matches must copy forward, unlike memory.copy (memmove).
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
	e.Code.Op(wasm.BrIf, 0, wasm.End)
	if !e.guest {
		e.Code.Op(wasm.End, wasm.End)
		// The byte loop already advanced dst and left length at zero.
		e.local(wasm.LocalGet, dst)
		e.local(wasm.LocalGet, length)
		e.Code.Op(wasm.I32Add)
		e.local(wasm.LocalSet, dst)
	}
	e.Code.Op(wasm.End)
	e.local(wasm.LocalGet, src)
	e.local(wasm.LocalGet, limit)
	e.Code.Op(wasm.I32LtU, wasm.BrIf, 0, wasm.End)
	e.address(end)
	e.i32(0)
	e.i32(e.packedScratch())
	e.Code.Fill()
}
