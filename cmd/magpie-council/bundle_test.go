package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
		// The auditor re-checks the quote against the transcript.
		Rounds: []debate.RoundRecord{{Number: 1, Statements: []debate.Statement{
			{SeatLabel: "Participant A", Round: 1, CorePosition: "bundle it"},
		}}},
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

func TestBundleManifestSignature(t *testing.T) {
	dataDir, out := bundleFixture(t)
	keyPath := filepath.Join(dataDir, "bundle.key")
	if err := runKeygenCLI([]string{"--out", keyPath}); err != nil {
		t.Fatal(err)
	}
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "--sign-key", keyPath, "bundle-1"}); err != nil {
		t.Fatalf("bundle: %v", err)
	}
	manifest, files, err := readBundle(out)
	if err != nil {
		t.Fatal(err)
	}
	present, valid, fingerprint, errMsg := verifyManifestSignature(manifest)
	if !present || !valid || fingerprint == "" || errMsg != "" {
		t.Fatalf("manifest signature: present=%v valid=%v fp=%q err=%q", present, valid, fingerprint, errMsg)
	}
	if err := runBundleVerifyCLI([]string{out}); err != nil {
		t.Fatalf("verify signed bundle: %v", err)
	}
	if err := runBundleVerifyCLI([]string{out, "--expect-manifest-fingerprint", fingerprint}); err != nil {
		t.Fatalf("verify with correct manifest pin: %v", err)
	}
	if err := runBundleVerifyCLI([]string{out, "--expect-manifest-fingerprint", "SHA256:0000000000000000"}); err == nil {
		t.Fatal("wrong manifest pin should fail")
	}

	// Rewrite a derived file and its hash: the sealed manifest must notice.
	files["adr.md"] = []byte("# rewritten ADR\n")
	sum := sha256.Sum256(files["adr.md"])
	manifest.Files["adr.md"] = bundleFile{SHA256: hex.EncodeToString(sum[:]), Size: len(files["adr.md"])}
	delete(files, "manifest.json")
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	rewritten := filepath.Join(t.TempDir(), "rewritten.zip")
	if err := writeBundle(rewritten, manifestJSON, files); err != nil {
		t.Fatal(err)
	}
	if err := runBundleVerifyCLI([]string{rewritten}); err == nil {
		t.Fatal("rewriting a derived file with a fresh hash should fail the manifest signature")
	}
}

func TestBundleRequireManifestSignature(t *testing.T) {
	dataDir, out := bundleFixture(t)
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "bundle-1"}); err != nil {
		t.Fatal(err)
	}
	if err := runBundleVerifyCLI([]string{out}); err != nil {
		t.Fatalf("unsigned manifest should verify by default: %v", err)
	}
	if err := runBundleVerifyCLI([]string{out, "--require-manifest-signature"}); err == nil {
		t.Fatal("--require-manifest-signature should fail an unsigned manifest")
	}
}

func TestBundleVerifyJSON(t *testing.T) {
	dataDir, out := bundleFixture(t)
	policyPath := filepath.Join(dataDir, "policy.json")
	if err := os.WriteFile(policyPath, []byte(`{"version":"1","require_signature":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	otherPolicyPath := filepath.Join(dataDir, "other-policy.json")
	if err := os.WriteFile(otherPolicyPath, []byte(`{"version":"1","require_evidence":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "--policy", policyPath, "bundle-1"}); err != nil {
		t.Fatalf("bundle: %v", err)
	}

	for _, tt := range []struct {
		name    string
		args    []string
		problem string
	}{
		{name: "matching_policy", args: []string{"--expect-policy", policyPath}},
		{name: "different_policy", args: []string{"--expect-policy", otherPolicyPath}, problem: "bundle was sealed under a different policy"},
		{name: "required_manifest_signature", args: []string{"--require-manifest-signature"}, problem: "manifest is not signed"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stdoutPath := filepath.Join(t.TempDir(), "stdout.json")
			stdout, err := os.Create(stdoutPath)
			if err != nil {
				t.Fatal(err)
			}
			orig := os.Stdout
			os.Stdout = stdout
			runErr := runBundleVerifyCLI(append([]string{out, "--json"}, tt.args...))
			os.Stdout = orig
			if err := stdout.Close(); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(stdoutPath)
			if err != nil {
				t.Fatal(err)
			}
			var result struct {
				OK        *bool    `json:"ok"`
				SessionID string   `json:"session_id"`
				Problems  []string `json:"problems"`
			}
			if err := json.Unmarshal(raw, &result); err != nil {
				t.Fatalf("decode stdout: %v\n%s", err, raw)
			}
			wantOK := tt.problem == ""
			if result.OK == nil || *result.OK != wantOK || result.SessionID != "bundle-1" {
				t.Fatalf("want ok=%t and session_id=bundle-1, got %s", wantOK, raw)
			}
			if wantOK {
				if len(result.Problems) != 0 || runErr != nil {
					t.Fatalf("verified bundle: problems=%q, error=%v", result.Problems, runErr)
				}
			} else {
				if len(result.Problems) != 1 || result.Problems[0] != tt.problem {
					t.Fatalf("problems = %q, want [%q]", result.Problems, tt.problem)
				}
				if runErr == nil || runErr.Error() != "bundle verification failed" {
					t.Fatalf("error = %v, want bundle verification failed", runErr)
				}
			}
		})
	}
}

