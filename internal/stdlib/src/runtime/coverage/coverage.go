//go:build ignore

// Package coverage reports the Go 1.26.0 uninstrumented-binary errors
// from internal/coverage/cfile/apis.go. The SSA backend does not emit
// -cover counters. No directory or writer is modified in this mode.
package coverage

import (
	"errors"
	"io"
)

func missingMeta() error {
	return errors.New("error: no meta-data available (binary not built with -cover?)")
}

func WriteMetaDir(dir string) error { return missingMeta() }

func WriteMeta(w io.Writer) error {
	if w == nil {
		return errors.New("error: nil writer in WriteMeta")
	}
	return missingMeta()
}

func counterModeError(name string) error {
	return errors.New(name + " invoked for program built with -covermode=<invalid> (please use -covermode=atomic)")
}

func WriteCountersDir(dir string) error { return counterModeError("WriteCountersDir") }

func WriteCounters(w io.Writer) error {
	if w == nil {
		return errors.New("error: nil writer in WriteCounters")
	}
	return counterModeError("WriteCounters")
}

func ClearCounters() error { return errors.New("program not built with -cover") }
