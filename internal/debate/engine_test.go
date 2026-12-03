package debate

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"magpie-council/internal/magpie"
	"magpie-council/internal/selector"
)

type fakeGateway struct {
	mu          sync.Mutex
	requests    []magpie.ChatRequest
	sessions    []string
	routeBySess map[string]*magpie.RouteResponse
	handler     func(req magpie.ChatRequest) (*magpie.ChatResponse, error)
}

func (f *fakeGateway) ListModels(context.Context) ([]magpie.Model, error) { return nil, nil }
func (f *fakeGateway) ListQuotas(context.Context, bool) ([]magpie.QuotaEntry, error) {
	return nil, nil
}
func (f *fakeGateway) ChatCompletion(_ context.Context, req magpie.ChatRequest, sessionID string) (*magpie.ChatResponse, error) {
	f.mu.Lock()
	f.requests = append(f.requests, req)
	f.sessions = append(f.sessions, sessionID)
	f.mu.Unlock()
	return f.handler(req)
}
func (f *fakeGateway) GetRoute(_ context.Context, sessionID string) (*magpie.RouteResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.routeBySess != nil {
		if r, ok := f.routeBySess[sessionID]; ok {
			return r, nil
		}
	}
	return &magpie.RouteResponse{Session: sessionID}, nil
}

func testSelection() *selector.Selection {
	return &selector.Selection{
		Mode:     selector.ModeFast,
		Provider: "auto",
		Seats: []selector.SeatConfig{
			{Label: "Participant A", Persona: "Architect", PersonaTitle: "架构视角", ModelID: "openai/gpt-secret-a", Temperature: 0.3},
			{Label: "Participant B", Persona: "RedTeam", PersonaTitle: "红队挑刺", ModelID: "anthropic/claude-secret-b", Temperature: 0.7},
			{Label: "Participant C", Persona: "Pragmatist", PersonaTitle: "工程落地", ModelID: "deepseek/ds-secret-c", Temperature: 0.5},
		},
		Judge: selector.JudgeConfig{ModelID: "anthropic/claude-secret-b"},
	}
}

