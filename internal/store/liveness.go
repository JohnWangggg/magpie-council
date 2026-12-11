package store

import (
	"time"

	"magpie-council/internal/debate"
)

const interruptedRunGracePeriod = 15 * time.Second

// SessionLiveness classifies a saved running snapshot without changing it.
// A held run lock takes precedence over age. Without one, a recent or undated
// snapshot is neither confirmed active nor classified as interrupted.
func (s *FSStore) SessionLiveness(sess *debate.Session, now time.Time) (runnerActive, interrupted bool) {
	if sess == nil || sess.Status != debate.SessionRunning {
		return false, false
	}
	if s.IsSessionLocked(sess.ID) {
		return true, false
	}
	return false, !sess.UpdatedAt.IsZero() && now.Sub(sess.UpdatedAt) > interruptedRunGracePeriod
}
