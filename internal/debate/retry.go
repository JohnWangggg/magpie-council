package debate

import (
	"context"
	"fmt"
	"strings"

	"magpie-council/internal/magpie"
)

// RetrySeat re-runs a single participant's statement in an already completed session and
// (when a verdict exists) re-synthesizes the final verdict. The caller must hold the
// session execution lock; the session is persisted before returning.
func (e *Engine) RetrySeat(ctx context.Context, session *Session, seatLabel string, roundNum int) (*Session, error) {
	if session == nil {
		return nil, fmt.Errorf("session is required")
	}
	if err := session.initBudget(); err != nil {
		return nil, err
	}
	if session.Status != SessionCompleted {
		return nil, fmt.Errorf("only completed sessions can retry a seat (status: %s)", session.Status)
	}
	label := strings.TrimSpace(seatLabel)
	seatIdx := -1
	for i, seat := range session.Seats {
		if strings.EqualFold(seat.Label, label) {
			seatIdx = i
			break
		}
	}
	if seatIdx < 0 {
		return nil, fmt.Errorf("unknown seat %q", seatLabel)
	}
	if roundNum <= 0 {
		roundNum = session.Rounds[len(session.Rounds)-1].Number
	}
	roundIdx := -1
	for i := range session.Rounds {
		if session.Rounds[i].Number == roundNum {
			roundIdx = i
			break
		}
	}
	if roundIdx < 0 {
		return nil, fmt.Errorf("round %d not found", roundNum)
	}
	rec := &session.Rounds[roundIdx]
	stmtIdx := -1
	for i := range rec.Statements {
		if strings.EqualFold(rec.Statements[i].SeatLabel, label) {
			stmtIdx = i
			break
		}
	}
	if stmtIdx < 0 {
		return nil, fmt.Errorf("seat %q has no statement in round %d", label, roundNum)
	}

	seat := session.Seats[seatIdx]
	seatCtx := e.contextForModel(session.Context, seat.ContextWindow, session.Mode)
	var msgs []magpie.ChatMessage
	if roundNum == 1 {
		msgs = buildOpeningMessages(seat, session.Topic, seatCtx, session.Mode)
	} else {
		prev := session.Rounds[roundIdx-1]
		prev.Statements = append([]Statement(nil), prev.Statements...)
		lastActive := make(map[string]*Statement)
		for i := 0; i < roundIdx; i++ {
			for j := range session.Rounds[i].Statements {
				st := &session.Rounds[i].Statements[j]
				if !st.Absent {
					cp := *st
					lastActive[st.SeatLabel] = &cp
				}
			}
		}
		msgs = buildCrossExamMessages(seat, session.Topic, seatCtx, session.Mode, roundNum, session.MaxRounds, prev, lastActive, rec.FollowUp)
	}

	old := rec.Statements[stmtIdx]
	st, seatErr := e.callSeat(ctx, session, seat, seatIdx, roundNum, rec.Phase, msgs)
	if seatErr != nil {
		return session, seatErr
	}
	if err := ctx.Err(); err != nil {
		return session, fmt.Errorf("seat retry cancelled: %w", err)
	}

	session.TotalPromptTokens -= old.PromptTokens
	session.TotalCompletionTokens -= old.CompletionTokens
	session.EstimatedCostUSD -= old.EstimatedCostUSD
	if session.TotalPromptTokens < 0 {
		session.TotalPromptTokens = 0
	}
	if session.TotalCompletionTokens < 0 {
		session.TotalCompletionTokens = 0
	}
	if session.EstimatedCostUSD < 0 {
		session.EstimatedCostUSD = 0
	}
	session.TotalPromptTokens += st.PromptTokens
	session.TotalCompletionTokens += st.CompletionTokens
	session.EstimatedCostUSD += st.EstimatedCostUSD
	st.Retried = true
	rec.Statements[stmtIdx] = st

	rec.ActiveCount, rec.ConvergedCount, rec.DeadlockCount = 0, 0, 0
	for i := range rec.Statements {
		s := &rec.Statements[i]
		if !s.Absent {
			rec.ActiveCount++
			switch s.Status {
			case StatusConverge:
				rec.ConvergedCount++
			case StatusDeadlock:
				rec.DeadlockCount++
			}
		}
	}
	if rec.Phase == PhaseCrossExamination {
		rec.BordaScores = computeBordaScores(session.Seats, rec.Statements)
	}

	if session.Verdict != nil {
		stopReason := session.Verdict.StopReason
		session.EstimatedCostUSD -= session.JudgeCostUSD
		if session.EstimatedCostUSD < 0 {
			session.EstimatedCostUSD = 0
		}
		if err := session.initBudget(); err != nil {
			return session, err
		}
		borda := rec.BordaScores
		if borda == nil {
			borda = session.Verdict.BordaScores
		}
		verdict, usage, cost, judgeErr := e.synthesizeVerdict(ctx, session, stopReason, borda)
		if judgeErr != nil {
			return session, judgeErr
		}
		if err := ctx.Err(); err != nil {
			return session, fmt.Errorf("judge retry cancelled: %w", err)
		}
		session.TotalPromptTokens += usage.PromptTokens
		session.TotalCompletionTokens += usage.CompletionTokens
		session.EstimatedCostUSD += cost
		session.JudgeCostUSD = cost
		session.Verdict = verdict
		enrichVerdict(session, verdict, cost)
	}

	if len(e.signingKey) > 0 {
		if err := SignSession(session, e.signingKey); err != nil {
			return session, err
		}
	} else if session.Signature != nil {
		session.Signature = nil
	}
	session.UpdatedAt = e.nowFn().UTC()
	if e.store != nil {
		if _, err := e.store.Save(session); err != nil {
			return session, fmt.Errorf("persist retried session %s: %w", session.ID, err)
		}
	}
	return session, nil
}
