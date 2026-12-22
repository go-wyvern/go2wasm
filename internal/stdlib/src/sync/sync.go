//go:build ignore

// Synchronization for the single-threaded cooperative scheduler.
// No channel operation occurs between testing a lock and reserving it.
package sync

import (
	"runtime"
	"unsafe"
)

type Locker interface {
	Lock()
	Unlock()
}

// Waiters form a FIFO. Unlink a waiter before waking it, so a live
// mutex or condition never retains channels belonging to past waiters.
type waiter struct {
	ready chan struct{}
	next  *waiter
}

type waitQueue struct {
	first, last *waiter
}

func signalChannel() chan struct{} {
	ready := make(chan struct{})
	runtime.UnbubbleChannel(unsafe.Pointer(&ready))
	return ready
}

func (q *waitQueue) push(durable bool) chan struct{} {
	w := &waiter{ready: make(chan struct{})}
	if !durable {
		runtime.UnbubbleChannel(unsafe.Pointer(&w.ready))
	}
	if q.last == nil {
		q.first = w
	} else {
		q.last.next = w
	}
	q.last = w
	return w.ready
}

func (q *waitQueue) wake() bool {
	w := q.first
	if w == nil {
		return false
	}
	q.first = w.next
	if q.first == nil {
		q.last = nil
	}
	close(w.ready)
	return true
}

type Mutex struct {
	busy  bool
	queue waitQueue
}

func (m *Mutex) TryLock() bool {
	if m.busy {
		return false
	}
	m.busy = true
	return true
}
func (m *Mutex) Lock() {
	if m.TryLock() {
		return
	}
	<-m.queue.push(false)
}
func (m *Mutex) Unlock() {
	if !m.busy {
		panic("sync: unlock of unlocked mutex")
	}
	// Hand ownership directly to the first waiting goroutine.
	if !m.queue.wake() {
		m.busy = false
	}
}

// RWMutex serializes writers through writer. Reserving it also closes
// admission to new readers until the current writer releases the lock.
type RWMutex struct {
	writer           Mutex
	readers, waiting int
	drained, resume  chan struct{}
}

func (rw *RWMutex) TryRLock() bool {
	if rw.writer.busy {
		return false
	}
	rw.readers++
	return true
}

func (rw *RWMutex) RLock() {
	if rw.TryRLock() {
		return
	}
	if rw.resume == nil {
		rw.resume = signalChannel()
	}
	rw.waiting++
	<-rw.resume
}

func (rw *RWMutex) RUnlock() {
	if rw.readers == 0 {
		panic("sync: RUnlock of unlocked RWMutex")
	}
	rw.readers--
	if rw.readers == 0 && rw.drained != nil {
		close(rw.drained)
		rw.drained = nil
	}
}

func (rw *RWMutex) TryLock() bool {
	return rw.readers == 0 && rw.writer.TryLock()
}

func (rw *RWMutex) Lock() {
	rw.writer.Lock()
	if rw.readers != 0 {
		rw.drained = signalChannel()
		<-rw.drained
	}
}

func (rw *RWMutex) Unlock() {
	if !rw.writer.busy || rw.readers != 0 {
		panic("sync: Unlock of unlocked RWMutex")
	}
	// Reserve read locks before waking the next writer. Even if it runs
	// first it must wait for every reader in this batch to finish.
	if rw.resume != nil {
		rw.readers = rw.waiting
		rw.waiting = 0
		close(rw.resume)
		rw.resume = nil
	}
	rw.writer.Unlock()
}

type readLocker RWMutex

func (rw *RWMutex) RLocker() Locker { return (*readLocker)(rw) }
func (r *readLocker) Lock()         { (*RWMutex)(r).RLock() }
func (r *readLocker) Unlock()       { (*RWMutex)(r).RUnlock() }

type Once struct {
	lock Mutex
	done bool
}

func (o *Once) Do(f func()) {
	o.lock.Lock()
	defer o.lock.Unlock()
	if !o.done {
		o.done = true
		f()
	}
}

type WaitGroup struct {
	n      int
	zero   chan struct{}
	bubble uintptr
}

