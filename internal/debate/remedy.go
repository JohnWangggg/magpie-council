package debate

import (
	"fmt"
	"sort"
	"strings"
)

// remedy is the actionable half of an audit finding. An issue code alone tells a
// reviewer that something is wrong; the remedy tells them which command or edit
// clears it, which is the difference between a gate people fix and a gate people
// learn to ignore.
type remedy struct {
	en string
	zh string
}

// remedies is keyed by AuditIssue.Code. A code with no entry is still reported;
// it simply has no canned advice, which the formatter says explicitly rather
// than inventing a fix.
var remedies = map[string]remedy{
	"no_session": {
		en: "Pass a session id, --session-file, or --all.",
		zh: "传入会话 ID、--session-file 或 --all。",
	},
	"session_not_completed": {
		en: "Only completed sessions can be audited. Wait for the run to finish, or resume it with `magpie-council run --follow-up <id>`.",
		zh: "只有已完成的会话能被审计。等运行结束，或用 `magpie-council run --follow-up <id>` 续跑。",
	},
	"no_verdict": {
		en: "The run produced no verdict (often a failed or budget-stopped debate). Re-run the debate, or exclude this session from the gate.",
		zh: "这次运行没有产出裁决（常见于失败或因预算中止的辩论）。重跑辩论，或把该会话排除出门禁。",
	},
	"empty_summary": {
		en: "The judge returned an empty summary. Re-run with a stronger judge model or a narrower topic.",
		zh: "裁判返回了空摘要。换更强的裁判模型或收窄议题后重跑。",
	},
	"empty_claim": {
		en: "A claim has no text. This usually means the judge output was truncated; re-run the session.",
		zh: "某条主张没有正文，通常是裁判输出被截断，重跑该会话。",
	},
	"evidence_unverified": {
		en: "The stored quote does not appear in the named seat's statement. Re-run the debate; if it persists, the judge is paraphrasing and the claim needs manual review.",
		zh: "存的引文在该席位发言里找不到。重跑辩论；若持续出现，说明裁判在改写原文，该主张需人工复核。",
	},
	"claim_without_evidence": {
		en: "The claim cites no verified quote. Add a supporting quote via a re-run, or record an operator note explaining why it stands without one.",
		zh: "该主张没有可核对的引文。重跑以补证据，或加一条人工备注说明为何无引文也成立。",
	},
	"evidence_ratio_low": {
		en: "Too many quotes failed verification. Re-run the debate with clearer context files so the judge can quote accurately.",
		zh: "引文核对失败比例过高。带上更清晰的 context 文件重跑，让裁判能准确引用。",
	},
	"rubric_missing_score": {
		en: "A declared criterion has no score. Re-run with the same `--criteria`, or drop the criterion if it no longer applies.",
		zh: "某个声明的评分项没有得分。用同样的 `--criteria` 重跑，或去掉已不适用的评分项。",
	},
	"unsigned_session": {
		en: "Sign after the final claim sign-off: `magpie-council sign <id> --key <key>`.",
		zh: "在最终人工签核之后签名：`magpie-council sign <id> --key <key>`。",
	},
	"invalid_signature": {
		en: "The session changed after signing. Re-sign it: `magpie-council sign <id> --key <key>`.",
		zh: "签名后会话被改过。重新签名：`magpie-council sign <id> --key <key>`。",
	},
	"signature_pin_mismatch": {
		en: "The session is signed by a different key than the pin expects. Verify the key out of band before trusting the session; do not just update the pin.",
		zh: "会话的签名密钥与 pin 不符。先带外核实密钥再决定是否信任，不要直接改 pin。",
	},
	"invalid_approval_signature": {
		en: "An approval's signature no longer matches its claim. The claim text or evidence changed after approval; re-approve with `magpie-council claims <id> --operator-key <key> --decide ...`.",
		zh: "某条审批的签名与主张不再匹配（审批后正文或证据被改过）。用 `magpie-council claims <id> --operator-key <key> --decide ...` 重新审批。",
	},
	"unsigned_approval": {
		en: "Some approvals have no operator signature. Record them with `--operator-key`, or drop `--require-signed-approvals` if unsigned notes are acceptable.",
		zh: "有审批记录没有操作人签名。用 `--operator-key` 重新记录，或在不要求签名时去掉 `--require-signed-approvals`。",
	},
	"operator_key_mismatch": {
		en: "An operator signed with a key that does not match their pin. Confirm the operator's key fingerprint before accepting the approval.",
		zh: "某操作人的签名密钥与其 pin 不符。先确认该操作人的密钥指纹，再决定是否接受这条审批。",
	},
	"operator_unpinned": {
		en: "An operator has no pinned fingerprint. Add them to `operator_pins` in the policy file.",
		zh: "某操作人没有 pin。把他加进策略文件的 `operator_pins`。",
	},
	"not_enough_approvers": {
		en: "Fewer distinct signed operators than the policy requires. Get another operator to record a signed decision.",
		zh: "签核人数少于策略要求。让另一位操作人补一条带签名的裁决。",
	},
	"claim_not_signed_off": {
		en: "A claim has no operator decision. Record one: `magpie-council claims <id> --decide <claim>=approve|revise|hold`.",
		zh: "某条主张还没有人工裁决。记录一条：`magpie-council claims <id> --decide <claim>=approve|revise|hold`。",
	},
	"override_missing_reason": {
		en: "Record why you overrode the judge's recommendation: `magpie-council claims <id> --decide <claim>=<decision> --note \"<reason>\"`, or fill in the claim note in the dashboard.",
		zh: "说明改判裁判建议的原因：运行 `magpie-council claims <id> --decide <claim>=<决定> --note \"<理由>\"`，或在看板该主张的备注框补填理由。",
	},
	"quorum_not_met": {
		en: "Too many seats were absent in the final round to reach quorum. Retry the absent seat(s) in the dashboard or re-run with healthy providers.",
		zh: "终轮缺席席位过多，未达到法定人数。请在看板重试缺席席位，或切换健康供应商后重跑。",
	},
	"source_unverified": {
		en: "A `file:line` citation does not resolve to exactly one context file. Check the path and line range, or add the file to `--context-files`.",
		zh: "`file:line` 来源无法唯一对应到 context 文件。检查路径与行号，或把该文件加进 `--context-files`。",
	},
	"source_url_unverified": {
		en: "A URL citation was not fetched. Run `magpie-council audit <id> --check-urls` (or `--require-url-sources`) to verify the quote is on the page.",
		zh: "URL 来源尚未抓取。运行 `magpie-council audit <id> --check-urls`（或加 `--require-url-sources`）确认引文出现在页面上。",
	},
	"source_url_mismatch": {
		en: "The page did not contain the quote, or could not be reached. Re-check the URL, or treat the claim as unsupported.",
		zh: "页面里没有这句引文，或页面无法访问。复核 URL，或把该主张视为缺乏证据。",
	},
}

