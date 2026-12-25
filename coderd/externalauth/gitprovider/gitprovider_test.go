package gitprovider_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/externalauth/gitprovider"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestRejectedResponses(t *testing.T) {
	t.Parallel()

	pull := gitprovider.PRRef{Owner: "org", Repo: "repo", Number: 1}
	branch := gitprovider.BranchRef{Owner: "org", Repo: "repo", Branch: "feature"}
	now := time.Date(2026, 5, 25, 12, 0, 0, 0, time.UTC)
	for _, endpoint := range []struct {
		name         string
		providerType string
		message      string
		fetch        func(context.Context, gitprovider.Provider) error
	}{
		{
			name:         "GitHubJSON",
			providerType: "github",
			message:      "github request failed with status",
			fetch: func(ctx context.Context, provider gitprovider.Provider) error {
				_, err := provider.FetchPullRequestStatus(ctx, "test-token", pull)
				return err
			},
		},
		{
			name:         "GitHubDiff",
			providerType: "github",
			message:      "github diff request failed with status",
			fetch: func(ctx context.Context, provider gitprovider.Provider) error {
				_, err := provider.FetchPullRequestDiff(ctx, "test-token", pull)
				return err
			},
		},
		{
			name:         "GitHubBlob",
			providerType: "github",
			message:      "github request failed with status",
			fetch: func(ctx context.Context, provider gitprovider.Provider) error {
				fetcher, ok := provider.(gitprovider.BlobFetcher)
				if !ok {
					return xerrors.New("provider cannot fetch blobs")
				}
				_, err := fetcher.FetchTextBlob(ctx, "test-token", "org", "repo", "abcdef1")
				return err
			},
		},
		{
			name:         "GitLabPullRequestDiff",
			providerType: "gitlab",
			message:      "gitlab get merge request raw diffs: unexpected status",
			fetch: func(ctx context.Context, provider gitprovider.Provider) error {
				_, err := provider.FetchPullRequestDiff(ctx, "test-token", pull)
				return err
			},
		},
		{
			name:         "GitLabBranchDiff",
			providerType: "gitlab",
			message:      "gitlab compare branches: unexpected status",
			fetch: func(ctx context.Context, provider gitprovider.Provider) error {
				_, err := provider.FetchBranchDiff(ctx, "test-token", branch)
				return err
			},
		},
	} {
		t.Run(endpoint.name, func(t *testing.T) {
			t.Parallel()

			headerPrefix := ""
			if endpoint.providerType == "github" {
				headerPrefix = "X-"
			}
			remainingHeader := headerPrefix + "Ratelimit-Remaining"
			resetHeader := headerPrefix + "Ratelimit-Reset"

			for _, response := range []struct {
				name             string
				status           int
				headers          http.Header
				readError        bool
				wantRejected     bool
				wantUnauthorized bool
				retryDelay       time.Duration
			}{
				{
					name:   "ResetHeader",
					status: http.StatusForbidden,
					headers: http.Header{
						remainingHeader: {"0"},
						resetHeader:     {fmt.Sprint(now.Add(30 * time.Minute).Unix())},
					},
					retryDelay: 30 * time.Minute,
				},
				{
					name:       "RetryAfter",
					status:     http.StatusTooManyRequests,
					headers:    http.Header{"Retry-After": {"120"}},
					retryDelay: 2 * time.Minute,
				},
				{
					name:         "Forbidden",
					status:       http.StatusForbidden,
					wantRejected: true,
				},
				{
					name:         "ForbiddenReadFailure",
					status:       http.StatusForbidden,
					readError:    true,
					wantRejected: true,
				},
				{
					name:         "TooManyRequests",
					status:       http.StatusTooManyRequests,
					wantRejected: true,
				},
				{
					name:         "TooManyRequestsReadFailure",
					status:       http.StatusTooManyRequests,
					readError:    true,
					wantRejected: true,
				},
				{
					name:             "Unauthorized",
					status:           http.StatusUnauthorized,
					wantUnauthorized: true,
				},
				{
					name:   "OtherError",
					status: http.StatusInternalServerError,
				},
			} {
				t.Run(response.name, func(t *testing.T) {
					t.Parallel()

					clock := quartz.NewMock(t)
					clock.Set(now)

					// GitLab needs a project lookup before comparing branches.
					transport := testutil.RoundTripperFunc(func(req *http.Request) (*http.Response, error) {
						if strings.HasSuffix(req.URL.Path, "/projects/org/repo") {
							return &http.Response{
								StatusCode: http.StatusOK,
								Header:     http.Header{"Content-Type": {"application/json"}},
								Body:       io.NopCloser(strings.NewReader(`{"default_branch":"main"}`)),
								Request:    req,
							}, nil
						}

						var body io.Reader = strings.NewReader("permission denied")
						if response.readError {
							body = iotest.ErrReader(xerrors.New("read failed"))
						}

						// Every response reports requests remaining and a
						// future reset, which is not a rate limit on its own.
						headers := http.Header{
							remainingHeader: {"4990"},
							resetHeader:     {fmt.Sprint(now.Add(time.Hour).Unix())},
						}
						maps.Copy(headers, response.headers)

						return &http.Response{
							StatusCode: response.status,
							Header:     headers,
							Body:       io.NopCloser(body),
							Request:    req,
						}, nil
					})
					client := &http.Client{Transport: transport}
					provider, err := gitprovider.New(endpoint.providerType, "https://provider.example", client, gitprovider.WithClock(clock))
					require.NoError(t, err)

					wantMessage := fmt.Sprintf("%s %d", endpoint.message, response.status)
					if !response.readError {
						wantMessage += ": permission denied"
					}

					err = endpoint.fetch(testutil.Context(t, testutil.WaitShort), provider)

					require.Error(t, err)
					rateLimit, rateLimited := errors.AsType[*gitprovider.RateLimitError](err)
					if response.retryDelay > 0 {
						require.True(t, rateLimited)

						wantRetryAfter := now.Add(response.retryDelay + gitprovider.RateLimitPadding)
						require.Equal(t, wantRetryAfter, rateLimit.RetryAfter)
						return
					}

					require.False(t, rateLimited)
					unauthorized, isUnauthorized := errors.AsType[gitprovider.UnauthorizedError](err)
					require.Equal(t, response.wantUnauthorized, isUnauthorized)
					if isUnauthorized {
						require.Equal(t, wantMessage, unauthorized.Error())
						return
					}
					rejected, isRejected := errors.AsType[gitprovider.RejectedError](err)
					require.Equal(t, response.wantRejected, isRejected)
					if isRejected {
						require.Equal(t, wantMessage, rejected.Error())
					} else {
						require.ErrorContains(t, err, wantMessage)
					}
				})
			}
		})
	}
}
