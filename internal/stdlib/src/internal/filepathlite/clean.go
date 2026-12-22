//go:build ignore

package filepathlite

// Recognize a common subset of normalized slash paths. Defer dot segments,
// repeated separators and empty paths to the full lexical implementation.
func alreadyClean(path string) bool {
	n := len(path)
	if n == 0 || path[n-1] == '/' {
		return false
	}
	for i := 0; i < n; i++ {
		c := path[i]
		if c == '/' && i > 0 && path[i-1] == '/' {
			return false
		}
		if c == '.' && (i == 0 || path[i-1] == '/') {
			return false
		}
	}
	return true
}
