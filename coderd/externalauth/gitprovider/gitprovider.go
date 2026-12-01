package gitprovider

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/quartz"
)

// providerOptions holds optional configuration for provider
// construction.
type providerOptions struct {
	clock  quartz.Clock
	logger slog.Logger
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
	// SHA is the full commit SHA to read the file at.
	SHA string
	// Path is the file path relative to the repository root.
	Path string
}

// Diff is a unified diff and its head commit.
type Diff struct {
	Contents string
	// HeadSHA is the head commit of the diff. Callers read the new side
	// of each file at this commit. It is empty when the provider does
	// not report it.
	HeadSHA string
}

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

// MaxFileSize is the largest file, in bytes, that FetchFileContents
// returns.
const MaxFileSize = codersdk.ChatDiffFileMaxSize

var commitSHAPattern = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// IsCommitSHA reports whether s is a full lowercase hex SHA-1 or
// SHA-256 commit SHA.
func IsCommitSHA(s string) bool {
	return commitSHAPattern.MatchString(s)
}

// ErrDiffTooLarge is returned when a diff exceeds MaxDiffSize.
var ErrDiffTooLarge = xerrors.Errorf("diff exceeds maximum size of %d bytes", MaxDiffSize)

var (
	// ErrFileTooLarge is returned when a file exceeds MaxFileSize.
	ErrFileTooLarge = xerrors.Errorf("file exceeds maximum size of %d bytes", MaxFileSize)
	// ErrFileNotFound is returned when a file does not exist at the
	// requested commit. Providers also report not found when the
	// token cannot read the repository.
	ErrFileNotFound = xerrors.New("file not found")
	// ErrUnauthorized is returned when the provider rejects the token.
	ErrUnauthorized = xerrors.New("provider rejected the token")
	// ErrFileStoredInLFS is returned when a file is a Git LFS
	// pointer. Expanding context in LFS files is not supported.
	ErrFileStoredInLFS = xerrors.New("file is stored in Git LFS")
	// ErrNotRegularFile is returned when the path is a submodule or
	// directory.
	ErrNotRegularFile = xerrors.New("path is not a regular file")
	// ErrFileContentsUnsupported is returned by providers that do
	// not implement FetchFileContents.
	ErrFileContentsUnsupported = xerrors.New("provider does not support reading file contents")
)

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
	FetchPullRequestDiff(ctx context.Context, token string, ref PRRef) (Diff, error)

	// FetchBranchDiff returns the diff of a branch compared
	// against the repository's default branch. This is the
	// fallback when no pull request exists yet (e.g. the agent
	// pushed a branch but hasn't opened a PR). Returns
	// ErrDiffTooLarge if the diff exceeds MaxDiffSize.
	FetchBranchDiff(ctx context.Context, token string, ref BranchRef) (Diff, error)

	// FetchFileContents returns the contents of a file at a commit.
	// Returns ErrFileNotFound if the file does not exist or the token
	// cannot read the repository, ErrUnauthorized if the provider
	// rejects the token, ErrFileTooLarge if it exceeds MaxFileSize,
	// ErrFileStoredInLFS for Git LFS pointers, ErrNotRegularFile if the
	// path is a submodule or directory, and ErrFileContentsUnsupported
	// if the provider cannot read files.
	FetchFileContents(ctx context.Context, token string, ref FileRef) ([]byte, error)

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
		return newGitHub(apiBaseURL, httpClient, o.clock)
	case "gitlab":
		return newGitLab(apiBaseURL, httpClient, o.clock, o.logger)
	default:
		// Other providers (bitbucket-cloud, etc.) will be
		// added here as they are implemented.
		return nil, nil //nolint:nilnil // nil provider means unsupported type, not an error
	}
}

// parseRetryAfter returns the Retry-After header as a duration. It
// returns zero when the header is missing or not integer seconds.
func parseRetryAfter(h http.Header) time.Duration {
	if secs, err := strconv.Atoi(h.Get("Retry-After")); err == nil {
		return time.Duration(secs) * time.Second
	}
	return 0
}

// parseRateLimitReset returns the time until the unix timestamp in the
// resetHeader header, measured on clk. It returns zero when the header
// is missing or invalid, and a negative duration for a past reset.
func parseRateLimitReset(h http.Header, resetHeader string, clk quartz.Clock) time.Duration {
	if ts, err := strconv.ParseInt(h.Get(resetHeader), 10, 64); err == nil {
		return time.Unix(ts, 0).Sub(clk.Now())
	}
	return 0
}

// rateLimitHeaders names a provider's rate limit headers. The Reset
// header holds a unix time.
type rateLimitHeaders struct {
	Reset     string
	Remaining string
}

var (
	githubRateLimitHeaders = rateLimitHeaders{Reset: "X-Ratelimit-Reset", Remaining: "X-Ratelimit-Remaining"}
	gitlabRateLimitHeaders = rateLimitHeaders{Reset: "RateLimit-Reset", Remaining: "RateLimit-Remaining"}
)

// minRateLimitWait is the wait when a rate limit response has no usable
// retry time. GitHub documents waiting at least a minute.
const minRateLimitWait = time.Minute

// maxErrorBodySize bounds how much of an error response body is read.
const maxErrorBodySize = 8192

// checkRateLimitError returns a *RateLimitError when resp is a rate
// limit: any 429, or a 403 with Retry-After, a remaining count of 0, or
// a body that mentions a rate limit. Providers send the reset header on
// every response, so other 403s are permission errors. The wait follows
// GitHub's rule: Retry-After, else the reset when no requests remain,
// else at least minRateLimitWait. resp's body stays readable.
func checkRateLimitError(resp *http.Response, clk quartz.Clock, headers rateLimitHeaders) error {
	if resp == nil {
		return nil
	}
	hasRetryAfter := resp.Header.Get("Retry-After") != ""
	exhausted := resp.Header.Get(headers.Remaining) == "0"
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
	case http.StatusForbidden:
		if !hasRetryAfter && !exhausted && !bodyMentionsRateLimit(resp) {
			return nil
		}
	default:
		return nil
	}
	wait := parseRetryAfter(resp.Header)
	// The reset is for the primary quota, which is the limit only when
	// no requests remain.
	if wait <= 0 && exhausted {
		wait = parseRateLimitReset(resp.Header, headers.Reset, clk)
	}
	if wait <= 0 {
		// Also reached when the reset sent with remaining 0 is already
		// past.
		return &RateLimitError{RetryAfter: clk.Now().Add(minRateLimitWait + RateLimitPadding), Estimated: true}
	}
	return &RateLimitError{RetryAfter: clk.Now().Add(wait + RateLimitPadding)}
}

// bodyMentionsRateLimit reports whether the start of resp's body
// mentions a rate limit, and restores the body for later reads.
func bodyMentionsRateLimit(resp *http.Response) bool {
	head, err := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodySize))
	resp.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), resp.Body), resp.Body}
	// A read error keeps the bytes read so far, so check those. A body
	// that cannot be read at all counts as a permission error.
	_ = err
	return bytes.Contains(bytes.ToLower(head), []byte("rate limit"))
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

// RateLimitError indicates the git provider's API rate limit was hit.
type RateLimitError struct {
	RetryAfter time.Time
	// Estimated is set when the provider sent no usable retry time and
	// RetryAfter is the documented minimum wait.
	Estimated bool
}

func (e *RateLimitError) Error() string {
	return fmt.Sprintf("rate limited until %s", e.RetryAfter.Format(time.RFC3339))
}
