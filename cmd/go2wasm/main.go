// Command go2wasm builds and runs standalone and dynamically linked WebAssembly modules.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"math"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/stdlib"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

const usage = `Usage:
  go2wasm build [-buildmode=standalone] [-goroot directory] [-o main.wasm] [file.go | directory]
  go2wasm build -buildmode=host [-hostpath import/path | -share import/path ...] -o host.wasm [file.go | directory]
  go2wasm build -buildmode=guest -host host.wasm -o guest.wasm [file.go | directory]
  go2wasm run [-goroot directory] [-host host.wasm [-event id[=value]]...] [-func main] [file.go | directory | file.wasm] [args...]

Use -goroot on build and run to mount a read-only directory at /goroot.
The input defaults to the current directory. Directory builds target js/wasm.
The default output is main.wasm. Use -host to link a guest against a compiled host.
The host import path defaults to "host". Repeat -share to expose imported packages
and their dependencies to guests. The first shared package is the primary import.
Use -tags tag1,tag2 for source selection. Imports resolve offline by default.
For host or standalone builds, -mod=mod, -mod=readonly or -mod=vendor uses go list.
These builds also accept -intbits 32|64, -max-memory-pages N and -wallclock.
Repeat -event to dispatch events to the guest in order after the export returns.
Each event has a decimal uint32 ID and an optional finite float64 value (default 0).
Arguments are decimal unless prefixed with 0x, 0o or 0b.
Results are printed as unsigned integers representing raw Wasm bits.`

func main() {
	if err := cli(os.Args[1:], os.Stdout); err != nil {
		var status interface{ ExitCode() int }
		if errors.As(err, &status) {
			os.Exit(status.ExitCode())
		}
		fmt.Fprintln(os.Stderr, "go2wasm:", err)
		os.Exit(1)
	}
}

func cli(args []string, out io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd := args[0]
	flags := flag.NewFlagSet(cmd, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var output, mode, name, hostPath, hostImport string
	var sources sourceOptions
	var shared []string
	var events []event
	engine := go2wasm.New()
	root := flags.String("goroot", "", "read-only Go source directory")
	wallClock := flags.Bool("wallclock", false, "sample the system clock in time.Now")
	flags.StringVar(&sources.tags, "tags", "", "comma-separated build tags")
	flags.StringVar(&hostPath, "host", "", "compiled host module")
	switch cmd {
	case "build":
		flags.StringVar(&hostImport, "hostpath", "", "Go import path exposed to guests")
		flags.Func("share", "share an imported package with guests", func(name string) error {
			if err := module.CheckImportPath(name); err != nil {
				return err
			}
			switch name {
			case "runtime", "unsafe", frontend.EventPath, frontend.ConsolePath:
				return fmt.Errorf("reserved host path %q", name)
			}
			shared = append(shared, name)
			return nil
		})
		flags.StringVar(&sources.mod, "mod", "", "use go list with mod, readonly or vendor")
		flags.IntVar(&engine.IntBits, "intbits", 0, "Go int width in bits")
		flags.IntVar(&engine.MaxMemoryPages, "max-memory-pages", 0, "maximum memory in 64 KiB pages")
		flags.StringVar(&output, "o", "main.wasm", "output file")
		flags.StringVar(&mode, "buildmode", "standalone", "module kind")
	case "run":
		flags.Func("event", "dispatch id[=value] to guest", func(arg string) error {
			ev, err := parseEvent(arg)
			if err != nil {
				return err
			}
			events = append(events, ev)
			return nil
		})
		flags.StringVar(&name, "func", "main", "export to call")
	case "help", "-h", "--help":
		_, err := fmt.Fprintln(out, usage)
		return err
	default:
		return fmt.Errorf("unknown command %q\n%s", cmd, usage)
	}
	if err := flags.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			_, err = fmt.Fprintln(out, usage)
		}
		return err
	}
	input, rest := ".", flags.Args()
	if len(rest) > 0 {
		input, rest = rest[0], rest[1:]
	}

	if cmd == "build" {
		if len(rest) != 0 {
			return errors.New("build expects one file or directory")
		}
		if hostImport != "" && mode != "host" {
			return errors.New("-hostpath requires -buildmode=host")
		}
		if len(shared) != 0 {
			if mode != "host" {
				return errors.New("-share requires -buildmode=host")
			}
			if hostImport != "" {
				return errors.New("-hostpath and -share are mutually exclusive")
			}
		}
		if mode == "guest" && (sources.mod != "" || engine.IntBits != 0 || engine.MaxMemoryPages != 0) {
			return errors.New("-mod, -intbits and -max-memory-pages require a standalone or host build")
		}
		switch sources.mod {
		case "", "mod", "readonly", "vendor":
		default:
			return fmt.Errorf("unsupported -mod value %q", sources.mod)
		}
		if engine.IntBits != 0 && engine.IntBits != 32 && engine.IntBits != 64 {
			return errors.New("-intbits must be 32 or 64")
		}
		if err := checkBuild(mode, hostPath, output); err != nil {
			return err
		}
	}

	if len(events) > 0 && hostPath == "" {
		return errors.New("-event requires -host host.wasm")
	}

	var host, module []byte
	var err error
	if hostPath != "" {
		host, err = os.ReadFile(hostPath)
		if err != nil {
			return fmt.Errorf("read host: %w", err)
		}
	}

	if *root != "" && (hostPath != "" || cmd == "build" && mode != "standalone") {
		return errors.New("-goroot requires a standalone module")
	}
	engine.GOROOT = *root
	engine.WallClock = *wallClock
	engine.HostPath = hostImport
	if cmd == "run" && filepath.Ext(input) == ".wasm" {
		module, err = os.ReadFile(input)
	} else {
		module, err = sources.compile(engine, input, mode, host, shared)
	}
	if err != nil {
		return err
	}
	if cmd == "build" {
		return writeModule(output, module)
	}
	return run(engine, host, module, name, rest, events, out)
}

