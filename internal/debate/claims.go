package debate

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	maxClaims         = 8
	maxClaimEvidence  = 6
	maxClaimRunes     = 400
	maxEvidenceRunes  = 600
	maxQuestionRunes  = 300
	maxProposedRunes  = 600
	maxSeatLabelRunes = 80
	maxSourceRunes    = 300
)

// cleanClaims normalizes a judge-provided ledger and drops unusable entries.
// Evidence stays unverified until verifyClaimEvidence checks it against the transcript.
func cleanClaims(in []ClaimVerdict) []ClaimVerdict {
	out := make([]ClaimVerdict, 0, len(in))
	for _, c := range in {
		c.Claim = truncateRunes(strings.TrimSpace(c.Claim), maxClaimRunes)
		if c.Claim == "" {
			continue
		}
		c.Decision = normalizeClaimDecision(string(c.Decision))
		c.ProposedCopy = truncateRunes(strings.TrimSpace(c.ProposedCopy), maxProposedRunes)
		c.OperatorQuestion = truncateRunes(strings.TrimSpace(c.OperatorQuestion), maxQuestionRunes)
		if c.Decision != ClaimHold {
			c.OperatorQuestion = ""
		}
		c.ID = strings.TrimSpace(c.ID)
		if c.ID == "" {
			c.ID = "C" + strconv.Itoa(len(out)+1)
		}
		evidence := make([]ClaimEvidence, 0, len(c.Evidence))
		for _, e := range c.Evidence {
			e.SeatLabel = truncateRunes(strings.TrimSpace(e.SeatLabel), maxSeatLabelRunes)
			rawQuote := strings.TrimSpace(e.Quote)
			e.Quote = truncateRunes(rawQuote, maxEvidenceRunes)
			e.Truncated = len([]rune(rawQuote)) > maxEvidenceRunes
			e.Source = truncateRunes(strings.TrimSpace(e.Source), maxSourceRunes)
			e.SourceVerified = false
			e.Verified = false
			if e.SeatLabel == "" || e.Quote == "" {
				continue
			}
			evidence = append(evidence, e)
			if len(evidence) == maxClaimEvidence {
				break
			}
		}
		c.Evidence = evidence
		out = append(out, c)
		if len(out) == maxClaims {
			break
		}
	}
	return out
}

// ParseClaimDecision parses an explicit decision value. Unlike judge output,
// unknown operator input is rejected instead of silently becoming "hold".
func ParseClaimDecision(raw string) (ClaimDecision, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "approve", "approved", "accept", "accepted", "采纳", "通过":
		return ClaimApprove, true
	case "revise", "revised", "rewrite", "amend", "修改", "改写", "需修改":
		return ClaimRevise, true
	case "hold", "held", "defer", "pending", "待定", "暂缓", "保留":
		return ClaimHold, true
	default:
		return "", false
	}
}

func normalizeClaimDecision(raw string) ClaimDecision {
	if decision, ok := ParseClaimDecision(raw); ok {
		return decision
	}
	return ClaimHold
}

// EffectiveClaimDecision returns the operator's decision when one is recorded,
// otherwise the judge's normalized recommendation.
func EffectiveClaimDecision(c ClaimVerdict) ClaimDecision {
	if decision, ok := ParseClaimDecision(string(c.OperatorDecision)); ok {
		return decision
	}
	switch c.Decision {
	case ClaimApprove, ClaimRevise, ClaimHold:
		return c.Decision
	default:
		return ClaimHold
	}
}

func claimDecisionRank(d ClaimDecision) int {
	switch d {
	case ClaimApprove:
		return 2
	case ClaimRevise:
		return 1
	default:
		return 0
	}
}

// ClaimDisplayOrder returns claim indices in hold → revise → approve order,
// stable within a decision. Ordering uses the effective decision so operator
// overrides move a claim exactly as they do in the dashboard and CLI.
func ClaimDisplayOrder(claims []ClaimVerdict) []int {
	order := make([]int, len(claims))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool {
		return claimDecisionRank(EffectiveClaimDecision(claims[order[a]])) <
			claimDecisionRank(EffectiveClaimDecision(claims[order[b]]))
	})
	return order
}

// ClaimDisplayID returns the stored ID or the 1-based positional fallback (C1,
// C2, …) shared by the CLI, dashboard, and Markdown transcript.
func ClaimDisplayID(c ClaimVerdict, index int) string {
	if id := strings.TrimSpace(c.ID); id != "" {
		return id
	}
	return "C" + strconv.Itoa(index+1)
}

