// Package linker defines the import contract embedded in linked modules.
package linker

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"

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
	Version int    `json:"version"`
	Path    string `json:"path"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	API     string `json:"api,omitempty"`
}

func NewHost(path, api string) Contract {
	id := sha256.Sum256([]byte(fmt.Sprintf("go2wasm/wasm32/v%d\n%s\n%s", Version, path, api)))
	return Contract{Version: Version, Kind: Host, Path: path, ID: fmt.Sprintf("%x", id), API: api}
}

func (h Contract) Guest() Contract {
	return Contract{Version: h.Version, Kind: Guest, Path: h.Path, ID: h.ID}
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
	if kind == Host && (c.API == "" || c.ID != NewHost(c.Path, c.API).ID) {
		return Contract{}, fmt.Errorf("invalid host API fingerprint")
	}
	return c, nil
}
