//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2009 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package hmac

import "crypto/internal/fips140/hmac"
import "crypto/internal/fips140hash"
import "crypto/internal/fips140only"
import "crypto/subtle"
import "hash"

// hmac.go
func New(h func() hash.Hash, key []byte) hash.Hash {
	h = fips140hash.UnwrapNew(h)
	if fips140only.Enforced() {
		if len(key) < 112/8 {
			panic("crypto/hmac: use of keys shorter than 112 bits is not allowed in FIPS 140-only mode")
		}
		if !fips140only.ApprovedHash(h()) {
			panic("crypto/hmac: use of hash functions other than SHA-2 or SHA-3 is not allowed in FIPS 140-only mode")
		}
	}
	return hmac.New(h, key)
}
func Equal(mac1, mac2 []byte) bool {

	return subtle.ConstantTimeCompare(mac1, mac2) == 1
}
