package selector

import (
	"strings"
	"testing"
	"time"

	"magpie-council/internal/magpie"
)

func ptrFloat(v float64) *float64 { return &v }

func TestEvaluateQuotaHealth(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	quotas := []magpie.QuotaEntry{
		// Multi-account provider: one exhausted, one healthy -> provider healthy.
		{
			Provider: "workbuddy",
			Name:     "WorkBuddy",
			Windows: []magpie.QuotaWindow{
				{Name: "Total", Remaining: ptrFloat(0), ResetsAt: "2026-12-03T00:00:00Z"},
			},
		},
		{
			Provider: "workbuddy",
			Name:     "WorkBuddy",
			Windows: []magpie.QuotaWindow{
				{Name: "SubAside", Remaining: ptrFloat(0), ResetsAt: "2026-12-03T00:00:00Z", Aside: true},
				{Name: "Total", Remaining: ptrFloat(45.5), ResetsAt: "2026-12-31T00:00:00Z"},
			},
		},
		// Fully exhausted provider with future reset.
		{
			Provider: "exhausted-p",
			Name:     "Exhausted",
			Windows: []magpie.QuotaWindow{
				{Name: "5 hours", Remaining: ptrFloat(0), ResetsAt: "2026-12-02T15:00:00Z"},
			},
		},
		// Window reached 0 but reset time already passed -> healthy.
		{
			Provider: "refreshed-p",
			Windows: []magpie.QuotaWindow{
				{Name: "5 hours", Remaining: ptrFloat(0), ResetsAt: "2026-12-02T11:00:00Z"},
			},
		},
		// Errored provider with no windows.
		{
			Provider: "broken-p",
			Error:    "plan expired",
		},
	}

	h := EvaluateQuotaHealth(quotas, now)
	if h["workbuddy"].Status != QuotaHealthy {
		t.Errorf("workbuddy status = %q, want healthy", h["workbuddy"].Status)
	}
	if h["exhausted-p"].Status != QuotaExhausted {
		t.Errorf("exhausted-p status = %q, want exhausted", h["exhausted-p"].Status)
	}
	if h["refreshed-p"].Status != QuotaHealthy {
		t.Errorf("refreshed-p status = %q, want healthy", h["refreshed-p"].Status)
	}
	if h["broken-p"].Status != QuotaError {
		t.Errorf("broken-p status = %q, want error", h["broken-p"].Status)
	}
}