func TestBundleRecordsAndChecksPolicy(t *testing.T) {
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
	if manifest.Policy == nil || !manifest.Policy.RequireSignature {
		t.Fatalf("policy not recorded: %+v", manifest.Policy)
	}
	if err := runBundleVerifyCLI([]string{out, "--expect-policy", policyPath}); err != nil {
		t.Fatalf("matching policy should verify: %v", err)
	}

	other := filepath.Join(t.TempDir(), "other.json")
	if err := os.WriteFile(other, []byte(`{"version":"1","require_signature":true,"require_evidence":true,"require_sign_off":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBundleVerifyCLI([]string{out, "--expect-policy", other}); err == nil {
		t.Fatal("a different policy should fail verification")
	}
}

func TestBundleVerifyPolicyMissing(t *testing.T) {
	dataDir, out := bundleFixture(t)
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "bundle-1"}); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policyPath, []byte(`{"version":"1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runBundleVerifyCLI([]string{out, "--expect-policy", policyPath}); err == nil {
		t.Fatal("expecting a policy on a bundle without one should fail")
	}
}

func TestBundleWithPolicyRequiringURLsFetchesThem(t *testing.T) {
	// A policy that requires URL evidence must make the bundle fetch it. Otherwise
	// the sealed audit fails every URL citation just because the caller did not
	// also pass --check-urls.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<p>the storage decision was signed off</p>"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID: "url-policy", Status: debate.SessionCompleted, Topic: "url policy", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "cite the page", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{
					SeatLabel: "Participant A", Quote: "the storage decision was signed off",
					Source: srv.URL, Verified: true, Round: 1,
				}}},
		}},
		Rounds: []debate.RoundRecord{{Number: 1, Statements: []debate.Statement{
			{SeatLabel: "Participant A", Round: 1, CorePosition: "the storage decision was signed off"},
		}}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policyPath, []byte(`{"version":"1","require_url_sources":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "receipt.zip")
	if err := runBundleCLI([]string{"--data-dir", dir, "--out", out,
		"--policy", policyPath, "--allow-private-urls", "url-policy"}); err != nil {
		t.Fatalf("bundle: %v", err)
	}
	manifest, _, err := readBundle(out)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Audit.URLSourcesChecked != 1 || manifest.Audit.URLSourcesVerified != 1 {
		t.Fatalf("policy did not trigger a URL check: checked=%d verified=%d",
			manifest.Audit.URLSourcesChecked, manifest.Audit.URLSourcesVerified)
	}
	if !manifest.Audit.OK {
		t.Fatalf("audit should pass when the quote is on the page: %+v", manifest.Audit.Issues)
	}
}

func TestBundleRefusesRunningSession(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{ID: "still-running", Status: debate.SessionRunning, Topic: "live", Provider: "auto", Mode: "fast", MaxRounds: 1}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "running.zip")
	// A receipt attests a decision; sealing a live debate makes a document that
	// stops being true on the next round.
	if err := runBundleCLI([]string{"--data-dir", dir, "--out", out, "still-running"}); err == nil {
		t.Fatal("bundling a running session should be refused by default")
	}
	if err := runBundleCLI([]string{"--data-dir", dir, "--out", out, "--allow-incomplete", "still-running"}); err != nil {
		t.Fatalf("--allow-incomplete should permit it: %v", err)
	}
}

func TestBundleHonoursPolicyURLHosts(t *testing.T) {
	// A policy that restricts url_hosts must restrict the bundle's fetch too;
	// otherwise the file says one thing and the tool does another.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<p>the storage decision was signed off</p>"))
	}))
	defer srv.Close()

	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID: "host-policy", Status: debate.SessionCompleted, Topic: "hosts", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "cite it", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{
					SeatLabel: "Participant A", Quote: "the storage decision was signed off",
					Source: srv.URL, Verified: true, Round: 1,
				}}},
		}},
		Rounds: []debate.RoundRecord{{Number: 1, Statements: []debate.Statement{
			{SeatLabel: "Participant A", Round: 1, CorePosition: "the storage decision was signed off"},
		}}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	body := `{"version":"1","require_url_sources":true,"url_hosts":["docs.example.com"]}`
	if err := os.WriteFile(policyPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "host.zip")
	if err := runBundleCLI([]string{"--data-dir", dir, "--out", out,
		"--policy", policyPath, "--allow-private-urls", "host-policy"}); err != nil {
		t.Fatalf("bundle: %v", err)
	}
	manifest, _, err := readBundle(out)
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Audit.OK {
		t.Fatal("a host outside the policy allow list should not have been fetched")
	}
	if manifest.Audit.URLSourcesVerified != 0 {
		t.Fatalf("host allow list was ignored: %+v", manifest.Audit)
	}
}

func TestBundleRefusesCancelledSession(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID: "cancelled-1", Status: debate.SessionCancelled, Topic: "stopped", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "cancelled.zip")
	if err := runBundleCLI([]string{"--data-dir", dir, "--out", out, "cancelled-1"}); err == nil {
		t.Fatal("a cancelled debate has no verdict to seal; bundling should be refused")
	}
	if err := runBundleCLI([]string{"--data-dir", dir, "--out", out, "--allow-incomplete", "cancelled-1"}); err != nil {
		t.Fatalf("--allow-incomplete should permit it: %v", err)
	}
}
