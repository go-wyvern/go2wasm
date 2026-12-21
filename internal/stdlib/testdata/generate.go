//go:build ignore

// Regenerate native-Go interoperability fixtures from the repository root:
//
// GOTOOLCHAIN=go1.26.0 go run ./internal/stdlib/testdata/generate.go
package main

import (
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"time"
)

func write(name string, data []byte) {
	if err := os.WriteFile(filepath.Join("internal/stdlib/testdata", name), data, 0644); err != nil {
		panic(err)
	}
}

func main() {
	seed, _ := hex.DecodeString("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
	key := ed25519.NewKeyFromSeed(seed)
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "go2wasm test"},
		DNSNames:              []string{"go2wasm.test"},
		NotBefore:             time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
		NotAfter:              time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, key.Public(), key)
	if err != nil {
		panic(err)
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		panic(err)
	}
	write("tls-cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	write("tls-key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}))

	private := make([]byte, 32)
	private[0], private[31] = 1, 7
	k, err := hpke.DHKEM(ecdh.X25519()).NewPrivateKey(private)
	if err != nil {
		panic(err)
	}
	var fixtures []struct {
		ID              uint16
		Enc, Ciphertext []byte
	}
	for _, aead := range []hpke.AEAD{hpke.AES128GCM(), hpke.AES256GCM(), hpke.ChaCha20Poly1305()} {
		enc, sender, err := hpke.NewSender(k.PublicKey(), hpke.HKDFSHA256(), aead, []byte("go2wasm fixture"))
		if err != nil {
			panic(err)
		}
		ciphertext, err := sender.Seal([]byte("header"), []byte("native Go HPKE fixture"))
		if err != nil {
			panic(err)
		}
		fixtures = append(fixtures, struct {
			ID              uint16
			Enc, Ciphertext []byte
		}{aead.ID(), enc, ciphertext})
	}
	data, err := json.MarshalIndent(fixtures, "", "  ")
	if err != nil {
		panic(err)
	}
	write("hpke.json", append(data, '\n'))
}
