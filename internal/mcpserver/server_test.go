package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"magpie-council/internal/debate"
	"magpie-council/internal/magpie"
	"magpie-council/internal/store"
)

type mockGateway struct {
	delay time.Duration
}

func (m *mockGateway) ListModels(context.Context) ([]magpie.Model, error) {
	return []magpie.Model{
		{ID: "openai/gpt-5-mini", OwnedBy: "openai", DisplayName: "GPT-5 Mini", Reasoning: false, ContextWindow: 128000},
		{ID: "anthropic/claude-sonnet-4", OwnedBy: "anthropic", DisplayName: "Claude Sonnet 4", Reasoning: true, ReasoningLevels: []string{"low", "high"}, ContextWindow: 200000},
		{ID: "deepseek/deepseek-chat", OwnedBy: "deepseek", DisplayName: "DeepSeek Chat", Reasoning: false, ContextWindow: 128000},
	}, nil
}

func (m *mockGateway) ListQuotas(context.Context, bool) ([]magpie.QuotaEntry, error) {
	rem := 80.0
	return []magpie.QuotaEntry{
		{Provider: "openai", Name: "OpenAI", Windows: []magpie.QuotaWindow{{Name: "5h", Remaining: &rem}}},
	}, nil
}

func (m *mockGateway) ChatCompletion(ctx context.Context, req magpie.ChatRequest, _ string) (*magpie.ChatResponse, error) {
	if m.delay > 0 {
		select {
		case <-time.After(m.delay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	sys := req.Messages[0].Content
	switch {
	case strings.Contains(sys, "Round 1"):
		return &magpie.ChatResponse{
			Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
				Content: `{"core_position":"采用纯 Tool MCP 设计","key_risks":["长任务超时"],"assumptions":["Magpie 透传 progress"]}`,
			}}},
		}, nil
	case strings.Contains(sys, "Round 2/"):
		return &magpie.ChatResponse{
			Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
				Content: `{"target":"Participant A","critique":"仍需支持 async 兜底","revision":"同步心跳 + async 轮询双保险","status":"CONVERGE"}`,
			}}},
		}, nil
	default:
		return &magpie.ChatResponse{
			Choices: []magpie.ChatChoice{{Message: magpie.ChatMessage{
				Content: `{"summary":"同步进度心跳与异步轮询结合是最佳实践。","consensus":["100% 纯 Tool 契约","每轮实时落盘"],"disagreements":[],"recommendations":["注册到 Magpie Library MCP"]}`,
			}}},
		}, nil
	}
}

func setupInMemoryPair(t *testing.T, gw magpie.Gateway) (*Server, *mcp.ClientSession, *[]mcp.ProgressNotificationParams, *sync.Mutex) {
	t.Helper()
	st, err := store.NewFSStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewFSStore: %v", err)
	}
	srv := New("test-v1", gw, st, debate.NewEngine(gw, st, debate.WithCallTimeouts(5*time.Second, 5*time.Second)))

	clientTransport, serverTransport := mcp.NewInMemoryTransports()
	ctx := context.Background()

	serverSession, err := srv.MCPServer().Connect(ctx, serverTransport, nil)
	if err != nil {
		t.Fatalf("server.Connect: %v", err)
	}
	t.Cleanup(func() {
		srv.Close()
		_ = serverSession.Close()
	})

	var progressMu sync.Mutex
	var notifications []mcp.ProgressNotificationParams
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "v1"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			progressMu.Lock()
			notifications = append(notifications, *req.Params)
			progressMu.Unlock()
		},
	})
	clientSession, err := client.Connect(ctx, clientTransport, nil)
	if err != nil {
		t.Fatalf("client.Connect: %v", err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })

	return srv, clientSession, &notifications, &progressMu
}

