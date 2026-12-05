package debate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/magpie"
	"magpie-council/internal/selector"
)

func TestFormatCallErrorClassifiesAndRedacts(t *testing.T) {
	apiErr := &magpie.APIError{
		Endpoint:   "/v1/chat/completions?token=SECRET",
		StatusCode: 429,
		Message:    "Bearer sk-super-secret slow down",
	}
	got := formatCallError(apiErr, 0)
	if !strings.Contains(got, "rate limited") {
		t.Fatalf("missing 429 hint: %s", got)
	}
	if strings.Contains(got, "SECRET") || strings.Contains(got, "sk-super-secret") {
		t.Fatalf("secrets leaked: %s", got)
	}
	timeoutErr := fmt.Errorf("call: %w", context.DeadlineExceeded)
	if got := formatCallError(timeoutErr, 90*time.Second); !strings.Contains(got, "1m30s") {
		t.Fatalf("missing timeout hint: %s", got)
	}
}

func TestShuffleStatementsDeterministic(t *testing.T) {
	stmts := make([]Statement, 8)
	for i := range stmts {
		stmts[i].SeatLabel = fmt.Sprintf("Participant %c", 'A'+i)
	}
	a := shuffleStatements(stmts, "judge-x|r2")
	b := shuffleStatements(stmts, "judge-x|r2")
	if len(a) != len(stmts) {
		t.Fatalf("length changed: %d", len(a))
	}
	for i := range a {
		if a[i].SeatLabel != b[i].SeatLabel {
			t.Fatalf("same seed not deterministic at %d", i)
		}
	}
	if stmts[0].SeatLabel != "Participant A" {
		t.Fatal("input slice was mutated")
	}
	seen := map[string]bool{}
	for _, st := range a {
		seen[st.SeatLabel] = true
	}
	if len(seen) != len(stmts) {
		t.Fatalf("shuffle lost seats: %v", seen)
	}
}

func TestPreferNonSeatCandidates(t *testing.T) {
	sess := &Session{Seats: []selector.SeatConfig{
		{Label: "Participant A", ModelID: "seat/model"},
		{Label: "Participant B", ModelID: "other/model"},
	}}
	cands := []selector.JudgeConfig{
		{ModelID: "seat/model"},
		{ModelID: "judge/model"},
		{ModelID: "other/model"},
	}
	got := preferNonSeatCandidates(sess, cands)
	if got[0].ModelID != "judge/model" {
		t.Fatalf("first candidate = %q, want independent judge", got[0].ModelID)
	}
	if got[len(got)-1].ModelID == "judge/model" {
		t.Fatalf("seat fallbacks must come last: %+v", got)
	}
}

func TestAssessDegradationAndEnrichVerdict(t *testing.T) {
	sess := &Session{
		Seats:   []selector.SeatConfig{{Label: "Participant A", ModelID: "seat/model"}},
		Judge:   selector.JudgeConfig{ModelID: "judge/model"},
		Rounds:  []RoundRecord{{Statements: []Statement{{SeatLabel: "Participant A", Absent: true}, {SeatLabel: "Participant B"}}}},
		Verdict: &Verdict{FallbackUsed: true},
	}
	degraded, absent := assessDegradation(sess)
	if !degraded || absent != 1 {
		t.Fatalf("degraded=%v absent=%d", degraded, absent)
	}
	v := &Verdict{JudgeModel: "seat/model"}
	sess.Verdict = v
	enrichVerdict(sess, v, 0.25)
	if !v.Degraded || v.AbsentSeats != 1 || !v.SelfJudged || v.JudgeCostUSD != 0.25 {
		t.Fatalf("enriched verdict = %+v", v)
	}
	if !errors.Is(context.DeadlineExceeded, context.DeadlineExceeded) {
		t.Fatal("sanity")
	}
}
