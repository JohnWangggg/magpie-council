package webui

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/magpie"
	"magpie-council/internal/sourcecheck"
	"magpie-council/internal/store"
)

func newTestServer(t *testing.T, gw magpie.Gateway, callTimeout time.Duration) (*Server, http.Handler) {
	t.Helper()
	st, err := store.NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	eng := debate.NewEngine(gw, st, debate.WithCallTimeouts(callTimeout, callTimeout), debate.WithHeartbeatInterval(0))
	srv := NewWithConfig("test-session", "http://127.0.0.1:3425", t.TempDir()+"/config.json", gw, st, eng)
	t.Cleanup(srv.Close)
	return srv, srv.Handler()
}

func authedReq(method, path string, body *bytes.Buffer, token string) *http.Request {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, "http://127.0.0.1:3497"+path, body)
	} else {
		r = httptest.NewRequest(method, "http://127.0.0.1:3497"+path, nil)
	}
	r.Header.Set("X-Council-Token", token)
	return r
}

func startDebate(t *testing.T, h http.Handler, srv *Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/debates", bytes.NewBufferString(`{"topic":"session api test","provider":"auto","mode":"fast","max_rounds":2}`), srv.APIToken()))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("start debate: %d %s", rec.Code, rec.Body.String())
	}
	var started struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil || started.SessionID == "" {
		t.Fatalf("decode start: %v %s", err, rec.Body.String())
	}
	return started.SessionID
}

func TestSessionListAndDetailPreserveRunningStatusAndLivenessFlags(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	type snapshot struct {
		ID           string `json:"id"`
		Status       string `json:"status"`
		RunnerActive bool   `json:"runner_active"`
		Orphaned     bool   `json:"orphaned"`
	}
	want := []snapshot{
		{ID: "held", Status: debate.SessionRunning, RunnerActive: true},
		{ID: "stale", Status: debate.SessionRunning, Orphaned: true},
		{ID: "fresh", Status: debate.SessionRunning},
	}
	now := time.Now()
	for _, item := range want {
		updated := now.Add(-time.Minute)
		if item.ID == "fresh" {
			updated = now
		}
		if _, err := srv.store.SaveCheckpoint(&debate.Session{ID: item.ID, Status: item.Status, UpdatedAt: updated}); err != nil {
			t.Fatal(err)
		}
	}
	unlock, err := srv.store.TryLockSession("held")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	get := func(path string, dst any) {
		t.Helper()
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, authedReq(http.MethodGet, path, nil, srv.APIToken()))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
		}
		if err := json.Unmarshal(rec.Body.Bytes(), dst); err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
	}
	var list struct {
		Sessions []snapshot `json:"sessions"`
	}
	get("/api/sessions", &list)
	byID := make(map[string]snapshot)
	for _, item := range list.Sessions {
		byID[item.ID] = item
	}
	for _, expected := range want {
		var detail snapshot
		get("/api/sessions/"+expected.ID, &detail)
		if byID[expected.ID] != expected || detail != expected {
			t.Errorf("list=%+v detail=%+v want=%+v", byID[expected.ID], detail, expected)
		}
	}
}

func TestInterruptedCheckpointContinuationAddsOneRound(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	id := startDebate(t, h, srv)
	srv.wg.Wait()
	sess, err := srv.store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	sess.Status = debate.SessionRunning
	sess.UpdatedAt = time.Now().Add(-time.Minute)
	sess.Verdict = nil
	sess.Rounds = sess.Rounds[:1]
	body := `{"session_id":"` + id + `","max_rounds":1}`
	opening := sess.Rounds[0]
	sess.Rounds = nil
	if _, err := srv.store.SaveCheckpoint(sess); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/debates", bytes.NewBufferString(body), srv.APIToken()))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "no completed opening round") {
		t.Fatalf("zero-round continuation: %d %s", rec.Code, rec.Body.String())
	}

	sess.Rounds = []debate.RoundRecord{opening}
	if _, err := srv.store.SaveCheckpoint(sess); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/debates", bytes.NewBufferString(body), srv.APIToken()))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("resume: %d %s", rec.Code, rec.Body.String())
	}
	srv.wg.Wait()
	got, err := srv.store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != debate.SessionCompleted || got.Verdict == nil || len(got.Rounds) != 2 ||
		!got.Rounds[0].StartedAt.Equal(opening.StartedAt) || got.Rounds[1].Number != 2 {
		t.Fatalf("resume should preserve round 1, append round 2, and produce a verdict; status=%s rounds=%d verdict=%v", got.Status, len(got.Rounds), got.Verdict != nil)
	}
}

