package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
)

func writeFile(t *testing.T, path, src string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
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

func TestSharedHostPackages(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "app/go.mod", "module example.org/app\n\ngo 1.26.0\n")
	writeFile(t, "app/main.go", `package main
import (_ "example.org/app/service"; _ "example.org/app/counter")
func main() {}
`)
	writeFile(t, "app/service/service.go", `package service
import "example.org/app/value"
func New() value.Number { return 40 }
`)
	writeFile(t, "app/value/value.go", "package value\ntype Number int32")
	writeFile(t, "app/counter/counter_js_wasm.go", `//go:build selected

package counter
func Add(n int32) int32 { return n+2 }
`)
	writeFile(t, "guest.go", `package main
import ("example.org/app/service"; "example.org/app/counter"; "example.org/app/value")
func Answer() int32 {
	var n value.Number = service.New()
	return counter.Add(int32(n))
}
`)
	checkCLI(t, "", "build", "-buildmode=host", "-tags=selected", "-intbits=64",
		"-wallclock", "-max-memory-pages=16384", "-share", "example.org/app/service",
		"-share=example.org/app/counter", "-o", "host.wasm", "app")
	host, err := os.ReadFile("host.wasm")
	if err != nil {
		t.Fatal(err)
	}
	c, err := linker.Read(host, linker.Host)
	if err != nil {
		t.Fatal(err)
	}
	if c.Path != "example.org/app/service" || c.GoIntBits != 64 || !c.WallClock || c.MaxMemoryPages != 16384 {
		t.Fatalf("unexpected host options: %s %d %v %d", c.Path, c.GoIntBits, c.WallClock, c.MaxMemoryPages)
	}
	// The guest can import both roots and a transitive dependency from the binary alone.
	if err := os.Rename("app", "hidden"); err != nil {
		t.Fatal(err)
	}
	checkCLI(t, "", "build", "-buildmode=guest", "-host", "host.wasm", "-o", "guest.wasm", "guest.go")
	checkCLI(t, "42\n", "run", "-host", "host.wasm", "-func", "Answer", "guest.wasm")
	checkCLI(t, "42\n", "run", "-host", "host.wasm", "-func", "Answer", "guest.go")
}

func TestListSources(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("GOWORK", "off")
	t.Setenv("GOPROXY", "off")
	t.Setenv("GOFLAGS", "-modfile=local.mod")
	writeFile(t, "app/go.mod", "module example.org/app\n")
	writeFile(t, "app/local.mod", `module example.org/app
go 1.26.0
require example.org/dep v1.0.0
replace example.org/dep => ../dep
`)
	writeFile(t, "app/main.go", "package main\nimport _ \"example.org/dep\"\nfunc main() {}")
	writeFile(t, "dep/go.mod", "module example.org/dep\n\ngo 1.26.0\n")
	writeFile(t, "dep/data_js_wasm.go", `//go:build selected && !cgo

package dep
import _ "embed"
//go:embed message.txt
var Message string
`)
	writeFile(t, "dep/message.txt", "hello")
	opts := sourceOptions{tags: "selected", mod: "readonly"}
	app, deps, err := opts.readSources("app", linker.Contract{})
	if err != nil {
		t.Fatal(err)
	}
	dep := deps["example.org/dep"]
	if app["main.go"] == nil || len(deps) != 1 || dep["data_js_wasm.go"] == nil || string(dep[frontend.EmbedPrefix+"message.txt"]) != "hello" {
		t.Fatal("go list did not select the module replacement, Web source and embed asset")
	}
}

