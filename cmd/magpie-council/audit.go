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
	TotalTimeout time.Duration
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
func runURLChecks(ctx context.Context, st *store.FSStore, sess *debate.Session, opt urlCheckOptions) ([]debate.SourceCheckRef, error) {
	if !opt.Enabled {
		return nil, nil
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
	if len(items) == 0 {
		return nil, nil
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
		return nil, err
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
		TotalTimeout: opt.TotalTimeout,
	})
	for url, res := range results {
		cached[url] = res
	}
	for _, url := range skipped {
		cached[url] = sourcecheck.SourceCheck{URL: url, Status: "skipped", Detail: "per-run URL limit reached"}
	}
	// Refresh the cache with every check we now know about.
	fresh := make([]sourcecheck.SourceCheck, 0, len(cached))
	for _, c := range cached {
		fresh = append(fresh, c)
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].URL < fresh[j].URL })
	if persist {
		if err := st.WriteSourceChecks(sess.ID, sourcecheck.Cache{Checks: fresh}); err != nil {
			return nil, err
		}
	}
	// Return raw fetch results; AuditPolicy resolves them per (url, quote) so one
	// matched quote cannot vouch for another claim citing the same page.
	refs := make([]debate.SourceCheckRef, 0, len(fresh))
	for _, c := range fresh {
		refs = append(refs, debate.SourceCheckRef{
			URL: c.URL, Status: c.Status, Detail: c.Detail, MatchedQuotes: c.MatchedQuotes,
		})
	}
	return refs, nil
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
	requireOverrideReason := fs.Bool("require-override-reason", false, "Fail when an operator overrides the judge without recording a reason")
	requireQuorum := fs.Bool("require-quorum", false, "Fail when a multi-seat session falls below majority quorum in its final round")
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
	urlTotalBudget := fs.Duration("url-total-budget", 120*time.Second, "Overall wall-clock budget for URL checks in one run")
	requireURLs := fs.Bool("require-url-sources", false, "Fail when a URL citation cannot be fetched or does not contain the quote")
	all := fs.Bool("all", false, "Audit every stored session (batch mode)")
	includeRunning := fs.Bool("include-running", false, "Also audit running sessions (skipped by default: a live debate is not a failed audit)")
	limit := fs.Int("limit", 0, "With --all, audit at most N newest sessions (0 = all)")
	baselinePath := fs.String("baseline", "", "With --all, compare the batch against a saved baseline file")
	writeBaseline := fs.String("write-baseline", "", "With --all, write the current batch result as the new baseline file")
	failOnNew := fs.Bool("fail-on-new", false, "With --all, exit non-zero only when the baseline diff has new failures")
	explain := fs.Bool("explain", false, "Add a per-issue-code \"how to fix\" section")
	policyPath := fs.String("policy", "", "Read audit gates from a JSON policy file (explicit flags override it)")
	writePolicy := fs.String("write-policy", "", "Write the effective policy to a JSON file for the CI record")
	gate := fs.Bool("gate", false, "Exit non-zero when the audit fails (implied by any requirement flag)")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })

	if path := strings.TrimSpace(*policyPath); path != "" {
		file, err := loadPolicyFile(path)
		if err != nil {
			return err
		}
		merged := effectivePolicy(file, explicit, policyFlags{
			Strict:                *strict,
			RequireSignature:      *requireSignature,
			RequireSignOff:        *requireSignOff,
			RequireOverrideReason: *requireOverrideReason,
			RequireQuorum:         *requireQuorum,
			RequireEvidence:       *requireEvidence,
			RequireApprovals:      *requireApprovals,
			RequireRubric:         *requireRubric,
			MinEvidenceRatio:      *minRatio,
			RequireDistinct:       *requireDistinct,
			ExpectFingerprint:     *expectFingerprint,
			ExpectPublicKey:       *expectPublicKey,
			CheckURLs:             *checkURLs,
			RequireURLSources:     *requireURLs,
			URLHosts:              splitCSV(*allowHosts),
			URLTimeout:            *urlTimeout,
			MaxURLs:               *maxURLs,
			URLTotalBudget:        *urlTotalBudget,
		})
		// Write the merged values back into the flag variables so the rest of the
		// command reads one source of truth.
		*strict = merged.Strict
		*requireSignature = merged.RequireSignature
		*requireSignOff = merged.RequireSignOff
		*requireOverrideReason = merged.RequireOverrideReason
		*requireQuorum = merged.RequireQuorum
		*requireEvidence = merged.RequireEvidence
		*requireApprovals = merged.RequireApprovals
		*requireRubric = merged.RequireRubric
		if merged.MinEvidenceRatio != nil {
			*minRatio = *merged.MinEvidenceRatio
		}
		*requireDistinct = merged.RequireDistinctOperators
		if !explicit["expect-fingerprint"] {
			*expectFingerprint = merged.ExpectFingerprint
		}
		if !explicit["expect-public-key"] {
			*expectPublicKey = merged.ExpectPublicKey
		}
		*checkURLs = merged.CheckURLs
		*requireURLs = merged.RequireURLSources
		if len(merged.URLHosts) > 0 && !explicit["allow-url-hosts"] {
			*allowHosts = strings.Join(merged.URLHosts, ",")
		}
		if merged.URLTimeoutSeconds > 0 && !explicit["url-timeout"] {
			*urlTimeout = time.Duration(merged.URLTimeoutSeconds) * time.Second
		}
		if merged.MaxURLs > 0 && !explicit["max-urls"] {
			*maxURLs = merged.MaxURLs
		}
		if merged.URLTotalBudget > 0 && !explicit["url-total-budget"] {
			*urlTotalBudget = time.Duration(merged.URLTotalBudget) * time.Second
		}
		// Merge file pins with explicit flags per operator instead of letting one
		// source replace the other. Replacing would silently drop a required pin
		// whenever the caller added one operator on the command line.
		if pins := merged.OperatorPins; len(pins) > 0 {
			explicitOps := make(map[string]bool, len(operatorPins))
			for _, raw := range operatorPins {
				if name, _, ok := strings.Cut(raw, "="); ok {
					explicitOps[strings.TrimSpace(name)] = true
				}
			}
			for _, name := range sortedOperatorNames(pins) {
				if explicitOps[name] {
					continue // the flag wins for this operator
				}
				operatorPins = append(operatorPins, name+"="+pins[name])
			}
		}
		fmt.Fprintf(os.Stderr, "policy: %s\n", path)
	}

	batchMode := *all
	if batchMode && strings.TrimSpace(*sessionFile) != "" {
		return errors.New("--all audits the store; drop --session-file (or audit that file without --all)")
	}
	if batchMode && fs.NArg() > 0 {
		return errors.New("--all takes no session id; drop the extra argument")
	}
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
	if strings.TrimSpace(*baselinePath) != "" && strings.TrimSpace(*writeBaseline) != "" &&
		*baselinePath == *writeBaseline {
		return errors.New("--baseline and --write-baseline point at the same file; read and write a baseline in separate runs")
	}

	// Gate mode follows the *effective* settings, not whether a flag was typed.
	// A policy file that turns on require_signature must make the process exit
	// non-zero on failure exactly like the equivalent flag would; deriving this
	// from flag visitation alone silently disabled every file-driven gate.
	gateMode := *gate ||
		*strict || *requireSignature || *requireSignOff || *requireOverrideReason || *requireQuorum || *requireEvidence ||
		*requireApprovals || *requireRubric || *requireDistinct > 0 ||
		*checkURLs || *requireURLs || *minRatio > 0 ||
		strings.TrimSpace(*expectFingerprint) != "" || strings.TrimSpace(*expectPublicKey) != "" ||
		len(operatorPins) > 0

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

	// Record what this run will actually enforce, before any result is known.
	// CI can attach the file to the run so a reviewer sees the gates applied.
	if path := strings.TrimSpace(*writePolicy); path != "" {
		effective := policyFile{
			Version:                  policyVersion,
			Strict:                   *strict,
			RequireSignature:         *requireSignature,
			RequireSignOff:           *requireSignOff,
			RequireOverrideReason:    *requireOverrideReason,
			RequireQuorum:            *requireQuorum,
			RequireEvidence:          *requireEvidence,
			RequireApprovals:         *requireApprovals,
			RequireRubric:            *requireRubric,
			RequireDistinctOperators: *requireDistinct,
			OperatorPins:             pinsByOperator,
			ExpectFingerprint:        *expectFingerprint,
			ExpectPublicKey:          *expectPublicKey,
			CheckURLs:                *checkURLs,
			RequireURLSources:        *requireURLs,
			URLHosts:                 splitCSV(*allowHosts),
		}
		// Only record limits that differ from the built-in defaults; writing 0 or
		// a default would imply the run had chosen it explicitly.
		if *minRatio > 0 {
			ratio := *minRatio
			effective.MinEvidenceRatio = &ratio
		}
		if *urlTimeout > 0 && *urlTimeout != 10*time.Second {
			effective.URLTimeoutSeconds = int(*urlTimeout / time.Second)
		}
		if *maxURLs > 0 && *maxURLs != 20 {
			effective.MaxURLs = *maxURLs
		}
		if *urlTotalBudget > 0 && *urlTotalBudget != 120*time.Second {
			effective.URLTotalBudget = int(*urlTotalBudget / time.Second)
		}
		if err := writePolicyFile(path, effective); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "effective policy written to %s\n", path)
	}

	policy := debate.AuditPolicy{
		Strict:                   *strict,
		RequireSignature:         *requireSignature,
		RequireSignOff:           *requireSignOff,
		RequireOverrideReason:    *requireOverrideReason,
		RequireQuorum:            *requireQuorum,
		RequireEvidence:          *requireEvidence,
		RequireApprovals:         *requireApprovals,
		RequireRubric:            *requireRubric,
		MinEvidenceRatio:         *minRatio,
		OperatorPins:             pinsByOperator,
		RequireDistinctOperators: *requireDistinct,
	}
	// Pins live in the policy so `audit --all` enforces them too; the single
	// session path below no longer patches the report by hand.
	policy.SignaturePins = debate.PinPolicy{
		Fingerprint:    pins.fingerprint,
		FingerprintSet: pins.fingerprintSet,
		PublicKey:      pins.publicKey,
		PublicKeySet:   pins.publicKeySet,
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
		// A debate someone is running right now has no verdict yet. Counting it as
		// a failure makes an archive gate red for no reason, and silently counting
		// it as a pass would hide real incompleteness — so skip it and say how many.
		skippedRunning, skippedCancelled := 0, 0
		if !*includeRunning {
			kept := make([]*debate.Session, 0, len(sessions))
			for _, sess := range sessions {
				switch {
				case sess == nil:
				case sess.Status == debate.SessionRunning:
					skippedRunning++
					continue
				case sess.Status == debate.SessionCancelled:
					// A cancelled debate was stopped on purpose; it has no verdict and
					// is not a failed gate.
					skippedCancelled++
					continue
				}
				kept = append(kept, sess)
			}
			sessions = kept
		}
		// URL flags used to be accepted under --all and silently ignored, which
		// made `--check-urls` look like a gate that ran. Build a per-session policy
		// instead: URL evidence is cached per session, so one shared resolver
		// cannot be correct for the whole archive.
		policyFor := func(*debate.Session) debate.AuditPolicy { return policy }
		if *checkURLs || *requireURLs {
			refs := make(map[string][]debate.SourceCheckRef, len(sessions))
			for _, sess := range sessions {
				if sess == nil {
					continue
				}
				got, err := runURLChecks(context.Background(), st, sess, urlCheckOptions{
					Enabled:      true,
					Persist:      true,
					AllowPrivate: *allowPrivate,
					AllowHosts:   splitCSV(*allowHosts),
					Timeout:      *urlTimeout,
					MaxURLs:      *maxURLs,
					TotalTimeout: *urlTotalBudget,
				})
				if err != nil {
					// One bad fetch must not abort the archive scan; that session
					// simply reports its URL citations as unchecked.
					continue
				}
				refs[sess.ID] = got
			}
			policyFor = func(sess *debate.Session) debate.AuditPolicy {
				p := policy
				p.RequireURLSources = *requireURLs
				if r := refs[sess.ID]; r != nil {
					p.URLSourceMatches, p.URLSourceFailure = debate.URLSourceResolver(r)
				}
				return p
			}
		}
		batch := debate.AuditBatchWithPolicy(sessions, policyFor)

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
		if skippedRunning > 0 {
			fmt.Fprintf(os.Stderr, "skipped %d running session(s)\n", skippedRunning)
		}
		if skippedCancelled > 0 {
			fmt.Fprintf(os.Stderr, "skipped %d cancelled session(s)\n", skippedCancelled)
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
			if skippedRunning > 0 {
				fmt.Printf("\nskipped %d running session(s); pass --include-running to audit them\n", skippedRunning)
			}
			if skippedCancelled > 0 {
				fmt.Printf("skipped %d cancelled session(s) (they have no verdict)\n", skippedCancelled)
			}
			if haveDelta {
				// One blank line between the batch report and the delta section
				// keeps the combined document valid Markdown in one stream.
				fmt.Print("\n" + debate.FormatDeltaMarkdown(batch, delta, *langFlag))
			}
			if *explain {
				fmt.Print(debate.FormatBatchRemediation(batch, *langFlag))
			}
		}

		// --fail-on-new adds a regression gate on top of whatever gates the caller
		// asked for; it must not replace them. An archive that is entirely red
		// used to pass `--require-signature --fail-on-new` as long as nothing got
		// worse, which silently disabled signature and pin enforcement.
		if *failOnNew && haveDelta {
			if n := len(delta.NewFailures); n > 0 {
				return fmt.Errorf("batch audit found %d new failure(s) against baseline %s", n, *baselinePath)
			}
		}
		// A gate over zero sessions proves nothing. Reporting success here is how
		// a mis-pointed data directory turns into a green CI check, so treat an
		// empty archive as a failure whenever the caller asked for a gate.
		if gateMode && batch.Sessions == 0 {
			return errors.New("no sessions were audited; check --data-dir / --limit")
		}
		if gateMode && !batch.OK() {
			return fmt.Errorf("batch audit failed: %d of %d session(s)", batch.Failed, batch.Sessions)
		}
		// Record the baseline only after every gate passed. Writing it first let a
		// failing run adopt its own regressions, so the next identical run was
		// green: the gate healed itself exactly once.
		if path := strings.TrimSpace(*writeBaseline); path != "" {
			if *limit > 0 && batch.Sessions == *limit {
				fmt.Fprintf(os.Stderr, "warning: --write-baseline records only the %d newest session(s) due to --limit\n", batch.Sessions)
			}
			if err := debate.BuildBaseline(batch).Save(path); err != nil {
				return err
			}
			fmt.Fprintf(os.Stderr, "baseline written to %s\n", path)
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
	refs, err := runURLChecks(context.Background(), st, sess, urlCheckOptions{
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
	if refs != nil {
		policy.URLSourceMatches, policy.URLSourceFailure = debate.URLSourceResolver(refs)
	}
	policy.RequireURLSources = *requireURLs

	report := debate.AuditSession(sess, policy)

	if *asJSON {
		if err := writeJSON(os.Stdout, report); err != nil {
			return err
		}
	} else {
		fmt.Print(debate.FormatAuditMarkdown(report, *langFlag))
		if *explain {
			fmt.Print(debate.FormatRemediation(report, *langFlag))
		}
	}

	if gateMode && !report.OK {
		return fmt.Errorf("audit failed for session %s", report.SessionID)
	}
	return nil
}
