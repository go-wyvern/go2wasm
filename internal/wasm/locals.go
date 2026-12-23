package wasm

// Reuse a register only if every read follows a write with no intervening
// control-flow entry. Branch targets are after end, else and at loop heads.
// A branch exiting a region can't carry a reused value into another region.
type localSpan struct {
	written, last, slot int
	nextFree            int
	pinned              bool
}

type localUse struct{ start, end, id int }

type localScan struct {
	free          [256]int // one-based index of the last released span for each type
	spans         []localSpan
	uses          []localUse
	region, count int
}

func (s *localScan) visit(op byte, start, end, id int) {
	r := &s.spans[id]
	if op == LocalGet {
		if r.written != s.region {
			r.pinned = true
		}
	} else {
		r.written = s.region
	}
	r.last = start
	if s.count == len(s.uses) {
		s.uses = append(s.uses, localUse{})
		s.uses = s.uses[:cap(s.uses)]
	}
	use := &s.uses[s.count]
	use.start, use.end, use.id = start, end, id
	s.count++
}

// CompactLocals reduces baseline compilation work for large functions.
// The incoming argument prefix and shadow memory slots are unchanged.
func CompactLocals(f *Function) {
	var scan localScan
	scan.compact(f)
}

// CompactModuleLocals reuses temporary index and liveness storage across
// functions. The rewritten instructions and local types stay with each body.
func CompactModuleLocals(functions []Function) {
	var scan localScan
	for i := range functions {
		scan.compact(&functions[i])
	}
}

func (s *localScan) compact(f *Function) {
	if s.begin(f) {
		if _, ok := scanIndices(f.Code, s, nil); ok {
			s.rewrite(f, nil)
		}
	}
}

func (s *localScan) begin(f *Function) bool {
	if len(f.Locals) < 16 {
		return false
	}
	n := len(f.Params)
	size := n + len(f.Locals)
	if size > cap(s.spans) {
		s.spans = make([]localSpan, size)
	} else {
		s.spans = s.spans[:size]
		clear(s.spans)
	}
	s.region = 1
	s.count = 0
	return true
}

// Offsets in refs still refer to the original code. Only local instructions
// are replaced, so all reference operands lie in the verbatim spans.
func (s *localScan) rewrite(f *Function, refs []codeIndex) {
	n := len(f.Params)
	types := make([]byte, 0, len(f.Locals))
	code := make(Buf, 0, len(f.Code))
	at, next := 0, 0
	for i := 0; i < s.count; i++ {
		u := &s.uses[i]
		if u.id < n {
			continue
		}
		for next < len(refs) {
			ref := &refs[next]
			if ref.start >= u.start {
				break
			}
			ref.start += len(code) - at
			ref.end += len(code) - at
			next++
		}
		r := &s.spans[u.id]
		kind := f.Locals[u.id-n]
		if r.slot == 0 {
			if head := s.free[kind]; !r.pinned && head != 0 {
				// The previous owner is dead. Its span can hold the
				// free-list link without allocating a stack per type.
				owner := &s.spans[head-1]
				r.slot = owner.slot
				s.free[kind] = owner.nextFree
			} else {
				types = append(types, kind)
				r.slot = len(types)
			}
		}
		// A store immediately reloaded by the next instruction can leave
		// its operand on the stack. Preserve the write for any later use,
		// including a read reached through a loop back edge.
		if i+1 < s.count && f.Code[u.start-1] == LocalSet &&
			s.uses[i+1].start == u.end+1 && s.uses[i+1].id == u.id && f.Code[u.end] == LocalGet {
			code = append(code, f.Code[at:u.start-1]...)
			i++
			u = &s.uses[i]
			if r.pinned || r.last != u.start {
				code.Op(LocalTee)
				code.Index(n + r.slot - 1)
			}
		} else {
			code = append(code, f.Code[at:u.start]...)
			if slot := n + r.slot - 1; slot < 128 {
				code = append(code, byte(slot))
			} else {
				code.Index(slot)
			}
		}
		at = u.end
		if !r.pinned && r.last == u.start {
			r.nextFree = s.free[kind]
			s.free[kind] = u.id + 1
		}
	}
	for ; next < len(refs); next++ {
		ref := &refs[next]
		ref.start += len(code) - at
		ref.end += len(code) - at
	}
	f.Code = append(code, f.Code[at:]...)
	// All available slots refer to types assigned in this body.
	for _, kind := range types {
		s.free[kind] = 0
	}
	f.Locals = types
}
