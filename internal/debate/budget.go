package debate

import (
	"errors"
	"fmt"
	"math"
	"sync"
	"unicode/utf8"

	"magpie-council/internal/magpie"
	"magpie-council/internal/selector"
)

func normalizeMaxCost(v float64) float64 {
	if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// BudgetError reports that a hard cost budget prevented another model call.
// The session is persisted before this error is returned, so partial rounds and
// the exact amount committed remain auditable.
type BudgetError struct {
	LimitUSD     float64
	CommittedUSD float64
	Stage        string
}

func (e *BudgetError) Error() string {
	if e == nil {
		return "cost budget exceeded"
	}
	stage := e.Stage
	if stage == "" {
		stage = "next model call"
	}
	return fmt.Sprintf("cost budget exhausted: limit %s, committed %s before %s; partial session saved",
		formatUSD(e.LimitUSD), formatUSD(e.CommittedUSD), stage)
}

func formatUSD(v float64) string {
	if v > 0 && v < 0.01 {
		return fmt.Sprintf("$%.6f", v)
	}
	if v < 1 {
		return fmt.Sprintf("$%.4f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

// IsBudgetExceeded reports whether err is (or wraps) a BudgetError.
func IsBudgetExceeded(err error) bool {
	var be *BudgetError
	return errors.As(err, &be)
}

// costBudget reserves a conservative upper bound before each paid call and
// settles it with the actual usage afterwards. Reserving up front is what makes
// the limit hard under parallel seat calls: concurrent goroutines cannot all
// observe "budget left" and then overspend it.
type costBudget struct {
	mu       sync.Mutex
	limit    float64
	spent    float64
	reserved float64
}

func newCostBudget(limit, spent float64) *costBudget {
	if limit < 0 || math.IsNaN(limit) || math.IsInf(limit, 0) {
		limit = 0
	}
	if spent < 0 || math.IsNaN(spent) || math.IsInf(spent, 0) {
		spent = 0
	}
	return &costBudget{limit: limit, spent: spent}
}

// Enabled reports whether a positive limit is active.
func (b *costBudget) Enabled() bool {
	return b != nil && b.limit > 0
}

// Reserve commits an upper-bound estimate for one call. It returns a
// *BudgetError when the estimate would push committed spend past the limit.
func (b *costBudget) Reserve(estimate float64, stage string) error {
	if b == nil || b.limit <= 0 {
		return nil
	}
	if estimate < 0 || math.IsNaN(estimate) || math.IsInf(estimate, 0) {
		estimate = 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	committed := b.spent + b.reserved
	if committed+estimate > b.limit+1e-9 {
		return &BudgetError{LimitUSD: b.limit, CommittedUSD: committed, Stage: stage}
	}
	b.reserved += estimate
	return nil
}

// Settle releases a reservation and adds the actual cost.
func (b *costBudget) Settle(estimate, actual float64) {
	if b == nil {
		return
	}
	if estimate < 0 || math.IsNaN(estimate) || math.IsInf(estimate, 0) {
		estimate = 0
	}
	if actual < 0 || math.IsNaN(actual) || math.IsInf(actual, 0) {
		actual = 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.reserved -= estimate
	if b.reserved < 0 {
		b.reserved = 0
	}
	b.spent += actual
}

// Committed is actual spend plus currently reserved estimates.
func (b *costBudget) Committed() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent + b.reserved
}

// Spent is actual settled spend only.
func (b *costBudget) Spent() float64 {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.spent
}

// estimateMessagesCost returns a conservative USD upper bound for one chat call.
// Prompt tokens are estimated from runes (CJK-heavy text: ~1 token/rune;
// ASCII-heavy text: ~1 token per 3 runes), plus a 10% safety margin. Output is
// capped by maxTokens, which the gateway enforces.
func estimateMessagesCost(pricing *magpie.ModelPricing, msgs []magpie.ChatMessage, maxTokens int) (float64, bool) {
	if pricing == nil {
		return 0, false
	}
	promptTokens := 0
	for _, msg := range msgs {
		promptTokens += estimatePromptTokens(msg.Content)
	}
	if promptTokens < 1 {
		promptTokens = 1
	}
	if maxTokens < 1 {
		maxTokens = 1
	}
	cost, ok := pricing.EstimatedCostUSDWithCache(promptTokens, 0, maxTokens)
	if !ok {
		return 0, false
	}
	return cost*1.10 + 0.000001, true
}

func estimatePromptTokens(content string) int {
	runes := utf8.RuneCountInString(content)
	if runes == 0 {
		return 0
	}
	nonASCII := 0
	for _, r := range content {
		if r > 127 {
			nonASCII++
		}
	}
	if nonASCII*10 > runes {
		return runes + 16
	}
	return runes/3 + 16
}

// validateBudgetPricing fails fast when a hard budget is requested but any
// participating model lacks usable USD pricing. Without pricing a budget cannot
// be enforced, and silently treating calls as free would defeat the purpose.
func validateBudgetPricing(seats []selector.SeatConfig, judge selector.JudgeConfig) error {
	for _, seat := range seats {
		if _, ok := seat.Pricing.BlendedUnitCost(); !ok {
			return fmt.Errorf("hard cost budget requires USD pricing for every seat; %s (%s) has no pricing metadata", seat.Label, seat.ModelID)
		}
	}
	if _, ok := judge.Pricing.BlendedUnitCost(); !ok {
		return fmt.Errorf("hard cost budget requires USD pricing for the judge (%s), but it has no pricing metadata", judge.ModelID)
	}
	return nil
}

// initBudget validates pricing (when a limit is set) and starts a fresh budget
// from the session's already-spent amount. Safe to call on continuation/retry.
func (s *Session) initBudget() error {
	if s == nil {
		return errors.New("session is required for cost budget")
	}
	if s.MaxCostUSD <= 0 {
		s.budget = newCostBudget(0, 0)
		return nil
	}
	if err := validateBudgetPricing(s.Seats, s.Judge); err != nil {
		return err
	}
	s.budget = newCostBudget(s.MaxCostUSD, s.EstimatedCostUSD)
	return nil
}

// recomputeTotals rebuilds token/cost totals from persisted statements so a
// budget abort mid-round still records what was actually spent. The budget's
// settled spend is authoritative and wins if it is higher (retries/partials).
func (s *Session) recomputeTotals() {
	if s == nil {
		return
	}
	var prompt, completion int
	var cost float64
	for _, round := range s.Rounds {
		for _, st := range round.Statements {
			prompt += st.PromptTokens
			completion += st.CompletionTokens
			cost += st.EstimatedCostUSD
		}
	}
	s.TotalPromptTokens = prompt
	s.TotalCompletionTokens = completion
	s.EstimatedCostUSD = cost + s.JudgeCostUSD
	if b := s.budget; b != nil && b.Enabled() && b.Spent() > s.EstimatedCostUSD {
		s.EstimatedCostUSD = b.Spent()
	}
}

func (s *Session) budgetGuard() *costBudget {
	if s == nil {
		return nil
	}
	if s.budget == nil {
		_ = s.initBudget()
	}
	return s.budget
}
