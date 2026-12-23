package wasm

import "encoding/binary"

type codeIndex struct {
	start, end, index int
	typ, signed       bool
}

// CompactImports removes unused function imports while preserving the shared
// table's entry order, exports and every referenced function signature. An
// instruction outside the supported core subset leaves the module unchanged.
func CompactImports(m *Module) {
	compactImports(m, nil)
}

// CompactGuest uses the same instruction boundaries for local liveness
// and import references. The local pass is independent for each body.
// Share only after both rewrites have produced their final register IDs.
func CompactGuest(m *Module) {
	if len(m.Imports) == 0 {
		CompactModuleLocals(m.Functions)
	} else {
		var scan localScan
		compactImports(m, &scan)
	}
	ShareBodies(m)
}

func compactImports(m *Module, scan *localScan) {
	if len(m.Imports) == 0 {
		return
	}
	oldImports, oldFunctions := len(m.Imports), len(m.Imports)+len(m.Functions)
	used := make([]bool, oldImports)
	mark := func(index int) bool {
		if index < 0 || index >= oldFunctions {
			return false
		}
		if index < oldImports {
			used[index] = true
		}
		return true
	}
	for i, fn := range m.Imports {
		used[i] = fn.ReExport
	}
	if m.Start != nil && !mark(*m.Start) {
		return
	}
	for _, index := range m.Declared {
		if !mark(index) {
			return
		}
	}
	// Keep all references in a single arena. Index ranges remain valid
	// when append moves the backing array.
	ends := make([]int, len(m.Functions)+1)
	// Reserve a modest fraction of the byte stream. Calls have at
	// least one immediate, and typically load their operands first.
	capacity := 0
	for i := range m.Functions {
		capacity += len(m.Functions[i].Code) / 24
	}
	references := make([]codeIndex, 0, capacity)
	for i := range m.Functions {
		fn := &m.Functions[i]
		var locals *localScan
		if scan != nil && scan.begin(fn) {
			locals = scan
		}
		var ok bool
		references, ok = scanIndices(fn.Code, locals, references)
		if !ok {
			return
		}
		ends[i+1] = len(references)
		refs := references[ends[i]:]
		for j := range refs {
			ref := &refs[j]
			if !ref.typ && !mark(ref.index) || ref.typ && ref.index >= oldFunctions+len(m.Types) {
				return
			}
		}
		if locals != nil {
			locals.rewrite(fn, refs)
		}
	}
	var imports []Function
	functions := make([]int, oldFunctions)
	for i := range functions {
		functions[i] = -1
	}
	for i, fn := range m.Imports {
		if used[i] {
			functions[i] = len(imports)
			imports = append(imports, fn)
		}
	}
	if len(imports) == oldImports {
		return
	}
	for i := range m.Functions {
		functions[oldImports+i] = len(imports) + i
	}
	types := append([]Function(nil), m.Types...)
	typeIndices := make([]int, oldFunctions+len(m.Types))
	copy(typeIndices, functions)
	for i := range m.Types {
		typeIndices[oldFunctions+i] = len(imports) + len(m.Functions) + i
	}
	// An unused imported function may still supply the signature of an
	// indirect call or a typed block. Retain that signature as an extra type.
	for j := range references {
		ref := &references[j]
		if ref.typ && typeIndices[ref.index] < 0 {
			typeIndices[ref.index] = len(imports) + len(m.Functions) + len(types)
			types = append(types, m.Imports[ref.index])
		}
	}
	for i := range m.Functions {
		refs := references[ends[i]:ends[i+1]]
		code := m.Functions[i].Code
		if len(refs) == 0 {
			continue
		}
		updated := make(Buf, 0, len(code))
		start := 0
		for j := range refs {
			ref := &refs[j]
			updated = append(updated, code[start:ref.start]...)
			index := 0
			if ref.typ {
				index = typeIndices[ref.index]
			} else {
				index = functions[ref.index]
			}
			if ref.signed {
				updated.Int(int64(index))
			} else {
				updated.Index(index)
			}
			start = ref.end
		}
		updated = append(updated, code[start:]...)
		m.Functions[i].Code = updated
	}
	for i, index := range m.Declared {
		m.Declared[i] = functions[index]
	}
	if m.Start != nil {
		index := functions[*m.Start]
		m.Start = &index
	}
	m.Imports, m.Types = imports, types
}

