package debate

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"magpie-council/internal/selector"
)

// VoteStatus represents a participant's convergence vote in cross-examination rounds.
type VoteStatus string

const (
	StatusRevise   VoteStatus = "REVISE"
	StatusConverge VoteStatus = "CONVERGE"
	StatusDeadlock VoteStatus = "DEADLOCK"
	StatusAbsent   VoteStatus = "ABSENT"
)

// SessionStatus represents the lifecycle state of a debate session.
const (
	SessionRunning   = "running"
	SessionCompleted = "completed"
	SessionFailed    = "failed"
	// SessionCancelled is a terminal state distinct from failure: the operator
	// stopped the run, so audits and receipts must not present it as a broken
	// debate.
	SessionCancelled = "cancelled"
)

// Round phase identifiers.
const (
	PhaseBlindOpening     = "blind_opening"
	PhaseCrossExamination = "cross_examination"
)

// Statement captures one participant's structured response in a round.
type Statement struct {
	SeatLabel          string  `json:"seat_label"`
	Persona            string  `json:"persona"`
	PersonaTitle       string  `json:"persona_title"`
	ModelID            string  `json:"model_id"`
	ServedModel        string  `json:"served_model,omitempty"`
	FailoverTries      int     `json:"failover_tries,omitempty"`
	Round              int     `json:"round"`
	Absent             bool    `json:"absent,omitempty"`
	Error              string  `json:"error,omitempty"`
	DurationMs         int64   `json:"duration_ms,omitempty"`
	PromptTokens       int     `json:"prompt_tokens,omitempty"`
	CompletionTokens   int     `json:"completion_tokens,omitempty"`
	CachedPromptTokens int     `json:"cached_prompt_tokens,omitempty"`
	EstimatedCostUSD   float64 `json:"estimated_cost_usd,omitempty"`
	Retried            bool    `json:"retried,omitempty"`

	// Round 1 (blind opening) fields.
	CorePosition string   `json:"core_position,omitempty"`
	KeyRisks     []string `json:"key_risks,omitempty"`
	Assumptions  []string `json:"assumptions,omitempty"`

	// Round 2..N (cross examination) fields.
	Target      string     `json:"target,omitempty"`
	Critique    string     `json:"critique,omitempty"`
	Revision    string     `json:"revision,omitempty"`
	Status      VoteStatus `json:"status,omitempty"`
	Confidence  int        `json:"confidence,omitempty"`
	PeerRanking []string   `json:"peer_ranking,omitempty"`

	// Best-of-N opening drafts: how many were generated, which one was chosen,
	// why, and the drafts themselves (truncated) for audit.
	DraftCount    int      `json:"draft_count,omitempty"`
	SelectedDraft int      `json:"selected_draft,omitempty"`
	DraftReason   string   `json:"draft_reason,omitempty"`
	Drafts        []string `json:"drafts,omitempty"`

	// Preserved for auditability when JSON extraction degrades.
	ParseFallback bool   `json:"parse_fallback,omitempty"`
	RawContent    string `json:"raw_content,omitempty"`
}

// RoundRecord stores all statements, Borda peer rankings, and convergence stats for a single round.
type RoundRecord struct {
	Number          int            `json:"number"`
	Phase           string         `json:"phase"`
	FollowUp        string         `json:"follow_up,omitempty"`
	Statements      []Statement    `json:"statements"`
	StartedAt       time.Time      `json:"started_at"`
	EndedAt         time.Time      `json:"ended_at"`
	ActiveCount     int            `json:"active_count"`
	ConvergedCount  int            `json:"converged_count"`
	DeadlockCount   int            `json:"deadlock_count"`
	BordaScores     map[string]int `json:"borda_scores,omitempty"`
	EarlyStopReason string         `json:"early_stop_reason,omitempty"`
}

// Disagreement represents one unresolved point of contention with arguments for both sides.
type Disagreement struct {
	Issue string `json:"issue"`
	Pro   string `json:"pro"`
	Con   string `json:"con"`
}

// Verdict is the judge's final concise synthesis returned to the host agent.
type Verdict struct {
	JudgeModel       string           `json:"judge_model"`
	JudgeServedModel string           `json:"judge_served_model,omitempty"`
	Summary          string           `json:"summary"`
	Consensus        []string         `json:"consensus"`
	Disagreements    []Disagreement   `json:"disagreements"`
	Recommendations  []string         `json:"recommendations"`
	Claims           []ClaimVerdict   `json:"claims,omitempty"`
	Scores           []CriterionScore `json:"scores,omitempty"`
	BordaScores      map[string]int   `json:"borda_scores,omitempty"`
	StopReason       string           `json:"stop_reason"`
	FallbackUsed     bool             `json:"fallback_used,omitempty"`
	Degraded         bool             `json:"degraded,omitempty"`
	AbsentSeats      int              `json:"absent_seats,omitempty"`
	SelfJudged       bool             `json:"self_judged,omitempty"`
	JudgeFallback    bool             `json:"judge_fallback,omitempty"`
	JudgeCostUSD     float64          `json:"judge_cost_usd,omitempty"`
}

// ClaimDecision is how the judge resolved a claim.
type ClaimDecision string

