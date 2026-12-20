//go:build ignore

package reflect

import (
	"strconv"
	"unsafe"
)

// The compiler seeds this list with the module's reachable types before
// init. Constructor results must compare equal to statically declared types.
var knownTypes *rtype

func sameType(a, b *rtype) bool {
	if a.kind != b.kind || a.name != b.name || a.elem != b.elem || a.key != b.key || a.n != b.n || len(a.fields) != len(b.fields) {
		return false
	}
	for i, f := range a.fields {
		if f != b.fields[i] {
			return false
		}
	}
	return true
}
func internType(t *rtype) *rtype {
	for u := knownTypes; u != nil; u = u.next {
		if sameType(t, u) {
			return u
		}
	}
	// A new unnamed type has no methods. Keep the same descriptor prefix
	// as the compiler and use a module-local identity for the dynamic node.
	d := &struct {
		magic                  uint32
		node                   *rtype
		id                     uint64
		flags, methods, layout uint32
	}{magic: 0x52545950, node: t, id: 0xffffffff00000000 | uint64(uintptr(unsafe.Pointer(t))), flags: 0x7f}
	if !t.Comparable() {
		d.flags |= 1 << 8
	} else if t.kind == Array || t.kind == Struct {
		d.flags |= 5 << 8
		layout := keyLayout(t)
		t.mapKey = uint32(uintptr(unsafe.Pointer(&layout[0])))
		d.layout = t.mapKey
	}
	t.desc = unsafe.Pointer(&d.id)
	t.underlying = d.id
	t.next = knownTypes
	knownTypes = t
	return t
}

// Match the compact relative composite layouts in internal/runtime/maps.go.
func keyLayout(t *rtype) []uint32 {
	n := 1
	if t.kind == Struct {
		n = 0
		for _, f := range t.fields {
			if f.name != "_" {
				n++
			}
		}
	}
	out := make([]uint32, 1+4*n)
	out[0] = uint32(n)
	pos := 1
	add := func(off uintptr, count int, stride uintptr, sub *rtype) {
		key := sub.mapKey
		if sub.kind == Array || sub.kind == Struct {
			key = 256 + uint32(len(out))*4
			out = append(out, keyLayout(sub)...)
		}
		out[pos], out[pos+1], out[pos+2], out[pos+3] = uint32(off), uint32(count), uint32(stride), key
		pos += 4
	}
	if t.kind == Array {
		if t.size == 0 {
			return []uint32{0}
		}
		add(0, t.n, t.elem.size, t.elem)
	} else {
		for _, f := range t.fields {
			if f.name != "_" {
				add(f.off, 1, 0, f.typ)
			}
		}
	}
	return out
}

func SliceOf(t Type) Type {
	u := t.(*rtype)
	return internType(&rtype{kind: Slice, elem: u, text: "[]" + u.text, size: 12, align: 4, flags: 1})
}
func ArrayOf(n int, t Type) Type {
	u := t.(*rtype)
	if n < 0 || uint64(n)*uint64(u.size) > 256<<20 {
		panic("reflect: array exceeds wasm32 allocation limit")
	}
	return internType(&rtype{kind: Array, elem: u, n: n, text: "[" + strconv.Itoa(n) + "]" + u.text, size: uintptr(n) * u.size, align: u.align, flags: 1 | u.flags&2})
}
func MapOf(key, elem Type) Type {
	if !key.Comparable() {
		panic("reflect: invalid map key")
	}
	return internType(&rtype{kind: Map, key: key.(*rtype), elem: elem.(*rtype), size: 4, align: 4, text: "map[" + key.String() + "]" + elem.String()})
}
func ChanOf(d ChanDir, elem Type) Type {
	if d < RecvDir || d > BothDir || elem.Size() >= 65536 {
		panic("reflect: invalid channel")
	}
	s := elem.String()
	if d == BothDir && elem.Kind() == Chan && elem.ChanDir() == RecvDir {
		s = "(" + s + ")"
	}
	return internType(&rtype{kind: Chan, elem: elem.(*rtype), n: int(d), size: 4, align: 4, flags: 2, mapKey: 2, text: d.String() + " " + s})
}

func StructOf(fields []StructField) Type {
	t := &rtype{kind: Struct, align: 1, flags: 3, text: "struct {"}
	names := make(map[string]bool)
	for i, f := range fields {
		if f.Type == nil || f.Name == "" || names[f.Name] || f.Name[0] >= '0' && f.Name[0] <= '9' {
			panic("reflect: invalid struct field")
		}
		if f.Name != "_" {
			names[f.Name] = true
		}
		if f.Name[0] >= 'a' && f.Name[0] <= 'z' && f.PkgPath == "" {
			panic("reflect: missing package for unexported field")
		}
		u := f.Type.(*rtype)
		if f.Anonymous && len(u.methods) != 0 {
			panic("reflect: dynamic embedded methods unavailable")
		}
		if !u.Comparable() {
			t.flags &^= 2
		}
		t.align = max(t.align, u.align)
		off := (t.size + uintptr(u.align) - 1) &^ uintptr(u.align-1)
		t.size = off + u.size
		if t.size > 256<<20 {
			panic("reflect: struct exceeds wasm32 allocation limit")
		}
		t.fields = append(t.fields, field{f.Name, u, f.Tag, f.PkgPath, off, f.Anonymous})
		if i != 0 {
			t.text += ";"
		}
		t.text += " "
		if !f.Anonymous {
			t.text += f.Name + " "
		}
		t.text += u.text
		if f.Tag != "" {
			t.text += " " + strconv.Quote(string(f.Tag))
		}
	}
	if len(fields) > 0 {
		if t.size != 0 && fields[len(fields)-1].Type.Size() == 0 {
			t.size++
		}
		t.size = (t.size + uintptr(t.align) - 1) &^ uintptr(t.align-1)
		t.text += " "
	}
	t.text += "}"
	return internType(t)
}
