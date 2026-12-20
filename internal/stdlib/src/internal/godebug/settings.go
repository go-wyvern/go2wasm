//go:build ignore

// Package godebug reads per-instance compatibility settings. The embedded
// runtime has no process-wide GODEBUG callbacks or runtime/metrics registry.
package godebug

import (
	"os"
	"strings"
	"sync/atomic"
)

type Setting struct {
	name string
	uses atomic.Uint64
}

func New(name string) *Setting { return &Setting{name: strings.TrimPrefix(name, "#")} }

func (s *Setting) Value() string {
	v := ""
	for _, item := range strings.Split(os.Getenv("GODEBUG"), ",") {
		if key, value, ok := strings.Cut(item, "="); ok && key == s.name {
			v = value
		}
	}
	return v
}

func (s *Setting) IncNonDefault() { s.uses.Add(1) }
