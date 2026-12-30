package webui

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/magpie"
	"magpie-council/internal/receipt"
	"magpie-council/internal/report"
	"magpie-council/internal/selector"
	"magpie-council/internal/sourcecheck"
	"magpie-council/internal/store"
)

//go:embed dashboard.html
var dashboardHTML string

// HealthProtocol is the daemon contract the Magpie page plugin checks. A service
// that answers /api/health but does not speak this protocol is somebody else's
// process on the port, and adopting it would serve the wrong page.
const HealthProtocol = "council.ui/v1"

// Server serves the quiet spectator & archive Council UI and local JSON API.
// Designed for both Magpie's sandboxed desktop iframe (Origin: null + token auth)
// and direct local browser access (`magpie-council ui`).
type Server struct {
	version    string
	magpieURL  string
	configPath string
	apiToken   string
	gateway    magpie.Gateway
	store      *store.FSStore
	engine     *debate.Engine

	bgCtx    context.Context
	bgCancel context.CancelFunc
	wg       sync.WaitGroup

	runMu      sync.Mutex
	runCancels map[string]context.CancelFunc

	// SSE streams are long-lived and each one polls the store. Without a cap a
	// stray reconnect loop (or a hostile local page) can pin a goroutine and a
	// file read per connection until the daemon runs out of memory.
	sseMu     sync.Mutex
	sseActive int
	sseLimit  int

	// Audit policy the dashboard applies, set by `ui --policy`. Nil means the
	// built-in defaults, which the UI states explicitly rather than silently
	// showing weaker numbers than the CI gate.
	auditMu         sync.RWMutex
	auditPolicy     *debate.AuditPolicy
	auditPolicyPath string
	auditGates      []string

	// Identity for /api/health. A plugin host may adopt a daemon started by
	// another host, so the answer has to say which instance it is talking to.
	instance    string
	startedAt   time.Time
	listenAt    string
	idleTimeout time.Duration
}

// SetSSELimit bounds concurrent event streams. Tests use a small number.
func (s *Server) SetSSELimit(n int) {
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	s.sseLimit = n
}

func (s *Server) acquireSSE() bool {
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	if s.sseLimit > 0 && s.sseActive >= s.sseLimit {
		return false
	}
	s.sseActive++
	return true
}

func (s *Server) releaseSSE() {
	s.sseMu.Lock()
	defer s.sseMu.Unlock()
	if s.sseActive > 0 {
		s.sseActive--
	}
}

// SetIdleTimeout records the configured idle exit so /api/health can explain why
// a daemon disappeared instead of leaving the page to guess.
func (s *Server) SetIdleTimeout(d time.Duration) {
	s.idleTimeout = d
}

// SetListenAddress records the address the daemon actually bound. It is reported
// by /api/health so a page that reached the wrong port can be diagnosed from the
// response alone.
func (s *Server) SetListenAddress(addr string) {
	s.listenAt = addr
}

// SetAuditPolicy makes the dashboard judge sessions with the same policy file the
// CLI uses. Without it the UI falls back to defaults and says so.
func (s *Server) SetAuditPolicy(policy debate.AuditPolicy, path string, gates []string) {
	s.auditMu.Lock()
	defer s.auditMu.Unlock()
	p := policy
	s.auditPolicy = &p
	s.auditPolicyPath = path
	s.auditGates = append([]string(nil), gates...)
}

// baseAuditPolicy returns a copy so callers can add per-session URL resolvers
// without mutating the shared policy.
func (s *Server) baseAuditPolicy() debate.AuditPolicy {
	s.auditMu.RLock()
	defer s.auditMu.RUnlock()
	if s.auditPolicy == nil {
		return debate.AuditPolicy{}
	}
	return *s.auditPolicy
}

// auditPolicyResponse is a JSON-safe projection. debate.AuditPolicy carries
// function fields (URL resolvers) that json.Marshal rejects, so serializing the
// struct directly produced an empty body and a swallowed encode error.
type auditPolicyResponse struct {
	Configured bool                `json:"configured"`
	Path       string              `json:"path,omitempty"`
	Gates      []string            `json:"gates,omitempty"`
	Policy     *auditPolicySummary `json:"policy,omitempty"`
}

type auditPolicySummary struct {
	Strict                   bool     `json:"strict"`
	RequireSignature         bool     `json:"require_signature"`
	RequireSignOff           bool     `json:"require_sign_off"`
	RequireOverrideReason    bool     `json:"require_override_reason"`
	RequireQuorum            bool     `json:"require_quorum"`
	RequireEvidence          bool     `json:"require_evidence"`
	RequireApprovals         bool     `json:"require_signed_approvals"`
	RequireRubric            bool     `json:"require_rubric"`
	MinEvidenceRatio         float64  `json:"min_evidence_ratio,omitempty"`
	RequireDistinctOperators int      `json:"require_distinct_operators,omitempty"`
	OperatorPins             []string `json:"operator_pins,omitempty"`
	RequireURLSources        bool     `json:"require_url_sources"`
}

func summarizeAuditPolicy(p debate.AuditPolicy) auditPolicySummary {
	out := auditPolicySummary{
		Strict:                   p.Strict,
		RequireSignature:         p.RequireSignature,
		RequireSignOff:           p.RequireSignOff,
		RequireOverrideReason:    p.RequireOverrideReason,
		RequireQuorum:            p.RequireQuorum,
		RequireEvidence:          p.RequireEvidence,
		RequireApprovals:         p.RequireApprovals,
		RequireRubric:            p.RequireRubric,
		MinEvidenceRatio:         p.MinEvidenceRatio,
		RequireDistinctOperators: p.RequireDistinctOperators,
		RequireURLSources:        p.RequireURLSources,
	}
	for name := range p.OperatorPins {
		out.OperatorPins = append(out.OperatorPins, name)
	}
	sort.Strings(out.OperatorPins)
	return out
}

