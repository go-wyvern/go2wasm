//go:build ignore

package rand

import (
	"os"
	"strings"
	"time"
)

// Built-in source methods do not block. Calls to the instance's default
// source are serialized by the single-threaded cooperative scheduler.
var global *Rand

func debugZero(name string) bool {
	value := ""
	for _, setting := range strings.Split(os.Getenv("GODEBUG"), ",") {
		if k, v, ok := strings.Cut(setting, "="); ok && k == name {
			value = v
		}
	}
	return value == "0"
}

func globalRand() *Rand {
	if global == nil {
		// Sample lazily, after the SDK has initialized the module clock.
		// Pure Wasm without a clock seed starts deterministically.
		seed := time.Now().UnixNano()
		if debugZero("randautoseed") {
			seed = 1
		}
		global = New(NewSource(seed))
	}
	return global
}

// Seed is a no-op by default in Go 1.24 and later.
func Seed(seed int64) {
	if debugZero("randseednop") {
		globalRand().Seed(seed)
	}
}