func TestEngineBlindOpeningAnonymousCrossExamAndEarlyStop(t *testing.T) {
	gw := &fakeGateway{}
	gw.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		sys := req.Messages[0].Content
		user := req.Messages[1].Content

		// Verify strict anonymity: no participant prompt may expose real ModelIDs!
		if !strings.Contains(sys, "终局裁判") {
			for _, secret := range []string{"openai/gpt-secret-a", "anthropic/claude-secret-b", "deepseek/ds-secret-c"} {
				if strings.Contains(sys, secret) || strings.Contains(user, secret) {
					t.Errorf("ANONYMITY VIOLATION: leaked model ID %q in prompt", secret)
				}
			}
		}

		switch {
		case strings.Contains(sys, "Round 1"):
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: "<think>internal thought</think>\n```json\n" +
						`{"core_position":"使用 Go 单二进制实现","key_risks":["生态较 TS 略小","需自写状态机"],"assumptions":["并发量中等"]}` +
						"\n```",
				}}},
				Usage: magpie.Usage{PromptTokens: 100, CompletionTokens: 60},
			}, nil

		case strings.Contains(sys, "Round 2/"):
			status := "CONVERGE"
			if req.Model == "deepseek/ds-secret-c" {
				status = "REVISE"
			}
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"target":"Participant A","critique":"边界超时必须拆单调用","revision":"支持 Go 单二进制并补齐超时隔离","status":"` + status + `"}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 150, CompletionTokens: 70},
			}, nil

		case strings.Contains(sys, "终局裁判"):
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"summary":"三方一致认可 Go 单二进制方案并补齐单轮容错","consensus":["采用 Go 单二进制","每轮实时落盘"],"disagreements":[{"issue":"异步超时上限","pro":"15分钟足够","con":"极长推理可能需要更久"}],"recommendations":["先完成 CLI 闭环","再挂载 Magpie Router"]}`,
				}}},
			}, nil

		default:
			t.Errorf("unexpected call (should have early-stopped before Round 3!): sys=%s", sys)
			return nil, errors.New("unexpected round 3 call")
		}
	}

	var progressEvents []ProgressEvent
	var progMu sync.Mutex

	eng := NewEngine(gw, nil, WithCallTimeouts(5*time.Second, 5*time.Second))
	sess, err := eng.Run(context.Background(), RunRequest{
		Topic:     "是否采用 Go 从零构建 magpie-council？",
		Context:   "需要毫秒级冷启动与零 Node 依赖。",
		Selection: testSelection(),
		MaxRounds: 4,
	}, func(ev ProgressEvent) {
		progMu.Lock()
		progressEvents = append(progressEvents, ev)
		progMu.Unlock()
	})
	if err != nil {
		t.Fatalf("Engine.Run error: %v", err)
	}
	if sess.Status != SessionCompleted {
		t.Fatalf("status = %q, want completed", sess.Status)
	}
	// 2 of 3 seats voted CONVERGE in Round 2 -> must early stop at Round 2 (not 4)!
	if len(sess.Rounds) != 2 {
		t.Fatalf("got %d rounds, want 2 (early stop)", len(sess.Rounds))
	}
	if sess.Verdict == nil || sess.Verdict.StopReason != "early_stop_converged" {
		t.Fatalf("unexpected verdict: %+v", sess.Verdict)
	}
	if len(sess.Verdict.Consensus) != 2 || len(sess.Verdict.Disagreements) != 1 || len(sess.Verdict.Recommendations) != 2 {
		t.Errorf("verdict fields incomplete: %+v", sess.Verdict)
	}
	if len(progressEvents) < 7 {
		t.Errorf("expected progress heartbeats for each seat + phases, got %d", len(progressEvents))
	}
}

func TestEngineSeatFaultToleranceAndJudgeFailover(t *testing.T) {
	gw := &fakeGateway{}
	gw.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		// Seat B (also primary judge) completely fails every call!
		if req.Model == "anthropic/claude-secret-b" {
			return nil, errors.New("upstream 504 timeout")
		}
		sys := req.Messages[0].Content
		switch {
		case strings.Contains(sys, "Round 1"):
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"core_position":"立场A","key_risks":["风险1"],"assumptions":["假设1"]}`,
				}}},
			}, nil
		case strings.Contains(sys, "Round 2/"):
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"target":"Participant A","critique":"存在根本价值分歧","revision":"坚持原方案","status":"DEADLOCK"}`,
				}}},
			}, nil
		default:
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"summary":"僵局由用户决策","consensus":["核心问题已厘清"],"disagreements":[],"recommendations":["补充业务约束"]}`,
				}}},
			}, nil
		}
	}

	eng := NewEngine(gw, nil, WithCallTimeouts(5*time.Second, 5*time.Second))
	sess, err := eng.Run(context.Background(), RunRequest{
		Topic:     "测试单席位故障与裁判降级",
		Selection: testSelection(),
		MaxRounds: 3,
	}, nil)
	if err != nil {
		t.Fatalf("Engine.Run should tolerate 1 failed seat, got error: %v", err)
	}
	if sess.Status != SessionCompleted {
		t.Fatalf("status = %q, want completed", sess.Status)
	}
	if !sess.Rounds[0].Statements[1].Absent {
		t.Errorf("expected Seat B to be marked Absent in Round 1")
	}
	if sess.Rounds[0].ActiveCount != 2 {
		t.Errorf("Round 1 ActiveCount = %d, want 2", sess.Rounds[0].ActiveCount)
	}
	if sess.Verdict == nil || sess.Verdict.StopReason != "early_stop_deadlock" {
		t.Fatalf("expected early_stop_deadlock, got %+v", sess.Verdict)
	}
	if sess.Verdict.JudgeModel == "anthropic/claude-secret-b" {
		t.Errorf("expected judge failover away from failing primary judge")
	}
}

func TestExtractJSONObjectEdgeCases(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want bool
	}{
		{"plain", `{"a":1}`, true},
		{"fenced", "here is json:\n```json\n{\"a\":\"hello } world\"}\n```", true},
		{"think_prefix", "<think>some {broken</think>\n{\"core_position\":\"ok\"}", true},
		{"none", "no json here at all", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := extractJSONObject(stripThinkTags(tc.in))
			if ok != tc.want {
				t.Fatalf("ok = %v, want %v (got=%q)", ok, tc.want, got)
			}
		})
	}
}

