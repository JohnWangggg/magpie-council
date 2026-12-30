package mcpserver

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/magpie"
	"magpie-council/internal/selector"
	"magpie-council/internal/signing"
	"magpie-council/internal/sourcecheck"
	"magpie-council/internal/store"
)

const (
	orphanRunningGracePeriod = 15 * time.Second
	staleRunningThreshold    = 20 * time.Minute
)

// Server wraps the official Go MCP server and council dependencies.
type Server struct {
	mcpServer *mcp.Server
	gateway   magpie.Gateway
	store     *store.FSStore
	engine    *debate.Engine

	bgCtx    context.Context
	bgCancel context.CancelFunc
	wg       sync.WaitGroup
}

// ProvidersInput defines parameters for council_providers.
type ProvidersInput struct {
	Provider string `json:"provider,omitempty" jsonschema:"Optional provider ID, custom display name (e.g. 自建中转), or substring filter"`
}

// ProvidersOutput is the structured output of council_providers.
type ProvidersOutput struct {
	Providers       []selector.ProviderSummary `json:"providers"`
	TotalProviders  int                        `json:"total_providers"`
	TotalModels     int                        `json:"total_models"`
	QuotaTelemetry  bool                       `json:"quota_telemetry"`
	QuotaFetchError string                     `json:"quota_fetch_error,omitempty"`
	GatewayLimited  bool                       `json:"gateway_limited,omitempty"`
	GatewayKeyNote  string                     `json:"gateway_key_note,omitempty"`
}

// DebateInput defines parameters for council_debate.
type DebateInput struct {
	Topic           string   `json:"topic,omitempty" jsonschema:"Debate topic, technical proposal, or decision to evaluate (required for new sessions; optional when continuing session_id)"`
	Provider        string   `json:"provider,omitempty" jsonschema:"Magpie provider ID (e.g. my-relay, workbuddy, group), custom display name (e.g. 自建中转), or auto for cross-provider selection"`
	AllModels       bool     `json:"all_models,omitempty" jsonschema:"When true, invite ALL healthy enabled models under the matched provider (up to 12 seats) instead of the default 3 seats"`
	Seats           int      `json:"seats,omitempty" jsonschema:"Optional explicit number of debate seats (defaults to 3, or all healthy models up to 12 when all_models is true)"`
	SessionID       string   `json:"session_id,omitempty" jsonschema:"Optional existing session_id to continue with follow-up rounds using the same council seats"`
	FollowUp        string   `json:"follow_up,omitempty" jsonschema:"New constraints, feedback, or focused questions when continuing an existing session_id"`
	Context         string   `json:"context,omitempty" jsonschema:"Concise background summary, project architecture, known issues, or key code snippets"`
	HostPosition    string   `json:"host_position,omitempty" jsonschema:"Optional pre-debate stance recorded before Round 1 and hidden from seats/judge to prevent anchoring"`
	GitDiff         string   `json:"git_diff,omitempty" jsonschema:"Optional git diff spec to attach directly: working, staged, HEAD, or a revision range like main..HEAD"`
	RepoDir         string   `json:"repo_dir,omitempty" jsonschema:"Optional repository directory for git_diff (defaults to server working directory)"`
	ContextFiles    []string `json:"context_files,omitempty" jsonschema:"Optional absolute local file paths to read directly server-side (supports optional :start-end line ranges, e.g. /abs/file.go:100-350)"`
	Criteria        string   `json:"criteria,omitempty" jsonschema:"Optional rubric criteria with weights, e.g. security=40,performance=30,maintainability=30; the judge scores each criterion 0-10"`
	Drafts          int      `json:"drafts,omitempty" jsonschema:"Optional Best-of-N opening drafts per seat (1-3); each seat generates N drafts and picks the strongest with a rationale. Multiplies calls and cost"`
	MaxCostUSD      float64  `json:"max_cost_usd,omitempty" jsonschema:"Optional hard USD budget for the run (0 or omitted = unlimited). Each paid call reserves a conservative upper bound before calling; if it cannot reserve, the run stops and the partial session is saved"`
	MaxContextRunes int      `json:"max_context_runes,omitempty" jsonschema:"Optional context character budget override (0 = auto-scaled to participating models' Magpie context_window, up to 160k runes in deep mode)"`
	Models          []string `json:"models,omitempty" jsonschema:"Optional explicit Magpie model IDs or routing groups (e.g. group/deepseek) to override automatic selection"`
	Mode            string   `json:"mode,omitempty" jsonschema:"Debate depth mode: fast (default, up to 3 rounds) or deep (up to 5 rounds)"`
	Preset          string   `json:"preset,omitempty" jsonschema:"Optional persona preset: architecture (default), code_review, security, or product"`
	DevilAdvocate   bool     `json:"devil_advocate,omitempty" jsonschema:"When true, assign the final seat an explicit AGAINST stance to prevent polite consensus"`
	Stances         []string `json:"stances,omitempty" jsonschema:"Optional explicit seat stances in order: for, against, or neutral"`
	CostPreference  string   `json:"cost_preference,omitempty" jsonschema:"Optional cost preference for auto selection: balanced (default), subscription_first, cheapest, or quality"`
	MaxRounds       int      `json:"max_rounds,omitempty" jsonschema:"Maximum debate rounds (defaults to 3 in fast mode, 5 in deep mode; or additional rounds when continuing session_id)"`
	JudgeModel      string   `json:"judge_model,omitempty" jsonschema:"Optional explicit Magpie model ID to synthesize the final verdict"`
	Async           bool     `json:"async,omitempty" jsonschema:"When true, starts the debate in the background and returns session_id immediately"`
}

