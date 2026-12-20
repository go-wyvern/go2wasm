//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2009 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package sha256

import "crypto"
import "crypto/internal/fips140/sha256"
import "hash"

// sha256.go
func init() {
	crypto.RegisterHash(crypto.SHA224, New224)
	crypto.RegisterHash(crypto.SHA256, New)
}

const Size = 32
const Size224 = 28
const BlockSize = 64

func New() hash.Hash {
	return sha256.New()
}
func New224() hash.Hash {
	return sha256.New224()
}
func Sum256(data []byte) [Size]byte {
	h := New()
	h.Write(data)
	var sum [Size]byte
	h.Sum(sum[:0])
	return sum
}
func Sum224(data []byte) [Size224]byte {
	h := New224()
	h.Write(data)
	var sum [Size224]byte
	h.Sum(sum[:0])
	return sum
}
