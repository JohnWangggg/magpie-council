package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/store"
)

func doctorFixture(t *testing.T) (string, *store.FSStore) {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id, status string) *debate.Session {
		return &debate.Session{ID: id, Status: status, Topic: id, Provider: "auto", Mode: "fast", MaxRounds: 1}
	}
	for _, sess := range []*debate.Session{
		mk("d-completed", debate.SessionCompleted),
		mk("d-failed", debate.SessionFailed),
		mk("d-cancelled", debate.SessionCancelled),
		mk("d-running", debate.SessionRunning),
	} {
		if _, err := st.Save(sess); err != nil {
			t.Fatal(err)
		}
	}
	// An orphan a crashed run would leave, and one entry in the trash.
	orphan := filepath.Join(dir, "20261201-000000-deadbeef")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatal(err)
	}
	if err := st.Delete("d-failed"); err != nil {
		t.Fatal(err)
	}
	return dir, st
}

func TestDoctorCountsSessionsOrphansAndTrash(t *testing.T) {
	dir, st := doctorFixture(t)
	report, err := collectDoctor(dir, "127.0.0.1:1") // nothing listens there
	if err != nil {
		t.Fatal(err)
	}
	if report.Sessions[debate.SessionCompleted] != 1 || report.Sessions[debate.SessionCancelled] != 1 ||
		report.Sessions[debate.SessionRunning] != 1 {
		t.Fatalf("session counts = %+v", report.Sessions)
	}
	if report.Sessions[debate.SessionFailed] != 0 {
		t.Fatal("a deleted session should not be counted")
	}
	if report.Orphans != 1 {
		t.Fatalf("orphans = %d, want 1", report.Orphans)
	}
	if report.Trash != 1 {
		t.Fatalf("trash = %d, want 1", report.Trash)
	}
	if report.Daemon.Error == "" {
		t.Fatal("a closed port should be reported as an error, not as a healthy daemon")
	}
	if !containsWarning(report.Warnings, "prune --orphans") {
		t.Fatalf("orphan warning missing: %+v", report.Warnings)
	}
	if report.Token.Mode != "" && report.Token.Mode != "0600" {
		t.Fatalf("token mode check should only warn on a real file, got %q", report.Token.Mode)
	}
	_ = st
}

func TestDoctorSeparatesInterruptedRunsFromHeldLocksAndOrphanDirs(t *testing.T) {
	dir, st := doctorFixture(t)
	now := time.Now()
	for id, updated := range map[string]time.Time{
		"d-running": now, "interrupted": now.Add(-time.Minute),
		"locked": now.Add(-time.Minute), "unknown-age": {},
	} {
		if _, err := st.SaveCheckpoint(&debate.Session{ID: id, Status: debate.SessionRunning, UpdatedAt: updated}); err != nil {
			t.Fatal(err)
		}
	}
	unlock, err := st.TryLockSession("locked")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	path := filepath.Join(dir, "interrupted", "session.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	report, err := collectDoctor(dir, "127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Sessions     map[string]int `json:"sessions"`
		Interrupted  int            `json:"interrupted"`
		RunnerActive int            `json:"runner_active"`
		Orphans      int            `json:"orphans"`
		Warnings     []string       `json:"warnings"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got.Sessions[debate.SessionRunning] != 4 || got.Interrupted != 1 || got.RunnerActive != 1 || got.Orphans != 1 {
		t.Fatalf("unexpected counts: %s", data)
	}
	if !containsWarning(got.Warnings, "session --list") || !containsWarning(got.Warnings, "prune --orphans` (preview only") {
		t.Fatalf("missing read-only next steps: %v", got.Warnings)
	}
	after, err := os.ReadFile(path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("doctor modified the interrupted snapshot: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "interrupted", ".run.lock")); !os.IsNotExist(err) {
		t.Fatalf("doctor should not create a lock file: %v", err)
	}
}

func TestDoctorIdentifiesForeignService(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"service":"someone-else"}`))
	}))
	defer srv.Close()
	addr := strings.TrimPrefix(srv.URL, "http://")

	report, err := collectDoctor(t.TempDir(), addr)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(report.Daemon.Error, "someone-else") {
		t.Fatalf("foreign service not identified: %+v", report.Daemon)
	}
}

func TestDoctorJSONShape(t *testing.T) {
	dir, _ := doctorFixture(t)
	report, err := collectDoctor(dir, "127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var round map[string]any
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"version", "data_dir", "sessions", "runner_active", "interrupted", "orphans", "trash", "token", "config"} {
		if _, ok := round[key]; !ok {
			t.Fatalf("report missing %q: %s", key, data)
		}
	}
}

func containsWarning(warnings []string, needle string) bool {
	for _, w := range warnings {
		if strings.Contains(w, needle) {
			return true
		}
	}
	return false
}

func TestDoctorDoesNotCreateTheStore(t *testing.T) {
	// doctor is advertised as read-only; NewFSStore creates its directory, so this
	// check is what keeps "run doctor" from leaving a new empty archive behind.
	dir := filepath.Join(t.TempDir(), "does-not-exist")
	report, err := collectDoctor(dir, "127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err == nil {
		t.Fatal("doctor created the sessions directory")
	}
	if report.DataDir == "" {
		t.Fatal("doctor should still report the path it looked at")
	}
	found := false
	for _, w := range report.Warnings {
		if strings.Contains(w, "no sessions directory") {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a warning about the missing directory: %+v", report.Warnings)
	}
}
