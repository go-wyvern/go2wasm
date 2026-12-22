//go:build ignore

package reflect

import "unsafe"

// ptr always points at Go storage. A boxed aggregate or map entry holds a
// pointer to a snapshot there, whereas a struct field is stored inline.
type Value struct {
	typ      *rtype
	ptr      unsafe.Pointer
	addr, ro bool
}

// A Wasm SSA slot holds eight bytes. Maps, pointers and function values
// need a scanned slot even when their dynamic type is only known at run time.
// A uint64 backing word would be allocated in a pointer-free block.
type valueSlot [2]unsafe.Pointer

func fromSlot(t *rtype, p unsafe.Pointer) Value {
	if t == nil {
		return Value{}
	}
	t = canonicalFunc(t)
	if t.flags&1 != 0 {
		p = *(*unsafe.Pointer)(p)
		// Nil slices and interfaces passed through a call frame may use
		// a null aggregate slot. Reflect must expose addressable storage
		// for their zero representation before the next copy or call.
		if p == nil {
			return Zero(t)
		}
	}
	return Value{typ: t, ptr: p}
}
func ValueOf(x any) Value { return fromSlot(unpack(x)) }
func Indirect(v Value) Value {
	if v.Kind() == Pointer {
		return v.Elem()
	}
	return v
}
func (v Value) IsValid() bool { return v.typ != nil }
func (v Value) Kind() Kind {
	if v.typ == nil {
		return Invalid
	}
	return v.typ.kind
}
func (v Value) Type() Type {
	if !v.IsValid() {
		panic("reflect: invalid Value")
	}
	return canonicalFunc(v.typ)
}
func (v Value) CanAddr() bool { return v.addr }
func (v Value) CanSet() bool  { return v.addr && !v.ro }
func (v Value) CanInterface() bool {
	if !v.IsValid() {
		panic("reflect: invalid Value")
	}
	return !v.ro
}

// TypeAssert has the same visibility and value-copy rules as Interface.
func TypeAssert[T any](v Value) (T, bool) {
	x, ok := v.Interface().(T)
	return x, ok
}

