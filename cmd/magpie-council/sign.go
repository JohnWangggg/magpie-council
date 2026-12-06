package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"magpie-council/internal/debate"
	"magpie-council/internal/signing"
	"magpie-council/internal/store"
)

func defaultSigningKeyPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "ed25519.key"
	}
	return filepath.Join(home, ".config", "magpie-council", "ed25519.key")
}

func runKeygenCLI(args []string) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	out := fs.String("out", defaultSigningKeyPath(), "Write the Ed25519 private key here (PKCS#8 PEM, 0600)")
	force := fs.Bool("force", false, "Overwrite an existing key file")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	path := strings.TrimSpace(*out)
	if path == "" {
		return errors.New("keygen requires --out")
	}
	if _, err := os.Stat(path); err == nil && !*force {
		return fmt.Errorf("signing key already exists at %s (use --force to overwrite)", path)
	}
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fmt.Errorf("generate Ed25519 key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create key directory: %w", err)
	}
	if err := signing.SavePrivateKey(path, key); err != nil {
		return err
	}
	fmt.Printf("wrote %s\n", path)
	fmt.Printf("public key: %s\n", signing.PublicKeyBase64(key))
	fmt.Printf("fingerprint: %s\n", signing.Fingerprint(pub))
	return nil
}

func runSignCLI(args []string) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	keyPath := fs.String("key", os.Getenv("MAGPIE_COUNCIL_SIGN_KEY"), "Ed25519 private key file (default: MAGPIE_COUNCIL_SIGN_KEY)")
	asJSON := fs.Bool("json", false, "Output verification status as JSON")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("sign requires a session id")
	}
	if strings.TrimSpace(*keyPath) == "" {
		return errors.New("sign requires --key (or MAGPIE_COUNCIL_SIGN_KEY)")
	}
	key, err := signing.LoadPrivateKey(*keyPath)
	if err != nil {
		return err
	}
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	if st.IsSessionLocked(fs.Arg(0)) {
		return fmt.Errorf("session %q is still running", fs.Arg(0))
	}
	sess, err := st.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := debate.SignSession(sess, key); err != nil {
		return err
	}
	if _, err := st.Save(sess); err != nil {
		return err
	}
	status := debate.VerifySession(sess)
	if *asJSON {
		return writeJSON(os.Stdout, status)
	}
	fmt.Printf("signed session %s\n", sess.ID)
	fmt.Printf("fingerprint: %s\n", status.Fingerprint)
	fmt.Printf("signed at: %s\n", sess.Signature.SignedAt.Format("2006-01-02 15:04:05 MST"))
	return nil
}

// verifyPins records which out-of-band trust anchors the caller supplied.
// The *Set fields distinguish "flag omitted" from "flag set to an empty
// value", so a blank pin is rejected instead of silently ignored.
type verifyPins struct {
	fingerprint    string
	fingerprintSet bool
	publicKey      string
	publicKeySet   bool
}

// checkSignaturePins enforces out-of-band trust anchors so that rewriting
// session.json and re-signing with an attacker's key cannot pass verify.
func checkSignaturePins(status debate.SignatureStatus, pins verifyPins) error {
	if !pins.fingerprintSet && !pins.publicKeySet {
		return nil
	}
	if !status.Present {
		return errors.New("cannot check the pinned key: session is unsigned")
	}
	if pins.fingerprintSet {
		want, err := signing.ParseFingerprint(pins.fingerprint)
		if err != nil {
			return fmt.Errorf("invalid --expect-fingerprint: %w", err)
		}
		if status.Fingerprint == "" {
			return errors.New("cannot check --expect-fingerprint: the session's public key is unreadable")
		}
		if !strings.EqualFold(want, status.Fingerprint) {
			return fmt.Errorf("fingerprint mismatch: session is signed by %s, expected %s", status.Fingerprint, want)
		}
	}
	if pins.publicKeySet {
		want, err := signing.DecodePublicKey(pins.publicKey)
		if err != nil {
			return fmt.Errorf("invalid --expect-public-key: %w", err)
		}
		got, err := signing.DecodePublicKey(status.PublicKey)
		if err != nil {
			return errors.New("cannot check --expect-public-key: the session's public key is unreadable")
		}
		if !bytes.Equal(want, got) {
			return fmt.Errorf("public key mismatch: session is signed by %s, expected %s", signing.Fingerprint(got), signing.Fingerprint(want))
		}
	}
	return nil
}

func runVerifyCLI(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	asJSON := fs.Bool("json", false, "Output verification status as JSON")
	expectFingerprint := fs.String("expect-fingerprint", "", "Require the signing key to match this pinned fingerprint (SHA256:...)")
	expectPublicKey := fs.String("expect-public-key", "", "Require the signing key to match this pinned Ed25519 public key (base64 or hex)")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("verify requires a session id")
	}
	pins := verifyPins{}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "expect-fingerprint":
			pins.fingerprint, pins.fingerprintSet = *expectFingerprint, true
		case "expect-public-key":
			pins.publicKey, pins.publicKeySet = *expectPublicKey, true
		}
	})
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	sess, err := st.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	status := debate.VerifySession(sess)
	pinErr := checkSignaturePins(status, pins)
	approvals := debate.VerifyApprovals(sess)
	if *asJSON {
		if err := writeJSON(os.Stdout, struct {
			Session   debate.SignatureStatus `json:"session_signature"`
			Approvals debate.ApprovalSummary `json:"approvals"`
		}{status, approvals}); err != nil {
			return err
		}
	}
	if !*asJSON {
		if approvals.Signed > 0 {
			if approvals.Invalid > 0 {
				fmt.Printf("approval signatures: %d signed, %d invalid\n", approvals.Signed, approvals.Invalid)
				for _, msg := range approvals.Errors {
					fmt.Printf("  - %s\n", msg)
				}
			} else {
				fmt.Printf("approval signatures: %d signed, all valid\n", approvals.Signed)
			}
		}
		if !status.Present {
			fmt.Println("unsigned: no signature on this session")
		} else if status.Valid {
			fmt.Printf("valid signature\nfingerprint: %s\nsigned at: %s\n", status.Fingerprint, status.SignedAt.Format("2006-01-02 15:04:05 MST"))
		} else {
			fmt.Printf("INVALID signature: %s\n", status.Error)
		}
	}
	if pinErr != nil {
		return pinErr
	}
	if approvals.Invalid > 0 {
		return fmt.Errorf("%d approval signature(s) invalid", approvals.Invalid)
	}
	if !status.Present {
		return errors.New("session is unsigned")
	}
	if !status.Valid {
		return fmt.Errorf("signature invalid: %s", status.Error)
	}
	return nil
}
