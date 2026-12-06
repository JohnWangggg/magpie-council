package debate

import (
	"fmt"
	"sort"
	"strings"
)

// AuditSeverity ranks an audit finding. Errors fail the gate; warnings only do
// so under strict mode.
const (
	AuditError   = "error"
	AuditWarning = "warn"
)

// AuditIssue is one concrete finding about a session's auditability.
type AuditIssue struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
	ClaimID  string `json:"claim_id,omitempty"`
}

// AuditPolicy controls what a gate treats as a failure.
type AuditPolicy struct {
	Strict           bool    // warnings also fail
	RequireSignature bool    // session must be signed and valid
	RequireSignOff   bool    // every claim must have an operator decision
	RequireEvidence  bool    // every claim needs at least one verified quote
	MinEvidenceRatio float64 // verified/(verified+unverified) lower bound, 0 disables
	RequireRubric    bool    // every declared criterion must be scored
	RequireApprovals bool    // every approval must carry an operator signature
	// OperatorPins binds an operator name to the expected key fingerprint. A
	// signed approval from that operator with a different key is an error.
	OperatorPins             map[string]string
	RequireDistinctOperators int  // minimum distinct signed approvers, 0 disables
	AllowMissingVerID        bool // tolerate claims without an ID
	AllowUnpinnedOperator    bool // an operator without a pin is not a warning
	// URLSourceChecks is optional: when provided (only after an explicit opt-in),
	// URL citations are judged by the fetch result instead of "unverified".
	URLSourceChecks map[string]bool // url -> quote matched
	URLSourceErrors map[string]string
	// RequireURLSources turns a failed/absent URL check into an error.
	RequireURLSources bool
}

// AuditReport is the machine-readable result of one audit run.
type AuditReport struct {
	SessionID string          `json:"session_id"`
	Topic     string          `json:"topic,omitempty"`
	Status    string          `json:"status"`
	OK        bool            `json:"ok"`
	Issues    []AuditIssue    `json:"issues,omitempty"`
	Signature SignatureStatus `json:"session_signature"`
	Approvals ApprovalSummary `json:"approvals"`

	Claims                     int `json:"claims"`
	ClaimsWithVerifiedEvidence int `json:"claims_with_verified_evidence"`
	ClaimsSignedOff            int `json:"claims_signed_off"`
	ApprovalOperators          int `json:"approval_operators"`
	PinnedOperators            int `json:"pinned_operators"`
	EvidenceTotal              int `json:"evidence_total"`
	EvidenceVerified           int `json:"evidence_verified"`
	EvidenceUnverified         int `json:"evidence_unverified"`
	EvidenceTruncated          int `json:"evidence_truncated"`
	RubricCriteria             int `json:"rubric_criteria"`
	RubricScored               int `json:"rubric_scored"`

	// URL evidence: only populated when the caller opted into fetching.
	URLSourcesChecked  int      `json:"url_sources_checked,omitempty"`
	URLSourcesVerified int      `json:"url_sources_verified,omitempty"`
	URLSourceErrors    []string `json:"url_source_errors,omitempty"`
}

// EvidenceRatio is verified / all evidence, or 1 when there is no evidence.
func (r AuditReport) EvidenceRatio() float64 {
	if r.EvidenceTotal == 0 {
		return 1
	}
	return float64(r.EvidenceVerified) / float64(r.EvidenceTotal)
}

func (r *AuditReport) add(code, severity, claimID, format string, args ...any) {
	r.Issues = append(r.Issues, AuditIssue{
		Code:     code,
		Severity: severity,
		ClaimID:  claimID,
		Message:  fmt.Sprintf(format, args...),
	})
}

