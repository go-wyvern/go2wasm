//go:build ignore

// Copyright 2026 The Go Authors. All rights reserved.
// See internal/stdlib/LICENSE.go.txt for license terms.

package http

import (
	"context"
	"errors"
	"fmt"
	"net/http/internal/httpguts"
	"net/url"
	"strings"
)

// DefaultTransport reports unsupported outbound networking until an embedding
// application supplies a RoundTripper. Client policy works with any transport.
var DefaultTransport RoundTripper = unavailableTransport{}

type unavailableTransport struct{}

func (unavailableTransport) RoundTrip(req *Request) (*Response, error) {
	if req.Body != nil {
		req.Body.Close()
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("http: outbound networking requires a transport: %w", errors.ErrUnsupported)
}

type timeoutError struct{ err string }

func (e *timeoutError) Error() string     { return e.err }
func (e *timeoutError) Timeout() bool     { return true }
func (e *timeoutError) Temporary() bool   { return true }
func (e *timeoutError) Is(err error) bool { return err == context.DeadlineExceeded }

func nop() {}

func idnaASCIIFromURL(u *url.URL) string {
	addr := strings.ToLower(u.Hostname())
	if ascii, err := httpguts.PunycodeHostPort(addr); err == nil {
		return ascii
	}
	return addr
}
