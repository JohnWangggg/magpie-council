package debate

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/selector"
	"magpie-council/internal/signing"
)

func auditSessionFixture() *Session {
	return &Session{
		ID:        "audit-1",
		Status:    SessionCompleted,
		Topic:     "audit the verdict",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		CreatedAt: time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC),
		Criteria:  []Criterion{{Name: "security", Weight: 60}, {Name: "cost", Weight: 40}},
		// The quotes must exist in the transcript: the auditor re-derives
		// verification instead of trusting the stored Verified flag.
		Rounds: []RoundRecord{
			{Number: 1, Statements: []Statement{
				{SeatLabel: "Participant A", Round: 1, CorePosition: "we should sign it"},
			}},
			{Number: 2, Statements: []Statement{
				{SeatLabel: "Participant B", Round: 2, CorePosition: "then cap it"},
			}},
		},
		Verdict: &Verdict{
			Summary: "use signed sessions",
			Scores: []CriterionScore{
				{Name: "security", Score: 9, Rationale: "signed"},
				{Name: "cost", Score: 7, Rationale: "cheap"},
			},
			Claims: []ClaimVerdict{
				{
					ID: "C1", Claim: "sign approvals", Decision: ClaimApprove,
					OperatorDecision: ClaimApprove,
					Evidence: []ClaimEvidence{
						{SeatLabel: "Participant A", Quote: "sign it", Verified: true, Round: 1},
					},
				},
				{
					ID: "C2", Claim: "cap the budget", Decision: ClaimHold,
					OperatorDecision: ClaimHold,
					Evidence: []ClaimEvidence{
						{SeatLabel: "Participant B", Quote: "cap it", Verified: true, Round: 2},
					},
				},
			},
		},
	}
}

func TestAuditCleanSessionPasses(t *testing.T) {
	sess := auditSessionFixture()
	report := AuditSession(sess, AuditPolicy{RequireSignOff: true, RequireEvidence: true, RequireRubric: true})
	if !report.OK {
		t.Fatalf("unexpected issues: %+v", report.Issues)
	}
	if report.Claims != 2 || report.ClaimsSignedOff != 2 || report.ClaimsWithVerifiedEvidence != 2 {
		t.Fatalf("counts = %+v", report)
	}
	if report.RubricScored != 2 || report.EvidenceRatio() != 1 {
		t.Fatalf("rubric/evidence = %+v ratio=%v", report, report.EvidenceRatio())
	}
}

func TestAuditFlagsUnverifiedEvidence(t *testing.T) {
	sess := auditSessionFixture()
	sess.Verdict.Claims[0].Evidence[0].Verified = false
	report := AuditSession(sess, AuditPolicy{})
	if report.OK {
		t.Fatal("unverified quote should fail the audit")
	}
	if report.EvidenceVerified != 1 || report.EvidenceUnverified != 1 {
		t.Fatalf("evidence counts = %+v", report)
	}
	found := false
	for _, issue := range report.Issues {
		if issue.Code == "evidence_unverified" && issue.ClaimID == "C1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing evidence_unverified issue: %+v", report.Issues)
	}
}

func TestAuditRequireSignOff(t *testing.T) {
	sess := auditSessionFixture()
	sess.Verdict.Claims[1].OperatorDecision = ""
	report := AuditSession(sess, AuditPolicy{RequireSignOff: true})
	if report.OK {
		t.Fatal("unsigned claim should fail when sign-off is required")
	}
	if report.ClaimsSignedOff != 1 {
		t.Fatalf("signed off = %d", report.ClaimsSignedOff)
	}
	// Without the requirement it is not an issue.
	report = AuditSession(sess, AuditPolicy{})
	if !report.OK {
		t.Fatalf("sign-off should be optional by default: %+v", report.Issues)
	}
}

