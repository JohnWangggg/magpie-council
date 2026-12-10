package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/store"
)

func pruneFixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(id, status string, age time.Duration) *debate.Session {
		return &debate.Session{
			ID: id, Status: status, Topic: id, Provider: "auto", Mode: "fast", MaxRounds: 1,
			CreatedAt: time.Now().UTC().Add(-age),
		}
	}
	for _, s := range []*debate.Session{
		mk("p-completed", debate.SessionCompleted, time.Hour),
		mk("p-failed", debate.SessionFailed, 48*time.Hour),
		mk("p-running", debate.SessionRunning, time.Minute),
		mk("p-cancelled", debate.SessionCancelled, 48*time.Hour),
	} {
		if _, err := st.Save(s); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestPruneRequiresStatus(t *testing.T) {
	dir := pruneFixture(t)
	// No status means no deletion: the command must not guess.
	if err := runPruneCLI([]string{"--data-dir", dir}); err == nil {
		t.Fatal("prune without --status should be refused")
	}
	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "nonsense"}); err == nil {
		t.Fatal("unknown status should be refused")
	}
}

func TestPruneRefusesRunningByDefault(t *testing.T) {
	dir := pruneFixture(t)
	err := runPruneCLI([]string{"--data-dir", dir, "--status", "running"})
	if err == nil {
		t.Fatal("pruning running sessions should require --include-running")
	}
}

func TestPrunePreviewsThenForces(t *testing.T) {
	dir := pruneFixture(t)
	// Preview must not delete anything.
	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "failed"}); err != nil {
		t.Fatal(err)
	}
	st, _ := store.NewFSStore(dir)
	if _, err := st.Load("p-failed"); err != nil {
		t.Fatal("preview deleted the session")
	}

	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "failed", "--force"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load("p-failed"); err == nil {
		t.Fatal("--force should have moved the failed session")
	}
	// Completed ones are untouched because they were not named.
	if _, err := st.Load("p-completed"); err != nil {
		t.Fatal("unrelated status was pruned")
	}
	// And it is recoverable.
	entries, err := st.ListTrash()
	if err != nil || len(entries) != 1 || entries[0].SessionID != "p-failed" {
		t.Fatalf("trash = %+v err=%v", entries, err)
	}
}

func TestPruneOlderThan(t *testing.T) {
	dir := pruneFixture(t)
	// 24h cutoff excludes the 1h-old completed session but keeps the 48h failed one.
	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "completed,failed", "--older-than", "24h", "--force"}); err != nil {
		t.Fatal(err)
	}
	st, _ := store.NewFSStore(dir)
	if _, err := st.Load("p-failed"); err == nil {
		t.Fatal("48h failed session should have been pruned")
	}
	if _, err := st.Load("p-completed"); err != nil {
		t.Fatal("1h completed session is newer than the cutoff and should survive")
	}
}

func TestPruneDoesNotTouchRunningEvenWhenOtherStatusesNamed(t *testing.T) {
	dir := pruneFixture(t)
	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "completed,failed", "--force"}); err != nil {
		t.Fatal(err)
	}
	st, _ := store.NewFSStore(filepath.Clean(dir))
	if _, err := st.Load("p-running"); err != nil {
		t.Fatal("running session must survive a status-scoped prune")
	}
}

func TestTrashActionsAreExclusiveAndConfirmed(t *testing.T) {
	dir := t.TempDir()
	// Conflicting actions used to run the first one and ignore the rest, which
	// silently emptied the trash.
	if err := runTrashCLI([]string{"--data-dir", dir, "--empty", "--restore", "latest"}); err == nil {
		t.Fatal("combining --empty and --restore should be refused")
	}
	if err := runTrashCLI([]string{"--data-dir", dir, "--empty"}); err == nil {
		t.Fatal("--empty without --force should be refused")
	}
	if err := runTrashCLI([]string{"--data-dir", dir, "--purge", "x"}); err == nil {
		t.Fatal("--purge without --force should be refused")
	}
	// Listing is always safe.
	if err := runTrashCLI([]string{"--data-dir", dir}); err != nil {
		t.Fatalf("listing trash should work: %v", err)
	}
}

func TestAuditAllRejectsSessionFile(t *testing.T) {
	dir := t.TempDir()
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "--session-file", "/tmp/whatever.json"}); err == nil {
		t.Fatal("--all with --session-file is contradictory and should be refused")
	}
	if err := runAuditCLI([]string{"--data-dir", dir, "--all", "some-session-id"}); err == nil {
		t.Fatal("--all with a positional id should be refused")
	}
}

func TestPruneOrphansFlag(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Save(&debate.Session{
		ID: "keep-me", Status: debate.SessionCompleted, Topic: "keep",
		Provider: "auto", Mode: "fast", MaxRounds: 1,
	}); err != nil {
		t.Fatal(err)
	}
	// An orphan has no session.json, which is what distinguishes it from a session.
	orphan := filepath.Join(dir, "orphan-x")
	if err := os.MkdirAll(orphan, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(orphan, old, old); err != nil {
		t.Fatal(err)
	}

	// Mixing the two targets is ambiguous and must be refused.
	if err := runPruneCLI([]string{"--data-dir", dir, "--orphans", "--status", "failed"}); err == nil {
		t.Fatal("--orphans with --status should be refused")
	}
	// Preview does not delete.
	if err := runPruneCLI([]string{"--data-dir", dir, "--orphans"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); err != nil {
		t.Fatal("preview removed the orphan")
	}
	// Force removes the orphan but never the real session.
	if err := runPruneCLI([]string{"--data-dir", dir, "--orphans", "--force"}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); err == nil {
		t.Fatal("orphan should be gone")
	}
	if _, err := st.Load("keep-me"); err != nil {
		t.Fatal("a real session was removed by orphan pruning")
	}
}

func TestPruneRejectsNegativeAge(t *testing.T) {
	dir := pruneFixture(t)
	// A negative cutoff lands in the future and would mark everything as old.
	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "failed", "--older-than", "-5h"}); err == nil {
		t.Fatal("negative --older-than should be refused")
	}
	if err := runPruneCLI([]string{"--data-dir", dir, "--orphans", "--older-than", "-1h"}); err == nil {
		t.Fatal("negative --older-than should be refused for orphans too")
	}
}

func TestPruneSkipsSessionThatStartsRunning(t *testing.T) {
	dir := pruneFixture(t)
	st, _ := store.NewFSStore(dir)
	unlock, err := st.TryLockSession("p-completed")
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()

	// --include-running makes the running state eligible, but the lock is held, so
	// the delete must be skipped rather than killing a live run or aborting the
	// whole prune.
	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "completed", "--force"}); err != nil {
		t.Fatalf("a locked session should be skipped, not fail the command: %v", err)
	}
	if _, err := st.Load("p-completed"); err != nil {
		t.Fatal("locked session was deleted")
	}
}

func TestPruneCancelledStatus(t *testing.T) {
	dir := pruneFixture(t)
	// Cancelled runs are clutter too; without an explicit status they are untouched.
	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "completed", "--force"}); err != nil {
		t.Fatal(err)
	}
	st, _ := store.NewFSStore(dir)
	if _, err := st.Load("p-cancelled"); err != nil {
		t.Fatal("a cancelled session must not be pruned by --status completed")
	}
	if err := runPruneCLI([]string{"--data-dir", dir, "--status", "cancelled", "--force"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Load("p-cancelled"); err == nil {
		t.Fatal("--status cancelled should move it to the trash")
	}
}