// DebateOutput is the structured output of council_debate.
type DebateOutput struct {
	SessionID        string                  `json:"session_id"`
	Status           string                  `json:"status"`
	Mode             string                  `json:"mode"`
	Preset           string                  `json:"preset,omitempty"`
	Provider         string                  `json:"provider"`
	RoundsCompleted  int                     `json:"rounds_completed"`
	MaxRounds        int                     `json:"max_rounds"`
	Seats            []selector.SeatConfig   `json:"seats"`
	JudgeModel       string                  `json:"judge_model"`
	Verdict          *debate.Verdict         `json:"verdict,omitempty"`
	BordaScores      map[string]int          `json:"borda_scores,omitempty"`
	EstimatedCostUSD float64                 `json:"estimated_cost_usd,omitempty"`
	MaxCostUSD       float64                 `json:"max_cost_usd,omitempty"`
	BudgetExceeded   bool                    `json:"budget_exceeded,omitempty"`
	SignatureStatus  *debate.SignatureStatus `json:"signature_status,omitempty"`
	ApprovalStatus   *debate.ApprovalSummary `json:"approval_status,omitempty"`
	TranscriptPath   string                  `json:"transcript_path"`
	ReportHTMLPath   string                  `json:"report_html_path,omitempty"`
	ProgressMessage  string                  `json:"progress_message,omitempty"`
	ReusedFallback   bool                    `json:"reused_fallback,omitempty"`
}

// SessionInput defines parameters for council_session.
type SessionInput struct {
	SessionID         string `json:"session_id" jsonschema:"Debate session ID returned by council_debate"`
	IncludeTranscript bool   `json:"include_transcript,omitempty" jsonschema:"When true, include verbatim Markdown transcript (or a specific round when round is specified)"`
	Round             int    `json:"round,omitempty" jsonschema:"Optional 1-based round number to extract when include_transcript is true"`
}

// SessionOutput is the structured output of council_session.
type SessionOutput struct {
	SessionID        string                  `json:"session_id"`
	Status           string                  `json:"status"`
	Topic            string                  `json:"topic"`
	Mode             string                  `json:"mode"`
	Preset           string                  `json:"preset,omitempty"`
	Provider         string                  `json:"provider"`
	CurrentRound     int                     `json:"current_round"`
	RoundsCompleted  int                     `json:"rounds_completed"`
	MaxRounds        int                     `json:"max_rounds"`
	ProgressMessage  string                  `json:"progress_message,omitempty"`
	Seats            []selector.SeatConfig   `json:"seats"`
	Verdict          *debate.Verdict         `json:"verdict,omitempty"`
	EstimatedCostUSD float64                 `json:"estimated_cost_usd,omitempty"`
	MaxCostUSD       float64                 `json:"max_cost_usd,omitempty"`
	BudgetExceeded   bool                    `json:"budget_exceeded,omitempty"`
	SignatureStatus  *debate.SignatureStatus `json:"signature_status,omitempty"`
	ApprovalStatus   *debate.ApprovalSummary `json:"approval_status,omitempty"`
	Error            string                  `json:"error,omitempty"`
	TranscriptPath   string                  `json:"transcript_path"`
	ReportHTMLPath   string                  `json:"report_html_path,omitempty"`
	Transcript       string                  `json:"transcript,omitempty"`
}

