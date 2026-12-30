// Package report renders council sessions into shareable artifacts.
package report

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"magpie-council/internal/debate"
)

type adrLabels struct {
	Title        string
	Status       string
	Proposed     string
	Accepted     string
	Partially    string
	Session      string
	Date         string
	Judge        string
	Rounds       string
	Cost         string
	Budget       string
	Context      string
	PriorStance  string
	Decision     string
	Consequences string
	Consensus    string
	Disagreement string
	// SingleConsult marks a one-seat run: there is no second seat to agree or
	// disagree with, so "consensus" and "unresolved disagreements" would be fiction.
	SingleConsult     string
	PeerReview        string
	Pro               string
	Con               string
	Ledger            string
	Provenance        string
	Transcript        string
	Report            string
	OperatorNote      string
	JudgeCall         string
	NoClaims          string
	Signature         string
	Signed            string
	Unsigned          string
	SignatureOK       string
	SignatureBad      string
	Fingerprint       string
	SignedAt          string
	VerifyWith        string
	ApprovalHistory   string
	ApprovalCleared   string
	ApprovalNote      string
	ApprovalSigned    string
	ApprovalUnsigned  string
	ApprovalInvalid   string
	ApprovalSummaryLn string
}

func adrLabelsFor(lang string) adrLabels {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
		return adrLabels{
			Title: "ADR", Status: "状态", Proposed: "提议中", Accepted: "已签核",
			Partially: "部分签核", Session: "会话", Date: "日期", Judge: "裁判",
			Rounds: "轮次", Cost: "估算费用", Budget: "费用预算", Context: "背景", PriorStance: "会前先验立场（对席位保密）", Decision: "决策",
			Consequences: "影响", Consensus: "核心共识", Disagreement: "未解决分歧",
			SingleConsult: "单模型咨询（未经同行评议）", PeerReview: "同行评议",
			Pro: "正方", Con: "反方", Ledger: "主张与证据", Provenance: "溯源",
			Transcript: "完整纪要", Report: "离线战报", OperatorNote: "人工备注",
			JudgeCall: "裁判建议", NoClaims: "本次裁决没有可执行主张。",
			Signature: "签名", Signed: "已签名", Unsigned: "未签名",
			SignatureOK: "签名有效", SignatureBad: "签名无效",
			Fingerprint: "指纹", SignedAt: "签名时间",
			VerifyWith: "验证命令", ApprovalHistory: "审批记录",
			ApprovalCleared: "清除裁决", ApprovalNote: "备注",
			ApprovalSigned: "已签", ApprovalUnsigned: "未签", ApprovalInvalid: "签名无效",
		}
	}
	return adrLabels{
		Title: "ADR", Status: "Status", Proposed: "Proposed", Accepted: "Accepted",
		Partially: "Partially accepted", Session: "Session", Date: "Date", Judge: "Judge",
		Rounds: "Rounds", Cost: "Estimated cost", Budget: "Budget", Context: "Context", PriorStance: "Pre-debate stance (hidden from seats)", Decision: "Decision",
		Consequences: "Consequences", Consensus: "Core consensus", Disagreement: "Unresolved disagreements",
		SingleConsult: "Single-model consultation (no peer review)", PeerReview: "Peer review",
		Pro: "Pro", Con: "Con", Ledger: "Claims and evidence", Provenance: "Provenance",
		Transcript: "Transcript", Report: "Visual report", OperatorNote: "Operator note",
		JudgeCall: "Judge recommendation", NoClaims: "This verdict has no actionable claims.",
		Signature: "Signature", Signed: "Signed", Unsigned: "Unsigned",
		SignatureOK: "Signature valid", SignatureBad: "Signature invalid",
		Fingerprint: "Fingerprint", SignedAt: "Signed at",
		VerifyWith: "Verify with", ApprovalHistory: "Approval history",
		ApprovalCleared: "cleared", ApprovalNote: "note",
		ApprovalSigned: "signed", ApprovalUnsigned: "unsigned", ApprovalInvalid: "signature invalid",
	}
}

// adrStatus reports whether humans have signed off every claim. A judge-only
// approve is not sign-off; it stays "proposed" until an operator resolves it.
func adrStatus(claims []debate.ClaimVerdict, l adrLabels) string {
	if len(claims) == 0 {
		return l.Proposed
	}
	signed := 0
	for _, c := range claims {
		if _, ok := debate.ParseClaimDecision(string(c.OperatorDecision)); ok {
			signed++
		}
	}
	switch signed {
	case 0:
		return l.Proposed
	case len(claims):
		return l.Accepted
	default:
		return fmt.Sprintf("%s (%d/%d)", l.Partially, signed, len(claims))
	}
}

