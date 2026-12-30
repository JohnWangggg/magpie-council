package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/signing"
)

// policyFile is the on-disk team policy for `audit`. It exists so a gate can be
// reviewed and versioned with the repository instead of being retyped as flags
// in every CI job — a mistyped flag silently weakens the gate, while a reviewed
// file shows up in the pull request.
//
// Unknown fields are rejected on load: a typo such as "require_signature " would
// otherwise be ignored and the gate would run weaker than the author intended.
type policyFile struct {
	Version string `json:"version"`

	Strict                bool     `json:"strict,omitempty"`
	RequireSignature      bool     `json:"require_signature,omitempty"`
	RequireSignOff        bool     `json:"require_sign_off,omitempty"`
	RequireOverrideReason bool     `json:"require_override_reason,omitempty"`
	RequireQuorum         bool     `json:"require_quorum,omitempty"`
	RequireEvidence       bool     `json:"require_evidence,omitempty"`
	RequireApprovals      bool     `json:"require_signed_approvals,omitempty"`
	RequireRubric         bool     `json:"require_rubric,omitempty"`
	MinEvidenceRatio      *float64 `json:"min_evidence_ratio,omitempty"`

	RequireDistinctOperators int               `json:"require_distinct_operators,omitempty"`
	OperatorPins             map[string]string `json:"operator_pins,omitempty"`

	ExpectFingerprint string `json:"expect_fingerprint,omitempty"`
	ExpectPublicKey   string `json:"expect_public_key,omitempty"`

	CheckURLs         bool     `json:"check_urls,omitempty"`
	RequireURLSources bool     `json:"require_url_sources,omitempty"`
	URLHosts          []string `json:"url_hosts,omitempty"`
	URLTimeoutSeconds int      `json:"url_timeout_seconds,omitempty"`
	MaxURLs           int      `json:"max_urls,omitempty"`
	URLTotalBudget    int      `json:"url_total_budget_seconds,omitempty"`
}

const policyVersion = "1"

