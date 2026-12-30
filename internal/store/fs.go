package store

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/sourcecheck"
)

const (
	sessionJSONFile = "session.json"
	transcriptFile  = "transcript.md"
	reportHTMLFile  = "report.html"
	sourceCheckFile = "source-check.json"
	trashDirName    = ".trash"
	// runLockFile lives here, not in flock_unix.go, so orphan detection compiles
	// on every platform. The lock *mechanism* stays platform-specific.
	runLockFile = ".run.lock"
)

var (
	validSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)
	// ErrInvalidSessionID is returned when an ID is not a valid storage key.
	ErrInvalidSessionID = errors.New("invalid session_id")
	// ErrSessionLocked is returned when another runner already holds a session's execution lock.
	ErrSessionLocked = errors.New("session locked by active runner")
	// ErrClaimNotFound is returned when a session's verdict ledger has no such claim.
	ErrClaimNotFound = errors.New("claim not found")
)

type cachedSessionEntry struct {
	modSig string
	sess   *debate.Session
}

// FSStore persists debate sessions as JSON + Markdown + standalone HTML reports on local disk.
type FSStore struct {
	baseDir   string
	mu        sync.Mutex
	cacheMu   sync.RWMutex
	listCache map[string]cachedSessionEntry
}

// DefaultDir resolves the default session storage directory:
// 1. MAGPIE_COUNCIL_DATA_DIR
// 2. $XDG_DATA_HOME/magpie-council/sessions
// 3. ~/.local/share/magpie-council/sessions
func DefaultDir() (string, error) {
	if envDir := strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_DATA_DIR")); envDir != "" {
		return filepath.Abs(envDir)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "magpie-council", "sessions"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".local", "share", "magpie-council", "sessions"), nil
}

// NewFSStore creates a file-system backed session store rooted at baseDir.
func NewFSStore(baseDir string) (*FSStore, error) {
	if strings.TrimSpace(baseDir) == "" {
		var err error
		baseDir, err = DefaultDir()
		if err != nil {
			return nil, err
		}
	}
	absDir, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, fmt.Errorf("resolve store dir: %w", err)
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return nil, fmt.Errorf("create store dir %s: %w", absDir, err)
	}
	return &FSStore{
		baseDir:   absDir,
		listCache: make(map[string]cachedSessionEntry),
	}, nil
}

// BaseDir returns the root directory where session subdirectories are stored.
func (s *FSStore) BaseDir() string {
	return s.baseDir
}

// SaveCheckpoint atomically persists only session.json during in-round seat progress updates.
// This keeps live viewers (such as the Magpie sidebar UI) up to date while avoiding repeated
// full Markdown/HTML re-renders and extra fsyncs on every seat completion.
func (s *FSStore) SaveCheckpoint(sess *debate.Session) (string, error) {
	if sess == nil {
		return "", errors.New("session is nil")
	}
	if err := validateSessionID(sess.ID); err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Join(s.baseDir, sess.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create session dir: %w", err)
	}

	mdPath := filepath.Join(dir, transcriptFile)
	htmlPath := filepath.Join(dir, reportHTMLFile)
	sess.TranscriptPath = mdPath
	sess.ReportHTMLPath = htmlPath

	jsonBytes, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal session JSON: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, sessionJSONFile), jsonBytes, 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", sessionJSONFile, err)
	}
	return mdPath, nil
}

// Save atomically writes session.json, transcript.md, and report.html for a debate session.
// Returns the absolute path to transcript.md.
func (s *FSStore) Save(sess *debate.Session) (string, error) {
	if sess == nil {
		return "", errors.New("session is nil")
	}
	if err := validateSessionID(sess.ID); err != nil {
		return "", err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	dir := filepath.Join(s.baseDir, sess.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", fmt.Errorf("create session dir: %w", err)
	}

	mdPath := filepath.Join(dir, transcriptFile)
	htmlPath := filepath.Join(dir, reportHTMLFile)
	sess.TranscriptPath = mdPath
	sess.ReportHTMLPath = htmlPath

	jsonBytes, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return "", fmt.Errorf("marshal session JSON: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(dir, sessionJSONFile), jsonBytes, 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", sessionJSONFile, err)
	}

	mdContent := RenderTranscriptMarkdown(sess)
	if err := writeFileAtomic(mdPath, []byte(mdContent), 0o644); err != nil {
		return "", fmt.Errorf("write %s: %w", transcriptFile, err)
	}

	htmlContent, err := RenderReportHTML(sess)
	if err == nil {
		if err := writeFileAtomic(htmlPath, []byte(htmlContent), 0o644); err != nil {
			return "", fmt.Errorf("write %s: %w", reportHTMLFile, err)
		}
	}

	return mdPath, nil
}

