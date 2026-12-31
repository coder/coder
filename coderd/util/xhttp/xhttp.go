// Package xhttp contains small helpers extending the standard net/http
// package for working with HTTP responses from external services.
package xhttp

import (
	"encoding/json"
	"io"
	"net/http"

	"golang.org/x/xerrors"
)

// MaxResponseBodyBytes bounds how much of an external HTTP response body
// Coder reads or decodes. External providers are deployment-configured, but
// a misbehaving, misconfigured, or compromised provider could otherwise
// cause unbounded memory growth.
const MaxResponseBodyBytes = 1 << 20 // 1 MiB

// ErrResponseBodyTooLarge is returned when an external HTTP response body
// exceeds MaxResponseBodyBytes.
var ErrResponseBodyTooLarge = xerrors.New("response body exceeds the maximum allowed size")

// ReadBody reads r to completion, returning ErrResponseBodyTooLarge if the
// body is larger than MaxResponseBodyBytes. The returned bytes are at most
// MaxResponseBodyBytes long.
func ReadBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, MaxResponseBodyBytes+1))
	if err != nil {
		return nil, xerrors.Errorf("read response body: %w", err)
	}
	if len(body) > MaxResponseBodyBytes {
		return nil, ErrResponseBodyTooLarge
	}
	return body, nil
}

// DecodeJSON decodes a single JSON value from r, returning
// ErrResponseBodyTooLarge if the body is larger than MaxResponseBodyBytes.
func DecodeJSON(r io.Reader, v any) error {
	body, err := ReadBody(r)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, v); err != nil {
		return xerrors.Errorf("decode JSON: %w", err)
	}
	return nil
}

// IsRateLimited reports whether resp is a rate-limited rejection:
// a 429, or a 403 with Retry-After present or a zeroed remaining count.
// The remaining count is read from X-RateLimit-Remaining (GitHub) or the
// unprefixed RateLimit-Remaining (GitLab, IETF draft).
//
// Reset headers are not a signal: providers attach them to non-throttled
// responses as well. GitHub can return 403 with positive remaining and no
// Retry-After; those require body inspection and are not detected.
func IsRateLimited(resp *http.Response) bool {
	if resp == nil {
		return false
	}
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("Retry-After") != "" ||
			resp.Header.Get("X-RateLimit-Remaining") == "0" ||
			resp.Header.Get("RateLimit-Remaining") == "0"
	default:
		return false
	}
}