const (
	ClaimApprove ClaimDecision = "approve"
	ClaimRevise  ClaimDecision = "revise"
	ClaimHold    ClaimDecision = "hold"
)

// ClaimEvidence is one seat's verbatim support for a claim.
type ClaimEvidence struct {
	SeatLabel string `json:"seat_label"`
	Quote     string `json:"quote"`
	// Source is an optional citation such as `internal/server.go:120` or a URL.
	Source         string `json:"source,omitempty"`
	SourceVerified bool   `json:"source_verified,omitempty"`
	// Truncated records that the stored quote was clipped at the evidence limit
	// and therefore cannot be treated as a verbatim match.
	Truncated bool `json:"truncated,omitempty"`
	Verified  bool `json:"verified,omitempty"`
	// Round is the earliest round in which this seat stated the quote; 0 when unverified.
	Round int `json:"round,omitempty"`
}

// Criterion is one user-supplied rubric dimension with a relative weight.
type Criterion struct {
	Name   string `json:"name"`
	Weight int    `json:"weight"`
}

// CriterionScore is the judge's score for one rubric criterion.
type CriterionScore struct {
	Name      string `json:"name"`
	Score     int    `json:"score"`
	Rationale string `json:"rationale,omitempty"`
}

// ClaimApproval is one append-only operator action on a claim. It preserves
// who acted, what they did, and when, instead of only the latest value.
type ClaimApproval struct {
	Operator      string        `json:"operator,omitempty"`
	Action        string        `json:"action"` // decide, note, clear
	Decision      ClaimDecision `json:"decision,omitempty"`
	Note          string        `json:"note,omitempty"`
	At            time.Time     `json:"at"`
	Source        string        `json:"source,omitempty"` // cli, dashboard, api
	PublicKey     string        `json:"public_key,omitempty"`
	Signature     string        `json:"signature,omitempty"`
	PayloadSHA256 string        `json:"payload_sha256,omitempty"`
}

// ClaimVerdict is one auditable decision in the verdict ledger.
type ClaimVerdict struct {
	ID               string          `json:"id,omitempty"`
	Claim            string          `json:"claim"`
	Decision         ClaimDecision   `json:"decision"`
	ProposedCopy     string          `json:"proposed_copy,omitempty"`
	Evidence         []ClaimEvidence `json:"evidence,omitempty"`
	OperatorQuestion string          `json:"operator_question,omitempty"`

	// OperatorDecision is a human override of the judge's recommendation. It is
	// kept beside Decision so the original recommendation stays auditable.
	OperatorDecision  ClaimDecision   `json:"operator_decision,omitempty"`
	OperatorNote      string          `json:"operator_note,omitempty"`
	OperatorNoteAt    *time.Time      `json:"operator_note_at,omitempty"`
	Approvals         []ClaimApproval `json:"approvals,omitempty"`
	OperatorDecidedAt *time.Time      `json:"operator_decided_at,omitempty"`
}

// Session represents the complete persisted state of a council debate.
type Session struct {
	ID                    string                `json:"id"`
	Status                string                `json:"status"`
	Topic                 string                `json:"topic"`
	Title                 string                `json:"title,omitempty"`
	Context               string                `json:"context,omitempty"`
	// HostPosition records the host's pre-debate stance before Round 1. It is
	// kept off the prompts sent to seats and judge so both sides stay blind
	// (preventing anchoring in either direction) and is covered by signing.
	HostPosition          string                `json:"host_position,omitempty"`
	GitDiffSpec           string                `json:"git_diff_spec,omitempty"`
	ContextFiles          []string              `json:"context_files,omitempty"`
	ContextFileDetails    []ContextFileInfo     `json:"context_file_details,omitempty"`
	ContextBudgetRunes    int                   `json:"context_budget_runes,omitempty"`
	ContextTruncated      bool                  `json:"context_truncated,omitempty"`
	FollowUps             []string              `json:"follow_ups,omitempty"`
	Provider              string                `json:"provider"`
	Mode                  string                `json:"mode"`
	Preset                string                `json:"preset,omitempty"`
	CostPreference        string                `json:"cost_preference,omitempty"`
	MaxRounds             int                   `json:"max_rounds"`
	Criteria              []Criterion           `json:"criteria,omitempty"`
	DraftsPerSeat         int                   `json:"drafts_per_seat,omitempty"`
	CurrentRound          int                   `json:"current_round"`
	ProgressMessage       string                `json:"progress_message,omitempty"`
	Seats                 []selector.SeatConfig `json:"seats"`
	Judge                 selector.JudgeConfig  `json:"judge"`
	ReusedFallback        bool                  `json:"reused_fallback,omitempty"`
	FilteredByQuota       int                   `json:"filtered_by_quota,omitempty"`
	Rounds                []RoundRecord         `json:"rounds,omitempty"`
	Verdict               *Verdict              `json:"verdict,omitempty"`
	TotalPromptTokens     int                   `json:"total_prompt_tokens,omitempty"`
	TotalCompletionTokens int                   `json:"total_completion_tokens,omitempty"`
	EstimatedCostUSD      float64               `json:"estimated_cost_usd,omitempty"`
	JudgeCostUSD          float64               `json:"judge_cost_usd,omitempty"`
	MaxCostUSD            float64               `json:"max_cost_usd,omitempty"`
	BudgetExceeded        bool                  `json:"budget_exceeded,omitempty"`
	TotalDurationMs       int64                 `json:"total_duration_ms,omitempty"`
	Error                 string                `json:"error,omitempty"`
	Signature             *Signature            `json:"signature,omitempty"`
	TranscriptPath        string                `json:"transcript_path,omitempty"`
	ReportHTMLPath        string                `json:"report_html_path,omitempty"`
	CreatedAt             time.Time             `json:"created_at"`
	UpdatedAt             time.Time             `json:"updated_at"`
	CompletedAt           *time.Time            `json:"completed_at,omitempty"`

	// budget is run-local and never serialized.
	budget *costBudget `json:"-"`
}

