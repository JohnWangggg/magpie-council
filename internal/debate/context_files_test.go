package debate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestLoadContextFilesBoundedUTF8FairBudgetAndAllowlist(t *testing.T) {
	dir := t.TempDir()

	// 1. Multi-byte UTF-8 file larger than 256KB must truncate cleanly without U+FFFD.
	zhPath := filepath.Join(dir, "big_utf8.txt")
	// 3-byte rune "中" repeated 95000 times = 285000 bytes > 262144 (and 262144 % 3 == 1, guaranteeing mid-rune cut).
	if err := os.WriteFile(zhPath, []byte(strings.Repeat("中", 95000)), 0o644); err != nil {
		t.Fatal(err)
	}
	text, details, truncated, err := LoadContextFilesWithBudget([]string{zhPath}, 0)
	if err != nil {
		t.Fatalf("LoadContextFilesWithBudget(big_utf8): %v", err)
	}
	if !truncated || len(details) != 1 || !details[0].Truncated {
		t.Fatalf("expected truncated=true, got truncated=%v details=%+v", truncated, details)
	}
	if !utf8.ValidString(text) || strings.ContainsRune(text, utf8.RuneError) {
		t.Fatalf("truncated UTF-8 output contained invalid rune or U+FFFD")
	}

	// 2. Fair multi-file rune budget: two large files + one small file must keep ALL files non-empty.
	aPath := filepath.Join(dir, "a.go")
	bPath := filepath.Join(dir, "b.go")
	cPath := filepath.Join(dir, "small.go")
	if err := os.WriteFile(aPath, []byte("package a\n// MARKER_A\n"+strings.Repeat("x", 8000)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bPath, []byte("package b\n// MARKER_B\n"+strings.Repeat("y", 8000)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cPath, []byte("package small\n// MARKER_SMALL\n```nested```\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	multiText, multiDetails, multiTrunc, err := LoadContextFilesWithBudget([]string{aPath, bPath, cPath}, 2000)
	if err != nil {
		t.Fatalf("LoadContextFilesWithBudget(multi): %v", err)
	}
	if !multiTrunc || len(multiDetails) != 3 {
		t.Fatalf("expected 3 details with truncation, got trunc=%v details=%+v", multiTrunc, multiDetails)
	}
	for _, marker := range []string{"MARKER_A", "MARKER_B", "MARKER_SMALL"} {
		if !strings.Contains(multiText, marker) {
			t.Errorf("expected fair budget to preserve %s, got:\n%s", marker, multiText)
		}
	}
	// Small file containing triple backticks must be wrapped in 4-backtick fence.
	if !strings.Contains(multiText, "````\npackage small") {
		t.Errorf("expected dynamic 4-backtick fence for nested code block, got:\n%s", multiText)
	}
	if multiDetails[2].Truncated {
		t.Errorf("expected small.go to remain untruncated under water-filling budget: %+v", multiDetails[2])
	}

	// 3. Binary file rejection.
	binPath := filepath.Join(dir, "bin.dat")
	if err := os.WriteFile(binPath, []byte("hello\x00world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := LoadContextFilesWithBudget([]string{binPath}, 0); err == nil || !strings.Contains(err.Error(), "binary") {
		t.Fatalf("expected binary rejection error, got: %v", err)
	}

	// 4. Optional MAGPIE_COUNCIL_ALLOWED_ROOTS enforcement (including symlink escape).
	allowedDir := filepath.Join(dir, "allowed")
	outsideDir := filepath.Join(dir, "outside")
	if err := os.MkdirAll(allowedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}
	insideFile := filepath.Join(allowedDir, "ok.txt")
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(insideFile, []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	escapeLink := filepath.Join(allowedDir, "escape.txt")
	if err := os.Symlink(outsideFile, escapeLink); err != nil {
		t.Fatal(err)
	}

	t.Setenv("MAGPIE_COUNCIL_ALLOWED_ROOTS", allowedDir)
	if _, _, _, err := LoadContextFilesWithBudget([]string{insideFile}, 0); err != nil {
		t.Fatalf("expected insideFile allowed under MAGPIE_COUNCIL_ALLOWED_ROOTS, got: %v", err)
	}
	if _, _, _, err := LoadContextFilesWithBudget([]string{outsideFile}, 0); err == nil || !strings.Contains(err.Error(), "ALLOWED_ROOTS") {
		t.Fatalf("expected outsideFile rejected by ALLOWED_ROOTS, got: %v", err)
	}
	if _, _, _, err := LoadContextFilesWithBudget([]string{escapeLink}, 0); err == nil || !strings.Contains(err.Error(), "ALLOWED_ROOTS") {
		t.Fatalf("expected symlink escape rejected by ALLOWED_ROOTS, got: %v", err)
	}
}

func TestLoadContextFilesBudgetSoftDropAndTightMaxRunes(t *testing.T) {
	dir := t.TempDir()

	// 1. 12 files x 200KB (> 2MB total byte budget) must soft-drop tail files instead of hard error.
	var bigPaths []string
	for i := 0; i < 12; i++ {
		p := filepath.Join(dir, string(rune('a'+i))+".txt")
		if err := os.WriteFile(p, []byte(strings.Repeat("x", 200*1024)), 0o644); err != nil {
			t.Fatal(err)
		}
		bigPaths = append(bigPaths, p)
	}
	text, details, truncated, err := LoadContextFilesWithBudget(bigPaths, 12000)
	if err != nil {
		t.Fatalf("expected soft-drop on >2MB aggregate files, got hard error: %v", err)
	}
	if !truncated || len(details) != 12 {
		t.Fatalf("expected truncated=true len=12, got truncated=%v len=%d", truncated, len(details))
	}
	droppedCount := 0
	for _, d := range details {
		if d.Dropped {
			droppedCount++
		}
	}
	if droppedCount == 0 || !strings.Contains(text, "omitted: context budget exhausted") {
		t.Fatalf("expected at least one soft-dropped file in telemetry & output, dropped=%d", droppedCount)
	}

	// 2. Head+Tail smart truncation preserves BOTH top declarations and bottom handlers.
	htPath := filepath.Join(dir, "head_tail.go")
	htContent := "package ht\n// HEAD_MARKER\n" + strings.Repeat("m", 4000) + "\n// TAIL_MARKER\n"
	if err := os.WriteFile(htPath, []byte(htContent), 0o644); err != nil {
		t.Fatal(err)
	}
	htText, htDetails, htTrunc, err := LoadContextFilesWithBudget([]string{htPath}, 1200)
	if err != nil || !htTrunc || len(htDetails) != 1 {
		t.Fatalf("head-tail load failed: err=%v trunc=%v details=%+v", err, htTrunc, htDetails)
	}
	if !strings.Contains(htText, "HEAD_MARKER") || !strings.Contains(htText, "TAIL_MARKER") || !strings.Contains(htText, "middle truncated") {
		t.Errorf("expected head+tail markers preserved, got:\n%s", htText)
	}

	// 3. Optional :start-end line-range syntax extracts exact lines cleanly.
	lrPath := filepath.Join(dir, "lines.go")
	if err := os.WriteFile(lrPath, []byte("line1\nline2\nLINE_THREE\nLINE_FOUR\nline5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lrText, lrDetails, lrTrunc, err := LoadContextFilesWithBudget([]string{lrPath + ":3-4"}, 0)
	if err != nil || lrTrunc || len(lrDetails) != 1 || lrDetails[0].LineRange != "3-4" {
		t.Fatalf("line-range load failed: err=%v trunc=%v details=%+v", err, lrTrunc, lrDetails)
	}
	if !strings.Contains(lrText, "LINE_THREE") || !strings.Contains(lrText, "LINE_FOUR") || strings.Contains(lrText, "line1") || strings.Contains(lrText, "line5") {
		t.Errorf("unexpected line-range slice:\n%s", lrText)
	}

	// 4. Tight maxRunes=512 across 4 files must NEVER inflate avail above maxRunes.
	var tightPaths []string
	for i := 0; i < 4; i++ {
		p := filepath.Join(dir, "t"+string(rune('0'+i))+".go")
		if err := os.WriteFile(p, []byte("package t\n"+strings.Repeat("a", 400)), 0o644); err != nil {
			t.Fatal(err)
		}
		tightPaths = append(tightPaths, p)
	}
	tightText, tightDetails, tightTrunc, err := LoadContextFilesWithBudget(tightPaths, 512)
	if err != nil {
		t.Fatalf("LoadContextFilesWithBudget(tight): %v", err)
	}
	if !tightTrunc {
		t.Errorf("expected tightTrunc=true")
	}
	totalKept := 0
	for _, d := range tightDetails {
		totalKept += d.KeptBytes
	}
	if totalKept > 512 {
		t.Errorf("water-filling exceeded maxRunes=512: kept=%d bytes (text runes=%d)", totalKept, utf8.RuneCountInString(tightText))
	}
}
