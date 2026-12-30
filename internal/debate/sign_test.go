package debate

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/magpie"
)

func signedSessionFixture() *Session {
	return &Session{
		ID:        "sess-sign",
		Status:    SessionCompleted,
		Topic:     "sign the verdict",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		CreatedAt: time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC),
		Verdict: &Verdict{
			Summary: "use signed sessions",
			Claims: []ClaimVerdict{
				{ID: "C1", Claim: "sign it", Decision: ClaimApprove, OperatorDecision: ClaimApprove, OperatorNote: "reviewed"},
			},
		},
		TranscriptPath: "/old/path/transcript.md",
		ReportHTMLPath: "/old/path/report.html",
	}
}

func TestSignSessionRoundTrip(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := signedSessionFixture()
	if err := SignSession(sess, key); err != nil {
		t.Fatalf("SignSession: %v", err)
	}
	status := VerifySession(sess)
	if !status.Present || !status.Valid {
		t.Fatalf("status = %+v", status)
	}
	if status.Fingerprint == "" || status.SignedAt.IsZero() {
		t.Fatalf("status metadata = %+v", status)
	}

	// Moving the session directory changes artifact paths but not the decision.
	sess.TranscriptPath = "/new/path/transcript.md"
	sess.ReportHTMLPath = "/new/path/report.html"
	if status := VerifySession(sess); !status.Valid {
		t.Fatalf("path-only move invalidated signature: %+v", status)
	}
}

func TestSignSessionCoversHostPosition(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := signedSessionFixture()
	sess.HostPosition = "I leaned toward SQLite before seeing any seat output."
	if err := SignSession(sess, key); err != nil {
		t.Fatalf("SignSession: %v", err)
	}
	if status := VerifySession(sess); !status.Valid {
		t.Fatalf("expected valid signature: %+v", status)
	}
	sess.HostPosition = "Retroactively edited to claim I always agreed with the verdict."
	if status := VerifySession(sess); status.Valid {
		t.Fatal("editing host_position must invalidate the session signature")
	}
}

func TestSignSessionDetectsTamper(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := signedSessionFixture()
	if err := SignSession(sess, key); err != nil {
		t.Fatal(err)
	}
	sess.Verdict.Claims[0].Claim = "tampered"
	status := VerifySession(sess)
	if status.Valid || !strings.Contains(status.Error, "payload hash mismatch") {
		t.Fatalf("tamper status = %+v", status)
	}

	sess = signedSessionFixture()
	if err := SignSession(sess, key); err != nil {
		t.Fatal(err)
	}
	sess.Signature.Signature = "AAAA"
	if status := VerifySession(sess); status.Valid {
		t.Fatal("malformed signature accepted")
	}
}

func TestVerifyUnsignedSession(t *testing.T) {
	status := VerifySession(signedSessionFixture())
	if status.Present || status.Valid || status.Error != "" {
		t.Fatalf("unsigned status = %+v", status)
	}
}

func TestEngineAutoSignsCompletedSession(t *testing.T) {
	gw := &fakeGateway{}
	gw.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		sys := req.Messages[0].Content
		switch {
		case strings.Contains(sys, "Round 1"):
			return &magpie.ChatResponse{
				Model: req.Model,
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"core_position":"sign it","key_risks":[],"assumptions":[]}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 10, CompletionTokens: 5},
			}, nil
		case strings.Contains(sys, "终局裁判"):
			return &magpie.ChatResponse{
				Model: req.Model,
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"summary":"signed","consensus":["sign"],"disagreements":[],"recommendations":[]}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 20, CompletionTokens: 10},
			}, nil
		default:
			return nil, errors.New("unexpected call")
		}
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	eng := NewEngine(gw, nil, WithCallTimeouts(2*time.Second, 2*time.Second), WithHeartbeatInterval(0), WithSigningKey(key))
	sess, err := eng.Run(t.Context(), RunRequest{
		Topic:     "auto sign",
		Selection: testSelection(),
		MaxRounds: 1,
	}, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if sess.Signature == nil {
		t.Fatal("completed session was not signed")
	}
	if status := VerifySession(sess); !status.Valid {
		t.Fatalf("auto signature invalid: %+v", status)
	}
}
