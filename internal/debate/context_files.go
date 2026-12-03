package debate

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	maxContextFileCount      = 12
	maxSingleContextFileByte = 256 * 1024
	maxTotalContextFileBytes = 2 * 1024 * 1024
)

// ContextFileInfo captures bounded read, line-range, and truncation telemetry for one attached file.
type ContextFileInfo struct {
	Path          string `json:"path"`
	LineRange     string `json:"line_range,omitempty"`
	OriginalBytes int64  `json:"original_bytes"`
	KeptBytes     int    `json:"kept_bytes"`
	Truncated     bool   `json:"truncated,omitempty"`
	Dropped       bool   `json:"dropped,omitempty"`
}

// LoadContextFiles reads local regular text files with bounded I/O and UTF-8 safe truncation.
// Kept as a compatibility helper for callers without a rune budget.
func LoadContextFiles(paths []string) (string, []string, error) {
	text, details, _, err := LoadContextFilesWithBudget(paths, 0)
	if err != nil {
		return "", nil, err
	}
	loaded := make([]string, 0, len(details))
	for _, d := range details {
		loaded = append(loaded, d.Path)
	}
	return text, loaded, nil
}

// LoadContextFilesWithBudget safely loads local regular text files with hard per-file and
// aggregate byte limits, non-blocking FIFO protection, binary detection, UTF-8 rune-safe
// truncation, optional MAGPIE_COUNCIL_ALLOWED_ROOTS enforcement, and fair multi-file rune budgeting.
func LoadContextFilesWithBudget(paths []string, maxRunes int) (string, []ContextFileInfo, bool, error) {
	cleaned := make([]string, 0, len(paths))
	for _, raw := range paths {
		if p := strings.TrimSpace(raw); p != "" {
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return "", nil, false, nil
	}
	if len(cleaned) > maxContextFileCount {
		return "", nil, false, fmt.Errorf("too many context files (%d; maximum is %d)", len(cleaned), maxContextFileCount)
	}

	allowedRoots, err := parseAllowedContextRoots()
	if err != nil {
		return "", nil, false, err
	}

	type loadedFile struct {
		info    ContextFileInfo
		content string
	}
	files := make([]loadedFile, 0, len(cleaned))
	remainingTotal := maxTotalContextFileBytes
	anyTruncated := false

	for _, rawSpec := range cleaned {
		p, startLine, endLine, lineRangeLabel := splitContextFileLineRange(rawSpec)
		abs, err := filepath.Abs(p)
		if err != nil {
			return "", nil, false, fmt.Errorf("resolve context file %q: %w", p, err)
		}

		var realInfo os.FileInfo
		if len(allowedRoots) > 0 {
			resolved, rErr := filepath.EvalSymlinks(abs)
			if rErr != nil {
				if os.IsNotExist(rErr) && !filepath.IsAbs(p) {
					return "", nil, false, fmt.Errorf("context file %q not found (pass an absolute file path because the shared MCP server runs outside your project directory)", p)
				}
				return "", nil, false, fmt.Errorf("resolve realpath for context file %q: %w", p, rErr)
			}
			if !isUnderAnyRoot(resolved, allowedRoots) {
				return "", nil, false, fmt.Errorf("context file %q is outside MAGPIE_COUNCIL_ALLOWED_ROOTS", p)
			}
			realInfo, err = os.Stat(resolved)
			if err != nil {
				return "", nil, false, fmt.Errorf("stat context file %q: %w", p, err)
			}
			abs = resolved
		}

		f, err := openReadOnlyNonBlock(abs)
		if err != nil {
			if os.IsNotExist(err) && !filepath.IsAbs(p) {
				return "", nil, false, fmt.Errorf("context file %q not found (pass an absolute file path because the shared MCP server runs outside your project directory)", p)
			}
			return "", nil, false, fmt.Errorf("open context file %q: %w", p, err)
		}

		info, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return "", nil, false, fmt.Errorf("stat context file %q: %w", p, statErr)
		}
		if realInfo != nil && !os.SameFile(realInfo, info) {
			_ = f.Close()
			return "", nil, false, fmt.Errorf("context file %q changed during open", p)
		}
		if info.IsDir() {
			_ = f.Close()
			return "", nil, false, fmt.Errorf("context file %q is a directory", p)
		}
		if !info.Mode().IsRegular() {
			_ = f.Close()
			return "", nil, false, fmt.Errorf("context file %q is not a regular file (mode %s)", p, info.Mode())
		}

		// Soft-drop extra files once the aggregate byte budget is exhausted rather than
		// aborting the entire debate run.
		if remainingTotal <= 0 {
			_ = f.Close()
			anyTruncated = true
			files = append(files, loadedFile{
				info: ContextFileInfo{
					Path:          abs,
					OriginalBytes: info.Size(),
					KeptBytes:     0,
					Truncated:     true,
					Dropped:       true,
				},
			})
			continue
		}

		limit := maxSingleContextFileByte
		if limit > remainingTotal {
			limit = remainingTotal
		}

		raw, readErr := io.ReadAll(io.LimitReader(f, int64(limit)+1))
		_ = f.Close()
		if readErr != nil {
			return "", nil, false, fmt.Errorf("read context file %q: %w", p, readErr)
		}

		// Binary NUL check happens on the bounded raw sample BEFORE truncation.
		if bytes.IndexByte(raw, 0) >= 0 {
			return "", nil, false, fmt.Errorf("context file %q appears to be binary", p)
		}

		truncated := false
		if len(raw) > limit {
			raw = trimIncompleteUTF8(raw[:limit])
			truncated = true
			anyTruncated = true
		}
		remainingTotal -= len(raw)

		content := strings.TrimSpace(string(raw))
		if startLine > 0 {
			content = extractLineRange(content, startLine, endLine)
		}
		files = append(files, loadedFile{
			info: ContextFileInfo{
				Path:          abs,
				LineRange:     lineRangeLabel,
				OriginalBytes: info.Size(),
				KeptBytes:     len(content),
				Truncated:     truncated || info.Size() > int64(limit),
			},
			content: content,
		})
	}

	// Single-pass water-filling rune budget: strictly honors maxRunes without ever inflating
	// avail above maxRunes, so downstream sanitizeContext never silently overrides file telemetry.
	if maxRunes > 0 && len(files) > 0 {
		headerOverhead := 0
		for _, lf := range files {
			headerOverhead += utf8.RuneCountInString(filepath.Base(lf.info.Path)) + 56
		}
		avail := maxRunes - headerOverhead
		if avail < 0 {
			avail = 0
		}

		runeCounts := make([]int, len(files))
		totalRunes := 0
		for i, lf := range files {
			if lf.info.Dropped {
				continue
			}
			rc := utf8.RuneCountInString(lf.content)
			runeCounts[i] = rc
			totalRunes += rc
		}

		if totalRunes > avail {
			anyTruncated = true
			alloc := make([]int, len(files))
			settled := make([]bool, len(files))
			remBudget := avail
			remCount := 0
			for i := range files {
				if files[i].info.Dropped || runeCounts[i] == 0 {
					settled[i] = true
					continue
				}
				remCount++
			}

			for remCount > 0 && remBudget > 0 {
				share := remBudget / remCount
				if share == 0 {
					// Distribute the final <remCount runes 1 each without exceeding remBudget.
					for i := range files {
						if !settled[i] && remBudget > 0 {
							alloc[i] = 1
							remBudget--
							settled[i] = true
						}
					}
					break
				}
				progressed := false
				for i := range files {
					if settled[i] {
						continue
					}
					if runeCounts[i] <= share {
						alloc[i] = runeCounts[i]
						remBudget -= runeCounts[i]
						settled[i] = true
						remCount--
						progressed = true
					}
				}
				if !progressed {
					rem := remBudget - share*remCount
					for i := range files {
						if !settled[i] {
							extra := 0
							if rem > 0 {
								extra = 1
								rem--
							}
							alloc[i] = share + extra
							settled[i] = true
						}
					}
					break
				}
			}

			for i := range files {
				if files[i].info.Dropped {
					continue
				}
				if runeCounts[i] > alloc[i] {
					if alloc[i] <= 0 {
						files[i].content = ""
						files[i].info.KeptBytes = 0
						files[i].info.Truncated = true
						files[i].info.Dropped = true
					} else {
						files[i].content = sliceRunesHeadTail(files[i].content, alloc[i])
						files[i].info.KeptBytes = len(files[i].content)
						files[i].info.Truncated = true
					}
				}
			}
		}
	}

	var sb strings.Builder
	details := make([]ContextFileInfo, 0, len(files))
	for _, lf := range files {
		details = append(details, lf.info)
		name := filepath.Base(lf.info.Path)
		if lf.info.LineRange != "" {
			name += ":" + lf.info.LineRange
		}
		if lf.info.Dropped {
			fmt.Fprintf(&sb, "\n### File: %s (omitted: context budget exhausted; original %d bytes)\n",
				name, lf.info.OriginalBytes)
			continue
		}
		fence := chooseMarkdownFence(lf.content)
		if lf.info.Truncated {
			fmt.Fprintf(&sb, "\n### File: %s (truncated: kept %d/%d bytes)\n%s\n%s\n%s\n",
				name, lf.info.KeptBytes, lf.info.OriginalBytes, fence, lf.content, fence)
		} else {
			fmt.Fprintf(&sb, "\n### File: %s\n%s\n%s\n%s\n",
				name, fence, lf.content, fence)
		}
	}
	return strings.TrimSpace(sb.String()), details, anyTruncated, nil
}

