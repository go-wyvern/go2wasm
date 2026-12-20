//go:build ignore

// The public runtime API is type-checked in the same SSA program as its
// callers. It reads the actual wasm32 allocator and optional trace data.
package runtime

import "unsafe"

func memoryPages() uint32
func traceTable() uintptr

// The Wasm export enters the runtime first when stacks are observable.
// The compiler resolves invokeMain to the program's own main function.
func main() { invokeMain() }
func invokeMain()

func word(p uintptr) uint32 { return *(*uint32)(unsafe.Pointer(p)) }

// Goexit follows the panic unwinder but has no recoverable payload.
// Using a real function also supports deferred and indirect calls.
func Goexit() {
	*(*uint32)(unsafe.Pointer(uintptr(pending))) = taskExit
}

// If the initial goroutine exited, other runnable goroutines can still
// finish the program. No work left is a deadlock, as for a blocked main.
func drainGoexit() {
	if word(104) != 0 || word(pending) != taskExit {
		return
	}
	*(*uint32)(unsafe.Pointer(uintptr(pending))) = 0
	q := word(120)
	if q == 0 {
		q = heapStatic
	}
	for {
		if word(uintptr(q+8)) == 0 {
			Breakpoint()
		}
		Gosched()
	}
}

func Version() string { return "go2wasm go1.26" }

// The portable heap has no spans, size classes, background GC or OS stacks.
// Only counters backed by this allocator have nonzero values.
type MemStats struct {
	Alloc, TotalAlloc, Sys                                             uint64
	Lookups, Mallocs, Frees                                            uint64
	HeapAlloc, HeapSys, HeapIdle, HeapInuse, HeapReleased, HeapObjects uint64
	StackInuse, StackSys                                               uint64
	MSpanInuse, MSpanSys, MCacheInuse, MCacheSys                       uint64
	BuckHashSys, GCSys, OtherSys                                       uint64
	NextGC, LastGC, PauseTotalNs                                       uint64
	PauseNs, PauseEnd                                                  [256]uint64
	NumGC, NumForcedGC                                                 uint32
	GCCPUFraction                                                      float64
	EnableGC, DebugGC                                                  bool
	BySize                                                             [61]struct {
		Size           uint32
		Mallocs, Frees uint64
	}
}

func ReadMemStats(m *MemStats) {
	*m = MemStats{}
	m.Sys = uint64(memoryPages()) * 65536
	m.Alloc = uint64(word(heapAllocated))
	m.TotalAlloc = uint64(word(heapTotal)) | uint64(word(heapTotal+4))<<32
	m.Mallocs = uint64(word(heapMallocs)) | uint64(word(heapMallocs+4))<<32
	m.Frees = uint64(word(heapFreed)) | uint64(word(heapFreedHigh))<<32
	m.HeapAlloc, m.HeapInuse = m.Alloc, m.Alloc
	m.HeapObjects = m.Mallocs - m.Frees
	m.HeapSys = m.Sys - uint64(word(heapBase))
	m.HeapIdle = m.HeapSys - m.HeapInuse
	m.StackSys = heapStack
	m.StackInuse = uint64(word(heapShadow)) - (uint64(word(heapBase)) - heapStack)
	m.OtherSys = m.Sys - m.HeapSys - m.StackSys
	m.LastGC = uint64(word(heapLastGC)) | uint64(word(heapLastGC+4))<<32
	m.NumGC = word(heapCycles)
	m.NumForcedGC = word(heapForced)
	m.NextGC = m.Alloc + uint64(word(heapBudget))
	m.EnableGC = true
}

// Trace PCs are opaque module-relative indices. Each record has an entry
// PC, source line and two byte ranges in the read-only module literal.
type Func struct {
	entry uintptr
	name  string
}

func (f *Func) Name() string {
	if f == nil {
		return ""
	}
	return f.name
}
func (f *Func) Entry() uintptr { return f.entry }
func (f *Func) FileLine(pc uintptr) (file string, line int) {
	fr := lookupPC(pc)
	if fr.Func == nil || f == nil || fr.Entry != f.entry {
		return "", 0
	}
	return fr.File, fr.Line
}

