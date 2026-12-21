//go:build ignore

package net

import (
	"context"
	"errors"
	"time"
)

// Dialer applies cancellation and deadlines to the instance's loopback
// connections. There is no host socket or DNS resolver in this network.
type Dialer struct {
	Timeout   time.Duration
	Deadline  time.Time
	LocalAddr Addr
	KeepAlive time.Duration
}

func (d *Dialer) Dial(network, address string) (Conn, error) {
	return d.DialContext(context.Background(), network, address)
}

func (d *Dialer) DialContext(ctx context.Context, network, address string) (Conn, error) {
	if ctx == nil {
		panic("nil context")
	}
	if err := ctx.Err(); err != nil {
		return nil, &OpError{Op: "dial", Net: network, Err: err}
	}
	if d.Timeout < 0 || !d.Deadline.IsZero() && !time.Now().Before(d.Deadline) {
		return nil, &OpError{Op: "dial", Net: network, Err: context.DeadlineExceeded}
	}
	if d.LocalAddr != nil {
		return nil, &OpError{Op: "dial", Net: network, Err: errors.ErrUnsupported}
	}
	// Dial pairs two net.Pipe endpoints synchronously; it has no blocking
	// lookup or connect phase which could outlive the context.
	c, err := Dial(network, address)
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		c.Close()
		return nil, &OpError{Op: "dial", Net: network, Err: err}
	}
	return c, nil
}