// verifyClaimEvidence marks quotes that literally occur in one of the named
// seat's statements and records the earliest round carrying the quote. Each
// statement is checked on its own: a quote cannot be assembled by concatenating
// two different statements. Whitespace is normalized; wording and punctuation
// must match. Truncated quotes are never treated as verbatim matches.
// evidenceRound returns the earliest round in which the named seat's statement
// contains the quote, or 0 when it appears nowhere. It is pure: the auditor uses
// it to re-derive verification instead of trusting the stored flag.
func evidenceRound(rounds map[string][]seatRoundText, seatLabel, quote string) int {
	statements, ok := rounds[strings.ToLower(strings.TrimSpace(seatLabel))]
	if !ok {
		return 0
	}
	want := normalizeEvidenceText(quote)
	if len([]rune(want)) < 4 {
		return 0
	}
	best := 0
	for _, rt := range statements {
		if rt.round <= 0 || !strings.Contains(rt.text, want) {
			continue
		}
		if best == 0 || rt.round < best {
			best = rt.round
		}
	}
	return best
}

func verifyClaimEvidence(s *Session, claims []ClaimVerdict) {
	if s == nil || len(claims) == 0 {
		return
	}
	rounds := seatRoundTexts(s)
	lineCounts := make(map[string]int)
	for ci := range claims {
		for ei := range claims[ci].Evidence {
			e := &claims[ci].Evidence[ei]
			e.Round = 0
			e.Verified = false
			e.SourceVerified = false
			if e.Truncated {
				continue
			}
			if round := evidenceRound(rounds, e.SeatLabel, e.Quote); round > 0 {
				e.Verified = true
				e.Round = round
			}
			e.SourceVerified = verifyClaimSource(s, e.Source, lineCounts)
		}
	}
}

// verifyClaimSource checks whether a file citation resolves to exactly one
// context file and, when a line range is present, whether that range exists.
// URLs are kept as citations but never marked verified (no implicit network).
func verifyClaimSource(s *Session, source string, lineCounts map[string]int) bool {
	src := strings.TrimSpace(source)
	if src == "" || strings.HasPrefix(src, "http://") || strings.HasPrefix(src, "https://") {
		return false
	}
	refPath, start, end, hasRange := parseSourceRef(src)
	if refPath == "" {
		return false
	}
	seen := make(map[string]bool)
	var matches []string
	add := func(candidate string) {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" || seen[candidate] {
			return
		}
		seen[candidate] = true
		if sourcePathMatches(candidate, refPath) {
			matches = append(matches, candidate)
		}
	}
	for _, p := range s.ContextFiles {
		add(p)
	}
	for _, d := range s.ContextFileDetails {
		add(d.Path)
	}
	if len(matches) != 1 {
		return false
	}
	if !hasRange {
		_, err := os.Stat(matches[0])
		return err == nil
	}
	lines, ok := lineCounts[matches[0]]
	if !ok {
		data, err := os.ReadFile(matches[0])
		if err != nil {
			return false
		}
		lines = bytes.Count(data, []byte("\n")) + 1
		lineCounts[matches[0]] = lines
	}
	return start >= 1 && end <= lines
}

func parseSourceRef(src string) (path string, start, end int, hasRange bool) {
	i := strings.LastIndex(src, ":")
	if i <= 0 || i == len(src)-1 {
		return src, 0, 0, false
	}
	suffix := src[i+1:]
	if dash := strings.Index(suffix, "-"); dash >= 0 {
		a, errA := strconv.Atoi(suffix[:dash])
		b, errB := strconv.Atoi(suffix[dash+1:])
		if errA != nil || errB != nil || a <= 0 || b < a {
			return src, 0, 0, false
		}
		return src[:i], a, b, true
	}
	if n, err := strconv.Atoi(suffix); err == nil && n > 0 {
		return src[:i], n, n, true
	}
	return src, 0, 0, false
}

func sourcePathMatches(candidate, ref string) bool {
	candidate = filepath.ToSlash(strings.TrimSpace(candidate))
	ref = filepath.ToSlash(strings.TrimSpace(ref))
	if candidate == "" || ref == "" {
		return false
	}
	if filepath.IsAbs(ref) {
		return candidate == ref
	}
	return candidate == ref || strings.HasSuffix(candidate, "/"+ref)
}

// seatRoundText describes one statement's normalized text within its round.
type seatRoundText struct {
	round int
	text  string
}

// seatRoundTexts indexes each seat's present statements by round.
func seatRoundTexts(s *Session) map[string][]seatRoundText {
	out := make(map[string][]seatRoundText)
	for _, r := range s.Rounds {
		round := r.Number
		for _, st := range r.Statements {
			if st.Absent {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(st.SeatLabel))
			if key == "" {
				continue
			}
			text := normalizeEvidenceText(statementText(st))
			if text == "" {
				continue
			}
			number := round
			if number == 0 {
				number = st.Round
			}
			out[key] = append(out[key], seatRoundText{round: number, text: text})
		}
	}
	return out
}

func statementText(st Statement) string {
	var b strings.Builder
	for _, part := range []string{st.CorePosition, strings.Join(st.KeyRisks, " "), strings.Join(st.Assumptions, " "), st.Critique, st.Revision, st.RawContent} {
		if part = strings.TrimSpace(part); part != "" {
			b.WriteString(part)
			b.WriteString("\n")
		}
	}
	return b.String()
}

