package debate

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"magpie-council/internal/magpie"
	"magpie-council/internal/selector"
)

const (
	defaultFastCallTimeout   = 60 * time.Second
	defaultDeepCallTimeout   = 150 * time.Second
	defaultHeartbeatInterval = 12 * time.Second
	maxConcurrentSeats       = 6
	maxTotalSessionRounds    = 16
	minAsyncRunTimeout       = 15 * time.Minute
	maxAsyncRunTimeout       = 60 * time.Minute
	maxStoredErrorRunes      = 600
	maxDraftsPerSeat         = 3
	maxDraftRunes            = 2000
	maxDraftSelectionRunes   = 4000
)

// RunRequest specifies all parameters to execute a multi-model debate.
type RunRequest struct {
	SessionID       string
	Topic           string
	Context         string
	HostPosition    string
	GitDiff         string
	RepoDir         string
	ContextFiles    []string
	MaxContextRunes int
	Selection       *selector.Selection
	MaxRounds       int
	Criteria        []Criterion
	DraftsPerSeat   int
	MaxCostUSD      float64
}

// Engine orchestrates the three-phase debate state machine.
type Engine struct {
	gateway           magpie.Gateway
	store             SessionStore
	fastCallTimeout   time.Duration
	deepCallTimeout   time.Duration
	heartbeatInterval time.Duration
	maxContextRunes   int
	customMaxContext  bool
	nowFn             func() time.Time
	signingKey        ed25519.PrivateKey
}

// EngineOption customizes Engine behavior (primarily timeouts/clock for testing).
type EngineOption func(*Engine)

// WithSigningKey enables automatic Ed25519 signing of completed sessions.
func WithSigningKey(key ed25519.PrivateKey) EngineOption {
	return func(e *Engine) { e.signingKey = key }
}

// WithCallTimeouts overrides per-model-call timeouts for fast and deep modes.
func WithCallTimeouts(fast, deep time.Duration) EngineOption {
	return func(e *Engine) {
		if fast > 0 {
			e.fastCallTimeout = fast
		}
		if deep > 0 {
			e.deepCallTimeout = deep
		}
	}
}

// WithHeartbeatInterval overrides the periodic progress keepalive interval during long model calls.
// Set <= 0 to disable periodic heartbeats.
func WithHeartbeatInterval(d time.Duration) EngineOption {
	return func(e *Engine) {
		e.heartbeatInterval = d
	}
}

// WithMaxContextRunes overrides the context length guard (defaults to DefaultMaxContextRunes in fast mode
// and DefaultDeepMaxContextRunes in deep mode).
func WithMaxContextRunes(n int) EngineOption {
	return func(e *Engine) {
		e.maxContextRunes = n
		e.customMaxContext = true
	}
}

// WithClock overrides the clock used for timestamps (useful for deterministic tests).
func WithClock(fn func() time.Time) EngineOption {
	return func(e *Engine) {
		if fn != nil {
			e.nowFn = fn
		}
	}
}

// NewEngine creates a debate Engine backed by a Magpie gateway and optional SessionStore.
func NewEngine(gw magpie.Gateway, store SessionStore, opts ...EngineOption) *Engine {
	e := &Engine{
		gateway:           gw,
		store:             store,
		fastCallTimeout:   defaultFastCallTimeout,
		deepCallTimeout:   defaultDeepCallTimeout,
		heartbeatInterval: defaultHeartbeatInterval,
		maxContextRunes:   DefaultMaxContextRunes,
		nowFn:             time.Now,
	}
	for _, opt := range opts {
		opt(e)
	}
	return e
}

// AsyncRunTimeout computes a safe upper-bound context timeout for an async debate session
// based on remaining rounds, concurrency waves (ceil(seats/6)), per-mode call timeout,
// and judge candidate fallback headroom, clamped to [15m, 60m].
func (e *Engine) AsyncRunTimeout(session *Session) time.Duration {
	if session == nil {
		return minAsyncRunTimeout
	}
	plannedRounds := session.MaxRounds - len(session.Rounds)
	if plannedRounds < 1 {
		plannedRounds = 1
	}
	seats := len(session.Seats)
	if seats < 1 {
		seats = 1
	}
	waves := (seats + maxConcurrentSeats - 1) / maxConcurrentSeats
	callTimeout := e.callTimeoutForMode(session.Mode)
	judgeTries := len(buildJudgeCandidates(session))
	if judgeTries < 1 {
		judgeTries = 1
	}
	if judgeTries > 4 {
		judgeTries = 4
	}
	budget := time.Duration(plannedRounds*waves+judgeTries)*callTimeout + 2*time.Minute
	if budget < minAsyncRunTimeout {
		return minAsyncRunTimeout
	}
	if budget > maxAsyncRunTimeout {
		return maxAsyncRunTimeout
	}
	return budget
}

// ContextBudgetForModel returns the comfortable context rune budget for one specific model
// based on its own Magpie context_window, so large-window models (200k-1M) read complete code
// without being dragged down by any smaller-window participant in the same session.
func (e *Engine) ContextBudgetForModel(windowTokens int, mode string) int {
	if e.customMaxContext {
		return e.maxContextRunes
	}
	if selector.NormalizeMode(mode) == selector.ModeDeep {
		switch {
		case windowTokens >= 400_000:
			return 160_000
		case windowTokens >= 180_000:
			return 96_000
		case windowTokens >= 100_000:
			return 64_000
		case windowTokens > 0:
			budget := windowTokens / 2
			if budget < 8_000 {
				return 8_000
			}
			if budget > 40_000 {
				return 40_000
			}
			return budget
		default:
			return DefaultDeepMaxContextRunes
		}
	}

	switch {
	case windowTokens >= 400_000:
		return 48_000
	case windowTokens >= 128_000:
		return 32_000
	case windowTokens > 0 && windowTokens < 48_000:
		budget := windowTokens / 3
		if budget < 6_000 {
			return 6_000
		}
		return budget
	default:
		return e.maxContextRunes
	}
}

// ContextBudgetForSelection computes the session ingestion budget from the STRONGEST
// (largest context_window) participating model so high-capacity models operate at full
// visibility; smaller-window seats are trimmed individually at call time instead of
// blindfolding the whole council.
func (e *Engine) ContextBudgetForSelection(sel *selector.Selection, override int) int {
	if override > 0 {
		if override > 240_000 {
			return 240_000
		}
		return override
	}
	if e.customMaxContext {
		return e.maxContextRunes
	}
	mode := selector.ModeFast
	maxCtxTokens := 0
	if sel != nil {
		mode = selector.NormalizeMode(sel.Mode)
		for _, seat := range sel.Seats {
			if seat.ContextWindow > maxCtxTokens {
				maxCtxTokens = seat.ContextWindow
			}
		}
		if sel.Judge.ContextWindow > maxCtxTokens {
			maxCtxTokens = sel.Judge.ContextWindow
		}
	}
	return e.ContextBudgetForModel(maxCtxTokens, mode)
}