func (w *WaitGroup) Add(n int) {
	bubble := runtime.CurrentBubble()
	if w.bubble != 0 && w.bubble != bubble {
		panic("sync: WaitGroup.Add called from inside and outside synctest bubble")
	}
	if bubble != 0 && runtime.IsHeapPointer(unsafe.Pointer(w)) {
		if w.n != 0 && w.bubble == 0 {
			panic("sync: WaitGroup.Add called from inside and outside synctest bubble")
		}
		w.bubble = bubble
	}
	w.n += n
	if w.n < 0 {
		panic("sync: negative WaitGroup counter")
	}
	if w.n == 0 && w.zero != nil {
		close(w.zero)
		w.zero = nil
		w.bubble = 0
	}
}
func (w *WaitGroup) Done()       { w.Add(-1) }
func (w *WaitGroup) Go(f func()) { w.Add(1); go func() { defer w.Done(); f() }() }
func (w *WaitGroup) Wait() {
	if w.n == 0 {
		if w.bubble == runtime.CurrentBubble() {
			w.bubble = 0
		}
		return
	}
	if w.zero == nil {
		w.zero = signalChannel()
	}
	durable := w.bubble != 0 && w.bubble == runtime.CurrentBubble()
	if durable {
		runtime.BeginDurableWait()
	}
	<-w.zero
	if durable {
		runtime.EndDurableWait()
	}
}

// A Pool may drop an item at any time. Retain at most one per pool.
type Pool struct {
	New   func() any
	value any
}

func (p *Pool) Put(v any) {
	if v != nil {
		p.value = v
	}
}
func (p *Pool) Get() any {
	v := p.value
	p.value = nil
	if v == nil && p.New != nil {
		return p.New()
	}
	return v
}

type Cond struct {
	L    Locker
	wait waitQueue
}

func NewCond(l Locker) *Cond { return &Cond{L: l} }
func (c *Cond) Wait() {
	w := c.wait.push(true)
	c.L.Unlock()
	<-w
	c.L.Lock()
}
func (c *Cond) Signal() {
	c.wait.wake()
}
func (c *Cond) Broadcast() {
	for c.wait.wake() {
	}
}

// Map operations on the cooperative scheduler run to completion: built-in
// map accesses and interface comparisons cannot suspend. Only Range calls
// user code, which may block or call other methods on the same Map.
type Map struct {
	entries map[any]any
	// Avoid creating a bucket array and a fresh entry on every cycle of a
	// one-key map. Once promoted, leave all mutation to the built-in map.
	single     bool
	key, value any
}

func (m *Map) Load(key any) (value any, ok bool) {
	if m.single && key == m.key {
		return m.value, true
	}
	value, ok = m.entries[key]
	return
}
func (m *Map) Store(key, value any) {
	if m.entries == nil {
		if m.single {
			if key == m.key {
				m.key, m.value = key, value
				return
			}
			m.entries = make(map[any]any)
			m.entries[m.key] = m.value
			m.single, m.key, m.value = false, nil, nil
		} else {
			// Compare only plain scalar keys here. Unhashable and non-reflexive
			// keys must still take the normal map path.
			switch key.(type) {
			case uint64, int, string, uintptr:
				m.single, m.key, m.value = true, key, value
				return
			}
			m.entries = make(map[any]any)
		}
	}
	m.entries[key] = value
}
func (m *Map) LoadOrStore(key, value any) (actual any, loaded bool) {
	if v, ok := m.Load(key); ok {
		return v, true
	}
	m.Store(key, value)
	return value, false
}
func (m *Map) LoadAndDelete(key any) (value any, loaded bool) {
	value, loaded = m.Load(key)
	if loaded {
		m.Delete(key)
	}
	return
}
func (m *Map) Delete(key any) {
	if m.single && m.key == key {
		m.single, m.key, m.value = false, nil, nil
		return
	}
	delete(m.entries, key)
}
func (m *Map) Swap(key, value any) (previous any, loaded bool) {
	previous, loaded = m.Load(key)
	m.Store(key, value)
	return
}
func (m *Map) CompareAndSwap(key, old, next any) bool {
	if v, ok := m.Load(key); !ok || v != old {
		return false
	}
	m.Store(key, next)
	return true
}
func (m *Map) CompareAndDelete(key, old any) bool {
	if v, ok := m.Load(key); !ok || v != old {
		return false
	}
	m.Delete(key)
	return true
}
func (m *Map) Clear() { m.single, m.key, m.value = false, nil, nil; clear(m.entries) }
func (m *Map) Range(f func(key, value any) bool) {
	if m.single {
		f(m.key, m.value)
		return
	}
	for key, value := range m.entries {
		if !f(key, value) {
			return
		}
	}
}
