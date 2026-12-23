// Command compiler translates one Web Worker request into a Wasm module.
// The worker awaits go.run and can transfer the result after this main exits.
package main

import (
	"fmt"
	"syscall/js"

	"github.com/go-wyvern/go2wasm/compiler"
)

func main() {
	js.Global().Set("go2wasmResult", result(js.Global().Get("go2wasmRequest")))
}

// Keep failures on the same response path as source diagnostics. Panics
// raised inside the SDK must not leave a pending request in the caller.
func result(request js.Value) (response map[string]any) {
	defer func() {
		if err := recover(); err != nil {
			response = map[string]any{"error": fmt.Sprintf("compiler panic: %v", err)}
		}
	}()
	wasm, err := compile(request)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	data := js.Global().Get("Uint8Array").New(len(wasm))
	js.CopyBytesToJS(data, wasm)
	return map[string]any{"wasm": data}
}

func compile(request js.Value) ([]byte, error) {
	if !isRecord(request) {
		return nil, fmt.Errorf("expected a compiler request object")
	}
	files, err := sources(request.Get("files"))
	if err != nil {
		return nil, fmt.Errorf("files: %w", err)
	}
	compiler := compiler.New()
	if option := request.Get("wallClock"); !option.IsUndefined() {
		if option.Type() != js.TypeBoolean {
			return nil, fmt.Errorf("wallClock must be a boolean")
		}
		compiler.WallClock = option.Bool()
	}
	if packages := request.Get("packages"); !packages.IsUndefined() {
		if !isRecord(packages) {
			return nil, fmt.Errorf("packages must map import paths to source files")
		}
		keys := js.Global().Get("Object").Call("keys", packages)
		compiler.Packages = make(map[string]map[string][]byte, keys.Length())
		for i := range keys.Length() {
			path := keys.Index(i).String()
			if path == "" {
				return nil, fmt.Errorf("empty package import path")
			}
			dep, err := sources(packages.Get(path))
			if err != nil {
				return nil, fmt.Errorf("package %q: %w", path, err)
			}
			compiler.Packages[path] = dep
		}
	}

	host := request.Get("host")
	mode := "standalone"
	if !host.IsUndefined() {
		mode = "guest"
	}
	if value := request.Get("mode"); !value.IsUndefined() {
		if value.Type() != js.TypeString {
			return nil, fmt.Errorf("mode must be a string")
		}
		mode = value.String()
	}
	if !host.IsUndefined() && mode != "guest" {
		return nil, fmt.Errorf("host bytes require guest mode")
	}
	if path := request.Get("hostPath"); !path.IsUndefined() {
		if mode != "host" || path.Type() != js.TypeString {
			return nil, fmt.Errorf("hostPath must be a string in host mode")
		}
		compiler.HostPath = path.String()
	}

	switch mode {
	case "playground":
		return compilePlayground(compiler, files)
	case "standalone":
		return compiler.CompileFiles(files)
	case "host":
		return compiler.CompileHost(files)
	case "guest":
		if !host.InstanceOf(js.Global().Get("Uint8Array")) {
			return nil, fmt.Errorf("guest mode requires host bytes as a Uint8Array")
		}
		data := make([]byte, host.Length())
		js.CopyBytesToGo(data, host)
		return compiler.CompileGuest(files, data)
	default:
		return nil, fmt.Errorf("unknown compilation mode %q", mode)
	}
}

func isRecord(value js.Value) bool {
	if value.Type() != js.TypeObject {
		return false
	}
	object := js.Global().Get("Object")
	proto := object.Call("getPrototypeOf", value)
	return proto.IsNull() || proto.Equal(object.Get("prototype"))
}

func sources(value js.Value) (map[string][]byte, error) {
	if !isRecord(value) {
		return nil, fmt.Errorf("expected a map of filenames to Go source strings")
	}
	keys := js.Global().Get("Object").Call("keys", value)
	files := make(map[string][]byte, keys.Length())
	for i := range keys.Length() {
		name := keys.Index(i).String()
		if name == "" {
			return nil, fmt.Errorf("empty source filename")
		}
		src := value.Get(name)
		if src.Type() != js.TypeString {
			return nil, fmt.Errorf("%s: expected a Go source string", name)
		}
		files[name] = []byte(src.String())
	}
	return files, nil
}
