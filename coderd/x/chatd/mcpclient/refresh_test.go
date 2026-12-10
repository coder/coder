package mcpclient_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestRefreshOAuth2TokenAndErrors(t *testing.T) {
	t.Parallel()

	retrieveErr := func(code string, status int) error {
		b, err := json.Marshal(map[string]string{"error": code})
		require.NoError(t, err)
		return &oauth2.RetrieveError{Response: &http.Response{StatusCode: status}, Body: b, ErrorCode: code}
	}
	for _, tc := range []struct {
		err  error
		perm bool
	}{
		{retrieveErr("invalid_grant", http.StatusBadRequest), true},
		{retrieveErr("bad_refresh_token", http.StatusOK), true},
		{xerrors.Errorf("refresh: %w", retrieveErr("invalid_grant", http.StatusBadRequest)), true},
		{retrieveErr("invalid_client", http.StatusUnauthorized), false},
		{retrieveErr("unauthorized_client", http.StatusBadRequest), false},
		{retrieveErr("", http.StatusInternalServerError), false},
		{retrieveErr("", http.StatusTooManyRequests), false},
		{xerrors.New("connection refused"), false},
		{nil, false},
	} {
		require.Equal(t, tc.perm, mcpclient.IsPermanentRefreshError(tc.err))
	}
	require.Equal(t, "boom", mcpclient.RefreshFailureReason(xerrors.New("boom")))
	require.Len(t, mcpclient.RefreshFailureReason(xerrors.New(strings.Repeat("x", 1000))), 400)

	expiredTok := database.MCPServerUserToken{AccessToken: "expired", RefreshToken: "refresh", TokenType: "Bearer", Expiry: sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true}}

	// Invalid grant -> permanent error.
	igSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	t.Cleanup(igSrv.Close)
	_, err := mcpclient.RefreshOAuth2Token(context.Background(), testMCPHTTPClient(nil), database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2TokenURL: igSrv.URL}, expiredTok)
	require.Error(t, err)
	require.True(t, mcpclient.IsPermanentRefreshError(err))

	// Cross-origin redirect rejected.
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { targetHits.Add(1); w.WriteHeader(http.StatusOK) }))
	t.Cleanup(target.Close)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redir.Close)
	_, err = mcpclient.RefreshOAuth2Token(context.Background(), testMCPHTTPClient(redir.Client()), database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2ClientSecret: "sec", OAuth2TokenURL: redir.URL}, expiredTok)
	require.Error(t, err)
	require.Zero(t, targetHits.Load())

	// Resource indicator set and unset.
	for _, res := range []string{"https://mcp.example.com/mcp", ""} {
		forms := make(chan url.Values, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			assert.Empty(t, r.Header.Get("Authorization"))
			assert.NoError(t, r.ParseForm())
			select {
			case forms <- r.PostForm:
			default:
			}
			w.Header().Set("Content-Type", "application/json")
			if r.PostForm.Get("resource") != res {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_, _ = w.Write([]byte(`{"access_token":"fresh","token_type":"Bearer","expires_in":3600}`))
		}))
		t.Cleanup(srv.Close)
		got, err := mcpclient.RefreshOAuth2Token(context.Background(), testMCPHTTPClient(nil), database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2TokenURL: srv.URL, OAuth2Resource: res}, expiredTok)
		require.NoError(t, err)
		require.True(t, got.Refreshed)
		require.Equal(t, "fresh", got.AccessToken)
		require.Equal(t, "refresh", got.RefreshToken)
		f := <-forms
		require.Equal(t, "refresh_token", f.Get("grant_type"))
		require.False(t, f.Has("scope"))
		require.Equal(t, res != "", f.Has("resource"))
	}

	// Valid token & expired without refresh token make no HTTP request.
	var noReqHits atomic.Int64
	noReqSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { noReqHits.Add(1); w.WriteHeader(http.StatusOK) }))
	t.Cleanup(noReqSrv.Close)
	cfg := database.MCPServerConfig{OAuth2ClientID: "cid", OAuth2TokenURL: noReqSrv.URL}
	exp := time.Now().Add(time.Hour)
	validRes, err := mcpclient.RefreshOAuth2Token(context.Background(), testMCPHTTPClient(nil), cfg, database.MCPServerUserToken{AccessToken: "ok", RefreshToken: "r", TokenType: "Bearer", Expiry: sql.NullTime{Time: exp, Valid: true}})
	require.NoError(t, err)
	require.False(t, validRes.Refreshed)
	require.True(t, exp.Equal(validRes.Expiry))
	_, err = mcpclient.RefreshOAuth2Token(context.Background(), testMCPHTTPClient(nil), cfg, database.MCPServerUserToken{AccessToken: "exp", TokenType: "Bearer", Expiry: sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true}})
	require.Error(t, err)
	require.Zero(t, noReqHits.Load())
}

