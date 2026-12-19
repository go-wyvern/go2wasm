package runtime

// Native tests provide these hooks. When compiling heap.go to Wasm, the
// frontend supplies intrinsic function declarations instead of this file.
var (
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
