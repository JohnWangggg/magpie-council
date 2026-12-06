package store

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/selector"
	"magpie-council/internal/sourcecheck"
)

func TestFSStoreSaveLoadTranscriptAndSecurity(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatalf("NewFSStore: %v", err)
	}

	now := time.Date(2026, 12, 2, 16, 0, 0, 0, time.UTC)
	sess := &debate.Session{
		ID:        "20261202-160000-abcd1234",
		Status:    debate.SessionCompleted,
		Topic:     "测试持久化与恢复",
		Provider:  "auto",
		Mode:      selector.ModeFast,
		MaxRounds: 3,
		Seats: []selector.SeatConfig{
			{Label: "Participant A", Persona: "Architect", PersonaTitle: "架构视角", ModelID: "deepseek/deepseek-chat", Temperature: 0.3},
		},
		Judge: selector.JudgeConfig{ModelID: "deepseek/deepseek-chat"},
		Rounds: []debate.RoundRecord{
			{
				Number:      1,
				Phase:       debate.PhaseBlindOpening,
				ActiveCount: 1,
				Statements: []debate.Statement{
					{
						SeatLabel:    "Participant A",
						PersonaTitle: "架构视角",
						ModelID:      "deepseek/deepseek-chat",
						Round:        1,
						CorePosition: "本地文件落盘足够稳健",
						KeyRisks:     []string{"并发写入竞争"},
						Assumptions:  []string{"单机本地运行"},
					},
				},
			},
		},
		Verdict: &debate.Verdict{
			JudgeModel:      "deepseek/deepseek-chat",
			Summary:         "使用原子写文件落盘。",
			Consensus:       []string{"原子 rename 避免半写"},
			Recommendations: []string{"按 session_id 分目录"},
			StopReason:      "early_stop_converged",
		},
		CreatedAt:   now,
		UpdatedAt:   now,
		CompletedAt: &now,
	}

	mdPath, err := st.Save(sess)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if _, err := os.Stat(mdPath); err != nil {
		t.Fatalf("transcript file missing: %v", err)
	}

	loaded, err := st.Load(sess.ID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.Topic != sess.Topic || loaded.Verdict == nil || loaded.Verdict.Summary != sess.Verdict.Summary {
		t.Fatalf("loaded session mismatch: %+v", loaded)
	}

	md, err := st.ReadTranscript(sess.ID)
	if err != nil {
		t.Fatalf("ReadTranscript: %v", err)
	}
	if !strings.Contains(md, "本地文件落盘足够稳健") || !strings.Contains(md, "使用原子写文件落盘") {
		t.Errorf("transcript missing expected content:\n%s", md)
	}

	htmlReport, err := st.ReadReportHTML(sess.ID)
	if err != nil {
		t.Fatalf("ReadReportHTML: %v", err)
	}
	if !strings.Contains(htmlReport, "<!doctype html>") || !strings.Contains(htmlReport, "使用原子写文件落盘") {
		t.Errorf("HTML report missing expected content")
	}

	listed, err := st.List(10)
	if err != nil || len(listed) != 1 {
		t.Fatalf("List got len=%d err=%v, want 1", len(listed), err)
	}

	// Reject path traversal session IDs.
	if _, err := st.Load("../etc/passwd"); err == nil {
		t.Fatalf("expected error on path traversal session_id")
	}
}

