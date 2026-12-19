// Command go2wasm builds and runs standalone and dynamically linked WebAssembly modules.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"go/build"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-wyvern/go2wasm"
)

const usage = `Usage:
  go2wasm build [-buildmode=standalone] [-o main.wasm] [file.go | directory]
  go2wasm build -buildmode=host -o host.wasm [file.go | directory]
  go2wasm build -buildmode=guest -host host.wasm -o guest.wasm [file.go | directory]
  go2wasm run [-host host.wasm] [-func main] [file.go | directory | file.wasm] [args...]

The input defaults to the current directory. Directory builds target js/wasm.
The default output is main.wasm. Use -host to link a guest against a compiled host.
Arguments are decimal unless prefixed with 0x, 0o or 0b.
Results are printed as unsigned integers representing raw Wasm bits.`

func main() {
	if err := cli(os.Args[1:], os.Stdout); err != nil {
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
	var output, mode, name, hostPath string
	flags.StringVar(&hostPath, "host", "", "compiled host module")
	switch cmd {
	case "build":
		flags.StringVar(&output, "o", "main.wasm", "output file")
		flags.StringVar(&mode, "buildmode", "standalone", "module kind")
	case "run":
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
		if err := checkBuild(mode, hostPath, output); err != nil {
			return err
		}
	}

	var host, module []byte
	var err error
	if hostPath != "" {
		host, err = os.ReadFile(hostPath)
		if err != nil {
			return fmt.Errorf("read host: %w", err)
		}
	}

	engine := go2wasm.New()
	if cmd == "run" && filepath.Ext(input) == ".wasm" {
		module, err = os.ReadFile(input)
	} else {
		module, err = compile(engine, input, mode, host)
	}
	if err != nil {
		return err
	}
	if cmd == "build" {
		return writeModule(output, module)
	}
	return run(engine, host, module, name, rest, out)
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

func run(engine *go2wasm.Engine, host, module []byte, name string, args []string, out io.Writer) error {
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

func compile(engine *go2wasm.Engine, path, mode string, host []byte) ([]byte, error) {
	files, err := readSources(path)
	if err != nil {
		return nil, err
	}
	switch {
	case host != nil:
		return engine.CompileGuest(files, host)
	case mode == "host":
		return engine.CompileHost(files)
	default:
		return engine.CompileFiles(files)
	}
}

func readSources(path string) (map[string][]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		if filepath.Ext(path) != ".go" {
			return nil, fmt.Errorf("expected a .go file or directory, got %q", path)
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		return map[string][]byte{path: src}, nil
	}

	target := build.Default
	target.GOOS, target.GOARCH, target.CgoEnabled = "js", "wasm", false
	target.ToolTags = nil // Do not inherit host CPU feature tags.
	pkg, err := target.ImportDir(path, 0)
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(pkg.GoFiles))
	for _, name := range pkg.GoFiles {
		files[name], err = os.ReadFile(filepath.Join(path, name))
		if err != nil {
			return nil, err
		}
	}
	return files, nil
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
