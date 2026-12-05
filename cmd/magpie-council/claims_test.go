package main

import (
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
)

func TestOrderedClaimsHoldReviseApproveStable(t *testing.T) {
	claims := []debate.ClaimVerdict{
		{Claim: "approved first", Decision: debate.ClaimApprove},
		{Claim: "held", Decision: debate.ClaimHold, ID: "H1"},
		{Claim: "revised", Decision: debate.ClaimRevise},
		{Claim: "approved second", Decision: debate.ClaimApprove, ID: "A2"},
	}
	got := orderedClaims(claims)
	wantClaims := []string{"held", "revised", "approved first", "approved second"}
	if len(got) != len(wantClaims) {
		t.Fatalf("orderedClaims returned %d entries, want %d", len(got), len(wantClaims))
	}
	for i, want := range wantClaims {
		if got[i].Claim.Claim != want {
			t.Fatalf("entry %d = %q, want %q", i, got[i].Claim.Claim, want)
		}
	}
	wantIDs := []string{"H1", "C3", "C1", "A2"}
	for i, want := range wantIDs {
		if id := claimDisplayID(got[i].Claim, got[i].Index); id != want {
			t.Fatalf("entry %d id = %q, want %q", i, id, want)
		}
	}
}

func TestClaimDecisionStatusNormalization(t *testing.T) {
	cases := []struct {
		decision debate.ClaimDecision
		want     debate.ClaimDecision
		rank     int
	}{
		{debate.ClaimHold, debate.ClaimHold, 0},
		{debate.ClaimRevise, debate.ClaimRevise, 1},
		{debate.ClaimApprove, debate.ClaimApprove, 2},
		{debate.ClaimDecision("unknown"), debate.ClaimHold, 0},
		{debate.ClaimDecision(""), debate.ClaimHold, 0},
	}
	for _, tc := range cases {
		if got := claimDisplayDecision(tc.decision); got != tc.want {
			t.Errorf("claimDisplayDecision(%q) = %q, want %q", tc.decision, got, tc.want)
		}
		if got := claimDecisionRank(tc.decision); got != tc.rank {
			t.Errorf("claimDecisionRank(%q) = %d, want %d", tc.decision, got, tc.rank)
		}
	}

	hold, revise, approve := claimCounts([]debate.ClaimVerdict{
		{Decision: debate.ClaimApprove},
		{Decision: debate.ClaimRevise},
		{Decision: "unknown"},
		{Decision: debate.ClaimHold},
	})
	if hold != 2 || revise != 1 || approve != 1 {
		t.Fatalf("claimCounts = hold %d, revise %d, approve %d; want 2, 1, 1", hold, revise, approve)
	}
}

func TestFormatClaimsMarkdownEmpty(t *testing.T) {
	if got := formatClaimsMarkdown(nil, "en"); got != "" {
		t.Fatalf("nil session rendered %q, want empty", got)
	}
	sess := &debate.Session{ID: "s1", Topic: "topic"}
	if got := formatClaimsMarkdown(sess, "en"); got != "" {
		t.Fatalf("session without verdict rendered %q, want empty", got)
	}
	sess.Verdict = &debate.Verdict{}
	if got := formatClaimsMarkdown(sess, "en"); got != "" {
		t.Fatalf("session without claims rendered %q, want empty", got)
	}
}

