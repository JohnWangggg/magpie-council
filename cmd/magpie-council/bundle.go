package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"magpie-council/internal/config"
	"magpie-council/internal/debate"
	"magpie-council/internal/report"
	"magpie-council/internal/store"
)

const bundleFormat = "magpie-council-bundle/v1"

type bundleFile struct {
	SHA256 string `json:"sha256"`
	Size   int    `json:"size"`
}

type bundleManifest struct {
	Format           string                `json:"format"`
	SessionID        string                `json:"session_id"`
	CreatedAt        time.Time             `json:"created_at"`
	ToolVersion      string                `json:"tool_version"`
	Files            map[string]bundleFile `json:"files"`
	SessionSignature *debate.Signature     `json:"session_signature,omitempty"`
	Audit            debate.AuditReport    `json:"audit"`
}

func runBundleCLI(args []string) error {
	if len(args) > 0 && args[0] == "verify" {
		return runBundleVerifyCLI(args[1:])
	}
	userCfg, _ := config.Load("")
	fs := flag.NewFlagSet("bundle", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	outPath := fs.String("out", "", "Output bundle path (default magpie-council-<session>.zip)")
	langFlag := fs.String("lang", userCfg.EffectiveLanguage(), "ADR language: zh or en")
	includeReport := fs.Bool("include-report", false, "Include report.html when present")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("bundle requires a session id")
	}
	id := fs.Arg(0)
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	sess, err := st.Load(id)
	if err != nil {
		return err
	}

	sessionJSON, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	auditReport := debate.AuditSession(sess, debate.AuditPolicy{})
	files := map[string][]byte{
		"session.json": sessionJSON,
		"adr.md":       []byte(report.RenderADR(sess, *langFlag)),
		"audit.md":     []byte(debate.FormatAuditMarkdown(auditReport, *langFlag)),
	}
	if transcript, err := st.ReadTranscript(id); err == nil && strings.TrimSpace(transcript) != "" {
		files["transcript.md"] = []byte(transcript)
	}
	if *includeReport {
		if html, err := st.ReadReportHTML(id); err == nil && strings.TrimSpace(html) != "" {
			files["report.html"] = []byte(html)
		}
	}

	manifest := bundleManifest{
		Format:      bundleFormat,
		SessionID:   sess.ID,
		CreatedAt:   time.Now().UTC(),
		ToolVersion: version,
		Files:       make(map[string]bundleFile, len(files)),
		Audit:       auditReport,
	}
	if sess.Signature != nil {
		sig := *sess.Signature
		manifest.SessionSignature = &sig
	}
	for name, data := range files {
		sum := sha256.Sum256(data)
		manifest.Files[name] = bundleFile{SHA256: hex.EncodeToString(sum[:]), Size: len(data)}
	}
	manifestJSON, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}

	out := strings.TrimSpace(*outPath)
	if out == "" {
		out = fmt.Sprintf("magpie-council-%s.zip", id)
	}
	if err := writeBundle(out, manifestJSON, files); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d files, session %s)\n", out, len(files)+1, id)
	return nil
}

func writeBundle(path string, manifest []byte, files map[string][]byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	entries := make([]string, 0, len(files))
	for name := range files {
		entries = append(entries, name)
	}
	sort.Strings(entries)

	now := time.Now().UTC()
	write := func(name string, data []byte) error {
		w, err := zw.CreateHeader(&zip.FileHeader{
			Name:     name,
			Method:   zip.Deflate,
			Modified: now,
		})
		if err != nil {
			return err
		}
		_, err = w.Write(data)
		return err
	}
	if err := write("manifest.json", manifest); err != nil {
		zw.Close()
		return err
	}
	for _, name := range entries {
		if err := write(name, files[name]); err != nil {
			zw.Close()
			return err
		}
	}
	return zw.Close()
}

