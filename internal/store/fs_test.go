package store

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/selector"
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
