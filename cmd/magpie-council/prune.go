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

func runPruneCLI(args []string) error {
	fs := flag.NewFlagSet("prune", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	statusFlag := fs.String("status", "", "Comma-separated statuses to prune: completed,failed")
	olderThan := fs.Duration("older-than", 0, "Only prune sessions older than this (e.g. 168h)")
	force := fs.Bool("force", false, "Actually move matching sessions to the trash (default: preview only)")
	includeRunning := fs.Bool("include-running", false, "Also prune running sessions (refused by default)")
	orphans := fs.Bool("orphans", false, "Also list/remove session directories with no session.json (crashed runs)")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}

	if *olderThan < 0 {
		// A negative cutoff lands in the future, which would mark every session as
		// "older than" and prune the whole archive.
		return errors.New("--older-than must be >= 0")
	}
	raw := strings.TrimSpace(*statusFlag)
	if raw == "" && !*orphans {
		return errors.New("prune requires --status (completed, failed, or both) or --orphans; nothing is deleted without naming a target")
	}
	if *orphans && raw != "" {
		return errors.New("choose --status or --orphans, not both")
	}
	if *orphans {
		return runPruneOrphans(*dataDir, *olderThan, *force)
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
		case debate.SessionCompleted, debate.SessionFailed, debate.SessionCancelled:
			wanted[s] = true
		default:
			return fmt.Errorf("unknown status %q (want completed, failed, cancelled, or running)", part)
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

	pruned, skipped := 0, 0
	for _, sess := range matches {
		if err := st.Delete(sess.ID); err != nil {
			if errors.Is(err, store.ErrSessionLocked) {
				// A run that started between listing and deleting is not ours to
				// kill; skip it and keep going rather than aborting half-done.
				fmt.Printf("skipped %s: still running\n", sess.ID)
				skipped++
				continue
			}
			return fmt.Errorf("prune %s: %w", sess.ID, err)
		}
		pruned++
	}
	fmt.Printf("\n%d session(s) moved to the trash; `magpie-council trash --restore latest` undoes the newest.\n", pruned)
	if skipped > 0 {
		fmt.Printf("%d session(s) skipped because they started running.\n", skipped)
	}
	return nil
}

func topicOrIDForPrune(s *debate.Session) string {
	if t := strings.TrimSpace(s.Topic); t != "" {
		return t
	}
	return s.ID
}

// runPruneOrphans reports or removes directories a crashed run left behind.
// These contain no session.json, so there is no decision data to lose; the risk
// is deleting a directory that a live run is still populating, which the lock
// probe and the age floor both guard against.
func pluralDir(n int) string {
	if n == 1 {
		return "directory"
	}
	return "directories"
}

func runPruneOrphans(dataDir string, olderThan time.Duration, force bool) error {
	if olderThan <= 0 {
		olderThan = time.Hour
	}
	st, err := store.NewFSStore(dataDir)
	if err != nil {
		return err
	}
	entries, err := st.ListOrphans(olderThan)
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Printf("no orphaned session directories older than %s\n", olderThan)
		return nil
	}
	verb := "would remove"
	if force {
		verb = "removed"
	}
	for _, e := range entries {
		lockNote := "no lock"
		if e.HasLock {
			lockNote = "stale lock"
		}
		fmt.Printf("%s %-12s %s  %s  %d B\n", verb, e.ID, e.ModifiedAt.Format("2006-01-02 15:04"), lockNote, e.Bytes)
	}
	if !force {
		verbMatch := "matches"
		if len(entries) != 1 {
			verbMatch = "match"
		}
		fmt.Printf("\n%d orphaned %s %s. Nothing was removed: re-run with --force.\n", len(entries), pluralDir(len(entries)), verbMatch)
		fmt.Printf("Orphans hold no session.json, so there is no decision data in them.\n")
		return nil
	}
	removed := 0
	for _, e := range entries {
		if err := st.RemoveOrphan(e.ID, olderThan); err != nil {
			return err
		}
		removed++
	}
	fmt.Printf("\n%d orphaned %s removed.\n", removed, pluralDir(removed))
	return nil
}
