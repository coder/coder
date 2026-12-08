package gitprovider

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/promoauth"
	"github.com/coder/quartz"
)

// providerOptions holds optional configuration for provider
// construction.
type providerOptions struct {
	clock          quartz.Clock
	logger         slog.Logger
	requestMetrics promoauth.InstrumentedOAuth2Config
}

// Option configures optional behavior for a Provider.
type Option func(*providerOptions)

// WithClock sets the clock used by the provider. Defaults to
// quartz.NewReal() if not provided.
func WithClock(c quartz.Clock) Option {
	return func(o *providerOptions) {
		o.clock = c
	}
}

// WithLogger sets the logger used by the provider. Defaults to a
// logger that discards all output.
func WithLogger(l slog.Logger) Option {
	return func(o *providerOptions) {
		o.logger = l
	}
}

// WithRequestMetrics instruments GitHub API requests using the external auth
// config's request counters. Its Do method must use the HTTP client stored in
// the context under oauth2.HTTPClient, as [promoauth.Config.Do] does.
func WithRequestMetrics(config promoauth.InstrumentedOAuth2Config) Option {
	return func(o *providerOptions) {
		o.requestMetrics = config
	}
}

// PRState is the normalized state of a pull/merge request across
// all providers.
type PRState string

const (
	PRStateOpen   PRState = "open"
	PRStateClosed PRState = "closed"
	PRStateMerged PRState = "merged"
)

// PRRef identifies a pull request on any provider.
type PRRef struct {
	// Owner is the repository owner / project / workspace.
	Owner string
	// Repo is the repository name or slug.
	Repo string
	// Number is the PR number / IID / index.
	Number int
}

// BranchRef identifies a branch in a repository, used for
// branch-to-PR resolution.
type BranchRef struct {
	Owner  string
	Repo   string
	Branch string
}

// FileRef identifies a file at a commit in a repository.
type FileRef struct {
	Owner string
	Repo  string
	SHA   string
	Path  string
}

// FileReader is implemented by providers that support reading a file by commit.
type FileReader interface {
	FetchFileContents(ctx context.Context, token string, ref FileRef) ([]byte, error)
}

// DiffWithHead is implemented by providers that can identify the head of
// a rendered patch. A successful fetch can still omit an unknown head SHA.
type DiffWithHead interface {
	FetchPullRequestDiffWithHead(ctx context.Context, token string, ref PRRef) (diff, headSHA string, err error)
	FetchBranchDiffWithHead(ctx context.Context, token string, ref BranchRef) (diff, headSHA string, err error)
}

var commitSHAPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// IsCommitSHA reports whether s is a full lowercase hex Git commit SHA.
func IsCommitSHA(s string) bool {
	return commitSHAPattern.MatchString(s)
}

var (
	// ErrFileTooLarge indicates a file exceeded the expansion size limit.
	ErrFileTooLarge = xerrors.New("file exceeds expansion size limit")
	// ErrFileNotFound indicates an absent file or a hidden repository.
	ErrFileNotFound = xerrors.New("file not found")
	// ErrUnauthorized indicates the provider denied access to a file.
	ErrUnauthorized = xerrors.New("provider denied access")
	// ErrNotRegularFile indicates a directory or submodule.
	ErrNotRegularFile = xerrors.New("not a regular file")
	// ErrFileStoredInLFS indicates the file contains a Git LFS pointer.
	ErrFileStoredInLFS = xerrors.New("file is stored in Git LFS")
)

// DiffStats summarizes the size of a PR's changes.
type DiffStats struct {
	Additions    int32
	Deletions    int32
	ChangedFiles int32
}

// PRStatus is the complete status of a pull/merge request.
// This is the universal return type that all providers populate.
type PRStatus struct {
	// Title is the PR's title/subject line.
	Title string
	// State is the PR's lifecycle state.
	State PRState
	// Draft indicates the PR is marked as draft/WIP.
	Draft bool
	// HeadSHA is the SHA of the head commit.
	HeadSHA string
	// HeadBranch is the name of the branch containing the PR changes.
	HeadBranch string
	// DiffStats summarizes additions/deletions/files changed.
	DiffStats DiffStats
	// ChangesRequested is a convenience boolean: true if any
	// reviewer's current state is "changes_requested".
	ChangesRequested bool
	// AuthorLogin is the login/username of the PR author.
	AuthorLogin string
	// AuthorAvatarURL is the avatar URL of the PR author.
	AuthorAvatarURL string
	// BaseBranch is the target branch the PR will merge into.
	BaseBranch string
	// PRNumber is the PR number (e.g. 1347).
	PRNumber int
	// Commits is the number of commits in the PR.
	Commits int32
	// Approved is true when at least one reviewer has approved
	// and no reviewer has outstanding changes requested.
	Approved bool
	// ReviewerCount is the number of distinct reviewers who
	// have left a decisive review (approved, changes_requested,
	// or dismissed).
	ReviewerCount int32
	// FetchedAt is when this status was fetched.
	FetchedAt time.Time
}