func (e *Engine) contextForModel(rawCtx string, windowTokens int, mode string) string {
	trimmed := strings.TrimSpace(rawCtx)
	if trimmed == "" || windowTokens <= 0 {
		return trimmed
	}
	limit := e.ContextBudgetForModel(windowTokens, mode)
	if limit <= 0 || utf8.RuneCountInString(trimmed) <= limit {
		return trimmed
	}
	return sliceRunesHeadTail(trimmed, limit)
}

// LoadContinuationContextFiles loads additional context files for a continuation session
// under the session's model-aware context budget and updates session file telemetry.
func (e *Engine) LoadContinuationContextFiles(session *Session, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", nil
	}
	budget := 0
	if session != nil {
		budget = session.ContextBudgetRunes / 2
		if budget <= 0 {
			sel := &selector.Selection{Mode: session.Mode, Seats: session.Seats, Judge: session.Judge}
			budget = e.ContextBudgetForSelection(sel, 0) / 2
		}
	}
	fileText, details, trunc, err := LoadContextFilesWithBudget(paths, budget)
	if err != nil {
		return "", err
	}
	if session != nil {
		for _, d := range details {
			session.ContextFiles = append(session.ContextFiles, d.Path)
			session.ContextFileDetails = append(session.ContextFileDetails, d)
		}
		if trunc {
			session.ContextTruncated = true
		}
	}
	return fileText, nil
}