func TestSessionRenameDeleteAndRetry(t *testing.T) {
	gw := &stubGateway{}
	srv, h := newTestServer(t, gw, 5*time.Second)
	id := startDebate(t, h, srv)
	srv.wg.Wait()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPatch, "/api/sessions/"+id, bytes.NewBufferString(`{"title":"  renamed   session  "}`), srv.APIToken()))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"title":"renamed session"`) {
		t.Fatalf("rename: %d %s", rec.Code, rec.Body.String())
	}

	sess, err := srv.store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	seat := sess.Seats[0].Label
	retryBody := bytes.NewBufferString(`{"seat_label":"` + seat + `","round":1}`)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/sessions/"+id+"/retry", retryBody, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("retry: %d %s", rec.Code, rec.Body.String())
	}
	var retried debate.Session
	if err := json.Unmarshal(rec.Body.Bytes(), &retried); err != nil || retried.Verdict == nil {
		t.Fatalf("retry response: %s", rec.Body.String())
	}
	if retried.TotalPromptTokens < 0 || retried.EstimatedCostUSD < 0 {
		t.Fatalf("retry totals not recomputed: %+v", retried)
	}
	retriedMarked := false
	for _, st := range retried.Rounds[0].Statements {
		if strings.EqualFold(st.SeatLabel, seat) && st.Retried {
			retriedMarked = true
		}
	}
	if !retriedMarked {
		t.Fatalf("retried seat %q not marked as retried: %+v", seat, retried.Rounds[0].Statements)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/sessions/"+id+"/retry", bytes.NewBufferString(`{"seat_label":"Participant Z"}`), srv.APIToken()))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown seat retry = %d, want 400", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodDelete, "/api/sessions/"+id, nil, srv.APIToken()))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("delete = %d, want 204", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/"+id, nil, srv.APIToken()))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("get deleted = %d, want 404", rec.Code)
	}
}

func TestSessionDetailDistinguishesMissingFromUnreadable(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	dir := filepath.Join(srv.store.BaseDir(), "unreadable")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id     string
		status int
		code   string
	}{
		{"missing", http.StatusNotFound, "session_not_found"},
		{"invalid.id", http.StatusNotFound, ""},
		{"unreadable", http.StatusInternalServerError, ""},
	} {
		t.Run(tc.id, func(t *testing.T) {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/"+tc.id, nil, srv.APIToken()))
			var body struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if rec.Code != tc.status || body.Code != tc.code {
				t.Fatalf("got HTTP %d with code %q; want %d with code %q", rec.Code, body.Code, tc.status, tc.code)
			}
		})
	}
}

func TestCancelRunningSession(t *testing.T) {
	gw := &slowStubGateway{delay: 400 * time.Millisecond}
	srv, h := newTestServer(t, gw, 5*time.Second)
	id := startDebate(t, h, srv)

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/sessions/"+id+"/cancel", nil, srv.APIToken()))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("cancel = %d %s", rec.Code, rec.Body.String())
	}
	srv.wg.Wait()

	sess, err := srv.store.Load(id)
	if err != nil {
		t.Fatal(err)
	}
	// A stopped run is its own terminal state, not a failure: audits and receipts
	// must not present it as a broken debate.
	if sess.Status != debate.SessionCancelled || !strings.Contains(strings.ToLower(sess.Error), "cancelled") {
		t.Fatalf("cancelled session status=%s error=%q", sess.Status, sess.Error)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/sessions/"+id+"/cancel", nil, srv.APIToken()))
	if rec.Code != http.StatusConflict {
		t.Fatalf("cancel finished session = %d, want 409", rec.Code)
	}
}

func TestClaimDecisionAPI(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID:        "claim-api-session",
		Status:    debate.SessionCompleted,
		Topic:     "claim api",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "adopt the ledger", Decision: debate.ClaimHold},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/sessions/claim-api-session/claims/C1",
		bytes.NewBufferString(`{"decision":"approve","note":"  looks right  "}`), srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("resolve claim: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Verdict struct {
			Claims []debate.ClaimVerdict `json:"claims"`
		} `json:"verdict"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(got.Verdict.Claims) != 1 || got.Verdict.Claims[0].OperatorDecision != debate.ClaimApprove {
		t.Fatalf("operator decision not applied: %+v", got.Verdict.Claims)
	}
	if note := got.Verdict.Claims[0].OperatorNote; note != "looks right" {
		t.Fatalf("operator note = %q, want trimmed", note)
	}
	if judge := got.Verdict.Claims[0].Decision; judge != debate.ClaimHold {
		t.Fatalf("judge decision overwritten: %q", judge)
	}
	if len(got.Verdict.Claims[0].Approvals) != 1 || got.Verdict.Claims[0].Approvals[0].Operator != "dashboard" {
		t.Fatalf("approval history = %+v", got.Verdict.Claims[0].Approvals)
	}

	// Bad payloads and unknown claims must not mutate the ledger.
	bad := httptest.NewRecorder()
	h.ServeHTTP(bad, authedReq(http.MethodPost, "/api/sessions/claim-api-session/claims/C1",
		bytes.NewBufferString(`{"decision":"maybe"}`), srv.APIToken()))
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("invalid decision status = %d, want 400", bad.Code)
	}

	missing := httptest.NewRecorder()
	h.ServeHTTP(missing, authedReq(http.MethodPost, "/api/sessions/claim-api-session/claims/C9",
		bytes.NewBufferString(`{"decision":"approve"}`), srv.APIToken()))
	if missing.Code != http.StatusNotFound {
		t.Fatalf("unknown claim status = %d, want 404", missing.Code)
	}

	// The route stays behind the API token.
	unauth := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:3497/api/sessions/claim-api-session/claims/C1",
		bytes.NewBufferString(`{"decision":"approve"}`))
	h.ServeHTTP(unauth, req)
	if unauth.Code != http.StatusForbidden {
		t.Fatalf("unauthenticated status = %d, want 403", unauth.Code)
	}
}

