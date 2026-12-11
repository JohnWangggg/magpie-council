package store

import (
	"testing"
	"time"

	"magpie-council/internal/debate"
)

func TestSessionLivenessGraceBoundaryAndLock(t *testing.T) {
	st, err := NewFSStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sess := &debate.Session{ID: "running", Status: debate.SessionRunning}
	for _, tc := range []struct {
		name        string
		updated     time.Time
		interrupted bool
	}{
		{"unknown", time.Time{}, false},
		{"future", now.Add(time.Second), false},
		{"just inside", now.Add(-15*time.Second + time.Nanosecond), false},
		{"at boundary", now.Add(-15 * time.Second), false},
		{"just outside", now.Add(-15*time.Second - time.Nanosecond), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sess.UpdatedAt = tc.updated
			if active, interrupted := st.SessionLiveness(sess, now); active || interrupted != tc.interrupted {
				t.Fatalf("active=%v interrupted=%v, want false/%v", active, interrupted, tc.interrupted)
			}
		})
	}
	unlock, err := st.TryLockSession(sess.ID)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unlock)
	if active, interrupted := st.SessionLiveness(sess, now); !active || interrupted {
		t.Fatalf("held lock must win over age: active=%v interrupted=%v", active, interrupted)
	}
	unlock()
	if active, interrupted := st.SessionLiveness(sess, now); active || !interrupted {
		t.Fatalf("released lock is not a held lock: active=%v interrupted=%v", active, interrupted)
	}
}
