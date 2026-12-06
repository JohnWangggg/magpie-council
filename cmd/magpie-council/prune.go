package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"magpie-council/internal/debate"
	"magpie-council/internal/store"
)

// pruneTargets are the statuses `prune` will touch. Running is deliberately
// absent: a running debate is live work, not clutter, and deleting it mid-flight
// would be a data-loss bug rather than a cleanup.
var pruneTargets = map[string]bool{
	debate.SessionCompleted: true,
	debate.SessionFailed:    true,
}

func runPruneCLI(args []string) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	statusFlag := fs.String("status", "", "Comma-separated statuses to prune: completed,failed")
	olderThan := fs.Duration("older-than", 0, "Only prune sessions older than this (e.g. 168h)")
	force := fs.Bool("force", false, "Actually move matching sessions to the trash (default: preview only)")
	includeRunning := fs.Bool("include-running", false, "Also prune running sessions (refused by default)")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}

	raw := strings.TrimSpace(*statusFlag)
	if raw == "" {
		return errors.New("prune requires --status (completed, failed, or both); nothing is deleted without naming a status")
	}
	wanted := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		s := strings.ToLower(strings.TrimSpace(part))
		switch s {
		case "":
			continue
		case debate.SessionRunning:
			if !*includeRunning {
				return errors.New("refusing to prune running sessions; they are live work. Pass --include-running if you really mean it")
			}
			wanted[debate.SessionRunning] = true
		case debate.SessionCompleted, debate.SessionFailed:
			wanted[s] = true
		default:
			return fmt.Errorf("unknown status %q (want completed, failed, or running)", part)
		}
	}
	if len(wanted) == 0 {
		return errors.New("no valid status given")
	}

	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	sessions, err := st.List(0)
	if err != nil {
		return err
	}

	cutoff := time.Time{}
	if *olderThan > 0 {
		cutoff = time.Now().UTC().Add(-*olderThan)
	}

	var matches []*debate.Session
	for _, sess := range sessions {
		if sess == nil || !wanted[sess.Status] {
			continue
		}
		if !cutoff.IsZero() && !sess.CreatedAt.Before(cutoff) {
			continue
		}
		matches = append(matches, sess)
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].CreatedAt.Before(matches[j].CreatedAt) })

	if len(matches) == 0 {
		fmt.Println("nothing to prune")
		return nil
	}

	verb := "would prune"
	if *force {
		verb = "pruned"
	}
	for _, sess := range matches {
		fmt.Printf("%s %-9s %s  %s\n", verb, sess.Status, sess.CreatedAt.Format("2006-01-02 15:04"), topicOrIDForPrune(sess))
	}
	if !*force {
		fmt.Printf("\n%d session(s) match. Nothing was deleted: sessions go to the trash only with --force.\n", len(matches))
		fmt.Printf("Re-run with --force, or restore later with `magpie-council trash`.\n")
		return nil
	}

	pruned := 0
	for _, sess := range matches {
		if err := st.Delete(sess.ID); err != nil {
			return fmt.Errorf("prune %s: %w", sess.ID, err)
		}
		pruned++
	}
	fmt.Printf("\n%d session(s) moved to the trash; `magpie-council trash --restore latest` undoes the newest.\n", pruned)
	return nil
}

func topicOrIDForPrune(s *debate.Session) string {
	if t := strings.TrimSpace(s.Topic); t != "" {
		return t
	}
	return s.ID
}
