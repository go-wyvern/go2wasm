// Command go2wasm builds and runs standalone WebAssembly modules.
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
  go2wasm run [-func main] [file.go | directory | file.wasm] [args...]

The input defaults to the current directory. Directory builds target js/wasm.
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
	var output, mode, name string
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

	engine := go2wasm.New()
	if cmd == "build" {
		if len(rest) != 0 {
			return errors.New("build expects one file or directory")
		}
		if mode != "standalone" {
			return fmt.Errorf("unsupported build mode %q (only standalone is available)", mode)
		}
		if strings.EqualFold(filepath.Ext(output), ".go") {
			return fmt.Errorf("refusing to overwrite Go source %q", output)
		}
		wasm, err := compile(engine, input)
		if err != nil {
			return err
		}
		return writeModule(output, wasm)
	}

	return run(engine, input, name, rest, out)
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

func run(engine *go2wasm.Engine, input, name string, args []string, out io.Writer) error {
	params := make([]uint64, len(args))
	for i, arg := range args {
		n, err := integerBits(arg)
		if err != nil {
			return fmt.Errorf("invalid integer argument %q", arg)
		}
		params[i] = n
	}
	var wasm []byte
	var err error
	if filepath.Ext(input) == ".wasm" {
		wasm, err = os.ReadFile(input)
	} else {
		wasm, err = compile(engine, input)
	}
	if err != nil {
		return err
	}
	results, err := engine.Call(context.Background(), wasm, name, params...)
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

func compile(engine *go2wasm.Engine, path string) ([]byte, error) {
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
		return engine.Compile(path, src)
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
	return engine.CompileFiles(files)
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
