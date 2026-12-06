package webui

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Scoped link tokens exist because a page the operator shares (a receipt, a
// report) must not carry the full API token in its URL. A scoped token is bound
// to one action and one session and expires, so copying the link cannot be
// replayed to start debates or read another session.
const (
	scopedTokenVersion = "v1"
	scopedTokenTTL     = 30 * time.Minute
)

// issueScopedToken signs "<scope>\n<id>\n<exp>" with the UI secret.
func issueScopedToken(secret []byte, scope, id string, exp time.Time) string {
	payload := scopedPayload(scope, id, exp)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(payload))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return fmt.Sprintf("%s.%d.%s", scopedTokenVersion, exp.Unix(), sig)
}

func scopedPayload(scope, id string, exp time.Time) string {
	return fmt.Sprintf("%s\n%s\n%d", scope, id, exp.Unix())
}

// verifyScopedToken reports whether token is a valid, unexpired grant for this
// exact scope and session.
func verifyScopedToken(secret []byte, scope, id, token string, now time.Time) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] != scopedTokenVersion {
		return false
	}
	expUnix, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return false
	}
	exp := time.Unix(expUnix, 0)
	if !now.Before(exp) {
		return false // expired
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(scopedPayload(scope, id, exp)))
	return hmac.Equal(sig, mac.Sum(nil))
}

// scopedLinkPath builds the relative URL the dashboard uses for a page that may
// be opened or forwarded. Relative keeps it working under a proxied prefix.
func scopedLinkPath(path, token string) string {
	return fmt.Sprintf("%s?st=%s", strings.TrimPrefix(path, "/"), token)
}

// sessionIDFromPath extracts <id> from /api/sessions/<id>/<action>.
func sessionIDFromPath(path string) (string, error) {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) < 4 || parts[0] != "api" || parts[1] != "sessions" {
		return "", errors.New("not a session path")
	}
	return parts[2], nil
}
