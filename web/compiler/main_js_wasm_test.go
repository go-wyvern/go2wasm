package main

import (
	"strings"
	"syscall/js"
	"testing"
)

func submit(t *testing.T, request map[string]any) js.Value {
	t.Helper()
	js.Global().Set("go2wasmRequest", request)
	defer js.Global().Delete("go2wasmRequest")
	defer js.Global().Delete("go2wasmResult")
	main()
	reply := js.Global().Get("go2wasmResult")
	if err := reply.Get("error"); !err.IsUndefined() {
		t.Fatal(err.String())
	}
	data := reply.Get("wasm")
	if !data.InstanceOf(js.Global().Get("Uint8Array")) || !js.Global().Get("WebAssembly").Call("validate", data).Bool() {
		t.Fatal("compiler did not return Wasm bytes")
	}
	return data
}

func instantiate(data js.Value, imports map[string]any) js.Value {
	api := js.Global().Get("WebAssembly")
	module := api.Get("Module").New(data)
	return api.Get("Instance").New(module, imports).Get("exports")
}

func TestCompile(t *testing.T) {
	module := submit(t, map[string]any{
		"files": map[string]any{
			"main.go":   "package main; func Sum(n int32) int32 { return double(n) + 1 }",
			"helper.go": "package main; import \"example.org/calc\"; func double(n int32) int32 { return calc.Double(n) }",
		},
		"packages": map[string]any{
			"example.org/calc": map[string]any{"calc.go": "package calc; func Double(数 int32) int32 {return 2*数}"},
		},
	})
	if got := instantiate(module, map[string]any{}).Call("Sum", 20).Int(); got != 41 {
		t.Fatalf("Sum(20) = %d, want 41", got)
	}
}

func TestPlaygroundStrings(t *testing.T) {
	request := map[string]any{"files": map[string]any{
		"echo.go": "package demo; func Echo(s Label) Label { return s }",
		"type.go": "package demo; type Label string",
	}}
	api := js.Global().Get("WebAssembly")
	sections := func(data js.Value) int {
		module := api.Get("Module").New(data)
		return api.Get("Module").Call("customSections", module, "go2wasm.playground").Length()
	}
	if sections(submit(t, request)) != 0 {
		t.Fatal("standalone SDK builds must not carry editor metadata")
	}
	request["mode"] = "playground"
	data := submit(t, request)
	if sections(data) != 1 {
		t.Fatal("missing editor string signature")
	}
	exports := instantiate(data, map[string]any{})
	header := exports.Call("__go2wasm_alloc", 8).Int()
	if header == 0 || exports.Call("Echo", header).Int() != header {
		t.Fatal("could not pass an empty string to Echo")
	}
}

func TestCompileLinked(t *testing.T) {
	host := submit(t, map[string]any{
		"files":    map[string]any{"stage.go": "package stage; var n int32; func Add(delta int32) int32 { n+=delta;return n }"},
		"mode":     "host",
		"hostPath": "example.org/stage",
	})
	// Host module data may be a view into a larger buffer.
	view := js.Global().Get("Uint8Array").New(host.Length()+2).Call("subarray", 1, host.Length()+1)
	view.Call("set", host)
	request := map[string]any{
		"files": map[string]any{"main.go": "package main; import \"example.org/stage\"; func Step() int32 {return stage.Add(3)}"},
		"host":  view,
	}
	h := instantiate(host, map[string]any{})
	for i := 1; i <= 2; i++ {
		guest := submit(t, request)
		g := instantiate(guest, map[string]any{"host": h})
		if got := g.Call("Step").Int(); got != 3*i {
			t.Fatalf("Step() = %d, want %d", got, 3*i)
		}
		g.Call("__go2wasm_close")
		request["mode"] = "guest"
	}
}

