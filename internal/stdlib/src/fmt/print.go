//go:build ignore

// Package fmt formats and scans values using the module's Go type graph.
package fmt

import (
	"errors"
	"io"
	"reflect"
	"strconv"
	"unicode/utf8"
)

type Stringer interface{ String() string }
type GoStringer interface{ GoString() string }

func Print(a ...any) (int, error)                 { return write(Sprint(a...)) }
func Println(a ...any) (int, error)               { return write(Sprintln(a...)) }
func Printf(format string, a ...any) (int, error) { return write(Sprintf(format, a...)) }

func write(s string) (int, error) {
	print(s)
	return len(s), nil
}

func Fprint(w io.Writer, a ...any) (int, error)   { return w.Write(Append(nil, a...)) }
func Fprintln(w io.Writer, a ...any) (int, error) { return w.Write(Appendln(nil, a...)) }
func Fprintf(w io.Writer, format string, a ...any) (int, error) {
	return w.Write(Appendf(nil, format, a...))
}
func Sprint(a ...any) string {
	// A sole built-in operand needs no separator or formatting state.
	// Named types can implement Formatter or Stringer and go through join.
	if len(a) == 1 {
		switch v := a[0].(type) {
		case string:
			return v
		case int:
			return strconv.Itoa(v)
		case int64:
			return strconv.FormatInt(v, 10)
		case uint:
			return strconv.FormatUint(uint64(v), 10)
		case uint64:
			return strconv.FormatUint(v, 10)
		case bool:
			return strconv.FormatBool(v)
		}
	}
	return string(Append(nil, a...))
}
func Sprintln(a ...any) string               { return string(Appendln(nil, a...)) }
func Sprintf(format string, a ...any) string { return string(Appendf(nil, format, a...)) }
func Append(dst []byte, a ...any) []byte     { return join(dst, false, a) }
func Appendln(dst []byte, a ...any) []byte   { return join(dst, true, a) }
func Appendf(dst []byte, format string, a ...any) []byte {
	return formatArgs(dst, format, a, nil)
}

func join(dst []byte, line bool, a []any) []byte {
	prevString := false
	for i, x := range a {
		_, str := x.(string)
		if i > 0 && (line || !str && !prevString) {
			dst = append(dst, ' ')
		}
		dst = append(dst, field{prec: -1}.value('v', x)...)
		prevString = str
	}
	if line {
		dst = append(dst, '\n')
	}
	return dst
}

type wrapped struct {
	message string
	err     error
}

func (w *wrapped) Error() string { return w.message }
func (w *wrapped) Unwrap() error { return w.err }

type group struct {
	message string
	errs    []error
}

func (w *group) Error() string   { return w.message }
func (w *group) Unwrap() []error { return w.errs }

func Errorf(format string, a ...any) error {
	// Group wrapped errors in operand order even with explicit indices.
	causes := make([]error, len(a))
	msg := string(formatArgs(nil, format, a, causes))
	out := causes[:0]
	for _, cause := range causes {
		if cause != nil {
			out = append(out, cause)
		}
	}
	switch len(out) {
	case 0:
		return errors.New(msg)
	case 1:
		return &wrapped{msg, out[0]}
	default:
		return &group{msg, out}
	}
}

type field struct {
	hasWidth                              bool
	left, zero, plus, sharp, space, names bool
	width, prec                           int
}

// Bound width and precision before using them as allocation sizes.
const limit = 1_000_000

func number(s string, i int) (int, int) {
	n := 0
	for i < len(s) && '0' <= s[i] && s[i] <= '9' {
		n = n*10 + int(s[i]-'0')
		if n > limit {
			return 0, len(s)
		}
		i++
	}
	return n, i
}