func TestEngineKeepaliveHeartbeatFinalRoundConvergedClampingAndContextCap(t *testing.T) {
	gw := &fakeGateway{}
	gw.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		time.Sleep(45 * time.Millisecond)
		if req.MaxTokens > 2048 {
			t.Errorf("MaxTokens=%d exceeded clamped MaxOutputTokens=2048", req.MaxTokens)
		}
		sys := req.Messages[0].Content
		switch {
		case strings.Contains(sys, "Round 1"):
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"core_position":"立场一致","key_risks":["r1"],"assumptions":["a1"]}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 10, CompletionTokens: 20},
			}, nil
		case strings.Contains(sys, "Round 2/"):
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"target":"Participant A","critique":"补充细节","revision":"完全收敛","status":"CONVERGE"}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 15, CompletionTokens: 25},
			}, nil
		default:
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"summary":"最终达成一致","consensus":["共识1"],"disagreements":[],"recommendations":["建议1"]}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 30, CompletionTokens: 40},
			}, nil
		}
	}

	sel := testSelection()
	for i := range sel.Seats {
		sel.Seats[i].Reasoning = true
		sel.Seats[i].MaxOutputTokens = 2048
	}
	sel.Judge.Reasoning = true
	sel.Judge.MaxOutputTokens = 2048

	var events []ProgressEvent
	var mu sync.Mutex

	eng := NewEngine(gw, nil,
		WithCallTimeouts(5*time.Second, 5*time.Second),
		WithHeartbeatInterval(15*time.Millisecond),
		WithMaxContextRunes(40),
	)
	sess, err := eng.Run(context.Background(), RunRequest{
		Topic:     "测试保活心跳与最终轮收敛",
		Context:   strings.Repeat("很长的背景说明文字", 20),
		Selection: sel,
		MaxRounds: 2,
	}, func(ev ProgressEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	})
	if err != nil {
		t.Fatalf("Engine.Run error: %v", err)
	}
	if !sess.ContextTruncated {
		t.Errorf("expected ContextTruncated=true")
	}
	if sess.Verdict == nil || sess.Verdict.StopReason != "converged" {
		t.Fatalf("expected final-round stop_reason=converged, got %+v", sess.Verdict)
	}
	// Total tokens: 3*(10+15)+30 = 105 prompt, 3*(20+25)+40 = 175 completion.
	if sess.TotalPromptTokens != 105 || sess.TotalCompletionTokens != 175 {
		t.Errorf("unexpected token totals: in=%d out=%d, want 105/175", sess.TotalPromptTokens, sess.TotalCompletionTokens)
	}

	// Verify keepalive messages fired and progress stayed strictly non-decreasing.
	mu.Lock()
	defer mu.Unlock()
	keepaliveCount := 0
	prev := -1.0
	for _, ev := range events {
		if ev.Progress < prev {
			t.Errorf("progress moved backwards: %v -> %v (%s)", prev, ev.Progress, ev.Message)
		}
		prev = ev.Progress
		if strings.Contains(ev.Message, "waiting on") {
			keepaliveCount++
		}
	}
	if keepaliveCount == 0 {
		t.Errorf("expected periodic keepalive progress events during slow calls, got 0 (total events=%d)", len(events))
	}
}

