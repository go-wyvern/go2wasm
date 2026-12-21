//go:build ignore

// Package pprof exposes text snapshots of the cooperative scheduler.
// Only the active goroutine has a live Wasm stack. Suspended tasks are
// counted separately because they hold continuations, not call frames.
package pprof

import (
	"errors"
	"io"
	"runtime"
	"runtime/debug"
	"strconv"
)

type Profile struct{ name string }

var goroutine = &Profile{"goroutine"}

// StartCPUProfile reports that this cooperative runtime has no asynchronous
// stack sampler. Callers can still serve the supported profiles and user trace
// annotations without silently producing a native CPU profile.
func StartCPUProfile(w io.Writer) error { return errors.ErrUnsupported }

func StopCPUProfile() {}

func Profiles() []*Profile { return []*Profile{goroutine} }
func Lookup(name string) *Profile {
	if name == goroutine.name {
		return goroutine
	}
	return nil
}
func (p *Profile) Name() string { return p.name }
func (p *Profile) Count() int   { return runtime.NumGoroutine() }

func (p *Profile) WriteTo(w io.Writer, level int) error {
	if level <= 0 {
		return errors.ErrUnsupported
	}
	n := p.Count()
	var out []byte
	if level == 1 {
		out = append(out, "goroutine profile: total "...)
		out = strconv.AppendInt(out, int64(n), 10)
		out = append(out, '\n')
	}
	out = append(out, debug.Stack()...)
	if n > 1 {
		out = append(out, "\n"...)
		out = strconv.AppendInt(out, int64(n-1), 10)
		out = append(out, " other cooperative tasks (stacks unavailable)\n"...)
	}
	written, err := w.Write(out)
	if err == nil && written != len(out) {
		return io.ErrShortWrite
	}
	return err
}
