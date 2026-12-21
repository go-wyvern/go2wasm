//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2024 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package fips140tls

import "crypto/fips140"
import "sync/atomic"

// fipstls.go
var required atomic.Bool

func init() {
	if fips140.Enabled() {
		Force()
	}
}
func Force() {
	required.Store(true)
}
func Required() bool {
	return required.Load()
}
func TestingOnlyAbandon() {
	required.Store(false)
}