func (s *Server) handleAuditPolicy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	s.auditMu.RLock()
	configured := s.auditPolicy != nil
	path := s.auditPolicyPath
	gates := append([]string(nil), s.auditGates...)
	var summary *auditPolicySummary
	if s.auditPolicy != nil {
		projected := summarizeAuditPolicy(*s.auditPolicy)
		summary = &projected
	}
	s.auditMu.RUnlock()

	resp := auditPolicyResponse{Configured: configured, Path: path, Gates: gates, Policy: summary}
	writeJSON(w, http.StatusOK, resp)
}

// New creates a new Web UI & API server.
func New(version, magpieURL string, gw magpie.Gateway, st *store.FSStore, engine *debate.Engine) *Server {
	return NewWithConfig(version, magpieURL, "", gw, st, engine)
}

// NewWithConfig creates a new Web UI & API server with an explicit config file path (useful for tests).
func NewWithConfig(version, magpieURL, configPath string, gw magpie.Gateway, st *store.FSStore, engine *debate.Engine) *Server {
	if engine == nil {
		engine = debate.NewEngine(gw, st)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())
	return &Server{
		version:    version,
		magpieURL:  magpieURL,
		configPath: configPath,
		apiToken:   loadOrCreateUIToken(),
		gateway:    gw,
		store:      st,
		engine:     engine,
		bgCtx:      bgCtx,
		bgCancel:   bgCancel,
		runCancels: make(map[string]context.CancelFunc),
		instance:   newInstanceID(),
		startedAt:  time.Now(),
		sseLimit:   64,
	}
}

// newInstanceID gives the daemon a stable identity for its lifetime, so a
// spectator page and the plugin log can tell two daemons on one machine apart.
func newInstanceID() string {
	b := make([]byte, 4)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// APIToken returns the opaque-origin token expected in X-Council-Token when Origin is "null".
func (s *Server) APIToken() string {
	return s.apiToken
}

// Close cancels running background debates and waits for completion.
func (s *Server) Close() {
	s.bgCancel()
	// Bound the wait: a gateway call that ignores its context must not keep the
	// daemon from exiting on SIGTERM. The process is going away either way.
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
	}
}

// Handler returns the HTTP handler with loopback Host protection (anti-DNS-rebinding)
// and Magpie sandbox-safe CORS & token authentication.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/config", s.withAPIAuth(s.handleConfig))
	mux.HandleFunc("/api/providers", s.withAPIAuth(s.handleProviders))
	mux.HandleFunc("/api/sessions", s.withAPIAuth(s.handleSessions))
	mux.HandleFunc("/api/sessions/", s.handleSessionByID)
	mux.HandleFunc("/api/debates", s.withAPIAuth(s.handleDebates))
	mux.HandleFunc("/api/audit/archive", s.withAPIAuth(s.handleArchiveAudit))
	mux.HandleFunc("/api/audit/policy", s.withAPIAuth(s.handleAuditPolicy))
	return withLoopbackHost(mux)
}

