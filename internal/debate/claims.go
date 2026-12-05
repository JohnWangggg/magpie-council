package debate

import (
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
