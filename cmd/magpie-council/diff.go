package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/store"
)

type diffLabels struct {
	Title       string
	From        string
	To          string
	Claims      string
	Evidence    string
	AddedClaims string
	Removed     string
	Changed     string
	AddedCons   string
	RemovedCons string
	AddedRecs   string
	RemovedRecs string
	NoChanges   string
	NoClaims    string
	Decision    string
}

func diffLabelsFor(lang string) diffLabels {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
		return diffLabels{
			Title: "议会差异", From: "旧", To: "新", Claims: "主张",
			Evidence: "证据命中", AddedClaims: "新增主张", Removed: "删除主张",
			Changed: "决策变化", AddedCons: "新增共识", RemovedCons: "移除共识",
			AddedRecs: "新增建议", RemovedRecs: "移除建议", NoChanges: "两次裁决没有差异。",
			NoClaims: "没有可比较的主张。", Decision: "决策",
		}
	}
	return diffLabels{
		Title: "Council diff", From: "From", To: "To", Claims: "Claims",
		Evidence: "Evidence verified", AddedClaims: "Added claims", Removed: "Removed claims",
		Changed: "Decision changes", AddedCons: "Added consensus", RemovedCons: "Removed consensus",
		AddedRecs: "Added recommendations", RemovedRecs: "Removed recommendations",
		NoChanges: "No differences between the two verdicts.", NoClaims: "No claims to compare.",
		Decision: "Decision",
	}
}

func evidenceStats(v *debate.Verdict) (verified, total int) {
	if v == nil {
		return 0, 0
	}
	for _, c := range v.Claims {
		for _, e := range c.Evidence {
			total++
			if e.Verified {
				verified++
			}
		}
	}
	return verified, total
}

func claimKey(c debate.ClaimVerdict) string {
	return strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(c.Claim))), " ")
}

func claimDecisionCounts(claims []debate.ClaimVerdict) map[debate.ClaimDecision]int {
	counts := map[debate.ClaimDecision]int{}
	for _, c := range claims {
		counts[debate.EffectiveClaimDecision(c)]++
	}
	return counts
}

func stringSet(items []string) map[string]bool {
	out := make(map[string]bool, len(items))
	for _, item := range items {
		key := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(item))), " ")
		if key != "" {
			out[key] = true
		}
	}
	return out
}

