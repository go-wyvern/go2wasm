// Package linker defines the import contract embedded in linked modules.
package linker

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// Bump Version for incompatible runtime layouts, calling conventions,
// or changes to the set of imported runtime helpers.
const (
	Version  = 4
	Host     = "host"
	Guest    = "guest"
	Prefix   = "__go2wasm_"
	Dispatch = Prefix + "dispatch"
	Output   = Prefix + "output"
	Open     = Prefix + "open"
	Close    = Prefix + "close"
)

// Contract is the go2wasm.link custom section. Only hosts carry Go source
// declarations. Guests need only the version and a fingerprint of the ABI.
type Contract struct {
	Version        int    `json:"version"`
	Path           string `json:"path"`
	Kind           string `json:"kind"`
	ID             string `json:"id"`
	API            string `json:"api,omitempty"`
	GroupSize      int    `json:"groupSize,omitempty"`
	ReflectFlags   uint8  `json:"reflectFlags,omitempty"`
	MaxMemoryPages int    `json:"maxMemoryPages,omitempty"`
}

// Zero denotes the original v4 layout. Keep its section and import names
// byte-for-byte stable, including when reading hosts built before this field.
func contractGroupSize() int {
	if runtime.GroupSize == runtime.DefaultGroupSize {
		return 0
	}
	return runtime.GroupSize
}

func NewHost(path, api string) Contract {
	layout := fmt.Sprintf("go2wasm/wasm32/v%d", Version)
	width := contractGroupSize()
	if width != 0 {
		layout += fmt.Sprintf("/group=%d", width)
	}
	id := sha256.Sum256([]byte(layout + "\n" + path + "\n" + api))
	return Contract{Version: Version, Kind: Host, Path: path, ID: fmt.Sprintf("%x", id), API: api, GroupSize: width}
}

// WithMemoryLimit binds the declared memory maximum into the attach symbol.
// A zero value preserves existing v4 modules with a 256 MiB maximum. Apply
// this before WithReflection so both options contribute in a stable order.
func (h Contract) WithMemoryLimit(pages int) Contract {
	if pages != 0 {
		h.MaxMemoryPages = pages
		h.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/memory=%d", h.ID, pages))))
	}
	return h
}

// WithReflection preserves the v4 fingerprint for hosts without reflection.
// Hosts that inspect guest values require corresponding metadata and call
// adapters even when the guest itself never imports reflect.
func (h Contract) WithReflection(flags uint8) Contract {
	if flags != 0 {
		h.ReflectFlags = flags
		h.ID = fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s/reflect=%d", h.ID, flags))))
	}
	return h
}

func (h Contract) Guest() Contract {
	h.Kind = Guest
	if len(h.API) == 0 || h.API[0] != '{' {
		h.API = ""
	}
	return h
}

// Naming an actual Wasm import after the contract also enforces compatibility
// when a browser instantiates both binaries without the Go SDK.
func (c Contract) Symbol(name string) string {
	if name == "attach" {
		return Prefix + name + "_" + c.ID
	}
	return Prefix + name
}

func Read(module []byte, kind string) (Contract, error) {
	raw, err := wasm.ReadContract(module)
	if err != nil {
		return Contract{}, fmt.Errorf("expected %s module: %w", kind, err)
	}
	var c Contract
	if err := json.Unmarshal(raw, &c); err != nil {
		return Contract{}, fmt.Errorf("invalid %s contract: %w", kind, err)
	}
	if c.Kind != kind || c.Version != Version || c.Path == "" || c.ID == "" {
		return Contract{}, fmt.Errorf("expected %s ABI v%d, found %q v%d", kind, Version, c.Kind, c.Version)
	}
	if c.GroupSize != contractGroupSize() {
		return Contract{}, fmt.Errorf("incompatible %s callback group size: rebuild both modules with matching go2wasm_wide settings", kind)
	}
	if c.MaxMemoryPages != 0 && c.MaxMemoryPages != wasm.MaxMemoryPages {
		return Contract{}, fmt.Errorf("unsupported %s memory maximum %d pages", kind, c.MaxMemoryPages)
	}
	if kind == Host && (c.API == "" || c.ID != NewHost(c.Path, c.API).WithMemoryLimit(c.MaxMemoryPages).WithReflection(c.ReflectFlags).ID) {
		return Contract{}, fmt.Errorf("invalid host API fingerprint")
	}
	return c, nil
}