func TestAuditRequireOverrideReason(t *testing.T) {
	sess := auditSessionFixture()
	// Override judge decision (approve -> hold) without recording a reason.
	sess.Verdict.Claims[0].Decision = ClaimApprove
	sess.Verdict.Claims[0].OperatorDecision = ClaimHold
	sess.Verdict.Claims[0].OperatorNote = ""

	// Advisory warning by default.
	advisory := AuditSession(sess, AuditPolicy{})
	var found *AuditIssue
	for i := range advisory.Issues {
		if advisory.Issues[i].Code == "override_missing_reason" {
			found = &advisory.Issues[i]
		}
	}
	if found == nil || found.Severity != AuditWarning {
		t.Fatalf("expected override_missing_reason warning, got %+v", advisory.Issues)
	}

	// Hard error when RequireOverrideReason is enabled, with bilingual remedy.
	gated := AuditSession(sess, AuditPolicy{RequireOverrideReason: true})
	if gated.OK {
		t.Fatal("override without reason should fail when RequireOverrideReason is true")
	}
	if remedies := RemedyList(gated, "en"); len(remedies) == 0 || remedies[0].Code != "override_missing_reason" {
		t.Fatalf("expected override_missing_reason remedy, got %+v", remedies)
	}
	if RemedyFor("override_missing_reason", "zh") == "" {
		t.Fatal("expected Chinese remedy for override_missing_reason")
	}

	// Recording a reason clears the finding.
	sess.Verdict.Claims[0].OperatorNote = "waiting on load test numbers"
	cleared := AuditSession(sess, AuditPolicy{RequireOverrideReason: true})
	for _, iss := range cleared.Issues {
		if iss.Code == "override_missing_reason" {
			t.Fatalf("reason recorded, should not report override_missing_reason: %+v", iss)
		}
	}
	if !cleared.OK {
		t.Fatalf("override with reason should pass: %+v", cleared.Issues)
	}
}

func TestAuditRequireQuorum(t *testing.T) {
	if MinimumQuorum(1) != 1 || MinimumQuorum(2) != 2 || MinimumQuorum(3) != 2 || MinimumQuorum(5) != 3 {
		t.Fatalf("unexpected MinimumQuorum values")
	}
	sess := auditSessionFixture()
	// 3 seats total, but 2 absent in the final round -> 1/3 < quorum(2).
	sess.Seats = []selector.SeatConfig{
		{Label: "Participant A", ModelID: "p/m1"},
		{Label: "Participant B", ModelID: "p/m2"},
		{Label: "Participant C", ModelID: "p/m3"},
	}
	sess.Rounds[0].Statements = []Statement{
		{SeatLabel: "Participant A", CorePosition: "keep SQLite"},
		{SeatLabel: "Participant B", Absent: true, Error: "timeout"},
		{SeatLabel: "Participant C", Absent: true, Error: "timeout"},
	}

	advisory := AuditSession(sess, AuditPolicy{})
	var found *AuditIssue
	for i := range advisory.Issues {
		if advisory.Issues[i].Code == "quorum_not_met" {
			found = &advisory.Issues[i]
		}
	}
	if found == nil || found.Severity != AuditWarning {
		t.Fatalf("expected quorum_not_met warning, got %+v", advisory.Issues)
	}

	gated := AuditSession(sess, AuditPolicy{RequireQuorum: true})
	if gated.OK {
		t.Fatal("quorum failure should fail when RequireQuorum is true")
	}
	hasQuorumRemedy := false
	for _, r := range RemedyList(gated, "en") {
		if r.Code == "quorum_not_met" {
			hasQuorumRemedy = true
		}
	}
	if !hasQuorumRemedy || RemedyFor("quorum_not_met", "zh") == "" {
		t.Fatalf("expected bilingual quorum_not_met remedy, got %+v", RemedyList(gated, "en"))
	}
}

func TestAuditRequireRubric(t *testing.T) {
	sess := auditSessionFixture()
	sess.Verdict.Scores = sess.Verdict.Scores[:1]
	report := AuditSession(sess, AuditPolicy{RequireRubric: true})
	if report.OK {
		t.Fatal("missing criterion score should fail")
	}
	if report.RubricScored != 1 || report.RubricCriteria != 2 {
		t.Fatalf("rubric = %d/%d", report.RubricScored, report.RubricCriteria)
	}
}

