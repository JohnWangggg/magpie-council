package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"magpie-council/internal/config"
	"magpie-council/internal/magpie"
	"magpie-council/internal/store"
	"magpie-council/internal/webui"
)

// doctorReport is what someone pastes into an issue when the page says it cannot
// reach the daemon. It is read-only: nothing here starts, stops, or rewrites.
type doctorReport struct {
	Version      string         `json:"version"`
	DataDir      string         `json:"data_dir"`
	Addr         string         `json:"addr"`
	Sessions     map[string]int `json:"sessions"`
	RunnerActive int            `json:"runner_active"`
	Interrupted  int            `json:"interrupted"`
	Orphans      int            `json:"orphans"`
	Trash        int            `json:"trash"`
	Daemon       *daemonStatus  `json:"daemon,omitempty"`
	Token        fileStatus     `json:"token"`
	Config       fileStatus     `json:"config"`
	Gateway      string         `json:"gateway,omitempty"`
	Warnings     []string       `json:"warnings,omitempty"`
}

type daemonStatus struct {
	Service     string `json:"service,omitempty"`
	Version     string `json:"version,omitempty"`
	Protocol    string `json:"protocol,omitempty"`
	Instance    string `json:"instance,omitempty"`
	PID         int    `json:"pid,omitempty"`
	IdleTimeout string `json:"idle_timeout,omitempty"`
	Error       string `json:"error,omitempty"`
}

type fileStatus struct {
	Path   string `json:"path,omitempty"`
	Exists bool   `json:"exists"`
	Mode   string `json:"mode,omitempty"`
}

func runDoctorCLI(args []string) error {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	addr := fs.String("addr", "127.0.0.1:3493", "Daemon address to probe (the page plugin uses 3493)")
	asJSON := fs.Bool("json", false, "Print the report as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}

	report, err := collectDoctor(*dataDir, *addr)
	if err != nil {
		return err
	}

	if *asJSON {
		return writeJSON(os.Stdout, report)
	}
	printDoctor(report)
	return nil
}

// collectDoctor gathers the report without printing, so tests can assert on it.
func collectDoctor(dataDir, addr string) (doctorReport, error) {
	report := doctorReport{Version: version, Sessions: map[string]int{}, Addr: addr}

	// doctor promises to be read-only, and NewFSStore creates its directory. So
	// resolve the path and only open the store when it already exists.
	dir := dataDir
	if strings.TrimSpace(dir) == "" {
		var err error
		dir, err = store.DefaultDir()
		if err != nil {
			return report, err
		}
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return report, fmt.Errorf("resolve store dir: %w", err)
	}
	report.DataDir = absDir
	if _, statErr := os.Stat(absDir); statErr != nil {
		if !os.IsNotExist(statErr) {
			return report, fmt.Errorf("stat store dir: %w", statErr)
		}
		report.Warnings = append(report.Warnings, "no sessions directory yet; nothing has been stored")
	} else {
		st, err := store.NewFSStore(absDir)
		if err != nil {
			return report, err
		}
		sessions, err := st.List(0)
		if err != nil {
			return report, fmt.Errorf("list sessions: %w", err)
		}
		now := time.Now()
		for _, sess := range sessions {
			report.Sessions[sess.Status]++
			active, interrupted := st.SessionLiveness(sess, now)
			if active {
				report.RunnerActive++
			}
			if interrupted {
				report.Interrupted++
			}
		}
		if orphans, err := st.ListOrphans(time.Hour); err == nil {
			report.Orphans = len(orphans)
		}
		if entries, err := st.ListTrash(); err == nil {
			report.Trash = len(entries)
		}
	}

	report.Daemon = probeDaemon(addr)
	if report.Daemon.Version != "" && report.Daemon.Version != version {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"daemon on %s runs %s but this CLI is %s; restart it to pick up the new binary",
			addr, report.Daemon.Version, version))
	}
	if report.Daemon.Error != "" {
		report.Warnings = append(report.Warnings, "daemon probe: "+report.Daemon.Error)
	}
	if report.Interrupted > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"%d saved running session(s) appear interrupted; inspect them in the dashboard (All) or with `magpie-council session --list`, then `magpie-council session --json <id>` (use the same --data-dir). No session was changed.", report.Interrupted))
	}
	if report.Orphans > 0 {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"%d orphaned %s without session.json; run `magpie-council prune --orphans` (preview only; use the same --data-dir)", report.Orphans, pluralDir(report.Orphans)))
	}

	report.Token = statFile(webui.UITokenPath())
	if report.Token.Exists && report.Token.Mode != "0600" {
		report.Warnings = append(report.Warnings, fmt.Sprintf(
			"UI token %s has mode %s; it should be 0600", report.Token.Path, report.Token.Mode))
	}

	cfgPath, _ := config.DefaultPath()
	report.Config = statFile(cfgPath)
	report.Gateway = magpie.ConfigFromEnv().BaseURL

	return report, nil
}

