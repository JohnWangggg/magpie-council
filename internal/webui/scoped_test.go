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

func TestScopedTokenRoundTrip(t *testing.T) {
	secret := []byte("secret")
	exp := time.Now().Add(time.Minute)
	tok := issueScopedToken(secret, "receipt", "sess-1", exp)

	if !verifyScopedToken(secret, "receipt", "sess-1", tok, time.Now()) {
		t.Fatal("valid token rejected")
	}
	// A token is bound to one action and one session.
	if verifyScopedToken(secret, "report", "sess-1", tok, time.Now()) {
		t.Fatal("token accepted for a different scope")
	}
	if verifyScopedToken(secret, "receipt", "sess-2", tok, time.Now()) {
		t.Fatal("token accepted for a different session")
	}
	if verifyScopedToken([]byte("other"), "receipt", "sess-1", tok, time.Now()) {
		t.Fatal("token accepted with the wrong secret")
	}
	if verifyScopedToken(secret, "receipt", "sess-1", tok, exp.Add(time.Second)) {
		t.Fatal("expired token accepted")
	}
}

func TestScopedTokenRejectsGarbage(t *testing.T) {
	secret := []byte("secret")
	for _, tok := range []string{"", "v1", "v2.1.abc", "v1.notanumber.abc", "v1.9999999999.%%%", "a.b.c"} {
		if verifyScopedToken(secret, "receipt", "s", tok, time.Now()) {
			t.Fatalf("garbage token %q accepted", tok)
		}
	}
}

func TestSessionPageAcceptsScopedTokenOnly(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID: "scoped-1", Status: debate.SessionCompleted, Topic: "scoped", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "fine", Verified: true, Round: 1}}},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	tok := issueScopedToken([]byte(srv.APIToken()), "receipt", "scoped-1", time.Now().Add(time.Minute))

	// Correct scope + session works without any header.
	// withLoopbackHost rejects a non-loopback Host, so set one explicitly.
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1:3497"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := get("/api/sessions/scoped-1/receipt?st=" + tok)
	if rec.Code != http.StatusOK {
		t.Fatalf("scoped receipt: %d %s", rec.Code, rec.Body.String())
	}
	// The same token must not open a different action.
	rec = get("/api/sessions/scoped-1/report?st=" + tok)
	if rec.Code == http.StatusOK {
		t.Fatal("a receipt token must not open the report")
	}
	// Nor a different session.
	rec = get("/api/sessions/other/receipt?st=" + tok)
	if rec.Code == http.StatusOK {
		t.Fatal("a token must not open another session")
	}
	// The plain API token still works via ?token= for older links.
	rec = get("/api/sessions/scoped-1/receipt?token=" + srv.APIToken())
	if rec.Code != http.StatusOK {
		t.Fatalf("legacy token link: %d", rec.Code)
	}
}

func TestSessionDetailExposesScopedLinks(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID: "links-1", Status: debate.SessionCompleted, Topic: "links", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "fine", Decision: debate.ClaimApprove},
		}},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/sessions/links-1", nil, srv.APIToken()))
	if rec.Code != http.StatusOK {
		t.Fatalf("detail: %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, srv.APIToken()) {
		t.Fatal("the API token leaked into the session detail payload")
	}
	var got struct {
		ReportURL  string `json:"report_url"`
		ReceiptURL string `json:"receipt_url"`
		EventsURL  string `json:"events_url"`
	}
	if err := jsonUnmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	for name, u := range map[string]string{"report": got.ReportURL, "receipt": got.ReceiptURL, "events": got.EventsURL} {
		if !strings.Contains(u, "st=") || !strings.HasPrefix(u, "api/sessions/links-1/") {
			t.Fatalf("%s url = %q", name, u)
		}
	}
}

// jsonUnmarshal keeps the test file's imports small while still giving a clear
// failure if the payload shape changes.
func jsonUnmarshal(b []byte, v any) error { return json.Unmarshal(b, v) }

func TestScopedTokenCannotReachWriteAPI(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	sess := &debate.Session{
		ID: "write-1", Status: debate.SessionCompleted, Topic: "write", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok"},
	}
	if _, err := srv.store.Save(withTranscript(sess)); err != nil {
		t.Fatal(err)
	}
	// Even a token minted for this very session must not start a debate: scoped
	// links are for reading one page, not for driving the API.
	tok := issueScopedToken([]byte(srv.APIToken()), "receipt", "write-1", time.Now().Add(time.Minute))

	req := httptest.NewRequest(http.MethodPost, "/api/debates", strings.NewReader(`{"topic":"x"}`))
	req.Host = "127.0.0.1:3497"
	req.Header.Set("Content-Type", "application/json")
	q := req.URL.Query()
	q.Set("st", tok)
	req.URL.RawQuery = q.Encode()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("write API accepted a scoped token: %d %s", rec.Code, rec.Body.String())
	}

	// Nor as a header token on a JSON route.
	req = httptest.NewRequest(http.MethodGet, "/api/sessions", nil)
	req.Host = "127.0.0.1:3497"
	req.Header.Set("X-Council-Token", tok)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("header auth accepted a scoped token: %d", rec.Code)
	}
}

func TestScopedTokenExpiryBoundary(t *testing.T) {
	secret := []byte("secret")
	exp := time.Now().Add(time.Minute).Truncate(time.Second)
	tok := issueScopedToken(secret, "receipt", "sess-1", exp)

	// Valid strictly before expiry...
	if !verifyScopedToken(secret, "receipt", "sess-1", tok, exp.Add(-time.Second)) {
		t.Fatal("token rejected one second before expiry")
	}
	// ...and not at the expiry instant itself, so "expired" has one definition.
	if verifyScopedToken(secret, "receipt", "sess-1", tok, exp) {
		t.Fatal("token accepted at its expiry instant")
	}
	if verifyScopedToken(secret, "receipt", "sess-1", tok, exp.Add(time.Second)) {
		t.Fatal("token accepted after expiry")
	}
}

func TestScopedAuthDoesNotLeakSessionExistence(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	if _, err := srv.store.Save(&debate.Session{
		ID: "exists-1", Status: debate.SessionCompleted, Topic: "t", Provider: "auto", Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok"},
	}); err != nil {
		t.Fatal(err)
	}
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "127.0.0.1:3497"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	// A bogus token must look the same whether or not the session exists; otherwise
	// the endpoint is an oracle for which ids are present.
	a := get("/api/sessions/exists-1/receipt?st=v1.9999999999.bogus")
	b := get("/api/sessions/missing-1/receipt?st=v1.9999999999.bogus")
	if a.Code != http.StatusForbidden || b.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for both, got %d and %d", a.Code, b.Code)
	}
	if a.Body.String() != b.Body.String() {
		t.Fatalf("responses differ by session existence: %q vs %q", a.Body.String(), b.Body.String())
	}
}
