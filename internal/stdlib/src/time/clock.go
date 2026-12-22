//go:build ignore

package time

import (
	"runtime"
	"unsafe"
)

// Advertise a clock to the SDK without adding an import to raw Wasm.
// This marker lives in the reserved runtime prefix, outside the heap.
func init() { *(*uint32)(unsafe.Pointer(uintptr(228))) = 0x54494d45 }

// Standalone Wasm has no system imports. The SDK seeds this shared word
// with Unix nanoseconds before entering a module. Raw Wasm starts at the
// Unix epoch unless its embedder sets a different origin. A single clock
// serves the host and guests, advancing cooperatively at timer deadlines.
func clock() *int64 {
	if bubble := runtime.BubbleClock(); bubble != nil {
		return (*int64)(bubble)
	}
	return systemClock()
}

func systemClock() *int64 { return (*int64)(unsafe.Pointer(uintptr(232))) }

// wallNow is replaced with a system-clock import only when WallClock is
// requested. Raw Wasm and the default compiler keep the virtual fallback.
func wallNow() int64 { return *clock() }

// A timer may move virtual time ahead of the imported clock. Keep the
// lead when sampling elapsed wall time after that jump. In virtual-only
// builds wallNow reads systemClock itself, so the offset stays zero.
var wallOffset int64

func nowNanos() int64 {
	var now int64
	if bubble := runtime.BubbleClock(); bubble != nil {
		now = *(*int64)(bubble)
	} else {
		current := systemClock()
		now = wallNow()
		if now > 1<<63-1-wallOffset {
			now = 1<<63 - 1
		} else {
			now += wallOffset
		}
		if *current > now {
			now = *current
		} else {
			*current = now
		}
	}
	return now
}

func Now() Time {
	now := nowNanos()
	// Normalize Unix nanoseconds before constructing the result. The
	// caller can then supply the storage for this non-escaping Time.
	sec, nsec := now/1e9, now%1e9
	if nsec < 0 {
		sec--
		nsec += 1e9
	}
	wall, ext, loc := uint64(nsec), sec+unixToInternal, Local
	return Time{wall, ext, loc}
}

func Since(t Time) Duration {
	// The portable wall clock carries no monotonic field. In the common
	// Unix-nanosecond range, compute the signed difference directly.
	now := nowNanos()
	const bound = int64(maxDuration / Second)
	sec := t.ext + internalToUnix
	if t.wall&hasMonotonic == 0 && -bound < sec && sec < bound {
		then := sec*1e9 + int64(t.wall)
		d := now - then
		if (now^then) >= 0 || (now^d) >= 0 {
			return Duration(d)
		}
		if now < 0 {
			return minDuration
		}
		return maxDuration
	}
	return Unix(0, now).Sub(t)
}
func Until(t Time) Duration { return t.Sub(Now()) }

func Sleep(d Duration) {
	if d > 0 {
		<-After(d)
	}
}

// A single task services the pending deadlines in increasing order. No
// channel operation can yield while the linked list is being changed.
type alarm struct {
	when   int64
	period Duration
	ch     chan Time
	f      func()
	next   *alarm
	queue  *alarmQueue
}

type alarmQueue struct {
	first   *alarm
	running bool
	bubble  uintptr
}

var defaultQueue alarmQueue
var bubbleQueues map[uintptr]*alarmQueue

func timerQueue() *alarmQueue {
	bubble := runtime.CurrentBubble()
	if bubble == 0 {
		return &defaultQueue
	}
	if bubbleQueues == nil {
		bubbleQueues = make(map[uintptr]*alarmQueue)
	}
	q := bubbleQueues[bubble]
	if q == nil {
		q = &alarmQueue{bubble: bubble}
		bubbleQueues[bubble] = q
	}
	return q
}

func (q *alarmQueue) clock() *int64 {
	if q.bubble != 0 {
		return (*int64)(unsafe.Pointer(q.bubble))
	}
	return systemClock()
}

func (a *alarm) checkBubble() {
	if a.queue.bubble != 0 && a.queue.bubble != runtime.CurrentBubble() {
		panic("time: timer operation from outside its bubble")
	}
}

// ReleaseBubble is called after a synctest root and all its goroutines have
// exited. Timer values kept by the caller retain their original association.
func ReleaseBubble(bubble uintptr) {
	delete(bubbleQueues, bubble)
}