// RenderADR turns a council session into an ADR-shaped Markdown document so the
// verdict can live next to the code or in a PR instead of only in a dashboard.
func RenderADR(sess *debate.Session, lang string) string {
	if sess == nil {
		return ""
	}
	l := adrLabelsFor(lang)
	var claims []debate.ClaimVerdict
	if sess.Verdict != nil {
		claims = sess.Verdict.Claims
	}
	var b strings.Builder

	fmt.Fprintf(&b, "# %s: %s\n\n", l.Title, claimsSessionTitle(sess))
	fmt.Fprintf(&b, "- **%s**: %s\n", l.Status, adrStatus(claims, l))
	fmt.Fprintf(&b, "- **%s**: `%s`\n", l.Session, sess.ID)
	if !sess.CreatedAt.IsZero() {
		fmt.Fprintf(&b, "- **%s**: %s\n", l.Date, sess.CreatedAt.Format("2006-01-02"))
	}
	if sess.Verdict != nil && sess.Verdict.JudgeModel != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", l.Judge, sess.Verdict.JudgeModel)
	}
	fmt.Fprintf(&b, "- **%s**: %d/%d\n", l.Rounds, len(sess.Rounds), sess.MaxRounds)
	if sess.EstimatedCostUSD > 0 || sess.MaxCostUSD > 0 {
		if sess.MaxCostUSD > 0 {
			fmt.Fprintf(&b, "- **%s**: ~$%.4f / $%.4f %s\n", l.Cost, sess.EstimatedCostUSD, sess.MaxCostUSD, l.Budget)
		} else {
			fmt.Fprintf(&b, "- **%s**: ~$%.4f\n", l.Cost, sess.EstimatedCostUSD)
		}
	}

	// A one-seat run has no peers: say so before the reader assumes a council
	// agreed with itself.
	singleSeat := len(sess.Seats) == 1
	if singleSeat {
		fmt.Fprintf(&b, "\n> %s\n", l.SingleConsult)
	}
	if prior := strings.TrimSpace(sess.HostPosition); prior != "" {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", l.PriorStance, prior)
	}

	if topic := strings.TrimSpace(sess.Topic); topic != "" {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", l.Context, topic)
	}
	if ctx := strings.TrimSpace(sess.Context); ctx != "" {
		fmt.Fprintf(&b, "\n%s\n", ctx)
	}

	if sess.Verdict == nil {
		return b.String()
	}
	if summary := strings.TrimSpace(sess.Verdict.Summary); summary != "" {
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", l.Decision, summary)
	}
	if len(sess.Verdict.Recommendations) > 0 {
		for i, rec := range sess.Verdict.Recommendations {
			fmt.Fprintf(&b, "\n%d. %s", i+1, strings.TrimSpace(rec))
		}
		b.WriteString("\n")
	}

	b.WriteString(debate.FormatCriteriaMarkdown(sess.Criteria, sess.Verdict.Scores, lang))

	fmt.Fprintf(&b, "\n## %s\n", l.Consequences)
	if singleSeat {
		// One model cannot agree with itself; label the list for what it is and
		// drop the disagreement section entirely.
		if len(sess.Verdict.Consensus) > 0 {
			fmt.Fprintf(&b, "\n**%s**\n", l.Decision)
			for _, item := range sess.Verdict.Consensus {
				fmt.Fprintf(&b, "\n- %s", strings.TrimSpace(item))
			}
			b.WriteString("\n")
		}
	} else if len(sess.Verdict.Consensus) > 0 {
		fmt.Fprintf(&b, "\n**%s**\n", l.Consensus)
		for _, item := range sess.Verdict.Consensus {
			fmt.Fprintf(&b, "\n- %s", strings.TrimSpace(item))
		}
		b.WriteString("\n")
	}
	if len(sess.Verdict.Disagreements) > 0 && !singleSeat {
		fmt.Fprintf(&b, "\n**%s**\n", l.Disagreement)
		for _, d := range sess.Verdict.Disagreements {
			fmt.Fprintf(&b, "\n- **%s**\n  - %s: %s\n  - %s: %s\n",
				strings.TrimSpace(d.Issue), l.Pro, strings.TrimSpace(d.Pro), l.Con, strings.TrimSpace(d.Con))
		}
	}

	fmt.Fprintf(&b, "\n## %s\n", l.Ledger)
	if len(claims) == 0 {
		fmt.Fprintf(&b, "\n%s\n", l.NoClaims)
	}
	for _, entry := range orderedClaims(claims) {
		c := entry.Claim
		fmt.Fprintf(&b, "\n### %s · %s\n\n%s\n", debate.ClaimDisplayID(c, entry.Index), claimDecisionLabel(entry.Decision, lang), strings.TrimSpace(c.Claim))
		if _, ok := debate.ParseClaimDecision(string(c.OperatorDecision)); ok {
			judge := claimDisplayDecision(c.Decision)
			fmt.Fprintf(&b, "\n- **%s**: %s\n", l.JudgeCall, claimDecisionLabel(judge, lang))
		}
		if note := strings.TrimSpace(c.OperatorNote); note != "" {
			fmt.Fprintf(&b, "\n- **%s**: %s\n", l.OperatorNote, note)
		}
		if len(c.Approvals) > 0 {
			fmt.Fprintf(&b, "\n**%s**\n", l.ApprovalHistory)
			for _, a := range c.Approvals {
				action := l.ApprovalNote
				if a.Action == "decide" {
					action = claimDecisionLabel(a.Decision, lang)
				} else if a.Action == "clear" {
					action = l.ApprovalCleared
				}
				sigStatus := debate.VerifyApproval(sess.ID, c, a)
				sigLabel := l.ApprovalUnsigned
				if sigStatus.Present {
					if sigStatus.Valid {
						sigLabel = l.ApprovalSigned
					} else {
						sigLabel = l.ApprovalInvalid
					}
				}
				line := fmt.Sprintf("- %s · %s · %s · %s", a.Operator, action, a.At.Format("2006-01-02 15:04"), sigLabel)
				if n := strings.TrimSpace(a.Note); n != "" {
					line += " · " + n
				}
				fmt.Fprintln(&b, line)
			}
		}
		if len(c.Evidence) > 0 {
			b.WriteString("\n")
			for _, e := range c.Evidence {
				fmt.Fprintf(&b, "- %s\n", claimEvidenceLine(e))
			}
		}
	}

	fmt.Fprintf(&b, "\n## %s\n\n", l.Signature)
	status := debate.VerifySession(sess)
	switch {
	case !status.Present:
		fmt.Fprintf(&b, "- **%s**: %s\n", l.Status, l.Unsigned)
	case status.Valid:
		fmt.Fprintf(&b, "- **%s**: %s\n", l.Status, l.SignatureOK)
		fmt.Fprintf(&b, "- **%s**: `%s`\n", l.Fingerprint, status.Fingerprint)
		if !status.SignedAt.IsZero() {
			fmt.Fprintf(&b, "- **%s**: %s\n", l.SignedAt, status.SignedAt.Format(time.RFC3339))
		}
	default:
		fmt.Fprintf(&b, "- **%s**: %s (%s)\n", l.Status, l.SignatureBad, status.Error)
	}
	verifyCmd := fmt.Sprintf("magpie-council verify %s", sess.ID)
	if status.Valid && status.Fingerprint != "" {
		// Pinning the fingerprint out of band stops a rewritten session.json
		// from swapping in a different signing key.
		verifyCmd += " --expect-fingerprint " + status.Fingerprint
	}
	fmt.Fprintf(&b, "- **%s**: `%s`\n", l.VerifyWith, verifyCmd)

	fmt.Fprintf(&b, "\n## %s\n\n", l.Provenance)
	if sess.TranscriptPath != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", l.Transcript, sess.TranscriptPath)
	}
	if sess.ReportHTMLPath != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", l.Report, sess.ReportHTMLPath)
	}
	return b.String()
}