func TestSessionADRDownload(t *testing.T) {
	gw := &stubGateway{}
	srv, h := newTestServer(t, gw, 5*time.Second)
	id := startDebate(t, h, srv)
	srv.wg.Wait()

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/"+id+"/adr?lang=en", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("ADR: %d %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
		t.Fatalf("content type = %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{"# ADR:", "## Claims and evidence", "**Session**"} {
		if !strings.Contains(body, want) {
			t.Fatalf("ADR missing %q:\n%s", want, body)
		}
	}
}

func TestSessionClaimNoteOnly(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID:        "claim-note-session",
		Status:    debate.SessionCompleted,
		Topic:     "claim note api",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "adopt the ledger", Decision: debate.ClaimHold,
				OperatorDecision: debate.ClaimApprove},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/sessions/claim-note-session/claims/C1/note",
		bytes.NewBufferString(`{"note":"  reviewed   by ops  "}`), srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("claim note: %d %s", rec.Code, rec.Body.String())
	}
	loaded, err := srv.store.Load("claim-note-session")
	if err != nil {
		t.Fatal(err)
	}
	claim := loaded.Verdict.Claims[0]
	if claim.OperatorNote != "reviewed by ops" || claim.OperatorNoteAt == nil {
		t.Fatalf("note = %q at %v", claim.OperatorNote, claim.OperatorNoteAt)
	}
	if claim.OperatorDecision != debate.ClaimApprove {
		t.Fatalf("note-only update changed decision: %q", claim.OperatorDecision)
	}
	if len(claim.Approvals) != 1 || claim.Approvals[0].Action != "note" || claim.Approvals[0].Operator != "dashboard" {
		t.Fatalf("note approval history = %+v", claim.Approvals)
	}
}

