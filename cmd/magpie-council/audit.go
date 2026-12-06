package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/signing"
	"magpie-council/internal/sourcecheck"
	"magpie-council/internal/store"
)

// urlCheckOptions mirrors the bounded, opt-in URL evidence fetch.
type urlCheckOptions struct {
	Enabled bool
	// Persist is false for --session-file runs: the store copy of that ID may be
	// a different session, so writing the cache would corrupt it.
	Persist      bool
	AllowPrivate bool
	AllowHosts   []string
	Timeout      time.Duration
	MaxURLs      int
}

func splitCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if p := strings.TrimSpace(part); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// runURLChecks opts into fetching URL evidence exactly once per unique URL and
// caches the result next to the session. It returns nil maps when disabled, so
// the audit keeps treating URL citations as "not fetched".
func runURLChecks(ctx context.Context, st *store.FSStore, sess *debate.Session, opt urlCheckOptions) (map[string]bool, map[string]string, error) {
	if !opt.Enabled {
		return nil, nil, nil
	}
	var items []sourcecheck.Item
	if sess.Verdict != nil {
		for _, c := range sess.Verdict.Claims {
			for _, e := range c.Evidence {
				src := strings.TrimSpace(e.Source)
				if !strings.HasPrefix(strings.ToLower(src), "http://") && !strings.HasPrefix(strings.ToLower(src), "https://") {
					continue
				}
				items = append(items, sourcecheck.Item{URL: src, Quote: e.Quote})
			}
		}
	}
	matches := map[string]bool{}
	errorsByURL := map[string]string{}
	if len(items) == 0 {
		return matches, errorsByURL, nil
	}
	// Checks may only be cached for a session that lives in this store. An
	// `audit --session-file` run must never overwrite another session's cache.
	persist := false
	if opt.Persist {
		if stored, err := st.Load(sess.ID); err == nil && stored.ID == sess.ID {
			persist = true
		}
	}
	cache, err := st.ReadSourceChecks(sess.ID)
	if err != nil {
		return nil, nil, err
	}
	cached := map[string]sourcecheck.SourceCheck{}
	for _, c := range cache.Checks {
		cached[c.URL] = c
	}
	results, skipped := sourcecheck.Run(ctx, items, sourcecheck.Options{
		AllowPrivate: opt.AllowPrivate,
		AllowedHosts: opt.AllowHosts,
		Timeout:      opt.Timeout,
		MaxURLs:      opt.MaxURLs,
	})
	for url, res := range results {
		cached[url] = res
	}
	for _, url := range skipped {
		errorsByURL[url] = "skipped: per-run URL limit reached"
	}
	// Refresh the cache with every check we now know about.
	fresh := make([]sourcecheck.SourceCheck, 0, len(cached))
	for _, c := range cached {
		fresh = append(fresh, c)
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].URL < fresh[j].URL })
	if persist {
		if err := st.WriteSourceChecks(sess.ID, sourcecheck.Cache{Checks: fresh}); err != nil {
			return nil, nil, err
		}
	}
	for _, item := range items {
		check, ok := cached[item.URL]
		if !ok {
			continue
		}
		if check.Status == sourcecheck.StatusVerified && check.MatchesQuote(item.Quote) {
			matches[item.URL] = true
			continue
		}
		if _, ok := errorsByURL[item.URL]; !ok {
			if check.Detail != "" {
				errorsByURL[item.URL] = check.Status + ": " + check.Detail
			} else {
				errorsByURL[item.URL] = check.Status
			}
		}
	}
	return matches, errorsByURL, nil
}