// withLoopbackHost blocks DNS rebinding attacks by allowing only loopback Host headers.
func withLoopbackHost(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isLoopbackHost(r.Host) {
			http.Error(w, "invalid host header", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func isLoopbackHost(rawHost string) bool {
	h := strings.TrimSpace(rawHost)
	if h == "" {
		return false
	}
	host := h
	if parsed, _, err := net.SplitHostPort(h); err == nil {
		host = parsed
	} else {
		host = strings.Trim(h, "[]")
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	// Exact names only: `*.localhost` can be resolved through the system DNS
	// by WebKit before macOS 26, so a hostile network can own x.localhost.
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func (s *Server) withAPIAuth(next http.HandlerFunc) http.HandlerFunc {
	return s.withAuth(false, "GET, POST, PUT, PATCH, DELETE, OPTIONS", true, next, nil)
}

// withScopedAuth authorizes a shareable page. The URL carries either the API
// token (backwards compatible for older links) or a short-lived token bound to
// this one action and session, so a forwarded link cannot be replayed elsewhere.
func (s *Server) withScopedAuth(scope string, next http.HandlerFunc) http.HandlerFunc {
	return s.withAuth(true, "GET, OPTIONS", false, next, func(r *http.Request, got string) bool {
		if tokenEquals(got, s.apiToken) {
			return true
		}
		id, err := sessionIDFromPath(r.URL.Path)
		if err != nil {
			return false
		}
		return verifyScopedToken([]byte(s.apiToken), scope, id, got, time.Now())
	})
}

// withAuth is the single shared authorization core for JSON APIs, HTML reports, and SSE streams.
// queryTokenOK, when non-nil, decides whether a URL-supplied token is acceptable.
func (s *Server) withAuth(allowQueryToken bool, allowMethods string, jsonErrors bool, next http.HandlerFunc, queryTokenOK func(*http.Request, string) bool) http.HandlerFunc {
	deny := func(w http.ResponseWriter, msg string) {
		if jsonErrors {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": msg})
			return
		}
		http.Error(w, msg, http.StatusForbidden)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		gotToken := r.Header.Get("X-Council-Token")
		fromQuery := false
		if gotToken == "" && allowQueryToken {
			gotToken = r.URL.Query().Get("token")
			if gotToken == "" {
				gotToken = r.URL.Query().Get("st") // scoped link token
			}
			fromQuery = gotToken != ""
		}
		validToken := tokenEquals(gotToken, s.apiToken)
		if !validToken && fromQuery && queryTokenOK != nil {
			validToken = queryTokenOK(r, gotToken)
		}

		if origin == "null" {
			w.Header().Set("Access-Control-Allow-Origin", "null")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Council-Token")
			w.Header().Set("Access-Control-Allow-Methods", allowMethods)
			w.Header().Set("Access-Control-Max-Age", "600")
			w.Header().Set("Vary", "Origin")
		}

		if r.Method == http.MethodOptions {
			// A preflight cannot carry a custom header. Only the sandbox and
			// loopback origins may preflight; a remote proxy page is same-origin.
			if origin == "" || origin == "null" || isLoopbackOrigin(origin) {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			deny(w, "cross-origin access denied")
			return
		}

		// Every route but `/`, `/api/health` and the reports that opt into a
		// query token needs the token: a page on another 127.0.0.1 port is a
		// different origin and must not start debates just by being local.
		if !validToken {
			deny(w, "forbidden")
			return
		}
		if origin != "" && origin != "null" && !isLoopbackOrigin(origin) &&
			strings.EqualFold(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site")), "cross-site") {
			deny(w, "cross-origin access denied")
			return
		}
		next(w, r)
	}
}

func isLoopbackOrigin(origin string) bool {
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || u == nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	// Same exact-name rule as the Host check: x.localhost is not trusted.
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func tokenEquals(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// UITokenPath returns where the local UI token lives. It never creates the file,
// so a read-only diagnostic (`doctor`) can report on it safely.
func UITokenPath() string {
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "magpie-council", "ui-token")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".config", "magpie-council", "ui-token")
	}
	return ""
}

func loadOrCreateUIToken() string {
	if env := strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_UI_TOKEN")); env != "" {
		return env
	}
	var tokenPath string
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		tokenPath = filepath.Join(xdg, "magpie-council", "ui-token")
	} else if home, err := os.UserHomeDir(); err == nil && home != "" {
		tokenPath = filepath.Join(home, ".config", "magpie-council", "ui-token")
	}
	if tokenPath != "" {
		if raw, err := os.ReadFile(tokenPath); err == nil {
			if tok := strings.TrimSpace(string(raw)); len(tok) == 64 {
				return tok
			}
		}
		tok := randomHex(32)
		if err := os.MkdirAll(filepath.Dir(tokenPath), 0o755); err == nil {
			// Use O_CREATE|O_EXCL so concurrent first-run processes never overwrite each other's token.
			f, err := os.OpenFile(tokenPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
			if err == nil {
				_, _ = f.WriteString(tok + "\n")
				_ = f.Close()
				return tok
			}
			if os.IsExist(err) {
				if raw, rErr := os.ReadFile(tokenPath); rErr == nil {
					if existing := strings.TrimSpace(string(raw)); len(existing) == 64 {
						return existing
					}
				}
			}
		}
		return tok
	}
	return randomHex(32)
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	cfg, _ := config.Load(s.configPath)
	cfgJSON, _ := json.Marshal(cfg)
	safeCfg := strings.ReplaceAll(string(cfgJSON), "</", `<\/`)
	html := strings.Replace(dashboardHTML, "__COUNCIL_TOKEN_PLACEHOLDER__", s.apiToken, 1)
	html = strings.Replace(html, "__COUNCIL_CONFIG_PLACEHOLDER__", safeCfg, 1)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(html))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") == "null" {
		w.Header().Set("Access-Control-Allow-Origin", "null")
		w.Header().Set("Vary", "Origin")
	}
	idle := ""
	if s.idleTimeout > 0 {
		idle = s.idleTimeout.String()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":           true,
		"idle_timeout": idle,
		"service":      "magpie-council",
		"protocol":     HealthProtocol,
		"version":      s.version,
		"instance":     s.instance,
		"pid":          os.Getpid(),
		"started_at":   s.startedAt.UTC().Format(time.RFC3339),
		"address":      s.listenAt,
		"magpie_url":   s.magpieURL,
	})
}

func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		cfg, err := config.Load(s.configPath)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, cfg)
	case http.MethodPut, http.MethodPost:
		var incoming config.Config
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&incoming); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid config JSON"})
			return
		}
		saved, err := config.Save(s.configPath, incoming)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, saved)
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "GET or PUT required"})
	}
}

func (s *Server) handleProviders(w http.ResponseWriter, r *http.Request) {
	filter := r.URL.Query().Get("provider")
	models, err := s.gateway.ListModels(r.Context())
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	quotas, _ := s.gateway.ListQuotas(r.Context(), true)
	summaries := selector.SummarizeProviders(models, quotas, filter, time.Now())
	writeJSON(w, http.StatusOK, map[string]any{
		"providers": summaries,
	})
}

