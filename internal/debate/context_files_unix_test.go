//go:build unix

package debate

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLoadContextFilesRejectsFIFOWithoutBlocking(t *testing.T) {
	fifoPath := filepath.Join(t.TempDir(), "named.pipe")
	if err := syscall.Mkfifo(fifoPath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		_, _, _, err := LoadContextFilesWithBudget([]string{fifoPath}, 0)
		done <- err
	}()

	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("expected non-regular file error for FIFO, got: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("LoadContextFilesWithBudget hung on FIFO named pipe")
	}
}
