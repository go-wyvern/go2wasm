// Package exec compiles and runs Go main packages against a shared Wasm host.
// A Context is for mutually trusted programs. Serialize its use, including
// execution and release. The caller owns the host.
package exec

import (
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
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
	load     func([]byte) (*Instance, error)
}

// Prepare loads shared declarations and lets a browser compiler warm up
// without user source. CompileFile and CompileFiles also call it on demand.
// A context without a compiler can still load precompiled modules.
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

// CompileFile compiles one Go source file to guest Wasm bytes.
func (c *Context) CompileFile(name string, source []byte) ([]byte, error) {
	return c.CompileFiles(map[string][]byte{name: source})
}

// CompileFiles compiles a single main package to guest Wasm bytes. The result
// can be saved and instantiated repeatedly against a matching host.
func (c *Context) CompileFiles(files map[string][]byte) ([]byte, error) {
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
	return c.build(files)
}

// Instance is a linked guest. Run it once or call Close to discard it.
// Serialize all operations on an instance, including Run and Close.
type Instance struct {
	run   func() error
	close func() error
}

// Instantiate links compiled guest Wasm to the running host. Package
// initialization can run here, but the entry point waits for Run.
func (c *Context) Instantiate(wasm []byte) (*Instance, error) {
	if len(wasm) == 0 {
		return nil, errors.New("exec: empty guest")
	}
	if c.load == nil {
		return nil, errors.New("exec: no host")
	}
	i, err := c.load(wasm)
	if err != nil {
		return nil, fmt.Errorf("exec: load guest: %w", err)
	}
	return i, nil
}

// Web guests share the host's Go globals. Keep one command line per guest
// from package initialization through main, restoring the host between calls.
// Native execution leaves the calling process's command line alone.
func loadWithCommandLine(load func() (*Instance, error)) (*Instance, error) {
	args := []string{"main.go"}
	flags := flag.NewFlagSet(args[0], flag.ExitOnError)
	swap := func() {
		os.Args, args = args, os.Args
		flag.CommandLine, flags = flags, flag.CommandLine
	}
	swap()
	defer swap()
	i, err := load()
	if err != nil {
		return nil, err
	}
	run := i.run
	i.run = func() error {
		swap()
		defer swap()
		return run()
	}
	return i, nil
}

// Run invokes the entry point once on the calling goroutine and releases the
// guest on return. It returns the program exit status, or one for a call or
// release error. Native execution uses the context supplied at construction.
func (i *Instance) Run() (code int, err error) {
	if i == nil || i.run == nil {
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
func (i *Instance) Close() error {
	if i.close == nil {
		return nil
	}
	closeGuest := i.close
	i.run, i.close = nil, nil
	return closeGuest()
}

// HostInterface returns the binary or type interface supplied by the caller.
// Treat it as read-only. Source generators can use compiler.NewHostImporter.
func (c *Context) HostInterface() []byte { return c.host }