func (s *Server) handleSessions(w http.ResponseWriter, _ *http.Request) {
	sessions, err := s.store.List(60)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
		return
	}
	type item struct {
		ID               string    `json:"id"`
		Status           string    `json:"status"`
		RunnerActive     bool      `json:"runner_active,omitempty"`
		Orphaned         bool      `json:"orphaned,omitempty"`
		StopReason       string    `json:"stop_reason,omitempty"`
		Topic            string    `json:"topic"`
		Title            string    `json:"title,omitempty"`
		Provider         string    `json:"provider"`
		Mode             string    `json:"mode"`
		Preset           string    `json:"preset"`
		CurrentRound     int       `json:"current_round"`
		RoundsCompleted  int       `json:"rounds_completed"`
		MaxRounds        int       `json:"max_rounds"`
		ProgressMessage  string    `json:"progress_message"`
		EstimatedCostUSD float64   `json:"estimated_cost_usd"`
		CreatedAt        time.Time `json:"created_at"`
		UpdatedAt        time.Time `json:"updated_at"`
	}
	out := make([]item, 0, len(sessions))
	for _, sess := range sessions {
		stopReason := ""
		if sess.Verdict != nil {
			stopReason = sess.Verdict.StopReason
		}
		runnerActive, orphaned := s.sessionLiveness(sess)
		out = append(out, item{
			ID:               sess.ID,
			Status:           sess.Status,
			RunnerActive:     runnerActive,
			Orphaned:         orphaned,
			StopReason:       stopReason,
			Topic:            sess.Topic,
			Title:            sess.Title,
			Provider:         sess.Provider,
			Mode:             sess.Mode,
			Preset:           sess.Preset,
			CurrentRound:     sess.CurrentRound,
			RoundsCompleted:  len(sess.Rounds),
			MaxRounds:        sess.MaxRounds,
			ProgressMessage:  sess.ProgressMessage,
			EstimatedCostUSD: sess.EstimatedCostUSD,
			CreatedAt:        sess.CreatedAt,
			UpdatedAt:        sess.UpdatedAt,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": out})
}

type sessionDetailResponse struct {
	*debate.Session
	RunnerActive    bool                    `json:"runner_active,omitempty"`
	Orphaned        bool                    `json:"orphaned,omitempty"`
	SignatureStatus *debate.SignatureStatus `json:"signature_status,omitempty"`
	ApprovalStatus  *debate.ApprovalSummary `json:"approval_status,omitempty"`
	// URLSourceChecks maps a cited URL to whether its quote was found by an
	// explicit `audit --check-urls` run. Empty when nothing was checked.
	URLSourceChecks map[string]bool `json:"url_source_checks,omitempty"`
	// ReportURL / ReceiptURL carry short-lived scoped tokens, so the page can be
	// opened or forwarded without exposing the API token in the address bar.
	ReportURL  string `json:"report_url,omitempty"`
	ReceiptURL string `json:"receipt_url,omitempty"`
	EventsURL  string `json:"events_url,omitempty"`
}

func (s *Server) sessionDetail(sess *debate.Session, runnerActive, orphaned bool) sessionDetailResponse {
	resp := sessionDetailResponse{Session: sess, RunnerActive: runnerActive, Orphaned: orphaned}
	if sess != nil && sess.Signature != nil {
		status := debate.VerifySession(sess)
		resp.SignatureStatus = &status
	}
	if sess != nil {
		if summary := debate.VerifyApprovals(sess); summary.Total > 0 {
			resp.ApprovalStatus = &summary
		}
		if cache, err := s.store.ReadSourceChecks(sess.ID); err == nil && len(cache.Checks) > 0 {
			resp.URLSourceChecks = cachedURLMatches(cache, sess)
		}
		now := time.Now()
		base := "api/sessions/" + url.PathEscape(sess.ID)
		exp := now.Add(scopedTokenTTL)
		secret := []byte(s.apiToken)
		resp.ReportURL = scopedLinkPath(base+"/report", issueScopedToken(secret, "report", sess.ID, exp))
		resp.ReceiptURL = scopedLinkPath(base+"/receipt", issueScopedToken(secret, "receipt", sess.ID, exp))
		resp.EventsURL = scopedLinkPath(base+"/events", issueScopedToken(secret, "events", sess.ID, exp))
	}
	return resp
}

// cachedURLMatches reduces the cache to URL -> "quote found" for the renderer.
// sourceCheckRefs converts the on-disk cache into the resolver input. Both the
// archive overlay and the single-session panel go through this one function, so
// they cannot drift into disagreeing about the same session.
func sourceCheckRefs(cache sourcecheck.Cache) []debate.SourceCheckRef {
	refs := make([]debate.SourceCheckRef, 0, len(cache.Checks))
	for _, c := range cache.Checks {
		refs = append(refs, debate.SourceCheckRef{
			URL: c.URL, Status: c.Status, Detail: c.Detail, MatchedQuotes: c.MatchedQuotes,
		})
	}
	return refs
}

func cachedURLMatches(cache sourcecheck.Cache, sess *debate.Session) map[string]bool {
	matches := map[string]bool{}
	if sess == nil || sess.Verdict == nil {
		return matches
	}
	quotes := map[string][]string{}
	for _, c := range sess.Verdict.Claims {
		for _, e := range c.Evidence {
			quotes[strings.TrimSpace(e.Source)] = append(quotes[strings.TrimSpace(e.Source)], e.Quote)
		}
	}
	for _, check := range cache.Checks {
		ok := false
		if check.Status == "verified" {
			for _, q := range quotes[check.URL] {
				if check.MatchesQuote(q) {
					ok = true
					break
				}
			}
		}
		matches[check.URL] = ok
	}
	return matches
}

func (s *Server) sessionLiveness(sess *debate.Session) (runnerActive bool, orphaned bool) {
	return s.store.SessionLiveness(sess, time.Now())
}

func (s *Server) handleSessionByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/sessions/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.NotFound(w, r)
		return
	}
	id := parts[0]
	if len(parts) == 2 && parts[1] == "report" {
		s.withScopedAuth("report", func(w http.ResponseWriter, _ *http.Request) {
			html, err := s.store.ReadReportHTML(id)
			if err != nil {
				http.Error(w, err.Error(), http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Referrer-Policy", "no-referrer")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			_, _ = w.Write([]byte(html))
		})(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "events" {
		s.withScopedAuth("events", func(w http.ResponseWriter, r *http.Request) {
			s.streamSessionEvents(w, r, id)
		})(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "cancel" {
		s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
			s.handleCancelSession(w, r, id)
		})(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "retry" {
		s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
			s.handleRetrySeat(w, r, id)
		})(w, r)
		return
	}
	if len(parts) == 4 && parts[1] == "claims" && parts[3] == "note" {
		s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
			s.handleClaimNote(w, r, id, parts[2])
		})(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "adr" {
		s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
			s.handleSessionADR(w, r, id)
		})(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "receipt" {
		// The receipt is a page the operator opens or forwards, not a JSON API,
		// so it accepts a scoped link token like report/events do.
		s.withScopedAuth("receipt", func(w http.ResponseWriter, r *http.Request) {
			s.handleSessionReceipt(w, r, id)
		})(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "audit" {
		s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
			s.handleSessionAudit(w, r, id)
		})(w, r)
		return
	}
	if len(parts) == 3 && parts[1] == "claims" {
		s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
			s.handleClaimDecision(w, r, id, parts[2])
		})(w, r)
		return
	}
	s.withAPIAuth(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPatch:
			s.handleRenameSession(w, r, id)
		case http.MethodDelete:
			s.handleDeleteSession(w, id)
		default:
			sess, err := s.store.Load(id)
			if err != nil {
				switch {
				case errors.Is(err, os.ErrNotExist):
					writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error(), "code": "session_not_found"})
				case errors.Is(err, store.ErrInvalidSessionID):
					writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
				default:
					writeJSON(w, http.StatusInternalServerError, map[string]any{"error": err.Error()})
				}
				return
			}
			runnerActive, orphaned := s.sessionLiveness(sess)
			writeJSON(w, http.StatusOK, s.sessionDetail(sess, runnerActive, orphaned))
		}
	})(w, r)
}

