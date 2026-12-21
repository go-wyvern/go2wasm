// Package exec compiles and runs Go main packages against a shared Wasm host.
// A Context is for mutually trusted programs. Serialize its use, including
// execution and release. The caller owns the host.
package exec

import (
	"errors"
	"fmt"
	"maps"
)

// Compiler is implemented by both compiler.Engine and go2wasm.Engine.
type Compiler interface {
	PrepareGuests(host []byte, imports ...string) (func(map[string][]byte) ([]byte, error), error)
}

// Context reuses the prepared compiler across independent programs on one host.
type Context struct {
	compiler Compiler
	host     []byte
	entry    []byte
	build    func(map[string][]byte) ([]byte, error)
	load     func([]byte) (*Interp, error)
}

// Prepare loads shared declarations once. LoadFile and LoadFiles also call it
// on demand. A context without a compiler can still load precompiled modules.
func (c *Context) Prepare() error {
	if c.build != nil {
		return nil
	}
	if c.compiler == nil {
		return errors.New("exec: no guest compiler")
	}
	build, err := c.compiler.PrepareGuests(c.host)
	if err != nil {
		return err
	}
	c.build = build
	return nil
}

// Package is a compiled guest. Its bytes may be saved for the same host.
type Package struct {
	Wasm []byte
}

// LoadFile compiles one Go source file.
func (c *Context) LoadFile(name string, source []byte) (*Package, error) {
	return c.LoadFiles(map[string][]byte{name: source})
}

// LoadFiles compiles a single main package without instantiating it.
func (c *Context) LoadFiles(files map[string][]byte) (*Package, error) {
	if err := c.Prepare(); err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("exec: empty source package")
	}
	if c.entry != nil {
		const name = "go2wasm_entry.go"
		if _, ok := files[name]; ok {
			return nil, fmt.Errorf("exec: reserved source filename %q", name)
		}
		files = maps.Clone(files)
		files[name] = c.entry
	}
	wasm, err := c.build(files)
	if err != nil {
		return nil, err
	}
	return &Package{Wasm: wasm}, nil
}

// Interp is a single loaded program. Close it if it will not be run.
type Interp struct {
	owner *Context
	run   func() error
	close func() error
}

// NewInterp links a compiled or previously saved package to the running host.
func (c *Context) NewInterp(p *Package) (*Interp, error) {
	if p == nil || len(p.Wasm) == 0 {
		return nil, errors.New("exec: empty guest")
	}
	if c.load == nil {
		return nil, errors.New("exec: no host")
	}
	i, err := c.load(p.Wasm)
	if err != nil {
		return nil, fmt.Errorf("exec: load guest: %w", err)
	}
	i.owner = c
	return i, nil
}

// RunInterp invokes main once on the calling goroutine and releases the guest.
// It returns the program exit status, or one for a call or release error.
func (c *Context) RunInterp(i *Interp) (code int, err error) {
	if i == nil || i.owner != c || i.run == nil {
		return 1, errors.New("exec: invalid or already run guest")
	}
	run := i.run
	i.run = nil
	defer func() {
		if e := i.Close(); e != nil && err == nil {
			code, err = 1, e
		}
	}()
	if err := run(); err != nil {
		if exit, ok := err.(interface{ ExitCode() int }); ok {
			return exit.ExitCode(), nil
		}
		return 1, err
	}
	return 0, nil
}

// Close releases a guest. Subsequent calls are harmless.
func (i *Interp) Close() error {
	if i.close == nil {
		return nil
	}
	closeGuest := i.close
	i.owner, i.run, i.close = nil, nil, nil
	return closeGuest()
}

// HostInterface returns the binary or type interface supplied by the caller.
// Treat it as read-only. Source generators can use compiler.NewHostImporter.
func (c *Context) HostInterface() []byte { return c.host }
