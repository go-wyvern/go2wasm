//go:build ignore

package reflect

import "unsafe"

// Entry offsets mirror internal/runtime/maps.go. Iterate the insertion chain,
// skipping tombstones and keeping the current entry rooted across collection.
type MapIter struct {
	m       Value
	entry   unsafe.Pointer
	started bool
}

func (v Value) MapRange() *MapIter { v.typ.check(Map); return &MapIter{m: v} }
func (it *MapIter) Reset(v Value) {
	if v.IsValid() {
		v.typ.check(Map)
	}
	*it = MapIter{m: v}
}
func link(p unsafe.Pointer, n int) unsafe.Pointer {
	if p == nil {
		return nil
	}
	return *(*unsafe.Pointer)(unsafe.Add(p, n))
}
func (it *MapIter) Next() bool {
	if !it.started {
		it.m.typ.check(Map)
		it.entry = link(it.m.pointer(), 12)
		it.started = true
	} else {
		if it.entry == nil {
			panic("reflect: MapIter exhausted")
		}
		it.entry = link(it.entry, 8)
	}
	for it.entry != nil && link(it.entry, 12) == nil {
		it.entry = link(it.entry, 8)
	}
	return it.entry != nil
}
func (it *MapIter) read(t *rtype, off int) Value {
	if it.entry == nil {
		panic("reflect: invalid MapIter")
	}
	v := fromSlot(t, unsafe.Add(it.entry, off))
	v.ptr = clone(v.ptr, t.size)
	v.ro = it.m.ro
	return v
}
func (it *MapIter) Key() Value   { return it.read(it.m.typ.key, 16) }
func (it *MapIter) Value() Value { return it.read(it.m.typ.elem, 24) }
func (v Value) MapKeys() []Value {
	it := v.MapRange()
	keys := make([]Value, 0, v.Len())
	for it.Next() {
		keys = append(keys, it.Key())
	}
	return keys
}

// Private calls use the same allocator, key hashing, growth and tombstones
// as compiled Go maps. These operations never cross the Wasm instance.
func makeMap(hint int) unsafe.Pointer
func clearMap(m unsafe.Pointer)
func mapSlot(m, key unsafe.Pointer, kind, op uint32) unsafe.Pointer

const (
	mapLookup = iota
	mapUpdate
	mapDelete
)

func MakeMap(t Type) Value { return MakeMapWithSize(t, 0) }

func MakeMapWithSize(t Type, n int) Value {
	m := t.(*rtype)
	m.check(Map)
	p := makeMap(n)
	return Value{typ: m, ptr: unsafe.Pointer(&p)}
}

func (v Value) MapIndex(k Value) Value {
	v.typ.check(Map)
	// DeepEqual can inspect unexported keys. Keep the restriction on
	// the returned copy even if the original map was exported.
	ro := v.ro || k.ro
	k.ro = false
	var key valueSlot
	p := unsafe.Pointer(&key)
	putSlot(p, 0, v.typ.key, k)
	entry := mapSlot(v.pointer(), p, v.typ.key.mapKey, mapLookup)
	if entry == nil {
		return Value{}
	}
	out := fromSlot(v.typ.elem, unsafe.Add(entry, 24))
	out.ptr = clone(out.ptr, out.typ.size)
	out.ro = ro
	return out
}

func (v Value) SetMapIndex(key, elem Value) {
	v.typ.check(Map)
	if v.ro {
		panic("reflect: inaccessible map")
	}
	// Validate both values and take independent snapshots before mutating
	// the map. The backing slots root the snapshots through collection.
	var slots [2]valueSlot
	p := unsafe.Pointer(&slots)
	putSlot(p, 0, v.typ.key, key)
	if !elem.IsValid() {
		mapSlot(v.pointer(), p, v.typ.key.mapKey, mapDelete)
		return
	}
	putSlot(p, 1, v.typ.elem, elem)
	entry := mapSlot(v.pointer(), p, v.typ.key.mapKey, mapUpdate)
	if entry == nil {
		panic("reflect: map update failed")
	}
	move(unsafe.Add(entry, 24), callSlot(p, 1), 8)
}

func (v Value) Clear() {
	switch v.Kind() {
	case Map:
		clearMap(v.pointer())
	case Slice:
		if n := v.Len(); n > 0 {
			clear(unsafe.Slice((*byte)(v.pointer()), uintptr(n)*v.typ.elem.size))
		}
	default:
		panic("reflect: Clear requires map or slice")
	}
}

type visit struct {
	x, y unsafe.Pointer
	t    *rtype
}

func DeepEqual(x, y any) bool      { return equal(ValueOf(x), ValueOf(y), make(map[visit]bool)) }
func (v Value) Equal(w Value) bool { return equal(v, w, nil) }
func equal(x, y Value, seen map[visit]bool) bool {
	if x.typ != y.typ {
		return false
	}
	k := x.Kind()
	if seen != nil && (k == Pointer || k == Map || k == Slice) {
		if k != Pointer && x.Len() != y.Len() {
			return false
		}
		if x.pointer() == y.pointer() {
			return true
		}
		if x.IsNil() || y.IsNil() {
			return false
		}
		pair := visit{x.pointer(), y.pointer(), x.typ}
		if seen[pair] {
			return true
		}
		seen[pair] = true
	}
	switch k {
	case Invalid:
		return true
	case Bool:
		return x.Bool() == y.Bool()
	case String:
		return x.String() == y.String()
	case Int, Int8, Int16, Int32, Int64:
		return x.Int() == y.Int()
	case Uint, Uint8, Uint16, Uint32, Uint64, Uintptr:
		return x.Uint() == y.Uint()
	case Float32, Float64:
		return x.Float() == y.Float()
	case Complex64, Complex128:
		return x.Complex() == y.Complex()
	case Pointer:
		if seen != nil {
			return equal(x.Elem(), y.Elem(), seen)
		}
		return x.pointer() == y.pointer()
	case UnsafePointer, Chan:
		return x.pointer() == y.pointer()
	case Interface:
		return equal(x.Elem(), y.Elem(), seen)
	case Func:
		if seen == nil {
			panic("reflect: incomparable function")
		}
		return x.IsNil() && y.IsNil()
	case Map:
		if seen == nil {
			panic("reflect: incomparable map")
		}
		it := x.MapRange()
		for it.Next() {
			v := y.MapIndex(it.Key())
			if !v.IsValid() || !equal(it.Value(), v, seen) {
				return false
			}
		}
	case Struct:
		for i := 0; i < x.NumField(); i++ {
			if !equal(x.Field(i), y.Field(i), seen) {
				return false
			}
		}
	case Array, Slice:
		if k == Slice && seen == nil {
			panic("reflect: incomparable slice")
		}
		for i := 0; i < x.Len(); i++ {
			if !equal(x.Index(i), y.Index(i), seen) {
				return false
			}
		}
	}
	return true
}
func (v Value) IsZero() bool { return equal(v, Zero(v.Type()), make(map[visit]bool)) }
func (v Value) Comparable() bool {
	if !v.IsValid() || !v.typ.Comparable() {
		return false
	}
	switch v.Kind() {
	case Interface:
		return v.IsNil() || v.Elem().Comparable()
	case Array:
		for i := 0; i < v.Len(); i++ {
			if !v.Index(i).Comparable() {
				return false
			}
		}
	case Struct:
		for i := 0; i < v.NumField(); i++ {
			if !v.Field(i).Comparable() {
				return false
			}
		}
	}
	return true
}
