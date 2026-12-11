package main

import (
	"archive/zip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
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
	"magpie-council/internal/signing"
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
	// Policy records the gates this bundle was sealed under, so a recipient can
	// see what "passed" meant instead of guessing from the flags of the day.
	Policy *policyFile `json:"policy,omitempty"`
	// PolicySHA256 is the digest of the canonical policy JSON. It is covered by
	// the manifest signature, so a recipient holding the policy file can prove the
	// gates were not rewritten; without it they would have to deep-compare structs.
	PolicySHA256 string `json:"policy_sha256,omitempty"`
	// BundleSignature covers this manifest (with the field itself omitted), so
	// derived files such as adr.md and audit.md cannot be rewritten together
	// with their hashes. The session signature alone only covers session.json.
	BundleSignature *bundleSignature `json:"bundle_signature,omitempty"`
}

type bundleSignature struct {
	Algorithm     string    `json:"algorithm"`
	PublicKey     string    `json:"public_key"`
	Signature     string    `json:"signature"`
	SignedAt      time.Time `json:"signed_at"`
	PayloadSHA256 string    `json:"payload_sha256"`
}

// policyDigest is stable across runs: the policy struct has no map ordering issue
// because encoding/json sorts map keys, and all fields are normalized by
// loadPolicyFile before it reaches here.
func policyDigest(p policyFile) (string, error) {
	data, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// manifestPayload returns the canonical bytes a bundle signature covers.
func manifestPayload(m bundleManifest) ([]byte, error) {
	m.BundleSignature = nil
	return json.Marshal(m)
}

func signManifest(m *bundleManifest, key ed25519.PrivateKey) error {
	payload, err := manifestPayload(*m)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(payload)
	m.BundleSignature = &bundleSignature{
		Algorithm:     "ed25519",
		PublicKey:     signing.PublicKeyBase64(key),
		Signature:     base64.StdEncoding.EncodeToString(signing.Sign(key, payload)),
		SignedAt:      time.Now().UTC(),
		PayloadSHA256: hex.EncodeToString(sum[:]),
	}
	return nil
}

// verifyManifestSignature checks the manifest signature, if present.
func verifyManifestSignature(m bundleManifest) (present, valid bool, fingerprint, errMsg string) {
	if m.BundleSignature == nil {
		return false, false, "", ""
	}
	present = true
	pub, err := signing.DecodePublicKey(m.BundleSignature.PublicKey)
	if err != nil {
		return true, false, "", err.Error()
	}
	fingerprint = signing.Fingerprint(pub)
	sig, err := signing.DecodeSignature(m.BundleSignature.Signature)
	if err != nil {
		return true, false, fingerprint, err.Error()
	}
	payload, err := manifestPayload(m)
	if err != nil {
		return true, false, fingerprint, err.Error()
	}
	sum := sha256.Sum256(payload)
	if !strings.EqualFold(hex.EncodeToString(sum[:]), m.BundleSignature.PayloadSHA256) {
		return true, false, fingerprint, "manifest changed after signing"
	}
	if !signing.Verify(pub, payload, sig) {
		return true, false, fingerprint, "manifest signature verification failed"
	}
	return true, true, fingerprint, ""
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
	allowIncomplete := fs.Bool("allow-incomplete", false, "Seal a running session (the verdict may change after the receipt is written)")
	signKey := fs.String("sign-key", os.Getenv("MAGPIE_COUNCIL_SIGN_KEY"), "Ed25519 key that signs the bundle manifest (default: MAGPIE_COUNCIL_SIGN_KEY)")
	policyPath := fs.String("policy", "", "Audit and seal the bundle under this policy file")
	checkURLs := fs.Bool("check-urls", false, "Fetch cited URLs now and record whether each quote was found")
	allowPrivate := fs.Bool("allow-private-urls", false, "Permit loopback/private URLs when checking (tests only)")
	allowHosts := fs.String("allow-url-hosts", "", "Comma-separated host allow list for URL checks (overrides the policy)")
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
	// A receipt attests a decision. Sealing a debate that is still running produces
	// a document that stops being true the moment the next round lands.
	// A running debate would produce a receipt that stops being true; a cancelled
	// one has no verdict at all. Both need an explicit opt-in.
	if sess.Status == debate.SessionRunning || sess.Status == debate.SessionCancelled {
		if !*allowIncomplete {
			return fmt.Errorf("session is %s; wait for it to finish, resume it, or pass --allow-incomplete to seal the current state", sess.Status)
		}
		fmt.Fprintf(os.Stderr, "warning: sealing a %s session; the receipt records an unfinished debate\n", sess.Status)
	}

	sessionJSON, err := json.MarshalIndent(sess, "", "  ")
	if err != nil {
		return err
	}
	sealPolicy := debate.AuditPolicy{}
	var sealedPolicy *policyFile
	if path := strings.TrimSpace(*policyPath); path != "" {
		file, err := loadPolicyFile(path)
		if err != nil {
			return err
		}
		sealPolicy = file.auditPolicy()
		sealedPolicy = &file
	}
	auditReport := debate.AuditSession(sess, sealPolicy)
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
		Policy:      sealedPolicy,
	}
	// A policy that requires URL evidence must actually fetch it here, or the
	// sealed audit would fail every URL citation simply because the caller did not
	// also remember `--check-urls`.
	if *checkURLs || sealPolicy.RequireURLSources {
		// Reuse the checks the caller already ran (or run them now), and seal the
		// result into the manifest so a recipient can see what was fetched.
		// The policy's URL limits must apply here too. Previously only
		// --require-url-sources was honoured, so `url_hosts` / timeouts / caps in
		// the file were silently ignored and the bundle fetched any host.
		urlOpts := urlCheckOptions{
			Enabled:      true,
			Persist:      true,
			AllowPrivate: *allowPrivate,
			AllowHosts:   splitCSV(*allowHosts),
		}
		if len(urlOpts.AllowHosts) == 0 && sealedPolicy != nil {
			urlOpts.AllowHosts = append([]string(nil), sealedPolicy.URLHosts...)
		}
		if sealedPolicy != nil {
			if sealedPolicy.URLTimeoutSeconds > 0 {
				urlOpts.Timeout = time.Duration(sealedPolicy.URLTimeoutSeconds) * time.Second
			}
			if sealedPolicy.MaxURLs > 0 {
				urlOpts.MaxURLs = sealedPolicy.MaxURLs
			}
			if sealedPolicy.URLTotalBudget > 0 {
				urlOpts.TotalTimeout = time.Duration(sealedPolicy.URLTotalBudget) * time.Second
			}
		}
		refs, err := runURLChecks(context.Background(), st, sess, urlOpts)
		if err != nil {
			return err
		}
		urlPolicy := sealPolicy
		if refs != nil {
			urlPolicy.URLSourceMatches, urlPolicy.URLSourceFailure = debate.URLSourceResolver(refs)
		}
		manifest.Audit = debate.AuditSession(sess, urlPolicy)
		files["audit.md"] = []byte(debate.FormatAuditMarkdown(manifest.Audit, *langFlag))
	}
	if sess.Signature != nil {
		sig := *sess.Signature
		manifest.SessionSignature = &sig
	}
	for name, data := range files {
		sum := sha256.Sum256(data)
		manifest.Files[name] = bundleFile{SHA256: hex.EncodeToString(sum[:]), Size: len(data)}
	}
	if manifest.Policy != nil {
		digest, err := policyDigest(*manifest.Policy)
		if err != nil {
			return err
		}
		manifest.PolicySHA256 = digest
	}
	if strings.TrimSpace(*signKey) != "" {
		key, err := signing.LoadPrivateKey(*signKey)
		if err != nil {
			return err
		}
		if err := signManifest(&manifest, key); err != nil {
			return err
		}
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
	signed := "unsigned"
	if manifest.BundleSignature != nil {
		signed = "manifest signed"
	}
	fmt.Fprintf(os.Stderr, "wrote %s (%d files, session %s, %s)\n", out, len(files)+1, id, signed)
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
	htmlPath := fs.String("html", "", "Write a standalone HTML receipt (only when the bundle verifies)")
	requireSignature := fs.Bool("require-signature", false, "Fail when the session is unsigned or its signature is invalid")
	requireApprovals := fs.Bool("require-signed-approvals", false, "Fail when any approval lacks an operator signature")
	requireManifestSignature := fs.Bool("require-manifest-signature", false, "Fail unless the manifest itself is signed")
	expectFingerprint := fs.String("expect-fingerprint", "", "Require the session signer to match this pinned fingerprint (SHA256:...)")
	expectPublicKey := fs.String("expect-public-key", "", "Require the session signer to match this pinned Ed25519 public key")
	expectManifestFingerprint := fs.String("expect-manifest-fingerprint", "", "Require the manifest signer to match this pinned fingerprint (SHA256:...)")
	expectPolicy := fs.String("expect-policy", "", "Fail unless the bundle was sealed under this policy file")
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
	if path := strings.TrimSpace(*expectPolicy); path != "" {
		want, err := loadPolicyFile(path)
		if err != nil {
			problems = append(problems, err.Error())
		} else if manifest.Policy == nil {
			problems = append(problems, "bundle recorded no policy; cannot compare")
		} else if !samePolicy(*manifest.Policy, want) {
			problems = append(problems, "bundle was sealed under a different policy")
		} else if manifest.PolicySHA256 != "" {
			if got, err := policyDigest(want); err == nil && !strings.EqualFold(got, manifest.PolicySHA256) {
				problems = append(problems, "policy digest mismatch: the recorded policy is not byte-identical to the expected one")
			}
		}
	}
	if manifest.PolicySHA256 != "" {
		if manifest.Policy == nil {
			problems = append(problems, "policy digest present but no policy recorded")
		} else if got, err := policyDigest(*manifest.Policy); err != nil {
			problems = append(problems, "policy digest: "+err.Error())
		} else if !strings.EqualFold(got, manifest.PolicySHA256) {
			problems = append(problems, "policy digest mismatch: the recorded policy was edited after sealing")
		}
	}

	manifestPresent, manifestValid, manifestFingerprint, manifestErr := verifyManifestSignature(manifest)
	switch {
	case manifestPresent && !manifestValid:
		problems = append(problems, "manifest signature invalid: "+manifestErr)
	case !manifestPresent && *requireManifestSignature:
		problems = append(problems, "manifest is not signed")
	}
	if pin := strings.TrimSpace(*expectManifestFingerprint); pin != "" {
		want, err := signing.ParseFingerprint(pin)
		switch {
		case err != nil:
			problems = append(problems, "invalid --expect-manifest-fingerprint: "+err.Error())
		case !manifestPresent:
			problems = append(problems, "cannot check --expect-manifest-fingerprint: manifest is unsigned")
		case !strings.EqualFold(want, manifestFingerprint):
			problems = append(problems, fmt.Sprintf("manifest fingerprint mismatch: signed by %s, expected %s", manifestFingerprint, want))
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
		Policy    *policyFile            `json:"policy,omitempty"`
		Manifest  struct {
			Present     bool   `json:"present"`
			Valid       bool   `json:"valid"`
			Fingerprint string `json:"fingerprint,omitempty"`
			Error       string `json:"error,omitempty"`
		} `json:"manifest_signature"`
		Problems []string `json:"problems,omitempty"`
	}{OK: len(problems) == 0, Signature: status, Approvals: approvals, Problems: problems}
	result.Policy = manifest.Policy
	result.Manifest.Present, result.Manifest.Valid = manifestPresent, manifestValid
	result.Manifest.Fingerprint, result.Manifest.Error = manifestFingerprint, manifestErr
	result.Files = len(manifest.Files) + 1
	if sess != nil {
		result.SessionID = sess.ID
	}
	result.CreatedAt = manifest.CreatedAt
	if path := strings.TrimSpace(*htmlPath); path != "" {
		if !result.OK {
			return fmt.Errorf("refusing to render a receipt for an unverified bundle")
		}
		view := buildReceiptView(manifest, status, manifestPresent && manifestValid, "zh")
		if err := writeReceiptHTML(path, view); err != nil {
			return err
		}
		fmt.Fprintf(os.Stderr, "wrote %s\n", path)
	}
	if *asJSON {
		if err := writeJSON(os.Stdout, result); err != nil {
			return err
		}
		if result.OK {
			return nil
		}
	} else if result.OK {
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
		if manifestPresent {
			fmt.Printf("manifest signature: valid (%s)\n", manifestFingerprint)
		} else {
			fmt.Println("manifest signature: unsigned (hashes are checked against manifest.json, which is itself not authenticated)")
		}
		if manifest.PolicySHA256 != "" {
			fmt.Printf("policy digest: %s (matches the recorded policy)\n", manifest.PolicySHA256[:16])
		}
		return nil
	}
	if !*asJSON {
		for _, p := range problems {
			fmt.Fprintf(os.Stderr, "error: %s\n", p)
		}
	}
	return errors.New("bundle verification failed")
}

// Bundle size limits. They are variables so tests can lower them without
// materializing hundreds of megabytes.
var bundleLimits = struct {
	Manifest int64
	Entry    int64
	Total    int64
}{
	Manifest: 4 << 20,
	Entry:    64 << 20,
	Total:    256 << 20,
}

func readBundle(path string) (bundleManifest, map[string][]byte, error) {
	var manifest bundleManifest
	zr, err := zip.OpenReader(path)
	if err != nil {
		return manifest, nil, err
	}
	defer zr.Close()
	files := map[string][]byte{}
	var total int64
	for _, f := range zr.File {
		name := filepath.ToSlash(f.Name)
		// A backslash would survive ToSlash on Unix and let "..\..\x" through; a
		// name containing ".." anywhere is refused regardless of where it lands.
		if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "..") || strings.Contains(name, "\\") {
			return manifest, nil, fmt.Errorf("unsafe bundle entry %q", f.Name)
		}
		if f.FileInfo().IsDir() {
			continue
		}
		// Two entries with one name let a verifier and a reader disagree about which
		// bytes they mean, so a bundle with duplicates is not a bundle.
		if _, dup := files[name]; dup {
			return manifest, nil, fmt.Errorf("duplicate bundle entry %q", f.Name)
		}
		limit := bundleLimits.Entry
		if name == "manifest.json" {
			limit = bundleLimits.Manifest
		}
		if f.UncompressedSize64 > uint64(limit) {
			return manifest, nil, fmt.Errorf("bundle entry %q is larger than %d bytes", f.Name, limit)
		}
		rc, err := f.Open()
		if err != nil {
			return manifest, nil, err
		}
		// Read one byte past the limit so a truncated read is reported as oversize
		// instead of silently hashing a prefix.
		data, err := io.ReadAll(io.LimitReader(rc, limit+1))
		rc.Close()
		if err != nil {
			return manifest, nil, err
		}
		if int64(len(data)) > limit {
			return manifest, nil, fmt.Errorf("bundle entry %q is larger than %d bytes", f.Name, limit)
		}
		total += int64(len(data))
		if total > bundleLimits.Total {
			return manifest, nil, fmt.Errorf("bundle is larger than %d bytes", bundleLimits.Total)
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
