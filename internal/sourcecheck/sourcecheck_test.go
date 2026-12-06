package sourcecheck

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testClient() *http.Client {
	return &http.Client{Timeout: 5 * time.Second}
}

func TestFetchMatchesQuoteAcrossMarkup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<html><head><style>.x{}</style></head><body>
			<p>We recommend <b>SQLite</b> for local
			session state.</p><script>var secret = 1;</script></body></html>`))
	}))
	defer srv.Close()

	got := Fetch(context.Background(), srv.URL, []string{"SQLite for local session state"}, Options{
		HTTPClient: testClient(), AllowPrivate: true,
	})
	if got.Status != StatusVerified {
		t.Fatalf("status = %q detail=%q", got.Status, got.Detail)
	}
	if !got.MatchesQuote("SQLite for local session state") {
		t.Fatal("quote digest not recorded")
	}
	if got.SHA256 == "" {
		t.Fatal("missing page digest")
	}
	if strings.Contains(got.SHA256, "secret") {
		t.Fatal("page content leaked into the check")
	}
}

func TestFetchQuoteMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<p>something else entirely</p>"))
	}))
	defer srv.Close()

	got := Fetch(context.Background(), srv.URL, []string{"the quote is not here"}, Options{
		HTTPClient: testClient(), AllowPrivate: true,
	})
	if got.Status != StatusQuoteMissing {
		t.Fatalf("status = %q", got.Status)
	}
	if got.MatchesQuote("the quote is not here") {
		t.Fatal("missing quote reported as matched")
	}
}

func TestFetchBlocksPrivateAddressByDefault(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<p>secret internal dashboard</p>"))
	}))
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := Fetch(ctx, srv.URL, []string{"secret internal dashboard"}, Options{})
	if got.Status != StatusPrivateAddress {
		t.Fatalf("status = %q detail=%q", got.Status, got.Detail)
	}
}

func TestFetchRejectsNonHTTPSchemes(t *testing.T) {
	for _, u := range []string{"file:///etc/passwd", "ftp://example.com/x", "gopher://example.com"} {
		got := Fetch(context.Background(), u, []string{"anything here"}, Options{AllowPrivate: true})
		if got.Status != StatusBlockedScheme {
			t.Fatalf("%s: status = %q", u, got.Status)
		}
	}
}

func TestFetchEnforcesBodyLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("a", 4096)))
	}))
	defer srv.Close()

	got := Fetch(context.Background(), srv.URL, []string{"aaaa"}, Options{
		HTTPClient: testClient(), AllowPrivate: true, MaxBytes: 512,
	})
	if got.Status != StatusTooLarge {
		t.Fatalf("status = %q", got.Status)
	}
}

func TestFetchBlocksRedirectToPrivate(t *testing.T) {
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<p>internal only</p>"))
	}))
	defer internal.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, internal.URL, http.StatusFound)
	}))
	defer redirector.Close()

	// AllowPrivate is false, so the guarded dialer must refuse both hops.
	got := Fetch(context.Background(), redirector.URL, []string{"internal only"}, Options{})
	if got.Status != StatusPrivateAddress {
		t.Fatalf("status = %q detail=%q", got.Status, got.Detail)
	}
}

func TestFetchRedirectLimit(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, srv.URL+"/next", http.StatusFound)
	}))
	defer srv.Close()

	got := Fetch(context.Background(), srv.URL, []string{"nothing here"}, Options{
		HTTPClient: &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return context.DeadlineExceeded
				}
				return nil
			},
		},
		AllowPrivate: true,
	})
	if got.Status != StatusBlockedRedirect && got.Status != StatusTimeout {
		t.Fatalf("status = %q", got.Status)
	}
}

func TestFetchTracksTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		_, _ = w.Write([]byte("<p>slow page</p>"))
	}))
	defer srv.Close()

	got := Fetch(context.Background(), srv.URL, []string{"slow page"}, Options{
		HTTPClient: testClient(), AllowPrivate: true, Timeout: 50 * time.Millisecond,
	})
	if got.Status != StatusTimeout {
		t.Fatalf("status = %q", got.Status)
	}
}

func TestFetchHostAllowList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<p>allowed host</p>"))
	}))
	defer srv.Close()

	got := Fetch(context.Background(), srv.URL, []string{"allowed host"}, Options{
		HTTPClient: testClient(), AllowPrivate: true, AllowedHosts: []string{"example.com"},
	})
	if got.Status != StatusBlockedRedirect {
		t.Fatalf("status = %q", got.Status)
	}
}

func TestRunDeduplicatesURLs(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte("<p>the alpha paragraph and the beta paragraph</p>"))
	}))
	defer srv.Close()

	results, skipped := Run(context.Background(), []Item{
		{URL: srv.URL, Quote: "the alpha paragraph"},
		{URL: srv.URL, Quote: "the beta paragraph"},
		{URL: "", Quote: "ignored"},
	}, Options{HTTPClient: testClient(), AllowPrivate: true})
	if hits != 1 {
		t.Fatalf("fetched %d times, want 1", hits)
	}
	if len(skipped) != 0 {
		t.Fatalf("skipped = %v", skipped)
	}
	check, ok := results[srv.URL]
	if !ok || check.Status != StatusVerified {
		t.Fatalf("result = %+v", check)
	}
	if !check.MatchesQuote("the alpha paragraph") || !check.MatchesQuote("the beta paragraph") {
		t.Fatalf("both quotes should match: %+v", check.MatchedQuotes)
	}
}

func TestRunRespectsMaxURLs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<p>page</p>"))
	}))
	defer srv.Close()

	results, skipped := Run(context.Background(), []Item{
		{URL: srv.URL + "/a", Quote: "page"},
		{URL: srv.URL + "/b", Quote: "page"},
		{URL: srv.URL + "/c", Quote: "page"},
	}, Options{HTTPClient: testClient(), AllowPrivate: true, MaxURLs: 2})
	if len(results) != 2 || len(skipped) != 1 {
		t.Fatalf("results=%d skipped=%v", len(results), skipped)
	}
}

func TestIsBlockedIP(t *testing.T) {
	cases := map[string]bool{
		"127.0.0.1":         true,
		"10.1.2.3":          true,
		"192.168.1.1":       true,
		"172.16.0.1":        true,
		"169.254.169.254":   true,
		"100.64.0.1":        true,
		"0.0.0.0":           true,
		"::1":               true,
		"fd00::1":           true,
		"fe80::1":           true,
		"::ffff:127.0.0.1":  true,
		"8.8.8.8":           false,
		"1.1.1.1":           false,
		"2606:4700:4700::1": false,
	}
	for raw, want := range cases {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("bad test IP %q", raw)
		}
		if got := isBlockedIP(ip); got != want {
			t.Fatalf("%s: blocked=%v want %v", raw, got, want)
		}
	}
}

func TestNormalizeTextStripsScriptsAndEntities(t *testing.T) {
	raw := `<div>Hello&nbsp;<b>world</b><script>alert(1)</script><style>p{}</style>&mdash;ok</div>`
	got := NormalizeText(raw)
	if strings.Contains(got, "alert") || strings.Contains(got, "p{}") {
		t.Fatalf("script/style leaked: %q", got)
	}
	for _, want := range []string{"Hello", "world", "—ok"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in %q", want, got)
		}
	}
}

func TestHostAllowed(t *testing.T) {
	if !hostAllowed("docs.example.com", []string{"example.com"}) {
		t.Fatal("subdomain should match")
	}
	if hostAllowed("example.com.evil.test", []string{"example.com"}) {
		t.Fatal("suffix trick should not match")
	}
	if !hostAllowed("Example.COM.", []string{"example.com"}) {
		t.Fatal("case/trailing dot should match")
	}
}

func TestIsBlockedIPReservedRanges(t *testing.T) {
	// Ranges the stdlib helpers miss but that cannot host public evidence, and
	// a few of which can be routed to an internal address.
	blocked := []string{
		"198.18.0.1", "198.19.255.254", // RFC 2544 benchmarking
		"192.0.2.1", "198.51.100.7", "203.0.113.9", // documentation
		"192.88.99.1", // 6to4 relay anycast
		"240.0.0.1",   // reserved
		"255.255.255.255",
		"64:ff9b::7f00:1", // NAT64 mapping of 127.0.0.1
		"2001::1",         // Teredo
		"fec0::1",         // deprecated site-local
		"2001:db8::1",     // documentation
		"100::1",          // discard-only
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("bad test IP %q", raw)
		}
		if !isBlockedIP(ip) {
			t.Fatalf("%s should be blocked", raw)
		}
	}
	for _, raw := range []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "2606:4700:4700::1111"} {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("bad test IP %q", raw)
		}
		if isBlockedIP(ip) {
			t.Fatalf("%s should be allowed", raw)
		}
	}
}

func TestFetchRefusesReservedRangeLiteral(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	got := Fetch(ctx, "http://192.0.2.1/", []string{"anything"}, Options{})
	if got.Status != StatusPrivateAddress {
		t.Fatalf("status = %q detail=%q", got.Status, got.Detail)
	}
}

func TestHostNameCannotSpoofErrorClass(t *testing.T) {
	// A crafted host name used to be classified as a blocked redirect because
	// the classifier matched on message text.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	got := Fetch(ctx, "https://redirect.invalid.example/", []string{"anything here"}, Options{})
	if got.Status == StatusBlockedRedirect {
		t.Fatalf("host name spoofed the redirect class: %+v", got)
	}
}

func TestNormalizeTextCannotInjectThroughComments(t *testing.T) {
	// A remote page must not be able to prove a quote it never wrote.
	raw := `<p>Hello</p><!-- <script></script> ACME ONLY SUPPORTS POSTGRES --><p>bye</p>`
	got := NormalizeText(raw)
	if strings.Contains(got, "ACME ONLY SUPPORTS POSTGRES") {
		t.Fatalf("comment text leaked into the body: %q", got)
	}
	if !strings.Contains(got, "Hello") || !strings.Contains(got, "bye") {
		t.Fatalf("real text lost: %q", got)
	}
}

func TestNormalizeTextHandlesScriptAndStyle(t *testing.T) {
	raw := `<style>p{color:red}</style><script>var x="<script>";</script><p>real evidence</p>`
	got := NormalizeText(raw)
	if strings.Contains(got, "color") || strings.Contains(got, "var x") {
		t.Fatalf("script/style leaked: %q", got)
	}
	if !strings.Contains(got, "real evidence") {
		t.Fatalf("body text lost after script: %q", got)
	}
}

func TestNormalizeTextKeepsLiteralAngleBrackets(t *testing.T) {
	got := NormalizeText(`<p>5 < 10 and x > 3</p>`)
	if !strings.Contains(got, "5 < 10") || !strings.Contains(got, "x > 3") {
		t.Fatalf("literal angle brackets lost: %q", got)
	}
}

func TestNormalizeTextDecodesNumericEntities(t *testing.T) {
	got := NormalizeText(`<p>cost&nbsp;&#8212;&#x27;cheap&#39;</p>`)
	if !strings.Contains(got, "—") || !strings.Contains(got, "'") {
		t.Fatalf("numeric entities not decoded: %q", got)
	}
}