func TestFSStoreSessionLockAndCheckpoint(t *testing.T) {
	st, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	const sid = "20261203-090000-lock1234"
	if st.IsSessionLocked(sid) {
		t.Fatalf("expected unlocked before acquisition")
	}

	unlock, err := st.TryLockSession(sid)
	if err != nil {
		t.Fatalf("TryLockSession: %v", err)
	}
	if !st.IsSessionLocked(sid) {
		t.Fatalf("expected IsSessionLocked=true while lock held")
	}
	if _, dupErr := st.TryLockSession(sid); !errors.Is(dupErr, ErrSessionLocked) {
		t.Fatalf("expected ErrSessionLocked on concurrent acquisition, got: %v", dupErr)
	}

	// SaveCheckpoint writes session.json without generating report.html.
	sess := &debate.Session{ID: sid, Status: debate.SessionRunning, Topic: "checkpoint test"}
	if _, err := st.SaveCheckpoint(sess); err != nil {
		t.Fatalf("SaveCheckpoint: %v", err)
	}
	loaded, err := st.Load(sid)
	if err != nil || loaded.Topic != "checkpoint test" {
		t.Fatalf("Load after SaveCheckpoint: sess=%+v err=%v", loaded, err)
	}

	unlock()
	if st.IsSessionLocked(sid) {
		t.Fatalf("expected IsSessionLocked=false after unlock")
	}

	// Verify FSStore.List() stat cache isolates callers from cached pointers and refreshes on modification.
	list1, err := st.List(10)
	if err != nil || len(list1) != 1 || list1[0].Topic != "checkpoint test" {
		t.Fatalf("List #1 unexpected: %+v err=%v", list1, err)
	}
	list1[0].Topic = "caller-mutated"
	list1Again, err := st.List(10)
	if err != nil || len(list1Again) != 1 || list1Again[0].Topic != "checkpoint test" {
		t.Fatalf("List cache leaked mutable pointer to caller: %+v err=%v", list1Again, err)
	}
	sess.Topic = "updated checkpoint topic"
	if _, err := st.SaveCheckpoint(sess); err != nil {
		t.Fatal(err)
	}
	list2, err := st.List(10)
	if err != nil || len(list2) != 1 || list2[0].Topic != "updated checkpoint topic" {
		t.Fatalf("List #2 did not invalidate stat cache: %+v err=%v", list2, err)
	}
}

func TestFSStoreSetClaimDecision(t *testing.T) {
	st, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID:        "claims-session",
		Status:    debate.SessionCompleted,
		Topic:     "claim decisions",
		Provider:  "auto",
		Mode:      selector.ModeFast,
		MaxRounds: 1,
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "A1", Claim: "keep the cache", Decision: debate.ClaimHold},
			{Claim: "ship the migration", Decision: debate.ClaimHold},
		}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}

	notePtr := func(v string) *string { return &v }
	updated, err := st.SetClaimDecision(sess.ID, "C2", debate.ClaimApprove, notePtr("  verified \n by hand  "))
	if err != nil {
		t.Fatalf("SetClaimDecision: %v", err)
	}
	if got := updated.Verdict.Claims[1].OperatorDecision; got != debate.ClaimApprove {
		t.Fatalf("operator decision = %q, want approve", got)
	}
	if got := updated.Verdict.Claims[1].OperatorNote; got != "verified by hand" {
		t.Fatalf("operator note = %q, want normalized note", got)
	}
	if updated.Verdict.Claims[1].OperatorDecidedAt == nil {
		t.Fatal("operator decided_at was not recorded")
	}
	if got := updated.Verdict.Claims[1].Decision; got != debate.ClaimHold {
		t.Fatalf("judge decision was overwritten: %q", got)
	}

	reloaded, err := st.Load(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got := reloaded.Verdict.Claims[1].OperatorDecision; got != debate.ClaimApprove {
		t.Fatalf("reloaded operator decision = %q, want approve", got)
	}
	if reloaded.UpdatedAt.IsZero() {
		t.Fatal("session UpdatedAt was not refreshed")
	}

	// The transcript is re-rendered on save and must carry the operator decision.
	md, err := st.ReadTranscript(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"裁决证据台账",
		"**C2 · 采纳（人工）**",
		"人工备注：verified by hand",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("transcript missing %q:\n%s", want, md)
		}
	}

	// Explicit IDs resolve before positional aliases, even when case differs.
	revised, err := st.SetClaimDecision(sess.ID, "a1", debate.ClaimRevise, nil)
	if err != nil {
		t.Fatalf("case-insensitive ID lookup: %v", err)
	}
	if got := revised.Verdict.Claims[0].OperatorNote; got != "" {
		t.Fatalf("nil note changed an empty note: %q", got)
	}
	if _, err := st.SetClaimDecision(sess.ID, "C9", debate.ClaimApprove, nil); !errors.Is(err, ErrClaimNotFound) {
		t.Fatalf("unknown claim error = %v, want ErrClaimNotFound", err)
	}
	if _, err := st.SetClaimDecision(sess.ID, "A1", "maybe", nil); err == nil || !strings.Contains(err.Error(), "invalid claim decision") {
		t.Fatalf("invalid decision error = %v", err)
	}

	cleared, err := st.SetClaimDecision(sess.ID, "A1", "", nil)
	if err != nil {
		t.Fatalf("clear decision: %v", err)
	}
	if got := cleared.Verdict.Claims[0].OperatorDecision; got != "" {
		t.Fatalf("cleared operator decision = %q, want empty", got)
	}
	if cleared.Verdict.Claims[0].OperatorDecidedAt != nil {
		t.Fatal("cleared operator decided_at should be nil")
	}
	if cleared.Verdict.Claims[0].OperatorNoteAt != nil {
		t.Fatal("cleared operator note_at should be nil")
	}
}

