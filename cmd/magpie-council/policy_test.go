package main

import (
	"os"
	"path/filepath"
	"testing"
)

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadPolicyFile(t *testing.T) {
	path := writeTemp(t, "policy.json", `{
	  "version": "1",
	  "require_signature": true,
	  "require_evidence": true,
	  "min_evidence_ratio": 1,
	  "require_distinct_operators": 2,
	  "operator_pins": {"alice": "SHA256:c01c3284da382777"},
	  "url_hosts": ["docs.example.com"]
	}`)
	p, err := loadPolicyFile(path)
	if err != nil {
		t.Fatalf("loadPolicyFile: %v", err)
	}
	if !p.RequireSignature || !p.RequireEvidence {
		t.Fatalf("booleans not parsed: %+v", p)
	}
	if p.MinEvidenceRatio == nil || *p.MinEvidenceRatio != 1 {
		t.Fatalf("ratio = %v", p.MinEvidenceRatio)
	}
	if p.RequireDistinctOperators != 2 {
		t.Fatalf("quorum = %d", p.RequireDistinctOperators)
	}
	pins, err := p.operatorPinsMap()
	if err != nil {
		t.Fatal(err)
	}
	if pins["alice"] != "SHA256:c01c3284da382777" {
		t.Fatalf("pins = %+v", pins)
	}
	if len(p.URLHosts) != 1 || p.URLHosts[0] != "docs.example.com" {
		t.Fatalf("hosts = %+v", p.URLHosts)
	}
}

func TestLoadPolicyRequireOverrideReason(t *testing.T) {
	path := writeTemp(t, "override.json", `{"version":"1","require_override_reason":true}`)
	p, err := loadPolicyFile(path)
	if err != nil {
		t.Fatalf("loadPolicyFile: %v", err)
	}
	if !p.RequireOverrideReason || !p.auditPolicy().RequireOverrideReason {
		t.Fatalf("require_override_reason not propagated: %+v", p)
	}
	gates := policyGateLabels(p)
	if len(gates) != 1 || gates[0] != "override-reason" {
		t.Fatalf("gates = %+v", gates)
	}
}

func TestLoadPolicyRequireQuorum(t *testing.T) {
	path := writeTemp(t, "quorum.json", `{"version":"1","require_quorum":true}`)
	p, err := loadPolicyFile(path)
	if err != nil {
		t.Fatalf("loadPolicyFile: %v", err)
	}
	if !p.RequireQuorum || !p.auditPolicy().RequireQuorum {
		t.Fatalf("require_quorum not propagated: %+v", p)
	}
	gates := policyGateLabels(p)
	if len(gates) != 1 || gates[0] != "quorum" {
		t.Fatalf("gates = %+v", gates)
	}
}

func TestLoadPolicyRejectsUnknownFields(t *testing.T) {
	// A trailing space in a key is exactly the kind of typo that would otherwise
	// produce a gate weaker than the author intended.
	for _, body := range []string{
		`{"require_signature ": true}`,
		`{"require_signatur": true}`,
	} {
		path := writeTemp(t, "bad.json", body)
		if _, err := loadPolicyFile(path); err == nil {
			t.Fatalf("unknown field accepted: %s", body)
		}
	}
}

func TestLoadPolicyValidation(t *testing.T) {
	cases := map[string]string{
		"bad version":     `{"version":"99"}`,
		"ratio too high":  `{"min_evidence_ratio": 1.5}`,
		"ratio negative":  `{"min_evidence_ratio": -0.1}`,
		"negative quorum": `{"require_distinct_operators": -1}`,
		"empty operator":  `{"operator_pins": {"": "SHA256:c01c3284da382777"}}`,
		"empty pin":       `{"operator_pins": {"alice": ""}}`,
		"bad fingerprint": `{"operator_pins": {"alice": "SHA256:zzzz"}}`,
		"negative url":    `{"max_urls": -1}`,
	}
	for name, body := range cases {
		path := writeTemp(t, "bad.json", body)
		if _, err := loadPolicyFile(path); err == nil {
			t.Fatalf("%s: expected an error for %s", name, body)
		}
	}
}

func TestEffectivePolicyFlagOverridesFile(t *testing.T) {
	file := policyFile{RequireSignature: true, RequireEvidence: true, Strict: true}
	// Typing --require-signature=false must win over the file's true.
	explicit := map[string]bool{"require-signature": true}
	merged := effectivePolicy(file, explicit, policyFlags{RequireSignature: false})
	if merged.RequireSignature {
		t.Fatal("explicit false did not override the policy file")
	}
	if !merged.RequireEvidence {
		t.Fatal("file value should survive when no flag was given")
	}
	if !merged.Strict {
		t.Fatal("file strict should survive")
	}
}

func TestWritePolicyOnlyRecordsExplicitGates(t *testing.T) {
	path := filepath.Join(t.TempDir(), "effective.json")
	if err := writePolicyFile(path, policyFile{RequireSignature: true}); err != nil {
		t.Fatal(err)
	}
	got, err := loadPolicyFile(path)
	if err != nil {
		t.Fatalf("effective policy should be loadable again: %v", err)
	}
	if !got.RequireSignature || got.MinEvidenceRatio != nil {
		t.Fatalf("round trip = %+v", got)
	}
}

func TestLoadPolicyFromStdin(t *testing.T) {
	// Replace os.Stdin so the test exercises the real "-" path.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()

	go func() {
		_, _ = w.WriteString(`{"version":"1","require_signature":true}`)
		_ = w.Close()
	}()

	p, err := loadPolicyFile("-")
	if err != nil {
		t.Fatalf("loadPolicyFile(-): %v", err)
	}
	if !p.RequireSignature {
		t.Fatalf("policy = %+v", p)
	}
}

func TestLoadPolicyFromEmptyStdinFails(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	_ = w.Close()

	if _, err := loadPolicyFile("-"); err == nil {
		t.Fatal("an empty stdin policy should fail loudly, not audit with defaults")
	}
}

func TestPolicyRejectsNullAndTrailingContent(t *testing.T) {
	// `null` used to decode to a zero policy, silently disabling every gate.
	path := writeTemp(t, "null.json", `null`)
	if _, err := loadPolicyFile(path); err == nil {
		t.Fatal("null policy should be rejected")
	}
	// A valid object followed by junk means the file is not what it looks like.
	path = writeTemp(t, "tail.json", `{"version":"1"} oops`)
	if _, err := loadPolicyFile(path); err == nil {
		t.Fatal("trailing content after the policy object should be rejected")
	}
	// A clean object still loads.
	path = writeTemp(t, "ok.json", `{"version":"1","require_signature":true}`)
	if _, err := loadPolicyFile(path); err != nil {
		t.Fatalf("valid policy rejected: %v", err)
	}
}
