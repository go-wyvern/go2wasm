package main

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/mlkem"
	"crypto/mlkem/mlkemtest"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
)

// Native Go generated the encapsulations for this test-only X25519 key.
//
//go:embed hpke.json
var fixtureJSON []byte

func main() {
	seed, random := make([]byte, 64), make([]byte, 32)
	for i := range seed {
		seed[i] = byte(i)
	}
	for i := range random {
		random[i] = byte(255 - i)
	}
	k768, err := mlkem.NewDecapsulationKey768(seed)
	if err != nil {
		panic(err)
	}
	s768, ct768, err := mlkemtest.Encapsulate768(k768.EncapsulationKey(), random)
	if err != nil {
		panic(err)
	}
	got, err := k768.Decapsulate(ct768)
	if err != nil || !bytes.Equal(got, s768) {
		panic("ML-KEM-768 decapsulation")
	}
	fmt.Printf("ML-KEM-768 %x %x %x\n", sha256.Sum256(k768.EncapsulationKey().Bytes()), sha256.Sum256(ct768), s768)
	ct768[0] ^= 1
	got, err = k768.Decapsulate(ct768)
	if err != nil || bytes.Equal(got, s768) {
		panic("ML-KEM-768 implicit rejection")
	}
	if _, err := k768.Decapsulate(ct768[:len(ct768)-1]); err == nil {
		panic("ML-KEM-768 invalid length accepted")
	}
	k1024, err := mlkem.NewDecapsulationKey1024(seed)
	if err != nil {
		panic(err)
	}
	s1024, ct1024, err := mlkemtest.Encapsulate1024(k1024.EncapsulationKey(), random)
	if err != nil {
		panic(err)
	}
	got, err = k1024.Decapsulate(ct1024)
	if err != nil || !bytes.Equal(got, s1024) {
		panic("ML-KEM-1024 decapsulation")
	}
	fmt.Printf("ML-KEM-1024 %x %x %x\n", sha256.Sum256(k1024.EncapsulationKey().Bytes()), sha256.Sum256(ct1024), s1024)
	ct1024[0] ^= 1
	got, err = k1024.Decapsulate(ct1024)
	if err != nil || bytes.Equal(got, s1024) {
		panic("ML-KEM-1024 implicit rejection")
	}
	if _, err := k1024.Decapsulate(ct1024[:len(ct1024)-1]); err == nil {
		panic("ML-KEM-1024 invalid length accepted")
	}
	var fixtures []struct {
		ID              uint16
		Enc, Ciphertext []byte
	}
	if err := json.Unmarshal(fixtureJSON, &fixtures); err != nil {
		panic(err)
	}
	raw := make([]byte, 32)
	raw[0], raw[31] = 1, 7
	key, err := hpke.DHKEM(ecdh.X25519()).NewPrivateKey(raw)
	if err != nil {
		panic(err)
	}
	for _, fixture := range fixtures {
		aead, err := hpke.NewAEAD(fixture.ID)
		if err != nil {
			panic(err)
		}
		r, err := hpke.NewRecipient(fixture.Enc, key, hpke.HKDFSHA256(), aead, []byte("go2wasm fixture"))
		if err != nil {
			panic(err)
		}
		plain, err := r.Open([]byte("header"), fixture.Ciphertext)
		if err != nil || string(plain) != "native Go HPKE fixture" {
			panic("native HPKE fixture failed")
		}
		enc, sender, err := hpke.NewSender(key.PublicKey(), hpke.HKDFSHA256(), aead, []byte("round trip"))
		if err != nil {
			panic(err)
		}
		recipient, err := hpke.NewRecipient(enc, key, hpke.HKDFSHA256(), aead, []byte("round trip"))
		if err != nil {
			panic(err)
		}
		ciphertext, err := sender.Seal([]byte("aad"), []byte("wasm sender"))
		if err != nil {
			panic(err)
		}
		plain, err = recipient.Open([]byte("aad"), ciphertext)
		if err != nil || string(plain) != "wasm sender" {
			panic("HPKE round trip")
		}
		fmt.Printf("HPKE AEAD %d native fixture and round trip pass\n", fixture.ID)
	}
}
