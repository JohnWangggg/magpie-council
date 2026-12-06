package debate

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"
)

func approvalFixture() (ClaimVerdict, ClaimApproval) {
	claim := ClaimVerdict{
		ID:       "C1",
		Claim:    "Use signed sessions",
		Decision: ClaimHold,
		Evidence: []ClaimEvidence{{SeatLabel: "Participant A", Quote: "sign it", Verified: true, Round: 1}},
	}
	approval := ClaimApproval{
		Operator: "alice",
		Action:   "decide",
		Decision: ClaimApprove,
		Note:     "reviewed",
		At:       time.Date(2026, 12, 6, 1, 0, 0, 0, time.UTC),
		Source:   "cli",
	}
	return claim, approval
}

func TestSignAndVerifyApproval(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	claim, approval := approvalFixture()
	if err := SignApproval("sess-1", claim, &approval, key); err != nil {
		t.Fatalf("SignApproval: %v", err)
	}
	if approval.Signature == "" || approval.PublicKey == "" || approval.PayloadSHA256 == "" {
		t.Fatalf("approval not signed: %+v", approval)
	}
	status := VerifyApproval("sess-1", claim, approval)
	if !status.Present || !status.Valid || status.Fingerprint == "" {
		t.Fatalf("status = %+v", status)
	}
}

func TestApprovalSignatureDetectsClaimTamper(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	claim, approval := approvalFixture()
	if err := SignApproval("sess-1", claim, &approval, key); err != nil {
		t.Fatal(err)
	}
	claim.Claim = "Use plaintext cookies"
	status := VerifyApproval("sess-1", claim, approval)
	if status.Valid || status.Error == "" {
		t.Fatalf("tampered claim accepted: %+v", status)
	}

	claim, approval = approvalFixture()
	if err := SignApproval("sess-1", claim, &approval, key); err != nil {
		t.Fatal(err)
	}
	approval.Note = "different note"
	if status := VerifyApproval("sess-1", claim, approval); status.Valid {
		t.Fatal("tampered approval note accepted")
	}

	claim, approval = approvalFixture()
	if err := SignApproval("sess-1", claim, &approval, key); err != nil {
		t.Fatal(err)
	}
	if status := VerifyApproval("sess-2", claim, approval); status.Valid {
		t.Fatal("approval replayed into another session")
	}
}

func TestApprovalSignatureAllowsLaterOperatorFields(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	claim, approval := approvalFixture()
	if err := SignApproval("sess-1", claim, &approval, key); err != nil {
		t.Fatal(err)
	}
	// A later approval and the claim's current operator fields must not break
	// the earlier approval, which only binds the claim content.
	claim.Approvals = []ClaimApproval{approval}
	claim.OperatorDecision = ClaimApprove
	claim.OperatorNote = "later note"
	if status := VerifyApproval("sess-1", claim, approval); !status.Valid {
		t.Fatalf("later operator fields invalidated an approval: %+v", status)
	}
}

func TestVerifyApprovalsSummary(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	claim, first := approvalFixture()
	if err := SignApproval("sess-1", claim, &first, key); err != nil {
		t.Fatal(err)
	}
	unsigned := first
	unsigned.Signature = ""
	unsigned.PublicKey = ""
	unsigned.PayloadSHA256 = ""
	unsigned.Note = "no key"

	sess := &Session{ID: "sess-1", Verdict: &Verdict{Claims: []ClaimVerdict{{
		ID:        claim.ID,
		Claim:     claim.Claim,
		Decision:  claim.Decision,
		Evidence:  claim.Evidence,
		Approvals: []ClaimApproval{first, unsigned},
	}}}}
	summary := VerifyApprovals(sess)
	if summary.Total != 2 || summary.Signed != 1 || summary.Valid != 1 || summary.Invalid != 0 {
		t.Fatalf("summary = %+v", summary)
	}

	sess.Verdict.Claims[0].Claim = "tampered"
	summary = VerifyApprovals(sess)
	if summary.Invalid != 1 || len(summary.Errors) != 1 {
		t.Fatalf("tampered summary = %+v", summary)
	}
}
