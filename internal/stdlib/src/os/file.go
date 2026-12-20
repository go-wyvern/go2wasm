//go:build ignore

package os

import (
	"errors"
	"io"
	"io/fs"
	"path"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	O_RDONLY = 0
	O_WRONLY = 1
	O_RDWR   = 2
	O_CREATE = 0x40
	O_EXCL   = 0x80
	O_TRUNC  = 0x200
	O_APPEND = 0x400
	O_SYNC   = 0x101000
	SEEK_SET = 0
	SEEK_CUR = 1
	SEEK_END = 2
)

// Directory entries and open handles point to the same node. Unlinking or
// recreating a name leaves older handles valid. Metadata is snapshotted.
type node struct {
	mode FileMode
	data []byte
	mod  time.Time
	// Mounted nodes hold a virtual path and size. Regular file data
	// stays on the host and is read only when requested.
	source string
	size   int64
}
type file struct {
	name    string
	obj     *node
	flags   int
	closed  bool
	offset  int64
	entries []DirEntry
}
type fileStat struct {
	name string
	obj  *node
	mode FileMode
	size int64
	mod  time.Time
}

var (
	wd    = "/"
	nodes = map[string]*node{
		"/":           {mode: ModeDir | 0755},
		"/bin":        {mode: ModeDir | 0755},
		"/tmp":        {mode: ModeDir | 0777},
		"/home":       {mode: ModeDir | 0755},
		"/home/wasm":  {mode: ModeDir | 0700},
		"/dev":        {mode: ModeDir | 0755},
		"/dev/stdin":  {mode: ModeDevice | ModeCharDevice | 0444},
		"/dev/stdout": {mode: ModeDevice | ModeCharDevice | 0222},
		"/dev/stderr": {mode: ModeDevice | ModeCharDevice | 0222},
		DevNull:       {mode: ModeDevice | ModeCharDevice | 0666},
	}
	Stdin  = handle("/dev/stdin", nodes["/dev/stdin"], O_RDONLY)
	Stdout = handle("/dev/stdout", nodes["/dev/stdout"], O_WRONLY)
	Stderr = handle("/dev/stderr", nodes["/dev/stderr"], O_WRONLY)
)

func handle(name string, obj *node, flags int) *File {
	return &File{&file{name: name, obj: obj, flags: flags}}
}

func (s *fileStat) Mode() FileMode     { return s.mode }
func (s *fileStat) Size() int64        { return s.size }
func (s *fileStat) Sys() any           { return nil }
func (s *fileStat) ModTime() time.Time { return s.mod }
func sameFile(a, b *fileStat) bool {
	return a.obj == b.obj || a.obj.source != "" && a.obj.source == b.obj.source
}
func (n *node) length() int64 {
	if n.source != "" {
		return n.size
	}
	return int64(len(n.data))
}
func info(name string, n *node) FileInfo {
	return &fileStat{path.Base(name), n, n.mode, n.length(), n.mod}
}

// Walk before cleaning "..": a relative link is anchored at its parent.
// Mounted paths still go through the read-only GOROOT operations below.
func resolve(name string, followFinal bool) (string, error) {
	if name == "" || strings.IndexByte(name, 0) >= 0 {
		return "", ErrInvalid
	}
	dir := wd
	if path.IsAbs(name) {
		dir = "/"
	}
	links := 0
	for name != "" {
		part, rest, _ := strings.Cut(name, "/")
		name = rest
		switch part {
		case "", ".":
			continue
		case "..":
			dir = path.Dir(dir)
			continue
		}
		key := path.Join(dir, part)
		obj := nodes[key]
		if obj != nil && obj.mode&ModeSymlink != 0 && (followFinal || rest != "") {
			links++
			if links > 40 {
				return "", errors.New("too many levels of symbolic links")
			}
			name = string(obj.data)
			if path.IsAbs(name) {
				dir = "/"
			}
			if rest != "" {
				name += "/" + rest
			}
			continue
		}
		if rest != "" && obj != nil && !obj.mode.IsDir() {
			return "", ErrInvalid
		}
		dir = key
	}
	return dir, nil
}

func parent(key string) error {
	if key == "" {
		return ErrInvalid
	}
	dir := nodes[path.Dir(key)]
	if dir == nil {
		return ErrNotExist
	}
	if !dir.mode.IsDir() {
		return ErrInvalid
	}
	if dir.mode&0200 == 0 {
		return ErrPermission
	}
	return nil
}