func (v Value) Interface() any {
	if !v.CanInterface() {
		panic("reflect: unexported field")
	}
	if v.Kind() == Interface {
		return *(*any)(v.ptr)
	}
	// The dynamic value must survive mutations through the reflected address.
	p := v.ptr
	if v.addr {
		p = clone(v.ptr, v.typ.size)
	}
	var slot unsafe.Pointer
	if v.typ.flags&1 != 0 {
		slot = unsafe.Pointer(&p)
	} else {
		var word valueSlot
		slot = unsafe.Pointer(&word)
		switch v.Kind() {
		case Int8, Int16:
			*(*uint64)(slot) = uint64(v.Int())
		default:
			move(slot, p, v.typ.size)
		}
	}
	h := box{slot, v.typ.desc}
	return *(*any)(unsafe.Pointer(&h))
}
func move(dst, src unsafe.Pointer, n uintptr) {
	if n != 0 {
		copy(unsafe.Slice((*byte)(dst), n), unsafe.Slice((*byte)(src), n))
	}
}
// Reflected values can contain pointers. Keep the storage visible to the
// collector even when the dynamic type is unknown at allocation time.
func alloc(n uintptr) unsafe.Pointer {
	const word = unsafe.Sizeof(unsafe.Pointer(nil))
	return unsafe.Pointer(&make([]unsafe.Pointer, (max(1, n)-1)/word+1)[0])
}
func clone(p unsafe.Pointer, n uintptr) unsafe.Pointer { q := alloc(n); move(q, p, n); return q }
func Zero(t Type) Value                                { u := t.(*rtype); return Value{typ: u, ptr: alloc(u.size)} }
func (v Value) Elem() Value {
	switch v.Kind() {
	case Interface:
		if v.ptr == nil {
			return Value{}
		}
		w := ValueOf(*(*any)(v.ptr))
		w.ro = v.ro
		return w
	case Pointer:
		p := v.pointer()
		if p == nil {
			return Value{}
		}
		return Value{v.typ.elem, p, true, v.ro}
	}
	panic("reflect: invalid Elem")
}
func (v Value) pointer() unsafe.Pointer {
	if v.ptr == nil {
		return nil
	}
	return *(*unsafe.Pointer)(v.ptr)
}
func (v Value) IsNil() bool {
	switch v.Kind() {
	case Chan, Func, Interface, Map, Pointer, Slice, UnsafePointer:
		return v.pointer() == nil
	}
	panic("reflect: invalid IsNil")
}
func (v Value) Pointer() uintptr { return uintptr(v.UnsafePointer()) }
func (v Value) UnsafePointer() unsafe.Pointer {
	switch v.Kind() {
	case Chan, Map, Pointer, Slice, String, UnsafePointer:
		return v.pointer()
	case Func:
		p := v.pointer()
		if uintptr(p)>>31 != 0 {
			return unsafe.Pointer(uintptr(p) & 0x7fffffff)
		}
		if p != nil {
			return *(*unsafe.Pointer)(p)
		}
		return nil
	}
	panic("reflect: invalid Pointer")
}
func (v Value) UnsafeAddr() uintptr {
	if !v.addr {
		panic("reflect: unaddressable value")
	}
	return uintptr(v.ptr)
}
func (v Value) Len() int {
	switch v.Kind() {
	case Array:
		return v.typ.n
	case Pointer:
		v.typ.elem.check(Array)
		return v.typ.elem.n
	case Map:
		if p := v.pointer(); p != nil {
			return int(*(*uint32)(p))
		}
		return 0
	case Chan:
		if p := v.pointer(); p != nil {
			return int(*(*uint32)(unsafe.Add(p, 4)))
		}
		return 0
	case String, Slice:
		if v.ptr == nil {
			return 0
		}
		return (*SliceHeader)(v.ptr).Len
	}
	panic("reflect: invalid Len")
}
func (v Value) Cap() int {
	switch v.Kind() {
	case Array, Pointer:
		return v.Len()
	case Chan:
		if p := v.pointer(); p != nil {
			return int(*(*uint32)(unsafe.Add(p, 8)))
		}
		return 0
	case Slice:
		if v.ptr == nil {
			return 0
		}
		return (*SliceHeader)(v.ptr).Cap
	}
	panic("reflect: invalid Cap")
}
func (v Value) Index(i int) Value {
	if i < 0 || i >= v.Len() {
		panic("reflect: index out of range")
	}
	p, addr := v.ptr, v.addr
	switch v.Kind() {
	case Slice:
		p = v.pointer()
		addr = true
	case Array:
	case String:
		return ValueOf(v.String()[i])
	default:
		panic("reflect: invalid Index")
	}
	return Value{v.typ.elem, unsafe.Add(p, uintptr(i)*v.typ.elem.size), addr, v.ro}
}
func (v Value) NumField() int { return v.typ.NumField() }
func (v Value) Field(i int) Value {
	v.typ.check(Struct)
	f := v.typ.fields[i]
	return Value{f.typ, unsafe.Add(v.ptr, f.off), v.addr, v.ro || f.pkg != ""}
}
func (v Value) FieldByIndex(index []int) Value {
	for i, j := range index {
		if i != 0 && v.Kind() == Pointer {
			v = v.Elem()
		}
		v = v.Field(j)
	}
	return v
}

type fieldError string

func (e fieldError) Error() string { return string(e) }

