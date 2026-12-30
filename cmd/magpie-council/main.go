package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/magpie"
	"magpie-council/internal/mcpserver"
	"magpie-council/internal/selector"
	"magpie-council/internal/signing"
	"magpie-council/internal/store"
	"magpie-council/internal/webui"
)

var version = "0.2.31"

func main() {
	if err := run(os.Args[1:]); err != nil {
		// `foo --help` is a request the user made on purpose, and every flag set
		// returns ErrHelp for it. Exiting 1 makes help look like a failure to any
		// script or CI step that checks the status.
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) == 0 {
		return runMCP(ctx, nil)
	}

	switch args[0] {
	case "mcp":
		return runMCP(ctx, args[1:])
	case "providers":
		return runProviders(ctx, args[1:])
	case "run":
		return runDebateCLI(ctx, args[1:])
	case "session":
		return runSessionCLI(args[1:])
	case "claims":
		return runClaimsCLI(args[1:])
	case "mcp-config":
		return runMCPConfigCLI(args[1:])
	case "export":
		return runExportCLI(args[1:])
	case "diff":
		return runDiffCLI(args[1:])
	case "keygen":
		return runKeygenCLI(args[1:])
	case "sign":
		return runSignCLI(args[1:])
	case "verify":
		return runVerifyCLI(args[1:])
	case "audit":
		return runAuditCLI(args[1:])
	case "bundle":
		return runBundleCLI(args[1:])
	case "trash":
		return runTrashCLI(args[1:])
	case "prune":
		return runPruneCLI(args[1:])
	case "doctor":
		return runDoctorCLI(args[1:])
	case "config":
		return runConfigCLI(args[1:])
	case "ui":
		return runUICLI(ctx, args[1:])
	case "version", "--version", "-v":
		fmt.Printf("magpie-council %s\n", version)
		return nil
	case "help", "--help", "-h":
		printUsage(os.Stdout)
		return nil
	default:
		printUsage(os.Stderr)
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `magpie-council %s — Multi-model adversarial debate MCP Server, CLI & Spectator Panel for Magpie

Usage:
  magpie-council [mcp] [flags]               Run stdio MCP Server (default)
  magpie-council providers [flags]           List Magpie providers, models, and quota health
  magpie-council run [flags] "<topic>"       Run or continue a multi-model debate from terminal
  magpie-council session [flags] <id>        Inspect or recover a persisted debate session
  magpie-council claims [flags] [id]         Print or resolve a claim ledger (hold → revise → approve)
  magpie-council mcp-config [flags]          Print a ready-to-paste MCP client config
  magpie-council export [flags] <id>         Export a session as an ADR Markdown document
  magpie-council diff [flags] <old> <new>    Compare two verdicts (claims, decisions, evidence)
  magpie-council keygen [flags]               Create an Ed25519 signing key
  magpie-council sign [flags] <id>            Sign a session's current verdict/ledger
  magpie-council verify [flags] <id>          Verify a session signature (--expect-fingerprint pins the signer)
  magpie-council audit [flags] <id>           Gate on evidence, sign-off, rubric, and signatures
  magpie-council audit --all [flags]          Audit every stored session (batch)
  magpie-council bundle [flags] <id>          Build an offline-verifiable receipt bundle (.zip)
  magpie-council bundle verify [flags] <zip>  Verify a receipt bundle's hashes and signature
  magpie-council trash [--restore <e>]        List, restore, or empty deleted sessions
  magpie-council prune --status failed|completed  Preview or prune sessions by status (--force moves to trash)
  magpie-council doctor                     Read-only diagnosis: ports, daemon, token, orphans
  magpie-council config [show|set|reset]     View or update default preferences (~/.config/magpie-council/config.json)
  magpie-council ui [flags]                  Serve local spectator & archive panel (used by Magpie page plugin)
  magpie-council version                     Print version

Environment Variables:
  MAGPIE_BASE_URL              Magpie gateway URL (falls back to MAGPIE_ADDR, then ~/.config/magpie/gateway.json)
  MAGPIE_ADDR                  Magpie gateway host:port (set automatically by Magpie plugin host)
  MAGPIE_API_KEY               Optional Magpie gateway key
  MAGPIE_COUNCIL_DATA_DIR      Session storage dir (default: ~/.local/share/magpie-council/sessions)
  MAGPIE_COUNCIL_CONFIG        Config file path (default: ~/.config/magpie-council/config.json)
  MAGPIE_COUNCIL_LANG          Output language override: zh or en (default: auto)
  MAGPIE_COUNCIL_ALLOWED_ROOTS Optional colon-separated allowed root directories for context_files
  MAGPIE_COUNCIL_SIGN_KEY      Optional Ed25519 key file; signs completed sessions automatically
  MAGPIE_COUNCIL_OPERATOR      Default operator name recorded in claim approval history
  MAGPIE_COUNCIL_OPERATOR_KEY  Optional Ed25519 key that signs each claim approval
`, version)
}

