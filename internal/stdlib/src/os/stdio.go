//go:build ignore

package os

import (
	"internal/stdio"
	"io"
)

// Expose only Read so the scanner does not make every *File method
// reachable when the input stream is boxed as an io.Reader.
type input struct{ file *File }

func (r input) Read(b []byte) (int, error) { return r.file.Read(b) }
func init() {
	stdio.Stdin = func() io.Reader { return input{Stdin} }
}
