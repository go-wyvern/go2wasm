//go:build ignore

package reflect

import "unsafe"

// All call frames use eight bytes per Wasm value. Aggregates, including
// strings and interfaces, are passed by pointer to an immutable snapshot.
func callSlot(frame unsafe.Pointer, i int) unsafe.Pointer { return unsafe.Add(frame, 8*i) }
func putSlot(frame unsafe.Pointer, i int, t *rtype, v Value) {
	if !v.IsValid() || v.ro {
		panic("reflect: inaccessible argument or result")
	}
	slot := callSlot(frame, i)
	if t != v.typ && t.kind == Interface {
		// Value.Interface already snapshots addressable values. Store that
		// box directly instead of allocating a zero value and cloning it.
		if len(t.methods) != 0 && !v.typ.Implements(t) {
			panic("reflect: incompatible types")
		}
		boxed := v.Interface()
		*(*unsafe.Pointer)(slot) = unsafe.Pointer(&boxed)
		return
	}
	if t != v.typ {
		dst := Zero(t)
		dst.addr = true
		dst.Set(v)
		v = dst
	}
	if t.flags&1 != 0 {
		*(*unsafe.Pointer)(slot) = clone(v.ptr, t.size)
	} else if t.kind == Int8 || t.kind == Int16 {
		*(*int32)(slot) = int32(v.Int())
	} else {
		move(slot, v.ptr, t.size)
	}
}
func callValues(frame unsafe.Pointer, first int, types []*rtype) []Value {
	if len(types) == 0 {
		return nil
	}
	values := make([]Value, len(types))
	for i, t := range types {
		values[i] = fromSlot(t, callSlot(frame, first+i))
	}
	return values
}

func (v Value) Call(in []Value) []Value      { return v.callReflect(in, false) }
func (v Value) CallSlice(in []Value) []Value { return v.callReflect(in, true) }
func (v Value) callReflect(in []Value, slice bool) []Value {
	t := v.typ
	t.check(Func)
	if v.ro || v.IsNil() || t.invoke == nil {
		panic("reflect: invalid function")
	}
	n := len(t.in)
	if slice && !t.IsVariadic() {
		panic("reflect: CallSlice of non-variadic function")
	}
	variadic := t.IsVariadic() && !slice
	if variadic {
		n--
	}
	if len(in) < n || (!variadic && len(in) != n) {
		panic("reflect: wrong argument count")
	}
	frame := alloc(uintptr(8 * (len(t.in) + len(t.out))))
	for i := 0; i < n; i++ {
		putSlot(frame, i, t.in[i], in[i])
	}
	if variadic {
		elem := t.in[n].elem
		count := len(in) - n
		if elem.size != 0 && uintptr(count) > ^uintptr(0)/elem.size {
			panic("reflect: too many arguments")
		}
		data := alloc(uintptr(count) * elem.size)
		for j, arg := range in[n:] {
			dst := Value{typ: elem, ptr: unsafe.Add(data, uintptr(j)*elem.size), addr: true}
			dst.Set(arg)
		}
		header := struct {
			ptr              unsafe.Pointer
			length, capacity int
		}{data, count, count}
		*(*unsafe.Pointer)(callSlot(frame, n)) = unsafe.Pointer(&header)
	}
	ptr := v.pointer()
	relayRecover()
	t.invoke(ptr, frame)
	return callValues(frame, len(t.in), t.out)
}

// Forward the directly deferred wrapper's recover permission only to
// the wrapped call, never to code that prepares arguments or results.
func relayRecover()

func MakeFunc(typ Type, fn func([]Value) []Value) Value {
	t := typ.(*rtype)
	t.check(Func)
	if t.adapter == 0 || fn == nil {
		panic("reflect: invalid MakeFunc")
	}
	// The adapter's first word is the callback handle used by runtime.target.
	binding := &struct {
		handle   uint32
		dispatch func(unsafe.Pointer) unsafe.Pointer
	}{
		t.adapter,
		func(frame unsafe.Pointer) unsafe.Pointer {
			args := callValues(frame, 0, t.in)
			relayRecover()
			out := fn(args)
			if len(out) != len(t.out) {
				panic("reflect: wrong result count")
			}
			for i, v := range out {
				putSlot(frame, len(t.in)+i, t.out[i], v)
			}
			return frame
		},
	}
	return Value{typ: t, ptr: unsafe.Pointer(&binding)}
}