func TestFormatClaimsMarkdownOrderAndEvidence(t *testing.T) {
	sess := &debate.Session{
		ID:     "sess-1",
		Title:  "Storage pick",
		Status: "completed",
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "A1", Claim: "Use SQLite", Decision: debate.ClaimApprove},
			{
				Claim:            "Keep the old cache?",
				Decision:         debate.ClaimHold,
				OperatorQuestion: "Is the cache still needed?",
				Evidence: []debate.ClaimEvidence{
					{SeatLabel: "Alpha", Quote: "cache is stale", Verified: true, Round: 2},
					{SeatLabel: "Beta", Quote: "unmatched words", Verified: false},
				},
			},
			{
				Claim:            "Name the table",
				Decision:         debate.ClaimRevise,
				ProposedCopy:     "claims_ledger",
				OperatorQuestion: "should be cleared for revise",
			},
		}},
	}
	out := formatClaimsMarkdown(sess, "en")

	checks := []string{
		"# Storage pick",
		"- Session: `sess-1`",
		"- Claims: 3 (hold 1 · revise 1 · approve 1)",
		"## C2 · hold",
		"## C3 · revise",
		"## A1 · approve",
		"**Proposed copy:** claims_ledger",
		"**Operator question:** Is the cache still needed?",
		"- [ok] Alpha r2: cache is stale",
		"- [MISS] Beta r?: unmatched words",
	}
	for _, want := range checks {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "should be cleared for revise") {
		t.Errorf("revise claim should not show an operator question:\n%s", out)
	}
	holdAt := strings.Index(out, "## C2 · hold")
	reviseAt := strings.Index(out, "## C3 · revise")
	approveAt := strings.Index(out, "## A1 · approve")
	if !(holdAt < reviseAt && reviseAt < approveAt) {
		t.Fatalf("claims not ordered hold → revise → approve:\n%s", out)
	}
}

func TestClaimsSessionTitleFallback(t *testing.T) {
	if got := claimsSessionTitle(&debate.Session{ID: "s1", Title: "  Explicit  "}); got != "Explicit" {
		t.Fatalf("title = %q, want Explicit", got)
	}
	if got := claimsSessionTitle(&debate.Session{ID: "s1", Topic: "First line\nsecond line"}); got != "First line" {
		t.Fatalf("topic fallback = %q, want First line", got)
	}
	if got := claimsSessionTitle(&debate.Session{ID: "s1"}); got != "s1" {
		t.Fatalf("id fallback = %q, want s1", got)
	}
}

func TestClaimEvidenceLineMissingRound(t *testing.T) {
	if got := claimEvidenceLine(debate.ClaimEvidence{SeatLabel: "A"}); got != "[MISS] A r?: " {
		t.Fatalf("unverified line = %q", got)
	}
	if got := claimEvidenceLine(debate.ClaimEvidence{SeatLabel: "A", Quote: "q", Verified: true, Round: 3}); got != "[ok] A r3: q" {
		t.Fatalf("verified line = %q", got)
	}
	if got := claimEvidenceLine(debate.ClaimEvidence{SeatLabel: "A", Quote: "q", Source: "internal/server.go:120"}); got != "[MISS] A r?: q · internal/server.go:120 ?" {
		t.Fatalf("source line = %q", got)
	}
}

func TestFormatClaimsMarkdownOperatorOverride(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	sess := &debate.Session{
		ID: "sess-op",
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{
				ID:                "C1",
				Claim:             "Ship the migration",
				Decision:          debate.ClaimHold,
				OperatorQuestion:  "judge wanted a human call",
				OperatorDecision:  debate.ClaimApprove,
				OperatorNote:      "manual review passed",
				OperatorDecidedAt: &now,
			},
		}},
	}
	out := formatClaimsMarkdown(sess, "en")
	checks := []string{
		"- Claims: 1 (hold 0 · revise 0 · approve 1)",
		"## C1 · approve · operator",
		"**Judge recommendation:** hold",
		"**Operator note:** manual review passed",
	}
	for _, want := range checks {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Operator question") {
		t.Errorf("operator override should not keep the hold question:\n%s", out)
	}
}

func TestFormatClaimsMarkdownZhOperatorLabels(t *testing.T) {
	sess := &debate.Session{
		ID: "sess-zh",
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "上线迁移", Decision: debate.ClaimHold, OperatorDecision: debate.ClaimRevise, OperatorNote: "需补充回滚方案"},
		}},
	}
	out := formatClaimsMarkdown(sess, "zh")
	for _, want := range []string{"## C1 · 改写 · 人工", "**裁判建议:** 待定", "**人工备注:** 需补充回滚方案"} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}
}
