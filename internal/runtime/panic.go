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

func (s errorString) Error() string { return "runtime error: " + string(s) }
func (errorString) RuntimeError()   {}

func faultMessage(code int) errorString {
	switch code {
	case faultBounds:
		return "index out of range"
	case faultSlice:
		return "slice bounds out of range"
	case faultMakeSlice:
		return "makeslice: len or cap out of range"
	case faultNilMap:
		return "assignment to entry in nil map"
	case faultUnhashable:
		return "hash of unhashable type"
	case faultCompare:
		return "comparing uncomparable type"
	case faultDivide:
		return "integer divide by zero"
	case faultShift:
		return "negative shift amount"
	default:
		return "invalid memory address or nil pointer dereference"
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
