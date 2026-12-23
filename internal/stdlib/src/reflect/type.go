//go:build ignore

// Package reflect exposes the compiler's relocatable wasm32 type graph.
// It never imports the host Go runtime's type or interface layout.
package reflect

import (
	"iter"
	"strconv"
	"unsafe"
)

type Kind uint

const (
	Invalid Kind = iota
	Bool
	Int
	Int8
	Int16
	Int32
	Int64
	Uint
	Uint8
	Uint16
	Uint32
	Uint64
	Uintptr
	Float32
	Float64
	Complex64
	Complex128
	Array
	Chan
	Func
	Interface
	Map
	Pointer
	Slice
	String
	Struct
	UnsafePointer
	Ptr = Pointer
)

func (k Kind) String() string {
	names := [...]string{"invalid", "bool", "int", "int8", "int16", "int32", "int64", "uint", "uint8", "uint16", "uint32", "uint64", "uintptr", "float32", "float64", "complex64", "complex128", "array", "chan", "func", "interface", "map", "ptr", "slice", "string", "struct", "unsafe.Pointer"}
	if k >= Kind(len(names)) {
		return "kind" + strconv.Itoa(int(k))
	}
	return names[k]
}

type ChanDir int

const (
	RecvDir ChanDir = 1
	SendDir ChanDir = 2
	BothDir ChanDir = 3
)

func (d ChanDir) String() string {
	switch d {
	case RecvDir:
		return "<-chan"
	case SendDir:
		return "chan<-"
	case BothDir:
		return "chan"
	}
	return "ChanDir" + strconv.Itoa(int(d))
}

type Type interface {
	String() string
	Name() string
	PkgPath() string
	Size() uintptr
	Align() int
	FieldAlign() int
	Kind() Kind
	Bits() int
	OverflowInt(int64) bool
	OverflowUint(uint64) bool
	OverflowFloat(float64) bool
	OverflowComplex(complex128) bool
	Elem() Type
	Key() Type
	Len() int
	NumField() int
	Field(int) StructField
	Fields() iter.Seq[StructField]
	Method(int) Method
	MethodByName(string) (Method, bool)
	NumMethod() int
	Methods() iter.Seq[Method]
	Implements(Type) bool
	AssignableTo(Type) bool
	ConvertibleTo(Type) bool
	FieldByIndex([]int) StructField
	FieldByName(string) (StructField, bool)
	FieldByNameFunc(func(string) bool) (StructField, bool)
	NumIn() int
	NumOut() int
	In(int) Type
	Out(int) Type
	IsVariadic() bool
	Comparable() bool
	ChanDir() ChanDir
	CanSeq() bool
	CanSeq2() bool
}
type StructField struct {
	Name      string
	PkgPath   string
	Type      Type
	Tag       StructTag
	Offset    uintptr
	Index     []int
	Anonymous bool
}

func (f StructField) IsExported() bool { return f.PkgPath == "" }

type StructTag string

func (t StructTag) Get(k string) string { v, _ := t.Lookup(k); return v }
func (t StructTag) Lookup(k string) (string, bool) {
	for len(t) != 0 {
		for len(t) > 0 && t[0] == ' ' {
			t = t[1:]
		}
		i := 0
		for i < len(t) && t[i] > ' ' && t[i] != ':' && t[i] != '"' && t[i] != 127 {
			i++
		}
		if i == 0 || i+1 >= len(t) || t[i] != ':' || t[i+1] != '"' {
			break
		}
		name := string(t[:i])
		t = t[i+1:]
		i = 1
		for i < len(t) && t[i] != '"' {
			if t[i] == '\\' {
				i++
			}
			i++
		}
		if i >= len(t) {
			break
		}
		if k == name {
			v, e := strconv.Unquote(string(t[:i+1]))
			return v, e == nil
		}
		t = t[i+1:]
	}
	return "", false
}

