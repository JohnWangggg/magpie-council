//go:build !unix

package store

import (
	"fmt"
	"sync"
)

var (
	fallbackLocksMu sync.Mutex
	fallbackLocks   = make(map[string]bool)
)

// TryLockSession acquires an in-process exclusive lock for a session on non-Unix platforms.
func (s *FSStore) TryLockSession(sessionID string) (func(), error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	key := s.baseDir + "\x00" + sessionID
	fallbackLocksMu.Lock()
	if fallbackLocks[key] {
		fallbackLocksMu.Unlock()
		return nil, fmt.Errorf("session %q is already running: %w", sessionID, ErrSessionLocked)
	}
	fallbackLocks[key] = true
	fallbackLocksMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			fallbackLocksMu.Lock()
			delete(fallbackLocks, key)
			fallbackLocksMu.Unlock()
		})
	}, nil
}

// IsSessionLocked reports whether an in-process run lock is held for sessionID.
func (s *FSStore) IsSessionLocked(sessionID string) bool {
	if err := validateSessionID(sessionID); err != nil {
		return false
	}
	key := s.baseDir + "\x00" + sessionID
	fallbackLocksMu.Lock()
	defer fallbackLocksMu.Unlock()
	return fallbackLocks[key]
}