// Decode only instruction boundaries and index operands. All other bytes are
// copied verbatim, including constant payloads that happen to resemble calls.
// A non-nil refs slice requests function and type references. A non-nil
// locals scanner requests local uses. Either or both may be collected.
func scanIndices(code []byte, locals *localScan, refs []codeIndex) ([]codeIndex, bool) {
	at := 0
	unsigned := func() (int, bool) {
		if at < len(code) && code[at] < 0x80 {
			at++
			return int(code[at-1]), true
		}
		value, n := binary.Uvarint(code[at:])
		if n <= 0 || n > 5 || value > 1<<31-1 {
			return 0, false
		}
		at += n
		return int(value), true
	}
	signed := func() (int64, bool) {
		var value uint64
		for shift := uint(0); shift < 70 && at < len(code); shift += 7 {
			b := code[at]
			at++
			value |= uint64(b&127) << shift
			if b&128 == 0 {
				if shift < 57 && b&64 != 0 {
					value |= ^uint64(0) << (shift + 7)
				}
				return int64(value), true
			}
		}
		return 0, false
	}
	read := func(n int) bool {
		for range n {
			if _, ok := unsigned(); !ok {
				return false
			}
		}
		return true
	}
	for at < len(code) {
		op := code[at]
		at++
		if locals != nil && (op == End || op == Else || op == Loop) {
			locals.region++
		}
		switch {
		case op == Block || op == Loop || op == If || op == RefNull:
			start := at
			index, ok := signed()
			if !ok || index > 1<<31-1 {
				return nil, false
			}
			if refs != nil && index >= 0 {
				refs = append(refs, codeIndex{start: start, end: at, index: int(index), typ: true, signed: true})
			}
		case op == Call || op == RefFunc || op == CallIndirect:
			start := at
			index, ok := unsigned()
			if !ok {
				return nil, false
			}
			if refs != nil {
				refs = append(refs, codeIndex{start: start, end: at, index: index, typ: op == CallIndirect})
			}
			if op == CallIndirect && !read(1) {
				return nil, false
			}
		case op == BrTable:
			n, ok := unsigned()
			if !ok || n >= len(code)-at || !read(n+1) {
				return nil, false
			}
		case locals != nil && op >= LocalGet && op <= LocalTee:
			start := at
			index, ok := unsigned()
			if !ok || index >= len(locals.spans) {
				return nil, false
			}
			locals.visit(op, start, at, index)
		case op == Br || op == BrIf || op >= LocalGet && op <= TableSet || op == MemorySize || op == MemoryGrow:
			if at < len(code) && code[at] < 128 {
				at++
			} else if !read(1) {
				return nil, false
			}
		case op >= I32Load && op <= 0x3e:
			if at+1 < len(code) && code[at]|code[at+1] < 128 {
				at += 2
			} else if !read(2) {
				return nil, false
			}
		case op == I32Const || op == I64Const:
			if at < len(code) && code[at] < 128 {
				at++
			} else if _, ok := signed(); !ok {
				return nil, false
			}
		case op == F32Const:
			at += 4
		case op == F64Const:
			at += 8
		case op == TruncSat:
			sub, ok := unsigned()
			if !ok {
				return nil, false
			}
			switch sub {
			case 0, 1, 2, 3, 4, 5, 6, 7:
			case 8, 10, 12, 14:
				if !read(2) {
					return nil, false
				}
			case 9, 11, 13, 15, 16, 17:
				if !read(1) {
					return nil, false
				}
			default:
				return nil, false
			}
		case op == Unreachable || op == 0x01 || op == Else || op == End || op == Return || op == Drop || op == Select || op == 0xd1 || op >= I32Eqz && op <= 0xc4:
		default:
			return nil, false
		}
		if at > len(code) {
			return nil, false
		}
	}
	return refs, true
}
