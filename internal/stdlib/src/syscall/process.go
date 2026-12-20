//go:build ignore

// Package syscall uses Go's js/wasm system call conventions. The
// environment and working directory are local to the module instance.
package syscall

import (
	sig "internal/syscall/wasm"
	"os"
)

type Signal = sig.Signal

const (
	SIGCHLD = sig.SIGCHLD
	SIGINT  = sig.SIGINT
	SIGKILL = sig.SIGKILL
	SIGTRAP = sig.SIGTRAP
	SIGQUIT = sig.SIGQUIT
	SIGTERM = sig.SIGTERM
)

const ImplementsGetwd = true

// Match the Go browser bridge when no process object is available.
func Getpid() int               { return -1 }
func Getppid() int              { return -1 }
func Getuid() int               { return os.Getuid() }
func Getgid() int               { return os.Getgid() }
func Geteuid() int              { return os.Geteuid() }
func Getegid() int              { return os.Getegid() }
func Getgroups() ([]int, error) { return nil, ENOSYS }

func Getwd() (string, error)           { return os.Getwd() }
func Chdir(path string) error          { return os.Chdir(path) }
func Getpagesize() int                 { return os.Getpagesize() }
func Getenv(key string) (string, bool) { return os.LookupEnv(key) }
func Setenv(key, value string) error   { return os.Setenv(key, value) }
func Unsetenv(key string) error        { return os.Unsetenv(key) }
func Environ() []string                { return os.Environ() }
func Clearenv()                        { os.Clearenv() }
