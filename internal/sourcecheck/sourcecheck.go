// Package sourcecheck optionally fetches URL evidence so a verdict can claim a
// citation was actually checked. It is opt-in, bounded, and refuses private
// address space by default: audit and verify never touch the network otherwise.
package sourcecheck

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"
	"unicode"
)

// SourceCheck records the result of fetching one URL citation.
type SourceCheck struct {
	URL string `json:"url"`
	// Status is one of: verified, quote_missing, private_address, error,
	// blocked_scheme, blocked_redirect, too_large, timeout.
	Status string `json:"status"`
	// Detail is a short human-readable reason; never includes page content.
	Detail string `json:"detail,omitempty"`
	// SHA256 is the digest of the normalized page text, for reproducibility.
	SHA256 string `json:"sha256,omitempty"`
	// MatchedQuotes lists the digests of evidence quotes found on the page.
	MatchedQuotes []string  `json:"matched_quotes,omitempty"`
	FetchedAt     time.Time `json:"fetched_at"`
	// Cached reports that this result came from the session's cache file.
	Cached bool `json:"cached,omitempty"`
}

// MatchesQuote reports whether this fetch confirmed the given quote.
func (c SourceCheck) MatchesQuote(quote string) bool {
	want := QuoteDigest(quote)
	for _, got := range c.MatchedQuotes {
		if got == want {
			return true
		}
	}
	return false
}

// QuoteDigest is a stable key for a quote, so the cache never stores page text.
func QuoteDigest(quote string) string {
	sum := sha256.Sum256([]byte(collapseSpace(strings.ToLower(quote))))
	return hex.EncodeToString(sum[:8])
}

// CacheVersion is the on-disk schema version for source-check.json.
const CacheVersion = "source-check/v1"

// Cache is the on-disk form stored next to a session.
type Cache struct {
	Version string        `json:"version"`
	Checks  []SourceCheck `json:"checks"`
}

// Options bounds one fetch. Zero values take safe defaults.
type Options struct {
	AllowPrivate bool          // permit loopback/private/link-local addresses
	MaxBytes     int64         // response body cap (default 2 MiB)
	Timeout      time.Duration // per-request timeout (default 10s)
	// TotalTimeout bounds the whole Run, not one request. Without it a caller
	// passing MaxURLs=N could block for N * Timeout, which is how an MCP tool
	// call ends up waiting minutes.
	TotalTimeout time.Duration
	MaxRedirects int // default 3
	MaxURLs      int // default 20 URLs per run
	UserAgent    string
	AllowedHosts []string // when set, only these hosts are fetched
	HTTPClient   *http.Client
}

// Sentinel errors let the caller classify failures without matching on message
// text, which a remote page or a crafted host name could otherwise spoof.
var (
	ErrPrivateAddress = errors.New("private address")
	ErrRedirect       = errors.New("redirect refused")
)

const (
	StatusVerified        = "verified"
	StatusQuoteMissing    = "quote_missing"
	StatusPrivateAddress  = "private_address"
	StatusError           = "error"
	StatusBlockedScheme   = "blocked_scheme"
	StatusBlockedRedirect = "blocked_redirect"
	StatusTooLarge        = "too_large"
	StatusTimeout         = "timeout"
)