func runAuditCLI(args []string) error {
	userCfg, _ := config.Load("")
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	sessionFile := fs.String("session-file", "", "Read an exported session.json instead of the store")
	langFlag := fs.String("lang", userCfg.EffectiveLanguage(), "Output language: zh or en")
	asJSON := fs.Bool("json", false, "Output the audit report as JSON")
	strict := fs.Bool("strict", false, "Treat warnings as failures")
	requireSignature := fs.Bool("require-signature", false, "Fail when the session is unsigned")
	requireSignOff := fs.Bool("require-sign-off", false, "Fail unless every claim has an operator decision")
	requireEvidence := fs.Bool("require-evidence", false, "Fail when a claim has no verified quote")
	requireApprovals := fs.Bool("require-signed-approvals", false, "Fail when any approval lacks an operator signature")
	var operatorPins repeatedFlag
	fs.Var(&operatorPins, "expect-operator", "Pin an operator key as OPERATOR=SHA256:... (repeatable)")
	requireDistinct := fs.Int("require-distinct-operators", 0, "Minimum number of distinct signed operators (0 = disabled)")
	requireRubric := fs.Bool("require-rubric", false, "Fail when a declared criterion has no score")
	minRatio := fs.Float64("min-evidence-ratio", 0, "Minimum verified evidence ratio (0 = disabled)")
	expectFingerprint := fs.String("expect-fingerprint", "", "Require the signing key to match this pinned fingerprint (SHA256:...)")
	expectPublicKey := fs.String("expect-public-key", "", "Require the signing key to match this pinned Ed25519 public key")
	checkURLs := fs.Bool("check-urls", false, "Fetch URL evidence and verify the quote appears on the page (opt-in, network)")
	allowPrivate := fs.Bool("allow-private-urls", false, "Permit loopback/private address URLs when checking (unsafe; tests only)")
	allowHosts := fs.String("allow-url-hosts", "", "Comma-separated host allow list for URL checks")
	urlTimeout := fs.Duration("url-timeout", 10*time.Second, "Per-URL fetch timeout")
	maxURLs := fs.Int("max-urls", 20, "Maximum URLs to fetch in one audit")
	requireURLs := fs.Bool("require-url-sources", false, "Fail when a URL citation cannot be fetched or does not contain the quote")
	all := fs.Bool("all", false, "Audit every stored session (batch mode)")
	limit := fs.Int("limit", 0, "With --all, audit at most N newest sessions (0 = all)")
	baselinePath := fs.String("baseline", "", "With --all, compare the batch against a saved baseline file")
	writeBaseline := fs.String("write-baseline", "", "With --all, write the current batch result as the new baseline file")
	failOnNew := fs.Bool("fail-on-new", false, "With --all, exit non-zero only when the baseline diff has new failures")
	gate := fs.Bool("gate", false, "Exit non-zero when the audit fails (implied by any requirement flag)")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	batchMode := *all
	if !batchMode && fs.NArg() == 0 && strings.TrimSpace(*sessionFile) == "" {
		return errors.New("audit requires a session id, --session-file, or --all")
	}
	if *minRatio < 0 || *minRatio > 1 {
		return errors.New("--min-evidence-ratio must be between 0 and 1")
	}
	if *requireDistinct < 0 {
		return errors.New("--require-distinct-operators must be >= 0")
	}
	if *limit < 0 {
		return errors.New("--limit must be >= 0")
	}
	// Baselines describe a whole archive, so the flags are batch-only: silently
	// ignoring them on a single-session audit would look like the gate ran.
	if !batchMode {
		if path := strings.TrimSpace(*baselinePath); path != "" {
			return errors.New("--baseline requires --all")
		}
		if path := strings.TrimSpace(*writeBaseline); path != "" {
			return errors.New("--write-baseline requires --all")
		}
		if *failOnNew {
			return errors.New("--fail-on-new requires --all")
		}
	}
	if *failOnNew && strings.TrimSpace(*baselinePath) == "" {
		return errors.New("--fail-on-new requires --baseline")
	}

	// Any explicit requirement implies gate semantics, so CI can simply pass flags.
	gateMode := *gate
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "strict", "require-signature", "require-sign-off", "require-evidence",
			"require-signed-approvals", "require-rubric", "min-evidence-ratio",
			"expect-fingerprint", "expect-public-key", "expect-operator",
			"require-distinct-operators", "check-urls", "require-url-sources":
			gateMode = true
		}
	})

	pins := verifyPins{}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "expect-fingerprint":
			pins.fingerprint, pins.fingerprintSet = *expectFingerprint, true
		case "expect-public-key":
			pins.publicKey, pins.publicKeySet = *expectPublicKey, true
		}
	})

	pinsByOperator := map[string]string{}
	for _, raw := range operatorPins {
		operator, fingerprint, ok := strings.Cut(raw, "=")
		operator, fingerprint = strings.TrimSpace(operator), strings.TrimSpace(fingerprint)
		if !ok || operator == "" || fingerprint == "" {
			return fmt.Errorf("invalid --expect-operator %q: use OPERATOR=SHA256:...", raw)
		}
		parsed, err := signing.ParseFingerprint(fingerprint)
		if err != nil {
			return fmt.Errorf("invalid --expect-operator %q: %w", raw, err)
		}
		pinsByOperator[operator] = parsed
	}

	policy := debate.AuditPolicy{
		Strict:                   *strict,
		RequireSignature:         *requireSignature,
		RequireSignOff:           *requireSignOff,
		RequireEvidence:          *requireEvidence,
		RequireApprovals:         *requireApprovals,
		RequireRubric:            *requireRubric,
		MinEvidenceRatio:         *minRatio,
		OperatorPins:             pinsByOperator,
		RequireDistinctOperators: *requireDistinct,
	}

	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}

	if batchMode {
		sessions, err := st.List(*limit)
		if err != nil {
			return err
		}
		batch := debate.AuditBatch(sessions, policy)

		// A baseline is loaded before anything is printed so a typo in the path
		// fails the run instead of reporting an "all new" delta against nothing.
		var delta debate.Delta
		var haveDelta bool
		if path := strings.TrimSpace(*baselinePath); path != "" {
			base, err := debate.LoadBaseline(path)
			if err != nil {
				return err
			}
			delta = debate.DiffBatch(batch, base)
			haveDelta = true
		}
		if path := strings.TrimSpace(*writeBaseline); path != "" {
			// A baseline is meant to describe the whole archive, so recording one
			// from a --limit slice would make every older session look new on the
			// next full run. Warn rather than refuse: capturing a slice on purpose
			// is legitimate.
			if *limit > 0 && batch.Sessions == *limit {
				fmt.Fprintf(os.Stderr, "warning: --write-baseline records only the %d newest session(s) due to --limit\n", batch.Sessions)
			}
			if err := debate.BuildBaseline(batch).Save(path); err != nil {
				return err
			}
		}

		if *asJSON {
			// The batch document always carries both keys so a consumer can read
			// one fixed shape; `delta` simply holds empty lists when no baseline
			// was supplied. Emitting a bare report in that case would force every
			// caller to branch on the document's shape before it could trust it.
			out := struct {
				Report debate.BatchReport `json:"report"`
				Delta  debate.Delta       `json:"delta"`
			}{Report: batch, Delta: delta}
			if err := writeJSON(os.Stdout, out); err != nil {
				return err
			}
		} else {
			fmt.Print(debate.FormatBatchMarkdown(batch, *langFlag))
			if haveDelta {
				// One blank line between the batch report and the delta section
				// keeps the combined document valid Markdown in one stream.
				fmt.Print("\n" + debate.FormatDeltaMarkdown(batch, delta, *langFlag))
			}
			if path := strings.TrimSpace(*writeBaseline); path != "" {
				// stderr keeps the Markdown document on stdout intact when it is
				// redirected to a file or a PR comment.
				fmt.Fprintf(os.Stderr, "baseline written to %s\n", path)
			}
		}

		// --fail-on-new replaces the full-report gate with a regression gate: an
		// archive with known defects can be adopted as-is and still block on new
		// ones. Without the flag the existing semantics are untouched.
		if *failOnNew && haveDelta {
			if n := len(delta.NewFailures); n > 0 {
				return fmt.Errorf("batch audit found %d new failure(s) against baseline %s", n, *baselinePath)
			}
			return nil
		}
		if gateMode && !batch.OK() {
			return fmt.Errorf("batch audit failed: %d of %d session(s)", batch.Failed, batch.Sessions)
		}
		return nil
	}

	sess, err := loadSessionArg(st, fs.Arg(0), *sessionFile)
	if err != nil {
		return err
	}
	if len(sess.Criteria) > 0 {
		policy.RequireRubric = true
	}
	urlMatches, urlErrors, err := runURLChecks(context.Background(), st, sess, urlCheckOptions{
		Enabled:      *checkURLs || *requireURLs,
		Persist:      strings.TrimSpace(*sessionFile) == "",
		AllowPrivate: *allowPrivate,
		AllowHosts:   splitCSV(*allowHosts),
		Timeout:      *urlTimeout,
		MaxURLs:      *maxURLs,
	})
	if err != nil {
		return err
	}
	policy.URLSourceChecks = urlMatches
	policy.URLSourceErrors = urlErrors
	policy.RequireURLSources = *requireURLs

	report := debate.AuditSession(sess, policy)
	pinErr := checkSignaturePins(report.Signature, pins)
	if pinErr != nil {
		report.OK = false
		report.Issues = append(report.Issues, debate.AuditIssue{
			Code: "signature_pin_mismatch", Severity: debate.AuditError, Message: pinErr.Error(),
		})
	}

	if *asJSON {
		if err := writeJSON(os.Stdout, report); err != nil {
			return err
		}
	} else {
		fmt.Print(debate.FormatAuditMarkdown(report, *langFlag))
	}

	if gateMode && !report.OK {
		return fmt.Errorf("audit failed for session %s", report.SessionID)
	}
	if pinErr != nil {
		return pinErr
	}
	return nil
}
