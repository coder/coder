package coderd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"golang.org/x/sync/singleflight"

	"github.com/coder/coder/v2/coderd/aibridgedtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/externalauth"
	"github.com/coder/coder/v2/coderd/promoauth"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestGetChatDiffFile(t *testing.T) {
	t.Parallel()

	const (
		refreshedToken     = "refreshed-git-token"
		ownerToken         = "owner-git-token"
		shareeToken        = "sharee-git-token"
		headSHA            = "0123456789abcdef0123456789abcdef01234567"
		rateLimitedBranch  = "feature/limited"
		diffContents       = "diff --git a/main.go b/main.go\n--- a/main.go\n+++ b/main.go\n@@ -1 +1 @@\n-old\n+new\n"
		noRetryTimePath    = "no-retry-time.go"
		missingPath        = "missing.go"
		largePath          = "large.go"
		upstreamErrorPath  = "upstream-error.go"
		submodulePath      = "vendor/lib"
		lfsPath            = "asset.bin"
		nonUTF8Path        = "non-utf8.txt"
		forbiddenPath      = "forbidden.go"
		otherProviderToken = "other-provider-token"
		secondProviderID   = "github-second"
		secondToken        = "second-provider-test-token"
		unlinkedRepo       = "unlinked-project"
	)

	var (
		mu            sync.Mutex
		contentTokens = map[string][]string{}
		unlinkedCalls int
		githubServer  *httptest.Server
	)
	githubServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub sends rate limit headers on every response.
		w.Header().Set("X-Ratelimit-Remaining", "4999")
		w.Header().Set("X-Ratelimit-Reset", strconv.FormatInt(time.Now().Add(time.Hour).Unix(), 10))
		apiPath, marker := r.URL.Path, ""
		if strings.HasPrefix(apiPath, "/second/") {
			apiPath = strings.TrimPrefix(apiPath, "/second")
			marker = "second provider: "
		}
		if strings.Contains(apiPath, "/"+unlinkedRepo) {
			mu.Lock()
			unlinkedCalls++
			mu.Unlock()
		}
		rateLimit := func() {
			w.Header().Set("Retry-After", "60")
			w.WriteHeader(http.StatusTooManyRequests)
		}
		switch {
		case apiPath == "/api/v3/repos/acme/project/pulls/7":
			if r.Header.Get("Accept") == "application/vnd.github.diff" {
				_, _ = io.WriteString(w, diffContents)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"base":{"sha":%q},"head":{"sha":%q}}`, strings.Repeat("a", 40), headSHA)
		case strings.HasSuffix(r.URL.Path, "/pulls"):
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.Path, "/commits/"):
			if strings.HasSuffix(r.URL.EscapedPath(), url.PathEscape(rateLimitedBranch)) {
				rateLimit()
				return
			}
			_, _ = w.Write([]byte(headSHA))
		case strings.Contains(r.URL.Path, "/compare/"):
			_, _ = w.Write([]byte(marker + diffContents))
		case strings.Contains(r.URL.Path, "/contents/"):
			repoPath, filePath, _ := strings.Cut(strings.TrimPrefix(apiPath, "/api/v3/repos/"), "/contents/")
			switch filePath {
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
			case lfsPath:
				_, _ = io.WriteString(w, "version https://git-lfs.github.com/spec/v1\noid sha256:abc\nsize 12\n")
				return
			case nonUTF8Path:
				_, _ = io.WriteString(w, "\xff")
				return
			case forbiddenPath:
				w.WriteHeader(http.StatusForbidden)
				return
			}
			mu.Lock()
			contentTokens[filePath] = append(contentTokens[filePath], strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			mu.Unlock()
			_, _ = w.Write([]byte(marker + "contents of " + repoPath + "/" + filePath + " at " + r.URL.Query().Get("ref")))
		default:
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"default_branch": "main"}`))
		}
	}))
	t.Cleanup(githubServer.Close)
	host := strings.TrimPrefix(githubServer.URL, "https://")
	origin := "https://" + host + "/acme/project.git"

	oauthServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"`+refreshedToken+`","token_type":"Bearer","expires_in":3600}`)
	}))
	t.Cleanup(oauthServer.Close)
	oauthConfig := promoauth.NewFactory(prometheus.NewRegistry()).New("github-test", &oauth2.Config{
		ClientID: "github-test",
		Endpoint: oauth2.Endpoint{TokenURL: oauthServer.URL, AuthStyle: oauth2.AuthStyleInParams},
	})

	rawClient, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		DeploymentValues: coderdtest.DeploymentValues(t),
		ExternalAuthConfigs: []*externalauth.Config{
			{
				InstrumentedOAuth2Config: oauthConfig,
				ID:                       "github-test",
				Type:                     "github",
				DisplayName:              "GitHub",
				Regex:                    regexp.MustCompile(`^https?://` + regexp.QuoteMeta(host) + `(/.*)?$`),
				APIBaseURL:               githubServer.URL + "/api/v3",
				HTTPClient:               githubServer.Client(),
				RefreshGroup:             new(singleflight.Group),
			},
			{
				ID:           secondProviderID,
				Type:         "github",
				DisplayName:  "Second GitHub",
				Regex:        regexp.MustCompile(`^https?://` + regexp.QuoteMeta(host) + `/.*\.git$`),
				APIBaseURL:   githubServer.URL + "/second/api/v3",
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
	forkRef := codersdk.DiffStatusRef{RemoteOrigin: origin, GitBranch: "feature/fork"}
	var prOnlyRef codersdk.DiffStatusRef
	linkExternalAuth("github-test", user.UserID, ownerToken)
	linkExternalAuth(secondProviderID, user.UserID, secondToken)
	chat := newChat(t, setupCtx, user.UserID, map[codersdk.DiffStatusRef]string{
		forkRef: "https://" + host + "/upstream/project/pull/7",
	}, ref, limitedRef, forkRef)

	shareeRawClient, sharee := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	shareeClient := codersdk.NewExperimentalClient(shareeRawClient)
	linkExternalAuth("github-test", sharee.ID, shareeToken)
	secondRawClient, secondUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	secondClient := codersdk.NewExperimentalClient(secondRawClient)
	linkExternalAuth(secondProviderID, secondUser.ID, secondToken)
	otherProviderRawClient, otherProviderUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	otherProviderClient := codersdk.NewExperimentalClient(otherProviderRawClient)
	linkExternalAuth("other-git", otherProviderUser.ID, otherProviderToken)
	unlinkingRawClient, unlinkingUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	unlinkingClient := codersdk.NewExperimentalClient(unlinkingRawClient)
	linkExternalAuth("github-test", unlinkingUser.ID, "unlinking-git-token")
	require.NoError(t, client.UpdateChatACL(setupCtx, chat.ID, codersdk.UpdateChatACL{
		UserRoles: map[string]codersdk.ChatRole{
			sharee.ID.String():            codersdk.ChatRoleRead,
			secondUser.ID.String():        codersdk.ChatRoleRead,
			otherProviderUser.ID.String(): codersdk.ChatRoleRead,
			unlinkingUser.ID.String():     codersdk.ChatRoleRead,
		},
	}))

	t.Run("DiffReportsHeadSHA", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		diff, err := client.GetChatDiffContents(ctx, chat.ID, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		require.Equal(t, diffContents, diff.Diff)
		require.Equal(t, headSHA, diff.HeadSHA)
	})

	t.Run("DiffWithStoredPullRequestURLOnly", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		prURL := "https://" + host + "/acme/project/pull/7#discussion"
		emptyRef := codersdk.DiffStatusRef{}
		chat := newChat(t, ctx, user.UserID, map[codersdk.DiffStatusRef]string{emptyRef: prURL}, emptyRef)

		diff, err := client.GetChatDiffContents(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, diffContents, diff.Diff)
		require.Equal(t, headSHA, diff.HeadSHA)
		require.NotNil(t, diff.PullRequestURL)
		require.Equal(t, prURL, *diff.PullRequestURL)
		require.Nil(t, diff.Branch)
	})

	t.Run("DiffRateLimited", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		resp, err := client.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/chats/%s/diff", chat.ID), nil,
			codersdk.WithChatDiffStatusRef(limitedRef),
		)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)
		retryAfter, err := strconv.Atoi(resp.Header.Get("Retry-After"))
		require.NoError(t, err)
		require.InDelta(t, 60, retryAfter, 5)
	})

	t.Run("CachesContents", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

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
		mu.Lock()
		defer mu.Unlock()
		require.Len(t, contentTokens[filePath], 3, "each distinct file version should be fetched once")
	})

	t.Run("SharedUserReadsWithOwnToken", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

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

	t.Run("UsesNextMatchingProvider", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const filePath = "second-provider.go"
		file, err := secondClient.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		require.Equal(t, "second provider: contents of acme/project/"+filePath+" at "+headSHA, file.Contents)
		secondChat := newChat(t, ctx, secondUser.ID, nil, ref)
		diff, err := secondClient.GetChatDiffContents(ctx, secondChat.ID, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		require.Equal(t, "second provider: "+diffContents, diff.Diff)
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, []string{secondToken}, contentTokens[filePath])
	})

	t.Run("OtherProviderTokenIsNotUsed", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const filePath = "other-provider.go"
		_, err := otherProviderClient.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "You have no external auth token")

		unlinkedRef := codersdk.DiffStatusRef{RemoteOrigin: "https://" + host + "/acme/" + unlinkedRepo + ".git", GitBranch: ref.GitBranch}
		otherChat := newChat(t, ctx, otherProviderUser.ID, nil, unlinkedRef)
		diff, err := otherProviderClient.GetChatDiffContents(ctx, otherChat.ID, codersdk.WithChatDiffStatusRef(unlinkedRef))
		require.NoError(t, err)
		require.Empty(t, diff.Diff, "an unrelated token must not yield diff contents")
		mu.Lock()
		defer mu.Unlock()
		require.Empty(t, contentTokens[filePath], "a token for another provider must not reach GitHub")
		require.Zero(t, unlinkedCalls, "no provider should be contacted for the unlinked repository")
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
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "You have no external auth token")
		mu.Lock()
		defer mu.Unlock()
		require.Len(t, contentTokens[filePath], 1)
	})

	t.Run("PullRequestURLOnly", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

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

	t.Run("UnresolvedRepository", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		ownerOnlyRef := codersdk.DiffStatusRef{RemoteOrigin: "https://" + host + "/acme", GitBranch: "main"}
		ownerOnlyChat := newChat(t, ctx, user.UserID, nil, ownerOnlyRef)
		_, err := client.GetChatDiffFile(ctx, ownerOnlyChat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(ownerOnlyRef))
		sdkErr := requireSDKError(t, err, http.StatusUnprocessableEntity)
		require.Contains(t, sdkErr.Message, "does not name an owner and repository")
		require.Equal(t, ownerOnlyRef.RemoteOrigin, sdkErr.Detail)

		unconfiguredRef := codersdk.DiffStatusRef{RemoteOrigin: "https://unconfigured.example.net/acme/project.git", GitBranch: "main"}
		unconfiguredChat := newChat(t, ctx, user.UserID, nil, unconfiguredRef)
		_, err = client.GetChatDiffFile(ctx, unconfiguredChat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(unconfiguredRef))
		sdkErr = requireSDKError(t, err, http.StatusUnprocessableEntity)
		require.Contains(t, sdkErr.Message, "No git provider is configured")
		require.Equal(t, unconfiguredRef.RemoteOrigin, sdkErr.Detail)

		badPRURL := "https://" + host + "/acme/project/pull/invalid"
		badPRChat := newChat(t, ctx, user.UserID, map[codersdk.DiffStatusRef]string{prOnlyRef: badPRURL}, prOnlyRef)
		_, err = client.GetChatDiffFile(ctx, badPRChat.ID, headSHA, "main.go")
		sdkErr = requireSDKError(t, err, http.StatusUnprocessableEntity)
		require.Equal(t, badPRURL, sdkErr.Detail)
	})

	t.Run("ChatReadScopedToken", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		token, err := client.CreateToken(ctx, codersdk.Me, codersdk.CreateTokenRequest{
			Scopes: []codersdk.APIKeyScope{codersdk.APIKeyScopeChatRead},
		})
		require.NoError(t, err)
		scopedClient := codersdk.NewExperimentalClient(codersdk.New(client.URL, codersdk.WithSessionToken(token.Key)))
		_, err = scopedClient.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", codersdk.WithChatDiffStatusRef(ref))
		sdkErr := requireSDKError(t, err, http.StatusForbidden)
		require.Contains(t, sdkErr.Message, "allow list")
	})

	t.Run("RefreshUsesCallerPermissions", func(t *testing.T) {
		t.Parallel()

		const expiredToken = "expired-git-token"
		for _, tc := range []struct {
			name      string
			scopes    []codersdk.APIKeyScope
			wantToken string
		}{
			{name: "FullAccess", wantToken: refreshedToken},
			{
				name:      "ReadOnlyScope",
				scopes:    []codersdk.APIKeyScope{codersdk.APIKeyScopeChatRead, codersdk.APIKeyScopeUserReadPersonal},
				wantToken: expiredToken,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				caller, callerUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
				callerChat := newChat(t, ctx, callerUser.ID, nil, ref)
				systemCtx := dbauthz.AsSystemRestricted(ctx)
				now := dbtime.Now()
				_, err := db.InsertExternalAuthLink(systemCtx, database.InsertExternalAuthLinkParams{
					ProviderID:        "github-test",
					UserID:            callerUser.ID,
					OAuthAccessToken:  expiredToken,
					OAuthRefreshToken: "stored-refresh-token",
					OAuthExpiry:       now.Add(-time.Hour),
					CreatedAt:         now,
					UpdatedAt:         now,
				})
				require.NoError(t, err)
				if len(tc.scopes) > 0 {
					key, err := caller.CreateToken(ctx, codersdk.Me, codersdk.CreateTokenRequest{Scopes: tc.scopes})
					require.NoError(t, err)
					caller = codersdk.New(caller.URL, codersdk.WithSessionToken(key.Key))
				}

				filePath := "refresh-" + tc.name + ".go"
				_, err = codersdk.NewExperimentalClient(caller).GetChatDiffFile(ctx, callerChat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
				require.NoError(t, err)
				stored, err := db.GetExternalAuthLink(systemCtx, database.GetExternalAuthLinkParams{
					ProviderID: "github-test",
					UserID:     callerUser.ID,
				})
				require.NoError(t, err)
				require.Equal(t, tc.wantToken, stored.OAuthAccessToken)
				mu.Lock()
				defer mu.Unlock()
				require.NotEmpty(t, contentTokens[filePath])
				for _, token := range contentTokens[filePath] {
					require.Equal(t, tc.wantToken, token)
				}
			})
		}
	})

	t.Run("UntrackedRefIsNotFound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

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

	t.Run("InvalidQuery", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, "main.go", codersdk.WithQueryParam("origin", origin))
		requireSDKError(t, err, http.StatusBadRequest)
		_, err = client.GetChatDiffFile(ctx, chat.ID, "main", "main.go", codersdk.WithChatDiffStatusRef(ref))
		requireSDKError(t, err, http.StatusBadRequest)
		for _, filePath := range []string{"../x", "/etc/passwd"} {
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
			{name: "TokenForbidden", path: forbiddenPath, status: http.StatusForbidden},
			{name: "NonUTF8", path: nonUTF8Path, status: http.StatusUnprocessableEntity},
			{name: "LFS", path: lfsPath, status: http.StatusUnprocessableEntity},
			{name: "Submodule", path: submodulePath, status: http.StatusUnprocessableEntity},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, tc.path, codersdk.WithChatDiffStatusRef(ref))
				sdkErr := requireSDKError(t, err, tc.status)
				if tc.path == forbiddenPath {
					require.Contains(t, sdkErr.Message, "denied access to the file")
					require.Contains(t, sdkErr.Message, "your GitHub account has access to the repository")
					require.Contains(t, sdkErr.Message, "relink GitHub under Account settings, External authentication")
				}
			})
		}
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
