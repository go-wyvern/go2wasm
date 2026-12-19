//go:build ignore

// The cooperative scheduler switches tasks only at explicit suspension
// points. None of these operations suspends. They are atomic within a
// single go2wasm runtime, not across threads sharing a WebAssembly.Memory.
package atomic

import "unsafe"

func LoadInt32(p *int32) int32                     { return *p }
func LoadUint32(p *uint32) uint32                  { return *p }
func LoadInt64(p *int64) int64                     { return *p }
func LoadUint64(p *uint64) uint64                  { return *p }
func LoadUintptr(p *uintptr) uintptr               { return *p }
func LoadPointer(p *unsafe.Pointer) unsafe.Pointer { return *p }

func StoreInt32(p *int32, v int32)                     { *p = v }
func StoreUint32(p *uint32, v uint32)                  { *p = v }
func StoreInt64(p *int64, v int64)                     { *p = v }
func StoreUint64(p *uint64, v uint64)                  { *p = v }
func StoreUintptr(p *uintptr, v uintptr)               { *p = v }
func StorePointer(p *unsafe.Pointer, v unsafe.Pointer) { *p = v }

func swap[T any](p *T, v T) T {
	old := *p
	*p = v
	return old
}

func SwapInt32(p *int32, v int32) int32                              { return swap(p, v) }
func SwapUint32(p *uint32, v uint32) uint32                          { return swap(p, v) }
func SwapInt64(p *int64, v int64) int64                              { return swap(p, v) }
func SwapUint64(p *uint64, v uint64) uint64                          { return swap(p, v) }
func SwapUintptr(p *uintptr, v uintptr) uintptr                      { return swap(p, v) }
func SwapPointer(p *unsafe.Pointer, v unsafe.Pointer) unsafe.Pointer { return swap(p, v) }

func cas[T comparable](p *T, old, new T) bool {
	if *p != old {
		return false
	}
	*p = new
	return true
}

func CompareAndSwapInt32(p *int32, old, new int32) bool                     { return cas(p, old, new) }
func CompareAndSwapUint32(p *uint32, old, new uint32) bool                  { return cas(p, old, new) }
func CompareAndSwapInt64(p *int64, old, new int64) bool                     { return cas(p, old, new) }
func CompareAndSwapUint64(p *uint64, old, new uint64) bool                  { return cas(p, old, new) }
func CompareAndSwapUintptr(p *uintptr, old, new uintptr) bool               { return cas(p, old, new) }
func CompareAndSwapPointer(p *unsafe.Pointer, old, new unsafe.Pointer) bool { return cas(p, old, new) }

func AddInt32(p *int32, v int32) int32         { *p += v; return *p }
func AddUint32(p *uint32, v uint32) uint32     { *p += v; return *p }
func AddInt64(p *int64, v int64) int64         { *p += v; return *p }
func AddUint64(p *uint64, v uint64) uint64     { *p += v; return *p }
func AddUintptr(p *uintptr, v uintptr) uintptr { *p += v; return *p }

func AndInt32(p *int32, mask int32) int32         { return swap(p, *p&mask) }
func AndUint32(p *uint32, mask uint32) uint32     { return swap(p, *p&mask) }
func AndInt64(p *int64, mask int64) int64         { return swap(p, *p&mask) }
func AndUint64(p *uint64, mask uint64) uint64     { return swap(p, *p&mask) }
func AndUintptr(p *uintptr, mask uintptr) uintptr { return swap(p, *p&mask) }

func OrInt32(p *int32, mask int32) int32         { return swap(p, *p|mask) }
func OrUint32(p *uint32, mask uint32) uint32     { return swap(p, *p|mask) }
func OrInt64(p *int64, mask int64) int64         { return swap(p, *p|mask) }
func OrUint64(p *uint64, mask uint64) uint64     { return swap(p, *p|mask) }
func OrUintptr(p *uintptr, mask uintptr) uintptr { return swap(p, *p|mask) }

// Value holds one consistently typed value. Its zero value loads as nil.
type Value struct{ v any }

// In the go2wasm interface ABI the second word points at a descriptor
// whose first field is the concrete type ID. Each box has its own
// descriptor, so compare the IDs rather than descriptor addresses.
func typeID(x any) uint64 {
	type header struct {
		data       unsafe.Pointer
		descriptor *uint64
	}
	return *(*header)(unsafe.Pointer(&x)).descriptor
}

func (v *Value) Load() any { return v.v }

func (v *Value) Store(val any) {
	if val == nil {
		panic("sync/atomic: store of nil value into Value")
	}
	if v.v != nil && typeID(v.v) != typeID(val) {
		panic("sync/atomic: store of inconsistently typed value into Value")
	}
	v.v = val
}

func (v *Value) Swap(new any) any {
	if new == nil {
		panic("sync/atomic: swap of nil value into Value")
	}
	if v.v != nil && typeID(v.v) != typeID(new) {
		panic("sync/atomic: swap of inconsistently typed value into Value")
	}
	return swap(&v.v, new)
}

func (v *Value) CompareAndSwap(old, new any) bool {
	if new == nil {
		panic("sync/atomic: compare and swap of nil value into Value")
	}
	if old != nil && typeID(old) != typeID(new) {
		panic("sync/atomic: compare and swap of inconsistently typed values")
	}
	if v.v != nil && typeID(v.v) != typeID(new) {
		panic("sync/atomic: compare and swap of inconsistently typed value into Value")
	}
	return cas(&v.v, old, new)
}