func (a *alarm) schedule(d Duration) {
	a.checkBubble()
	q := a.queue
	now := *q.clock()
	if d <= 0 && a.ch != nil {
		a.ch <- Unix(0, now)
		return
	}
	a.when = now
	if d > 0 {
		a.when += int64(d)
		if a.when < now {
			a.when = 1<<63 - 1
		}
	}
	p := &q.first
	for *p != nil && (*p).when <= a.when {
		p = &(*p).next
	}
	a.next, *p = *p, a
	if !q.running {
		q.running = true
		var bubble uintptr
		if q.bubble == 0 {
			bubble = runtime.LeaveBubble()
		}
		go q.deliver()
		runtime.RestoreBubble(bubble)
	}
}

func (a *alarm) cancel() bool {
	a.checkBubble()
	active := false
	for p := &a.queue.first; *p != nil; p = &(*p).next {
		if *p == a {
			*p, a.next = a.next, nil
			active = true
			break
		}
	}
	// Once Stop or Reset returns, a receive cannot observe an old tick.
	if len(a.ch) != 0 {
		<-a.ch
		active = true
	}
	return active
}

func (q *alarmQueue) deliver() {
	if q.bubble != 0 {
		runtime.BubbleTimerTask()
	}
	for q.first != nil {
		if q.bubble != 0 {
			next := q.first
			for next != nil && len(next.ch) != 0 {
				next = next.next
			}
			due := next != nil && next.when <= *q.clock()
			runtime.BubbleTimerReady(due)
			if runtime.BubbleFinished() && !due {
				q.first = nil
				break
			}
		}
		// Other ready goroutines can install earlier deadlines or cancel
		// this one before the virtual clock advances.
		runtime.Gosched()
		// Pending ticks stay readable. Skip full ticker channels so a
		// long Sleep need not simulate every intervening dropped tick.
		p := &q.first
		for *p != nil && len((*p).ch) != 0 {
			p = &(*p).next
		}
		a := *p
		if a == nil {
			continue
		}
		if q.bubble != 0 && a.when > *q.clock() && !runtime.BubbleCanAdvance() {
			continue
		}
		*p, a.next = a.next, nil
		when := a.when
		if *q.clock() < when {
			*q.clock() = when
			if q.bubble == 0 {
				if raw := wallNow(); raw >= 0 && raw < when {
					wallOffset = when - raw
				}
			}
		}
		if a.period > 0 {
			// Coalesce overdue ticks while preserving the original phase.
			missed := uint64(*q.clock()) - uint64(when)
			late := Duration(missed % uint64(a.period))
			when = *q.clock() - int64(late)
			a.schedule(a.period - late)
		}
		if a.ch == nil {
			go a.f()
		} else {
			// A slow ticker receiver can miss a tick.
			select {
			case a.ch <- Unix(0, when):
			default:
			}
		}
	}
	q.running = false
}

type Timer struct {
	C <-chan Time
	a *alarm
}

func NewTimer(d Duration) *Timer {
	a := &alarm{ch: make(chan Time, 1), queue: timerQueue()}
	a.schedule(d)
	return &Timer{C: a.ch, a: a}
}

func After(d Duration) <-chan Time { return NewTimer(d).C }

func AfterFunc(d Duration, f func()) *Timer {
	a := &alarm{f: f, queue: timerQueue()}
	a.schedule(d)
	return &Timer{a: a}
}

func (t *Timer) Stop() bool {
	if t.a == nil {
		panic("time: Stop called on uninitialized Timer")
	}
	return t.a.cancel()
}

func (t *Timer) Reset(d Duration) bool {
	if t.a == nil {
		panic("time: Reset called on uninitialized Timer")
	}
	active := t.a.cancel()
	t.a.schedule(d)
	return active
}

type Ticker struct {
	C <-chan Time
	a *alarm
}

func NewTicker(d Duration) *Ticker {
	if d <= 0 {
		panic("non-positive interval for NewTicker")
	}
	a := &alarm{ch: make(chan Time, 1), period: d, queue: timerQueue()}
	a.schedule(d)
	return &Ticker{C: a.ch, a: a}
}

func Tick(d Duration) <-chan Time {
	if d <= 0 {
		return nil
	}
	return NewTicker(d).C
}

func (t *Ticker) Stop() {
	if t.a != nil {
		t.a.cancel()
	}
}

func (t *Ticker) Reset(d Duration) {
	if d <= 0 {
		panic("non-positive interval for Ticker.Reset")
	}
	if t.a == nil {
		panic("time: Reset called on uninitialized Ticker")
	}
	t.a.cancel()
	t.a.period = d
	t.a.schedule(d)
}
