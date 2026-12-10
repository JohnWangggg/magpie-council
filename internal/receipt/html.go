// Package receipt renders a verdict as a single self-contained HTML page.
//
// It is deliberately dependency-free: the page must open on a reviewer's machine
// with no network, no scripts, and no fonts to fetch. Both the CLI (from a
// verified bundle) and the dashboard (live from the store) render through this
// one template, so a receipt looks the same wherever it came from.
package receipt

import (
	"fmt"
	"html"
	"sort"
	"strings"
	"time"

	"magpie-council/internal/debate"
)

// File is one artifact listed in a receipt.
type File struct {
	Name   string
	SHA256 string
	Size   int
}

// View is everything the template needs. It is deliberately a flat projection:
// callers fill it from a bundle manifest or from a live session, and the page
// makes no claim beyond what the caller proved.
type View struct {
	SessionID   string
	Topic       string
	CreatedAt   time.Time
	ToolVersion string

	Audit     debate.AuditReport
	Signature debate.SignatureStatus
	Approvals debate.ApprovalSummary
	// Status is the session lifecycle state. A running debate has no verdict yet,
	// which is "not finished", not "audit failed" — the page must say so.
	Status string

	// Verified is true only when the data came from a bundle whose hashes and
	// signatures passed. A live dashboard receipt sets it false and the page says
	// so, so a rendered receipt can never masquerade as a checked artifact.
	Verified bool
	// ManifestSigned reports whether a bundle carried a manifest signature.
	ManifestSigned bool
	ManifestValid  bool

	PolicyVersion string
	PolicyGates   []string

	Files []File

	Language string
}

