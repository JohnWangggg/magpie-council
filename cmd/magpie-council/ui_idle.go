package main

import (
	"net/http"
	"sync"
	"time"
)

// activityTracker lets `ui --idle-timeout` shut down a daemon nobody is using.
// In-flight requests count as activity, so an open SSE stream keeps the daemon
// alive: the spectator page holds one for as long as it is visible.
type activityTracker struct {
	mu       sync.Mutex
	inflight int
	last     time.Time
}

func newActivityTracker() *activityTracker {
	return &activityTracker{last: time.Now()}
}

func (a *activityTracker) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.inflight++
		a.mu.Unlock()
		defer func() {
			a.mu.Lock()
			a.inflight--
			a.last = time.Now()
			a.mu.Unlock()
		}()
		next.ServeHTTP(w, r)
	})
}

// idle reports whether nothing has been requested for at least d. A request that
// is still open (SSE) always counts as activity.
func (a *activityTracker) idle(d time.Duration) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.inflight > 0 {
		return false
	}
	return time.Since(a.last) >= d
}
