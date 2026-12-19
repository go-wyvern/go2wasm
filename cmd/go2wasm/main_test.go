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

func TestBuildAndRun(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "main.go", `package main
func main() {}
func Combine(x, y int32) int32 { return twice(x) + y }
`)
	writeFile(t, "twice_js_wasm.go", "package main\nfunc twice(x int32) int32 { return x+x }")
	writeFile(t, "other.go", "//go:build !wasm || cgo\n\npackage main\nfunc twice(x int32) int32 { return 0 }")
	writeFile(t, "main_test.go", "package main\nvar ignored = unknown")

	check := func(want string, args ...string) {
		t.Helper()
		var out bytes.Buffer
		if err := cli(args, &out); err != nil || out.String() != want {
			t.Fatalf("%q got %q, %v, want %q", args, out.String(), err, want)
		}
	}
	check("", "build")
	check("", "run")
	check("42\n", "run", "-func", "Combine", ".", "22", "-2")
	check("", "build", "-buildmode=standalone", "-o", "calc.wasm", ".")
	// Running a saved module must not parse the current project again.
	writeFile(t, "main.go", "no longer valid source")
	check("", "run", "main.wasm")
	check("17\n", "run", "-func", "Combine", "calc.wasm", "8", "1")
	check("28\n", "run", "-func", "Combine", "calc.wasm", "010", "08")
	check("8\n", "run", "-func", "Combine", "calc.wasm", "0b1010", "-0xC")
	check("6\n", "run", "-func", "Combine", "calc.wasm", "0o10", "-010")

	writeFile(t, "scalar.go", `package scalar
func Wide(n uint64) uint64 { return n }
func Narrow(n int32) int32 { return n }
`)
	check("18446744073709551615\n", "run", "-func", "Wide", "scalar.go", "0xffffffffffffffff")
	check("4294967295\n", "run", "-func", "Narrow", "scalar.go", "-1")
}

func TestErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	const src = "package main\nfunc main() {}"
	writeFile(t, "main.go", src)
	for _, args := range [][]string{
		{"build", "-buildmode=guest"},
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
