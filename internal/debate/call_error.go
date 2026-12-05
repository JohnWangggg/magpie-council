package debate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"time"

	"magpie-council/internal/magpie"
)

var (
	reBearerToken = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/=-]+`)
	reURLToken    = regexp.MustCompile(`(?i)([?&](?:token|api[_-]?key|access_token|key)=)[^&\s"']+`)
	reURLCreds    = regexp.MustCompile(`(://[^/\s:@]+:)[^@\s/]+@`)
)

// redactSecrets removes credential material that upstream providers sometimes echo in error bodies.
func redactSecrets(s string) string {
	s = reBearerToken.ReplaceAllString(s, "Bearer [REDACTED]")
	s = reURLToken.ReplaceAllString(s, "${1}[REDACTED]")
	s = reURLCreds.ReplaceAllString(s, "${1}[REDACTED]@")
	return s
}

// formatCallError keeps the raw provider error (redacted) and appends an actionable hint.
// The hint is intentionally short so it survives truncation in persisted statements.
func formatCallError(err error, timeout time.Duration) string {
	if err == nil {
		return ""
	}
	raw := redactSecrets(err.Error())
	hint := callErrorHint(err, timeout)
	if hint == "" {
		return raw
	}
	return raw + " — " + hint
}

func callErrorHint(err error, timeout time.Duration) string {
	var apiErr *magpie.APIError
	if errors.As(err, &apiErr) {
		switch {
		case apiErr.StatusCode == 429:
			return "rate limited: wait ~60s, reduce seats/concurrency, or switch provider"
		case apiErr.StatusCode == 401 || apiErr.StatusCode == 403:
			return "auth denied: check the Magpie provider credentials/API key"
		case apiErr.StatusCode == 404:
			return "model unavailable: refresh models or pick another model"
		case apiErr.StatusCode >= 500:
			return "gateway/provider error: retry later or enable model failover"
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if timeout > 0 {
			return fmt.Sprintf("timed out after %s: raise --fast-timeout/--deep-timeout or use a faster model", timeout.Round(time.Second))
		}
		return "timed out: raise the call timeout or use a faster model"
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "network timeout: check the Magpie gateway and upstream network"
	}
	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "connection refused") || strings.Contains(msg, "no such host") || strings.Contains(msg, "dial tcp") {
		return "gateway unreachable: verify Magpie is running and --base-url is correct"
	}
	return ""
}
