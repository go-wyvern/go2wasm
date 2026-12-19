// Package host owns a shared counter across script replacements.
package host

import "runtime"

type Counter struct {
	Total int32
}

var counter = new(Counter)

func Total() int32 { return counter.Total }

// Apply calls a guest function through the shared table. Both sides
// operate on the same Counter, even across a collection.
func Apply(f func(*Counter, int32) int32, delta int32) int32 {
	runtime.GC()
	return f(counter, delta)
}
