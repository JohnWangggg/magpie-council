// Package signing provides Ed25519 key handling for verdict signatures.
package signing

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
)

// LoadPrivateKey reads an Ed25519 private key from a PKCS#8 PEM file, or from
// a raw base64/hex 32-byte seed / 64-byte private key. This keeps keygen
// interoperable with openssl while allowing a one-line seed for local use.
func LoadPrivateKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(strings.TrimSpace(path))
	if err != nil {
		return nil, fmt.Errorf("read signing key: %w", err)
	}
	if key, err := parsePEM(raw); err != nil {
		return nil, err
	} else if key != nil {
		return key, nil
	}
	text := strings.TrimSpace(string(raw))
	if text == "" {
		return nil, errors.New("signing key file is empty")
	}
	if key, err := decodeRaw(text); err == nil {
		return key, nil
	}
	return nil, errors.New("signing key must be PKCS#8 PEM, base64, or hex (32-byte seed or 64-byte private key)")
}

func parsePEM(raw []byte) (ed25519.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse PKCS#8 signing key: %w", err)
	}
	key, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, errors.New("signing key is not an Ed25519 private key")
	}
	return key, nil
}

func decodeRaw(text string) (ed25519.PrivateKey, error) {
	cleaned := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, text)
	var raw []byte
	if b, err := base64.StdEncoding.DecodeString(cleaned); err == nil && (len(b) == ed25519.SeedSize || len(b) == ed25519.PrivateKeySize) {
		raw = b
	} else if b, err := hex.DecodeString(cleaned); err == nil && (len(b) == ed25519.SeedSize || len(b) == ed25519.PrivateKeySize) {
		raw = b
	} else {
		return nil, errors.New("not base64 or hex")
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("raw signing key is %d bytes; want 32-byte seed or 64-byte key", len(raw))
	}
}

// SavePrivateKey writes a PKCS#8 PEM key with 0600 permissions.
func SavePrivateKey(path string, key ed25519.PrivateKey) error {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fmt.Errorf("marshal signing key: %w", err)
	}
	block := &pem.Block{Type: "PRIVATE KEY", Bytes: der}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		return fmt.Errorf("write signing key: %w", err)
	}
	return nil
}

// PublicKeyBase64 returns the raw 32-byte public key in standard base64.
func PublicKeyBase64(key ed25519.PrivateKey) string {
	return base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
}

// Fingerprint is a short stable identifier for a public key.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return "SHA256:" + hex.EncodeToString(sum[:8])
}

// Sign returns a detached Ed25519 signature.
func Sign(key ed25519.PrivateKey, payload []byte) []byte {
	return ed25519.Sign(key, payload)
}

// Verify checks a detached Ed25519 signature.
func Verify(pub ed25519.PublicKey, payload, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, payload, sig)
}

// DecodePublicKey accepts standard base64 or hex.
func DecodePublicKey(text string) (ed25519.PublicKey, error) {
	cleaned := strings.TrimSpace(text)
	if b, err := base64.StdEncoding.DecodeString(cleaned); err == nil && len(b) == ed25519.PublicKeySize {
		return ed25519.PublicKey(b), nil
	}
	if b, err := hex.DecodeString(cleaned); err == nil && len(b) == ed25519.PublicKeySize {
		return ed25519.PublicKey(b), nil
	}
	return nil, errors.New("public key must be 32-byte base64 or hex")
}

// DecodeSignature accepts standard base64 or hex.
func DecodeSignature(text string) ([]byte, error) {
	cleaned := strings.TrimSpace(text)
	if b, err := base64.StdEncoding.DecodeString(cleaned); err == nil && len(b) == ed25519.SignatureSize {
		return b, nil
	}
	if b, err := hex.DecodeString(cleaned); err == nil && len(b) == ed25519.SignatureSize {
		return b, nil
	}
	return nil, errors.New("signature must be 64-byte base64 or hex")
}