func TestFSStoreSetClaimNotePreservesDecision(t *testing.T) {
	st, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	decided := time.Now().UTC().Add(-time.Hour)
	sess := &debate.Session{
		ID:        "claim-note-session",
		Status:    debate.SessionCompleted,
		Topic:     "claim notes",
		Provider:  "auto",
		Mode:      selector.ModeFast,
		MaxRounds: 1,
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "A1", Claim: "keep the cache", Decision: debate.ClaimHold,
				OperatorDecision: debate.ClaimApprove, OperatorNote: "old note",
				OperatorDecidedAt: &decided},
		}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}

	note := "  reviewed   by security  "
	updated, err := st.SetClaimNote(sess.ID, "A1", &note)
	if err != nil {
		t.Fatalf("SetClaimNote: %v", err)
	}
	claim := updated.Verdict.Claims[0]
	if claim.OperatorDecision != debate.ClaimApprove {
		t.Fatalf("note-only update changed decision: %q", claim.OperatorDecision)
	}
	if claim.OperatorNote != "reviewed by security" {
		t.Fatalf("note = %q, want normalized", claim.OperatorNote)
	}
	if claim.OperatorNoteAt == nil {
		t.Fatal("operator note_at was not recorded")
	}
	if claim.OperatorDecidedAt == nil || !claim.OperatorDecidedAt.Equal(decided) {
		t.Fatalf("note-only update changed decided_at: %v", claim.OperatorDecidedAt)
	}

	empty := "   "
	afterEmpty, err := st.SetClaimNote(sess.ID, "A1", &empty)
	if err != nil {
		t.Fatalf("clear note with whitespace: %v", err)
	}
	if afterEmpty.Verdict.Claims[0].OperatorNote != "" || afterEmpty.Verdict.Claims[0].OperatorNoteAt != nil {
		t.Fatalf("whitespace note not cleared: %+v", afterEmpty.Verdict.Claims[0])
	}
	cleared, err := st.SetClaimNote(sess.ID, "A1", nil)
	if err != nil {
		t.Fatalf("clear note: %v", err)
	}
	claim = cleared.Verdict.Claims[0]
	if claim.OperatorNote != "" || claim.OperatorNoteAt != nil {
		t.Fatalf("cleared note = %q at %v", claim.OperatorNote, claim.OperatorNoteAt)
	}
	if claim.OperatorDecision != debate.ClaimApprove {
		t.Fatalf("clearing note changed decision: %q", claim.OperatorDecision)
	}

	tooLong := strings.Repeat("x", 301)
	if _, err := st.SetClaimNote(sess.ID, "A1", &tooLong); err == nil || !strings.Contains(err.Error(), "300") {
		t.Fatalf("long note error = %v, want length error", err)
	}
}