func (s *Server) handleRenameSession(w http.ResponseWriter, r *http.Request, id string) {
	if s.store.IsSessionLocked(id) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "session is running"})
		return
	}
	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return
	}
	sess, err := s.store.Rename(id, body.Title)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, s.sessionDetail(sess, false, false))
}

// handleClaimDecision records a human decision (approve/revise/hold) on one
// claim in a session's verdict ledger. An empty decision clears the override.
func (s *Server) handleClaimDecision(w http.ResponseWriter, r *http.Request, id, claimRef string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var body struct {
		Decision string  `json:"decision"`
		Note     *string `json:"note"`
		Operator string  `json:"operator"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return
	}
	decision, ok := debate.ParseClaimDecision(body.Decision)
	if !ok && strings.TrimSpace(body.Decision) != "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "decision must be approve, revise, or hold"})
		return
	}
	operator := strings.TrimSpace(body.Operator)
	if operator == "" {
		operator = "dashboard"
	}
	sess, err := s.store.SetClaimDecision(id, claimRef, decision, body.Note,
		store.ClaimActionMeta{Operator: operator, Source: "dashboard"})
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, store.ErrClaimNotFound), errors.Is(err, os.ErrNotExist):
			status = http.StatusNotFound
		case errors.Is(err, store.ErrSessionLocked):
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	runnerActive, orphaned := s.sessionLiveness(sess)
	writeJSON(w, http.StatusOK, s.sessionDetail(sess, runnerActive, orphaned))
}

// handleClaimNote updates only the operator note for a claim. Unlike a
// decision update, it never clears or rewrites the judge's recommendation.
func (s *Server) handleClaimNote(w http.ResponseWriter, r *http.Request, id, claimRef string) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	var body struct {
		Note     *string `json:"note"`
		Operator string  `json:"operator"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return
	}
	operator := strings.TrimSpace(body.Operator)
	if operator == "" {
		operator = "dashboard"
	}
	sess, err := s.store.SetClaimNote(id, claimRef, body.Note,
		store.ClaimActionMeta{Operator: operator, Source: "dashboard"})
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, store.ErrClaimNotFound), errors.Is(err, os.ErrNotExist):
			status = http.StatusNotFound
		case errors.Is(err, store.ErrSessionLocked):
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	runnerActive, orphaned := s.sessionLiveness(sess)
	writeJSON(w, http.StatusOK, s.sessionDetail(sess, runnerActive, orphaned))
}

// archiveAuditResponse is the slim projection the archive overlay needs. The
// per-session AuditReport is deliberately dropped: 200 sessions would otherwise
// ship several hundred KB of issues the overlay never renders.
type archiveAuditResponse struct {
	GeneratedAt      time.Time           `json:"generated_at"`
	Limit            int                 `json:"limit"`
	Scanned          int                 `json:"scanned"`
	SkippedRunning   int                 `json:"skipped_running"`
	SkippedCancelled int                 `json:"skipped_cancelled"`
	Sessions         int                 `json:"sessions"`
	Passed           int                 `json:"passed"`
	Failed           int                 `json:"failed"`
	Errors           int                 `json:"errors"`
	Warnings         int                 `json:"warnings"`
	Entries          []archiveAuditEntry `json:"entries"`
}

