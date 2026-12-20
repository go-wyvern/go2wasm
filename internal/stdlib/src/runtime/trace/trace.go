//go:build ignore

// Package trace records user annotations from one cooperative Wasm
// instance. It does not profile the host allocator or its scheduler.
package trace

import (
	"encoding/binary"
	"errors"
	"io"
	"time"
	"unsafe"
)

// Go 1.26 execution trace wire format (internal/trace/tracev2/events.go).
// One generation, one Wasm thread and one processor. No stack samples.
const (
	eventBatch    = 1
	stringsBatch  = 4
	stringEntry   = 5
	frequency     = 8
	procStatus    = 13
	goCreate      = 14
	goStart       = 16
	goStop        = 19
	goStatus      = 25
	taskBegin     = 40
	taskEnd       = 41
	regionBegin   = 42
	regionEnd     = 43
	logEvent      = 44
	syncBatch     = 50
	clockSnapshot = 51
	endGeneration = 52
)

type lane struct{ id, sequence uint64 }

type recorder struct {
	out     io.Writer
	buf     []byte
	start   time.Time
	tick    uint64
	dict    map[string]uint64
	current uint32
	lanes   map[uint32]lane
}

var active *recorder

func IsEnabled() bool { return active != nil }

func Start(w io.Writer) error {
	if active != nil {
		return errors.New("runtime error: tracing is already enabled")
	}
	if w == nil {
		return errors.New("trace: nil writer")
	}
	now := time.Now()
	g := currentTask()
	r := &recorder{
		out:   w,
		buf:   []byte("go 1.26 trace\x00\x00\x00"),
		start: now, tick: 1,
		dict:    make(map[string]uint64),
		current: g,
		lanes:   map[uint32]lane{g: {id: 1}},
	}
	r.batch(fields(syncBatch, frequency, 1e9, clockSnapshot, 0, r.tick, uint64(now.Unix()), uint64(now.Nanosecond())))
	r.event(procStatus, 0, 1)  // ProcRunning
	r.event(goStatus, 1, 0, 2) // GoRunning on M0
	active = r
	return nil
}

// Buffer the user annotations until Stop so an arbitrary writer cannot
// suspend a partially updated record or trigger recursive logging.
func Stop() {
	if r := active; r != nil {
		active = nil
		r.out.Write(append(r.buf, endGeneration))
	}
}

func fields(tag byte, args ...uint64) []byte {
	b := []byte{tag}
	for _, a := range args {
		b = binary.AppendUvarint(b, a)
	}
	return b
}

// Each record gets a separate batch to keep the 64 KiB wire limit
// independent of the number of events.
func (r *recorder) batch(record []byte) {
	r.buf = append(r.buf, fields(eventBatch, 1, 0, r.tick, uint64(len(record)))...)
	r.buf = append(r.buf, record...)
}

func (r *recorder) intern(s string) uint64 {
	if s == "" {
		return 0
	}
	if len(s) > 1024 { // tracev2.MaxEventTrailerDataSize
		s = s[:1024]
	}
	if id := r.dict[s]; id != 0 {
		return id
	}
	id := uint64(len(r.dict) + 1)
	r.dict[s] = id
	r.batch(append(fields(stringsBatch, stringEntry, id, uint64(len(s))), s...))
	return id
}

func (r *recorder) event(tag byte, args ...uint64) {
	// Consecutive annotations can have the same virtual time. Preserve
	// their ordering by advancing at least one nanosecond per record.
	tick := uint64(time.Since(r.start)) + 1
	if tick <= r.tick {
		tick = r.tick + 1
	}
	b := fields(tag, tick-r.tick)
	for _, a := range args {
		b = binary.AppendUvarint(b, a)
	}
	r.batch(b)
	r.tick = tick
}

// The task slot belongs to the cooperative scheduler (runtime.ActiveTask).
// Complementing its address avoids keeping completed tasks alive via the
// conservative collector. The synchronous entry has no allocated slot.
func currentTask() uint32 { return ^*(*uint32)(unsafe.Pointer(uintptr(104))) }

func recording() *recorder {
	r := active
	if r == nil {
		return nil
	}
	// Account for observed switches only. Log and region records must
	// refer to the task which emitted them, including across suspension.
	g := currentTask()
	if g != r.current {
		l, known := r.lanes[g]
		if !known {
			l.id = uint64(len(r.lanes)) + 1
			r.event(goCreate, l.id, 0, 0)
		}
		r.event(goStop, 0, 0)
		l.sequence++
		r.event(goStart, l.id, l.sequence)
		r.lanes[g] = l
		r.current = g
	}
	return r
}

func userTaskCreate(id, parentID uint64, taskType string) {
	if r := recording(); r != nil {
		r.event(taskBegin, id, parentID, r.intern(taskType), 0)
	}
}

func userTaskEnd(id uint64) {
	if r := recording(); r != nil {
		r.event(taskEnd, id, 0)
	}
}

func userRegion(id, mode uint64, name string) {
	if r := recording(); r != nil {
		tag := byte(regionBegin)
		if mode == regionEndCode {
			tag = regionEnd
		}
		r.event(tag, id, r.intern(name), 0)
	}
}

func userLog(id uint64, category, message string) {
	if r := recording(); r != nil {
		r.event(logEvent, id, r.intern(category), r.intern(message), 0)
	}
}
