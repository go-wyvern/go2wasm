package runtime

import (
	"runtime"
	"unsafe"
)

// AllowBurst gives a short allocation-intensive pass up to three quarters of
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
	used := *word(heapAllocated)
	next := burstBudget(used, *left, *word(heapGCPercent), limit, pages*(heapPage/4*3))
	if next > *left {
		if !extended || epoch != *word(heapCycles) {
			epoch = *word(heapCycles)
			goal = used + *left
			extended = true
		}
		*left = next
	}
}

var extended bool
var epoch, goal uint32

// EndBurst returns to the original allocation goal when control passes
// from a compiler to the newly loaded application.
func EndBurst() {
	if runtime.Compiler != "go2wasm" || !extended {
		return
	}
	extended = false
	word := func(off uintptr) *uint32 { return (*uint32)(unsafe.Pointer(off)) }
	left := word(heapBudget)
	limit := uint64(*word(heapLimit)) | uint64(*word(heapLimit + 4))<<32
	if epoch == *word(heapCycles) && *word(heapGCPercent) == 100 && limit == 1<<63-1 {
		used := *word(heapAllocated)
		if used >= goal {
			*left = 0
		} else if goal-used < *left {
			*left = goal - used
		}
	}
}
