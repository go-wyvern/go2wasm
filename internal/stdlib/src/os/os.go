//go:build ignore

// Package os exposes a module-local environment and filesystem. Host files
// require an explicit read-only GOROOT mount. Standard output and standard
// error share the SDK's console. Standard input starts at EOF.
package os

import (
	"errors"
	syscall "internal/syscall/wasm"
	"io/fs"
	"runtime"
	"strconv"
	"strings"
	"unsafe"
)

const (
	PathSeparator     = '/'
	PathListSeparator = ':'
	DevNull           = "/dev/null"
)

func IsPathSeparator(c uint8) bool { return c == PathSeparator }

type Signal interface {
	String() string
	Signal()
}

var (
	Interrupt Signal = syscall.SIGINT
	Kill      Signal = syscall.SIGKILL
)

// Match the js/wasm syscall shim. No host process data is exposed.
func Getpid() int               { return -1 }
func Getppid() int              { return -1 }
func Hostname() (string, error) { return "js", nil }

// The js/wasm browser process has no host user or group identity.
func Getuid() int  { return -1 }
func Geteuid() int { return -1 }
func Getgid() int  { return -1 }
func Getegid() int { return -1 }

var (
	Args        = []string{"wasm"}
	environment = []string{"PATH=/bin", "HOME=/home/wasm"}
)

func Getenv(key string) string {
	v, _ := LookupEnv(key)
	return v
}
func findEnv(key string) int {
	if key == "" || strings.ContainsAny(key, "=\x00") {
		return -1
	}
	for i, entry := range environment {
		if strings.HasPrefix(entry, key+"=") {
			return i
		}
	}
	return -1
}
func LookupEnv(key string) (string, bool) {
	i := findEnv(key)
	if i < 0 {
		return "", false
	}
	return environment[i][len(key)+1:], true
}
func Setenv(key, value string) error {
	if key == "" || strings.ContainsAny(key, "=\x00") || strings.IndexByte(value, 0) >= 0 {
		return ErrInvalid
	}
	entry := key + "=" + value
	if i := findEnv(key); i >= 0 {
		environment[i] = entry
	} else {
		environment = append(environment, entry)
	}
	return nil
}
func Unsetenv(key string) error {
	if key == "" || strings.ContainsAny(key, "=\x00") {
		return ErrInvalid
	}
	if i := findEnv(key); i >= 0 {
		copy(environment[i:], environment[i+1:])
		environment[len(environment)-1] = ""
		environment = environment[:len(environment)-1]
	}
	return nil
}
func Environ() []string { return append([]string{}, environment...) }
func Clearenv()         { environment = nil }
func TempDir() string {
	if d := Getenv("TMPDIR"); d != "" {
		return d
	}
	return "/tmp"
}
func UserHomeDir() (string, error) {
	d := Getenv("HOME")
	if d == "" {
		return "", errors.New("$HOME is not defined")
	}
	return d, nil
}

func UserCacheDir() (string, error)  { return userDir("XDG_CACHE_HOME", "/.cache") }
func UserConfigDir() (string, error) { return userDir("XDG_CONFIG_HOME", "/.config") }

func userDir(key, suffix string) (string, error) {
	if dir := Getenv(key); dir != "" {
		if dir[0] != '/' {
			return "", errors.New("path in $" + key + " is relative")
		}
		return dir, nil
	}
	if home := Getenv("HOME"); home != "" {
		return home + suffix, nil
	}
	return "", errors.New("neither $" + key + " nor $HOME are defined")
}

// Exit must not unwind defers or let recover intercept it. Publish a status
// record before the Wasm trap, decoded by the native SDK and runtime worker.
func Exit(code int) {
	*(*int)(unsafe.Pointer(uintptr(252))) = code
	*(*uint32)(unsafe.Pointer(uintptr(248))) = 0x45584954
	runtime.Breakpoint()
}

type PathError = fs.PathError
type DirEntry = fs.DirEntry

var (
	ErrInvalid    = fs.ErrInvalid
	ErrPermission = fs.ErrPermission
	ErrExist      = fs.ErrExist
	ErrNotExist   = fs.ErrNotExist
	ErrClosed     = fs.ErrClosed
	// The virtual filesystem does not implement file deadlines or hard links.
	ErrNoDeadline             = errors.New("file type does not support deadline")
	ErrDeadlineExceeded error = &deadlineError{}
)

type deadlineError struct{}

func (*deadlineError) Error() string   { return "i/o timeout" }
func (*deadlineError) Timeout() bool   { return true }
func (*deadlineError) Temporary() bool { return true }

func IsExist(err error) bool      { return errors.Is(err, ErrExist) }
func IsNotExist(err error) bool   { return errors.Is(err, ErrNotExist) }
func IsPermission(err error) bool { return errors.Is(err, ErrPermission) }
func IsTimeout(err error) bool {
	e, ok := err.(interface{ Timeout() bool })
	return ok && e.Timeout()
}

// SyscallError retains the underlying error for errors.Is and errors.As.
type SyscallError struct {
	Syscall string
	Err     error
}

func (e *SyscallError) Error() string { return e.Syscall + ": " + e.Err.Error() }
func (e *SyscallError) Unwrap() error { return e.Err }
func (e *SyscallError) Timeout() bool {
	v, ok := e.Err.(interface{ Timeout() bool })
	return ok && v.Timeout()
}
func NewSyscallError(name string, err error) error {
	if err == nil {
		return nil
	}
	return &SyscallError{name, err}
}

// ProcessState represents a completed process. The in-memory environment
// cannot spawn subprocesses, so it never fabricates a result for Cmd.Run.
type ProcessState struct{ pid, status int }

func (s *ProcessState) Pid() int      { return s.pid }
func (s *ProcessState) Exited() bool  { return s != nil }
func (s *ProcessState) Success() bool { return s.ExitCode() == 0 }
func (s *ProcessState) ExitCode() int {
	if s == nil {
		return -1
	}
	return s.status
}
func (s *ProcessState) String() string {
	if s == nil {
		return "<nil>"
	}
	return "exit status " + strconv.Itoa(s.status)
}