// ProgressEvent is emitted after each participant, keepalive tick, or phase milestone.
type ProgressEvent struct {
	Progress float64
	Total    float64
	Message  string
}

// ProgressCallback receives progress updates during a debate.
type ProgressCallback func(ProgressEvent)

// SessionStore persists debate sessions and transcripts after each milestone.
type SessionStore interface {
	Save(s *Session) (string, error)
}

// CheckpointStore is an optional fast-path SessionStore interface used for in-round seat progress
// updates (writing session.json without repeatedly re-rendering full Markdown/HTML artifacts).
type CheckpointStore interface {
	SaveCheckpoint(s *Session) (string, error)
}

// SessionLocker is an optional cross-process locking interface implemented by FSStore.
type SessionLocker interface {
	TryLockSession(sessionID string) (func(), error)
	IsSessionLocked(sessionID string) bool
}

// Clone produces a deep copy of Session safe for lock-free serialization and persistence.
func (s *Session) Clone() *Session {
	if s == nil {
		return nil
	}
	cp := *s
	cp.budget = nil // run-local state; snapshots must not share it
	if s.Signature != nil {
		sig := *s.Signature
		cp.Signature = &sig
	}
	if len(s.ContextFiles) > 0 {
		cp.ContextFiles = append([]string(nil), s.ContextFiles...)
	}
	if len(s.ContextFileDetails) > 0 {
		cp.ContextFileDetails = append([]ContextFileInfo(nil), s.ContextFileDetails...)
	}
	if len(s.FollowUps) > 0 {
		cp.FollowUps = append([]string(nil), s.FollowUps...)
	}
	if len(s.Criteria) > 0 {
		cp.Criteria = append([]Criterion(nil), s.Criteria...)
	}
	if len(s.Seats) > 0 {
		cp.Seats = make([]selector.SeatConfig, len(s.Seats))
		for i, seat := range s.Seats {
			seatCopy := seat
			if seat.Pricing != nil {
				p := *seat.Pricing
				seatCopy.Pricing = &p
			}
			cp.Seats[i] = seatCopy
		}
	}
	if s.Judge.Pricing != nil {
		p := *s.Judge.Pricing
		cp.Judge.Pricing = &p
	}
	if len(s.Rounds) > 0 {
		cp.Rounds = make([]RoundRecord, len(s.Rounds))
		for i, r := range s.Rounds {
			rCopy := r
			if len(r.Statements) > 0 {
				rCopy.Statements = make([]Statement, len(r.Statements))
				for j, st := range r.Statements {
					stCopy := st
					if len(st.KeyRisks) > 0 {
						stCopy.KeyRisks = append([]string(nil), st.KeyRisks...)
					}
					if len(st.Assumptions) > 0 {
						stCopy.Assumptions = append([]string(nil), st.Assumptions...)
					}
					if len(st.PeerRanking) > 0 {
						stCopy.PeerRanking = append([]string(nil), st.PeerRanking...)
					}
					if len(st.Drafts) > 0 {
						stCopy.Drafts = append([]string(nil), st.Drafts...)
					}
					rCopy.Statements[j] = stCopy
				}
			}
			if len(r.BordaScores) > 0 {
				rCopy.BordaScores = cloneScoreMap(r.BordaScores)
			}
			cp.Rounds[i] = rCopy
		}
	}
	if s.Verdict != nil {
		v := *s.Verdict
		if len(s.Verdict.Consensus) > 0 {
			v.Consensus = append([]string(nil), s.Verdict.Consensus...)
		}
		if len(s.Verdict.Disagreements) > 0 {
			v.Disagreements = append([]Disagreement(nil), s.Verdict.Disagreements...)
		}
		if len(s.Verdict.Recommendations) > 0 {
			v.Recommendations = append([]string(nil), s.Verdict.Recommendations...)
		}
		if len(s.Verdict.Scores) > 0 {
			v.Scores = append([]CriterionScore(nil), s.Verdict.Scores...)
		}
		if len(s.Verdict.BordaScores) > 0 {
			v.BordaScores = cloneScoreMap(s.Verdict.BordaScores)
		}
		if len(s.Verdict.Claims) > 0 {
			v.Claims = make([]ClaimVerdict, len(s.Verdict.Claims))
			for i, c := range s.Verdict.Claims {
				if len(c.Approvals) > 0 {
					c.Approvals = append([]ClaimApproval(nil), c.Approvals...)
				}
				v.Claims[i] = c
			}
		}
		cp.Verdict = &v
	}
	if s.CompletedAt != nil {
		t := *s.CompletedAt
		cp.CompletedAt = &t
	}
	return &cp
}

