package signing

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSaveLoadPrivateKeyRoundTrip(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ed25519.key")
	if err := SavePrivateKey(path, key); err != nil {
		t.Fatalf("SavePrivateKey: %v", err)
	}
	loaded, err := LoadPrivateKey(path)
	if err != nil {
		t.Fatalf("LoadPrivateKey: %v", err)
	}
	if !key.Equal(loaded) {
		t.Fatal("loaded key differs")
	}
	if Fingerprint(key.Public().(ed25519.PublicKey)) == "" {
		t.Fatal("empty fingerprint")
	}
}

func TestLoadRawSeedAndPrivateKey(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	seedPath := filepath.Join(dir, "seed.b64")
	if err := os.WriteFile(seedPath, []byte(base64.StdEncoding.EncodeToString(key.Seed())), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadPrivateKey(seedPath)
	if err != nil || !key.Equal(loaded) {
		t.Fatalf("seed load: %v equal=%v", err, err == nil && key.Equal(loaded))
	}

	hexPath := filepath.Join(dir, "key.hex")
	if err := os.WriteFile(hexPath, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded, err = LoadPrivateKey(hexPath)
	if err != nil || !key.Equal(loaded) {
		t.Fatalf("hex load: %v", err)
	}
}

func TestSignVerifyAndRejectTamper(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte(`{"claim":"signed"}`)
	sig := Sign(key, payload)
	if !Verify(pub, payload, sig) {
		t.Fatal("valid signature rejected")
	}
	if Verify(pub, []byte(`{"claim":"tampered"}`), sig) {
		t.Fatal("tampered payload accepted")
	}
	decodedPub, err := DecodePublicKey(base64.StdEncoding.EncodeToString(pub))
	if err != nil || !decodedPub.Equal(pub) {
		t.Fatalf("decode public key: %v", err)
	}
	decodedSig, err := DecodeSignature(hex.EncodeToString(sig))
	if err != nil || !Verify(pub, payload, decodedSig) {
		t.Fatalf("decode signature: %v", err)
	}
}

func TestParseFingerprint(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	canonical := Fingerprint(pub)
	valid := []struct {
		in   string
		want string
	}{
		{canonical, canonical},
		{"  " + canonical + "  ", canonical},
		{strings.TrimPrefix(canonical, "SHA256:"), canonical},
		{strings.ToUpper(canonical), canonical},
		{"sha256:" + strings.ToUpper(strings.TrimPrefix(canonical, "SHA256:")), canonical},
	}
	for _, tc := range valid {
		got, err := ParseFingerprint(tc.in)
		if err != nil {
			t.Fatalf("ParseFingerprint(%q) error: %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("ParseFingerprint(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	invalid := []struct {
		in      string
		wantErr string
	}{
		{"", "empty"},
		{"not-a-fingerprint", "16 hex characters"},
		{"SHA256:1234", "16 hex characters"},
		{"SHA256:zzzzzzzzzzzzzzzz", "non-hex"},
		{"MD5:0123456789abcdef", "unsupported fingerprint algorithm"},
	}
	for _, tc := range invalid {
		if _, err := ParseFingerprint(tc.in); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("ParseFingerprint(%q) error = %v, want containing %q", tc.in, err, tc.wantErr)
		}
	}
}
