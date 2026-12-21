//go:build ignore

// Copyright 2026 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt for license terms.

package fips140

import "crypto/internal/fips140"

// Enabled reports false for this unvalidated portable module. A requested FIPS
// mode is rejected rather than being represented as validated operation.
func Enabled() bool {
	fips140.RequirePortable()
	return false
}

func Version() string { return "latest" }

func Enforced() bool { return fips140.Enforced() }

func WithoutEnforcement(f func()) {
	fips140.RequirePortable()
	f()
}
