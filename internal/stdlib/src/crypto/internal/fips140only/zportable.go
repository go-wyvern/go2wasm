//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2024 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package fips140only

import "crypto/internal/fips140"
import "crypto/internal/fips140/drbg"
import "crypto/internal/fips140/sha256"
import "crypto/internal/fips140/sha3"
import "crypto/internal/fips140/sha512"
import "hash"
import "io"

// fips140only.go
func Enforced() bool {
	return fips140.Enforced()
}
func ApprovedHash(h hash.Hash) bool {
	switch h.(type) {
	case *sha256.Digest, *sha512.Digest, *sha3.Digest:
		return true
	default:
		return false
	}
}
func ApprovedRandomReader(r io.Reader) bool {
	_, ok := r.(drbg.DefaultReader)
	return ok
}
