package debate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func claimsTestSession() *Session {
	return &Session{
		Seats: nil,
		Rounds: []RoundRecord{
			{
				Number: 1,
				Phase:  PhaseBlindOpening,
				Statements: []Statement{
					{SeatLabel: "Participant A", CorePosition: "使用 SQLite 作为本地持久层，写入放大可控。"},
					{SeatLabel: "Participant B", CorePosition: "改用 Postgres 才能支撑并发写入。"},
				},
			},
			{
				Number: 2,
				Phase:  PhaseCrossExamination,
				Statements: []Statement{
					{SeatLabel: "Participant A", Critique: "Postgres 运维成本被低估。", Revision: "先 SQLite，预留迁移接口。"},
					{SeatLabel: "Participant B", Absent: true},
				},
			},
		},
	}
}

func TestVerifyClaimEvidenceMatchesSeatTranscript(t *testing.T) {
	s := claimsTestSession()
	claims := []ClaimVerdict{
		{
			ID:       "C1",
			Claim:    "先采用 SQLite",
			Decision: ClaimApprove,
			Evidence: []ClaimEvidence{
				{SeatLabel: "Participant A", Quote: "先 SQLite，预留迁移接口。"},
				{SeatLabel: " participant b ", Quote: "改用 Postgres 才能支撑并发写入。"},
			},
		},
		{
			ID:       "C2",
			Claim:    "并发写入是硬需求",
			Decision: ClaimRevise,
			Evidence: []ClaimEvidence{
				{SeatLabel: "Participant B", Quote: "Postgres 的并发写入更强"},
				{SeatLabel: "Participant C", Quote: "任意原话"},
			},
		},
	}
	verifyClaimEvidence(s, claims)

	got := claims[0].Evidence
	if !got[0].Verified || !got[1].Verified {
		t.Fatalf("expected verbatim quotes to verify, got %+v", got)
	}
	got = claims[1].Evidence
	if got[0].Verified {
		t.Fatalf("paraphrased quote must stay unverified: %+v", got[0])
	}
	if got[1].Verified {
		t.Fatalf("unknown seat must stay unverified: %+v", got[1])
	}
}

func TestVerifyClaimEvidenceAnchorsEarliestRound(t *testing.T) {
	s := &Session{
		Rounds: []RoundRecord{
			{
				Number: 1,
				Phase:  PhaseBlindOpening,
				Statements: []Statement{
					{SeatLabel: "Participant A", CorePosition: "采用 SQLite 作为本地存储。"},
				},
			},
			{
				Number: 2,
				Phase:  PhaseCrossExamination,
				Statements: []Statement{
					{SeatLabel: "Participant A", Critique: "采用 SQLite 仍是最稳妥的选择。", Revision: "补充备份策略。"},
					{SeatLabel: "Participant B", Absent: true},
				},
			},
		},
	}
	claims := []ClaimVerdict{{
		ID:       "C1",
		Claim:    "先采用 SQLite",
		Decision: ClaimApprove,
		Evidence: []ClaimEvidence{
			{SeatLabel: "Participant A", Quote: "补充备份策略。"},
			{SeatLabel: "Participant A", Quote: "采用 SQLite"},
			{SeatLabel: "Participant A", Quote: "补充备份细节。"},
			{SeatLabel: "Participant A", Quote: "备份"},
			{SeatLabel: "Participant C", Quote: "补充备份策略。"},
		},
	}}
	verifyClaimEvidence(s, claims)

	wantVerified := []bool{true, true, false, false, false}
	wantRound := []int{2, 1, 0, 0, 0}
	for i, ev := range claims[0].Evidence {
		if ev.Verified != wantVerified[i] || ev.Round != wantRound[i] {
			t.Fatalf("evidence %d (%q): got verified=%v round=%d, want verified=%v round=%d",
				i, ev.Quote, ev.Verified, ev.Round, wantVerified[i], wantRound[i])
		}
	}
}