// NewInitialSession creates a persisted-ready "running" Session before execution begins.
func (e *Engine) NewInitialSession(req RunRequest) (*Session, error) {
	if strings.TrimSpace(req.Topic) == "" {
		return nil, errors.New("debate topic is required")
	}
	if req.Selection == nil || len(req.Selection.Seats) == 0 {
		return nil, errors.New("debate selection with at least one seat is required")
	}
	if req.MaxCostUSD < 0 || math.IsNaN(req.MaxCostUSD) || math.IsInf(req.MaxCostUSD, 0) {
		return nil, errors.New("max cost must be a finite non-negative USD amount (0 = unlimited)")
	}

	now := e.nowFn().UTC()
	sid := strings.TrimSpace(req.SessionID)
	if sid == "" {
		sid = NewSessionID(now)
	}
	mode := selector.NormalizeMode(req.Selection.Mode)
	maxRounds := NormalizeMaxRounds(mode, req.MaxRounds)
	ctxBudget := e.ContextBudgetForSelection(req.Selection, req.MaxContextRunes)

	userCtx := strings.TrimSpace(req.Context)
	var loadedFiles []string
	var fileDetails []ContextFileInfo
	filesTruncated := false

	if len(req.ContextFiles) > 0 {
		fileBudget := 0
		if ctxBudget > 0 {
			// Single-pass budget split: reserve user context first (at most half of ctxBudget),
			// then allocate the exact remaining runes to attached files without upward inflation.
			userRunes := utf8.RuneCountInString(userCtx)
			if userRunes > ctxBudget/2 {
				userCtx = sliceRunes(userCtx, ctxBudget/2)
				filesTruncated = true
				userRunes = utf8.RuneCountInString(userCtx)
			}
			fileBudget = ctxBudget - userRunes - 16
			if fileBudget < 0 {
				fileBudget = 0
			}
		}
		fileText, details, trunc, err := LoadContextFilesWithBudget(req.ContextFiles, fileBudget)
		if err != nil {
			return nil, err
		}
		fileDetails = details
		if trunc {
			filesTruncated = true
		}
		for _, d := range details {
			loadedFiles = append(loadedFiles, d.Path)
		}
		if fileText != "" {
			if userCtx != "" {
				userCtx += "\n\n"
			}
			userCtx += fileText
		}
	}
	var gitDiffSpec string
	if strings.TrimSpace(req.GitDiff) != "" {
		diffRes, dErr := LoadGitDiff(context.Background(), req.RepoDir, req.GitDiff)
		if dErr != nil {
			return nil, dErr
		}
		gitDiffSpec = diffRes.Spec
		if diffRes.Truncated {
			filesTruncated = true
		}
		if block := diffRes.Formatted(); block != "" {
			if userCtx != "" {
				userCtx += "\n\n"
			}
			userCtx += block
		}
	}
	cleanCtx, truncated := sanitizeContext(userCtx, ctxBudget)
	if filesTruncated {
		truncated = true
	}

	providerName := req.Selection.Provider
	if strings.TrimSpace(req.Selection.ResolvedProvider) != "" {
		providerName = req.Selection.ResolvedProvider
	}

	session := &Session{
		ID:                 sid,
		Status:             SessionRunning,
		Topic:              strings.TrimSpace(req.Topic),
		Context:            cleanCtx,
		HostPosition:       strings.TrimSpace(req.HostPosition),
		GitDiffSpec:        gitDiffSpec,
		ContextFiles:       loadedFiles,
		ContextFileDetails: fileDetails,
		ContextBudgetRunes: ctxBudget,
		ContextTruncated:   truncated,
		Provider:           providerName,
		Mode:               mode,
		Preset:             selector.NormalizePreset(req.Selection.Preset),
		CostPreference:     req.Selection.CostPreference,
		MaxRounds:          maxRounds,
		Criteria:           append([]Criterion(nil), req.Criteria...),
		DraftsPerSeat:      NormalizeDrafts(req.DraftsPerSeat),
		MaxCostUSD:         normalizeMaxCost(req.MaxCostUSD),
		CurrentRound:       0,
		ProgressMessage:    fmt.Sprintf("Initialized %d seats (%s mode, up to %d rounds)", len(req.Selection.Seats), mode, maxRounds),
		Seats:              append([]selector.SeatConfig(nil), req.Selection.Seats...),
		Judge:              req.Selection.Judge,
		ReusedFallback:     req.Selection.ReusedFallback,
		FilteredByQuota:    req.Selection.FilteredByQuota,
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	return session, nil
}

// PrepareContinuation mutates a loaded Session to prepare additional follow-up cross-examination rounds.
func (e *Engine) PrepareContinuation(session *Session, followUp string, additionalRounds int) error {
	if session == nil {
		return errors.New("existing session is required for continuation")
	}
	if locker, ok := e.store.(SessionLocker); ok && locker.IsSessionLocked(session.ID) {
		return fmt.Errorf("session %q is still running in another process; wait for completion before continuing", session.ID)
	}
	if session.Status == SessionRunning {
		// If a session locker is available and the lock is NOT held, the previous runner died;
		// still require non-running status when no locker is present.
		if locker, ok := e.store.(SessionLocker); !ok || locker.IsSessionLocked(session.ID) {
			return fmt.Errorf("session %q is still running; wait for completion before continuing", session.ID)
		}
	}
	if len(session.Rounds) == 0 || len(session.Seats) == 0 {
		return fmt.Errorf("session %q has no completed opening round to continue from", session.ID)
	}
	if len(session.Rounds) >= maxTotalSessionRounds {
		return fmt.Errorf("session %q has already reached the maximum total round limit (%d); start a new session with a condensed summary", session.ID, maxTotalSessionRounds)
	}
	if additionalRounds <= 0 {
		additionalRounds = 2
	}
	if additionalRounds > 5 {
		additionalRounds = 5
	}
	if len(session.Rounds)+additionalRounds > maxTotalSessionRounds {
		additionalRounds = maxTotalSessionRounds - len(session.Rounds)
	}
	fu := strings.TrimSpace(followUp)
	if fu != "" {
		session.FollowUps = append(session.FollowUps, fu)
	}
	session.MaxRounds = len(session.Rounds) + additionalRounds
	session.Status = SessionRunning
	session.Error = ""
	session.CompletedAt = nil
	session.UpdatedAt = e.nowFn().UTC()
	session.ProgressMessage = fmt.Sprintf("Continuing session from Round %d (+%d rounds)", len(session.Rounds), additionalRounds)
	return nil
}

// Run executes the entire debate lifecycle from Round 1.
func (e *Engine) Run(ctx context.Context, req RunRequest, onProgress ProgressCallback) (*Session, error) {
	session, err := e.NewInitialSession(req)
	if err != nil {
		return nil, err
	}
	return e.RunSession(ctx, session, onProgress)
}

// ContinueSession resumes an existing persisted Session with an optional follow-up constraint/question.
func (e *Engine) ContinueSession(ctx context.Context, session *Session, followUp string, additionalRounds int, onProgress ProgressCallback) (*Session, error) {
	if err := e.PrepareContinuation(session, followUp, additionalRounds); err != nil {
		return nil, err
	}
	return e.runSessionLoop(ctx, session, followUp, onProgress, true)
}

// RunSession executes a pre-initialized Session and acquires the per-session execution lock.
func (e *Engine) RunSession(ctx context.Context, session *Session, onProgress ProgressCallback) (*Session, error) {
	pendingFollowUp := ""
	if len(session.Rounds) > 0 && len(session.FollowUps) > 0 {
		pendingFollowUp = session.FollowUps[len(session.FollowUps)-1]
	}
	return e.runSessionLoop(ctx, session, pendingFollowUp, onProgress, true)
}

// RunSessionLocked executes a pre-initialized Session when the caller already holds TryLockSession
// (used by async MCP/WebUI handlers so concurrent requests fail fast before spawning goroutines).
func (e *Engine) RunSessionLocked(ctx context.Context, session *Session, onProgress ProgressCallback) (*Session, error) {
	pendingFollowUp := ""
	if len(session.Rounds) > 0 && len(session.FollowUps) > 0 {
		pendingFollowUp = session.FollowUps[len(session.FollowUps)-1]
	}
	return e.runSessionLoop(ctx, session, pendingFollowUp, onProgress, false)
}

type progressDispatcher struct {
	mu     sync.Mutex
	cond   *sync.Cond
	queue  []queuedProgress
	closed bool
	done   chan struct{}
}

type queuedProgress struct {
	ev        ProgressEvent
	keepalive bool
}

func newProgressDispatcher(cb ProgressCallback) *progressDispatcher {
	if cb == nil {
		return nil
	}
	d := &progressDispatcher{done: make(chan struct{})}
	d.cond = sync.NewCond(&d.mu)
	go func() {
		defer close(d.done)
		for {
			d.mu.Lock()
			for len(d.queue) == 0 && !d.closed {
				d.cond.Wait()
			}
			if len(d.queue) == 0 && d.closed {
				d.mu.Unlock()
				return
			}
			item := d.queue[0]
			d.queue = d.queue[1:]
			d.mu.Unlock()
			cb(item.ev)
		}
	}()
	return d
}

func (d *progressDispatcher) Enqueue(ev ProgressEvent, keepalive bool) {
	if d == nil {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	// Coalesce pending keepalives if a slow MCP transport backs up; never drop milestones.
	if keepalive && len(d.queue) > 0 && d.queue[len(d.queue)-1].keepalive {
		d.queue[len(d.queue)-1] = queuedProgress{ev: ev, keepalive: true}
		d.cond.Signal()
		d.mu.Unlock()
		return
	}
	if keepalive && len(d.queue) >= 32 {
		d.mu.Unlock()
		return
	}
	d.queue = append(d.queue, queuedProgress{ev: ev, keepalive: keepalive})
	d.cond.Signal()
	d.mu.Unlock()
}

func (d *progressDispatcher) Close() {
	if d == nil {
		return
	}
	d.mu.Lock()
	d.closed = true
	d.cond.Broadcast()
	d.mu.Unlock()
	<-d.done
}

func (e *Engine) runSessionLoop(ctx context.Context, session *Session, followUp string, onProgress ProgressCallback, acquireLock bool) (*Session, error) {
	if acquireLock {
		if locker, ok := e.store.(SessionLocker); ok {
			unlock, err := locker.TryLockSession(session.ID)
			if err != nil {
				return session, err
			}
			defer unlock()
		}
	}

	runStarted := e.nowFn()
	startRound := len(session.Rounds) + 1
	plannedRounds := session.MaxRounds - len(session.Rounds)
	if plannedRounds < 1 {
		plannedRounds = 1
		session.MaxRounds = len(session.Rounds) + 1
	}

	totalSteps := float64(plannedRounds*len(session.Seats) + 1)
	var completedSteps atomic.Int64
	var progressMu sync.Mutex
	var persistMu sync.Mutex
	var persistSeq uint64
	var lastPersistedSeq uint64
	lastProgress := -1.0

	dispatcher := newProgressDispatcher(onProgress)
	defer dispatcher.Close()

	// persistSnapshot deep-clones the Session under progressMu, then performs disk I/O
	// outside progressMu under a dedicated persistMu so slow disks never block seat callbacks.
	persistSnapshot := func(full bool) error {
		if e.store == nil {
			return nil
		}
		progressMu.Lock()
		persistSeq++
		seq := persistSeq
		snap := session.Clone()
		progressMu.Unlock()

		persistMu.Lock()
		defer persistMu.Unlock()
		if !full && seq < lastPersistedSeq {
			return nil
		}

		var (
			path string
			err  error
		)
		if !full {
			if cpStore, ok := e.store.(CheckpointStore); ok {
				path, err = cpStore.SaveCheckpoint(snap)
			} else {
				path, err = e.store.Save(snap)
			}
		} else {
			path, err = e.store.Save(snap)
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "[council] warning: failed to persist session %s: %v\n", session.ID, err)
			return err
		}
		if seq > lastPersistedSeq {
			lastPersistedSeq = seq
		}
		if path != "" || snap.ReportHTMLPath != "" {
			progressMu.Lock()
			if path != "" {
				session.TranscriptPath = path
			}
			if snap.ReportHTMLPath != "" {
				session.ReportHTMLPath = snap.ReportHTMLPath
			}
			progressMu.Unlock()
		}
		return nil
	}

	failAndPersist := func(runErr error) (*Session, error) {
		// A cancelled run is not a broken debate: the operator stopped it. Deadline
		// exceeded stays a failure, because a timeout is the system giving up.
		cancelled := errors.Is(runErr, context.Canceled)
		progressMu.Lock()
		if cancelled {
			session.Status = SessionCancelled
		} else {
			session.Status = SessionFailed
		}
		if IsBudgetExceeded(runErr) {
			session.BudgetExceeded = true
		}
		session.Error = truncateRunes(redactSecrets(runErr.Error()), maxStoredErrorRunes)
		if cancelled {
			session.ProgressMessage = "Cancelled: " + session.Error
		} else {
			session.ProgressMessage = "Failed: " + session.Error
		}
		session.TotalDurationMs += e.nowFn().Sub(runStarted).Milliseconds()
		session.recomputeTotals()
		session.UpdatedAt = e.nowFn().UTC()
		progressMu.Unlock()
		_ = persistSnapshot(true)
		return session, runErr
	}

	if err := session.initBudget(); err != nil {
		return failAndPersist(err)
	}

	emit := func(stepDelta int64, msg string, keepalive bool) {
		if stepDelta > 0 {
			completedSteps.Add(stepDelta)
		}
		progressMu.Lock()
		session.ProgressMessage = msg
		session.UpdatedAt = e.nowFn().UTC()

		cur := float64(completedSteps.Load())
		if keepalive {
			maxBeforeNext := math.Min(cur+0.9, totalSteps-0.05)
			next := lastProgress + 0.05
			if next < cur {
				next = cur + 0.05
			}
			if next > maxBeforeNext {
				next = maxBeforeNext
			}
			cur = math.Round(next*100) / 100
		} else if cur <= lastProgress && lastProgress < totalSteps-0.05 {
			cur = math.Round(math.Min(lastProgress+0.01, totalSteps-0.05)*100) / 100
		}
		if cur > totalSteps {
			cur = totalSteps
		}
		lastProgress = cur
		// Enqueue in-memory while holding progressMu so FIFO order matches monotonic cur;
		// actual onProgress callback runs completely lock-free on the dispatcher goroutine.
		dispatcher.Enqueue(ProgressEvent{
			Progress: cur,
			Total:    totalSteps,
			Message:  msg,
		}, keepalive)
		progressMu.Unlock()
	}

	startHeartbeat := func(parent context.Context, msgFn func() string) func() {
		if onProgress == nil || e.heartbeatInterval <= 0 {
			return func() {}
		}
		hbCtx, cancel := context.WithCancel(parent)
		done := make(chan struct{})
		go func() {
			defer close(done)
			ticker := time.NewTicker(e.heartbeatInterval)
			defer ticker.Stop()
			for {
				select {
				case <-hbCtx.Done():
					return
				case <-ticker.C:
					emit(0, msgFn(), true)
				}
			}
		}()
		return func() {
			cancel()
			<-done
		}
	}

	// Reconstruct last active stance per seat from any historical rounds (for continuation sessions).
	lastActiveBySeat := make(map[string]*Statement, len(session.Seats))
	for _, r := range session.Rounds {
		for i := range r.Statements {
			st := &r.Statements[i]
			if !st.Absent {
				cp := *st
				lastActiveBySeat[st.SeatLabel] = &cp
			}
		}
	}

	var startMsg string
	if startRound == 1 {
		startMsg = fmt.Sprintf("Round 1/%d: starting blind opening across %d participants", session.MaxRounds, len(session.Seats))
	} else {
		startMsg = fmt.Sprintf("Round %d/%d: continuing debate with follow-up across %d participants", startRound, session.MaxRounds, len(session.Seats))
	}
	emit(0, startMsg, false)
	_ = persistSnapshot(true)

	stopReason := "max_rounds_reached"
	var latestBorda map[string]int

	for roundNum := startRound; roundNum <= session.MaxRounds; roundNum++ {
		if err := ctx.Err(); err != nil {
			return failAndPersist(fmt.Errorf("debate cancelled before round %d: %w", roundNum, err))
		}

		progressMu.Lock()
		session.CurrentRound = roundNum
		progressMu.Unlock()
		roundStarted := e.nowFn().UTC()
		phase := PhaseCrossExamination
		if roundNum == 1 {
			phase = PhaseBlindOpening
		}
		roundFollowUp := ""
		if roundNum == startRound && startRound > 1 {
			roundFollowUp = strings.TrimSpace(followUp)
		}

		// Snapshot previous round & last active stances BEFORE appending the in-progress round.
		var prevRound RoundRecord
		if len(session.Rounds) > 0 {
			prevRound = session.Rounds[len(session.Rounds)-1]
			prevRound.Statements = append([]Statement(nil), prevRound.Statements...)
		}
		activeSnapshot := make(map[string]*Statement, len(lastActiveBySeat))
		for k, v := range lastActiveBySeat {
			activeSnapshot[k] = v
		}

		// Pre-populate placeholder statements and append the active round so live viewers
		// (like the Magpie Council sidebar page) see each seat stream in immediately as it finishes.
		statements := make([]Statement, len(session.Seats))
		for i, seat := range session.Seats {
			statements[i] = Statement{
				SeatLabel:    seat.Label,
				Persona:      seat.Persona,
				PersonaTitle: seat.PersonaTitle,
				ModelID:      seat.ModelID,
				Round:        roundNum,
			}
		}

		progressMu.Lock()
		session.Rounds = append(session.Rounds, RoundRecord{
			Number:     roundNum,
			Phase:      phase,
			FollowUp:   roundFollowUp,
			Statements: statements,
			StartedAt:  roundStarted,
		})
		roundIdx := len(session.Rounds) - 1
		progressMu.Unlock()
		_ = persistSnapshot(false)

		var roundFinished atomic.Int64
		totalSeats := int64(len(session.Seats))
		stopHB := startHeartbeat(ctx, func() string {
			pending := totalSeats - roundFinished.Load()
			if pending < 0 {
				pending = 0
			}
			return fmt.Sprintf("Round %d/%d: waiting on %d/%d participants...", roundNum, session.MaxRounds, pending, totalSeats)
		})

		var g errgroup.Group
		g.SetLimit(maxConcurrentSeats)
		for idx, seat := range session.Seats {
			idx, seat := idx, seat
			g.Go(func() error {
				seatCtx := e.contextForModel(session.Context, seat.ContextWindow, session.Mode)
				var msgs []magpie.ChatMessage
				if roundNum == 1 {
					msgs = buildOpeningMessages(seat, session.Topic, seatCtx, session.Mode)
				} else {
					msgs = buildCrossExamMessages(seat, session.Topic, seatCtx, session.Mode, roundNum, session.MaxRounds, prevRound, activeSnapshot, roundFollowUp)
				}

				st, seatErr := e.callSeat(ctx, session, seat, idx, roundNum, phase, msgs)
				if seatErr != nil {
					return seatErr
				}
				roundFinished.Add(1)

				statusNote := "finished"
				if st.Absent {
					statusNote = "absent (failed/timeout)"
				} else if phase == PhaseCrossExamination {
					statusNote = fmt.Sprintf("finished [%s]", st.Status)
				}

				// Record completed seat under progressMu, emit ordered progress, and persist checkpoint
				// OUTSIDE progressMu so session.json always reflects the latest seat & progress_message.
				seatMsg := fmt.Sprintf("Round %d/%d: %s %s", roundNum, session.MaxRounds, seat.Label, statusNote)
				progressMu.Lock()
				session.Rounds[roundIdx].Statements[idx] = st
				if !st.Absent {
					session.Rounds[roundIdx].ActiveCount++
					switch st.Status {
					case StatusConverge:
						session.Rounds[roundIdx].ConvergedCount++
					case StatusDeadlock:
						session.Rounds[roundIdx].DeadlockCount++
					}
				}
				session.ProgressMessage = seatMsg
				session.UpdatedAt = e.nowFn().UTC()
				progressMu.Unlock()

				emit(1, seatMsg, false)
				_ = persistSnapshot(false)
				return nil
			})
		}
		if err := g.Wait(); err != nil {
			stopHB()
			return failAndPersist(err)
		}
		stopHB()

		if err := ctx.Err(); err != nil {
			return failAndPersist(fmt.Errorf("debate cancelled during round %d: %w", roundNum, err))
		}

		progressMu.Lock()
		rec := &session.Rounds[roundIdx]
		rec.EndedAt = e.nowFn().UTC()
		rec.ActiveCount = 0
		rec.ConvergedCount = 0
		rec.DeadlockCount = 0
		for i := range rec.Statements {
			st := &rec.Statements[i]
			session.TotalPromptTokens += st.PromptTokens
			session.TotalCompletionTokens += st.CompletionTokens
			session.EstimatedCostUSD += st.EstimatedCostUSD
			if !st.Absent {
				rec.ActiveCount++
				cp := *st
				lastActiveBySeat[st.SeatLabel] = &cp
				switch st.Status {
				case StatusConverge:
					rec.ConvergedCount++
				case StatusDeadlock:
					rec.DeadlockCount++
				}
			}
		}

		if phase == PhaseCrossExamination {
			rec.BordaScores = computeBordaScores(session.Seats, rec.Statements)
			if len(rec.BordaScores) > 0 {
				latestBorda = rec.BordaScores
			}
		}
		activeCount := rec.ActiveCount
		convergedCount := rec.ConvergedCount
		deadlockCount := rec.DeadlockCount
		stmtCount := len(rec.Statements)
		stmtErrors := collectErrors(rec.Statements)
		progressMu.Unlock()

		if activeCount == 0 {
			if roundNum == 1 {
				return failAndPersist(fmt.Errorf("all %d participants failed in Round 1: %s", stmtCount, stmtErrors))
			}
			stopReason = "all_seats_absent"
			progressMu.Lock()
			session.Rounds[roundIdx].EarlyStopReason = stopReason
			progressMu.Unlock()
			_ = persistSnapshot(true)
			break
		}

		// Convergence / deadlock check from Round 2 onward (including the final round).
		quorumMet := len(session.Seats) <= 1 || activeCount >= MinimumQuorum(len(session.Seats))
		if !quorumMet {
			if roundNum == session.MaxRounds {
				stopReason = "quorum_not_met"
			}
		} else if roundNum >= 2 {
			stopVotes := convergedCount + deadlockCount
			supermajority := stopVotes*3 >= activeCount*2
			if supermajority {
				if roundNum < session.MaxRounds {
					if convergedCount >= deadlockCount {
						stopReason = "early_stop_converged"
					} else {
						stopReason = "early_stop_deadlock"
					}
					progressMu.Lock()
					session.Rounds[roundIdx].EarlyStopReason = stopReason
					progressMu.Unlock()
					_ = persistSnapshot(true)
					emit(0, fmt.Sprintf("Round %d/%d: early stop triggered (%s: %d/%d active seats)", roundNum, session.MaxRounds, stopReason, stopVotes, activeCount), false)
					break
				}
				if convergedCount >= deadlockCount {
					stopReason = "converged"
				} else {
					stopReason = "deadlock"
				}
			} else if roundNum == session.MaxRounds {
				stopReason = "max_rounds_reached"
			}
		} else if roundNum == session.MaxRounds {
			stopReason = "single_round_completed"
		}

		_ = persistSnapshot(true)
	}

	// Final phase: Judge convergence. Persist checkpoint immediately so live UI viewers
	// transition smoothly from the final round into the live Judging indicator.
	emit(0, fmt.Sprintf("Judging: synthesizing final verdict with %s", session.Judge.ModelID), false)
	_ = persistSnapshot(false)
	stopJudgeHB := startHeartbeat(ctx, func() string {
		return fmt.Sprintf("Judging: waiting on %s...", session.Judge.ModelID)
	})
	verdict, judgeUsage, judgeCost, judgeErr := e.synthesizeVerdict(ctx, session, stopReason, latestBorda)
	stopJudgeHB()
	if judgeErr != nil {
		return failAndPersist(judgeErr)
	}
	if err := ctx.Err(); err != nil && verdict == nil {
		return failAndPersist(fmt.Errorf("debate cancelled during judging: %w", err))
	}

	now := e.nowFn().UTC()
	progressMu.Lock()
	session.TotalPromptTokens += judgeUsage.PromptTokens
	session.TotalCompletionTokens += judgeUsage.CompletionTokens
	session.EstimatedCostUSD += judgeCost
	session.JudgeCostUSD = judgeCost
	session.TotalDurationMs += e.nowFn().Sub(runStarted).Milliseconds()
	session.Verdict = verdict
	enrichVerdict(session, verdict, judgeCost)
	session.Status = SessionCompleted
	session.CompletedAt = &now
	session.UpdatedAt = now
	session.ProgressMessage = fmt.Sprintf("Completed in %d round(s) (%s)", len(session.Rounds), stopReason)
	finalMsg := session.ProgressMessage
	progressMu.Unlock()

	if len(e.signingKey) > 0 {
		if err := SignSession(session, e.signingKey); err != nil {
			return failAndPersist(err)
		}
	} else if session.Signature != nil {
		// A continuation changed the payload; an old signature is no longer valid.
		session.Signature = nil
	}

	if err := persistSnapshot(true); err != nil {
		return session, fmt.Errorf("persist completed session %s: %w", session.ID, err)
	}

	dispatcher.Enqueue(ProgressEvent{
		Progress: totalSteps,
		Total:    totalSteps,
		Message:  finalMsg,
	}, false)
	return session, nil
}

func (e *Engine) callSeat(ctx context.Context, session *Session, seat selector.SeatConfig, seatIdx, roundNum int, phase string, msgs []magpie.ChatMessage) (Statement, error) {
	st := Statement{
		SeatLabel:    seat.Label,
		Persona:      seat.Persona,
		PersonaTitle: seat.PersonaTitle,
		ModelID:      seat.ModelID,
		Round:        roundNum,
	}

	callTimeout := e.callTimeoutForMode(session.Mode)
	temp := seat.Temperature
	seatSessID := seatSessionID(session.ID, seatIdx)
	maxTokens := maxTokensForSeat(seat, session.Mode)
	drafts := 1
	if phase == PhaseBlindOpening {
		drafts = NormalizeDrafts(session.DraftsPerSeat)
	}

	var totalUsage magpie.Usage
	var totalCached int
	var totalCost float64
	var totalDuration int64
	var lastErr error
	contents := make([]string, 0, drafts)
	servedModel := ""

	budget := session.budgetGuard()
	for i := 0; i < drafts; i++ {
		if ctx.Err() != nil {
			break
		}
		reserved := 0.0
		if budget.Enabled() {
			estimate, ok := estimateMessagesCost(seat.Pricing, msgs, maxTokens)
			if !ok {
				return st, fmt.Errorf("cost budget: no usable USD pricing for seat %s (%s)", seat.Label, seat.ModelID)
			}
			if err := budget.Reserve(estimate, fmt.Sprintf("round %d seat %s", roundNum, seat.Label)); err != nil {
				return st, err
			}
			reserved = estimate
		}
		callCtx, cancel := context.WithTimeout(ctx, callTimeout)
		start := e.nowFn()
		resp, err := e.gateway.ChatCompletion(callCtx, magpie.ChatRequest{
			Model:           seat.ModelID,
			Messages:        msgs,
			Temperature:     &temp,
			MaxTokens:       maxTokens,
			ReasoningEffort: seat.ReasoningEffort,
			FastFallback:    session.Mode == selector.ModeFast,
		}, seatSessID)
		totalDuration += e.nowFn().Sub(start).Milliseconds()
		cancel()
		callCost := 0.0
		if resp != nil {
			callCost = estimateSeatCost(seat, resp.Usage)
		}
		if reserved > 0 {
			budget.Settle(reserved, callCost)
		}
		totalCost += callCost
		if err != nil {
			lastErr = err
			continue
		}
		content := resp.FirstContent()
		if strings.TrimSpace(content) == "" {
			lastErr = errors.New("empty completion content")
			continue
		}
		contents = append(contents, content)
		servedModel = resp.Model
		totalUsage.PromptTokens += resp.Usage.PromptTokens
		totalUsage.CompletionTokens += resp.Usage.CompletionTokens
		totalCached += resp.Usage.CacheReadTokens()
	}

	if len(contents) == 0 {
		st.Absent = true
		st.Status = StatusAbsent
		if lastErr != nil {
			st.Error = truncateRunes(formatCallError(lastErr, callTimeout), maxStoredErrorRunes)
		} else {
			st.Error = "no completion content"
		}
		st.DurationMs = totalDuration
		st.EstimatedCostUSD = totalCost
		return st, nil
	}

	selected := 0
	reason := ""
	if len(contents) > 1 {
		idx, why, usage, cost, cached, dur, err := e.selectDraft(ctx, session, seat, seatSessID, contents)
		if err != nil {
			return st, err
		}
		selected = idx
		reason = why
		totalUsage.PromptTokens += usage.PromptTokens
		totalUsage.CompletionTokens += usage.CompletionTokens
		totalCached += cached
		totalCost += cost
		totalDuration += dur
	}

	st.DurationMs = totalDuration
	st.ServedModel, st.FailoverTries = e.inspectRoute(ctx, seatSessID, servedModel)
	st.PromptTokens = totalUsage.PromptTokens
	st.CompletionTokens = totalUsage.CompletionTokens
	st.CachedPromptTokens = totalCached
	st.EstimatedCostUSD = totalCost
	if len(contents) > 1 {
		st.DraftCount = len(contents)
		st.SelectedDraft = selected + 1
		st.DraftReason = reason
		st.Drafts = make([]string, len(contents))
		for i, content := range contents {
			st.Drafts[i] = truncateRunes(content, maxDraftRunes)
		}
	}

	if phase == PhaseBlindOpening {
		parseOpeningStatement(contents[selected], &st)
	} else {
		parseCrossExamStatement(contents[selected], &st)
	}
	return st, nil
}

// selectDraft asks the same seat model to pick its strongest opening draft,
// with a one-line rationale. The selector call reuses the seat's Magpie session
// for prompt-cache affinity and is counted in the statement's usage/cost.
func (e *Engine) selectDraft(ctx context.Context, session *Session, seat selector.SeatConfig, seatSessID string, drafts []string) (int, string, magpie.Usage, float64, int, int64, error) {
	temp := 0.1
	callTimeout := e.callTimeoutForMode(session.Mode)
	msgs := buildDraftSelectionMessages(seat, session.Topic, drafts)
	maxTokens := clampMaxTokens(768, seat.MaxOutputTokens)
	budget := session.budgetGuard()
	reserved := 0.0
	if budget.Enabled() {
		estimate, ok := estimateMessagesCost(seat.Pricing, msgs, maxTokens)
		if !ok {
			return 0, "", magpie.Usage{}, 0, 0, 0, fmt.Errorf("cost budget: no usable USD pricing for draft selector %s", seat.ModelID)
		}
		if err := budget.Reserve(estimate, fmt.Sprintf("draft selection for seat %s", seat.Label)); err != nil {
			return 0, "", magpie.Usage{}, 0, 0, 0, err
		}
		reserved = estimate
	}
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	start := e.nowFn()
	resp, err := e.gateway.ChatCompletion(callCtx, magpie.ChatRequest{
		Model:           seat.ModelID,
		Messages:        msgs,
		Temperature:     &temp,
		MaxTokens:       maxTokens,
		ReasoningEffort: seat.ReasoningEffort,
		FastFallback:    session.Mode == selector.ModeFast,
	}, seatSessID)
	dur := e.nowFn().Sub(start).Milliseconds()
	cancel()
	cost := 0.0
	if resp != nil {
		cost = estimateSeatCost(seat, resp.Usage)
	}
	if reserved > 0 {
		budget.Settle(reserved, cost)
	}
	if err != nil || resp == nil {
		return 0, "selector call failed; kept the first draft", magpie.Usage{}, 0, 0, dur, nil
	}
	idx, reason := parseDraftSelection(resp.FirstContent(), len(drafts))
	return idx, reason, resp.Usage, cost, resp.Usage.CacheReadTokens(), dur, nil
}

func buildDraftSelectionMessages(seat selector.SeatConfig, topic string, drafts []string) []magpie.ChatMessage {
	sys := "你是同一位参会者的草稿选择器。给定同一议题的多份草稿，选出证据最扎实、最可执行、最简洁的一份；不要因为篇幅更长、措辞更强势而选择它。只输出一个 JSON 对象：{\"index\": 1, \"reason\": \"一句话理由\"}。"
	var b strings.Builder
	fmt.Fprintf(&b, "## 议题\n%s\n", strings.TrimSpace(topic))
	fmt.Fprintf(&b, "\n## 参会席位\n%s（%s）\n", seat.Label, seat.PersonaTitle)
	for i, draft := range drafts {
		fmt.Fprintf(&b, "\n### 草稿 %d\n%s\n", i+1, truncateRunes(strings.TrimSpace(draft), maxDraftSelectionRunes))
	}
	return []magpie.ChatMessage{{Role: "system", Content: sys}, {Role: "user", Content: b.String()}}
}

func parseDraftSelection(raw string, total int) (int, string) {
	cleaned := stripThinkTags(raw)
	var payload struct {
		Index  int    `json:"index"`
		Reason string `json:"reason"`
	}
	if jsonStr, ok := extractBestJSONObject(cleaned, "index", "reason"); ok &&
		json.Unmarshal([]byte(jsonStr), &payload) == nil &&
		payload.Index >= 1 && payload.Index <= total {
		return payload.Index - 1, truncateRunes(strings.TrimSpace(payload.Reason), 300)
	}
	return 0, "selector returned no valid index; kept the first draft"
}

func estimateSeatCost(seat selector.SeatConfig, usage magpie.Usage) float64 {
	if seat.Pricing == nil {
		return 0
	}
	if cost, ok := seat.Pricing.EstimatedCostUSDWithCache(usage.PromptTokens, usage.CacheReadTokens(), usage.CompletionTokens); ok {
		return cost
	}
	return 0
}

func (e *Engine) synthesizeVerdict(ctx context.Context, session *Session, stopReason string, borda map[string]int) (*Verdict, magpie.Usage, float64, error) {
	candidates := buildJudgeCandidates(session)
	callTimeout := e.callTimeoutForMode(session.Mode)
	temp := 0.2
	judgeSessID := fmt.Sprintf("council-%s-judge", session.ID)
	budget := session.budgetGuard()

	var totalUsage magpie.Usage
	var totalCost float64
	var rawFallback *Verdict

	for _, cand := range candidates {
		if ctx.Err() != nil {
			return nil, totalUsage, totalCost, nil
		}
		judgeCtx := e.contextForModel(session.Context, cand.ContextWindow, session.Mode)
		msgs := buildJudgeMessages(session, judgeCtx, stopReason, borda)
		targetMax := 6144
		if cand.Reasoning {
			targetMax = 16384
		}
		maxTokens := clampMaxTokens(targetMax, cand.MaxOutputTokens)
		reserved := 0.0
		if budget.Enabled() {
			estimate, ok := estimateMessagesCost(cand.Pricing, msgs, maxTokens)
			if !ok {
				return nil, totalUsage, totalCost, fmt.Errorf("cost budget: no usable USD pricing for judge %s", cand.ModelID)
			}
			if err := budget.Reserve(estimate, "judge synthesis"); err != nil {
				return nil, totalUsage, totalCost, err
			}
			reserved = estimate
		}
		callCtx, cancel := context.WithTimeout(ctx, callTimeout)
		req := magpie.ChatRequest{
			Model:           cand.ModelID,
			Messages:        msgs,
			Temperature:     &temp,
			MaxTokens:       maxTokens,
			ReasoningEffort: cand.ReasoningEffort,
			FastFallback:    session.Mode == selector.ModeFast,
		}
		resp, err := e.gateway.ChatCompletion(callCtx, req, judgeSessID)
		cancel()
		callCost := 0.0
		if resp != nil {
			if cost, ok := cand.Pricing.EstimatedCostUSDWithCache(resp.Usage.PromptTokens, resp.Usage.CacheReadTokens(), resp.Usage.CompletionTokens); ok {
				callCost = cost
			}
		}
		if reserved > 0 {
			budget.Settle(reserved, callCost)
		}
		totalCost += callCost
		if err != nil {
			continue
		}
		totalUsage.PromptTokens += resp.Usage.PromptTokens
		totalUsage.CompletionTokens += resp.Usage.CompletionTokens
		totalUsage.TotalTokens += resp.Usage.TotalTokens

		served, _ := e.inspectRoute(ctx, judgeSessID, resp.Model)
		content := resp.FirstContent()
		if v, ok := parseJudgeVerdict(content, cand.ModelID, served, stopReason, borda); ok {
			v.Scores = cleanCriterionScores(v.Scores, session.Criteria)
			verifyClaimEvidence(session, v.Claims)
			return v, totalUsage, totalCost, nil
		}
		if rawFallback == nil && strings.TrimSpace(content) != "" {
			rawFallback = &Verdict{
				JudgeModel:       cand.ModelID,
				JudgeServedModel: served,
				Summary:          truncateRunes(stripThinkTags(content), 800),
				BordaScores:      cloneScoreMap(borda),
				StopReason:       stopReason,
				FallbackUsed:     true,
			}
		}
	}

	if rawFallback != nil {
		return rawFallback, totalUsage, totalCost, nil
	}
	v := buildDeterministicFallbackVerdict(session, stopReason)
	v.BordaScores = cloneScoreMap(borda)
	return v, totalUsage, totalCost, nil
}

func (e *Engine) inspectRoute(ctx context.Context, seatSessID, respModel string) (string, int) {
	served := strings.TrimSpace(respModel)
	ri, ok := e.gateway.(magpie.RouteInspector)
	if !ok {
		return served, 0
	}
	rCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	rr, err := ri.GetRoute(rCtx, seatSessID)
	if err != nil || rr == nil || rr.Route == nil {
		return served, 0
	}
	if rr.Route.Served != "" {
		served = rr.Route.Served
	} else if rr.Route.Model != "" {
		served = rr.Route.Model
	}
	failovers := 0
	if len(rr.Route.Tries) > 1 {
		failovers = len(rr.Route.Tries) - 1
	}
	return served, failovers
}

func seatSessionID(sessionID string, seatIdx int) string {
	if seatIdx >= 0 && seatIdx < 26 {
		return fmt.Sprintf("council-%s-seat-%c", sessionID, 'a'+seatIdx)
	}
	return fmt.Sprintf("council-%s-seat-%d", sessionID, seatIdx+1)
}

func computeBordaScores(seats []selector.SeatConfig, statements []Statement) map[string]int {
	validLabels := make(map[string]string, len(seats))
	for _, s := range seats {
		validLabels[strings.ToLower(s.Label)] = s.Label
	}
	scores := make(map[string]int)
	for _, st := range statements {
		if st.Absent || len(st.PeerRanking) == 0 {
			continue
		}
		var ranked []string
		seen := make(map[string]bool)
		for _, raw := range st.PeerRanking {
			canonical, ok := matchSeatLabel(raw, validLabels)
			if !ok || strings.EqualFold(canonical, st.SeatLabel) || seen[canonical] {
				continue
			}
			seen[canonical] = true
			ranked = append(ranked, canonical)
		}
		n := len(ranked)
		for idx, label := range ranked {
			scores[label] += n - idx
		}
	}
	if len(scores) == 0 {
		return nil
	}
	return scores
}

func matchSeatLabel(raw string, valid map[string]string) (string, bool) {
	cleaned := strings.ToLower(strings.TrimSpace(raw))
	if cleaned == "" {
		return "", false
	}
	// 1. Exact match always wins deterministically.
	if canonical, ok := valid[cleaned]; ok {
		return canonical, true
	}
	// 2. Single bare letter (e.g. "A") -> "Participant A".
	if len(cleaned) == 1 && cleaned[0] >= 'a' && cleaned[0] <= 'z' {
		if canonical, ok := valid["participant "+cleaned]; ok {
			return canonical, true
		}
	}
	// 3. Boundary-delimited prefix match (e.g. "Participant A (架构视角)"), picking the longest
	// matching label deterministically and rejecting ties/ambiguity.
	keys := make([]string, 0, len(valid))
	for lower := range valid {
		keys = append(keys, lower)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	bestLen := 0
	var matches []string
	for _, lower := range keys {
		if !strings.HasPrefix(cleaned, lower) {
			continue
		}
		if len(cleaned) > len(lower) && !isLabelBoundary(cleaned[len(lower)]) {
			continue
		}
		if bestLen == 0 {
			bestLen = len(lower)
			matches = append(matches, valid[lower])
		} else if len(lower) == bestLen {
			matches = append(matches, valid[lower])
		} else {
			break
		}
	}
	if len(matches) == 1 {
		return matches[0], true
	}
	return "", false
}

func isLabelBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '(', ':', '-', ',', '/', '|', ']', '.':
		return true
	}
	// Non-ASCII byte (e.g. Chinese punctuation like （、：、—).
	return b >= 0x80
}

