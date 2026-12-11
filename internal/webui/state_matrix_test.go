package webui

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
)

// A session's status decides what may happen to it. These tests pin the matrix so
// a future change cannot silently make, say, a running session deletable again.

func matrixSession(id, status string) *debate.Session {
	sess := &debate.Session{
		ID: id, Status: status, Topic: id, Provider: "auto", Mode: "fast", MaxRounds: 1,
		UpdatedAt: time.Now().UTC(),
	}
	if status == debate.SessionCompleted || status == debate.SessionFailed {
		sess.Verdict = &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}}
	}
	return sess
}

func TestDeleteMatrix(t *testing.T) {
	cases := []struct {
		status string
		locked bool
		want   int
	}{
		{debate.SessionCompleted, false, http.StatusNoContent},
		{debate.SessionFailed, false, http.StatusNoContent},
		{debate.SessionCancelled, false, http.StatusNoContent},
		// A live run is writing this directory; deleting it loses the work.
		{debate.SessionRunning, true, http.StatusConflict},
		// Same status without a live runner is a crashed run: delete is the fix.
		{debate.SessionRunning, false, http.StatusNoContent},
	}
	for _, tc := range cases {
		t.Run(tc.status+"-locked="+boolName(tc.locked), func(t *testing.T) {
			srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
			id := "del-" + tc.status
			if _, err := srv.store.Save(withTranscript(matrixSession(id, tc.status))); err != nil {
				t.Fatal(err)
			}
			if tc.locked {
				unlock, err := srv.store.TryLockSession(id)
				if err != nil {
					t.Fatal(err)
				}
				defer unlock()
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, authedReq(http.MethodDelete, "/api/sessions/"+id, nil, srv.APIToken()))
			if rec.Code != tc.want {
				t.Fatalf("delete %s (locked=%v) = %d, want %d: %s",
					tc.status, tc.locked, rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}

func TestAuditMatrix(t *testing.T) {
	cases := []struct {
		status      string
		wantOK      bool
		wantNotDone bool
	}{
		{debate.SessionCompleted, true, false},
		// A cancelled run was stopped on purpose; it still has no verdict to audit.
		{debate.SessionCancelled, false, true},
		{debate.SessionRunning, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.status, func(t *testing.T) {
			srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
			id := "audit-" + tc.status
			if _, err := srv.store.Save(withTranscript(matrixSession(id, tc.status))); err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/"+id+"/audit", nil, srv.APIToken()))
			if rec.Code != http.StatusOK {
				t.Fatalf("audit %s = %d: %s", tc.status, rec.Code, rec.Body.String())
			}
			var report debate.AuditReport
			if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
				t.Fatal(err)
			}
			if report.OK != tc.wantOK {
				t.Fatalf("audit %s OK = %v, want %v (%+v)", tc.status, report.OK, tc.wantOK, report.Issues)
			}
			hasNotDone := false
			for _, issue := range report.Issues {
				if issue.Code == "session_not_completed" {
					hasNotDone = true
				}
			}
			if hasNotDone != tc.wantNotDone {
				t.Fatalf("audit %s session_not_completed = %v, want %v", tc.status, hasNotDone, tc.wantNotDone)
			}
		})
	}
}

func boolName(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func TestReceiptShowsRunningNotFailedAudit(t *testing.T) {
	// The receipt used to take its status from the audit report, which says
	// "running" for a live debate; the page then rendered it as a failed audit with
	// no-verdict errors. The session status is the truth.
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	if _, err := srv.store.Save(&debate.Session{
		ID: "receipt-running", Status: debate.SessionRunning, Topic: "live", Provider: "auto",
		Mode: "fast", MaxRounds: 1, UpdatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/sessions/receipt-running/receipt?lang=en&token="+srv.APIToken(), nil)
	req.Host = "127.0.0.1:3497"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("receipt: %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "Audit failed") {
		t.Fatal("a running session was rendered as a failed audit")
	}
	if !strings.Contains(body, "Debate in progress") {
		t.Fatal("a running receipt should say the debate is in progress")
	}
}
