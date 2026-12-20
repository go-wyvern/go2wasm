//go:build ignore

package sysrand

import (
	"crypto/internal/fips140"
	"runtime"
	"unsafe"
)

// Replaced by the synchronous go2wasm.random.fill service. The host must
// either fill the entire buffer or trap.
func hostRandom(ptr, size uint32) { panic("crypto/rand: missing host") }

func Read(b []byte) {
	fips140.RequirePortable()
	if len(b) != 0 {
		hostRandom(uint32(uintptr(unsafe.Pointer(unsafe.SliceData(b)))), uint32(len(b)))
		runtime.KeepAlive(b)
	}
}
