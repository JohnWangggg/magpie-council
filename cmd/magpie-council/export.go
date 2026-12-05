package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/store"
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
	Decision     string
	Consequences string
	Consensus    string
	Disagreement string
	Pro          string
	Con          string
	Ledger       string
	Provenance   string
	Transcript   string
	Report       string
	OperatorNote string
	JudgeCall    string
	NoClaims     string
}

func adrLabelsFor(lang string) adrLabels {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
		return adrLabels{
			Title: "ADR", Status: "状态", Proposed: "提议中", Accepted: "已签核",
			Partially: "部分签核", Session: "会话", Date: "日期", Judge: "裁判",
			Rounds: "轮次", Cost: "估算费用", Budget: "费用预算", Context: "背景", Decision: "决策",
			Consequences: "影响", Consensus: "核心共识", Disagreement: "未解决分歧",
			Pro: "正方", Con: "反方", Ledger: "主张与证据", Provenance: "溯源",
			Transcript: "完整纪要", Report: "离线战报", OperatorNote: "人工备注",
			JudgeCall: "裁判建议", NoClaims: "本次裁决没有可执行主张。",
		}
	}
	return adrLabels{
		Title: "ADR", Status: "Status", Proposed: "Proposed", Accepted: "Accepted",
		Partially: "Partially accepted", Session: "Session", Date: "Date", Judge: "Judge",
		Rounds: "Rounds", Cost: "Estimated cost", Budget: "Budget", Context: "Context", Decision: "Decision",
		Consequences: "Consequences", Consensus: "Core consensus", Disagreement: "Unresolved disagreements",
		Pro: "Pro", Con: "Con", Ledger: "Claims and evidence", Provenance: "Provenance",
		Transcript: "Transcript", Report: "Visual report", OperatorNote: "Operator note",
		JudgeCall: "Judge recommendation", NoClaims: "This verdict has no actionable claims.",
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

// renderADR turns a council session into an ADR-shaped Markdown document so the
// verdict can live next to the code or in a PR instead of only in a dashboard.
func renderADR(sess *debate.Session, lang string) string {
	if sess == nil {
		return ""
	}
	l := adrLabelsFor(lang)
	claims := claimsOf(sess)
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
	if len(sess.Verdict.Consensus) > 0 {
		fmt.Fprintf(&b, "\n**%s**\n", l.Consensus)
		for _, item := range sess.Verdict.Consensus {
			fmt.Fprintf(&b, "\n- %s", strings.TrimSpace(item))
		}
		b.WriteString("\n")
	}
	if len(sess.Verdict.Disagreements) > 0 {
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
		fmt.Fprintf(&b, "\n### %s · %s\n\n%s\n", claimDisplayID(c, entry.Index), claimDecisionLabel(entry.Decision, lang), strings.TrimSpace(c.Claim))
		if _, ok := debate.ParseClaimDecision(string(c.OperatorDecision)); ok {
			judge := claimDisplayDecision(c.Decision)
			fmt.Fprintf(&b, "\n- **%s**: %s\n", l.JudgeCall, claimDecisionLabel(judge, lang))
			if note := strings.TrimSpace(c.OperatorNote); note != "" {
				fmt.Fprintf(&b, "- **%s**: %s\n", l.OperatorNote, note)
			}
		}
		if len(c.Evidence) > 0 {
			b.WriteString("\n")
			for _, e := range c.Evidence {
				fmt.Fprintf(&b, "- %s\n", claimEvidenceLine(e))
			}
		}
	}

	fmt.Fprintf(&b, "\n## %s\n\n", l.Provenance)
	if sess.TranscriptPath != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", l.Transcript, sess.TranscriptPath)
	}
	if sess.ReportHTMLPath != "" {
		fmt.Fprintf(&b, "- **%s**: `%s`\n", l.Report, sess.ReportHTMLPath)
	}
	return b.String()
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

func runExportCLI(args []string) error {
	userCfg, _ := config.Load("")
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	format := fs.String("format", "adr", "Output format (adr)")
	outPath := fs.String("out", "", "Write to a file instead of stdout")
	langFlag := fs.String("lang", userCfg.EffectiveLanguage(), "Output language: zh or en")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return fmt.Errorf("export requires a session id")
	}
	if strings.ToLower(strings.TrimSpace(*format)) != "adr" {
		return fmt.Errorf("unsupported export format %q (only adr)", *format)
	}
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	sess, err := st.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	doc := renderADR(sess, *langFlag)
	if strings.TrimSpace(*outPath) == "" {
		fmt.Print(doc)
		return nil
	}
	if err := os.WriteFile(*outPath, []byte(doc), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s\n", *outPath)
	return nil
}