// preferNonSeatCandidates tries independent judges before falling back to a seat model,
// avoiding self-judging whenever an external judge is available.
func preferNonSeatCandidates(session *Session, candidates []selector.JudgeConfig) []selector.JudgeConfig {
	if len(candidates) < 2 {
		return candidates
	}
	out := make([]selector.JudgeConfig, 0, len(candidates))
	for _, c := range candidates {
		if !isSeatModel(session, c.ModelID) {
			out = append(out, c)
		}
	}
	for _, c := range candidates {
		if isSeatModel(session, c.ModelID) {
			out = append(out, c)
		}
	}
	return out
}

func isSeatModel(session *Session, modelID string) bool {
	for _, seat := range session.Seats {
		if strings.EqualFold(strings.TrimSpace(seat.ModelID), strings.TrimSpace(modelID)) {
			return true
		}
	}
	return false
}

func assessDegradation(session *Session) (bool, int) {
	absent := 0
	for _, r := range session.Rounds {
		for _, st := range r.Statements {
			if st.Absent {
				absent++
			}
		}
	}
	degraded := absent > 0 || (session.Verdict != nil && session.Verdict.FallbackUsed)
	return degraded, absent
}

// enrichVerdict records observability metadata that the judge itself cannot know.
func enrichVerdict(session *Session, v *Verdict, judgeCost float64) {
	if v == nil {
		return
	}
	v.JudgeCostUSD = judgeCost
	v.Degraded, v.AbsentSeats = assessDegradation(session)
	v.SelfJudged = isSeatModel(session, v.JudgeModel)
	v.JudgeFallback = session.Judge.ModelID != "" && !strings.EqualFold(v.JudgeModel, session.Judge.ModelID)
	// One seat cannot disagree with itself. Models happily invent a "pro vs con"
	// pair when asked, so drop it rather than shipping a fabricated debate.
	if len(session.Seats) == 1 {
		v.Disagreements = nil
	}
}