// AuditInput defines parameters for council_audit.
type AuditInput struct {
	SessionID                string   `json:"session_id" jsonschema:"Debate session ID to audit"`
	Strict                   bool     `json:"strict,omitempty" jsonschema:"Treat warnings as failures"`
	RequireSignature         bool     `json:"require_signature,omitempty" jsonschema:"Fail when the session is unsigned"`
	RequireSignOff           bool     `json:"require_sign_off,omitempty" jsonschema:"Fail unless every claim has an operator decision"`
	RequireOverrideReason    bool     `json:"require_override_reason,omitempty" jsonschema:"Fail when an operator overrides the judge without recording a reason"`
	RequireQuorum            bool     `json:"require_quorum,omitempty" jsonschema:"Fail when a multi-seat session falls below majority quorum in its final round"`
	RequireEvidence          bool     `json:"require_evidence,omitempty" jsonschema:"Fail when a claim has no verified supporting quote"`
	RequireApprovals         bool     `json:"require_signed_approvals,omitempty" jsonschema:"Fail when any approval lacks an operator signature"`
	RequireRubric            bool     `json:"require_rubric,omitempty" jsonschema:"Fail when a declared criterion has no score"`
	OperatorPins             []string `json:"operator_pins,omitempty" jsonschema:"Pin operator keys as OPERATOR=SHA256:..."`
	RequireDistinctOperators int      `json:"require_distinct_operators,omitempty" jsonschema:"Minimum number of distinct signed operators"`
	MinEvidenceRatio         float64  `json:"min_evidence_ratio,omitempty" jsonschema:"Minimum verified evidence ratio (0-1; 0 disables)"`
	CheckURLs                bool     `json:"check_urls,omitempty" jsonschema:"Fetch cited URLs and verify each quote appears on the page (opt-in network access)"`
	Explain                  *bool    `json:"explain,omitempty" jsonschema:"Include a how-to-fix entry per error code (default true)"`
	RequireURLSources        bool     `json:"require_url_sources,omitempty" jsonschema:"Fail when a URL citation cannot be fetched or does not contain the quote"`
	ExpectFingerprint        string   `json:"expect_fingerprint,omitempty" jsonschema:"Require the signing key to match this pinned fingerprint (SHA256:...)"`
	ExpectPublicKey          string   `json:"expect_public_key,omitempty" jsonschema:"Require the signing key to match this pinned Ed25519 public key (base64 or hex)"`
}

// AuditOutput is the structured output of council_audit.
type AuditOutput struct {
	debate.AuditReport
	Markdown string `json:"markdown,omitempty"`
	// Remedies is one entry per distinct error code, so an agent can act on the
	// audit instead of only reporting it.
	Remedies []debate.RemedyEntry `json:"remedies,omitempty"`
}

// New creates a pure-tool MCP Server registered with council_providers, council_debate, and council_session.
func New(version string, gw magpie.Gateway, st *store.FSStore, engine *debate.Engine) *Server {
	if strings.TrimSpace(version) == "" {
		version = "dev"
	}
	if engine == nil {
		engine = debate.NewEngine(gw, st)
	}
	bgCtx, bgCancel := context.WithCancel(context.Background())

	s := &Server{
		mcpServer: mcp.NewServer(&mcp.Implementation{
			Name:    "magpie-council",
			Version: version,
		}, nil),
		gateway:  gw,
		store:    st,
		engine:   engine,
		bgCtx:    bgCtx,
		bgCancel: bgCancel,
	}

	s.registerTools()
	return s
}

// MCPServer returns the underlying official *mcp.Server.
func (s *Server) MCPServer() *mcp.Server {
	return s.mcpServer
}

// WaitBackground waits for any active async debate goroutines to finish.
func (s *Server) WaitBackground() {
	s.wg.Wait()
}

// Close cancels background async debates and waits for goroutines to exit.
func (s *Server) Close() {
	s.bgCancel()
	s.wg.Wait()
}

func (s *Server) registerTools() {
	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "council_providers",
		Description: "List enabled Magpie chat providers, routing groups, available models, reasoning capability, cached quota pacing, and gateway-key limits before convening a debate.",
	}, s.handleProviders)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "council_debate",
		Description: "Convene or continue an anonymous multi-model adversarial debate (blind opening -> anonymous cross-examination with Borda peer ranking -> early-stop & judge synthesis) via Magpie. Supports context_files, review presets, rubric criteria, Best-of-N drafts, a hard USD budget, progress heartbeats, follow-up continuation via session_id, and async background execution.",
	}, s.handleDebate)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "council_session",
		Description: "Check progress or retrieve the final verdict, HTML report path, and optional verbatim transcript of a running or persisted debate session by session_id.",
	}, s.handleSession)

	mcp.AddTool(s.mcpServer, &mcp.Tool{
		Name:        "council_audit",
		Description: "Gate a persisted debate on auditability: signature validity and pin, approval-signature coverage, per-claim verbatim evidence, operator sign-off, and rubric completeness. Returns a structured report and non-zero gate semantics for CI.",
	}, s.handleAudit)
}

