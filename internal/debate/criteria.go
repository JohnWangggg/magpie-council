package debate

import (
	"fmt"
	"strconv"
	"strings"
)

const (
	maxCriteria        = 12
	maxCriterionName   = 60
	maxScoreRationale  = 300
	maxCriterionWeight = 100
)

// ParseCriteria parses a compact rubric spec such as
// "security=40,performance=30,maintainability=30". A bare name defaults to
// weight 1. Commas, Chinese commas, and semicolons are accepted.
func ParseCriteria(spec string) ([]Criterion, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, nil
	}
	parts := strings.FieldsFunc(spec, func(r rune) bool {
		return r == ',' || r == '，' || r == ';' || r == '；'
	})
	out := make([]Criterion, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		name, weightRaw, hasWeight := strings.Cut(part, "=")
		name = strings.TrimSpace(name)
		if name == "" {
			return nil, fmt.Errorf("rubric criterion is missing a name: %q", part)
		}
		weight := 1
		if hasWeight {
			w, err := strconv.Atoi(strings.TrimSpace(weightRaw))
			if err != nil || w <= 0 || w > maxCriterionWeight {
				return nil, fmt.Errorf("rubric criterion %q needs a weight between 1 and %d", name, maxCriterionWeight)
			}
			weight = w
		}
		key := strings.ToLower(name)
		if seen[key] {
			return nil, fmt.Errorf("duplicate rubric criterion %q", name)
		}
		seen[key] = true
		out = append(out, Criterion{Name: truncateRunes(name, maxCriterionName), Weight: weight})
		if len(out) == maxCriteria {
			break
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// cleanCriterionScores keeps only scores for declared criteria, clamps them to
// 0-10, deduplicates by name, and preserves the rubric's order.
func cleanCriterionScores(in []CriterionScore, criteria []Criterion) []CriterionScore {
	if len(criteria) == 0 || len(in) == 0 {
		return nil
	}
	byName := make(map[string]CriterionScore, len(in))
	for _, s := range in {
		key := strings.ToLower(strings.TrimSpace(s.Name))
		if key == "" {
			continue
		}
		if s.Score < 0 {
			s.Score = 0
		}
		if s.Score > 10 {
			s.Score = 10
		}
		s.Rationale = truncateRunes(strings.TrimSpace(s.Rationale), maxScoreRationale)
		byName[key] = s
	}
	out := make([]CriterionScore, 0, len(criteria))
	for _, c := range criteria {
		if s, ok := byName[strings.ToLower(c.Name)]; ok {
			s.Name = c.Name
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// CriterionScoreFor returns the score for a rubric criterion, if the judge gave one.
func CriterionScoreFor(scores []CriterionScore, name string) (CriterionScore, bool) {
	for _, s := range scores {
		if strings.EqualFold(strings.TrimSpace(s.Name), strings.TrimSpace(name)) {
			return s, true
		}
	}
	return CriterionScore{}, false
}

// FormatCriteriaMarkdown renders the rubric and the judge's scores for the
// Markdown transcript. It returns "" when the session has no criteria.
func FormatCriteriaMarkdown(criteria []Criterion, scores []CriterionScore, lang string) string {
	if len(criteria) == 0 {
		return ""
	}
	en := strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "en")
	title, nameH, weightH, scoreH, reasonH, none := "评分标准", "标准", "权重", "得分", "依据", "—"
	if en {
		title, nameH, weightH, scoreH, reasonH = "Rubric", "Criterion", "Weight", "Score", "Rationale"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n### %s\n\n", title)
	fmt.Fprintf(&b, "| %s | %s | %s | %s |\n| --- | ---: | ---: | --- |\n", nameH, weightH, scoreH, reasonH)
	for _, c := range criteria {
		score, reason := none, ""
		if s, ok := CriterionScoreFor(scores, c.Name); ok {
			score = strconv.Itoa(s.Score)
			reason = s.Rationale
		}
		fmt.Fprintf(&b, "| %s | %d | %s | %s |\n", c.Name, c.Weight, score, reason)
	}
	return b.String()
}
