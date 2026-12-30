package selector

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"magpie-council/internal/magpie"
)

const (
	ModeFast = "fast"
	ModeDeep = "deep"

	PresetArchitecture = "architecture"
	PresetCodeReview   = "code_review"
	PresetSecurity     = "security"
	PresetProduct      = "product"

	CostBalanced          = "balanced"
	CostSubscriptionFirst = "subscription_first"
	CostCheapest          = "cheapest"
	CostQuality           = "quality"

	DefaultSeats      = 3
	MaxAllModelsSeats = 12

	StanceFor     = "for"
	StanceAgainst = "against"
	StanceNeutral = "neutral"
)

// NormalizeStance normalizes an explicit debate stance ("for", "against", "neutral").
// Empty input returns ("", true) to indicate no forced stance.
func NormalizeStance(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "for", "pro", "support":
		return StanceFor, true
	case "against", "con", "oppose", "devil", "devil_advocate", "devil-advocate":
		return StanceAgainst, true
	case "neutral", "balanced":
		return StanceNeutral, true
	default:
		return "", false
	}
}

// ParseStances parses a comma-separated stance list (e.g. "for,against,neutral").
func ParseStances(raw string) ([]string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		norm, ok := NormalizeStance(p)
		if !ok {
			return nil, fmt.Errorf("invalid stance %q: use for, against, or neutral", strings.TrimSpace(p))
		}
		out = append(out, norm)
	}
	return out, nil
}

// QuotaStatus classifies a provider's aggregated quota health.
type QuotaStatus string

const (
	QuotaHealthy   QuotaStatus = "healthy"
	QuotaExhausted QuotaStatus = "exhausted"
	QuotaError     QuotaStatus = "error"
	QuotaUnknown   QuotaStatus = "unknown"
)

// ProviderHealth summarizes quota health and pacing across all accounts of a provider.
type ProviderHealth struct {
	Provider              string      `json:"provider"`
	DisplayName           string      `json:"display_name,omitempty"`
	Status                QuotaStatus `json:"status"`
	TotalAccounts         int         `json:"total_accounts"`
	HealthyAccounts       int         `json:"healthy_accounts"`
	ExhaustedAccounts     int         `json:"exhausted_accounts"`
	ErrorAccounts         int         `json:"error_accounts"`
	BestRemainingPct      *float64    `json:"best_remaining_pct,omitempty"`
	NextResetAt           string      `json:"next_reset_at,omitempty"`
	SoonestHealthyResetAt string      `json:"soonest_healthy_reset_at,omitempty"`
	WillRunOutBeforeReset bool        `json:"will_run_out_before_reset,omitempty"`
	HasSubscription       bool        `json:"has_subscription,omitempty"`
	ErrorDetail           string      `json:"error_detail,omitempty"`
}

// ProviderModelInfo is a compact model summary shown by council_providers.
type ProviderModelInfo struct {
	ID              string   `json:"id"`
	DisplayName     string   `json:"display_name,omitempty"`
	Reasoning       bool     `json:"reasoning"`
	ReasoningLevels []string `json:"reasoning_levels,omitempty"`
	ContextWindow   int      `json:"context_window,omitempty"`
	IsRoutingGroup  bool     `json:"is_routing_group,omitempty"`
}

// ProviderSummary aggregates a provider's models and quota status.
type ProviderSummary struct {
	Provider       string              `json:"provider"`
	DisplayName    string              `json:"display_name,omitempty"`
	QuotaStatus    QuotaStatus         `json:"quota_status"`
	QuotaNote      string              `json:"quota_note,omitempty"`
	ModelCount     int                 `json:"model_count"`
	ReasoningCount int                 `json:"reasoning_count"`
	Models         []ProviderModelInfo `json:"models"`
}

// SeatConfig is the selected participant configuration for a debate seat.
type SeatConfig struct {
	Label           string               `json:"label"`
	Persona         string               `json:"persona"`
	PersonaTitle    string               `json:"persona_title"`
	Stance          string               `json:"stance,omitempty"`
	ModelID         string               `json:"model_id"`
	DisplayName     string               `json:"display_name,omitempty"`
	Provider        string               `json:"provider"`
	Reasoning       bool                 `json:"reasoning"`
	ReasoningEffort string               `json:"reasoning_effort,omitempty"`
	ContextWindow   int                  `json:"context_window,omitempty"`
	MaxOutputTokens int                  `json:"max_output_tokens,omitempty"`
	IsRoutingGroup  bool                 `json:"is_routing_group,omitempty"`
	Pricing         *magpie.ModelPricing `json:"pricing,omitempty"`
	Temperature     float64              `json:"temperature"`
	ReusedModel     bool                 `json:"reused_model,omitempty"`
}

// JudgeConfig is the selected judge model configuration.
type JudgeConfig struct {
	ModelID         string               `json:"model_id"`
	DisplayName     string               `json:"display_name,omitempty"`
	Reasoning       bool                 `json:"reasoning,omitempty"`
	ReasoningEffort string               `json:"reasoning_effort,omitempty"`
	ContextWindow   int                  `json:"context_window,omitempty"`
	MaxOutputTokens int                  `json:"max_output_tokens,omitempty"`
	IsRoutingGroup  bool                 `json:"is_routing_group,omitempty"`
	Pricing         *magpie.ModelPricing `json:"pricing,omitempty"`
}

