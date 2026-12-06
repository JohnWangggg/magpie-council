package store

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// OrphanEntry is a session directory that holds no session.json. A crashed or
// killed run can leave one behind (usually just a stale .run.lock), and it is
// invisible to List, so nothing else will ever clean it up.
type OrphanEntry struct {
	ID         string    `json:"id"`
	ModifiedAt time.Time `json:"modified_at"`
	Bytes      int64     `json:"bytes"`
	HasLock    bool      `json:"has_lock"`
}

// ListOrphans returns orphaned session directories older than minAge whose run
// lock is not currently held. The lock probe is what makes deletion safe: a
// directory may exist for a moment before the first session.json is written, and
// that window belongs to a live run.
//
// On non-Unix platforms the lock is in-process only, so a directory written by a
// *different* process is not detectable; the age floor is the only guard there.
// The default is an hour, which no healthy run should spend without writing a
// session.json.
func (s *FSStore) ListOrphans(minAge time.Duration) ([]OrphanEntry, error) {
	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	cutoff := time.Now().Add(-minAge)
	var out []OrphanEntry
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		if id == trashDirName || validateSessionID(id) != nil {
			continue
		}
		dir := filepath.Join(s.baseDir, id)
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, sessionJSONFile)); err == nil {
			continue // a real session
		} else if !os.IsNotExist(err) {
			continue // unreadable, leave it alone
		}
		if s.IsSessionLocked(id) {
			continue // a live run is still writing this directory
		}
		var size int64
		hasLock := false
		if walkErr := filepath.Walk(dir, func(path string, fi os.FileInfo, err error) error {
			if err != nil || fi == nil || fi.IsDir() {
				return nil
			}
			size += fi.Size()
			if filepath.Base(path) == runLockFile {
				hasLock = true
			}
			return nil
		}); walkErr != nil {
			continue
		}
		out = append(out, OrphanEntry{ID: id, ModifiedAt: info.ModTime(), Bytes: size, HasLock: hasLock})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModifiedAt.Before(out[j].ModifiedAt) })
	return out, nil
}

// RemoveOrphan deletes an orphaned directory after re-checking the two safety
// conditions. It refuses to touch a directory that has a session.json or whose
// lock is held, because either means the name is not actually garbage.
func (s *FSStore) RemoveOrphan(id string, minAge time.Duration) error {
	if err := validateSessionID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == trashDirName {
		return fmt.Errorf("refusing to remove %q", id)
	}
	dir := filepath.Join(s.baseDir, id)
	if _, err := os.Stat(dir); err != nil {
		return fmt.Errorf("orphan %q: %w", id, err)
	}
	if _, err := os.Stat(filepath.Join(dir, sessionJSONFile)); err == nil {
		return fmt.Errorf("refusing to remove %q: it contains a session.json", id)
	}
	if s.IsSessionLocked(id) {
		return fmt.Errorf("refusing to remove %q: its run lock is held", id)
	}
	// Re-check the age floor: a directory created after the listing must not be
	// swept away just because it appeared in an earlier scan.
	if info, err := os.Stat(dir); err == nil && minAge > 0 && !info.ModTime().Before(time.Now().Add(-minAge)) {
		return fmt.Errorf("refusing to remove %q: it is newer than %s", id, minAge)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("remove orphan %q: %w", id, err)
	}
	return nil
}