// AuditSession evaluates one session against a policy. It never mutates the session.
func AuditSession(sess *Session, policy AuditPolicy) AuditReport {
	report := AuditReport{}
	if sess == nil {
		report.add("no_session", AuditError, "", "session is required")
		return report
	}
	report.SessionID = sess.ID
	report.Topic = strings.TrimSpace(sess.Topic)
	report.Status = sess.Status
	report.Signature = VerifySession(sess)
	report.Approvals = VerifyApprovals(sess)

	if sess.Status != SessionCompleted {
		report.add("session_not_completed", AuditError, "",
			"session status is %q; only completed sessions can be audited", sess.Status)
	}

	var claims []ClaimVerdict
	if sess.Verdict != nil {
		claims = sess.Verdict.Claims
	}
	report.Claims = len(claims)

	if sess.Verdict == nil {
		report.add("no_verdict", AuditError, "", "session has no verdict")
	} else if strings.TrimSpace(sess.Verdict.Summary) == "" {
		report.add("empty_summary", AuditError, "", "verdict summary is empty")
	}

	for _, c := range claims {
		id := ClaimDisplayID(c, 0)
		if strings.TrimSpace(c.Claim) == "" {
			report.add("empty_claim", AuditError, id, "claim text is empty")
		}
		if _, ok := ParseClaimDecision(string(c.OperatorDecision)); ok {
			report.ClaimsSignedOff++
		}

		verifiedForClaim := 0
		for _, e := range c.Evidence {
			report.EvidenceTotal++
			if e.Truncated {
				report.EvidenceTruncated++
			}
			if strings.TrimSpace(e.Source) != "" {
				switch {
				case isHTTPURL(e.Source):
					url := strings.TrimSpace(e.Source)
					if policy.URLSourceChecks == nil {
						report.add("source_url_unverified", AuditWarning, id,
							"URL source is cited but not fetched: %s", url)
						break
					}
					report.URLSourcesChecked++
					if policy.URLSourceChecks[url] {
						report.URLSourcesVerified++
						break
					}
					detail := policy.URLSourceErrors[url]
					if detail == "" {
						detail = "quote not found on the page"
					}
					report.URLSourceErrors = append(report.URLSourceErrors, url+": "+detail)
					sev := AuditWarning
					if policy.RequireURLSources {
						sev = AuditError
					}
					report.add("source_url_mismatch", sev, id,
						"URL source did not support the quote (%s): %s", detail, url)
				case !e.SourceVerified:
					report.add("source_unverified", AuditError, id,
						"file source did not resolve to a single context file: %s", e.Source)
				}
			}
			if e.Verified {
				report.EvidenceVerified++
				verifiedForClaim++
				continue
			}
			report.EvidenceUnverified++
			report.add("evidence_unverified", AuditError, id,
				"quote attributed to %s did not match the transcript: %q", e.SeatLabel, truncateForAudit(e.Quote, 90))
		}
		if verifiedForClaim > 0 {
			report.ClaimsWithVerifiedEvidence++
		} else if policy.RequireEvidence {
			report.add("claim_without_evidence", AuditError, id,
				"claim has no verified supporting quote")
		}
	}

	report.RubricCriteria = len(sess.Criteria)
	if len(sess.Criteria) > 0 && sess.Verdict != nil {
		for _, crit := range sess.Criteria {
			if _, ok := CriterionScoreFor(sess.Verdict.Scores, crit.Name); ok {
				report.RubricScored++
				continue
			}
			report.add("rubric_missing_score", AuditError, "",
				"criterion %q has no score", crit.Name)
		}
	}

	if sess.Signature == nil {
		sev := AuditWarning
		if policy.RequireSignature {
			sev = AuditError
		}
		report.add("unsigned_session", sev, "", "session is not signed")
	} else if !report.Signature.Valid {
		report.add("invalid_signature", AuditError, "",
			"session signature is invalid: %s", report.Signature.Error)
	}

	if report.Approvals.Invalid > 0 {
		for _, msg := range report.Approvals.Errors {
			report.add("invalid_approval_signature", AuditError, "",
				"%s", msg)
		}
	}

	// Approval signatures are only meaningful if the operator key is known out
	// of band, or the same attacker who rewrites the JSON can mint a new key.
	operators := map[string]bool{}
	pinned := map[string]bool{}
	for _, c := range claims {
		for _, a := range c.Approvals {
			status := VerifyApproval(sess.ID, c, a)
			if !status.Present || !status.Valid {
				continue
			}
			operator := strings.TrimSpace(a.Operator)
			if operator == "" {
				operator = status.Fingerprint
			}
			operators[operator] = true
			pin, pinnedOperator := policy.OperatorPins[operator]
			if !pinnedOperator {
				if len(policy.OperatorPins) > 0 && !policy.AllowUnpinnedOperator {
					report.add("operator_unpinned", AuditWarning, "",
						"operator %q signed with %s, but has no pinned key", operator, status.Fingerprint)
				}
				continue
			}
			pinned[operator] = true
			if !strings.EqualFold(strings.TrimSpace(pin), status.Fingerprint) {
				report.add("operator_key_mismatch", AuditError, "",
					"operator %q signed with %s, expected %s", operator, status.Fingerprint, pin)
			}
		}
	}
	report.ApprovalOperators = len(operators)
	report.PinnedOperators = len(pinned)
	if policy.RequireDistinctOperators > 0 && len(operators) < policy.RequireDistinctOperators {
		report.add("not_enough_approvers", AuditError, "",
			"only %d distinct signed operator(s); need at least %d", len(operators), policy.RequireDistinctOperators)
	}
	if policy.RequireApprovals && report.Approvals.Signed < report.Approvals.Total {
		report.add("unsigned_approval", AuditError, "",
			"%d of %d approvals are unsigned", report.Approvals.Total-report.Approvals.Signed, report.Approvals.Total)
	}

	if policy.RequireSignOff {
		for _, c := range claims {
			if _, ok := ParseClaimDecision(string(c.OperatorDecision)); !ok {
				report.add("claim_not_signed_off", AuditError, ClaimDisplayID(c, 0),
					"claim has no operator decision")
			}
		}
	}

	if policy.MinEvidenceRatio > 0 && report.EvidenceTotal > 0 {
		if ratio := report.EvidenceRatio(); ratio+1e-9 < policy.MinEvidenceRatio {
			report.add("evidence_ratio_low", AuditError, "",
				"verified evidence ratio %.2f is below %.2f", ratio, policy.MinEvidenceRatio)
		}
	}

	report.OK = true
	for _, issue := range report.Issues {
		if issue.Severity == AuditError || (policy.Strict && issue.Severity == AuditWarning) {
			report.OK = false
			break
		}
	}
	sort.SliceStable(report.Issues, func(i, j int) bool {
		if report.Issues[i].Severity != report.Issues[j].Severity {
			return report.Issues[i].Severity == AuditError
		}
		return report.Issues[i].Code < report.Issues[j].Code
	})
	return report
}