func TestAuditSignaturePolicy(t *testing.T) {
	sess := auditSessionFixture()
	report := AuditSession(sess, AuditPolicy{})
	if !report.OK {
		t.Fatalf("unsigned session is only a warning by default: %+v", report.Issues)
	}
	if len(report.Issues) != 1 || report.Issues[0].Severity != AuditWarning {
		t.Fatalf("issues = %+v", report.Issues)
	}

	report = AuditSession(sess, AuditPolicy{RequireSignature: true})
	if report.OK {
		t.Fatal("unsigned session should fail when a signature is required")
	}

	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := SignSession(sess, key); err != nil {
		t.Fatal(err)
	}
	report = AuditSession(sess, AuditPolicy{RequireSignature: true})
	if !report.OK || !report.Signature.Valid {
		t.Fatalf("signed session should pass: %+v", report)
	}

	sess.Verdict.Claims[0].Claim = "tampered"
	report = AuditSession(sess, AuditPolicy{RequireSignature: true})
	if report.OK || report.Signature.Valid {
		t.Fatalf("tampered session passed: %+v", report)
	}
}

func TestAuditStrictEscalatesWarnings(t *testing.T) {
	sess := auditSessionFixture()
	report := AuditSession(sess, AuditPolicy{Strict: true})
	if report.OK {
		t.Fatal("strict mode should fail on the unsigned warning")
	}
}

func TestAuditApprovalSignatures(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := auditSessionFixture()
	approval := ClaimApproval{Operator: "alice", Action: "decide", Decision: ClaimApprove,
		At: time.Date(2026, 12, 6, 1, 30, 0, 0, time.UTC), Source: "cli"}
	if err := SignApproval(sess.ID, sess.Verdict.Claims[0], &approval, key); err != nil {
		t.Fatal(err)
	}
	unsigned := ClaimApproval{Operator: "bob", Action: "note", Note: "looks fine", At: time.Now().UTC()}
	sess.Verdict.Claims[0].Approvals = []ClaimApproval{approval, unsigned}

	report := AuditSession(sess, AuditPolicy{})
	if !report.OK {
		t.Fatalf("mixed approvals should pass by default: %+v", report.Issues)
	}
	if report.Approvals.Total != 2 || report.Approvals.Signed != 1 {
		t.Fatalf("approvals = %+v", report.Approvals)
	}

	report = AuditSession(sess, AuditPolicy{RequireApprovals: true})
	if report.OK {
		t.Fatal("unsigned approval should fail when all approvals must be signed")
	}

	sess.Verdict.Claims[0].Claim = "tampered"
	report = AuditSession(sess, AuditPolicy{})
	if report.OK {
		t.Fatal("tampered claim should invalidate the approval")
	}
}

func TestFormatAuditMarkdown(t *testing.T) {
	sess := auditSessionFixture()
	sess.Verdict.Claims[0].Evidence[0].Verified = false
	report := AuditSession(sess, AuditPolicy{})
	en := FormatAuditMarkdown(report, "en")
	for _, want := range []string{"# Audit report: FAIL", "evidence:", "## Issues", "evidence_unverified"} {
		if !strings.Contains(en, want) {
			t.Fatalf("EN audit missing %q:\n%s", want, en)
		}
	}
	zh := FormatAuditMarkdown(report, "zh")
	for _, want := range []string{"# 审计报告: 不通过", "证据：", "## 问题"} {
		if !strings.Contains(zh, want) {
			t.Fatalf("ZH audit missing %q:\n%s", want, zh)
		}
	}
}

