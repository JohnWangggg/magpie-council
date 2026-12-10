package webui

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/magpie"
	"magpie-council/internal/store"
)

type stubGateway struct{}

func (s *stubGateway) ListModels(context.Context) ([]magpie.Model, error) {
	return []magpie.Model{
		{ID: "openai/gpt-5-mini", OwnedBy: "openai"},
		{ID: "anthropic/claude-sonnet-4", OwnedBy: "anthropic"},
		{ID: "deepseek/deepseek-chat", OwnedBy: "deepseek"},
	}, nil
}
func (s *stubGateway) ListQuotas(context.Context, bool) ([]magpie.QuotaEntry, error) { return nil, nil }
func (s *stubGateway) ChatCompletion(_ context.Context, req magpie.ChatRequest, _ string) (*magpie.ChatResponse, error) {
	sys := req.Messages[0].Content
	switch {
	case strings.Contains(sys, "Round 1"):
		return &magpie.ChatResponse{Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
			Content: `{"core_position":"ok","key_risks":["r"],"assumptions":["a"]}`,
		}}}}, nil
	case strings.Contains(sys, "Round 2/"):
		return &magpie.ChatResponse{Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
			Content: `{"target":"Participant A","critique":"c","revision":"rev","status":"CONVERGE","confidence":8,"peer_ranking":["Participant B","Participant C"]}`,
		}}}}, nil
	default:
		return &magpie.ChatResponse{Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
			Content: `{"summary":"verdict ok","consensus":["k1"],"disagreements":[],"recommendations":["rec1"]}`,
		}}}}, nil
	}
}

