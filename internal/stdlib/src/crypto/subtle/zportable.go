//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2009 The Go Authors. All rights reserved.
// Copyright 2022 The Go Authors. All rights reserved.
// Copyright 2024 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package subtle

import "crypto/internal/constanttime"
import "crypto/internal/fips140/subtle"

// constant_time.go
func ConstantTimeCompare(x, y []byte) int {
	return subtle.ConstantTimeCompare(x, y)
}
func ConstantTimeSelect(v, x, y int) int {
	return constanttime.Select(v, x, y)
}
func ConstantTimeByteEq(x, y uint8) int {
	return constanttime.ByteEq(x, y)
}
func ConstantTimeEq(x, y int32) int {
	return constanttime.Eq(x, y)
}
func ConstantTimeCopy(v int, x, y []byte) {
	subtle.ConstantTimeCopy(v, x, y)
}
func ConstantTimeLessOrEq(x, y int) int {
	return constanttime.LessOrEq(x, y)
}

// dit.go
func WithDataIndependentTiming(f func()) { f() }

// xor.go
func XORBytes(dst, x, y []byte) int {
	return subtle.XORBytes(dst, x, y)
}
