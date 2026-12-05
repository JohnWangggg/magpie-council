package debate

import (
	"fmt"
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
			e.Quote = truncateRunes(strings.TrimSpace(e.Quote), maxEvidenceRunes)
			e.Source = truncateRunes(strings.TrimSpace(e.Source), maxSourceRunes)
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

// verifyClaimEvidence marks quotes that literally occur in the named seat's
// transcript and records the earliest round carrying the quote. Whitespace is
// normalized; wording and punctuation must match.
func verifyClaimEvidence(s *Session, claims []ClaimVerdict) {
	if s == nil || len(claims) == 0 {
		return
	}
	corpus := seatCorpus(s)
	rounds := seatRoundTexts(s)
	for ci := range claims {
		for ei := range claims[ci].Evidence {
			e := &claims[ci].Evidence[ei]
			e.Round = 0
			key := strings.ToLower(strings.TrimSpace(e.SeatLabel))
			text, ok := corpus[key]
			if !ok {
				e.Verified = false
				continue
			}
			quote := normalizeEvidenceText(e.Quote)
			e.Verified = len([]rune(quote)) >= 4 && strings.Contains(normalizeEvidenceText(text), quote)
			if !e.Verified {
				continue
			}
			for _, rt := range rounds[key] {
				if rt.round <= 0 || !strings.Contains(rt.text, quote) {
					continue
				}
				if e.Round == 0 || rt.round < e.Round {
					e.Round = rt.round
				}
			}
		}
	}
}

// seatRoundText describes one statement's normalized text within its round.
type seatRoundText struct {
	round int
	text  string
}

func seatCorpus(s *Session) map[string]string {
	bySeat := make(map[string]*strings.Builder)
	for _, r := range s.Rounds {
		for _, st := range r.Statements {
			if st.Absent {
				continue
			}
			key := strings.ToLower(strings.TrimSpace(st.SeatLabel))
			if key == "" {
				continue
			}
			b := bySeat[key]
			if b == nil {
				b = &strings.Builder{}
				bySeat[key] = b
			}
			b.WriteString(statementText(st))
		}
	}
	out := make(map[string]string, len(bySeat))
	for k, b := range bySeat {
		out[k] = b.String()
	}
	return out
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
			if note := strings.TrimSpace(c.OperatorNote); note != "" {
				fmt.Fprintf(&b, "  - %s%s%s\n", text("人工备注", "Operator note"), colon, note)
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
				}
				fmt.Fprintf(&b, "    - %s\n", line)
			}
		}
	}
	return b.String()
}
