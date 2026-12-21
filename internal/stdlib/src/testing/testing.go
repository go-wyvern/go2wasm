//go:build ignore

// Package testing provides sequential tests for import-free Wasm modules.
// Each test runs on its own cooperative task so FailNow and SkipNow also
// execute user defers. No host test process or command-line flags are needed.
package testing

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"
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
	running         bool
	bubble          bool
	ctx             context.Context
	cancel          context.CancelFunc
	parent          *common
	result          *bool
}

var activeTests int

func Testing() bool { return activeTests != 0 }

// CheckParallel is the portable implementation of testing's internal
// cryptotest hook. This harness runs tests sequentially and validates that
// the target belongs to a currently running test.
func CheckParallel(t *T) {
	if t == nil || !t.running {
		panic("testing: global state change outside a running test")
	}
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

func (c *common) Name() string  { return c.name }
func (c *common) Failed() bool  { return c.failed }
func (c *common) Skipped() bool { return c.skipped }
func (c *common) Fail() {
	c.failed = true
	if c.result != nil {
		*c.result = false
	}
	if c.parent != nil {
		c.parent.Fail()
	}
}
func (c *common) FailNow() { c.Fail(); runtime.Goexit() }
func (c *common) SkipNow() { c.skipped = true; runtime.Goexit() }
func (c *common) writeLog(text string) {
	if c.parent != nil {
		c.parent.writeLog(text)
	} else {
		c.output.WriteString(text)
	}
}
func (c *common) Log(args ...any) { c.writeLog(fmt.Sprintln(args...)) }
func (c *common) Logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	c.writeLog(line)
	if !strings.HasSuffix(line, "\n") {
		c.writeLog("\n")
	}
}
func (c *common) Error(args ...any)                 { c.Log(args...); c.Fail() }
func (c *common) Errorf(format string, args ...any) { c.Logf(format, args...); c.Fail() }
func (c *common) Fatal(args ...any)                 { c.Log(args...); c.FailNow() }
func (c *common) Fatalf(format string, args ...any) { c.Logf(format, args...); c.FailNow() }
func (c *common) Skip(args ...any)                  { c.Log(args...); c.SkipNow() }
func (c *common) Skipf(format string, args ...any)  { c.Logf(format, args...); c.SkipNow() }
func (c *common) Cleanup(f func())                  { c.cleanups = append(c.cleanups, f) }
func (c *common) Context() context.Context {
	if c.ctx == nil {
		c.ctx, c.cancel = context.WithCancel(context.Background())
	}
	return c.ctx
}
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
	if t.bubble {
		panic("testing: T.Run called inside synctest bubble")
	}
	sub := new(T)
	if t.name != "" {
		name = t.name + "/" + name
	}
	sub.name = name
	done := make(chan struct{})
	go func() {
		sub.running = true
		activeTests++
		defer func() {
			activeTests--
			sub.running = false
		}()
		defer close(done)
		returned := false
		defer func() {
			if !returned && !sub.skipped && !sub.failed {
				sub.Error("test exited without returning")
			}
			if sub.cancel != nil {
				sub.cancel()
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

func (t *T) Parallel() {
	if t.bubble {
		panic("testing: T.Parallel called inside synctest bubble")
	}
	panic("testing: parallel execution unavailable in cooperative test harness")
}

func (t *T) Deadline() (time.Time, bool) {
	if t.bubble {
		panic("testing: T.Deadline called inside synctest bubble")
	}
	return time.Time{}, false
}

// SynctestTest is the source-level equivalent of testing's native runtime
// hook. It creates the callback's T and completes cleanup in the bubble.
func SynctestTest(parent *T, f func(*T), result *bool) {
	if parent == nil {
		panic("testing: synctest called with nil T")
	}
	*result = true
	sub := &T{common: common{name: parent.name, running: true, bubble: true, parent: &parent.common, result: result}}
	activeTests++
	defer func() {
		if sub.cancel != nil {
			sub.cancel()
		}
		sub.cleanup()
		activeTests--
		sub.running = false
		if sub.failed {
			parent.Fail()
		}
	}()
	f(sub)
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
