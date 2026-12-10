package store

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// These tests use a real second process. A lock is only meaningful across
// processes; an in-process check can never prove that a crashed run's directory
// is left alone while it is still writing.
//
// The helper is this test binary re-executed with a mode, so it exercises the
// same TryLockSession the CLI uses rather than a hand-rolled flock.

const (
	helperEnv     = "COUNCIL_TEST_HELPER"
	helperModeEnv = "COUNCIL_TEST_MODE"
	helperDataEnv = "COUNCIL_TEST_DATA"
	helperIDEnv   = "COUNCIL_TEST_ID"
	helperReady   = "COUNCIL_TEST_READY"
)

func TestOrphanHelperProcess(t *testing.T) {
	if os.Getenv(helperEnv) != "1" {
		return
	}
	st, err := NewFSStore(os.Getenv(helperDataEnv))
	if err != nil {
		t.Fatal(err)
	}
	id := os.Getenv(helperIDEnv)
	unlock, err := st.TryLockSession(id)
	if err != nil {
		t.Fatal(err)
	}
	// The parent waits for this file instead of sleeping.
	if err := os.WriteFile(os.Getenv(helperReady), []byte("ready"), 0o600); err != nil {
		t.Fatal(err)
	}
	if os.Getenv(helperModeEnv) == "hold" {
		// Hold the lock the way a live run does, until the parent kills us.
		time.Sleep(30 * time.Second)
	}
	unlock()
	os.Exit(0)
}

type heldRun struct {
	id    string
	cmd   *exec.Cmd
	ready string
}

// startHeldRun launches the helper and blocks until it holds the lock.
func startHeldRun(t *testing.T, dataDir, id, mode string) *heldRun {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("cross-process flock is unix-only")
	}
	ready := filepath.Join(t.TempDir(), "ready")
	cmd := exec.Command(os.Args[0], "-test.run=TestOrphanHelperProcess")
	cmd.Env = append(os.Environ(),
		helperEnv+"=1", helperModeEnv+"="+mode,
		helperDataEnv+"="+dataDir, helperIDEnv+"="+id, helperReady+"="+ready,
	)
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(ready); err == nil {
			return &heldRun{id: id, cmd: cmd, ready: ready}
		}
		time.Sleep(20 * time.Millisecond)
	}
	_ = cmd.Process.Kill()
	t.Fatal("helper never acquired the lock")
	return nil
}

func (h *heldRun) kill() {
	// Kill, not SIGTERM: this is the crashed-run case, where only the kernel
	// releasing the lock can make the directory collectable.
	_ = h.cmd.Process.Kill()
	_ = h.cmd.Wait()
}

func TestOrphanIsInvisibleWhileAnotherProcessHoldsTheLock(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	run := startHeldRun(t, dir, "live-run-1", "hold")
	defer run.kill()

	// The directory has no session.json and is brand new, so only the lock stands
	// between it and deletion. That is exactly the window a prune must not enter.
	entries, err := st.ListOrphans(0)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.ID == "live-run-1" {
			t.Fatal("listed a directory another process is writing")
		}
	}
	if err := st.RemoveOrphan("live-run-1", 0); err == nil {
		t.Fatal("removed a directory another process is writing")
	}
	if _, err := os.Stat(filepath.Join(dir, "live-run-1")); err != nil {
		t.Fatal("the live directory was deleted")
	}

	// Once the run dies, the directory becomes collectable — that is the whole
	// point of the lock probe.
	run.kill()
	entries, err = st.ListOrphans(0)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.ID == "live-run-1" {
			found = true
		}
	}
	if !found {
		t.Fatal("a crashed run's directory should become an orphan")
	}
	if err := st.RemoveOrphan("live-run-1", 0); err != nil {
		t.Fatalf("remove after the run died: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "live-run-1")); err == nil {
		t.Fatal("orphan survived removal")
	}
}

func TestStaleLockAfterCleanExitIsCollectable(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	// "hold" would block; this helper acquires and immediately releases, leaving
	// the lock file behind the way a completed-but-crashed writer does.
	run := startHeldRun(t, dir, "stale-run-1", "release")
	_ = run.cmd.Wait()
	if _, err := os.Stat(filepath.Join(dir, "stale-run-1", runLockFile)); err != nil {
		t.Fatal("expected a stale lock file to be left behind")
	}
	entries, err := st.ListOrphans(0)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].ID != "stale-run-1" {
		t.Fatalf("stale lock should be an orphan: %+v", entries)
	}
	if !entries[0].HasLock {
		t.Fatal("the entry should report the stale lock it holds")
	}
	if err := st.RemoveOrphan("stale-run-1", 0); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentPruneNeverTouchesALiveRun(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	run := startHeldRun(t, dir, "live-run-2", "hold")

	done := make(chan struct{})
	go func() {
		defer close(done)
		// A prune that scans repeatedly while the run is alive must find nothing.
		for i := 0; i < 50; i++ {
			entries, err := st.ListOrphans(0)
			if err != nil {
				t.Errorf("ListOrphans: %v", err)
				return
			}
			for _, e := range entries {
				if e.ID == "live-run-2" {
					t.Error("live directory appeared in an orphan scan")
					return
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("scan did not finish")
	}
	run.kill()

	// And after the run dies the same scan does see it: the negative above is not
	// an artefact of the scan never working.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		entries, err := st.ListOrphans(0)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 1 && entries[0].ID == "live-run-2" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("crashed run never became an orphan")
}