func TestRefreshUserTokenOneRefresher(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name, refresh, wantAccess           string
		wantFailure, saveFails, cancelFirst bool
		wantGrants                          int64
	}{
		{"Rotates", "refresh-0", "access-1", false, false, false, 1},
		{"RevokedGrant", "revoked", "", true, false, false, 0},
		{"ProviderDown", "down", "expired-access", false, false, false, 0},
		{"Disconnected", "disconnect", "", false, false, false, 1},
		{"Reconnected", "reconnect", "reconnected-access", false, false, false, 1},
		{"SameAccessToken", "same-access", "expired-access", false, false, false, 1},
		{"SaveFails", "refresh-0", "expired-access", false, true, false, 1},
		{"CallerCanceled", "refresh-0", "access-1", false, false, true, 1},
		{"CallerCanceledProviderDown", "down", "expired-access", false, false, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			clock := quartz.NewMock(t)
			poll := clock.Trap().NewTimer("RefreshUserToken", "poll")
			store, _ := dbtestutil.NewDB(t)
			db := store
			if tc.saveFails {
				db = failingSaveStore{store}
			}
			authzDB := dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), slogtest.Make(t, nil), nil)
			user := dbgen.User(t, store, database.User{})

			var reqs, grants, reuses atomic.Int64
			var spent sync.Map
			release := make(chan struct{})
			var cfg database.MCPServerConfig
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if reqs.Add(1) == 1 {
					select {
					case <-release:
					case <-ctx.Done():
					}
				}
				w.Header().Set("Content-Type", "application/json")
				ref := r.FormValue("refresh_token")
				_, reused := spent.LoadOrStore(ref, true)
				if reused && ref != "down" && ref != "revoked" {
					reuses.Add(1)
				}
				switch {
				case ref == "down":
					w.WriteHeader(http.StatusInternalServerError)
				case ref == "revoked" || reused:
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
				default:
					if ref == "disconnect" || ref == "reconnect" {
						assert.NoError(t, store.DeleteMCPServerUserToken(ctx, database.DeleteMCPServerUserTokenParams{MCPServerConfigID: cfg.ID, UserID: user.ID}))
					}
					if ref == "reconnect" {
						_, err := store.UpsertMCPServerUserToken(ctx, database.UpsertMCPServerUserTokenParams{MCPServerConfigID: cfg.ID, UserID: user.ID, AccessToken: "reconnected-access", TokenType: "Bearer"})
						assert.NoError(t, err)
					}
					n := grants.Add(1)
					acc := fmt.Sprintf("access-%d", n)
					if ref == "same-access" {
						acc = "expired-access"
					}
					_, _ = fmt.Fprintf(w, `{"access_token":%q,"refresh_token":"refresh-%d","token_type":"Bearer","expires_in":3600}`, acc, n)
				}
			}))
			t.Cleanup(provider.Close)
			cfg = dbgen.MCPServerConfig(t, store, database.MCPServerConfig{AuthType: "oauth2", OAuth2ClientID: "cid", OAuth2TokenURL: provider.URL})
			tok, err := store.UpsertMCPServerUserToken(ctx, database.UpsertMCPServerUserTokenParams{
				MCPServerConfigID: cfg.ID, UserID: user.ID, AccessToken: "expired-access", RefreshToken: tc.refresh, TokenType: "Bearer",
				Expiry: sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true},
			})
			require.NoError(t, err)
			refresh := func(c context.Context) (database.MCPServerUserToken, error) {
				return mcpclient.RefreshUserToken(dbauthz.AsChatd(c), slogtest.Make(t, nil), clock, authzDB, testMCPHTTPClient(nil), cfg, tok)
			}
			results := make(chan database.MCPServerUserToken, 3)
			call := func(c context.Context, wantErr bool) {
				got, err := refresh(c)
				assert.Equal(t, wantErr, err != nil, "err: %v", err)
				results <- got
			}
			firstCtx, cancelFirst := context.WithCancel(ctx)
			defer cancelFirst()
			go call(firstCtx, tc.saveFails)
			testutil.Eventually(ctx, t, func(context.Context) bool { return reqs.Load() == 1 }, testutil.IntervalFast)
			waiters := 2
			if tc.saveFails {
				waiters = 0
			}
			for range waiters {
				go call(ctx, false)
				poll.MustWait(ctx).MustRelease(ctx)
			}
			if tc.cancelFirst {
				cancelFirst()
			}
			close(release)
			rows := []database.MCPServerUserToken{testutil.RequireReceive(ctx, t, results)}
			sent := reqs.Load()
			if waiters > 0 {
				_, w := clock.AdvanceNext()
				w.MustWait(ctx)
			}
			for range waiters {
				rows = append(rows, testutil.RequireReceive(ctx, t, results))
			}
			require.Equal(t, sent, reqs.Load())
			poll.Close()
			if !tc.saveFails {
				late, err := refresh(ctx)
				require.NoError(t, err)
				rows = append(rows, late)
			}
			for _, g := range rows {
				require.Equal(t, tc.wantAccess, g.AccessToken)
				require.Equal(t, tc.wantFailure, g.OauthRefreshFailureReason != "")
			}
			require.Equal(t, tc.wantGrants, grants.Load())
			require.Zero(t, reuses.Load())
		})
	}
}