func newEngineWithConfig(client magpie.Gateway, st *store.FSStore, cfg config.Config, signKeys ...ed25519.PrivateKey) *debate.Engine {
	opts := []debate.EngineOption{
		debate.WithHeartbeatInterval(time.Duration(cfg.HeartbeatSeconds) * time.Second),
		debate.WithCallTimeouts(
			time.Duration(cfg.FastTimeoutSeconds)*time.Second,
			time.Duration(cfg.DeepTimeoutSeconds)*time.Second,
		),
	}
	var key ed25519.PrivateKey
	if len(signKeys) > 0 {
		key = signKeys[0]
	}
	if len(key) == 0 {
		if path := strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_SIGN_KEY")); path != "" {
			loaded, err := signing.LoadPrivateKey(path)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[council] warning: %v; sessions will not be signed\n", err)
			} else {
				key = loaded
			}
		}
	}
	if len(key) > 0 {
		opts = append(opts, debate.WithSigningKey(key))
	}
	return debate.NewEngine(client, st, opts...)
}

func runMCP(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	envCfg := magpie.ConfigFromEnv()
	baseURL := fs.String("base-url", envCfg.BaseURL, "Magpie gateway base URL")
	apiKey := fs.String("api-key", envCfg.APIKey, "Magpie gateway API key")
	dataDir := fs.String("data-dir", "", "Session storage directory")
	fastTimeout := fs.Int("fast-timeout", 0, "Per-model call timeout in fast mode (seconds, 0 = config)")
	deepTimeout := fs.Int("deep-timeout", 0, "Per-model call timeout in deep mode (seconds, 0 = config)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	userCfg, _ := config.Load("")
	if *fastTimeout > 0 {
		userCfg.FastTimeoutSeconds = *fastTimeout
	}
	if *deepTimeout > 0 {
		userCfg.DeepTimeoutSeconds = *deepTimeout
	}
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	client := magpie.NewClient(magpie.Config{BaseURL: *baseURL, APIKey: *apiKey})
	srv := mcpserver.New(version, client, st, newEngineWithConfig(client, st, userCfg))
	defer srv.Close()

	if err := srv.MCPServer().Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func runUICLI(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("ui", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	envCfg := magpie.ConfigFromEnv()
	addr := fs.String("addr", "127.0.0.1:3497", "Listen address for local spectator UI")
	baseURL := fs.String("base-url", envCfg.BaseURL, "Magpie gateway base URL")
	apiKey := fs.String("api-key", envCfg.APIKey, "Magpie gateway API key")
	dataDir := fs.String("data-dir", "", "Session storage directory")
	fastTimeout := fs.Int("fast-timeout", 0, "Per-model call timeout in fast mode (seconds, 0 = config)")
	deepTimeout := fs.Int("deep-timeout", 0, "Per-model call timeout in deep mode (seconds, 0 = config)")
	policyPath := fs.String("policy", "", "Judge sessions with this audit policy file (same gates as CI)")
	// Default from the environment so an existing binary is not broken by a plugin
	// that passes a flag it does not know; unknown env vars are simply ignored.
	idleDefault := time.Duration(0)
	if raw := strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_IDLE_TIMEOUT")); raw != "" {
		if parsed, err := time.ParseDuration(raw); err == nil && parsed > 0 {
			idleDefault = parsed
		}
	}
	idleTimeout := fs.Duration("idle-timeout", idleDefault, "Exit after this long with no requests (0 = never)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	userCfg, _ := config.Load("")
	if *fastTimeout > 0 {
		userCfg.FastTimeoutSeconds = *fastTimeout
	}
	if *deepTimeout > 0 {
		userCfg.DeepTimeoutSeconds = *deepTimeout
	}
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	client := magpie.NewClient(magpie.Config{BaseURL: *baseURL, APIKey: *apiKey})
	uiSrv := webui.New(version, client.BaseURL(), client, st, newEngineWithConfig(client, st, userCfg))
	defer uiSrv.Close()
	if path := strings.TrimSpace(*policyPath); path != "" {
		file, err := loadPolicyFile(path)
		if err != nil {
			return err
		}
		uiSrv.SetAuditPolicy(file.auditPolicy(), path, policyGateLabels(file))
		fmt.Fprintf(os.Stderr, "audit policy: %s (%s)\n", path, strings.Join(policyGateLabels(file), ", "))
	}

	uiSrv.SetListenAddress(*addr)
	uiSrv.SetIdleTimeout(*idleTimeout)
	tracker := newActivityTracker()
	httpSrv := &http.Server{
		Addr:              *addr,
		Handler:           tracker.wrap(uiSrv.Handler()),
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return ctx },
	}

	go func() {
		<-ctx.Done()
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutCtx)
	}()

	fmt.Fprintf(os.Stderr, "[magpie-council] event=listen addr=%s version=%s gateway=%s idle_timeout=%s\n",
		*addr, version, client.BaseURL(), *idleTimeout)

	// A daemon started by a plugin host must not outlive its usefulness: the host
	// is gone, nothing reaps the child, and the next Magpie launch would find the
	// port either stale or taken. Idle means no request and no open stream.
	if *idleTimeout > 0 {
		go func() {
			ticker := time.NewTicker(30 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if tracker.idle(*idleTimeout) {
						fmt.Fprintf(os.Stderr, "[magpie-council] event=idle_exit idle_for=%s\n", *idleTimeout)
						shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
						_ = httpSrv.Shutdown(shutCtx)
						cancel()
						return
					}
				}
			}
		}()
	}

	if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func runConfigCLI(args []string) error {
	cfgPath, err := config.DefaultPath()
	if err != nil {
		return err
	}
	if len(args) == 0 || args[0] == "show" {
		cfg, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		return writeJSON(os.Stdout, cfg)
	}

	switch args[0] {
	case "reset":
		saved, err := config.Save(cfgPath, config.Defaults())
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "reset config at %s\n", cfgPath)
		return writeJSON(os.Stdout, saved)

	case "set":
		if len(args) < 2 {
			return errors.New("usage: magpie-council config set key=value ... (keys: provider, mode, preset, cost_preference, fast_max_rounds, deep_max_rounds, heartbeat_seconds, fast_timeout_seconds, deep_timeout_seconds, language)")
		}
		cfg, err := config.Load(cfgPath)
		if err != nil {
			return err
		}
		for _, kv := range args[1:] {
			parts := strings.SplitN(kv, "=", 2)
			if len(parts) != 2 {
				return fmt.Errorf("invalid setting %q (expected key=value)", kv)
			}
			k, v := strings.ToLower(strings.TrimSpace(parts[0])), strings.TrimSpace(parts[1])
			switch k {
			case "provider":
				cfg.Provider = v
			case "mode":
				cfg.Mode = v
			case "preset":
				cfg.Preset = v
			case "cost", "cost_preference":
				cfg.CostPreference = v
			case "fast_max_rounds":
				n, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("invalid integer for %s: %w", k, err)
				}
				cfg.FastMaxRounds = n
			case "deep_max_rounds":
				n, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("invalid integer for %s: %w", k, err)
				}
				cfg.DeepMaxRounds = n
			case "heartbeat_seconds", "heartbeat":
				n, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("invalid integer for %s: %w", k, err)
				}
				cfg.HeartbeatSeconds = n
			case "fast_timeout_seconds", "fast_timeout":
				n, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("invalid integer for %s: %w", k, err)
				}
				cfg.FastTimeoutSeconds = n
			case "deep_timeout_seconds", "deep_timeout":
				n, err := strconv.Atoi(v)
				if err != nil {
					return fmt.Errorf("invalid integer for %s: %w", k, err)
				}
				cfg.DeepTimeoutSeconds = n
			case "lang", "language":
				cfg.Language = v
			default:
				return fmt.Errorf("unknown config key %q", k)
			}
		}
		saved, err := config.Save(cfgPath, cfg)
		if err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "saved config to %s\n", cfgPath)
		return writeJSON(os.Stdout, saved)

	default:
		return fmt.Errorf("unknown config action %q (use show, set, or reset)", args[0])
	}
}

