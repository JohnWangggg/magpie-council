package main

import (
	"os"
	"path/filepath"
	"testing"

	"magpie-council/internal/store"
)

func TestLoadSessionArgFromFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "session.json")
	data := []byte(`{"id":"sess-file","status":"completed","topic":"from a file","verdict":{"claims":[]}}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.NewFSStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := loadSessionArg(st, "", path)
	if err != nil {
		t.Fatalf("loadSessionArg: %v", err)
	}
	if sess.ID != "sess-file" || sess.Topic != "from a file" {
		t.Fatalf("session = %+v", sess)
	}

	// An explicit id must match the file id.
	if _, err := loadSessionArg(st, "other", path); err == nil {
		t.Fatal("mismatched id should fail")
	}
	if sess, err := loadSessionArg(st, "sess-file", path); err != nil || sess.ID != "sess-file" {
		t.Fatalf("matching id: %+v %v", sess, err)
	}
}

func TestLoadSessionArgRejectsBadFiles(t *testing.T) {
	dir := t.TempDir()
	st, err := store.NewFSStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"not json": `{`,
		"no id":    `{"status":"completed"}`,
	}
	for name, body := range cases {
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadSessionArg(st, "", path); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
	if _, err := loadSessionArg(st, "", filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("missing file should fail")
	}
	if _, err := loadSessionArg(st, "", ""); err == nil {
		t.Fatal("empty id and file should fail")
	}
}
