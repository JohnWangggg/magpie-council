package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"magpie-council/internal/debate"
	"magpie-council/internal/store"
)

// loadSessionArg loads a session either from the store (id) or from an exported
// session.json (file). File mode is for CI and for auditing an artifact without
// the original data directory.
func loadSessionArg(st *store.FSStore, id, file string) (*debate.Session, error) {
	file = strings.TrimSpace(file)
	if file == "" {
		if strings.TrimSpace(id) == "" {
			return nil, fmt.Errorf("session id is required (or pass --session-file)")
		}
		return st.Load(id)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("read session file: %w", err)
	}
	var sess debate.Session
	if err := json.Unmarshal(data, &sess); err != nil {
		return nil, fmt.Errorf("parse session file: %w", err)
	}
	if strings.TrimSpace(sess.ID) == "" {
		return nil, fmt.Errorf("session file has no id")
	}
	if id != "" && !strings.EqualFold(id, sess.ID) {
		return nil, fmt.Errorf("session file id %q does not match %q", sess.ID, id)
	}
	return &sess, nil
}
