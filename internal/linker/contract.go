// Package linker defines the import contract embedded in linked modules.
package linker

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/go-wyvern/go2wasm/internal/runtime"
	"github.com/go-wyvern/go2wasm/internal/wasm"
)

// Bump Version for incompatible runtime layouts, calling conventions,
// or changes to the set of imported runtime helpers.
const (
	Version               = 4
	Host                  = "host"
	Guest                 = "guest"
	Prefix                = "__go2wasm_"
	Dispatch              = Prefix + "dispatch"
	Output                = Prefix + "output"
	IntBits               = Prefix + "int_bits"
	Open                  = Prefix + "open"
	Close                 = Prefix + "close"
	TypeMetadataKeys      = 1
	TypeMetadataAncestors = 2
)

// Contract is the go2wasm.link custom section. Only hosts carry Go source
// declarations. Guests need only the version and a fingerprint of the ABI.
type Contract struct {
	// A self-hosted compiler may consult the running module's manifest on demand.
	LookupSymbol  func(string) (int, bool)  `json:"-"`
	LookupType    func(string) (Type, bool) `json:"-"`
	LookupSuspend func(string) (bool, bool) `json:"-"`

	Version          int                    `json:"version"`
	Path             string                 `json:"path"`
	Kind             string                 `json:"kind"`
	ID               string                 `json:"id"`
	API              string                 `json:"api,omitempty"`
	Packages         map[string][]byte      `json:"packages,omitempty"`
	Paths            []string               `json:"paths,omitempty"`
	Symbols          []string               `json:"symbols,omitempty"`
	GroupSize        int                    `json:"groupSize,omitempty"`
	ReflectFlags     uint8                  `json:"reflectFlags,omitempty"`
	GoIntBits        int                    `json:"intBits,omitempty"`
	MaxMemoryPages   int                    `json:"maxMemoryPages,omitempty"`
	WallClock        bool                   `json:"wallClock,omitempty"`
	Types            map[string]Type        `json:"types,omitempty"`
	ReflectCalls     map[string]ReflectCall `json:"reflectCalls,omitempty"`
	Suspends         map[string]bool        `json:"suspends,omitempty"`
	TypeMetadata     int                    `json:"typeMetadata,omitempty"`
	RuntimeFunctions []string               `json:"runtimeFunctions,omitempty"`
	SymbolEncoding   int                    `json:"symbolEncoding,omitempty"`
	TablesGZIP       []byte                 `json:"tablesGzip,omitempty"`

	// Roots are the explicit shared imports, before dependency expansion.
	// This host-only preparation hint doesn't affect the linking ABI.
	Roots []string `json:"roots,omitempty"`
}

// Type points into the host's immutable type metadata in shared memory.
type Type struct {
	Info, Descriptor int
	Boxed            bool
	Methods          []int `json:"Methods,omitempty"`
}