// FieldByIndexErr walks an embedded field path without dereferencing nil.
func (v Value) FieldByIndexErr(index []int) (Value, error) {
	v.typ.check(Struct)
	for i, j := range index {
		if i != 0 && v.Kind() == Pointer && v.typ.elem.Kind() == Struct {
			if v.IsNil() {
				return Value{}, fieldError("reflect: indirection through nil pointer to embedded struct field " + v.typ.elem.String())
			}
			v = v.Elem()
		}
		v = v.Field(j)
	}
	return v, nil
}
func (v Value) FieldByNameFunc(match func(string) bool) Value {
	if f, ok := v.typ.FieldByNameFunc(match); ok {
		return v.FieldByIndex(f.Index)
	}
	return Value{}
}
func (v Value) FieldByName(name string) Value {
	f, ok := v.typ.FieldByName(name)
	if ok {
		return v.FieldByIndex(f.Index)
	}
	return Value{}
}
func (v Value) Bool() bool   { v.typ.check(Bool); return *(*bool)(v.ptr) }
func (v Value) CanInt() bool { return v.Kind() >= Int && v.Kind() <= Int64 }
func (v Value) Int() int64 {
	switch v.Kind() {
	case Int:
		return int64(*(*int)(v.ptr))
	case Int32:
		return int64(*(*int32)(v.ptr))
	case Int8:
		return int64(*(*int8)(v.ptr))
	case Int16:
		return int64(*(*int16)(v.ptr))
	case Int64:
		return *(*int64)(v.ptr)
	}
	panic("reflect: invalid Int")
}
func (v Value) CanUint() bool { return v.Kind() >= Uint && v.Kind() <= Uintptr }
func (v Value) Uint() uint64 {
	switch v.Kind() {
	case Uint:
		return uint64(*(*uint)(v.ptr))
	case Uint32, Uintptr:
		return uint64(*(*uint32)(v.ptr))
	case Uint8:
		return uint64(*(*uint8)(v.ptr))
	case Uint16:
		return uint64(*(*uint16)(v.ptr))
	case Uint64:
		return *(*uint64)(v.ptr)
	}
	panic("reflect: invalid Uint")
}
func (v Value) CanFloat() bool { return v.Kind() == Float32 || v.Kind() == Float64 }
func (v Value) Float() float64 {
	if v.Kind() == Float32 {
		return float64(*(*float32)(v.ptr))
	}
	v.typ.check(Float64)
	return *(*float64)(v.ptr)
}
func (v Value) CanComplex() bool { return v.Kind() == Complex64 || v.Kind() == Complex128 }
func (v Value) Complex() complex128 {
	if v.Kind() == Complex64 {
		return complex128(*(*complex64)(v.ptr))
	}
	v.typ.check(Complex128)
	return *(*complex128)(v.ptr)
}
func (v Value) String() string {
	if !v.IsValid() {
		return "<invalid Value>"
	}
	if v.Kind() != String {
		return "<" + v.typ.text + " Value>"
	}
	if v.ptr == nil {
		return ""
	}
	return *(*string)(v.ptr)
}
func (v Value) Bytes() []byte {
	if v.Kind() == Array && v.addr && v.typ.elem.kind == Uint8 {
		return unsafe.Slice((*byte)(v.ptr), v.Len())
	}
	v.typ.check(Slice)
	v.typ.elem.check(Uint8)
	if v.ptr == nil {
		return nil
	}
	return *(*[]byte)(v.ptr)
}
func (v Value) writable() {
	if !v.CanSet() {
		panic("reflect: cannot set value")
	}
}
func (v Value) Set(x Value) {
	v.writable()
	if x.ro || !x.IsValid() {
		panic("reflect: invalid Set source")
	}
	if v.typ == x.typ || (v.Kind() != Interface && x.typ.AssignableTo(v.typ)) {
		move(v.ptr, x.ptr, v.typ.size)
		return
	}
	if v.Kind() == Interface && x.typ.Implements(v.typ) {
		*(*any)(v.ptr) = x.Interface()
		return
	}
	panic("reflect: incompatible types")
}
func (v Value) SetZero()           { v.writable(); clear(unsafe.Slice((*byte)(v.ptr), v.typ.size)) }
func (v Value) SetBool(x bool)     { v.writable(); v.typ.check(Bool); *(*bool)(v.ptr) = x }
func (v Value) SetString(x string) { v.writable(); v.typ.check(String); *(*string)(v.ptr) = x }
func (v Value) SetInt(x int64) {
	v.writable()
	if !v.CanInt() {
		panic("reflect: invalid SetInt")
	}
	move(v.ptr, unsafe.Pointer(&x), v.typ.size)
}
func (v Value) SetUint(x uint64) {
	v.writable()
	if !v.CanUint() {
		panic("reflect: invalid SetUint")
	}
	move(v.ptr, unsafe.Pointer(&x), v.typ.size)
}
func (v Value) SetFloat(x float64) {
	v.writable()
	if v.Kind() == Float32 {
		*(*float32)(v.ptr) = float32(x)
		return
	}
	v.typ.check(Float64)
	*(*float64)(v.ptr) = x
}
func (v Value) SetComplex(x complex128) {
	v.writable()
	if v.Kind() == Complex64 {
		*(*complex64)(v.ptr) = complex64(x)
		return
	}
	v.typ.check(Complex128)
	*(*complex128)(v.ptr) = x
}
func (v Value) Grow(n int) {
	v.writable()
	v.typ.check(Slice)
	if n < 0 || n > int(^uint(0)>>1)-v.Len() {
		panic("reflect: invalid slice growth")
	}
	if v.Len()+n <= v.Cap() {
		return
	}
	// Elements above len remain visible if the caller reslices the result.
	c := max(v.Len()+n, 2*v.Cap())
	next := MakeSlice(v.typ, v.Cap(), c)
	Copy(next, v.Slice(0, v.Cap()))
	v.Set(next.Slice(0, v.Len()))
}