func TestEnginePerSeatSessionBordaRouteTracingAndContinuation(t *testing.T) {
	gw := &fakeGateway{
		routeBySess: map[string]*magpie.RouteResponse{
			"council-sess-cont-seat-a": {
				Session: "council-sess-cont-seat-a",
				Route: &magpie.RouteInfo{
					Served: "openai/gpt-5-actual",
					Tries:  []magpie.RouteTry{{Model: "a", Status: 503}, {Model: "openai/gpt-5-actual", Status: 200, Done: true}},
				},
			},
		},
	}
	gw.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		if !req.FastFallback {
			t.Errorf("expected FastFallback=true in fast mode")
		}
		sys := req.Messages[0].Content
		switch {
		case strings.Contains(sys, "Round 1"):
			// Test stray leading JSON object before the real fenced JSON block.
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: "ignore {\"noise\":1}\n```json\n{\"core_position\":\"核心方案\",\"key_risks\":[\"r1\"],\"assumptions\":[\"a1\"]}\n```",
				}}},
				Usage: magpie.Usage{PromptTokens: 100, CompletionTokens: 50},
			}, nil
		case strings.Contains(sys, "Round 2/") || strings.Contains(sys, "Round 3/"):
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"target":"Participant A","critique":"反例分析","revision":"收敛立场","status":"CONVERGE","confidence":9,"peer_ranking":["Participant C","Participant B","Participant A"]}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 120, CompletionTokens: 60},
			}, nil
		default:
			return &magpie.ChatResponse{
				Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
					Content: `{"summary":"整合 Borda 评分后的裁决","consensus":["共识"],"disagreements":[],"recommendations":["执行"]}`,
				}}},
				Usage: magpie.Usage{PromptTokens: 200, CompletionTokens: 80},
			}, nil
		}
	}

	sel := testSelection()
	for i := range sel.Seats {
		sel.Seats[i].Pricing = &magpie.ModelPricing{Prompt: "0.000001", Completion: "0.000002"}
	}
	sel.Judge.Pricing = &magpie.ModelPricing{Prompt: "0.000001", Completion: "0.000002"}

	eng := NewEngine(gw, nil, WithCallTimeouts(5*time.Second, 5*time.Second), WithHeartbeatInterval(0))
	sess, err := eng.Run(context.Background(), RunRequest{
		SessionID: "sess-cont",
		Topic:     "测试 Per-Seat Session、Borda 评分与续辩",
		Selection: sel,
		MaxRounds: 2,
	}, nil)
	if err != nil {
		t.Fatalf("Run error: %v", err)
	}

	// Verify distinct per-seat X-Magpie-Session headers were sent!
	seenSess := map[string]bool{}
	for _, s := range gw.sessions {
		seenSess[s] = true
	}
	for _, want := range []string{"council-sess-cont-seat-a", "council-sess-cont-seat-b", "council-sess-cont-seat-c", "council-sess-cont-judge"} {
		if !seenSess[want] {
			t.Errorf("missing isolated session header %q in %v", want, gw.sessions)
		}
	}

	// Verify Magpie route & failover trace captured on Seat A.
	if sess.Rounds[0].Statements[0].ServedModel != "openai/gpt-5-actual" || sess.Rounds[0].Statements[0].FailoverTries != 1 {
		t.Errorf("route trace not captured: %+v", sess.Rounds[0].Statements[0])
	}
	// Verify Borda scores computed (Participant C ranked top by A and B -> 4 pts).
	if sess.Verdict == nil || sess.Verdict.BordaScores["Participant C"] < 3 {
		t.Errorf("expected Participant C top Borda score, got %+v", sess.Verdict)
	}
	// Verify USD cost calculated.
	if sess.EstimatedCostUSD <= 0 {
		t.Errorf("expected EstimatedCostUSD > 0, got %v", sess.EstimatedCostUSD)
	}

	// Verify multi-turn continuation adds Round 3 with follow-up preserved!
	continued, err := eng.ContinueSession(context.Background(), sess, "新增约束：必须零 CGO", 1, nil)
	if err != nil {
		t.Fatalf("ContinueSession error: %v", err)
	}
	if len(continued.Rounds) != 3 {
		t.Fatalf("expected 3 total rounds after continuation, got %d", len(continued.Rounds))
	}
	if continued.Rounds[2].FollowUp != "新增约束：必须零 CGO" {
		t.Errorf("Round 3 FollowUp = %q", continued.Rounds[2].FollowUp)
	}

	// Verify running session cannot be continued concurrently.
	continued.Status = SessionRunning
	if err := eng.PrepareContinuation(continued, "dup", 1); err == nil {
		t.Errorf("expected error when continuing a still-running session")
	}

	// Verify pure-language localization (no mixed headers).
	continued.Status = SessionCompleted
	zhText := FormatVerdictSummaryLocalized(continued, "zh")
	if !strings.Contains(zhText, "议会裁决") || strings.Contains(zhText, "Council Verdict") {
		t.Errorf("zh summary should not contain English header: %s", zhText)
	}
	enText := FormatVerdictSummaryLocalized(continued, "en")
	if !strings.Contains(enText, "Council Verdict") || strings.Contains(enText, "核心共识") {
		t.Errorf("en summary should not contain Chinese headers: %s", enText)
	}
}

