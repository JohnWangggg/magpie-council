package main

import (
	"encoding/json"
	"testing"
)

func TestMCPConfigJSON(t *testing.T) {
	data, err := mcpConfigJSON("/opt/homebrew/bin/magpie-council", false, "magpie-council")
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	entry, ok := cfg.Servers["magpie-council"]
	if !ok {
		t.Fatalf("missing magpie-council server: %s", data)
	}
	if entry.Command != "/opt/homebrew/bin/magpie-council" || len(entry.Args) != 1 || entry.Args[0] != "mcp" {
		t.Fatalf("unexpected local config: %+v", entry)
	}

	npxData, err := mcpConfigJSON("/ignored", true, "council")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(npxData, &cfg); err != nil {
		t.Fatal(err)
	}
	entry = cfg.Servers["council"]
	if entry.Command != "npx" || len(entry.Args) != 3 || entry.Args[0] != "-y" || entry.Args[1] != "magpie-council" || entry.Args[2] != "mcp" {
		t.Fatalf("unexpected npx config: %+v", entry)
	}
}
