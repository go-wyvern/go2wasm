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
		return prefix + "makeslice: len or cap out of range"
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
