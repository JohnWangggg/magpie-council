package debate

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"magpie-council/internal/magpie"
	"magpie-council/internal/selector"
)

func TestNormalizeDrafts(t *testing.T) {
	cases := map[int]int{-1: 1, 0: 1, 1: 1, 2: 2, 3: 3, 9: 3}
	for in, want := range cases {
		if got := NormalizeDrafts(in); got != want {
			t.Errorf("NormalizeDrafts(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestParseDraftSelection(t *testing.T) {
	idx, reason := parseDraftSelection(`{"index":2,"reason":"clear evidence"}`, 3)
	if idx != 1 || reason != "clear evidence" {
		t.Fatalf("selection = %d %q", idx, reason)
	}
	idx, reason = parseDraftSelection(`{"index":9,"reason":"bad"}`, 3)
	if idx != 0 || !strings.Contains(reason, "kept the first draft") {
		t.Fatalf("out-of-range selection = %d %q", idx, reason)
	}
	idx, _ = parseDraftSelection(`not json`, 3)
	if idx != 0 {
		t.Fatalf("malformed selection = %d", idx)
	}
}

func TestCallSeatBestOfNDraftsAndSelection(t *testing.T) {
	gw := &fakeGateway{}
	var openingCalls atomic.Int32
	gw.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		sys := req.Messages[0].Content
		if strings.Contains(sys, "草稿选择器") {
			return &magpie.ChatResponse{
				Model:   req.Model,
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{Content: `{"index":2,"reason":"second draft is stronger"}`}}},
				Usage:   magpie.Usage{PromptTokens: 5, CompletionTokens: 5},
			}, nil
		}
		n := openingCalls.Add(1)
		position := "first draft"
		if n == 2 {
			position = "second draft"
		}
		return &magpie.ChatResponse{
			Model:   req.Model,
			Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{Content: "```json\n{\"core_position\":\"" + position + "\",\"key_risks\":[\"risk\"],\"assumptions\":[\"assumption\"]}\n```"}}},
			Usage:   magpie.Usage{PromptTokens: 10, CompletionTokens: 4},
		}, nil
	}

	seat := selector.SeatConfig{Label: "Participant A", Persona: "Architect", PersonaTitle: "架构", ModelID: "test/model", Temperature: 0.3}
	session := &Session{ID: "draft-session", Topic: "draft topic", Mode: selector.ModeFast, DraftsPerSeat: 2, Seats: []selector.SeatConfig{seat}}
	engine := NewEngine(gw, nil, WithCallTimeouts(5*time.Second, 5*time.Second))

	st, seatErr := engine.callSeat(context.Background(), session, seat, 0, 1, PhaseBlindOpening,
		[]magpie.ChatMessage{{Role: "system", Content: "Round 1"}, {Role: "user", Content: "topic"}})
	if seatErr != nil {
		t.Fatalf("callSeat error: %v", seatErr)
	}

	if openingCalls.Load() != 2 {
		t.Fatalf("opening calls = %d, want 2", openingCalls.Load())
	}
	if len(gw.requests) != 3 {
		t.Fatalf("total calls = %d, want 3 (2 drafts + selector)", len(gw.requests))
	}
	if st.DraftCount != 2 || st.SelectedDraft != 2 {
		t.Fatalf("draft metadata = count %d selected %d", st.DraftCount, st.SelectedDraft)
	}
	if st.DraftReason != "second draft is stronger" {
		t.Fatalf("draft reason = %q", st.DraftReason)
	}
	if len(st.Drafts) != 2 || !strings.Contains(st.Drafts[1], "second draft") {
		t.Fatalf("drafts = %+v", st.Drafts)
	}
	if st.CorePosition != "second draft" {
		t.Fatalf("selected core position = %q, want second draft", st.CorePosition)
	}
	if st.PromptTokens != 25 || st.CompletionTokens != 13 {
		t.Fatalf("usage = %d/%d, want 25/13", st.PromptTokens, st.CompletionTokens)
	}
}

func TestCallSeatSingleDraftKeepsLedgerClean(t *testing.T) {
	gw := &fakeGateway{handler: func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		return &magpie.ChatResponse{
			Model:   req.Model,
			Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{Content: `{"core_position":"only draft","key_risks":[],"assumptions":[]}`}}},
			Usage:   magpie.Usage{PromptTokens: 3, CompletionTokens: 2},
		}, nil
	}}
	seat := selector.SeatConfig{Label: "Participant A", ModelID: "test/model"}
	session := &Session{ID: "single", Topic: "t", Mode: selector.ModeFast, Seats: []selector.SeatConfig{seat}}
	engine := NewEngine(gw, nil, WithCallTimeouts(5*time.Second, 5*time.Second))

	st, seatErr := engine.callSeat(context.Background(), session, seat, 0, 1, PhaseBlindOpening,
		[]magpie.ChatMessage{{Role: "system", Content: "Round 1"}, {Role: "user", Content: "t"}})
	if seatErr != nil {
		t.Fatalf("callSeat error: %v", seatErr)
	}
	if st.DraftCount != 0 || st.SelectedDraft != 0 || len(st.Drafts) != 0 {
		t.Fatalf("single draft should not persist draft metadata: %+v", st)
	}
	if len(gw.requests) != 1 {
		t.Fatalf("calls = %d, want 1", len(gw.requests))
	}
}
