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
// Diagnostic text is intentionally independent of Go's native type tables.
type TypeAssertionError struct{ _ [0]*TypeAssertionError }

func (*TypeAssertionError) Error() string { return "interface conversion failed" }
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
		value = &TypeAssertionError{}
	} else if code != 0 {
		value = faultMessage(code)
	} else if value == nil {
		value = &PanicNilError{}
	}
	return &value
}