// DefaultMaxRounds returns the default maximum rounds for a mode.
func DefaultMaxRounds(mode string) int {
	if selector.NormalizeMode(mode) == selector.ModeDeep {
		return 5
	}
	return 3
}

// NormalizeMaxRounds resolves and bounds max_rounds to [1, 8].
func NormalizeMaxRounds(mode string, requested int) int {
	if requested <= 0 {
		return DefaultMaxRounds(mode)
	}
	if requested > 8 {
		return 8
	}
	return requested
}

// NewSessionID generates a sortable, URL- and filesystem-safe session ID.
func NewSessionID(now time.Time) string {
	if now.IsZero() {
		now = time.Now()
	}
	var b [4]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s-%s", now.UTC().Format("20060102-150405"), hex.EncodeToString(b[:]))
}

// FormatBordaRanking renders sorted Borda scores concisely (e.g. "Participant C (4 pts) > Participant A (2 pts)").
func FormatBordaRanking(scores map[string]int) string {
	if len(scores) == 0 {
		return ""
	}
	type pair struct {
		label string
		score int
	}
	items := make([]pair, 0, len(scores))
	for k, v := range scores {
		items = append(items, pair{label: k, score: v})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].label < items[j].label
	})
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, fmt.Sprintf("%s (%d pts)", it.label, it.score))
	}
	return strings.Join(parts, " > ")
}

// FormatVerdictSummary renders a concise (~500-800 char) Markdown summary in Chinese by default.
func FormatVerdictSummary(s *Session) string {
	return FormatVerdictSummaryLocalized(s, "zh")
}

