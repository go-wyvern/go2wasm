//go:build ignore

package os

import (
	"io"
	"runtime"
	"strings"
	"time"
	"unsafe"
)

// Optional go2wasm.fs.read import. Host operations receive relative paths
// and either a read offset or one of the negative metadata operation codes.
func hostFS(op, name, nameLen, out, outLen uint32) int32 { return -1 }

const (
	rootStat    = ^uint32(0)
	rootLstat   = ^uint32(1)
	rootReadDir = ^uint32(2)
)

func mounted(key string) bool {
	root := runtime.GOROOT()
	return root != "" && (key == root || strings.HasPrefix(key, root+"/"))
}

// The host returns either a byte count (required capacity for directory
// reads) or a compact error code. Keep both backing stores live through
// the synchronous call even though the ABI passes raw Wasm addresses.
func readRoot(key string, op uint32, buf []byte) (int, error) {
	name := "."
	if root := runtime.GOROOT(); len(key) > len(root) {
		name = key[len(root)+1:]
	}
	n := hostFS(op, uint32(uintptr(unsafe.Pointer(unsafe.StringData(name)))), uint32(len(name)),
		uint32(uintptr(unsafe.Pointer(unsafe.SliceData(buf)))), uint32(len(buf)))
	runtime.KeepAlive(name)
	runtime.KeepAlive(buf)
	switch n {
	case -2:
		return 0, ErrNotExist
	case -3:
		return 0, ErrPermission
	}
	if n < 0 {
		return 0, ErrInvalid
	}
	return int(n), nil
}

func statRoot(key string, op uint32) (*node, error) {
	// Fixed little-endian layout shared with engine.writeFileInfo.
	var v struct {
		mode      FileMode
		nsec      uint32
		sec, size int64
	}
	if _, err := readRoot(key, op, unsafe.Slice((*byte)(unsafe.Pointer(&v)), 24)); err != nil {
		return nil, err
	}
	return &node{source: key, mode: v.mode, mod: time.Unix(v.sec, int64(v.nsec)), size: v.size}, nil
}

func (f *File) readRootAt(b []byte, off int64) (int, error) {
	if off >= f.obj.size {
		return 0, io.EOF
	}
	if off > 1<<31-1 {
		return 0, &PathError{"read", f.name, ErrInvalid}
	}
	n, err := readRoot(f.obj.source, uint32(off), b)
	if err != nil {
		return 0, &PathError{"read", f.name, err}
	}
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

type rootEntry struct {
	dir, name string
	mode      FileMode
}

func (e *rootEntry) Name() string            { return e.name }
func (e *rootEntry) Type() FileMode          { return e.mode }
func (e *rootEntry) IsDir() bool             { return e.mode.IsDir() }
func (e *rootEntry) Info() (FileInfo, error) { return Lstat(e.dir + "/" + e.name) }

func listRoot(key string) ([]DirEntry, error) {
	buf := make([]byte, 1024)
	n, err := readRoot(key, rootReadDir, buf)
	if err == nil && n > len(buf) {
		buf = make([]byte, n)
		n, err = readRoot(key, rootReadDir, buf)
	}
	if err != nil {
		return nil, err
	}
	if n > len(buf) {
		return nil, ErrInvalid
	}
	buf = buf[:n]
	entries := []DirEntry{}
	for len(buf) > 0 {
		if len(buf) < 8 {
			return nil, ErrInvalid
		}
		length := *(*uint32)(unsafe.Pointer(&buf[0]))
		mode := *(*FileMode)(unsafe.Pointer(&buf[4]))
		buf = buf[8:]
		if length == 0 || length > uint32(len(buf)) {
			return nil, ErrInvalid
		}
		entries = append(entries, &rootEntry{key, string(buf[:length]), mode})
		buf = buf[length:]
	}
	return entries, nil
}