func TestSourceImports(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", "")
	writeFile(t, "app/go.mod", `module example.org/app
require example.org/helper v1.0.0
replace example.org/helper => ../lib
`)
	writeFile(t, "app/cmd/run/main.go", `package main
import "example.org/app/calc"
func Answer() int32 {return calc.Add(40)}
`)
	writeFile(t, "app/calc/add_js_wasm.go", `package calc
import "example.org/helper/math"
func Add(x int32) int32 {return math.Plus(x)}
`)
	writeFile(t, "app/calc/other_linux.go", `package calc
import "example.invalid/not-needed"
`)
	writeFile(t, "app/calc/add_test.go", "package calc\nvar broken = missing")
	writeFile(t, "lib/math/plus.go", `package math
import "example.org/constants"
func Plus(x int32) int32 { return x+constants.Extra }
`)
	writeFile(t, "app/vendor/example.org/constants/c.go", `package constants
const Extra int32 = 2
`)
	checkCLI(t, "42\n", "run", "-func", "Answer", "app/cmd/run")
	checkCLI(t, "42\n", "run", "-func", "Answer", "app/cmd/run/main.go")
}

func TestOfflineImports(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("GOPATH", filepath.Join(dir, "gopath"))
	writeFile(t, "gopath/src/example.org/dep/dep.go", "package dep\nfunc Value() int { return 7 }")
	writeFile(t, "main.go", `package main
import "example.org/dep"
func Get() int {return dep.Value()}
`)
	checkCLI(t, "7\n", "run", "-func", "Get", "main.go")
	for _, name := range []string{"example.invalid/missing", "../private"} {
		writeFile(t, "bad.go", `package main
import _ "`+name+`"
func main(){}
`)
		if _, _, err := (sourceOptions{}).readSources("bad.go", linker.Contract{}); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("import %q got %v", name, err)
		}
	}
}

func TestGuestHostPathAndEvents(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "host.go", `package counter
func Add(x int32) int32 {return x+1}
`)
	writeFile(t, "guest.go", `package main
import (
    api "example.org/counter"
    "github.com/go-wyvern/go2wasm/event"
)
var calls int32
func Setup() int32 {
    event.Once(12,func() {
        value := event.Wait(27)
        if value == -1.25 { calls = api.Add(calls) }
    })
    event.On(77,func() {
        calls = api.Add(calls)
        if calls == 3 {var p *int; *p=1}
    })
    return api.Add(40)
}
`)
	checkCLI(t, "", "build", "-buildmode=host", "-hostpath", "example.org/counter", "-o", "host.wasm", "host.go")
	checkCLI(t, "41\n", "run", "-host", "host.wasm", "-event", "12", "-event", "27", "-event", "77", "-event", "77", "-func", "Setup", "guest.go")
	checkCLI(t, "", "build", "-buildmode=guest", "-host", "host.wasm", "-o", "guest.wasm", "guest.go")
	// The first signal arrives too early to resume the one-shot listener.
	checkCLI(t, "41\n", "run", "-host", "host.wasm", "-event", "27=-1.25", "-event", "12", "-event", "77", "-event", "77", "-func", "Setup", "guest.wasm")
	// Sending it after registration increments calls once. The second 77 traps.
	var out bytes.Buffer
	args := []string{"run", "-host", "host.wasm", "-event", "12", "-event", "27=-1.25", "-event", "77", "-event", "77", "-func", "Setup", "guest.wasm"}
	if err := cli(args, &out); err == nil || !strings.Contains(err.Error(), "event 77") {
		t.Fatalf("expected trap on event 77, got %v", err)
	}
}

func TestParseEvent(t *testing.T) {
	for arg, want := range map[string]event{"0": {}, "1=0.016": {1, 0.016}, "4294967295=-4": {4294967295, -4}} {
		if got, err := parseEvent(arg); err != nil || got != want {
			t.Errorf("parseEvent(%q) = %v, %v, want %v", arg, got, err, want)
		}
	}
	for _, arg := range []string{"", "-1", "4294967296", "1=", "=1", "1=two", "1=2=3", "2=NaN", "0=+Inf"} {
		if _, err := parseEvent(arg); err == nil {
			t.Errorf("accepted invalid event %q", arg)
		}
	}
}

