package debate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// baselineBatch builds a batch whose entries are stable and known by ID, so the
// diff assertions can name sessions directly instead of relying on ordering.
func baselineBatch() BatchReport {
	batch := AuditBatch([]*Session{
		cleanBaselineSession("base-good"),
		brokenBaselineSession("base-bad", true),
	}, AuditPolicy{RequireEvidence: true})
	return batch
}

func cleanBaselineSession(id string) *Session {
	sess := auditSessionFixture()
	sess.ID = id
	sess.CreatedAt = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	return sess
}

// brokenBaselineSession produces the same evidence_unverified/C1 error in every
// run, which is the case that must stay quiet once it is in the baseline.
func brokenBaselineSession(id string, broken bool) *Session {
	sess := auditSessionFixture()
	sess.ID = id
	sess.CreatedAt = time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)
	if broken {
		sess.Verdict.Claims[0].Evidence[0].Verified = false
	}
	return sess
}

func TestBuildBaselineRecordsCodes(t *testing.T) {
	base := BuildBaseline(baselineBatch())
	if base.Version == "" || base.CreatedAt.IsZero() {
		t.Fatalf("baseline metadata missing: %+v", base)
	}
	if len(base.Sessions) != 2 {
		t.Fatalf("sessions = %d", len(base.Sessions))
	}
	// An unsigned session is only a warning, so the entry is OK but still
	// records the code: the baseline remembers findings, not just verdicts.
	good, ok := base.Sessions["base-good"]
	if !ok || !good.OK {
		t.Fatalf("clean session baseline = %+v", good)
	}
	for _, code := range good.Codes {
		if code == "C1/evidence_unverified" {
			t.Fatalf("clean session recorded a failure code: %v", good.Codes)
		}
	}
	bad := base.Sessions["base-bad"]
	if bad.OK {
		t.Fatal("session with unverified evidence must not be recorded as OK")
	}
	// RequireEvidence also strips the claim's verified evidence, so both the
	// quote mismatch and the resulting empty evidence are recorded — sorted, so
	// two runs of an unchanged session produce the same baseline bytes.
	want := []string{"C1/claim_without_evidence", "C1/evidence_unverified", "unsigned_session"}
	if strings.Join(bad.Codes, ",") != strings.Join(want, ",") {
		t.Fatalf("bad codes = %v, want %v", bad.Codes, want)
	}
}

func TestDiffBatchCleanAgainstItsOwnBaseline(t *testing.T) {
	batch := baselineBatch()
	delta := DiffBatch(batch, BuildBaseline(batch))
	if len(delta.NewFailures) != 0 {
		t.Fatalf("re-running the same archive must not report new failures: %+v", delta.NewFailures)
	}
	if len(delta.NewSessions) != 0 {
		t.Fatalf("new sessions = %v", delta.NewSessions)
	}
	if len(delta.Fixed) != 0 {
		t.Fatalf("fixed = %v", delta.Fixed)
	}
	if len(delta.StillFailing) != 1 || delta.StillFailing[0] != "base-bad" {
		t.Fatalf("still failing = %v", delta.StillFailing)
	}
}

func TestDiffBatchReportsNewFailure(t *testing.T) {
	base := BuildBaseline(baselineBatch())
	// The clean session now has an unverified quote it never had before.
	batch := AuditBatch([]*Session{
		cleanBaselineSession("base-good"),
		brokenBaselineSession("base-bad", true),
	}, AuditPolicy{RequireEvidence: true})
	for i := range batch.Entries {
		if batch.Entries[i].SessionID == "base-good" {
			batch.Entries[i].OK = false
			batch.Entries[i].Report.OK = false
			batch.Entries[i].Report.Issues = append(batch.Entries[i].Report.Issues, AuditIssue{
				Code: "evidence_unverified", Severity: AuditError, ClaimID: "C2",
				Message: "quote did not match",
			})
		}
	}

	delta := DiffBatch(batch, base)
	if len(delta.NewFailures) != 1 || delta.NewFailures[0].SessionID != "base-good" {
		t.Fatalf("new failures = %+v", delta.NewFailures)
	}
	if codes := delta.NewCodes["base-good"]; len(codes) != 1 || codes[0] != "C2/evidence_unverified" {
		t.Fatalf("new codes = %v", codes)
	}
	// A known failure that is still failing is not a new failure.
	if len(delta.StillFailing) != 1 || delta.StillFailing[0] != "base-bad" {
		t.Fatalf("still failing = %v", delta.StillFailing)
	}
}

func TestDiffBatchReportsFixed(t *testing.T) {
	base := BuildBaseline(baselineBatch())
	batch := AuditBatch([]*Session{
		cleanBaselineSession("base-good"),
		brokenBaselineSession("base-bad", false),
	}, AuditPolicy{RequireEvidence: true})

	delta := DiffBatch(batch, base)
	if len(delta.NewFailures) != 0 {
		t.Fatalf("new failures = %+v", delta.NewFailures)
	}
	if len(delta.Fixed) != 1 || delta.Fixed[0] != "base-bad" {
		t.Fatalf("fixed = %v", delta.Fixed)
	}
	if len(delta.StillFailing) != 0 {
		t.Fatalf("still failing = %v", delta.StillFailing)
	}
}

