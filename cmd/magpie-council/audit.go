package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/signing"
	"magpie-council/internal/store"
)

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
	gate := fs.Bool("gate", false, "Exit non-zero when the audit fails (implied by any requirement flag)")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	if fs.NArg() == 0 && strings.TrimSpace(*sessionFile) == "" {
		return errors.New("audit requires a session id (or --session-file)")
	}
	if *minRatio < 0 || *minRatio > 1 {
		return errors.New("--min-evidence-ratio must be between 0 and 1")
	}
	if *requireDistinct < 0 {
		return errors.New("--require-distinct-operators must be >= 0")
	}

	// Any explicit requirement implies gate semantics, so CI can simply pass flags.
	gateMode := *gate
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "strict", "require-signature", "require-sign-off", "require-evidence",
			"require-signed-approvals", "require-rubric", "min-evidence-ratio",
			"expect-fingerprint", "expect-public-key", "expect-operator",
			"require-distinct-operators":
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

	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	sess, err := loadSessionArg(st, fs.Arg(0), *sessionFile)
	if err != nil {
		return err
	}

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
	report := debate.AuditSession(sess, debate.AuditPolicy{
		Strict:                   *strict,
		RequireSignature:         *requireSignature,
		RequireSignOff:           *requireSignOff,
		RequireEvidence:          *requireEvidence,
		RequireApprovals:         *requireApprovals,
		RequireRubric:            *requireRubric || len(sess.Criteria) > 0,
		MinEvidenceRatio:         *minRatio,
		OperatorPins:             pinsByOperator,
		RequireDistinctOperators: *requireDistinct,
	})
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
