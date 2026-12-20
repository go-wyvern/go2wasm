//go:build ignore

// Package testing provides sequential tests for import-free Wasm modules.
// Each test runs on its own cooperative task so FailNow and SkipNow also
// execute user defers. No host test process or command-line flags are needed.
package testing

import (
	"fmt"
	"os"
	"runtime"
	"strings"
)

type InternalTest struct {
	Name string
	F    func(*T)
}
type InternalBenchmark struct {
	Name string
	F    func(*B)
}
type InternalExample struct {
	Name      string
	F         func()
	Output    string
	Unordered bool
}

type common struct {
	name            string
	failed, skipped bool
	output          strings.Builder
	cleanups        []func()
}

type T struct{ common }
type B struct {
	common
	N int
	i int
}

func (b *B) Loop() bool {
	if b.i >= b.N {
		return false
	}
	b.i++
	return true
}

func (c *common) Name() string    { return c.name }
func (c *common) Failed() bool    { return c.failed }
func (c *common) Skipped() bool   { return c.skipped }
func (c *common) Fail()           { c.failed = true }
func (c *common) FailNow()        { c.Fail(); runtime.Goexit() }
func (c *common) SkipNow()        { c.skipped = true; runtime.Goexit() }
func (c *common) Log(args ...any) { c.output.WriteString(fmt.Sprintln(args...)) }
func (c *common) Logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	c.output.WriteString(line)
	if !strings.HasSuffix(line, "\n") {
		c.output.WriteByte('\n')
	}
}
func (c *common) Error(args ...any)                 { c.Log(args...); c.Fail() }
func (c *common) Errorf(format string, args ...any) { c.Logf(format, args...); c.Fail() }
func (c *common) Fatal(args ...any)                 { c.Log(args...); c.FailNow() }
func (c *common) Fatalf(format string, args ...any) { c.Logf(format, args...); c.FailNow() }
func (c *common) Skip(args ...any)                  { c.Log(args...); c.SkipNow() }
func (c *common) Skipf(format string, args ...any)  { c.Logf(format, args...); c.SkipNow() }
func (c *common) Cleanup(f func())                  { c.cleanups = append(c.cleanups, f) }
func (c *common) Setenv(key, val string) {
	old, ok := os.LookupEnv(key)
	if err := os.Setenv(key, val); err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() {
		if ok {
			os.Setenv(key, old)
		} else {
			os.Unsetenv(key)
		}
	})
}
func (c *common) TempDir() string {
	path, err := os.MkdirTemp("", "test-*")
	if err != nil {
		c.Fatal(err)
	}
	c.Cleanup(func() {
		if err := os.RemoveAll(path); err != nil {
			c.Error(err)
		}
	})
	return path
}

func (c *common) cleanup() {
	// Defer the remaining work in case a cleanup calls FailNow itself.
	if n := len(c.cleanups); n != 0 {
		f := c.cleanups[n-1]
		c.cleanups = c.cleanups[:n-1]
		defer c.cleanup()
		f()
	}
}

func (t *T) Run(name string, f func(*T)) bool {
	sub := new(T)
	if t.name != "" {
		name = t.name + "/" + name
	}
	sub.name = name
	done := make(chan struct{})
	go func() {
		defer close(done)
		returned := false
		defer func() {
			if !returned && !sub.skipped && !sub.failed {
				sub.Error("test exited without returning")
			}
			sub.cleanup()
		}()
		f(sub)
		returned = true
	}()
	<-done
	if sub.failed {
		fmt.Printf("--- FAIL: %s\n%s", name, sub.output.String())
		t.Fail()
	}
	return !sub.failed
}

func RunTests(matchString func(pat, str string) (bool, error), tests []InternalTest) bool {
	root := new(T)
	for _, tc := range tests {
		root.Run(tc.Name, tc.F)
	}
	return !root.failed
}

// Main runs every test. As with go test without -bench, benchmark entries
// are inactive. Deliberately reject uncapturable example output.
func Main(matchString func(pat, str string) (bool, error), tests []InternalTest, benchmarks []InternalBenchmark, examples []InternalExample) {
	ok := RunTests(matchString, tests)
	if len(examples) != 0 {
		fmt.Println("testing: stdout capture for examples is unavailable")
		ok = false
	}
	if !ok {
		fmt.Println("FAIL")
		os.Exit(1)
	}
	fmt.Println("PASS")
	os.Exit(0)
}
