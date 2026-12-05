package main

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/report"
	"magpie-council/internal/store"
)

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
	doc := report.RenderADR(sess, *langFlag)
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
