package coderd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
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
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestGetChatDiffFile(t *testing.T) {
	t.Parallel()

	const (
		ownerToken  = "owner-git-token"
		shareeToken = "sharee-git-token"
		headSHA     = "0123456789abcdef0123456789abcdef01234567"
		// rateLimitedBranch and rateLimitedPath make the fake GitHub
		// respond 429.
		rateLimitedBranch = "feature/limited"
		rateLimitedPath   = "limited.go"
		// noRetryTimePath makes the fake GitHub rate limit without a
		// retry time.
		noRetryTimePath   = "no-retry-time.go"
		missingPath       = "missing.go"
		largePath         = "large.go"
		upstreamErrorPath = "upstream-error.go"
		submodulePath     = "vendor/lib"
		// unauthorizedPath and forbiddenPath make the fake GitHub
		// reject the token.
		unauthorizedPath   = "unauthorized.go"
		forbiddenPath      = "forbidden.go"
		otherProviderToken = "other-provider-token"
	)

	var (
		mu              sync.Mutex
		contentRequests = map[string]int{}
		// contentTokens records the token of each read, by file path.
		contentTokens = map[string][]string{}
		githubServer  *httptest.Server
	)
	githubServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub sends rate limit headers on every response.
		w.Header().Set("X-Ratelimit-Remaining", "4999")
		w.Header().Set("X-Ratelimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		rateLimit := func() {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.Path, "/commits/"):
			if strings.HasSuffix(r.URL.EscapedPath(), url.PathEscape(rateLimitedBranch)) {
				rateLimit()
				return
			}
			_, _ = w.Write([]byte(headSHA))
		case strings.Contains(r.URL.Path, "/compare/"):
			_, _ = w.Write([]byte("diff --git a/main.go b/main.go\n"))
		case strings.Contains(r.URL.Path, "/contents/"):
			repoPath, filePath, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/v3/repos/"), "/contents/")
			switch filePath {
			case rateLimitedPath:
				rateLimit()
				return
			case noRetryTimePath:
				w.WriteHeader(http.StatusTooManyRequests)
				return
			case missingPath:
				w.WriteHeader(http.StatusNotFound)
				return
			case largePath:
				_, _ = w.Write(make([]byte, codersdk.ChatDiffFileMaxSize+1))
				return
			case upstreamErrorPath:
				w.WriteHeader(http.StatusInternalServerError)
				return
			case submodulePath:
				w.Header().Set("Content-Type", "application/json; charset=utf-8")
				_, _ = w.Write([]byte(`{"type": "submodule"}`))
				return
			case unauthorizedPath:
				w.WriteHeader(http.StatusUnauthorized)
				return
			case forbiddenPath:
				w.WriteHeader(http.StatusForbidden)
				return
			}
			mu.Lock()
			contentRequests[filePath]++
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

	rawClient, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		DeploymentValues: coderdtest.DeploymentValues(t),
		ExternalAuthConfigs: []*externalauth.Config{
			{
				ID:           "github-test",
				Type:         "github",
				DisplayName:  "GitHub",
				Regex:        regexp.MustCompile(`^https?://` + regexp.QuoteMeta(host) + `(/.*)?$`),
				APIBaseURL:   githubServer.URL + "/api/v3",
				HTTPClient:   githubServer.Client(),
				RefreshGroup: new(singleflight.Group),
			},
			{
				ID:           "other-git",
				Type:         "github",
				DisplayName:  "Other GitHub",
				Regex:        regexp.MustCompile(`^https?://other\.example\.com(/.*)?$`),
				APIBaseURL:   githubServer.URL + "/api/v3",
				HTTPClient:   githubServer.Client(),
				RefreshGroup: new(singleflight.Group),
			},
		},
	})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	client := codersdk.NewExperimentalClient(rawClient)
	db := api.Database
	user := coderdtest.CreateFirstUser(t, client.Client)
	modelConfig := createChatModel(t, client)

	setupCtx := testutil.Context(t, testutil.WaitLong)
	linkExternalAuth := func(providerID string, userID uuid.UUID, token string) {
		_, err := db.InsertExternalAuthLink(dbauthz.AsSystemRestricted(setupCtx), database.InsertExternalAuthLinkParams{
			ProviderID:       providerID,
			UserID:           userID,
			OAuthAccessToken: token,
			OAuthExpiry:      dbtime.Now().Add(24 * time.Hour),
			CreatedAt:        dbtime.Now(),
			UpdatedAt:        dbtime.Now(),
		})
		require.NoError(t, err)
	}
	linkGitHub := func(userID uuid.UUID, token string) {
		linkExternalAuth("github-test", userID, token)
	}
	newChat := func(t *testing.T, ctx context.Context, ownerID uuid.UUID, pullRequestURLs map[codersdk.DiffStatusRef]string, refs ...codersdk.DiffStatusRef) database.Chat {
		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    user.OrganizationID,
			OwnerID:           ownerID,
			LastModelConfigID: modelConfig.ID,
			Title:             "remote diff file",
		})
		for _, r := range refs {
			pullRequestURL, hasPullRequest := pullRequestURLs[r]
			_, err := db.UpsertChatDiffStatusReference(
				dbauthz.AsSystemRestricted(ctx),
				database.UpsertChatDiffStatusReferenceParams{
					ChatID:          chat.ID,
					Url:             sql.NullString{String: pullRequestURL, Valid: hasPullRequest},
					GitBranch:       r.GitBranch,
					GitRemoteOrigin: r.RemoteOrigin,
					StaleAt:         time.Now().UTC().Add(time.Hour),
				},
			)
			require.NoError(t, err)
		}
		return chat
	}

	ref := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: "feature/expand"}
	limitedRef := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: rateLimitedBranch}
	// forkRef tracks a branch of acme/project with a pull request
	// opened against upstream/project.
	forkRef := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: "feature/fork"}
	linkGitHub(user.UserID, ownerToken)
	chat := newChat(t, setupCtx, user.UserID, map[codersdk.DiffStatusRef]string{
		forkRef: "https://" + host + "/upstream/project/pull/7",
	}, ref, limitedRef, forkRef)

	// The chat is shared with two users. One has linked GitHub with
	// their own token and the other has not linked it.
	shareeRawClient, sharee := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	shareeClient := codersdk.NewExperimentalClient(shareeRawClient)
	linkGitHub(sharee.ID, shareeToken)
	unlinkedRawClient, unlinkedUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	unlinkedClient := codersdk.NewExperimentalClient(unlinkedRawClient)
	otherProviderRawClient, otherProviderUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	otherProviderClient := codersdk.NewExperimentalClient(otherProviderRawClient)
	linkExternalAuth("other-git", otherProviderUser.ID, otherProviderToken)
	unlinkingRawClient, unlinkingUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	unlinkingClient := codersdk.NewExperimentalClient(unlinkingRawClient)
	linkGitHub(unlinkingUser.ID, "unlinking-git-token")
	require.NoError(t, client.UpdateChatACL(setupCtx, chat.ID, codersdk.UpdateChatACL{
		UserRoles: map[string]codersdk.ChatRole{
			sharee.ID.String():            codersdk.ChatRoleRead,
			unlinkedUser.ID.String():      codersdk.ChatRoleRead,
			otherProviderUser.ID.String(): codersdk.ChatRoleRead,
			unlinkingUser.ID.String():     codersdk.ChatRoleRead,
		},
	}))

	t.Run("DiffReportsHeadSHA", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		diff, err := client.GetChatDiffContents(ctx, chat.ID, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		require.NotEmpty(t, diff.Diff)
		require.Equal(t, headSHA, diff.HeadSHA)
	})

	t.Run("DiffRateLimited", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffContents(ctx, chat.ID, codersdk.WithChatDiffStatusRef(limitedRef))
		requireSDKError(t, err, http.StatusTooManyRequests)
	})

	t.Run("CachesContents", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const filePath = "src/cached file.go"
		for range 2 {
			file, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
			require.NoError(t, err)
			require.Equal(t, "contents of acme/project/"+filePath+" at "+headSHA, file.Contents)
		}
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, 1, contentRequests[filePath], "the second read must be served from the cache")
	})

	t.Run("SharedUserReadsWithOwnToken", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// The owner reads first, so a cache keyed only by file would
		// serve the sharee the owner's read.
		const filePath = "shared.go"
		_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		file, err := shareeClient.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		require.Equal(t, "contents of acme/project/"+filePath+" at "+headSHA, file.Contents)
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, []string{ownerToken, shareeToken}, contentTokens[filePath],
			"each caller must read the file with their own token")
	})

	t.Run("SharedUserWithoutTokenIsForbidden", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := unlinkedClient.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(ref))
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "You have no external auth token")
	})

	t.Run("OtherProviderTokenIsNotUsed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const filePath = "other-provider.go"
		_, err := otherProviderClient.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "You have no external auth token")
		mu.Lock()
		defer mu.Unlock()
		require.Empty(t, contentTokens[filePath], "a token for another provider must not reach GitHub")
	})

	t.Run("UnlinkingStopsCacheHits", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const filePath = "unlinked.go"
		_, err := unlinkingClient.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		err = db.DeleteExternalAuthLink(dbauthz.AsSystemRestricted(ctx), database.DeleteExternalAuthLinkParams{
			ProviderID: "github-test",
			UserID:     unlinkingUser.ID,
		})
		require.NoError(t, err)
		_, err = unlinkingClient.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		requireSDKError(t, err, http.StatusForbidden)
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, 1, contentRequests[filePath])
	})

	t.Run("DisablesBrowserCache", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		res, err := client.Request(ctx, http.MethodGet, "/api/v2/chats/"+chat.ID.String()+"/diff/file", nil,
			codersdk.WithQueryParam("sha", headSHA),
			codersdk.WithQueryParam("path", "browser-cache.go"),
			codersdk.WithChatDiffStatusRef(ref),
		)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusOK, res.StatusCode)
		require.Equal(t, "no-store", res.Header.Get("Cache-Control"))
	})

	t.Run("RepositoryURLWithoutRepo", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// The origin matches the GitHub config but names no repository.
		ownerOnlyRef := codersdk.DiffStatusRef{RemoteOrigin: "https://" + host + "/acme", GitBranch: "main"}
		ownerOnlyChat := newChat(t, ctx, user.UserID, nil, ownerOnlyRef)
		_, err := client.GetChatDiffFile(ctx, ownerOnlyChat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(ownerOnlyRef))
		sdkErr := requireSDKError(t, err, http.StatusUnprocessableEntity)
		require.Contains(t, sdkErr.Message, "does not name an owner and repository")
		require.Equal(t, ownerOnlyRef.RemoteOrigin, sdkErr.Detail)
	})

	t.Run("ChatReadScopedToken", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// chat:* cannot be requested through the token API, so insert
		// the scoped key directly.
		_, token := dbgen.APIKey(t, db, database.APIKey{
			UserID: user.UserID,
			Scopes: database.APIKeyScopes{database.ApiKeyScopeChatRead},
		})
		scopedClient := codersdk.NewExperimentalClient(codersdk.New(client.URL, codersdk.WithSessionToken(token)))
		_, err := scopedClient.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(ref))
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "scope")
	})

	t.Run("ReadsPullRequestRepository", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		file, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, "fork.go", codersdk.WithChatDiffStatusRef(forkRef))
		require.NoError(t, err)
		require.Equal(t, "contents of upstream/project/fork.go at "+headSHA, file.Contents)
	})

	t.Run("UntrackedRefIsNotFound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(codersdk.DiffStatusRef{
			RemoteOrigin: "https://" + host + "/other/repo.git",
			GitBranch:    ref.GitBranch,
		}))
		requireSDKError(t, err, http.StatusNotFound)
	})

	t.Run("OriginWithoutBranchIsRejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", codersdk.WithQueryParam("origin", origin))
		requireSDKError(t, err, http.StatusBadRequest)
	})

	t.Run("InvalidSHAIsRejected", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffFile(ctx, chat.ID, "main", "main.go", codersdk.WithChatDiffStatusRef(ref))
		requireSDKError(t, err, http.StatusBadRequest)
	})

	t.Run("InvalidPathIsRejected", func(t *testing.T) {
		t.Parallel()

		for _, filePath := range []string{"../x", "/etc/passwd"} {
			ctx := testutil.Context(t, testutil.WaitLong)
			_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
			requireSDKError(t, err, http.StatusBadRequest)
		}
	})

	t.Run("ErrorStatuses", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name   string
			path   string
			status int
		}{
			{name: "FileMissing", path: missingPath, status: http.StatusNotFound},
			{name: "FileTooLarge", path: largePath, status: http.StatusRequestEntityTooLarge},
			{name: "UpstreamError", path: upstreamErrorPath, status: http.StatusBadGateway},
			{name: "TokenUnauthorized", path: unauthorizedPath, status: http.StatusForbidden},
			{name: "TokenForbidden", path: forbiddenPath, status: http.StatusForbidden},
			{name: "Submodule", path: submodulePath, status: http.StatusUnprocessableEntity},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, tc.path, codersdk.WithChatDiffStatusRef(ref))
				requireSDKError(t, err, tc.status)
			})
		}
	})

	t.Run("RateLimited", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		res, err := client.Request(ctx, http.MethodGet, "/api/v2/chats/"+chat.ID.String()+"/diff/file", nil,
			codersdk.WithQueryParam("sha", headSHA),
			codersdk.WithQueryParam("path", rateLimitedPath),
			codersdk.WithChatDiffStatusRef(ref),
		)
		require.NoError(t, err)
		defer res.Body.Close()
		require.Equal(t, http.StatusTooManyRequests, res.StatusCode)
		// The fake GitHub asks for 60 seconds. The response must not
		// include the background polling padding.
		retryAfter, err := strconv.Atoi(res.Header.Get("Retry-After"))
		require.NoError(t, err)
		require.InDelta(t, 60, retryAfter, 5)
	})

	t.Run("RateLimitedWithoutRetryTime", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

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
		require.InDelta(t, 60, retryAfter, 5)
		var sdkResp codersdk.Response
		require.NoError(t, json.NewDecoder(res.Body).Decode(&sdkResp))
		require.Contains(t, sdkResp.Detail, "no usable retry time")
	})
}
