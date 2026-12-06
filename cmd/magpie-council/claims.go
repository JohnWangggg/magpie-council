package main

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/signing"
	"magpie-council/internal/store"
)

// claimsJSONOutput is the --json wrapper: the stored ledger plus its session identity.
type claimsJSONOutput struct {
	SessionID string                `json:"session_id"`
	Title     string                `json:"title,omitempty"`
	Claims    []debate.ClaimVerdict `json:"claims"`
}

// claimEntry keeps the claim's original ledger index so fallback IDs (C1, C2, …)
// stay identical to the dashboard after hold-first ordering.
type claimEntry struct {
	Index    int
	Decision debate.ClaimDecision
	Claim    debate.ClaimVerdict
}

type claimLabels struct {
	Session    string
	Status     string
	Claims     string
	Evidence   string
	Proposed   string
	Question   string
	NoQuestion string
	Hold       string
	Revise     string
	Approve    string
	Operator   string
	Judge      string
	Note       string
}

func claimLabelsFor(lang string) claimLabels {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
		return claimLabels{
			Session:    "会话",
			Status:     "状态",
			Claims:     "主张",
			Evidence:   "证据",
			Proposed:   "建议措辞",
			Question:   "需人工确认",
			NoQuestion: "裁判未给出具体问题",
			Hold:       "待定",
			Revise:     "改写",
			Approve:    "采纳",
			Operator:   "人工",
			Judge:      "裁判建议",
			Note:       "人工备注",
		}
	}
	return claimLabels{
		Session:    "Session",
		Status:     "Status",
		Claims:     "Claims",
		Evidence:   "Evidence",
		Proposed:   "Proposed copy",
		Question:   "Operator question",
		NoQuestion: "none",
		Hold:       "hold",
		Revise:     "revise",
		Approve:    "approve",
		Operator:   "operator",
		Judge:      "Judge recommendation",
		Note:       "Operator note",
	}
}

func (l claimLabels) decision(d debate.ClaimDecision) string {
	switch d {
	case debate.ClaimApprove:
		return l.Approve
	case debate.ClaimRevise:
		return l.Revise
	default:
		return l.Hold
	}
}

// claimDisplayDecision maps unknown stored decisions to hold, as the dashboard does.
func claimDisplayDecision(d debate.ClaimDecision) debate.ClaimDecision {
	switch d {
	case debate.ClaimApprove, debate.ClaimRevise, debate.ClaimHold:
		return d
	default:
		return debate.ClaimHold
	}
}

// claimDecisionRank is the dashboard's hold → revise → approve order.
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

