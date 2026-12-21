//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2023 The Go Authors. All rights reserved.
// Copyright 2024 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package abi

import "unsafe"

// symtab.go
type PCLnTabMagic uint32

const (
	Go12PCLnTabMagic PCLnTabMagic = 0xfffffffb

	Go116PCLnTabMagic PCLnTabMagic = 0xfffffffa

	Go118PCLnTabMagic PCLnTabMagic = 0xfffffff0

	Go120PCLnTabMagic PCLnTabMagic = 0xfffffff1

	CurrentPCLnTabMagic = Go120PCLnTabMagic
)

// escape.go
func NoEscape(p unsafe.Pointer) unsafe.Pointer {
	x := uintptr(p)
	return unsafe.Pointer(x ^ 0)
}

var alwaysFalse bool
var escapeSink any

func Escape[T any](x T) T {
	if alwaysFalse {
		escapeSink = x
	}
	return x
}
func EscapeNonString[T any](v T) { panic("intrinsic") }
func EscapeToResultNonString[T any](v T) T {
	EscapeNonString(v)
	return *(*T)(NoEscape(unsafe.Pointer(&v)))
}