type Frame struct {
	PC       uintptr
	Func     *Func
	Function string
	File     string
	Line     int
	Entry    uintptr
}

// The top bit distinguishes a location PC from a raw function-table
// handle. CallersFrames uses the low bit for the return address. Only a
// handle from this module's current table generation can resolve here.
func lookupPC(pc uintptr) Frame {
	const sourcePC = 1 << 31
	base := traceTable()
	count := uintptr(word(base))
	group := uintptr(word(base + 4))
	rows := base + 8
	var r uintptr
	if pc&sourcePC != 0 {
		i := (pc &^ sourcePC) >> 1
		if i == 0 || i > count {
			return Frame{}
		}
		r = rows + (i-1)*24
	} else {
		if pc <= group {
			return Frame{}
		}
		// Handle lookup is only needed for reflect.Value.Pointer. Ordinary
		// stack walking keeps constant-time indexed source lookups.
		end := rows + count*24
		for r = rows; r < end && uintptr(word(r)) != pc-group; r += 24 {
		}
		if r == end {
			return Frame{}
		}
	}
	entry := uintptr(word(r))
	if entry&sourcePC == 0 {
		entry += group
	}
	name := unsafe.String((*byte)(unsafe.Pointer(base+uintptr(word(r+8)))), int(word(r+12)))
	file := unsafe.String((*byte)(unsafe.Pointer(base+uintptr(word(r+16)))), int(word(r+20)))
	return Frame{pc, &Func{entry, name}, name, file, int(word(r + 4)), entry}
}
func FuncForPC(pc uintptr) *Func { return lookupPC(pc).Func }

func Caller(skip int) (pc uintptr, file string, line int, ok bool) {
	p := uintptr(word(traceHead))
	for ; p != 0 && uintptr(word(p+8)) == traceTable() && skip >= 0; skip-- {
		p = uintptr(word(p))
	}
	if p == 0 || uintptr(word(p+8)) != traceTable() {
		return 0, "", 0, false
	}
	f := lookupPC(uintptr(word(p + 4)))
	return f.PC, f.File, f.Line, f.Func != nil
}

func Callers(skip int, pc []uintptr) int {
	p := uintptr(word(traceHead))
	for ; p != 0 && uintptr(word(p+8)) == traceTable() && skip > 0; skip-- {
		p = uintptr(word(p))
	}
	n := 0
	for ; p != 0 && uintptr(word(p+8)) == traceTable() && n < len(pc); p = uintptr(word(p)) {
		pc[n] = uintptr(word(p+4)) + 1
		n++
	}
	return n
}

type Frames struct{ pcs []uintptr }

func CallersFrames(callers []uintptr) *Frames { return &Frames{callers} }
func (f *Frames) Next() (frame Frame, more bool) {
	for len(f.pcs) > 0 {
		pc := f.pcs[0]
		f.pcs = f.pcs[1:]
		frame = lookupPC(pc - 1)
		if frame.Func != nil {
			return frame, len(f.pcs) > 0
		}
	}
	return Frame{}, false
}

// A cooperative task can inspect its running Wasm stack. Suspended tasks
// hold SSA continuations, not native frames.
func Stack(buf []byte, all bool) int {
	id := word(104)
	if id == 0 {
		id = 1
	}
	n := copy(buf, "goroutine "+decimalLength(int(id))+" [running]:\n")
	p := uintptr(word(uintptr(word(traceHead))))
	for ; p != 0 && uintptr(word(p+8)) == traceTable() && n < len(buf); p = uintptr(word(p)) {
		f := lookupPC(uintptr(word(p + 4)))
		n += copy(buf[n:], f.Function+"()\n\t"+f.File+":"+decimalLength(f.Line)+" +0x0\n")
	}
	return n
}

// NumGoroutine counts the root invocation plus owned scheduler tasks.
func NumGoroutine() int {
	q := word(120)
	if q == 0 {
		q = heapStatic
	}
	n := 1
	for p := word(uintptr(q)); p != 0; p = word(uintptr(p)) {
		n++
	}
	return n
}

// The compiler checks signatures and unwraps the two interface operands.
// Weak target addresses are complemented so the conservative heap scan
// will retain the closure but not its subject.
func SetFinalizer(obj, finalizer any)

