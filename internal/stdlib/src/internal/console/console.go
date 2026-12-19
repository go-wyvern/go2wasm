//go:build ignore

// Package console captures the output of print and println in a Wasm module.
// These builtins use diagnostic formatting, without calling user methods.
package console

import (
	"strconv"
	"unsafe"
)

var buf []byte

func Print(args ...any) {
	for _, x := range args {
		write(x)
	}
}

func Println(args ...any) {
	for i, x := range args {
		if i > 0 {
			buf = append(buf, ' ')
		}
		write(x)
	}
	buf = append(buf, '\n')
}

func write(x any) {
	switch v := x.(type) {
	case nil:
		buf = append(buf, "<nil>"...)
	case string:
		buf = append(buf, v...)
	case bool:
		buf = strconv.AppendBool(buf, v)
	case int:
		buf = strconv.AppendInt(buf, int64(v), 10)
	case int8:
		buf = strconv.AppendInt(buf, int64(v), 10)
	case int16:
		buf = strconv.AppendInt(buf, int64(v), 10)
	case int32:
		buf = strconv.AppendInt(buf, int64(v), 10)
	case int64:
		buf = strconv.AppendInt(buf, v, 10)
	case uint:
		buf = strconv.AppendUint(buf, uint64(v), 10)
	case uint8:
		buf = strconv.AppendUint(buf, uint64(v), 10)
	case uint16:
		buf = strconv.AppendUint(buf, uint64(v), 10)
	case uint32:
		buf = strconv.AppendUint(buf, uint64(v), 10)
	case uint64:
		buf = strconv.AppendUint(buf, v, 10)
	case uintptr:
		buf = strconv.AppendUint(buf, uint64(v), 10)
	case float32:
		buf = strconv.AppendFloat(buf, float64(v), 'g', -1, 32)
	case float64:
		buf = strconv.AppendFloat(buf, v, 'g', -1, 64)
	case complex64:
		buf = append(buf, strconv.FormatComplex(complex128(v), 'g', -1, 64)...)
	case complex128:
		buf = append(buf, strconv.FormatComplex(v, 'g', -1, 128)...)
	default:
		buf = append(buf, "<unsupported>"...)
	}
}

// These are diagnostic views of go2wasm's wasm32 reference values. Keep
// reads confined to the argument's local copy, even when its value is nil.
func hex(p uintptr) string      { return "0x" + strconv.FormatUint(uint64(p), 16) }
func Address[T any](v T) string { return hex(*(*uintptr)(unsafe.Pointer(&v))) }
func Slice[T any](v []T) string {
	return "[" + strconv.Itoa(len(v)) + "/" + strconv.Itoa(cap(v)) + "]" + hex(uintptr(unsafe.Pointer(unsafe.SliceData(v))))
}
func Interface(v any) string {
	words := *(*[2]uintptr)(unsafe.Pointer(&v))
	return "(" + hex(words[1]) + "," + hex(words[0]) + ")"
}

// A named scalar is printed as its underlying value. Conversions live
// here so a caller can shadow a predeclared type without changing output.
func Bool[T ~bool](x T) bool                   { return bool(x) }
func Int[T ~int](x T) int                      { return int(x) }
func Int8[T ~int8](x T) int8                   { return int8(x) }
func Int16[T ~int16](x T) int16                { return int16(x) }
func Int32[T ~int32](x T) int32                { return int32(x) }
func Int64[T ~int64](x T) int64                { return int64(x) }
func Uint[T ~uint](x T) uint                   { return uint(x) }
func Uint8[T ~uint8](x T) uint8                { return uint8(x) }
func Uint16[T ~uint16](x T) uint16             { return uint16(x) }
func Uint32[T ~uint32](x T) uint32             { return uint32(x) }
func Uint64[T ~uint64](x T) uint64             { return uint64(x) }
func Uintptr[T ~uintptr](x T) uintptr          { return uintptr(x) }
func Float32[T ~float32](x T) float32          { return float32(x) }
func Float64[T ~float64](x T) float64          { return float64(x) }
func Complex64[T ~complex64](x T) complex64    { return complex64(x) }
func Complex128[T ~complex128](x T) complex128 { return complex128(x) }
func String[T ~string](x T) string             { return string(x) }
