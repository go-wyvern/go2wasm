//go:build ignore

// Package exec resolves commands in a module's filesystem. A standalone
// Wasm instance cannot launch an operating-system process.
package exec

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

var ErrNotFound = errors.New("executable file not found in $PATH")
var ErrDot = errors.New("cannot run executable found relative to current directory")

type Error struct {
	Name string
	Err  error
}

func (e *Error) Error() string { return "exec: " + strconv.Quote(e.Name) + ": " + e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }

func executable(file string) error {
	info, err := os.Stat(file)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return os.ErrPermission
	}
	return nil
}

func LookPath(file string) (string, error) {
	if strings.Contains(file, "/") {
		if err := executable(file); err != nil {
			return "", &Error{file, err}
		}
		return file, nil
	}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		candidate := filepath.Join(dir, file)
		if executable(candidate) == nil {
			if !filepath.IsAbs(candidate) {
				return candidate, &Error{file, ErrDot}
			}
			return candidate, nil
		}
	}
	return "", &Error{file, ErrNotFound}
}

type Cmd struct {
	Path           string
	Args, Env      []string
	Dir            string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
	Err            error
	Process        *os.Process
	ProcessState   *os.ProcessState
	ctx            context.Context
	pipes          []io.Closer
}

func Command(name string, arg ...string) *Cmd {
	c := &Cmd{Path: name, Args: append([]string{name}, arg...)}
	if !strings.Contains(name, "/") {
		path, err := LookPath(name)
		if path != "" {
			c.Path = path
		}
		c.Err = err
	}
	return c
}
func CommandContext(ctx context.Context, name string, arg ...string) *Cmd {
	if ctx == nil {
		panic("nil Context")
	}
	c := Command(name, arg...)
	c.ctx = ctx
	return c
}
func (c *Cmd) Environ() []string {
	if c.Env == nil {
		return os.Environ()
	}
	return append([]string(nil), c.Env...)
}
func (c *Cmd) String() string {
	if c.Err != nil {
		return strings.Join(c.Args, " ")
	}
	if len(c.Args) <= 1 {
		return c.Path
	}
	return c.Path + " " + strings.Join(c.Args[1:], " ")
}
func (c *Cmd) Start() error {
	defer func() {
		for _, p := range c.pipes {
			p.Close()
		}
		c.pipes = nil
	}()
	if c.Err != nil {
		return c.Err
	}
	if c.Path == "" {
		return errors.New("exec: no command")
	}
	if c.ctx != nil {
		if err := c.ctx.Err(); err != nil {
			return err
		}
	}
	return &Error{c.Path, errors.ErrUnsupported}
}

func (c *Cmd) StdoutPipe() (io.ReadCloser, error) {
	if c.Stdout != nil {
		return nil, errors.New("exec: Stdout already set")
	}
	r, w := io.Pipe()
	c.Stdout = w
	c.pipes = append(c.pipes, w)
	return r, nil
}

func (c *Cmd) StderrPipe() (io.ReadCloser, error) {
	if c.Stderr != nil {
		return nil, errors.New("exec: Stderr already set")
	}
	r, w := io.Pipe()
	c.Stderr = w
	c.pipes = append(c.pipes, w)
	return r, nil
}

func (c *Cmd) StdinPipe() (io.WriteCloser, error) {
	if c.Stdin != nil {
		return nil, errors.New("exec: Stdin already set")
	}
	r, w := io.Pipe()
	c.Stdin = r
	c.pipes = append(c.pipes, r)
	return w, nil
}
func (c *Cmd) Wait() error { return errors.New("exec: not started") }
func (c *Cmd) Run() error {
	if err := c.Start(); err != nil {
		return err
	}
	return c.Wait()
}
func (c *Cmd) Output() ([]byte, error) {
	if c.Stdout != nil {
		return nil, errors.New("exec: Stdout already set")
	}
	return nil, c.Run()
}
func (c *Cmd) CombinedOutput() ([]byte, error) {
	if c.Stderr != nil {
		return nil, errors.New("exec: Stderr already set")
	}
	return c.Output()
}

// ExitError describes an unsuccessful command and its captured stderr.
type ExitError struct {
	*os.ProcessState
	Stderr []byte
}

func (e *ExitError) Error() string { return e.ProcessState.String() }