// renderDiff compares two verdicts for "what changed since last time". Claims
// are matched by normalized text because positional IDs are not stable across
// runs; unmatched claims are reported as added/removed instead of guessed.
func renderDiff(from, to *debate.Session, lang string) string {
	l := diffLabelsFor(lang)
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", l.Title)
	fmt.Fprintf(&b, "- **%s**: `%s` (%s) — `%s`\n", l.From, from.ID, from.CreatedAt.Format("2006-01-02"), judgeModel(from))
	fmt.Fprintf(&b, "- **%s**: `%s` (%s) — `%s`\n", l.To, to.ID, to.CreatedAt.Format("2006-01-02"), judgeModel(to))

	fromClaims, toClaims := claimsOf(from), claimsOf(to)
	fc, tc := claimDecisionCounts(fromClaims), claimDecisionCounts(toClaims)
	fmt.Fprintf(&b, "- **%s**: %d → %d (%s)\n", l.Claims, len(fromClaims), len(toClaims),
		fmt.Sprintf("%s %d→%d · %s %d→%d · %s %d→%d",
			claimDecisionLabel(debate.ClaimHold, lang), fc[debate.ClaimHold], tc[debate.ClaimHold],
			claimDecisionLabel(debate.ClaimRevise, lang), fc[debate.ClaimRevise], tc[debate.ClaimRevise],
			claimDecisionLabel(debate.ClaimApprove, lang), fc[debate.ClaimApprove], tc[debate.ClaimApprove]))
	fv, ft := evidenceStats(from.Verdict)
	tv, tt := evidenceStats(to.Verdict)
	fmt.Fprintf(&b, "- **%s**: %d/%d → %d/%d\n", l.Evidence, fv, ft, tv, tt)

	fromMap := make(map[string]debate.ClaimVerdict, len(fromClaims))
	toMap := make(map[string]debate.ClaimVerdict, len(toClaims))
	for _, c := range fromClaims {
		if key := claimKey(c); key != "" {
			fromMap[key] = c
		}
	}
	for _, c := range toClaims {
		if key := claimKey(c); key != "" {
			toMap[key] = c
		}
	}

	var added, removed, changed []string
	fromOrder := debate.ClaimDisplayOrder(fromClaims)
	toOrder := debate.ClaimDisplayOrder(toClaims)
	for _, i := range toOrder {
		c := toClaims[i]
		key := claimKey(c)
		if key == "" {
			continue
		}
		old, ok := fromMap[key]
		if !ok {
			added = append(added, fmt.Sprintf("- **%s · %s** — %s", debate.ClaimDisplayID(c, i), claimDecisionLabel(debate.EffectiveClaimDecision(c), lang), strings.TrimSpace(c.Claim)))
			continue
		}
		if debate.EffectiveClaimDecision(old) != debate.EffectiveClaimDecision(c) {
			changed = append(changed, fmt.Sprintf("- **%s** — %s: %s → %s",
				debate.ClaimDisplayID(c, i), strings.TrimSpace(c.Claim),
				claimDecisionLabel(debate.EffectiveClaimDecision(old), lang), claimDecisionLabel(debate.EffectiveClaimDecision(c), lang)))
		}
	}
	for _, i := range fromOrder {
		c := fromClaims[i]
		key := claimKey(c)
		if key == "" {
			continue
		}
		if _, ok := toMap[key]; !ok {
			removed = append(removed, fmt.Sprintf("- **%s · %s** — %s", debate.ClaimDisplayID(c, i), claimDecisionLabel(debate.EffectiveClaimDecision(c), lang), strings.TrimSpace(c.Claim)))
		}
	}

	changedAny := writeSection(&b, l.AddedClaims, added)
	changedAny = writeSection(&b, l.Removed, removed) || changedAny
	changedAny = writeSection(&b, l.Changed, changed) || changedAny

	if from.Verdict != nil && to.Verdict != nil {
		changedAny = writeStringDiff(&b, l.AddedCons, l.RemovedCons, from.Verdict.Consensus, to.Verdict.Consensus) || changedAny
		changedAny = writeStringDiff(&b, l.AddedRecs, l.RemovedRecs, from.Verdict.Recommendations, to.Verdict.Recommendations) || changedAny
	}
	if !changedAny {
		fmt.Fprintf(&b, "\n%s\n", l.NoChanges)
	}
	return b.String()
}

func judgeModel(s *debate.Session) string {
	if s != nil && s.Verdict != nil && s.Verdict.JudgeModel != "" {
		return s.Verdict.JudgeModel
	}
	return "-"
}

func writeSection(b *strings.Builder, title string, lines []string) bool {
	if len(lines) == 0 {
		return false
	}
	fmt.Fprintf(b, "\n## %s\n\n", title)
	for _, line := range lines {
		b.WriteString(line)
		b.WriteString("\n")
	}
	return true
}

func writeStringDiff(b *strings.Builder, addedTitle, removedTitle string, from, to []string) bool {
	fromSet, toSet := stringSet(from), stringSet(to)
	var added, removed []string
	for _, item := range to {
		key := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(item))), " ")
		if key != "" && !fromSet[key] {
			added = append(added, "- "+strings.TrimSpace(item))
		}
	}
	for _, item := range from {
		key := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(item))), " ")
		if key != "" && !toSet[key] {
			removed = append(removed, "- "+strings.TrimSpace(item))
		}
	}
	sort.SliceStable(added, func(i, j int) bool { return added[i] < added[j] })
	sort.SliceStable(removed, func(i, j int) bool { return removed[i] < removed[j] })
	changed := writeSection(b, addedTitle, added)
	changed = writeSection(b, removedTitle, removed) || changed
	return changed
}

func runDiffCLI(args []string) error {
	userCfg, _ := config.Load("")
	fs := flag.NewFlagSet("diff", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	langFlag := fs.String("lang", userCfg.EffectiveLanguage(), "Output language: zh or en")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("diff requires two session ids: <old> <new>")
	}
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	from, err := st.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	to, err := st.Load(fs.Arg(1))
	if err != nil {
		return err
	}
	fmt.Print(renderDiff(from, to, *langFlag))
	return nil
}
