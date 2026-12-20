//go:build ignore

package reflect

import "unsafe"

// Conversion ignores struct tags, but distinct defined field types must
// remain distinct even when their underlying representations coincide.
func sameUnderlying(a, b *rtype) bool {
	if a == b || a.underlying != 0 && a.underlying == b.underlying {
		return true
	}
	if a.kind != b.kind || a.size != b.size {
		return false
	}
	switch a.kind {
	case Struct:
		if len(a.fields) != len(b.fields) {
			return false
		}
		for i, f := range a.fields {
			g := b.fields[i]
			if f.name != g.name || f.pkg != g.pkg || f.embedded != g.embedded ||
				f.off != g.off || !sameComponent(f.typ, g.typ) {
				return false
			}
		}
		return true
	case Array, Chan:
		return a.n == b.n && sameComponent(a.elem, b.elem)
	case Slice, Pointer:
		return sameComponent(a.elem, b.elem)
	case Map:
		return sameComponent(a.key, b.key) && sameComponent(a.elem, b.elem)
	}
	return false
}
func sameComponent(a, b *rtype) bool {
	return a == b || a.name == "" && b.name == "" && sameUnderlying(a, b)
}

func textSlice(t *rtype) bool {
	return t.kind == Slice && t.elem.pkg == "" && (t.elem.kind == Uint8 || t.elem.kind == Int32)
}

func (t *rtype) ConvertibleTo(target Type) bool {
	u := target.(*rtype)
	if u.kind == Interface {
		return t.Implements(target)
	}
	switch {
	case t.kind >= Int && t.kind <= Float64:
		return u.kind >= Int && u.kind <= Float64 || t.kind <= Uintptr && u.kind == String
	case t.kind == Complex64 || t.kind == Complex128:
		return u.kind == Complex64 || u.kind == Complex128
	case t.kind == String && textSlice(u), u.kind == String && textSlice(t):
		return true
	case t.kind == Slice && u.kind == Pointer && u.elem.kind == Array:
		return t.elem == u.elem.elem
	case t.kind == Slice && u.kind == Array:
		return t.elem == u.elem
	case t.kind == Pointer && u.kind == Pointer && t.name == "" && u.name == "":
		return sameUnderlying(t.elem, u.elem)
	case t.kind == Chan && u.kind == Chan && t.n == int(BothDir) && (t.name == "" || u.name == ""):
		return t.elem == u.elem
	}
	return sameUnderlying(t, u)
}

func (v Value) CanConvert(t Type) bool {
	if !v.Type().ConvertibleTo(t) {
		return false
	}
	if v.Kind() == Slice {
		switch t.Kind() {
		case Array:
			return v.Len() >= t.Len()
		case Pointer:
			return v.Len() >= t.Elem().Len()
		}
	}
	return true
}

func (v Value) Convert(t Type) Value {
	if !v.CanConvert(t) {
		panic("reflect: incompatible conversion")
	}
	dst := Zero(t)
	dst.addr = true
	switch {
	case dst.Kind() == Interface:
		// Keep restrictions on unexported fields on the result itself.
		src := v
		src.ro = false
		*(*any)(dst.ptr) = src.Interface()
	case dst.Kind() == v.Kind():
		if v.ptr != nil {
			move(dst.ptr, v.ptr, dst.typ.size)
		}
	case dst.CanInt() || dst.CanUint():
		var x uint64
		switch {
		case v.CanInt():
			x = uint64(v.Int())
		case v.CanUint():
			x = v.Uint()
		case dst.CanInt():
			x = uint64(int64(v.Float()))
		default:
			x = uint64(v.Float())
		}
		move(dst.ptr, unsafe.Pointer(&x), dst.typ.size)
	case dst.CanFloat():
		switch {
		case v.CanInt():
			dst.SetFloat(float64(v.Int()))
		case v.CanUint():
			dst.SetFloat(float64(v.Uint()))
		default:
			dst.SetFloat(v.Float())
		}
	case dst.CanComplex():
		dst.SetComplex(v.Complex())
	case dst.Kind() == String && v.Kind() == Slice:
		if v.typ.elem.kind == Uint8 {
			dst.SetString(string(v.Bytes()))
		} else {
			dst.SetString(string(unsafe.Slice((*rune)(v.pointer()), v.Len())))
		}
	case dst.Kind() == String:
		var n uint64
		if v.CanInt() {
			n = uint64(v.Int())
		} else {
			n = v.Uint()
		}
		if n > 0x10ffff || 0xd800 <= n && n <= 0xdfff {
			n = 0xfffd
		}
		dst.SetString(string(rune(n)))
	case dst.Kind() == Slice:
		if dst.typ.elem.kind == Uint8 {
			*(*[]byte)(dst.ptr) = []byte(v.String())
		} else {
			*(*[]rune)(dst.ptr) = []rune(v.String())
		}
	case dst.Kind() == Pointer:
		*(*unsafe.Pointer)(dst.ptr) = v.pointer()
	case dst.Kind() == Array:
		move(dst.ptr, v.pointer(), dst.typ.size)
	}
	dst.addr = false
	dst.ro = v.ro
	return dst
}