func TestSelectAutoCrossProviderAndQuotaFiltering(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	models := []magpie.Model{
		{ID: "group/all", OwnedBy: "openai", DisplayName: "Group", Reasoning: true, ContextWindow: 1000000},
		{ID: "auto/best", OwnedBy: "anthropic", DisplayName: "Auto", Reasoning: true, ContextWindow: 1000000},
		{ID: "openai/gpt-5-mini", OwnedBy: "openai", Reasoning: false, ContextWindow: 128000},
		{ID: "openai/o3-pro", OwnedBy: "openai", Reasoning: true, ReasoningLevels: []string{"low", "high"}, ContextWindow: 200000},
		{ID: "anthropic/claude-sonnet-4", OwnedBy: "anthropic", Reasoning: true, ReasoningLevels: []string{"low", "high"}, ContextWindow: 200000},
		{ID: "deepseek/deepseek-chat", OwnedBy: "deepseek", Reasoning: false, ContextWindow: 128000},
		{ID: "deepseek/deepseek-r1", OwnedBy: "deepseek", Reasoning: true, ContextWindow: 128000},
		{ID: "exhausted/gemini-pro", OwnedBy: "exhausted", Reasoning: true, ContextWindow: 1000000},
	}
	quotas := []magpie.QuotaEntry{
		{
			Provider: "exhausted",
			Windows:  []magpie.QuotaWindow{{Name: "Daily", Remaining: ptrFloat(0), ResetsAt: "2026-12-03T00:00:00Z"}},
		},
	}

	// Fast mode auto: should select 3 distinct providers, skip exhausted & routing groups, and prefer fast/low effort.
	fastSel, err := Select(models, quotas, Options{Provider: "auto", Mode: ModeFast, Now: now})
	if err != nil {
		t.Fatalf("Select(auto, fast) error: %v", err)
	}
	if len(fastSel.Seats) != 3 {
		t.Fatalf("got %d seats, want 3", len(fastSel.Seats))
	}
	if fastSel.FilteredByQuota != 1 {
		t.Errorf("FilteredByQuota = %d, want 1", fastSel.FilteredByQuota)
	}
	seenProv := map[string]bool{}
	for _, s := range fastSel.Seats {
		if strings.HasPrefix(s.ModelID, "exhausted/") || strings.HasPrefix(s.ModelID, "group/") || strings.HasPrefix(s.ModelID, "auto/") {
			t.Errorf("unexpected seat model in auto mode: %s", s.ModelID)
		}
		if seenProv[s.Provider] {
			t.Errorf("duplicate provider %q in auto cross-provider selection: %+v", s.Provider, fastSel.Seats)
		}
		seenProv[s.Provider] = true
		if s.Reasoning && s.ModelID == "anthropic/claude-sonnet-4" && s.ReasoningEffort != "low" {
			t.Errorf("expected fast mode reasoning_effort=low for %s, got %q", s.ModelID, s.ReasoningEffort)
		}
	}

	// Deep mode auto: should favor reasoning high models.
	deepSel, err := Select(models, quotas, Options{Provider: "auto", Mode: ModeDeep, Now: now})
	if err != nil {
		t.Fatalf("Select(auto, deep) error: %v", err)
	}
	hasO3 := false
	hasR1 := false
	for _, s := range deepSel.Seats {
		if s.ModelID == "openai/o3-pro" {
			hasO3 = true
			if s.ReasoningEffort != "high" {
				t.Errorf("expected deep mode reasoning_effort=high for openai/o3-pro, got %q", s.ReasoningEffort)
			}
		}
		if s.ModelID == "deepseek/deepseek-r1" {
			hasR1 = true
		}
	}
	if !hasO3 || !hasR1 {
		t.Errorf("deep mode did not prioritize reasoning models: %+v", deepSel.Seats)
	}
}

func TestSelectSingleAndDualModelFallback(t *testing.T) {
	models := []magpie.Model{
		{ID: "solo/only-model", OwnedBy: "solo", DisplayName: "Only Model", ContextWindow: 128000},
		{ID: "duo/model-alpha", OwnedBy: "duo", ContextWindow: 128000},
		{ID: "duo/model-beta", OwnedBy: "duo", Reasoning: true, ContextWindow: 200000},
	}

	// 1 model fallback -> 3 seats with distinct personas & differentiated temperatures.
	soloSel, err := Select(models, nil, Options{Provider: "solo", Mode: ModeFast})
	if err != nil {
		t.Fatalf("Select(solo) error: %v", err)
	}
	if !soloSel.ReusedFallback {
		t.Errorf("expected ReusedFallback=true for single model provider")
	}
	if len(soloSel.Seats) != 3 {
		t.Fatalf("got %d seats, want 3", len(soloSel.Seats))
	}
	temps := map[float64]bool{}
	personas := map[string]bool{}
	for _, s := range soloSel.Seats {
		if s.ModelID != "solo/only-model" {
			t.Errorf("unexpected model %s", s.ModelID)
		}
		temps[s.Temperature] = true
		personas[s.Persona] = true
	}
	if len(temps) != 3 || len(personas) != 3 {
		t.Errorf("expected 3 distinct temperatures and personas, got temps=%v personas=%v", temps, personas)
	}

	// 2 models fallback -> 3 seats reusing one model cleanly, judge picks strongest (duo/model-beta).
	duoSel, err := Select(models, nil, Options{Provider: "duo", Mode: ModeDeep})
	if err != nil {
		t.Fatalf("Select(duo) error: %v", err)
	}
	if !duoSel.ReusedFallback {
		t.Errorf("expected ReusedFallback=true for dual model provider")
	}
	if duoSel.Judge.ModelID != "duo/model-beta" {
		t.Errorf("expected Judge=duo/model-beta, got %s", duoSel.Judge.ModelID)
	}
}

