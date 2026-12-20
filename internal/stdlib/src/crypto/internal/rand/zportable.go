//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2025 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package rand

import "crypto/internal/randutil"
import "crypto/internal/sysrand"
import "internal/godebug"
import "io"

// rand.go
type reader struct{}

func (reader) Read(b []byte) (int, error) { sysrand.Read(b); return len(b), nil }

var Reader io.Reader = reader{}
var cryptocustomrand = godebug.New("cryptocustomrand")

func CustomReader(r io.Reader) io.Reader {
	if cryptocustomrand.Value() == "1" {
		if !IsDefaultReader(r) {
			randutil.MaybeReadByte(r)
			cryptocustomrand.IncNonDefault()
		}
		return r
	}
	return Reader
}
func IsDefaultReader(r io.Reader) bool {
	_, ok := r.(reader)
	return ok
}