// orderedClaims returns claims in hold → revise → approve order, stable within a
// decision, while retaining each claim's original index. An operator decision
// overrides the judge's recommendation for ordering, matching the dashboard.
func orderedClaims(claims []debate.ClaimVerdict) []claimEntry {
	entries := make([]claimEntry, 0, len(claims))
	for i, c := range claims {
		entries = append(entries, claimEntry{
			Index:    i,
			Decision: debate.EffectiveClaimDecision(c),
			Claim:    c,
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return claimDecisionRank(entries[i].Decision) < claimDecisionRank(entries[j].Decision)
	})
	return entries
}

func claimDisplayID(c debate.ClaimVerdict, index int) string {
	if id := strings.TrimSpace(c.ID); id != "" {
		return id
	}
	return "C" + strconv.Itoa(index+1)
}

func claimCounts(claims []debate.ClaimVerdict) (hold, revise, approve int) {
	for _, c := range claims {
		switch debate.EffectiveClaimDecision(c) {
		case debate.ClaimApprove:
			approve++
		case debate.ClaimRevise:
			revise++
		default:
			hold++
		}
	}
	return hold, revise, approve
}

// claimEvidenceLine renders "[ok|MISS] <seat> r<round>: <quote>"; round 0 means
// the stored ledger never verified or located the quote, shown as "r?".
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

func claimsOf(sess *debate.Session) []debate.ClaimVerdict {
	if sess == nil || sess.Verdict == nil {
		return nil
	}
	return sess.Verdict.Claims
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

func newClaimsJSONOutput(sess *debate.Session, claims []debate.ClaimVerdict) claimsJSONOutput {
	return claimsJSONOutput{
		SessionID: sess.ID,
		Title:     claimsSessionTitle(sess),
		Claims:    claims,
	}
}

// formatClaimsMarkdown is pure: given a loaded session it renders the operator
// ledger in hold → revise → approve order. Empty claims render as "".
func formatClaimsMarkdown(sess *debate.Session, lang string) string {
	claims := claimsOf(sess)
	if len(claims) == 0 {
		return ""
	}
	l := claimLabelsFor(lang)
	hold, revise, approve := claimCounts(claims)

	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", claimsSessionTitle(sess))
	fmt.Fprintf(&b, "- %s: `%s`\n", l.Session, sess.ID)
	if status := strings.TrimSpace(sess.Status); status != "" {
		fmt.Fprintf(&b, "- %s: `%s`\n", l.Status, status)
	}
	fmt.Fprintf(&b, "- %s: %d (%s %d · %s %d · %s %d)\n",
		l.Claims, len(claims), l.Hold, hold, l.Revise, revise, l.Approve, approve)

	for _, entry := range orderedClaims(claims) {
		c := entry.Claim
		_, hasOperator := debate.ParseClaimDecision(string(c.OperatorDecision))
		if hasOperator {
			fmt.Fprintf(&b, "\n## %s · %s · %s\n\n%s\n",
				claimDisplayID(c, entry.Index), l.decision(entry.Decision), l.Operator, c.Claim)
		} else {
			fmt.Fprintf(&b, "\n## %s · %s\n\n%s\n",
				claimDisplayID(c, entry.Index), l.decision(entry.Decision), c.Claim)
		}
		if proposed := strings.TrimSpace(c.ProposedCopy); proposed != "" {
			fmt.Fprintf(&b, "\n**%s:** %s\n", l.Proposed, proposed)
		}
		if hasOperator {
			fmt.Fprintf(&b, "\n**%s:** %s\n", l.Judge, l.decision(claimDisplayDecision(c.Decision)))
			if note := strings.TrimSpace(c.OperatorNote); note != "" {
				fmt.Fprintf(&b, "\n**%s:** %s\n", l.Note, note)
			}
		}
		if entry.Decision == debate.ClaimHold {
			question := strings.TrimSpace(c.OperatorQuestion)
			if question == "" {
				question = l.NoQuestion
			}
			fmt.Fprintf(&b, "\n**%s:** %s\n", l.Question, question)
		}
		if len(c.Evidence) > 0 {
			fmt.Fprintf(&b, "\n**%s:**\n", l.Evidence)
			for _, e := range c.Evidence {
				fmt.Fprintf(&b, "- %s\n", claimEvidenceLine(e))
			}
		}
	}
	return b.String()
}

// repeatedFlag collects a repeatable flag such as --decide C1=approve --decide C2=hold.
type repeatedFlag []string

func (f *repeatedFlag) String() string { return strings.Join(*f, ",") }

func (f *repeatedFlag) Set(value string) error {
	*f = append(*f, value)
	return nil
}

func claimOperatorKeyDefault() string {
	return strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_OPERATOR_KEY"))
}

func claimOperatorDefault() string {
	if v := strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_OPERATOR")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("USER")); v != "" {
		return v
	}
	return "cli"
}

func runClaimsCLI(args []string) error {
	userCfg, _ := config.Load("")
	fs := flag.NewFlagSet("claims", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	asJSON := fs.Bool("json", false, "Output session id, title, and raw claims as JSON")
	langFlag := fs.String("lang", userCfg.EffectiveLanguage(), "Output language: zh or en")
	var decides repeatedFlag
	fs.Var(&decides, "decide", "Record an operator decision as CLAIM=approve|revise|hold, or CLAIM= to clear (repeatable)")
	note := fs.String("note", "", "Note stored with every --decide entry (max 300 characters)")
	operator := fs.String("operator", claimOperatorDefault(), "Operator name recorded in the approval history")
	operatorKey := fs.String("operator-key", claimOperatorKeyDefault(), "Ed25519 private key that signs each approval (default: MAGPIE_COUNCIL_OPERATOR_KEY)")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	noteSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "note" {
			noteSet = true
		}
	})

	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}

	var sess *debate.Session
	if fs.NArg() > 0 {
		sess, err = st.Load(fs.Arg(0))
		if err != nil {
			return err
		}
	} else {
		sessions, err := st.List(1)
		if err != nil {
			return err
		}
		if len(sessions) == 0 {
			return fmt.Errorf("no saved sessions found in %s", st.BaseDir())
		}
		sess = sessions[0]
	}

	for _, spec := range decides {
		ref, raw, found := strings.Cut(spec, "=")
		ref = strings.TrimSpace(ref)
		if !found || ref == "" {
			return fmt.Errorf("--decide expects CLAIM=approve|revise|hold, got %q", spec)
		}
		var decision debate.ClaimDecision
		if strings.TrimSpace(raw) != "" {
			parsed, ok := debate.ParseClaimDecision(raw)
			if !ok {
				return fmt.Errorf("--decide %q: unknown decision %q (use approve, revise, or hold; empty clears)", ref, strings.TrimSpace(raw))
			}
			decision = parsed
		}
		var notePtr *string
		if noteSet {
			notePtr = note
		}
		meta := store.ClaimActionMeta{Operator: *operator, Source: "cli"}
		if path := strings.TrimSpace(*operatorKey); path != "" {
			key, keyErr := signing.LoadPrivateKey(path)
			if keyErr != nil {
				return keyErr
			}
			meta.SigningKey = key
		}
		if sess, err = st.SetClaimDecision(sess.ID, ref, decision, notePtr, meta); err != nil {
			return err
		}
	}

	claims := claimsOf(sess)
	if len(claims) == 0 {
		return fmt.Errorf("session %q has no claims in its verdict ledger", sess.ID)
	}
	if *asJSON {
		return writeJSON(os.Stdout, newClaimsJSONOutput(sess, claims))
	}
	fmt.Print(formatClaimsMarkdown(sess, *langFlag))
	return nil
}