func TestSelectProviderSubstringFallbackAndExhaustedError(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	models := []magpie.Model{
		{ID: "my-custom-relay/claude-sonnet", OwnedBy: "my-custom-relay"},
		{ID: "deadprov/m1", OwnedBy: "deadprov"},
	}
	quotas := []magpie.QuotaEntry{
		{
			Provider: "deadprov",
			Windows:  []magpie.QuotaWindow{{Name: "Weekly", Remaining: ptrFloat(0), ResetsAt: "2026-12-09T00:00:00Z"}},
		},
	}

	// Substring fallback matching "relay" -> my-custom-relay/*
	sel, err := Select(models, quotas, Options{Provider: "relay", Now: now})
	if err != nil {
		t.Fatalf("Select(relay) error: %v", err)
	}
	if sel.Seats[0].ModelID != "my-custom-relay/claude-sonnet" {
		t.Errorf("got %s, want my-custom-relay/claude-sonnet", sel.Seats[0].ModelID)
	}

	// Exhausted provider must return clear quota error.
	_, err = Select(models, quotas, Options{Provider: "deadprov", Now: now})
	if err == nil || !strings.Contains(err.Error(), "quota") {
		t.Fatalf("expected quota error for deadprov, got: %v", err)
	}
}

func TestSelectQuotaErrorBehaviorAutoVsExplicit(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	models := []magpie.Model{
		{ID: "tokenrouter/deepseek-v4", OwnedBy: "tokenrouter", Reasoning: true, ReasoningLevels: []string{"none", "high"}},
		{ID: "healthy/claude-sonnet", OwnedBy: "healthy", Reasoning: false},
	}
	quotas := []magpie.QuotaEntry{
		{Provider: "tokenrouter", Error: "unlimited key cannot query balance"},
	}

	// Explicit provider with quota telemetry error (unknown, not empty) should still be allowed.
	explicitSel, err := Select(models, quotas, Options{Provider: "tokenrouter", Mode: ModeFast, Now: now})
	if err != nil {
		t.Fatalf("explicit provider with quota error should succeed, got: %v", err)
	}
	if explicitSel.Seats[0].ReasoningEffort != "none" {
		t.Errorf("expected fast mode fallback effort=none, got %q", explicitSel.Seats[0].ReasoningEffort)
	}

	// Auto mode should skip quota-errored providers when healthy ones exist.
	autoSel, err := Select(models, quotas, Options{Provider: "auto", Mode: ModeFast, Now: now})
	if err != nil {
		t.Fatalf("auto select error: %v", err)
	}
	if autoSel.FilteredByQuota != 1 {
		t.Errorf("auto mode should filter quota-errored provider, FilteredByQuota=%d", autoSel.FilteredByQuota)
	}
	for _, s := range autoSel.Seats {
		if s.Provider == "tokenrouter" {
			t.Errorf("auto mode should skip quota-errored provider tokenrouter")
		}
	}
}

func TestSelectAutoQuotaRemainingWeightingAndMaxOutputTokens(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	models := []magpie.Model{
		{ID: "lowprov/model-a", OwnedBy: "lowprov", Reasoning: false, ContextWindow: 128000, MaxOutputTokens: 4096},
		{ID: "high1/model-b", OwnedBy: "high1", Reasoning: false, ContextWindow: 128000, MaxOutputTokens: 8192},
		{ID: "high2/model-c", OwnedBy: "high2", Reasoning: false, ContextWindow: 128000, MaxOutputTokens: 16384},
		{ID: "high3/model-d", OwnedBy: "high3", Reasoning: false, ContextWindow: 128000, MaxOutputTokens: 4096},
	}
	quotas := []magpie.QuotaEntry{
		{Provider: "lowprov", Windows: []magpie.QuotaWindow{{Name: "5h", Remaining: ptrFloat(5), ResetsAt: "2026-12-03T00:00:00Z"}}},
		{Provider: "high1", Windows: []magpie.QuotaWindow{{Name: "5h", Remaining: ptrFloat(90), ResetsAt: "2026-12-03T00:00:00Z"}}},
		{Provider: "high2", Windows: []magpie.QuotaWindow{{Name: "5h", Remaining: ptrFloat(85), ResetsAt: "2026-12-03T00:00:00Z"}}},
		{Provider: "high3", Windows: []magpie.QuotaWindow{{Name: "5h", Remaining: ptrFloat(80), ResetsAt: "2026-12-03T00:00:00Z"}}},
	}

	sel, err := Select(models, quotas, Options{Provider: "auto", Mode: ModeFast, Now: now})
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	for _, s := range sel.Seats {
		if s.Provider == "lowprov" {
			t.Errorf("expected low-remaining provider (5%%) to be deprioritized below 80-90%% providers: %+v", sel.Seats)
		}
		if s.MaxOutputTokens == 0 {
			t.Errorf("expected MaxOutputTokens propagated on seat %+v", s)
		}
	}
	if sel.Judge.MaxOutputTokens == 0 {
		t.Errorf("expected MaxOutputTokens propagated on judge %+v", sel.Judge)
	}
}