func TestErrors(t *testing.T) {
	t.Chdir(t.TempDir())
	const src = "package main\nfunc main() {}"
	writeFile(t, "main.go", src)
	for _, args := range [][]string{
		{"build", "-buildmode=guest"},
		{"build", "-buildmode=unknown"},
		{"build", "-hostpath", "example.org/counter"},
		{"build", "-share", "example.org/counter"},
		{"build", "-buildmode=host", "-share", "example.org/missing"},
		{"build", "-buildmode=host", "-share", "example.org/counter", "-hostpath", "api"},
		{"build", "-buildmode=host", "-share=../bad"},
		{"build", "-buildmode=host", "-intbits=16"},
		{"build", "-mod=invalid"},
		{"run", "-event", "1", "main.go"},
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

func TestStandardOutput(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "main.go", `package main
import "fmt"
func init(){println(1)}
func main(){
    type Count int
    type Text string
    println(Text("count"), Count(7))
    defer println("done")
    defer println((chan int)(nil),[]int(nil),(map[string]int)(nil),(func())(nil),any(nil))
    print("η")
    fmt.Printf(" %04d\n",42)
    println := func(){fmt.Println(true)}
    println()
}`)
	const want = "1\ncount 7\nη 0042\ntrue\n0x0 [0/0]0x0 0x0 0x0 (0x0,0x0)\ndone\n"
	checkCLI(t, want, "run", "main.go")
	checkCLI(t, "", "build", "-o", "main.wasm", "main.go")
	checkCLI(t, want, "run", "main.wasm")
}

func TestEmbed(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("PATH", "")
	writeFile(t, "app/go.mod", "module example.org/app\n")
	writeFile(t, "app/pkg/assets.go", `package pkg
import e "embed"
//go:embed docs "hello space"
var Contents e.FS
var (
	//go:embed hello*
	Welcome string
	//go:embed docs/binary
	Bytes []byte
)
var First=Bytes[0]
//go:embed all:docs
var All e.FS
`)
	writeFile(t, "app/pkg/hello space", "Hello")
	writeFile(t, "app/pkg/docs/nested/input.go", "definitely not Go")
	writeFile(t, "app/pkg/docs/.private", "secret")
	writeFile(t, "app/pkg/docs/_local/note", "hidden")
	writeFile(t, "app/pkg/docs/binary", "\x00\xff")
	writeFile(t, "app/cmd/main.go", `package main
import (
	_ "embed"
	"example.org/app/pkg"
)
//go:embed greeting.txt
var Banner string
func main(){
	println(Banner, pkg.Welcome, pkg.First, pkg.Bytes[1])
	pkg.Bytes[1]=1
	p,err:=pkg.Contents.ReadFile("docs/binary")
	println(len(p),p[1],err==nil)
	for _,dir:=range []string{".","docs","docs/nested"} {
		files,err:=pkg.Contents.ReadDir(dir)
		if err!=nil{panic(err)}
		for _,f:=range files {println(f.Name(),f.IsDir())}
	}
	raw,_:=pkg.All.ReadFile("docs/_local/note")
	println(string(raw))
}`)
	writeFile(t, "app/cmd/greeting.txt", "Hi")
	for _, target := range []string{"app/cmd", "app/cmd/main.go"} {
		checkCLI(t, "Hi Hello 0 255\n2 255 true\ndocs true\nhello space false\nbinary false\nnested true\ninput.go false\nhidden\n", "run", target)
	}
}

func TestInvalidEmbed(t *testing.T) {
	t.Chdir(t.TempDir())
	writeFile(t, "secret", "private")
	writeFile(t, "dir/sub/go.mod", "module example.org/sub\n")
	writeFile(t, "dir/sub/document", "b")
	if err := os.Symlink("../secret", "dir/link"); err != nil {
		t.Log(err)
	}
	for _, pattern := range []string{"../secret", "link", "sub/document", "sub", "missing"} {
		writeFile(t, "dir/main.go", "package main\nimport _ \"embed\"\n//go:embed "+pattern+"\nvar a string\nfunc main(){}")
		for _, target := range []string{"dir", "dir/main.go"} {
			if _, _, err := (sourceOptions{}).readSources(target, linker.Contract{}); err == nil {
				t.Errorf("accepted %s from %s", pattern, target)
			}
		}
	}
}
