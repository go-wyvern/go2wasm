//go:build ignore

package fips140

import (
	"os"
	"strings"
)

// The import-free module has a private environment. Reject checksum
// operations if that environment asks for FIPS mode. This target cannot
// supply a validated cryptographic module.
func Enforced() bool {
	var mode string
	for _, setting := range strings.Split(os.Getenv("GODEBUG"), ",") {
		if v, ok := strings.CutPrefix(setting, "fips140="); ok {
			mode = v
		}
	}
	return mode != "" && mode != "off"
}

// RequirePortable rejects attempts to use unvalidated implementations
// when a caller explicitly requests FIPS operation.
func RequirePortable() {
	if Enforced() {
		panic("crypto: FIPS mode unavailable in portable Wasm")
	}
}
