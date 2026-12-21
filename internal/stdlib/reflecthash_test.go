package stdlib_test

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

func TestPortableTypeHash(t *testing.T) {
	var source strings.Builder
	source.WriteString("package probe\nimport hash \"internal/reflecthash\"\nfunc Check() bool {\n")
	for _, n := range []int{0, 3, 55, 56, 63, 64, 65, 1000, 8193} {
		input := make([]byte, n)
		for i := range input {
			input[i] = byte(i*17 + 3)
		}
		fmt.Fprintf(&source, "if hash.Sum256([]byte(%q)) != %#v { return false };\n", input, sha256.Sum256(input))
	}
	source.WriteString("return true }")
	for _, bits := range []int{32, 64} {
		t.Run(fmt.Sprint(bits), func(t *testing.T) {
			e := go2wasm.New()
			e.IntBits = bits
			module, err := e.Compile("hash.go", []byte(source.String()))
			if err != nil {
				t.Fatal(err)
			}
			got, err := e.Call(t.Context(), module, "Check")
			if err != nil || len(got) != 1 || got[0] != 1 {
				t.Fatalf("Check = %v, %v", got, err)
			}
		})
	}
}