func (v Value) SetLen(n int) {
	v.writable()
	v.typ.check(Slice)
	if n < 0 || n > v.Cap() {
		panic("reflect: slice length out of range")
	}
	(*SliceHeader)(v.ptr).Len = n
}
func (v Value) SetCap(n int) {
	v.writable()
	v.typ.check(Slice)
	if n < v.Len() || n > v.Cap() {
		panic("reflect: slice capacity out of range")
	}
	(*SliceHeader)(v.ptr).Cap = n
}

func (v Value) Addr() Value {
	if !v.CanAddr() {
		panic("reflect: unaddressable value")
	}
	w := NewAt(v.typ, v.ptr)
	w.ro = v.ro
	return w
}
func NewAt(t Type, p unsafe.Pointer) Value {
	return Value{typ: PointerTo(t).(*rtype), ptr: unsafe.Pointer(&p)}
}
func New(t Type) Value { return NewAt(t, alloc(t.Size())) }

// The exported SliceHeader stores a uintptr, which does not keep the
// backing array alive. Values returned to a caller must hold a GC root.
type sliceStorage struct {
	data     unsafe.Pointer
	len, cap int
}

func MakeSlice(t Type, n, c int) Value {
	typ := t.(*rtype)
	typ.check(Slice)
	if n < 0 || n > c || uint64(typ.elem.size)*uint64(c) > 1<<31-1 {
		panic("reflect: invalid slice length or capacity")
	}
	h := sliceStorage{alloc(typ.elem.size * uintptr(c)), n, c}
	return Value{typ: typ, ptr: unsafe.Pointer(&h)}
}
func (v Value) Slice(i, j int) Value {
	if v.Kind() == String {
		s := v.String()[i:j]
		return Value{v.typ, unsafe.Pointer(&s), false, v.ro}
	}
	return v.Slice3(i, j, v.Cap())
}
func (v Value) Slice3(i, j, k int) Value {
	v.typ.check(Slice)
	if i < 0 || j < i || k < j || k > v.Cap() {
		panic("reflect: slice bounds out of range")
	}
	p := v.pointer()
	if i < k {
		p = unsafe.Add(p, uintptr(i)*v.typ.elem.size)
	}
	h := sliceStorage{p, j - i, k - i}
	return Value{v.typ, unsafe.Pointer(&h), false, v.ro}
}
func Copy(dst, src Value) int {
	if dst.Kind() != Slice && (dst.Kind() != Array || !dst.CanSet()) || dst.ro || src.ro {
		panic("reflect: invalid copy")
	}
	if src.Kind() == String {
		dst.typ.elem.check(Uint8)
	} else if (src.Kind() != Slice && src.Kind() != Array) || dst.typ.elem != src.typ.elem {
		panic("reflect: incompatible copy")
	}
	n := min(dst.Len(), src.Len())
	if n > 0 {
		p := src.ptr
		if src.Kind() != Array {
			p = src.pointer()
		}
		move(dst.Index(0).ptr, p, uintptr(n)*dst.typ.elem.size)
	}
	return n
}
func Append(s Value, x ...Value) Value {
	s.typ.check(Slice)
	n := s.Len() + len(x)
	var result Value
	if n <= s.Cap() {
		result = s.Slice(0, n)
	} else {
		result = MakeSlice(s.typ, n, max(n, 2*s.Cap()))
		Copy(result, s)
	}
	for i, v := range x {
		result.Index(s.Len() + i).Set(v)
	}
	return result
}
func AppendSlice(s, t Value) Value {
	s.typ.check(Slice)
	t.typ.check(Slice)
	if s.typ.elem != t.typ.elem {
		panic("reflect: incompatible append")
	}
	n := s.Len() + t.Len()
	var result Value
	if n <= s.Cap() {
		result = s.Slice(0, n)
	} else {
		result = MakeSlice(s.typ, n, max(n, 2*s.Cap()))
		Copy(result, s)
	}
	Copy(result.Slice(s.Len(), n), t)
	return result
}
func Swapper(slice any) func(i, j int) {
	s := ValueOf(slice)
	s.typ.check(Slice)
	tmp := alloc(s.typ.elem.size)
	return func(i, j int) {
		a, b := s.Index(i), s.Index(j)
		move(tmp, a.ptr, a.typ.size)
		move(a.ptr, b.ptr, a.typ.size)
		move(b.ptr, tmp, a.typ.size)
	}
}