func runBundleVerifyCLI(args []string) error {
	fs := flag.NewFlagSet("bundle verify", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	asJSON := fs.Bool("json", false, "Output verification status as JSON")
	requireSignature := fs.Bool("require-signature", false, "Fail when the session is unsigned or its signature is invalid")
	requireApprovals := fs.Bool("require-signed-approvals", false, "Fail when any approval lacks an operator signature")
	expectFingerprint := fs.String("expect-fingerprint", "", "Require the signing key to match this pinned fingerprint (SHA256:...)")
	expectPublicKey := fs.String("expect-public-key", "", "Require the signing key to match this pinned Ed25519 public key")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("bundle verify requires a bundle path")
	}
	manifest, files, err := readBundle(fs.Arg(0))
	if err != nil {
		return err
	}
	problems := []string{}
	if manifest.Format != bundleFormat {
		problems = append(problems, fmt.Sprintf("unsupported bundle format %q", manifest.Format))
	}
	sessionData, ok := files["session.json"]
	if !ok {
		problems = append(problems, "bundle is missing session.json")
	}
	for name, want := range manifest.Files {
		data, ok := files[name]
		if !ok {
			problems = append(problems, "missing file: "+name)
			continue
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); !strings.EqualFold(got, want.SHA256) {
			problems = append(problems, fmt.Sprintf("hash mismatch: %s", name))
		}
		if len(data) != want.Size {
			problems = append(problems, fmt.Sprintf("size mismatch: %s", name))
		}
	}
	for name := range files {
		if name == "manifest.json" {
			continue
		}
		if _, ok := manifest.Files[name]; !ok {
			problems = append(problems, "unexpected file: "+name)
		}
	}
	var sess *debate.Session
	var status debate.SignatureStatus
	var approvals debate.ApprovalSummary
	if ok {
		sess = &debate.Session{}
		if err := json.Unmarshal(sessionData, sess); err != nil {
			problems = append(problems, "parse session.json: "+err.Error())
		} else {
			if manifest.SessionID != "" && manifest.SessionID != sess.ID {
				problems = append(problems, fmt.Sprintf("manifest session id %q does not match session %q", manifest.SessionID, sess.ID))
			}
			status = debate.VerifySession(sess)
			approvals = debate.VerifyApprovals(sess)
			if err := debate.CheckSignaturePins(status, debate.PinPolicy{
				Fingerprint:    *expectFingerprint,
				FingerprintSet: strings.TrimSpace(*expectFingerprint) != "",
				PublicKey:      *expectPublicKey,
				PublicKeySet:   strings.TrimSpace(*expectPublicKey) != "",
			}); err != nil {
				problems = append(problems, err.Error())
			}
			if approvals.Invalid > 0 {
				problems = append(problems, fmt.Sprintf("%d approval signature(s) invalid", approvals.Invalid))
			}
			if *requireSignature && (!status.Present || !status.Valid) {
				problems = append(problems, "session is not validly signed")
			}
			if *requireApprovals && approvals.Signed < approvals.Total {
				problems = append(problems, fmt.Sprintf("%d of %d approvals are unsigned", approvals.Total-approvals.Signed, approvals.Total))
			}
		}
	}

	result := struct {
		OK        bool                   `json:"ok"`
		SessionID string                 `json:"session_id,omitempty"`
		CreatedAt time.Time              `json:"created_at"`
		Files     int                    `json:"files"`
		Signature debate.SignatureStatus `json:"session_signature"`
		Approvals debate.ApprovalSummary `json:"approvals"`
		Problems  []string               `json:"problems,omitempty"`
	}{OK: len(problems) == 0, Signature: status, Approvals: approvals, Problems: problems}
	result.Files = len(manifest.Files) + 1
	if sess != nil {
		result.SessionID = sess.ID
	}
	result.CreatedAt = manifest.CreatedAt
	if *asJSON {
		return writeJSON(os.Stdout, result)
	}
	if result.OK {
		fmt.Printf("valid bundle: %s (%d files, created %s)\n", result.SessionID, result.Files, manifest.CreatedAt.Format(time.RFC3339))
		if status.Present {
			sigLabel := "INVALID"
			if status.Valid {
				sigLabel = "valid"
			}
			fmt.Printf("session signature: %s\n", sigLabel)
			if status.Fingerprint != "" {
				fmt.Printf("fingerprint: %s\n", status.Fingerprint)
			}
		}
		if approvals.Total > 0 {
			fmt.Printf("approvals: %d signed / %d total, %d invalid\n", approvals.Signed, approvals.Total, approvals.Invalid)
		}
		return nil
	}
	for _, p := range problems {
		fmt.Fprintf(os.Stderr, "error: %s\n", p)
	}
	return errors.New("bundle verification failed")
}

func readBundle(path string) (bundleManifest, map[string][]byte, error) {
	var manifest bundleManifest
	zr, err := zip.OpenReader(path)
	if err != nil {
		return manifest, nil, err
	}
	defer zr.Close()
	files := map[string][]byte{}
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "..") {
			return manifest, nil, fmt.Errorf("unsafe bundle entry %q", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return manifest, nil, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 100<<20))
		rc.Close()
		if err != nil {
			return manifest, nil, err
		}
		files[name] = data
	}
	data, ok := files["manifest.json"]
	if !ok {
		return manifest, files, errors.New("bundle is missing manifest.json")
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, files, fmt.Errorf("parse manifest.json: %w", err)
	}
	return manifest, files, nil
}