func runProviders(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("providers", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	envCfg := magpie.ConfigFromEnv()
	baseURL := fs.String("base-url", envCfg.BaseURL, "Magpie gateway base URL")
	apiKey := fs.String("api-key", envCfg.APIKey, "Magpie gateway API key")
	providerFilter := fs.String("provider", "", "Filter by provider name or substring")
	fs.StringVar(providerFilter, "p", "", "Shorthand for --provider")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}

	if *providerFilter == "" && fs.NArg() > 0 {
		*providerFilter = fs.Arg(0)
	}

	client := magpie.NewClient(magpie.Config{BaseURL: *baseURL, APIKey: *apiKey})
	models, err := client.ListModels(ctx)
	if err != nil {
		return fmt.Errorf("fetch Magpie models from %s: %w", client.BaseURL(), err)
	}
	quotas, quotaErr := client.ListQuotas(ctx, true)
	summaries := selector.SummarizeProviders(models, quotas, *providerFilter, time.Now())

	totalModels := 0
	for _, p := range summaries {
		totalModels += p.ModelCount
	}
	out := mcpserver.ProvidersOutput{
		Providers:      summaries,
		TotalProviders: len(summaries),
		TotalModels:    totalModels,
		QuotaTelemetry: quotaErr == nil,
	}
	if quotaErr != nil {
		out.QuotaFetchError = quotaErr.Error()
	}
	if limit, lErr := client.GetLimit(ctx); lErr == nil && limit != nil && limit.Limited {
		out.GatewayLimited = true
		out.GatewayKeyNote = "restricted gateway key active"
	}

	if *asJSON {
		return writeJSON(os.Stdout, out)
	}
	fmt.Print(mcpserver.FormatProvidersMarkdown(out, *providerFilter))
	return nil
}

