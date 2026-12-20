//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2022 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package buffer

import "sync"

// buffer.go
type Buffer []byte

var bufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 0, 1024)
		return (*Buffer)(&b)
	},
}

func New() *Buffer {
	return bufPool.Get().(*Buffer)
}
func (b *Buffer) Free() {

	const maxBufferSize = 16 << 10
	if cap(*b) <= maxBufferSize {
		*b = (*b)[:0]
		bufPool.Put(b)
	}
}
func (b *Buffer) Reset() {
	b.SetLen(0)
}
func (b *Buffer) Write(p []byte) (int, error) {
	*b = append(*b, p...)
	return len(p), nil
}
func (b *Buffer) WriteString(s string) (int, error) {
	*b = append(*b, s...)
	return len(s), nil
}
func (b *Buffer) WriteByte(c byte) error {
	*b = append(*b, c)
	return nil
}
func (b *Buffer) String() string {
	return string(*b)
}
func (b *Buffer) Len() int {
	return len(*b)
}
func (b *Buffer) SetLen(n int) {
	*b = (*b)[:n]
}
