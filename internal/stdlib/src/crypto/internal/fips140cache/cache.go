//go:build ignore

// Copyright 2025 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt for license terms.

package fips140cache

// Cache may reuse a precomputed value while its key remains live. This target
// deliberately declines caching until weak-key lifetime integration is available.
// Recomputing is within Get's contract and avoids retaining private keys.
type Cache[K, V any] struct{}

func (c *Cache[K, V]) Get(k *K, new func() (*V, error), check func(*V) bool) (*V, error) {
	return new()
}