func TestAuditOperatorPinsAndQuorum(t *testing.T) {
	_, aliceKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, bobKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	aliceFingerprint := signing.Fingerprint(aliceKey.Public().(ed25519.PublicKey))
	bobFingerprint := signing.Fingerprint(bobKey.Public().(ed25519.PublicKey))

	sess := auditSessionFixture()
	claim := sess.Verdict.Claims[0]
	alice := ClaimApproval{Operator: "alice", Action: "decide", Decision: ClaimApprove,
		At: time.Now().UTC(), Source: "cli"}
	if err := SignApproval(sess.ID, claim, &alice, aliceKey); err != nil {
		t.Fatal(err)
	}
	sess.Verdict.Claims[0].Approvals = []ClaimApproval{alice}

	report := AuditSession(sess, AuditPolicy{
		OperatorPins:             map[string]string{"alice": aliceFingerprint},
		RequireDistinctOperators: 1,
	})
	if !report.OK || report.PinnedOperators != 1 || report.ApprovalOperators != 1 {
		t.Fatalf("pinned Alice should pass: %+v", report)
	}

	report = AuditSession(sess, AuditPolicy{OperatorPins: map[string]string{"alice": bobFingerprint}})
	if report.OK {
		t.Fatal("wrong operator pin should fail")
	}

	report = AuditSession(sess, AuditPolicy{RequireDistinctOperators: 2})
	if report.OK {
		t.Fatal("one approver should fail a two-operator quorum")
	}

	bob := ClaimApproval{Operator: "bob", Action: "note", Note: "also review",
		At: time.Now().UTC(), Source: "cli"}
	if err := SignApproval(sess.ID, claim, &bob, bobKey); err != nil {
		t.Fatal(err)
	}
	sess.Verdict.Claims[0].Approvals = []ClaimApproval{alice, bob}
	report = AuditSession(sess, AuditPolicy{
		OperatorPins:             map[string]string{"alice": aliceFingerprint, "bob": bobFingerprint},
		RequireDistinctOperators: 2,
	})
	if !report.OK || report.ApprovalOperators != 2 || report.PinnedOperators != 2 {
		t.Fatalf("two pinned approvers should pass: %+v", report)
	}

	// A pinned operator plus an unpinned one is a warning, not an error, unless strict.
	report = AuditSession(sess, AuditPolicy{OperatorPins: map[string]string{"alice": aliceFingerprint}})
	if !report.OK || len(report.Issues) == 0 || report.Issues[0].Code != "operator_unpinned" {
		t.Fatalf("unpinned operator should warn: %+v", report)
	}
	report = AuditSession(sess, AuditPolicy{Strict: true, OperatorPins: map[string]string{"alice": aliceFingerprint}})
	if report.OK {
		t.Fatal("strict mode should fail the unpinned operator warning")
	}
}

