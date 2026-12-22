package codegen

import (
	"slices"
	"strconv"

	"github.com/go-wyvern/go2wasm/internal/linker"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// Canonical names determine Go ownership, callback slots, effect summaries and
// type identity. Only the final Wasm names use ordinals from that same sorted
// manifest. '$' cannot collide with an application Go export or runtime name.
func compactSymbols(module *wasm.Module, contract linker.Contract) {
	if contract.SymbolEncoding == 0 {
		return
	}
	nameOf := func(name string) string {
		if name == "" {
			return ""
		}
		if i, ok := slices.BinarySearch(contract.Symbols, name); ok {
			return "$" + strconv.FormatInt(int64(i), 36)
		}
		return ""
	}
	for i := range module.Imports {
		if name := nameOf(module.Imports[i].Export); name != "" {
			if module.ImportFrom != "" {
				module.Imports[i].Export = name
			} else if module.Imports[i].ReExport {
				module.Imports[i].ReExportName = name
			}
		}
	}
	for i := range module.Functions {
		if name := nameOf(module.Functions[i].Export); name != "" {
			module.Functions[i].Export = name
		}
	}
}
