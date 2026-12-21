//go:build ignore

package net

import (
	"errors"
	"os"
)

// A virtual filesystem file cannot represent a network listener.
func FileListener(f *os.File) (Listener, error) {
	return nil, errors.ErrUnsupported
}