func normalizeEvidenceText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// formatClaimsLedgerMarkdown renders the verdict's decision ledger for the
// Markdown transcript. Ordering, IDs, and evidence flags match the CLI so an
// offline transcript and `magpie-council claims` agree line for line.
func formatClaimsLedgerMarkdown(claims []ClaimVerdict, lang string) string {
	return formatClaimsLedgerMarkdownForSession("", claims, lang)
}

// formatClaimsLedgerMarkdownForSession renders the ledger with session-scoped
// approval verification, so signature status and replay checks are correct.
func formatClaimsLedgerMarkdownForSession(sessionID string, claims []ClaimVerdict, lang string) string {
	if len(claims) == 0 {
		return ""
	}
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	decisionLabel := func(d ClaimDecision) string {
		switch d {
		case ClaimApprove:
			if en {
				return "adopt"
			}
			return "采纳"
		case ClaimRevise:
			if en {
				return "revise"
			}
			return "改写"
		default:
			if en {
				return "hold"
			}
			return "待定"
		}
	}
	text := func(zh, engl string) string {
		if en {
			return engl
		}
		return zh
	}
	colon := "："
	if en {
		colon = ": "
	}

	counts := map[ClaimDecision]int{}
	for _, c := range claims {
		counts[EffectiveClaimDecision(c)]++
	}
	countLine := fmt.Sprintf("%s %d · %s %d · %s %d",
		decisionLabel(ClaimHold), counts[ClaimHold],
		decisionLabel(ClaimRevise), counts[ClaimRevise],
		decisionLabel(ClaimApprove), counts[ClaimApprove])

	var b strings.Builder
	fmt.Fprintf(&b, "\n### %s (%s)\n", text("裁决证据台账", "Decision Evidence Ledger"), countLine)
	for _, idx := range ClaimDisplayOrder(claims) {
		c := claims[idx]
		effective := EffectiveClaimDecision(c)
		_, hasOperator := ParseClaimDecision(string(c.OperatorDecision))
		marker := ""
		if hasOperator {
			if en {
				marker = " (operator)"
			} else {
				marker = "（人工）"
			}
		}
		fmt.Fprintf(&b, "\n- **%s · %s%s** — %s\n",
			ClaimDisplayID(c, idx), decisionLabel(effective), marker, strings.TrimSpace(c.Claim))
		if hasOperator {
			judge := c.Decision
			if _, ok := ParseClaimDecision(string(judge)); !ok {
				judge = ClaimHold
			}
			fmt.Fprintf(&b, "  - %s%s%s\n", text("裁判建议", "Judge recommendation"), colon, decisionLabel(judge))
		}
		if note := strings.TrimSpace(c.OperatorNote); note != "" {
			fmt.Fprintf(&b, "  - %s%s%s\n", text("人工备注", "Operator note"), colon, note)
		}
		if len(c.Approvals) > 0 {
			fmt.Fprintf(&b, "  - %s:\n", text("审批记录", "Approval history"))
			for _, a := range c.Approvals {
				action := text("备注", "note")
				if a.Action == "decide" {
					action = decisionLabel(a.Decision)
				} else if a.Action == "clear" {
					action = text("清除裁决", "cleared")
				}
				sigStatus := VerifyApproval(sessionID, c, a)
				sigLabel := text("未签", "unsigned")
				if sigStatus.Present {
					if sigStatus.Valid {
						sigLabel = text("已签", "signed")
					} else {
						sigLabel = text("签名无效", "signature invalid")
					}
				}
				line := fmt.Sprintf("    - %s · %s · %s · %s", a.Operator, action, a.At.Format("2006-01-02 15:04"), sigLabel)
				if n := strings.TrimSpace(a.Note); n != "" {
					line += " · " + n
				}
				fmt.Fprintln(&b, line)
			}
		}
		if proposed := strings.TrimSpace(c.ProposedCopy); proposed != "" {
			fmt.Fprintf(&b, "  - %s%s%s\n", text("建议措辞", "Proposed wording"), colon, proposed)
		}
		if effective == ClaimHold {
			question := strings.TrimSpace(c.OperatorQuestion)
			if question == "" {
				question = text("裁判未给出具体问题", "none")
			}
			fmt.Fprintf(&b, "  - %s%s%s\n", text("需人工确认", "Operator question"), colon, question)
		}
		if len(c.Evidence) > 0 {
			fmt.Fprintf(&b, "  - %s%s\n", text("证据", "Evidence"), colon)
			for _, e := range c.Evidence {
				status := "MISS"
				if e.Verified {
					status = "ok"
				}
				round := "?"
				if e.Round > 0 {
					round = strconv.Itoa(e.Round)
				}
				line := fmt.Sprintf("[%s] %s r%s: %s", status, strings.TrimSpace(e.SeatLabel), round, strings.TrimSpace(e.Quote))
				if source := strings.TrimSpace(e.Source); source != "" {
					line += " · " + source
					if e.SourceVerified {
						line += " ✓"
					} else {
						line += " ?"
					}
				}
				fmt.Fprintf(&b, "    - %s\n", line)
			}
		}
	}
	return b.String()
}