func trimIncompleteUTF8(b []byte) []byte {
	if len(b) == 0 || utf8.Valid(b) {
		return b
	}
	start := len(b) - 1
	minStart := len(b) - utf8.UTFMax
	if minStart < 0 {
		minStart = 0
	}
	for start > minStart && !utf8.RuneStart(b[start]) {
		start--
	}
	if utf8.RuneStart(b[start]) && !utf8.FullRune(b[start:]) {
		return b[:start]
	}
	return b
}

func sliceRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	count := 0
	for idx := range s {
		if count == maxRunes {
			return strings.TrimSpace(s[:idx])
		}
		count++
	}
	return s
}

// sliceRunesHeadTail keeps 70% head + 30% tail when truncating large source files (>=600 runes)
// so both top declarations/imports and bottom handlers/exports stay visible to models.
func sliceRunesHeadTail(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	const markerReserve = 64
	if maxRunes < 600 {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	usable := maxRunes - markerReserve
	headN := (usable * 7) / 10
	tailN := usable - headN
	if headN < 1 || tailN < 1 || headN+tailN >= len(runes) {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	omitted := len(runes) - headN - tailN
	head := strings.TrimRight(string(runes[:headN]), "\n\r ")
	tail := strings.TrimLeft(string(runes[len(runes)-tailN:]), "\n\r ")
	return fmt.Sprintf("%s\n\n... [middle truncated: omitted %d chars] ...\n\n%s", head, omitted, tail)
}

// splitContextFileLineRange parses optional "/abs/path/file.go:100-350" or ":100" suffixes
// only when the literal path does not exist on disk.
func splitContextFileLineRange(spec string) (path string, startLine, endLine int, label string) {
	if _, err := os.Stat(spec); err == nil {
		return spec, 0, 0, ""
	}
	idx := strings.LastIndex(spec, ":")
	if idx <= 0 || idx >= len(spec)-1 {
		return spec, 0, 0, ""
	}
	suffix := spec[idx+1:]
	parts := strings.Split(suffix, "-")
	if len(parts) > 2 {
		return spec, 0, 0, ""
	}
	sNum, ok1 := parsePositiveInt(parts[0])
	if !ok1 {
		return spec, 0, 0, ""
	}
	eNum := 0
	if len(parts) == 2 && parts[1] != "" {
		v, ok2 := parsePositiveInt(parts[1])
		if !ok2 || v < sNum {
			return spec, 0, 0, ""
		}
		eNum = v
	}
	basePath := spec[:idx]
	if eNum > 0 {
		return basePath, sNum, eNum, fmt.Sprintf("%d-%d", sNum, eNum)
	}
	return basePath, sNum, 0, fmt.Sprintf("%d+", sNum)
}

func parsePositiveInt(s string) (int, bool) {
	if s == "" {
		return 0, false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
		n = n*10 + int(s[i]-'0')
		if n > 10_000_000 {
			return 0, false
		}
	}
	return n, n > 0
}

func extractLineRange(content string, startLine, endLine int) string {
	lines := strings.Split(content, "\n")
	if startLine < 1 {
		startLine = 1
	}
	if startLine > len(lines) {
		return ""
	}
	if endLine <= 0 || endLine > len(lines) {
		endLine = len(lines)
	}
	return strings.TrimSpace(strings.Join(lines[startLine-1:endLine], "\n"))
}

func chooseMarkdownFence(content string) string {
	fence := "```"
	for strings.Contains(content, fence) {
		fence += "`"
	}
	return fence
}

func parseAllowedContextRoots() ([]string, error) {
	raw := strings.TrimSpace(os.Getenv("MAGPIE_COUNCIL_ALLOWED_ROOTS"))
	if raw == "" {
		return nil, nil
	}
	parts := strings.Split(raw, string(os.PathListSeparator))
	// Also accept comma-separated roots when PathListSeparator wasn't used.
	if len(parts) == 1 && strings.Contains(raw, ",") {
		parts = strings.Split(raw, ",")
	}
	var roots []string
	for _, part := range parts {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("invalid MAGPIE_COUNCIL_ALLOWED_ROOTS entry %q: %w", p, err)
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		roots = append(roots, filepath.Clean(abs))
	}
	return roots, nil
}

func isUnderAnyRoot(resolvedPath string, roots []string) bool {
	cleanPath := filepath.Clean(resolvedPath)
	for _, root := range roots {
		rel, err := filepath.Rel(root, cleanPath)
		if err != nil {
			continue
		}
		if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
			return true
		}
	}
	return false
}
