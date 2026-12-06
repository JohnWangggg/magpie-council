package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/report"
)

func adrSession() *debate.Session {
	return &debate.Session{
		ID:        "sess-adr",
		Topic:     "Storage choice",
		Context:   "Single-node CLI.",
		MaxRounds: 2,
		CreatedAt: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC),
		Criteria:  []debate.Criterion{{Name: "Security", Weight: 50}},
		Verdict: &debate.Verdict{
			Summary:         "Use SQLite and keep a migration seam.",
			Scores:          []debate.CriterionScore{{Name: "Security", Score: 8, Rationale: "strong"}},
			Consensus:       []string{"Local-first storage is enough"},
			Recommendations: []string{"Ship SQLite", "Add a migration interface"},
			Claims: []debate.ClaimVerdict{
				{ID: "C1", Claim: "Use SQLite", Decision: debate.ClaimApprove, OperatorDecision: debate.ClaimApprove, OperatorNote: "reviewed"},
				{ID: "C2", Claim: "Drop the cache", Decision: debate.ClaimHold, OperatorNote: "needs review"},
				{ID: "C3", Claim: "Name the table", Decision: debate.ClaimRevise, Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "name it claims", Source: "internal/store/fs.go:120", Verified: true, Round: 2}}},
			},
		},
	}
}

func TestRenderADRStructureAndStatus(t *testing.T) {
	out := report.RenderADR(adrSession(), "en")
	for _, want := range []string{
		"# ADR: Storage choice",
		"**Status**: Partially accepted (1/3)",
		"## Context",
		"Single-node CLI.",
		"## Decision",
		"Use SQLite and keep a migration seam.",
		"1. Ship SQLite",
		"### Rubric",
		"| Security | 50 | 8 | strong |",
		"## Consequences",
		"## Claims and evidence",
		"**Judge recommendation**: adopt",
		"**Operator note**: reviewed",
		"**Operator note**: needs review",
		"## Signature",
		"**Status**: Unsigned",
		"magpie-council verify sess-adr",
		"internal/store/fs.go:120",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ADR missing %q:\n%s", want, out)
		}
	}
	holdAt := strings.Index(out, "### C2 · hold")
	reviseAt := strings.Index(out, "### C3 · revise")
	approveAt := strings.Index(out, "### C1 · adopt")
	if !(holdAt < reviseAt && reviseAt < approveAt) {
		t.Fatalf("claims are not ordered hold → revise → approve:\n%s", out)
	}
}

func TestRenderADRStatusProposedWithoutSignOff(t *testing.T) {
	sess := adrSession()
	for i := range sess.Verdict.Claims {
		sess.Verdict.Claims[i].OperatorDecision = ""
	}
	out := report.RenderADR(sess, "en")
	if !strings.Contains(out, "**Status**: Proposed") {
		t.Fatalf("judge-only approvals must stay proposed:\n%s", out)
	}

	for i := range sess.Verdict.Claims {
		sess.Verdict.Claims[i].OperatorDecision = debate.ClaimApprove
	}
	out = report.RenderADR(sess, "en")
	if !strings.Contains(out, "**Status**: Accepted") {
		t.Fatalf("all operator approvals should be accepted:\n%s", out)
	}
}

func TestRenderADRZh(t *testing.T) {
	out := report.RenderADR(adrSession(), "zh")
	for _, want := range []string{"# ADR: Storage choice", "**状态**: 部分签核 (1/3)", "### 评分标准", "| Security | 50 | 8 | strong |", "## 主张与证据", "裁判建议", "人工备注", "internal/store/fs.go:120"} {
		if !strings.Contains(out, want) {
			t.Errorf("zh ADR missing %q:\n%s", want, out)
		}
	}
}

func TestRenderADRSigned(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := adrSession()
	if err := debate.SignSession(sess, key); err != nil {
		t.Fatal(err)
	}
	out := report.RenderADR(sess, "en")
	for _, want := range []string{"## Signature", "**Status**: Signature valid", "**Fingerprint**: `SHA256:", "magpie-council verify sess-adr", "--expect-fingerprint SHA256:"} {
		if !strings.Contains(out, want) {
			t.Fatalf("signed ADR missing %q:\n%s", want, out)
		}
	}
}

func TestRenderADRApprovalHistory(t *testing.T) {
	sess := adrSession()
	sess.Verdict.Claims[0].Approvals = []debate.ClaimApproval{
		{Operator: "alice", Action: "decide", Decision: debate.ClaimApprove, Note: "looks right", At: time.Date(2026, 12, 5, 12, 30, 0, 0, time.UTC), Source: "cli"},
		{Operator: "bob", Action: "note", Note: "add rollback", At: time.Date(2026, 12, 5, 13, 0, 0, 0, time.UTC), Source: "dashboard"},
	}
	out := report.RenderADR(sess, "en")
	for _, want := range []string{"**Approval history**", "alice · adopt · 2026-12-05 12:30 · unsigned · looks right", "bob · note · 2026-12-05 13:00 · unsigned · add rollback"} {
		if !strings.Contains(out, want) {
			t.Fatalf("ADR missing %q:\n%s", want, out)
		}
	}
}