// Fetch retrieves one page and records which of the given quotes it contains.
// The page text is never returned or cached; only quote digests are kept.
func Fetch(ctx context.Context, rawURL string, quotes []string, opt Options) SourceCheck {
	now := time.Now().UTC()
	result := SourceCheck{URL: rawURL, FetchedAt: now}

	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		result.Status, result.Detail = StatusError, "invalid URL"
		return result
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https":
	default:
		result.Status, result.Detail = StatusBlockedScheme, "only http and https are fetched"
		return result
	}
	if parsed.Hostname() == "" {
		result.Status, result.Detail = StatusError, "URL has no host"
		return result
	}
	if len(opt.AllowedHosts) > 0 && !hostAllowed(parsed.Hostname(), opt.AllowedHosts) {
		result.Status, result.Detail = StatusBlockedRedirect, "host is not in the allow list"
		return result
	}

	maxBytes := opt.MaxBytes
	if maxBytes <= 0 {
		maxBytes = 2 << 20
	}
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	maxRedirects := opt.MaxRedirects
	if maxRedirects <= 0 {
		maxRedirects = 3
	}
	ua := strings.TrimSpace(opt.UserAgent)
	if ua == "" {
		ua = "magpie-council-sourcecheck/1 (+https://github.com/JohnWangggg/magpie-council)"
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// A caller-supplied client would bypass the dialer guard and the redirect
	// policy, so only accept one together with an explicit AllowPrivate opt-in.
	if opt.HTTPClient != nil && !opt.AllowPrivate {
		result.Status, result.Detail = StatusError, "custom HTTP client requires AllowPrivate"
		return result
	}
	client := opt.HTTPClient
	if client == nil {
		transport := &http.Transport{
			DialContext:         (&net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}).DialContext,
			Proxy:               nil,
			TLSHandshakeTimeout: timeout,
			DisableKeepAlives:   true,
		}
		if !opt.AllowPrivate {
			transport.DialContext = guardedDialer(timeout)
		}
		client = &http.Client{
			Transport: transport,
			Timeout:   timeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return fmt.Errorf("%w: stopped after %d redirects", ErrRedirect, maxRedirects)
				}
				if s := strings.ToLower(req.URL.Scheme); s != "http" && s != "https" {
					return fmt.Errorf("%w: unsupported scheme %q", ErrRedirect, s)
				}
				if len(opt.AllowedHosts) > 0 && !hostAllowed(req.URL.Hostname(), opt.AllowedHosts) {
					return fmt.Errorf("%w: host outside the allow list: %s", ErrRedirect, req.URL.Hostname())
				}
				return nil
			},
		}
	}

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		result.Status, result.Detail = StatusError, "build request failed"
		return result
	}
	req.Header.Set("User-Agent", ua)
	req.Header.Set("Accept", "text/html,application/xhtml+xml,text/plain;q=0.9,*/*;q=0.5")

	resp, err := client.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, context.DeadlineExceeded) || isTimeout(err):
			result.Status, result.Detail = StatusTimeout, "request timed out"
		case errors.Is(err, ErrPrivateAddress):
			result.Status, result.Detail = StatusPrivateAddress, "resolves to a private or loopback address"
		case errors.Is(err, ErrRedirect):
			result.Status, result.Detail = StatusBlockedRedirect, "redirect refused"
		default:
			result.Status, result.Detail = StatusError, "request failed"
		}
		return result
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		result.Status, result.Detail = StatusError, fmt.Sprintf("HTTP %d", resp.StatusCode)
		return result
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil {
		if isTimeout(err) {
			result.Status, result.Detail = StatusTimeout, "body read timed out"
			return result
		}
		result.Status, result.Detail = StatusError, "read body failed"
		return result
	}
	if int64(len(body)) > maxBytes {
		result.Status, result.Detail = StatusTooLarge, fmt.Sprintf("body exceeds %d bytes", maxBytes)
		return result
	}

	text := NormalizeText(string(body))
	sum := sha256.Sum256([]byte(text))
	result.SHA256 = hex.EncodeToString(sum[:])
	lowerText := strings.ToLower(text)
	for _, q := range quotes {
		if quoteOnPage(text, lowerText, q) {
			result.MatchedQuotes = append(result.MatchedQuotes, QuoteDigest(q))
		}
	}
	if len(result.MatchedQuotes) > 0 {
		result.Status = StatusVerified
		return result
	}
	result.Status = StatusQuoteMissing
	result.Detail = "quote not found on the page"
	return result
}

// Item is one URL citation to check.
type Item struct {
	URL   string
	Quote string
}

// Run fetches every unique URL once (up to MaxURLs), matching all quotes that
// cite it. It returns checks keyed by URL plus URLs skipped over the limit.
func Run(ctx context.Context, items []Item, opt Options) (map[string]SourceCheck, []string) {
	results := map[string]SourceCheck{}
	var skipped []string
	quotesByURL := map[string][]string{}
	var order []string
	for _, it := range items {
		u := strings.TrimSpace(it.URL)
		if u == "" {
			continue
		}
		if _, ok := quotesByURL[u]; !ok {
			order = append(order, u)
		}
		quotesByURL[u] = append(quotesByURL[u], it.Quote)
	}
	maxURLs := opt.MaxURLs
	if maxURLs <= 0 {
		maxURLs = 20
	}
	if opt.TotalTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opt.TotalTimeout)
		defer cancel()
	}
	for i, u := range order {
		if i >= maxURLs {
			skipped = append(skipped, u)
			continue
		}
		if err := ctx.Err(); err != nil {
			// Budget spent: report the rest as skipped rather than pretending
			// they were checked.
			skipped = append(skipped, u)
			continue
		}
		results[u] = Fetch(ctx, u, quotesByURL[u], opt)
	}
	return results, skipped
}

func hostAllowed(host string, allowed []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, a := range allowed {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if host == a || strings.HasSuffix(host, "."+a) {
			return true
		}
	}
	return false
}

