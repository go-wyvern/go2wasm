//go:build ignore

package embed

// Go2wasmFS decodes the directory index emitted by the Go frontend. Keep
// names and contents as slices of the module's immutable data segment.
func Go2wasmFS(count int, table string) FS {
	files := make([]file, count)
	for i := range files {
		files[i].name, table = field(table)
		files[i].data, table = field(table)
	}
	return FS{files: &files}
}

func field(s string) (string, string) {
	n := int(s[0]) | int(s[1])<<8 | int(s[2])<<16 | int(s[3])<<24
	return s[4 : 4+n], s[4+n:]
}
