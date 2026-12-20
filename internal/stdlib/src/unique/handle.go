//go:build ignore

// Package unique interns values within a Wasm instance. Without weak
// references, the instance retains the table until the module is closed.
package unique

import "sync"

type Handle[T comparable] struct{ value *T }

func (h Handle[T]) Value() T { return *h.value }

// Include the static type in the key even when T is itself an interface.
type key[T comparable] struct{ value T }

var mu sync.Mutex
var interned = make(map[any]any)

func Make[T comparable](value T) Handle[T] {
	k := key[T]{value}
	mu.Lock()
	defer mu.Unlock()
	if p, ok := interned[k]; ok {
		return Handle[T]{p.(*T)}
	}
	p := new(T)
	*p = value
	interned[k] = p
	return Handle[T]{p}
}
