package runtime

import (
	"runtime"
	"unsafe"
)

// AllowBurst gives a short allocation-intensive pass up to one quarter of
// the module's memory to finish before tracing its temporary graph. It does
// not reserve pages. Failed memory.grow still triggers the usual collection.
// Only the self-hosted runtime has the reserved words from layout.go.
func AllowBurst(pages uint32) {
	if runtime.Compiler != "go2wasm" {
		return
	}
	word := func(off uintptr) *uint32 { return (*uint32)(unsafe.Pointer(off)) }
	left := word(heapBudget)
	limit := uint64(*word(heapLimit)) | uint64(*word(heapLimit + 4))<<32
	*left = burstBudget(*word(heapAllocated), *left, *word(heapGCPercent), limit, pages*(heapPage/4))
}