type archiveAuditEntry struct {
	SessionID string    `json:"session_id"`
	Topic     string    `json:"topic,omitempty"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at,omitempty"`
	OK        bool      `json:"ok"`
	Errors    int       `json:"errors"`
	Warnings  int       `json:"warnings"`
	Auditable bool      `json:"auditable"`
}

// handleArchiveAudit audits the stored archive for the archive-health overlay.
//
// It audits session by session instead of calling debate.AuditBatch: that helper
// takes one policy for every session, while the single-session panel derives
// RequireRubric from each session's own criteria. Sharing one policy would make
// the overlay and the panel disagree about the same session, which would destroy
// trust in the whole audit feature.
func (s *Server) handleArchiveAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	rawLimit := strings.TrimSpace(r.URL.Query().Get("limit"))
	limit := 30
	if rawLimit == "0" {
		limit = 0
	} else if raw := rawLimit; raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			http.Error(w, "limit must be a number", http.StatusBadRequest)
			return
		}
		limit = n
	}
	if limit < 0 {
		http.Error(w, "limit must be >= 0", http.StatusBadRequest)
		return
	}
	// Match the CLI: 0 means "all", capped to keep the response bounded.
	if limit == 0 {
		limit = 200
	}
	if limit > 200 {
		limit = 200
	}
	strict := r.URL.Query().Get("strict") == "1" || strings.EqualFold(r.URL.Query().Get("strict"), "true")

	sessions, err := s.store.List(0)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	resp := archiveAuditResponse{GeneratedAt: time.Now().UTC(), Limit: limit, Entries: []archiveAuditEntry{}}
	auditable := make([]*debate.Session, 0, len(sessions))
	for _, sess := range sessions {
		switch sess.Status {
		case debate.SessionCompleted, debate.SessionFailed:
			auditable = append(auditable, sess)
		case debate.SessionRunning:
			// A running debate always fails "not completed" + "no verdict". Counting
			// it would leave the badge permanently red with nothing actually wrong.
			resp.SkippedRunning++
		case debate.SessionCancelled:
			// Same reasoning: cancelled on purpose, no verdict to judge.
			resp.SkippedCancelled++
		}
	}
	resp.Scanned = len(auditable)
	if len(auditable) > limit {
		auditable = auditable[:limit]
	}

	for _, sess := range auditable {
		archivePolicy := s.baseAuditPolicy()
		archivePolicy.RequireRubric = archivePolicy.RequireRubric || len(sess.Criteria) > 0
		if strict {
			archivePolicy.Strict = true
		}
		if cache, err := s.store.ReadSourceChecks(sess.ID); err == nil && len(cache.Checks) > 0 {
			archivePolicy.URLSourceMatches, archivePolicy.URLSourceFailure =
				debate.URLSourceResolver(sourceCheckRefs(cache))
		}
		report := debate.AuditSession(sess, archivePolicy)
		entry := archiveAuditEntry{
			SessionID: sess.ID,
			Topic:     strings.TrimSpace(sess.Topic),
			Status:    sess.Status,
			CreatedAt: sess.CreatedAt,
			OK:        report.OK,
			Auditable: sess.Verdict != nil,
		}
		for _, issue := range report.Issues {
			switch issue.Severity {
			case debate.AuditError:
				entry.Errors++
			case debate.AuditWarning:
				entry.Warnings++
			}
		}
		resp.Sessions++
		resp.Errors += entry.Errors
		resp.Warnings += entry.Warnings
		if entry.OK {
			resp.Passed++
		} else {
			resp.Failed++
		}
		resp.Entries = append(resp.Entries, entry)
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleSessionReceipt renders the same receipt page as `bundle verify --html`,
// but straight from the store. The page states that it was generated live, not
// from a hash-verified bundle, so it can never be mistaken for a checked artifact.
func (s *Server) handleSessionReceipt(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, err := s.store.Load(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	lang := r.URL.Query().Get("lang")

	policy := s.baseAuditPolicy()
	policy.RequireRubric = policy.RequireRubric || len(sess.Criteria) > 0
	if cache, err := s.store.ReadSourceChecks(sess.ID); err == nil && len(cache.Checks) > 0 {
		policy.URLSourceMatches, policy.URLSourceFailure =
			debate.URLSourceResolver(sourceCheckRefs(cache))
	}
	report := debate.AuditSession(sess, policy)
	status := debate.VerifySession(sess)

	// Snapshot the policy fields under the lock; a concurrent SetAuditPolicy would
	// otherwise race with this read.
	s.auditMu.RLock()
	gates := append([]string(nil), s.auditGates...)
	hasPolicy := s.auditPolicy != nil
	s.auditMu.RUnlock()

	view := receipt.View{
		// Status must come from the session, not from the audit report: the audit
		// hard-codes "running" into its own Status field for a live debate, so a
		// receipt built from it would call an in-progress run a failed audit.
		Status:      sess.Status,
		SessionID:   sess.ID,
		Topic:       sess.Topic,
		CreatedAt:   sess.CreatedAt,
		ToolVersion: s.version,
		Audit:       report,
		Signature:   status,
		Approvals:   debate.VerifyApprovals(sess),
		Verified:    false,
		PolicyGates: gates,
		Language:    lang,
	}
	if hasPolicy {
		view.PolicyVersion = "1"
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Disposition", fmt.Sprintf("inline; filename=%q", "receipt-"+sess.ID+".html"))
	_, _ = w.Write([]byte(receipt.Render(view)))
}

// handleSessionAudit returns the audit report for one session. It is read-only;
// operators use it to inspect evidence/signature/sign-off gaps without a CLI.
func (s *Server) handleSessionAudit(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	sess, err := s.store.Load(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}
	strict := r.URL.Query().Get("strict") == "1" || strings.EqualFold(r.URL.Query().Get("strict"), "true")
	lang := r.URL.Query().Get("lang")
	// The dashboard never fetches: it only reuses URL checks the operator already
	// ran with `magpie-council audit --check-urls`.
	panelPolicy := s.baseAuditPolicy()
	panelPolicy.RequireRubric = panelPolicy.RequireRubric || len(sess.Criteria) > 0
	if strict {
		panelPolicy.Strict = true
	}
	if r.URL.Query().Get("use_cached_urls") == "1" {
		if cache, err := s.store.ReadSourceChecks(sess.ID); err == nil && len(cache.Checks) > 0 {
			// Judge each citation by its own quote, never by "this URL was fetched".
			panelPolicy.URLSourceMatches, panelPolicy.URLSourceFailure =
				debate.URLSourceResolver(sourceCheckRefs(cache))
		}
	}
	report := debate.AuditSession(sess, panelPolicy)
	writeJSON(w, http.StatusOK, struct {
		debate.AuditReport
		Markdown string               `json:"markdown,omitempty"`
		Remedies []debate.RemedyEntry `json:"remedies,omitempty"`
	}{report, debate.FormatAuditMarkdown(report, lang), debate.RemedyList(report, lang)})
}

// handleSessionADR returns the ADR Markdown for a session, using the same
// renderer as `magpie-council export` so dashboard and CLI never drift.
func (s *Server) handleSessionADR(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
		return
	}
	sess, err := s.store.Load(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	lang := strings.TrimSpace(r.URL.Query().Get("lang"))
	if lang == "" {
		cfg, _ := config.Load("")
		lang = cfg.EffectiveLanguage()
	}
	doc := report.RenderADR(sess, lang)
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"adr-%s.md\"", id))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(doc))
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, id string) {
	if s.store.IsSessionLocked(id) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "session is running"})
		return
	}
	if err := s.store.Delete(id); err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]any{"error": err.Error()})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) streamSessionEvents(w http.ResponseWriter, r *http.Request, id string) {
	if !s.acquireSSE() {
		w.Header().Set("Retry-After", "5")
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"error": "too many open event streams; close a page and retry",
		})
		return
	}
	defer s.releaseSSE()

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	sess, err := s.store.Load(id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sendSnapshot := func(cur *debate.Session, eventID string) bool {
		runnerActive, orphaned := s.sessionLiveness(cur)
		payload, mErr := json.Marshal(s.sessionDetail(cur, runnerActive, orphaned))
		if mErr != nil {
			return false
		}
		if eventID != "" {
			if _, wErr := fmt.Fprintf(w, "id: %s\n", eventID); wErr != nil {
				return false
			}
		}
		if _, wErr := fmt.Fprintf(w, "event: session\ndata: %s\n\n", payload); wErr != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	lastSig := s.store.SessionModSig(id)
	_, lastOrphaned := s.sessionLiveness(sess)
	if lastEventID := strings.TrimSpace(r.Header.Get("Last-Event-ID")); lastEventID == "" || lastEventID != lastSig || sess.Status != debate.SessionRunning {
		if !sendSnapshot(sess, lastSig) {
			return
		}
	}
	if sess.Status != debate.SessionRunning {
		_, _ = fmt.Fprint(w, "event: done\ndata: {}\n\n")
		flusher.Flush()
		return
	}

	pollTicker := time.NewTicker(350 * time.Millisecond)
	defer pollTicker.Stop()
	pingTicker := time.NewTicker(15 * time.Second)
	defer pingTicker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.bgCtx.Done():
			return
		case <-pingTicker.C:
			if _, wErr := fmt.Fprint(w, ": ping\n\n"); wErr != nil {
				return
			}
			flusher.Flush()
		case <-pollTicker.C:
			sig := s.store.SessionModSig(id)
			locked := s.store.IsSessionLocked(id)
			if sig == lastSig && !(!locked && !lastOrphaned) {
				continue
			}
			updated, loadErr := s.store.Load(id)
			if loadErr != nil {
				continue
			}
			_, nowOrphaned := s.sessionLiveness(updated)
			if sig == lastSig && nowOrphaned == lastOrphaned {
				continue
			}
			lastSig = sig
			lastOrphaned = nowOrphaned
			if !sendSnapshot(updated, sig) {
				return
			}
			if updated.Status != debate.SessionRunning {
				_, _ = fmt.Fprint(w, "event: done\ndata: {}\n\n")
				flusher.Flush()
				return
			}
		}
	}
}