type faultInjectStore struct {
	mu              sync.Mutex
	fullSaves       int
	checkpointSaves int
	failOnCompleted bool
	delay           time.Duration
	locked          bool
}

func (s *faultInjectStore) Save(sess *Session) (string, error) {
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fullSaves++
	if s.failOnCompleted && sess.Status == SessionCompleted {
		return "", errors.New("simulated disk full on terminal save")
	}
	return "/tmp/" + sess.ID + "/transcript.md", nil
}

func (s *faultInjectStore) SaveCheckpoint(sess *Session) (string, error) {
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.checkpointSaves++
	return "/tmp/" + sess.ID + "/transcript.md", nil
}

func (s *faultInjectStore) TryLockSession(string) (func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locked {
		return nil, errors.New("already locked")
	}
	s.locked = true
	return func() {
		s.mu.Lock()
		s.locked = false
		s.mu.Unlock()
	}, nil
}

func (s *faultInjectStore) IsSessionLocked(string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.locked
}

func TestEngineAsyncBudgetDeterministicMatchingFallbackAndDecoupledPersist(t *testing.T) {
	// 1. AsyncRunTimeout scales with 7 seats x 5 rounds in deep mode (> 15m, <= 60m).
	eng := NewEngine(&fakeGateway{}, nil)
	deepSess := &Session{
		Mode:      selector.ModeDeep,
		MaxRounds: 5,
		Seats:     make([]selector.SeatConfig, 7),
		Judge:     selector.JudgeConfig{ModelID: "my-relay/deepseek-reasoner"},
	}
	for i := range deepSess.Seats {
		deepSess.Seats[i] = selector.SeatConfig{ModelID: fmt.Sprintf("my-relay/m%d", i+1)}
	}
	budget := eng.AsyncRunTimeout(deepSess)
	if budget <= 15*time.Minute || budget > 60*time.Minute {
		t.Fatalf("AsyncRunTimeout(7 seats, 5 deep rounds) = %v, want (15m, 60m]", budget)
	}

	// 2. Deterministic matchSeatLabel: Participant 1 vs Participant 10 must never collide.
	valid := map[string]string{
		"participant 1":  "Participant 1",
		"participant 10": "Participant 10",
		"participant a":  "Participant A",
	}
	for i := 0; i < 20; i++ {
		if got, ok := matchSeatLabel("Participant 10 (安全)", valid); !ok || got != "Participant 10" {
			t.Fatalf("matchSeatLabel('Participant 10 (安全)') = (%q, %v), want Participant 10", got, ok)
		}
		if got, ok := matchSeatLabel("Participant 1", valid); !ok || got != "Participant 1" {
			t.Fatalf("matchSeatLabel('Participant 1') = (%q, %v), want Participant 1", got, ok)
		}
		if got, ok := matchSeatLabel("A", valid); !ok || got != "Participant A" {
			t.Fatalf("matchSeatLabel('A') = (%q, %v), want Participant A", got, ok)
		}
		if got, ok := matchSeatLabel("Participant AB", valid); ok {
			t.Fatalf("expected non-boundary prefix 'Participant AB' rejected, got %q", got)
		}
	}

	// 3. Decoupled persistence uses SaveCheckpoint mid-round, surfaces terminal Save errors,
	//    and delivers slow progress notifications strictly monotonically outside progressMu.
	gw := &fakeGateway{}
	gw.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		sys := req.Messages[0].Content
		switch {
		case strings.Contains(sys, "Round 1"):
			return &magpie.ChatResponse{Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
				Content: `{"core_position":"方案A","key_risks":["r"],"assumptions":["a"]}`,
			}}}}, nil
		case strings.Contains(sys, "Round 2/"):
			return &magpie.ChatResponse{Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
				Content: `{"target":"Participant A","critique":"边界漏洞","revision":"统一收敛","status":"CONVERGE"}`,
			}}}}, nil
		default:
			// Simulate judge failure to also verify enriched local fallback verdict.
			return nil, errors.New("all judges unavailable")
		}
	}
	st := &faultInjectStore{delay: 5 * time.Millisecond, failOnCompleted: true}
	engSlow := NewEngine(gw, st, WithCallTimeouts(5*time.Second, 5*time.Second), WithHeartbeatInterval(0))

	var progMu sync.Mutex
	var gotProgress []float64
	sess, runErr := engSlow.Run(context.Background(), RunRequest{
		SessionID: "sess-decoupled",
		Topic:     "测试锁外落盘与终态报错",
		Selection: testSelection(),
		MaxRounds: 2,
	}, func(ev ProgressEvent) {
		time.Sleep(5 * time.Millisecond)
		progMu.Lock()
		gotProgress = append(gotProgress, ev.Progress)
		progMu.Unlock()
	})
	if runErr == nil || !strings.Contains(runErr.Error(), "persist completed session") {
		t.Fatalf("expected terminal persistence error surfaced, got err=%v", runErr)
	}
	if st.checkpointSaves == 0 || st.fullSaves == 0 {
		t.Fatalf("expected both checkpointSaves (%d) and fullSaves (%d) > 0", st.checkpointSaves, st.fullSaves)
	}
	if sess.Verdict == nil || !sess.Verdict.FallbackUsed || len(sess.Verdict.Consensus) == 0 || len(sess.Verdict.Recommendations) == 0 {
		t.Fatalf("expected enriched local fallback verdict with consensus + recommendations, got %+v", sess.Verdict)
	}
	progMu.Lock()
	for i := 1; i < len(gotProgress); i++ {
		if gotProgress[i] < gotProgress[i-1] {
			t.Errorf("progress moved backwards: %v", gotProgress)
		}
	}
	progMu.Unlock()

	// 4. Chinese progress message localization (zero English Round/Participant leak).
	runningSess := &Session{
		ID:              "sess-zh-prog",
		Status:          SessionRunning,
		Mode:            selector.ModeDeep,
		MaxRounds:       5,
		ProgressMessage: "Round 2/5: Participant G finished [REVISE]",
	}
	zhRunning := FormatVerdictSummaryLocalized(runningSess, "zh")
	if strings.Contains(zhRunning, "Participant G") || !strings.Contains(zhRunning, "席位 G 已完成发言") {
		t.Errorf("expected pure Chinese progress message, got:\n%s", zhRunning)
	}

	// 5. Continuation enforces maxTotalSessionRounds cap (16).
	maxed := &Session{
		ID:     "sess-maxed",
		Status: SessionCompleted,
		Seats:  testSelection().Seats,
		Rounds: make([]RoundRecord, maxTotalSessionRounds),
	}
	if err := eng.PrepareContinuation(maxed, "more", 2); err == nil || !strings.Contains(err.Error(), "maximum total round limit") {
		t.Fatalf("expected maxTotalSessionRounds error, got: %v", err)
	}

	// 6. extractBestJSONObject must scan multiple unfenced top-level JSON objects cleanly
	//    (regression guard for switch-break loop bug) and strip unclosed <think> tags.
	multiRaw := `note {"noise": 1} then real verdict: {"summary":"final decision","consensus":["c1"],"recommendations":["r1"]}`
	gotJSON, ok := extractBestJSONObject(multiRaw, "summary", "consensus", "recommendations")
	if !ok || !strings.Contains(gotJSON, `"final decision"`) {
		t.Fatalf("extractBestJSONObject missed second top-level JSON object: ok=%v got=%q", ok, gotJSON)
	}
	if stripped := stripThinkTags("prefix <think>unclosed chain of thought"); stripped != "prefix" {
		t.Errorf("stripThinkTags did not remove unclosed <think> block: %q", stripped)
	}

	// 7. Per-model context capacity: session uses MAX window (never drags strong models down to weakest seat),
	//    while individual smaller-window seats are trimmed privately at call time.
	cases := []struct {
		mode     string
		win      int
		override int
		want     int
	}{
		{selector.ModeDeep, 1_000_000, 0, 160_000},
		{selector.ModeDeep, 200_000, 0, 96_000},
		{selector.ModeDeep, 128_000, 0, 64_000},
		{selector.ModeDeep, 32_000, 0, 16_000},
		{selector.ModeFast, 128_000, 0, 32_000},
		{selector.ModeDeep, 1_000_000, 15_000, 15_000},
	}
	for _, tc := range cases {
		sel := &selector.Selection{
			Mode:  tc.mode,
			Seats: []selector.SeatConfig{{ContextWindow: tc.win}},
			Judge: selector.JudgeConfig{ContextWindow: tc.win},
		}
		if got := eng.ContextBudgetForSelection(sel, tc.override); got != tc.want {
			t.Errorf("ContextBudgetForSelection(mode=%s, win=%d, override=%d) = %d, want %d", tc.mode, tc.win, tc.override, got, tc.want)
		}
	}

	// Mixed 1M + 32k council: 1M seat receives 100% untruncated 45k context, 32k seat gets trimmed head+tail.
	mixedSel := &selector.Selection{
		Mode:     selector.ModeDeep,
		Provider: "auto",
		Seats: []selector.SeatConfig{
			{Label: "Participant A", Persona: "Architect", PersonaTitle: "架构视角", ModelID: "big/1m-model", ContextWindow: 1_000_000, Temperature: 0.3},
			{Label: "Participant B", Persona: "RedTeam", PersonaTitle: "红队挑刺", ModelID: "small/32k-model", ContextWindow: 32_000, Temperature: 0.6},
		},
		Judge: selector.JudgeConfig{ModelID: "big/1m-model", ContextWindow: 1_000_000},
	}
	var bigSawFull, smallSawTrimmed atomic.Bool
	mixedGW := &fakeGateway{}
	mixedGW.handler = func(req magpie.ChatRequest) (*magpie.ChatResponse, error) {
		userPrompt := req.Messages[1].Content
		if req.Model == "big/1m-model" && strings.Contains(userPrompt, "MIDDLE_SECRET_TOKEN") {
			bigSawFull.Store(true)
		}
		if req.Model == "small/32k-model" && !strings.Contains(userPrompt, "MIDDLE_SECRET_TOKEN") &&
			strings.Contains(userPrompt, "HEAD_OK") && strings.Contains(userPrompt, "TAIL_OK") {
			smallSawTrimmed.Store(true)
		}
		if strings.Contains(req.Messages[0].Content, "终局裁判") {
			return &magpie.ChatResponse{Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
				Content: `{"summary":"ok","consensus":["c"],"disagreements":[],"recommendations":["r"]}`,
			}}}}, nil
		}
		return &magpie.ChatResponse{Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
			Content: `{"core_position":"ok","key_risks":["r"],"assumptions":["a"]}`,
		}}}}, nil
	}
	mixedEng := NewEngine(mixedGW, nil, WithCallTimeouts(5*time.Second, 5*time.Second), WithHeartbeatInterval(0))
	hugeCtx := "HEAD_OK\n" + strings.Repeat("a", 22000) + "\nMIDDLE_SECRET_TOKEN\n" + strings.Repeat("b", 22000) + "\nTAIL_OK"
	mixedSess, err := mixedEng.Run(context.Background(), RunRequest{
		Topic:     "测试异构窗口不互拖后腿",
		Context:   hugeCtx,
		Selection: mixedSel,
		MaxRounds: 1,
	}, nil)
	if err != nil {
		t.Fatalf("mixed Run error: %v", err)
	}
	if mixedSess.ContextTruncated {
		t.Errorf("expected session ContextTruncated=false when max window is 1M")
	}
	if !bigSawFull.Load() {
		t.Errorf("expected 1M seat to receive 100%% untruncated context including MIDDLE_SECRET_TOKEN")
	}
	if !smallSawTrimmed.Load() {
		t.Errorf("expected 32k seat to receive head+tail trimmed context omitting MIDDLE_SECRET_TOKEN")
	}
}
