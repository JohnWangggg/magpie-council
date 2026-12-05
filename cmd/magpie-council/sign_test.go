package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/signing"
	"magpie-council/internal/store"
)

func pinnedSessionFixture(t *testing.T) (dir, id, fingerprint, publicKey string) {
	t.Helper()
	dir = t.TempDir()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID:        "sess-pin",
		Status:    debate.SessionCompleted,
		Topic:     "pin the signing key",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		CreatedAt: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
		Verdict: &debate.Verdict{
			Summary: "only the pinned key may sign this verdict",
			Claims:  []debate.ClaimVerdict{{ID: "C1", Claim: "pin it", Decision: debate.ClaimApprove, OperatorDecision: debate.ClaimApprove}},
		},
	}
	if err := debate.SignSession(sess, key); err != nil {
		t.Fatalf("SignSession: %v", err)
	}
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatalf("NewFSStore: %v", err)
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatalf("Save: %v", err)
	}
	pub := key.Public().(ed25519.PublicKey)
	return dir, sess.ID, signing.Fingerprint(pub), signing.PublicKeyBase64(key)
}

func unsignedSessionFixture(t *testing.T) (dir, id string) {
	t.Helper()
	dir = t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatalf("NewFSStore: %v", err)
	}
	sess := &debate.Session{
		ID:        "sess-unsigned",
		Status:    debate.SessionCompleted,
		Topic:     "no signature yet",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		CreatedAt: time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
		Verdict:   &debate.Verdict{Summary: "unsigned"},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatalf("Save: %v", err)
	}
	return dir, sess.ID
}

func TestVerifyCLIFingerprintPin(t *testing.T) {
	dir, id, fingerprint, _ := pinnedSessionFixture(t)

	if err := runVerifyCLI([]string{"--data-dir", dir, id, "--expect-fingerprint", fingerprint}); err != nil {
		t.Fatalf("correct fingerprint pin rejected: %v", err)
	}
	if err := runVerifyCLI([]string{id, "--data-dir", dir, "--expect-fingerprint", strings.TrimPrefix(fingerprint, "SHA256:")}); err != nil {
		t.Fatalf("prefix-free fingerprint pin rejected: %v", err)
	}

	wrong := "SHA256:0000000000000000"
	if wrong == fingerprint {
		wrong = "SHA256:1111111111111111"
	}
	err := runVerifyCLI([]string{"--data-dir", dir, id, "--expect-fingerprint", wrong})
	if err == nil || !strings.Contains(err.Error(), "fingerprint mismatch") {
		t.Fatalf("wrong fingerprint pin error = %v, want fingerprint mismatch", err)
	}
	if !strings.Contains(err.Error(), fingerprint) || !strings.Contains(err.Error(), wrong) {
		t.Fatalf("mismatch error should name both fingerprints: %v", err)
	}

	err = runVerifyCLI([]string{"--data-dir", dir, id, "--expect-fingerprint", "SHA256:not-a-fingerprint"})
	if err == nil || !strings.Contains(err.Error(), "invalid --expect-fingerprint") {
		t.Fatalf("malformed fingerprint pin error = %v, want invalid --expect-fingerprint", err)
	}

	err = runVerifyCLI([]string{"--data-dir", dir, id, "--expect-fingerprint", ""})
	if err == nil || !strings.Contains(err.Error(), "invalid --expect-fingerprint") {
		t.Fatalf("empty fingerprint pin error = %v, want invalid --expect-fingerprint", err)
	}
}

func TestVerifyCLIPublicKeyPin(t *testing.T) {
	dir, id, _, publicKey := pinnedSessionFixture(t)

	if err := runVerifyCLI([]string{"--data-dir", dir, id, "--expect-public-key", publicKey}); err != nil {
		t.Fatalf("correct public key pin rejected: %v", err)
	}

	otherPub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	err = runVerifyCLI([]string{"--data-dir", dir, id, "--expect-public-key", base64.StdEncoding.EncodeToString(otherPub)})
	if err == nil || !strings.Contains(err.Error(), "public key mismatch") {
		t.Fatalf("wrong public key pin error = %v, want public key mismatch", err)
	}

	err = runVerifyCLI([]string{"--data-dir", dir, id, "--expect-public-key", "not-a-key"})
	if err == nil || !strings.Contains(err.Error(), "invalid --expect-public-key") {
		t.Fatalf("malformed public key pin error = %v, want invalid --expect-public-key", err)
	}
}

func TestVerifyCLIPinRejectsUnsignedSession(t *testing.T) {
	dir, id := unsignedSessionFixture(t)
	err := runVerifyCLI([]string{"--data-dir", dir, id, "--expect-fingerprint", "SHA256:0000000000000000"})
	if err == nil || !strings.Contains(err.Error(), "session is unsigned") {
		t.Fatalf("unsigned pin check error = %v, want session is unsigned", err)
	}
}