// FormatVerdictSummaryLocalized renders a concise Markdown summary in pure Chinese ("zh") or English ("en")
// with zero mixed-language labels.
func FormatVerdictSummaryLocalized(s *Session, lang string) string {
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	var sb strings.Builder

	if en {
		fmt.Fprintf(&sb, "## Council Verdict (`%s`)\n\n", s.ID)
		fmt.Fprintf(&sb, "- **Status**: %s | **Mode**: %s", localizeStatus(s.Status, true), localizeMode(s.Mode, true))
		if s.Preset != "" {
			fmt.Fprintf(&sb, " | **Preset**: %s", localizePreset(s.Preset, true))
		}
		fmt.Fprintf(&sb, " | **Rounds**: %d/%d", len(s.Rounds), s.MaxRounds)
		if s.Verdict != nil && s.Verdict.StopReason != "" {
			fmt.Fprintf(&sb, " (%s)", localizeStopReason(s.Verdict.StopReason, true))
		}
		sb.WriteString("\n")
	} else {
		fmt.Fprintf(&sb, "## 议会裁决（`%s`）\n\n", s.ID)
		fmt.Fprintf(&sb, "- **状态**：%s｜**模式**：%s", localizeStatus(s.Status, false), localizeMode(s.Mode, false))
		if s.Preset != "" {
			fmt.Fprintf(&sb, "｜**场景**：%s", localizePreset(s.Preset, false))
		}
		fmt.Fprintf(&sb, "｜**轮次**：%d/%d", len(s.Rounds), s.MaxRounds)
		if s.Verdict != nil && s.Verdict.StopReason != "" {
			fmt.Fprintf(&sb, "（%s）", localizeStopReason(s.Verdict.StopReason, false))
		}
		sb.WriteString("\n")
	}

	if len(s.Seats) > 0 {
		seatDesc := make([]string, 0, len(s.Seats))
		for _, seat := range s.Seats {
			if en {
				seatDesc = append(seatDesc, fmt.Sprintf("%s (%s): `%s`",
					localizeSeatLabel(seat.Label, true), localizePersona(seat.Persona, seat.PersonaTitle, true), seat.ModelID))
			} else {
				seatDesc = append(seatDesc, fmt.Sprintf("%s（%s）：`%s`",
					localizeSeatLabel(seat.Label, false), localizePersona(seat.Persona, seat.PersonaTitle, false), seat.ModelID))
			}
		}
		if en {
			fmt.Fprintf(&sb, "- **Seats**: %s\n", strings.Join(seatDesc, " | "))
		} else {
			fmt.Fprintf(&sb, "- **参会席位**：%s\n", strings.Join(seatDesc, "｜"))
		}
	}
	if s.Verdict != nil && s.Verdict.JudgeModel != "" {
		served := ""
		if s.Verdict.JudgeServedModel != "" && !strings.EqualFold(s.Verdict.JudgeServedModel, s.Verdict.JudgeModel) {
			if en {
				served = fmt.Sprintf(" (routed to `%s`)", s.Verdict.JudgeServedModel)
			} else {
				served = fmt.Sprintf("（实际路由 `%s`）", s.Verdict.JudgeServedModel)
			}
		}
		if en {
			fmt.Fprintf(&sb, "- **Judge**: `%s`%s\n", s.Verdict.JudgeModel, served)
		} else {
			fmt.Fprintf(&sb, "- **终局裁判**：`%s`%s\n", s.Verdict.JudgeModel, served)
		}
	}
	if s.Verdict != nil && len(s.Verdict.BordaScores) > 0 {
		if en {
			fmt.Fprintf(&sb, "- **Peer Ranking (Borda)**: %s\n", FormatBordaRankingLocalized(s.Verdict.BordaScores, true))
		} else {
			fmt.Fprintf(&sb, "- **匿名同行评分**：%s\n", FormatBordaRankingLocalized(s.Verdict.BordaScores, false))
		}
	}
	if s.ReusedFallback {
		if en {
			sb.WriteString("- **Note**: Fewer than 3 distinct models available; differentiated personas and temperatures were used.\n")
		} else {
			sb.WriteString("- **视角说明**：该供应商可用模型少于 3 个，已自动启用同模型差异化角色与温度兜底\n")
		}
	}
	if s.ContextTruncated {
		var truncNames []string
		for _, f := range s.ContextFileDetails {
			if f.Truncated || f.Dropped {
				base := filepath.Base(f.Path)
				if f.LineRange != "" {
					base += ":" + f.LineRange
				}
				if f.Dropped {
					if en {
						truncNames = append(truncNames, fmt.Sprintf("%s (omitted)", base))
					} else {
						truncNames = append(truncNames, fmt.Sprintf("%s (已省略)", base))
					}
				} else {
					truncNames = append(truncNames, fmt.Sprintf("%s (%d/%dB)", base, f.KeptBytes, f.OriginalBytes))
				}
			}
		}
		if en {
			if len(truncNames) > 0 {
				fmt.Fprintf(&sb, "- **Context**: Large attachments head/tail trimmed to fit model window (%s).\n", strings.Join(truncNames, ", "))
			} else {
				sb.WriteString("- **Context**: Context trimmed to fit model window.\n")
			}
		} else {
			if len(truncNames) > 0 {
				fmt.Fprintf(&sb, "- **上下文说明**：超大附件已智能保留头尾关键片段（%s）\n", strings.Join(truncNames, "、"))
			} else {
				sb.WriteString("- **上下文说明**：传入背景超过窗口上限，已智能裁剪\n")
			}
		}
	}
	if s.TotalDurationMs > 0 || s.TotalPromptTokens > 0 || s.TotalCompletionTokens > 0 || s.EstimatedCostUSD > 0 || s.MaxCostUSD > 0 || s.Signature != nil {
		var stats []string
		if s.TotalDurationMs > 0 {
			if en {
				stats = append(stats, fmt.Sprintf("%.1fs", float64(s.TotalDurationMs)/1000.0))
			} else {
				stats = append(stats, fmt.Sprintf("耗时 %.1f 秒", float64(s.TotalDurationMs)/1000.0))
			}
		}
		if s.TotalPromptTokens > 0 || s.TotalCompletionTokens > 0 {
			if en {
				stats = append(stats, fmt.Sprintf("%d in / %d out tokens", s.TotalPromptTokens, s.TotalCompletionTokens))
			} else {
				stats = append(stats, fmt.Sprintf("输入 %d / 输出 %d 词元", s.TotalPromptTokens, s.TotalCompletionTokens))
			}
		}
		if s.Signature != nil {
			status := VerifySession(s)
			if en {
				if status.Valid {
					stats = append(stats, fmt.Sprintf("signed %s", status.Fingerprint))
				} else {
					stats = append(stats, "signature invalid")
				}
			} else {
				if status.Valid {
					stats = append(stats, fmt.Sprintf("已签名 %s", status.Fingerprint))
				} else {
					stats = append(stats, "签名无效")
				}
			}
		}
		if s.EstimatedCostUSD > 0 || s.MaxCostUSD > 0 {
			if en {
				if s.MaxCostUSD > 0 {
					stats = append(stats, fmt.Sprintf("est. $%.4f / $%.4f budget", s.EstimatedCostUSD, s.MaxCostUSD))
				} else {
					stats = append(stats, fmt.Sprintf("est. $%.4f", s.EstimatedCostUSD))
				}
			} else {
				if s.MaxCostUSD > 0 {
					stats = append(stats, fmt.Sprintf("估算费用约 $%.4f / 预算 $%.4f", s.EstimatedCostUSD, s.MaxCostUSD))
				} else {
					stats = append(stats, fmt.Sprintf("估算费用约 $%.4f", s.EstimatedCostUSD))
				}
			}
		}
		if en {
			fmt.Fprintf(&sb, "- **Telemetry**: %s\n", strings.Join(stats, " | "))
		} else {
			fmt.Fprintf(&sb, "- **执行统计**：%s\n", strings.Join(stats, "｜"))
		}
	}
	if s.TranscriptPath != "" {
		if en {
			fmt.Fprintf(&sb, "- **Transcript**: `%s`\n", s.TranscriptPath)
		} else {
			fmt.Fprintf(&sb, "- **完整纪要**：`%s`\n", s.TranscriptPath)
		}
	}
	if s.ReportHTMLPath != "" {
		if en {
			fmt.Fprintf(&sb, "- **Visual Report**: `%s`\n", s.ReportHTMLPath)
		} else {
			fmt.Fprintf(&sb, "- **可视化战报**：`%s`\n", s.ReportHTMLPath)
		}
	}
	if s.Error != "" {
		if en {
			fmt.Fprintf(&sb, "- **Error**: %s\n", s.Error)
		} else {
			fmt.Fprintf(&sb, "- **错误**：%s\n", s.Error)
		}
	}
	if s.Verdict == nil {
		if s.ProgressMessage != "" {
			if en {
				fmt.Fprintf(&sb, "- **Progress**: %s\n", localizeProgressMessage(s.ProgressMessage, true))
			} else {
				fmt.Fprintf(&sb, "- **当前进度**：%s\n", localizeProgressMessage(s.ProgressMessage, false))
			}
		}
		return sb.String()
	}

	if strings.TrimSpace(s.Verdict.Summary) != "" {
		if en {
			fmt.Fprintf(&sb, "\n### Summary\n%s\n", strings.TrimSpace(s.Verdict.Summary))
		} else {
			fmt.Fprintf(&sb, "\n### 结论摘要\n%s\n", strings.TrimSpace(s.Verdict.Summary))
		}
	}

	sb.WriteString(FormatCriteriaMarkdown(s.Criteria, s.Verdict.Scores, lang))

	if len(s.Verdict.Consensus) > 0 {
		if en {
			sb.WriteString("\n### Core Consensus\n")
		} else {
			sb.WriteString("\n### 核心共识\n")
		}
		for _, item := range s.Verdict.Consensus {
			fmt.Fprintf(&sb, "- %s\n", strings.TrimSpace(item))
		}
	}

	if len(s.Verdict.Disagreements) > 0 {
		if en {
			sb.WriteString("\n### Unresolved Disagreements\n")
		} else {
			sb.WriteString("\n### 未解决分歧\n")
		}
		for _, d := range s.Verdict.Disagreements {
			if en {
				fmt.Fprintf(&sb, "- **%s**\n  - Pro: %s\n  - Con: %s\n",
					strings.TrimSpace(d.Issue), strings.TrimSpace(d.Pro), strings.TrimSpace(d.Con))
			} else {
				fmt.Fprintf(&sb, "- **%s**\n  - 正方：%s\n  - 反方：%s\n",
					strings.TrimSpace(d.Issue), strings.TrimSpace(d.Pro), strings.TrimSpace(d.Con))
			}
		}
	}

	if len(s.Verdict.Recommendations) > 0 {
		if en {
			sb.WriteString("\n### Actionable Recommendations\n")
		} else {
			sb.WriteString("\n### 推荐行动项\n")
		}
		for i, rec := range s.Verdict.Recommendations {
			fmt.Fprintf(&sb, "%d. %s\n", i+1, strings.TrimSpace(rec))
		}
	}

	sb.WriteString(formatClaimsLedgerMarkdownForSession(s.ID, s.Verdict.Claims, lang))

	return sb.String()
}