func TestSessionDetailSignatureStatus(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID:        "signed-session",
		Status:    debate.SessionCompleted,
		Topic:     "signed",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		Verdict:   &debate.Verdict{Summary: "signed verdict", Claims: []debate.ClaimVerdict{{ID: "C1", Claim: "sign", Decision: debate.ClaimApprove}}},
	}
	if err := debate.SignSession(sess, key); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/signed-session", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		SignatureStatus debate.SignatureStatus `json:"signature_status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.SignatureStatus.Present || !got.SignatureStatus.Valid || got.SignatureStatus.Fingerprint == "" {
		t.Fatalf("signature status = %+v", got.SignatureStatus)
	}
}

// A claim change after signing must invalidate the signature in the session
// detail response; the dashboard uses exactly this state to show the re-sign hint.
func TestSessionDetailSignatureInvalidAfterClaimChange(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID:        "stale-signature-session",
		Status:    debate.SessionCompleted,
		Topic:     "stale signature",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		Verdict:   &debate.Verdict{Summary: "signed verdict", Claims: []debate.ClaimVerdict{{ID: "C1", Claim: "sign", Decision: debate.ClaimApprove}}},
	}
	if err := debate.SignSession(sess, key); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	loaded, err := srv.store.Load("stale-signature-session")
	if err != nil {
		t.Fatal(err)
	}
	loaded.Verdict.Claims[0].Decision = debate.ClaimHold
	if _, err := srv.store.Save(withTranscript(loaded)); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/stale-signature-session", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		SignatureStatus debate.SignatureStatus `json:"signature_status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.SignatureStatus.Present || got.SignatureStatus.Valid {
		t.Fatalf("signature status after claim change = %+v", got.SignatureStatus)
	}
}

func TestSessionDetailApprovalStatus(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID:        "approval-status",
		Status:    debate.SessionCompleted,
		Topic:     "approval status",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "sign approvals", Decision: debate.ClaimHold},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.store.SetClaimDecision(sess.ID, "C1", debate.ClaimApprove, nil,
		store.ClaimActionMeta{Operator: "alice", Source: "cli", SigningKey: key}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/approval-status", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		ApprovalStatus debate.ApprovalSummary `json:"approval_status"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.ApprovalStatus.Total != 1 || got.ApprovalStatus.Signed != 1 || got.ApprovalStatus.Valid != 1 {
		t.Fatalf("approval status = %+v", got.ApprovalStatus)
	}
}