func Stat(name string) (FileInfo, error)  { return stat(name, rootStat, "stat") }
func Lstat(name string) (FileInfo, error) { return stat(name, rootLstat, "lstat") }

func stat(name string, op uint32, label string) (FileInfo, error) {
	key, err := resolve(name, op == rootStat)
	if err != nil {
		return nil, &PathError{label, name, err}
	}
	if mounted(key) {
		obj, err := statRoot(key, op)
		if err != nil {
			return nil, &PathError{label, name, err}
		}
		return info(name, obj), nil
	}
	if n := nodes[key]; n != nil {
		return info(name, n), nil
	}
	return nil, &PathError{label, name, ErrNotExist}
}

func Getwd() (string, error) { return wd, nil }
func Chdir(name string) error {
	s, err := Stat(name)
	if err != nil {
		return err
	}
	if !s.IsDir() {
		return &PathError{"chdir", name, ErrInvalid}
	}
	wd, _ = resolve(name, true)
	return nil
}

func (f *File) check() error {
	if f == nil || f.file == nil {
		return ErrInvalid
	}
	if f.closed {
		return ErrClosed
	}
	return nil
}

func (f *File) Name() string { return f.name }
func (f *File) Stat() (FileInfo, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	return info(f.name, f.obj), nil
}

func (f *File) Close() error {
	if err := f.check(); err != nil {
		return err
	}
	f.closed = true
	return nil
}

func (f *File) Sync() error             { return f.check() }
func Open(name string) (*File, error)   { return OpenFile(name, O_RDONLY, 0) }
func Create(name string) (*File, error) { return OpenFile(name, O_RDWR|O_CREATE|O_TRUNC, 0666) }
func OpenFile(name string, flag int, perm FileMode) (*File, error) {
	key, err := resolve(name, flag&(O_CREATE|O_EXCL) != O_CREATE|O_EXCL)
	if err != nil {
		return nil, &PathError{"open", name, err}
	}
	obj := nodes[key]
	write := flag&(O_WRONLY|O_RDWR) != 0
	switch {
	case key == "" || flag&3 == 3 || !write && flag&O_TRUNC != 0:
		return nil, &PathError{"open", name, ErrInvalid}
	case mounted(key):
		if write || flag&(O_CREATE|O_TRUNC|O_APPEND) != 0 {
			return nil, &PathError{"open", name, ErrPermission}
		}
		var err error
		obj, err = statRoot(key, rootStat)
		if err != nil {
			return nil, &PathError{"open", name, err}
		}
	case obj == nil:
		if flag&O_CREATE == 0 {
			return nil, &PathError{"open", name, ErrNotExist}
		}
		if err := parent(key); err != nil {
			return nil, &PathError{"open", name, err}
		}
		obj = &node{mode: perm.Perm(), mod: time.Now()}
		nodes[key] = obj
	case flag&O_CREATE != 0 && flag&O_EXCL != 0:
		return nil, &PathError{"open", name, ErrExist}
	case write && (obj.mode.IsDir() || obj.mode&0200 == 0) || flag&O_WRONLY == 0 && obj.mode&0400 == 0:
		return nil, &PathError{"open", name, ErrPermission}
	case flag&O_TRUNC != 0:
		obj.data = nil
		obj.mod = time.Now()
	}
	return handle(name, obj, flag), nil
}

func (f *File) Read(b []byte) (int, error) {
	if err := f.check(); err != nil {
		return 0, err
	}
	n, err := f.ReadAt(b, f.offset)
	f.offset += int64(n)
	if n > 0 && err == io.EOF {
		err = nil
	}
	return n, err
}

func (f *File) ReadAt(b []byte, off int64) (int, error) {
	if err := f.check(); err != nil {
		return 0, err
	}
	if off < 0 || f.obj.mode.IsDir() {
		return 0, &PathError{"read", f.name, ErrInvalid}
	}
	if f.flags&O_WRONLY != 0 {
		return 0, &PathError{"read", f.name, ErrPermission}
	}
	if len(b) == 0 {
		return 0, nil
	}
	if f.obj.source != "" {
		return f.readRootAt(b, off)
	}
	if off >= int64(len(f.obj.data)) {
		return 0, io.EOF
	}
	n := copy(b, f.obj.data[off:])
	if n < len(b) {
		return n, io.EOF
	}
	return n, nil
}