// Render produces the standalone HTML document.
func Render(v View) string {
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(v.Language)), "en")
	tr := func(zhText, enText string) string {
		if en {
			return enText
		}
		return zhText
	}

	var b strings.Builder
	b.WriteString("<!doctype html>\n<html lang=\"")
	b.WriteString(map[bool]string{true: "en", false: "zh-CN"}[en])
	b.WriteString("\">\n<head>\n<meta charset=\"utf-8\">\n")
	b.WriteString("<meta name=\"viewport\" content=\"width=device-width,initial-scale=1\">\n")
	b.WriteString("<title>")
	b.WriteString(html.EscapeString(tr("裁决收据 · ", "Verdict receipt · ") + v.SessionID))
	b.WriteString("</title>\n<style>\n")
	b.WriteString(css)
	b.WriteString("</style>\n</head>\n<body>\n<main>\n")

	b.WriteString("<header>\n<p class=\"eyebrow\">")
	b.WriteString(html.EscapeString(tr("裁决收据", "Verdict receipt")))
	b.WriteString("</p>\n<h1>")
	b.WriteString(html.EscapeString(topicOrID(v)))
	b.WriteString("</h1>\n<p class=\"meta\"><code>")
	b.WriteString(html.EscapeString(v.SessionID))
	b.WriteString("</code> · ")
	b.WriteString(html.EscapeString(v.CreatedAt.UTC().Format(time.RFC3339)))
	if v.ToolVersion != "" {
		b.WriteString(" · magpie-council ")
		b.WriteString(html.EscapeString(v.ToolVersion))
	}
	b.WriteString("</p>\n</header>\n")

	// Provenance banner: verified bundle vs. live view. This distinction is the
	// difference between "someone checked this" and "this is what the app shows".
	b.WriteString("<p class=\"provenance ")
	if v.Verified {
		b.WriteString("verified\">")
		b.WriteString(html.EscapeString(tr(
			"来源：已校验的证据包（哈希与签名均已验证）",
			"Source: verified bundle (hashes and signatures checked)",
		)))
	} else {
		b.WriteString("live\">")
		b.WriteString(html.EscapeString(tr(
			"来源：本地实时生成，未经过证据包哈希校验",
			"Source: generated live from the local store; not hash-verified as a bundle",
		)))
	}
	b.WriteString("</p>\n")

	// A running session has no verdict to audit. Rendering it as a failure would
	// accuse an in-progress debate of failing a gate it has not reached.
	if v.Status == debate.SessionRunning || v.Status == debate.SessionCancelled {
		b.WriteString("<section class=\"verdict pending\">\n<strong>")
		if v.Status == debate.SessionCancelled {
			b.WriteString(html.EscapeString(tr("辩论已取消", "Debate cancelled")))
		} else {
			b.WriteString(html.EscapeString(tr("辩论进行中", "Debate in progress")))
		}
		b.WriteString("</strong>\n<p>")
		if v.Status == debate.SessionCancelled {
			b.WriteString(html.EscapeString(tr(
				"这场辩论被操作人取消，没有可审计的裁决。",
				"This debate was cancelled by the operator, so there is no verdict to audit.",
			)))
		} else {
			b.WriteString(html.EscapeString(tr(
				"这场辩论还没结束，暂时没有可审计的裁决。",
				"This debate has not finished yet, so there is no verdict to audit.",
			)))
		}
		b.WriteString("</p>\n</section>\n")
	} else {
		ok := v.Audit.OK
		b.WriteString("<section class=\"verdict ")
		if ok {
			b.WriteString("pass")
		} else {
			b.WriteString("fail")
		}
		b.WriteString("\">\n<strong>")
		if ok {
			b.WriteString(html.EscapeString(tr("审计通过", "Audit passed")))
		} else {
			b.WriteString(html.EscapeString(tr("审计未通过", "Audit failed")))
		}
		b.WriteString("</strong>\n<p>")
		b.WriteString(html.EscapeString(summary(v.Audit, en)))
		b.WriteString("</p>\n</section>\n")
	}

	b.WriteString("<section>\n<h2>")
	b.WriteString(html.EscapeString(tr("信任状态", "Trust state")))
	b.WriteString("</h2>\n<dl class=\"grid\">\n")
	writeRow(&b, tr("会话签名", "Session signature"), sigLabel(v.Signature))
	writeRow(&b, tr("签名密钥指纹", "Signer fingerprint"), orDash(v.Signature.Fingerprint))
	writeRow(&b, tr("审批记录", "Approvals"), approvalsLabel(v.Approvals))
	if v.Verified {
		writeRow(&b, tr("清单签名", "Manifest signature"), manifestLabel(v))
	}
	b.WriteString("</dl>\n</section>\n")

	if len(v.Audit.Issues) > 0 && v.Status != debate.SessionRunning && v.Status != debate.SessionCancelled {
		b.WriteString("<section>\n<h2>")
		b.WriteString(html.EscapeString(tr("发现的问题", "Findings")))
		b.WriteString("</h2>\n<ul class=\"issues\">\n")
		for _, issue := range v.Audit.Issues {
			cls := "warn"
			if issue.Severity == debate.AuditError {
				cls = "error"
			}
			b.WriteString("<li class=\"")
			b.WriteString(cls)
			b.WriteString("\"><code>")
			b.WriteString(html.EscapeString(issue.Code))
			b.WriteString("</code>")
			if issue.ClaimID != "" {
				b.WriteString(" <span class=\"claim\">")
				b.WriteString(html.EscapeString(issue.ClaimID))
				b.WriteString("</span>")
			}
			b.WriteString("<br>")
			b.WriteString(html.EscapeString(issue.Message))
			b.WriteString("</li>\n")
		}
		b.WriteString("</ul>\n</section>\n")
	}

	if remedies := debate.RemedyList(v.Audit, v.Language); len(remedies) > 0 && v.Status != debate.SessionRunning && v.Status != debate.SessionCancelled {
		b.WriteString("<section>\n<h2>")
		b.WriteString(html.EscapeString(tr("怎么修", "How to fix")))
		b.WriteString("</h2>\n<ul class=\"issues\">\n")
		for _, r := range remedies {
			b.WriteString("<li><code>")
			b.WriteString(html.EscapeString(r.Code))
			b.WriteString("</code><br>")
			b.WriteString(inlineCode(r.Advice))
			b.WriteString("</li>\n")
		}
		b.WriteString("</ul>\n</section>\n")
	}

	if len(v.PolicyGates) > 0 || v.PolicyVersion != "" {
		b.WriteString("<section>\n<h2>")
		b.WriteString(html.EscapeString(tr("审计策略", "Audit policy")))
		b.WriteString("</h2>\n<dl class=\"grid\">\n")
		if v.PolicyVersion != "" {
			writeRow(&b, tr("版本", "Version"), v.PolicyVersion)
		}
		writeRow(&b, tr("启用的门禁", "Enabled gates"), strings.Join(v.PolicyGates, ", "))
		b.WriteString("</dl>\n</section>\n")
	}

	if len(v.Files) > 0 {
		b.WriteString("<section>\n<h2>")
		b.WriteString(html.EscapeString(tr("包内文件", "Files in this bundle")))
		b.WriteString("</h2>\n<table>\n<thead><tr><th>")
		b.WriteString(html.EscapeString(tr("文件", "File")))
		b.WriteString("</th><th>")
		b.WriteString(html.EscapeString(tr("大小", "Size")))
		b.WriteString("</th><th>SHA-256</th></tr></thead>\n<tbody>\n")
		files := append([]File(nil), v.Files...)
		sort.Slice(files, func(i, j int) bool { return files[i].Name < files[j].Name })
		for _, f := range files {
			b.WriteString("<tr><td><code>")
			b.WriteString(html.EscapeString(f.Name))
			b.WriteString("</code></td><td>")
			b.WriteString(html.EscapeString(fmt.Sprintf("%d B", f.Size)))
			b.WriteString("</td><td class=\"hash\"><code>")
			b.WriteString(html.EscapeString(f.SHA256))
			b.WriteString("</code></td></tr>\n")
		}
		b.WriteString("</tbody>\n</table>\n</section>\n")
	}

	b.WriteString("<footer>\n<p>")
	if v.Verified {
		b.WriteString(html.EscapeString(tr(
			"本页由 magpie-council bundle verify 从已校验的证据包生成；页面不加载任何外部资源。",
			"Generated by magpie-council bundle verify from a verified bundle; this page loads no external resources.",
		)))
	} else {
		b.WriteString(html.EscapeString(tr(
			"本页由看板从本地会话生成；如需可校验的收据，请用 magpie-council bundle verify --html 生成。",
			"Generated by the dashboard from the local session; for a verifiable receipt use magpie-council bundle verify --html.",
		)))
	}
	b.WriteString("</p>\n</footer>\n</main>\n</body>\n</html>\n")
	return b.String()
}