func TestSessionAuditEndpoint(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID:        "audit-panel",
		Status:    debate.SessionCompleted,
		Topic:     "audit panel",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "show it", Decision: debate.ClaimApprove, OperatorDecision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "show it", Verified: true, Round: 1}}},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/audit-panel/audit?lang=en", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("audit: %d %s", rec.Code, rec.Body.String())
	}
	var got struct {
		debate.AuditReport
		Markdown string `json:"markdown"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.OK || got.Claims != 1 || got.ClaimsSignedOff != 1 || got.EvidenceVerified != 1 {
		t.Fatalf("report = %+v", got.AuditReport)
	}
	if !strings.Contains(got.Markdown, "Audit report") {
		t.Fatalf("markdown = %q", got.Markdown)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/sessions/audit-panel/audit", nil, srv.APIToken()))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", rec.Code)
	}
}

func TestSessionAuditUsesCachedURLChecks(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID: "audit-urls", Status: debate.SessionCompleted, Topic: "urls", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "cite it", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{
					SeatLabel: "Participant A", Quote: "cite it", Verified: true, Round: 1,
					Source: "https://example.com/doc",
				}}},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}

	get := func(query string) debate.AuditReport {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/audit-urls/audit?lang=en"+query, nil, srv.APIToken()))
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", query, rec.Code, rec.Body.String())
		}
		var got debate.AuditReport
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	// Without cached checks, the URL citation is an unverified warning.
	report := get("")
	if report.URLSourcesChecked != 0 {
		t.Fatalf("unexpected URL check: %+v", report)
	}

	cache := sourcecheck.Cache{Checks: []sourcecheck.SourceCheck{
		{URL: "https://example.com/doc", Status: sourcecheck.StatusVerified,
			MatchedQuotes: []string{sourcecheck.QuoteDigest("cite it")}},
	}}
	if err := srv.store.WriteSourceChecks("audit-urls", cache); err != nil {
		t.Fatal(err)
	}
	report = get("&use_cached_urls=1")
	if report.URLSourcesChecked != 1 || report.URLSourcesVerified != 1 || !report.OK {
		t.Fatalf("cached URL check: %+v", report)
	}
}

func TestArchiveAuditEndpoint(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	good := &debate.Session{
		ID: "arch-good", Status: debate.SessionCompleted, Topic: "good", Provider: "auto",
		Mode: "fast", MaxRounds: 1, CreatedAt: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC),
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}},
	}
	bad := &debate.Session{
		ID: "arch-bad", Status: debate.SessionCompleted, Topic: "bad", Provider: "auto",
		Mode: "fast", MaxRounds: 1, CreatedAt: time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC),
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "broken", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "nope", Verified: false, Round: 1}}},
		}},
	}
	running := &debate.Session{
		ID: "arch-running", Status: debate.SessionRunning, Topic: "running", Provider: "auto",
		Mode: "fast", MaxRounds: 1, CreatedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	}
	cancelled := &debate.Session{
		ID: "arch-cancelled", Status: debate.SessionCancelled, Topic: "stopped", Provider: "auto",
		Mode: "fast", MaxRounds: 1, CreatedAt: time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC),
	}
	for _, s := range []*debate.Session{good, bad, running, cancelled} {
		// Save would normalize a running session; write the record directly.
		if s.Status == debate.SessionRunning {
			if _, err := srv.store.Save(withTranscript(s)); err != nil {
				t.Fatal(err)
			}
			continue
		}
		if _, err := srv.store.Save(withTranscript(s)); err != nil {
			t.Fatal(err)
		}
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/audit/archive?limit=10", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("archive: %d %s", rec.Code, rec.Body.String())
	}
	var got archiveAuditResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Scanned != 2 || got.Sessions != 2 || got.Passed != 1 || got.Failed != 1 {
		t.Fatalf("aggregate = %+v", got)
	}
	if got.SkippedRunning != 1 {
		t.Fatalf("skipped running = %d", got.SkippedRunning)
	}
	if got.SkippedCancelled != 1 {
		t.Fatalf("skipped cancelled = %d", got.SkippedCancelled)
	}
	if got.Scanned != 2 {
		t.Fatalf("a cancelled session must not be audited: scanned = %d", got.Scanned)
	}
	for _, e := range got.Entries {
		if e.SessionID == "arch-bad" && (e.OK || e.Errors == 0 || !e.Auditable) {
			t.Fatalf("bad entry = %+v", e)
		}
	}

	// The projection must not carry the full per-session report.
	if strings.Contains(rec.Body.String(), "\"issues\"") {
		t.Fatal("archive response leaked the full audit report")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/audit/archive", nil, srv.APIToken()))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/audit/archive", nil))
	if rec.Code == http.StatusOK {
		t.Fatalf("unauthenticated request should not succeed")
	}
}

func TestArchiveAuditMatchesSessionPanel(t *testing.T) {
	// The overlay and the single-session panel must never disagree about a
	// session, which is why the archive handler builds its own per-session policy.
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID: "rubric-gap", Status: debate.SessionCompleted, Topic: "rubric", Provider: "auto",
		Mode: "fast", MaxRounds: 1, CreatedAt: time.Now().UTC(),
		Criteria: []debate.Criterion{{Name: "security", Weight: 100}},
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}

	var archive archiveAuditResponse
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/audit/archive?limit=5", nil, srv.APIToken()))
	if err := json.Unmarshal(rec.Body.Bytes(), &archive); err != nil {
		t.Fatal(err)
	}
	var panel debate.AuditReport
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/rubric-gap/audit", nil, srv.APIToken()))
	if err := json.Unmarshal(rec.Body.Bytes(), &panel); err != nil {
		t.Fatal(err)
	}
	if len(archive.Entries) != 1 {
		t.Fatalf("entries = %+v", archive.Entries)
	}
	entry := archive.Entries[0]
	if entry.OK != panel.OK || entry.Errors != countSeverity(panel, debate.AuditError) {
		t.Fatalf("archive(%v/%d) disagrees with panel(%v/%d)",
			entry.OK, entry.Errors, panel.OK, countSeverity(panel, debate.AuditError))
	}
	// The rubric gap must fail in both places, not just in the panel.
	if entry.OK {
		t.Fatal("a declared criterion with no score should fail the archive audit too")
	}
}

func countSeverity(report debate.AuditReport, severity string) int {
	n := 0
	for _, issue := range report.Issues {
		if issue.Severity == severity {
			n++
		}
	}
	return n
}

func TestArchiveAuditLimitBoundaries(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	cases := []struct {
		q    string
		want int
	}{
		{"?limit=abc", http.StatusBadRequest},
		{"?limit=-5", http.StatusBadRequest},
		{"?limit=999", http.StatusOK},
		{"?limit=0", http.StatusOK}, // 0 = all, matching the CLI
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/audit/archive"+c.q, nil, srv.APIToken()))
		if rec.Code != c.want {
			t.Fatalf("%s: status %d, want %d (%s)", c.q, rec.Code, c.want, rec.Body.String())
		}
	}
}

func TestSessionAuditReturnsRemedies(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID: "audit-remedy-api", Status: debate.SessionCompleted, Topic: "remedy", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "unbacked", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "nope", Verified: false, Round: 1}}},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/audit-remedy-api/audit?lang=en", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Remedies []debate.RemedyEntry `json:"remedies"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Remedies) == 0 {
		t.Fatal("API returned no remedies")
	}
	for _, r := range got.Remedies {
		if r.Code == "evidence_unverified" && strings.Contains(strings.ToLower(r.Advice), "re-run") {
			return
		}
	}
	t.Fatalf("unexpected remedies: %+v", got.Remedies)
}

