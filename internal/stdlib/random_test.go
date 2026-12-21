package stdlib_test

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	rand "math/rand/v2"
	"testing"

	"github.com/go-wyvern/go2wasm"
)

func TestCryptoGlobalRandom(t *testing.T) {
	var seed [32]byte
	binary.LittleEndian.PutUint64(seed[:], 42)
	var expected [32]byte
	rand.NewChaCha8(seed).Read(expected[:])
	const template = `package main
import (
    "bytes"
    "crypto/aes"
    "crypto/cipher"
    "crypto/mlkem"
    "crypto/rand"
    "encoding/hex"
    "testing"
    "testing/cryptotest"
)
func check(t *testing.T) {
    if !testing.Testing() { t.Fatal("testing context") }
    cryptotest.SetGlobalRandom(t, 42)
    a := make([]byte, 32)
    rand.Read(a)
    expected, _ := hex.DecodeString(%q)
    if !bytes.Equal(a, expected) { t.Fatal("global reader differs from native ChaCha8") }
    k, err := mlkem.GenerateKey768()
    if err != nil { t.Fatal(err) }
    block, _ := aes.NewCipher(make([]byte, 16))
    aead, err := cipher.NewGCMWithRandomNonce(block)
    if err != nil { t.Fatal(err) }
    nonceCiphertext := aead.Seal(nil,nil,[]byte("message"),nil)
    cryptotest.SetGlobalRandom(t, 42)
    b := make([]byte, 32)
    rand.Read(b)
    other, err := mlkem.GenerateKey768()
    if err != nil || !bytes.Equal(a, b) || !bytes.Equal(k.Bytes(), other.Bytes()) {
        t.Fatal("reset did not cover explicit and implicit crypto randomness")
    }
    if !bytes.Equal(nonceCiphertext,aead.Seal(nil,nil,[]byte("message"),nil)) {
        t.Fatal("reset did not cover implicit GCM nonce randomness")
    }
    cryptotest.SetGlobalRandom(t, 43)
    rand.Read(b)
    if bytes.Equal(a, b) { t.Fatal("different seed") }
}
func main() {
    original := rand.Reader
    if testing.Testing() { panic("testing context leaked") }
    if !testing.RunTests(nil, []testing.InternalTest{{Name:"random", F:check}}) { panic("global randomness test failed") }
    if rand.Reader != original || testing.Testing() { panic("test cleanup did not restore state") }
}
`
	source := []byte(fmt.Sprintf(template, hex.EncodeToString(expected[:])))
	for _, bits := range []int{32, 64} {
		t.Run(map[int]string{32: "int32", 64: "int64"}[bits], func(t *testing.T) {
			e := go2wasm.New()
			e.IntBits = bits
			module, err := e.Compile("main.go", source)
			if err != nil {
				t.Fatal(err)
			}
			if err := e.Run(module); err != nil {
				t.Fatal(err)
			}
		})
	}
}
