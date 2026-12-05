package debate

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/magpie"
)

func TestCostBudgetReservesBeforeSpending(t *testing.T) {
	b := newCostBudget(1.00, 0)
	if err := b.Reserve(0.60, "seat A"); err != nil {
		t.Fatalf("first reserve: %v", err)
	}
	err := b.Reserve(0.60, "seat B")
	if !IsBudgetExceeded(err) {
		t.Fatalf("second reserve error = %v, want BudgetError", err)
	}
	var be *BudgetError
	if !errors.As(err, &be) || be.LimitUSD != 1.00 || be.CommittedUSD != 0.60 {
		t.Fatalf("budget error = %+v", be)
	}
	b.Settle(0.60, 0.42)
	if got := b.Spent(); got != 0.42 {
		t.Fatalf("spent = %v, want 0.42", got)
	}
	if got := b.Committed(); got != 0.42 {
		t.Fatalf("committed = %v, want 0.42", got)
	}
}

func TestCostBudgetDisabledAllowsCalls(t *testing.T) {
	b := newCostBudget(0, 0)
	if b.Enabled() {
		t.Fatal("zero limit should be disabled")
	}
	if err := b.Reserve(999, "anything"); err != nil {
		t.Fatalf("disabled budget reserve: %v", err)
	}
}

func TestEstimateMessagesCostIsConservativeForCJK(t *testing.T) {
	pricing := &magpie.ModelPricing{Prompt: "0.000001", Completion: "0.000002"}
	ascii := strings.Repeat("a", 300)
	cjk := strings.Repeat("决", 300)
	asciiCost, ok := estimateMessagesCost(pricing, []magpie.ChatMessage{{Role: "user", Content: ascii}}, 100)
	if !ok {
		t.Fatal("ASCII estimate failed")
	}
	cjkCost, ok := estimateMessagesCost(pricing, []magpie.ChatMessage{{Role: "user", Content: cjk}}, 100)
	if !ok {
		t.Fatal("CJK estimate failed")
	}
	if cjkCost <= asciiCost {
		t.Fatalf("CJK estimate %.8f should exceed ASCII %.8f for equal rune counts", cjkCost, asciiCost)
	}
	if _, ok := estimateMessagesCost(nil, nil, 10); ok {
		t.Fatal("nil pricing should not produce an estimate")
	}
}

