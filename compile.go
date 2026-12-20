package go2wasm

import "github.com/go-wyvern/go2wasm/compiler"

func (e *Engine) compiler() *compiler.Engine {
	return &compiler.Engine{Packages: e.Packages, HostPath: e.HostPath, GOROOT: e.GOROOT, PortableGuestArgs: e.PortableGuestArgs}
}

// Compile builds one Go source file into a standalone Wasm module.
func (e *Engine) Compile(filename string, src []byte) ([]byte, error) {
	return e.compiler().Compile(filename, src)
}

// CompileFiles builds all supplied Go files as one package. Callers are
// responsible for selecting files, including any build constraints.
// Bodyless declarations in this package become typed "go2wasm.extern"
// imports. A Wasm host must provide them before instantiation. The built-in
// runner does not supply implementations of external declarations.
func (e *Engine) CompileFiles(files map[string][]byte) ([]byte, error) {
	return e.compiler().CompileFiles(files)
}

// CompileHost builds an independent host with a versioned public API.
func (e *Engine) CompileHost(files map[string][]byte) ([]byte, error) {
	return e.compiler().CompileHost(files)
}

// CompileHostPackage builds an application host exposing one of its imported
// packages to guests. The application must import path directly or transitively.
// Exported application functions remain callable from Wasm, but only the
// selected package determines the guest ABI. Their export names must be disjoint.
// Use a guest Engine without a source override for path when compiling scripts.
func (e *Engine) CompileHostPackage(files map[string][]byte, path string) ([]byte, error) {
	return e.compiler().CompileHostPackage(files, path)
}

// CompileHostPackages exposes imported packages using Go export data.
// The first path is the primary host import. Select the defining packages
// of methods needed through embedded types and aliases as well. This format
// lets shared memory grow to 1 GiB without increasing the initial allocation.
// CompileHost and CompileHostPackage retain their 256 MiB maximum.
func (e *Engine) CompileHostPackages(files map[string][]byte, paths ...string) ([]byte, error) {
	return e.compiler().CompileHostPackages(files, paths...)
}

// CompileGuest checks imports of the Go package declared by the saved host.
// The result imports the host's memory, function table and runtime.
func (e *Engine) CompileGuest(files map[string][]byte, host []byte) ([]byte, error) {
	return e.compiler().CompileGuest(files, host)
}

// PrepareGuest reads the host contract and builds the named Go dependencies
// and their transitive imports before the guest source is available. A caller
// can overlap this work with fetching or generating the guest files.
//
// The returned function compiles one guest. Each preparation owns a fresh SSA
// program, including on compilation failure. Do not change Engine.Packages or
// its contents until the build finishes. Other imports are resolved on demand.
func (e *Engine) PrepareGuest(host []byte, imports ...string) (func(map[string][]byte) ([]byte, error), error) {
	return e.compiler().PrepareGuest(host, imports...)
}

// PrepareGuests prepares a reusable compiler for guests of one host. It
// parses and type checks the named dependencies and their transitive imports
// once. Each call gets independent SSA and may import additional packages.
// Calls are serialized. Keep Engine.Packages immutable while using the compiler.
func (e *Engine) PrepareGuests(host []byte, imports ...string) (func(map[string][]byte) ([]byte, error), error) {
	return e.compiler().PrepareGuests(host, imports...)
}

// HostImportPath returns the Go import path embedded in a saved host.
func HostImportPath(host []byte) (string, error) {
	return compiler.HostImportPath(host)
}