// Selection is the final council lineup returned by Select.
type Selection struct {
	Mode              string       `json:"mode"`
	Preset            string       `json:"preset"`
	CostPreference    string       `json:"cost_preference,omitempty"`
	Provider          string       `json:"provider"`
	ResolvedProvider  string       `json:"resolved_provider,omitempty"`
	AllModels         bool         `json:"all_models,omitempty"`
	Seats             []SeatConfig `json:"seats"`
	Judge             JudgeConfig  `json:"judge"`
	ReusedFallback    bool         `json:"reused_fallback,omitempty"`
	FilteredByQuota   int          `json:"filtered_by_quota,omitempty"`
	AvailablePoolSize int          `json:"available_pool_size"`
}

// Options configures dynamic model selection.
type Options struct {
	Provider       string
	Models         []string
	Mode           string
	Preset         string
	CostPreference string
	Seats          int
	AllModels      bool
	JudgeModel     string
	Stances        []string
	DevilAdvocate  bool
	// RequirePricing excludes models without usable USD pricing. Used by
	// hard-budget runs, where an unpriced call cannot be bounded.
	RequirePricing bool
	Now            time.Time
}

type personaTemplate struct {
	Name      string
	Title     string
	FastTemp  float64
	DeepTemp  float64
	ReuseTemp float64
}

var presetPersonas = map[string][]personaTemplate{
	PresetArchitecture: {
		{Name: "Architect", Title: "架构视角", FastTemp: 0.30, DeepTemp: 0.35, ReuseTemp: 0.25},
		{Name: "RedTeam", Title: "红队挑刺", FastTemp: 0.65, DeepTemp: 0.70, ReuseTemp: 0.80},
		{Name: "Pragmatist", Title: "工程落地", FastTemp: 0.45, DeepTemp: 0.50, ReuseTemp: 0.55},
		{Name: "Security", Title: "安全与边界", FastTemp: 0.40, DeepTemp: 0.45, ReuseTemp: 0.65},
		{Name: "Systems", Title: "性能与运维", FastTemp: 0.35, DeepTemp: 0.40, ReuseTemp: 0.45},
		{Name: "Evolution", Title: "演进与扩展", FastTemp: 0.50, DeepTemp: 0.55, ReuseTemp: 0.60},
		{Name: "DX", Title: "体验与易用", FastTemp: 0.55, DeepTemp: 0.60, ReuseTemp: 0.70},
		{Name: "Testing", Title: "质量与可测性", FastTemp: 0.35, DeepTemp: 0.40, ReuseTemp: 0.50},
	},
	PresetCodeReview: {
		{Name: "BugHunter", Title: "缺陷与边界", FastTemp: 0.30, DeepTemp: 0.35, ReuseTemp: 0.25},
		{Name: "Maintainability", Title: "可维护性", FastTemp: 0.55, DeepTemp: 0.60, ReuseTemp: 0.75},
		{Name: "Performance", Title: "性能与并发", FastTemp: 0.40, DeepTemp: 0.45, ReuseTemp: 0.55},
		{Name: "Security", Title: "安全审计", FastTemp: 0.35, DeepTemp: 0.40, ReuseTemp: 0.65},
		{Name: "Pragmatist", Title: "工程落地", FastTemp: 0.45, DeepTemp: 0.50, ReuseTemp: 0.50},
		{Name: "Testing", Title: "测试与回归", FastTemp: 0.35, DeepTemp: 0.40, ReuseTemp: 0.45},
		{Name: "Evolution", Title: "扩展与演进", FastTemp: 0.50, DeepTemp: 0.55, ReuseTemp: 0.60},
		{Name: "DX", Title: "接口与体验", FastTemp: 0.50, DeepTemp: 0.55, ReuseTemp: 0.65},
	},
	PresetSecurity: {
		{Name: "Attacker", Title: "红队攻击面", FastTemp: 0.65, DeepTemp: 0.70, ReuseTemp: 0.80},
		{Name: "Defender", Title: "权限与隔离", FastTemp: 0.30, DeepTemp: 0.35, ReuseTemp: 0.25},
		{Name: "Compliance", Title: "容灾与审计", FastTemp: 0.45, DeepTemp: 0.50, ReuseTemp: 0.55},
		{Name: "Systems", Title: "供应链与依赖", FastTemp: 0.40, DeepTemp: 0.45, ReuseTemp: 0.65},
		{Name: "Pragmatist", Title: "落地成本", FastTemp: 0.45, DeepTemp: 0.50, ReuseTemp: 0.50},
		{Name: "BugHunter", Title: "逻辑漏洞", FastTemp: 0.35, DeepTemp: 0.40, ReuseTemp: 0.45},
		{Name: "Evolution", Title: "长期防御演进", FastTemp: 0.50, DeepTemp: 0.55, ReuseTemp: 0.60},
	},
	PresetProduct: {
		{Name: "UserAdvocate", Title: "用户价值", FastTemp: 0.50, DeepTemp: 0.55, ReuseTemp: 0.45},
		{Name: "Skeptic", Title: "商业与反例", FastTemp: 0.65, DeepTemp: 0.70, ReuseTemp: 0.80},
		{Name: "Delivery", Title: "MVP与ROI", FastTemp: 0.35, DeepTemp: 0.40, ReuseTemp: 0.25},
		{Name: "Architect", Title: "技术可行性", FastTemp: 0.35, DeepTemp: 0.40, ReuseTemp: 0.55},
		{Name: "RedTeam", Title: "增长与风险", FastTemp: 0.60, DeepTemp: 0.65, ReuseTemp: 0.70},
		{Name: "DX", Title: "上手摩擦", FastTemp: 0.50, DeepTemp: 0.55, ReuseTemp: 0.60},
		{Name: "Evolution", Title: "生态与路线图", FastTemp: 0.55, DeepTemp: 0.60, ReuseTemp: 0.65},
	},
}