func TestMCPServerPureToolsProvidersSyncProgressAndSession(t *testing.T) {
	_, clientSession, notifications, progressMu := setupInMemoryPair(t, &mockGateway{})
	ctx := context.Background()

	// 1. Verify exactly 4 tools are registered.
	toolsRes, err := clientSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	if len(toolsRes.Tools) != 4 {
		t.Fatalf("got %d tools, want 4", len(toolsRes.Tools))
	}
	toolNames := map[string]bool{}
	for _, tool := range toolsRes.Tools {
		toolNames[tool.Name] = true
	}
	for _, expected := range []string{"council_providers", "council_debate", "council_session", "council_audit"} {
		if !toolNames[expected] {
			t.Errorf("missing expected tool %q", expected)
		}
	}

	// 2. Call council_providers.
	provRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name:      "council_providers",
		Arguments: map[string]any{"provider": "openai"},
	})
	if err != nil {
		t.Fatalf("council_providers error: %v", err)
	}
	if provRes.IsError {
		t.Fatalf("council_providers returned IsError: %+v", provRes.Content)
	}
	if len(provRes.Content) == 0 {
		t.Fatalf("council_providers returned empty content")
	}
	if tc, ok := provRes.Content[0].(*mcp.TextContent); !ok || !strings.Contains(tc.Text, "openai/gpt-5-mini") {
		t.Errorf("unexpected council_providers text: %+v", provRes.Content[0])
	}

	// 3. Call council_debate synchronously with a progress token.
	debateParams := &mcp.CallToolParams{
		Name: "council_debate",
		Arguments: map[string]any{
			"topic":    "评估纯 Tool MCP 方案",
			"provider": "auto",
			"mode":     "fast",
		},
	}
	debateParams.SetProgressToken("tok-123")

	debateRes, err := clientSession.CallTool(ctx, debateParams)
	if err != nil {
		t.Fatalf("council_debate error: %v", err)
	}
	if debateRes.IsError {
		t.Fatalf("council_debate returned IsError: %+v", debateRes.Content)
	}

	// Verify progress notifications arrived with matching token.
	progressMu.Lock()
	notifCount := len(*notifications)
	var firstToken any
	if notifCount > 0 {
		firstToken = (*notifications)[0].ProgressToken
	}
	progressMu.Unlock()

	if notifCount < 5 {
		t.Errorf("expected >=5 progress notifications, got %d", notifCount)
	}
	if firstToken != "tok-123" {
		t.Errorf("progress token = %v, want tok-123", firstToken)
	}

	// Extract session_id from StructuredContent and verify council_session recovery.
	var debateOut DebateOutput
	rawStruct, err := json.Marshal(debateRes.StructuredContent)
	if err != nil {
		t.Fatalf("marshal structured content: %v", err)
	}
	if err := json.Unmarshal(rawStruct, &debateOut); err != nil {
		t.Fatalf("unmarshal DebateOutput: %v", err)
	}
	if debateOut.SessionID == "" || debateOut.Status != debate.SessionCompleted || debateOut.TranscriptPath == "" {
		t.Fatalf("unexpected DebateOutput: %+v", debateOut)
	}

	// 4. Read Round 1 verbatim transcript via council_session.
	sessRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "council_session",
		Arguments: map[string]any{
			"session_id":         debateOut.SessionID,
			"include_transcript": true,
			"round":              1,
		},
	})
	if err != nil {
		t.Fatalf("council_session error: %v", err)
	}
	if tc, ok := sessRes.Content[0].(*mcp.TextContent); !ok || !strings.Contains(tc.Text, "采用纯 Tool MCP 设计") {
		t.Errorf("council_session round transcript missing expected text: %+v", sessRes.Content[0])
	}
}

func TestMCPServerAsyncDebateAndPolling(t *testing.T) {
	srv, clientSession, _, _ := setupInMemoryPair(t, &mockGateway{delay: 25 * time.Millisecond})
	ctx := context.Background()

	res, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "council_debate",
		Arguments: map[string]any{
			"topic":    "异步会议测试",
			"provider": "auto",
			"mode":     "fast",
			"async":    true,
		},
	})
	if err != nil {
		t.Fatalf("async council_debate error: %v", err)
	}
	var out DebateOutput
	b, _ := json.Marshal(res.StructuredContent)
	_ = json.Unmarshal(b, &out)
	if out.SessionID == "" {
		t.Fatalf("missing session_id in async output: %+v", out)
	}
	if out.Status != debate.SessionRunning {
		t.Fatalf("async initial status = %q, want running", out.Status)
	}

	// Wait for background goroutine and poll via council_session.
	srv.WaitBackground()

	pollRes, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "council_session",
		Arguments: map[string]any{
			"session_id":         out.SessionID,
			"include_transcript": true,
		},
	})
	if err != nil {
		t.Fatalf("council_session poll error: %v", err)
	}
	var sessOut SessionOutput
	b2, _ := json.Marshal(pollRes.StructuredContent)
	_ = json.Unmarshal(b2, &sessOut)
	if sessOut.Status != debate.SessionCompleted {
		t.Fatalf("polled status = %q, want completed", sessOut.Status)
	}
	if sessOut.Verdict == nil || sessOut.Transcript == "" {
		t.Fatalf("expected verdict and transcript in completed async session: %+v", sessOut)
	}
}