// formatArgs walks each directive once. Only Errorf supplies a non-nil
// slice to receive wrapped operands at their original argument indices.
func formatArgs(dst []byte, format string, a []any, causes []error) []byte {
	arg := 0
	reordered := false
	for i := 0; i < len(format); {
		start := i
		for i < len(format) && format[i] != '%' {
			i++
		}
		dst = append(dst, format[start:i]...)
		if i == len(format) {
			break
		}
		i++
		f := field{prec: -1}
	flags:
		for i < len(format) {
			switch format[i] {
			case '-':
				f.left = true
			case '0':
				f.zero = true
			case '+':
				f.plus = true
			case ' ':
				f.space = true
			case '#':
				f.sharp = true
			default:
				break flags
			}
			i++
		}
		// Optional [index] before width, precision or the final verb.
		badIndex := false
		for part := 0; part < 3; part++ {
			if i < len(format) && format[i] == '[' {
				reordered = true
				n, end := number(format, i+1)
				if end >= len(format) || format[end] != ']' || n < 1 || n > len(a) {
					badIndex = true
				} else {
					arg = n - 1
				}
				i = min(end+1, len(format))
			}
			if part == 2 {
				break
			}
			n := 0
			if i < len(format) && format[i] == '*' {
				i++
				valid := false
				if arg < len(a) {
					n, valid = a[arg].(int)
					arg++
				}
				if part == 0 {
					f.hasWidth = valid && -limit <= n && n <= limit
				}
				if !valid || n < -limit || n > limit || part == 1 && n < 0 {
					if part == 0 {
						dst = append(dst, "%!(BADWIDTH)"...)
						n = 0
					} else {
						dst = append(dst, "%!(BADPREC)"...)
						n = -1
					}
				}
			} else {
				n, i = number(format, i)
			}
			if part == 1 {
				f.prec = n
				continue
			}
			if n < 0 {
				f.left = true
				f.zero = false
				n = -n
			}
			f.width = n
			if i >= len(format) || format[i] != '.' {
				part++
				continue
			}
			i++
		}
		if i == len(format) {
			return append(dst, "%!(NOVERB)"...)
		}
		verb, size := utf8.DecodeRuneInString(format[i:])
		i += size
		switch {
		case verb == '%':
			dst = append(dst, '%')
		case badIndex:
			dst = append(dst, "%!"+string(verb)+"(BADINDEX)"...)
		case arg >= len(a):
			dst = append(dst, "%!"+string(verb)+"(MISSING)"...)
		default:
			if verb == 'w' && causes != nil {
				if cause, ok := a[arg].(error); ok {
					causes[arg] = cause
					verb = 'v'
				}
			}
			dst = append(dst, f.value(verb, a[arg])...)
			arg++
		}
	}
	if arg < len(a) && !reordered {
		dst = append(dst, "%!(EXTRA "...)
		for i, x := range a[arg:] {
			if i > 0 {
				dst = append(dst, ", "...)
			}
			if x != nil {
				dst = append(dst, typeName(x)+"="...)
			}
			dst = append(dst, field{prec: -1}.value('v', x)...)
		}
		dst = append(dst, ')')
	}
	return dst
}

func repeat(b byte, n int) string {
	if n <= 0 {
		return ""
	}
	a := make([]byte, n)
	for i := range a {
		a[i] = b
	}
	return string(a)
}

func (f field) pad(s string) string {
	if f.width == 0 {
		return s
	}
	n := f.width - utf8.RuneCountInString(s)
	if n <= 0 {
		return s
	}
	if f.left {
		return s + repeat(' ', n)
	}
	if f.zero {
		return repeat('0', n) + s
	}
	return repeat(' ', n) + s
}

func upper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] -= 'a' - 'A'
		}
	}
	return string(b)
}

func (f field) text(verb rune, s string) string {
	if verb == 'x' || verb == 'X' {
		if f.prec >= 0 {
			s = s[:min(f.prec, len(s))]
		}
		digits := "0123456789abcdef"
		if verb == 'X' {
			digits = "0123456789ABCDEF"
		}
		var out []byte
		for i := 0; i < len(s); i++ {
			if f.space && i > 0 {
				out = append(out, ' ')
			}
			if f.sharp && (f.space || i == 0) {
				out = append(out, '0', byte(verb))
			}
			out = append(out, digits[s[i]>>4], digits[s[i]&15])
		}
		return f.pad(string(out))
	}
	if f.prec >= 0 {
		count := 0
		for i := range s {
			if count == f.prec {
				s = s[:i]
				break
			}
			count++
		}
	}
	if verb == 'q' || verb == 'v' && f.sharp {
		switch {
		case verb == 'q' && f.sharp && strconv.CanBackquote(s):
			s = "`" + s + "`"
		case verb == 'q' && f.plus:
			s = strconv.QuoteToASCII(s)
		default:
			s = strconv.Quote(s)
		}
	}
	return f.pad(s)
}

func (f field) sign(negative bool) string {
	if negative {
		return "-"
	}
	if f.plus {
		return "+"
	}
	if f.space {
		return " "
	}
	return ""
}

func (f field) integer(verb rune, u uint64, signed bool) string {
	if verb == 'c' || verb == 'q' {
		r := rune(u)
		if u > utf8.MaxRune {
			r = utf8.RuneError
		}
		if verb == 'c' {
			return f.pad(string(r))
		}
		if f.plus {
			return f.pad(strconv.QuoteRuneToASCII(r))
		}
		return f.pad(strconv.QuoteRune(r))
	}
	if verb == 'U' {
		f.zero = false
		h := upper(strconv.FormatUint(u, 16))
		s := "U+" + repeat('0', max(4, f.prec)-len(h)) + h
		if f.sharp && u <= utf8.MaxRune && strconv.IsPrint(rune(u)) {
			s += " '" + string(rune(u)) + "'"
		}
		return f.pad(s)
	}
	negative := signed && int64(u) < 0
	if negative {
		u = -u
	}
	if verb == 'v' && f.sharp && !signed {
		verb = 'x'
	}
	base, prefix := 10, ""
	switch verb {
	case 'b':
		base = 2
		if f.sharp {
			prefix = "0b"
		}
	case 'o', 'O':
		base = 8
		if verb == 'O' {
			prefix = "0o"
		}
	case 'x', 'X':
		base = 16
		if f.sharp {
			prefix = "0" + string(verb)
		}
	}
	if u == 0 && f.prec == 0 {
		f.zero = false
		return f.pad("")
	}
	s := strconv.FormatUint(u, base)
	if verb == 'X' {
		s = upper(s)
	}
	sign := f.sign(negative)
	n := f.prec
	if f.zero && !f.left && n < 0 {
		n = f.width - len(sign)
	}
	s = repeat('0', n-len(s)) + s
	if base == 8 && f.sharp && s[0] != '0' {
		prefix += "0"
	}
	f.zero = false
	return f.pad(sign + prefix + s)
}

