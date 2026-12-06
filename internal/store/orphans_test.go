package store

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"magpie-council/internal/debate"
)

func orphanFixture(t *testing.T) (*FSStore, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// A real session must never be mistaken for an orphan.
	if _, err := st.Save(&debate.Session{
		ID: "real", Status: debate.SessionCompleted, Topic: "real",
		Provider: "auto", Mode: "fast", MaxRounds: 1,
	}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"orphan-old", "orphan-new"} {
		if err := os.MkdirAll(filepath.Join(dir, id), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "orphan-old", runLockFile), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	for _, id := range []string{"orphan-old", "orphan-new"} {
		if err := os.Chtimes(filepath.Join(dir, id), old, old); err != nil {
			t.Fatal(err)
		}
	}
	return st, dir
}

func TestListOrphans(t *testing.T) {
	st, dir := orphanFixture(t)
	entries, err := st.ListOrphans(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("orphans = %+v", entries)
	}
	for _, e := range entries {
		if e.ID == "real" {
			t.Fatal("a real session was reported as an orphan")
		}
	}

	// A younger directory is still being written, so it is not an orphan yet.
	fresh := filepath.Join(dir, "orphan-fresh")
	if err := os.MkdirAll(fresh, 0o755); err != nil {
		t.Fatal(err)
	}
	entries, err = st.ListOrphans(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("fresh directory should be excluded: %+v", entries)
	}
}

func TestRemoveOrphanRefusesRealSessions(t *testing.T) {
	st, dir := orphanFixture(t)
	if err := st.RemoveOrphan("real", time.Hour); err == nil {
		t.Fatal("refusing to delete a real session is mandatory")
	}
	if _, err := os.Stat(filepath.Join(dir, "real", sessionJSONFile)); err != nil {
		t.Fatal("real session was damaged")
	}
}

func TestRemoveOrphanRefusesHeldLock(t *testing.T) {
	st, dir := orphanFixture(t)
	// Hold the lock the way a live run would.
	unlock, err := st.TryLockSession("orphan-old")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	if err := st.RemoveOrphan("orphan-old", time.Hour); err == nil {
		t.Fatal("removing a directory whose lock is held would kill a live run")
	}
	if _, err := os.Stat(filepath.Join(dir, "orphan-old")); err != nil {
		t.Fatal("held orphan was deleted")
	}
	entries, err := st.ListOrphans(time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.ID == "orphan-old" {
			t.Fatal("a locked directory should not be listed as an orphan")
		}
	}
}

func TestRemoveOrphanSucceeds(t *testing.T) {
	st, dir := orphanFixture(t)
	if err := st.RemoveOrphan("orphan-new", time.Hour); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "orphan-new")); err == nil {
		t.Fatal("orphan should be gone")
	}
}

func TestRemoveOrphanRejectsBadIDs(t *testing.T) {
	st, _ := orphanFixture(t)
	for _, bad := range []string{"", "..", "../escape", "a/b"} {
		if err := st.RemoveOrphan(bad, time.Hour); err == nil {
			t.Fatalf("RemoveOrphan(%q) should be rejected", bad)
		}
	}
	if err := st.RemoveOrphan(trashDirName, time.Hour); err == nil {
		t.Fatal("refusing to remove .trash")
	}
}

func TestRemoveOrphanRechecksAge(t *testing.T) {
	st, dir := orphanFixture(t)
	// A directory created after the scan must not be swept away.
	fresh := filepath.Join(dir, "orphan-fresh")
	if err := os.MkdirAll(fresh, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := st.RemoveOrphan("orphan-fresh", time.Hour); err == nil {
		t.Fatal("a younger-than-floor directory should be refused at removal time too")
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Fatal("fresh directory was removed")
	}
}