// The host unwinds before the guest recovers. Its deferred GC must
// preserve the boxed panic value in their shared memory.
func TestCompileLinkedPanic(t *testing.T) {
	host := submit(t, map[string]any{
		"mode": "host",
		"files": map[string]any{"host.go": `package host
import "runtime"
var calls int32
func Calls() int32 { return calls }
func Fail(n int32) {
	defer func() { calls++; runtime.GC() }()
	panic(n)
}`},
	})
	guest := submit(t, map[string]any{
		"host": host,
		"files": map[string]any{"main.go": `package main
import "host"
func Step(x int32) (n int32) {
	defer func() { n = recover().(int32) + host.Calls() }()
	host.Fail(x)
	return -1
}`},
	})
	h := instantiate(host, map[string]any{})
	g := instantiate(guest, map[string]any{"host": h})
	defer g.Call("__go2wasm_close")
	for i := 1; i <= 2; i++ {
		if got := g.Call("Step", 10*i).Int(); got != 11*i {
			t.Fatalf("Step(%d) = %d, want %d", 10*i, got, 11*i)
		}
	}
}

// The losing receive case must be unregistered when the send wins.
// Otherwise it can consume the worker's reply before the actual receiver.
func TestCompileChannels(t *testing.T) {
	module := submit(t, map[string]any{
		"files": map[string]any{"main.go": `package main
func Transfer(value int32) int32 {
	request := make(chan int32)
	reply := make(chan int32, 1)
	go func() {
		reply <- <-request + 1
		close(reply)
	}()
	select {
	case request <- value:
	case <-reply:
		return -1
	}
	result, ok := <-reply
	if !ok { return -2 }
	if _, ok := <-reply; ok { return -3 }
	return result
}`},
	})
	instance := instantiate(module, map[string]any{})
	for i := 1; i <= 3; i++ {
		if got := instance.Call("Transfer", i).Int(); got != i+1 {
			t.Fatalf("Transfer(%d) = %d, want %d", i, got, i+1)
		}
	}
}

func TestCompileErrors(t *testing.T) {
	valid := map[string]any{"run.go": "package test; func Run(){}"}
	for _, tc := range []struct {
		request any
		want    string
	}{
		{nil, "compiler request"},
		{map[string]any{}, "files"},
		{map[string]any{"files": []any{}}, "files"},
		{map[string]any{"files": map[string]any{"a.go": 42}}, "a.go"},
		{map[string]any{"files": map[string]any{"bad.go": "package bad; func ("}}, "bad.go:"},
		{map[string]any{"files": map[string]any{"code.go": "package test; func Run() {missing()}"}}, "undefined: missing"},
		{map[string]any{"files": valid, "packages": false}, "packages"},
		{map[string]any{"files": valid, "packages": map[string]any{"example.org/dep": "bad"}}, "example.org/dep"},
		{map[string]any{"files": valid, "mode": "bad"}, "mode"},
		{map[string]any{"files": valid, "wallClock": "yes"}, "wallClock"},
		{map[string]any{"files": valid, "mode": "standalone", "hostPath": "test"}, "hostPath"},
		{map[string]any{"files": valid, "mode": "guest"}, "host bytes"},
		{map[string]any{"files": valid, "host": js.Global().Get("Uint8Array").New(0)}, "host module"},
	} {
		reply := result(js.ValueOf(tc.request))
		msg, ok := reply["error"].(string)
		if !ok || !strings.Contains(msg, tc.want) || strings.Contains(msg, "compiler panic") || reply["wasm"] != nil {
			t.Errorf("request %v produced %v, want error containing %q", tc.request, reply, tc.want)
		}
	}
}

func TestStandardLibrary(t *testing.T) {
	data := submit(t, map[string]any{"files": map[string]any{"main.go": `package main
import("fmt";"math";"strconv")
func Show() int {s:=strconv.Itoa(int(math.Sqrt(49)));fmt.Print("Go ",s);return len(s)}
`}})
	exports := instantiate(data, map[string]any{})
	if exports.Call("Show").Int() != 1 {
		t.Fatal("incorrect string length")
	}
	ptr := exports.Call("__go2wasm_output").Int()
	mem := exports.Get("memory").Get("buffer")
	header := js.Global().Get("DataView").New(mem, ptr, 12)
	data = js.Global().Get("Uint8Array").New(mem, header.Call("getUint32", 0, true), header.Call("getUint32", 4, true))
	b := make([]byte, data.Length())
	js.CopyBytesToGo(b, data)
	if string(b) != "Go 7" {
		t.Fatalf("output = %q", b)
	}
}