func TestAuditEvidenceSources(t *testing.T) {
	sess := auditSessionFixture()
	claim := &sess.Verdict.Claims[0]
	claim.Evidence[0].Source = "internal/store/fs.go:120"
	claim.Evidence[0].SourceVerified = true
	report := AuditSession(sess, AuditPolicy{})
	if !report.OK {
		t.Fatalf("verified source should pass: %+v", report.Issues)
	}

	claim.Evidence[0].SourceVerified = false
	report = AuditSession(sess, AuditPolicy{})
	if report.OK {
		t.Fatal("unresolved file source should fail")
	}
	found := false
	for _, issue := range report.Issues {
		if issue.Code == "source_unverified" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing source_unverified: %+v", report.Issues)
	}

	claim.Evidence[0].Source = "https://example.com/design"
	claim.Evidence[0].SourceVerified = false
	report = AuditSession(sess, AuditPolicy{})
	if !report.OK {
		t.Fatalf("URL citation is a warning by default: %+v", report.Issues)
	}
	found = false
	for _, issue := range report.Issues {
		if issue.Code == "source_url_unverified" && issue.Severity == AuditWarning {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing source_url_unverified warning: %+v", report.Issues)
	}
	report = AuditSession(sess, AuditPolicy{Strict: true})
	if report.OK {
		t.Fatal("strict mode should fail the URL warning")
	}
}

func TestAuditURLSourceChecks(t *testing.T) {
	sess := auditSessionFixture()
	claim := &sess.Verdict.Claims[0]
	claim.Evidence[0].Source = "https://docs.example.com/session"

	// Without an opt-in fetch, a URL citation is only a warning.
	report := AuditSession(sess, AuditPolicy{})
	if !report.OK {
		t.Fatalf("unfetched URL should warn, not fail: %+v", report.Issues)
	}

	// Fetched and matched: no warning, counted.
	quote := claim.Evidence[0].Quote
	okMatch, okFail := URLSourceResolver([]SourceCheckRef{{
		URL: "https://docs.example.com/session", Status: "verified",
		MatchedQuotes: []string{quoteDigest(quote)},
	}})
	report = AuditSession(sess, AuditPolicy{URLSourceMatches: okMatch, URLSourceFailure: okFail})
	if !report.OK || report.URLSourcesChecked != 1 || report.URLSourcesVerified != 1 {
		t.Fatalf("matched URL: %+v", report)
	}

	// Fetched and missed: warning by default, error when required.
	missMatch, missFail := URLSourceResolver([]SourceCheckRef{{
		URL: "https://docs.example.com/session", Status: "quote_missing",
		Detail: "quote not found on the page",
	}})
	report = AuditSession(sess, AuditPolicy{URLSourceMatches: missMatch, URLSourceFailure: missFail})
	found := false
	for _, issue := range report.Issues {
		if issue.Code == "source_url_mismatch" && issue.Severity == AuditWarning {
			found = true
		}
	}
	if !report.OK || !found {
		t.Fatalf("missed URL warning: %+v", report.Issues)
	}
	report = AuditSession(sess, AuditPolicy{
		URLSourceMatches: missMatch, URLSourceFailure: missFail, RequireURLSources: true,
	})
	if report.OK {
		t.Fatal("require-url-sources should fail a missed quote")
	}
}

func TestFormatAuditMarkdownURLSources(t *testing.T) {
	sess := auditSessionFixture()
	sess.Verdict.Claims[0].Evidence[0].Source = "https://example.com/x"
	q := sess.Verdict.Claims[0].Evidence[0].Quote
	match, fail := URLSourceResolver([]SourceCheckRef{{
		URL: "https://example.com/x", Status: "verified", MatchedQuotes: []string{quoteDigest(q)},
	}})
	report := AuditSession(sess, AuditPolicy{URLSourceMatches: match, URLSourceFailure: fail})
	if out := FormatAuditMarkdown(report, "en"); !strings.Contains(out, "URL sources: 1/1") {
		t.Fatalf("missing URL summary:\n%s", out)
	}
	if out := FormatAuditMarkdown(report, "zh"); !strings.Contains(out, "URL 来源：1/1") {
		t.Fatalf("missing URL summary:\n%s", out)
	}
}

func TestAuditURLQuotesDoNotVouchForEachOther(t *testing.T) {
	// A page can contain one real quote and one invented one. The invented claim
	// must not inherit the real claim's result just because they share a URL.
	sess := auditSessionFixture()
	url := "https://docs.example.com/shared"
	realQuote := sess.Verdict.Claims[0].Evidence[0].Quote
	sess.Verdict.Claims[0].Evidence[0].Source = url
	sess.Verdict.Claims[1].Evidence[0].Source = url
	sess.Verdict.Claims[1].Evidence[0].Quote = "a sentence that is not on the page"

	match, failure := URLSourceResolver([]SourceCheckRef{{
		URL: url, Status: "verified", MatchedQuotes: []string{quoteDigest(realQuote)},
	}})
	report := AuditSession(sess, AuditPolicy{
		URLSourceMatches: match, URLSourceFailure: failure, RequireURLSources: true,
	})
	if report.OK {
		t.Fatalf("invented claim inherited the real quote's verdict: %+v", report)
	}
	if report.URLSourcesChecked != 2 || report.URLSourcesVerified != 1 {
		t.Fatalf("checked/verified = %d/%d, want 2/1", report.URLSourcesChecked, report.URLSourcesVerified)
	}
	failedClaim := ""
	for _, issue := range report.Issues {
		if issue.Code == "source_url_mismatch" {
			failedClaim = issue.ClaimID
		}
	}
	if failedClaim != "C2" {
		t.Fatalf("wrong claim failed: %q (issues %+v)", failedClaim, report.Issues)
	}
}

func TestAuditSignaturePinsApplyToEveryCaller(t *testing.T) {
	sess := auditSessionFixture()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := SignSession(sess, key); err != nil {
		t.Fatal(err)
	}

	// Correct pin passes.
	right := signing.Fingerprint(key.Public().(ed25519.PublicKey))
	if report := AuditSession(sess, AuditPolicy{
		SignaturePins: PinPolicy{Fingerprint: right, FingerprintSet: true},
	}); !report.OK {
		t.Fatalf("correct pin should pass: %+v", report.Issues)
	}

	// Wrong pin fails even though the signature itself is valid. This is the case
	// batch audits used to skip entirely.
	report := AuditSession(sess, AuditPolicy{
		SignaturePins: PinPolicy{Fingerprint: "SHA256:0000000000000000", FingerprintSet: true},
	})
	if report.OK || !report.Signature.Valid {
		t.Fatalf("wrong pin should fail while the signature stays valid: %+v", report)
	}
	found := false
	for _, issue := range report.Issues {
		if issue.Code == "signature_pin_mismatch" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing signature_pin_mismatch: %+v", report.Issues)
	}
}

func TestRequireURLSourcesFailsWithoutFetch(t *testing.T) {
	// The dashboard never fetches. If the policy requires URL evidence, an unfetched
	// citation must fail there too, not quietly downgrade to a warning.
	sess := auditSessionFixture()
	sess.Verdict.Claims[0].Evidence[0].Source = "https://docs.example.com/x"

	report := AuditSession(sess, AuditPolicy{})
	if !report.OK {
		t.Fatal("without the requirement an unfetched URL is only a warning")
	}
	report = AuditSession(sess, AuditPolicy{RequireURLSources: true})
	if report.OK {
		t.Fatal("RequireURLSources must fail when the citation was never fetched")
	}
	found := false
	for _, issue := range report.Issues {
		if issue.Code == "source_url_unverified" && issue.Severity == AuditError {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected an error for the unfetched URL: %+v", report.Issues)
	}
}

func TestAuditReDerivesEvidenceFromTranscript(t *testing.T) {
	// A session edited to claim verification it never had must not pass: the
	// auditor re-checks the quote against the transcript instead of trusting the
	// stored Verified flag.
	sess := auditSessionFixture()
	sess.Verdict.Claims[0].Evidence[0].Quote = "an invented quote"
	sess.Verdict.Claims[0].Evidence[0].Verified = true

	report := AuditSession(sess, AuditPolicy{})
	if report.EvidenceVerified != 1 {
		t.Fatalf("only the genuinely supported claim should count: %+v", report)
	}
	found := false
	for _, issue := range report.Issues {
		if issue.Code == "evidence_unverified" && issue.ClaimID == "C1" {
			found = true
		}
	}
	if !found {
		t.Fatalf("a fabricated quote passed the audit: %+v", report.Issues)
	}
}

func TestAuditKeepsTranscriptAsSourceOfTruth(t *testing.T) {
	// The reverse edit: leave the claim alone and rewrite the transcript so the
	// quote is gone. Verification must follow the transcript.
	sess := auditSessionFixture()
	sess.Rounds[0].Statements[0].CorePosition = "we should postpone signing"

	report := AuditSession(sess, AuditPolicy{})
	for _, issue := range report.Issues {
		if issue.Code == "evidence_unverified" && issue.ClaimID == "C1" {
			return
		}
	}
	t.Fatalf("removing the quote from the transcript should unverify it: %+v", report.Issues)
}
