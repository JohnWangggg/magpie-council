package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
)

// mcpConfigJSON renders a ready-to-paste MCP client config. When useNpx is
// true it targets the published npm launcher, so users without a local Go
// build can still register the server with one command.
func mcpConfigJSON(exe string, useNpx bool, name string) ([]byte, error) {
	command := exe
	args := []string{"mcp"}
	if useNpx {
		command = "npx"
		args = []string{"-y", "magpie-council", "mcp"}
	}
	payload := map[string]any{
		"mcpServers": map[string]any{
			name: map[string]any{
				"command": command,
				"args":    args,
			},
		},
	}
	return json.MarshalIndent(payload, "", "  ")
}

func runMCPConfigCLI(args []string) error {
	fs := flag.NewFlagSet("mcp-config", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	useNpx := fs.Bool("npx", false, "Emit an npx-based config instead of the current binary path")
	name := fs.String("name", "magpie-council", "MCP server name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil || exe == "" {
		exe = "magpie-council"
	}
	data, err := mcpConfigJSON(exe, *useNpx, *name)
	if err != nil {
		return err
	}
	fmt.Println(string(data))
	return nil
}
