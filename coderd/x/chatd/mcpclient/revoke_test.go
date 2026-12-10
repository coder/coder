package mcpclient_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
)

type revokeReq struct {
	form               map[string][]string
	basicUser, basicPw string
	basicSet           bool
}

func TestRevokeOAuth2Token(t *testing.T) {
	t.Parallel()

	capture := func(ch chan<- revokeReq) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			require.NoError(t, r.ParseForm())
			u, p, ok := r.BasicAuth()
			ch <- revokeReq{r.PostForm, u, p, ok}
			w.WriteHeader(http.StatusOK)
		}
	}

	// No revocation URL & invalid non-HTTPS/hostless URLs.
	rev, err := mcpclient.RevokeOAuth2Token(context.Background(), nil, database.MCPServerConfig{OAuth2ClientID: "cid"}, database.MCPServerUserToken{AccessToken: "at", RefreshToken: "rt"})
	require.NoError(t, err)
	require.False(t, rev)
	for u, wantErr := range map[string]string{
		"http://revoke.example.com/revoke": "must use https",
		"ftp://localhost/revoke":           "must use https",
		"https:/revoke":                    "has no host",
		"https:///revoke":                  "has no host",
	} {
		rev, err := mcpclient.RevokeOAuth2Token(context.Background(), nil, database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2RevocationURL: u}, database.MCPServerUserToken{AccessToken: "at", RefreshToken: "rt"})
		require.ErrorContains(t, err, wantErr, u)
		require.False(t, rev)
	}

	// Revokes refresh token (public client), access token fallback with Basic auth, and same-origin redirect.
	t.Run("SuccessFormsAndAuth", func(t *testing.T) {
		t.Parallel()
		got := make(chan revokeReq, 3)
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/redirect" {
				http.Redirect(w, r, srv.URL+"/revoke", http.StatusTemporaryRedirect)
				return
			}
			capture(got)(w, r)
		}))
		defer srv.Close()

		// Public client revoking refresh_token.
		rev, err := mcpclient.RevokeOAuth2Token(context.Background(), testMCPHTTPClient(srv.Client()), database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2RevocationURL: srv.URL}, database.MCPServerUserToken{AccessToken: "at", RefreshToken: "rt"})
		require.NoError(t, err)
		require.True(t, rev)
		c := <-got
		require.Equal(t, []string{"rt"}, c.form["token"])
		require.Equal(t, []string{"refresh_token"}, c.form["token_type_hint"])
		require.Equal(t, []string{"cid"}, c.form["client_id"])
		require.False(t, c.basicSet)

		// Confidential client revoking access_token via Basic auth (no body client_id/secret).
		rev, err = mcpclient.RevokeOAuth2Token(context.Background(), testMCPHTTPClient(srv.Client()), database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2ClientSecret: "secret", OAuth2RevocationURL: srv.URL}, database.MCPServerUserToken{AccessToken: "at"})
		require.NoError(t, err)
		require.True(t, rev)
		c = <-got
		require.Equal(t, []string{"at"}, c.form["token"])
		require.Equal(t, []string{"access_token"}, c.form["token_type_hint"])
		require.True(t, c.basicSet)
		require.Equal(t, "cid", c.basicUser)
		require.Equal(t, "secret", c.basicPw)
		require.NotContains(t, c.form, "client_id")
		require.NotContains(t, c.form, "client_secret")

		// Same-origin redirect followed.
		rev, err = mcpclient.RevokeOAuth2Token(context.Background(), testMCPHTTPClient(srv.Client()), database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2RevocationURL: srv.URL + "/redirect"}, database.MCPServerUserToken{AccessToken: "at", RefreshToken: "rt"})
		require.NoError(t, err)
		require.True(t, rev)
		require.Equal(t, []string{"rt"}, (<-got).form["token"])

		// No token material -> no call.
		rev, err = mcpclient.RevokeOAuth2Token(context.Background(), testMCPHTTPClient(srv.Client()), database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2RevocationURL: srv.URL}, database.MCPServerUserToken{})
		require.NoError(t, err)
		require.False(t, rev)
	})

	// Status codes, fallback on unsupported_token_type, error sanitization, and redirect rejection.
	t.Run("StatusesFallbackAndRedirects", func(t *testing.T) {
		t.Parallel()
		var targetHits atomic.Int64
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { targetHits.Add(1); w.WriteHeader(http.StatusOK) }))
		defer target.Close()

		var unauthCalls atomic.Int64
		gotFallback := make(chan revokeReq, 2)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/204":
				w.WriteHeader(http.StatusNoContent)
			case "/202":
				w.WriteHeader(http.StatusAccepted)
			case "/fallback-ok":
				require.NoError(t, r.ParseForm())
				gotFallback <- revokeReq{form: r.PostForm}
				if r.PostForm.Get("token_type_hint") == "refresh_token" {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"unsupported_token_type"}`))
					return
				}
				w.WriteHeader(http.StatusOK)
			case "/fallback-fail":
				require.NoError(t, r.ParseForm())
				if r.PostForm.Get("token_type_hint") == "refresh_token" {
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"unsupported_token_type"}`))
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			case "/401":
				unauthCalls.Add(1)
				w.WriteHeader(http.StatusUnauthorized)
			case "/500":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte("SECRET-ECHO " + strings.Repeat("x", 2048)))
			case "/redir-plain":
				http.Redirect(w, r, "http://revoke.example.com/revoke", http.StatusTemporaryRedirect)
			case "/redir-302":
				http.Redirect(w, r, target.URL, http.StatusFound)
			case "/redir-host":
				http.Redirect(w, r, "https://attacker.example.com/collect?token=reflected-token", http.StatusTemporaryRedirect)
			case "/redir-loopback":
				http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
			}
		}))
		defer srv.Close()

		call := func(path string, tok database.MCPServerUserToken) (bool, error) {
			return mcpclient.RevokeOAuth2Token(context.Background(), testMCPHTTPClient(srv.Client()), database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2RevocationURL: srv.URL + path}, tok)
		}
		rt := database.MCPServerUserToken{AccessToken: "at", RefreshToken: "rt"}

		rev, err := call("/204", database.MCPServerUserToken{AccessToken: "at"})
		require.NoError(t, err)
		require.True(t, rev)

		rev, err = call("/202", database.MCPServerUserToken{AccessToken: "at"})
		require.ErrorContains(t, err, "HTTP 202")
		require.False(t, rev)

		rev, err = call("/fallback-ok", rt)
		require.NoError(t, err)
		require.True(t, rev)
		require.Equal(t, []string{"refresh_token"}, (<-gotFallback).form["token_type_hint"])
		require.Equal(t, []string{"access_token"}, (<-gotFallback).form["token_type_hint"])

		rev, err = call("/fallback-fail", rt)
		require.ErrorContains(t, err, "HTTP 400 for the refresh token")
		require.ErrorContains(t, err, "HTTP 503 for the access token")
		require.False(t, rev)

		rev, err = call("/401", rt)
		require.ErrorContains(t, err, "HTTP 401")
		require.EqualValues(t, 1, unauthCalls.Load())
		require.False(t, rev)

		rev, err = call("/500", rt)
		require.ErrorContains(t, err, "HTTP 500")
		require.NotContains(t, err.Error(), "SECRET-ECHO")
		require.False(t, rev)

		for path, want := range map[string]string{
			"/redir-plain": "must stay on origin",
			"/redir-302":   "changed method",
			"/redir-host":  "must stay on origin",
		} {
			rev, err = call(path, rt)
			require.ErrorContains(t, err, want, path)
			require.False(t, rev)
		}
		_, err = call("/redir-host", rt)
		require.NotContains(t, err.Error(), "reflected-token")

		rev, err = call("/redir-loopback", rt)
		require.Error(t, err)
		require.False(t, rev)
		require.Zero(t, targetHits.Load())
	})
}