// Load reads a persisted session from disk by session ID.
func (s *FSStore) Load(sessionID string) (*debate.Session, error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	path := filepath.Join(s.baseDir, sessionID, sessionJSONFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("session %q not found: %w", sessionID, os.ErrNotExist)
		}
		return nil, fmt.Errorf("read session %q: %w", sessionID, err)
	}
	var sess debate.Session
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, fmt.Errorf("parse session %q: %w", sessionID, err)
	}
	if sess.TranscriptPath == "" {
		sess.TranscriptPath = filepath.Join(s.baseDir, sessionID, transcriptFile)
	}
	if sess.ReportHTMLPath == "" {
		sess.ReportHTMLPath = filepath.Join(s.baseDir, sessionID, reportHTMLFile)
	}
	return &sess, nil
}

// ReadSourceChecks returns the cached URL-evidence checks for a session, or an
// empty cache when none have been recorded.
func (s *FSStore) ReadSourceChecks(sessionID string) (sourcecheck.Cache, error) {
	cache := sourcecheck.Cache{Version: sourcecheck.CacheVersion}
	if err := validateSessionID(sessionID); err != nil {
		return cache, err
	}
	data, err := os.ReadFile(filepath.Join(s.baseDir, sessionID, sourceCheckFile))
	if err != nil {
		if os.IsNotExist(err) {
			return cache, nil
		}
		return cache, err
	}
	if err := json.Unmarshal(data, &cache); err != nil {
		return sourcecheck.Cache{Version: sourcecheck.CacheVersion}, fmt.Errorf("parse source checks: %w", err)
	}
	if cache.Version == "" {
		cache.Version = sourcecheck.CacheVersion
	}
	return cache, nil
}

// WriteSourceChecks persists the URL-evidence checks next to the session.
func (s *FSStore) WriteSourceChecks(sessionID string, cache sourcecheck.Cache) error {
	if err := validateSessionID(sessionID); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cache.Version == "" {
		cache.Version = sourcecheck.CacheVersion
	}
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(s.baseDir, sessionID, sourceCheckFile), data, 0o644)
}

// ReadTranscript returns the full Markdown transcript for a session.
func (s *FSStore) ReadTranscript(sessionID string) (string, error) {
	if err := validateSessionID(sessionID); err != nil {
		return "", err
	}
	path := filepath.Join(s.baseDir, sessionID, transcriptFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("transcript for session %q not found", sessionID)
		}
		return "", fmt.Errorf("read transcript for session %q: %w", sessionID, err)
	}
	return string(data), nil
}

// ReadReportHTML returns the standalone interactive HTML report for a session,
// regenerating it on the fly for older sessions that predate report.html.
func (s *FSStore) ReadReportHTML(sessionID string) (string, error) {
	if err := validateSessionID(sessionID); err != nil {
		return "", err
	}
	path := filepath.Join(s.baseDir, sessionID, reportHTMLFile)
	if data, err := os.ReadFile(path); err == nil {
		return string(data), nil
	}
	sess, err := s.Load(sessionID)
	if err != nil {
		return "", err
	}
	return RenderReportHTML(sess)
}

