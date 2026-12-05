package debate

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"magpie-council/internal/signing"
)

// Signature is a detached Ed25519 signature over the canonical session JSON
// with this field omitted. It covers the judge's verdict, every claim, the
// evidence ledger, and all operator decisions present at signing time.
type Signature struct {
	Algorithm     string    `json:"algorithm"`
	PublicKey     string    `json:"public_key"`
	Signature     string    `json:"signature"`
	SignedAt      time.Time `json:"signed_at"`
	PayloadSHA256 string    `json:"payload_sha256"`
}

// SignatureStatus is a verification summary for CLI/API/UI consumers.
type SignatureStatus struct {
	Present     bool      `json:"present"`
	Valid       bool      `json:"valid"`
	Algorithm   string    `json:"algorithm,omitempty"`
	PublicKey   string    `json:"public_key,omitempty"`
	Fingerprint string    `json:"fingerprint,omitempty"`
	SignedAt    time.Time `json:"signed_at,omitempty"`
	Error       string    `json:"error,omitempty"`
}

// SessionPayload returns the canonical bytes a signature covers. The signature
// field itself is excluded so signing is idempotent.
func SessionPayload(sess *Session) ([]byte, error) {
	if sess == nil {
		return nil, errors.New("session is required")
	}
	cp := *sess
	cp.Signature = nil
	cp.budget = nil
	// Artifact paths are storage details and may change when a session directory
	// is copied/moved; they are not part of the decision being signed.
	cp.TranscriptPath = ""
	cp.ReportHTMLPath = ""
	payload, err := json.Marshal(&cp)
	if err != nil {
		return nil, fmt.Errorf("marshal session payload: %w", err)
	}
	return payload, nil
}

// SignSession signs the session in place, replacing any previous signature.
func SignSession(sess *Session, key ed25519.PrivateKey) error {
	if len(key) != ed25519.PrivateKeySize {
		return errors.New("ed25519 private key is required")
	}
	payload, err := SessionPayload(sess)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(payload)
	sig := signing.Sign(key, payload)
	sess.Signature = &Signature{
		Algorithm:     "ed25519",
		PublicKey:     signing.PublicKeyBase64(key),
		Signature:     base64.StdEncoding.EncodeToString(sig),
		SignedAt:      time.Now().UTC(),
		PayloadSHA256: hex.EncodeToString(sum[:]),
	}
	return nil
}

// VerifySession verifies the stored signature against the current session JSON.
func VerifySession(sess *Session) SignatureStatus {
	if sess == nil {
		return SignatureStatus{Error: "session is required"}
	}
	if sess.Signature == nil {
		return SignatureStatus{Present: false}
	}
	status := SignatureStatus{
		Present:   true,
		Algorithm: sess.Signature.Algorithm,
		PublicKey: sess.Signature.PublicKey,
		SignedAt:  sess.Signature.SignedAt,
	}
	pub, err := signing.DecodePublicKey(sess.Signature.PublicKey)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	status.Fingerprint = signing.Fingerprint(pub)
	sig, err := signing.DecodeSignature(sess.Signature.Signature)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	payload, err := SessionPayload(sess)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	sum := sha256.Sum256(payload)
	if sess.Signature.PayloadSHA256 != hex.EncodeToString(sum[:]) {
		status.Error = "payload hash mismatch: session changed after signing"
		return status
	}
	if !signing.Verify(pub, payload, sig) {
		status.Error = "signature verification failed"
		return status
	}
	status.Valid = true
	return status
}