// RemedyFor returns the actionable advice for an issue code.
func RemedyFor(code, lang string) string {
	r, ok := remedies[code]
	if !ok {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en") {
		return r.en
	}
	return r.zh
}

// RemedyEntry is one code plus its advice, for APIs that render their own UI.
type RemedyEntry struct {
	Code   string `json:"code"`
	Advice string `json:"advice"`
}

// RemedyList returns one entry per distinct error code, sorted, so a UI can
// render the same advice the CLI prints without duplicating the text.
func RemedyList(report AuditReport, lang string) []RemedyEntry {
	seen := map[string]bool{}
	var out []RemedyEntry
	for _, issue := range report.Issues {
		if issue.Severity != AuditError || seen[issue.Code] {
			continue
		}
		seen[issue.Code] = true
		advice := RemedyFor(issue.Code, lang)
		if advice == "" {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en") {
				advice = "No canned advice for this code; inspect the session JSON."
			} else {
				advice = "该错误码暂无固定建议，请检查会话 JSON。"
			}
		}
		out = append(out, RemedyEntry{Code: issue.Code, Advice: advice})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// FormatRemediation groups the distinct issue codes in a report and prints one
// remedy per code, so a failing run ends with "what to do next" instead of a
// wall of repeated findings.
func FormatRemediation(report AuditReport, lang string) string {
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	seen := map[string]bool{}
	var codes []string
	for _, issue := range report.Issues {
		if issue.Severity != AuditError || seen[issue.Code] {
			continue
		}
		seen[issue.Code] = true
		codes = append(codes, issue.Code)
	}
	if len(codes) == 0 {
		return ""
	}
	sort.Strings(codes)
	var b strings.Builder
	if en {
		b.WriteString("\n## How to fix\n\n")
	} else {
		b.WriteString("\n## 怎么修\n\n")
	}
	for _, code := range codes {
		advice := RemedyFor(code, lang)
		if advice == "" {
			if en {
				advice = "No canned advice for this code; inspect the session JSON."
			} else {
				advice = "该错误码暂无固定建议，请检查会话 JSON。"
			}
		}
		fmt.Fprintf(&b, "- `%s` — %s\n", code, advice)
	}
	return b.String()
}

// FormatBatchRemediation prints one remedy per distinct error code across a
// batch, so a 200-session scan does not repeat the same advice 200 times.
func FormatBatchRemediation(batch BatchReport, lang string) string {
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	seen := map[string]bool{}
	var codes []string
	for _, entry := range batch.Entries {
		for _, issue := range entry.Report.Issues {
			if issue.Severity != AuditError || seen[issue.Code] {
				continue
			}
			seen[issue.Code] = true
			codes = append(codes, issue.Code)
		}
	}
	if len(codes) == 0 {
		return ""
	}
	sort.Strings(codes)
	var b strings.Builder
	if en {
		b.WriteString("\n## How to fix\n\n")
	} else {
		b.WriteString("\n## 怎么修\n\n")
	}
	for _, code := range codes {
		advice := RemedyFor(code, lang)
		if advice == "" {
			if en {
				advice = "No canned advice for this code; inspect the failing sessions."
			} else {
				advice = "该错误码暂无固定建议，请检查失败会话。"
			}
		}
		fmt.Fprintf(&b, "- `%s` — %s\n", code, advice)
	}
	return b.String()
}