func checkBuild(mode, hostPath, output string) error {
	switch mode {
	case "standalone", "host":
		if hostPath != "" {
			return errors.New("build -host requires -buildmode=guest")
		}
	case "guest":
		if hostPath == "" {
			return errors.New("guest build requires -host host.wasm")
		}
		if outInfo, err := os.Stat(output); err == nil {
			if hostInfo, err := os.Stat(hostPath); err == nil && os.SameFile(outInfo, hostInfo) {
				return fmt.Errorf("refusing to overwrite host %q with guest", hostPath)
			}
		}
	default:
		return fmt.Errorf("unsupported build mode %q", mode)
	}
	if strings.EqualFold(filepath.Ext(output), ".go") {
		return fmt.Errorf("refusing to overwrite Go source %q", output)
	}
	return nil
}

type event struct {
	id    uint32
	value float64
}

func parseEvent(arg string) (event, error) {
	key, val, hasValue := strings.Cut(arg, "=")
	id, err := strconv.ParseUint(key, 10, 32)
	if err != nil {
		return event{}, fmt.Errorf("expected a uint32 event ID, got %q", key)
	}
	ev := event{id: uint32(id)}
	if hasValue {
		ev.value, err = strconv.ParseFloat(val, 64)
		if err != nil || math.IsNaN(ev.value) || math.IsInf(ev.value, 0) {
			return event{}, fmt.Errorf("expected a finite floating-point event value, got %q", val)
		}
	}
	return ev, nil
}

func integerBits(arg string) (uint64, error) {
	// Only request base detection for explicit prefixes. ParseUint with
	// base 0 would otherwise interpret a plain leading zero as octal.
	base := 10
	digits := strings.TrimLeft(arg, "+-")
	if len(digits) > 1 && digits[0] == '0' && strings.IndexByte("xXoObB", digits[1]) >= 0 {
		base = 0
	}
	if strings.HasPrefix(arg, "-") {
		n, err := strconv.ParseInt(arg, base, 64)
		return uint64(n), err
	}
	return strconv.ParseUint(strings.TrimPrefix(arg, "+"), base, 64)
}