// trailingPunctuation is the set of characters stripped from the right
// of a raw URL before parsing it as a pull request URL.
const trailingPunctuation = "),;."

// MaxDiffSize is the maximum number of bytes read from a diff
// response. Diffs exceeding this limit are rejected with
// ErrDiffTooLarge.
const MaxDiffSize = 4 << 20 // 4 MiB

// RateLimitPadding is added to rate-limit retry times to guard
// against over-consumption of request quotas.
const RateLimitPadding = 5 * time.Minute

// ErrDiffTooLarge is returned when a diff exceeds MaxDiffSize.
var ErrDiffTooLarge = xerrors.Errorf("diff exceeds maximum size of %d bytes", MaxDiffSize)

// Provider defines the interface that all Git hosting providers
// implement. Each method is designed to minimize API round-trips
// for the specific provider.
type Provider interface {
	// FetchPullRequestStatus retrieves the complete status of a
	// pull request in the minimum number of API calls for this
	// provider.
	FetchPullRequestStatus(ctx context.Context, token string, ref PRRef) (*PRStatus, error)

	// ResolveBranchPullRequest finds the open PR (if any) for
	// the given branch. Returns nil, nil if no open PR exists.
	ResolveBranchPullRequest(ctx context.Context, token string, ref BranchRef) (*PRRef, error)

	// FetchPullRequestDiff returns the raw unified diff for a
	// pull request. This uses the PR's actual base branch (which
	// may differ from the repo default branch, e.g. a PR
	// targeting "staging" instead of "main"), so it matches what
	// the provider shows on the PR's "Files changed" tab.
	// Returns ErrDiffTooLarge if the diff exceeds MaxDiffSize.
	FetchPullRequestDiff(ctx context.Context, token string, ref PRRef) (string, error)

	// FetchBranchDiff returns the diff of a branch compared
	// against the repository's default branch. This is the
	// fallback when no pull request exists yet (e.g. the agent
	// pushed a branch but hasn't opened a PR). Returns
	// ErrDiffTooLarge if the diff exceeds MaxDiffSize.
	FetchBranchDiff(ctx context.Context, token string, ref BranchRef) (string, error)

	// ParseRepositoryOrigin parses a remote origin URL (HTTPS
	// or SSH) into owner and repo components, returning the
	// normalized HTTPS URL. Returns false if the URL does not
	// match this provider.
	ParseRepositoryOrigin(raw string) (owner, repo, normalizedOrigin string, ok bool)

	// ParsePullRequestURL parses a pull request URL into a
	// PRRef. Returns false if the URL does not match this
	// provider.
	ParsePullRequestURL(raw string) (PRRef, bool)

	// NormalizePullRequestURL normalizes a pull request URL,
	// stripping trailing punctuation, query strings, and
	// fragments. Returns empty string if the URL does not
	// match this provider.
	NormalizePullRequestURL(raw string) string

	// BuildBranchURL constructs a URL to view a branch on
	// the provider's web UI.
	BuildBranchURL(owner, repo, branch string) string

	// BuildRepositoryURL constructs a URL to view a repository
	// on the provider's web UI.
	BuildRepositoryURL(owner, repo string) string

	// BuildPullRequestURL constructs a URL to view a pull
	// request on the provider's web UI.
	BuildPullRequestURL(ref PRRef) string
}