func buildJudgeCandidates(session *Session) []selector.JudgeConfig {
	var out []selector.JudgeConfig
	seen := make(map[string]bool)
	add := func(id string, reasoning bool, effort string, ctxWin, maxOut int, pricing *magpie.ModelPricing) {
		key := strings.ToLower(strings.TrimSpace(id))
		if key == "" || seen[key] {
			return
		}
		seen[key] = true
		out = append(out, selector.JudgeConfig{
			ModelID:         id,
			Reasoning:       reasoning,
			ReasoningEffort: effort,
			ContextWindow:   ctxWin,
			MaxOutputTokens: maxOut,
			Pricing:         pricing,
		})
	}
	add(session.Judge.ModelID, session.Judge.Reasoning, session.Judge.ReasoningEffort, session.Judge.ContextWindow, session.Judge.MaxOutputTokens, session.Judge.Pricing)
	for _, seat := range session.Seats {
		add(seat.ModelID, seat.Reasoning, seat.ReasoningEffort, seat.ContextWindow, seat.MaxOutputTokens, seat.Pricing)
	}
	return out
}

func buildDeterministicFallbackVerdict(session *Session, stopReason string) *Verdict {
	v := &Verdict{
		JudgeModel:   session.Judge.ModelID + " (local-fallback)",
		Summary:      fmt.Sprintf("裁判模型调用失败，已基于 %d 轮有效发言生成本地降级汇总（标记 fallback_used=true）。", len(session.Rounds)),
		StopReason:   stopReason,
		FallbackUsed: true,
	}
	if len(session.Rounds) == 0 {
		return v
	}
	last := session.Rounds[len(session.Rounds)-1]
	for _, st := range last.Statements {
		if st.Absent {
			continue
		}
		pos := strings.TrimSpace(st.Revision)
		if pos == "" {
			pos = strings.TrimSpace(st.CorePosition)
		}
		if pos != "" {
			entry := fmt.Sprintf("[%s/%s] %s", st.SeatLabel, st.PersonaTitle, truncateRunes(pos, 180))
			v.Recommendations = append(v.Recommendations, entry)
			if st.Status == StatusConverge {
				v.Consensus = append(v.Consensus, entry)
			}
		}
		if (st.Status == StatusDeadlock || st.Status == StatusRevise) && strings.TrimSpace(st.Critique) != "" && len(v.Disagreements) < 3 {
			issue := fmt.Sprintf("%s 质疑 %s", st.SeatLabel, strings.TrimSpace(st.Target))
			if strings.TrimSpace(st.Target) == "" {
				issue = fmt.Sprintf("%s 的未决争议", st.SeatLabel)
			}
			v.Disagreements = append(v.Disagreements, Disagreement{
				Issue: issue,
				Pro:   truncateRunes(pos, 140),
				Con:   truncateRunes(strings.TrimSpace(st.Critique), 140),
			})
		}
	}
	if len(v.Consensus) == 0 && len(v.Recommendations) > 0 && (stopReason == "converged" || stopReason == "early_stop_converged") {
		v.Consensus = append(v.Consensus, v.Recommendations[0])
	}
	return v
}

func (e *Engine) callTimeoutForMode(mode string) time.Duration {
	if mode == selector.ModeDeep {
		return e.deepCallTimeout
	}
	return e.fastCallTimeout
}

func maxTokensForSeat(seat selector.SeatConfig, mode string) int {
	target := 2048
	if mode == selector.ModeDeep {
		if seat.Reasoning {
			target = 16384
		} else {
			target = 6144
		}
	} else if seat.Reasoning {
		target = 4096
	}
	return clampMaxTokens(target, seat.MaxOutputTokens)
}

func clampMaxTokens(target, maxOutput int) int {
	if maxOutput > 0 && target > maxOutput {
		return maxOutput
	}
	return target
}

func collectErrors(statements []Statement) string {
	var parts []string
	for _, st := range statements {
		if st.Error != "" {
			parts = append(parts, fmt.Sprintf("%s(%s): %s", st.SeatLabel, st.ModelID, st.Error))
		}
	}
	return strings.Join(parts, "; ")
}

// NormalizeDrafts clamps Best-of-N drafts to the supported 1-3 range.
func NormalizeDrafts(n int) int {
	if n < 1 {
		return 1
	}
	if n > maxDraftsPerSeat {
		return maxDraftsPerSeat
	}
	return n
}
