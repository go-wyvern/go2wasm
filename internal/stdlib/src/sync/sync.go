//go:build ignore

// Synchronization for the single-threaded cooperative scheduler.
// No channel operation occurs between testing a lock and reserving it.
package sync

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

func (q *waitQueue) push() chan struct{} {
	w := &waiter{ready: make(chan struct{})}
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
	<-m.queue.push()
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
		rw.resume = make(chan struct{})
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
		rw.drained = make(chan struct{})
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
	n    int
	zero chan struct{}
}

func (w *WaitGroup) Add(n int) {
	w.n += n
	if w.n < 0 {
		panic("sync: negative WaitGroup counter")
	}
	if w.n == 0 && w.zero != nil {
		close(w.zero)
		w.zero = nil
	}
}
func (w *WaitGroup) Done()       { w.Add(-1) }
func (w *WaitGroup) Go(f func()) { w.Add(1); go func() { defer w.Done(); f() }() }
func (w *WaitGroup) Wait() {
	if w.n == 0 {
		return
	}
	if w.zero == nil {
		w.zero = make(chan struct{})
	}
	<-w.zero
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
	w := c.wait.push()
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
}

func (m *Map) Load(key any) (value any, ok bool) {
	value, ok = m.entries[key]
	return
}
func (m *Map) Store(key, value any) {
	if m.entries == nil {
		m.entries = make(map[any]any)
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
func (m *Map) Delete(key any) { delete(m.entries, key) }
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
func (m *Map) Clear() { clear(m.entries) }
func (m *Map) Range(f func(key, value any) bool) {
	for key, value := range m.entries {
		if !f(key, value) {
			return
		}
	}
}
