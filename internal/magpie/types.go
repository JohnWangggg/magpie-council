package magpie

import (
	"math"
	"strconv"
	"strings"
)

// ModelPricing captures per-token USD prices advertised by Magpie's /v1/models endpoint.
type ModelPricing struct {
	Prompt         string `json:"prompt,omitempty"`
	Completion     string `json:"completion,omitempty"`
	InputCacheRead string `json:"input_cache_read,omitempty"`
}

// EstimatedCostUSD calculates an estimated USD cost for the given token counts.
// Returns (0, false) when pricing metadata is absent or unparseable (e.g. subscription plans).
func (p *ModelPricing) EstimatedCostUSD(promptTokens, completionTokens int) (float64, bool) {
	return p.EstimatedCostUSDWithCache(promptTokens, 0, completionTokens)
}

// EstimatedCostUSDWithCache is EstimatedCostUSD with prompt-cache-aware token accounting.
// cachedPromptTokens are billed at input_cache_read when the gateway advertises it.
func (p *ModelPricing) EstimatedCostUSDWithCache(promptTokens, cachedPromptTokens, completionTokens int) (float64, bool) {
	if p == nil {
		return 0, false
	}
	inRate, errIn := strconv.ParseFloat(strings.TrimSpace(p.Prompt), 64)
	outRate, errOut := strconv.ParseFloat(strings.TrimSpace(p.Completion), 64)
	if errIn != nil && errOut != nil {
		return 0, false
	}
	if errIn != nil {
		inRate = 0
	}
	if errOut != nil {
		outRate = 0
	}
	if math.IsNaN(inRate) || math.IsInf(inRate, 0) || math.IsNaN(outRate) || math.IsInf(outRate, 0) || inRate < 0 || outRate < 0 {
		return 0, false
	}
	cacheRate, errCache := strconv.ParseFloat(strings.TrimSpace(p.InputCacheRead), 64)
	if errCache != nil || math.IsNaN(cacheRate) || math.IsInf(cacheRate, 0) || cacheRate < 0 {
		cacheRate = inRate
	}
	if cachedPromptTokens < 0 {
		cachedPromptTokens = 0
	}
	if cachedPromptTokens > promptTokens {
		cachedPromptTokens = promptTokens
	}
	cost := float64(promptTokens-cachedPromptTokens)*inRate + float64(cachedPromptTokens)*cacheRate + float64(completionTokens)*outRate
	if math.IsNaN(cost) || math.IsInf(cost, 0) || cost < 0 {
		return 0, false
	}
	return cost, true
}

// BlendedUnitCost returns prompt + 2*completion price per token for cost ranking.
func (p *ModelPricing) BlendedUnitCost() (float64, bool) {
	if p == nil {
		return 0, false
	}
	inRate, errIn := strconv.ParseFloat(strings.TrimSpace(p.Prompt), 64)
	outRate, errOut := strconv.ParseFloat(strings.TrimSpace(p.Completion), 64)
	if errIn != nil && errOut != nil {
		return 0, false
	}
	if errIn != nil {
		inRate = 0
	}
	if errOut != nil {
		outRate = 0
	}
	if math.IsNaN(inRate) || math.IsInf(inRate, 0) || math.IsNaN(outRate) || math.IsInf(outRate, 0) || inRate < 0 || outRate < 0 {
		return 0, false
	}
	return inRate + 2*outRate, true
}

// Model represents a chat model returned by Magpie's GET /v1/models endpoint.
type Model struct {
	ID                  string        `json:"id"`
	OwnedBy             string        `json:"owned_by,omitempty"`
	DisplayName         string        `json:"display_name,omitempty"`
	MagpieLabel         string        `json:"magpie_label,omitempty"`
	Reasoning           bool          `json:"reasoning,omitempty"`
	ReasoningLevels     []string      `json:"reasoning_levels,omitempty"`
	ContextWindow       int           `json:"context_window,omitempty"`
	ContextLength       int           `json:"context_length,omitempty"`
	MaxOutputTokens     int           `json:"max_output_tokens,omitempty"`
	SupportedParameters []string      `json:"supported_parameters,omitempty"`
	Pricing             *ModelPricing `json:"pricing,omitempty"`
}

