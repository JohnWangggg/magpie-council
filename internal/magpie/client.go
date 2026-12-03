package magpie

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	DefaultBaseURL         = "http://127.0.0.1:3425"
	defaultMetadataTimeout = 12 * time.Second
	defaultRouteTimeout    = 3 * time.Second
	defaultChatTimeout     = 150 * time.Second
	maxErrorBodyBytes      = 4096
)

// Gateway defines the Magpie HTTP operations used by selector and debate engine.
type Gateway interface {
	ListModels(ctx context.Context) ([]Model, error)
	ListQuotas(ctx context.Context, keptOnly bool) ([]QuotaEntry, error)
	ChatCompletion(ctx context.Context, req ChatRequest, sessionID string) (*ChatResponse, error)
}

// RouteInspector is an optional Gateway extension for Magpie's /v1/magpie/route endpoint.
type RouteInspector interface {
	GetRoute(ctx context.Context, sessionID string) (*RouteResponse, error)
}

// LimitInspector is an optional Gateway extension for Magpie's /v1/magpie/limit endpoint.
type LimitInspector interface {
	GetLimit(ctx context.Context) (*LimitInfo, error)
}

// Config configures a Magpie HTTP client.
type Config struct {
	BaseURL    string
	APIKey     string
	HTTPClient *http.Client
}

// DiscoverBaseURL resolves the active Magpie gateway URL in priority order:
// 1. MAGPIE_BASE_URL
// 2. MAGPIE_ADDR
// 3. Running Magpie gateway.json (~/.config/magpie/gateway.json)
// 4. Default http://127.0.0.1:3425
func DiscoverBaseURL() string {
	if envURL := strings.TrimSpace(os.Getenv("MAGPIE_BASE_URL")); envURL != "" {
		return normalizeBaseURL(envURL)
	}
	if envAddr := strings.TrimSpace(os.Getenv("MAGPIE_ADDR")); envAddr != "" {
		return normalizeBaseURL(ensureScheme(envAddr))
	}
	if addr := readGatewayJSONAddr(); addr != "" {
		return normalizeBaseURL(ensureScheme(addr))
	}
	return DefaultBaseURL
}

func readGatewayJSONAddr() string {
	candidates := []string{}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		candidates = append(candidates, filepath.Join(xdg, "magpie", "gateway.json"))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".config", "magpie", "gateway.json"))
	}
	for _, path := range candidates {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var info struct {
			Addr string `json:"addr"`
			URL  string `json:"url"`
		}
		if json.Unmarshal(raw, &info) != nil {
			continue
		}
		if strings.TrimSpace(info.URL) != "" {
			return strings.TrimSpace(info.URL)
		}
		if strings.TrimSpace(info.Addr) != "" {
			return strings.TrimSpace(info.Addr)
		}
	}
	return ""
}

func ensureScheme(addr string) string {
	s := strings.TrimSpace(addr)
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") {
		return s
	}
	return "http://" + s
}

// ConfigFromEnv builds Config using env vars and automatic gateway.json discovery.
func ConfigFromEnv() Config {
	return Config{
		BaseURL: DiscoverBaseURL(),
		APIKey:  strings.TrimSpace(os.Getenv("MAGPIE_API_KEY")),
	}
}

// APIError represents an HTTP error returned by Magpie or an upstream model provider.
type APIError struct {
	StatusCode int
	Code       string
	Message    string
	Endpoint   string
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("magpie %s HTTP %d (%s): %s", e.Endpoint, e.StatusCode, e.Code, e.Message)
	}
	return fmt.Sprintf("magpie %s HTTP %d: %s", e.Endpoint, e.StatusCode, e.Message)
}

// Client talks directly to Magpie's OpenAI-compatible and management HTTP endpoints.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// NewClient creates a new Magpie gateway client.
func NewClient(cfg Config) *Client {
	base := normalizeBaseURL(cfg.BaseURL)
	hc := cfg.HTTPClient
	if hc == nil {
		// Rely on per-request context deadlines rather than a fixed http.Client.Timeout,
		// so callers with longer deep-mode timeouts are never cut off prematurely.
		hc = &http.Client{}
	}
	return &Client{
		baseURL:    base,
		apiKey:     strings.TrimSpace(cfg.APIKey),
		httpClient: hc,
	}
}

func normalizeBaseURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return DefaultBaseURL
	}
	u = ensureScheme(u)
	u = strings.TrimRight(u, "/")
	u = strings.TrimSuffix(u, "/v1")
	return strings.TrimRight(u, "/")
}

