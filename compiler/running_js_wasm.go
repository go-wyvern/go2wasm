package compiler

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"syscall/js"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/hostview"
	"github.com/go-wyvern/go2wasm/internal/linker"
	wasmrt "github.com/go-wyvern/go2wasm/internal/runtime"
)

// The loader already parsed the manifest of the executing module. Its
// ABI-specific attachment export identifies this exact contract. External
// files (even copies of HostInterface) still need full linker validation.
func runningHost(data []byte, declarationsOnly bool) (linker.Contract, func(string) ([]byte, error), error) {
	var c linker.Contract
	if !hostview.Matches(data) {
		return c, nil, nil
	}
	host := hostview.Current
	view := host.Get("contract")
	if !view.Truthy() || !view.Get("packages").Truthy() || !view.Get("symbols").Truthy() || !view.Get("types").Truthy() || !view.Get("suspends").Truthy() {
		return c, nil, nil
	}
	// Transfer small scalar properties together. Keep the large per-type
	// and per-symbol records in the loader until the guest uses them.
	header := js.Global().Get("JSON").Call("stringify", view, []any{
		"version", "path", "kind", "id", "paths", "groupSize", "reflectFlags",
		"intBits", "maxMemoryPages", "wallClock", "typeMetadata", "runtimeFunctions", "symbolEncoding",
	})
	if err := json.Unmarshal([]byte(header.String()), &c); err != nil {
		return c, nil, err
	}
	if host.Get("exports").Get(c.Symbol("attach")).Type() != js.TypeFunction {
		return c, nil, fmt.Errorf("running host has no matching attachment export")
	}
	if calls := view.Get("reflectCalls"); !declarationsOnly && calls.Truthy() {
		if err := json.Unmarshal([]byte(js.Global().Get("JSON").Call("stringify", calls).String()), &c.ReflectCalls); err != nil {
			return c, nil, err
		}
	}
	if err := c.Check(linker.Host); err != nil {
		return c, nil, err
	}
	// Importing package declarations and preparing the symbol index build
	// large temporary graphs, just like the subsequent compilation pass.
	wasmrt.AllowBurst(uint32(c.MemoryLimitPages()))
	exports := view.Get("packages")
	load := func(path string) ([]byte, error) {
		data := exports.Get(path)
		if data.Type() != js.TypeString {
			return nil, fmt.Errorf("host does not provide package %q", path)
		}
		return base64.StdEncoding.DecodeString(data.String())
	}
	if declarationsOnly {
		return c, load, nil
	}
	names := view.Get("symbols")
	if names.Length() != 0 {
		c.Symbols = strings.Split(names.Call("join", "\x00").String(), "\x00")
		if len(c.Symbols) != names.Length() {
			return c, nil, fmt.Errorf("invalid host symbol list")
		}
	}
	table := view.Get("types")
	records := make(map[string]linker.Type)
	c.LookupType = func(key string) (linker.Type, bool) {
		if t, ok := records[key]; ok {
			return t, true
		}
		v := table.Get(key)
		if v.Type() != js.TypeObject {
			return linker.Type{}, false
		}
		t := linker.Type{Info: v.Get("Info").Int(), Descriptor: v.Get("Descriptor").Int(), Boxed: v.Get("Boxed").Bool()}
		if methods := v.Get("Methods"); methods.Truthy() {
			t.Methods = make([]int, methods.Length())
			for i := range t.Methods {
				t.Methods[i] = methods.Index(i).Int()
			}
		}
		records[key] = t
		return t, true
	}
	effects := view.Get("suspends")
	c.LookupSuspend = func(name string) (bool, bool) {
		v := effects.Get(name)
		return v.Truthy(), v.Type() == js.TypeBoolean
	}
	return c, load, nil
}

// Don't apply the running host shortcut to source overrides, saved binaries,
// or a guest that needs its own runtime or non-host dependencies.
func (e *Engine) prepareRunning(host []byte) (func(map[string][]byte) ([]byte, error), error) {
	current, load, err := runningHost(host, false)
	if err != nil {
		return nil, err
	}
	if load != nil && slices.Equal(current.RuntimeFunctions, frontend.SharedPanicFunctions) {
		root, err := frontend.LinkedGuests(current.Path, current.Paths, load, abi.Model{IntBits: current.GoIntBits})
		if err != nil || root == nil {
			return nil, err
		}
		var mu sync.Mutex
		compile := func(files map[string][]byte) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			// Avoid scanning a large, still growing AST and SSA graph.
			wasmrt.AllowBurst(uint32(current.MemoryLimitPages()))
			pkg, err := root(files)
			if err != nil {
				return nil, err
			}
			if pkg == nil {
				return e.CompileGuest(files, host)
			}
			return emitModel(pkg, nil, current.Guest(), false, abi.Model{IntBits: current.GoIntBits}, current.WallClock)
		}
		if _, err := compile(map[string][]byte{"warmup.go": []byte(warmupSource)}); err != nil {
			return nil, fmt.Errorf("prepare guest compiler: %w", err)
		}
		return compile, nil
	}
	return nil, nil
}

// Browsers compile Wasm functions lazily. During preparation, exercise
// the Go front end, SSA, interface dispatch and closure lowering once.
// This import-free program is never instantiated. Its output is discarded
// and the first project still resolves its own imports and compiles in full.
const warmupSource = `package main

type Counter struct{ Value int }
func (c *Counter) Add(n int) { c.Value += n }
type Accumulator struct{ *Counter }
type Adder interface{ Add(int) }
func apply(a Adder, f func(int) int) {
	for i := 0; i < 3; i++ { a.Add(f(i)) }
}
func main() {
	c := Accumulator{new(Counter)}
	apply(&c, func(i int) int { return i + 1 })
	if c.Value != 6 { panic("unexpected result") }
}`
