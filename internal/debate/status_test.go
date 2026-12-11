package debate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"magpie-council/internal/magpie"
	"magpie-council/internal/selector"
)

func TestCancelledContextEndsAsCancelledNotFailed(t *testing.T) {
	gw := &fakeGateway{handler: func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		return &magpie.ChatResponse{Model: req.Model, Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{Content: "ok"}}}}, nil
	}}
	eng := NewEngine(gw, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sess, err := eng.Run(ctx, RunRequest{Topic: "t", Selection: testSelection(), MaxRounds: 1}, nil)
	if err == nil {
		t.Fatal("a cancelled run should return an error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the error should wrap context.Canceled: %v", err)
	}
	if sess == nil {
		t.Fatal("nil session")
	}
	// The operator stopped this run; reporting it as a broken debate would make the
	// archive look like the model failed.
	if sess.Status != SessionCancelled {
		t.Fatalf("status = %q, want %q", sess.Status, SessionCancelled)
	}
	if !strings.HasPrefix(sess.ProgressMessage, "Cancelled:") {
		t.Fatalf("progress message should say cancelled: %q", sess.ProgressMessage)
	}
}

func TestCancelledStatusLocalized(t *testing.T) {
	if got := localizeStatus(SessionCancelled, false); got != "已取消" {
		t.Fatalf("zh = %q", got)
	}
	if got := localizeStatus(SessionCancelled, true); got != "Cancelled" {
		t.Fatalf("en = %q", got)
	}
}

func TestAuditFlagsCancelledAsNotAuditable(t *testing.T) {
	sess := auditSessionFixture()
	sess.Status = SessionCancelled
	report := AuditSession(sess, AuditPolicy{})
	found := false
	for _, issue := range report.Issues {
		if issue.Code == "session_not_completed" && strings.Contains(issue.Message, SessionCancelled) {
			found = true
		}
	}
	if !found {
		t.Fatalf("cancelled session should be reported as not auditable: %+v", report.Issues)
	}
}

func TestSingleSeatNeverReportsDisagreement(t *testing.T) {
	// The judge model will happily invent a "pro vs con" pair when asked; with one
	// seat that would be a fabricated debate, so the engine drops it.
	sess := &Session{
		ID: "one-seat", Status: SessionCompleted, Topic: "consult",
		Seats: []selector.SeatConfig{{Label: "Participant A", ModelID: "x/model"}},
		Judge: selector.JudgeConfig{ModelID: "x/model"},
		Verdict: &Verdict{
			Summary:       "use SQLite",
			Consensus:     []string{"single file"},
			Disagreements: []Disagreement{{Issue: "scale", Pro: "enough", Con: "not enough"}},
		},
	}
	enrichVerdict(sess, sess.Verdict, 0)
	if len(sess.Verdict.Disagreements) != 0 {
		t.Fatalf("single seat reported disagreements: %+v", sess.Verdict.Disagreements)
	}
	if len(sess.Verdict.Consensus) != 1 {
		t.Fatal("conclusions must survive normalization")
	}
}

func TestSingleSeatJudgePromptAsksForNoDisagreement(t *testing.T) {
	single := &Session{Topic: "t", Seats: []selector.SeatConfig{{Label: "Participant A"}}}
	msgs := buildJudgeMessages(single, "", "", nil)
	sys := msgs[0].Content
	if !strings.Contains(sys, "disagreements 必须为空数组") {
		t.Fatalf("single-seat judge prompt should forbid disagreements:\n%s", sys)
	}

	multi := &Session{Topic: "t", Seats: []selector.SeatConfig{{Label: "Participant A"}, {Label: "Participant B"}}}
	if strings.Contains(buildJudgeMessages(multi, "", "", nil)[0].Content, "单席位模式") {
		t.Fatal("multi-seat prompt must not carry the single-seat override")
	}
}
