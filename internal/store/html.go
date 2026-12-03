package store

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"strings"

	"magpie-council/internal/debate"
)

//go:embed report.html
var reportTemplateSrc string

var standaloneReportTmpl = template.Must(template.New("standalone-report").Parse(reportTemplateSrc))

type reportTemplateData struct {
	Session     *debate.Session
	SessionJSON template.JS
	VerdictText string
}

// RenderReportHTML generates a self-contained, XSS-safe, pure-language bilingual HTML debate report
// suitable for viewing in a browser or publishing through Magpie Artifacts.
func RenderReportHTML(s *debate.Session) (string, error) {
	if s == nil {
		return "", fmt.Errorf("session is nil")
	}
	rawJSON, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	safeJSON := strings.ReplaceAll(string(rawJSON), "</", `<\/`)
	verdictText := ""
	if s.Verdict != nil {
		verdictText = s.Verdict.Summary
	}

	var buf bytes.Buffer
	if err := standaloneReportTmpl.Execute(&buf, reportTemplateData{
		Session:     s,
		SessionJSON: template.JS(safeJSON),
		VerdictText: verdictText,
	}); err != nil {
		return "", err
	}
	return buf.String(), nil
}