// Provider returns the provider prefix of the model ID (the segment before '/'),
// falling back to OwnedBy when the ID has no slash.
func (m Model) Provider() string {
	if idx := strings.Index(m.ID, "/"); idx > 0 {
		return m.ID[:idx]
	}
	return m.OwnedBy
}

// ProviderDisplayName extracts the custom provider display name from Magpie's
// magpie_label field (formatted as "<Model Name> · <Provider Display Name>").
// Returns empty string for routing groups ("routing group").
func (m Model) ProviderDisplayName() string {
	if m.IsRoutingGroup() {
		return ""
	}
	label := strings.TrimSpace(m.MagpieLabel)
	if idx := strings.LastIndex(label, "·"); idx >= 0 {
		part := strings.TrimSpace(label[idx+len("·"):])
		if part != "" && !strings.EqualFold(part, "routing group") {
			return part
		}
	}
	return ""
}

// IsRoutingGroup reports whether the model is a Magpie routing group (group/* or auto/*).
func (m Model) IsRoutingGroup() bool {
	lower := strings.ToLower(m.ID)
	return strings.HasPrefix(lower, "group/") || strings.HasPrefix(lower, "auto/")
}

// EffectiveContextWindow returns the best known context window token count.
func (m Model) EffectiveContextWindow() int {
	if m.ContextWindow > 0 {
		return m.ContextWindow
	}
	return m.ContextLength
}

// SupportsReasoningEffort reports whether the model declares support for the given effort level.
func (m Model) SupportsReasoningEffort(level string) bool {
	for _, lv := range m.ReasoningLevels {
		if strings.EqualFold(lv, level) {
			return true
		}
	}
	return false
}

// SupportsParam reports whether the model advertises a given request parameter.
func (m Model) SupportsParam(param string) bool {
	for _, p := range m.SupportedParameters {
		if strings.EqualFold(p, param) {
			return true
		}
	}
	return false
}

// ModelsResponse wraps GET /v1/models.
type ModelsResponse struct {
	Object string  `json:"object"`
	Data   []Model `json:"data"`
}