func TestAuditPolicyEndpointAndApplication(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)

	// Unconfigured: the UI must say it is on defaults, not pretend a policy ran.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/audit/policy", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("policy status %d", rec.Code)
	}
	var before auditPolicyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &before); err != nil {
		t.Fatal(err)
	}
	if before.Configured {
		t.Fatal("policy should start unconfigured")
	}

	sess := &debate.Session{
		ID: "policy-session", Status: debate.SessionCompleted, Topic: "policy", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	// Defaults: unsigned sessions are only a warning, so this passes.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/policy-session/audit", nil, srv.APIToken()))
	var relaxed debate.AuditReport
	if err := json.Unmarshal(rec.Body.Bytes(), &relaxed); err != nil {
		t.Fatal(err)
	}
	if !relaxed.OK {
		t.Fatalf("defaults should pass an unsigned session: %+v", relaxed.Issues)
	}

	// With require_signature the same session fails — the dashboard now matches CI.
	srv.SetAuditPolicy(debate.AuditPolicy{RequireSignature: true}, "/tmp/policy.json", []string{"signature"})
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/policy-session/audit", nil, srv.APIToken()))
	var strict debate.AuditReport
	if err := json.Unmarshal(rec.Body.Bytes(), &strict); err != nil {
		t.Fatal(err)
	}
	if strict.OK {
		t.Fatal("a policy requiring signatures must fail an unsigned session")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/audit/policy", nil, srv.APIToken()))
	var after auditPolicyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &after); err != nil {
		t.Fatal(err)
	}
	if !after.Configured || after.Path != "/tmp/policy.json" || len(after.Gates) != 1 || after.Gates[0] != "signature" {
		t.Fatalf("policy response = %+v", after)
	}
}

func TestAuditPolicyResponseIsSerializable(t *testing.T) {
	// debate.AuditPolicy has func fields, which json.Marshal rejects. The handler
	// must project it instead, or the body comes back empty and the dashboard
	// silently claims no policy is configured.
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	srv.SetAuditPolicy(debate.AuditPolicy{
		RequireSignature: true,
		OperatorPins:     map[string]string{"bob": "SHA256:bbbbbbbbbbbbbbbb", "alice": "SHA256:aaaaaaaaaaaaaaaa"},
		URLSourceMatches: func(string, string) bool { return true },
	}, "/tmp/p.json", []string{"signature"})

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/audit/policy", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d", rec.Code)
	}
	if rec.Body.Len() == 0 {
		t.Fatal("empty body: the policy struct was likely serialized directly")
	}
	var got auditPolicyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON: %v (%s)", err, rec.Body.String())
	}
	if !got.Configured || got.Policy == nil || !got.Policy.RequireSignature {
		t.Fatalf("policy = %+v", got.Policy)
	}
	if len(got.Policy.OperatorPins) != 2 || got.Policy.OperatorPins[0] != "alice" {
		t.Fatalf("operator pins should be sorted names: %+v", got.Policy.OperatorPins)
	}
}

