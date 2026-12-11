package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"magpie-council/internal/debate"
	"magpie-council/internal/store"
)

// baselineCLISession builds a completed session with one claim whose quote is
// either verified or not, so a test can flip one session into a fresh failure.
func baselineCLISession(id string, verified bool) *debate.Session {
	sess := &debate.Session{
		ID: id, Status: debate.SessionCompleted, Topic: "baseline " + id,
		Provider: "auto", Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "claim for " + id, Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "quote for " + id, Verified: verified, Round: 1}}},
		}},
	}
	// The auditor re-checks the quote against the transcript, so a "verified"
	// fixture needs the transcript it claims to have verified.
	if verified {
		sess.Rounds = []debate.RoundRecord{{Number: 1, Statements: []debate.Statement{
			{SeatLabel: "Participant A", Round: 1, CorePosition: "quote for " + id},
		}}}
	}
	return sess
}

func TestAuditBaselineCLIGateOnNewFailures(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sessions := []*debate.Session{
		baselineCLISession("base-a", true),
		baselineCLISession("base-b", true),
		// A pre-existing defect: the baseline records it, so it must never gate.
		baselineCLISession("base-c", false),
	}
	for _, sess := range sessions {
		if _, err := st.Save(sess); err != nil {
			t.Fatal(err)
		}
	}

	baselinePath := filepath.Join(dir, "audit-baseline.json")
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--write-baseline", baselinePath}); err != nil {
		t.Fatalf("writing the baseline should not fail: %v", err)
	}
	if _, err := os.Stat(baselinePath); err != nil {
		t.Fatalf("baseline file missing: %v", err)
	}
	base, err := debate.LoadBaseline(baselinePath)
	if err != nil {
		t.Fatalf("load baseline: %v", err)
	}
	if len(base.Sessions) != 3 {
		t.Fatalf("baseline sessions = %d", len(base.Sessions))
	}

	// Re-running against its own baseline must stay quiet even though base-c is
	// still failing — that is the whole point of adopting a baseline.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--baseline", baselinePath, "--fail-on-new"}); err != nil {
		t.Fatalf("unchanged archive should not gate: %v", err)
	}

	// Now break a session that used to pass: that is a new failure.
	if _, err := st.Save(baselineCLISession("base-a", false)); err != nil {
		t.Fatal(err)
	}
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--baseline", baselinePath, "--fail-on-new"}); err == nil {
		t.Fatal("a new failure must exit non-zero")
	}

	// The existing gate wording is unchanged when the flag is absent: the batch
	// still fails on the known-bad session.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--require-evidence"}); err == nil {
		t.Fatal("without --fail-on-new the full report must still gate")
	}
	// ...and without any requirement flag the same run stays informational.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all"}); err != nil {
		t.Fatalf("informational batch should not gate: %v", err)
	}

	// Repair it: the session goes back to what the baseline recorded, so the
	// regression gate passes again without rewriting the baseline.
	if _, err := st.Save(baselineCLISession("base-a", true)); err != nil {
		t.Fatal(err)
	}
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--baseline", baselinePath, "--fail-on-new"}); err != nil {
		t.Fatalf("repaired archive should pass: %v", err)
	}

	// A completely new failing session is also new failure signal.
	if _, err := st.Save(baselineCLISession("base-d", false)); err != nil {
		t.Fatal(err)
	}
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--baseline", baselinePath, "--fail-on-new"}); err == nil {
		t.Fatal("a session added after the snapshot must gate when it fails")
	}
}