func TestCleanClaimsNormalizesAndLimits(t *testing.T) {
	in := []ClaimVerdict{
		{Claim: "  采纳方案  ", Decision: "采纳", OperatorQuestion: "should be dropped"},
		{Claim: "", Decision: "approve"},
		{Claim: "需要改写", Decision: "revise", ProposedCopy: "  改成这样  ", Evidence: []ClaimEvidence{{SeatLabel: " A ", Quote: " 原话 "}, {SeatLabel: "", Quote: "x"}}},
		{Claim: "等人拍板", Decision: "defer", OperatorQuestion: "  预算上限是多少？ "},
	}
	out := cleanClaims(in)
	if len(out) != 3 {
		t.Fatalf("expected 3 usable claims, got %d: %+v", len(out), out)
	}
	if out[0].ID != "C1" || out[0].Decision != ClaimApprove || out[0].OperatorQuestion != "" {
		t.Fatalf("approve claim not normalized: %+v", out[0])
	}
	if out[1].Decision != ClaimRevise || out[1].ProposedCopy != "改成这样" {
		t.Fatalf("revise claim not normalized: %+v", out[1])
	}
	if len(out[1].Evidence) != 1 || out[1].Evidence[0].SeatLabel != "A" {
		t.Fatalf("empty evidence should be dropped: %+v", out[1].Evidence)
	}
	if out[2].Decision != ClaimHold || out[2].OperatorQuestion != "预算上限是多少？" {
		t.Fatalf("hold claim not normalized: %+v", out[2])
	}

	tooMany := make([]ClaimVerdict, 0, maxClaims+3)
	for range maxClaims + 3 {
		tooMany = append(tooMany, ClaimVerdict{Claim: "claim", Decision: ClaimApprove})
	}
	if got := cleanClaims(tooMany); len(got) != maxClaims {
		t.Fatalf("expected claim cap %d, got %d", maxClaims, len(got))
	}
}

func TestParseJudgeVerdictKeepsClaimsUnverified(t *testing.T) {
	raw := `{
	  "summary": "先 SQLite",
	  "consensus": ["本地优先"],
	  "recommendations": ["保留迁移接口"],
	  "disagreements": [],
	  "claims": [{
	    "id": "C1",
	    "claim": "先采用 SQLite",
	    "decision": "approve",
	    "evidence": [{"seat_label": "Participant A", "quote": "先 SQLite，预留迁移接口。"}]
	  }]
	}`
	v, ok := parseJudgeVerdict(raw, "judge", "", "max_rounds", nil)
	if !ok || v == nil {
		t.Fatal("expected judge verdict to parse")
	}
	if len(v.Claims) != 1 || v.Claims[0].Evidence[0].Verified {
		t.Fatalf("parse must not pre-verify evidence: %+v", v.Claims)
	}
	verifyClaimEvidence(claimsTestSession(), v.Claims)
	if !v.Claims[0].Evidence[0].Verified {
		t.Fatalf("evidence should verify against session: %+v", v.Claims[0].Evidence)
	}
}

func TestParseClaimDecisionRejectsUnknownOperatorInput(t *testing.T) {
	for _, raw := range []string{"approve", " Approved ", "采纳", "revise", "改写", "hold", "待定"} {
		if _, ok := ParseClaimDecision(raw); !ok {
			t.Errorf("ParseClaimDecision(%q) rejected a known value", raw)
		}
	}
	for _, raw := range []string{"", "maybe", "approve-ish"} {
		if decision, ok := ParseClaimDecision(raw); ok {
			t.Errorf("ParseClaimDecision(%q) = %q, want rejection", raw, decision)
		}
	}
}

func TestEffectiveClaimDecisionPrefersOperator(t *testing.T) {
	cases := []struct {
		claim ClaimVerdict
		want  ClaimDecision
	}{
		{ClaimVerdict{Decision: ClaimHold}, ClaimHold},
		{ClaimVerdict{Decision: "unknown"}, ClaimHold},
		{ClaimVerdict{Decision: ClaimHold, OperatorDecision: ClaimApprove}, ClaimApprove},
		{ClaimVerdict{Decision: ClaimApprove, OperatorDecision: ClaimHold}, ClaimHold},
		{ClaimVerdict{Decision: ClaimRevise, OperatorDecision: "bogus"}, ClaimRevise},
	}
	for _, tc := range cases {
		if got := EffectiveClaimDecision(tc.claim); got != tc.want {
			t.Errorf("EffectiveClaimDecision(judge=%q operator=%q) = %q, want %q",
				tc.claim.Decision, tc.claim.OperatorDecision, got, tc.want)
		}
	}
}