// FormatBordaRankingLocalized renders sorted Borda scores cleanly in English or Chinese.
func FormatBordaRankingLocalized(scores map[string]int, en bool) string {
	if len(scores) == 0 {
		return ""
	}
	type pair struct {
		label string
		score int
	}
	items := make([]pair, 0, len(scores))
	for k, v := range scores {
		items = append(items, pair{label: k, score: v})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].score != items[j].score {
			return items[i].score > items[j].score
		}
		return items[i].label < items[j].label
	})
	parts := make([]string, 0, len(items))
	for _, it := range items {
		if en {
			parts = append(parts, fmt.Sprintf("%s (%d pts)", localizeSeatLabel(it.label, true), it.score))
		} else {
			parts = append(parts, fmt.Sprintf("%s（%d 分）", localizeSeatLabel(it.label, false), it.score))
		}
	}
	return strings.Join(parts, " > ")
}

var (
	reProgSeatDone    = regexp.MustCompile(`^Round (\d+)/(\d+): Participant ([A-Za-z0-9]+) finished(?: \[([A-Z]+)\])?$`)
	reProgSeatAbsent  = regexp.MustCompile(`^Round (\d+)/(\d+): Participant ([A-Za-z0-9]+) absent \(failed/timeout\)$`)
	reProgWaiting     = regexp.MustCompile(`^Round (\d+)/(\d+): waiting on (\d+)/(\d+) participants\.\.\.$`)
	reProgBlindStart  = regexp.MustCompile(`^Round 1/(\d+): starting blind opening across (\d+) participants$`)
	reProgContinueRun = regexp.MustCompile(`^Round (\d+)/(\d+): continuing debate with follow-up across (\d+) participants$`)
	reProgEarlyStop   = regexp.MustCompile(`^Round (\d+)/(\d+): early stop triggered \(([^:]+): (\d+)/(\d+) active seats\)$`)
	reProgInit        = regexp.MustCompile(`^Initialized (\d+) seats \((\w+) mode, up to (\d+) rounds\)$`)
	reProgPrepCont    = regexp.MustCompile(`^Continuing session from Round (\d+) \(\+(\d+) rounds\)$`)
	reProgJudgeStart  = regexp.MustCompile(`^Judging: synthesizing final verdict with (.+)$`)
	reProgJudgeWait   = regexp.MustCompile(`^Judging: waiting on (.+)\.\.\.$`)
	reProgCompleted   = regexp.MustCompile(`^Completed in (\d+) round\(s\) \(([^)]+)\)$`)
)

