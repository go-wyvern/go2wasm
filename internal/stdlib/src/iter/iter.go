//go:build ignore

package iter

type Seq[V any] func(yield func(V) bool)
type Seq2[K, V any] func(yield func(K, V) bool)

// Coordinate a push iterator with its pull consumer. Starting the
// producer on the first request also lets stop discard an unused iterator.
func Pull[V any](seq Seq[V]) (func() (V, bool), func()) {
	type result struct {
		val     V
		ok      bool
		failure any
	}
	var ask chan bool
	var reply chan result
	done := false
	run := func() {
		defer func() { reply <- result{failure: recover()} }()
		seq(func(v V) bool {
			if done {
				return false
			}
			reply <- result{val: v, ok: true}
			return <-ask
		})
	}
	next := func() (v V, ok bool) {
		if done {
			return
		}
		if ask == nil {
			ask = make(chan bool)
			reply = make(chan result)
			go run()
		} else {
			ask <- true
		}
		r := <-reply
		if !r.ok {
			done = true
		}
		if r.failure != nil {
			panic(r.failure)
		}
		return r.val, r.ok
	}
	stop := func() {
		if done {
			return
		}
		done = true
		if ask != nil {
			ask <- false
			if r := <-reply; r.failure != nil {
				panic(r.failure)
			}
		}
	}
	return next, stop
}
func Pull2[K, V any](seq Seq2[K, V]) (func() (K, V, bool), func()) {
	type pair struct {
		k K
		v V
	}
	n, stop := Pull(func(yield func(pair) bool) { seq(func(k K, v V) bool { return yield(pair{k, v}) }) })
	return func() (K, V, bool) { p, ok := n(); return p.k, p.v, ok }, stop
}