// QuotaWindow represents a single usage window returned by GET /v1/magpie/quotas.
type QuotaWindow struct {
	Name      string   `json:"name"`
	Used      *float64 `json:"used,omitempty"`
	Remaining *float64 `json:"remaining,omitempty"`
	ResetsAt  string   `json:"resetsAt,omitempty"`
	Unlimited bool     `json:"unlimited,omitempty"`
	Display   string   `json:"display,omitempty"`
	Amount    *float64 `json:"amount,omitempty"`
	Limit     *float64 `json:"limit,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Text      bool     `json:"text,omitempty"`
	Balance   *float64 `json:"balance,omitempty"`
	Aside     bool     `json:"aside,omitempty"`
	RunsOutAt string   `json:"runsOutAt,omitempty"`
	RunsOut   *float64 `json:"runsOut,omitempty"`
	Outlasts  *float64 `json:"outlasts,omitempty"`
}

// QuotaEntry represents one account, coding plan, or API key entry in GET /v1/magpie/quotas.
type QuotaEntry struct {
	Provider     string        `json:"provider"`
	Name         string        `json:"name,omitempty"`
	Alias        string        `json:"alias,omitempty"`
	User         string        `json:"user,omitempty"`
	Plan         string        `json:"plan,omitempty"`
	Kind         string        `json:"kind,omitempty"`
	Windows      []QuotaWindow `json:"windows,omitempty"`
	Balance      string        `json:"balance,omitempty"`
	Error        string        `json:"error,omitempty"`
	AsOf         string        `json:"asOf,omitempty"`
	ReadError    string        `json:"readError,omitempty"`
	ReadAt       string        `json:"readAt,omitempty"`
	LastServedAt string        `json:"lastServedAt,omitempty"`
	Last         bool          `json:"last,omitempty"`
}

// QuotasResponse wraps GET /v1/magpie/quotas.
type QuotasResponse struct {
	Object string       `json:"object"`
	Data   []QuotaEntry `json:"data"`
}

// RouteTry records a single member attempted by Magpie during routing/failover.
type RouteTry struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
	Status int    `json:"status,omitempty"`
	Fail   string `json:"fail,omitempty"`
	Done   bool   `json:"done,omitempty"`
}

// RouteInfo describes how Magpie routed a session's latest request.
type RouteInfo struct {
	Asked       string     `json:"asked,omitempty"`
	AskedEffort string     `json:"asked_effort,omitempty"`
	Group       string     `json:"group,omitempty"`
	Model       string     `json:"model,omitempty"`
	Effort      string     `json:"effort,omitempty"`
	Served      string     `json:"served,omitempty"`
	Tries       []RouteTry `json:"tries,omitempty"`
	Done        bool       `json:"done,omitempty"`
	Status      int        `json:"status,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// RouteResponse wraps GET /v1/magpie/route.
type RouteResponse struct {
	Session string     `json:"session"`
	Seq     int64      `json:"seq"`
	Route   *RouteInfo `json:"route"`
}

// LimitInfo wraps GET /v1/magpie/limit for gateway-key restriction introspection.
type LimitInfo struct {
	Full    bool     `json:"full"`
	Limited bool     `json:"limited"`
	Key     string   `json:"key,omitempty"`
	Models  []string `json:"models,omitempty"`
}

// HelloInfo wraps GET /api/hello.
type HelloInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// ChatMessage is an OpenAI-compatible chat message.
type ChatMessage struct {
	Role             string `json:"role"`
	Content          string `json:"content"`
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

// ChatRequest is the request payload for POST /v1/chat/completions.
type ChatRequest struct {
	Model           string        `json:"model"`
	Messages        []ChatMessage `json:"messages"`
	Temperature     *float64      `json:"temperature,omitempty"`
	MaxTokens       int           `json:"max_tokens,omitempty"`
	ReasoningEffort string        `json:"reasoning_effort,omitempty"`
	// FastFallback instructs Magpie via X-Magpie-Fallback header to immediately fail over
	// rather than waiting out an upstream queue. Never serialized into the JSON body.
	FastFallback bool `json:"-"`
}

// ChatChoice is a single completion choice.
type ChatChoice struct {
	Index        int         `json:"index"`
	Message      ChatMessage `json:"message"`
	FinishReason string      `json:"finish_reason,omitempty"`
}

// Usage captures token accounting returned by chat completions.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
	// CachedPromptTokens aggregates provider-specific cache-read counters.
	CachedPromptTokens  int `json:"-"`
	PromptTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details,omitempty"`
	CacheReadInputTokens int `json:"cache_read_input_tokens,omitempty"`
}

// CacheReadTokens returns the number of prompt tokens served from a provider prompt cache.
func (u Usage) CacheReadTokens() int {
	cached := u.CacheReadInputTokens
	if u.PromptTokensDetails != nil {
		cached += u.PromptTokensDetails.CachedTokens
	}
	if cached < 0 {
		cached = 0
	}
	if cached > u.PromptTokens {
		return u.PromptTokens
	}
	return cached
}

// ChatResponse is the response payload from POST /v1/chat/completions.
type ChatResponse struct {
	ID      string       `json:"id"`
	Model   string       `json:"model"`
	Choices []ChatChoice `json:"choices"`
	Usage   Usage        `json:"usage"`
}

// FirstContent extracts the assistant's textual reply, falling back to reasoning_content if content is empty.
func (r *ChatResponse) FirstContent() string {
	if r == nil || len(r.Choices) == 0 {
		return ""
	}
	msg := r.Choices[0].Message
	if strings.TrimSpace(msg.Content) != "" {
		return msg.Content
	}
	return msg.ReasoningContent
}