func TestSelectPacingPresetsCostPreferenceAndRoutingGroups(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	models := []magpie.Model{
		{ID: "hot/m1", OwnedBy: "hot", Reasoning: false, ContextWindow: 128000},
		{ID: "soon/m2", OwnedBy: "soon", Reasoning: false, ContextWindow: 128000},
		{ID: "paid/m3", OwnedBy: "paid", Reasoning: false, ContextWindow: 128000, Pricing: &magpie.ModelPricing{Prompt: "0.00001", Completion: "0.00003"}},
		{ID: "sub/m4", OwnedBy: "sub", Reasoning: false, ContextWindow: 128000},
		{ID: "group/deepseek", OwnedBy: "commandcode-plan", Reasoning: true, ContextWindow: 1000000},
		{ID: "auto/glm-5.3", OwnedBy: "opencode-go", Reasoning: true, ContextWindow: 1000000},
	}
	quotas := []magpie.QuotaEntry{
		// Projected to run out before reset -> penalized.
		{Provider: "hot", Kind: "subscription", Windows: []magpie.QuotaWindow{{Name: "Monthly", Remaining: ptrFloat(50), ResetsAt: "2026-12-30T00:00:00Z", RunsOutAt: "2026-12-10T00:00:00Z"}}},
		// Resets within 24h with 70% left -> rewarded.
		{Provider: "soon", Kind: "subscription", Windows: []magpie.QuotaWindow{{Name: "Daily", Remaining: ptrFloat(70), ResetsAt: "2026-12-03T00:00:00Z"}}},
		{Provider: "sub", Kind: "subscription", Windows: []magpie.QuotaWindow{{Name: "Monthly", Remaining: ptrFloat(80), ResetsAt: "2026-12-30T00:00:00Z"}}},
	}

	sel, err := Select(models, quotas, Options{
		Provider:       "auto",
		Mode:           ModeFast,
		Preset:         PresetCodeReview,
		CostPreference: CostSubscriptionFirst,
		Now:            now,
	})
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	if sel.Preset != PresetCodeReview {
		t.Errorf("Preset = %q, want code_review", sel.Preset)
	}
	if sel.Seats[0].Persona != "BugHunter" {
		t.Errorf("expected BugHunter persona for code_review preset, got %q", sel.Seats[0].Persona)
	}
	if sel.Seats[0].Provider != "soon" {
		t.Errorf("expected soon-resetting subscription provider first, got %q", sel.Seats[0].Provider)
	}
	for _, s := range sel.Seats {
		if s.Provider == "paid" {
			t.Errorf("subscription_first should prefer subscriptions over paid API: %+v", sel.Seats)
		}
	}

	// Verify routing-group selection via provider="groups".
	grpSel, err := Select(models, quotas, Options{Provider: "groups", Mode: ModeFast, Now: now})
	if err != nil {
		t.Fatalf("Select(groups) error: %v", err)
	}
	if !grpSel.Seats[0].IsRoutingGroup {
		t.Errorf("expected IsRoutingGroup=true for groups selection: %+v", grpSel.Seats[0])
	}
}