func (s *Server) handleProviders(ctx context.Context, _ *mcp.CallToolRequest, in ProvidersInput) (*mcp.CallToolResult, ProvidersOutput, error) {
	models, err := s.gateway.ListModels(ctx)
	if err != nil {
		return nil, ProvidersOutput{}, fmt.Errorf("fetch Magpie models: %w", err)
	}

	quotas, quotaErr := s.gateway.ListQuotas(ctx, true)
	summaries := selector.SummarizeProviders(models, quotas, in.Provider, time.Now())

	totalModels := 0
	for _, p := range summaries {
		totalModels += p.ModelCount
	}

	out := ProvidersOutput{
		Providers:      summaries,
		TotalProviders: len(summaries),
		TotalModels:    totalModels,
		QuotaTelemetry: quotaErr == nil,
	}
	if quotaErr != nil {
		out.QuotaFetchError = quotaErr.Error()
	}

	if li, ok := s.gateway.(magpie.LimitInspector); ok {
		if limit, lErr := li.GetLimit(ctx); lErr == nil && limit != nil && limit.Limited {
			out.GatewayLimited = true
			if len(limit.Models) > 0 {
				out.GatewayKeyNote = fmt.Sprintf("restricted gateway key (allowed models: %d)", len(limit.Models))
			} else {
				out.GatewayKeyNote = "restricted gateway key (budget/account limits active)"
			}
		}
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: FormatProvidersMarkdown(out, in.Provider)},
		},
	}, out, nil
}

func (s *Server) handleDebate(ctx context.Context, req *mcp.CallToolRequest, in DebateInput) (*mcp.CallToolResult, DebateOutput, error) {
	var session *debate.Session
	var err error
	criteria, err := debate.ParseCriteria(in.Criteria)
	if err != nil {
		return nil, DebateOutput{}, err
	}

	if sid := strings.TrimSpace(in.SessionID); sid != "" {
		// Continuation mode: load persisted session and append follow-up cross-examination rounds.
		session, err = s.store.Load(sid)
		if err != nil {
			return nil, DebateOutput{}, fmt.Errorf("load session %q for continuation: %w", sid, err)
		}
		followUp := strings.TrimSpace(in.FollowUp)
		if followUp == "" {
			followUp = strings.TrimSpace(in.Topic)
		}
		if len(criteria) > 0 {
			session.Criteria = criteria
		}
		if in.MaxCostUSD > 0 {
			session.MaxCostUSD = in.MaxCostUSD
		}
		if len(in.ContextFiles) > 0 {
			fileText, fErr := s.engine.LoadContinuationContextFiles(session, in.ContextFiles)
			if fErr != nil {
				return nil, DebateOutput{}, fErr
			}
			if fileText != "" {
				if followUp != "" {
					followUp += "\n\n"
				}
				followUp += fileText
			}
		}
		if err := s.engine.PrepareContinuation(session, followUp, in.MaxRounds); err != nil {
			return nil, DebateOutput{}, err
		}
	} else {
		if strings.TrimSpace(in.Topic) == "" {
			return nil, DebateOutput{}, fmt.Errorf("topic is required")
		}
		cfg, _ := config.Load("")
		provider := strings.TrimSpace(in.Provider)
		if provider == "" && len(in.Models) == 0 {
			provider = cfg.Provider
		}
		mode := strings.TrimSpace(in.Mode)
		if mode == "" {
			mode = cfg.Mode
		}
		preset := strings.TrimSpace(in.Preset)
		if preset == "" {
			preset = cfg.Preset
		}
		costPref := strings.TrimSpace(in.CostPreference)
		if costPref == "" {
			costPref = cfg.CostPreference
		}
		maxRounds := in.MaxRounds
		if maxRounds <= 0 {
			maxRounds = cfg.DefaultMaxRoundsFor(mode)
		}

		models, err := s.gateway.ListModels(ctx)
		if err != nil {
			return nil, DebateOutput{}, fmt.Errorf("fetch Magpie models: %w", err)
		}
		quotas, _ := s.gateway.ListQuotas(ctx, true)

		selection, err := selector.Select(models, quotas, selector.Options{
			Provider:       provider,
			Models:         in.Models,
			Mode:           mode,
			Preset:         preset,
			CostPreference: costPref,
			Seats:          in.Seats,
			AllModels:      in.AllModels,
			JudgeModel:     in.JudgeModel,
			Stances:        in.Stances,
			DevilAdvocate:  in.DevilAdvocate,
			RequirePricing: in.MaxCostUSD > 0,
			Now:            time.Now(),
		})
		if err != nil {
			return nil, DebateOutput{}, err
		}

		session, err = s.engine.NewInitialSession(debate.RunRequest{
			Topic:           in.Topic,
			Context:         in.Context,
			HostPosition:    in.HostPosition,
			GitDiff:         in.GitDiff,
			RepoDir:         in.RepoDir,
			ContextFiles:    in.ContextFiles,
			MaxContextRunes: in.MaxContextRunes,
			Selection:       selection,
			MaxRounds:       maxRounds,
			Criteria:        criteria,
			DraftsPerSeat:   in.Drafts,
			MaxCostUSD:      in.MaxCostUSD,
		})
		if err != nil {
			return nil, DebateOutput{}, err
		}
	}

	if in.Async {
		unlock, lockErr := s.store.TryLockSession(session.ID)
		if lockErr != nil {
			return nil, DebateOutput{}, lockErr
		}
		path, saveErr := s.store.Save(session)
		if saveErr != nil {
			unlock()
			return nil, DebateOutput{}, fmt.Errorf("persist initial async session %s: %w", session.ID, saveErr)
		}
		session.TranscriptPath = path
		out := sessionToDebateOutput(session)
		timeout := s.engine.AsyncRunTimeout(session)
		msg := fmt.Sprintf(
			"Debate started asynchronously.\n\n- **session_id**: `%s`\n- **status**: `%s`\n- **mode**: `%s` (up to %d rounds, budget %s)\n- **seats**: %s\n- **judge**: `%s`\n- **transcript_path**: `%s`\n- **report_html_path**: `%s`\n\nPoll `council_session` with `session_id: %q` to check progress and read the final verdict.",
			out.SessionID, out.Status, out.Mode, out.MaxRounds, timeout.Round(time.Minute),
			formatSeatsInline(out.Seats), out.JudgeModel, out.TranscriptPath, out.ReportHTMLPath, out.SessionID,
		)

		s.wg.Add(1)
		go func(sess *debate.Session, release func(), runTimeout time.Duration) {
			defer s.wg.Done()
			defer release()
			runCtx, cancel := context.WithTimeout(s.bgCtx, runTimeout)
			defer cancel()
			_, _ = s.engine.RunSessionLocked(runCtx, sess, nil)
		}(session, unlock, timeout)

		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: msg}},
		}, out, nil
	}

	progressFn := buildMCPProgressCallback(ctx, req)
	if progressFn != nil {
		planned := session.MaxRounds - len(session.Rounds)
		if planned < 1 {
			planned = 1
		}
		total := float64(planned*len(session.Seats) + 1)
		progressFn(debate.ProgressEvent{
			Progress: 0,
			Total:    total,
			Message:  fmt.Sprintf("Selected %d seats (%s); starting debate", len(session.Seats), formatSeatsInline(session.Seats)),
		})
	}

	completed, runErr := s.engine.RunSession(ctx, session, progressFn)
	if runErr != nil {
		return nil, DebateOutput{}, fmt.Errorf("debate %s failed: %w", session.ID, runErr)
	}

	cfg, _ := config.Load("")
	out := sessionToDebateOutput(completed)
	return &mcp.CallToolResult{
		Content: []mcp.Content{
			&mcp.TextContent{Text: debate.FormatVerdictSummaryLocalized(completed, cfg.EffectiveLanguage())},
		},
	}, out, nil
}

