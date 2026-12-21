package main

import (
	"bytes"
	"crypto"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/fips140"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

func decode(s string) []byte {
	b, e := hex.DecodeString(s)
	if e != nil {
		panic(e)
	}
	return b
}
func main() {
	seed := decode("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
	ed := ed25519.NewKeyFromSeed(seed)
	pub := ed.Public().(ed25519.PublicKey)
	sig := ed25519.Sign(ed, nil)
	if !bytes.Equal(pub, decode("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a")) {
		panic("ed public")
	}
	if !bytes.Equal(sig, decode("e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b")) {
		panic("ed signature")
	}
	if !ed25519.Verify(pub, nil, sig) {
		panic("ed verify")
	}
	sig[0] ^= 1
	if ed25519.Verify(pub, nil, sig) {
		panic("ed invalid")
	}
	for _, c := range []elliptic.Curve{elliptic.P224(), elliptic.P256(), elliptic.P384(), elliptic.P521()} {
		x, y := c.ScalarBaseMult([]byte{1, 2, 3})
		point := elliptic.Marshal(c, x, y)
		xx, yy := elliptic.Unmarshal(c, point)
		if xx.Cmp(x) != 0 || yy.Cmp(y) != 0 {
			panic("elliptic")
		}
		fmt.Printf("elliptic %s %x\n", c.Params().Name, point)
	}
	for _, c := range []ecdh.Curve{ecdh.P256(), ecdh.P384(), ecdh.P521(), ecdh.X25519()} {
		size := 32
		if c == ecdh.P384() {
			size = 48
		}
		if c == ecdh.P521() {
			size = 66
		}
		a := make([]byte, size)
		a[len(a)-1] = 3
		b := make([]byte, size)
		b[len(b)-1] = 7
		ka, e := c.NewPrivateKey(a)
		if e != nil {
			panic(e)
		}
		kb, e := c.NewPrivateKey(b)
		if e != nil {
			panic(e)
		}
		sa, e := ka.ECDH(kb.PublicKey())
		if e != nil {
			panic(e)
		}
		sb, e := kb.ECDH(ka.PublicKey())
		if e != nil || !bytes.Equal(sa, sb) {
			panic("ecdh")
		}
		fmt.Printf("ecdh %v %x %x\n", c, ka.PublicKey().Bytes(), sa)
	}
	for _, c := range []elliptic.Curve{elliptic.P256(), elliptic.P384(), elliptic.P521()} {
		raw := make([]byte, (c.Params().N.BitLen()+7)/8)
		raw[len(raw)-1] = 13
		k, e := ecdsa.ParseRawPrivateKey(c, raw)
		if e != nil {
			panic(e)
		}
		digest := sha256.Sum256([]byte("go2wasm interoperability"))
		sig, e := k.Sign(nil, digest[:], crypto.SHA256)
		if e != nil {
			panic(e)
		}
		if !ecdsa.VerifyASN1(&k.PublicKey, digest[:], sig) {
			panic("ecdsa verify")
		}
		fmt.Printf("ecdsa %s %x\n", c.Params().Name, sig)
	}
	if fips140.Enabled() || fips140.Enforced() || fips140.Version() != "latest" {
		panic("fips")
	}
	fips140.WithoutEnforcement(func() {})
	fmt.Println("crypto pass")
}
