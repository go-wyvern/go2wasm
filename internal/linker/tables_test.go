package linker

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm/internal/wasm"
)

func TestPackedHostTables(t *testing.T) {
	const path = "example.org/p"
	name := strings.Repeat("世界.T", 12000)
	c := NewHostPackages(path, map[string][]byte{path: []byte("package p")}, []string{"f", "g"}).
		WithTypes(map[string]Type{name: {Info: 8, Descriptor: 12, Boxed: true, Methods: []int{1, 2}}}).
		WithSuspends(map[string]bool{"f": true, "g": false})
	c.Roots = []string{path}
	packed, err := c.EncodeHost()
	if err != nil {
		t.Fatal(err)
	}
	plain, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(packed) >= len(plain) || !bytes.Contains(packed, []byte(`"tablesGzip"`)) {
		t.Fatal("expected smaller host with packed lookup tables")
	}
	for _, raw := range [][]byte{plain, packed} {
		got, err := Read(wasm.Encode(wasm.Module{Contract: raw}), Host)
		if err != nil || !reflect.DeepEqual(got, c) {
			t.Fatalf("failed to round trip host contract: %v", err)
		}
	}
	var wire Contract
	if err := json.Unmarshal(packed, &wire); err != nil {
		t.Fatal(err)
	}
	checkInvalid := func(c Contract) {
		t.Helper()
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Read(wasm.Encode(wasm.Module{Contract: raw}), Host); err == nil {
			t.Fatal("accepted invalid packed contract")
		}
	}
	wire.Roots = []string{"example.org/missing"}
	checkInvalid(wire)
	wire.Roots = []string{path}
	wire.Symbols = []string{"duplicate"}
	checkInvalid(wire)
	wire.Symbols = nil
	wire.ID = "wrong"
	checkInvalid(wire)
	wire.ID = c.ID
	wire.TablesGZIP = wire.TablesGZIP[:len(wire.TablesGZIP)-1]
	checkInvalid(wire)
}
