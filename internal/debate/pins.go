package debate

import (
	"bytes"
	"errors"
	"fmt"
	"strings"

	"magpie-council/internal/signing"
)

// PinPolicy is an out-of-band trust anchor for a session signature. A rewrite
// of session.json can carry a different key; pinning makes that detectable.
type PinPolicy struct {
	Fingerprint    string
	FingerprintSet bool
	PublicKey      string
	PublicKeySet   bool
}

// CheckSignaturePins enforces the configured pins against a verified status.
func CheckSignaturePins(status SignatureStatus, pins PinPolicy) error {
	if !pins.FingerprintSet && !pins.PublicKeySet {
		return nil
	}
	if !status.Present {
		return errors.New("cannot check the pinned key: session is unsigned")
	}
	if pins.FingerprintSet {
		want, err := signing.ParseFingerprint(pins.Fingerprint)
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
	if pins.PublicKeySet {
		want, err := signing.DecodePublicKey(pins.PublicKey)
		if err != nil {
			return fmt.Errorf("invalid --expect-public-key: %w", err)
		}
		got, err := signing.DecodePublicKey(status.PublicKey)
		if err != nil {
			return errors.New("cannot check --expect-public-key: the session's public key is unreadable")
		}
		if !bytes.Equal(want, got) {
			return fmt.Errorf("public key mismatch: session is signed by %s, expected %s",
				signing.Fingerprint(got), signing.Fingerprint(want))
		}
	}
	return nil
}