func TestWebUIEndpointsSandboxCORSAndConfig(t *testing.T) {
	st, err := store.NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cfgPath := t.TempDir() + "/config.json"
	gw := &stubGateway{}
	eng := debate.NewEngine(gw, st, debate.WithCallTimeouts(5*time.Second, 5*time.Second), debate.WithHeartbeatInterval(0))
	srv := NewWithConfig("test-0.2.1", "http://127.0.0.1:3425", cfgPath, gw, st, eng)
	defer srv.Close()
	h := srv.Handler()

	localReq := func(method, path string, body *bytes.Buffer) *http.Request {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, "http://127.0.0.1:3497"+path, body)
		} else {
			r = httptest.NewRequest(method, "http://127.0.0.1:3497"+path, nil)
		}
		return r
	}
	authed := func(method, path string, body *bytes.Buffer) *http.Request {
		r := localReq(method, path, body)
		r.Header.Set("X-Council-Token", srv.APIToken())
		return r
	}

	// 0. DNS rebinding protection: only exact loopback Host names are accepted.
	rec := httptest.NewRecorder()
	for _, badHost := range []string{
		"evil.example:3497",
		"x.localhost:3497",
		"wails.localhost:3497",
	} {
		badReq := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:3497/", nil)
		badReq.Host = badHost
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, badReq)
		if rec.Code != http.StatusForbidden {
			t.Errorf("Host %q got %d, want 403", badHost, rec.Code)
		}
	}
	for _, goodHost := range []string{
		"127.0.0.1:3497",
		"localhost:9999",
		"[::1]:3497",
	} {
		goodReq := authed(http.MethodGet, "/api/health", nil)
		goodReq.Host = goodHost
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, goodReq)
		if rec.Code != http.StatusOK {
			t.Errorf("Host %q got %d, want 200", goodHost, rec.Code)
		}
	}

	// 1. Index HTML injects token, sets Referrer-Policy: no-referrer, and renders cleanly.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, localReq(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), srv.APIToken()) || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("GET / failed: code=%d ref=%q", rec.Code, rec.Header().Get("Referrer-Policy"))
	}

	// 2. Magpie sandboxed iframe (Origin: null) without token must get 403; with token must get 200 + ACAO: null!
	noTokReq := localReq(http.MethodGet, "/api/sessions", nil)
	noTokReq.Header.Set("Origin", "null")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, noTokReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("Origin: null without token got %d, want 403", rec.Code)
	}

	preflightReq := localReq(http.MethodOptions, "/api/config", nil)
	preflightReq.Header.Set("Origin", "null")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, preflightReq)
	if rec.Code != http.StatusNoContent || rec.Header().Get("Access-Control-Allow-Origin") != "null" {
		t.Fatalf("OPTIONS preflight failed: code=%d acao=%q", rec.Code, rec.Header().Get("Access-Control-Allow-Origin"))
	}

	okSandboxReq := localReq(http.MethodGet, "/api/config", nil)
	okSandboxReq.Header.Set("Origin", "null")
	okSandboxReq.Header.Set("X-Council-Token", srv.APIToken())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, okSandboxReq)
	if rec.Code != http.StatusOK || rec.Header().Get("Access-Control-Allow-Origin") != "null" {
		t.Fatalf("Origin: null with valid token failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Foreign origin & untokened cross-site API requests must be blocked.
	evilReq := localReq(http.MethodGet, "/api/sessions", nil)
	evilReq.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, evilReq)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("foreign Origin got %d, want 403", rec.Code)
	}
	crossSiteAPI := localReq(http.MethodGet, "/api/sessions", nil)
	crossSiteAPI.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, crossSiteAPI)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site API without token got %d, want 403", rec.Code)
	}

	// 3. PUT /api/config persists defaults cleanly.
	putReq := authed(http.MethodPut, "/api/config", bytes.NewBufferString(`{"provider":"workbuddy","mode":"deep","preset":"security","cost_preference":"subscription_first","fast_max_rounds":2,"deep_max_rounds":4,"heartbeat_seconds":10,"language":"en"}`))
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, putReq)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"workbuddy"`) {
		t.Fatalf("PUT /api/config failed: %d %s", rec.Code, rec.Body.String())
	}

	// 4. Start debate via POST /api/debates.
	body := bytes.NewBufferString(`{"topic":"Web UI test","provider":"auto","mode":"fast","max_rounds":2}`)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authed(http.MethodPost, "/api/debates", body))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("POST /api/debates failed: %d %s", rec.Code, rec.Body.String())
	}
	var started struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &started); err != nil || started.SessionID == "" {
		t.Fatalf("invalid start response: %s", rec.Body.String())
	}

	srv.wg.Wait()

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authed(http.MethodGet, "/api/sessions/"+started.SessionID+"/report", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "verdict ok") {
		t.Fatalf("GET /api/sessions/{id}/report failed: %d", rec.Code)
	}

	// 5. Strict loopback Origin parsing & /report auth checks.
	for _, badOrigin := range []string{
		"http://127.0.0.1.evil.com",
		"http://127.0.0.1:80@evil.com",
		"http://localhost:80.evil.com",
		"http://localhost:3497/extra",
		"http://wails.localhost",
		"http://x.localhost:3497",
		"javascript://127.0.0.1",
	} {
		req := localReq(http.MethodGet, "/api/sessions", nil)
		req.Header.Set("Origin", badOrigin)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("Origin %q got %d, want 403", badOrigin, rec.Code)
		}
	}
	// A page on another loopback port is a different origin: no token, no API.
	siblingNoTok := localReq(http.MethodPost, "/api/debates", nil)
	siblingNoTok.Header.Set("Origin", "http://127.0.0.1:3499")
	siblingNoTok.Header.Set("Content-Type", "text/plain")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, siblingNoTok)
	if rec.Code != http.StatusForbidden {
		t.Errorf("loopback port 3499 without token got %d, want 403", rec.Code)
	}
	samePortNoTok := localReq(http.MethodGet, "/api/config", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, samePortNoTok)
	if rec.Code != http.StatusForbidden {
		t.Errorf("no Origin and no token got %d, want 403", rec.Code)
	}
	for _, goodOrigin := range []string{
		"http://127.0.0.1:3497",
		"http://localhost:3000",
		"http://[::1]:3497",
	} {
		req := authed(http.MethodGet, "/api/sessions", nil)
		req.Header.Set("Origin", goodOrigin)
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Errorf("valid loopback Origin %q got %d, want 200", goodOrigin, rec.Code)
		}
	}

	// Remote `magpie web` reverse-proxy origin: allowed with valid token + same-origin, blocked without token or if cross-site.
	remoteOK := localReq(http.MethodGet, "/api/sessions", nil)
	remoteOK.Header.Set("Origin", "https://magpie.example.ts.net:3425")
	remoteOK.Header.Set("Sec-Fetch-Site", "same-origin")
	remoteOK.Header.Set("X-Council-Token", srv.APIToken())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, remoteOK)
	if rec.Code != http.StatusOK {
		t.Errorf("remote magpie web Origin with valid token + same-origin got %d, want 200", rec.Code)
	}

	remoteCrossSite := localReq(http.MethodGet, "/api/sessions", nil)
	remoteCrossSite.Header.Set("Origin", "https://evil.example")
	remoteCrossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	remoteCrossSite.Header.Set("X-Council-Token", srv.APIToken())
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, remoteCrossSite)
	if rec.Code != http.StatusForbidden {
		t.Errorf("remote Origin with cross-site got %d, want 403", rec.Code)
	}

	// /report rejects Origin: null without token, foreign Origin, and untokened cross-site navigation.
	repNullNoTok := localReq(http.MethodGet, "/api/sessions/"+started.SessionID+"/report", nil)
	repNullNoTok.Header.Set("Origin", "null")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, repNullNoTok)
	if rec.Code != http.StatusForbidden {
		t.Errorf("/report Origin: null without token got %d, want 403", rec.Code)
	}

	repCrossSite := localReq(http.MethodGet, "/api/sessions/"+started.SessionID+"/report", nil)
	repCrossSite.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, repCrossSite)
	if rec.Code != http.StatusForbidden {
		t.Errorf("/report Sec-Fetch-Site: cross-site without token got %d, want 403", rec.Code)
	}

	// /report succeeds with Origin: null + ?token=... (Magpie sandbox iframe link).
	repNullWithTok := localReq(http.MethodGet, "/api/sessions/"+started.SessionID+"/report?token="+srv.APIToken(), nil)
	repNullWithTok.Header.Set("Origin", "null")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, repNullWithTok)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("/report Origin: null with ?token= got code=%d cc=%q ref=%q", rec.Code, rec.Header().Get("Cache-Control"), rec.Header().Get("Referrer-Policy"))
	}

	// 6. SSE live stream endpoint (/api/sessions/{id}/events) enforces auth and emits id + session + done events.
	sseDenied := localReq(http.MethodGet, "/api/sessions/"+started.SessionID+"/events", nil)
	sseDenied.Header.Set("Origin", "null")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, sseDenied)
	if rec.Code != http.StatusForbidden {
		t.Errorf("SSE Origin: null without token got %d, want 403", rec.Code)
	}

	sseOK := localReq(http.MethodGet, "/api/sessions/"+started.SessionID+"/events?token="+srv.APIToken(), nil)
	sseOK.Header.Set("Origin", "null")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, sseOK)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("SSE with token failed: code=%d ct=%q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if !strings.Contains(rec.Body.String(), "id: ") || !strings.Contains(rec.Body.String(), "event: session\n") || !strings.Contains(rec.Body.String(), "event: done\n") {
		t.Errorf("SSE body missing expected events:\n%s", rec.Body.String())
	}

	// 7. Orphaned running session detection (running status without flock and stale UpdatedAt).
	orphanSess := &debate.Session{
		ID:        "20261203-010000-orph1234",
		Status:    debate.SessionRunning,
		Topic:     "Orphaned test",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 3,
		CreatedAt: time.Now().Add(-5 * time.Minute),
		UpdatedAt: time.Now().Add(-2 * time.Minute),
	}
	if _, err := st.Save(orphanSess); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authed(http.MethodGet, "/api/sessions/"+orphanSess.ID, nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"orphaned":true`) {
		t.Errorf("expected orphaned:true for unlocked stale running session, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 8. POST /api/debates returns 409 Conflict if session lock is already held.
	unlock, err := st.TryLockSession(started.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	dupBody := bytes.NewBufferString(`{"session_id":"` + started.SessionID + `","follow_up":"dup"}`)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authed(http.MethodPost, "/api/debates", dupBody))
	if rec.Code != http.StatusBadRequest && rec.Code != http.StatusConflict {
		t.Errorf("expected 400/409 for locked concurrent continuation, got %d %s", rec.Code, rec.Body.String())
	}
}

type slowStubGateway struct {
	stubGateway
	delay time.Duration
}

func (s *slowStubGateway) ChatCompletion(ctx context.Context, req magpie.ChatRequest, sid string) (*magpie.ChatResponse, error) {
	time.Sleep(s.delay)
	return s.stubGateway.ChatCompletion(ctx, req, sid)
}

func TestWebUILiveSSEStreamsRunningDebateEndToEnd(t *testing.T) {
	st, err := store.NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	gw := &slowStubGateway{delay: 120 * time.Millisecond}
	eng := debate.NewEngine(gw, st, debate.WithCallTimeouts(5*time.Second, 5*time.Second), debate.WithHeartbeatInterval(0))
	srv := NewWithConfig("test-0.2.4", "http://127.0.0.1:3425", t.TempDir()+"/config.json", gw, st, eng)
	defer srv.Close()

	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Start a debate with all_models=true.
	startReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/debates",
		bytes.NewBufferString(`{"topic":"Live SSE spectator test","provider":"auto","all_models":true,"mode":"fast","max_rounds":2}`))
	startReq.Header.Set("Content-Type", "application/json")
	startReq.Header.Set("X-Council-Token", srv.APIToken())
	resp, err := http.DefaultClient.Do(startReq)
	if err != nil {
		t.Fatalf("POST /api/debates: %v", err)
	}
	var started struct {
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&started); err != nil || started.SessionID == "" {
		t.Fatalf("decode start response: %v", err)
	}
	resp.Body.Close()

	// Connect SSE client and verify multiple live session events stream in until done.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/sessions/"+started.SessionID+"/events?token="+srv.APIToken(), nil)
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET SSE: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status = %d, want 200", sseResp.StatusCode)
	}

	scanner := bufio.NewScanner(sseResp.Body)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	sessionEvents := 0
	sawRunning := false
	sawCompleted := false
	sawDone := false
	var lastEvent string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			lastEvent = strings.TrimSpace(strings.TrimPrefix(line, "event: "))
			if lastEvent == "done" {
				sawDone = true
			}
			continue
		}
		if strings.HasPrefix(line, "data: ") && lastEvent == "session" {
			sessionEvents++
			var snap struct {
				Status       string `json:"status"`
				RunnerActive bool   `json:"runner_active"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &snap); err == nil {
				if snap.Status == debate.SessionRunning {
					sawRunning = true
				}
				if snap.Status == debate.SessionCompleted {
					sawCompleted = true
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("SSE read error: %v", err)
	}
	if sessionEvents < 2 || !sawRunning || !sawCompleted || !sawDone {
		t.Fatalf("expected live SSE progression (running -> completed -> done), got events=%d running=%v completed=%v done=%v",
			sessionEvents, sawRunning, sawCompleted, sawDone)
	}
}

// The dashboard must surface a stale signature with the exact re-sign command,
// not just a badge. Guard the markup and the present && !valid gate.
func TestDashboardHasStaleSignatureResignHint(t *testing.T) {
	for _, want := range []string{
		`id="sigStaleHint"`,
		`id="copySignCmdBtn"`,
		"`magpie-council sign ${s.id}`",
		"signatureStaleTitle",
		"signatureStaleHint",
		"signatureStaleKeyHint",
	} {
		if !strings.Contains(dashboardHTML, want) {
			t.Errorf("dashboard.html missing %q", want)
		}
	}
	if !strings.Contains(dashboardHTML, "s.signature_status.present && !s.signature_status.valid") {
		t.Error("dashboard.html does not gate the re-sign hint on an invalid signature")
	}
}

func TestHealthReportsIdentityAndIdleTimeout(t *testing.T) {
	srv, h := newTestServer(t, &stubGateway{}, 5*time.Second)
	srv.SetListenAddress("127.0.0.1:3493")
	srv.SetIdleTimeout(20 * time.Minute)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req.Host = "127.0.0.1:3493"
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("health: %d", rec.Code)
	}
	var got struct {
		Service     string `json:"service"`
		Protocol    string `json:"protocol"`
		Instance    string `json:"instance"`
		PID         int    `json:"pid"`
		Address     string `json:"address"`
		IdleTimeout string `json:"idle_timeout"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Service != "magpie-council" || got.Protocol != HealthProtocol {
		t.Fatalf("identity = %+v", got)
	}
	if got.Instance == "" || got.PID == 0 || got.Address != "127.0.0.1:3493" {
		t.Fatalf("identity fields = %+v", got)
	}
	if got.IdleTimeout != "20m0s" {
		t.Fatalf("idle timeout = %q", got.IdleTimeout)
	}
}