func run(engine *go2wasm.Engine, host, module []byte, name string, args []string, events []event, out io.Writer) error {
	engine.Output = out
	params := make([]uint64, len(args))
	for i, arg := range args {
		n, err := integerBits(arg)
		if err != nil {
			return fmt.Errorf("invalid integer argument %q", arg)
		}
		params[i] = n
	}
	ctx := context.Background()
	var results []uint64
	var err error
	if host == nil {
		results, err = engine.Call(ctx, module, name, params...)
	} else {
		instance, loadErr := engine.NewHost(ctx, host)
		if loadErr != nil {
			return loadErr
		}
		defer instance.Close(ctx)
		guest, loadErr := instance.Load(ctx, module)
		if loadErr != nil {
			return loadErr
		}
		results, err = guest.Call(ctx, name, params...)
		if err != nil {
			return err
		}
		for _, ev := range events {
			if err := guest.Dispatch(ctx, ev.id, ev.value); err != nil {
				return fmt.Errorf("event %d: %w", ev.id, err)
			}
		}
	}
	if err != nil || len(results) == 0 {
		return err
	}
	values := make([]string, len(results))
	for i, v := range results {
		values[i] = strconv.FormatUint(v, 10)
	}
	_, err = fmt.Fprintln(out, strings.Join(values, " "))
	return err
}

type sourceOptions struct {
	mod, tags string
}

func (opts sourceOptions) compile(engine *go2wasm.Engine, path, mode string, host []byte, shared []string) ([]byte, error) {
	var contract linker.Contract
	if host != nil {
		var err error
		contract, err = linker.Read(host, linker.Host)
		if err != nil {
			return nil, err
		}
		engine.IntBits = contract.GoIntBits
	}
	files, packages, err := opts.readSources(path, contract)
	if err != nil {
		return nil, err
	}
	engine.Packages = packages
	switch {
	case host != nil:
		return engine.CompileGuest(files, host)
	case len(shared) != 0:
		return engine.CompileHostPackages(files, shared...)
	case mode == "host":
		return engine.CompileHost(files)
	default:
		return engine.CompileFiles(files)
	}
}

// Resolve only packages reachable from the selected entry point. Synthetic
// declarations are supplied by the SDK, even if a local package has that path.
func (opts sourceOptions) readSources(input string, contract linker.Contract) (map[string][]byte, map[string]map[string][]byte, error) {
	if opts.mod != "" {
		return opts.listSources(input)
	}
	target := build.Default
	target.GOOS, target.GOARCH, target.CgoEnabled = "js", "wasm", false
	target.ToolTags = nil
	if opts.tags != "" {
		target.BuildTags = strings.Split(opts.tags, ",")
	}
	if gopath := os.Getenv("GOPATH"); gopath != "" {
		target.GOPATH = gopath
	}
	info, err := os.Stat(input)
	if err != nil {
		return nil, nil, err
	}
	dir := input
	var files map[string][]byte
	var pending []string
	if info.IsDir() {
		files, pending, err = readDir(&target, dir)
	} else {
		dir = filepath.Dir(input)
		files, pending, err = readFile(input)
	}
	if err != nil {
		return nil, nil, err
	}
	var modules map[string]string
	var roots []string
	packages := make(map[string]map[string][]byte)
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		if name == contract.Path || contract.Packages[name] != nil {
			continue
		}
		if packages[name] != nil || stdlib.Has(name) || name == "runtime" || name == frontend.EventPath {
			continue
		}
		if modules == nil {
			var vendor string
			modules, vendor, err = moduleRoots(dir)
			if err != nil {
				return nil, nil, err
			}
			roots = append([]string{vendor}, target.SrcDirs()...)
		}
		dep, err := packageDir(name, modules, roots)
		if err != nil {
			return nil, nil, err
		}
		sources, imports, err := readDir(&target, dep)
		if err != nil {
			return nil, nil, fmt.Errorf("import %q: %w", name, err)
		}
		packages[name] = sources
		pending = append(pending, imports...)
	}
	return files, packages, nil
}

