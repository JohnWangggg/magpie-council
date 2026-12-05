package main

import (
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

func runVerifyCLI(args []string) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dataDir := fs.String("data-dir", "", "Session storage directory")
	asJSON := fs.Bool("json", false, "Output verification status as JSON")
	if err := fs.Parse(reorderFlags(args, fs)); err != nil {
		return err
	}
	if fs.NArg() == 0 {
		return errors.New("verify requires a session id")
	}
	st, err := store.NewFSStore(*dataDir)
	if err != nil {
		return err
	}
	sess, err := st.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	status := debate.VerifySession(sess)
	if *asJSON {
		if err := writeJSON(os.Stdout, status); err != nil {
			return err
		}
	} else if !status.Present {
		fmt.Println("unsigned: no signature on this session")
	} else if status.Valid {
		fmt.Printf("valid signature\nfingerprint: %s\nsigned at: %s\n", status.Fingerprint, status.SignedAt.Format("2006-01-02 15:04:05 MST"))
	} else {
		fmt.Printf("INVALID signature: %s\n", status.Error)
	}
	if !status.Present {
		return errors.New("session is unsigned")
	}
	if !status.Valid {
		return fmt.Errorf("signature invalid: %s", status.Error)
	}
	return nil
}
