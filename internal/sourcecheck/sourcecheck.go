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
	"io"
	"net"
	"net/http"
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
	MaxRedirects int           // default 3
	MaxURLs      int           // default 20 URLs per run
	UserAgent    string
	AllowedHosts []string // when set, only these hosts are fetched
	HTTPClient   *http.Client
}

const (
	StatusVerified        = "verified"
	StatusQuoteMissing    = "quote_missing"
	StatusPrivateAddress  = "private_address"
	StatusError           = "error"
	StatusBlockedScheme   = "blocked_scheme"
	StatusBlockedRedirect = "blocked_redirect"
	StatusTooLarge        = "too_large"
	StatusTimeout         = "timeout"
	StatusTooMany         = "too_many_urls"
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
					return fmt.Errorf("stopped after %d redirects", maxRedirects)
				}
				if s := strings.ToLower(req.URL.Scheme); s != "http" && s != "https" {
					return fmt.Errorf("redirect to unsupported scheme %q", s)
				}
				if len(opt.AllowedHosts) > 0 && !hostAllowed(req.URL.Hostname(), opt.AllowedHosts) {
					return fmt.Errorf("redirect to host outside the allow list: %s", req.URL.Hostname())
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
		case strings.Contains(err.Error(), "private address"):
			result.Status, result.Detail = StatusPrivateAddress, "resolves to a private or loopback address"
		case strings.Contains(err.Error(), "redirect"):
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
		norm := collapseSpace(strings.TrimSpace(q))
		if len([]rune(norm)) < 4 {
			continue
		}
		if strings.Contains(text, norm) || strings.Contains(lowerText, strings.ToLower(norm)) {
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
	for i, u := range order {
		if i >= maxURLs {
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
				lastErr = fmt.Errorf("refusing private address %s for host %s", ip.IP, host)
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

func isBlockedIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() ||
		ip.IsInterfaceLocalMulticast() {
		return true
	}
	// IPv4-mapped IPv6 (::ffff:127.0.0.1) must not slip through.
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 { // 100.64.0.0/10 CGNAT
			return true
		}
		if v4[0] == 169 && v4[1] == 254 { // link-local
			return true
		}
		if v4[0] == 0 {
			return true
		}
	}
	if len(ip) == net.IPv6len && ip.To4() == nil {
		// Unique local fc00::/7 and 6to4/teredo ranges are not routable evidence.
		if ip[0] == 0xfc || ip[0] == 0xfd {
			return true
		}
		if ip[0] == 0x20 && ip[1] == 0x02 { // 2002::/16 6to4
			return true
		}
	}
	return false
}

// NormalizeText strips HTML tags, scripts, styles, and entities, then collapses
// whitespace so a quote can be matched across line wrapping and markup.
func NormalizeText(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	lower := strings.ToLower(raw)
	skipDepth := 0
	for i := 0; i < len(raw); {
		if raw[i] == '<' {
			rest := lower[i:]
			switch {
			case strings.HasPrefix(rest, "<script"):
				skipDepth++
			case strings.HasPrefix(rest, "</script"):
				if skipDepth > 0 {
					skipDepth--
				}
			case strings.HasPrefix(rest, "<style"):
				skipDepth++
			case strings.HasPrefix(rest, "</style"):
				if skipDepth > 0 {
					skipDepth--
				}
			}
			// Drop the tag itself.
			end := strings.IndexByte(raw[i:], '>')
			if end < 0 {
				break
			}
			i += end + 1
			continue
		}
		if skipDepth == 0 {
			b.WriteByte(raw[i])
		}
		i++
	}
	text := decodeEntities(b.String())
	return collapseSpace(text)
}

func decodeEntities(s string) string {
	replacer := strings.NewReplacer(
		"&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">",
		"&quot;", `"`, "&#39;", "'", "&apos;", "'", "&mdash;", "—",
		"&ndash;", "–", "&hellip;", "…", "&rsquo;", "’", "&lsquo;", "‘",
		"&ldquo;", "“", "&rdquo;", "”",
	)
	return replacer.Replace(s)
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

func quoteMatches(text, quote string) bool {
	q := collapseSpace(strings.TrimSpace(quote))
	if len([]rune(q)) < 4 {
		return false
	}
	return strings.Contains(text, q) || strings.Contains(strings.ToLower(text), strings.ToLower(q))
}

func isTimeout(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout()
	}
	return strings.Contains(strings.ToLower(err.Error()), "timeout") ||
		strings.Contains(strings.ToLower(err.Error()), "deadline exceeded")
}