func (s *Server) handleAudit(_ context.Context, _ *mcp.CallToolRequest, in AuditInput) (*mcp.CallToolResult, AuditOutput, error) {
	id := strings.TrimSpace(in.SessionID)
	if id == "" {
		return nil, AuditOutput{}, fmt.Errorf("session_id is required")
	}
	if in.MinEvidenceRatio < 0 || in.MinEvidenceRatio > 1 {
		return nil, AuditOutput{}, fmt.Errorf("min_evidence_ratio must be between 0 and 1")
	}
	if in.RequireDistinctOperators < 0 {
		return nil, AuditOutput{}, fmt.Errorf("require_distinct_operators must be >= 0")
	}
	pinsByOperator := map[string]string{}
	for _, raw := range in.OperatorPins {
		operator, fingerprint, ok := strings.Cut(raw, "=")
		operator, fingerprint = strings.TrimSpace(operator), strings.TrimSpace(fingerprint)
		if !ok || operator == "" || fingerprint == "" {
			return nil, AuditOutput{}, fmt.Errorf("invalid operator_pins entry %q: use OPERATOR=SHA256:...", raw)
		}
		parsed, err := signing.ParseFingerprint(fingerprint)
		if err != nil {
			return nil, AuditOutput{}, fmt.Errorf("invalid operator_pins entry %q: %w", raw, err)
		}
		pinsByOperator[operator] = parsed
	}
	sess, err := s.store.Load(id)
	if err != nil {
		return nil, AuditOutput{}, err
	}
	policy := debate.AuditPolicy{
		Strict:                   in.Strict,
		RequireSignature:         in.RequireSignature,
		RequireSignOff:           in.RequireSignOff,
		RequireOverrideReason:    in.RequireOverrideReason,
		RequireQuorum:            in.RequireQuorum,
		RequireEvidence:          in.RequireEvidence,
		RequireApprovals:         in.RequireApprovals,
		RequireRubric:            in.RequireRubric || len(sess.Criteria) > 0,
		MinEvidenceRatio:         in.MinEvidenceRatio,
		OperatorPins:             pinsByOperator,
		RequireDistinctOperators: in.RequireDistinctOperators,
		RequireURLSources:        in.RequireURLSources,
	}
	if in.CheckURLs || in.RequireURLSources {
		refs, err := s.checkSessionURLs(sess)
		if err != nil {
			return nil, AuditOutput{}, err
		}
		if refs != nil {
			policy.URLSourceMatches, policy.URLSourceFailure = debate.URLSourceResolver(refs)
		}
	}
	// Pins go through the policy so MCP and the CLI share one enforcement path;
	// patching the report afterwards had to duplicate the issue shape.
	policy.SignaturePins = debate.PinPolicy{
		Fingerprint:    in.ExpectFingerprint,
		FingerprintSet: strings.TrimSpace(in.ExpectFingerprint) != "",
		PublicKey:      in.ExpectPublicKey,
		PublicKeySet:   strings.TrimSpace(in.ExpectPublicKey) != "",
	}
	report := debate.AuditSession(sess, policy)
	explain := in.Explain == nil || *in.Explain
	out := AuditOutput{AuditReport: report, Markdown: debate.FormatAuditMarkdown(report, "")}
	if explain {
		out.Remedies = debate.RemedyList(report, "")
		out.Markdown += debate.FormatRemediation(report, "")
	}
	text := out.Markdown
	if !report.OK {
		text += "\nAudit failed."
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, out, nil
}

// checkSessionURLs fetches cited URLs once per unique URL and merges the result
// into the session's cache. It is only called after an explicit opt-in.
//
// The result is returned as raw fetch records, not a url->bool map: keying by
// URL alone would let one matched quote vouch for every other claim citing the
// same page, which is exactly what --require-url-sources is supposed to prevent.
func (s *Server) checkSessionURLs(sess *debate.Session) ([]debate.SourceCheckRef, error) {
	var items []sourcecheck.Item
	if sess.Verdict != nil {
		for _, c := range sess.Verdict.Claims {
			for _, e := range c.Evidence {
				src := strings.TrimSpace(e.Source)
				lower := strings.ToLower(src)
				if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
					continue
				}
				items = append(items, sourcecheck.Item{URL: src, Quote: e.Quote})
			}
		}
	}
	if len(items) == 0 {
		return nil, nil
	}

	// Merge into the existing cache: the CLI may have already checked more URLs.
	cache, err := s.store.ReadSourceChecks(sess.ID)
	if err != nil {
		return nil, err
	}
	byURL := make(map[string]sourcecheck.SourceCheck, len(cache.Checks))
	for _, c := range cache.Checks {
		byURL[c.URL] = c
	}
	// An MCP tool call must return in a bounded time; 60s total covers up to 20
	// URLs at the per-request default without letting one slow host stall the
	// whole call.
	results, skipped := sourcecheck.Run(context.Background(), items, sourcecheck.Options{
		TotalTimeout: 60 * time.Second,
	})
	for url, res := range results {
		byURL[url] = res
	}
	for _, url := range skipped {
		byURL[url] = sourcecheck.SourceCheck{URL: url, Status: "skipped", Detail: "per-run URL limit reached"}
	}

	merged := make([]sourcecheck.SourceCheck, 0, len(byURL))
	for _, c := range byURL {
		merged = append(merged, c)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].URL < merged[j].URL })
	if err := s.store.WriteSourceChecks(sess.ID, sourcecheck.Cache{Checks: merged}); err != nil {
		return nil, err
	}

	refs := make([]debate.SourceCheckRef, 0, len(merged))
	for _, c := range merged {
		refs = append(refs, debate.SourceCheckRef{
			URL: c.URL, Status: c.Status, Detail: c.Detail, MatchedQuotes: c.MatchedQuotes,
		})
	}
	return refs, nil
}