// New creates a Provider for the given provider type and API base
// URL. Returns (nil, nil) for unsupported provider types and a
// non-nil error if construction fails.
func New(providerType string, apiBaseURL string, httpClient *http.Client, opts ...Option) (Provider, error) {
	o := providerOptions{}
	for _, opt := range opts {
		opt(&o)
	}
	if o.clock == nil {
		o.clock = quartz.NewReal()
	}

	switch providerType {
	case "github":
		return newGitHub(apiBaseURL, httpClient, o.clock, o.requestMetrics)
	case "gitlab":
		return newGitLab(apiBaseURL, httpClient, o.clock, o.logger)
	default:
		// Other providers (bitbucket-cloud, etc.) will be
		// added here as they are implemented.
		return nil, nil //nolint:nilnil // nil provider means unsupported type, not an error
	}
}

// parseRetryAfter returns a positive Retry-After in seconds, falling back to
// resetHeader when remainingHeader is "0". Returns zero if neither supplies a
// delay. Delays from resetHeader can be negative.
func parseRetryAfter(h http.Header, resetHeader, remainingHeader string, clk quartz.Clock) time.Duration {
	// Retry-After header: seconds until retry.
	if ra := h.Get("Retry-After"); ra != "" {
		if secs, err := strconv.Atoi(ra); err == nil && secs > 0 {
			return time.Duration(secs) * time.Second
		}
	}

	// A reset header alone does not show that the provider's API rate limit
	// is exhausted.
	if h.Get(remainingHeader) != "0" {
		return 0
	}

	// Reset header: unix timestamp. We compute the duration from now
	// according to the caller's clock.
	if reset := h.Get(resetHeader); reset != "" {
		if ts, err := strconv.ParseInt(reset, 10, 64); err == nil {
			return time.Unix(ts, 0).Sub(clk.Now())
		}
	}
	return 0
}

// isRateLimitStatus reports whether status can indicate
// the provider's API rate limit.
func isRateLimitStatus(status int) bool {
	return status == http.StatusForbidden || status == http.StatusTooManyRequests
}

// checkRateLimitError returns a *RateLimitError for 403 or 429 when
// parseRetryAfter finds a positive delay. A nil resp returns nil.
func checkRateLimitError(resp *http.Response, clk quartz.Clock, resetHeader, remainingHeader string) error {
	if resp == nil {
		return nil
	}
	if !isRateLimitStatus(resp.StatusCode) {
		return nil
	}
	retryAfter := parseRetryAfter(resp.Header, resetHeader, remainingHeader, clk)
	if retryAfter <= 0 {
		return nil
	}
	// Add retryAfter and RateLimitPadding to time.Time separately rather than
	// summing them as time.Duration; a retryAfter near math.MaxInt64 would
	// overflow the duration sum and schedule RetryAfter in the past.
	return &RateLimitError{RetryAfter: clk.Now().Add(retryAfter).Add(RateLimitPadding)}
}

// clampToInt32 saturates n to the int32 range used by the
// database count columns.
func clampToInt32(n int64) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	if n < math.MinInt32 {
		return math.MinInt32
	}
	return int32(n)
}

// countDiffLines counts added and deleted lines in a unified diff. It excludes
// file header lines such as +++ b/file and --- a/file.
func countDiffLines(diff string) (additions, deletions int32) {
	for _, line := range strings.Split(diff, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			additions++
		} else if strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---") {
			deletions++
		}
	}
	return additions, deletions
}

// RejectedError indicates an HTTP 403 or 429 without a usable retry time.
// It keeps only diagnostic text so it can never wrap a RateLimitError.
type RejectedError string

func (e RejectedError) Error() string {
	return string(e)
}

// UnauthorizedError indicates an HTTP 401: the provider rejected the access
// token, for example because the user revoked the OAuth authorization. The
// user must reauthenticate with the provider.
type UnauthorizedError string

func (e UnauthorizedError) Error() string {
	return string(e)
}

// rejectedOrOriginal returns err's text as an UnauthorizedError for a 401,
// as a RejectedError for a rate-limit status, or err otherwise. Call it after
// checkRateLimitError returns nil.
func rejectedOrOriginal(resp *http.Response, err error) error {
	if resp != nil && resp.StatusCode == http.StatusUnauthorized {
		return UnauthorizedError(err.Error())
	}
	if resp != nil && isRateLimitStatus(resp.StatusCode) {
		return RejectedError(err.Error())
	}
	return err
}

// RateLimitError indicates the git provider's API rate limit was hit.
type RateLimitError struct {
	RetryAfter time.Time
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited until %s", e.RetryAfter.Format(time.RFC3339))
}