// BaseURL returns the normalized gateway base URL without trailing /v1.
func (c *Client) BaseURL() string {
	return c.baseURL
}

// Hello probes GET /api/hello to verify Magpie gateway identity and version.
func (c *Client) Hello(ctx context.Context) (*HelloInfo, error) {
	ctx, cancel := withDefaultTimeout(ctx, defaultRouteTimeout)
	defer cancel()

	var resp HelloInfo
	if err := c.doJSON(ctx, http.MethodGet, "/api/hello", nil, "", false, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ListModels fetches all currently enabled chat models from GET /v1/models.
func (c *Client) ListModels(ctx context.Context) ([]Model, error) {
	ctx, cancel := withDefaultTimeout(ctx, defaultMetadataTimeout)
	defer cancel()

	var resp ModelsResponse
	if err := c.doJSON(ctx, http.MethodGet, "/v1/models", nil, "", false, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// ListQuotas fetches quota snapshots from GET /v1/magpie/quotas (with ?kept=1 when keptOnly is true).
func (c *Client) ListQuotas(ctx context.Context, keptOnly bool) ([]QuotaEntry, error) {
	ctx, cancel := withDefaultTimeout(ctx, defaultMetadataTimeout)
	defer cancel()

	endpoint := "/v1/magpie/quotas"
	if keptOnly {
		endpoint += "?kept=1"
	}
	var resp QuotasResponse
	if err := c.doJSON(ctx, http.MethodGet, endpoint, nil, "", false, &resp); err != nil {
		return nil, err
	}
	return resp.Data, nil
}

// GetRoute queries GET /v1/magpie/route?session=<id> to observe actual served model and failover tries.
func (c *Client) GetRoute(ctx context.Context, sessionID string) (*RouteResponse, error) {
	if strings.TrimSpace(sessionID) == "" {
		return nil, errors.New("magpie route: sessionID is required")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultRouteTimeout)
	defer cancel()

	endpoint := "/v1/magpie/route?session=" + url.QueryEscape(sessionID)
	var resp RouteResponse
	if err := c.doJSON(ctx, http.MethodGet, endpoint, nil, sessionID, false, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// GetLimit queries GET /v1/magpie/limit to inspect whether the current gateway key is restricted.
func (c *Client) GetLimit(ctx context.Context) (*LimitInfo, error) {
	ctx, cancel := withDefaultTimeout(ctx, defaultRouteTimeout)
	defer cancel()

	var resp LimitInfo
	if err := c.doJSON(ctx, http.MethodGet, "/v1/magpie/limit", nil, "", false, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// ChatCompletion invokes POST /v1/chat/completions.
// It performs a single compatibility retry in two well-defined cases:
//  1. HTTP 400/422 rejecting optional parameters (temperature, reasoning_effort, or max_tokens).
//  2. Upstream empty reply caused by reasoning tokens exhausting max_tokens (e.g. Magpie HTTP 502
//     "the whole output spent on reasoning"): raises max_tokens and steps down high reasoning effort.
func (c *Client) ChatCompletion(ctx context.Context, req ChatRequest, sessionID string) (*ChatResponse, error) {
	if strings.TrimSpace(req.Model) == "" {
		return nil, errors.New("magpie chat completion: model is required")
	}
	ctx, cancel := withDefaultTimeout(ctx, defaultChatTimeout)
	defer cancel()

	var resp ChatResponse
	err := c.doJSON(ctx, http.MethodPost, "/v1/chat/completions", req, sessionID, req.FastFallback, &resp)
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			if retryReq, ok := buildCompatRetryRequest(req, apiErr); ok {
				var retryResp ChatResponse
				if retryErr := c.doJSON(ctx, http.MethodPost, "/v1/chat/completions", retryReq, sessionID, req.FastFallback, &retryResp); retryErr == nil {
					return &retryResp, nil
				}
			}
		}
		return nil, err
	}
	return &resp, nil
}

func buildCompatRetryRequest(req ChatRequest, apiErr *APIError) (ChatRequest, bool) {
	if apiErr == nil {
		return req, false
	}
	lowerMsg := strings.ToLower(apiErr.Message)
	lowerCode := strings.ToLower(strings.TrimSpace(apiErr.Code))

	// Case 1: HTTP 400/422 parameter compatibility fallback.
	if (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusUnprocessableEntity) &&
		(req.ReasoningEffort != "" || req.Temperature != nil || req.MaxTokens > 0) {
		fallbackReq := req
		fallbackReq.ReasoningEffort = ""
		fallbackReq.Temperature = nil
		if isMaxTokensError(lowerCode, lowerMsg) {
			fallbackReq.MaxTokens = 0
		}
		return fallbackReq, true
	}

	// Case 2: Reasoning model spent entire output budget on thinking tokens and returned empty reply.
	// Step down heavy reasoning effort to "low" (universally supported across reasoning models,
	// including models whose reasoning_levels are low/high/max without "medium") and clear MaxTokens
	// so the upstream provider uses its full native output limit.
	if isReasoningBudgetExhausted(lowerMsg) && (req.MaxTokens > 0 || req.ReasoningEffort != "") {
		fallbackReq := req
		fallbackReq.MaxTokens = 0
		switch strings.ToLower(strings.TrimSpace(fallbackReq.ReasoningEffort)) {
		case "high", "xhigh", "max", "ultra", "medium":
			fallbackReq.ReasoningEffort = "low"
		}
		return fallbackReq, true
	}

	return req, false
}

func isMaxTokensError(lowerCode, lowerMsg string) bool {
	switch lowerCode {
	case "max_tokens_exceeded", "invalid_max_tokens", "unsupported_max_tokens":
		return true
	}
	return strings.Contains(lowerMsg, "max_tokens") ||
		strings.Contains(lowerMsg, "max_completion_tokens") ||
		strings.Contains(lowerMsg, "output token") ||
		strings.Contains(lowerMsg, "output length")
}

func isReasoningBudgetExhausted(lowerMsg string) bool {
	return strings.Contains(lowerMsg, "spent on reasoning") ||
		strings.Contains(lowerMsg, "raise max_tokens") ||
		(strings.Contains(lowerMsg, "empty reply") && strings.Contains(lowerMsg, "reasoning"))
}

func (c *Client) doJSON(ctx context.Context, method, endpoint string, body any, sessionID string, fastFallback bool, out any) error {
	var bodyReader io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("marshal request for %s: %w", endpoint, err)
		}
		bodyReader = bytes.NewReader(buf)
	}

	httpReq, err := http.NewRequestWithContext(ctx, method, c.baseURL+endpoint, bodyReader)
	if err != nil {
		return fmt.Errorf("build request for %s: %w", endpoint, err)
	}
	httpReq.Header.Set("Accept", "application/json")
	if body != nil {
		httpReq.Header.Set("Content-Type", "application/json")
	}
	if c.apiKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	if sessionID != "" {
		httpReq.Header.Set("X-Magpie-Session", sessionID)
	}
	if fastFallback {
		httpReq.Header.Set("X-Magpie-Fallback", "1")
	}

	httpResp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return fmt.Errorf("request %s %s: %w", method, endpoint, err)
	}
	defer httpResp.Body.Close()

	if httpResp.StatusCode < 200 || httpResp.StatusCode >= 300 {
		return parseAPIError(endpoint, httpResp.StatusCode, httpResp.Body)
	}

	if out == nil {
		_, _ = io.Copy(io.Discard, httpResp.Body)
		return nil
	}
	if err := json.NewDecoder(httpResp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response from %s: %w", endpoint, err)
	}
	return nil
}

func parseAPIError(endpoint string, statusCode int, r io.Reader) error {
	raw, _ := io.ReadAll(io.LimitReader(r, maxErrorBodyBytes))
	text := strings.TrimSpace(string(raw))

	var envelope struct {
		Error struct {
			Message string `json:"message"`
			Code    any    `json:"code"`
			Type    string `json:"type"`
		} `json:"error"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(raw, &envelope); err == nil {
		msg := strings.TrimSpace(envelope.Error.Message)
		if msg == "" {
			msg = strings.TrimSpace(envelope.Message)
		}
		code := ""
		if envelope.Error.Code != nil {
			code = fmt.Sprint(envelope.Error.Code)
		} else if envelope.Error.Type != "" {
			code = envelope.Error.Type
		}
		if msg != "" {
			return &APIError{
				StatusCode: statusCode,
				Code:       code,
				Message:    msg,
				Endpoint:   endpoint,
			}
		}
	}
	if text == "" {
		text = http.StatusText(statusCode)
	}
	return &APIError{
		StatusCode: statusCode,
		Message:    text,
		Endpoint:   endpoint,
	}
}

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}
