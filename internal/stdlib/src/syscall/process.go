//go:build ignore

// Package syscall uses Go's js/wasm system call conventions. The
// environment and working directory are local to the module instance.
package syscall

import "os"

const ImplementsGetwd = true

// Match the Go browser bridge when no process object is available.
func Getpid() int               { return -1 }
func Getppid() int              { return -1 }
func Getuid() int               { return -1 }
func Getgid() int               { return -1 }
func Geteuid() int              { return -1 }
func Getegid() int              { return -1 }
func Getgroups() ([]int, error) { return nil, ENOSYS }

func Getwd() (string, error)           { return os.Getwd() }
func Chdir(path string) error          { return os.Chdir(path) }
func Getpagesize() int                 { return os.Getpagesize() }
func Getenv(key string) (string, bool) { return os.LookupEnv(key) }
func Setenv(key, value string) error   { return os.Setenv(key, value) }
func Unsetenv(key string) error        { return os.Unsetenv(key) }
func Environ() []string                { return os.Environ() }
func Clearenv()                        { os.Clearenv() }
