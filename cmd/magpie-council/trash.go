package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"magpie-council/internal/store"
)

func runTrashCLI(args []string) error {
	fs := flag.NewFlagSet("trash", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	restore := fs.String("restore", "", "Restore this trash entry (or 'latest')")
	empty := fs.Bool("empty", false, "Permanently delete everything in the trash")
	purge := fs.String("purge", "", "Permanently delete one trash entry")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}

	switch {
	case *empty && *purge != "":
		return errors.New("choose --empty or --purge, not both")
	case *empty:
		entries, err := st.ListTrash()
		if err != nil {
			return err
		}
		for _, e := range entries {
			if err := st.Purge(e.Entry); err != nil {
				return err
			}
		}
		fmt.Printf("purged %d trashed session(s)\n", len(entries))
		return nil
	case *purge != "":
		if err := st.Purge(*purge); err != nil {
			return err
		}
		fmt.Printf("purged %s\n", *purge)
		return nil
	case *restore != "":
		entry := *restore
		if strings.EqualFold(entry, "latest") {
			entries, err := st.ListTrash()
			if err != nil {
				return err
			}
			if len(entries) == 0 {
				return errors.New("trash is empty")
			}
			entry = entries[0].Entry
		}
		id, err := st.RestoreTrash(entry)
		if err != nil {
			return err
		}
		fmt.Printf("restored session %s\n", id)
		return nil
	}

	entries, err := st.ListTrash()
	if err != nil {
		return err
	}
	if len(entries) == 0 {
		fmt.Println("trash is empty")
		return nil
	}
	fmt.Println("ENTRY\tDELETED\tSESSION")
	for _, e := range entries {
		fmt.Printf("%s\t%s\t%s\n", e.Entry, e.DeletedAt.Format("2006-01-02 15:04"), e.SessionID)
	}
	return nil
}
