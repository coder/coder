package coderd_test

import (
	"database/sql"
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
		gitToken = "test-git-token"
		headSHA  = "0123456789abcdef0123456789abcdef01234567"
		// rateLimitedBranch and rateLimitedPath make the fake GitHub
		// respond 429.
		rateLimitedBranch = "feature/limited"
		rateLimitedPath   = "limited.go"
		missingPath       = "missing.go"
		largePath         = "large.go"
		upstreamErrorPath = "upstream-error.go"
	)

	var (
		mu              sync.Mutex
		contentRequests = map[string]int{}
		githubServer    *httptest.Server
	)
	githubServer = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			case missingPath:
				w.WriteHeader(http.StatusNotFound)
				return
			case largePath:
				_, _ = w.Write(make([]byte, codersdk.ChatDiffFileMaxSize+1))
				return
			case upstreamErrorPath:
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			mu.Lock()
			contentRequests[filePath]++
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
				Regex:        regexp.MustCompile(`^https?://` + regexp.QuoteMeta(host) + `(/.*)?$`),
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
	linkGitHub := func(userID uuid.UUID) {
		_, err := db.InsertExternalAuthLink(dbauthz.AsSystemRestricted(setupCtx), database.InsertExternalAuthLinkParams{
			ProviderID:       "github-test",
			UserID:           userID,
			OAuthAccessToken: gitToken,
			OAuthExpiry:      dbtime.Now().Add(24 * time.Hour),
			CreatedAt:        dbtime.Now(),
			UpdatedAt:        dbtime.Now(),
		})
		require.NoError(t, err)
	}
	newChat := func(ownerID uuid.UUID, pullRequestURLs map[codersdk.DiffStatusRef]string, refs ...codersdk.DiffStatusRef) database.Chat {
		chat := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    user.OrganizationID,
			OwnerID:           ownerID,
			LastModelConfigID: modelConfig.ID,
			Title:             "remote diff file",
		})
		for _, r := range refs {
			pullRequestURL, hasPullRequest := pullRequestURLs[r]
			_, err := db.UpsertChatDiffStatusReference(
				dbauthz.AsSystemRestricted(setupCtx),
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
	linkGitHub(user.UserID)
	chat := newChat(user.UserID, map[codersdk.DiffStatusRef]string{
		forkRef: "https://" + host + "/upstream/project/pull/7",
	}, ref, limitedRef, forkRef)

	// otherChat tracks the same ref as chat for a second owner who has
	// linked GitHub. unlinkedChat's owner has not.
	otherRawClient, otherUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	otherClient := codersdk.NewExperimentalClient(otherRawClient)
	linkGitHub(otherUser.ID)
	otherChat := newChat(otherUser.ID, nil, ref)
	unlinkedRawClient, unlinkedUser := coderdtest.CreateAnotherUser(t, client.Client, user.OrganizationID)
	unlinkedClient := codersdk.NewExperimentalClient(unlinkedRawClient)
	unlinkedChat := newChat(unlinkedUser.ID, nil, ref)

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

	t.Run("CacheIsScopedToChatOwner", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		const filePath = "owner-scoped.go"
		_, err := client.GetChatDiffFile(ctx, chat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		_, err = otherClient.GetChatDiffFile(ctx, otherChat.ID, headSHA, filePath, codersdk.WithChatDiffStatusRef(ref))
		require.NoError(t, err)
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, 2, contentRequests[filePath], "another owner must not be served the first owner's cached read")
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
			client *codersdk.ExperimentalClient
			chatID uuid.UUID
			path   string
			status int
		}{
			{name: "FileMissing", client: client, chatID: chat.ID, path: missingPath, status: http.StatusNotFound},
			{name: "FileTooLarge", client: client, chatID: chat.ID, path: largePath, status: http.StatusRequestEntityTooLarge},
			{name: "UpstreamError", client: client, chatID: chat.ID, path: upstreamErrorPath, status: http.StatusBadGateway},
			{name: "NoExternalAuthToken", client: unlinkedClient, chatID: unlinkedChat.ID, path: "main.go", status: http.StatusForbidden},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				_, err := tc.client.GetChatDiffFile(ctx, tc.chatID, headSHA, tc.path, codersdk.WithChatDiffStatusRef(ref))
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
}
