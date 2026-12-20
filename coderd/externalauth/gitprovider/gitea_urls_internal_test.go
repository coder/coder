package gitprovider

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func giteaURLsForTest(t *testing.T, base string) giteaURLs {
	t.Helper()
	urls, err := newGiteaURLs(base)
	require.NoError(t, err)
	return urls
}

func TestGiteaInvalidAPIBaseURL(t *testing.T) {
	t.Parallel()

	_, err := newGiteaURLs("git.example.com/api/v1")
	require.ErrorContains(t, err, "invalid gitea api base url")
}

func TestGiteaParseRepositoryOrigin(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name             string
		apiBaseURL       string
		raw              string
		expectOK         bool
		expectOwner      string
		expectRepo       string
		expectNormalized string
	}{
		{
			name:             "HTTPS",
			raw:              "https://git.example.com/coder/coder.git",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://git.example.com/coder/coder",
		},
		{
			name:             "HTTPWithPortAndTrailingSlash",
			apiBaseURL:       "http://git.example.com:3000/api/v1",
			raw:              "http://git.example.com:3000/coder/coder/",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "http://git.example.com:3000/coder/coder",
		},
		{
			name:             "SCPStyleSSH",
			raw:              "git@git.example.com:coder/coder.git",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://git.example.com/coder/coder",
		},
		{
			// Self-hosted instances commonly serve SSH on a port other
			// than 22, which is not part of the web host.
			name:             "SSHURLWithCustomPort",
			raw:              "ssh://git@git.example.com:2222/coder/coder.git",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://git.example.com/coder/coder",
		},
		{
			name:             "Subpath",
			apiBaseURL:       "https://example.com/forgejo/api/v1",
			raw:              "https://example.com/forgejo/coder/coder.git",
			expectOK:         true,
			expectOwner:      "coder",
			expectRepo:       "coder",
			expectNormalized: "https://example.com/forgejo/coder/coder",
		},
		{
			name:       "SubpathMissing",
			apiBaseURL: "https://example.com/forgejo/api/v1",
			raw:        "https://example.com/coder/coder.git",
		},
		{
			name: "OtherHost",
			raw:  "https://github.example.com/coder/coder.git",
		},
		{
			// Gitea has no nested groups, so a third path segment is
			// not a repository root.
			name: "TooManySegments",
			raw:  "https://git.example.com/coder/coder/src/branch/main",
		},
		{
			name: "OwnerOnly",
			raw:  "https://git.example.com/coder",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			apiBaseURL := tt.apiBaseURL
			if apiBaseURL == "" {
				apiBaseURL = "https://git.example.com/api/v1"
			}
			gp := giteaURLsForTest(t, apiBaseURL)
			owner, repo, normalized, ok := gp.ParseRepositoryOrigin(tt.raw)
			require.Equal(t, tt.expectOK, ok)
			assert.Equal(t, tt.expectOwner, owner)
			assert.Equal(t, tt.expectRepo, repo)
			assert.Equal(t, tt.expectNormalized, normalized)
		})
	}
}

func TestGiteaPullRequestURLs(t *testing.T) {
	t.Parallel()
	gp := giteaURLsForTest(t, "https://example.com/gitea/api/v1/")

	tests := []struct {
		name             string
		raw              string
		expectRef        PRRef
		expectOK         bool
		expectNormalized string
	}{
		{
			name:             "Plain",
			raw:              "https://example.com/gitea/coder/coder/pulls/42",
			expectRef:        PRRef{Owner: "coder", Repo: "coder", Number: 42},
			expectOK:         true,
			expectNormalized: "https://example.com/gitea/coder/coder/pulls/42",
		},
		{
			name:             "FilesTabQueryAndPunctuation",
			raw:              "https://example.com/gitea/coder/coder/pulls/42/files?style=split#diff).",
			expectRef:        PRRef{Owner: "coder", Repo: "coder", Number: 42},
			expectOK:         true,
			expectNormalized: "https://example.com/gitea/coder/coder/pulls/42",
		},
		{
			// GitHub-style /pull/ paths are issues or 404s on Gitea.
			name: "GitHubStylePath",
			raw:  "https://example.com/gitea/coder/coder/pull/42",
		},
		{
			name: "IssueURL",
			raw:  "https://example.com/gitea/coder/coder/issues/42",
		},
		{
			name: "ZeroIndex",
			raw:  "https://example.com/gitea/coder/coder/pulls/0",
		},
		{
			name: "OtherHost",
			raw:  "https://gitea.com/coder/coder/pulls/42",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ref, ok := gp.ParsePullRequestURL(strings.TrimRight(tt.raw, ")."))
			require.Equal(t, tt.expectOK, ok)
			assert.Equal(t, tt.expectRef, ref)
			assert.Equal(t, tt.expectNormalized, gp.NormalizePullRequestURL(tt.raw))
		})
	}
}

func TestGiteaBuildURLs(t *testing.T) {
	t.Parallel()
	gp := giteaURLsForTest(t, "")

	assert.Equal(t, "https://gitea.com/coder/coder", gp.BuildRepositoryURL("coder", "coder"))
	assert.Equal(t, "https://gitea.com/coder/coder/src/branch/feat/new%20thing", gp.BuildBranchURL("coder", "coder", "feat/new thing"))
	assert.Equal(t, "https://gitea.com/coder/coder/pulls/7", gp.BuildPullRequestURL(PRRef{Owner: "coder", Repo: "coder", Number: 7}))
	assert.Empty(t, gp.BuildBranchURL("coder", "coder", ""))
	assert.Empty(t, gp.BuildPullRequestURL(PRRef{Owner: "coder", Repo: "coder"}))
	assert.Equal(t, "https://gitea.com/api/v1/repos/coder/my%20repo", gp.repoAPIURL("coder", "my repo"))
}
