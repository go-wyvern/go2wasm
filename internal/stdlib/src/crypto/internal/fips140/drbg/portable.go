//go:build ignore

// Copyright 2026 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt for license terms.

// Package drbg supplies the upstream non-FIPS random-reader path. The portable
// runtime uses its mandatory host entropy source and rejects FIPS mode.
package drbg

import (
	"crypto/internal/fips140"
	"crypto/internal/sysrand"
	"io"
)

type DefaultReader interface{ defaultReader() }

var testingReader io.Reader

func SetTestingReader(r io.Reader) { testingReader = r }

func Read(b []byte) {
	fips140.RequirePortable()
	if testingReader != nil {
		bb := make([]byte, len(b))
		testingReader.Read(bb)
		copy(b, bb)
		return
	}
	sysrand.Read(b)
}

func ReadWithReader(r io.Reader, b []byte) error {
	fips140.RequirePortable()
	if _, ok := r.(DefaultReader); ok {
		Read(b)
		return nil
	}
	_, err := io.ReadFull(r, b)
	return err
}
