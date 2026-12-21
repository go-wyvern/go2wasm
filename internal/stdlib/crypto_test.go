package stdlib_test

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/go-wyvern/go2wasm"
	"github.com/go-wyvern/go2wasm/compiler"
)

func TestPortablePublicKeyInterop(t *testing.T) {
	runPortableNativeFixture(t, "crypto.go")
}

func TestPortableTLSHandshake(t *testing.T) {
	runPortableNativeFixture(t, "tls.go", "tls-cert.pem", "tls-key.pem")
}

func TestPortableMLKEMInterop(t *testing.T) {
	runPortableNativeFixture(t, "mlkem.go", "hpke.json")
}

func TestPortableCGIFastCGISMTP(t *testing.T) {
	runPortableNativeFixture(t, "protocols.go")
}

func runPortableNativeFixture(t *testing.T, name string, assets ...string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Use native Go as an independent reference for all curve encodings,
	// shared secrets and deterministic signatures. The program also checks
	// the RFC 8032 Ed25519 known-answer vector and rejects a mutated signature.
	cmd := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "run", path)
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=local", "GOWORK=off")
	want, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("native reference: %v\n%s", err, want)
	}
	files := map[string][]byte{name: source}
	for _, asset := range assets {
		data, err := os.ReadFile(filepath.Join("testdata", asset))
		if err != nil {
			t.Fatal(err)
		}
		files[compiler.EmbedPrefix+asset] = data
	}
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := go2wasm.New()
			e.IntBits = bits
			var got bytes.Buffer
			e.Output = &got
			module, err := e.CompileFiles(files)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Run(module); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got.Bytes(), want) {
				t.Fatalf("native and Wasm results differ\nnative:\n%s\nWasm:\n%s", want, &got)
			}
		})
	}
}
