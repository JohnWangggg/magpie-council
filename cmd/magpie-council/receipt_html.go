package main

import (
	"os"
	"sort"

	"magpie-council/internal/debate"
	"magpie-council/internal/receipt"
)

// buildReceiptView projects a verified bundle into the shared receipt template.
// Everything the page shows comes from data verify already checked, so the page
// cannot claim more than the bundle did.
func buildReceiptView(m bundleManifest, status debate.SignatureStatus, manifestValid bool, lang string) receipt.View {
	view := receipt.View{
		SessionID:      m.SessionID,
		Topic:          m.Audit.Topic,
		CreatedAt:      m.CreatedAt,
		ToolVersion:    m.ToolVersion,
		Audit:          m.Audit,
		Status:         m.Audit.Status,
		Signature:      status,
		Approvals:      m.Audit.Approvals,
		Verified:       true,
		ManifestSigned: m.BundleSignature != nil,
		ManifestValid:  manifestValid,
		PolicyVersion:  policyVersion,
		Language:       lang,
	}
	if m.Policy != nil {
		view.PolicyGates = policyGateLabels(*m.Policy)
	}
	names := make([]string, 0, len(m.Files))
	for name := range m.Files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		f := m.Files[name]
		view.Files = append(view.Files, receipt.File{Name: name, SHA256: f.SHA256, Size: f.Size})
	}
	return view
}

func writeReceiptHTML(path string, view receipt.View) error {
	return os.WriteFile(path, []byte(receipt.Render(view)), 0o644)
}