// guardedDialer refuses to connect to private, loopback, link-local, and
// unspecified addresses after DNS resolution, which also covers DNS rebinding.
func guardedDialer(timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			if isBlockedIP(ip.IP) {
				lastErr = fmt.Errorf("%w %s for host %s", ErrPrivateAddress, ip.IP, host)
				continue
			}
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		if lastErr == nil {
			lastErr = fmt.Errorf("no usable address for host %s", host)
		}
		return nil, lastErr
	}
}

// blockedPrefixes covers reserved and special-purpose ranges that the stdlib
// helpers miss. None of them can host public evidence, and several (NAT64,
// Teredo, 6to4) can be used to reach an internal address from a public literal.
var blockedPrefixes = func() []netip.Prefix {
	cidrs := []string{
		"0.0.0.0/8",       // "this network"
		"10.0.0.0/8",      // RFC1918
		"100.64.0.0/10",   // CGNAT
		"127.0.0.0/8",     // loopback
		"169.254.0.0/16",  // link-local / cloud metadata
		"172.16.0.0/12",   // RFC1918
		"192.0.0.0/24",    // IETF protocol assignments
		"192.0.2.0/24",    // TEST-NET-1
		"192.88.99.0/24",  // 6to4 relay anycast
		"192.168.0.0/16",  // RFC1918
		"198.18.0.0/15",   // benchmarking
		"198.51.100.0/24", // TEST-NET-2
		"203.0.113.0/24",  // TEST-NET-3
		"224.0.0.0/4",     // multicast
		"240.0.0.0/4",     // reserved + broadcast
		"::/128",          // unspecified
		"::1/128",         // loopback
		"::ffff:0:0/96",   // IPv4-mapped
		"64:ff9b::/96",    // NAT64 (can map to private v4)
		"100::/64",        // discard-only
		"2001::/32",       // Teredo
		"2001:db8::/32",   // documentation
		"2002::/16",       // 6to4
		"fc00::/7",        // unique local
		"fe80::/10",       // link-local
		"fec0::/10",       // deprecated site-local
		"ff00::/8",        // multicast
	}
	prefixes := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		if p, err := netip.ParsePrefix(c); err == nil {
			prefixes = append(prefixes, p.Masked())
		}
	}
	return prefixes
}()

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	// Unmap ::ffff:127.0.0.1 so one table covers both families' v4 space.
	addr = addr.Unmap()
	for _, prefix := range blockedPrefixes {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// NormalizeText reduces HTML to the text a reader would see. It strips tags,
// comments, and the contents of script/style/head-ish elements, then decodes
// entities and collapses whitespace so a quote matches across line wrapping.
//
// A remote page must not be able to inject text into the result: a naive
// scanner that only counts "<script" occurrences lets "<!-- <script></script>
// FAKE QUOTE -->" leak FAKE QUOTE into the body. Comments and raw-text elements
// are therefore handled as explicit states, and a tag only ends at an unquoted
// ">".
func NormalizeText(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	lower := strings.ToLower(raw)
	// skip is the raw-text element whose content is dropped: script, style, or
	// inHead. Text inside those never reaches the output.
	skip := ""
	for i := 0; i < len(raw); {
		if raw[i] != '<' {
			if skip == "" {
				b.WriteByte(raw[i])
			}
			i++
			continue
		}
		rest := lower[i:]

		// Comments, declarations, and processing instructions are dropped whole.
		if strings.HasPrefix(rest, "<!--") {
			end := strings.Index(rest[4:], "-->")
			if end < 0 {
				break
			}
			i += 4 + end + 3
			continue
		}
		if strings.HasPrefix(rest, "<!") || strings.HasPrefix(rest, "<?") {
			end := strings.IndexByte(rest, '>')
			if end < 0 {
				break
			}
			i += end + 1
			continue
		}
		// A bare "<" that is not a tag start is literal text (e.g. "5 < 10").
		if !isTagStart(rest) {
			if skip == "" {
				b.WriteByte(raw[i])
			}
			i++
			continue
		}

		name, closing, next := scanTag(rest)
		if next < 0 {
			break
		}
		if skip != "" {
			// Only the matching close tag leaves the raw-text state.
			if closing && name == skip {
				skip = ""
			}
			i += next
			continue
		}
		switch {
		case closing:
			// Ignore stray close tags.
		case name == "script" || name == "style" || name == "template" || name == "noscript":
			skip = name
		case name == "head" || name == "title":
			// head metadata is never evidence; drop until </head>.
			if name == "head" {
				skip = "head"
			}
		}
		i += next
	}
	text := html.UnescapeString(b.String())
	return collapseSpace(text)
}

// isTagStart reports whether s begins with "<" followed by a tag name or a
// closing slash. "< 10" and "<3" are literal text, not tags.
func isTagStart(s string) bool {
	if len(s) < 2 || s[0] != '<' {
		return false
	}
	c := s[1]
	if c == '/' {
		return len(s) > 2 && isNameByte(s[2])
	}
	return isNameByte(c)
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// scanTag reads one tag starting at s[0] == '<' and returns its lowercased name,
// whether it was a close tag, and the index just past its ">". Attribute values
// are quoted, so a ">" inside an attribute does not end the tag.
func scanTag(s string) (name string, closing bool, next int) {
	i := 1
	if i < len(s) && s[i] == '/' {
		closing = true
		i++
	}
	start := i
	for i < len(s) && (isNameByte(s[i]) || s[i] == '-' || s[i] == ':') {
		i++
	}
	name = strings.ToLower(s[start:i])
	quote := byte(0)
	for i < len(s) {
		c := s[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '>':
			return name, closing, i + 1
		}
		i++
	}
	return name, closing, -1
}

func collapseSpace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastSpace := true
	for _, r := range s {
		if unicode.IsSpace(r) {
			if !lastSpace {
				b.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		b.WriteRune(r)
		lastSpace = false
	}
	return strings.TrimSpace(b.String())
}

// Quote length floors. A short quote matches too much by accident, and `verified`
// is the only evidence a URL citation has, so a false positive is worse than a
// false negative. CJK gets a lower floor because characters carry more meaning
// each: a 12-rune floor would reject ordinary Chinese citations like
// "分类器只做建议不做自动消耗" (12) but also "不做自动消耗" style phrases, while an
// 8-rune Chinese phrase is already specific.
const (
	minQuoteRunesASCII = 12
	minQuoteRunesCJK   = 8
)

// hasCJK reports whether the quote contains Han characters, which decides the
// length floor above.
func hasCJK(s string) bool {
	for _, r := range s {
		if r >= 0x4E00 && r <= 0x9FFF || r >= 0x3400 && r <= 0x4DBF || r >= 0xF900 && r <= 0xFAFF {
			return true
		}
	}
	return false
}

// normalizeQuotes folds the typographic quote and dash variants that renderers
// substitute, on both sides of the comparison. Applying it to the page too is what
// lets a straight-quoted citation match a curly-quoted page.
func normalizeQuotes(s string) string {
	return strings.NewReplacer(
		"\u2018", "'", "\u2019", "'", "\u201c", `"`, "\u201d", `"`,
		"\u2013", "-", "\u2014", "-",
	).Replace(s)
}

// quoteOnPage reports whether the quote appears in the page text as a whole
// phrase. A bare substring test would accept "test" inside "latest" and
// "bench" inside "benchmark", which would let a citation pass on a page that
// never says it.
func quoteOnPage(text, lowerText, quote string) bool {
	q := collapseSpace(strings.TrimSpace(quote))
	floor := minQuoteRunesASCII
	if hasCJK(q) {
		floor = minQuoteRunesCJK
	}
	if len([]rune(q)) < floor {
		return false
	}
	q = normalizeQuotes(q)
	if indexPhrase(normalizeQuotes(text), q) >= 0 {
		return true
	}
	return indexPhrase(normalizeQuotes(lowerText), strings.ToLower(q)) >= 0
}

// indexPhrase finds q in text, rejecting matches that sit inside a larger word.
// A match is a word boundary when the neighbouring byte is not a letter or digit,
// so "4 字" and CJK text (no word separators) still match normally while
// "test" no longer matches "latest".
func indexPhrase(text, q string) int {
	if q == "" {
		return -1
	}
	from := 0
	for {
		idx := strings.Index(text[from:], q)
		if idx < 0 {
			return -1
		}
		start := from + idx
		end := start + len(q)
		if isWordBoundary(text, start, end) {
			return start
		}
		from = start + 1
		if from >= len(text) {
			return -1
		}
	}
}

// isWordBoundary checks the bytes flanking a match. ASCII letters/digits count as
// word characters; CJK and punctuation do not, so Chinese quotes need no spaces.
func isWordBoundary(text string, start, end int) bool {
	if start > 0 && isWordByte(text[start-1]) && isWordByte(text[start]) {
		return false
	}
	if end < len(text) && isWordByte(text[end]) && isWordByte(text[end-1]) {
		return false
	}
	return true
}

func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func isTimeout(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout()
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout") ||
		strings.Contains(strings.ToLower(err.Error()), "deadline exceeded")
}
