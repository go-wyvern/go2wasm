//go:build ignore

// Code generated from Go 1.26.0 by internal/stdlib/gen.go. DO NOT EDIT.
// Copyright 2016 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt and LICENSE.math.txt for license terms.
package nettrace

// nettrace.go
type TraceKey struct{}
type LookupIPAltResolverKey struct{}
type Trace struct {
	DNSStart func(name string)

	DNSDone func(netIPs []any, coalesced bool, err error)

	ConnectStart func(network, addr string)

	ConnectDone func(network, addr string, err error)
}
