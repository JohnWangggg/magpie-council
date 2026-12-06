package debate

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"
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