func TestRunMaxCostRejectsUnpricedModels(t *testing.T) {
	gw := &fakeGateway{handler: func(magpie.ChatRequest) (*magpie.ChatResponse, error) {
		return nil, errors.New("should not be called")
	}}
	eng := NewEngine(gw, nil, WithCallTimeouts(time.Second, time.Second))
	sess, err := eng.Run(context.Background(), RunRequest{
		Topic:      "budget without pricing",
		Selection:  testSelection(),
		MaxRounds:  1,
		MaxCostUSD: 1,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "pricing") {
		t.Fatalf("error = %v, want pricing error", err)
	}
	if sess == nil || sess.Status != SessionFailed || sess.BudgetExceeded {
		t.Fatalf("session = %+v, want failed non-budget session", sess)
	}
	if len(gw.requests) != 0 {
		t.Fatalf("calls = %d, want 0", len(gw.requests))
	}
}

func TestRunMaxCostStopsBeforeFirstCall(t *testing.T) {
	gw := &fakeGateway{handler: func(magpie.ChatRequest) (*magpie.ChatResponse, error) {
		return nil, errors.New("should not be called")
	}}
	sel := testSelection()
	pricing := &magpie.ModelPricing{Prompt: "1", Completion: "1"}
	for i := range sel.Seats {
		sel.Seats[i].Pricing = pricing
	}
	sel.Judge.Pricing = pricing

	eng := NewEngine(gw, nil, WithCallTimeouts(time.Second, time.Second))
	sess, err := eng.Run(context.Background(), RunRequest{
		Topic:      "tiny budget",
		Selection:  sel,
		MaxRounds:  1,
		MaxCostUSD: 0.50,
	}, nil)
	if !IsBudgetExceeded(err) {
		t.Fatalf("error = %v, want BudgetError", err)
	}
	if sess == nil || sess.Status != SessionFailed || !sess.BudgetExceeded {
		t.Fatalf("session = %+v, want failed/budget-exceeded", sess)
	}
	if len(gw.requests) != 0 {
		t.Fatalf("calls = %d, want 0 (reservation should stop before the first call)", len(gw.requests))
	}
	if sess.EstimatedCostUSD != 0 {
		t.Fatalf("estimated cost = %v, want 0", sess.EstimatedCostUSD)
	}
}

func TestRunMaxCostAllowsRunWithinBudget(t *testing.T) {
	gw := &fakeGateway{}
	gw.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		sys := req.Messages[0].Content
		switch {
		case strings.Contains(sys, "Round 1"):
			return &magpie.ChatResponse{
				Model: req.Model,
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"core_position":"use Go","key_risks":["small ecosystem"],"assumptions":["moderate load"]}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 100, CompletionTokens: 40},
			}, nil
		case strings.Contains(sys, "Round 2/"):
			return &magpie.ChatResponse{
				Model: req.Model,
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"target":"Participant A","critique":"add timeout isolation","revision":"Go with timeouts","status":"CONVERGE"}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 120, CompletionTokens: 50},
			}, nil
		case strings.Contains(sys, "终局裁判"):
			return &magpie.ChatResponse{
				Model: req.Model,
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"summary":"Go is acceptable with timeout isolation","consensus":["Go binary"],"disagreements":[],"recommendations":["add timeouts"]}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 200, CompletionTokens: 80},
			}, nil
		default:
			return nil, errors.New("unexpected call")
		}
	}
	sel := testSelection()
	pricing := &magpie.ModelPricing{Prompt: "0.000001", Completion: "0.000002"}
	for i := range sel.Seats {
		sel.Seats[i].Pricing = pricing
	}
	sel.Judge.Pricing = pricing

	eng := NewEngine(gw, nil, WithCallTimeouts(2*time.Second, 2*time.Second), WithHeartbeatInterval(0))
	sess, err := eng.Run(context.Background(), RunRequest{
		Topic:      "budgeted run",
		Selection:  sel,
		MaxRounds:  2,
		MaxCostUSD: 1.00,
	}, nil)
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}
	if sess.BudgetExceeded {
		t.Fatal("session should not be budget-exceeded")
	}
	if sess.MaxCostUSD != 1.00 {
		t.Fatalf("max cost = %v, want 1.00", sess.MaxCostUSD)
	}
	if sess.EstimatedCostUSD > sess.MaxCostUSD {
		t.Fatalf("estimated cost %v exceeded budget %v", sess.EstimatedCostUSD, sess.MaxCostUSD)
	}
}

func TestNormalizeMaxCost(t *testing.T) {
	for _, tc := range []struct {
		in, want float64
	}{
		{0, 0}, {1.5, 1.5}, {-1, 0},
	} {
		if got := normalizeMaxCost(tc.in); got != tc.want {
			t.Fatalf("normalizeMaxCost(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestRecomputeTotalsIncludesPartialSpend(t *testing.T) {
	s := &Session{
		JudgeCostUSD: 0.01,
		Rounds: []RoundRecord{{Statements: []Statement{
			{PromptTokens: 100, CompletionTokens: 20, EstimatedCostUSD: 0.02},
			{PromptTokens: 50, CompletionTokens: 10, EstimatedCostUSD: 0.01},
		}}},
		budget: newCostBudget(1, 0),
	}
	s.budget.Settle(0, 0.05) // settled spend higher than statement sum + judge (0.04)
	s.recomputeTotals()
	if s.TotalPromptTokens != 150 || s.TotalCompletionTokens != 30 {
		t.Fatalf("tokens = %d/%d, want 150/30", s.TotalPromptTokens, s.TotalCompletionTokens)
	}
	if s.EstimatedCostUSD != 0.05 {
		t.Fatalf("cost = %v, want 0.05 (budget spend wins)", s.EstimatedCostUSD)
	}
}

func TestRunRejectsNegativeMaxCost(t *testing.T) {
	eng := NewEngine(&fakeGateway{}, nil)
	_, err := eng.Run(context.Background(), RunRequest{
		Topic:      "negative budget",
		Selection:  testSelection(),
		MaxRounds:  1,
		MaxCostUSD: -1,
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "max cost") {
		t.Fatalf("error = %v, want max cost validation error", err)
	}
}
