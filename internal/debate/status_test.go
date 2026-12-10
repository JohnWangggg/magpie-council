package debate

import (
	"context"
	"errors"
	"strings"
	"testing"

	"magpie-council/internal/magpie"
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
