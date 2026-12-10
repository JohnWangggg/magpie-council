package receipt

import (
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
)

func fixture() View {
	return View{
		SessionID:   "20261206-1015-abcd",
		Topic:       "storage choice",
		CreatedAt:   time.Date(2026, 12, 6, 10, 15, 0, 0, time.UTC),
		ToolVersion: "0.2.21",
		Audit: debate.AuditReport{
			SessionID:        "20261206-1015-abcd",
			Topic:            "storage choice",
			Status:           debate.SessionCompleted,
			OK:               false,
			Claims:           2,
			EvidenceTotal:    3,
			EvidenceVerified: 2,
			Issues: []debate.AuditIssue{
				{Code: "evidence_unverified", Severity: debate.AuditError, ClaimID: "C2", Message: "quote did not match"},
				{Code: "unsigned_session", Severity: debate.AuditWarning, Message: "session is not signed"},
			},
		},
		Signature:      debate.SignatureStatus{Present: true, Valid: true, Fingerprint: "SHA256:abc"},
		Approvals:      debate.ApprovalSummary{Total: 2, Signed: 1},
		Verified:       true,
		ManifestSigned: true,
		ManifestValid:  true,
		PolicyVersion:  "1",
		PolicyGates:    []string{"signature", "evidence"},
		Files: []File{
			{Name: "session.json", SHA256: strings.Repeat("a", 64), Size: 1234},
			{Name: "adr.md", SHA256: strings.Repeat("b", 64), Size: 456},
		},
		Language: "zh",
	}
}

func TestRenderContainsTheFacts(t *testing.T) {
	out := Render(fixture())
	for _, want := range []string{
		"20261206-1015-abcd", "storage choice", "审计未通过",
		"2 条主张", "2/3 条引文已验证", "SHA256:abc",
		"evidence_unverified", "怎么修", "session.json",
		strings.Repeat("a", 64), "signature, evidence",
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("receipt missing %q", want)
		}
	}
}

func TestRenderEscapesUserText(t *testing.T) {
	v := fixture()
	v.Topic = `<script>alert(1)</script>`
	v.Audit.Issues = []debate.AuditIssue{{
		Code: "evidence_unverified", Severity: debate.AuditError,
		Message: `quote "<img src=x onerror=alert(1)>"`,
	}}
	out := Render(v)
	if strings.Contains(out, "<script>alert(1)</script>") {
		t.Fatal("topic was not escaped")
	}
	if strings.Contains(out, "<img src=x") {
		t.Fatal("issue message was not escaped")
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatal("expected escaped topic")
	}
}

func TestRenderHasNoExternalResources(t *testing.T) {
	out := Render(fixture())
	for _, forbidden := range []string{"http://", "https://", "<script", "@import", "<link "} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("receipt references external or executable content: %q", forbidden)
		}
	}
}

func TestRenderEnglish(t *testing.T) {
	v := fixture()
	v.Language = "en"
	out := Render(v)
	for _, want := range []string{"Verdict receipt", "Audit failed", "How to fix", "Trust state"} {
		if !strings.Contains(out, want) {
			t.Fatalf("english receipt missing %q", want)
		}
	}
	if strings.Contains(out, "审计未通过") {
		t.Fatal("english receipt leaked Chinese")
	}
}

func TestProvenanceDistinguishesVerifiedFromLive(t *testing.T) {
	verified := Render(fixture())
	if !strings.Contains(verified, "已校验的证据包") {
		t.Fatal("verified receipt missing provenance")
	}

	live := fixture()
	live.Verified = false
	out := Render(live)
	if !strings.Contains(out, "未经过证据包哈希校验") {
		t.Fatal("live receipt must state it was not hash-verified")
	}
	if strings.Contains(out, "清单签名") {
		t.Fatal("live receipt should not claim a manifest signature")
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

func TestRenderSortedFiles(t *testing.T) {
	out := Render(fixture())
	if strings.Index(out, "adr.md") > strings.Index(out, "session.json") {
		t.Fatal("files should be sorted for a stable diff")
	}
}

func TestRunningSessionShowsInProgressNotFailure(t *testing.T) {
	// A debate that has not finished has no verdict to audit. Calling it a failed
	// audit would accuse work that is still running.
	v := fixture()
	v.Status = debate.SessionRunning
	v.Audit.OK = false
	v.Audit.Issues = []debate.AuditIssue{
		{Code: "session_not_completed", Severity: debate.AuditError},
		{Code: "no_verdict", Severity: debate.AuditError},
	}
	out := Render(v)
	if !strings.Contains(out, "辩论进行中") {
		t.Fatal("running session should show an in-progress banner")
	}
	if strings.Contains(out, "审计未通过") {
		t.Fatal("running session must not be reported as an audit failure")
	}
	if strings.Contains(out, "session_not_completed") {
		t.Fatal("running session should not list not-yet-relevant findings")
	}
	if strings.Contains(out, "怎么修") {
		t.Fatal("running session should not offer fixes for work in progress")
	}
}

func TestCompletedSessionStillShowsFailure(t *testing.T) {
	v := fixture()
	v.Status = debate.SessionCompleted
	out := Render(v)
	if !strings.Contains(out, "审计未通过") {
		t.Fatal("a completed failing session must still say it failed")
	}
}

func TestReceiptShowsCancelledBannerNotFailures(t *testing.T) {
	v := fixture()
	v.Status = debate.SessionCancelled
	v.Audit.Status = debate.SessionCancelled
	html := Render(v)

	if !strings.Contains(html, "辩论已取消") {
		t.Fatal("a cancelled debate should say so instead of looking like a failure")
	}
	// The audit issues of a cancelled run are "not completed / no verdict" noise.
	for _, code := range []string{"session_not_completed", "evidence_unverified"} {
		if strings.Contains(html, code) {
			t.Fatalf("cancelled receipt rendered %q", code)
		}
	}
}