func TestRefreshUserTokenReleaseKeepsNewerClaim(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitLong))
	defer cancel()
	clock := quartz.NewMock(t)
	poll := clock.Trap().NewTimer("RefreshUserToken", "poll")
	defer poll.Close()
	store, _ := dbtestutil.NewDB(t)
	authzDB := dbauthz.New(store, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), slogtest.Make(t, nil), nil)
	user := dbgen.User(t, store, database.User{})

	failA, finishB := make(chan struct{}), make(chan struct{})
	sent := make(chan string, 8)
	var recSends atomic.Int64
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ref := r.FormValue("refresh_token")
		sent <- ref
		if ref == "original" {
			select {
			case <-failA:
			case <-ctx.Done():
			}
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if recSends.Add(1) > 1 {
			assert.Fail(t, "reconnected token sent twice")
			cancel()
			return
		}
		select {
		case <-finishB:
		case <-ctx.Done():
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"b-access","refresh_token":"b-refresh","token_type":"Bearer","expires_in":3600}`))
	}))
	t.Cleanup(provider.Close)
	cfg := dbgen.MCPServerConfig(t, store, database.MCPServerConfig{AuthType: "oauth2", OAuth2ClientID: "cid", OAuth2TokenURL: provider.URL})
	upsert := func(ref string) database.MCPServerUserToken {
		tok, err := store.UpsertMCPServerUserToken(ctx, database.UpsertMCPServerUserTokenParams{
			MCPServerConfigID: cfg.ID, UserID: user.ID, AccessToken: "expired-access", RefreshToken: ref, TokenType: "Bearer",
			Expiry: sql.NullTime{Time: time.Now().Add(-time.Hour), Valid: true},
		})
		require.NoError(t, err)
		return tok
	}
	tok := upsert("original")
	results := make(chan database.MCPServerUserToken, 3)
	call := func() {
		g, err := mcpclient.RefreshUserToken(dbauthz.AsChatd(ctx), slogtest.Make(t, nil), clock, authzDB, testMCPHTTPClient(nil), cfg, tok)
		assert.NoError(t, err)
		results <- g
	}
	go call()
	require.Equal(t, "original", testutil.RequireReceive(ctx, t, sent))
	upsert("reconnected")
	go call()
	require.Equal(t, "reconnected", testutil.RequireReceive(ctx, t, sent))
	close(failA)
	testutil.RequireReceive(ctx, t, results)
	go call()
	poll.MustWait(ctx).MustRelease(ctx)
	close(finishB)
	require.Equal(t, "b-access", testutil.RequireReceive(ctx, t, results).AccessToken)
	_, w := clock.AdvanceNext()
	w.MustWait(ctx)
	require.Equal(t, "b-access", testutil.RequireReceive(ctx, t, results).AccessToken)
}

type failingSaveStore struct{ database.Store }

func (failingSaveStore) UpdateMCPServerUserTokenFromRefresh(context.Context, database.UpdateMCPServerUserTokenFromRefreshParams) (database.MCPServerUserToken, error) {
	return database.MCPServerUserToken{}, xerrors.New("connection reset")
}