func TestQuoteOnPageRejectsSubstringMatches(t *testing.T) {
	page := "Our latest benchmark results are in, and the contest was close."
	lower := strings.ToLower(page)
	// Each of these is a real substring of the page but none is a phrase on it.
	for _, q := range []string{"test", "bench", "lates", "est benchmark", "contest was"} {
		if quoteOnPage(page, lower, q) {
			t.Fatalf("%q should not match inside a longer word", q)
		}
	}
}

func TestQuoteOnPageAcceptsRealPhrases(t *testing.T) {
	page := "Our latest benchmark results are in, and the contest was close."
	lower := strings.ToLower(page)
	for _, q := range []string{
		"Our latest benchmark results",
		"the contest was close",
		"latest benchmark",
	} {
		if !quoteOnPage(page, lower, q) {
			t.Fatalf("%q should match", q)
		}
	}
}

func TestQuoteOnPageRejectsShortQuotes(t *testing.T) {
	page := "we agreed to ship it on friday"
	lower := strings.ToLower(page)
	// Below the rune floor: too little evidence to call "verified".
	if quoteOnPage(page, lower, "ship it") {
		t.Fatal("a quote under the rune floor should not verify")
	}
}

func TestQuoteOnPageMatchesChineseWithoutSpaces(t *testing.T) {
	page := "分类器只做建议不做自动消耗，这一点已经确认。"
	lower := strings.ToLower(page)
	if !quoteOnPage(page, lower, "分类器只做建议不做自动消耗") {
		t.Fatal("CJK text has no word separators and must still match")
	}
	// A CJK fragment inside a longer run is legitimate (no spaces exist), but a
	// fragment that is not present must not match.
	if quoteOnPage(page, lower, "分类器会做自动消耗") {
		t.Fatal("absent CJK phrase matched")
	}
}

