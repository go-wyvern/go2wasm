//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2024 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package fips140hash

import "crypto/sha3"
import "hash"
import "unsafe"
import fsha3 "crypto/internal/fips140/sha3"

// hash.go
var _ [unsafe.Sizeof(sha3.SHA3{})]byte = [unsafe.Sizeof(fsha3.Digest{})]byte{}

func sha3Unwrap(s *sha3.SHA3) *fsha3.Digest { return (*fsha3.Digest)(unsafe.Pointer(s)) }
func Unwrap(h hash.Hash) hash.Hash {
	if sha3, ok := h.(*sha3.SHA3); ok {
		return sha3Unwrap(sha3)
	}
	return h
}
func UnwrapNew[Hash hash.Hash](newHash func() Hash) func() hash.Hash {
	return func() hash.Hash { return Unwrap(newHash()) }
}
