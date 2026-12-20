//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2012 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package pbkdf2

import "crypto/internal/fips140/pbkdf2"
import "crypto/internal/fips140hash"
import "crypto/internal/fips140only"
import "errors"
import "hash"

// pbkdf2.go
func Key[Hash hash.Hash](h func() Hash, password string, salt []byte, iter, keyLength int) ([]byte, error) {
	fh := fips140hash.UnwrapNew(h)
	if fips140only.Enforced() {
		if keyLength < 112/8 {
			return nil, errors.New("crypto/pbkdf2: use of keys shorter than 112 bits is not allowed in FIPS 140-only mode")
		}
		if len(salt) < 128/8 {
			return nil, errors.New("crypto/pbkdf2: use of salts shorter than 128 bits is not allowed in FIPS 140-only mode")
		}
		if !fips140only.ApprovedHash(fh()) {
			return nil, errors.New("crypto/pbkdf2: use of hash functions other than SHA-2 or SHA-3 is not allowed in FIPS 140-only mode")
		}
	}
	return pbkdf2.Key(fh, password, salt, iter, keyLength)
}