func probeDaemon(addr string) *daemonStatus {
	client := &http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + addr + "/api/health")
	if err != nil {
		return &daemonStatus{Error: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &daemonStatus{Error: fmt.Sprintf("health returned HTTP %d", resp.StatusCode)}
	}
	var body struct {
		Service     string `json:"service"`
		Version     string `json:"version"`
		Protocol    string `json:"protocol"`
		Instance    string `json:"instance"`
		PID         int    `json:"pid"`
		IdleTimeout string `json:"idle_timeout"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return &daemonStatus{Error: "health is not JSON: " + err.Error()}
	}
	if body.Service != "magpie-council" {
		return &daemonStatus{Error: fmt.Sprintf("port is occupied by service %q", body.Service)}
	}
	return &daemonStatus{
		Service: body.Service, Version: body.Version, Protocol: body.Protocol,
		Instance: body.Instance, PID: body.PID, IdleTimeout: body.IdleTimeout,
	}
}

func statFile(path string) fileStatus {
	if strings.TrimSpace(path) == "" {
		return fileStatus{}
	}
	info, err := os.Stat(path)
	if err != nil {
		return fileStatus{Path: path}
	}
	return fileStatus{Path: path, Exists: true, Mode: fmt.Sprintf("%04o", info.Mode().Perm())}
}

func printDoctor(r doctorReport) {
	fmt.Printf("magpie-council %s\n", r.Version)
	fmt.Printf("store    %s\n", r.DataDir)
	for _, status := range []string{"completed", "failed", "cancelled", "running"} {
		if n := r.Sessions[status]; n > 0 {
			fmt.Printf("  %-9s %d\n", status, n)
		}
	}
	if len(r.Sessions) == 0 {
		fmt.Println("  (no sessions)")
	}
	fmt.Printf("  runner_active %d (saved running, run lock held)\n", r.RunnerActive)
	fmt.Printf("  interrupted   %d (saved running, no detected lock, last updated over 15s ago)\n", r.Interrupted)
	fmt.Printf("  orphans       %d (no session.json, at least 1h old, no detected lock)\n", r.Orphans)
	fmt.Printf("  trash     %d\n", r.Trash)

	switch {
	case r.Daemon.Error != "":
		fmt.Printf("daemon   %s  DOWN: %s\n", r.Addr, r.Daemon.Error)
	default:
		fmt.Printf("daemon   %s  up  v%s  protocol=%s  pid=%d  instance=%s\n",
			r.Addr, r.Daemon.Version, r.Daemon.Protocol, r.Daemon.PID, r.Daemon.Instance)
		if r.Daemon.IdleTimeout != "" {
			fmt.Printf("         idle_timeout=%s\n", r.Daemon.IdleTimeout)
		}
	}
	fmt.Printf("token    %s  exists=%v  mode=%s\n", orUnset(r.Token.Path), r.Token.Exists, orUnset(r.Token.Mode))
	fmt.Printf("config   %s  exists=%v\n", orUnset(r.Config.Path), r.Config.Exists)
	if r.Gateway != "" {
		fmt.Printf("gateway  %s\n", r.Gateway)
	}
	if len(r.Warnings) > 0 {
		fmt.Println("\nwarnings")
		for _, w := range r.Warnings {
			fmt.Printf("  - %s\n", w)
		}
	}
}

func orUnset(s string) string {
	if s == "" {
		return "(unset)"
	}
	return s
}
