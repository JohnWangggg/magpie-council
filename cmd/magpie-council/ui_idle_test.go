package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestActivityTrackerIdle(t *testing.T) {
	tracker := newActivityTracker()
	if tracker.idle(time.Hour) {
		t.Fatal("a fresh tracker should not be idle")
	}
	time.Sleep(60 * time.Millisecond)
	if !tracker.idle(50 * time.Millisecond) {
		t.Fatal("no request for longer than the timeout should count as idle")
	}
}

func TestActivityTrackerOpenStreamIsActivity(t *testing.T) {
	tracker := newActivityTracker()
	release := make(chan struct{})
	handler := tracker.wrap(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-release // stand in for an SSE stream
	}))
	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/events", nil))
		close(done)
	}()
	time.Sleep(60 * time.Millisecond)
	// A visible page holds this stream open, so the daemon must not exit under it.
	if tracker.idle(20 * time.Millisecond) {
		t.Fatal("an open request must keep the daemon alive")
	}
	close(release)
	<-done
	time.Sleep(60 * time.Millisecond)
	if !tracker.idle(20 * time.Millisecond) {
		t.Fatal("after the stream ended the daemon should become idle again")
	}
}