func TestVerdictSummaryIncludesClaimsLedger(t *testing.T) {
	s := claimsTestSession()
	s.Verdict = &Verdict{
		Summary: "summary",
		Claims: []ClaimVerdict{
			{ID: "C1", Claim: "采用 SQLite", Decision: ClaimHold},
			{
				Claim:            "预留迁移接口",
				Decision:         ClaimApprove,
				OperatorDecision: ClaimRevise,
				OperatorNote:     "需补回滚方案",
				Evidence:         []ClaimEvidence{{SeatLabel: "Participant A", Quote: "先 SQLite，预留迁移接口。", Source: "internal/store/fs.go:120", Verified: true, Round: 2}},
				OperatorQuestion: "ignored once decided",
			},
		},
	}
	zh := FormatVerdictSummaryLocalized(s, "zh")
	zhChecks := []string{
		"### 裁决证据台账 (待定 1 · 改写 1 · 采纳 0)",
		"- **C1 · 待定** — 采用 SQLite",
		"- **C2 · 改写（人工）** — 预留迁移接口",
		"裁判建议：采纳",
		"人工备注：需补回滚方案",
		"[ok] Participant A r2: 先 SQLite，预留迁移接口。 · internal/store/fs.go:120 ?",
	}
	for _, want := range zhChecks {
		if !strings.Contains(zh, want) {
			t.Errorf("zh summary missing %q:\n%s", want, zh)
		}
	}
	if strings.Index(zh, "**C1 · 待定**") > strings.Index(zh, "**C2 · 改写") {
		t.Errorf("claims are not ordered hold → revise:\n%s", zh)
	}
	if strings.Contains(zh, "需人工确认：ignored once decided") {
		t.Errorf("decided claim should not show an operator question:\n%s", zh)
	}

	en := FormatVerdictSummaryLocalized(s, "en")
	enChecks := []string{
		"### Decision Evidence Ledger (hold 1 · revise 1 · adopt 0)",
		"- **C1 · hold** — 采用 SQLite",
		"- **C2 · revise (operator)** — 预留迁移接口",
		"Judge recommendation: adopt",
		"Operator note: 需补回滚方案",
	}
	for _, want := range enChecks {
		if !strings.Contains(en, want) {
			t.Errorf("en summary missing %q:\n%s", want, en)
		}
	}
}

func TestVerdictSummaryWithoutClaimsUnchanged(t *testing.T) {
	s := claimsTestSession()
	s.Verdict = &Verdict{Summary: "no ledger"}
	out := FormatVerdictSummaryLocalized(s, "zh")
	if strings.Contains(out, "裁决证据台账") {
		t.Fatalf("summary should omit an empty ledger:\n%s", out)
	}
}

func TestVerifyClaimEvidenceRejectsCrossStatementQuotes(t *testing.T) {
	s := claimsTestSession()
	claims := []ClaimVerdict{{
		Claim: "cross statement",
		Evidence: []ClaimEvidence{{
			SeatLabel: "Participant A",
			Quote:     "写入放大可控。 Postgres 运维成本被低估。",
		}},
	}}
	verifyClaimEvidence(s, claims)
	if claims[0].Evidence[0].Verified {
		t.Fatalf("quote assembled across two statements must not verify: %+v", claims[0].Evidence[0])
	}
}

func TestVerifyClaimEvidenceRejectsTruncatedQuote(t *testing.T) {
	s := claimsTestSession()
	claims := []ClaimVerdict{{
		Claim: "truncated",
		Evidence: []ClaimEvidence{{
			SeatLabel: "Participant A",
			Quote:     "先 SQLite，预留迁移接口。",
			Truncated: true,
		}},
	}}
	verifyClaimEvidence(s, claims)
	if claims[0].Evidence[0].Verified {
		t.Fatalf("truncated quote must not verify: %+v", claims[0].Evidence[0])
	}
}

func TestVerifyClaimSource(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "internal", "store", "fs.go")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("line1\nline2\nline3\nline4\nline5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &Session{ContextFiles: []string{path}}
	cache := map[string]int{}

	cases := []struct {
		source string
		want   bool
	}{
		{path, true},
		{path + ":2", true},
		{path + ":2-4", true},
		{"internal/store/fs.go:2", true},
		{path + ":9", false},
		{path + ":4-9", false},
		{"other/fs.go:2", false},
		{"https://example.com/x", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := verifyClaimSource(s, tc.source, cache); got != tc.want {
			t.Errorf("verifyClaimSource(%q) = %v, want %v", tc.source, got, tc.want)
		}
	}

	// Two context files ending in the same relative path are ambiguous.
	other := filepath.Join(t.TempDir(), "internal", "store", "fs.go")
	if err := os.MkdirAll(filepath.Dir(other), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.ContextFiles = append(s.ContextFiles, other)
	if verifyClaimSource(s, "internal/store/fs.go:1", cache) {
		t.Fatal("ambiguous relative source must not verify")
	}
}
