package debate

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// BatchEntry is one session's result inside a batch audit.
type BatchEntry struct {
	SessionID string      `json:"session_id"`
	Topic     string      `json:"topic,omitempty"`
	Status    string      `json:"status"`
	CreatedAt time.Time   `json:"created_at,omitempty"`
	OK        bool        `json:"ok"`
	Errors    int         `json:"errors"`
	Warnings  int         `json:"warnings"`
	Report    AuditReport `json:"report"`
}

// BatchReport aggregates many session audits for a team-level view.
type BatchReport struct {
	GeneratedAt time.Time    `json:"generated_at"`
	Sessions    int          `json:"sessions"`
	Passed      int          `json:"passed"`
	Failed      int          `json:"failed"`
	Errors      int          `json:"errors"`
	Warnings    int          `json:"warnings"`
	Entries     []BatchEntry `json:"entries"`
}

// AuditBatch runs the same policy over many sessions, newest first.
func AuditBatch(sessions []*Session, policy AuditPolicy) BatchReport {
	report := BatchReport{GeneratedAt: time.Now().UTC()}
	for _, sess := range sessions {
		if sess == nil {
			continue
		}
		entry := BatchEntry{
			SessionID: sess.ID,
			Topic:     strings.TrimSpace(sess.Topic),
			Status:    sess.Status,
			CreatedAt: sess.CreatedAt,
		}
		entry.Report = AuditSession(sess, policy)
		entry.OK = entry.Report.OK
		for _, issue := range entry.Report.Issues {
			switch issue.Severity {
			case AuditError:
				entry.Errors++
			case AuditWarning:
				entry.Warnings++
			}
		}
		report.Sessions++
		report.Errors += entry.Errors
		report.Warnings += entry.Warnings
		if entry.OK {
			report.Passed++
		} else {
			report.Failed++
		}
		report.Entries = append(report.Entries, entry)
	}
	sort.SliceStable(report.Entries, func(i, j int) bool {
		return report.Entries[i].CreatedAt.After(report.Entries[j].CreatedAt)
	})
	return report
}

// OK reports whether every audited session passed.
func (b BatchReport) OK() bool { return b.Failed == 0 }

// FormatBatchMarkdown renders the batch as a scannable table plus per-session
// issue details for failures.
func FormatBatchMarkdown(batch BatchReport, lang string) string {
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	var out strings.Builder
	title, passLabel, failLabel := "批量审计", "通过", "不通过"
	if en {
		title, passLabel, failLabel = "Batch audit", "PASS", "FAIL"
	}
	verdict := passLabel
	if !batch.OK() {
		verdict = failLabel
	}
	// Zero sessions is neither a pass nor a failure: nothing was examined.
	if batch.Sessions == 0 {
		if en {
			verdict = "NOTHING AUDITED"
		} else {
			verdict = "未审计任何会话"
		}
	}
	fmt.Fprintf(&out, "# %s: %s\n\n", title, verdict)
	if en {
		fmt.Fprintf(&out, "- sessions: %d (%d passed, %d failed)\n", batch.Sessions, batch.Passed, batch.Failed)
		fmt.Fprintf(&out, "- issues: %d error(s), %d warning(s)\n\n", batch.Errors, batch.Warnings)
		out.WriteString("| Session | Status | Result | Errors | Warnings | Topic |\n")
		out.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	} else {
		fmt.Fprintf(&out, "- 会话：%d（%d 通过，%d 不通过）\n", batch.Sessions, batch.Passed, batch.Failed)
		fmt.Fprintf(&out, "- 问题：%d 个错误，%d 个警告\n\n", batch.Errors, batch.Warnings)
		out.WriteString("| 会话 | 状态 | 结果 | 错误 | 警告 | 主题 |\n")
		out.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	}

	failing := make([]BatchEntry, 0, batch.Failed)
	for _, e := range batch.Entries {
		result := passLabel
		if !e.OK {
			result = "**" + failLabel + "**"
			failing = append(failing, e)
		}
		topic := e.Topic
		if len([]rune(topic)) > 42 {
			topic = string([]rune(topic)[:42]) + "…"
		}
		fmt.Fprintf(&out, "| `%s` | %s | %s | %d | %d | %s |\n",
			e.SessionID, e.Status, result, e.Errors, e.Warnings, escapeTableCell(topic))
	}

	if len(failing) == 0 {
		if en {
			out.WriteString("\nNo failures.\n")
		} else {
			out.WriteString("\n没有失败项。\n")
		}
		return out.String()
	}
	if en {
		out.WriteString("\n## Failures\n\n")
	} else {
		out.WriteString("\n## 失败详情\n\n")
	}
	for _, e := range failing {
		fmt.Fprintf(&out, "### `%s`\n\n", e.SessionID)
		for _, issue := range e.Report.Issues {
			if issue.Severity != AuditError {
				continue
			}
			label := issue.Code
			if issue.ClaimID != "" {
				label = issue.ClaimID + " " + label
			}
			fmt.Fprintf(&out, "- `%s` %s\n", label, issue.Message)
		}
		out.WriteString("\n")
	}
	return out.String()
}

func escapeTableCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ")
}

// AuditBatchWithPolicy is AuditBatch with a per-session policy. Callers that
// attach per-session evidence (such as cached URL checks) need this; a single
// shared policy would apply one session's resolver to every other session.
func AuditBatchWithPolicy(sessions []*Session, policyFor func(*Session) AuditPolicy) BatchReport {
	report := BatchReport{GeneratedAt: time.Now().UTC()}
	for _, sess := range sessions {
		if sess == nil {
			continue
		}
		entry := BatchEntry{
			SessionID: sess.ID,
			Topic:     strings.TrimSpace(sess.Topic),
			Status:    sess.Status,
			CreatedAt: sess.CreatedAt,
		}
		entry.Report = AuditSession(sess, policyFor(sess))
		entry.OK = entry.Report.OK
		for _, issue := range entry.Report.Issues {
			switch issue.Severity {
			case AuditError:
				entry.Errors++
			case AuditWarning:
				entry.Warnings++
			}
		}
		report.Sessions++
		report.Errors += entry.Errors
		report.Warnings += entry.Warnings
		if entry.OK {
			report.Passed++
		} else {
			report.Failed++
		}
		report.Entries = append(report.Entries, entry)
	}
	sort.SliceStable(report.Entries, func(i, j int) bool {
		return report.Entries[i].CreatedAt.After(report.Entries[j].CreatedAt)
	})
	return report
}
