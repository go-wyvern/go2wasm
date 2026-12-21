//go:build ignore

// Package debug exposes the current module's Wasm runtime diagnostics.
package debug

import (
	"os"
	"runtime"
	"time"
	"unsafe"
)

// These offsets are in the reserved prefix, shared by linked modules.
// See internal/runtime/layout.go. No goroutine can yield during a change.
func gcBudget() *uint32 { return (*uint32)(unsafe.Pointer(uintptr(96))) }

func SetGCPercent(percent int) int {
	p := (*int32)(unsafe.Pointer(uintptr(204)))
	old := int(*p)
	setting := int32(percent)
	if setting < 0 {
		setting = -1
	}
	*p = setting
	if setting < 0 && *(*int64)(unsafe.Pointer(uintptr(208))) >= 1<<30 {
		*gcBudget() = 1 << 30
	} else if old != int(setting) {
		// Use the next allocation as a safe point for recalculating the budget.
		*gcBudget() = 0
	}
	return old
}

func SetMemoryLimit(limit int64) int64 {
	p := (*int64)(unsafe.Pointer(uintptr(208)))
	old := *p
	if limit >= 0 && old != limit {
		*p = limit
		*gcBudget() = 0
	}
	return old
}

// SetMaxStack limits the shadow stack. The Wasm engine independently
// bounds its own call stack. The reserved shadow region cannot grow.
func SetMaxStack(bytes int) int {
	p := (*int32)(unsafe.Pointer(uintptr(216)))
	old := int(*p)
	capacity := int(*(*uint32)(unsafe.Pointer(uintptr(60))))
	if capacity == 0 {
		capacity = 256 << 10
	}
	if bytes > capacity {
		bytes = capacity
	}
	if bytes < 0 {
		bytes = 0
	}
	*p = int32(bytes)
	return old
}

func FreeOSMemory() { runtime.GC() }

type GCStats struct {
	LastGC         time.Time
	NumGC          int64
	PauseTotal     time.Duration
	Pause          []time.Duration
	PauseEnd       []time.Time
	PauseQuantiles []time.Duration
}

// The cooperative clock is stationary during a collection. Do not
// synthesize wall-clock pause samples from the host.
func ReadGCStats(stats *GCStats) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	stats.NumGC = int64(m.NumGC)
	stats.LastGC = time.Unix(0, int64(m.LastGC))
	stats.PauseTotal = time.Duration(m.PauseTotalNs)
	stats.Pause = stats.Pause[:0]
	stats.PauseEnd = stats.PauseEnd[:0]
	clear(stats.PauseQuantiles)
}

func Stack() []byte {
	for n := 1024; ; n *= 2 {
		buf := make([]byte, n)
		if used := runtime.Stack(buf, false); used < len(buf) {
			return buf[:used]
		}
	}
}

func PrintStack() { os.Stderr.Write(Stack()) }
