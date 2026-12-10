package chatdebug_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
)

func TestRedactHeaders(t *testing.T) {
	t.Parallel()

	require.Nil(t, chatdebug.RedactHeaders(nil))
	require.Empty(t, chatdebug.RedactHeaders(http.Header{}))

	orig := http.Header{
		"Authorization":                          {"Bearer secret-token"},
		"authorization":                          {"lower"},
		"AUTHORIZATION":                          {"upper"},
		"Accept":                                 {"application/json", "text/plain"},
		"X-Auth-Token":                           {"abc"},
		"X-Custom-Secret":                        {"def"},
		"X-Bearer":                               {"ghi"},
		"X-Custom-Api-Key":                       {"k1"},
		"X-Custom-Session-Token":                 {"s1"},
		"X-Goog-Api-Key":                         {"k2"},
		"X-Api_Key":                              {"k3"},
		"Token":                                  {"t1"},
		"X-Token":                                {"t2"},
		"X-Trace-ID":                             {"trace"},
		"Anthropic-Ratelimit-Tokens-Limit":       {"1000000"},
		"Anthropic-Ratelimit-Tokens-Remaining":   {"999000"},
		"Anthropic-Ratelimit-Tokens-Reset":       {"2026-03-31T08:55:26Z"},
		"Anthropic-Ratelimit-Input-Tokens-Limit": {"200000"},
		"Anthropic-Ratelimit-Input-Tokens-Remaining":  {"199000"},
		"Anthropic-Ratelimit-Input-Tokens-Reset":      {"2026-03-31T08:55:26Z"},
		"Anthropic-Ratelimit-Output-Tokens-Limit":     {"80000"},
		"Anthropic-Ratelimit-Output-Tokens-Remaining": {"79500"},
		"Anthropic-Ratelimit-Output-Tokens-Reset":     {"2026-03-31T08:55:26Z"},
		"Anthropic-Priority-Input-Tokens-Limit":       {"10000"},
		"Anthropic-Priority-Input-Tokens-Remaining":   {"9618"},
		"Anthropic-Priority-Input-Tokens-Reset":       {"2026-03-31T08:55:26Z"},
		"Anthropic-Priority-Output-Tokens-Limit":      {"10000"},
		"Anthropic-Priority-Output-Tokens-Remaining":  {"6000"},
		"Anthropic-Priority-Output-Tokens-Reset":      {"2026-03-31T08:55:26Z"},
		"Anthropic-Fast-Input-Tokens-Limit":           {"50000"},
		"Anthropic-Fast-Input-Tokens-Remaining":       {"49000"},
		"Anthropic-Fast-Input-Tokens-Reset":           {"2026-03-31T08:55:26Z"},
		"Anthropic-Fast-Output-Tokens-Limit":          {"25000"},
		"Anthropic-Fast-Output-Tokens-Remaining":      {"24000"},
		"Anthropic-Fast-Output-Tokens-Reset":          {"2026-03-31T08:55:26Z"},
		"X-RateLimit-Limit-Tokens":                    {"120000"},
		"X-RateLimit-Remaining-Tokens":                {"119500"},
		"X-RateLimit-Reset-Tokens":                    {"12ms"},
	}
	got := chatdebug.RedactHeaders(orig)

	for _, k := range []string{"Authorization", "authorization", "AUTHORIZATION", "X-Auth-Token", "X-Custom-Secret", "X-Bearer", "X-Custom-Api-Key", "X-Custom-Session-Token", "X-Goog-Api-Key", "X-Api_Key", "Token", "X-Token"} {
		require.Equal(t, chatdebug.RedactedValue, got[k], k)
	}
	require.Equal(t, "application/json, text/plain", got["Accept"])
	require.Equal(t, "trace", got["X-Trace-ID"])
	for _, k := range []string{
		"Anthropic-Ratelimit-Tokens-Limit", "Anthropic-Ratelimit-Tokens-Remaining", "Anthropic-Ratelimit-Tokens-Reset",
		"Anthropic-Ratelimit-Input-Tokens-Limit", "Anthropic-Ratelimit-Input-Tokens-Remaining", "Anthropic-Ratelimit-Input-Tokens-Reset",
		"Anthropic-Ratelimit-Output-Tokens-Limit", "Anthropic-Ratelimit-Output-Tokens-Remaining", "Anthropic-Ratelimit-Output-Tokens-Reset",
		"Anthropic-Priority-Input-Tokens-Limit", "Anthropic-Priority-Input-Tokens-Remaining", "Anthropic-Priority-Input-Tokens-Reset",
		"Anthropic-Priority-Output-Tokens-Limit", "Anthropic-Priority-Output-Tokens-Remaining", "Anthropic-Priority-Output-Tokens-Reset",
		"Anthropic-Fast-Input-Tokens-Limit", "Anthropic-Fast-Input-Tokens-Remaining", "Anthropic-Fast-Input-Tokens-Reset",
		"Anthropic-Fast-Output-Tokens-Limit", "Anthropic-Fast-Output-Tokens-Remaining", "Anthropic-Fast-Output-Tokens-Reset",
		"X-RateLimit-Limit-Tokens", "X-RateLimit-Remaining-Tokens", "X-RateLimit-Reset-Tokens",
	} {
		require.Equal(t, orig[k][0], got[k], k)
	}

	// Input header map is not mutated.
	got["X-Trace-ID"] = "changed"
	require.Equal(t, []string{"trace"}, orig["X-Trace-ID"])
}

