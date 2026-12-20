//go:build ignore

package fmt

import (
	"reflect"
	"strconv"
)

func (f field) reflected(verb rune, v reflect.Value, depth int) string {
	if !v.IsValid() {
		return "<nil>"
	}
	k := v.Kind()
	literal := verb == 'v' && f.sharp
	if verb == 'p' {
		switch k {
		case reflect.Pointer, reflect.Chan, reflect.Func, reflect.Map, reflect.Slice, reflect.UnsafePointer:
			f.sharp = !f.sharp
			return f.integer('x', uint64(v.Pointer()), false)
		}
	}
	if depth > 0 && v.CanInterface() && k != reflect.Interface {
		if x, ok := v.Interface().(Formatter); ok {
			return f.custom(verb, x)
		}
		if literal {
			if x, ok := v.Interface().(GoStringer); ok {
				return f.method(verb, x, "GoString")
			}
		} else if verb == 'v' || verb == 's' || verb == 'q' || verb == 'x' || verb == 'X' {
			switch x := v.Interface().(type) {
			case error:
				return f.method(verb, x, "Error")
			case Stringer:
				return f.method(verb, x, "String")
			}
		}
	}
	switch k {
	case reflect.Interface:
		if v.IsNil() {
			if literal {
				return v.Type().String() + "(nil)"
			}
			return "<nil>"
		}
		return f.reflected(verb, v.Elem(), depth+1)
	case reflect.Pointer, reflect.UnsafePointer, reflect.Chan, reflect.Func:
		if k == reflect.Pointer && depth == 0 && !v.IsNil() {
			switch v.Elem().Kind() {
			case reflect.Struct, reflect.Array, reflect.Slice, reflect.Map:
				return "&" + f.reflected(verb, v.Elem(), depth+1)
			}
		}
		s := "0x" + strconv.FormatUint(uint64(v.Pointer()), 16)
		if v.IsNil() {
			s = "<nil>"
			if literal {
				s = "nil"
			}
		}
		if literal {
			return "(" + v.Type().String() + ")(" + s + ")"
		}
		if verb == 'v' {
			return f.pad(s)
		}
		switch verb {
		case 'x', 'X', 'd', 'o', 'b':
			return f.integer(verb, uint64(v.Pointer()), false)
		}
	case reflect.Struct, reflect.Map, reflect.Slice, reflect.Array:
		if (k == reflect.Array || k == reflect.Slice) && v.Type().Elem().Kind() == reflect.Uint8 {
			switch verb {
			case 's', 'q', 'x', 'X':
				b := make([]byte, v.Len())
				for i := range b {
					b[i] = byte(v.Index(i).Uint())
				}
				return f.text(verb, string(b))
			}
		}
		left, right, sep := "[", "]", " "
		if k == reflect.Struct {
			left, right = "{", "}"
		}
		if k == reflect.Map {
			left = "map["
		}
		if literal {
			typ := v.Type().String()
			if typ == "[]uint8" {
				typ = "[]byte"
			}
			if (k == reflect.Slice || k == reflect.Map) && v.IsNil() {
				return typ + "(nil)"
			}
			left, right, sep = typ+"{", "}", ", "
		}
		out := []byte(left)
		if k == reflect.Map {
			for i, kv := range sortedMap(v) {
				if i > 0 {
					out = append(out, sep...)
				}
				out = append(out, f.reflected(verb, kv.key, depth+1)...)
				out = append(out, ':')
				out = append(out, f.reflected(verb, kv.value, depth+1)...)
			}
		} else {
			var n int
			if k == reflect.Struct {
				n = v.NumField()
			} else {
				n = v.Len()
			}
			for i := 0; i < n; i++ {
				if i > 0 {
					out = append(out, sep...)
				}
				var val reflect.Value
				if k == reflect.Struct {
					if literal || f.names {
						out = append(out, v.Type().Field(i).Name...)
						out = append(out, ':')
					}
					val = v.Field(i)
				} else {
					val = v.Index(i)
				}
				out = append(out, f.reflected(verb, val, depth+1)...)
			}
		}
		return string(out) + right
	case reflect.String:
		if verb == 's' || verb == 'q' || verb == 'v' || verb == 'x' || verb == 'X' {
			return f.text(verb, v.String())
		}
	case reflect.Bool:
		if verb == 't' || verb == 'v' {
			return f.pad(strconv.FormatBool(v.Bool()))
		}
	default:
		switch verb {
		case 'v', 'b', 'c', 'd', 'o', 'O', 'q', 'x', 'X', 'U':
			if v.CanInt() {
				return f.integer(verb, uint64(v.Int()), true)
			}
			if v.CanUint() {
				return f.integer(verb, v.Uint(), false)
			}
		}
		switch verb {
		case 'v', 'b', 'e', 'E', 'f', 'F', 'g', 'G', 'x', 'X':
			if v.CanFloat() {
				return f.floating(verb, v.Float(), v.Type().Bits())
			}
			if v.CanComplex() {
				z, bits := v.Complex(), v.Type().Bits()/2
				re := f.floating(verb, real(z), bits)
				f.plus = true
				return "(" + re + f.floating(verb, imag(z), bits) + "i)"
			}
		}
	}
	if verb == 'v' {
		return "<invalid Value>"
	}
	return "%!" + string(verb) + "(" + v.Type().String() + "=" + f.reflected('v', v, depth) + ")"
}

type pair struct{ key, value reflect.Value }

func sortedMap(v reflect.Value) []pair {
	list := make([]pair, 0, v.Len())
	it := v.MapRange()
	for it.Next() {
		p := pair{it.Key(), it.Value()}
		i := len(list)
		list = append(list, p)
		for i > 0 && keyLess(p.key, list[i-1].key) {
			list[i] = list[i-1]
			i--
		}
		list[i] = p
	}
	return list
}
func keyLess(a, b reflect.Value) bool {
	if !a.IsValid() {
		return b.IsValid()
	}
	if !b.IsValid() {
		return false
	}
	if a.Type() != b.Type() {
		return a.Type().String() < b.Type().String()
	}
	switch a.Kind() {
	case reflect.Bool:
		return !a.Bool() && b.Bool()
	case reflect.String:
		return a.String() < b.String()
	case reflect.Interface:
		return keyLess(a.Elem(), b.Elem())
	case reflect.Array, reflect.Struct:
		var n int
		if a.Kind() == reflect.Array {
			n = a.Len()
		} else {
			n = a.NumField()
		}
		for i := 0; i < n; i++ {
			var x, y reflect.Value
			if a.Kind() == reflect.Array {
				x, y = a.Index(i), b.Index(i)
			} else {
				x, y = a.Field(i), b.Field(i)
			}
			if keyLess(x, y) {
				return true
			}
			if keyLess(y, x) {
				return false
			}
		}
		return false
	default:
		if a.CanInt() {
			return a.Int() < b.Int()
		}
		if a.CanUint() {
			return a.Uint() < b.Uint()
		}
		if a.CanFloat() {
			x, y := a.Float(), b.Float()
			return x < y || x != x && y == y
		}
		if a.CanComplex() {
			x, y := a.Complex(), b.Complex()
			return real(x) < real(y) || real(x) == real(y) && imag(x) < imag(y)
		}
		return a.Pointer() < b.Pointer()
	}
}
