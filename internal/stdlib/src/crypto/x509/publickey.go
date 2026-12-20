//go:build ignore

package x509

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
)

var oidPublicKeyRSA = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 1, 1}

func parsePublicKey(pki *publicKeyInfo) (any, error) {
	if !pki.Algorithm.Algorithm.Equal(oidPublicKeyRSA) {
		return nil, errors.New("x509: unsupported public key algorithm")
	}
	if !bytes.Equal(pki.Algorithm.Parameters.FullBytes, asn1.NullBytes) {
		return nil, errors.New("x509: RSA key missing NULL parameters")
	}
	key, err := ParsePKCS1PublicKey(pki.PublicKey.RightAlign())
	if err != nil {
		return nil, err
	}
	return key, nil
}

func MarshalPKIXPublicKey(pub any) ([]byte, error) {
	key, ok := pub.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("x509: unsupported public key type")
	}
	der := MarshalPKCS1PublicKey(key)
	return asn1.Marshal(publicKeyInfo{
		Algorithm: pkix.AlgorithmIdentifier{Algorithm: oidPublicKeyRSA, Parameters: asn1.NullRawValue},
		PublicKey: asn1.BitString{Bytes: der, BitLength: len(der) * 8},
	})
}
