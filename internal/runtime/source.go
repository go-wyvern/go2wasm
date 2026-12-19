// Package runtime provides the source compiled into hosts and standalone Wasm modules
// that need linear memory. The compiler only links these helpers on demand.
package runtime

import _ "embed"

// Layout shared by the compiler and the embedded runtime. These offsets
// are internal diagnostics, not a versioned application ABI.
const (
	StaticBase  = heapStatic
	ShadowBytes = heapStack
	ShadowTop   = heapShadow
	Collections = heapCycles
	LiveBlocks  = heapLive
	Reclaimed   = heapFreed
)

//go:embed heap.go
var heap []byte

//go:embed slices.go
var slices []byte

// These private declarations become Wasm instructions, never host imports.
// Only the compiler's own runtime package may use them.
const intrinsics = `package runtime
func loadByte(p uint32) uint32
func storeByte(p, value uint32)
func load(p uint32) uint32
func store(p, value uint32)
func pages() uint32
func grow(n uint32) int32
func zero(p, n uint32)
func move(dst, src, n uint32)
func trap()
`

func Sources() map[string][]byte {
	return map[string][]byte{
		"heap.go":       heap,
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

// HostSources includes the table registry only in host builds.
func HostSources() map[string][]byte {
	files := ValueSources()
	files["registry.go"] = registry
	files["events.go"] = events
	files["eventintrinsics.go"] = []byte("package runtime\nfunc loadFloat(p uint32) float64\nfunc invokeEvent(index uint32)")
	return files
}

//go:embed events.go
var events []byte
