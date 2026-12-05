package main

import (
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
)

func diffSession(id string, day int, claims []debate.ClaimVerdict, consensus, recs []string) *debate.Session {
	return &debate.Session{
		ID:        id,
		CreatedAt: time.Date(2026, 12, day, 12, 0, 0, 0, time.UTC),
		Verdict: &debate.Verdict{
			JudgeModel:      "judge-1",
			Summary:         "summary",
			Consensus:       consensus,
			Recommendations: recs,
			Claims:          claims,
		},
	}
}

func TestRenderDiffClaimsAndLists(t *testing.T) {
	from := diffSession("old", 1, []debate.ClaimVerdict{
		{ID: "C1", Claim: "Ship SQLite", Decision: debate.ClaimApprove},
		{ID: "C2", Claim: "Drop the cache", Decision: debate.ClaimHold},
	}, []string{"Local first"}, []string{"Ship it"})
	to := diffSession("new", 5, []debate.ClaimVerdict{
		{ID: "C1", Claim: "Ship SQLite", Decision: debate.ClaimHold},
		{ID: "C2", Claim: "Add a migration seam", Decision: debate.ClaimApprove, Evidence: []debate.ClaimEvidence{{SeatLabel: "A", Quote: "seam", Verified: true}}},
	}, []string{"Local first", "Audit first"}, []string{"Ship it", "Add the seam"})

	out := renderDiff(from, to, "en")
	for _, want := range []string{
		"# Council diff",
		"**From**: `old` (2026-12-01)",
		"**To**: `new` (2026-12-05)",
		"**Claims**: 2 → 2",
		"**Evidence verified**: 0/0 → 1/1",
		"## Added claims",
		"**C2 · adopt** — Add a migration seam",
		"## Removed claims",
		"**C2 · hold** — Drop the cache",
		"## Decision changes",
		"**C1** — Ship SQLite: adopt → hold",
		"## Added consensus",
		"- Audit first",
		"## Added recommendations",
		"- Add the seam",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("diff missing %q:\n%s", want, out)
		}
	}
}

func TestRenderDiffNoChanges(t *testing.T) {
	sess := diffSession("same", 1, []debate.ClaimVerdict{{ID: "C1", Claim: "Keep it", Decision: debate.ClaimApprove}}, []string{"one"}, []string{"do it"})
	out := renderDiff(sess, sess, "en")
	if !strings.Contains(out, "No differences between the two verdicts.") {
		t.Fatalf("expected no-change message:\n%s", out)
	}
}

func TestRenderDiffZh(t *testing.T) {
	from := diffSession("a", 1, nil, nil, nil)
	to := diffSession("b", 2, []debate.ClaimVerdict{{ID: "C1", Claim: "上线", Decision: debate.ClaimApprove}}, []string{"共识"}, nil)
	out := renderDiff(from, to, "zh")
	for _, want := range []string{"# 议会差异", "## 新增主张", "**C1 · 采纳** — 上线", "## 新增共识"} {
		if !strings.Contains(out, want) {
			t.Errorf("zh diff missing %q:\n%s", want, out)
		}
	}
}
