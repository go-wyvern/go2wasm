package main

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, src string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
}

func checkCLI(t *testing.T, want string, args ...string) {
	t.Helper()
	var out bytes.Buffer
	if err := cli(args, &out); err != nil || out.String() != want {
		t.Fatalf("%q got %q, %v, want %q", args, out.String(), err, want)
	}
}

func TestBuildAndRun(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "main.go", `package main
func main() {}
func Combine(x, y int32) int32 { return twice(x) + y }
`)
	writeFile(t, "twice_js_wasm.go", "package main\nfunc twice(x int32) int32 { return x+x }")
	writeFile(t, "other.go", "//go:build !wasm || cgo\n\npackage main\nfunc twice(x int32) int32 { return 0 }")
	writeFile(t, "main_test.go", "package main\nvar ignored = unknown")

	checkCLI(t, "", "build")
	checkCLI(t, "", "run")
	checkCLI(t, "42\n", "run", "-func", "Combine", ".", "22", "-2")
	checkCLI(t, "", "build", "-buildmode=standalone", "-o", "calc.wasm", ".")
	// Running a saved module must not parse the current project again.
	writeFile(t, "main.go", "no longer valid source")
	checkCLI(t, "", "run", "main.wasm")
	checkCLI(t, "17\n", "run", "-func", "Combine", "calc.wasm", "8", "1")
	checkCLI(t, "28\n", "run", "-func", "Combine", "calc.wasm", "010", "08")
	checkCLI(t, "8\n", "run", "-func", "Combine", "calc.wasm", "0b1010", "-0xC")
	checkCLI(t, "6\n", "run", "-func", "Combine", "calc.wasm", "0o10", "-010")

	writeFile(t, "scalar.go", `package scalar
func Wide(n uint64) uint64 { return n }
func Narrow(n int32) int32 { return n }
`)
	checkCLI(t, "18446744073709551615\n", "run", "-func", "Wide", "scalar.go", "0xffffffffffffffff")
	checkCLI(t, "4294967295\n", "run", "-func", "Narrow", "scalar.go", "-1")
}

func TestHostGuest(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "host.go", `package services
func Add(x, y int32) int32 { return x+y }
`)
	writeFile(t, "guest.go", `package main
import "host"
func Answer(x int32) int32 {return host.Add(x, 2)}
func main(){ Answer(40) }
`)
	checkCLI(t, "", "build", "-buildmode=host", "-o", "host.wasm", "host.go")
	// Guest compilation needs the host binary only.
	writeFile(t, "host.go", "no longer valid source")
	checkCLI(t, "42\n", "run", "-host", "host.wasm", "-func", "Answer", "guest.go", "40")
	checkCLI(t, "", "build", "-buildmode=guest", "-host", "host.wasm", "-o", "guest.wasm", "guest.go")

	var out bytes.Buffer
	if err := cli([]string{"build", "-buildmode=guest", "-host", "host.wasm", "-o", "./host.wasm", "guest.go"}, &out); err == nil {
		t.Fatal("guest overwrote host input")
	}
	writeFile(t, "guest.go", "no longer valid source")
	checkCLI(t, "", "run", "-host", "host.wasm", "guest.wasm")
	checkCLI(t, "1\n", "run", "-host", "host.wasm", "-func", "Answer", "guest.wasm", "-1")
	if err := cli([]string{"run", "guest.wasm"}, &out); err == nil {
		t.Fatal("guest ran without its host")
	}
}

func TestErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	const src = "package main\nfunc main() {}"
	writeFile(t, "main.go", src)
	for _, args := range [][]string{
		{"build", "-buildmode=guest"},
		{"build", "-buildmode=unknown"},
		{"build", "-host", "main.go"},
		{"build", "-buildmode=host", "-host", "main.go"},
		{"run", "-host", "missing.wasm", "main.go"},
		{"build", "-o", "main.go"},
		{"build", "main.go", "main.go"},
		{"run", "-func", "Missing", "main.go"},
		{"run", "main.go", "invalid"},
		{"run", "missing.wasm"},
	} {
		var out bytes.Buffer
		if err := cli(args, &out); err == nil {
			t.Errorf("%q succeeded unexpectedly", args)
		}
	}
	if data, err := os.ReadFile("main.go"); err != nil || string(data) != src {
		t.Fatalf("source changed to %q, %v", data, err)
	}
}

func TestHelp(t *testing.T) {
	for _, args := range [][]string{{"--help"}, {"run", "-h"}, {"build", "-h"}} {
		var out bytes.Buffer
		if err := cli(args, &out); err != nil || !strings.Contains(out.String(), "Usage") {
			t.Errorf("%q help got %q, %v", args, out.String(), err)
		}
	}
}