func (f field) floating(verb rune, x float64, bits int) string {
	prec := f.prec
	if verb == 'v' {
		verb = 'g'
		f.sharp = false
	}
	if verb == 'F' {
		verb = 'f'
	}
	if prec < 0 && (verb == 'f' || verb == 'e' || verb == 'E') {
		prec = 6
	}
	s := strconv.FormatFloat(x, byte(verb), prec, bits)
	sign := f.sign(s[0] == '-')
	if s[0] == '-' || s[0] == '+' {
		if s[0] == '+' && sign == "" {
			sign = "+"
		}
		s = s[1:]
	}
	if s == "Inf" || s == "NaN" {
		f.zero = false
		return f.pad(sign + s)
	}
	if f.sharp && verb != 'b' {
		// Keep the decimal point and significant trailing zeros for %#g.
		exp, point, count := len(s), false, 0
		for i, r := range s {
			if r == 'p' || r == 'P' || (verb != 'x' && verb != 'X' && (r == 'e' || r == 'E')) {
				exp = i
				break
			}
			if r == '.' {
				point = true
			} else if r != '0' || count > 0 {
				count++
			}
		}
		zeros := 0
		if verb == 'g' || verb == 'G' || verb == 'x' {
			if prec < 0 {
				prec = 6
			}
			zeros = prec - max(count, 1)
		}
		frac := repeat('0', zeros)
		if !point {
			frac = "." + frac
		}
		s = s[:exp] + frac + s[exp:]
	}
	if f.zero && !f.left {
		return sign + repeat('0', f.width-len(sign)-len(s)) + s
	}
	return f.pad(sign + s)
}

func typeName(x any) string {
	if x == nil {
		return "<nil>"
	}
	return reflect.TypeOf(x).String()
}

func (f field) value(verb rune, x any) string {
	if verb == 'T' {
		return f.pad(typeName(x))
	}
	if verb != 'p' && verb != 'w' {
		if formatter, ok := x.(Formatter); ok {
			return f.custom(verb, formatter)
		}
	}
	if verb == 'v' {
		f.names = f.names || f.plus
		f.plus = false
	}
	if x == nil {
		if verb == 'v' {
			return f.pad("<nil>")
		}
		return "%!" + string(verb) + "(<nil>)"
	}
	if verb == 'v' && f.sharp {
		if s, ok := x.(GoStringer); ok {
			return f.method(verb, s, "GoString")
		}
	} else if verb == 's' || verb == 'q' || verb == 'x' || verb == 'X' || verb == 'v' {
		switch v := x.(type) {
		case error:
			return f.method(verb, v, "Error")
		case Stringer:
			return f.method(verb, v, "String")
		}
	}
	switch v := x.(type) {
	case string:
		switch verb {
		case 's', 'v', 'q', 'x', 'X':
			return f.text(verb, v)
		}
	case []byte:
		switch verb {
		case 's', 'q', 'x', 'X':
			return f.text(verb, string(v))
		}
	case bool:
		if verb == 't' || verb == 'v' {
			return f.pad(strconv.FormatBool(v))
		}
	case float32, float64, complex64, complex128:
		switch verb {
		case 'v', 'b', 'e', 'E', 'f', 'F', 'g', 'G', 'x', 'X':
			var c complex128
			bits := 64
			switch v := x.(type) {
			case float32:
				return f.floating(verb, float64(v), 32)
			case float64:
				return f.floating(verb, v, 64)
			case complex64:
				c = complex128(v)
				bits = 32
			case complex128:
				c = v
			}
			re := f.floating(verb, real(c), bits)
			f.plus = true
			return "(" + re + f.floating(verb, imag(c), bits) + "i)"
		}
	default:
		switch verb {
		case 'v', 'b', 'c', 'd', 'o', 'O', 'q', 'x', 'X', 'U':
			switch v := x.(type) {
			case int:
				return f.integer(verb, uint64(v), true)
			case int8:
				return f.integer(verb, uint64(v), true)
			case int16:
				return f.integer(verb, uint64(v), true)
			case int32:
				return f.integer(verb, uint64(v), true)
			case int64:
				return f.integer(verb, uint64(v), true)
			case uint:
				return f.integer(verb, uint64(v), false)
			case uint8:
				return f.integer(verb, uint64(v), false)
			case uint16:
				return f.integer(verb, uint64(v), false)
			case uint32:
				return f.integer(verb, uint64(v), false)
			case uint64:
				return f.integer(verb, v, false)
			case uintptr:
				return f.integer(verb, uint64(v), false)
			}
		}
	}
	return f.reflected(verb, reflect.ValueOf(x), 0)
}
