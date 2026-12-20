//go:build ignore

// Package buildcfg describes the pinned Go 1.26.0 js/wasm target.
// Tags come from GOOS=js GOARCH=wasm go list -f '{{context.ToolTags}}' runtime.
package buildcfg

const GOOS = "js"
const GOARCH = "wasm"
const DefaultCGO_ENABLED = "0"

var ToolTags = []string{"goexperiment.dwarf5", "goexperiment.greenteagc", "goexperiment.randomizedheapbase64", "wasm.satconv", "wasm.signext"}