func (v Value) NumMethod() int { return v.typ.NumMethod() }
func (v Value) MethodByName(name string) Value {
	m, ok := v.typ.MethodByName(name)
	if !ok {
		return Value{}
	}
	return v.Method(m.Index)
}
func (v Value) Method(i int) Value {
	m := v.typ.Method(i)
	if v.Kind() == Interface {
		return v.Elem().MethodByName(m.Name)
	}
	if m.PkgPath != "" || !m.Func.IsValid() {
		panic("reflect: unavailable method")
	}
	for _, info := range v.typ.methods {
		if info.name != m.Name {
			continue
		}
		recv := v
		if recv.addr {
			recv.ptr = clone(v.ptr, v.typ.size)
			recv.addr = false
		}
		bound := MakeFunc(info.bound, func(args []Value) []Value {
			full := append([]Value{recv}, args...)
			variadic := m.Type.IsVariadic()
			relayRecover()
			return m.Func.callReflect(full, variadic)
		})
		bound.ro = v.ro
		return bound
	}
	panic("reflect: unknown method")
}

func (v Value) SetBytes(b []byte) {
	v.writable()
	v.typ.check(Slice)
	v.typ.elem.check(Uint8)
	*(*[]byte)(v.ptr) = b
}

func (v Value) OverflowInt(x int64) bool          { return v.typ.OverflowInt(x) }
func (v Value) OverflowUint(x uint64) bool        { return v.typ.OverflowUint(x) }
func (v Value) OverflowFloat(x float64) bool      { return v.typ.OverflowFloat(x) }
func (v Value) OverflowComplex(x complex128) bool { return v.typ.OverflowComplex(x) }
