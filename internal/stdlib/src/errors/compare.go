//go:build ignore

package errors

// The same test is performed by the interface equality operator. It
// panics for uncomparable values, which never match by equality in Is.
func comparableError(e error) (ok bool) {
	defer func() { recover() }()
	_ = e == e
	return true
}
