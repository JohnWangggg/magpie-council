package debate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"
)

// baselineVersion tags the on-disk schema so a future shape change can be
// detected instead of silently mis-reading an old snapshot.
const baselineVersion = "1"

// Baseline is a snapshot of one batch audit: the "known state" a later run is
// compared against. It stores only per-session issue identities rather than
// whole reports, because the question a team asks of it is "what is new?" — and
// a small file is one they will actually commit next to the code.
type Baseline struct {
	Version   string                   `json:"version"`
	CreatedAt time.Time                `json:"created_at"`
	Sessions  map[string]BaselineEntry `json:"sessions"`
}

// BaselineEntry records whether one session passed and which issues it carried.
// Codes hold ClaimID+Code keys, never messages: a reworded message must not
// look like a brand new problem, while the same check failing on a different
// claim must.
type BaselineEntry struct {
	OK    bool     `json:"ok"`
	Codes []string `json:"codes,omitempty"`
}

// IssueKey is the baseline identity of one issue: which claim failed which
// check. Severity is deliberately excluded, so tightening a policy from warning
// to error is a settings change (visible in the report) rather than a delta.
func IssueKey(issue AuditIssue) string {
	if id := strings.TrimSpace(issue.ClaimID); id != "" {
		return id + "/" + issue.Code
	}
	return issue.Code
}

// BuildBaseline snapshots a batch so future runs can be diffed against it.
func BuildBaseline(batch BatchReport) Baseline {
	base := Baseline{
		Version:   baselineVersion,
		CreatedAt: time.Now().UTC(),
		Sessions:  make(map[string]BaselineEntry, len(batch.Entries)),
	}
	for _, entry := range batch.Entries {
		if entry.SessionID == "" {
			continue
		}
		base.Sessions[entry.SessionID] = BaselineEntry{
			OK:    entry.OK,
			Codes: issueKeys(entry.Report.Issues),
		}
	}
	return base
}

// issueKeys flattens issues into sorted, de-duplicated comparison keys. Dedup is
// intentional: two unverified quotes on the same claim are one failing check, so
// re-running a session with the same defect must not count as a new failure.
// Sorting keeps two runs over unchanged sessions byte-identical on disk, which
// keeps the baseline diffable in review.
func issueKeys(issues []AuditIssue) []string {
	seen := make(map[string]struct{}, len(issues))
	keys := make([]string, 0, len(issues))
	for _, issue := range issues {
		key := IssueKey(issue)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// Save writes the baseline as indented JSON. 0644 is the intent: a baseline is
// meant to be committed and shared by the team, writable only by its author.
func (b Baseline) Save(path string) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("baseline path is required")
	}
	if b.Version == "" {
		b.Version = baselineVersion
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = time.Now().UTC()
	}
	if b.Sessions == nil {
		b.Sessions = map[string]BaselineEntry{}
	}
	data, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return fmt.Errorf("encode baseline: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return fmt.Errorf("write baseline %s: %w", path, err)
	}
	// WriteFile only applies the mode when it creates the file, so an existing
	// baseline with tighter bits would keep them. The mode is part of the
	// documented contract, so set it explicitly every time.
	if err := os.Chmod(path, 0o644); err != nil {
		return fmt.Errorf("set baseline permissions %s: %w", path, err)
	}
	return nil
}

