package magpie

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
)

func TestClientModelsQuotasAndAuth(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-secret" {
			t.Errorf("Authorization header = %q, want Bearer test-secret", got)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.RequestURI() {
		case "/v1/models":
			_, _ = w.Write([]byte(`{
				"object": "list",
				"data": [
					{"id": "deepseek/deepseek-chat", "owned_by": "deepseek", "display_name": "DS Chat", "reasoning": false, "context_window": 128000},
					{"id": "openai/o3-mini", "owned_by": "openai", "reasoning": true, "reasoning_levels": ["low", "high"], "context_length": 200000}
				]
			}`))
		case "/v1/magpie/quotas?kept=1":
			_, _ = w.Write([]byte(`{
				"object": "list",
				"data": [
					{"provider": "deepseek", "kind": "balance", "balance": "$10.00", "windows": []}
				]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Verify trailing /v1 is stripped cleanly.
	client := NewClient(Config{
		BaseURL: srv.URL + "/v1/",
		APIKey:  "test-secret",
	})

	models, err := client.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels error: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("got %d models, want 2", len(models))
	}
	if models[0].Provider() != "deepseek" {
		t.Errorf("Provider() = %q, want deepseek", models[0].Provider())
	}
	if models[1].EffectiveContextWindow() != 200000 {
		t.Errorf("EffectiveContextWindow() = %d, want 200000", models[1].EffectiveContextWindow())
	}
	if !models[1].SupportsReasoningEffort("LOW") {
		t.Errorf("expected SupportsReasoningEffort(LOW) to be true")
	}

	quotas, err := client.ListQuotas(context.Background(), true)
	if err != nil {
		t.Fatalf("ListQuotas error: %v", err)
	}
	if len(quotas) != 1 || quotas[0].Provider != "deepseek" {
		t.Fatalf("unexpected quotas: %+v", quotas)
	}
}

func TestChatCompletionFallbackOnBadRequest(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("X-Magpie-Session"); got != "council-sess-1" {
			t.Errorf("X-Magpie-Session = %q, want council-sess-1", got)
		}
		var req ChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode body: %v", err)
		}
		n := calls.Add(1)
		if n == 1 {
			if req.ReasoningEffort != "low" || req.Temperature == nil {
				t.Errorf("first request missing reasoning_effort or temperature: %+v", req)
			}
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"temperature not supported for reasoning model","code":"invalid_param"}}`))
			return
		}
		if req.ReasoningEffort != "" || req.Temperature != nil {
			t.Errorf("retry request should strip reasoning_effort & temperature: %+v", req)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id": "chatcmpl-1",
			"model": "openai/o3-mini",
			"choices": [{"index": 0, "message": {"role": "assistant", "content": "{\"ok\":true}"}}],
			"usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15}
		}`))
	}))
	defer srv.Close()

	client := NewClient(Config{BaseURL: srv.URL})
	temp := 0.5
	resp, err := client.ChatCompletion(context.Background(), ChatRequest{
		Model:           "openai/o3-mini",
		Messages:        []ChatMessage{{Role: "user", Content: "hi"}},
		Temperature:     &temp,
		ReasoningEffort: "low",
	}, "council-sess-1")
	if err != nil {
		t.Fatalf("ChatCompletion error: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 HTTP calls (initial + fallback), got %d", calls.Load())
	}
	if resp.FirstContent() != `{"ok":true}` {
		t.Errorf("FirstContent() = %q", resp.FirstContent())
	}
}

func TestChatCompletionFallbackOn422MaxTokens(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ChatRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"error":{"message":"max_tokens exceeds model limit"}}`))
			return
		}
		if req.MaxTokens != 0 {
			t.Errorf("expected retry MaxTokens=0, got %d", req.MaxTokens)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"2","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"ok"}}]}`))
	}))
	defer srv.Close()

	client := NewClient(Config{BaseURL: srv.URL})
	resp, err := client.ChatCompletion(context.Background(), ChatRequest{
		Model:     "legacy/m",
		Messages:  []ChatMessage{{Role: "user", Content: "hi"}},
		MaxTokens: 8192,
	}, "sess-2")
	if err != nil {
		t.Fatalf("ChatCompletion 422 fallback error: %v", err)
	}
	if resp.FirstContent() != "ok" || calls.Load() != 2 {
		t.Fatalf("unexpected retry result: content=%q calls=%d", resp.FirstContent(), calls.Load())
	}
}

