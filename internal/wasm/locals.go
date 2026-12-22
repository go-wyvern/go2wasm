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

// CompactLocals reduces baseline compilation work for large Host functions.
// The incoming argument prefix and shadow memory slots are unchanged.
func CompactLocals(f *Function) {
	if len(f.Locals) < 16 {
		return
	}
	n := len(f.Params)
	s := localScan{spans: make([]localSpan, n+len(f.Locals)), region: 1}
	if _, ok := scanIndices(f.Code, &s); !ok {
		return
	}
	var types []byte
	var free [256][]int
	code := make(Buf, 0, len(f.Code))
	at := 0
	for _, u := range s.uses {
		if u.id < n {
			continue
		}
		r := &s.spans[u.id]
		kind := f.Locals[u.id-n]
		if r.slot == 0 {
			if slots := free[kind]; !r.pinned && len(slots) > 0 {
				r.slot = slots[len(slots)-1]
				free[kind] = slots[:len(slots)-1]
			} else {
				types = append(types, kind)
				r.slot = len(types)
			}
		}
		code = append(code, f.Code[at:u.start]...)
		code.Index(n + r.slot - 1)
		at = u.end
		if !r.pinned && r.last == u.start {
			free[kind] = append(free[kind], r.slot)
		}
	}
	f.Code = append(code, f.Code[at:]...)
	f.Locals = types
}