func writeRow(b *strings.Builder, label, value string) {
	b.WriteString("<dt>")
	b.WriteString(html.EscapeString(label))
	b.WriteString("</dt><dd>")
	b.WriteString(html.EscapeString(value))
	b.WriteString("</dd>\n")
}

// inlineCode escapes first, then turns `backticks` into <code>, so advice that
// quotes a command renders as a command without opening an injection hole.
func inlineCode(text string) string {
	escaped := html.EscapeString(text)
	var b strings.Builder
	open := false
	for _, part := range strings.Split(escaped, "`") {
		if open {
			b.WriteString("<code>")
			b.WriteString(part)
			b.WriteString("</code>")
		} else {
			b.WriteString(part)
		}
		open = !open
	}
	return b.String()
}

func topicOrID(v View) string {
	if t := strings.TrimSpace(v.Topic); t != "" {
		return t
	}
	if t := strings.TrimSpace(v.Audit.Topic); t != "" {
		return t
	}
	return v.SessionID
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func sigLabel(s debate.SignatureStatus) string {
	if !s.Present {
		return "—"
	}
	if s.Valid {
		return "valid"
	}
	return "INVALID"
}

func approvalsLabel(a debate.ApprovalSummary) string {
	if a.Total == 0 {
		return "—"
	}
	return fmt.Sprintf("%d/%d signed · %d invalid", a.Signed, a.Total, a.Invalid)
}

func manifestLabel(v View) string {
	if !v.ManifestSigned {
		return "—"
	}
	if v.ManifestValid {
		return "valid"
	}
	return "INVALID"
}

func summary(a debate.AuditReport, en bool) string {
	errs, warns := 0, 0
	for _, issue := range a.Issues {
		switch issue.Severity {
		case debate.AuditError:
			errs++
		case debate.AuditWarning:
			warns++
		}
	}
	if en {
		return fmt.Sprintf("%d claim(s), %d/%d quotes verified, %d error(s), %d warning(s)",
			a.Claims, a.EvidenceVerified, a.EvidenceTotal, errs, warns)
	}
	return fmt.Sprintf("%d 条主张，%d/%d 条引文已验证，%d 个错误，%d 个警告",
		a.Claims, a.EvidenceVerified, a.EvidenceTotal, errs, warns)
}

// css is plain on purpose: system fonts, light/dark via prefers-color-scheme,
// and no @import, so the file renders identically on an offline machine.
const css = `:root{color-scheme:light dark;
--bg:#ffffff;--fg:#14161c;--muted:#5b6472;--line:#dfe3ea;--card:#f7f8fb;
--ok:#0f7b4f;--okbg:#e8f6ef;--warn:#8a5a00;--warnbg:#fdf3e0;--err:#a32121;--errbg:#fdeaea;}
@media (prefers-color-scheme:dark){:root{--bg:#0d1017;--fg:#e9edf6;--muted:#9aa4b8;--line:#242a36;
--card:#141926;--ok:#4ade80;--okbg:#0f2a1e;--warn:#fbbf24;--warnbg:#2c2413;--err:#f87171;--errbg:#2c1616;}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);
font:15px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,"PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif}
main{max-width:860px;margin:0 auto;padding:32px 20px 64px}
header{margin-bottom:12px}
.eyebrow{margin:0 0 4px;font-size:11px;letter-spacing:.12em;text-transform:uppercase;color:var(--muted)}
h1{margin:0 0 8px;font-size:24px;line-height:1.3}
h2{margin:0 0 10px;font-size:14px;letter-spacing:.04em;text-transform:uppercase;color:var(--muted)}
.meta{margin:0;color:var(--muted);font-size:12.5px}
code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:12px}
.provenance{margin:0 0 16px;font-size:11.5px;color:var(--muted)}
.provenance.verified{color:var(--ok)}
.provenance.live{color:var(--warn)}
.verdict{border:1px solid var(--line);border-left-width:4px;border-radius:10px;padding:12px 14px;margin:0 0 22px;background:var(--card)}
.verdict.pass{border-left-color:var(--ok);background:var(--okbg)}
.verdict.fail{border-left-color:var(--err);background:var(--errbg)}
.verdict.pending{border-left-color:var(--warn);background:var(--warnbg)}
.verdict strong{display:block;font-size:15px;margin-bottom:2px}
.verdict p{margin:0;color:var(--muted);font-size:13px}
section{margin:0 0 24px}
dl.grid{display:grid;grid-template-columns:max-content 1fr;gap:6px 16px;margin:0}
dl.grid dt{color:var(--muted);font-size:13px}
dl.grid dd{margin:0;font-size:13.5px;word-break:break-word}
ul.issues{list-style:none;margin:0;padding:0}
ul.issues li{border:1px solid var(--line);border-radius:8px;padding:9px 11px;margin:0 0 8px;background:var(--card);font-size:13px}
ul.issues li.error{border-left:3px solid var(--err)}
ul.issues li.warn{border-left:3px solid var(--warn)}
ul.issues .claim{color:var(--muted);font-size:12px}
table{width:100%;border-collapse:collapse;font-size:12.5px}
th,td{text-align:left;padding:7px 8px;border-bottom:1px solid var(--line);vertical-align:top}
th{color:var(--muted);font-weight:600;font-size:11px;letter-spacing:.05em;text-transform:uppercase}
td.hash code{word-break:break-all;color:var(--muted)}
footer{margin-top:32px;padding-top:14px;border-top:1px solid var(--line);color:var(--muted);font-size:11.5px}
@media print{body{background:#fff;color:#000}.provenance.live{color:#8a5a00}}
`