func TestDiscoverBaseURLRouteLimitFallbackAndPricing(t *testing.T) {
	cfgDir := t.TempDir()
	t.Setenv("MAGPIE_BASE_URL", "")
	t.Setenv("MAGPIE_ADDR", "")
	t.Setenv("XDG_CONFIG_HOME", cfgDir)

	magpieDir := cfgDir + "/magpie"
	if err := os.MkdirAll(magpieDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(magpieDir+"/gateway.json", []byte(`{"addr":"127.0.0.1:4567","version":"0.1.5365"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := DiscoverBaseURL(); got != "http://127.0.0.1:4567" {
		t.Errorf("DiscoverBaseURL() = %q, want http://127.0.0.1:4567", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/magpie/route":
			_, _ = w.Write([]byte(`{"session":"s1","seq":2,"route":{"asked":"group/ds","served":"deepseek/deepseek-v4","tries":[{"model":"a/m1","status":503,"fail":"rate"},{"model":"deepseek/deepseek-v4","status":200,"done":true}]}}`))
		case r.URL.Path == "/v1/magpie/limit":
			_, _ = w.Write([]byte(`{"full":false,"limited":true,"models":["deepseek/deepseek-chat"]}`))
		case r.URL.Path == "/v1/chat/completions":
			if r.Header.Get("X-Magpie-Fallback") != "1" {
				t.Errorf("expected X-Magpie-Fallback: 1 header")
			}
			_, _ = w.Write([]byte(`{"id":"c1","model":"deepseek/deepseek-v4","choices":[{"index":0,"message":{"role":"assistant","content":"hi"}}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL})
	route, err := c.GetRoute(context.Background(), "s1")
	if err != nil || route.Route == nil || route.Route.Served != "deepseek/deepseek-v4" || len(route.Route.Tries) != 2 {
		t.Fatalf("unexpected route: %+v err=%v", route, err)
	}
	lim, err := c.GetLimit(context.Background())
	if err != nil || !lim.Limited || len(lim.Models) != 1 {
		t.Fatalf("unexpected limit: %+v err=%v", lim, err)
	}
	if _, err := c.ChatCompletion(context.Background(), ChatRequest{
		Model:        "group/ds",
		Messages:     []ChatMessage{{Role: "user", Content: "ping"}},
		FastFallback: true,
	}, "s1"); err != nil {
		t.Fatalf("ChatCompletion FastFallback error: %v", err)
	}

	p := &ModelPricing{Prompt: "0.000001", Completion: "0.000004"}
	cost, ok := p.EstimatedCostUSD(1000, 500)
	if !ok || cost < 0.0029 || cost > 0.0031 {
		t.Errorf("EstimatedCostUSD = %v (ok=%v), want ~0.003", cost, ok)
	}
}

func TestChatCompletionRetryOnReasoningExhausted502(t *testing.T) {
	var attempts atomic.Int32
	var secondMaxTokens atomic.Int32
	var secondEffort string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		var body ChatRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(`{"error":{"type":"api_error","message":"an empty reply — cut at its length, the whole output spent on reasoning (the request's limit was 6144 tokens: raise max_tokens in the agent, or ask for less reasoning)"}}`))
			return
		}
		secondMaxTokens.Store(int32(body.MaxTokens))
		secondEffort = body.ReasoningEffort
		_, _ = w.Write([]byte(`{"id":"ok","model":"my-relay/deepseek-reasoner","choices":[{"index":0,"message":{"role":"assistant","content":"{\"core_position\":\"ok\"}"}}]}`))
	}))
	defer srv.Close()

	c := NewClient(Config{BaseURL: srv.URL})
	resp, err := c.ChatCompletion(context.Background(), ChatRequest{
		Model:           "my-relay/deepseek-reasoner",
		Messages:        []ChatMessage{{Role: "user", Content: "review"}},
		MaxTokens:       6144,
		ReasoningEffort: "high",
	}, "s-reason")
	if err != nil {
		t.Fatalf("expected retry success on reasoning exhaustion 502, got: %v", err)
	}
	if resp.FirstContent() == "" || attempts.Load() != 2 {
		t.Fatalf("unexpected attempts=%d content=%q", attempts.Load(), resp.FirstContent())
	}
	if secondMaxTokens.Load() != 0 {
		t.Errorf("expected retry MaxTokens=0 (native upstream ceiling), got %d", secondMaxTokens.Load())
	}
	if secondEffort != "low" {
		t.Errorf("expected retry ReasoningEffort='low', got %q", secondEffort)
	}

	// Verify NaN / Inf pricing never leaks invalid float values into persisted JSON.
	for _, bad := range []*ModelPricing{
		{Prompt: "NaN", Completion: "0.000001"},
		{Prompt: "+Inf", Completion: "0.000001"},
		{Prompt: "-0.1", Completion: "0.000001"},
	} {
		if _, ok := bad.EstimatedCostUSD(100, 100); ok {
			t.Errorf("expected invalid pricing %+v rejected by EstimatedCostUSD", bad)
		}
		if _, ok := bad.BlendedUnitCost(); ok {
			t.Errorf("expected invalid pricing %+v rejected by BlendedUnitCost", bad)
		}
	}
}
