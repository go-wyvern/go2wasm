package runtime

import "math/bits"

func load64(p uint32) uint64     { return uint64(load(p)) | uint64(load(p+4))<<32 }
func store64(p uint32, v uint64) { store(p, uint32(v)); store(p+4, uint32(v>>32)) }

func leadingZeros(n uint32) uint32 { return uint32(bits.LeadingZeros32(n)) }

// Native tests provide these hooks. When compiling heap.go to Wasm, the
// frontend supplies intrinsic function declarations instead of this file.
var (
	markJS      = func(uint32) {}
	clearJS     = func() {}
	sweepJS     = func() {}
	traceGC     = func(uint32) {}
	loadByte    func(uint32) uint32
	storeByte   func(uint32, uint32)
	loadFloat   func(uint32) float64
	invokeEvent func(uint32)
	load        func(uint32) uint32
	store       func(uint32, uint32)
	pages       func() uint32
	grow        func(uint32) int32
	move        func(uint32, uint32, uint32)
	zero        func(uint32, uint32)
	trap        func()
)