func localizeProgressMessage(msg string, en bool) string {
	trimmed := strings.TrimSpace(msg)
	if en || trimmed == "" {
		return trimmed
	}
	if m := reProgSeatDone.FindStringSubmatch(trimmed); m != nil {
		if m[4] != "" {
			return fmt.Sprintf("第 %s/%s 轮：席位 %s 已完成发言（%s）", m[1], m[2], m[3], localizeVoteStatusZh(m[4]))
		}
		return fmt.Sprintf("第 %s/%s 轮：席位 %s 已完成发言", m[1], m[2], m[3])
	}
	if m := reProgSeatAbsent.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("第 %s/%s 轮：席位 %s 本轮缺席（调用失败或超时）", m[1], m[2], m[3])
	}
	if m := reProgWaiting.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("第 %s/%s 轮：等待剩余 %s/%s 个席位发言...", m[1], m[2], m[3], m[4])
	}
	if m := reProgBlindStart.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("第 1/%s 轮：正在向 %s 个席位发起独立盲评", m[1], m[2])
	}
	if m := reProgContinueRun.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("第 %s/%s 轮：正在携追问继续向 %s 个席位发起交叉质询", m[1], m[2], m[3])
	}
	if m := reProgEarlyStop.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("第 %s/%s 轮：%s（%s/%s 有效席位同意结束）", m[1], m[2], localizeStopReason(m[3], false), m[4], m[5])
	}
	if m := reProgInit.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("已初始化 %s 个席位（%s，最多 %s 轮）", m[1], localizeMode(m[2], false), m[3])
	}
	if m := reProgPrepCont.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("准备从第 %s 轮续跑（追加 %s 轮）", m[1], m[2])
	}
	if m := reProgJudgeStart.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("终局裁决：正由 `%s` 汇总最终结论", m[1])
	}
	if m := reProgJudgeWait.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("终局裁决：等待 `%s` 返回...", m[1])
	}
	if m := reProgCompleted.FindStringSubmatch(trimmed); m != nil {
		return fmt.Sprintf("已完成（共 %s 轮，%s）", m[1], localizeStopReason(m[2], false))
	}
	if strings.HasPrefix(trimmed, "Failed: ") {
		return "执行失败：" + strings.TrimPrefix(trimmed, "Failed: ")
	}
	return trimmed
}

func localizeVoteStatusZh(status string) string {
	switch status {
	case string(StatusConverge):
		return "趋于共识"
	case string(StatusDeadlock):
		return "存在僵局"
	case string(StatusRevise):
		return "继续质询"
	case string(StatusAbsent):
		return "缺席"
	default:
		return status
	}
}

func localizeSeatLabel(label string, en bool) string {
	if en {
		return strings.Replace(label, "Participant ", "Seat ", 1)
	}
	return strings.Replace(label, "Participant ", "席位 ", 1)
}

func localizeStatus(status string, en bool) string {
	switch strings.ToLower(status) {
	case SessionCompleted:
		if en {
			return "Completed"
		}
		return "已完成"
	case SessionRunning:
		if en {
			return "Running"
		}
		return "进行中"
	case SessionFailed:
		if en {
			return "Failed"
		}
		return "失败"
	case SessionCancelled:
		if en {
			return "Cancelled"
		}
		return "已取消"
	default:
		return status
	}
}

func localizeMode(mode string, en bool) string {
	if strings.EqualFold(mode, selector.ModeDeep) {
		if en {
			return "Deep"
		}
		return "深度模式"
	}
	if en {
		return "Fast"
	}
	return "快速模式"
}

func localizePreset(preset string, en bool) string {
	switch selector.NormalizePreset(preset) {
	case selector.PresetCodeReview:
		if en {
			return "Code Review"
		}
		return "代码评审"
	case selector.PresetSecurity:
		if en {
			return "Security Audit"
		}
		return "安全审计"
	case selector.PresetProduct:
		if en {
			return "Product Decision"
		}
		return "产品决策"
	default:
		if en {
			return "Architecture"
		}
		return "架构评审"
	}
}

// MinimumQuorum returns the minimum number of non-absent seats required for a
// multi-seat council round to count as a valid quorum (majority, at least 2).
func MinimumQuorum(totalSeats int) int {
	if totalSeats <= 1 {
		return totalSeats
	}
	q := (totalSeats + 1) / 2
	if q < 2 {
		q = 2
	}
	return q
}

// FinalRoundActiveSeats returns the number of non-absent statements in the last
// completed round, or 0 if no rounds exist.
func FinalRoundActiveSeats(sess *Session) int {
	if sess == nil || len(sess.Rounds) == 0 {
		return 0
	}
	last := sess.Rounds[len(sess.Rounds)-1]
	active := 0
	for _, st := range last.Statements {
		if !st.Absent {
			active++
		}
	}
	return active
}