// NormalizeMode normalizes mode to "fast" or "deep".
func NormalizeMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), ModeDeep) {
		return ModeDeep
	}
	return ModeFast
}

// NormalizePreset normalizes preset to a supported council review preset.
func NormalizePreset(preset string) string {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "code_review", "codereview", "code-review", "review":
		return PresetCodeReview
	case "security", "sec", "audit":
		return PresetSecurity
	case "product", "business", "pm":
		return PresetProduct
	default:
		return PresetArchitecture
	}
}

// NormalizeCostPreference normalizes cost preference strategy.
func NormalizeCostPreference(pref string) string {
	switch strings.ToLower(strings.TrimSpace(pref)) {
	case "subscription_first", "subscription", "sub":
		return CostSubscriptionFirst
	case "cheapest", "cheap", "low_cost":
		return CostCheapest
	case "quality", "best":
		return CostQuality
	default:
		return CostBalanced
	}
}

// EvaluateQuotaHealth aggregates Magpie quota entries and pacing signals per provider.
func EvaluateQuotaHealth(entries []magpie.QuotaEntry, now time.Time) map[string]ProviderHealth {
	if now.IsZero() {
		now = time.Now()
	}
	result := make(map[string]ProviderHealth)
	healthyPacingSafe := make(map[string]bool)

	for _, entry := range entries {
		key := strings.ToLower(strings.TrimSpace(entry.Provider))
		if key == "" {
			continue
		}
		h := result[key]
		if h.Provider == "" {
			h.Provider = entry.Provider
			h.DisplayName = entry.Name
		}
		if entry.Kind == "subscription" || entry.Kind == "plan" {
			h.HasSubscription = true
		}
		h.TotalAccounts++

		accStatus, minRem, resetAt, willRunOut, errDetail := classifyAccountQuota(entry, now)
		switch accStatus {
		case QuotaHealthy:
			h.HealthyAccounts++
			if !willRunOut {
				healthyPacingSafe[key] = true
			}
			if minRem != nil {
				if h.BestRemainingPct == nil || *minRem > *h.BestRemainingPct {
					val := *minRem
					h.BestRemainingPct = &val
				}
			}
			if resetAt != "" && (h.SoonestHealthyResetAt == "" || resetAt < h.SoonestHealthyResetAt) {
				h.SoonestHealthyResetAt = resetAt
			}
		case QuotaExhausted:
			h.ExhaustedAccounts++
			if resetAt != "" && (h.NextResetAt == "" || resetAt < h.NextResetAt) {
				h.NextResetAt = resetAt
			}
		case QuotaError:
			h.ErrorAccounts++
			if h.ErrorDetail == "" {
				h.ErrorDetail = errDetail
			}
		}
		result[key] = h
	}

	for key, h := range result {
		switch {
		case h.HealthyAccounts > 0:
			h.Status = QuotaHealthy
			// Only flag provider pacing hot if EVERY healthy account is projected to run out before reset.
			h.WillRunOutBeforeReset = !healthyPacingSafe[key]
		case h.ExhaustedAccounts > 0:
			h.Status = QuotaExhausted
		case h.ErrorAccounts > 0:
			h.Status = QuotaError
		default:
			h.Status = QuotaUnknown
		}
		result[key] = h
	}
	return result
}

func classifyAccountQuota(entry magpie.QuotaEntry, now time.Time) (QuotaStatus, *float64, string, bool, string) {
	if entry.Error != "" && len(entry.Windows) == 0 {
		return QuotaError, nil, "", false, entry.Error
	}

	windows := selectPrimaryWindows(entry.Windows)
	var minRemaining *float64
	var earliestReset string
	var earliestHealthyReset string
	exhausted := false
	willRunOut := false

	for _, w := range windows {
		if w.Unlimited || w.Text || w.Balance != nil {
			continue
		}
		if w.Remaining == nil {
			continue
		}
		rem := *w.Remaining
		if rem <= 0 {
			if isResetPending(w.ResetsAt, now) {
				exhausted = true
				if w.ResetsAt != "" && (earliestReset == "" || w.ResetsAt < earliestReset) {
					earliestReset = w.ResetsAt
				}
				continue
			}
			rem = 100
		}
		if minRemaining == nil || rem < *minRemaining {
			v := rem
			minRemaining = &v
		}
		if w.ResetsAt != "" && isResetPending(w.ResetsAt, now) {
			if earliestHealthyReset == "" || w.ResetsAt < earliestHealthyReset {
				earliestHealthyReset = w.ResetsAt
			}
		}
		if isWindowProjectedToRunOut(w, now) {
			willRunOut = true
		}
	}

	if exhausted {
		return QuotaExhausted, nil, earliestReset, true, ""
	}
	return QuotaHealthy, minRemaining, earliestHealthyReset, willRunOut, ""
}