// See internal/codegen/reflect.go. All pointer fields are relocated before
// Go package initialization, including back edges in recursive types.
type rtype struct {
	desc            unsafe.Pointer
	size            uintptr
	align           int
	kind            Kind
	flags           uint32
	text, name, pkg string
	elem, key       *rtype
	n               int
	fields          []field
	in, out         []*rtype
	methods         []method
	invoke          func(unsafe.Pointer, unsafe.Pointer)
	adapter         uint32
	ptrTo           *rtype
	mapKey          uint32
	underlying      uint64
	next            *rtype
	canonicalKey    string
	generation      uint32
}
type field struct {
	name     string
	typ      *rtype
	tag      StructTag
	pkg      string
	off      uintptr
	embedded bool
}
type SliceHeader struct {
	Data     uintptr
	Len, Cap int
}
type StringHeader struct {
	Data uintptr
	Len  int
}
type box struct{ slot, desc unsafe.Pointer }

func unpack(x any) (*rtype, unsafe.Pointer) {
	b := *(*box)(unsafe.Pointer(&x))
	if b.desc == nil {
		return nil, nil
	}
	if *(*uint32)(unsafe.Add(b.desc, -8)) != 0x52545950 {
		panic("reflect: missing type information")
	}
	typ := *(**rtype)(unsafe.Add(b.desc, -4))
	return typ, b.slot
}
func TypeOf(x any) Type {
	t, _ := unpack(x)
	if t == nil {
		return nil
	}
	return canonicalFunc(t)
}
func TypeFor[T any]() Type       { return TypeOf((*T)(nil)).Elem() }
func (t *rtype) String() string  { return t.text }
func (t *rtype) Name() string    { return t.name }
func (t *rtype) PkgPath() string { return t.pkg }
func (t *rtype) Size() uintptr   { return t.size }
func (t *rtype) Align() int      { return t.align }
func (t *rtype) FieldAlign() int { return t.align }
func (t *rtype) Kind() Kind      { return t.kind }
func (t *rtype) Bits() int {
	if t.kind < Int || t.kind > Complex128 {
		panic("reflect: Bits of non-arithmetic type")
	}
	return int(t.size) * 8
}
func (t *rtype) Elem() Type {
	if t.elem == nil {
		panic("reflect: Elem of invalid type")
	}
	return canonicalFunc(t.elem)
}
func (t *rtype) Key() Type     { t.check(Map); return canonicalFunc(t.key) }
func (t *rtype) Len() int      { t.check(Array); return t.n }
func (t *rtype) NumField() int { t.check(Struct); return len(t.fields) }
func (t *rtype) Field(i int) StructField {
	t.check(Struct)
	f := t.fields[i]
	return StructField{f.name, f.pkg, canonicalFunc(f.typ), f.tag, f.off, []int{i}, f.embedded}
}
func (t *rtype) FieldByIndex(index []int) (f StructField) {
	for i, j := range index {
		if i != 0 && t.kind == Pointer {
			t = t.elem
		}
		f = t.Field(j)
		t = t.fields[j].typ
	}
	return
}
func (t *rtype) FieldByName(name string) (StructField, bool) {
	t.check(Struct)
	embedded := false
	for i, f := range t.fields {
		if f.name == name {
			return t.Field(i), true
		}
		embedded = embedded || f.embedded
	}
	if !embedded {
		return StructField{}, false
	}
	return t.FieldByNameFunc(func(n string) bool { return n == name })
}