// ReflectCall supplies shared table handles for one concrete Wasm signature.
// These handles belong to the host and remain valid when any guest unloads.
type ReflectCall struct {
	Invoke, Adapter int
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

func NewHostPackages(path string, packages map[string][]byte, symbols []string) Contract {
	paths := slices.Sorted(maps.Keys(packages))
	payload, _ := json.Marshal(struct {
		Packages map[string][]byte
		Symbols  []string
	}{packages, symbols})
	layout := fmt.Sprintf("go2wasm/wasm32/v%d/packages/group=%d", Version, contractGroupSize())
	id := sha256.Sum256(append([]byte(layout+"\n"+path+"\n"), payload...))
	return Contract{Version: Version, Kind: Host, Path: path, ID: fmt.Sprintf("%x", id), Packages: packages, Paths: paths, Symbols: symbols, GroupSize: contractGroupSize()}
}

func (h Contract) Guest() Contract {
	return Contract{LookupSymbol: h.LookupSymbol, LookupType: h.LookupType, LookupSuspend: h.LookupSuspend, Version: h.Version, Kind: Guest, Path: h.Path, ID: h.ID, Paths: h.Paths, Symbols: h.Symbols, Types: h.Types, ReflectCalls: h.ReflectCalls, Suspends: h.Suspends, TypeMetadata: h.TypeMetadata, RuntimeFunctions: h.RuntimeFunctions, SymbolEncoding: h.SymbolEncoding, ReflectFlags: h.ReflectFlags, GroupSize: h.GroupSize, GoIntBits: h.GoIntBits, MaxMemoryPages: h.MaxMemoryPages, WallClock: h.WallClock}
}

// WithReflection is the legacy spelling retained for ABI v4 contract readers.
// New code uses the richer type metadata and reflection call capabilities.
func (c Contract) WithReflection(flags uint8) Contract {
	if flags == 0 {
		return c
	}
	id := sha256.Sum256([]byte(fmt.Sprintf("%s\nreflection flags %d", c.ID, flags)))
	c.ID = fmt.Sprintf("%x", id)
	c.ReflectFlags = flags
	return c
}

// WithSymbolEncoding leaves canonical Go names in the public manifest while
// allowing a host and its guests to use compact names in Wasm import sections.
func (c Contract) WithSymbolEncoding(version int) Contract {
	if version == 0 {
		return c
	}
	id := sha256.Sum256([]byte(fmt.Sprintf("%s\nsymbol encoding %d", c.ID, version)))
	c.ID = fmt.Sprintf("%x", id)
	c.SymbolEncoding = version
	return c
}

func (c Contract) WithRuntimeFunctions(names []string) Contract {
	if len(names) == 0 {
		return c
	}
	names = slices.Sorted(slices.Values(names))
	names = slices.Compact(names)
	payload, _ := json.Marshal(names)
	id := sha256.Sum256(append([]byte(c.ID+"\nshared Go runtime functions\n"), payload...))
	c.ID = fmt.Sprintf("%x", id)
	c.RuntimeFunctions = names
	return c
}

// WithMaxMemoryPages keeps the original v4 limit and fingerprint when no
// override is requested. Guests import the exact limit selected by their host.
func (c Contract) WithMaxMemoryPages(pages int) Contract {
	if pages == 0 || pages == wasm.LinkedMemoryPages {
		return c
	}
	id := sha256.Sum256([]byte(fmt.Sprintf("%s\nmaximum memory pages %d", c.ID, pages)))
	c.ID = fmt.Sprintf("%x", id)
	c.MaxMemoryPages = pages
	return c
}

func (c Contract) MemoryLimitPages() int {
	if c.MaxMemoryPages != 0 {
		return c.MaxMemoryPages
	}
	return wasm.LinkedMemoryPages
}

// WithSuspends publishes conservative effects for every callable Go export.
// Absence of a name means unknown, rather than a promise that it cannot wait.
func (c Contract) WithSuspends(effects map[string]bool) Contract {
	if len(effects) == 0 {
		return c
	}
	payload, _ := json.Marshal(effects)
	id := sha256.Sum256(append([]byte(c.ID+"\nfunction suspension effects\n"), payload...))
	c.ID = fmt.Sprintf("%x", id)
	c.Suspends = effects
	return c
}

func (c Contract) WithTypeMetadata(version int) Contract {
	if version == 0 {
		return c
	}
	id := sha256.Sum256([]byte(fmt.Sprintf("%s\ntype metadata %d", c.ID, version)))
	c.ID = fmt.Sprintf("%x", id)
	c.TypeMetadata = version
	return c
}

func (c Contract) WithReflectCalls(calls map[string]ReflectCall) Contract {
	if len(calls) == 0 {
		return c
	}
	payload, _ := json.Marshal(calls)
	id := sha256.Sum256(append([]byte(c.ID+"\nshared reflection calls\n"), payload...))
	c.ID = fmt.Sprintf("%x", id)
	c.ReflectCalls = calls
	return c
}

func (c Contract) WithTypes(types map[string]Type) Contract {
	if len(types) == 0 {
		return c
	}
	payload, _ := json.Marshal(types)
	id := sha256.Sum256(append([]byte(c.ID+"\nshared types\n"), payload...))
	c.ID = fmt.Sprintf("%x", id)
	c.Types = types
	return c
}

func (c Contract) WithIntBits(bits int) Contract {
	if bits != 64 {
		return c
	}
	id := sha256.Sum256([]byte(c.ID + "\nGo int64 pointer32"))
	c.ID = fmt.Sprintf("%x", id)
	c.GoIntBits = 64
	return c
}

// WithWallClock records the optional host clock capability. Existing hosts
// retain exactly the same fingerprint when the option is disabled.
func (c Contract) WithWallClock(enabled bool) Contract {
	if !enabled {
		return c
	}
	id := sha256.Sum256([]byte(c.ID + "\nsystem wall clock"))
	c.ID = fmt.Sprintf("%x", id)
	c.WallClock = true
	return c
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
	if err := c.Check(kind); err != nil {
		return Contract{}, err
	}
	if err := c.expandTables(); err != nil {
		return Contract{}, fmt.Errorf("invalid %s link tables: %w", kind, err)
	}
	if kind == Host {
		if len(c.Packages) != 0 {
			want := NewHostPackages(c.Path, c.Packages, c.Symbols).WithMaxMemoryPages(c.MaxMemoryPages).WithSymbolEncoding(c.SymbolEncoding).WithReflection(c.ReflectFlags).WithIntBits(c.GoIntBits).WithWallClock(c.WallClock).WithTypeMetadata(c.TypeMetadata).WithRuntimeFunctions(c.RuntimeFunctions).WithTypes(c.Types).WithReflectCalls(c.ReflectCalls).WithSuspends(c.Suspends)
			if c.API != "" || c.ID != want.ID || !slices.Equal(c.Paths, want.Paths) {
				return Contract{}, fmt.Errorf("invalid host package fingerprint")
			}
		} else if c.API == "" || c.ID != NewHost(c.Path, c.API).WithMaxMemoryPages(c.MaxMemoryPages).WithSymbolEncoding(c.SymbolEncoding).WithReflection(c.ReflectFlags).WithIntBits(c.GoIntBits).WithWallClock(c.WallClock).WithTypeMetadata(c.TypeMetadata).WithRuntimeFunctions(c.RuntimeFunctions).WithReflectCalls(c.ReflectCalls).ID {
			return Contract{}, fmt.Errorf("invalid host API fingerprint")
		}
	}
	return c, nil
}

// Check validates the ABI settings independently of the saved file fingerprint.
func (c Contract) Check(kind string) error {
	if c.Kind != kind || c.Version != Version || c.Path == "" || c.ID == "" {
		return fmt.Errorf("expected %s ABI v%d, found %q v%d", kind, Version, c.Kind, c.Version)
	}
	for _, path := range c.Roots {
		if _, ok := slices.BinarySearch(c.Paths, path); kind != Host || !ok {
			return fmt.Errorf("invalid shared package root %q", path)
		}
	}
	if c.GroupSize != contractGroupSize() {
		return fmt.Errorf("incompatible %s callback group size: rebuild both modules with matching go2wasm_wide settings", kind)
	}
	if c.GoIntBits != 0 && c.GoIntBits != 64 {
		return fmt.Errorf("invalid Go integer width %d", c.GoIntBits)
	}
	if c.MaxMemoryPages < 0 || c.MaxMemoryPages > wasm.MaxMemoryPages || c.MaxMemoryPages == wasm.LinkedMemoryPages {
		return fmt.Errorf("invalid maximum memory pages %d", c.MaxMemoryPages)
	}
	if c.TypeMetadata < 0 || c.TypeMetadata > TypeMetadataAncestors {
		return fmt.Errorf("unsupported type metadata version %d", c.TypeMetadata)
	}
	if c.SymbolEncoding < 0 || c.SymbolEncoding > 1 {
		return fmt.Errorf("unsupported symbol encoding %d", c.SymbolEncoding)
	}
	runtimeNames := slices.Clone(c.RuntimeFunctions)
	slices.Sort(runtimeNames)
	if !slices.Equal(c.RuntimeFunctions, slices.Compact(runtimeNames)) {
		return fmt.Errorf("invalid shared runtime function list")
	}
	for _, call := range c.ReflectCalls {
		if call.Invoke < 0 || call.Adapter < 0 || call.Invoke >= runtime.TableSize-runtime.GroupSize || call.Adapter >= runtime.TableSize-runtime.GroupSize {
			return fmt.Errorf("invalid host reflection callback handle")
		}
	}
	return nil
}