func isWindowProjectedToRunOut(w magpie.QuotaWindow, now time.Time) bool {
	if w.Outlasts != nil && *w.Outlasts > 0 {
		return false
	}
	if w.RunsOutAt == "" || w.ResetsAt == "" {
		return false
	}
	runOut, ok1 := parseRFC3339(w.RunsOutAt)
	reset, ok2 := parseRFC3339(w.ResetsAt)
	if !ok1 || !ok2 {
		return false
	}
	return runOut.After(now) && runOut.Before(reset)
}

func selectPrimaryWindows(windows []magpie.QuotaWindow) []magpie.QuotaWindow {
	if len(windows) == 0 {
		return nil
	}
	var primary []magpie.QuotaWindow
	for _, w := range windows {
		if !w.Aside {
			primary = append(primary, w)
		}
	}
	if len(primary) > 0 {
		return primary
	}
	return windows
}

func parseRFC3339(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func isResetPending(resetsAt string, now time.Time) bool {
	resetsAt = strings.TrimSpace(resetsAt)
	if resetsAt == "" {
		return true
	}
	t, ok := parseRFC3339(resetsAt)
	if !ok {
		return true
	}
	return t.After(now)
}

// IsModelQuotaHealthy checks whether a model's provider has available quota.
// When strictError is true (used in cross-provider "auto" mode), providers with unreadable
// quota telemetry ("error") are also excluded; when false (explicit provider choice),
// only confirmed quota exhaustion blocks selection, since unreadable quota is unknown rather than empty.
func IsModelQuotaHealthy(m magpie.Model, health map[string]ProviderHealth, strictError bool) (bool, string) {
	if m.IsRoutingGroup() {
		return true, ""
	}
	key := strings.ToLower(m.Provider())
	h, ok := health[key]
	if !ok {
		return true, ""
	}
	switch h.Status {
	case QuotaExhausted:
		if h.NextResetAt != "" {
			return false, fmt.Sprintf("provider %q quota exhausted (resets at %s)", h.Provider, h.NextResetAt)
		}
		return false, fmt.Sprintf("provider %q quota exhausted", h.Provider)
	case QuotaError:
		if strictError {
			return false, fmt.Sprintf("provider %q quota unavailable (%s)", h.Provider, h.ErrorDetail)
		}
		return true, ""
	default:
		return true, ""
	}
}

// SummarizeProviders groups enabled models by provider and attaches quota status.
func SummarizeProviders(models []magpie.Model, quotas []magpie.QuotaEntry, filter string, now time.Time) []ProviderSummary {
	health := EvaluateQuotaHealth(quotas, now)

	grouped := make(map[string]*ProviderSummary)
	for _, m := range models {
		prov := m.Provider()
		if prov == "" {
			prov = "unknown"
		}
		key := strings.ToLower(prov)
		s, ok := grouped[key]
		if !ok {
			s = &ProviderSummary{
				Provider:    prov,
				QuotaStatus: QuotaUnknown,
			}
			if h, exists := health[key]; exists {
				s.DisplayName = h.DisplayName
				s.QuotaStatus = h.Status
				s.QuotaNote = formatQuotaNote(h)
			}
			grouped[key] = s
		}
		if s.DisplayName == "" {
			if dn := m.ProviderDisplayName(); dn != "" {
				s.DisplayName = dn
			}
		}
		s.ModelCount++
		if m.Reasoning {
			s.ReasoningCount++
		}
		s.Models = append(s.Models, ProviderModelInfo{
			ID:              m.ID,
			DisplayName:     m.DisplayName,
			Reasoning:       m.Reasoning,
			ReasoningLevels: m.ReasoningLevels,
			ContextWindow:   m.EffectiveContextWindow(),
			IsRoutingGroup:  m.IsRoutingGroup(),
		})
	}

	for _, s := range grouped {
		sort.Slice(s.Models, func(i, j int) bool {
			return s.Models[i].ID < s.Models[j].ID
		})
	}

	all := make([]ProviderSummary, 0, len(grouped))
	for _, s := range grouped {
		all = append(all, *s)
	}
	sort.Slice(all, func(i, j int) bool {
		return strings.ToLower(all[i].Provider) < strings.ToLower(all[j].Provider)
	})

	filter = strings.TrimSpace(filter)
	if filter == "" {
		return all
	}
	lowerFilter := strings.ToLower(filter)

	var exact []ProviderSummary
	for _, s := range all {
		if strings.EqualFold(s.Provider, filter) || (s.DisplayName != "" && strings.EqualFold(s.DisplayName, filter)) {
			exact = append(exact, s)
		}
	}
	if len(exact) > 0 {
		return exact
	}

	var matched []ProviderSummary
	for _, s := range all {
		if strings.Contains(strings.ToLower(s.Provider), lowerFilter) ||
			strings.Contains(strings.ToLower(s.DisplayName), lowerFilter) {
			matched = append(matched, s)
		}
	}
	return matched
}

func formatQuotaNote(h ProviderHealth) string {
	switch h.Status {
	case QuotaHealthy:
		parts := []string{fmt.Sprintf("%d/%d accounts healthy", h.HealthyAccounts, h.TotalAccounts)}
		if h.BestRemainingPct != nil {
			parts = append(parts, fmt.Sprintf("up to %.0f%% remaining", *h.BestRemainingPct))
		}
		if h.WillRunOutBeforeReset {
			parts = append(parts, "pacing hot (runs out before reset)")
		}
		return strings.Join(parts, ", ")
	case QuotaExhausted:
		if h.NextResetAt != "" {
			return fmt.Sprintf("all %d accounts exhausted, next reset %s", h.TotalAccounts, h.NextResetAt)
		}
		return fmt.Sprintf("all %d accounts exhausted", h.TotalAccounts)
	case QuotaError:
		if h.ErrorDetail != "" {
			return fmt.Sprintf("quota error: %s", truncateStr(h.ErrorDetail, 100))
		}
		return "quota status error"
	default:
		return "no cached quota telemetry"
	}
}

func truncateStr(s string, max int) string {
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "..."
}

// Select dynamically picks debate participants and judge model based on provider, mode, preset, cost, and quota pacing.
func Select(models []magpie.Model, quotas []magpie.QuotaEntry, opts Options) (*Selection, error) {
	mode := NormalizeMode(opts.Mode)
	preset := NormalizePreset(opts.Preset)
	costPref := NormalizeCostPreference(opts.CostPreference)
	seats := opts.Seats
	if seats <= 0 {
		seats = DefaultSeats
	}
	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	byID := make(map[string]magpie.Model, len(models))
	for _, m := range models {
		byID[strings.ToLower(m.ID)] = m
	}

	health := EvaluateQuotaHealth(quotas, now)

	var picked []magpie.Model
	filteredCount := 0
	poolSize := 0
	providerLabel := strings.TrimSpace(opts.Provider)
	resolvedProvider := providerLabel

	if len(opts.Models) > 0 {
		seen := make(map[string]bool)
		for _, raw := range opts.Models {
			id := strings.TrimSpace(raw)
			if id == "" {
				continue
			}
			lower := strings.ToLower(id)
			if seen[lower] {
				continue
			}
			seen[lower] = true
			if found, ok := byID[lower]; ok {
				if opts.RequirePricing {
					if _, priced := found.Pricing.BlendedUnitCost(); !priced {
						return nil, fmt.Errorf("hard cost budget: model %q has no pricing metadata; choose a priced model or remove the budget", id)
					}
				}
				picked = append(picked, found)
			} else {
				if opts.RequirePricing {
					return nil, fmt.Errorf("hard cost budget: model %q is unknown and has no pricing metadata; choose a priced model or remove the budget", id)
				}
				picked = append(picked, magpie.Model{ID: id, DisplayName: id})
			}
		}
		if len(picked) == 0 {
			return nil, errors.New("explicit models list contained no valid model IDs")
		}
		poolSize = len(picked)
		if len(picked) > seats {
			seats = len(picked)
		}
		if providerLabel == "" {
			providerLabel = "manual"
			resolvedProvider = "manual"
		}
	} else {
		if providerLabel == "" {
			return nil, errors.New("provider is required (pass a Magpie provider ID, display name, \"group\", or \"auto\")")
		}

		var candidates []magpie.Model
		isAuto := strings.EqualFold(providerLabel, "auto")
		if isAuto {
			for _, m := range models {
				if !m.IsRoutingGroup() {
					candidates = append(candidates, m)
				}
			}
			if len(candidates) == 0 {
				candidates = append(candidates, models...)
			}
		} else {
			candidates, resolvedProvider = filterByProvider(models, health, providerLabel)
			if len(candidates) == 0 {
				return nil, fmt.Errorf("no enabled chat models found in Magpie matching provider %q; call council_providers to inspect available provider IDs and display names", providerLabel)
			}
		}

		if opts.RequirePricing {
			priced := make([]magpie.Model, 0, len(candidates))
			for _, m := range candidates {
				if _, ok := m.Pricing.BlendedUnitCost(); ok {
					priced = append(priced, m)
				}
			}
			if len(priced) == 0 {
				return nil, errors.New("hard cost budget: no candidate models have USD pricing metadata; choose explicit priced models or remove the budget")
			}
			candidates = priced
		}

		var healthy []magpie.Model
		var quotaReasons []string
		seenReason := make(map[string]bool)
		for _, m := range candidates {
			ok, reason := IsModelQuotaHealthy(m, health, isAuto)
			if ok {
				healthy = append(healthy, m)
			} else {
				filteredCount++
				if reason != "" && !seenReason[reason] {
					seenReason[reason] = true
					quotaReasons = append(quotaReasons, reason)
				}
			}
		}

		if len(healthy) == 0 {
			return nil, fmt.Errorf("all models for provider %q are currently unavailable due to quota health: %s",
				providerLabel, strings.Join(quotaReasons, "; "))
		}

		poolSize = len(healthy)
		targetSeats := seats
		if opts.AllModels {
			targetSeats = len(healthy)
			if targetSeats > MaxAllModelsSeats {
				targetSeats = MaxAllModelsSeats
			}
			seats = targetSeats
		} else if seats > MaxAllModelsSeats {
			seats = MaxAllModelsSeats
			targetSeats = seats
		}
		picked = rankAndPick(healthy, health, mode, costPref, targetSeats, isAuto, now)
	}

	seatConfigs, reusedFallback := assignSeats(picked, mode, preset, seats)
	if err := applyStances(seatConfigs, opts.Stances, opts.DevilAdvocate); err != nil {
		return nil, err
	}
	judge := chooseJudge(picked, byID, mode, opts.JudgeModel)

	return &Selection{
		Mode:              mode,
		Preset:            preset,
		CostPreference:    costPref,
		Provider:          providerLabel,
		ResolvedProvider:  resolvedProvider,
		AllModels:         opts.AllModels,
		Seats:             seatConfigs,
		Judge:             judge,
		ReusedFallback:    reusedFallback,
		FilteredByQuota:   filteredCount,
		AvailablePoolSize: poolSize,
	}, nil
}

func applyStances(seats []SeatConfig, stances []string, devilAdvocate bool) error {
	if len(stances) > 0 {
		for i, raw := range stances {
			norm, ok := NormalizeStance(raw)
			if !ok {
				return fmt.Errorf("invalid stance %q: use for, against, or neutral", strings.TrimSpace(raw))
			}
			if i < len(seats) {
				seats[i].Stance = norm
			}
		}
		return nil
	}
	if devilAdvocate && len(seats) >= 2 {
		seats[len(seats)-1].Stance = StanceAgainst
	}
	return nil
}

func filterByProvider(models []magpie.Model, health map[string]ProviderHealth, provider string) ([]magpie.Model, string) {
	query := strings.TrimSpace(provider)
	lower := strings.ToLower(query)
	if lower == "groups" || lower == "routing-groups" {
		var groups []magpie.Model
		for _, m := range models {
			if m.IsRoutingGroup() {
				groups = append(groups, m)
			}
		}
		if len(groups) > 0 {
			return groups, "groups"
		}
	}

	// Build map of provider ID -> display name from both quotas and model magpie_label.
	provDisplay := make(map[string]string)
	for k, h := range health {
		if strings.TrimSpace(h.DisplayName) != "" {
			provDisplay[k] = strings.TrimSpace(h.DisplayName)
		}
	}
	for _, m := range models {
		if m.IsRoutingGroup() {
			continue
		}
		pk := strings.ToLower(m.Provider())
		if provDisplay[pk] == "" {
			if dn := m.ProviderDisplayName(); dn != "" {
				provDisplay[pk] = dn
			}
		}
	}

	prefix := lower + "/"

	// 1. Exact prefix "{provider}/" match (matches provider IDs like "my-relay").
	var exactPrefix []magpie.Model
	for _, m := range models {
		if strings.HasPrefix(strings.ToLower(m.ID), prefix) {
			exactPrefix = append(exactPrefix, m)
		}
	}
	if len(exactPrefix) > 0 {
		return exactPrefix, exactPrefix[0].Provider()
	}

	// 2. Exact match on Magpie provider custom display name (e.g. "自建中转", "商汤小浣熊").
	var exactDisplay []magpie.Model
	for _, m := range models {
		if m.IsRoutingGroup() {
			continue
		}
		pk := strings.ToLower(m.Provider())
		if dn := provDisplay[pk]; dn != "" && strings.EqualFold(dn, query) {
			exactDisplay = append(exactDisplay, m)
		}
	}
	if len(exactDisplay) > 0 {
		return exactDisplay, exactDisplay[0].Provider()
	}

	// 3. Exact full model ID match (useful for routing groups like "group/deepseek").
	var exactID []magpie.Model
	for _, m := range models {
		if strings.EqualFold(m.ID, lower) {
			exactID = append(exactID, m)
		}
	}
	if len(exactID) > 0 {
		return exactID, exactID[0].ID
	}

	// 4. Case-insensitive substring match against provider ID or custom display name.
	var provSub []magpie.Model
	for _, m := range models {
		if m.IsRoutingGroup() {
			continue
		}
		pk := strings.ToLower(m.Provider())
		dn := strings.ToLower(provDisplay[pk])
		if strings.Contains(pk, lower) || (dn != "" && strings.Contains(dn, lower)) {
			provSub = append(provSub, m)
		}
	}
	if len(provSub) > 0 {
		return provSub, resolveCommonProvider(provSub, query)
	}

	// 5. Broad substring fallback against model ID, display name, or magpie_label.
	var broadSub []magpie.Model
	for _, m := range models {
		if strings.Contains(strings.ToLower(m.ID), lower) ||
			strings.Contains(strings.ToLower(m.DisplayName), lower) ||
			strings.Contains(strings.ToLower(m.MagpieLabel), lower) {
			broadSub = append(broadSub, m)
		}
	}
	if len(broadSub) > 0 {
		return broadSub, resolveCommonProvider(broadSub, query)
	}
	return nil, query
}

func resolveCommonProvider(models []magpie.Model, fallback string) string {
	if len(models) == 0 {
		return fallback
	}
	first := models[0].Provider()
	for _, m := range models[1:] {
		if !strings.EqualFold(m.Provider(), first) {
			return fallback
		}
	}
	if first == "" {
		return fallback
	}
	return first
}

type scoredModel struct {
	model  magpie.Model
	score  float64
	family string
}

func rankAndPick(candidates []magpie.Model, health map[string]ProviderHealth, mode, costPref string, seats int, crossProvider bool, now time.Time) []magpie.Model {
	scored := make([]scoredModel, 0, len(candidates))
	for _, m := range candidates {
		sc := scoreModel(m, mode)
		if crossProvider {
			sc += quotaPacingBonus(m, health, now)
		}
		sc += costPreferenceBonus(m, health, costPref)
		scored = append(scored, scoredModel{
			model:  m,
			score:  sc,
			family: detectModelFamily(m),
		})
	}

	sort.SliceStable(scored, func(i, j int) bool {
		if math.Abs(scored[i].score-scored[j].score) > 1e-6 {
			return scored[i].score > scored[j].score
		}
		return scored[i].model.ID < scored[j].model.ID
	})

	var picked []magpie.Model
	usedID := make(map[string]bool)
	usedProv := make(map[string]bool)
	usedFamily := make(map[string]bool)

	add := func(s scoredModel) {
		picked = append(picked, s.model)
		usedID[strings.ToLower(s.model.ID)] = true
		usedProv[strings.ToLower(s.model.Provider())] = true
		usedFamily[s.family] = true
	}

	if crossProvider {
		for _, s := range scored {
			if len(picked) >= seats {
				break
			}
			prov := strings.ToLower(s.model.Provider())
			if !usedProv[prov] && !usedFamily[s.family] {
				add(s)
			}
		}
		for _, s := range scored {
			if len(picked) >= seats {
				break
			}
			prov := strings.ToLower(s.model.Provider())
			if !usedID[strings.ToLower(s.model.ID)] && !usedProv[prov] {
				add(s)
			}
		}
	} else {
		for _, s := range scored {
			if len(picked) >= seats {
				break
			}
			if !usedFamily[s.family] {
				add(s)
			}
		}
	}

	for _, s := range scored {
		if len(picked) >= seats {
			break
		}
		if !usedID[strings.ToLower(s.model.ID)] {
			add(s)
		}
	}

	return picked
}

func scoreModel(m magpie.Model, mode string) float64 {
	lower := strings.ToLower(m.ID + " " + m.DisplayName)
	ctxWindow := m.EffectiveContextWindow()
	score := 0.0

	if mode == ModeDeep {
		if m.Reasoning {
			score += 35
		}
		switch {
		case ctxWindow >= 1_000_000:
			score += 20
		case ctxWindow >= 200_000:
			score += 15
		case ctxWindow >= 128_000:
			score += 10
		case ctxWindow >= 64_000:
			score += 5
		}
		for _, kw := range []string{"opus", "pro", "o3", "o1", "r1", "reasoner", "thinking", "max", "gpt-5", "sonnet", "deepseek-v4", "deepseek-v3", "glm-5", "kimi-k2"} {
			if strings.Contains(lower, kw) {
				score += 12
			}
		}
		for _, kw := range []string{"nano", "lite", "mini", "haiku", "small", "flash-lite"} {
			if strings.Contains(lower, kw) {
				score -= 10
			}
		}
		if strings.Contains(lower, "flash") && !strings.Contains(lower, "pro") {
			score -= 4
		}
	} else {
		if !m.Reasoning {
			score += 22
		} else if m.SupportsReasoningEffort("low") || m.SupportsReasoningEffort("minimal") || m.SupportsReasoningEffort("none") {
			score += 16
		} else {
			score -= 8
		}
		for _, kw := range []string{"flash", "mini", "haiku", "lite", "fast", "turbo", "chat", "air", "instant", "sonnet"} {
			if strings.Contains(lower, kw) {
				score += 14
			}
		}
		for _, kw := range []string{"opus", "o1", "o3", "r1", "reasoner", "thinking", "deep-research"} {
			if strings.Contains(lower, kw) {
				score -= 12
			}
		}
		if ctxWindow >= 64_000 {
			score += 4
		}
	}

	for _, kw := range []string{"preview", "exp", "experimental", "legacy"} {
		if strings.Contains(lower, kw) {
			score -= 3
		}
	}
	if strings.HasSuffix(strings.ToLower(m.ID), "/auto") {
		score -= 15
	}
	return score
}

// quotaPacingBonus aligns cross-provider auto selection with Magpie's smart subscription pacing:
// - Penalize low-remaining accounts (<10% / <25%) and accounts projected to burn out before reset.
// - Reward healthy accounts with ample remaining allowance, especially those resetting within 24h.
func quotaPacingBonus(m magpie.Model, health map[string]ProviderHealth, now time.Time) float64 {
	if len(health) == 0 || m.IsRoutingGroup() {
		return 0
	}
	h, ok := health[strings.ToLower(m.Provider())]
	if !ok || h.Status != QuotaHealthy {
		return 0
	}
	bonus := 0.0
	if h.BestRemainingPct != nil {
		rem := *h.BestRemainingPct
		switch {
		case rem < 10:
			bonus -= 18
		case rem < 25:
			bonus -= 8
		case rem >= 60:
			bonus += 4
		}
		if rem >= 30 && h.SoonestHealthyResetAt != "" {
			if resetT, ok := parseRFC3339(h.SoonestHealthyResetAt); ok {
				until := resetT.Sub(now)
				if until > 0 && until <= 24*time.Hour {
					bonus += 6 // Use allowance that resets soon before it goes to waste.
				}
			}
		}
	}
	if h.WillRunOutBeforeReset {
		bonus -= 10
	}
	return bonus
}

func costPreferenceBonus(m magpie.Model, health map[string]ProviderHealth, costPref string) float64 {
	if costPref == CostBalanced || costPref == CostQuality {
		return 0
	}
	h, hasHealth := health[strings.ToLower(m.Provider())]
	isSub := hasHealth && h.HasSubscription && h.Status == QuotaHealthy
	unitCost, hasPrice := m.Pricing.BlendedUnitCost()

	switch costPref {
	case CostSubscriptionFirst:
		if isSub {
			return 20
		}
		if !hasPrice {
			return 5
		}
		return -8
	case CostCheapest:
		if isSub && !hasPrice {
			return 14
		}
		if hasPrice {
			// Lower blended per-token cost scores higher; e.g. $1/1M (~1e-6) vs $30/1M (~3e-5).
			switch {
			case unitCost <= 3e-6:
				return 16
			case unitCost <= 1e-5:
				return 8
			case unitCost >= 3e-5:
				return -14
			}
		}
	}
	return 0
}

func detectModelFamily(m magpie.Model) string {
	id := strings.ToLower(m.ID)
	if idx := strings.Index(id, "/"); idx >= 0 && idx+1 < len(id) {
		id = id[idx+1:]
	}
	switch {
	case strings.Contains(id, "claude"):
		return "claude"
	case strings.Contains(id, "gemini"):
		return "gemini"
	case strings.Contains(id, "gpt") || strings.Contains(id, "codex") || strings.HasPrefix(id, "o1") || strings.HasPrefix(id, "o3") || strings.HasPrefix(id, "o4"):
		return "openai-gpt"
	case strings.Contains(id, "deepseek"):
		return "deepseek"
	case strings.Contains(id, "glm"):
		return "glm"
	case strings.Contains(id, "qwen"):
		return "qwen"
	case strings.Contains(id, "kimi") || strings.Contains(id, "moonshot"):
		return "kimi"
	case strings.Contains(id, "minimax"):
		return "minimax"
	case strings.Contains(id, "mimo"):
		return "mimo"
	case strings.Contains(id, "llama"):
		return "llama"
	case strings.Contains(id, "grok"):
		return "grok"
	case strings.Contains(id, "mistral") || strings.Contains(id, "mixtral"):
		return "mistral"
	default:
		for i, r := range id {
			if r == '-' || r == ':' || r == '_' {
				if i > 0 {
					return id[:i]
				}
				break
			}
		}
		return id
	}
}

func assignSeats(picked []magpie.Model, mode, preset string, seats int) ([]SeatConfig, bool) {
	personas := presetPersonas[NormalizePreset(preset)]
	reused := len(picked) < seats
	result := make([]SeatConfig, 0, seats)
	for i := 0; i < seats; i++ {
		m := picked[i%len(picked)]
		persona := personas[i%len(personas)]
		label := fmt.Sprintf("Participant %c", 'A'+i)
		if i >= 26 {
			label = fmt.Sprintf("Participant %d", i+1)
		}

		temp := persona.FastTemp
		if mode == ModeDeep {
			temp = persona.DeepTemp
		}
		if reused {
			temp = persona.ReuseTemp
		}

		result = append(result, SeatConfig{
			Label:           label,
			Persona:         persona.Name,
			PersonaTitle:    persona.Title,
			ModelID:         m.ID,
			DisplayName:     m.DisplayName,
			Provider:        m.Provider(),
			Reasoning:       m.Reasoning,
			ReasoningEffort: pickReasoningEffort(m, mode),
			ContextWindow:   m.EffectiveContextWindow(),
			MaxOutputTokens: m.MaxOutputTokens,
			IsRoutingGroup:  m.IsRoutingGroup(),
			Pricing:         m.Pricing,
			Temperature:     temp,
			ReusedModel:     reused && i >= len(picked),
		})
	}
	return result, reused
}

func chooseJudge(picked []magpie.Model, byID map[string]magpie.Model, mode, explicitJudge string) JudgeConfig {
	if id := strings.TrimSpace(explicitJudge); id != "" {
		if found, ok := byID[strings.ToLower(id)]; ok {
			return JudgeConfig{
				ModelID:         found.ID,
				DisplayName:     found.DisplayName,
				Reasoning:       found.Reasoning,
				ReasoningEffort: pickReasoningEffort(found, mode),
				ContextWindow:   found.EffectiveContextWindow(),
				MaxOutputTokens: found.MaxOutputTokens,
				IsRoutingGroup:  found.IsRoutingGroup(),
				Pricing:         found.Pricing,
			}
		}
		return JudgeConfig{ModelID: id, DisplayName: id}
	}

	best := picked[0]
	bestScore := scoreModel(best, ModeDeep)
	for _, m := range picked[1:] {
		if sc := scoreModel(m, ModeDeep); sc > bestScore {
			best = m
			bestScore = sc
		}
	}
	return JudgeConfig{
		ModelID:         best.ID,
		DisplayName:     best.DisplayName,
		Reasoning:       best.Reasoning,
		ReasoningEffort: pickReasoningEffort(best, mode),
		ContextWindow:   best.EffectiveContextWindow(),
		MaxOutputTokens: best.MaxOutputTokens,
		IsRoutingGroup:  best.IsRoutingGroup(),
		Pricing:         best.Pricing,
	}
}

func pickReasoningEffort(m magpie.Model, mode string) string {
	if !m.Reasoning {
		return ""
	}
	if mode == ModeFast {
		for _, lv := range []string{"low", "minimal", "none"} {
			if m.SupportsReasoningEffort(lv) {
				return lv
			}
		}
		return ""
	}
	for _, lv := range []string{"high", "medium"} {
		if m.SupportsReasoningEffort(lv) {
			return lv
		}
	}
	return ""
}