// Rename sets a user-facing display title without changing the debate topic.
// An empty title clears the override.
func (s *FSStore) Rename(sessionID, title string) (*debate.Session, error) {
	sess, err := s.Load(sessionID)
	if err != nil {
		return nil, err
	}
	title = strings.Join(strings.Fields(strings.TrimSpace(title)), " ")
	if len([]rune(title)) > 160 {
		return nil, fmt.Errorf("title must be at most 160 characters")
	}
	sess.Title = title
	sess.UpdatedAt = time.Now().UTC()
	if _, err := s.Save(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// claimRefID is the claim's stored ID, or its 1-based fallback (C1, C2, …) when
// the ledger entry has no ID — matching what the CLI and dashboard display.
func claimRefID(c debate.ClaimVerdict, index int) string {
	if id := strings.TrimSpace(c.ID); id != "" {
		return id
	}
	return "C" + strconv.Itoa(index+1)
}

// findClaim resolves a claim reference by its exact ID before falling back to a
// positional C<n> alias. IDs win so a ledger with explicit IDs is unambiguous.
func findClaim(claims []debate.ClaimVerdict, ref string) (int, bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return 0, false
	}
	for i, c := range claims {
		if strings.EqualFold(claimRefID(c, i), ref) {
			return i, true
		}
	}
	return 0, false
}

// SetClaimDecision records a human decision on one claim without overwriting the
// judge's original recommendation. A nil note preserves the existing note, an
// empty note clears it; an empty decision clears the override and returns the
// claim to the judge's call.
// ClaimActionMeta identifies who performed a claim action and where it came from.
type ClaimActionMeta struct {
	Operator   string
	Source     string
	SigningKey ed25519.PrivateKey
}

const maxClaimApprovals = 50

func claimActionMeta(meta []ClaimActionMeta) (operator, source string) {
	operator, source = "unknown", "api"
	if len(meta) > 0 {
		if v := strings.TrimSpace(meta[0].Operator); v != "" {
			operator = truncateMeta(v, 80)
		}
		if v := strings.TrimSpace(meta[0].Source); v != "" {
			source = truncateMeta(v, 20)
		}
	}
	return operator, source
}

func truncateMeta(v string, max int) string {
	r := []rune(v)
	if len(r) > max {
		return string(r[:max])
	}
	return v
}

func appendClaimApproval(claim *debate.ClaimVerdict, entry debate.ClaimApproval) {
	claim.Approvals = append(claim.Approvals, entry)
	if len(claim.Approvals) > maxClaimApprovals {
		claim.Approvals = claim.Approvals[len(claim.Approvals)-maxClaimApprovals:]
	}
}

func (s *FSStore) SetClaimDecision(sessionID, claimRef string, decision debate.ClaimDecision, note *string, meta ...ClaimActionMeta) (*debate.Session, error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	if s.IsSessionLocked(sessionID) {
		return nil, ErrSessionLocked
	}
	rawDecision := strings.TrimSpace(string(decision))
	decision, hasDecision := debate.ParseClaimDecision(rawDecision)
	if !hasDecision && rawDecision != "" {
		return nil, fmt.Errorf("invalid claim decision %q", rawDecision)
	}
	if note != nil {
		trimmed := strings.Join(strings.Fields(*note), " ")
		if len([]rune(trimmed)) > 300 {
			return nil, fmt.Errorf("claim note must be at most 300 characters")
		}
		note = &trimmed
	}

	sess, err := s.Load(sessionID)
	if err != nil {
		return nil, err
	}
	if sess.Verdict == nil || len(sess.Verdict.Claims) == 0 {
		return nil, fmt.Errorf("session %q: %w", sessionID, ErrClaimNotFound)
	}
	idx, ok := findClaim(sess.Verdict.Claims, claimRef)
	if !ok {
		return nil, fmt.Errorf("session %q claim %q: %w", sessionID, claimRef, ErrClaimNotFound)
	}

	now := time.Now().UTC()
	claim := &sess.Verdict.Claims[idx]
	if hasDecision {
		claim.OperatorDecision = decision
		if note != nil {
			claim.OperatorNote = *note
			if *note == "" {
				claim.OperatorNoteAt = nil
			} else {
				claim.OperatorNoteAt = &now
			}
		}
		claim.OperatorDecidedAt = &now
	} else {
		claim.OperatorDecision = ""
		claim.OperatorNote = ""
		claim.OperatorNoteAt = nil
		claim.OperatorDecidedAt = nil
	}
	operator, source := claimActionMeta(meta)
	action := "decide"
	if !hasDecision {
		action = "clear"
	}
	entry := debate.ClaimApproval{
		Operator: operator,
		Action:   action,
		Decision: claim.OperatorDecision,
		Note:     claim.OperatorNote,
		At:       now,
		Source:   source,
	}
	if len(meta) > 0 && len(meta[0].SigningKey) > 0 {
		if err := debate.SignApproval(sessionID, *claim, &entry, meta[0].SigningKey); err != nil {
			return nil, err
		}
	}
	appendClaimApproval(claim, entry)
	sess.UpdatedAt = now
	if _, err := s.Save(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// SetClaimNote updates only the human note on a claim, preserving the judge's
// decision and any existing operator override. A nil note clears the note.
func (s *FSStore) SetClaimNote(sessionID, claimRef string, note *string, meta ...ClaimActionMeta) (*debate.Session, error) {
	if err := validateSessionID(sessionID); err != nil {
		return nil, err
	}
	if s.IsSessionLocked(sessionID) {
		return nil, ErrSessionLocked
	}
	var normalized *string
	if note != nil {
		trimmed := strings.Join(strings.Fields(*note), " ")
		if len([]rune(trimmed)) > 300 {
			return nil, fmt.Errorf("claim note must be at most 300 characters")
		}
		normalized = &trimmed
	}
	sess, err := s.Load(sessionID)
	if err != nil {
		return nil, err
	}
	if sess.Verdict == nil || len(sess.Verdict.Claims) == 0 {
		return nil, fmt.Errorf("session %q: %w", sessionID, ErrClaimNotFound)
	}
	idx, ok := findClaim(sess.Verdict.Claims, claimRef)
	if !ok {
		return nil, fmt.Errorf("session %q claim %q: %w", sessionID, claimRef, ErrClaimNotFound)
	}
	now := time.Now().UTC()
	claim := &sess.Verdict.Claims[idx]
	if normalized == nil || *normalized == "" {
		claim.OperatorNote = ""
		claim.OperatorNoteAt = nil
	} else {
		claim.OperatorNote = *normalized
		claim.OperatorNoteAt = &now
	}
	operator, source := claimActionMeta(meta)
	entry := debate.ClaimApproval{
		Operator: operator,
		Action:   "note",
		Decision: claim.OperatorDecision,
		Note:     claim.OperatorNote,
		At:       now,
		Source:   source,
	}
	if len(meta) > 0 && len(meta[0].SigningKey) > 0 {
		if err := debate.SignApproval(sessionID, *claim, &entry, meta[0].SigningKey); err != nil {
			return nil, err
		}
	}
	appendClaimApproval(claim, entry)
	sess.UpdatedAt = now
	if _, err := s.Save(sess); err != nil {
		return nil, err
	}
	return sess, nil
}

// Delete removes a session directory and every artifact inside it.
func (s *FSStore) Delete(sessionID string) error {
	if err := validateSessionID(sessionID); err != nil {
		return err
	}
	// Mutations take the store lock so a concurrent Save cannot write into a
	// directory that is being renamed away.
	s.mu.Lock()
	defer s.mu.Unlock()
	dir := filepath.Join(s.baseDir, sessionID)
	if _, err := os.Stat(dir); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("session %q not found: %w", sessionID, os.ErrNotExist)
		}
		return fmt.Errorf("stat session %q: %w", sessionID, err)
	}
	// A running debate is actively writing this directory. Moving it out from
	// under the runner corrupts the run and loses the work; refuse instead.
	if s.IsSessionLocked(sessionID) {
		return fmt.Errorf("session %q is still running: %w", sessionID, ErrSessionLocked)
	}
	// Move to trash instead of erasing. A mistaken "clear completed" click used to
	// be unrecoverable, which is far too sharp an edge for a UI button.
	trashDir := filepath.Join(s.baseDir, trashDirName)
	if err := os.MkdirAll(trashDir, 0o755); err != nil {
		return fmt.Errorf("create trash dir: %w", err)
	}
	entry := fmt.Sprintf("%s-%d", sessionID, time.Now().UTC().UnixNano())
	if err := os.Rename(dir, filepath.Join(trashDir, entry)); err != nil {
		return fmt.Errorf("move session %q to trash: %w", sessionID, err)
	}
	s.cacheMu.Lock()
	if s.listCache != nil {
		delete(s.listCache, sessionID)
	}
	s.cacheMu.Unlock()
	return nil
}

// Purge permanently removes a trashed session entry.
func (s *FSStore) Purge(entry string) error {
	if strings.ContainsAny(entry, "/\\") || entry == "" || entry == "." || entry == ".." {
		return fmt.Errorf("invalid trash entry %q", entry)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	target := filepath.Join(s.baseDir, trashDirName, entry)
	if !strings.HasPrefix(target, filepath.Join(s.baseDir, trashDirName)+string(os.PathSeparator)) {
		return fmt.Errorf("invalid trash entry %q", entry)
	}
	if err := os.RemoveAll(target); err != nil {
		return fmt.Errorf("purge %q: %w", entry, err)
	}
	return nil
}

// TrashEntry is one recoverable deleted session.
type TrashEntry struct {
	Entry     string    `json:"entry"`
	SessionID string    `json:"session_id"`
	DeletedAt time.Time `json:"deleted_at"`
}

// ListTrash returns recoverable deletions, newest first.
func (s *FSStore) ListTrash() ([]TrashEntry, error) {
	dir := filepath.Join(s.baseDir, trashDirName)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]TrashEntry, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		id, ts := name, ""
		if i := strings.LastIndex(name, "-"); i > 0 {
			id, ts = name[:i], name[i+1:]
		}
		deleted := time.Time{}
		if n, err := strconv.ParseInt(ts, 10, 64); err == nil {
			deleted = time.Unix(0, n).UTC()
		}
		out = append(out, TrashEntry{Entry: name, SessionID: id, DeletedAt: deleted})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DeletedAt.After(out[j].DeletedAt) })
	return out, nil
}

