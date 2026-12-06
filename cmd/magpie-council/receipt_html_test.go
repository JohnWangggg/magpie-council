package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
)

func receiptFixture() receiptView {
	return receiptView{
		Manifest: bundleManifest{
			Format:      bundleFormat,
			SessionID:   "20261206-1015-abcd",
			CreatedAt:   time.Date(2026, 12, 6, 10, 15, 0, 0, time.UTC),
			ToolVersion: "0.2.21-dev",
			Files: map[string]bundleFile{
				"session.json":  {SHA256: strings.Repeat("a", 64), Size: 1234},
				"adr.md":        {SHA256: strings.Repeat("b", 64), Size: 456},
				"transcript.md": {SHA256: strings.Repeat("c", 64), Size: 789},
			},
			SessionSignature: &debate.Signature{Algorithm: "ed25519"},
			Audit: debate.AuditReport{
				SessionID:        "20261206-1015-abcd",
				Topic:            "storage choice",
				Status:           debate.SessionCompleted,
				OK:               false,
				Claims:           2,
				EvidenceTotal:    3,
				EvidenceVerified: 2,
				Approvals:        debate.ApprovalSummary{Total: 2, Signed: 1, Invalid: 0},
				Signature:        debate.SignatureStatus{Present: true, Valid: true, Fingerprint: "SHA256:abc"},
				Issues: []debate.AuditIssue{
					{Code: "evidence_unverified", Severity: debate.AuditError, ClaimID: "C2", Message: "quote did not match"},
					{Code: "unsigned_session", Severity: debate.AuditWarning, Message: "session is not signed"},
				},
			},
		},
		Signature:              debate.SignatureStatus{Present: true, Valid: true, Fingerprint: "SHA256:abc"},
		ManifestSignatureValid: false,
		Language:               "zh",
	}
}

func TestRenderReceiptHTMLContainsTheFacts(t *testing.T) {
	out := renderReceiptHTML(receiptFixture())
	for _, want := range []string{
		"20261206-1015-abcd",
		"storage choice",
		"审计未通过",
		"2 条主张",
		"2/3 条引文已验证",
		"SHA256:abc",
		"evidence_unverified",
		"怎么修",
		"session.json",
		strings.Repeat("a", 64),
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("receipt missing %q", want)
		}
	}
}

func TestRenderReceiptHTMLEscapesUserText(t *testing.T) {
	view := receiptFixture()
	view.Manifest.Audit.Topic = `<script>alert(1)</script>`
	view.Manifest.Audit.Issues = []debate.AuditIssue{{
		Code: "evidence_unverified", Severity: debate.AuditError,
		Message: `quote "<img src=x onerror=alert(1)>"`,
	}}
	out := renderReceiptHTML(view)
	if strings.Contains(out, "<script>alert(1)</script>") {
		t.Fatal("topic was not escaped")
	}
	if strings.Contains(out, "<img src=x") {
		t.Fatal("issue message was not escaped")
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatal("expected escaped topic in output")
	}
}

func TestRenderReceiptHTMLHasNoExternalResources(t *testing.T) {
	out := renderReceiptHTML(receiptFixture())
	for _, forbidden := range []string{"http://", "https://", "<script", "@import", "<link "} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("receipt references external or executable content: %q", forbidden)
		}
	}
}

func TestRenderReceiptHTMLEnglish(t *testing.T) {
	view := receiptFixture()
	view.Language = "en"
	out := renderReceiptHTML(view)
	for _, want := range []string{"Verdict receipt", "Audit failed", "How to fix", "Trust state"} {
		if !strings.Contains(out, want) {
			t.Fatalf("english receipt missing %q", want)
		}
	}
	if strings.Contains(out, "审计未通过") {
		t.Fatal("english receipt leaked Chinese text")
	}
}

func TestInlineCodeEscapesBeforeFormatting(t *testing.T) {
	got := inlineCode("run `magpie-council sign <id>` now")
	if !strings.Contains(got, "<code>magpie-council sign &lt;id&gt;</code>") {
		t.Fatalf("inline code = %q", got)
	}
	if strings.Contains(got, "<id>") {
		t.Fatal("angle brackets were not escaped")
	}
}

func TestBundleVerifyRefusesHTMLForBadBundle(t *testing.T) {
	dataDir, out := bundleFixture(t)
	if err := runBundleCLI([]string{"--data-dir", dataDir, "--out", out, "bundle-1"}); err != nil {
		t.Fatal(err)
	}
	manifest, files, err := readBundle(out)
	if err != nil {
		t.Fatal(err)
	}
	files["adr.md"] = append(files["adr.md"], []byte("\ntampered\n")...)
	delete(files, "manifest.json")
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	broken := t.TempDir() + "/broken.zip"
	if err := writeBundle(broken, manifestJSON, files); err != nil {
		t.Fatal(err)
	}
	htmlPath := t.TempDir() + "/receipt.html"
	if err := runBundleVerifyCLI([]string{broken, "--html", htmlPath}); err == nil {
		t.Fatal("expected verification to fail")
	}
	if _, err := os.Stat(htmlPath); err == nil {
		t.Fatal("a failed verification must not leave a receipt that looks trustworthy")
	}
}
