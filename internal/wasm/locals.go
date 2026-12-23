package wasm

// Reuse a register only if every read follows a write with no intervening
// control-flow entry. Branch targets are after end, else and at loop heads.
// A branch exiting a region can't carry a reused value into another region.
type localSpan struct {
	written, last, slot int
	pinned              bool
}

type localUse struct{ start, end, id int }

type localScan struct {
	free   [256][]int
	spans  []localSpan
	uses   []localUse
	region int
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
	s.uses = append(s.uses, localUse{start, end, id})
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
	if len(f.Locals) < 16 {
		return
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
	s.uses = s.uses[:0]
	if _, ok := scanIndices(f.Code, s); !ok {
		return
	}
	types := make([]byte, 0, len(f.Locals))
	code := make(Buf, 0, len(f.Code))
	at := 0
	for i := 0; i < len(s.uses); i++ {
		u := &s.uses[i]
		if u.id < n {
			continue
		}
		r := &s.spans[u.id]
		kind := f.Locals[u.id-n]
		if r.slot == 0 {
			if slots := s.free[kind]; !r.pinned && len(slots) > 0 {
				r.slot = slots[len(slots)-1]
				s.free[kind] = slots[:len(slots)-1]
			} else {
				types = append(types, kind)
				r.slot = len(types)
			}
		}
		// A store immediately reloaded by the next instruction can leave
		// its operand on the stack. Preserve the write for any later use,
		// including a read reached through a loop back edge.
		if i+1 < len(s.uses) && f.Code[u.start-1] == LocalSet &&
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
			s.free[kind] = append(s.free[kind], r.slot)
		}
	}
	f.Code = append(code, f.Code[at:]...)
	// All available slots refer to types assigned in this body.
	for _, kind := range types {
		if len(s.free[kind]) != 0 {
			s.free[kind] = s.free[kind][:0]
		}
	}
	f.Locals = types
}