// RestoreTrash moves a trashed entry back into the active store. It refuses to
// overwrite a session that already exists.
func (s *FSStore) RestoreTrash(entry string) (string, error) {
	if strings.ContainsAny(entry, "/\\") || entry == "" || entry == "." || entry == ".." {
		return "", fmt.Errorf("invalid trash entry %q", entry)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src := filepath.Join(s.baseDir, trashDirName, entry)
	if _, err := os.Stat(src); err != nil {
		return "", fmt.Errorf("trash entry %q: %w", entry, err)
	}
	id := entry
	if i := strings.LastIndex(entry, "-"); i > 0 {
		id = entry[:i]
	}
	if err := validateSessionID(id); err != nil {
		return "", fmt.Errorf("trash entry %q has no usable session id: %w", entry, err)
	}
	dst := filepath.Join(s.baseDir, id)
	if _, err := os.Stat(dst); err == nil {
		return "", fmt.Errorf("session %q already exists; purge the newer copy first", id)
	}
	if err := os.Rename(src, dst); err != nil {
		return "", fmt.Errorf("restore %q: %w", entry, err)
	}
	s.cacheMu.Lock()
	if s.listCache != nil {
		delete(s.listCache, id)
	}
	s.cacheMu.Unlock()
	return id, nil
}

// SessionModSig returns a lightweight filesystem signature (mtime + size) for session.json
// so SSE live-stream handlers can detect updates without repeatedly parsing JSON.
func (s *FSStore) SessionModSig(sessionID string) string {
	if err := validateSessionID(sessionID); err != nil {
		return ""
	}
	info, err := os.Stat(filepath.Join(s.baseDir, sessionID, sessionJSONFile))
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", info.ModTime().UnixNano(), info.Size())
}

// List returns persisted sessions ordered newest-first (up to limit; <=0 means all).
// Uses an mtime+size stat cache so frequent polling (/api/sessions) skips re-reading
// and unmarshaling unchanged historical session.json files.
func (s *FSStore) List(limit int) ([]*debate.Session, error) {
	entries, err := os.ReadDir(s.baseDir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	seenIDs := make(map[string]struct{}, len(entries))
	var sessions []*debate.Session
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		id := entry.Name()
		sig := s.SessionModSig(id)
		if sig == "" {
			continue
		}
		seenIDs[id] = struct{}{}

		s.cacheMu.RLock()
		cached, hit := s.listCache[id]
		s.cacheMu.RUnlock()
		if hit && cached.modSig == sig && cached.sess != nil {
			sessions = append(sessions, cached.sess.Clone())
			continue
		}

		sess, loadErr := s.Load(id)
		if loadErr != nil {
			continue
		}
		s.cacheMu.Lock()
		if s.listCache == nil {
			s.listCache = make(map[string]cachedSessionEntry)
		}
		s.listCache[id] = cachedSessionEntry{modSig: sig, sess: sess.Clone()}
		s.cacheMu.Unlock()
		sessions = append(sessions, sess)
	}

	// Prune cache entries for any deleted session directories.
	s.cacheMu.Lock()
	for id := range s.listCache {
		if _, ok := seenIDs[id]; !ok {
			delete(s.listCache, id)
		}
	}
	s.cacheMu.Unlock()

	sort.Slice(sessions, func(i, j int) bool {
		return sessions[i].CreatedAt.After(sessions[j].CreatedAt)
	})
	if limit > 0 && len(sessions) > limit {
		sessions = sessions[:limit]
	}
	return sessions, nil
}

func validateSessionID(id string) error {
	if !validSessionIDRe.MatchString(id) {
		return fmt.Errorf("%w %q", ErrInvalidSessionID, id)
	}
	return nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

// RenderTranscriptMarkdown builds a complete, readable Markdown meeting record.
func RenderTranscriptMarkdown(s *debate.Session) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# Magpie Council Meeting Minutes\n\n")
	fmt.Fprintf(&sb, "- **Session ID**: `%s`\n", s.ID)
	fmt.Fprintf(&sb, "- **Status**: `%s`\n", s.Status)
	fmt.Fprintf(&sb, "- **Provider**: `%s` | **Mode**: `%s` | **Preset**: `%s` | **Max Rounds**: %d\n",
		s.Provider, s.Mode, emptyDefault(s.Preset, "architecture"), s.MaxRounds)
	fmt.Fprintf(&sb, "- **Created At**: %s\n", s.CreatedAt.Format("2006-01-02 15:04:05 UTC"))
	if s.CompletedAt != nil {
		fmt.Fprintf(&sb, "- **Completed At**: %s\n", s.CompletedAt.Format("2006-01-02 15:04:05 UTC"))
	}
	if s.Judge.ModelID != "" {
		fmt.Fprintf(&sb, "- **Judge Model**: `%s`\n", s.Judge.ModelID)
	}
	if s.EstimatedCostUSD > 0 {
		fmt.Fprintf(&sb, "- **Estimated Cost**: ~$%.4f (%d in / %d out tokens)\n", s.EstimatedCostUSD, s.TotalPromptTokens, s.TotalCompletionTokens)
	}
	if s.ReusedFallback {
		sb.WriteString("- **Note**: Single/dual-model fallback active (differentiated personas and temperatures)\n")
	}
	if s.Error != "" {
		fmt.Fprintf(&sb, "- **Error**: %s\n", s.Error)
	}

	fmt.Fprintf(&sb, "\n## Topic\n\n%s\n", s.Topic)
	if strings.TrimSpace(s.HostPosition) != "" {
		fmt.Fprintf(&sb, "\n## Pre-Debate Stance (Hidden From Seats)\n\n%s\n", strings.TrimSpace(s.HostPosition))
	}
	if strings.TrimSpace(s.Context) != "" {
		fmt.Fprintf(&sb, "\n## Context\n\n%s\n", s.Context)
	}
	if len(s.FollowUps) > 0 {
		sb.WriteString("\n## Follow-Up Directives\n\n")
		for i, fu := range s.FollowUps {
			fmt.Fprintf(&sb, "%d. %s\n", i+1, fu)
		}
	}

	if len(s.Seats) > 0 {
		sb.WriteString("\n## Seat Roster\n\n")
		sb.WriteString("| Seat | Persona | Stance | Model | Reasoning Effort | Temp |\n")
		sb.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, seat := range s.Seats {
			effort := emptyDefault(seat.ReasoningEffort, "-")
			stance := emptyDefault(seat.Stance, "-")
			fmt.Fprintf(&sb, "| %s | %s (%s) | %s | `%s` | %s | %.2f |\n",
				seat.Label, seat.PersonaTitle, seat.Persona, stance, seat.ModelID, effort, seat.Temperature)
		}
	}

	for _, r := range s.Rounds {
		fmt.Fprintf(&sb, "\n---\n\n## Round %d — `%s`\n\n", r.Number, r.Phase)
		if r.FollowUp != "" {
			fmt.Fprintf(&sb, "> **Follow-up**: %s\n\n", r.FollowUp)
		}
		fmt.Fprintf(&sb, "_Active: %d | Converged: %d | Deadlock: %d", r.ActiveCount, r.ConvergedCount, r.DeadlockCount)
		if r.EarlyStopReason != "" {
			fmt.Fprintf(&sb, " | Stop: `%s`", r.EarlyStopReason)
		}
		sb.WriteString("_\n")
		if len(r.BordaScores) > 0 {
			fmt.Fprintf(&sb, "\n- **Borda Peer Ranking**: %s\n", debate.FormatBordaRanking(r.BordaScores))
		}
		sb.WriteString("\n")

		for _, st := range r.Statements {
			served := ""
			if st.ServedModel != "" && !strings.EqualFold(st.ServedModel, st.ModelID) {
				served = fmt.Sprintf(" → served `%s`", st.ServedModel)
			}
			if st.FailoverTries > 0 {
				served += fmt.Sprintf(" (%d failover retries)", st.FailoverTries)
			}
			fmt.Fprintf(&sb, "### %s (%s) — `%s`%s\n\n", st.SeatLabel, st.PersonaTitle, st.ModelID, served)
			if st.Absent {
				fmt.Fprintf(&sb, "> **ABSENT**: %s\n\n", st.Error)
				continue
			}
			if r.Phase == debate.PhaseBlindOpening {
				fmt.Fprintf(&sb, "- **Core Position**: %s\n", st.CorePosition)
				if len(st.KeyRisks) > 0 {
					sb.WriteString("- **Key Risks**:\n")
					for _, risk := range st.KeyRisks {
						fmt.Fprintf(&sb, "  - %s\n", risk)
					}
				}
				if len(st.Assumptions) > 0 {
					sb.WriteString("- **Assumptions**:\n")
					for _, a := range st.Assumptions {
						fmt.Fprintf(&sb, "  - %s\n", a)
					}
				}
			} else {
				fmt.Fprintf(&sb, "- **Target**: %s\n", st.Target)
				fmt.Fprintf(&sb, "- **Critique**: %s\n", st.Critique)
				fmt.Fprintf(&sb, "- **Revision**: %s\n", st.Revision)
				fmt.Fprintf(&sb, "- **Status**: `%s`", st.Status)
				if st.Confidence > 0 {
					fmt.Fprintf(&sb, " | **Confidence**: %d/10", st.Confidence)
				}
				if len(st.PeerRanking) > 0 {
					fmt.Fprintf(&sb, " | **Peer Ranking**: %s", strings.Join(st.PeerRanking, " > "))
				}
				sb.WriteString("\n")
			}
			costNote := ""
			if st.EstimatedCostUSD > 0 {
				costNote = fmt.Sprintf(" | ~$%.4f", st.EstimatedCostUSD)
			}
			if st.DraftCount > 1 {
				fmt.Fprintf(&sb, "- **Drafts**: %d | **Selected**: #%d | %s\n", st.DraftCount, st.SelectedDraft, st.DraftReason)
			}
			fmt.Fprintf(&sb, "- _Latency: %dms | Tokens: %d in / %d out%s_\n\n", st.DurationMs, st.PromptTokens, st.CompletionTokens, costNote)
		}
	}

	if s.Verdict != nil {
		sb.WriteString("\n---\n\n")
		sb.WriteString(debate.FormatVerdictSummary(s))
	}

	return sb.String()
}

func emptyDefault(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
