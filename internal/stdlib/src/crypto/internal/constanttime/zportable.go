//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2025 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package constanttime

// constant_time.go
func Select(v, x, y int) int {

	v = int(boolToUint8(v != 0))
	return ^(v-1)&x | (v-1)&y
}
func ByteEq(x, y uint8) int {
	return int(boolToUint8(x == y))
}
func Eq(x, y int32) int {
	return int(boolToUint8(x == y))
}
func LessOrEq(x, y int) int {
	return int(boolToUint8(x <= y))
}
func boolToUint8(b bool) uint8