func TestSessionReceiptEndpoint(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID: "receipt-1", Status: debate.SessionCompleted, Topic: "receipt <script>", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/receipt-1/receipt?lang=en", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content type = %q", ct)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Verdict receipt") || !strings.Contains(body, "receipt-1") {
		t.Fatalf("receipt body missing facts")
	}
	// Escaping and provenance are the two things that must never regress.
	if strings.Contains(body, "<script>") {
		t.Fatal("topic was not escaped")
	}
	if !strings.Contains(body, "not hash-verified as a bundle") {
		t.Fatal("live receipt must say it is not a verified bundle")
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/sessions/receipt-1/receipt", nil, srv.APIToken()))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d", rec.Code)
	}
}

func TestConcurrentPolicyAndRequests(t *testing.T) {
	// SetAuditPolicy is normally called once at startup, but nothing in the type
	// prevents a later call; the policy fields must be race-free either way.
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID: "conc-1", Status: debate.SessionCompleted, Topic: "conc", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				srv.SetAuditPolicy(debate.AuditPolicy{RequireSignature: i%2 == 0}, "/tmp/p.json", []string{"signature"})
			}
		}
	}()

	paths := []string{
		"/api/audit/policy",
		"/api/audit/archive?limit=5",
		"/api/sessions/conc-1/audit",
		"/api/sessions/conc-1/receipt?lang=en",
		"/api/sessions",
	}
	for i := 0; i < 30; i++ {
		for _, p := range paths {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, authedReq(http.MethodGet, p, nil, srv.APIToken()))
			if rec.Code >= 500 {
				t.Fatalf("%s: %d %s", p, rec.Code, rec.Body.String())
			}
		}
	}
	close(stop)
	wg.Wait()
}

func TestEventStreamLimit(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	srv.SetSSELimit(2)
	if _, err := srv.store.Save(&debate.Session{
		ID: "sse-1", Status: debate.SessionRunning, Topic: "sse", Provider: "auto",
		Mode: "fast", MaxRounds: 1, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	// Each stream blocks until its context is cancelled, the way a real page does.
	start := func() (context.CancelFunc, *httptest.ResponseRecorder) {
		ctx, cancel := context.WithCancel(context.Background())
		req := httptest.NewRequest(http.MethodGet, "/api/sessions/sse-1/events", nil).WithContext(ctx)
		req.Host = "127.0.0.1:3497"
		req.Header.Set("X-Council-Token", srv.APIToken())
		rec := httptest.NewRecorder()
		go h.ServeHTTP(rec, req)
		return cancel, rec
	}
	cancel1, _ := start()
	cancel2, _ := start()
	defer cancel1()
	defer cancel2()

	deadline := time.Now().Add(3 * time.Second)
	for {
		srv.sseMu.Lock()
		active := srv.sseActive
		srv.sseMu.Unlock()
		if active == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/sse-1/events", nil)
	req.Host = "127.0.0.1:3497"
	req.Header.Set("X-Council-Token", srv.APIToken())
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third stream = %d, want 429: %s", rec.Code, rec.Body.String())
	}

	// Closing a page must free the slot, or the cap becomes a permanent lockout.
	cancel1()
	deadline = time.Now().Add(3 * time.Second)
	for {
		srv.sseMu.Lock()
		active := srv.sseActive
		srv.sseMu.Unlock()
		if active == 1 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel3, _ := start()
	defer cancel3()
	deadline = time.Now().Add(3 * time.Second)
	for {
		srv.sseMu.Lock()
		active := srv.sseActive
		srv.sseMu.Unlock()
		if active == 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	srv.sseMu.Lock()
	final := srv.sseActive
	srv.sseMu.Unlock()
	if final != 2 {
		t.Fatalf("a freed slot was not reusable: active = %d", final)
	}
}