func localizeStopReason(reason string, en bool) string {
	switch reason {
	case "converged":
		if en {
			return "Converged"
		}
		return "已达成共识"
	case "early_stop_converged":
		if en {
			return "Converged · Ended Early"
		}
		return "已达成共识，提前结束"
	case "deadlock":
		if en {
			return "Deadlock"
		}
		return "核心分歧待拍板"
	case "early_stop_deadlock":
		if en {
			return "Deadlocked · Ended Early"
		}
		return "分歧僵持，提前结束"
	case "single_round_completed":
		if en {
			return "Single round completed"
		}
		return "单轮完成"
	case "all_seats_absent":
		if en {
			return "All Seats Absent · Aborted"
		}
		return "全员缺席，中止"
	case "quorum_not_met":
		if en {
			return "Quorum Not Met"
		}
		return "有效席位不足法定人数"
	case "max_rounds_reached":
		if en {
			return "Max Rounds · No Convergence"
		}
		return "已用满轮次，未收敛"
	default:
		if en {
			return "Max Rounds · No Convergence"
		}
		return "已用满轮次，未收敛"
	}
}

func localizePersona(persona, zhFallback string, en bool) string {
	if !en {
		if strings.TrimSpace(zhFallback) != "" {
			return zhFallback
		}
	}
	switch persona {
	case "Architect":
		if en {
			return "Architect"
		}
		return "架构视角"
	case "RedTeam":
		if en {
			return "Red Team"
		}
		return "红队挑刺"
	case "Pragmatist":
		if en {
			return "Pragmatist"
		}
		return "工程落地"
	case "BugHunter":
		if en {
			return "Bug Hunter"
		}
		return "缺陷与边界"
	case "Maintainability":
		if en {
			return "Maintainability"
		}
		return "可维护性"
	case "Performance":
		if en {
			return "Performance"
		}
		return "性能与并发"
	case "Attacker":
		if en {
			return "Red Team Attacker"
		}
		return "红队攻击面"
	case "Defender":
		if en {
			return "Defense & Isolation"
		}
		return "权限与隔离"
	case "Compliance":
		if en {
			return "Resilience & Audit"
		}
		return "容灾与审计"
	case "UserAdvocate":
		if en {
			return "User Value"
		}
		return "用户价值"
	case "Skeptic":
		if en {
			return "Business Skeptic"
		}
		return "商业与反例"
	case "Delivery":
		if en {
			return "MVP & ROI"
		}
		return "MVP与ROI"
	case "Security":
		if en {
			return "Security"
		}
		return "安全与边界"
	case "Evolution":
		if en {
			return "Evolution & Scale"
		}
		return "演进与扩展"
	case "DX":
		if en {
			return "Developer Experience"
		}
		return "体验与易用"
	case "Testing":
		if en {
			return "Quality & Testing"
		}
		return "质量与可测性"
	default:
		if en {
			return "Systems"
		}
		return "性能与运维"
	}
}

// FormatRoundTranscript renders one specific round's verbatim anonymized + model statements.
func FormatRoundTranscript(s *Session, roundNum int) (string, bool) {
	for _, r := range s.Rounds {
		if r.Number != roundNum {
			continue
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "## Round %d (%s)\n\n", r.Number, r.Phase)
		if r.FollowUp != "" {
			fmt.Fprintf(&sb, "> **追问/新约束**: %s\n\n", r.FollowUp)
		}
		if len(r.BordaScores) > 0 {
			fmt.Fprintf(&sb, "- **本轮同行评分 (Borda)**: %s\n\n", FormatBordaRanking(r.BordaScores))
		}
		for _, st := range r.Statements {
			served := ""
			if st.ServedModel != "" && !strings.EqualFold(st.ServedModel, st.ModelID) {
				served = fmt.Sprintf(" → served `%s`", st.ServedModel)
			}
			fmt.Fprintf(&sb, "### %s (%s) — `%s`%s\n", st.SeatLabel, st.PersonaTitle, st.ModelID, served)
			if st.Absent {
				fmt.Fprintf(&sb, "- **状态**: 本轮缺席 (%s)\n\n", st.Error)
				continue
			}
			if r.Phase == PhaseBlindOpening {
				fmt.Fprintf(&sb, "- **核心结论**: %s\n", st.CorePosition)
				if len(st.KeyRisks) > 0 {
					fmt.Fprintf(&sb, "- **关键风险**: %s\n", strings.Join(st.KeyRisks, "；"))
				}
				if len(st.Assumptions) > 0 {
					fmt.Fprintf(&sb, "- **前置假设**: %s\n", strings.Join(st.Assumptions, "；"))
				}
			} else {
				fmt.Fprintf(&sb, "- **质询对象**: %s\n", st.Target)
				fmt.Fprintf(&sb, "- **核心质疑**: %s\n", st.Critique)
				fmt.Fprintf(&sb, "- **立场修正**: %s\n", st.Revision)
				fmt.Fprintf(&sb, "- **状态投票**: `%s`", st.Status)
				if st.Confidence > 0 {
					fmt.Fprintf(&sb, " | **置信度**: %d/10", st.Confidence)
				}
				if len(st.PeerRanking) > 0 {
					fmt.Fprintf(&sb, " | **同行排序**: %s", strings.Join(st.PeerRanking, " > "))
				}
				sb.WriteString("\n")
			}
			sb.WriteString("\n")
		}
		return sb.String(), true
	}
	return "", false
}
