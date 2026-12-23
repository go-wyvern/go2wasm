package compiler

import (
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"sync"
	"syscall/js"

	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/codegen"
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
	// The loader already decoded the link section. Read its header directly
	// instead of serializing the manifest back through encoding/json.
	number := func(key string) int {
		if x := view.Get(key); !x.IsUndefined() {
			return x.Int()
		}
		return 0
	}
	list := func(key string) []string {
		items := view.Get(key)
		if !items.Truthy() || items.Length() == 0 {
			return nil
		}
		return strings.Split(items.Call("join", "\x00").String(), "\x00")
	}
	c.Version, c.Kind = number("version"), view.Get("kind").String()
	c.ID, c.Path = view.Get("id").String(), view.Get("path").String()
	c.GroupSize, c.GoIntBits = number("groupSize"), number("intBits")
	c.ReflectFlags = uint8(number("reflectFlags"))
	c.MaxMemoryPages = number("maxMemoryPages")
	c.WallClock = view.Get("wallClock").Truthy()
	c.TypeMetadata, c.SymbolEncoding = number("typeMetadata"), number("symbolEncoding")
	c.Paths, c.RuntimeFunctions = list("paths"), list("runtimeFunctions")
	c.Roots = list("roots")
	if host.Get("exports").Get(c.Symbol("attach")).Type() != js.TypeFunction {
		return c, nil, fmt.Errorf("running host has no matching attachment export")
	}
	if calls := view.Get("reflectCalls"); !declarationsOnly && calls.Truthy() {
		keys := js.Global().Get("Object").Call("keys", calls)
		c.ReflectCalls = make(map[string]linker.ReflectCall, keys.Length())
		for i := range keys.Length() {
			key := keys.Index(i).String()
			v := calls.Get(key)
			c.ReflectCalls[key] = linker.ReflectCall{Invoke: v.Get("Invoke").Int(), Adapter: v.Get("Adapter").Int()}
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
	if index := host.Get("symbolIndex"); index.Type() == js.TypeFunction {
		c.LookupSymbol = func(name string) (int, bool) {
			v := index.Invoke(name)
			if v.IsUndefined() {
				return 0, false
			}
			return v.Int(), true
		}
	} else {
		c.Symbols = list("symbols")
		if len(c.Symbols) != view.Get("symbols").Length() {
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
		model := abi.Model{IntBits: current.GoIntBits}
		linked, err := frontend.PrepareLinkedGuests(current.Paths, current.Roots, load, model)
		if err != nil {
			return nil, err
		}
		if prepare := hostview.Current.Get("prepareSymbols"); prepare.Type() == js.TypeFunction {
			prepare.Invoke()
		}
		lower := codegen.PrepareGuest(current.Guest(), linked.Roots, model)
		// Warm lazy Wasm code once per running compiler. A separate program
		// exercises type checking, SSA, interface dispatch and loop emission
		// without consuming linked.first or importing any host packages.
		// This is best-effort: no module is instantiated and the result is
		// discarded. Actual compilation still reports its own diagnostics.
		compilerWarmup.Do(func() {
			const source = `package main
type counter struct{ n int }
func (c *counter) Add(n int) { c.n += n }
func main() {
	var c counter
	var v interface{ Add(int) } = &c
	for i := 0; i < 2; i++ { v.Add(i) }
}`
			pkg, err := frontend.BuildStandaloneModel(map[string][]byte{"main.go": []byte(source)}, nil, model)
			if err == nil {
				_, _ = encodeModule(lower(pkg))
			}
		})
		var mu sync.Mutex
		compile := func(files map[string][]byte) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			// Avoid scanning a large, still growing AST and SSA graph.
			wasmrt.AllowBurst(uint32(current.MemoryLimitPages()))
			pkg, err := linked.Build(files)
			if err != nil {
				return nil, err
			}
			if pkg == nil {
				return e.CompileGuest(files, host)
			}
			return encodeModule(lower(pkg))
		}
		return compile, nil
	}
	return nil, nil
}

var compilerWarmup sync.Once
