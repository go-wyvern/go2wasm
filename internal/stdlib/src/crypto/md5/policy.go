//go:build ignore

package md5

import (
	"os"
	"strings"
)

// The import-free module has a private environment. Reject checksum
// operations if that environment asks for FIPS mode. This target cannot
// supply a validated cryptographic module.
func fipsRequired() bool {
	var mode string
	for _, setting := range strings.Split(os.Getenv("GODEBUG"), ",") {
		if v, ok := strings.CutPrefix(setting, "fips140="); ok {
			mode = v
		}
	}
	return mode != "" && mode != "off"
}
