//go:build ignore

// Package stdio lets the virtual os package supply a standard input
// reader without requiring every fmt user to link the filesystem.
package stdio

import "io"

type empty struct{}

func (empty) Read([]byte) (int, error) { return 0, io.EOF }

// Stdin resolves the current file for each call so replacing os.Stdin
// takes effect even after the first scan. Unbound input starts at EOF.
var Stdin = func() io.Reader { return empty{} }