func TestSelectByChineseDisplayNameAndAllModels(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	models := []magpie.Model{
		{ID: "auto/gpt-5", OwnedBy: "my-relay", MagpieLabel: "GPT-5 · routing group", Reasoning: true},
		{ID: "my-relay/deepseek-reasoner", OwnedBy: "my-relay", MagpieLabel: "DeepSeek Reasoner · 自建中转", Reasoning: true},
		{ID: "my-relay/glm-4.7-flash", OwnedBy: "my-relay", MagpieLabel: "GLM-4.7-Flash · 自建中转", Reasoning: true},
		{ID: "my-relay/glm-4.7-plus", OwnedBy: "my-relay", MagpieLabel: "GLM-4.7-Plus · 自建中转", Reasoning: true},
		{ID: "my-relay/claude-sonnet-4", OwnedBy: "my-relay", MagpieLabel: "Claude Sonnet 4 · 自建中转", Reasoning: true},
		{ID: "my-relay/gpt-5-mini", OwnedBy: "my-relay", MagpieLabel: "GPT-5 Mini · 自建中转", Reasoning: true},
		{ID: "my-relay/gpt-5", OwnedBy: "my-relay", MagpieLabel: "GPT-5 · 自建中转", Reasoning: true},
		{ID: "my-relay/qwen-coder", OwnedBy: "my-relay", MagpieLabel: "qwen-coder · 自建中转", Reasoning: false},
	}
	quotas := []magpie.QuotaEntry{
		{Provider: "my-relay", Name: "自建中转", Kind: "balance"},
	}

	// Match by custom Chinese display name AND AllModels: true -> all 7 concrete models (not auto/* routing group).
	sel, err := Select(models, quotas, Options{
		Provider:  "自建中转",
		AllModels: true,
		Mode:      ModeFast,
		Now:       now,
	})
	if err != nil {
		t.Fatalf("Select(自建中转, all_models) error: %v", err)
	}
	if sel.ResolvedProvider != "my-relay" {
		t.Errorf("ResolvedProvider = %q, want my-relay", sel.ResolvedProvider)
	}
	if len(sel.Seats) != 7 {
		t.Fatalf("got %d seats, want all 7 concrete models", len(sel.Seats))
	}
	seenPersona := map[string]bool{}
	for _, s := range sel.Seats {
		if !strings.HasPrefix(s.ModelID, "my-relay/") {
			t.Errorf("unexpected non-concrete model %q", s.ModelID)
		}
		if seenPersona[s.Persona] {
			t.Errorf("expected 7 distinct personas across 7 seats, duplicate %q", s.Persona)
		}
		seenPersona[s.Persona] = true
	}

	// SummarizeProviders should also match by Chinese display name.
	summaries := SummarizeProviders(models, quotas, "自建中转", now)
	if len(summaries) != 1 || summaries[0].Provider != "my-relay" || summaries[0].DisplayName != "自建中转" {
		t.Fatalf("SummarizeProviders(自建中转) = %+v", summaries)
	}
}

func TestSelectRequirePricingFiltersUnpricedModels(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	priced := &magpie.ModelPricing{Prompt: "0.000001", Completion: "0.000002"}
	models := []magpie.Model{
		{ID: "priced/a", OwnedBy: "priced", DisplayName: "Priced A", ContextWindow: 128000, Pricing: priced},
		{ID: "priced/b", OwnedBy: "priced", DisplayName: "Priced B", ContextWindow: 128000, Pricing: priced},
		{ID: "free/c", OwnedBy: "free", DisplayName: "Free C", ContextWindow: 128000},
	}
	sel, err := Select(models, nil, Options{Provider: "auto", Mode: ModeFast, Seats: 3, RequirePricing: true, Now: now})
	if err != nil {
		t.Fatalf("Select error: %v", err)
	}
	for _, seat := range sel.Seats {
		if _, ok := seat.Pricing.BlendedUnitCost(); !ok {
			t.Fatalf("seat %s has no pricing: %+v", seat.Label, seat)
		}
		if seat.ModelID == "free/c" {
			t.Fatalf("unpriced model selected: %+v", seat)
		}
	}

	if _, err := Select([]magpie.Model{{ID: "free/c", OwnedBy: "free", ContextWindow: 128000}}, nil, Options{
		Provider: "auto", Mode: ModeFast, Seats: 1, RequirePricing: true, Now: now,
	}); err == nil || !strings.Contains(err.Error(), "pricing") {
		t.Fatalf("unpriced-only error = %v, want pricing error", err)
	}
}
