package debate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func initTempGitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, string(out))
		}
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "app.go"), []byte("package app\n\nfunc Answer() int { return 1 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "app.go")
	run("commit", "-m", "initial")
	return dir
}

func TestLoadGitDiffWorkingStagedAndRange(t *testing.T) {
	dir := initTempGitRepo(t)
	app := filepath.Join(dir, "app.go")

	// Empty working tree returns an actionable error.
	if _, err := LoadGitDiff(context.Background(), dir, "working"); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("expected empty diff error, got %v", err)
	}

	// Unstaged change -> working diff picks it up.
	if err := os.WriteFile(app, []byte("package app\n\nfunc Answer() int { return 42 }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := LoadGitDiff(context.Background(), dir, "working")
	if err != nil {
		t.Fatalf("working diff: %v", err)
	}
	if res.Spec != "working" || len(res.Files) != 1 || res.Files[0] != "app.go" {
		t.Fatalf("unexpected working diff metadata: %+v", res)
	}
	if !strings.Contains(res.Formatted(), "+func Answer() int { return 42 }") {
		t.Fatalf("formatted diff missing change:\n%s", res.Formatted())
	}

	// Stage change -> staged diff picks it up.
	cmd := exec.Command("git", "-C", dir, "add", "app.go")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, out)
	}
	staged, err := LoadGitDiff(context.Background(), dir, "staged")
	if err != nil {
		t.Fatalf("staged diff: %v", err)
	}
	if staged.Spec != "staged" || !strings.Contains(staged.Patch, "return 42") {
		t.Fatalf("unexpected staged diff: %+v", staged)
	}

	// Commit -> HEAD~1..HEAD range diff picks it up.
	commit := exec.Command("git", "-C", dir, "commit", "-m", "answer 42")
	commit.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	if out, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, out)
	}
	ranged, err := LoadGitDiff(context.Background(), dir, "HEAD~1..HEAD")
	if err != nil {
		t.Fatalf("range diff: %v", err)
	}
	if ranged.Spec != "HEAD~1..HEAD" || !strings.Contains(ranged.Patch, "return 42") {
		t.Fatalf("unexpected range diff: %+v", ranged)
	}
}

func TestLoadGitDiffRejectsFlagInjection(t *testing.T) {
	dir := initTempGitRepo(t)
	for _, bad := range []string{"--output=/tmp/pwn", "-p", "HEAD;rm -rf /", "main..HEAD --stat"} {
		if _, err := LoadGitDiff(context.Background(), dir, bad); err == nil {
			t.Fatalf("expected error for unsafe spec %q", bad)
		}
	}
}
