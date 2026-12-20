//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2023 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package abi

// symtab.go
type PCLnTabMagic uint32

const (
	Go12PCLnTabMagic PCLnTabMagic = 0xfffffffb

	Go116PCLnTabMagic PCLnTabMagic = 0xfffffffa

	Go118PCLnTabMagic PCLnTabMagic = 0xfffffff0

	Go120PCLnTabMagic PCLnTabMagic = 0xfffffff1

	CurrentPCLnTabMagic = Go120PCLnTabMagic
)
