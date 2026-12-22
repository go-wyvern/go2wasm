// Package runtime provides the source compiled into hosts and standalone Wasm modules
// that need linear memory. The compiler only links these helpers on demand.
package runtime

import (
	"bytes"
	_ "embed"
	"strconv"
)

// Layout shared by the compiler and the embedded runtime. These offsets
// are internal diagnostics, not a versioned application ABI.
const (
	JSMarkBytes      = (1 << 20) / 8
	JSHandleTag      = 0x6a400000
	StaticRoots      = staticRoots
	ProfileBase      = profileBase
	ProfileRate      = profileRate
	ProfileBytes     = profileBytes
	TraceHead        = traceHead
	TraceFault       = 180
	TraceFaultModule = 184
	Forced           = heapForced
	StaticBase       = heapStatic
	ShadowBytes      = heapStack
	ShadowTop        = heapShadow
	ShadowCapacity   = shadowCapacity
	ShadowLimit      = shadowLimit
	HeapBase         = heapBase
	Collections      = heapCycles
	LiveBlocks       = heapLive
	Reclaimed        = heapFreed
)

// Reserved words in shared linear memory.
const (
	// Console is an optional pointer to a []byte in the host's static
	// GC roots. Older v4 hosts leave this reserved word zero.
	Console   = 240
	Pending   = pending // panic or Goexit crossing a call boundary
	TaskExit  = taskExit
	CarryExit = carryExit
)

// Expose fault codes to the emitter while keeping them private in the
// virtual runtime package imported by user programs.
const (
	Fault                = fault
	FaultName            = faultName
	FaultNil             = faultNil
	FaultBounds          = faultBounds
	FaultAssert          = faultAssert
	FaultDivide          = faultDivide
	FaultShift           = faultShift
	FaultNilFunc         = faultNilFunc
	FaultMakeChan        = faultMakeChan
	FaultSlice           = faultSlice
	FaultMakeSlice       = faultMakeSlice
	FaultMakeSliceCap    = faultMakeSliceCap
	FaultUnsafeSliceLen  = faultUnsafeSliceLen
	FaultUnsafeSliceNil  = faultUnsafeSliceNil
	FaultUnsafeStringLen = faultUnsafeStringLen
	FaultUnsafeStringNil = faultUnsafeStringNil
)

//go:embed fault.go
var faults []byte

//go:embed panic.go
var panics []byte

// PanicSources form the typed runtime package visible to user programs.
func PanicSources() map[string][]byte {
	return map[string][]byte{
		"runtime.go": []byte(`package runtime

import "unsafe"

const GOARCH = "wasm"
const GOOS = "js"
const Compiler = "go2wasm"

// One Wasm instance runs one cooperative scheduler.
func NumCPU() int { return 1 }
func GOMAXPROCS(n int) int { return 1 }
func KeepAlive(x any) {}
func memmove(dst, src unsafe.Pointer, n uintptr) {
	if n == 0 {
		return
	}
	copy(unsafe.Slice((*byte)(dst), n), unsafe.Slice((*byte)(src), n))
}
func Breakpoint()
func forceCollect()
func Gosched()`),
		"panic.go": panics,
		"fault.go": faults,
	}
}

//go:embed api.go
var api []byte

//go:embed bubble_api.go
var bubbleAPI []byte

//go:embed layout.go
var layout []byte

// PublicSources also includes diagnostics, needed only for an explicit import.
func PublicSources() map[string][]byte {
	files := PanicSources()
	files["api.go"] = api
	files["bubble_api.go"] = bubbleAPI
	files["layout.go"] = layout
	return files
}

//go:embed profile.go
var profile []byte

//go:embed heap.go
var heap []byte

//go:embed slices.go
var slices []byte

// These private declarations become Wasm instructions, never host imports.
// Only the compiler's own runtime package may use them.
const intrinsics = `package runtime
func markJS(ptr uint32)
func clearJS()
func sweepJS()
func traceGC(phase uint32)
func leadingZeros(n uint32) uint32
func loadByte(p uint32) uint32
func storeByte(p, value uint32)
func load64(p uint32) uint64
func store64(p uint32, v uint64)
func load(p uint32) uint32
func store(p, value uint32)
func pages() uint32
func grow(n uint32) int32
func zero(p, n uint32)
func move(dst, src, n uint32)
func trap()
`

//go:embed values.go
var valuesLayout []byte

func Sources() map[string][]byte {
	return map[string][]byte{
		"heap.go":       heap,
		"values.go":     valuesLayout,
		"profile.go":    profile,
		"layout.go":     layout,
		"fault.go":      faults,
		"slices.go":     slices,
		"intrinsics.go": []byte(intrinsics),
	}
}

//go:embed strings.go
var stringsFile []byte

//go:embed maps.go
var mapsFile []byte

// ValueSources adds string, map and interface comparison operations.
func ValueSources() map[string][]byte {
	files := Sources()
	files["strings.go"] = stringsFile
	files["maps.go"] = mapsFile
	return files
}

//go:embed registry.go
var registry []byte

// DefaultGroupSize is the original ABI v4 layout. Standalone modules
// always use its table, even with a wide linked-module compiler.
const DefaultGroupSize = 256

// HostSources supplies the chosen width explicitly. BuildRuntime compiles
// the embedded sources directly and does not evaluate Go build tags.
func HostSources(groupSize int) map[string][]byte {
	files := ValueSources()
	files["group.go"] = []byte("package runtime\nconst GroupSize = " + strconv.Itoa(groupSize))
	files["registry.go"] = registry
	files["events.go"] = events
	files["channels.go"] = channels
	files["eventintrinsics.go"] = []byte("package runtime\nfunc loadFloat(p uint32) float64\nfunc invokeEvent(index uint32)")
	return files
}

//go:embed events.go
var events []byte

//go:embed channels.go
var channels []byte

// WithIntBits supplies value headers for the requested Go integer width.
func WithIntBits(files map[string][]byte, bits int) map[string][]byte {
	if bits == 64 {
		files["values.go"] = bytes.ReplaceAll(valuesLayout, []byte("valueIntBytes = 4"), []byte("valueIntBytes = 8"))
		if src, ok := files["strings.go"]; ok {
			src = bytes.ReplaceAll(src, []byte("func stringNext(it uint32) (bool, uint32, uint32)"), []byte("func stringNext(it uint32) (bool, uint64, uint32)"))
			files["strings.go"] = bytes.ReplaceAll(src, []byte("return true, i, r"), []byte("return true, uint64(i), r"))
		}
	}
	return files
}
