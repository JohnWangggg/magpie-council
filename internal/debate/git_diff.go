package debate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	gitDiffTimeout  = 10 * time.Second
	maxGitDiffBytes = 512 * 1024
)

// gitRefSpecRe allows standard git revisions and ranges (HEAD~1..HEAD, main...HEAD,
// refs/tags/v0.2.30, etc.) while rejecting flags, whitespace, and shell syntax.
var gitRefSpecRe = regexp.MustCompile(`^[A-Za-z0-9._/@^~:+=-]+(?:\.\.\.?[A-Za-z0-9._/@^~:+=-]+)?$`)

// GitDiffResult holds the extracted diff context for a code-review council.
type GitDiffResult struct {
	Spec      string
	RepoDir   string
	Files     []string
	Stat      string
	Patch     string
	Truncated bool
}

// Formatted renders a structured Markdown section suitable for council context.
func (r GitDiffResult) Formatted() string {
	if strings.TrimSpace(r.Patch) == "" {
		return ""
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "### Git Diff (`%s`)\n", r.Spec)
	if len(r.Files) > 0 {
		fmt.Fprintf(&sb, "Changed files (%d): %s\n", len(r.Files), strings.Join(r.Files, ", "))
	}
	if stat := strings.TrimSpace(r.Stat); stat != "" {
		fmt.Fprintf(&sb, "\n```text\n%s\n```\n", stat)
	}
	fmt.Fprintf(&sb, "\n```diff\n%s\n```", strings.TrimRight(r.Patch, "\n"))
	if r.Truncated {
		sb.WriteString("\n(diff truncated at 512 KiB)")
	}
	return sb.String()
}

func resolveGitDiffArgs(spec string) (normalized string, extraArgs []string, err error) {
	raw := strings.TrimSpace(spec)
	if raw == "" {
		return "", nil, nil
	}
	switch strings.ToLower(raw) {
	case "working", "unstaged":
		return "working", nil, nil
	case "staged", "cached":
		return "staged", []string{"--cached"}, nil
	case "head", "all":
		return "HEAD", []string{"HEAD"}, nil
	}
	if strings.HasPrefix(raw, "-") || !gitRefSpecRe.MatchString(raw) {
		return "", nil, fmt.Errorf("invalid git diff spec %q: use working, staged, HEAD, or a revision range like main..HEAD", raw)
	}
	return raw, []string{raw}, nil
}

// LoadGitDiff extracts a bounded, color-free unified diff from repoDir.
// Spec accepts "working" (unstaged), "staged" (index), "HEAD" (all uncommitted),
// or a git revision/range such as "HEAD~1..HEAD" or "main..HEAD".
func LoadGitDiff(ctx context.Context, repoDir, spec string) (GitDiffResult, error) {
	normalized, extraArgs, err := resolveGitDiffArgs(spec)
	if err != nil {
		return GitDiffResult{}, err
	}
	if normalized == "" {
		return GitDiffResult{}, nil
	}

	dir := strings.TrimSpace(repoDir)
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return GitDiffResult{}, fmt.Errorf("resolve repo_dir: %w", err)
	}
	info, err := os.Stat(absDir)
	if err != nil || !info.IsDir() {
		return GitDiffResult{}, fmt.Errorf("repo_dir %q is not a readable directory", dir)
	}

	runCtx, cancel := context.WithTimeout(ctx, gitDiffTimeout)
	defer cancel()

	if out, _, err := runGitBounded(runCtx, absDir, 1024, "rev-parse", "--is-inside-work-tree"); err != nil || strings.TrimSpace(out) != "true" {
		return GitDiffResult{}, fmt.Errorf("repo_dir %q is not inside a git work tree", dir)
	}

	diffArgs := append([]string{"diff", "--no-ext-diff", "--no-color"}, extraArgs...)
	diffArgs = append(diffArgs, "--")
	patch, truncated, err := runGitBounded(runCtx, absDir, maxGitDiffBytes, diffArgs...)
	if err != nil {
		return GitDiffResult{}, fmt.Errorf("git diff %s: %w", normalized, err)
	}
	if strings.TrimSpace(patch) == "" {
		return GitDiffResult{}, fmt.Errorf("git diff (%s) is empty; nothing to review", normalized)
	}

	nameArgs := append([]string{"diff", "--no-ext-diff", "--name-only"}, extraArgs...)
	nameArgs = append(nameArgs, "--")
	namesRaw, _, _ := runGitBounded(runCtx, absDir, 64*1024, nameArgs...)
	var files []string
	for _, line := range strings.Split(strings.TrimSpace(namesRaw), "\n") {
		if f := strings.TrimSpace(line); f != "" {
			files = append(files, f)
		}
	}

	statArgs := append([]string{"diff", "--no-ext-diff", "--stat", "--no-color"}, extraArgs...)
	statArgs = append(statArgs, "--")
	statRaw, _, _ := runGitBounded(runCtx, absDir, 32*1024, statArgs...)

	return GitDiffResult{
		Spec:      normalized,
		RepoDir:   absDir,
		Files:     files,
		Stat:      strings.TrimSpace(statRaw),
		Patch:     patch,
		Truncated: truncated,
	}, nil
}

func runGitBounded(ctx context.Context, dir string, maxBytes int64, args ...string) (string, bool, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return "", false, err
	}
	// Read up to maxBytes+1 so we know whether output exceeded the cap.
	data, readErr := io.ReadAll(io.LimitReader(stdout, maxBytes+1))
	_, _ = io.Copy(io.Discard, stdout)
	waitErr := cmd.Wait()
	if readErr != nil {
		return "", false, readErr
	}
	if waitErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return "", false, errors.New(msg)
	}
	truncated := int64(len(data)) > maxBytes
	if truncated {
		data = data[:maxBytes]
	}
	return string(data), truncated, nil
}
