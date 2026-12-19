//go:build ignore

package errors

// The same test is performed by the interface equality operator. It
// panics for uncomparable values, which never match by equality in Is.
func comparableError(e error) (ok bool) {
	defer func() { recover() }()
	_ = e == e
	return true
}

// Infer the target type instead of consulting the reflect runtime.
func As[E error](err error, target *E) bool {
	if err == nil {
		return false
	}
	if target == nil {
		panic("errors: target must be a non-nil pointer")
	}
	x, ok := asType(err, &target)
	if ok {
		*target = x
	}
	return ok
}
