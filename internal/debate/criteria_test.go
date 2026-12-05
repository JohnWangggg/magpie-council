package debate

import (
	"strings"
	"testing"
)

func TestParseCriteria(t *testing.T) {
	got, err := ParseCriteria("security=40, performance=30, maintainability=30")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Name != "security" || got[0].Weight != 40 || got[2].Weight != 30 {
		t.Fatalf("unexpected criteria: %+v", got)
	}

	got, err = ParseCriteria("安全性=50；性能=30，可维护性")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[2].Weight != 1 {
		t.Fatalf("bare criterion should default to weight 1: %+v", got)
	}

	if _, err := ParseCriteria("security=0"); err == nil {
		t.Fatal("zero weight must be rejected")
	}
	if _, err := ParseCriteria("security=40,Security=30"); err == nil {
		t.Fatal("duplicate criterion must be rejected")
	}
	if _, err := ParseCriteria("=40"); err == nil {
		t.Fatal("missing name must be rejected")
	}
}

func TestCleanCriterionScores(t *testing.T) {
	criteria := []Criterion{{Name: "Security", Weight: 50}, {Name: "Performance", Weight: 50}}
	scores := cleanCriterionScores([]CriterionScore{
		{Name: "performance", Score: 12, Rationale: " fast "},
		{Name: "security", Score: -1, Rationale: strings.Repeat("x", 400)},
		{Name: "unknown", Score: 9},
		{Name: "Security", Score: 7, Rationale: "duplicate"},
	}, criteria)
	if len(scores) != 2 {
		t.Fatalf("scores = %+v", scores)
	}
	if scores[0].Name != "Security" || scores[0].Score != 7 {
		t.Fatalf("security score not normalized: %+v", scores[0])
	}
	if scores[1].Name != "Performance" || scores[1].Score != 10 {
		t.Fatalf("performance score not clamped: %+v", scores[1])
	}
	if len([]rune(scores[0].Rationale)) > maxScoreRationale {
		t.Fatalf("rationale not truncated: %d runes", len([]rune(scores[0].Rationale)))
	}
}

func TestFormatCriteriaMarkdown(t *testing.T) {
	criteria := []Criterion{{Name: "安全", Weight: 40}, {Name: "性能", Weight: 30}}
	scores := []CriterionScore{{Name: "安全", Score: 8, Rationale: "边界清晰"}}
	out := FormatCriteriaMarkdown(criteria, scores, "zh")
	for _, want := range []string{"### 评分标准", "| 标准 | 权重 | 得分 | 依据 |", "| 安全 | 40 | 8 | 边界清晰 |", "| 性能 | 30 | — |"} {
		if !strings.Contains(out, want) {
			t.Errorf("rubric missing %q:\n%s", want, out)
		}
	}
	if got := FormatCriteriaMarkdown(nil, nil, "zh"); got != "" {
		t.Fatalf("empty criteria rendered %q", got)
	}
}

func TestJudgePromptIncludesCriteria(t *testing.T) {
	s := &Session{Criteria: []Criterion{{Name: "安全", Weight: 40}, {Name: "性能", Weight: 30}}}
	msgs := buildJudgeMessages(s, "", "converged", nil)
	if len(msgs) == 0 {
		t.Fatal("no judge messages")
	}
	sys := msgs[0].Content
	for _, want := range []string{"评分标准", "安全（权重 40）", "性能（权重 30）", "scores"} {
		if !strings.Contains(sys, want) {
			t.Errorf("judge prompt missing %q", want)
		}
	}
}

func TestVerdictSummaryShowsRubric(t *testing.T) {
	s := &Session{
		ID:       "s1",
		Status:   SessionCompleted,
		Criteria: []Criterion{{Name: "安全", Weight: 60}},
		Verdict: &Verdict{
			Summary: "ok",
			Scores:  []CriterionScore{{Name: "安全", Score: 9, Rationale: "证据充分"}},
		},
	}
	out := FormatVerdictSummaryLocalized(s, "zh")
	for _, want := range []string{"### 评分标准", "| 安全 | 60 | 9 | 证据充分 |"} {
		if !strings.Contains(out, want) {
			t.Errorf("summary missing %q:\n%s", want, out)
		}
	}
}

func TestParseJudgeVerdictCarriesScores(t *testing.T) {
	raw := `{"summary":"x","consensus":["c"],"recommendations":["r"],"scores":[{"name":"安全","score":8,"rationale":"ok"}]}`
	v, ok := parseJudgeVerdict(raw, "judge", "judge", "converged", nil)
	if !ok || v == nil {
		t.Fatal("verdict not parsed")
	}
	if len(v.Scores) != 1 || v.Scores[0].Name != "安全" || v.Scores[0].Score != 8 {
		t.Fatalf("scores = %+v", v.Scores)
	}
}