func (s *Server) handleSession(_ context.Context, _ *mcp.CallToolRequest, in SessionInput) (*mcp.CallToolResult, SessionOutput, error) {
	id := strings.TrimSpace(in.SessionID)
	if id == "" {
		return nil, SessionOutput{}, fmt.Errorf("session_id is required")
	}
	sess, err := s.store.Load(id)
	if err != nil {
		return nil, SessionOutput{}, err
	}

	cfg, _ := config.Load("")
	lang := cfg.EffectiveLanguage()
	en := strings.HasPrefix(strings.ToLower(lang), "en")

	progressMsg := sess.ProgressMessage
	var recoveryNote string
	if sess.Status == debate.SessionRunning {
		locked := s.store.IsSessionLocked(id)
		if !locked && !sess.UpdatedAt.IsZero() && time.Since(sess.UpdatedAt) > orphanRunningGracePeriod {
			if en {
				recoveryNote = fmt.Sprintf("\n> **Note**: No active runner lock detected (last updated %s ago; background server may have been recycled). Completed rounds (%d) are preserved on disk—resume anytime via `council_debate(session_id: %q)`.\n",
					time.Since(sess.UpdatedAt).Round(time.Second), len(sess.Rounds), id)
			} else {
				recoveryNote = fmt.Sprintf("\n> **恢复提示**：未检测到活跃执行锁（距上次更新已 %s，后台 MCP 进程可能已被回收）。已完成轮次（%d 轮）已安全落盘，可直接调用 `council_debate(session_id: %q)` 续跑。\n",
					time.Since(sess.UpdatedAt).Round(time.Second), len(sess.Rounds), id)
			}
			progressMsg += fmt.Sprintf(" (orphaned: last updated %s ago)", time.Since(sess.UpdatedAt).Round(time.Second))
		} else if !locked && !sess.UpdatedAt.IsZero() && time.Since(sess.UpdatedAt) > staleRunningThreshold {
			staleNote := fmt.Sprintf(" (stale: last updated %s ago)", time.Since(sess.UpdatedAt).Round(time.Second))
			progressMsg += staleNote
		}
	} else if (sess.Status == debate.SessionFailed || sess.Status == debate.SessionCancelled) && len(sess.Rounds) > 0 {
		if en {
			recoveryNote = fmt.Sprintf("\n> **Recovery**: %d round(s) were preserved before interruption. Resume directly with `council_debate(session_id: %q, max_rounds: 1)`.\n", len(sess.Rounds), id)
		} else {
			recoveryNote = fmt.Sprintf("\n> **恢复提示**：中断前已完整落盘 %d 轮记录，可直接调用 `council_debate(session_id: %q, max_rounds: 1)` 从断点续跑并完成裁决。\n", len(sess.Rounds), id)
		}
	}

	out := SessionOutput{
		SessionID:        sess.ID,
		Status:           sess.Status,
		Topic:            sess.Topic,
		Mode:             sess.Mode,
		Preset:           sess.Preset,
		Provider:         sess.Provider,
		CurrentRound:     sess.CurrentRound,
		RoundsCompleted:  len(sess.Rounds),
		MaxRounds:        sess.MaxRounds,
		ProgressMessage:  progressMsg,
		Seats:            sess.Seats,
		Verdict:          sess.Verdict,
		EstimatedCostUSD: sess.EstimatedCostUSD,
		MaxCostUSD:       sess.MaxCostUSD,
		BudgetExceeded:   sess.BudgetExceeded,
		SignatureStatus:  signatureStatus(sess),
		ApprovalStatus:   approvalStatus(sess),
		Error:            sess.Error,
		TranscriptPath:   sess.TranscriptPath,
		ReportHTMLPath:   sess.ReportHTMLPath,
	}

	var text strings.Builder
	text.WriteString(debate.FormatVerdictSummaryLocalized(sess, lang))
	if recoveryNote != "" {
		text.WriteString(recoveryNote)
	}

	if in.IncludeTranscript {
		if in.Round > 0 {
			roundText, ok := debate.FormatRoundTranscript(sess, in.Round)
			if !ok {
				return nil, SessionOutput{}, fmt.Errorf("round %d not found in session %q (completed rounds: %d)", in.Round, id, len(sess.Rounds))
			}
			out.Transcript = roundText
			text.WriteString("\n---\n\n")
			text.WriteString(roundText)
		} else {
			full, err := s.store.ReadTranscript(id)
			if err != nil {
				full = store.RenderTranscriptMarkdown(sess)
			}
			out.Transcript = full
			text.WriteString("\n---\n\n")
			text.WriteString(full)
		}
	}

	return &mcp.CallToolResult{
		Content: []mcp.Content{&mcp.TextContent{Text: text.String()}},
	}, out, nil
}

