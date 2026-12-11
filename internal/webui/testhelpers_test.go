package webui

import "magpie-council/internal/debate"

// withTranscript gives a fixture the round statements its "Verified" evidence
// claims to have been checked against. AuditSession now re-derives verification
// from the transcript instead of trusting the stored flag, so a fixture that only
// sets Verified describes an inconsistent session.
func withTranscript(s *debate.Session) *debate.Session {
	if s == nil || s.Verdict == nil || len(s.Rounds) > 0 {
		return s
	}
	byRound := map[int][]debate.Statement{}
	for _, c := range s.Verdict.Claims {
		for _, e := range c.Evidence {
			if !e.Verified {
				continue
			}
			round := e.Round
			if round <= 0 {
				round = 1
			}
			byRound[round] = append(byRound[round], debate.Statement{
				SeatLabel: e.SeatLabel, Round: round, CorePosition: e.Quote,
			})
		}
	}
	for round, statements := range byRound {
		s.Rounds = append(s.Rounds, debate.RoundRecord{Number: round, Statements: statements})
	}
	return s
}