// LoadBaseline reads a previously saved baseline. A hand-edited or truncated
// file must fail loudly instead of silently diffing against partial state.
func LoadBaseline(path string) (Baseline, error) {
	if strings.TrimSpace(path) == "" {
		return Baseline{}, errors.New("baseline path is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Baseline{}, fmt.Errorf("read baseline %s: %w", path, err)
	}
	var base Baseline
	if err := json.Unmarshal(data, &base); err != nil {
		return Baseline{}, fmt.Errorf("parse baseline %s: %w", path, err)
	}
	if base.Sessions == nil {
		base.Sessions = map[string]BaselineEntry{}
	}
	// A snapshot written by a different schema cannot be compared: every session
	// would look new and the gate would fire on everything. Refuse instead.
	if base.Version != baselineVersion {
		return Baseline{}, fmt.Errorf("baseline %s has version %q, want %q", path, base.Version, baselineVersion)
	}
	return base, nil
}

// Delta is everything a baseline comparison can tell a team: which sessions
// regressed, which were repaired, and which are new to the archive.
type Delta struct {
	NewFailures  []BatchEntry `json:"new_failures"`
	Fixed        []string     `json:"fixed"`
	StillFailing []string     `json:"still_failing"`
	NewSessions  []string     `json:"new_sessions"`
	// NewCodes maps a session to the issue keys it did not have in the baseline.
	// It rides inside Delta because the Markdown report needs per-session detail
	// that the flat ID lists cannot carry, and recomputing it would need the
	// baseline the formatter is not given.
	NewCodes map[string][]string `json:"new_codes,omitempty"`
}

// DiffBatch compares a fresh batch against a baseline.
//
// Only issues absent from the baseline can count as new failures, so an archive
// with pre-existing defects can be adopted as-is and still gate on regressions.
// A session must both fail under the policy used for this run and carry an
// unrecorded issue to qualify, so a new warning on an otherwise passing session
// shows up in NewCodes without tripping the gate.
func DiffBatch(batch BatchReport, base Baseline) Delta {
	delta := Delta{
		NewFailures:  []BatchEntry{},
		Fixed:        []string{},
		StillFailing: []string{},
		NewSessions:  []string{},
		NewCodes:     map[string][]string{},
	}
	for _, entry := range batch.Entries {
		if entry.SessionID == "" {
			continue
		}
		prior, known := base.Sessions[entry.SessionID]
		if !known {
			delta.NewSessions = append(delta.NewSessions, entry.SessionID)
		}

		knownCodes := make(map[string]struct{}, len(prior.Codes))
		for _, key := range prior.Codes {
			knownCodes[key] = struct{}{}
		}
		seen := make(map[string]struct{}, len(entry.Report.Issues))
		fresh := make([]string, 0, len(entry.Report.Issues))
		for _, issue := range entry.Report.Issues {
			key := IssueKey(issue)
			if _, ok := knownCodes[key]; ok {
				continue
			}
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			fresh = append(fresh, key)
		}
		sort.Strings(fresh)
		if len(fresh) > 0 {
			delta.NewCodes[entry.SessionID] = fresh
		}
		// A session is a new failure when it fails now and carries at least one
		// issue the baseline never recorded. The rule is stated in terms of the
		// session's own verdict rather than issue severities, because `entry.OK`
		// already reflects the policy this run used (including --strict, where
		// warnings fail) — re-deriving that here would need a policy DiffBatch is
		// deliberately not given.
		//
		// A new session's issues are new by definition — the baseline could not
		// have recorded them — so work added after the snapshot still trips the
		// gate. That is the whole point of baselining.
		if !entry.OK && len(fresh) > 0 {
			delta.NewFailures = append(delta.NewFailures, entry)
		}

		if !known {
			// Fixed/StillFailing describe a transition away from a known state, so
			// a session with no prior entry belongs in neither list.
			continue
		}
		switch {
		case !prior.OK && entry.OK:
			delta.Fixed = append(delta.Fixed, entry.SessionID)
		case !prior.OK && !entry.OK:
			delta.StillFailing = append(delta.StillFailing, entry.SessionID)
		}
	}
	return delta
}

// FormatDeltaMarkdown renders the delta as a short section appended to the batch
// report, so the reader sees the whole archive's state and then only the part
// that changed. The batch is used to look up each new issue's message.
func FormatDeltaMarkdown(batch BatchReport, delta Delta, lang string) string {
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	var out strings.Builder
	if en {
		out.WriteString("## Baseline delta\n\n")
		fmt.Fprintf(&out, "- new failures: %d\n", len(delta.NewFailures))
		fmt.Fprintf(&out, "- fixed: %d\n", len(delta.Fixed))
		fmt.Fprintf(&out, "- still failing: %d\n", len(delta.StillFailing))
		fmt.Fprintf(&out, "- new sessions: %d\n", len(delta.NewSessions))
	} else {
		out.WriteString("## 基线差分\n\n")
		fmt.Fprintf(&out, "- 新增失败：%d\n", len(delta.NewFailures))
		fmt.Fprintf(&out, "- 已修复：%d\n", len(delta.Fixed))
		fmt.Fprintf(&out, "- 仍失败：%d\n", len(delta.StillFailing))
		fmt.Fprintf(&out, "- 新会话：%d\n", len(delta.NewSessions))
	}

	if len(delta.NewFailures) == 0 {
		if en {
			out.WriteString("\nNo new failures against the baseline.\n")
		} else {
			out.WriteString("\n没有相对基线的新增失败。\n")
		}
		return out.String()
	}
	if en {
		out.WriteString("\n### New failures\n\n")
	} else {
		out.WriteString("\n### 新增失败\n\n")
	}

	topics := make(map[string]string, len(batch.Entries))
	for _, entry := range batch.Entries {
		if entry.Topic != "" {
			topics[entry.SessionID] = entry.Topic
		}
	}
	for _, entry := range delta.NewFailures {
		fmt.Fprintf(&out, "#### `%s`\n\n", entry.SessionID)
		if topic := truncateForAudit(topics[entry.SessionID], 60); topic != "" {
			fmt.Fprintf(&out, "_%s_\n\n", escapeTableCell(topic))
		}
		messages := make(map[string]string, len(entry.Report.Issues))
		for _, issue := range entry.Report.Issues {
			key := IssueKey(issue)
			if _, ok := messages[key]; !ok {
				messages[key] = issue.Message
			}
		}
		codes := delta.NewCodes[entry.SessionID]
		if len(codes) == 0 {
			codes = issueKeys(entry.Report.Issues)
		}
		for _, key := range codes {
			if msg := messages[key]; msg != "" {
				fmt.Fprintf(&out, "- `%s` %s\n", key, msg)
				continue
			}
			fmt.Fprintf(&out, "- `%s`\n", key)
		}
		out.WriteString("\n")
	}
	return out.String()
}