// Search an entire depth before descending. Multiple paths to the same
// embedded type make a matching field ambiguous, even if its type is unique.
func (t *rtype) FieldByNameFunc(match func(string) bool) (StructField, bool) {
	t.check(Struct)
	type path struct {
		typ   *rtype
		index []int
	}
	level := []path{{typ: t}}
	seen := make(map[*rtype]bool)
	ambiguous := make(map[*rtype]bool)
	for len(level) != 0 {
		var found StructField
		var next []path
		queued := make(map[*rtype]bool)
		for _, p := range level {
			seen[p.typ] = true
		}
		for _, p := range level {
			for i, f := range p.typ.fields {
				if match(f.name) {
					if found.Index != nil || ambiguous[p.typ] {
						return StructField{}, false
					}
					found = p.typ.Field(i)
					found.Index = append(append([]int(nil), p.index...), i)
					continue
				}
				if !f.embedded || found.Index != nil {
					continue
				}
				u := f.typ
				if u.kind == Pointer {
					u = u.elem
				}
				if u.kind != Struct || seen[u] {
					continue
				}
				ambiguous[u] = queued[u] || ambiguous[p.typ]
				if !queued[u] {
					queued[u] = true
					next = append(next, path{u, append(append([]int(nil), p.index...), i)})
				}
			}
		}
		if found.Index != nil {
			return found, true
		}
		level = next
	}
	return StructField{}, false
}
func (t *rtype) check(k Kind) {
	if t == nil || t.kind != k {
		panic("reflect: invalid kind")
	}
}
func (t *rtype) Comparable() bool { return t.flags&2 != 0 }
func (t *rtype) NumIn() int       { t.check(Func); return len(t.in) }
func (t *rtype) NumOut() int      { t.check(Func); return len(t.out) }
func (t *rtype) In(i int) Type    { t.check(Func); return canonicalFunc(t.in[i]) }
func (t *rtype) Out(i int) Type   { t.check(Func); return canonicalFunc(t.out[i]) }
func (t *rtype) IsVariadic() bool { t.check(Func); return t.flags&4 != 0 }
func (t *rtype) ChanDir() ChanDir { t.check(Chan); return ChanDir(t.n) }
func (t *rtype) CanSeq() bool {
	return t.kind >= Int && t.kind <= Uintptr || t.kind == Chan && t.n != int(SendDir) || t.CanSeq2() || t.iterator(1)
}
func (t *rtype) CanSeq2() bool {
	return t.kind == Array || t.kind == Slice || t.kind == String || t.kind == Map || t.kind == Pointer && t.elem.kind == Array || t.iterator(2)
}
func (t *rtype) iterator(n int) bool {
	if t.kind != Func || len(t.in) != 1 || len(t.out) != 0 {
		return false
	}
	f := t.in[0]
	return f.kind == Func && len(f.in) == n && len(f.out) == 1 && f.out[0].kind == Bool
}

type method struct {
	id        uint64
	name, pkg string
	sig       *rtype
	index     int
	bound     *rtype
}
type Method struct {
	Name, PkgPath string
	Type          Type
	Func          Value
	Index         int
}

func (m Method) IsExported() bool { return m.PkgPath == "" }
func (t *rtype) NumMethod() int {
	n := 0
	for _, m := range t.methods {
		if t.kind == Interface || m.pkg == "" {
			n++
		}
	}
	return n
}
func (t *rtype) Method(i int) Method {
	n := 0
	for _, m := range t.methods {
		if m.pkg != "" && t.kind != Interface {
			continue
		}
		if n == i {
			result := Method{Name: m.name, PkgPath: m.pkg, Index: i}
			if m.sig != nil {
				signature := m.sig
				var path unsafe.Pointer
				if t.kind != Interface && m.index < int(*(*uint32)(unsafe.Add(t.desc, 12))) {
					path = *(*unsafe.Pointer)(unsafe.Add(t.desc, 28+m.index*16))
					if path != nil && *(*uint32)(path)&(1<<16) != 0 {
						signature = methodType(m.sig, t, 0, m.bound)
					} else if path != nil && *(*uint32)(path)&(1<<8) != 0 {
						count := *(*uint32)(unsafe.Add(path, 12))
						id := *(*uint64)(unsafe.Add(path, 24+uintptr(count)*4))
						signature = methodType(m.sig, t, id, nil)
					}
				}
				result.Type = canonicalFunc(signature)
				if t.kind != Interface && m.index < int(*(*uint32)(unsafe.Add(t.desc, 12))) {
					code := *(*uint32)(unsafe.Add(t.desc, 24+m.index*16)) | (1 << 31)
					result.Func = Value{typ: signature, ptr: unsafe.Pointer(&code)}
					// A promoted method may reuse its declaring method's host
					// callback. The descriptor then supplies a receiver path and
					// the actual signature instead of a separate Wasm wrapper.
					if path != nil {
						actual := *(**rtype)(unsafe.Add(path, 20))
						if *(*uint32)(path)&(1<<17) != 0 {
							actual = m.sig
						}
						callee := Value{typ: actual, ptr: unsafe.Pointer(&code)}
						result.Func = MakeFunc(signature, func(args []Value) []Value {
							full := append([]Value(nil), args...)
							full[0] = methodReceiver(full[0], path)
							relayRecover()
							return callee.callReflect(full, actual.IsVariadic())
						})
					}
				}
			}
			return result
		}
		n++
	}
	panic("reflect: method index out of bounds")
}