func TestDiffBatchReportsNewSession(t *testing.T) {
	base := BuildBaseline(baselineBatch())
	batch := AuditBatch([]*Session{
		cleanBaselineSession("base-good"),
		brokenBaselineSession("base-bad", true),
		brokenBaselineSession("base-new", true),
	}, AuditPolicy{RequireEvidence: true})

	delta := DiffBatch(batch, base)
	if len(delta.NewSessions) != 1 || delta.NewSessions[0] != "base-new" {
		t.Fatalf("new sessions = %v", delta.NewSessions)
	}
	// The new session's issues were never in the baseline, so they are new
	// failures: work added after the snapshot must still trip the gate.
	if len(delta.NewFailures) != 1 || delta.NewFailures[0].SessionID != "base-new" {
		t.Fatalf("new failing session should be a new failure: %+v", delta.NewFailures)
	}
	// It has no prior entry, so it can be neither fixed nor still-failing.
	if len(delta.StillFailing) != 1 || delta.StillFailing[0] != "base-bad" {
		t.Fatalf("still failing = %v", delta.StillFailing)
	}
}

func TestDiffBatchIgnoresWarningsForFailures(t *testing.T) {
	sess := cleanBaselineSession("warn-only")
	base := BuildBaseline(AuditBatch([]*Session{sess}, AuditPolicy{}))
	batch := AuditBatch([]*Session{sess}, AuditPolicy{})
	for i := range batch.Entries {
		batch.Entries[i].Report.Issues = append(batch.Entries[i].Report.Issues, AuditIssue{
			Code: "operator_unpinned", Severity: AuditWarning, Message: "operator has no pinned key",
		})
	}
	delta := DiffBatch(batch, base)
	if len(delta.NewCodes["warn-only"]) != 1 {
		t.Fatalf("warning should surface as a new code: %+v", delta.NewCodes)
	}
	if len(delta.NewFailures) != 0 {
		t.Fatalf("warnings must not be new failures: %+v", delta.NewFailures)
	}
}

func TestBaselineSaveLoadRoundTrip(t *testing.T) {
	base := BuildBaseline(baselineBatch())
	path := filepath.Join(t.TempDir(), "baseline.json")
	if err := base.Save(path); err != nil {
		t.Fatalf("save: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o644 {
		t.Fatalf("perm = %o", perm)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "\n  \"version\"") {
		t.Fatalf("baseline should be 2-space indented JSON:\n%s", raw)
	}

	loaded, err := LoadBaseline(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if loaded.Version != base.Version || !loaded.CreatedAt.Equal(base.CreatedAt) {
		t.Fatalf("metadata round trip: %+v vs %+v", loaded, base)
	}
	if len(loaded.Sessions) != len(base.Sessions) {
		t.Fatalf("sessions = %d", len(loaded.Sessions))
	}
	for id, want := range base.Sessions {
		got, ok := loaded.Sessions[id]
		if !ok || got.OK != want.OK || strings.Join(got.Codes, ",") != strings.Join(want.Codes, ",") {
			t.Fatalf("session %s round trip: %+v vs %+v", id, got, want)
		}
	}
	// A reloaded baseline must still diff clean, i.e. nothing was lost on disk.
	if delta := DiffBatch(baselineBatch(), loaded); len(delta.NewFailures) != 0 {
		t.Fatalf("reloaded baseline reports new failures: %+v", delta.NewFailures)
	}
}

func TestLoadBaselineRejectsCorruptJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "baseline.json")
	if err := os.WriteFile(path, []byte(`{"version":"1","sessions":`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadBaseline(path); err == nil {
		t.Fatal("truncated baseline JSON should fail")
	}
	if _, err := LoadBaseline(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing baseline should fail")
	}
	if _, err := LoadBaseline(""); err == nil {
		t.Fatal("empty path should fail")
	}
	if err := (Baseline{}).Save(""); err == nil {
		t.Fatal("saving to an empty path should fail")
	}
}

func TestFormatDeltaMarkdown(t *testing.T) {
	base := BuildBaseline(baselineBatch())
	batch := AuditBatch([]*Session{
		cleanBaselineSession("base-good"),
		brokenBaselineSession("base-bad", true),
	}, AuditPolicy{RequireEvidence: true})
	for i := range batch.Entries {
		if batch.Entries[i].SessionID == "base-good" {
			batch.Entries[i].OK = false
			batch.Entries[i].Report.OK = false
			batch.Entries[i].Report.Issues = []AuditIssue{{
				Code: "source_unverified", Severity: AuditError, ClaimID: "C1",
				Message: "file source did not resolve",
			}}
		}
	}
	delta := DiffBatch(batch, base)

	en := FormatDeltaMarkdown(batch, delta, "en")
	for _, want := range []string{"## Baseline delta", "new failures: 1", "fixed: 0", "still failing: 1", "### New failures", "`C1/source_unverified`", "file source did not resolve"} {
		if !strings.Contains(en, want) {
			t.Fatalf("EN delta missing %q:\n%s", want, en)
		}
	}
	zh := FormatDeltaMarkdown(batch, delta, "zh")
	for _, want := range []string{"## 基线差分", "新增失败：1", "已修复：0", "仍失败：1", "### 新增失败"} {
		if !strings.Contains(zh, want) {
			t.Fatalf("ZH delta missing %q:\n%s", want, zh)
		}
	}

	clean := FormatDeltaMarkdown(batch, DiffBatch(batch, BuildBaseline(batch)), "en")
	if !strings.Contains(clean, "No new failures") {
		t.Fatalf("clean delta should say so:\n%s", clean)
	}
}
