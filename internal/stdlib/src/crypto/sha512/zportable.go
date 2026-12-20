//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2009 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package sha512

import "crypto"
import "crypto/internal/fips140/sha512"
import "hash"

// sha512.go
func init() {
	crypto.RegisterHash(crypto.SHA384, New384)
	crypto.RegisterHash(crypto.SHA512, New)
	crypto.RegisterHash(crypto.SHA512_224, New512_224)
	crypto.RegisterHash(crypto.SHA512_256, New512_256)
}

const (
	Size = 64

	Size224 = 28

	Size256 = 32

	Size384 = 48

	BlockSize = 128
)

func New() hash.Hash {
	return sha512.New()
}
func New512_224() hash.Hash {
	return sha512.New512_224()
}
func New512_256() hash.Hash {
	return sha512.New512_256()
}
func New384() hash.Hash {
	return sha512.New384()
}
func Sum512(data []byte) [Size]byte {
	h := New()
	h.Write(data)
	var sum [Size]byte
	h.Sum(sum[:0])
	return sum
}
func Sum384(data []byte) [Size384]byte {
	h := New384()
	h.Write(data)
	var sum [Size384]byte
	h.Sum(sum[:0])
	return sum
}
func Sum512_224(data []byte) [Size224]byte {
	h := New512_224()
	h.Write(data)
	var sum [Size224]byte
	h.Sum(sum[:0])
	return sum
}
func Sum512_256(data []byte) [Size256]byte {
	h := New512_256()
	h.Write(data)
	var sum [Size256]byte
	h.Sum(sum[:0])
	return sum
}
