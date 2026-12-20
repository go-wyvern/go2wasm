//go:build ignore

package fmt

import (
	"reflect"
	"strconv"
	"unicode/utf8"
)

type State interface {
	Write([]byte) (int, error)
	Width() (int, bool)
	Precision() (int, bool)
	Flag(int) bool
}

type Formatter interface {
	Format(State, rune)
}

func FormatString(s State, verb rune) string {
	b := []byte{'%'}
	for _, flag := range " +-#0" {
		if s.Flag(int(flag)) {
			b = append(b, byte(flag))
		}
	}
	if width, ok := s.Width(); ok {
		b = strconv.AppendInt(b, int64(width), 10)
	}
	if prec, ok := s.Precision(); ok {
		b = append(b, '.')
		b = strconv.AppendInt(b, int64(prec), 10)
	}
	return string(utf8.AppendRune(b, verb))
}

type formatState struct {
	f   field
	buf []byte
}

func (s *formatState) Write(b []byte) (int, error) {
	s.buf = append(s.buf, b...)
	return len(b), nil
}

func (s *formatState) WriteString(text string) (int, error) {
	s.buf = append(s.buf, text...)
	return len(text), nil
}

func (s *formatState) Width() (int, bool) {
	return s.f.width, s.f.hasWidth || s.f.width != 0
}

func (s *formatState) Precision() (int, bool) {
	return max(0, s.f.prec), s.f.prec >= 0
}

func (s *formatState) Flag(c int) bool {
	switch c {
	case ' ':
		return s.f.space
	case '+':
		return s.f.plus || s.f.names
	case '-':
		return s.f.left
	case '#':
		return s.f.sharp
	case '0':
		return s.f.zero
	}
	return false
}

// A formatter is responsible for its own padding and precision. Preserve
// bytes written before a panic, including writes from nested Fprintf calls.
func (f field) custom(verb rune, v Formatter) (out string) {
	s := &formatState{f: f}
	defer func() {
		if r := recover(); r != nil {
			if p := reflect.ValueOf(v); p.Kind() == reflect.Pointer && p.IsNil() {
				out = string(s.buf) + "<nil>"
				return
			}
			// Avoid calling a panicking Formatter recursively.
			var reason string
			if _, again := r.(Formatter); again {
				reason = field{prec: -1}.reflected('v', reflect.ValueOf(r), 0)
			} else {
				reason = Sprint(r)
			}
			out = string(s.buf) + "%!" + string(verb) + "(PANIC=Format method: " + reason + ")"
		}
	}()
	v.Format(s, verb)
	return string(s.buf)
}

// A nil receiver may have a useful String method. Invoke it first, then
// print <nil> if dispatch through a value-receiver wrapper panics.
func (f field) method(verb rune, x any, method string) (out string) {
	defer func() {
		if r := recover(); r != nil {
			if p := reflect.ValueOf(x); p.Kind() == reflect.Pointer && p.IsNil() {
				out = "<nil>"
				return
			}
			detail := field{prec: -1}.reflected('v', reflect.ValueOf(r), 0)
			out = "%!" + string(verb) + "(PANIC=" + method + " method: " + detail + ")"
		}
	}()
	switch method {
	case "GoString":
		return f.pad(x.(GoStringer).GoString())
	case "Error":
		return f.text(verb, x.(error).Error())
	default:
		return f.text(verb, x.(Stringer).String())
	}
}
