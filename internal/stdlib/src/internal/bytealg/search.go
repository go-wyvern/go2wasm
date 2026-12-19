//go:build ignore

package bytealg

// No architecture-specific short-string search is available on wasm32.
const MaxBruteForce = 0

func Cutover(n int) int             { return (n + 16) / 8 }
func Index(s, sep []byte) int       { return IndexRabinKarp(s, sep) }
func IndexString(s, sep string) int { return IndexRabinKarp(s, sep) }