func readFile(filename string) (map[string][]byte, []string, error) {
	if filepath.Ext(filename) != ".go" {
		return nil, nil, fmt.Errorf("expected a .go file or directory, got %q", filename)
	}
	src, err := os.ReadFile(filename)
	if err != nil {
		return nil, nil, err
	}
	mode := parser.ImportsOnly
	if bytes.Contains(src, []byte("//go:embed")) {
		mode = parser.ParseComments | parser.SkipObjectResolution
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filename, src, mode)
	if err != nil {
		return nil, nil, err
	}
	imports := make([]string, 0, len(f.Imports))
	for _, spec := range f.Imports {
		name, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, nil, err
		}
		imports = append(imports, name)
	}
	files := map[string][]byte{filename: src}
	patterns, err := frontend.EmbedPatterns(fset, f)
	if err != nil {
		return nil, nil, err
	}
	return files, imports, readAssets(filepath.Dir(filename), files, patterns)
}

// ImportDir selects files locally. Named imports go through packageDir so
// go/build never needs to shell out to go list or download dependencies.
func readDir(target *build.Context, dir string) (map[string][]byte, []string, error) {
	pkg, err := target.ImportDir(dir, 0)
	if err != nil {
		return nil, nil, err
	}
	files, err := readGoFiles(dir, pkg.GoFiles)
	if err != nil {
		return nil, nil, err
	}
	return files, pkg.Imports, readAssets(dir, files, pkg.EmbedPatterns)
}

func readGoFiles(dir string, names []string) (map[string][]byte, error) {
	files := make(map[string][]byte, len(names))
	for _, name := range names {
		src, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		files[name] = src
	}
	return files, nil
}

// The nearest go.mod controls local replacements for the entire build.
func moduleRoots(dir string) (map[string]string, string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, "", err
	}
	roots := make(map[string]string)
	vendor := filepath.Join(dir, "vendor")
	for {
		filename := filepath.Join(dir, "go.mod")
		src, err := os.ReadFile(filename)
		if errors.Is(err, os.ErrNotExist) {
			parent := filepath.Dir(dir)
			if parent == dir {
				return roots, vendor, nil
			}
			dir = parent
			continue
		}
		if err != nil {
			return nil, "", err
		}
		mod, err := modfile.Parse(filename, src, nil)
		if err != nil {
			return nil, "", err
		}
		if mod.Module == nil {
			return nil, "", fmt.Errorf("%s has no module declaration", filename)
		}
		roots[mod.Module.Mod.Path] = dir
		versions := make(map[string]string)
		for _, r := range mod.Require {
			versions[r.Mod.Path] = r.Mod.Version
		}
		for _, r := range mod.Replace {
			if r.New.Version != "" || r.Old.Version != "" && r.Old.Version != versions[r.Old.Path] {
				continue
			}
			local := r.New.Path
			if !filepath.IsAbs(local) {
				local = filepath.Join(dir, local)
			}
			if roots[r.Old.Path] == "" || r.Old.Version != "" {
				roots[r.Old.Path] = local
			}
		}
		return roots, filepath.Join(dir, "vendor"), nil
	}
}

func packageDir(name string, modules map[string]string, roots []string) (string, error) {
	if err := module.CheckImportPath(name); err != nil {
		return "", err
	}
	// Match full path components, most specific module first.
	for prefix := name; prefix != "."; prefix = path.Dir(prefix) {
		if root := modules[prefix]; root != "" {
			rel := strings.TrimPrefix(name, prefix)
			return filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(rel, "/"))), nil
		}
	}
	for _, root := range roots {
		dir := filepath.Join(root, filepath.FromSlash(name))
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir, nil
		}
	}
	return "", fmt.Errorf("cannot resolve import %q offline (check go.mod, local replacements, vendor, GOROOT or GOPATH)", name)
}

// Replace the output atomically, without following a link into a source file.
func writeModule(path string, wasm []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".go2wasm-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(wasm)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
