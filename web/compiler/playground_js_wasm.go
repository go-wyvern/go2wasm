package main

import (
	"encoding/json"
	"fmt"
	"go/token"
	"go/types"

	"github.com/go-wyvern/go2wasm/compiler"
	"github.com/go-wyvern/go2wasm/internal/abi"
	"github.com/go-wyvern/go2wasm/internal/codegen"
	"github.com/go-wyvern/go2wasm/internal/frontend"
	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// Wasm exposes both Go string references and ordinary integers as i32.
// Keep the string positions with the editor's module so it can also be
// downloaded and reopened without the Go files or another compilation.
func compilePlayground(engine *compiler.Engine, files map[string][]byte) ([]byte, error) {
	pkg, err := frontend.BuildStandalone(files, engine.Packages)
	if err != nil {
		return nil, err
	}
	mod, err := codegen.LowerModel(pkg, nil, linker.Contract{}, false, abi.Model{}, engine.WallClock)
	if err != nil {
		return nil, err
	}
	const allocator = linker.Prefix + "alloc"
	needsAlloc, hasAlloc := false, false
	type signature struct {
		Params  []int `json:"params,omitempty"`
		Results []int `json:"results,omitempty"`
	}
	signatures := make(map[string]signature)
	for _, fn := range mod.Functions {
		if fn.Export == allocator {
			hasAlloc = true
		}
		if !token.IsExported(fn.Export) {
			continue
		}
		f := pkg.Func(fn.Export)
		if f == nil {
			continue
		}
		s := signature{stringIndices(f.Signature.Params()), stringIndices(f.Signature.Results())}
		if len(s.Params)+len(s.Results) != 0 {
			signatures[fn.Export] = s
			needsAlloc = needsAlloc || len(s.Params) != 0
		}
	}
	if len(signatures) == 0 {
		return wasm.Encode(mod), nil
	}
	// Table-free modules keep the runtime allocator private. Give the
	// editor a Go-allocated buffer without relying on runtime indices.
	if needsAlloc && !hasAlloc {
		name := "PlaygroundBuffer"
		for pkg.Members[name] != nil || files[name+".go"] != nil {
			name += "_"
		}
		files[name+".go"] = fmt.Appendf(nil, "package %s\nfunc %s(n int) *byte { return &make([]byte, n)[0] }", pkg.Pkg.Name(), name)
		pkg, err = frontend.BuildStandalone(files, engine.Packages)
		if err != nil {
			return nil, err
		}
		mod, err = codegen.LowerModel(pkg, nil, linker.Contract{}, false, abi.Model{}, engine.WallClock)
		if err != nil {
			return nil, err
		}
		for i := range mod.Functions {
			if mod.Functions[i].Export == name {
				mod.Functions[i].Export = allocator
				break
			}
		}
	}
	data := wasm.Encode(mod)
	payload, err := json.Marshal(signatures)
	if err != nil {
		return nil, err
	}
	const name = "go2wasm.playground"
	var section wasm.Buf
	section.Index(len(name))
	section = append(section, name...)
	section = append(section, payload...)
	out := wasm.Buf(data)
	out.Op(0) // custom section
	out.Index(len(section))
	return append(out, section...), nil
}

func stringIndices(tuple *types.Tuple) (indices []int) {
	for i := range tuple.Len() {
		if tuple.At(i).Type().Underlying() == types.Typ[types.String] {
			indices = append(indices, i)
		}
	}
	return indices
}
