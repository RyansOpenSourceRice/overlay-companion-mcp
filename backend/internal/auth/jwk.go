package auth

import (
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"math/big"
)

// jwkToPEM converts common JWK key types to PEM bytes for signature checks.
func jwkToPEM(kty, n, e, crv, x, y string) []byte {
	dec := func(s string) []byte {
		b, _ := base64.RawURLEncoding.DecodeString(s)
		return b
	}
	switch kty {
	case "RSA":
		nb, eb := dec(n), dec(e)
		if len(nb) == 0 || len(eb) == 0 {
			return nil
		}
		eInt := 0
		for _, b := range eb {
			eInt = eInt<<8 + int(b)
		}
		der, err := x509.MarshalPKIXPublicKey(&rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: eInt})
		if err != nil {
			return nil
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	case "EC":
		var curve elliptic.Curve
		switch crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil
		}
		xb, yb := dec(x), dec(y)
		if len(xb) == 0 || len(yb) == 0 {
			return nil
		}
		der, err := x509.MarshalPKIXPublicKey(&ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(xb), Y: new(big.Int).SetBytes(yb)})
		if err != nil {
			return nil
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	case "OKP":
		if crv != "Ed25519" {
			return nil
		}
		xb := dec(x)
		if len(xb) != ed25519.PublicKeySize {
			return nil
		}
		der, err := x509.MarshalPKIXPublicKey(ed25519.PublicKey(xb))
		if err != nil {
			return nil
		}
		return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})
	default:
		return nil
	}
}