func (f *File) WriteString(s string) (int, error) { return f.Write([]byte(s)) }
func (f *File) Write(b []byte) (int, error) {
	if err := f.check(); err != nil {
		return 0, err
	}
	if f.flags&O_APPEND != 0 {
		f.offset = int64(len(f.obj.data))
	}
	n, err := f.writeAt(b, f.offset)
	f.offset += int64(n)
	return n, err
}

func (f *File) WriteAt(b []byte, off int64) (int, error) {
	if err := f.check(); err != nil {
		return 0, err
	}
	if f.flags&O_APPEND != 0 || f.obj.mode&ModeDevice != 0 {
		return 0, ErrInvalid
	}
	return f.writeAt(b, off)
}

func (f *File) writeAt(b []byte, off int64) (int, error) {
	if f.flags&(O_WRONLY|O_RDWR) == 0 {
		return 0, &PathError{"write", f.name, ErrPermission}
	}
	if f.obj.mode&ModeDevice != 0 {
		if f.obj != nodes[DevNull] {
			print(string(b))
		}
		return len(b), nil
	}
	// Keep a sparse seek from allocating the module's entire linear memory.
	if off < 0 || off > maxFileSize-int64(len(b)) {
		return 0, &PathError{"write", f.name, ErrInvalid}
	}
	if len(b) == 0 {
		return 0, nil
	}
	end := int(off) + len(b)
	if end > len(f.obj.data) {
		f.obj.data = append(f.obj.data, make([]byte, end-len(f.obj.data))...)
	}
	copy(f.obj.data[off:], b)
	f.obj.mod = time.Now()
	return len(b), nil
}

const maxFileSize = 16 << 20

func (f *File) Seek(off int64, whence int) (int64, error) {
	if err := f.check(); err != nil {
		return 0, err
	}
	if !f.obj.mode.IsRegular() {
		return 0, ErrInvalid
	}
	switch whence {
	case io.SeekStart:
	case io.SeekCurrent:
		off += f.offset
	case io.SeekEnd:
		off += f.obj.length()
	default:
		return 0, ErrInvalid
	}
	if off < 0 {
		return 0, ErrInvalid
	}
	f.offset = off
	return off, nil
}

func (f *File) Truncate(size int64) error {
	if err := f.check(); err != nil {
		return err
	}
	if f.flags&(O_WRONLY|O_RDWR) == 0 || !f.obj.mode.IsRegular() || size < 0 || size > maxFileSize {
		return &PathError{"truncate", f.name, ErrInvalid}
	}
	if size <= int64(len(f.obj.data)) {
		f.obj.data = f.obj.data[:size]
	} else {
		f.obj.data = append(f.obj.data, make([]byte, int(size)-len(f.obj.data))...)
	}
	f.obj.mod = time.Now()
	return nil
}

