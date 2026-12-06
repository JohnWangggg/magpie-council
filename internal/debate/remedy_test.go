package debate

import (
	"strings"
	"testing"
)

// Every error code AuditSession can emit needs advice; a code without one is a
// dead end for the reviewer.
func TestEveryAuditCodeHasRemedy(t *testing.T) {
	codes := []string{
		"no_session", "session_not_completed", "no_verdict", "empty_summary", "empty_claim",
		"evidence_unverified", "claim_without_evidence", "evidence_ratio_low",
		"rubric_missing_score", "unsigned_session", "invalid_signature",
		"signature_pin_mismatch", "invalid_approval_signature", "unsigned_approval",
		"operator_key_mismatch", "operator_unpinned", "not_enough_approvers",
		"claim_not_signed_off", "source_unverified", "source_url_unverified", "source_url_mismatch",
	}
	for _, code := range codes {
		for _, lang := range []string{"en", "zh"} {
			if got := RemedyFor(code, lang); strings.TrimSpace(got) == "" {
				t.Fatalf("no remedy for %q in %s", code, lang)
			}
		}
	}
}

func TestFormatRemediationDeduplicatesCodes(t *testing.T) {
	report := AuditReport{Issues: []AuditIssue{
		{Code: "no_verdict", Severity: AuditError, Message: "a"},
		{Code: "no_verdict", Severity: AuditError, Message: "b"},
		{Code: "unsigned_session", Severity: AuditWarning, Message: "warn only"},
	}}
	en := FormatRemediation(report, "en")
	if strings.Count(en, "`no_verdict`") != 1 {
		t.Fatalf("duplicate remedy printed:\n%s", en)
	}
	if strings.Contains(en, "unsigned_session") {
		t.Fatalf("warnings should not get a fix section:\n%s", en)
	}
	if !strings.Contains(en, "## How to fix") {
		t.Fatalf("missing heading:\n%s", en)
	}

	zh := FormatRemediation(report, "zh")
	if !strings.Contains(zh, "## 怎么修") {
		t.Fatalf("missing zh heading:\n%s", zh)
	}
}

func TestFormatRemediationEmptyWhenClean(t *testing.T) {
	if got := FormatRemediation(AuditReport{}, "en"); got != "" {
		t.Fatalf("clean report produced a section: %q", got)
	}
}

func TestFormatBatchRemediation(t *testing.T) {
	batch := BatchReport{Entries: []BatchEntry{
		{Report: AuditReport{Issues: []AuditIssue{{Code: "no_verdict", Severity: AuditError}}}},
		{Report: AuditReport{Issues: []AuditIssue{{Code: "no_verdict", Severity: AuditError}}}},
		{Report: AuditReport{Issues: []AuditIssue{{Code: "evidence_unverified", Severity: AuditError}}}},
	}}
	out := FormatBatchRemediation(batch, "en")
	if strings.Count(out, "`no_verdict`") != 1 || strings.Count(out, "`evidence_unverified`") != 1 {
		t.Fatalf("batch remedies not deduplicated:\n%s", out)
	}
}