func TestQuoteOnPageFoldsCurlyQuotes(t *testing.T) {
	page := "it is called the “quiet mode” flag"
	lower := strings.ToLower(page)
	if !quoteOnPage(page, lower, `it is called the "quiet mode" flag`) {
		t.Fatal("straight quotes should match curly quotes on the page")
	}
}

func TestRunHonoursTotalTimeout(t *testing.T) {
	// Two slow pages plus a total budget shorter than either request: the loop
	// must stop and report the rest as skipped, not run for 2x the per-request
	// timeout.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		_, _ = w.Write([]byte("<p>the slow page body text</p>"))
	}))
	defer srv.Close()

	start := time.Now()
	results, skipped := Run(context.Background(), []Item{
		{URL: srv.URL + "/one", Quote: "the slow page body text"},
		{URL: srv.URL + "/two", Quote: "the slow page body text"},
		{URL: srv.URL + "/three", Quote: "the slow page body text"},
	}, Options{
		HTTPClient: testClient(), AllowPrivate: true,
		Timeout: 5 * time.Second, TotalTimeout: 500 * time.Millisecond,
	})
	elapsed := time.Since(start)
	if elapsed > 3*time.Second {
		t.Fatalf("Run ignored TotalTimeout: took %v", elapsed)
	}
	if len(results)+len(skipped) != 3 {
		t.Fatalf("results=%d skipped=%d, want 3 accounted for", len(results), len(skipped))
	}
	if len(skipped) == 0 {
		t.Fatal("budget should have skipped at least one URL")
	}
}