func Truncate(name string, size int64) error {
	f, err := OpenFile(name, O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Truncate(size)
}

func (f *File) Chmod(mode FileMode) error {
	if err := f.check(); err != nil {
		return err
	}
	if f.obj.source != "" {
		return &PathError{"chmod", f.name, ErrPermission}
	}
	f.obj.mode = f.obj.mode.Type() | mode.Perm()
	return nil
}

func Chmod(name string, mode FileMode) error {
	key, err := resolve(name, true)
	if err != nil {
		return &PathError{"chmod", name, err}
	}
	if mounted(key) {
		return &PathError{"chmod", name, ErrPermission}
	}
	n := nodes[key]
	if n == nil {
		return &PathError{"chmod", name, ErrNotExist}
	}
	n.mode = n.mode.Type() | mode.Perm()
	return nil
}

// Only modification time is recorded in this filesystem.
func Chtimes(name string, atime, mtime time.Time) error {
	key, err := resolve(name, true)
	if err != nil {
		return &PathError{"chtimes", name, err}
	}
	if mounted(key) {
		return &PathError{"chtimes", name, ErrPermission}
	}
	n := nodes[key]
	if n == nil {
		return &PathError{"chtimes", name, ErrNotExist}
	}
	if !mtime.IsZero() {
		n.mod = mtime
	}
	return nil
}

func ReadFile(name string) ([]byte, error) {
	f, err := Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(f)
}

func WriteFile(name string, data []byte, perm FileMode) error {
	f, err := OpenFile(name, O_WRONLY|O_CREATE|O_TRUNC, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func Mkdir(name string, perm FileMode) error {
	key, err := resolve(name, false)
	if err != nil {
		return &PathError{"mkdir", name, err}
	}
	if mounted(key) {
		return &PathError{"mkdir", name, ErrPermission}
	}
	if nodes[key] != nil {
		return &PathError{"mkdir", name, ErrExist}
	}
	if err := parent(key); err != nil {
		return &PathError{"mkdir", name, err}
	}
	nodes[key] = &node{mode: ModeDir | perm.Perm(), mod: time.Now()}
	return nil
}

func MkdirAll(name string, perm FileMode) error {
	key, err := resolve(name, true)
	if err != nil {
		return &PathError{"mkdir", name, err}
	}
	if mounted(key) {
		if info, err := Stat(name); err == nil && info.IsDir() {
			return nil
		}
		return &PathError{"mkdir", name, ErrPermission}
	}
	if key == "" {
		return &PathError{"mkdir", name, ErrInvalid}
	}
	if obj := nodes[key]; obj != nil {
		if obj.mode.IsDir() {
			return nil
		}
		return &PathError{"mkdir", name, ErrInvalid}
	}
	if err := MkdirAll(path.Dir(key), perm); err != nil {
		return err
	}
	return Mkdir(name, perm)
}

type LinkError struct {
	Op  string
	Old string
	New string
	Err error
}

func (e *LinkError) Error() string { return e.Op + " " + e.Old + " " + e.New + ": " + e.Err.Error() }
func (e *LinkError) Unwrap() error { return e.Err }

func Rename(oldpath, newpath string) error {
	old, err := resolve(oldpath, false)
	if err != nil {
		return &LinkError{"rename", oldpath, newpath, err}
	}
	newName, err := resolve(newpath, false)
	if err != nil {
		return &LinkError{"rename", oldpath, newpath, err}
	}
	if mounted(old) || mounted(newName) {
		return &LinkError{"rename", oldpath, newpath, ErrPermission}
	}
	n := nodes[old]
	if n == nil {
		return &LinkError{"rename", oldpath, newpath, ErrNotExist}
	}
	if old == newName {
		return nil
	}
	if old == "/" || old == "/dev" || n.mode&ModeDevice != 0 || strings.HasPrefix(newName, old+"/") {
		return &LinkError{"rename", oldpath, newpath, ErrInvalid}
	}
	if err := parent(old); err != nil {
		return &LinkError{"rename", oldpath, newpath, err}
	}
	if err := parent(newName); err != nil {
		return &LinkError{"rename", oldpath, newpath, err}
	}
	if dst := nodes[newName]; dst != nil && (dst.mode&(ModeDir|ModeDevice) != 0 || n.mode.IsDir()) {
		return &LinkError{"rename", oldpath, newpath, ErrExist}
	}
	if n.mode.IsDir() {
		if wd == old || strings.HasPrefix(wd, old+"/") {
			wd = newName + wd[len(old):]
		}
		var children []string
		for k := range nodes {
			if strings.HasPrefix(k, old+"/") {
				children = append(children, k)
			}
		}
		for _, key := range children {
			nodes[newName+key[len(old):]] = nodes[key]
			delete(nodes, key)
		}
	}
	nodes[newName] = n
	delete(nodes, old)
	return nil
}

func Remove(name string) error    { return remove(name, false) }
func RemoveAll(name string) error { return remove(name, true) }
func remove(name string, all bool) error {
	if all && name == "" {
		return nil
	}
	key, err := resolve(name, false)
	if err != nil {
		return &PathError{"remove", name, err}
	}
	if mounted(key) {
		return &PathError{"remove", name, ErrPermission}
	}
	if nodes[key] == nil {
		if all {
			return nil
		}
		return &PathError{"remove", name, ErrNotExist}
	}
	if key == "/" || key == "/dev" || nodes[key].mode&ModeDevice != 0 || key == wd || strings.HasPrefix(wd, key+"/") {
		return &PathError{"remove", name, ErrPermission}
	}
	if err := parent(key); err != nil {
		return &PathError{"remove", name, err}
	}
	for k := range nodes {
		if strings.HasPrefix(k, key+"/") {
			if !all {
				return &PathError{"remove", name, errors.New("directory not empty")}
			}
			delete(nodes, k)
		}
	}
	delete(nodes, key)
	return nil
}

func ReadDir(name string) ([]DirEntry, error) {
	f, err := Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.ReadDir(-1)
}

func (f *File) ReadDir(n int) ([]DirEntry, error) {
	if err := f.check(); err != nil {
		return nil, err
	}
	if !f.obj.mode.IsDir() {
		return nil, &PathError{"readdir", f.name, ErrInvalid}
	}
	if f.entries == nil && f.obj.source != "" {
		var err error
		f.entries, err = listRoot(f.obj.source)
		if err != nil {
			return nil, &PathError{"readdir", f.name, err}
		}
	} else if f.entries == nil {
		key := ""
		for k, n := range nodes {
			if n == f.obj {
				key = k
				break
			}
		}
		if key == "" {
			return nil, &PathError{"readdir", f.name, ErrNotExist}
		}
		names := []string{}
		for k := range nodes {
			if k != key && path.Dir(k) == key {
				names = append(names, k)
			}
		}
		root := runtime.GOROOT()
		if key == "/" && root != "" {
			names = append(names, root)
		}
		slices.Sort(names)
		f.entries = make([]DirEntry, 0, len(names))
		for _, k := range names {
			if k == root {
				f.entries = append(f.entries, &rootEntry{"", path.Base(root), ModeDir})
			} else {
				f.entries = append(f.entries, fs.FileInfoToDirEntry(info(k, nodes[k])))
			}
		}
	}
	if n > 0 && len(f.entries) == 0 {
		return nil, io.EOF
	}
	if n <= 0 || n > len(f.entries) {
		n = len(f.entries)
	}
	list := f.entries[:n:n]
	f.entries = f.entries[n:]
	return list, nil
}

// All three directory reads advance the same cursor on an open file.
func (f *File) Readdir(n int) ([]FileInfo, error) {
	entries, err := f.ReadDir(n)
	out := make([]FileInfo, 0, len(entries))
	for _, d := range entries {
		info, statErr := d.Info()
		if statErr != nil {
			return out, statErr
		}
		out = append(out, info)
	}
	return out, err
}

func (f *File) Readdirnames(n int) ([]string, error) {
	entries, err := f.ReadDir(n)
	names := make([]string, len(entries))
	for i, d := range entries {
		names[i] = d.Name()
	}
	return names, err
}

func Symlink(oldname, newname string) error {
	key, err := resolve(newname, false)
	if err == nil {
		switch {
		case oldname == "" || strings.IndexByte(oldname, 0) >= 0:
			err = ErrInvalid
		case mounted(key):
			err = ErrPermission
		case nodes[key] != nil:
			err = ErrExist
		default:
			err = parent(key)
		}
	}
	if err != nil {
		return &LinkError{"symlink", oldname, newname, err}
	}
	nodes[key] = &node{mode: ModeSymlink | 0777, data: []byte(oldname), mod: time.Now()}
	return nil
}

func Readlink(name string) (string, error) {
	key, err := resolve(name, false)
	if err == nil {
		switch obj := nodes[key]; {
		case mounted(key):
			_, err = statRoot(key, rootLstat)
			if err == nil {
				err = ErrInvalid
			}
		case obj == nil:
			err = ErrNotExist
		case obj.mode&ModeSymlink == 0:
			err = ErrInvalid
		default:
			return string(obj.data), nil
		}
	}
	return "", &PathError{"readlink", name, err}
}

type dirFS string

func DirFS(dir string) fs.FS { return dirFS(dir) }
func (d dirFS) Open(name string) (fs.File, error) {
	if d == "" || !fs.ValidPath(name) {
		return nil, &PathError{"open", name, ErrInvalid}
	}
	f, err := Open(path.Join(string(d), name))
	if err != nil {
		return nil, err
	}
	return f, nil
}

var tempSeq int

func tempName(dir, pattern string) (string, error) {
	if dir == "" {
		dir = TempDir()
	}
	if strings.Contains(pattern, "/") {
		return "", ErrInvalid
	}
	star := strings.LastIndexByte(pattern, '*')
	pre, post := pattern, ""
	if star >= 0 {
		pre, post = pattern[:star], pattern[star+1:]
	}
	for {
		tempSeq++
		name := path.Join(dir, pre+strconv.Itoa(tempSeq)+post)
		key, err := resolve(name, false)
		if err != nil {
			return "", err
		}
		if nodes[key] == nil {
			return name, nil
		}
	}
}

func MkdirTemp(dir, pattern string) (string, error) {
	name, err := tempName(dir, pattern)
	if err != nil {
		return "", err
	}
	if err = Mkdir(name, 0700); err != nil {
		return "", err
	}
	return name, nil
}

func CreateTemp(dir, pattern string) (*File, error) {
	name, err := tempName(dir, pattern)
	if err != nil {
		return nil, err
	}
	return OpenFile(name, O_RDWR|O_CREATE|O_EXCL, 0600)
}
