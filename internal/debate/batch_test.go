package debate

import (
	"strings"
	"testing"
	"time"
)

func batchSessions() []*Session {
	good := auditSessionFixture()
	good.ID = "batch-good"
	good.CreatedAt = time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)

	bad := auditSessionFixture()
	bad.ID = "batch-bad"
	bad.Topic = "a topic with a | pipe"
	bad.CreatedAt = time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)
	bad.Verdict.Claims[0].Evidence[0].Verified = false

	failed := &Session{
		ID: "batch-failed", Status: SessionFailed, Topic: "failed run",
		CreatedAt: time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC),
	}
	return []*Session{good, bad, failed, nil}
}

func TestAuditBatchAggregates(t *testing.T) {
	batch := AuditBatch(batchSessions(), AuditPolicy{RequireEvidence: true})
	if batch.Sessions != 3 {
		t.Fatalf("sessions = %d", batch.Sessions)
	}
	if batch.Passed != 1 || batch.Failed != 2 {
		t.Fatalf("passed=%d failed=%d", batch.Passed, batch.Failed)
	}
	if batch.OK() {
		t.Fatal("batch with failures should not report OK")
	}
	if batch.Errors == 0 {
		t.Fatal("expected error count")
	}
	if batch.Entries[0].SessionID != "batch-failed" {
		t.Fatalf("entries should be newest first, got %s", batch.Entries[0].SessionID)
	}
	for _, e := range batch.Entries {
		if e.OK != (e.Errors == 0) && e.OK {
			t.Fatalf("entry %s marked OK with %d errors", e.SessionID, e.Errors)
		}
	}
}

func TestAuditBatchAllClean(t *testing.T) {
	sess := auditSessionFixture()
	sess.ID = "only"
	batch := AuditBatch([]*Session{sess}, AuditPolicy{RequireSignOff: true, RequireEvidence: true})
	if !batch.OK() || batch.Passed != 1 || batch.Failed != 0 {
		t.Fatalf("batch = %+v", batch)
	}
}

func TestFormatBatchMarkdown(t *testing.T) {
	batch := AuditBatch(batchSessions(), AuditPolicy{RequireEvidence: true})
	en := FormatBatchMarkdown(batch, "en")
	for _, want := range []string{"# Batch audit: FAIL", "sessions: 3", "| Session |", "## Failures", "a topic with a \\| pipe"} {
		if !strings.Contains(en, want) {
			t.Fatalf("EN batch missing %q:\n%s", want, en)
		}
	}
	zh := FormatBatchMarkdown(batch, "zh")
	for _, want := range []string{"# 批量审计: 不通过", "会话：3", "## 失败详情"} {
		if !strings.Contains(zh, want) {
			t.Fatalf("ZH batch missing %q:\n%s", want, zh)
		}
	}
}

func TestFormatBatchMarkdownAllPass(t *testing.T) {
	sess := auditSessionFixture()
	batch := AuditBatch([]*Session{sess}, AuditPolicy{})
	out := FormatBatchMarkdown(batch, "en")
	if !strings.Contains(out, "PASS") || !strings.Contains(out, "No failures") {
		t.Fatalf("clean batch:\n%s", out)
	}
	if strings.Contains(out, "## Failures") {
		t.Fatal("clean batch should not include a failures section")
	}
}

func TestEmptyBatchIsNotAPass(t *testing.T) {
	// Zero sessions means nothing was examined; calling it "PASS" is how a
	// mis-pointed data directory turns into a green check.
	batch := AuditBatch(nil, AuditPolicy{})
	if !batch.OK() {
		t.Fatal("an empty batch has no failures, so OK() stays true")
	}
	en := FormatBatchMarkdown(batch, "en")
	if strings.Contains(en, "PASS") {
		t.Fatalf("empty batch must not read as PASS:\n%s", en)
	}
	if !strings.Contains(en, "NOTHING AUDITED") {
		t.Fatalf("empty batch should say nothing was audited:\n%s", en)
	}
	zh := FormatBatchMarkdown(batch, "zh")
	if !strings.Contains(zh, "未审计任何会话") {
		t.Fatalf("zh empty batch missing notice:\n%s", zh)
	}
}
