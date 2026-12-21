//go:build ignore

package bits

func clz32(uint32) uint32
func clz64(uint64) uint64
func ctz32(uint32) uint32
func ctz64(uint64) uint64
func popcnt32(uint32) uint32
func popcnt64(uint64) uint64
func rotl32(uint32, uint32) uint32
func rotl64(uint64, uint64) uint64

func LeadingZeros(x uint) int {
	if UintSize == 32 {
		return LeadingZeros32(uint32(x))
	}
	return LeadingZeros64(uint64(x))
}
func LeadingZeros8(x uint8) int   { return int(clz32(uint32(x))) - 24 }
func LeadingZeros16(x uint16) int { return int(clz32(uint32(x))) - 16 }
func LeadingZeros32(x uint32) int { return int(clz32(x)) }
func LeadingZeros64(x uint64) int { return int(clz64(x)) }

// A sentinel just above the highest input bit also handles zero.
func TrailingZeros(x uint) int {
	if UintSize == 32 {
		return TrailingZeros32(uint32(x))
	}
	return TrailingZeros64(uint64(x))
}
func TrailingZeros8(x uint8) int   { return int(ctz32(uint32(x) | 1<<8)) }
func TrailingZeros16(x uint16) int { return int(ctz32(uint32(x) | 1<<16)) }
func TrailingZeros32(x uint32) int { return int(ctz32(x)) }
func TrailingZeros64(x uint64) int { return int(ctz64(x)) }

func Len(x uint) int {
	if UintSize == 32 {
		return Len32(uint32(x))
	}
	return Len64(uint64(x))
}
func Len8(x uint8) int   { return Len32(uint32(x)) }
func Len16(x uint16) int { return Len32(uint32(x)) }
func Len32(x uint32) int { return 32 - LeadingZeros32(x) }
func Len64(x uint64) int { return 64 - LeadingZeros64(x) }

func OnesCount(x uint) int {
	if UintSize == 32 {
		return OnesCount32(uint32(x))
	}
	return OnesCount64(uint64(x))
}
func OnesCount8(x uint8) int   { return int(popcnt32(uint32(x))) }
func OnesCount16(x uint16) int { return int(popcnt32(uint32(x))) }
func OnesCount32(x uint32) int { return int(popcnt32(x)) }
func OnesCount64(x uint64) int { return int(popcnt64(x)) }

// Repeat the small input across a word before rotating. This allows
// negative counts and counts larger than the width without extra shifts.
func RotateLeft(x uint, k int) uint {
	if UintSize == 32 {
		return uint(RotateLeft32(uint32(x), k))
	}
	return uint(RotateLeft64(uint64(x), k))
}
func RotateLeft8(x uint8, k int) uint8    { return uint8(rotl32(uint32(x)*0x01010101, uint32(k))) }
func RotateLeft16(x uint16, k int) uint16 { return uint16(rotl32(uint32(x)*0x00010001, uint32(k))) }
func RotateLeft32(x uint32, k int) uint32 { return rotl32(x, uint32(k)) }
func RotateLeft64(x uint64, k int) uint64 { return rotl64(x, uint64(k)) }

func Reverse8(x uint8) uint8    { return uint8(Reverse32(uint32(x)) >> 24) }
func Reverse16(x uint16) uint16 { return uint16(Reverse32(uint32(x)) >> 16) }

// Typed constants preserve the runtime.Error contract of Div without
// depending on runtime linknames or allocating errors at package init.
type arithmeticError string

func (e arithmeticError) Error() string { return string(e) }
func (arithmeticError) RuntimeError()   {}

const (
	overflowError arithmeticError = "runtime error: integer overflow"
	divideError   arithmeticError = "runtime error: integer divide by zero"
)
