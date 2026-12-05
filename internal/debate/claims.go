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

func normalizeClaimDecision(raw string) ClaimDecision {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "approve", "approved", "accept", "accepted", "采纳", "通过":
		return ClaimApprove
	case "revise", "revised", "rewrite", "amend", "修改", "改写", "需修改":
		return ClaimRevise
	case "hold", "held", "defer", "pending", "待定", "暂缓", "保留":
		return ClaimHold
	default:
		return ClaimHold
	}
}

// verifyClaimEvidence marks quotes that literally occur in the named seat's
// transcript. Whitespace is normalized; wording and punctuation must match.
func verifyClaimEvidence(s *Session, claims []ClaimVerdict) {
	if s == nil || len(claims) == 0 {
		return
	}
	corpus := seatCorpus(s)
	for ci := range claims {
		for ei := range claims[ci].Evidence {
			e := &claims[ci].Evidence[ei]
			text, ok := corpus[strings.ToLower(strings.TrimSpace(e.SeatLabel))]
			if !ok {
				e.Verified = false
				continue
			}
			quote := normalizeEvidenceText(e.Quote)
			e.Verified = len([]rune(quote)) >= 4 && strings.Contains(normalizeEvidenceText(text), quote)
		}
	}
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
			for _, part := range []string{st.CorePosition, strings.Join(st.KeyRisks, " "), strings.Join(st.Assumptions, " "), st.Critique, st.Revision, st.RawContent} {
				if part = strings.TrimSpace(part); part != "" {
					b.WriteString(part)
					b.WriteString("\n")
				}
			}
		}
	}
	out := make(map[string]string, len(bySeat))
	for k, b := range bySeat {
		out[k] = b.String()
	}
	return out
}

func normalizeEvidenceText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
