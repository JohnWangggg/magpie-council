package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"magpie-council/internal/magpie"
)

func startMockMagpieServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.RequestURI() {
		case "/v1/models":
			_, _ = w.Write([]byte(`{
				"object": "list",
				"data": [
					{"id": "openai/gpt-5-mini", "owned_by": "openai", "display_name": "GPT-5 Mini", "reasoning": false, "context_window": 128000},
					{"id": "anthropic/claude-sonnet-4", "owned_by": "anthropic", "display_name": "Claude Sonnet 4", "reasoning": true, "reasoning_levels": ["low","high"], "context_window": 200000},
					{"id": "deepseek/deepseek-chat", "owned_by": "deepseek", "display_name": "DeepSeek Chat", "reasoning": false, "context_window": 128000}
				]
			}`))
		case "/v1/magpie/quotas?kept=1":
			_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
		case "/v1/chat/completions":
			var req magpie.ChatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			sys := ""
			if len(req.Messages) > 0 {
				sys = req.Messages[0].Content
			}
			switch {
			case strings.Contains(sys, "Round 1"):
				_, _ = w.Write([]byte(`{"id":"1","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"{\"core_position\":\"推荐 Go 单二进制\",\"key_risks\":[\"需维护状态机\"],\"assumptions\":[\"本地运行\"]}"}}]}`))
			case strings.Contains(sys, "Round 2/"):
				_, _ = w.Write([]byte(`{"id":"2","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"{\"target\":\"Participant A\",\"critique\":\"需补充单轮容错\",\"revision\":\"赞同 Go 单二进制并隔离单席位超时\",\"status\":\"CONVERGE\"}"}}]}`))
			default:
				_, _ = w.Write([]byte(`{"id":"3","model":"m","choices":[{"index":0,"message":{"role":"assistant","content":"{\"summary\":\"Go 单二进制是最佳方案。\",\"consensus\":[\"零 Node 依赖\",\"毫秒级冷启动\"],\"disagreements\":[],\"recommendations\":[\"编译安装并注册进 Magpie Library\"]}"}}]}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestCLISubcommandsAndStdioMCPEndToEnd(t *testing.T) {
	mockSrv := startMockMagpieServer(t)
	dataDir := t.TempDir()

	// Build temporary test binary.
	binPath := filepath.Join(t.TempDir(), "magpie-council")
	buildCmd := exec.Command("go", "build", "-o", binPath, ".")
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("go build failed: %v\n%s", err, string(out))
	}

	// 1. Test `providers` subcommand.
	provCmd := exec.Command(binPath, "providers", "--base-url", mockSrv.URL)
	provOut, err := provCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("providers failed: %v\n%s", err, string(provOut))
	}
	if !strings.Contains(string(provOut), "deepseek") || !strings.Contains(string(provOut), "openai") {
		t.Fatalf("unexpected providers output:\n%s", string(provOut))
	}

	// 2. Test `run` subcommand end-to-end (with zero provider flag -> defaults to auto from config!).
	runCmd := exec.Command(binPath, "run",
		"--base-url", mockSrv.URL,
		"--data-dir", dataDir,
		"是否采用 Go 构建 magpie-council？",
	)
	runCmd.Env = append(os.Environ(), "MAGPIE_COUNCIL_CONFIG="+filepath.Join(dataDir, "config.json"), "MAGPIE_COUNCIL_LANG=zh")
	runOut, err := runCmd.Output()
	if err != nil {
		t.Fatalf("run failed: %v", err)
	}
	if !strings.Contains(string(runOut), "议会裁决") || !strings.Contains(string(runOut), "Go 单二进制是最佳方案") {
		t.Fatalf("unexpected run stdout:\n%s", string(runOut))
	}

	// 3. Test `session --list`.
	listCmd := exec.Command(binPath, "session", "--data-dir", dataDir, "--list")
	listOut, err := listCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("session --list failed: %v\n%s", err, string(listOut))
	}
	if !strings.Contains(string(listOut), "completed") {
		t.Fatalf("expected completed session in list:\n%s", string(listOut))
	}

	// 4. Test real stdio MCP transport via mcp.CommandTransport.
	ctx := context.Background()
	mcpCmd := exec.Command(binPath, "mcp", "--base-url", mockSrv.URL, "--data-dir", dataDir)
	mcpCmd.Env = append(os.Environ(), "MAGPIE_BASE_URL="+mockSrv.URL)

	client := mcp.NewClient(&mcp.Implementation{Name: "e2e-cli-client", Version: "v1"}, nil)
	session, err := client.Connect(ctx, &mcp.CommandTransport{Command: mcpCmd}, nil)
	if err != nil {
		t.Fatalf("stdio MCP connect failed: %v", err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatalf("stdio ListTools failed: %v", err)
	}
	if len(tools.Tools) != 4 {
		t.Fatalf("stdio MCP exposed %d tools, want 4", len(tools.Tools))
	}

	callRes, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name: "council_debate",
		Arguments: map[string]any{
			"topic":    "验证真实 stdio MCP 进程调用",
			"provider": "auto",
			"mode":     "fast",
		},
	})
	if err != nil {
		t.Fatalf("stdio council_debate failed: %v", err)
	}
	if callRes.IsError {
		t.Fatalf("stdio council_debate returned error: %+v", callRes.Content)
	}
}

func TestHelpIsNotAnError(t *testing.T) {
	// `--help` must exit 0; scripts that check the status should not see a failure
	// just because the user asked for usage.
	err := run([]string{"trash", "--help"})
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("expected flag.ErrHelp, got %v", err)
	}
	if err := run([]string{"definitely-not-a-command"}); err == nil || errors.Is(err, flag.ErrHelp) {
		t.Fatalf("an unknown command should be a real error, got %v", err)
	}
}