func isHTTPURL(s string) bool {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

func truncateForAudit(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "…"
}

// FormatAuditMarkdown renders a human-readable audit summary.
func FormatAuditMarkdown(report AuditReport, lang string) string {
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	var b strings.Builder
	title := "审计报告"
	okLabel, failLabel := "通过", "不通过"
	if en {
		title, okLabel, failLabel = "Audit report", "PASS", "FAIL"
	}
	statusLabel := okLabel
	if !report.OK {
		statusLabel = failLabel
	}
	fmt.Fprintf(&b, "# %s: %s\n\n", title, statusLabel)
	fmt.Fprintf(&b, "- **session**: `%s`\n", report.SessionID)
	if report.Topic != "" {
		fmt.Fprintf(&b, "- **topic**: %s\n", report.Topic)
	}
	fmt.Fprintf(&b, "- **status**: %s\n", report.Status)
	if en {
		fmt.Fprintf(&b, "- claims: %d (%d signed off, %d with verified evidence)\n",
			report.Claims, report.ClaimsSignedOff, report.ClaimsWithVerifiedEvidence)
		fmt.Fprintf(&b, "- evidence: %d verified / %d total (%.0f%%)",
			report.EvidenceVerified, report.EvidenceTotal, report.EvidenceRatio()*100)
	} else {
		fmt.Fprintf(&b, "- 主张：%d（已签核 %d，有已验证证据 %d）\n",
			report.Claims, report.ClaimsSignedOff, report.ClaimsWithVerifiedEvidence)
		fmt.Fprintf(&b, "- 证据：已验证 %d / 共 %d（%.0f%%）",
			report.EvidenceVerified, report.EvidenceTotal, report.EvidenceRatio()*100)
	}
	if report.EvidenceTruncated > 0 {
		fmt.Fprintf(&b, " [%d truncated]", report.EvidenceTruncated)
	}
	b.WriteString("\n")
	if report.RubricCriteria > 0 {
		if en {
			fmt.Fprintf(&b, "- rubric: %d/%d scored\n", report.RubricScored, report.RubricCriteria)
		} else {
			fmt.Fprintf(&b, "- 评分标准：%d/%d 已评分\n", report.RubricScored, report.RubricCriteria)
		}
	}
	if report.Signature.Present {
		if en {
			fmt.Fprintf(&b, "- signature: %s\n", pick(report.Signature.Valid, "valid", "invalid"))
		} else {
			fmt.Fprintf(&b, "- 签名：%s\n", pick(report.Signature.Valid, "有效", "无效"))
		}
	}
	if report.Approvals.Total > 0 {
		fmt.Fprintf(&b, "- approvals: %d signed / %d total, %d invalid, %d operator(s) (%d pinned)\n",
			report.Approvals.Signed, report.Approvals.Total, report.Approvals.Invalid,
			report.ApprovalOperators, report.PinnedOperators)
	}
	if report.URLSourcesChecked > 0 {
		if en {
			fmt.Fprintf(&b, "- URL sources: %d/%d quotes found on the page\n",
				report.URLSourcesVerified, report.URLSourcesChecked)
		} else {
			fmt.Fprintf(&b, "- URL 来源：%d/%d 条引用在页面中找到\n",
				report.URLSourcesVerified, report.URLSourcesChecked)
		}
	}

	if len(report.Issues) == 0 {
		if en {
			b.WriteString("\nNo issues found.\n")
		} else {
			b.WriteString("\n未发现问题。\n")
		}
		return b.String()
	}
	if en {
		b.WriteString("\n## Issues\n\n")
	} else {
		b.WriteString("\n## 问题\n\n")
	}
	for _, issue := range report.Issues {
		label := issue.Code
		if issue.ClaimID != "" {
			label = issue.ClaimID + " " + label
		}
		fmt.Fprintf(&b, "- [%s] `%s` %s\n", issue.Severity, label, issue.Message)
	}
	return b.String()
}

func pick(cond bool, a, b string) string {
	if cond {
		return a
	}
	return b
}
