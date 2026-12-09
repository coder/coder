package coderd_test

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/singleflight"

	"github.com/coder/coder/v2/coderd/aibridgedtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestGetChatRemoteDiff(t *testing.T) {
	t.Parallel()

	const (
		ownerToken         = "owner-git-token"
		headSHA            = "0123456789abcdef0123456789abcdef01234567"
		rateLimitedBranch  = "feature/limited"
		diffContents       = "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n"
		noRetryTimePath    = "no-retry-time.go"
		upstreamRetryAfter = 60
	)

	fileErrors := map[string]struct {
		name, contentType, body, message string
		upstreamStatus, status           int
	}{
		"missing.go":        {name: "FileMissing", upstreamStatus: http.StatusNotFound, status: http.StatusNotFound},
		"large.go":          {name: "FileTooLarge", body: strings.Repeat("\x00", int(codersdk.ChatDiffFileMaxSize)+1), status: http.StatusRequestEntityTooLarge},
		"upstream-error.go": {name: "UpstreamError", upstreamStatus: http.StatusInternalServerError, status: http.StatusBadGateway},
		"forbidden.go":      {name: "TokenForbidden", upstreamStatus: http.StatusForbidden, status: http.StatusForbidden},
		"non-utf8.txt":      {name: "NonUTF8", body: "\xff", status: http.StatusUnprocessableEntity},
		"asset.bin":         {name: "LFS", body: "version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 12\n", status: http.StatusUnprocessableEntity, message: "Git LFS"},
		"vendor/lib":        {name: "Submodule", contentType: "application/json; charset=utf-8", body: `{"type": "submodule"}`, status: http.StatusUnprocessableEntity, message: "Only regular files"},
	}
	var mu sync.Mutex
	contentTokens := map[string][]string{}
	seenTokens := func(path string) []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(contentTokens[path])
	}
	githubServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub sends rate limit headers on every response.
		w.Header().Set("X-Ratelimit-Remaining", "4999")
		w.Header().Set("X-Ratelimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.Path, "/commits/"):
			if strings.HasSuffix(r.URL.EscapedPath(), url.PathEscape(rateLimitedBranch)) {
				w.Header().Set("Retry-After", strconv.Itoa(upstreamRetryAfter))
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			_, _ = w.Write([]byte(headSHA))
		case strings.Contains(r.URL.Path, "/compare/"):
			_, _ = w.Write([]byte(diffContents))
		case strings.Contains(r.URL.Path, "/contents/"):
			repoPath, filePath, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v3/repos/"), "/contents/")
			if filePath == noRetryTimePath {
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			if fixture, ok := fileErrors[filePath]; ok {
				if fixture.contentType != "" {
					w.Header().Set("Content-Type", fixture.contentType)
				}
				if fixture.upstreamStatus != 0 {
					w.WriteHeader(fixture.upstreamStatus)
				}
				if fixture.body != "" {
					_, _ = io.WriteString(w, fixture.body)
				}
				return
			}
			mu.Lock()
			contentTokens[filePath] = append(contentTokens[filePath], strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			mu.Unlock()
			_, _ = w.Write([]byte("contents of " + repoPath + "/" + filePath + " at " + r.URL.Query().Get("ref")))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"default_branch": "main"}`))
		}
	}))
	t.Cleanup(githubServer.Close)
	host := strings.TrimPrefix(githubServer.URL, "https://")
	origin := "https://" + host + "/acme/project.git"

	githubConfig := func(id, name, host string) *externalauth.Config {
		return &externalauth.Config{
			ID:           id,
			Type:         "github",
			DisplayName:  name,
			Regex:        regexp.MustCompile(`^https?://` + regexp.QuoteMeta(host) + `(/.*)?$`),
			APIBaseURL:   githubServer.URL + "/api/v3",
			HTTPClient:   githubServer.Client(),
			RefreshGroup: new(singleflight.Group),
		}
	}
	provider := githubConfig("github-test", "GitHub", host)
	gitlab := &externalauth.Config{ID: "gitlab-test", Type: "gitlab", DisplayName: "GitLab", Regex: regexp.MustCompile(`^https://gitlab\.com/`)}
	rawClient, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		ExternalAuthConfigs: []*externalauth.Config{provider, gitlab},
	})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	client := codersdk.NewExperimentalClient(rawClient)
	db := api.Database
	user := coderdtest.CreateFirstUser(t, client.Client)
	modelConfig := createChatModel(t, client)

	setupCtx := testutil.Context(t, testutil.WaitLong)
	linkExternalAuth := func(providerID string, userID uuid.UUID, token string) {
		dbgen.ExternalAuthLink(t, db, database.ExternalAuthLink{ProviderID: providerID, UserID: userID, OAuthAccessToken: token})
	}
	newChat := func(t *testing.T, ctx context.Context, ownerID uuid.UUID, pullRequestURLs map[codersdk.DiffStatusRef]string, refs ...codersdk.DiffStatusRef) database.Chat {
		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    user.OrganizationID,
			OwnerID:           ownerID,
			LastModelConfigID: modelConfig.ID,
			Title:             "remote diff file",
		})
		for _, r := range refs {
			pullRequestURL := pullRequestURLs[r]
			_, err := db.UpsertChatDiffStatusReference(dbauthz.AsSystemRestricted(ctx), database.UpsertChatDiffStatusReferenceParams{
				ChatID:          chat.ID,
				Url:             sql.NullString{String: pullRequestURL, Valid: pullRequestURL != ""},
				GitBranch:       r.GitBranch,
				GitRemoteOrigin: r.RemoteOrigin,
				StaleAt:         time.Now().UTC().Add(time.Hour),
			})
			require.NoError(t, err)
		}
		return chat
	}

	ref := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: "feature/expand"}
	limitedRef := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: rateLimitedBranch}
	forkRef := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: "feature/fork"}
	var prOnlyRef codersdk.DiffStatusRef
	linkExternalAuth("github-test", user.UserID, ownerToken)
	chat := newChat(t, setupCtx, user.UserID, map[codersdk.DiffStatusRef]string{
		forkRef: "https://" + host + "/upstream/project/pull/7",
	}, ref, limitedRef, forkRef)

	runRemoteDiffSubtest(t, "DiffReportsHeadSHA", func(t *testing.T, ctx context.Context) {
		diff, err := client.GetChatDiffContents(ctx, chat.ID, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		require.Equal(t, diffContents, diff.Diff)
		require.Equal(t, headSHA, diff.HeadSHA)
	})

	runRemoteDiffSubtest(t, "DiffRateLimited", func(t *testing.T, ctx context.Context) {
		resp, err := client.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/chats/%s/diff", chat.ID), nil,
			codersdk.WithChatDiffStatusRef(limitedRef),
		)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
		retryAfter, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		require.NoError(t, err)
		require.InDelta(t, upstreamRetryAfter, retryAfter, 5)
	})

	runRemoteDiffSubtest(t, "CachesContents", func(t *testing.T, ctx context.Context) {
		const filePath = "src/cached file.go"
		const otherSHA = "abcdef0123456789abcdef0123456789abcdef01"
		for _, tc := range []struct {
			ref  codersdk.DiffStatusRef
			sha  string
			repo string
		}{
			{ref: ref, sha: headSHA, repo: "acme/project"},
			{ref: ref, sha: otherSHA, repo: "acme/project"},
			{ref: forkRef, sha: headSHA, repo: "upstream/project"},
		} {
			for range 2 {
				file, err := client.GetChatDiffFile(ctx, chat.ID, tc.sha, filePath, codersdk.WithChatDiffStatusRef(tc.ref))
				require.NoError(t, err)
				require.Equal(t, "contents of "+tc.repo+"/"+filePath+" at "+tc.sha, file.Contents)
			}
		}
		require.Len(t, seenTokens(filePath), 3, "each distinct file version should be fetched once")
	})

	runRemoteDiffSubtest(t, "PullRequestURLOnlyReturnsNoStore", func(t *testing.T, ctx context.Context) {
		prOnlyChat := newChat(t, ctx, user.UserID, map[codersdk.DiffStatusRef]string{prOnlyRef: "https://" + host + "/upstream/project/pull/7"}, prOnlyRef)
		res, err := client.Request(ctx, http.MethodGet, "/api/v2/chats/"+prOnlyChat.ID.String()+"/diff/file", nil,
			codersdk.WithQueryParam("sha", headSHA),
			codersdk.WithQueryParam("path", "pr-only.go"),
		)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
		var file codersdk.ChatDiffFileContents
		require.NoError(t, json.NewDecoder(res.Body).Decode(&file))
		require.Equal(t, "contents of upstream/project/pr-only.go at "+headSHA, file.Contents)
	})

	t.Run("RepositoryAvailability", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, prURL, message string
			ref                  codersdk.DiffStatusRef
		}{
			{name: "MissingOwnerOrRepo", ref: codersdk.DiffStatusRef{RemoteOrigin: "https://" + host + "/acme", GitBranch: "main"}, message: "does not name an owner and repository"},
			{name: "UnconfiguredProvider", ref: codersdk.DiffStatusRef{RemoteOrigin: "https://unconfigured.example.net/acme/project.git", GitBranch: "main"}, message: "No matching external auth git provider"},
			{name: "InvalidPullRequestURL", prURL: "https://" + host + "/acme/project/pull/invalid", message: "pull request URL does not identify a repository"},
			{name: "UnsupportedProvider", ref: codersdk.DiffStatusRef{RemoteOrigin: "https://gitlab.com/acme/project.git", GitBranch: "main"}, message: "does not support reading files"},
		} {
			runRemoteDiffSubtest(t, tc.name, func(t *testing.T, ctx context.Context) {
				chat := newChat(t, ctx, user.UserID, map[codersdk.DiffStatusRef]string{tc.ref: tc.prURL}, tc.ref)
				_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go")
				sdkErr := requireSDKError(t, err, http.StatusUnprocessableEntity)
				require.Contains(t, sdkErr.Message, tc.message)
				if tc.name != "UnsupportedProvider" {
					require.Equal(t, cmp.Or(tc.ref.RemoteOrigin, tc.prURL), sdkErr.Detail)
				}
			})
		}
	})

	runRemoteDiffSubtest(t, "ChatReadScopedToken", func(t *testing.T, ctx context.Context) {
		token, err := client.CreateToken(ctx, codersdk.Me, codersdk.CreateTokenRequest{
			Scopes: []codersdk.APIKeyScope{codersdk.APIKeyScopeChatRead},
		})
		require.NoError(t, err)
		scopedClient := codersdk.NewExperimentalClient(codersdk.New(client.URL, codersdk.WithSessionToken(token.Key)))
		_, err = scopedClient.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(ref))
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "allow list")
	})

	runRemoteDiffSubtest(t, "UntrackedRefIsNotFound", func(t *testing.T, ctx context.Context) {
		_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(codersdk.DiffStatusRef{
			RemoteOrigin: "https://" + host + "/other/repo.git",
			GitBranch:    ref.GitBranch,
		}))
		sdkErr := requireSDKError(t, err, http.StatusNotFound)
		require.Contains(t, sdkErr.Message, "does not track that ref")

		emptyChat := newChat(t, ctx, user.UserID, nil)
		_, err = client.GetChatDiffFile(ctx, emptyChat.ID, headSHA, "main.go")
		sdkErr = requireSDKError(t, err, http.StatusNotFound)
		require.Contains(t, sdkErr.Message, "does not track any git ref")
	})

	runRemoteDiffSubtest(t, "InvalidQuery", func(t *testing.T, ctx context.Context) {
		const parserError = "Query parameters have invalid values."
		const pathError = "File path must be relative to the repository root."
		for query, message := range map[string]string{
			"sha=" + headSHA + "&path=main.go&origin=" + url.QueryEscape(origin): "Set the origin and branch",
			"sha=main&path=main.go":                                  "Invalid commit SHA.",
			"sha=" + headSHA:                                         parserError,
			"sha=" + headSHA + "&path=main.go&extra=x":               parserError,
			"sha=" + headSHA + "&path=main.go&origin=%zz&branch=%zz": parserError,
			"sha=" + headSHA + "&path=../x":                          pathError,
			"sha=" + headSHA + "&path=/etc/passwd":                   pathError,
			"sha=" + headSHA + "&path=.":                             pathError,
		} {
			_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", func(r *http.Request) {
				r.URL.RawQuery = query
			})
			require.Contains(t, requireSDKError(t, err, http.StatusBadRequest).Message, message, "query: %s", query)
		}
	})

	t.Run("ErrorStatuses", func(t *testing.T) {
		t.Parallel()

		for filePath, fixture := range fileErrors {
			runRemoteDiffSubtest(t, fixture.name, func(t *testing.T, ctx context.Context) {
				_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
				sdkErr := requireSDKError(t, err, fixture.status)
				if fixture.message != "" {
					require.Contains(t, sdkErr.Message, fixture.message)
				}
			})
		}
	})

	runRemoteDiffSubtest(t, "RateLimitedWithoutRetryTime", func(t *testing.T, ctx context.Context) {
		res, err := client.Request(ctx, http.MethodGet, "/api/v2/chats/"+chat.ID.String()+"/diff/file", nil,
			codersdk.WithQueryParam("sha", headSHA),
			codersdk.WithQueryParam("path", noRetryTimePath),
			codersdk.WithChatDiffStatusRef(ref),
		)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusTooManyRequests, res.StatusCode)
		retryAfter, err := strconv.Atoi(res.Header.Get("Retry-After"))
		require.NoError(t, err)
		require.InDelta(t, time.Minute.Seconds(), retryAfter, 5)
		var sdkResp codersdk.Response
		require.NoError(t, json.NewDecoder(res.Body).Decode(&sdkResp))
		require.Contains(t, sdkResp.Detail, "no usable retry time")
	})
}

func runRemoteDiffSubtest(t *testing.T, name string, test func(*testing.T, context.Context)) {
	t.Helper()
	t.Run(name, func(t *testing.T) {
		t.Parallel()
		test(t, testutil.Context(t, testutil.WaitLong))
	})
}
