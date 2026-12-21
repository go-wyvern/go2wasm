package runtime

// The frontend compiles this file as the virtual runtime package, so the
// dynamic types and methods of recovered values use ordinary Go interfaces.
type Error interface {
	error
	RuntimeError()
}

type PanicNilError struct{ _ [0]*PanicNilError }

func (*PanicNilError) Error() string { return "panic called with nil argument" }
func (*PanicNilError) RuntimeError() {}

// TypeAssertionError identifies failed, single-result type assertions.
type TypeAssertionError struct{ message string }

func (e *TypeAssertionError) Error() string { return e.message }

func newAssertionPanic(source, concrete, target, missing string) *any {
	const prefix = "interface conversion: "
	var text string
	switch {
	case concrete == "":
		text = source + " is nil, not " + target
	case missing != "":
		text = concrete + " is not " + target + ": missing method " + missing
	default:
		text = source + " is " + concrete + ", not " + target
		if concrete == target {
			text += " (types from different scopes)"
		}
	}
	return newPanic(&TypeAssertionError{message: prefix + text}, 0)
}

func newMethodPanic(message string) *any {
	return newPanic(errorString(message), 0)
}

func newFault(code int, name string) *any {
	if (code == faultUnhashable || code == faultCompare) && name != "" {
		return newPanic(faultMessage(code)+" "+errorString(name), 0)
	}
	return newPanic(nil, code)
}

func (*TypeAssertionError) RuntimeError() {}

type errorString string

func (s errorString) Error() string { return string(s) }
func (errorString) RuntimeError()   {}

func faultMessage(code int) errorString {
	const prefix = "runtime error: "
	switch code {
	case faultBounds:
		return prefix + "index out of range"
	case faultSlice:
		return prefix + "slice bounds out of range"
	case faultMakeSlice:
		return prefix + "makeslice: len out of range"
	case faultMakeSliceCap:
		return prefix + "makeslice: cap out of range"
	case faultUnsafeSliceLen:
		return prefix + "unsafe.Slice: len out of range"
	case faultUnsafeSliceNil:
		return prefix + "unsafe.Slice: ptr is nil and len is not zero"
	case faultUnsafeStringLen:
		return prefix + "unsafe.String: len out of range"
	case faultUnsafeStringNil:
		return prefix + "unsafe.String: ptr is nil and len is not zero"
	case faultNilMap:
		return prefix + "assignment to entry in nil map"
	case faultUnhashable:
		return prefix + "hash of unhashable type"
	case faultCompare:
		return prefix + "comparing uncomparable type"
	case faultDivide:
		return prefix + "integer divide by zero"
	case faultMakeChan:
		return "makechan: size out of range"
	case faultSendClosed:
		return "send on closed channel"
	case faultCloseNil:
		return "close of nil channel"
	case faultCloseClosed:
		return "close of closed channel"
	case faultShift:
		return prefix + "negative shift amount"
	case faultBubbleChannel:
		return "synctest: channel operation from outside its bubble"
	default:
		return prefix + "invalid memory address or nil pointer dereference"
	}
}

// The typed runtime cannot depend on strconv, which itself uses runtime
// errors. Nonnegative wasm32 lengths have at most ten decimal digits.
func decimalLength(n int) string {
	var buf [10]byte
	i := len(buf)
	for {
		i--
		buf[i] = '0' + byte(n%10)
		n /= 10
		if n == 0 {
			return string(buf[i:])
		}
	}
}

func newArrayPanic(have, want int) *any {
	msg := "runtime error: cannot convert slice with length " + decimalLength(have) +
		" to array or pointer to array with length " + decimalLength(want)
	return newPanic(errorString(msg), 0)
}

// Use a distinct cell even for a re-panic of the same interface. Consuming
// one panic must never mutate its payload or an enclosing panic.
func newPanic(value any, code int) *any {
	if code == faultAssert {
		value = &TypeAssertionError{message: "interface conversion failed"}
	} else if code != 0 {
		value = faultMessage(code)
	} else if value == nil {
		value = &PanicNilError{}
	}
	return &value
}

// Value bits survive narrowing in the Wasm helpers. Only the cold error
// path needs to format them, including unsigned values above MaxInt64.
func boundText(v uint64, negative bool) string {
	var b [21]byte
	i := len(b)
	if negative {
		v = 0 - v
	}
	for {
		i--
		b[i] = '0' + byte(v%10)
		v /= 10
		if v == 0 {
			break
		}
	}
	if negative {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// Check the rightmost subscript first, as in Go. flags holds the
// subscript count, the capacity bit and one signedness bit per operand.
func newBoundsPanic(limit int, lo, hi, max uint64, flags int) *any {
	negLo := flags&8 != 0 && int64(lo) < 0
	negHi := flags&16 != 0 && int64(hi) < 0
	negMax := flags&32 != 0 && int64(max) < 0
	prefix := "runtime error: slice bounds out of range ["
	end := "] with length "
	if flags&4 != 0 {
		end = "] with capacity "
	}
	a := boundText(lo, negLo)
	b := boundText(hi, negHi)
	c := boundText(max, negMax)
	var msg string
	switch flags & 3 {
	case 1:
		msg = "runtime error: index out of range [" + a
		if negLo {
			msg += "]"
		} else {
			msg += end + decimalLength(limit)
		}
	case 2:
		switch {
		case negHi:
			msg = prefix + ":" + b + "]"
		case hi > uint64(limit):
			msg = prefix + ":" + b + end + decimalLength(limit)
		case negLo:
			msg = prefix + a + ":]"
		default:
			msg = prefix + a + ":" + b + "]"
		}
	case 3:
		switch {
		case negMax:
			msg = prefix + "::" + c + "]"
		case max > uint64(limit):
			msg = prefix + "::" + c + end + decimalLength(limit)
		case negHi:
			msg = prefix + ":" + b + ":]"
		case hi > max:
			msg = prefix + ":" + b + ":" + c + "]"
		case negLo:
			msg = prefix + a + "::]"
		default:
			msg = prefix + a + ":" + b + ":]"
		}
	}
	return newPanic(errorString(msg), 0)
}
