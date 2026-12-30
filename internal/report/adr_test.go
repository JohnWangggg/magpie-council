package report

import (
	"strings"
	"testing"

	"magpie-council/internal/debate"
	"magpie-council/internal/selector"
)

func adrFixture(seats int) *debate.Session {
	s := &debate.Session{
		ID: "adr-1", Status: debate.SessionCompleted, Topic: "pick a store",
		Judge: selector.JudgeConfig{ModelID: "x/model"},
		Verdict: &debate.Verdict{
			Summary:         "use SQLite",
			Consensus:       []string{"single file is simpler"},
			Disagreements:   []debate.Disagreement{{Issue: "scale", Pro: "enough", Con: "not enough"}},
			Recommendations: []string{"ship it"},
		},
	}
	for i := 0; i < seats; i++ {
		s.Seats = append(s.Seats, selector.SeatConfig{Label: "Participant A", ModelID: "x/model"})
	}
	return s
}

func TestADRKeepsConsensusForRealCouncil(t *testing.T) {
	out := RenderADR(adrFixture(3), "en")
	for _, want := range []string{"Core consensus", "Unresolved disagreements"} {
		if !strings.Contains(out, want) {
			t.Fatalf("multi-seat ADR should keep %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "Single-model consultation") {
		t.Fatal("multi-seat ADR must not claim to be a single-model consultation")
	}
}

func TestADRSingleSeatDoesNotInventConsensus(t *testing.T) {
	out := RenderADR(adrFixture(1), "en")
	if !strings.Contains(out, "Single-model consultation (no peer review)") {
		t.Fatalf("one-seat ADR should say it is a consultation:\n%s", out)
	}
	if strings.Contains(out, "Core consensus") || strings.Contains(out, "Unresolved disagreements") {
		t.Fatalf("one model cannot agree or disagree with itself:\n%s", out)
	}
	// The substance must survive: the model's conclusions are still listed.
	if !strings.Contains(out, "single file is simpler") {
		t.Fatalf("conclusions disappeared:\n%s", out)
	}
}

func TestADRRendersHostPosition(t *testing.T) {
	sess := adrFixture(3)
	sess.HostPosition = "Leaning Postgres unless SQLite passes WAL soak."
	en := RenderADR(sess, "en")
	if !strings.Contains(en, "Pre-debate stance (hidden from seats)") || !strings.Contains(en, sess.HostPosition) {
		t.Fatalf("English ADR missing pre-debate stance:\n%s", en)
	}
	zh := RenderADR(sess, "zh")
	if !strings.Contains(zh, "会前先验立场") || !strings.Contains(zh, sess.HostPosition) {
		t.Fatalf("Chinese ADR missing pre-debate stance:\n%s", zh)
	}
}