// loadPolicyFile reads and strictly validates a policy file.
func loadPolicyFile(path string) (policyFile, error) {
	var p policyFile
	path = strings.TrimSpace(path)
	// "-" reads stdin, so CI can generate a policy for one job without writing a
	// file (and without leaving a weaker policy behind on disk).
	var data []byte
	var err error
	if path == "-" {
		// Reading from an interactive terminal would look like a hang. Refuse with
		// a usable message instead of blocking forever.
		if info, statErr := os.Stdin.Stat(); statErr == nil && info.Mode()&os.ModeCharDevice != 0 {
			// A char device is a terminal or /dev/null; neither can carry a policy.
			return p, errors.New("--policy - expects a pipe (e.g. `cat policy.json | magpie-council audit --policy -`); stdin looks like a terminal or /dev/null")
		}
		data, err = io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
		if err != nil {
			return p, fmt.Errorf("read policy from stdin: %w", err)
		}
		if len(bytes.TrimSpace(data)) == 0 {
			return p, errors.New("policy from stdin is empty")
		}
	} else {
		data, err = os.ReadFile(path)
		if err != nil {
			return p, fmt.Errorf("read policy %s: %w", path, err)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	// Decode through a pointer so a literal `null` is distinguishable from an
	// empty object. `null` used to decode to a zero policy, which silently ran
	// with every gate off.
	var parsed *policyFile
	if err := dec.Decode(&parsed); err != nil {
		return p, fmt.Errorf("parse policy %s: %w", path, err)
	}
	if parsed == nil {
		return p, fmt.Errorf("parse policy %s: file is null, not a policy object", path)
	}
	// Trailing bytes after the first JSON value mean the file is not what the
	// author thinks it is; rejecting is safer than auditing with a prefix.
	if _, err := dec.Token(); err != io.EOF {
		return p, fmt.Errorf("parse policy %s: unexpected trailing content", path)
	}
	p = *parsed
	if err := p.validate(); err != nil {
		return p, fmt.Errorf("policy %s: %w", path, err)
	}
	// A policy file that enables nothing is almost always a mistake (wrong file,
	// wrong key). Refusing outright would break `--write-policy` round trips of an
	// advisory run, so say it loudly instead of silently auditing with no gates.
	if len(policyGateLabels(p)) == 1 && policyGateLabels(p)[0] == "advisory" {
		fmt.Fprintf(os.Stderr, "warning: policy %s enables no gates; this run is advisory only\n", path)
	}
	return p, nil
}

func (p *policyFile) validate() error {
	if p.Version != "" && p.Version != policyVersion {
		return fmt.Errorf("unsupported version %q (want %q)", p.Version, policyVersion)
	}
	if p.MinEvidenceRatio != nil {
		if *p.MinEvidenceRatio < 0 || *p.MinEvidenceRatio > 1 {
			return errors.New("min_evidence_ratio must be between 0 and 1")
		}
	}
	if p.RequireDistinctOperators < 0 {
		return errors.New("require_distinct_operators must be >= 0")
	}
	if p.URLTimeoutSeconds < 0 || p.MaxURLs < 0 || p.URLTotalBudget < 0 {
		return errors.New("url timing and count limits must be >= 0")
	}
	for operator, fingerprint := range p.OperatorPins {
		if strings.TrimSpace(operator) == "" {
			return errors.New("operator_pins has an empty operator name")
		}
		if strings.TrimSpace(fingerprint) == "" {
			return fmt.Errorf("operator_pins[%q] is empty", operator)
		}
		// Validate at load time, not first use: a malformed pin should stop the
		// run before it audits anything, not halfway through.
		if _, err := signing.ParseFingerprint(fingerprint); err != nil {
			return fmt.Errorf("operator_pins[%q]: %w", operator, err)
		}
	}
	if fp := strings.TrimSpace(p.ExpectFingerprint); fp != "" {
		parsed, err := signing.ParseFingerprint(fp)
		if err != nil {
			return fmt.Errorf("expect_fingerprint: %w", err)
		}
		p.ExpectFingerprint = parsed
	}
	return nil
}

// operatorPinsMap parses the pins into their canonical form, reusing the same
// validator as --expect-operator so both paths reject malformed fingerprints.
func (p policyFile) operatorPinsMap() (map[string]string, error) {
	if len(p.OperatorPins) == 0 {
		return nil, nil
	}
	out := make(map[string]string, len(p.OperatorPins))
	for operator, fingerprint := range p.OperatorPins {
		parsed, err := signing.ParseFingerprint(fingerprint)
		if err != nil {
			return nil, fmt.Errorf("operator_pins[%q]: %w", operator, err)
		}
		out[strings.TrimSpace(operator)] = parsed
	}
	return out, nil
}

// writePolicyFile records the effective policy. CI can attach it to a run so a
// reviewer can see exactly which gates were applied, not just which were in the
// repository at some point.
func writePolicyFile(path string, p policyFile) error {
	p.Version = policyVersion
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}

// effectivePolicy merges the file with explicit CLI flags. A flag the caller
// typed on the command line always wins; everything else comes from the file.
func effectivePolicy(file policyFile, explicit map[string]bool, flags policyFlags) policyFile {
	out := file
	if explicit["strict"] {
		out.Strict = flags.Strict
	}
	if explicit["require-signature"] {
		out.RequireSignature = flags.RequireSignature
	}
	if explicit["require-sign-off"] {
		out.RequireSignOff = flags.RequireSignOff
	}
	if explicit["require-override-reason"] {
		out.RequireOverrideReason = flags.RequireOverrideReason
	}
	if explicit["require-quorum"] {
		out.RequireQuorum = flags.RequireQuorum
	}
	if explicit["require-evidence"] {
		out.RequireEvidence = flags.RequireEvidence
	}
	if explicit["require-signed-approvals"] {
		out.RequireApprovals = flags.RequireApprovals
	}
	if explicit["require-rubric"] {
		out.RequireRubric = flags.RequireRubric
	}
	if explicit["min-evidence-ratio"] {
		v := flags.MinEvidenceRatio
		out.MinEvidenceRatio = &v
	}
	if explicit["require-distinct-operators"] {
		out.RequireDistinctOperators = flags.RequireDistinct
	}
	if explicit["expect-fingerprint"] {
		out.ExpectFingerprint = flags.ExpectFingerprint
	}
	if explicit["expect-public-key"] {
		out.ExpectPublicKey = flags.ExpectPublicKey
	}
	if explicit["check-urls"] {
		out.CheckURLs = flags.CheckURLs
	}
	if explicit["require-url-sources"] {
		out.RequireURLSources = flags.RequireURLSources
	}
	if explicit["allow-url-hosts"] {
		out.URLHosts = flags.URLHosts
	}
	if explicit["url-timeout"] {
		out.URLTimeoutSeconds = int(flags.URLTimeout / time.Second)
	}
	if explicit["max-urls"] {
		out.MaxURLs = flags.MaxURLs
	}
	if explicit["url-total-budget"] {
		out.URLTotalBudget = int(flags.URLTotalBudget / time.Second)
	}
	return out
}

// policyFlags is the parsed CLI state that can come from either source.
type policyFlags struct {
	Strict                bool
	RequireSignature      bool
	RequireSignOff        bool
	RequireOverrideReason bool
	RequireQuorum         bool
	RequireEvidence       bool
	RequireApprovals      bool
	RequireRubric         bool
	MinEvidenceRatio      float64
	RequireDistinct       int
	ExpectFingerprint     string
	ExpectPublicKey       string
	CheckURLs             bool
	RequireURLSources     bool
	URLHosts              []string
	URLTimeout            time.Duration
	MaxURLs               int
	URLTotalBudget        time.Duration
	Limit                 int
}

// auditPolicy converts the file into the engine policy. URL resolvers and the
// signature pin stay with the caller because they need runtime data.
func (p policyFile) auditPolicy() debate.AuditPolicy {
	out := debate.AuditPolicy{
		Strict:                   p.Strict,
		RequireSignature:         p.RequireSignature,
		RequireSignOff:           p.RequireSignOff,
		RequireOverrideReason:    p.RequireOverrideReason,
		RequireQuorum:            p.RequireQuorum,
		RequireEvidence:          p.RequireEvidence,
		RequireApprovals:         p.RequireApprovals,
		RequireRubric:            p.RequireRubric,
		RequireDistinctOperators: p.RequireDistinctOperators,
		RequireURLSources:        p.RequireURLSources,
	}
	if p.MinEvidenceRatio != nil {
		out.MinEvidenceRatio = *p.MinEvidenceRatio
	}
	return out
}

// sortedOperatorNames helps produce a stable stderr summary.
func sortedOperatorNames(pins map[string]string) []string {
	names := make([]string, 0, len(pins))
	for name := range pins {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// samePolicy compares two policies after normalising the optional fields, so
// `""` and `"1"` are the same version and pin order does not matter.
func samePolicy(a, b policyFile) bool {
	norm := func(p policyFile) []byte {
		p.Version = policyVersion
		if p.MinEvidenceRatio != nil && *p.MinEvidenceRatio == 0 {
			p.MinEvidenceRatio = nil
		}
		out, _ := json.Marshal(p)
		return out
	}
	return bytes.Equal(norm(a), norm(b))
}

// policyGateLabels lists the gates a policy turns on, for the UI banner and the
// CLI startup line. Empty gates means the file only loosens nothing; say so.
func policyGateLabels(p policyFile) []string {
	var gates []string
	if p.Strict {
		gates = append(gates, "strict")
	}
	if p.RequireSignature {
		gates = append(gates, "signature")
	}
	if p.RequireEvidence {
		gates = append(gates, "evidence")
	}
	if p.RequireSignOff {
		gates = append(gates, "sign-off")
	}
	if p.RequireOverrideReason {
		gates = append(gates, "override-reason")
	}
	if p.RequireQuorum {
		gates = append(gates, "quorum")
	}
	if p.RequireApprovals {
		gates = append(gates, "signed-approvals")
	}
	if p.RequireRubric {
		gates = append(gates, "rubric")
	}
	if p.MinEvidenceRatio != nil {
		gates = append(gates, "evidence-ratio")
	}
	if p.RequireDistinctOperators > 0 {
		gates = append(gates, "operator-quorum")
	}
	if len(p.OperatorPins) > 0 {
		gates = append(gates, "operator-pins")
	}
	if p.ExpectFingerprint != "" || p.ExpectPublicKey != "" {
		gates = append(gates, "signer-pin")
	}
	if p.CheckURLs {
		gates = append(gates, "url-check")
	}
	if p.RequireURLSources {
		gates = append(gates, "url-required")
	}
	if len(gates) == 0 {
		gates = append(gates, "advisory")
	}
	return gates
}
