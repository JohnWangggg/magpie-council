package debate_test

import (
	"testing"

	"magpie-council/internal/debate"
	"magpie-council/internal/sourcecheck"
)

// The URL-source cache is written by sourcecheck and read through debate's
// resolver. If the two digest functions drift, every quote silently reads as
// "not found" — a false failure that would be blamed on the page, not the code.
func TestQuoteDigestMatchesSourcecheck(t *testing.T) {
	quotes := []string{
		"Use SQLite for local session state",
		"  padded   with \n whitespace\t",
		"分类器只做“建议”不做“自动消耗”",
		"Mixed CASE with  multiple   spaces",
	}
	for _, q := range quotes {
		got := debate.QuoteDigestForTest(q)
		want := sourcecheck.QuoteDigest(q)
		if got != want {
			t.Fatalf("digest drift for %q: debate=%s sourcecheck=%s", q, got, want)
		}
	}
}
