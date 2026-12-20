//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2020 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package metrics

import "math"
import "unsafe"

// description.go
type Description struct {
	Name string

	Description string

	Kind ValueKind

	Cumulative bool
}

// doc.go

// histogram.go
type Float64Histogram struct {
	Counts []uint64

	Buckets []float64
}

// sample.go
type Sample struct {
	Name string

	Value Value
}

// value.go
type ValueKind int

const (
	KindBad ValueKind = iota

	KindUint64

	KindFloat64

	KindFloat64Histogram
)

type Value struct {
	kind    ValueKind
	scalar  uint64
	pointer unsafe.Pointer
}

func (v Value) Kind() ValueKind {
	return v.kind
}
func (v Value) Uint64() uint64 {
	if v.kind != KindUint64 {
		panic("called Uint64 on non-uint64 metric value")
	}
	return v.scalar
}
func (v Value) Float64() float64 {
	if v.kind != KindFloat64 {
		panic("called Float64 on non-float64 metric value")
	}
	return math.Float64frombits(v.scalar)
}
func (v Value) Float64Histogram() *Float64Histogram {
	if v.kind != KindFloat64Histogram {
		panic("called Float64Histogram on non-Float64Histogram metric value")
	}
	return (*Float64Histogram)(v.pointer)
}
