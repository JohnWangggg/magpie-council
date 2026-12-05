package magpie

import (
	"math"
	"testing"
)

func TestEstimatedCostUSDWithCache(t *testing.T) {
	p := &ModelPricing{Prompt: "1e-6", Completion: "2e-6", InputCacheRead: "0.1e-6"}
	cost, ok := p.EstimatedCostUSDWithCache(1_000_000, 200_000, 0)
	if !ok {
		t.Fatal("expected price")
	}
	// 800k uncached @ $1/M + 200k cached @ $0.1/M = 0.8 + 0.02
	if math.Abs(cost-0.82) > 1e-9 {
		t.Fatalf("cost = %v, want 0.82", cost)
	}
	// No advertised cache rate: cached tokens fall back to the normal input rate.
	p2 := &ModelPricing{Prompt: "1e-6", Completion: "2e-6"}
	cost2, _ := p2.EstimatedCostUSDWithCache(1_000_000, 500_000, 0)
	if math.Abs(cost2-1.0) > 1e-9 {
		t.Fatalf("fallback cost = %v, want 1.0", cost2)
	}
	// Cached count is clamped to prompt tokens.
	cost3, _ := p.EstimatedCostUSDWithCache(100, 999, 0)
	if math.Abs(cost3-0.00001) > 1e-12 {
		t.Fatalf("clamped cost = %v", cost3)
	}
}