// methodReceiver follows the compiler's promoted receiver path. It returns a
// normal reflected value with the declaring receiver type, preserving pointer
// identity and the value-copy behavior of an ordinary method call.
func methodReceiver(v Value, path unsafe.Pointer) Value {
	p := v.ptr
	if v.Kind() == Pointer {
		p = v.pointer()
	}
	n := *(*uint32)(unsafe.Add(path, 12))
	for i := uint32(0); i < n; i++ {
		step := *(*uint32)(unsafe.Add(path, 24+uintptr(i)*4))
		if step&(1<<30) != 0 && p == nil {
			panic("runtime error: invalid memory address or nil pointer dereference")
		}
		p = unsafe.Add(p, uintptr(step&((1<<30)-1)))
		if step&(1<<31) != 0 {
			p = *(*unsafe.Pointer)(p)
		}
	}
	if *(*uint32)(unsafe.Add(path, 4))&(1<<16) != 0 && p == nil {
		panic("runtime error: invalid memory address or nil pointer dereference")
	}
	t := *(**rtype)(unsafe.Add(path, 16))
	if t.kind == Pointer {
		return Value{typ: t, ptr: unsafe.Pointer(&p)}
	}
	return Value{typ: t, ptr: clone(p, t.size)}
}
func (t *rtype) MethodByName(name string) (Method, bool) {
	// Construct the receiver adapter and canonical signature only for the
	// matching method. Index counts the visible methods, as in Method.
	i := 0
	for j := range t.methods {
		m := &t.methods[j]
		if m.pkg != "" && t.kind != Interface {
			continue
		}
		if m.name == name {
			return t.Method(i), true
		}
		i++
	}
	return Method{}, false
}
func (t *rtype) Methods() iter.Seq[Method] {
	return func(yield func(Method) bool) {
		for i := 0; i < t.NumMethod(); i++ {
			if !yield(t.Method(i)) {
				return
			}
		}
	}
}
func (t *rtype) Fields() iter.Seq[StructField] {
	t.check(Struct)
	return func(yield func(StructField) bool) {
		for i := range t.fields {
			if !yield(t.Field(i)) {
				return
			}
		}
	}
}
func (t *rtype) Implements(u Type) bool {
	target := u.(*rtype)
	target.check(Interface)
	// Index the slices to avoid allocating copies of method records in Wasm.
	for i := range target.methods {
		wantID := target.methods[i].id
		found := false
		for j := range t.methods {
			if t.methods[j].id == wantID {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
func (t *rtype) AssignableTo(u Type) bool {
	target := u.(*rtype)
	if t == target {
		return true
	}
	if target.kind == Interface {
		return t.Implements(u)
	}
	if target.name != "" && t.name != "" {
		return false
	}
	return t.underlying == target.underlying || (t.kind == Chan && target.kind == Chan && t.elem == target.elem && t.n == int(BothDir))
}
func PointerTo(t Type) Type {
	u := t.(*rtype)
	if u.ptrTo == nil {
		u.ptrTo = internType(&rtype{kind: Pointer, size: 4, align: 4, flags: 2, mapKey: 2, text: "*" + u.text, elem: u})
	}
	return u.ptrTo
}
func PtrTo(t Type) Type { return PointerTo(t) }

func (t *rtype) OverflowInt(x int64) bool {
	if k := t.Kind(); k < Int || k > Int64 {
		panic("reflect: OverflowInt on non-int type")
	}
	shift := 64 - t.Bits()
	return (x<<shift)>>shift != x
}
func (t *rtype) OverflowUint(x uint64) bool {
	if k := t.Kind(); k < Uint || k > Uintptr {
		panic("reflect: OverflowUint on non-uint type")
	}
	return x>>t.Bits() != 0
}
func overflow32(x float64) bool {
	if x < 0 {
		x = -x
	}
	// Infinities and NaNs are representable in both widths.
	return x > 0x1.fffffep127 && x <= 0x1.fffffffffffffp1023
}
func (t *rtype) OverflowFloat(x float64) bool {
	if t.Kind() == Float32 {
		return overflow32(x)
	}
	t.check(Float64)
	return false
}
func (t *rtype) OverflowComplex(x complex128) bool {
	if t.Kind() == Complex64 {
		return overflow32(real(x)) || overflow32(imag(x))
	}
	t.check(Complex128)
	return false
}