func TestRedactJSONAndNDJSONSecrets(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ in, want string }{
		{`{"api_key":"a","token":"b","password":"c","safe":"ok"}`, `{"api_key":"[REDACTED]","token":"[REDACTED]","password":"[REDACTED]","safe":"ok"}`},
		{`{"security_token":"s","securityToken":"t","safe":"ok"}`, `{"security_token":"[REDACTED]","securityToken":"[REDACTED]","safe":"ok"}`},
		{`{"outer":{"nested_secret":"a","safe":1},"keep":true}`, `{"outer":{"nested_secret":"[REDACTED]","safe":1},"keep":true}`},
		{`[{"token":"a"},{"value":1,"credentials":{"access_key":"b"}}]`, `[{"token":"[REDACTED]"},{"value":1,"credentials":"[REDACTED]"}]`},
		{`{"API_KEY":"a","Token":"b","PASSWORD":"c"}`, `{"API_KEY":"[REDACTED]","Token":"[REDACTED]","PASSWORD":"[REDACTED]"}`},
		{`{"accessToken":"a","refreshToken":"b","authToken":"c","input_tokens":100,"output_tokens":50}`, `{"accessToken":"[REDACTED]","refreshToken":"[REDACTED]","authToken":"[REDACTED]","input_tokens":100,"output_tokens":50}`},
	} {
		require.JSONEq(t, tc.want, string(chatdebug.RedactJSONSecrets([]byte(tc.in))))
	}

	// Unchanged cases (empty, safe, LLM usage fields).
	for _, raw := range [][]byte{
		{},
		[]byte(`{"safe":"ok","nested":{"value":1}}`),
		[]byte(`{"input_tokens":100,"output_tokens":50,"prompt_tokens":80,"completion_tokens":20,"reasoning_tokens":10,"cache_creation_input_tokens":5,"cache_read_input_tokens":3,"total_tokens":150,"max_tokens":4096,"max_output_tokens":2048}`),
	} {
		require.Equal(t, raw, chatdebug.RedactJSONSecrets(raw))
	}

	// Diagnostics on invalid/concatenated JSON.
	require.Contains(t, string(chatdebug.RedactJSONSecrets([]byte(`{"token":"a"}{"safe":"ok"}`))), "extra JSON values")
	require.Contains(t, string(chatdebug.RedactJSONSecrets([]byte("not json"))), "not valid JSON")

	// NDJSON.
	require.Empty(t, chatdebug.RedactNDJSONSecrets(nil))
	require.Empty(t, chatdebug.RedactNDJSONSecrets([]byte{}))
	safeND := []byte("{\"safe\":\"ok\"}\n{\"data\":\"value\"}\n")
	require.Equal(t, string(safeND), string(chatdebug.RedactNDJSONSecrets(safeND)))
	require.JSONEq(t, `{"api_key":"[REDACTED]","value":"ok"}`, string(chatdebug.RedactNDJSONSecrets([]byte(`{"api_key":"s","value":"ok"}`))))

	mixed := strings.Split(string(chatdebug.RedactNDJSONSecrets([]byte("{\"safe\":\"ok\"}\nnot-json\n{\"token\":\"secret\"}\n"))), "\n")
	require.JSONEq(t, `{"safe":"ok"}`, mixed[0])
	require.Contains(t, mixed[1], "not valid JSON")
	require.JSONEq(t, `{"token":"[REDACTED]"}`, mixed[2])
}
