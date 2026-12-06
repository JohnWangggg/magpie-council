package main

import (
	"crypto/ed25519"
	"crypto/rand"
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

func trustFixture(id string) *debate.Session {
	return diffSession(id, 6, []debate.ClaimVerdict{
		{ID: "C1", Claim: "Ship SQLite", Decision: debate.ClaimApprove},
	}, nil, nil)
}

func TestDiffReportsTrustChanges(t *testing.T) {
	from := trustFixture("from-trust")
	to := trustFixture("to-trust")

	// Same claims, but the new verdict gained a signature and an approval.
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// Approve first, then sign: signing a session whose ledger later changed
	// would (correctly) report an invalid signature, not a trust gain.
	claim := &to.Verdict.Claims[0]
	approval := debate.ClaimApproval{
		Operator: "alice", Action: "decide", Decision: debate.ClaimApprove,
		At: time.Now().UTC(), Source: "cli",
	}
	if err := debate.SignApproval(to.ID, *claim, &approval, key); err != nil {
		t.Fatal(err)
	}
	claim.Approvals = []debate.ClaimApproval{approval}
	if err := debate.SignSession(to, key); err != nil {
		t.Fatal(err)
	}

	out := renderDiff(from, to, "en")
	for _, want := range []string{"## Trust state", "Old signature**: unsigned → valid", "Approvals**: 0/0 → 1/1", "New approvals**: alice"} {
		if !strings.Contains(out, want) {
			t.Fatalf("diff missing %q:\n%s", want, out)
		}
	}
}

func TestDiffReportsRubricChanges(t *testing.T) {
	from := trustFixture("from-rubric")
	to := trustFixture("to-rubric")
	to.Criteria = []debate.Criterion{{Name: "security", Weight: 100}}
	to.Verdict.Scores = nil

	out := renderDiff(from, to, "zh")
	if !strings.Contains(out, "## 信任状态") || !strings.Contains(out, "评分标准**: 0/0 → 0/1") {
		t.Fatalf("zh rubric diff missing:\n%s", out)
	}
}

func TestDiffTrustUnchangedIsNotReported(t *testing.T) {
	from := trustFixture("from-same")
	to := trustFixture("same-trust")
	to.Verdict.Claims[0].Claim = "a completely different claim"

	out := renderDiff(from, to, "en")
	if strings.Contains(out, "## Trust state") {
		t.Fatalf("trust section should be omitted when nothing changed:\n%s", out)
	}
}
