package main

import (
	"fmt"
	"html"
	"os"
	"sort"
	"strings"
	"time"

	"magpie-council/internal/debate"
)

// receiptView is the verified data an HTML receipt renders. It is built only
// from a bundle that already passed hash and signature checks, so the page can
// state "verified" without the reader having to trust the page itself.
type receiptView struct {
	Manifest bundleManifest
	// Signature is the session-signature verification that verify already ran.
	Signature debate.SignatureStatus
	// ManifestSignatureValid is set only when the bundle's own manifest carried a
	// valid signature; a receipt never claims more than verify proved.
	ManifestSignatureValid bool
	// Problems is empty when the bundle verified; a receipt is only rendered for
	// a verified bundle, so this exists to show warnings that did not fail it.
	Problems []string
	Language string
}

// renderReceiptHTML produces a single self-contained page: no scripts, no
// external styles or fonts, so it can be attached to a ticket, a release, or an
// email and still render the same way offline.
func renderReceiptHTML(view receiptView) string {
	lang := strings.ToLower(strings.TrimSpace(view.Language))
	en := strings.HasPrefix(lang, "en")
	m := view.Manifest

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
	b.WriteString(html.EscapeString(tr("裁决收据 · ", "Verdict receipt · ") + m.SessionID))
	b.WriteString("</title>\n<style>\n")
	b.WriteString(receiptCSS)
	b.WriteString("</style>\n</head>\n<body>\n<main>\n")

	// Header
	b.WriteString("<header>\n")
	b.WriteString("<p class=\"eyebrow\">")
	b.WriteString(html.EscapeString(tr("裁决收据", "Verdict receipt")))
	b.WriteString("</p>\n<h1>")
	b.WriteString(html.EscapeString(topicOrID(m)))
	b.WriteString("</h1>\n<p class=\"meta\"><code>")
	b.WriteString(html.EscapeString(m.SessionID))
	b.WriteString("</code> · ")
	b.WriteString(html.EscapeString(m.CreatedAt.UTC().Format(time.RFC3339)))
	b.WriteString(" · magpie-council ")
	b.WriteString(html.EscapeString(m.ToolVersion))
	b.WriteString("</p>\n</header>\n")

	// Verdict banner
	ok := m.Audit.OK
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
	b.WriteString(html.EscapeString(receiptSummary(m, en)))
	b.WriteString("</p>\n</section>\n")

	// Trust row
	b.WriteString("<section>\n<h2>")
	b.WriteString(html.EscapeString(tr("信任状态", "Trust state")))
	b.WriteString("</h2>\n<dl class=\"grid\">\n")
	writeRow(&b, tr("会话签名", "Session signature"), receiptSignature(view))
	writeRow(&b, tr("签名密钥指纹", "Signer fingerprint"), orDash(view.Signature.Fingerprint))
	writeRow(&b, tr("审批记录", "Approvals"), receiptApprovals(m))
	writeRow(&b, tr("清单签名", "Manifest signature"), receiptManifestSignature(view))
	b.WriteString("</dl>\n</section>\n")

	// Issues
	if len(m.Audit.Issues) > 0 {
		b.WriteString("<section>\n<h2>")
		b.WriteString(html.EscapeString(tr("发现的问题", "Findings")))
		b.WriteString("</h2>\n<ul class=\"issues\">\n")
		for _, issue := range m.Audit.Issues {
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

	// Remedies for errors
	if remedies := debate.RemedyList(m.Audit, view.Language); len(remedies) > 0 {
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

	// Policy
	if m.Policy != nil {
		b.WriteString("<section>\n<h2>")
		b.WriteString(html.EscapeString(tr("审计策略", "Audit policy")))
		b.WriteString("</h2>\n<dl class=\"grid\">\n")
		writeRow(&b, tr("版本", "Version"), policyVersion)
		var gates []string
		for _, g := range policyGateLabels(*m.Policy) {
			gates = append(gates, g)
		}
		writeRow(&b, tr("启用的门禁", "Enabled gates"), strings.Join(gates, ", "))
		b.WriteString("</dl>\n</section>\n")
	}

	// Files
	b.WriteString("<section>\n<h2>")
	b.WriteString(html.EscapeString(tr("包内文件", "Files in this bundle")))
	b.WriteString("</h2>\n<table>\n<thead><tr><th>")
	b.WriteString(html.EscapeString(tr("文件", "File")))
	b.WriteString("</th><th>")
	b.WriteString(html.EscapeString(tr("大小", "Size")))
	b.WriteString("</th><th>SHA-256</th></tr></thead>\n<tbody>\n")
	names := make([]string, 0, len(m.Files))
	for name := range m.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		f := m.Files[name]
		b.WriteString("<tr><td><code>")
		b.WriteString(html.EscapeString(name))
		b.WriteString("</code></td><td>")
		b.WriteString(html.EscapeString(fmt.Sprintf("%d B", f.Size)))
		b.WriteString("</td><td class=\"hash\"><code>")
		b.WriteString(html.EscapeString(f.SHA256))
		b.WriteString("</code></td></tr>\n")
	}
	b.WriteString("</tbody>\n</table>\n</section>\n")

	if len(view.Problems) > 0 {
		b.WriteString("<section>\n<h2>")
		b.WriteString(html.EscapeString(tr("校验备注", "Verification notes")))
		b.WriteString("</h2>\n<ul class=\"issues\">\n")
		for _, p := range view.Problems {
			b.WriteString("<li class=\"warn\">")
			b.WriteString(html.EscapeString(p))
			b.WriteString("</li>\n")
		}
		b.WriteString("</ul>\n</section>\n")
	}

	b.WriteString("<footer>\n<p>")
	b.WriteString(html.EscapeString(tr(
		"本页由 magpie-council bundle verify 从已校验的证据包生成；页面不加载任何外部资源。",
		"Generated by magpie-council bundle verify from a verified bundle; this page loads no external resources.",
	)))
	b.WriteString("</p>\n</footer>\n</main>\n</body>\n</html>\n")
	return b.String()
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

func writeRow(b *strings.Builder, label, value string) {
	b.WriteString("<dt>")
	b.WriteString(html.EscapeString(label))
	b.WriteString("</dt><dd>")
	b.WriteString(html.EscapeString(value))
	b.WriteString("</dd>\n")
}

func topicOrID(m bundleManifest) string {
	if t := strings.TrimSpace(m.Audit.Topic); t != "" {
		return t
	}
	return m.SessionID
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func receiptSignature(view receiptView) string {
	if !view.Signature.Present {
		return "—"
	}
	if view.Signature.Valid {
		return "valid"
	}
	return "INVALID"
}

func receiptApprovals(m bundleManifest) string {
	a := m.Audit.Approvals
	if a.Total == 0 {
		return "—"
	}
	return fmt.Sprintf("%d/%d signed · %d invalid", a.Signed, a.Total, a.Invalid)
}

func receiptManifestSignature(view receiptView) string {
	if view.Manifest.BundleSignature == nil {
		return "—"
	}
	if view.ManifestSignatureValid {
		return "valid"
	}
	return "INVALID"
}

func receiptSummary(m bundleManifest, en bool) string {
	a := m.Audit
	if en {
		return fmt.Sprintf("%d claim(s), %d/%d quotes verified, %d error(s), %d warning(s)",
			a.Claims, a.EvidenceVerified, a.EvidenceTotal, countIssues(a, debate.AuditError), countIssues(a, debate.AuditWarning))
	}
	return fmt.Sprintf("%d 条主张，%d/%d 条引文已验证，%d 个错误，%d 个警告",
		a.Claims, a.EvidenceVerified, a.EvidenceTotal, countIssues(a, debate.AuditError), countIssues(a, debate.AuditWarning))
}

func countIssues(r debate.AuditReport, severity string) int {
	n := 0
	for _, issue := range r.Issues {
		if issue.Severity == severity {
			n++
		}
	}
	return n
}

func writeReceiptHTML(path string, view receiptView) error {
	return os.WriteFile(path, []byte(renderReceiptHTML(view)), 0o644)
}

// receiptCSS is deliberately plain: system fonts, no @import, light/dark via
// prefers-color-scheme, so the file works on an air-gapped reviewer's machine.
const receiptCSS = `:root{color-scheme:light dark;
--bg:#ffffff;--fg:#14161c;--muted:#5b6472;--line:#dfe3ea;--card:#f7f8fb;
--ok:#0f7b4f;--okbg:#e8f6ef;--warn:#8a5a00;--warnbg:#fdf3e0;--err:#a32121;--errbg:#fdeaea;}
@media (prefers-color-scheme:dark){:root{--bg:#0d1017;--fg:#e9edf6;--muted:#9aa4b8;--line:#242a36;
--card:#141926;--ok:#4ade80;--okbg:#0f2a1e;--warn:#fbbf24;--warnbg:#2c2413;--err:#f87171;--errbg:#2c1616;}}
*{box-sizing:border-box}
body{margin:0;background:var(--bg);color:var(--fg);
font:15px/1.6 -apple-system,BlinkMacSystemFont,"Segoe UI",Roboto,"Helvetica Neue",Arial,"PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif}
main{max-width:860px;margin:0 auto;padding:32px 20px 64px}
header{margin-bottom:20px}
.eyebrow{margin:0 0 4px;font-size:11px;letter-spacing:.12em;text-transform:uppercase;color:var(--muted)}
h1{margin:0 0 8px;font-size:24px;line-height:1.3}
h2{margin:0 0 10px;font-size:14px;letter-spacing:.04em;text-transform:uppercase;color:var(--muted)}
.meta{margin:0;color:var(--muted);font-size:12.5px}
code{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:12px}
.verdict{border:1px solid var(--line);border-left-width:4px;border-radius:10px;padding:12px 14px;margin:0 0 22px;background:var(--card)}
.verdict.pass{border-left-color:var(--ok);background:var(--okbg)}
.verdict.fail{border-left-color:var(--err);background:var(--errbg)}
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
`