func buildMCPProgressCallback(ctx context.Context, req *mcp.CallToolRequest) debate.ProgressCallback {
	if req == nil || req.Session == nil || req.Params == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	return func(ev debate.ProgressEvent) {
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{
			ProgressToken: token,
			Progress:      ev.Progress,
			Total:         ev.Total,
			Message:       ev.Message,
		})
	}
}

func sessionToDebateOutput(sess *debate.Session) DebateOutput {
	judgeModel := sess.Judge.ModelID
	var borda map[string]int
	if sess.Verdict != nil {
		if sess.Verdict.JudgeModel != "" {
			judgeModel = sess.Verdict.JudgeModel
		}
		borda = sess.Verdict.BordaScores
	}
	return DebateOutput{
		SessionID:        sess.ID,
		Status:           sess.Status,
		Mode:             sess.Mode,
		Preset:           sess.Preset,
		Provider:         sess.Provider,
		RoundsCompleted:  len(sess.Rounds),
		MaxRounds:        sess.MaxRounds,
		Seats:            append([]selector.SeatConfig(nil), sess.Seats...),
		JudgeModel:       judgeModel,
		Verdict:          sess.Verdict,
		BordaScores:      borda,
		EstimatedCostUSD: sess.EstimatedCostUSD,
		MaxCostUSD:       sess.MaxCostUSD,
		BudgetExceeded:   sess.BudgetExceeded,
		SignatureStatus:  signatureStatus(sess),
		ApprovalStatus:   approvalStatus(sess),
		TranscriptPath:   sess.TranscriptPath,
		ReportHTMLPath:   sess.ReportHTMLPath,
		ProgressMessage:  sess.ProgressMessage,
		ReusedFallback:   sess.ReusedFallback,
	}
}

