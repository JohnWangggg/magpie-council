package debate

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"time"

	"magpie-council/internal/signing"
)

// ApprovalPayload is what an operator signs for one claim action. It binds the
// action to the claim content at that moment, so later edits invalidate it.
type ApprovalPayload struct {
	SessionID string        `json:"session_id"`
	ClaimID   string        `json:"claim_id"`
	ClaimHash string        `json:"claim_hash"`
	Action    string        `json:"action"`
	Decision  ClaimDecision `json:"decision,omitempty"`
	Note      string        `json:"note,omitempty"`
	Operator  string        `json:"operator,omitempty"`
	Source    string        `json:"source,omitempty"`
	At        time.Time     `json:"at"`
}

// ApprovalSignatureStatus is the verification result for one approval.
type ApprovalSignatureStatus struct {
	Present     bool   `json:"present"`
	Valid       bool   `json:"valid"`
	Fingerprint string `json:"fingerprint,omitempty"`
	Error       string `json:"error,omitempty"`
}

// ApprovalSummary aggregates approval-signature coverage for a session.
type ApprovalSummary struct {
	Total   int      `json:"total"`
	Signed  int      `json:"signed"`
	Valid   int      `json:"valid"`
	Invalid int      `json:"invalid"`
	Errors  []string `json:"errors,omitempty"`
}

// ClaimContentHash covers the judge's claim and its evidence, but not operator
// fields or approval history. That lets later notes/decisions coexist while a
// change to the underlying claim invalidates old approvals.
func ClaimContentHash(c ClaimVerdict) string {
	content := struct {
		ID               string          `json:"id,omitempty"`
		Claim            string          `json:"claim"`
		Decision         ClaimDecision   `json:"decision"`
		ProposedCopy     string          `json:"proposed_copy,omitempty"`
		Evidence         []ClaimEvidence `json:"evidence,omitempty"`
		OperatorQuestion string          `json:"operator_question,omitempty"`
	}{
		ID: c.ID, Claim: c.Claim, Decision: c.Decision,
		ProposedCopy: c.ProposedCopy, Evidence: c.Evidence,
		OperatorQuestion: c.OperatorQuestion,
	}
	b, err := json.Marshal(content)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func approvalPayload(sessionID string, c ClaimVerdict, a ClaimApproval) ([]byte, error) {
	payload := ApprovalPayload{
		SessionID: sessionID,
		ClaimID:   c.ID,
		ClaimHash: ClaimContentHash(c),
		Action:    a.Action,
		Decision:  a.Decision,
		Note:      a.Note,
		Operator:  a.Operator,
		Source:    a.Source,
		At:        a.At,
	}
	return json.Marshal(payload)
}

// SignApproval attaches an operator signature to one approval. The approval's
// At value must be set before calling.
func SignApproval(sessionID string, c ClaimVerdict, a *ClaimApproval, key ed25519.PrivateKey) error {
	if a == nil {
		return fmt.Errorf("approval is required")
	}
	if len(key) != ed25519.PrivateKeySize {
		return fmt.Errorf("ed25519 operator key is required")
	}
	payload, err := approvalPayload(sessionID, c, *a)
	if err != nil {
		return err
	}
	sum := sha256.Sum256(payload)
	a.PublicKey = signing.PublicKeyBase64(key)
	a.Signature = base64.StdEncoding.EncodeToString(signing.Sign(key, payload))
	a.PayloadSHA256 = hex.EncodeToString(sum[:])
	return nil
}

// VerifyApproval checks one approval against the current claim content.
func VerifyApproval(sessionID string, c ClaimVerdict, a ClaimApproval) ApprovalSignatureStatus {
	if a.Signature == "" && a.PublicKey == "" {
		return ApprovalSignatureStatus{Present: false}
	}
	status := ApprovalSignatureStatus{Present: true}
	pub, err := signing.DecodePublicKey(a.PublicKey)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	status.Fingerprint = signing.Fingerprint(pub)
	sig, err := signing.DecodeSignature(a.Signature)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	payload, err := approvalPayload(sessionID, c, a)
	if err != nil {
		status.Error = err.Error()
		return status
	}
	sum := sha256.Sum256(payload)
	if a.PayloadSHA256 != hex.EncodeToString(sum[:]) {
		status.Error = "approval payload changed after signing"
		return status
	}
	if !signing.Verify(pub, payload, sig) {
		status.Error = "approval signature verification failed"
		return status
	}
	status.Valid = true
	return status
}

// VerifyApprovals aggregates verification across every claim and approval.
func VerifyApprovals(sess *Session) ApprovalSummary {
	summary := ApprovalSummary{}
	if sess == nil || sess.Verdict == nil {
		return summary
	}
	for _, c := range sess.Verdict.Claims {
		for _, a := range c.Approvals {
			summary.Total++
			status := VerifyApproval(sess.ID, c, a)
			if !status.Present {
				continue
			}
			summary.Signed++
			if status.Valid {
				summary.Valid++
				continue
			}
			summary.Invalid++
			summary.Errors = append(summary.Errors,
				fmt.Sprintf("%s: %s", ClaimDisplayID(c, 0), status.Error))
		}
	}
	return summary
}
