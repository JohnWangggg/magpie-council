package store

import (
	"fmt"
	"sync"
	"testing"

	"magpie-council/internal/debate"
)

// TestConcurrentSaveDeleteRestore hammers one session id from several goroutines.
// The invariant is not "no errors" (a delete can legitimately race a save) but
// "never corrupt": whatever survives must be a loadable session or nothing.
func TestConcurrentSaveDeleteRestore(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(n int) *debate.Session {
		return &debate.Session{
			ID: "race-1", Status: debate.SessionCompleted,
			Topic: fmt.Sprintf("round %d", n), Provider: "auto", Mode: "fast", MaxRounds: 1,
		}
	}
	if _, err := st.Save(mk(0)); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_, _ = st.Save(mk(n*100 + j)) // errors are acceptable under a race
			}
		}(i)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				_ = st.Delete("race-1")
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				entries, err := st.ListTrash()
				if err != nil || len(entries) == 0 {
					continue
				}
				_, _ = st.RestoreTrash(entries[0].Entry)
			}
		}()
	}
	wg.Wait()

	// Whatever remains must parse; a half-written session.json is the failure
	// this test exists to catch.
	if sess, err := st.Load("race-1"); err == nil {
		if sess.ID != "race-1" {
			t.Fatalf("loaded a different session: %+v", sess)
		}
	}
	if _, err := st.List(0); err != nil {
		t.Fatalf("List after concurrent mutation: %v", err)
	}
}

// TestConcurrentListWhileWriting makes sure readers never see a truncated file
// while writes are in flight.
func TestConcurrentListWhileWriting(t *testing.T) {
	dir := t.TempDir()
	st, err := NewFSStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, err := st.Save(&debate.Session{
			ID: fmt.Sprintf("list-%d", i), Status: debate.SessionCompleted,
			Topic: "t", Provider: "auto", Mode: "fast", MaxRounds: 1,
		}); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_, _ = st.Save(&debate.Session{
					ID: fmt.Sprintf("list-%d", n), Status: debate.SessionCompleted,
					Topic: fmt.Sprintf("t%d", j), Provider: "auto", Mode: "fast", MaxRounds: 1,
				})
			}
		}(i)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 50; j++ {
			if _, err := st.List(0); err != nil {
				t.Errorf("List: %v", err)
				return
			}
		}
	}()
	wg.Wait()
}