func signatureStatus(sess *debate.Session) *debate.SignatureStatus {
	if sess == nil || sess.Signature == nil {
		return nil
	}
	status := debate.VerifySession(sess)
	return &status
}

func approvalStatus(sess *debate.Session) *debate.ApprovalSummary {
	if sess == nil {
		return nil
	}
	summary := debate.VerifyApprovals(sess)
	if summary.Total == 0 {
		return nil
	}
	return &summary
}

func formatSeatsInline(seats []selector.SeatConfig) string {
	parts := make([]string, 0, len(seats))
	for _, seat := range seats {
		parts = append(parts, fmt.Sprintf("%s=%s", seat.Label, seat.ModelID))
	}
	return strings.Join(parts, ", ")
}

// FormatProvidersMarkdown renders a compact provider & quota table for MCP and CLI output.
func FormatProvidersMarkdown(out ProvidersOutput, filter string) string {
	var sb strings.Builder
	if strings.TrimSpace(filter) != "" {
		fmt.Fprintf(&sb, "## Magpie Providers (filter: `%s`)\n\n", filter)
	} else {
		sb.WriteString("## Magpie Providers\n\n")
	}
	if len(out.Providers) == 0 {
		sb.WriteString("No matching chat providers found.\n")
		return sb.String()
	}
	if out.GatewayLimited && out.GatewayKeyNote != "" {
		fmt.Fprintf(&sb, "> Gateway Key: %s\n\n", out.GatewayKeyNote)
	}
	if !out.QuotaTelemetry && out.QuotaFetchError != "" {
		fmt.Fprintf(&sb, "> Note: quota telemetry unavailable (%s); models listed without quota filtering.\n\n", out.QuotaFetchError)
	}

	fmt.Fprintf(&sb, "Total: **%d** providers, **%d** enabled chat models.\n\n", out.TotalProviders, out.TotalModels)
	sb.WriteString("| Provider ID | Display Name | Quota | Models | Reasoning | Details |\n")
	sb.WriteString("| --- | --- | --- | ---: | ---: | --- |\n")
	for _, p := range out.Providers {
		note := p.QuotaNote
		if note == "" {
			note = "-"
		}
		dn := p.DisplayName
		if dn == "" {
			dn = "-"
		}
		fmt.Fprintf(&sb, "| `%s` | %s | `%s` | %d | %d | %s |\n",
			p.Provider, dn, p.QuotaStatus, p.ModelCount, p.ReasoningCount, note)
	}

	showAllModels := strings.TrimSpace(filter) != "" || len(out.Providers) <= 3
	if showAllModels {
		for _, p := range out.Providers {
			fmt.Fprintf(&sb, "\n### `%s` Models (%d)\n", p.Provider, len(p.Models))
			for _, m := range p.Models {
				meta := []string{}
				if m.IsRoutingGroup {
					meta = append(meta, "routing-group")
				}
				if m.Reasoning {
					if len(m.ReasoningLevels) > 0 {
						meta = append(meta, "reasoning:"+strings.Join(m.ReasoningLevels, "/"))
					} else {
						meta = append(meta, "reasoning")
					}
				}
				if m.ContextWindow > 0 {
					meta = append(meta, fmt.Sprintf("ctx:%dk", m.ContextWindow/1000))
				}
				if len(meta) > 0 {
					fmt.Fprintf(&sb, "- `%s` (%s)\n", m.ID, strings.Join(meta, ", "))
				} else {
					fmt.Fprintf(&sb, "- `%s`\n", m.ID)
				}
			}
		}
	}
	return sb.String()
}
