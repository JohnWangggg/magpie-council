package main

import (
	"archive/zip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// readZipEntries returns the entries of a zip in order, allowing duplicates so a
// test can build the hostile archive the reader must reject.
func readZipEntries(t *testing.T, path string) [][2][]byte {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	var out [][2][]byte
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, [2][]byte{[]byte(f.Name), data})
	}
	return out
}

func writeRawZip(t *testing.T, path string, entries [][2][]byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for _, e := range entries {
		w, err := zw.Create(string(e[0]))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(e[1]); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBundlePolicyDigestIsRecorded(t *testing.T) {
	dataDir, out := bundleFixture(t)
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	body := `{"version":"1","require_signature":true,"require_evidence":true}`
	if err := os.WriteFile(policyPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "--policy", policyPath, "bundle-1"}); err != nil {
		t.Fatalf("bundle: %v", err)
	}
	manifest, _, err := readBundle(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(manifest.PolicySHA256) != 64 {
		t.Fatalf("policy digest missing or malformed: %q", manifest.PolicySHA256)
	}
	if err := runBundleVerifyCLI([]string{out}); err != nil {
		t.Fatalf("a bundle with its own digest should verify: %v", err)
	}
}

func TestBundleDetectsEditedPolicy(t *testing.T) {
	dataDir, out := bundleFixture(t)
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policyPath, []byte(`{"version":"1","require_signature":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "--policy", policyPath, "bundle-1"}); err != nil {
		t.Fatal(err)
	}

	// Rewrite manifest.json with a weaker policy but leave policy_sha256 alone. This
	// is exactly what an unsigned bundle's recipient must not fall for.
	entries := readZipEntries(t, out)
	var manifest map[string]any
	for i := range entries {
		if string(entries[i][0]) != "manifest.json" {
			continue
		}
		if err := json.Unmarshal(entries[i][1], &manifest); err != nil {
			t.Fatal(err)
		}
		policy, _ := manifest["policy"].(map[string]any)
		policy["require_signature"] = false
		data, err := json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		entries[i][1] = data
	}
	tampered := filepath.Join(t.TempDir(), "tampered.zip")
	writeRawZip(t, tampered, entries)

	if err := runBundleVerifyCLI([]string{tampered}); err == nil {
		t.Fatal("an edited policy should fail verification even without a manifest signature")
	}
	// And the failure is the digest, not something incidental: recomputing over the
	// edited policy no longer matches the recorded value.
	tamperedManifest, _, err := readBundle(tampered)
	if err != nil {
		t.Fatal(err)
	}
	got, err := policyDigest(*tamperedManifest.Policy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.EqualFold(got, tamperedManifest.PolicySHA256) {
		t.Fatal("the digest still matches an edited policy")
	}
}

func TestBundleExpectPolicyMatchesNormalizedForm(t *testing.T) {
	dataDir, out := bundleFixture(t)
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policyPath, []byte(`{"version":"1","require_signature":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "--policy", policyPath, "bundle-1"}); err != nil {
		t.Fatal(err)
	}
	// Same policy, different key order and an explicit false. The digest covers the
	// normalized struct, so formatting must not matter.
	same := filepath.Join(t.TempDir(), "same.json")
	if err := os.WriteFile(same, []byte(`{"require_signature":true,"version":"1","strict":false}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBundleVerifyCLI([]string{out, "--expect-policy", same}); err != nil {
		t.Fatalf("normalized-equal policy should verify: %v", err)
	}
}

func TestBundleRejectsDuplicateEntry(t *testing.T) {
	dataDir, out := bundleFixture(t)
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "bundle-1"}); err != nil {
		t.Fatal(err)
	}
	entries := readZipEntries(t, out)
	// Two entries with one name let a reader and a verifier hash different bytes.
	entries = append(entries, [2][]byte{[]byte("adr.md"), []byte("# rewritten")})
	dup := filepath.Join(t.TempDir(), "dup.zip")
	writeRawZip(t, dup, entries)
	if _, _, err := readBundle(dup); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("expected a duplicate-entry error, got %v", err)
	}
}

func TestBundleRejectsBackslashTraversal(t *testing.T) {
	evil := filepath.Join(t.TempDir(), "evil.zip")
	writeRawZip(t, evil, [][2][]byte{{[]byte(`..\..\evil.txt`), []byte("x")}})
	if _, _, err := readBundle(evil); err == nil || !strings.Contains(err.Error(), "unsafe") {
		t.Fatalf("expected an unsafe-entry error, got %v", err)
	}
}

func TestBundleRejectsOversizedEntry(t *testing.T) {
	old := bundleLimits
	bundleLimits.Entry = 16
	defer func() { bundleLimits = old }()

	big := filepath.Join(t.TempDir(), "big.zip")
	writeRawZip(t, big, [][2][]byte{
		{[]byte("manifest.json"), []byte("{}")},
		{[]byte("adr.md"), []byte(strings.Repeat("x", 64))},
	})
	if _, _, err := readBundle(big); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("expected an oversize error, got %v", err)
	}
}

func TestBundleRejectsOversizedTotal(t *testing.T) {
	old := bundleLimits
	bundleLimits.Total = 32
	defer func() { bundleLimits = old }()

	big := filepath.Join(t.TempDir(), "total.zip")
	writeRawZip(t, big, [][2][]byte{
		{[]byte("a.md"), []byte(strings.Repeat("a", 20))},
		{[]byte("b.md"), []byte(strings.Repeat("b", 20))},
	})
	if _, _, err := readBundle(big); err == nil || !strings.Contains(err.Error(), "bundle is larger") {
		t.Fatalf("expected a total-size error, got %v", err)
	}
}