type finalizer struct {
	next  *finalizer
	weak  uintptr
	ready unsafe.Pointer
	fn    func(unsafe.Pointer)
}

type finalizerTable [finalizerBuckets]*finalizer

func bindFinalizer(obj unsafe.Pointer, fn func(unsafe.Pointer)) {
	if uintptr(obj) < uintptr(word(heapBase)+heapHeader) || uintptr(obj) >= uintptr(word(heapEnd)) {
		panic("runtime.SetFinalizer: pointer outside heap")
	}
	// Hash the aligned address so registering many live objects does not
	// require walking every previously registered finalizer.
	root := (**finalizerTable)(unsafe.Pointer(uintptr(finalizerHead)))
	if *root == nil {
		if fn == nil {
			return
		}
		*root = new(finalizerTable)
	}
	key := uintptr(obj) >> 3
	head := &(*root)[(key^key>>8^key>>16)&(finalizerBuckets-1)]
	link := head
	for f := *head; f != nil; f = f.next {
		if f.weak == ^uintptr(obj) && f.ready == nil {
			if fn != nil {
				panic("runtime.SetFinalizer: finalizer already set")
			}
			*link = f.next
			return
		}
		link = &f.next
	}
	if fn != nil {
		f := &finalizer{next: *head, weak: ^uintptr(obj), fn: fn}
		*head = f
	}
}

// Schedule after sweeping, never during mark. A synchronous caller pumps
// the ready queue, while a task yields normally at its next safe point.
func runFinalizers() {
	runCleanups()
	table := *(**finalizerTable)(unsafe.Pointer(uintptr(finalizerHead)))
	if table == nil {
		return
	}
	for i := 0; i < finalizerBuckets; i++ {
		for {
			link := &table[i]
			for *link != nil && (*link).ready == nil {
				link = &(*link).next
			}
			if *link == nil {
				break
			}
			f := *link
			*link = f.next
			go f.fn(f.ready)
			if word(104) == 0 {
				Gosched()
			}
		}
	}
}

// A handle must not retain its callback or its argument. Non-zero size
// gives each registration an identity independent of the subject address.
type Cleanup struct{ id *byte }
type cleanupRecord struct {
	next *cleanupRecord
	weak uintptr // complemented subject address, zero once queued
	id   *byte
	call func()
}

func cleanupRoot() **cleanupRecord {
	return (**cleanupRecord)(unsafe.Pointer(uintptr(cleanupHead)))
}

func AddCleanup[T, S any](ptr *T, cleanup func(S), arg S) Cleanup {
	if ptr == nil || cleanup == nil {
		panic("runtime.AddCleanup: nil pointer or cleanup")
	}
	if any(arg) == any(ptr) {
		panic("runtime.AddCleanup: ptr is equal to arg")
	}
	return registerCleanup(unsafe.Pointer(ptr), func() { cleanup(arg) })
}

func registerCleanup(ptr unsafe.Pointer, call func()) Cleanup {
	if uintptr(ptr) < uintptr(word(heapBase)+heapHeader) || uintptr(ptr) >= uintptr(word(heapEnd)) {
		panic("runtime.AddCleanup: pointer outside heap")
	}
	root := cleanupRoot()
	id := new(byte)
	*root = &cleanupRecord{next: *root, weak: ^uintptr(ptr), id: id, call: call}
	KeepAlive(ptr)
	return Cleanup{id}
}

func (c Cleanup) Stop() {
	for link := cleanupRoot(); *link != nil; link = &(*link).next {
		if (*link).id == c.id {
			*link = (*link).next
			return
		}
	}
}

func runCleanups() {
	for {
		link := cleanupRoot()
		for *link != nil && (*link).weak != 0 {
			link = &(*link).next
		}
		if *link == nil {
			return
		}
		f := *link
		*link = f.next
		go f.call()
		if word(104) == 0 {
			Gosched()
		}
	}
}

// Collection is a scheduler safe point. Give runnable goroutines a turn
// before tracing their roots. Event callbacks must finish their current
// dispatch unless they explicitly suspend or block.
func GC() {
	if task := word(104); task == 0 || word(uintptr(task+modeOffset))&spawnedTask != 0 {
		Gosched()
	}
	forceCollect()
}