func TestMCPServerContextFilesAndFollowUpContinuation(t *testing.T) {
	_, clientSession, _, _ := setupInMemoryPair(t, &mockGateway{})
	ctx := context.Background()

	// Write a temporary context file for server-side reading.
	ctxFile := t.TempDir() + "/design.txt"
	if err := os.WriteFile(ctxFile, []byte("Hard constraint: zero CGO, local disk only."), 0o644); err != nil {
		t.Fatal(err)
	}

	res1, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "council_debate",
		Arguments: map[string]any{
			"topic":         "评估持久化方案",
			"provider":      "auto",
			"mode":          "fast",
			"preset":        "code_review",
			"context_files": []string{ctxFile},
			"max_rounds":    2,
		},
	})
	if err != nil || res1.IsError {
		t.Fatalf("initial council_debate failed: err=%v res=%+v", err, res1)
	}
	var out1 DebateOutput
	b1, _ := json.Marshal(res1.StructuredContent)
	_ = json.Unmarshal(b1, &out1)
	if out1.ReportHTMLPath == "" || out1.Preset != "code_review" {
		t.Fatalf("unexpected out1: %+v", out1)
	}

	// Follow-up continuation reusing session_id!
	res2, err := clientSession.CallTool(ctx, &mcp.CallToolParams{
		Name: "council_debate",
		Arguments: map[string]any{
			"session_id": out1.SessionID,
			"follow_up":  "补充约束：需要支持跨进程读取",
			"max_rounds": 1,
		},
	})
	if err != nil || res2.IsError {
		t.Fatalf("follow-up council_debate failed: err=%v res=%+v", err, res2)
	}
	var out2 DebateOutput
	b2, _ := json.Marshal(res2.StructuredContent)
	_ = json.Unmarshal(b2, &out2)
	if out2.RoundsCompleted != out1.RoundsCompleted+1 {
		t.Fatalf("expected continuation rounds=%d, got %d", out1.RoundsCompleted+1, out2.RoundsCompleted)
	}
}

func TestCouncilAuditTool(t *testing.T) {
	srv, clientSession, _, _ := setupInMemoryPair(t, &mockGateway{})
	st := srv.store
	sess := &debate.Session{
		ID:        "audit-tool",
		Status:    debate.SessionCompleted,
		Topic:     "audit tool",
		Provider:  "auto",
		Mode:      "fast",
		MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "audit it", Decision: debate.ClaimApprove, OperatorDecision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "audit it", Verified: true, Round: 1}}},
		}},
		Rounds: []debate.RoundRecord{{Number: 1, Statements: []debate.Statement{
			{SeatLabel: "Participant A", Round: 1, CorePosition: "audit it"},
		}}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	res, out, err := srv.handleAudit(context.Background(), nil, AuditInput{SessionID: "audit-tool", RequireSignOff: true, RequireEvidence: true})
	if err != nil {
		t.Fatalf("handleAudit: %v", err)
	}
	if !out.OK || out.Claims != 1 || out.ClaimsSignedOff != 1 {
		t.Fatalf("audit output = %+v", out.AuditReport)
	}
	if res == nil || len(res.Content) == 0 {
		t.Fatal("missing text content")
	}
	callRes, err := clientSession.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "council_audit",
		Arguments: AuditInput{
			SessionID:        "audit-tool",
			RequireSignOff:   true,
			RequireEvidence:  true,
			RequireSignature: true,
		},
	})
	if err != nil {
		t.Fatalf("council_audit call: %v", err)
	}
	if callRes.IsError {
		t.Fatalf("council_audit returned an error: %+v", callRes.Content)
	}
}

func TestCouncilAuditIncludesRemedies(t *testing.T) {
	srv, _, _, _ := setupInMemoryPair(t, &mockGateway{})
	st := srv.store
	sess := &debate.Session{
		ID: "audit-remedy", Status: debate.SessionCompleted, Topic: "remedy", Provider: "auto",
		Mode: "fast", MaxRounds: 1,
		Verdict: &debate.Verdict{Summary: "ok", Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "unbacked", Decision: debate.ClaimApprove,
				Evidence: []debate.ClaimEvidence{{SeatLabel: "Participant A", Quote: "nope", Verified: false, Round: 1}}},
		}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	_, out, err := srv.handleAudit(context.Background(), nil, AuditInput{SessionID: "audit-remedy"})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Remedies) == 0 {
		t.Fatal("expected remedies for a failing audit")
	}
	found := false
	for _, r := range out.Remedies {
		if r.Code == "evidence_unverified" && r.Advice != "" {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing evidence_unverified remedy: %+v", out.Remedies)
	}
	if !strings.Contains(out.Markdown, "怎么修") {
		t.Fatalf("markdown missing remedy section:\n%s", out.Markdown)
	}

	off := false
	_, quiet, err := srv.handleAudit(context.Background(), nil, AuditInput{SessionID: "audit-remedy", Explain: &off})
	if err != nil {
		t.Fatal(err)
	}
	if len(quiet.Remedies) != 0 || strings.Contains(quiet.Markdown, "怎么修") {
		t.Fatalf("explain=false still emitted remedies: %+v", quiet.Remedies)
	}
}