func TestQuoteFloorIsScriptAware(t *testing.T) {
	// A 10-rune Chinese phrase is specific enough to verify; the same length in
	// ASCII is not, because ASCII words need boundaries to be meaningful.
	cjkPage := "评审结论是不做自动消耗，只保留建议。"
	cjkLower := strings.ToLower(cjkPage)
	if !quoteOnPage(cjkPage, cjkLower, "不做自动消耗，只保留建议") {
		t.Fatal("a specific Chinese phrase should clear the CJK floor")
	}
	// Below the CJK floor (7 runes) stays rejected.
	if quoteOnPage(cjkPage, cjkLower, "不做自动消耗") {
		t.Fatal("a 6-rune Chinese phrase is too short to verify")
	}

	asciiPage := "the quick brown fox jumps over the lazy dog"
	asciiLower := strings.ToLower(asciiPage)
	// 11 runes: under the ASCII floor even though it is a real phrase.
	if quoteOnPage(asciiPage, asciiLower, "lazy dog") {
		t.Fatal("11-rune ASCII quote should still be under the floor")
	}
	if !quoteOnPage(asciiPage, asciiLower, "jumps over the lazy dog") {
		t.Fatal("a long ASCII phrase should verify")
	}
}

func TestHasCJK(t *testing.T) {
	for _, s := range []string{"中文", "混合 english", "汉字，标点"} {
		if !hasCJK(s) {
			t.Fatalf("%q should be detected as CJK", s)
		}
	}
	// Punctuation alone is not Han text, so it must not lower the floor.
	for _, s := range []string{"plain ascii", "Ünïcode", "123 456", "。，！"} {
		if hasCJK(s) {
			t.Fatalf("%q should not be detected as CJK", s)
		}
	}
}