type startDebateRequest struct {
	SessionID      string   `json:"session_id"`
	FollowUp       string   `json:"follow_up"`
	Topic          string   `json:"topic"`
	Provider       string   `json:"provider"`
	AllModels      bool     `json:"all_models"`
	Seats          int      `json:"seats"`
	Context        string   `json:"context"`
	HostPosition   string   `json:"host_position"`
	GitDiff        string   `json:"git_diff"`
	RepoDir        string   `json:"repo_dir"`
	Models         []string `json:"models"`
	Mode           string   `json:"mode"`
	Preset         string   `json:"preset"`
	DevilAdvocate  bool     `json:"devil_advocate"`
	Stances        []string `json:"stances"`
	CostPreference string   `json:"cost_preference"`
	MaxRounds      int      `json:"max_rounds"`
	JudgeModel     string   `json:"judge_model"`
}

func (s *Server) handleDebates(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var req startDebateRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return
	}

	cfg, _ := config.Load(s.configPath)

	var sess *debate.Session
	var err error

	if sid := strings.TrimSpace(req.SessionID); sid != "" {
		sess, err = s.store.Load(sid)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
			return
		}
		if err := s.engine.PrepareContinuation(sess, req.FollowUp, req.MaxRounds); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	} else {
		if strings.TrimSpace(req.Topic) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "topic is required"})
			return
		}
		if strings.TrimSpace(req.Provider) == "" && len(req.Models) == 0 {
			req.Provider = cfg.Provider
		}
		if strings.TrimSpace(req.Mode) == "" {
			req.Mode = cfg.Mode
		}
		if strings.TrimSpace(req.Preset) == "" {
			req.Preset = cfg.Preset
		}
		if strings.TrimSpace(req.CostPreference) == "" {
			req.CostPreference = cfg.CostPreference
		}
		if req.MaxRounds <= 0 {
			req.MaxRounds = cfg.DefaultMaxRoundsFor(req.Mode)
		}

		models, mErr := s.gateway.ListModels(r.Context())
		if mErr != nil {
			writeJSON(w, http.StatusBadGateway, map[string]any{"error": mErr.Error()})
			return
		}
		quotas, _ := s.gateway.ListQuotas(r.Context(), true)
		sel, sErr := selector.Select(models, quotas, selector.Options{
			Provider:       req.Provider,
			Models:         req.Models,
			Mode:           req.Mode,
			Preset:         req.Preset,
			CostPreference: req.CostPreference,
			Seats:          req.Seats,
			AllModels:      req.AllModels,
			JudgeModel:     req.JudgeModel,
			Stances:        req.Stances,
			DevilAdvocate:  req.DevilAdvocate,
			Now:            time.Now(),
		})
		if sErr != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": sErr.Error()})
			return
		}
		sess, err = s.engine.NewInitialSession(debate.RunRequest{
			Topic:        req.Topic,
			Context:      req.Context,
			HostPosition: req.HostPosition,
			GitDiff:      req.GitDiff,
			RepoDir:      req.RepoDir,
			Selection:    sel,
			MaxRounds:    req.MaxRounds,
		})
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return
		}
	}

	unlock, lockErr := s.store.TryLockSession(sess.ID)
	if lockErr != nil {
		status := http.StatusInternalServerError
		if errors.Is(lockErr, store.ErrSessionLocked) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": lockErr.Error()})
		return
	}
	if _, saveErr := s.store.Save(sess); saveErr != nil {
		unlock()
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": fmt.Sprintf("save session: %v", saveErr)})
		return
	}

	sessionID := sess.ID
	timeout := s.engine.AsyncRunTimeout(sess)
	runCtx, cancel := context.WithTimeout(s.bgCtx, timeout)
	s.runMu.Lock()
	s.runCancels[sessionID] = cancel
	s.runMu.Unlock()
	s.wg.Add(1)
	go func(active *debate.Session, release func(), ctx context.Context, cancelRun context.CancelFunc) {
		defer s.wg.Done()
		defer release()
		defer cancelRun()
		defer func() {
			s.runMu.Lock()
			delete(s.runCancels, active.ID)
			s.runMu.Unlock()
		}()
		_, _ = s.engine.RunSessionLocked(ctx, active, nil)
	}(sess, unlock, runCtx, cancel)

	writeJSON(w, http.StatusAccepted, map[string]any{
		"session_id": sessionID,
		"status":     debate.SessionRunning,
	})
}