func runDebateCLI(ctx context.Context, args []string) error {
	userCfg, _ := config.Load("")
	fs := flag.NewFlagSet("run", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	envCfg := magpie.ConfigFromEnv()
	baseURL := fs.String("base-url", envCfg.BaseURL, "Magpie gateway base URL")
	apiKey := fs.String("api-key", envCfg.APIKey, "Magpie gateway API key")
	dataDir := fs.String("data-dir", "", "Session storage directory")

	provider := fs.String("provider", userCfg.Provider, "Magpie provider ID, custom display name (e.g. 自建中转), \"group\", or \"auto\"")
	fs.StringVar(provider, "p", userCfg.Provider, "Shorthand for --provider")
	allModels := fs.Bool("all-models", false, "Include ALL healthy enabled models under the matched provider (up to 12 seats)")
	seats := fs.Int("seats", 0, "Number of debate seats (default 3, or all healthy models when --all-models)")
	mode := fs.String("mode", userCfg.Mode, "Debate mode: fast or deep")
	fs.StringVar(mode, "m", userCfg.Mode, "Shorthand for --mode")
	preset := fs.String("preset", userCfg.Preset, "Review preset: architecture, code_review, security, product")
	devilAdvocate := fs.Bool("devil-advocate", false, "Assign the final seat an explicit AGAINST (devil's advocate) stance to prevent polite groupthink")
	stancesSpec := fs.String("stances", "", "Explicit comma-separated seat stances (for,against,neutral)")
	costPref := fs.String("cost", userCfg.CostPreference, "Cost preference: balanced, subscription_first, cheapest, quality")
	maxRounds := fs.Int("max-rounds", 0, "Maximum rounds (defaults to configured fast/deep max_rounds; or additional rounds for --session)")
	modelsCSV := fs.String("models", "", "Comma-separated explicit Magpie model IDs")
	judgeModel := fs.String("judge", "", "Optional explicit judge model ID")
	criteriaSpec := fs.String("criteria", "", "Rubric criteria with weights, e.g. \"security=40,performance=30,maintainability=30\"")
	drafts := fs.Int("drafts", 1, "Best-of-N opening drafts per seat (1-3; multiplies calls and cost)")
	signKey := fs.String("sign-key", os.Getenv("MAGPIE_COUNCIL_SIGN_KEY"), "Ed25519 private key file; signs the completed session")
	maxCost := fs.Float64("max-cost", 0, "Hard USD budget for this run (0 = unlimited); each call reserves a conservative upper bound before running")
	contextText := fs.String("context", "", "Background context string")
	priorStance := fs.String("prior", "", "Your initial stance recorded before Round 1 (hidden from seats to prevent anchoring)")
	gitDiff := fs.String("git-diff", "", "Attach a git diff directly: working, staged, HEAD, or a range like main..HEAD")
	repoDir := fs.String("repo", "", "Repository directory for --git-diff (defaults to current working directory)")
	contextFile := fs.String("context-file", "", "Read background context from file (comma-separated; supports :start-end line ranges)")
	maxContextRunes := fs.Int("max-context", 0, "Optional context rune budget override (0 = auto-scaled to model context windows)")
	fastTimeout := fs.Int("fast-timeout", 0, "Per-model call timeout in fast mode (seconds, 0 = config)")
	deepTimeout := fs.Int("deep-timeout", 0, "Per-model call timeout in deep mode (seconds, 0 = config)")
	sessionID := fs.String("session", "", "Existing session_id to continue with follow-up rounds")
	followUp := fs.String("follow-up", "", "Follow-up prompt/constraints when continuing --session")
	langFlag := fs.String("lang", userCfg.EffectiveLanguage(), "Output summary language: zh or en")
	asJSON := fs.Bool("json", false, "Output final session as JSON")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	criteria, err := debate.ParseCriteria(*criteriaSpec)
	if err != nil {
		return err
	}
	parsedStances, err := selector.ParseStances(*stancesSpec)
	if err != nil {
		return err
	}
	draftsPerSeat := debate.NormalizeDrafts(*drafts)

	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	if *fastTimeout > 0 {
		userCfg.FastTimeoutSeconds = *fastTimeout
	}
	if *deepTimeout > 0 {
		userCfg.DeepTimeoutSeconds = *deepTimeout
	}
	client := magpie.NewClient(magpie.Config{BaseURL: *baseURL, APIKey: *apiKey})
	var signingKey ed25519.PrivateKey
	if path := strings.TrimSpace(*signKey); path != "" {
		loaded, keyErr := signing.LoadPrivateKey(path)
		if keyErr != nil {
			return keyErr
		}
		signingKey = loaded
	}
	engine := newEngineWithConfig(client, st, userCfg, signingKey)

	progressCb := func(ev debate.ProgressEvent) {
		fmt.Fprintf(os.Stderr, "[progress %g/%g] %s\n", ev.Progress, ev.Total, ev.Message)
	}

	var contextFiles []string
	if strings.TrimSpace(*contextFile) != "" {
		for _, p := range strings.Split(*contextFile, ",") {
			if t := strings.TrimSpace(p); t != "" {
				contextFiles = append(contextFiles, t)
			}
		}
	}

	if sid := strings.TrimSpace(*sessionID); sid != "" {
		existing, err := st.Load(sid)
		if err != nil {
			return err
		}
		fu := strings.TrimSpace(*followUp)
		if fu == "" {
			fu = strings.TrimSpace(strings.Join(fs.Args(), " "))
		}
		if len(criteria) > 0 {
			existing.Criteria = criteria
		}
		if *maxCost > 0 {
			existing.MaxCostUSD = *maxCost
		}
		if len(contextFiles) > 0 {
			fileText, fErr := engine.LoadContinuationContextFiles(existing, contextFiles)
			if fErr != nil {
				return fErr
			}
			if fileText != "" {
				if fu != "" {
					fu += "\n\n"
				}
				fu += fileText
			}
		}
		fmt.Fprintf(os.Stderr, "[council] continuing session=%s from round=%d\n", existing.ID, len(existing.Rounds))
		sess, err := engine.ContinueSession(ctx, existing, fu, *maxRounds, progressCb)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(os.Stdout, sess)
		}
		fmt.Print(debate.FormatVerdictSummaryLocalized(sess, *langFlag))
		return nil
	}

	topic := strings.TrimSpace(strings.Join(fs.Args(), " "))
	if topic == "" {
		return errors.New("topic is required: magpie-council run \"<topic>\"")
	}

	var explicitModels []string
	if strings.TrimSpace(*modelsCSV) != "" {
		for _, part := range strings.Split(*modelsCSV, ",") {
			if m := strings.TrimSpace(part); m != "" {
				explicitModels = append(explicitModels, m)
			}
		}
	}

	effectiveRounds := *maxRounds
	if effectiveRounds <= 0 {
		effectiveRounds = userCfg.DefaultMaxRoundsFor(*mode)
	}

	models, err := client.ListModels(ctx)
	if err != nil {
		return fmt.Errorf("fetch Magpie models from %s: %w", client.BaseURL(), err)
	}
	quotas, _ := client.ListQuotas(ctx, true)

	selection, err := selector.Select(models, quotas, selector.Options{
		Provider:       *provider,
		Models:         explicitModels,
		Mode:           *mode,
		Preset:         *preset,
		CostPreference: *costPref,
		Seats:          *seats,
		AllModels:      *allModels,
		JudgeModel:     *judgeModel,
		Stances:        parsedStances,
		DevilAdvocate:  *devilAdvocate,
		RequirePricing: *maxCost > 0,
		Now:            time.Now(),
	})
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "[council] provider=%s mode=%s preset=%s seats=%d judge=%s",
		selection.Provider, selection.Mode, selection.Preset, len(selection.Seats), selection.Judge.ModelID)
	if draftsPerSeat > 1 {
		fmt.Fprintf(os.Stderr, " drafts=%d (up to %dx calls per seat)", draftsPerSeat, draftsPerSeat+1)
	}
	if *maxCost > 0 {
		fmt.Fprintf(os.Stderr, " budget=$%g", *maxCost)
	}
	if selection.ReusedFallback {
		fmt.Fprintf(os.Stderr, " (single/dual-model persona fallback)")
	}
	fmt.Fprintln(os.Stderr)
	for _, seat := range selection.Seats {
		fmt.Fprintf(os.Stderr, "  - %s (%s): %s (effort=%s, temp=%.2f)\n",
			seat.Label, seat.PersonaTitle, seat.ModelID, emptyDash(seat.ReasoningEffort), seat.Temperature)
	}

	sess, err := engine.Run(ctx, debate.RunRequest{
		Topic:           topic,
		Context:         strings.TrimSpace(*contextText),
		HostPosition:    strings.TrimSpace(*priorStance),
		GitDiff:         strings.TrimSpace(*gitDiff),
		RepoDir:         strings.TrimSpace(*repoDir),
		ContextFiles:    contextFiles,
		MaxContextRunes: *maxContextRunes,
		Selection:       selection,
		MaxRounds:       effectiveRounds,
		Criteria:        criteria,
		DraftsPerSeat:   draftsPerSeat,
		MaxCostUSD:      *maxCost,
	}, progressCb)
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(os.Stdout, sess)
	}
	fmt.Print(debate.FormatVerdictSummaryLocalized(sess, *langFlag))
	return nil
}

