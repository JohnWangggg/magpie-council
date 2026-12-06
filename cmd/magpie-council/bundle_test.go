package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"magpie-council/internal/debate"
	"magpie-council/internal/store"
)

func bundleFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID:        "bundle-1",
		Status:    debate.SessionCompleted,
		Topic:     "bundle it",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ship it", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "bundle the receipt", Decision: debate.ClaimApprove,
				OperatorDecision: debate.ClaimApprove,
				Evidence:         []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "bundle it", Verified: true, Round: 1}}},
		}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := debate.SignSession(sess, key); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	return dir, filepath.Join(dir, "receipt.zip")
}

func TestBundleCreateAndVerify(t *testing.T) {
	dataDir, out := bundleFixture(t)
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "bundle-1"}); err != nil {
		t.Fatalf("bundle: %v", err)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatalf("bundle missing: %v", err)
	}
	manifest, files, err := readBundle(out)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Format != bundleFormat || manifest.SessionID != "bundle-1" {
		t.Fatalf("manifest = %+v", manifest)
	}
	if _, ok := files["session.json"]; !ok {
		t.Fatal("missing session.json")
	}
	if _, ok := files["adr.md"]; !ok {
		t.Fatal("missing adr.md")
	}
	if _, ok := files["audit.md"]; !ok {
		t.Fatal("missing audit.md")
	}
	if err := runBundleVerifyCLI([]string{out}); err != nil {
		t.Fatalf("verify: %v", err)
	}
}

func TestBundleVerifyDetectsTamperAndPin(t *testing.T) {
	dataDir, out := bundleFixture(t)
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "bundle-1"}); err != nil {
		t.Fatal(err)
	}
	manifest, files, err := readBundle(out)
	if err != nil {
		t.Fatal(err)
	}
	files["transcript.md"] = append(files["transcript.md"], []byte("\ntampered\n")...)
	delete(files, "manifest.json")
	tampered := filepath.Join(t.TempDir(), "tampered.zip")
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeBundle(tampered, manifestJSON, files); err != nil {
		t.Fatal(err)
	}
	if err := runBundleVerifyCLI([]string{tampered}); err == nil {
		t.Fatal("tampered bundle should fail")
	}
	if err := runBundleVerifyCLI([]string{out, "--expect-fingerprint", "SHA256:0000000000000000"}); err == nil {
		t.Fatal("wrong pin should fail")
	}
}

func TestBundleRequireSignature(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID: "unsigned-bundle", Status: debate.SessionCompleted, Topic: "unsigned",
		Provider: "auto", Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "unsigned", Decision: debate.ClaimHold,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "unsigned", Verified: true, Round: 1}}},
		}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "unsigned.zip")
	if err := runBundleCLI([]string{"--data-dir", dir, "--out", out, "unsigned-bundle"}); err != nil {
		t.Fatal(err)
	}
	if err := runBundleVerifyCLI([]string{out}); err != nil {
		t.Fatalf("unsigned bundle should verify as a bundle: %v", err)
	}
	if err := runBundleVerifyCLI([]string{out, "--require-signature"}); err == nil {
		t.Fatal("unsigned bundle should fail --require-signature")
	}
}