func (s *Server) handleCancelSession(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	s.runMu.Lock()
	cancel := s.runCancels[id]
	s.runMu.Unlock()
	if cancel == nil {
		writeJSON(w, http.StatusConflict, map[string]any{"error": "session is not running"})
		return
	}
	cancel()
	writeJSON(w, http.StatusAccepted, map[string]any{"session_id": id, "status": "cancelling"})
}

func (s *Server) handleRetrySeat(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	var body struct {
		SeatLabel string `json:"seat_label"`
		Round     int    `json:"round"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10)).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return
	}
	if strings.TrimSpace(body.SeatLabel) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "seat_label is required"})
		return
	}
	unlock, lockErr := s.store.TryLockSession(id)
	if lockErr != nil {
		status := http.StatusInternalServerError
		if errors.Is(lockErr, store.ErrSessionLocked) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]any{"error": lockErr.Error()})
		return
	}
	defer unlock()

	sess, err := s.store.Load(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": err.Error()})
		return
	}
	runTimeout := s.engine.AsyncRunTimeout(sess)
	ctx, cancel := context.WithTimeout(s.bgCtx, runTimeout)
	defer cancel()
	retried, err := s.engine.RetrySeat(ctx, sess, body.SeatLabel, body.Round)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			status = http.StatusGatewayTimeout
		}
		writeJSON(w, status, map[string]any{"error": err.Error(), "session": retried})
		return
	}
	writeJSON(w, http.StatusOK, s.sessionDetail(retried, false, false))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