func TestFSStoreClaimApprovalHistory(t *testing.T) {
	st, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID:        "approval-history",
		Status:    debate.SessionCompleted,
		Topic:     "approval history",
		Provider:  "auto",
		Mode:      selector.ModeFast,
		MaxRounds: 1,
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "sign it", Decision: debate.ClaimHold},
		}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}

	note := "looks right"
	updated, err := st.SetClaimDecision(sess.ID, "C1", debate.ClaimApprove, &note,
		ClaimActionMeta{Operator: "alice", Source: "cli"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err = st.SetClaimNote(sess.ID, "C1", &note,
		ClaimActionMeta{Operator: "bob", Source: "dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	updated, err = st.SetClaimDecision(sess.ID, "C1", "", nil,
		ClaimActionMeta{Operator: "carol", Source: "cli"})
	if err != nil {
		t.Fatal(err)
	}

	history := updated.Verdict.Claims[0].Approvals
	if len(history) != 3 {
		t.Fatalf("history len = %d, want 3: %+v", len(history), history)
	}
	want := []struct {
		operator, action, source, note string
		decision                       debate.ClaimDecision
	}{
		{"alice", "decide", "cli", "looks right", debate.ClaimApprove},
		{"bob", "note", "dashboard", "looks right", debate.ClaimApprove},
		{"carol", "clear", "cli", "", ""},
	}
	for i, w := range want {
		got := history[i]
		if got.Operator != w.operator || got.Action != w.action || got.Source != w.source || got.Note != w.note || got.Decision != w.decision {
			t.Fatalf("history[%d] = %+v, want %+v", i, got, w)
		}
		if got.At.IsZero() {
			t.Fatalf("history[%d].At is zero", i)
		}
	}
	if updated.Verdict.Claims[0].OperatorDecision != "" || updated.Verdict.Claims[0].OperatorNote != "" {
		t.Fatalf("latest fields not cleared: %+v", updated.Verdict.Claims[0])
	}
}

func TestFSStoreSignedApproval(t *testing.T) {
	st, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{
		ID:        "signed-approval",
		Status:    debate.SessionCompleted,
		Topic:     "signed approval",
		Provider:  "auto",
		Mode:      selector.ModeFast,
		MaxRounds: 1,
		Verdict: &debate.Verdict{Claims: []debate.ClaimVerdict{
			{ID: "C1", Claim: "sign each approval", Decision: debate.ClaimHold},
		}},
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	updated, err := st.SetClaimDecision(sess.ID, "C1", debate.ClaimApprove, nil,
		ClaimActionMeta{Operator: "alice", Source: "cli", SigningKey: key})
	if err != nil {
		t.Fatal(err)
	}
	claim := updated.Verdict.Claims[0]
	if len(claim.Approvals) != 1 {
		t.Fatalf("approvals = %+v", claim.Approvals)
	}
	if claim.Approvals[0].Signature == "" || claim.Approvals[0].PublicKey == "" {
		t.Fatalf("approval not signed: %+v", claim.Approvals[0])
	}
	status := debate.VerifyApproval(sess.ID, claim, claim.Approvals[0])
	if !status.Valid {
		t.Fatalf("stored approval invalid: %+v", status)
	}

	// Without a key the approval is still recorded, just unsigned.
	plain := "plain note"
	unsigned, err := st.SetClaimNote(sess.ID, "C1", &plain,
		ClaimActionMeta{Operator: "bob", Source: "dashboard"})
	if err != nil {
		t.Fatal(err)
	}
	last := unsigned.Verdict.Claims[0].Approvals
	if len(last) != 2 || last[1].Signature != "" {
		t.Fatalf("unsigned approval = %+v", last)
	}
	summary := debate.VerifyApprovals(unsigned)
	if summary.Total != 2 || summary.Signed != 1 || summary.Valid != 1 {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestFSStoreSourceCheckCache(t *testing.T) {
	st, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{ID: "url-cache", Status: debate.SessionCompleted, Topic: "url", Provider: "auto", Mode: "fast", MaxRounds: 1}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	empty, err := st.ReadSourceChecks("url-cache")
	if err != nil {
		t.Fatalf("empty read: %v", err)
	}
	if empty.Version != sourcecheck.CacheVersion || len(empty.Checks) != 0 {
		t.Fatalf("empty cache = %+v", empty)
	}
	cache := sourcecheck.Cache{Checks: []sourcecheck.SourceCheck{
		{URL: "https://example.com/a", Status: sourcecheck.StatusVerified},
	}}
	if err := st.WriteSourceChecks("url-cache", cache); err != nil {
		t.Fatal(err)
	}
	got, err := st.ReadSourceChecks("url-cache")
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != sourcecheck.CacheVersion || len(got.Checks) != 1 || got.Checks[0].URL != "https://example.com/a" {
		t.Fatalf("cache = %+v", got)
	}
	if err := st.WriteSourceChecks("../escape", cache); err == nil {
		t.Fatal("invalid session id should be rejected")
	}
}

func TestDeleteMovesToTrashAndRestores(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{ID: "trash-me", Status: debate.SessionCompleted, Topic: "t", Provider: "auto", Mode: "fast", MaxRounds: 1}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete("trash-me"); err != nil {
		t.Fatal(err)
	}
	// Gone from the active store...
	if _, err := st.Load("trash-me"); err == nil {
		t.Fatal("session should be gone from the active store")
	}
	// ...but recoverable, which is the whole point: a mistaken "clear completed"
	// must not destroy a decision record.
	entries, err := st.ListTrash()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].SessionID != "trash-me" {
		t.Fatalf("trash = %+v", entries)
	}
	if _, err := st.RestoreTrash(entries[0].Entry); err != nil {
		t.Fatal(err)
	}
	if got, err := st.Load("trash-me"); err != nil || got.ID != "trash-me" {
		t.Fatalf("restore failed: %v", err)
	}
	if left, _ := st.ListTrash(); len(left) != 0 {
		t.Fatalf("trash should be empty after restore: %+v", left)
	}
}

func TestRestoreRefusesToOverwrite(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{ID: "dup", Status: debate.SessionCompleted, Topic: "t", Provider: "auto", Mode: "fast", MaxRounds: 1}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete("dup"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	entries, _ := st.ListTrash()
	if _, err := st.RestoreTrash(entries[0].Entry); err == nil {
		t.Fatal("restoring over an existing session should be refused")
	}
}

func TestPurgeAndTrashValidation(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{ID: "purge-me", Status: debate.SessionCompleted, Topic: "t", Provider: "auto", Mode: "fast", MaxRounds: 1}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete("purge-me"); err != nil {
		t.Fatal(err)
	}
	entries, _ := st.ListTrash()
	if err := st.Purge(entries[0].Entry); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.ListTrash(); len(left) != 0 {
		t.Fatalf("purge left entries: %+v", left)
	}
	for _, bad := range []string{"../escape", "a/b", "", ".."} {
		if err := st.Purge(bad); err == nil {
			t.Fatalf("Purge(%q) should be rejected", bad)
		}
		if _, err := st.RestoreTrash(bad); err == nil {
			t.Fatalf("RestoreTrash(%q) should be rejected", bad)
		}
	}
}

func TestDeleteRefusesRunningSession(t *testing.T) {
	st, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	sess := &debate.Session{ID: "live-del", Status: debate.SessionRunning, Topic: "t", Provider: "auto", Mode: "fast", MaxRounds: 1}
	if _, err := st.Save(sess); err != nil {
		t.Fatal(err)
	}
	unlock, err := st.TryLockSession("live-del")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	// Moving a live session's directory out from under the runner loses the run.
	if err := st.Delete("live-del"); err == nil {
		t.Fatal("deleting a locked (running) session should be refused")
	}
	if _, err := st.Load("live-del"); err != nil {
		t.Fatal("running session should still be present")
	}
}
