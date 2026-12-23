package codegen

// Only per-function analysis uses these slices. The module owns the emitted
// instructions, signatures and local declarations and must keep them intact.
type bodyBuffers struct {
	roots              shadowSlots
	starts, faultExits []int
	live               []savedLocal
	ephemeral          []bool
}

func (e *emitter) releaseBuffers() bodyBuffers {
	e.roots.reset()
	e.faultExits = e.faultExits[:0]
	e.live = e.live[:0]
	return e.bodyBuffers
}

func resizeBodyBuffer[T any](b []T, n int) []T {
	if n > cap(b) {
		return make([]T, n, max(n, 2*cap(b)))
	}
	return b[:n]
}

// Local numbers are dense. Store the end of each four-byte shadow slot,
// leaving zero for scalars and references that need no GC mirror.
type shadowSlots struct {
	ends  []uint32
	bytes int
}

func (r *shadowSlots) reset() {
	r.ends = r.ends[:0]
	r.bytes = 0
}

func (r *shadowSlots) add(id int) {
	if id >= len(r.ends) {
		n := len(r.ends)
		if id >= cap(r.ends) {
			buf := make([]uint32, id+1, max(16, id+1, 2*cap(r.ends)))
			copy(buf, r.ends)
			r.ends = buf
		} else {
			r.ends = r.ends[:id+1]
			clear(r.ends[n:])
		}
	}
	r.bytes += 4
	r.ends[id] = uint32(r.bytes)
}

func (r *shadowSlots) has(id int) bool {
	return uint(id) < uint(len(r.ends)) && r.ends[id] != 0
}

func (r *shadowSlots) lookup(id int) (int, bool) {
	if !r.has(id) {
		return 0, false
	}
	return r.offset(id), true
}

func (r *shadowSlots) offset(id int) int { return int(r.ends[id]) - 4 }

// Removal happens only during analysis. Compact before adding more roots
// or using offsets to generate code.
func (r *shadowSlots) remove(id int) {
	if id < len(r.ends) {
		r.ends[id] = 0
	}
}

func (r *shadowSlots) compact() {
	r.bytes = 0
	for id, end := range r.ends {
		if end != 0 {
			r.bytes += 4
			r.ends[id] = uint32(r.bytes)
		}
	}
}