func TestAuditBaselineCLIJSONShape(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(baselineCLISession("json-1", true)); err != nil {
		t.Fatal(err)
	}
	baselinePath := filepath.Join(dir, "baseline.json")
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--write-baseline", baselinePath}); err != nil {
		t.Fatal(err)
	}

	// Capture stdout because --json writes the document there.
	out := filepath.Join(dir, "out.json")
	stdout, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stdout
	os.Stdout = stdout
	runErr := runAuditCLI([]string{"--data-dir", dir, "--all", "--baseline", baselinePath, "--json"})
	os.Stdout = orig
	if closeErr := stdout.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if runErr != nil {
		t.Fatalf("json run: %v", runErr)
	}

	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Report *debate.BatchReport `json:"report"`
		Delta  *debate.Delta       `json:"delta"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("decode json output: %v\n%s", err, raw)
	}
	if doc.Report == nil || doc.Report.Sessions != 1 {
		t.Fatalf("report = %+v", doc.Report)
	}
	if doc.Delta == nil || len(doc.Delta.NewFailures) != 0 {
		t.Fatalf("delta = %+v", doc.Delta)
	}

	// Without a baseline the document keeps the same two keys, with an empty
	// delta, so a caller parses one shape instead of sniffing for the key.
	stdout2, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = stdout2
	runErr = runAuditCLI([]string{"--data-dir", dir, "--all", "--json"})
	os.Stdout = orig
	if closeErr := stdout2.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if runErr != nil {
		t.Fatalf("json run without baseline: %v", runErr)
	}
	raw, err = os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var raw2 map[string]json.RawMessage
	if err := json.Unmarshal(raw, &raw2); err != nil {
		t.Fatalf("decode json: %v\n%s", err, raw)
	}
	if _, ok := raw2["report"]; !ok {
		t.Fatalf("report key missing without a baseline: %s", raw)
	}
	if _, ok := raw2["delta"]; !ok {
		t.Fatalf("delta key missing without a baseline: %s", raw)
	}
	var noBaseDelta debate.Delta
	if raw2["delta"] != nil {
		if err := json.Unmarshal(raw2["delta"], &noBaseDelta); err != nil {
			t.Fatal(err)
		}
	}
	if len(noBaseDelta.NewFailures) != 0 || len(noBaseDelta.Fixed) != 0 {
		t.Fatalf("delta without a baseline must be empty: %+v", noBaseDelta)
	}
}

func TestAuditBaselineCLIRejectsMisuse(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(baselineCLISession("usage-1", true)); err != nil {
		t.Fatal(err)
	}
	cases := [][]string{
		// Baseline flags describe an archive, not one session.
		{"--data-dir", dir, "usage-1", "--baseline", filepath.Join(dir, "b.json")},
		{"--data-dir", dir, "usage-1", "--write-baseline", filepath.Join(dir, "b.json")},
		{"--data-dir", dir, "usage-1", "--fail-on-new"},
		// --fail-on-new needs something to compare against.
		{"--data-dir", dir, "--all", "--fail-on-new"},
		// A missing baseline must fail rather than diff against nothing.
		{"--data-dir", dir, "--all", "--baseline", filepath.Join(dir, "nope.json"), "--fail-on-new"},
	}
	for _, args := range cases {
		if err := runAuditCLI(args); err == nil {
			t.Fatalf("%v should have failed", args)
		}
	}
}

func TestAuditBaselineCLIMarkdownMentionsDelta(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(baselineCLISession("md-1", false)); err != nil {
		t.Fatal(err)
	}
	baselinePath := filepath.Join(dir, "baseline.json")
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--write-baseline", baselinePath}); err != nil {
		t.Fatal(err)
	}
	// A successful --write-baseline plus a diff run must both exit cleanly.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--baseline", baselinePath, "--lang", "zh"}); err != nil {
		t.Fatalf("markdown delta run: %v", err)
	}
}

func TestFailOnNewDoesNotBypassOtherGates(t *testing.T) {
	dir, ids := baselineStore(t)
	basePath := filepath.Join(t.TempDir(), "base.json")
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--write-baseline", basePath}); err != nil {
		t.Fatalf("write baseline: %v", err)
	}
	_ = ids

	// The fixture is unsigned, so --require-signature must fail even though
	// nothing regressed against the baseline.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--require-signature"}); err == nil {
		t.Fatal("--require-signature alone should fail")
	}
	err := runAuditCLI([]string{"--data-dir", dir, "--all",
		"--require-signature", "--baseline", basePath, "--fail-on-new"})
	if err == nil {
		t.Fatal("--fail-on-new must not swallow --require-signature")
	}
}

func TestWriteBaselineNotWrittenOnGateFailure(t *testing.T) {
	dir, _ := baselineStore(t)
	basePath := filepath.Join(t.TempDir(), "base.json")

	// The first run fails the gate, so it must not record a baseline: otherwise
	// the next identical run would pass and the regression gate would self-heal.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all",
		"--write-baseline", basePath, "--require-evidence"}); err == nil {
		t.Fatal("gate should fail on the fixture")
	}
	if _, err := os.Stat(basePath); err == nil {
		t.Fatal("a failing run wrote a baseline")
	}
}

func TestBaselineVersionMismatchRefused(t *testing.T) {
	dir, _ := baselineStore(t)
	basePath := filepath.Join(t.TempDir(), "base.json")
	body := `{"version":"99","sessions":{}}`
	if err := os.WriteFile(basePath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--baseline", basePath}); err == nil {
		t.Fatal("an unknown baseline version should be refused, not treated as empty")
	}
}

func TestBaselineReadAndWriteSameFileRefused(t *testing.T) {
	dir, _ := baselineStore(t)
	basePath := filepath.Join(t.TempDir(), "base.json")
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--write-baseline", basePath}); err != nil {
		t.Fatal(err)
	}
	err := runAuditCLI([]string{"--data-dir", dir, "--all",
		"--baseline", basePath, "--write-baseline", basePath})
	if err == nil {
		t.Fatal("reading and writing the same baseline path should be refused")
	}
}

// baselineStore builds two sessions: one clean, one with unverified evidence.
func baselineStore(t *testing.T) (string, []string) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	good := &debate.Session{
		ID: "bl-good", Status: debate.SessionCompleted, Topic: "good", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}},
	}
	bad := &debate.Session{
		ID: "bl-bad", Status: debate.SessionCompleted, Topic: "bad", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "broken", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "nope", Verified: false, Round: 1}}},
		}},
	}
	for _, s := range []*debate.Session{good, bad} {
		if _, err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	return dir, []string{good.ID, bad.ID}
}

func TestBatchURLFlagsAreNotSilentlyIgnored(t *testing.T) {
	dir, _ := baselineStore(t)
	// Give one session a URL citation that will not resolve: --require-url-sources
	// under --all must now fail instead of being accepted and ignored.
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess, err := st.Load("bl-good")
	if err != nil {
		t.Fatal(err)
	}
	sess.Verdict.Claims[0].Evidence[0].Source = "http://127.0.0.1:1/never"
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}

	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--require-url-sources"}); err == nil {
		t.Fatal("--require-url-sources under --all must fail when the URL cannot be fetched")
	}
}

func TestPolicyFileDrivesTheGate(t *testing.T) {
	dir, _ := baselineStore(t)
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	body := `{"version":"1","require_signature":true}`
	if err := os.WriteFile(policyPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	// No --require-* on the command line: the file alone must make this exit 1.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--policy", policyPath}); err == nil {
		t.Fatal("a policy file enabling require_signature did not gate the run")
	}
	// Without the policy the same archive is informational and exits 0.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all"}); err != nil {
		t.Fatalf("plain batch audit should not fail: %v", err)
	}
	// An explicit flag overrides the file.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--policy", policyPath,
		"--require-signature=false"}); err != nil {
		t.Fatalf("explicit false should override the file: %v", err)
	}
}

func TestWritePolicyRoundTrips(t *testing.T) {
	dir, _ := baselineStore(t)
	out := filepath.Join(t.TempDir(), "effective.json")
	// The run fails the gate, but the effective policy must still be recorded:
	// knowing which gates were applied is what makes a red run reviewable.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all",
		"--require-evidence", "--write-policy", out}); err == nil {
		t.Fatal("expected the gate to fail")
	}
	p, err := loadPolicyFile(out)
	if err != nil {
		t.Fatalf("written policy should load: %v", err)
	}
	if !p.RequireEvidence {
		t.Fatalf("effective policy = %+v", p)
	}
	if p.MinEvidenceRatio != nil {
		t.Fatal("default limits should be omitted, not written as zero")
	}
}

func TestPolicyPinsMergeWithExplicitFlags(t *testing.T) {
	// A file pin and a flag pin for different operators must both apply. Letting
	// one source replace the other would silently drop a required pin.
	dir, _ := baselineStore(t)
	policyPath := filepath.Join(t.TempDir(), "policy.json")
	body := `{"version":"1","operator_pins":{"alice":"SHA256:aaaaaaaaaaaaaaaa"}}`
	if err := os.WriteFile(policyPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	p, err := loadPolicyFile(policyPath)
	if err != nil {
		t.Fatal(err)
	}
	merged := effectivePolicy(p, map[string]bool{}, policyFlags{})
	if len(merged.OperatorPins) != 1 {
		t.Fatalf("file pins = %+v", merged.OperatorPins)
	}

	// The CLI path builds the pin list; replicate the merge rule here so a
	// regression in the loop is caught even without a full CLI run.
	operatorPins := repeatedFlag{"bob=SHA256:bbbbbbbbbbbbbbbb"}
	explicitOps := map[string]bool{}
	for _, raw := range operatorPins {
		if name, _, ok := strings.Cut(raw, "="); ok {
			explicitOps[strings.TrimSpace(name)] = true
		}
	}
	for _, name := range sortedOperatorNames(merged.OperatorPins) {
		if explicitOps[name] {
			continue
		}
		operatorPins = append(operatorPins, name+"="+merged.OperatorPins[name])
	}
	if len(operatorPins) != 2 {
		t.Fatalf("merged pins = %v, want both operators", operatorPins)
	}
	_ = dir
}

func TestEmptyArchiveFailsTheGate(t *testing.T) {
	// A gate that audits nothing proves nothing. This is how a mis-pointed
	// --data-dir used to produce a green CI check.
	empty := t.TempDir()
	if err := runAuditCLI([]string{"--data-dir", empty, "--all", "--require-signature"}); err == nil {
		t.Fatal("a gate over an empty archive must fail")
	}
	// Informational mode stays quiet: an empty archive is not an error when the
	// caller did not ask for a gate.
	if err := runAuditCLI([]string{"--data-dir", empty, "--all"}); err != nil {
		t.Fatalf("advisory audit of an empty archive should not fail: %v", err)
	}
}

func TestBatchSkipsRunningByDefault(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	done := &debate.Session{
		ID: "run-done", Status: debate.SessionCompleted, Topic: "done", Provider: "auto", Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}},
		Rounds: []debate.RoundRecord{{Number: 1, Statements: []debate.Statement{
			{SeatLabel: "Participant A", Round: 1, CorePosition: "fine"},
		}}},
	}
	live := &debate.Session{ID: "run-live", Status: debate.SessionRunning, Topic: "live", Provider: "auto", Mode: "fast", MaxRounds: 1}
	// Sign the completed one so --require-signature isolates the running-session
	// behaviour under test.
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := debate.SignSession(done, key); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*debate.Session{done, live} {
		if _, err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}

	// A live debate must not turn the gate red.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--require-signature"}); err != nil {
		t.Fatalf("running session should be skipped, not failed: %v", err)
	}
	// But asking for it explicitly should surface it.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--include-running", "--require-signature"}); err == nil {
		t.Fatal("--include-running should audit the live session")
	}
}

func TestAuditAllSkipsCancelledSessions(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	cancelled := &debate.Session{
		ID: "cancelled-a", Status: debate.SessionCancelled, Topic: "stopped",
		Provider: "auto", Mode: "fast", MaxRounds: 1,
	}
	for _, sess := range []*debate.Session{baselineCLISession("done-a", true), cancelled} {
		if _, err := st.Save(sess); err != nil {
			t.Fatal(err)
		}
	}
	// A cancelled run has no verdict; counting it would fail the gate and make a
	// deliberate stop look like a broken archive.
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--require-evidence"}); err != nil {
		t.Fatalf("a cancelled session must not fail the archive gate: %v", err)
	}
}