func runSessionCLI(args []string) error {
	userCfg, _ := config.Load("")
	fs := flag.NewFlagSet("session", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	includeTranscript := fs.Bool("transcript", false, "Include verbatim transcript")
	showReportPath := fs.Bool("report", false, "Print standalone HTML report file path")
	roundNum := fs.Int("round", 0, "Show a specific 1-based round (with --transcript)")
	listRecent := fs.Bool("list", false, "List recent saved sessions")
	langFlag := fs.String("lang", userCfg.EffectiveLanguage(), "Output summary language: zh or en")
	asJSON := fs.Bool("json", false, "Output raw JSON")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}

	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}

	if *listRecent {
		sessions, err := st.List(20)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSON(os.Stdout, sessions)
		}
		if len(sessions) == 0 {
			fmt.Println("No saved sessions.")
			return nil
		}
		fmt.Println("| Session ID | Status | Mode | Provider | Rounds | Topic |")
		fmt.Println("| --- | --- | --- | --- | --- | --- |")
		for _, s := range sessions {
			topic := strings.ReplaceAll(s.Topic, "\n", " ")
			if r := []rune(topic); len(r) > 50 {
				topic = string(r[:50]) + "..."
			}
			fmt.Printf("| `%s` | `%s` | `%s` | `%s` | %d/%d | %s |\n",
				s.ID, s.Status, s.Mode, s.Provider, len(s.Rounds), s.MaxRounds, topic)
		}
		return nil
	}

	if fs.NArg() == 0 {
		return errors.New("session_id is required (or pass --list)")
	}
	id := fs.Arg(0)
	sess, err := st.Load(id)
	if err != nil {
		return err
	}

	if *showReportPath {
		if _, err := st.ReadReportHTML(id); err != nil {
			return err
		}
		fmt.Println(sess.ReportHTMLPath)
		return nil
	}

	if *asJSON {
		return writeJSON(os.Stdout, sess)
	}
	fmt.Print(debate.FormatVerdictSummaryLocalized(sess, *langFlag))
	if *includeTranscript {
		if *roundNum > 0 {
			text, ok := debate.FormatRoundTranscript(sess, *roundNum)
			if !ok {
				return fmt.Errorf("round %d not found in session %q", *roundNum, id)
			}
			fmt.Print("\n---\n\n" + text)
		} else {
			full, err := st.ReadTranscript(id)
			if err != nil {
				return err
			}
			fmt.Print("\n---\n\n" + full)
		}
	}
	return nil
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

func emptyDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return s
}

// reorderFlags moves flag tokens before positional arguments so users can write
// either `magpie-council session --lang zh <id>` or `magpie-council session <id> --lang zh`.
func reorderFlags(args []string, fs *flag.FlagSet) []string {
	type boolFlag interface {
		IsBoolFlag() bool
	}
	isBool := func(name string) bool {
		f := fs.Lookup(name)
		if f == nil {
			return false
		}
		bf, ok := f.Value.(boolFlag)
		return ok && bf.IsBoolFlag()
	}

	var flags, pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			pos = append(pos, args[i:]...)
			break
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			flags = append(flags, arg)
			trimmed := strings.TrimLeft(arg, "-")
			if !strings.Contains(trimmed, "=") && !isBool(trimmed) && i+1 < len(args) {
				i++
				flags = append(flags, args[i])
			}
			continue
		}
		pos = append(pos, arg)
	}
	return append(flags, pos...)
}
