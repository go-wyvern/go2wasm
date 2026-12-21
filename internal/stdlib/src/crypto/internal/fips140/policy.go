//go:build ignore

package fips140

import (
	"os"
	"strings"
)

const Enabled = false

// CAST and PCT have no self-test work outside FIPS mode, matching the upstream
// disabled path. This portable module refuses requested FIPS operation.
func CAST(name string, f func() error) {
	if strings.ContainsAny(name, ",#=:") {
		panic("fips: invalid self-test name: " + name)
	}
	RequirePortable()
}

func PCT(name string, f func() error) { CAST(name, f) }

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
