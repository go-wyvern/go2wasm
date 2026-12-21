//go:build ignore

package time

import (
	"runtime"
	"unsafe"
)

// Advertise a clock to the SDK without adding an import to raw Wasm.
// This marker lives in the reserved runtime prefix, outside the heap.
const realtimeClock = 0x54494d52

func clockMode() *uint32 { return (*uint32)(unsafe.Pointer(uintptr(228))) }

func init() {
	if *clockMode() != realtimeClock {
		*clockMode() = 0x54494d45
	}
}

// The JS host may opt in before package initialization. Other modules
// retain the cooperative clock and do not need a system import.
func sampleClock()

func readClock() int64 {
	if *clockMode() == realtimeClock {
		sampleClock()
	}
	return *clock()
}

// Standalone Wasm has no system imports. The SDK seeds this shared word
// with Unix nanoseconds before entering a module. Raw Wasm starts at the
// Unix epoch unless its embedder sets a different origin. A single clock
// serves the host and guests, advancing cooperatively at timer deadlines.
func clock() *int64 {
	return (*int64)(unsafe.Pointer(uintptr(232)))
}

func Now() Time { return Unix(0, readClock()) }

func Since(t Time) Duration { return Now().Sub(t) }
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
}

var first *alarm
var running bool

func (a *alarm) schedule(d Duration) {
	now := readClock()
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
	p := &first
	for *p != nil && (*p).when <= a.when {
		p = &(*p).next
	}
	a.next, *p = *p, a
	if !running {
		running = true
		go deliver()
	}
}

func (a *alarm) cancel() bool {
	active := false
	for p := &first; *p != nil; p = &(*p).next {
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

func deliver() {
	for first != nil {
		// Other ready goroutines can install earlier deadlines or cancel
		// this one before the virtual clock advances.
		runtime.Gosched()
		// Pending ticks stay readable. Skip full ticker channels so a
		// long Sleep need not simulate every intervening dropped tick.
		p := &first
		for *p != nil && len((*p).ch) != 0 {
			p = &(*p).next
		}
		a := *p
		if a == nil {
			continue
		}
		*p, a.next = a.next, nil
		when := a.when
		if *clock() < when {
			*clock() = when
		}
		if a.period > 0 {
			// Coalesce overdue ticks while preserving the original phase.
			missed := uint64(*clock()) - uint64(when)
			late := Duration(missed % uint64(a.period))
			when = *clock() - int64(late)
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
	running = false
}

type Timer struct {
	C <-chan Time
	a *alarm
}

func NewTimer(d Duration) *Timer {
	a := &alarm{ch: make(chan Time, 1)}
	a.schedule(d)
	return &Timer{C: a.ch, a: a}
}

func After(d Duration) <-chan Time { return NewTimer(d).C }

func AfterFunc(d Duration, f func()) *Timer {
	a := &alarm{f: f}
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
	a := &alarm{ch: make(chan Time, 1), period: d}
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