type claimEntry struct {
	Index    int
	Decision debate.ClaimDecision
	Claim    debate.ClaimVerdict
}

func orderedClaims(claims []debate.ClaimVerdict) []claimEntry {
	entries := make([]claimEntry, 0, len(claims))
	for i, c := range claims {
		entries = append(entries, claimEntry{Index: i, Decision: debate.EffectiveClaimDecision(c), Claim: c})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return claimDecisionRank(entries[i].Decision) < claimDecisionRank(entries[j].Decision)
	})
	return entries
}

func claimDecisionRank(d debate.ClaimDecision) int {
	switch claimDisplayDecision(d) {
	case debate.ClaimApprove:
		return 2
	case debate.ClaimRevise:
		return 1
	default:
		return 0
	}
}

func claimDisplayDecision(d debate.ClaimDecision) debate.ClaimDecision {
	switch d {
	case debate.ClaimApprove, debate.ClaimRevise, debate.ClaimHold:
		return d
	default:
		return debate.ClaimHold
	}
}

func claimDecisionLabel(d debate.ClaimDecision, lang string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
		switch d {
		case debate.ClaimApprove:
			return "采纳"
		case debate.ClaimRevise:
			return "改写"
		default:
			return "待定"
		}
	}
	switch d {
	case debate.ClaimApprove:
		return "adopt"
	case debate.ClaimRevise:
		return "revise"
	default:
		return "hold"
	}
}

func claimEvidenceLine(e debate.ClaimEvidence) string {
	status := "MISS"
	if e.Verified {
		status = "ok"
	}
	round := "?"
	if e.Round > 0 {
		round = strconv.Itoa(e.Round)
	}
	line := fmt.Sprintf("[%s] %s r%s: %s", status, e.SeatLabel, round, e.Quote)
	if source := strings.TrimSpace(e.Source); source != "" {
		line += " · " + source
		if e.SourceVerified {
			line += " ✓"
		} else {
			line += " ?"
		}
	}
	return line
}

func claimsSessionTitle(sess *debate.Session) string {
	if sess == nil {
		return ""
	}
	if title := strings.TrimSpace(sess.Title); title != "" {
		return title
	}
	if topic := strings.TrimSpace(sess.Topic); topic != "" {
		if line, _, found := strings.Cut(topic, "\n"); found {
			return strings.TrimSpace(line)
		}
		return topic
	}
	return sess.ID
}
