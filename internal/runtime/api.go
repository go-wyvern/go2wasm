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

// Only explicitly mounted programs see a Go tree. Keep the mount path
// independent of the host directory so the compiled bytes are reusable.
func hasGOROOT() uint32 { return 0 }

func GOROOT() string {
	if hasGOROOT() != 0 {
		return "/goroot"
	}
	return ""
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
	m.StackSys = uint64(word(shadowCapacity))
	if m.StackSys == 0 {
		m.StackSys = heapStack
	} // Hosts built before variable shadow reservations.
	m.StackInuse = uint64(word(heapShadow)) - (uint64(word(heapBase)) - m.StackSys)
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
func pcRow(pc uintptr) uintptr {
	const sourcePC = 1 << 31
	base := traceTable()
	count := uintptr(word(base))
	group := uintptr(word(base + 4))
	rows := base + 8
	var r uintptr
	if pc&sourcePC != 0 {
		i := (pc &^ sourcePC) >> 1
		if i == 0 || i > count {
			return 0
		}
		r = rows + (i-1)*24
	} else {
		if pc <= group {
			return 0
		}
		// Handle lookup is only needed for reflect.Value.Pointer. Ordinary
		// stack walking keeps constant-time indexed source lookups.
		end := rows + count*24
		for r = rows; r < end && uintptr(word(r)) != pc-group; r += 24 {
		}
		if r == end {
			return 0
		}
	}
	return r
}

func lookupPC(pc uintptr) Frame {
	const sourcePC = 1 << 31
	r := pcRow(pc)
	if r == 0 {
		return Frame{}
	}
	base := traceTable()
	group := uintptr(word(base + 4))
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

// Write directly to the caller's buffer. In particular a short Stack
// request should not allocate a frame, strings or a slice per field.
func stackText(buf []byte, n int, s string) int {
	return n + copy(buf[n:], s)
}

func stackUint(buf []byte, n int, value uint32) int {
	divisor := uint32(1)
	for divisor <= value/10 {
		divisor *= 10
	}
	for divisor != 0 && n < len(buf) {
		buf[n] = '0' + byte(value/divisor)
		value %= divisor
		divisor /= 10
		n++
	}
	return n
}

// Trace table names are already stored as bytes in the module's static data.
// Copy only the prefix that fits, without materializing a Go string header.
func stackName(buf []byte, n int, base, field uintptr) int {
	src := base + uintptr(word(field))
	length := min(int(word(field+4)), len(buf)-n)
	if length == 0 {
		return n
	}
	return n + copy(buf[n:], unsafe.Slice((*byte)(unsafe.Pointer(src)), length))
}

// Keep a private copy of the last formatted stack prefix. Only the
// current task and its first frame contribute to this prefix. Later
// frames may differ even at the same call site.
var stackPrefix [128]byte
var prefixN int
var prefixID, prefixPC uint32

// GoroutineID returns the same task identifier printed by Stack.
// This go2wasm extension is intended for instrumentation; identifiers can
// be recycled after a task finishes.
func GoroutineID() uint64 {
	id := word(104)
	if id == 0 {
		id = 1
	}
	return uint64(id)
}

// A cooperative task can inspect its running Wasm stack. Suspended tasks
// hold SSA continuations, not native frames.
func Stack(buf []byte, all bool) int {
	id := uint32(GoroutineID())
	base := traceTable()
	p := uintptr(word(uintptr(word(traceHead))))
	hasFrame := p != 0 && uintptr(word(p+8)) == base
	if hasFrame && prefixID == id && prefixPC == word(p+4) && len(buf) <= prefixN {
		return copy(buf, stackPrefix[:])
	}
	n := copy(buf, "goroutine ")
	n = stackUint(buf, n, id)
	n = stackText(buf, n, " [running]:\n")
	first := p
	for ; n < len(buf) && p != 0 && uintptr(word(p+8)) == base; p = uintptr(word(p)) {
		r := pcRow(uintptr(word(p + 4)))
		if r == 0 {
			n = stackText(buf, n, "()\n\t:0 +0x0\n")
			continue
		}
		n = stackName(buf, n, base, r+8)
		n = stackText(buf, n, "()\n\t")
		if n < len(buf) {
			n = stackName(buf, n, base, r+16)
			n = stackText(buf, n, ":")
			n = stackUint(buf, n, word(r+4))
			n = stackText(buf, n, " +0x0\n")
		}
		if p == first {
			prefixN = min(len(stackPrefix), n)
			copy(stackPrefix[:], buf[:prefixN])
			prefixID = id
			prefixPC = word(p + 4)
		}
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

// Grow by load factor. The collector reads the slice's base and length
// directly from the first two words during the weak-reference pass.
type finalizerTable struct {
	buckets []*finalizer
	count   int
}

func finalizerIndex(obj uintptr, n int) int {
	k := obj >> 3
	return int((k ^ k>>8 ^ k>>16) & uintptr(n-1))
}

func (t *finalizerTable) grow() {
	dst := make([]*finalizer, 2*len(t.buckets))
	for _, f := range t.buckets {
		for f != nil {
			next := f.next
			i := finalizerIndex(^f.weak, len(dst))
			f.next = dst[i]
			dst[i] = f
			f = next
		}
	}
	t.buckets = dst
}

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
		*root = &finalizerTable{buckets: make([]*finalizer, finalizerBuckets)}
	}
	table := *root
	if fn != nil && table.count >= len(table.buckets)*2 {
		table.grow()
	}
	head := &table.buckets[finalizerIndex(uintptr(obj), len(table.buckets))]
	link := head
	for f := *head; f != nil; f = f.next {
		if f.weak == ^uintptr(obj) && f.ready == nil {
			if fn != nil {
				panic("runtime.SetFinalizer: finalizer already set")
			}
			*link = f.next
			table.count--
			return
		}
		link = &f.next
	}
	if fn != nil {
		f := &finalizer{next: *head, weak: ^uintptr(obj), fn: fn}
		*head = f
		table.count++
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
	for i := 0; i < len(table.buckets); i++ {
		for {
			link := &table.buckets[i]
			for *link != nil && (*link).ready == nil {
				link = &(*link).next
			}
			if *link == nil {
				break
			}
			f := *link
			*link = f.next
			table.count--
			bubble := LeaveBubble()
			go f.fn(f.ready)
			RestoreBubble(bubble)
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
		bubble := LeaveBubble()
		go f.call()
		RestoreBubble(bubble)
		if word(104) == 0 {
			Gosched()
		}
	}
}

// Weak records contain only complemented words. The registry must not keep
// either its records or their subjects alive; a weak.Pointer owns the record
// through its ordinary unsafe.Pointer handle. Holding a dead record preserves
// identity even if the subject address is allocated to another object later.
type weakRecord struct {
	next   uintptr
	target uintptr
}

func RegisterWeakPointer(ptr unsafe.Pointer) unsafe.Pointer {
	if ptr == nil {
		return nil
	}
	if word(weakHead)&1 == 0 {
		panic("weak: host runtime does not support weak pointers")
	}
	encoded := ^uintptr(ptr)
	for r := (*weakRecord)(unsafe.Pointer(uintptr(word(weakHead) &^ 7))); r != nil; r = (*weakRecord)(unsafe.Pointer(^r.next)) {
		if r.target == encoded {
			KeepAlive(ptr)
			return unsafe.Pointer(r)
		}
	}
	// Allocate before reading the current registry head. Allocation may
	// collect and unlink unused records, so an earlier encoded head could
	// become stale before this record is published.
	r := new(weakRecord)
	r.next = ^uintptr(word(weakHead) &^ 7)
	r.target = encoded
	*(*uint32)(unsafe.Pointer(uintptr(weakHead))) = uint32(uintptr(unsafe.Pointer(r))) | word(weakHead)&7
	KeepAlive(ptr)
	return unsafe.Pointer(r)
}

func MakeStrongFromWeak(handle unsafe.Pointer) unsafe.Pointer {
	if handle == nil {
		return nil
	}
	if word(weakHead)&1 == 0 {
		panic("weak: host runtime does not support weak pointers")
	}
	target := (*weakRecord)(handle).target
	if target == 0 {
		return nil
	}
	return unsafe.Pointer(^target)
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

// The emitter maps this variable to the shared allocation interval.
var MemProfileRate int

type StackRecord struct{ Stack0 [32]uintptr }

func (r *StackRecord) Stack() []uintptr {
	n := 0
	for n < len(r.Stack0) && r.Stack0[n] != 0 {
		n++
	}
	return r.Stack0[:n]
}

// The scalar profiler updates these four counters directly. Keep the
// wasm32 layout in sync with profile.go.
type MemProfileRecord struct {
	AllocBytes, FreeBytes, AllocObjects, FreeObjects int64
	Stack0                                           [32]uintptr
}

func (r *MemProfileRecord) InUseBytes() int64   { return r.AllocBytes - r.FreeBytes }
func (r *MemProfileRecord) InUseObjects() int64 { return r.AllocObjects - r.FreeObjects }
func (r *MemProfileRecord) Stack() []uintptr {
	return (*StackRecord)(unsafe.Pointer(&r.Stack0)).Stack()
}

func MemProfile(p []MemProfileRecord, inuseZero bool) (int, bool) {
	base := uintptr(word(profileBase))
	if base == 0 {
		return 0, true
	}
	// A profile read must not sample its own result copies. No scheduling
	// point occurs during the count and fill passes.
	prev := MemProfileRate
	MemProfileRate = 0
	n := 0
	for pass := 0; pass < 2; pass++ {
		n = 0
		for i := uintptr(0); i < profileSlots; i++ {
			r := (*MemProfileRecord)(unsafe.Pointer(base + i*profileStride))
			if r.AllocObjects == 0 || !inuseZero && r.AllocObjects == r.FreeObjects {
				continue
			}
			if pass != 0 {
				p[n] = *r
			}
			n++
		}
		if n > len(p) {
			break
		}
	}
	MemProfileRate = prev
	return n, n <= len(p)
}
