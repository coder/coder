package cli_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"database/sql/driver"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
	"golang.org/x/xerrors"
	"gopkg.in/yaml.v3"
	"tailscale.com/derp/derphttp"
	"tailscale.com/types/key"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/buildinfo"
	"github.com/coder/coder/v2/cli"
	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/cli/config"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/telemetry"
	"github.com/coder/coder/v2/coderd/userpassword"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/cryptorand"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/pty/ptytest"
	"github.com/coder/coder/v2/tailnet/tailnettest"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/coder/v2/testutil/expecter"
	"github.com/coder/serpent"
)

func dbArg(t *testing.T) string {
	dbURL, err := dbtestutil.Open(t)
	require.NoError(t, err)
	return "--postgres-url=" + dbURL
}

func TestReadExternalAuthProvidersFromEnv(t *testing.T) {
	t.Parallel()
	t.Run("Valid", func(t *testing.T) {
		t.Parallel()
		providers, err := cli.ReadExternalAuthProvidersFromEnv([]string{
			"CODER_EXTERNAL_AUTH_0_ID=1",
			"CODER_EXTERNAL_AUTH_0_TYPE=gitlab",
			"CODER_EXTERNAL_AUTH_1_ID=2",
			"CODER_EXTERNAL_AUTH_1_CLIENT_ID=sid",
			"CODER_EXTERNAL_AUTH_1_CLIENT_SECRET=hunter12",
			"CODER_EXTERNAL_AUTH_1_TOKEN_URL=google.com",
			"CODER_EXTERNAL_AUTH_1_VALIDATE_URL=bing.com",
			"CODER_EXTERNAL_AUTH_1_REDIRECT_URL=coder.com",
			"CODER_EXTERNAL_AUTH_1_REVOKE_URL=revoke.url",
			"CODER_EXTERNAL_AUTH_1_SCOPES=repo:read repo:write",
			"CODER_EXTERNAL_AUTH_1_NO_REFRESH=true",
			"CODER_EXTERNAL_AUTH_1_DISPLAY_NAME=Google",
			"CODER_EXTERNAL_AUTH_1_DISPLAY_ICON=/icon/google.svg",
		})
		require.NoError(t, err)
		require.Len(t, providers, 2)

		// Validate the first provider.
		assert.Equal(t, "1", providers[0].ID)
		assert.Equal(t, "gitlab", providers[0].Type)
		assert.Equal(t, "", providers[0].RevokeURL)

		// Validate the second provider.
		assert.Equal(t, "2", providers[1].ID)
		assert.Equal(t, "sid", providers[1].ClientID)
		assert.Equal(t, "hunter12", providers[1].ClientSecret)
		assert.Equal(t, "google.com", providers[1].TokenURL)
		assert.Equal(t, "bing.com", providers[1].ValidateURL)
		assert.Equal(t, "coder.com", providers[1].RedirectURL)
		assert.Equal(t, "revoke.url", providers[1].RevokeURL)
		assert.Equal(t, []string{"repo:read", "repo:write"}, providers[1].Scopes)
		assert.Equal(t, true, providers[1].NoRefresh)
		assert.Equal(t, "Google", providers[1].DisplayName)
		assert.Equal(t, "/icon/google.svg", providers[1].DisplayIcon)
	})

	// Regression test: when more than 10 providers are configured the
	// previous lexicographic sort placed PROVIDER_10 between PROVIDER_1
	// and PROVIDER_2 and the parser failed with "provider num skipped".
	t.Run("MoreThan10Providers", func(t *testing.T) {
		t.Parallel()
		const count = 12
		environ := make([]string, 0, count*2)
		for i := 0; i < count; i++ {
			environ = append(environ,
				fmt.Sprintf("CODER_EXTERNAL_AUTH_%d_ID=id-%d", i, i),
				fmt.Sprintf("CODER_EXTERNAL_AUTH_%d_TYPE=type-%d", i, i),
			)
		}
		providers, err := cli.ReadExternalAuthProvidersFromEnv(environ)
		require.NoError(t, err)
		require.Len(t, providers, count)
		for i := 0; i < count; i++ {
			assert.Equal(t, fmt.Sprintf("id-%d", i), providers[i].ID)
			assert.Equal(t, fmt.Sprintf("type-%d", i), providers[i].Type)
		}
	})
}

func TestReadExternalAuthProvidersFromEnv_APIBaseURL(t *testing.T) {
	t.Parallel()
	providers, err := cli.ReadExternalAuthProvidersFromEnv([]string{
		"CODER_EXTERNAL_AUTH_0_TYPE=github",
		"CODER_EXTERNAL_AUTH_0_CLIENT_ID=xxx",
		"CODER_EXTERNAL_AUTH_0_API_BASE_URL=https://ghes.corp.com/api/v3",
	})
	require.NoError(t, err)
	require.Len(t, providers, 1)
	assert.Equal(t, "https://ghes.corp.com/api/v3", providers[0].APIBaseURL)
}

func TestReadExternalAuthProvidersFromEnv_APIBaseURLDefault(t *testing.T) {
	t.Parallel()
	providers, err := cli.ReadExternalAuthProvidersFromEnv([]string{
		"CODER_EXTERNAL_AUTH_0_TYPE=github",
		"CODER_EXTERNAL_AUTH_0_CLIENT_ID=xxx",
	})
	require.NoError(t, err)
	require.Len(t, providers, 1)
	assert.Equal(t, "", providers[0].APIBaseURL)
}

// TestReadGitAuthProvidersFromEnv ensures that the deprecated `CODER_GITAUTH_`
// environment variables are still supported.
func TestReadGitAuthProvidersFromEnv(t *testing.T) {
	t.Parallel()
	t.Run("Empty", func(t *testing.T) {
		t.Parallel()
		providers, err := cli.ReadExternalAuthProvidersFromEnv([]string{
			"HOME=/home/frodo",
		})
		require.NoError(t, err)
		require.Empty(t, providers)
	})
	t.Run("InvalidKey", func(t *testing.T) {
		t.Parallel()
		providers, err := cli.ReadExternalAuthProvidersFromEnv([]string{
			"CODER_GITAUTH_XXX=invalid",
		})
		require.Error(t, err, "providers: %+v", providers)
		require.Empty(t, providers)
	})
	t.Run("SkipKey", func(t *testing.T) {
		t.Parallel()
		providers, err := cli.ReadExternalAuthProvidersFromEnv([]string{
			"CODER_GITAUTH_0_ID=invalid",
			"CODER_GITAUTH_2_ID=invalid",
		})
		require.Error(t, err, "%+v", providers)
		require.Empty(t, providers)
	})
	t.Run("Valid", func(t *testing.T) {
		t.Parallel()
		providers, err := cli.ReadExternalAuthProvidersFromEnv([]string{
			"CODER_GITAUTH_0_ID=1",
			"CODER_GITAUTH_0_TYPE=gitlab",
			"CODER_GITAUTH_1_ID=2",
			"CODER_GITAUTH_1_CLIENT_ID=sid",
			"CODER_GITAUTH_1_CLIENT_SECRET=hunter12",
			"CODER_GITAUTH_1_TOKEN_URL=google.com",
			"CODER_GITAUTH_1_VALIDATE_URL=bing.com",
			"CODER_GITAUTH_1_REDIRECT_URL=coder.com",
			"CODER_GITAUTH_1_SCOPES=repo:read repo:write",
			"CODER_GITAUTH_1_NO_REFRESH=true",
		})
		require.NoError(t, err)
		require.Len(t, providers, 2)

		// Validate the first provider.
		assert.Equal(t, "1", providers[0].ID)
		assert.Equal(t, "gitlab", providers[0].Type)

		// Validate the second provider.
		assert.Equal(t, "2", providers[1].ID)
		assert.Equal(t, "sid", providers[1].ClientID)
		assert.Equal(t, "hunter12", providers[1].ClientSecret)
		assert.Equal(t, "google.com", providers[1].TokenURL)
		assert.Equal(t, "bing.com", providers[1].ValidateURL)
		assert.Equal(t, "coder.com", providers[1].RedirectURL)
		assert.Equal(t, []string{"repo:read", "repo:write"}, providers[1].Scopes)
		assert.Equal(t, true, providers[1].NoRefresh)
	})
}

func TestServer(t *testing.T) {
	t.Parallel()

	t.Run("BuiltinPostgres", func(t *testing.T) {
		t.Parallel()
		if testing.Short() {
			t.SkipNow()
		}

		inv, cfg := clitest.New(t,
			"server",
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://example.com",
			"--cache-dir", t.TempDir(),
		)

		const superDuperLong = testutil.WaitSuperLong * 3
		ctx := testutil.Context(t, superDuperLong)
		startIgnoringPostgresQueryCancel(t, inv.WithContext(ctx))

		//nolint:gocritic // Embedded postgres take a while to fire up.
		require.Eventually(t, func() bool {
			rawURL, err := cfg.URL().Read()
			return err == nil && rawURL != ""
		}, superDuperLong, testutil.IntervalFast, "failed to get access URL")
	})
	t.Run("EphemeralDeployment", func(t *testing.T) {
		t.Parallel()
		if testing.Short() {
			t.SkipNow()
		}

		inv, _ := clitest.New(t,
			"server",
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://example.com",
			"--ephemeral",
		)
		stdout := expecter.NewAttachedToInvocation(t, inv)

		// Embedded postgres takes a while to fire up.
		const superDuperLong = testutil.WaitSuperLong * 3
		ctx, cancelFunc := context.WithCancel(testutil.Context(t, superDuperLong))
		errCh := make(chan error, 1)
		go func() {
			errCh <- inv.WithContext(ctx).Run()
		}()
		matchCh1 := make(chan string, 1)
		go func() {
			matchCh1 <- stdout.ExpectMatch(ctx, "Using an ephemeral deployment directory")
		}()
		select {
		case err := <-errCh:
			require.NoError(t, err)
		case <-matchCh1:
			// OK!
		}
		rootDirLine := stdout.ReadLine(ctx)
		rootDir := strings.TrimPrefix(rootDirLine, "Using an ephemeral deployment directory")
		rootDir = strings.TrimSpace(rootDir)
		rootDir = strings.TrimPrefix(rootDir, "(")
		rootDir = strings.TrimSuffix(rootDir, ")")
		require.NotEmpty(t, rootDir)
		require.DirExists(t, rootDir)

		matchCh2 := make(chan string, 1)
		go func() {
			// The "View the Web UI" log is a decent indicator that the server was successfully started.
			matchCh2 <- stdout.ExpectMatch(ctx, "View the Web UI")
		}()
		select {
		case err := <-errCh:
			require.NoError(t, err)
		case <-matchCh2:
			// OK!
		}

		cancelFunc()
		<-errCh

		require.NoDirExists(t, rootDir)
	})
	t.Run("BuiltinPostgresURL", func(t *testing.T) {
		t.Parallel()
		root, _ := clitest.New(t, "server", "postgres-builtin-url")
		stdout := expecter.NewAttachedToInvocation(t, root)
		ctx := testutil.Context(t, testutil.WaitShort)
		err := root.Run()
		require.NoError(t, err)

		stdout.ExpectMatch(ctx, "psql")
	})
	t.Run("BuiltinPostgresURLRaw", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		root, _ := clitest.New(t, "server", "postgres-builtin-url", "--raw-url")
		stdout := expecter.NewAttachedToInvocation(t, root)
		err := root.WithContext(ctx).Run()
		require.NoError(t, err)

		got := stdout.ReadLine(ctx)
		if !strings.HasPrefix(got, "postgres://") {
			t.Fatalf("expected postgres URL to start with \"postgres://\", got %q", got)
		}
	})
	t.Run("SpammyLogs", func(t *testing.T) {
		// The purpose of this test is to ensure we don't show excessive logs when the server starts.
		t.Parallel()
		inv, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://localhost:3000/",
			"--cache-dir", t.TempDir(),
			// NATS pubsub is on by default and needs this replica's routable
			// address; without it the server logs an error and falls back to
			// PostgreSQL pubsub, which would count against the log budget.
			"--cluster-host", "127.0.0.1",
		)
		pty := ptytest.New(t).Attach(inv)
		require.NoError(t, pty.Resize(20, 80))
		startIgnoringPostgresQueryCancel(t, inv)

		// Wait for startup
		_ = waitAccessURL(t, cfg)

		// Wait a bit for more logs to be printed.
		time.Sleep(testutil.WaitShort)

		// Lines containing these strings are printed because we're
		// running the server with a test config. They wouldn't be
		// normally shown to the user, so we'll ignore them.
		ignoreLines := []string{
			"isn't externally reachable",
			"open install.sh: file does not exist",
			"telemetry disabled, unable to notify of security issues",
			"installed terraform version newer than expected",
			"report generator",
		}

		countLines := func(fullOutput string) int {
			terminalWidth := 80
			linesByNewline := strings.Split(fullOutput, "\n")
			countByWidth := 0
		lineLoop:
			for _, line := range linesByNewline {
				for _, ignoreLine := range ignoreLines {
					if strings.Contains(line, ignoreLine) {
						t.Logf("Ignoring: %q", line)
						continue lineLoop
					}
				}
				t.Logf("Counting: %q", line)
				if line == "" {
					// Empty lines take up one line.
					countByWidth++
				} else {
					countByWidth += (len(line) + terminalWidth - 1) / terminalWidth
				}
			}
			return countByWidth
		}

		out := pty.ReadAll()
		numLines := countLines(string(out))
		t.Logf("numLines: %d", numLines)
		// The OAuth2 provider state line is logged on every start and wraps
		// to two rows at this width.
		require.Less(t, numLines, 22, "expected less than 22 lines of output (terminal width 80), got %d", numLines)
	})

	t.Run("OAuth2GitHubDefaultProvider", func(t *testing.T) {
		type testCase struct {
			name                                  string
			githubDefaultProviderEnabled          string
			githubClientID                        string
			githubClientSecret                    string
			allowedOrg                            string
			expectGithubEnabled                   bool
			expectGithubDefaultProviderConfigured bool
			createUserPreStart                    bool
			createUserPostRestart                 bool
		}

		runGitHubProviderTest := func(t *testing.T, tc testCase) {
			t.Parallel()

			ctx, cancelFunc := context.WithCancel(testutil.Context(t, testutil.WaitLong))
			defer cancelFunc()

			dbURL, err := dbtestutil.Open(t)
			require.NoError(t, err)
			db, _ := dbtestutil.NewDB(t, dbtestutil.WithURL(dbURL))

			if tc.createUserPreStart {
				_ = dbgen.User(t, db, database.User{})
			}

			args := []string{
				"server",
				"--postgres-url", dbURL,
				// Match the client's loopback address to avoid overlapping wildcard listeners on macOS.
				"--http-address", "127.0.0.1:0",
				"--access-url", "https://example.com",
			}
			if tc.githubClientID != "" {
				args = append(args, fmt.Sprintf("--oauth2-github-client-id=%s", tc.githubClientID))
			}
			if tc.githubClientSecret != "" {
				args = append(args, fmt.Sprintf("--oauth2-github-client-secret=%s", tc.githubClientSecret))
			}
			if tc.githubClientID != "" || tc.githubClientSecret != "" {
				args = append(args, "--oauth2-github-allow-everyone")
			}
			if tc.githubDefaultProviderEnabled != "" {
				args = append(args, fmt.Sprintf("--oauth2-github-default-provider-enable=%s", tc.githubDefaultProviderEnabled))
			}
			if tc.allowedOrg != "" {
				args = append(args, fmt.Sprintf("--oauth2-github-allowed-orgs=%s", tc.allowedOrg))
			}
			inv, cfg := clitest.New(t, args...)
			errChan := make(chan error, 1)
			go func() {
				errChan <- inv.WithContext(ctx).Run()
			}()
			accessURLChan := make(chan *url.URL, 1)
			go func() {
				accessURLChan <- waitAccessURL(t, cfg)
			}()

			var accessURL *url.URL
			select {
			case err := <-errChan:
				require.NoError(t, err)
			case accessURL = <-accessURLChan:
				require.NotNil(t, accessURL)
			}

			client := codersdk.New(accessURL)

			authMethods, err := client.AuthMethods(ctx)
			require.NoError(t, err)
			require.Equal(t, tc.expectGithubEnabled, authMethods.Github.Enabled)
			require.Equal(t, tc.expectGithubDefaultProviderConfigured, authMethods.Github.DefaultProviderConfigured)

			cancelFunc()
			select {
			case err := <-errChan:
				require.NoError(t, err)
			case <-time.After(testutil.WaitLong):
				t.Fatal("server did not exit")
			}

			if tc.createUserPostRestart {
				_ = dbgen.User(t, db, database.User{})
			}

			// Ensure that it stays at that setting after the server restarts.
			inv, cfg = clitest.New(t, args...)
			clitest.Start(t, inv)
			accessURL = waitAccessURL(t, cfg)
			client = codersdk.New(accessURL)

			ctx = testutil.Context(t, testutil.WaitLong)
			authMethods, err = client.AuthMethods(ctx)
			require.NoError(t, err)
			require.Equal(t, tc.expectGithubEnabled, authMethods.Github.Enabled)
			require.Equal(t, tc.expectGithubDefaultProviderConfigured, authMethods.Github.DefaultProviderConfigured)
		}

		for _, tc := range []testCase{
			{
				name:                                  "NewDeployment",
				expectGithubEnabled:                   true,
				expectGithubDefaultProviderConfigured: true,
				createUserPreStart:                    false,
				createUserPostRestart:                 true,
			},
			{
				name:                                  "ExistingDeployment",
				expectGithubEnabled:                   false,
				expectGithubDefaultProviderConfigured: false,
				createUserPreStart:                    true,
				createUserPostRestart:                 false,
			},
			{
				name:                                  "ManuallyDisabled",
				githubDefaultProviderEnabled:          "false",
				expectGithubEnabled:                   false,
				expectGithubDefaultProviderConfigured: false,
			},
			{
				name:                                  "ConfiguredClientID",
				githubClientID:                        "123",
				expectGithubEnabled:                   true,
				expectGithubDefaultProviderConfigured: false,
			},
			{
				name:                                  "ConfiguredClientSecret",
				githubClientSecret:                    "456",
				expectGithubEnabled:                   true,
				expectGithubDefaultProviderConfigured: false,
			},
			{
				name:                                  "AllowedOrg",
				allowedOrg:                            "coder",
				expectGithubEnabled:                   true,
				expectGithubDefaultProviderConfigured: true,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				runGitHubProviderTest(t, tc)
			})
		}
	})

	// Validate that a warning is printed that it may not be externally
	// reachable.
	t.Run("LocalAccessURL", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		inv, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://localhost:3000/",
			"--cache-dir", t.TempDir(),
		)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		// Since we end the test after seeing the log lines about the access url, we could cancel the test before
		// our initial interactions with PostgreSQL are complete. So, ignore errors of that type for this test.
		startIgnoringPostgresQueryCancel(t, inv)

		// Just wait for startup
		_ = waitAccessURL(t, cfg)

		stdout.ExpectMatch(ctx, "this may cause unexpected problems when creating workspaces")
		stdout.ExpectMatch(ctx, "View the Web UI:")
		stdout.ExpectMatch(ctx, "http://localhost:3000/")
	})

	// Validate that an https scheme is prepended to a remote access URL
	// and that a warning is printed for a host that cannot be resolved.
	t.Run("RemoteAccessURL", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		inv, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "https://foobarbaz.mydomain",
			"--cache-dir", t.TempDir(),
		)
		stdout := expecter.NewAttachedToInvocation(t, inv)

		// Since we end the test after seeing the log lines about the access url, we could cancel the test before
		// our initial interactions with PostgreSQL are complete. So, ignore errors of that type for this test.
		startIgnoringPostgresQueryCancel(t, inv)

		// Just wait for startup
		_ = waitAccessURL(t, cfg)

		stdout.ExpectMatch(ctx, "this may cause unexpected problems when creating workspaces")
		stdout.ExpectMatch(ctx, "View the Web UI:")
		stdout.ExpectMatch(ctx, "https://foobarbaz.mydomain")
	})

	t.Run("NoWarningWithRemoteAccessURL", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		inv, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "https://google.com",
			"--cache-dir", t.TempDir(),
		)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		// Since we end the test after seeing the log lines about the access url, we could cancel the test before
		// our initial interactions with PostgreSQL are complete. So, ignore errors of that type for this test.
		startIgnoringPostgresQueryCancel(t, inv)

		// Just wait for startup
		_ = waitAccessURL(t, cfg)

		stdout.ExpectMatch(ctx, "View the Web UI:")
		stdout.ExpectMatch(ctx, "https://google.com")
	})

	t.Run("NoSchemeAccessURL", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithCancel(context.Background())
		defer cancelFunc()

		root, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "google.com",
			"--cache-dir", t.TempDir(),
		)
		err := root.WithContext(ctx).Run()
		require.Error(t, err)
	})

	t.Run("TLSBadVersion", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithCancel(context.Background())
		defer cancelFunc()

		root, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "",
			"--access-url", "http://example.com",
			"--tls-enable",
			"--tls-address", "127.0.0.1:0",
			"--tls-min-version", "tls9",
			"--cache-dir", t.TempDir(),
		)
		err := root.WithContext(ctx).Run()
		require.Error(t, err)
	})
	t.Run("TLSBadClientAuth", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithCancel(context.Background())
		defer cancelFunc()

		root, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "",
			"--access-url", "http://example.com",
			"--tls-enable",
			"--tls-address", "127.0.0.1:0",
			"--tls-client-auth", "something",
			"--cache-dir", t.TempDir(),
		)
		err := root.WithContext(ctx).Run()
		require.Error(t, err)
	})
	t.Run("TLSInvalid", func(t *testing.T) {
		t.Parallel()

		cert1Path, key1Path := generateTLSCertificate(t)
		cert2Path, key2Path := generateTLSCertificate(t)

		cases := []struct {
			name        string
			args        []string
			errContains string
		}{
			{
				name:        "NoCert",
				args:        []string{"--tls-enable", "--tls-key-file", key1Path},
				errContains: "--tls-cert-file and --tls-key-file must be used the same amount of times",
			},
			{
				name:        "NoKey",
				args:        []string{"--tls-enable", "--tls-cert-file", cert1Path},
				errContains: "--tls-cert-file and --tls-key-file must be used the same amount of times",
			},
			{
				name:        "MismatchedCount",
				args:        []string{"--tls-enable", "--tls-cert-file", cert1Path, "--tls-key-file", key1Path, "--tls-cert-file", cert2Path},
				errContains: "--tls-cert-file and --tls-key-file must be used the same amount of times",
			},
			{
				name:        "MismatchedCertAndKey",
				args:        []string{"--tls-enable", "--tls-cert-file", cert1Path, "--tls-key-file", key2Path},
				errContains: "load TLS key pair",
			},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				ctx, cancelFunc := context.WithCancel(context.Background())
				defer cancelFunc()

				args := []string{
					"server",
					dbArg(t),
					"--http-address", "127.0.0.1:0",
					"--access-url", "http://example.com",
					"--cache-dir", t.TempDir(),
				}
				args = append(args, c.args...)
				root, _ := clitest.New(t, args...)
				err := root.WithContext(ctx).Run()
				require.Error(t, err)
				t.Logf("args: %v", args)
				require.ErrorContains(t, err, c.errContains)
			})
		}
	})
	t.Run("TLSValid", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithCancel(context.Background())
		defer cancelFunc()

		certPath, keyPath := generateTLSCertificate(t)
		root, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "",
			"--access-url", "https://example.com",
			"--tls-enable",
			"--tls-address", "127.0.0.1:0",
			"--tls-cert-file", certPath,
			"--tls-key-file", keyPath,
			"--cache-dir", t.TempDir(),
		)
		clitest.Start(t, root.WithContext(ctx))

		// Verify HTTPS
		accessURL := waitAccessURL(t, cfg)
		require.Equal(t, "https", accessURL.Scheme)
		client := codersdk.New(accessURL)
		client.HTTPClient = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					//nolint:gosec
					InsecureSkipVerify: true,
				},
			},
		}
		defer client.HTTPClient.CloseIdleConnections()
		_, err := client.HasFirstUser(ctx)
		require.NoError(t, err)
	})
	t.Run("TLSValidMultiple", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithCancel(context.Background())
		defer cancelFunc()

		cert1Path, key1Path := generateTLSCertificate(t, "alpaca.com")
		cert2Path, key2Path := generateTLSCertificate(t, "*.llama.com")
		root, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "",
			"--access-url", "https://example.com",
			"--tls-enable",
			"--tls-address", "127.0.0.1:0",
			"--tls-cert-file", cert1Path,
			"--tls-key-file", key1Path,
			"--tls-cert-file", cert2Path,
			"--tls-key-file", key2Path,
			"--cache-dir", t.TempDir(),
		)
		clitest.Start(t, root.WithContext(ctx))

		accessURL := waitAccessURL(t, cfg)
		require.Equal(t, "https", accessURL.Scheme)
		originalHost := accessURL.Host

		var (
			expectAddr string
			dials      atomic.Int64
		)
		client := codersdk.New(accessURL)
		client.HTTPClient = &http.Client{
			Transport: &http.Transport{
				DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					dials.Add(1)
					assert.Equal(t, expectAddr, addr)

					host, _, err := net.SplitHostPort(addr)
					require.NoError(t, err)

					// Always connect to the accessURL ip:port regardless of
					// hostname.
					conn, err := tls.Dial(network, originalHost, &tls.Config{
						MinVersion: tls.VersionTLS12,
						//nolint:gosec
						InsecureSkipVerify: true,
						ServerName:         host,
					})
					if err != nil {
						return nil, err
					}

					// We can't call conn.VerifyHostname because it requires
					// that the certificates are valid, so we call
					// VerifyHostname on the first certificate instead.
					require.Len(t, conn.ConnectionState().PeerCertificates, 1)
					err = conn.ConnectionState().PeerCertificates[0].VerifyHostname(host)
					assert.NoError(t, err, "invalid cert common name")
					return conn, nil
				},
			},
		}
		defer client.HTTPClient.CloseIdleConnections()

		// Use the first certificate and hostname.
		client.URL.Host = "alpaca.com:443"
		expectAddr = "alpaca.com:443"
		_, err := client.HasFirstUser(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 1, dials.Load())

		// Use the second certificate (wildcard) and hostname.
		client.URL.Host = "hi.llama.com:443"
		expectAddr = "hi.llama.com:443"
		_, err = client.HasFirstUser(ctx)
		require.NoError(t, err)
		require.EqualValues(t, 2, dials.Load())
	})

	t.Run("TLSAndHTTP", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithCancel(context.Background())
		defer cancelFunc()

		certPath, keyPath := generateTLSCertificate(t)
		inv, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "https://example.com",
			"--tls-enable",
			"--tls-redirect-http-to-https=false",
			"--tls-address", "127.0.0.1:0",
			"--tls-cert-file", certPath,
			"--tls-key-file", keyPath,
			"--cache-dir", t.TempDir(),
		)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		clitest.Start(t, inv)

		// We can't use waitAccessURL as it will only return the HTTP URL.
		const httpLinePrefix = "Started HTTP listener at"
		stdout.ExpectMatch(ctx, httpLinePrefix)
		httpLine := stdout.ReadLine(ctx)
		httpAddr := strings.TrimSpace(strings.TrimPrefix(httpLine, httpLinePrefix))
		require.NotEmpty(t, httpAddr)
		const tlsLinePrefix = "Started TLS/HTTPS listener at "
		stdout.ExpectMatch(ctx, tlsLinePrefix)
		tlsLine := stdout.ReadLine(ctx)
		tlsAddr := strings.TrimSpace(strings.TrimPrefix(tlsLine, tlsLinePrefix))
		require.NotEmpty(t, tlsAddr)

		// Verify HTTP
		httpURL, err := url.Parse(httpAddr)
		require.NoError(t, err)
		client := codersdk.New(httpURL)
		client.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
		_, err = client.HasFirstUser(ctx)
		require.NoError(t, err)

		// Verify TLS
		tlsURL, err := url.Parse(tlsAddr)
		require.NoError(t, err)
		client = codersdk.New(tlsURL)
		client.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
		client.HTTPClient = &http.Client{
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{
					//nolint:gosec
					InsecureSkipVerify: true,
				},
			},
		}
		defer client.HTTPClient.CloseIdleConnections()
		_, err = client.HasFirstUser(ctx)
		require.NoError(t, err)
	})

	t.Run("TLSRedirect", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name         string
			httpListener bool
			tlsListener  bool
			redirect     bool
			accessURL    string
			requestURL   string
			// Empty string means no redirect.
			expectRedirect string
		}{
			{
				name:           "OK",
				httpListener:   true,
				tlsListener:    true,
				redirect:       true,
				accessURL:      "https://example.com",
				expectRedirect: "https://example.com",
			},
			{
				name:           "NoRedirect",
				httpListener:   true,
				tlsListener:    true,
				accessURL:      "https://example.com",
				expectRedirect: "",
			},
			{
				name:           "NoRedirectWithWildcard",
				tlsListener:    true,
				accessURL:      "https://example.com",
				requestURL:     "https://dev.example.com",
				expectRedirect: "",
				redirect:       true,
			},
			{
				name:           "NoTLSListener",
				httpListener:   true,
				tlsListener:    false,
				accessURL:      "https://example.com",
				expectRedirect: "",
			},
			{
				name:           "NoHTTPListener",
				httpListener:   false,
				tlsListener:    true,
				accessURL:      "https://example.com",
				expectRedirect: "",
			},
		}

		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()

				ctx, cancelFunc := context.WithCancel(context.Background())
				defer cancelFunc()

				if c.requestURL == "" {
					c.requestURL = c.accessURL
				}

				httpListenAddr := ""
				if c.httpListener {
					httpListenAddr = "127.0.0.1:0"
				}

				certPath, keyPath := generateTLSCertificate(t)
				flags := []string{
					"server",
					dbArg(t),
					"--cache-dir", t.TempDir(),
					"--http-address", httpListenAddr,
				}
				if c.tlsListener {
					flags = append(flags,
						"--tls-enable",
						"--tls-address", "127.0.0.1:0",
						"--tls-cert-file", certPath,
						"--tls-key-file", keyPath,
						"--wildcard-access-url", "*.example.com",
					)
				}
				if c.accessURL != "" {
					flags = append(flags, "--access-url", c.accessURL)
				}
				if c.redirect {
					flags = append(flags, "--redirect-to-access-url")
				}

				inv, _ := clitest.New(t, flags...)
				stdout := expecter.NewAttachedToInvocation(t, inv)

				clitest.Start(t, inv)

				var (
					httpAddr string
					tlsAddr  string
				)
				// We can't use waitAccessURL as it will only return the HTTP URL.
				if c.httpListener {
					const httpLinePrefix = "Started HTTP listener at"
					stdout.ExpectMatch(ctx, httpLinePrefix)
					httpLine := stdout.ReadLine(ctx)
					httpAddr = strings.TrimSpace(strings.TrimPrefix(httpLine, httpLinePrefix))
					require.NotEmpty(t, httpAddr)
				}
				if c.tlsListener {
					const tlsLinePrefix = "Started TLS/HTTPS listener at"
					stdout.ExpectMatch(ctx, tlsLinePrefix)
					tlsLine := stdout.ReadLine(ctx)
					tlsAddr = strings.TrimSpace(strings.TrimPrefix(tlsLine, tlsLinePrefix))
					require.NotEmpty(t, tlsAddr)
				}

				// Verify HTTP redirects (or not)
				if c.httpListener {
					httpURL, err := url.Parse(httpAddr)
					require.NoError(t, err)
					client := codersdk.New(httpURL)
					client.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
						return http.ErrUseLastResponse
					}
					resp, err := client.Request(ctx, http.MethodGet, "/api/v2/buildinfo", nil)
					require.NoError(t, err)
					defer resp.Body.Close()
					if c.expectRedirect == "" {
						require.Equal(t, http.StatusOK, resp.StatusCode)
					} else {
						require.Equal(t, http.StatusTemporaryRedirect, resp.StatusCode)
						require.Equal(t, c.expectRedirect, resp.Header.Get("Location"))
					}

					// We should never readirect /healthz
					respHealthz, err := client.Request(ctx, http.MethodGet, "/healthz", nil)
					require.NoError(t, err)
					defer respHealthz.Body.Close()
					require.Equal(t, http.StatusOK, respHealthz.StatusCode, "/healthz should never redirect")

					// We should never redirect DERP
					respDERP, err := client.Request(ctx, http.MethodGet, "/derp", nil)
					require.NoError(t, err)
					defer respDERP.Body.Close()
					require.Equal(t, http.StatusUpgradeRequired, respDERP.StatusCode, "/derp should never redirect")
				}

				// Verify TLS
				if c.tlsListener {
					accessURLParsed, err := url.Parse(c.requestURL)
					require.NoError(t, err)
					client := &http.Client{
						CheckRedirect: func(req *http.Request, via []*http.Request) error {
							return http.ErrUseLastResponse
						},
						Transport: &http.Transport{
							DialTLSContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
								return tls.Dial(network, strings.TrimPrefix(tlsAddr, "https://"), &tls.Config{
									// nolint:gosec
									InsecureSkipVerify: true,
								})
							},
						},
					}
					defer client.CloseIdleConnections()

					req, err := http.NewRequestWithContext(ctx, http.MethodGet, accessURLParsed.String(), nil)
					require.NoError(t, err)
					resp, err := client.Do(req)
					// We don't care much about the response, just that TLS
					// worked.
					require.NoError(t, err)
					defer resp.Body.Close()
				}
			})
		}
	})

	t.Run("CanListenUnspecifiedv4", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		inv, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "0.0.0.0:0",
			"--access-url", "http://example.com",
		)

		stdout := expecter.NewAttachedToInvocation(t, inv)
		// Since we end the test after seeing the log lines about the HTTP listener, we could cancel the test before
		// our initial interactions with PostgreSQL are complete. So, ignore errors of that type for this test.
		startIgnoringPostgresQueryCancel(t, inv)

		stdout.ExpectMatch(ctx, "Started HTTP listener")
		stdout.ExpectMatch(ctx, "http://0.0.0.0:")
	})

	t.Run("CanListenUnspecifiedv6", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		inv, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "[::]:0",
			"--access-url", "http://example.com",
		)

		stdout := expecter.NewAttachedToInvocation(t, inv)
		// Since we end the test after seeing the log lines about the HTTP listener, we could cancel the test before
		// our initial interactions with PostgreSQL are complete. So, ignore errors of that type for this test.
		startIgnoringPostgresQueryCancel(t, inv)

		stdout.ExpectMatch(ctx, "Started HTTP listener at")
		stdout.ExpectMatch(ctx, "http://[::]:")
	})

	t.Run("NoAddress", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithCancel(context.Background())
		defer cancelFunc()

		inv, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", ":80",
			"--tls-enable=false",
			"--tls-address", "",
		)
		err := inv.WithContext(ctx).Run()
		require.Error(t, err)
		require.ErrorContains(t, err, "tls-address")
	})

	t.Run("NoTLSAddress", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithCancel(context.Background())
		defer cancelFunc()

		inv, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--tls-enable=true",
			"--tls-address", "",
		)
		err := inv.WithContext(ctx).Run()
		require.Error(t, err)
		require.ErrorContains(t, err, "must not be empty")
	})

	// DeprecatedAddress is a test for the deprecated --address flag. If
	// specified, --http-address and --tls-address are both ignored, a warning
	// is printed, and the server will either be HTTP-only or TLS-only depending
	// on if --tls-enable is set.
	t.Run("DeprecatedAddress", func(t *testing.T) {
		t.Parallel()

		t.Run("HTTP", func(t *testing.T) {
			t.Parallel()
			ctx, cancelFunc := context.WithCancel(context.Background())
			defer cancelFunc()

			inv, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--cache-dir", t.TempDir(),
			)
			stdout := expecter.NewAttachedToInvocation(t, inv)
			clitest.Start(t, inv.WithContext(ctx))

			stdout.ExpectMatch(ctx, "is deprecated")

			accessURL := waitAccessURL(t, cfg)
			require.Equal(t, "http", accessURL.Scheme)
			client := codersdk.New(accessURL)
			_, err := client.HasFirstUser(ctx)
			require.NoError(t, err)
		})

		t.Run("TLS", func(t *testing.T) {
			t.Parallel()
			ctx, cancelFunc := context.WithCancel(context.Background())
			defer cancelFunc()

			certPath, keyPath := generateTLSCertificate(t)
			root, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--address", "127.0.0.1:0",
				"--access-url", "https://example.com",
				"--tls-enable",
				"--tls-cert-file", certPath,
				"--tls-key-file", keyPath,
				"--cache-dir", t.TempDir(),
			)
			stdout := expecter.NewAttachedToInvocation(t, root)
			clitest.Start(t, root.WithContext(ctx))

			stdout.ExpectMatch(ctx, "is deprecated")

			accessURL := waitAccessURL(t, cfg)
			require.Equal(t, "https", accessURL.Scheme)
			client := codersdk.New(accessURL)
			client.HTTPClient = &http.Client{
				Transport: &http.Transport{
					TLSClientConfig: &tls.Config{
						//nolint:gosec
						InsecureSkipVerify: true,
					},
				},
			}
			defer client.HTTPClient.CloseIdleConnections()
			_, err := client.HasFirstUser(ctx)
			require.NoError(t, err)
		})
	})

	t.Run("TracerNoLeak", func(t *testing.T) {
		t.Parallel()

		inv, _ := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://example.com",
			"--trace=true",
			"--cache-dir", t.TempDir(),
		)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// Since we cancel the context before our initial interactions with PostgreSQL are complete, we need to ignore
		// errors about queries being canceled.
		startIgnoringPostgresQueryCancel(t, inv.WithContext(ctx))

		cancel()
		require.Error(t, goleak.Find())
	})
	t.Run("StartupErrorNoLeak", func(t *testing.T) {
		t.Parallel()

		inv, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://example.com",
			"--cache-dir", t.TempDir(),
		)
		// A directory at the URL file path fails startup after coderd is
		// created; the package goleak check catches a leaked API.
		require.NoError(t, os.Mkdir(string(cfg.URL()), 0o700))
		err := inv.WithContext(testutil.Context(t, testutil.WaitLong)).Run()
		require.ErrorContains(t, err, "write config url")
	})
	t.Run("Telemetry", func(t *testing.T) {
		t.Parallel()

		telemetryServerURL, deployment, snapshot := mockTelemetryServer(t)

		inv, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://example.com",
			"--telemetry",
			"--telemetry-url", telemetryServerURL.String(),
			"--cache-dir", t.TempDir(),
		)
		clitest.Start(t, inv)

		<-deployment
		<-snapshot

		accessURL := waitAccessURL(t, cfg)

		ctx := testutil.Context(t, testutil.WaitMedium)
		client := codersdk.New(accessURL)
		body, err := client.Request(ctx, http.MethodGet, "/", nil)
		require.NoError(t, err)
		require.NoError(t, body.Body.Close())

		require.Eventually(t, func() bool {
			snap := <-snapshot
			htmlFirstServedFound := false
			for _, item := range snap.TelemetryItems {
				if item.Key == string(telemetry.TelemetryItemKeyHTMLFirstServedAt) {
					htmlFirstServedFound = true
				}
			}
			return htmlFirstServedFound
		}, testutil.WaitLong, testutil.IntervalSlow, "no html_first_served telemetry item")
	})
	t.Run("Prometheus", func(t *testing.T) {
		t.Parallel()

		t.Run("DBMetricsDisabled", func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			inv, _ := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--provisioner-daemons", "1",
				"--prometheus-enable",
				"--prometheus-address", "127.0.0.1:0",
				// "--prometheus-collect-db-metrics", // disabled by default
				"--cache-dir", t.TempDir(),
			)

			stdout := expecter.NewAttachedToInvocation(t, inv)

			clitest.Start(t, inv)

			// Wait until we see the prometheus address in the logs.
			addrMatchExpr := `http server listening\s+addr=(\S+)\s+name=prometheus`
			lineMatch := stdout.ExpectRegexMatch(ctx, addrMatchExpr)
			promAddr := regexp.MustCompile(addrMatchExpr).FindStringSubmatch(lineMatch)[1]

			testutil.Eventually(ctx, t, func(ctx context.Context) bool {
				req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://%s/metrics", promAddr), nil)
				if err != nil {
					t.Logf("error creating request: %s", err.Error())
					return false
				}
				client := &http.Client{}
				// nolint:bodyclose
				res, err := client.Do(req)
				if err != nil {
					t.Logf("error hitting prometheus endpoint: %s", err.Error())
					return false
				}
				defer res.Body.Close()
				scanner := bufio.NewScanner(res.Body)
				var activeUsersFound bool
				var scannedOnce bool
				for scanner.Scan() {
					line := scanner.Text()
					if !scannedOnce {
						t.Logf("scanned: %s", line) // avoid spamming logs
						scannedOnce = true
					}
					if strings.HasPrefix(line, "coderd_db_query_latencies_seconds") {
						t.Errorf("db metrics should not be tracked when --prometheus-collect-db-metrics is not enabled")
					}
					// This metric is manually registered to be tracked in the server. That's
					// why we test it's tracked here.
					if strings.HasPrefix(line, "coderd_api_active_users_duration_hour") {
						activeUsersFound = true
					}
				}
				return activeUsersFound
			}, testutil.IntervalSlow, "didn't find coderd_api_active_users_duration_hour in time")
		})

		t.Run("DBMetricsEnabled", func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			inv, _ := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--provisioner-daemons", "1",
				"--prometheus-enable",
				"--prometheus-address", "127.0.0.1:0",
				"--prometheus-collect-db-metrics",
				"--cache-dir", t.TempDir(),
			)

			stdout := expecter.NewAttachedToInvocation(t, inv)

			clitest.Start(t, inv)

			// Wait until we see the prometheus address in the logs.
			addrMatchExpr := `http server listening\s+addr=(\S+)\s+name=prometheus`
			lineMatch := stdout.ExpectRegexMatch(ctx, addrMatchExpr)
			promAddr := regexp.MustCompile(addrMatchExpr).FindStringSubmatch(lineMatch)[1]

			testutil.Eventually(ctx, t, func(ctx context.Context) bool {
				req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("http://%s/metrics", promAddr), nil)
				if err != nil {
					t.Logf("error creating request: %s", err.Error())
					return false
				}
				client := &http.Client{}
				// nolint:bodyclose
				res, err := client.Do(req)
				if err != nil {
					t.Logf("error hitting prometheus endpoint: %s", err.Error())
					return false
				}
				defer res.Body.Close()
				scanner := bufio.NewScanner(res.Body)
				var dbMetricsFound bool
				var scannedOnce bool
				for scanner.Scan() {
					line := scanner.Text()
					if !scannedOnce {
						t.Logf("scanned: %s", line) // avoid spamming logs
						scannedOnce = true
					}
					if strings.HasPrefix(line, "coderd_db_query_latencies_seconds") {
						dbMetricsFound = true
					}
				}
				return dbMetricsFound
			}, testutil.IntervalSlow, "didn't find coderd_db_query_latencies_seconds in time")
		})
	})
	t.Run("GitHubOAuth", func(t *testing.T) {
		t.Parallel()

		fakeRedirect := "https://fake-url.com"
		inv, cfg := clitest.New(t,
			"server",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://example.com",
			"--oauth2-github-allow-everyone",
			"--oauth2-github-client-id", "fake",
			"--oauth2-github-client-secret", "fake",
			"--oauth2-github-enterprise-base-url", fakeRedirect,
		)
		clitest.Start(t, inv)
		accessURL := waitAccessURL(t, cfg)
		client := codersdk.New(accessURL)
		client.HTTPClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			return http.ErrUseLastResponse
		}
		githubURL, err := accessURL.Parse("/api/v2/users/oauth2/github")
		require.NoError(t, err)
		req, err := http.NewRequestWithContext(inv.Context(), http.MethodGet, githubURL.String(), nil)
		require.NoError(t, err)
		res, err := client.HTTPClient.Do(req)
		require.NoError(t, err)
		defer res.Body.Close()
		fakeURL, err := res.Location()
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(fakeURL.String(), fakeRedirect), fakeURL.String())
	})

	t.Run("OIDC", func(t *testing.T) {
		t.Parallel()

		t.Run("Defaults", func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitMedium)
			defer cancel()

			// Startup a fake server that just responds to .well-known/openid-configuration
			// This is just needed to get Coder to start up.
			oidcServer := httptest.NewServer(nil)
			fakeWellKnownHandler := func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				payload := fmt.Sprintf("{\"issuer\": %q}", oidcServer.URL)
				_, _ = w.Write([]byte(payload))
			}
			oidcServer.Config.Handler = http.HandlerFunc(fakeWellKnownHandler)
			t.Cleanup(oidcServer.Close)

			inv, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--oidc-client-id", "fake",
				"--oidc-client-secret", "fake",
				"--oidc-issuer-url", oidcServer.URL,
				// Leaving the rest of the flags as defaults.
			)

			// Ensure that the server starts up without error.
			clitest.Start(t, inv)
			accessURL := waitAccessURL(t, cfg)
			client := codersdk.New(accessURL)

			randPassword, err := cryptorand.String(24)
			require.NoError(t, err)

			_, err = client.CreateFirstUser(ctx, codersdk.CreateFirstUserRequest{
				Email:    "admin@coder.com",
				Password: randPassword,
				Username: "admin",
				Trial:    true,
			})
			require.NoError(t, err)

			loginResp, err := client.LoginWithPassword(ctx, codersdk.LoginWithPasswordRequest{
				Email:    "admin@coder.com",
				Password: randPassword,
			})
			require.NoError(t, err)
			client.SetSessionToken(loginResp.SessionToken)

			deploymentConfig, err := client.DeploymentConfig(ctx)
			require.NoError(t, err)

			// Ensure that the OIDC provider is configured correctly.
			require.Equal(t, "fake", deploymentConfig.Values.OIDC.ClientID.Value())
			// The client secret is not returned from the API.
			require.Empty(t, deploymentConfig.Values.OIDC.ClientSecret.Value())
			require.Equal(t, oidcServer.URL, deploymentConfig.Values.OIDC.IssuerURL.Value())
			// These are the default values returned from the API. See codersdk/deployment.go for the default values.
			require.True(t, deploymentConfig.Values.OIDC.AllowSignups.Value())
			require.Empty(t, deploymentConfig.Values.OIDC.EmailDomain.Value())
			require.Equal(t, []string{"openid", "profile", "email"}, deploymentConfig.Values.OIDC.Scopes.Value())
			require.False(t, deploymentConfig.Values.OIDC.IgnoreEmailVerified.Value())
			require.Equal(t, "preferred_username", deploymentConfig.Values.OIDC.UsernameField.Value())
			require.Equal(t, "email", deploymentConfig.Values.OIDC.EmailField.Value())
			require.Equal(t, map[string]string{"access_type": "offline"}, deploymentConfig.Values.OIDC.AuthURLParams.Value)
			require.False(t, deploymentConfig.Values.OIDC.IgnoreUserInfo.Value())
			require.Empty(t, deploymentConfig.Values.OIDC.GroupField.Value())
			require.Empty(t, deploymentConfig.Values.OIDC.GroupMapping.Value)
			require.Empty(t, deploymentConfig.Values.OIDC.UserRoleField.Value())
			require.Empty(t, deploymentConfig.Values.OIDC.UserRoleMapping.Value)
			require.Equal(t, "OpenID Connect", deploymentConfig.Values.OIDC.SignInText.Value())
			require.Empty(t, deploymentConfig.Values.OIDC.IconURL.Value())
		})

		t.Run("Overrides", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitMedium)
			defer cancel()

			// Startup a fake server that just responds to .well-known/openid-configuration
			// This is just needed to get Coder to start up.
			oidcServer := httptest.NewServer(nil)
			fakeWellKnownHandler := func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				payload := fmt.Sprintf("{\"issuer\": %q}", oidcServer.URL)
				_, _ = w.Write([]byte(payload))
			}
			oidcServer.Config.Handler = http.HandlerFunc(fakeWellKnownHandler)
			t.Cleanup(oidcServer.Close)

			inv, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--oidc-client-id", "fake",
				"--oidc-client-secret", "fake",
				"--oidc-issuer-url", oidcServer.URL,
				// The following values have defaults that we want to override.
				"--oidc-allow-signups=false",
				"--oidc-email-domain", "example.com",
				"--oidc-scopes", "360noscope",
				"--oidc-ignore-email-verified",
				"--oidc-username-field", "not_preferred_username",
				"--oidc-email-field", "not_email",
				"--oidc-auth-url-params", `{"prompt":"consent"}`,
				"--oidc-ignore-userinfo",
				"--oidc-group-field", "serious_business_unit",
				"--oidc-group-mapping", `{"serious_business_unit": "serious_business_unit"}`,
				"--oidc-sign-in-text", "Sign In With Coder",
				"--oidc-icon-url", "https://example.com/icon.png",
			)

			// Ensure that the server starts up without error.
			clitest.Start(t, inv)
			accessURL := waitAccessURL(t, cfg)
			client := codersdk.New(accessURL)

			randPassword, err := cryptorand.String(24)
			require.NoError(t, err)

			_, err = client.CreateFirstUser(ctx, codersdk.CreateFirstUserRequest{
				Email:    "admin@coder.com",
				Password: randPassword,
				Username: "admin",
				Trial:    true,
			})
			require.NoError(t, err)

			loginResp, err := client.LoginWithPassword(ctx, codersdk.LoginWithPasswordRequest{
				Email:    "admin@coder.com",
				Password: randPassword,
			})
			require.NoError(t, err)
			client.SetSessionToken(loginResp.SessionToken)

			deploymentConfig, err := client.DeploymentConfig(ctx)
			require.NoError(t, err)

			// Ensure that the OIDC provider is configured correctly.
			require.Equal(t, "fake", deploymentConfig.Values.OIDC.ClientID.Value())
			// The client secret is not returned from the API.
			require.Empty(t, deploymentConfig.Values.OIDC.ClientSecret.Value())
			require.Equal(t, oidcServer.URL, deploymentConfig.Values.OIDC.IssuerURL.Value())
			// These are values that we want to make sure were overridden.
			require.False(t, deploymentConfig.Values.OIDC.AllowSignups.Value())
			require.Equal(t, []string{"example.com"}, deploymentConfig.Values.OIDC.EmailDomain.Value())
			require.Equal(t, []string{"360noscope"}, deploymentConfig.Values.OIDC.Scopes.Value())
			require.True(t, deploymentConfig.Values.OIDC.IgnoreEmailVerified.Value())
			require.Equal(t, "not_preferred_username", deploymentConfig.Values.OIDC.UsernameField.Value())
			require.Equal(t, "not_email", deploymentConfig.Values.OIDC.EmailField.Value())
			require.True(t, deploymentConfig.Values.OIDC.IgnoreUserInfo.Value())
			require.Equal(t, map[string]string{"prompt": "consent"}, deploymentConfig.Values.OIDC.AuthURLParams.Value)
			require.Equal(t, "serious_business_unit", deploymentConfig.Values.OIDC.GroupField.Value())
			require.Equal(t, map[string]string{"serious_business_unit": "serious_business_unit"}, deploymentConfig.Values.OIDC.GroupMapping.Value)
			require.Equal(t, "Sign In With Coder", deploymentConfig.Values.OIDC.SignInText.Value())
			require.Equal(t, "https://example.com/icon.png", deploymentConfig.Values.OIDC.IconURL.Value().String())

			// Verify the option values
			for _, opt := range deploymentConfig.Options {
				switch opt.Flag {
				case "access-url":
					require.Equal(t, "http://example.com", opt.Value.String())
				case "oidc-icon-url":
					require.Equal(t, "https://example.com/icon.png", opt.Value.String())
				case "oidc-sign-in-text":
					require.Equal(t, "Sign In With Coder", opt.Value.String())
				case "redirect-to-access-url":
					require.Equal(t, "false", opt.Value.String())
				case "derp-server-region-id":
					require.Equal(t, "999", opt.Value.String())
				}
			}
		})

		t.Run("RedirectAllowedHosts", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitMedium)
			defer cancel()

			// Same fake-issuer setup as the other OIDC subtests.
			oidcServer := httptest.NewServer(nil)
			fakeWellKnownHandler := func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				payload := fmt.Sprintf("{\"issuer\": %q}", oidcServer.URL)
				_, _ = w.Write([]byte(payload))
			}
			oidcServer.Config.Handler = http.HandlerFunc(fakeWellKnownHandler)
			t.Cleanup(oidcServer.Close)

			inv, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--oidc-client-id", "fake",
				"--oidc-client-secret", "fake",
				"--oidc-issuer-url", oidcServer.URL,
				"--oidc-redirect-allowed-hosts", "coder.example.com,coder-walle.example.com",
			)

			clitest.Start(t, inv)
			accessURL := waitAccessURL(t, cfg)
			client := codersdk.New(accessURL)

			randPassword, err := cryptorand.String(24)
			require.NoError(t, err)

			_, err = client.CreateFirstUser(ctx, codersdk.CreateFirstUserRequest{
				Email:    "admin@coder.com",
				Password: randPassword,
				Username: "admin",
				Trial:    true,
			})
			require.NoError(t, err)

			loginResp, err := client.LoginWithPassword(ctx, codersdk.LoginWithPasswordRequest{
				Email:    "admin@coder.com",
				Password: randPassword,
			})
			require.NoError(t, err)
			client.SetSessionToken(loginResp.SessionToken)

			deploymentConfig, err := client.DeploymentConfig(ctx)
			require.NoError(t, err)

			// The CLI flag should have populated the runtime config.
			require.Equal(t,
				[]string{"coder.example.com", "coder-walle.example.com"},
				deploymentConfig.Values.OIDC.RedirectAllowedHosts.Value(),
			)
		})
	})

	t.Run("RateLimit", func(t *testing.T) {
		t.Parallel()

		t.Run("Default", func(t *testing.T) {
			t.Parallel()
			ctx, cancelFunc := context.WithCancel(context.Background())
			defer cancelFunc()

			root, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
			)
			serverErr := make(chan error, 1)
			go func() {
				serverErr <- root.WithContext(ctx).Run()
			}()
			accessURL := waitAccessURL(t, cfg)
			client := codersdk.New(accessURL)

			resp, err := client.Request(ctx, http.MethodGet, "/api/v2/buildinfo", nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, "512", resp.Header.Get("X-Ratelimit-Limit"))
			cancelFunc()
			<-serverErr
		})

		t.Run("Changed", func(t *testing.T) {
			t.Parallel()
			ctx, cancelFunc := context.WithCancel(context.Background())
			defer cancelFunc()

			val := "100"
			root, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--api-rate-limit", val,
			)
			serverErr := make(chan error, 1)
			go func() {
				serverErr <- root.WithContext(ctx).Run()
			}()
			accessURL := waitAccessURL(t, cfg)
			client := codersdk.New(accessURL)

			resp, err := client.Request(ctx, http.MethodGet, "/api/v2/buildinfo", nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, val, resp.Header.Get("X-Ratelimit-Limit"))
			cancelFunc()
			<-serverErr
		})

		t.Run("Disabled", func(t *testing.T) {
			t.Parallel()
			ctx, cancelFunc := context.WithCancel(context.Background())
			defer cancelFunc()

			root, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--api-rate-limit", "-1",
			)
			serverErr := make(chan error, 1)
			go func() {
				serverErr <- root.WithContext(ctx).Run()
			}()
			accessURL := waitAccessURL(t, cfg)
			client := codersdk.New(accessURL)

			resp, err := client.Request(ctx, http.MethodGet, "/api/v2/buildinfo", nil)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, http.StatusOK, resp.StatusCode)
			require.Equal(t, "", resp.Header.Get("X-Ratelimit-Limit"))
			cancelFunc()
			<-serverErr
		})
	})

	t.Run("Logging", func(t *testing.T) {
		t.Parallel()

		sinks := []struct {
			flag string
			file string
		}{
			{flag: "--log-human", file: testutil.TempFile(t, "", "coder-logging-test-*")},
			{flag: "--log-json", file: testutil.TempFile(t, "", "coder-logging-test-*")},
		}
		args := []string{
			"server",
			"--log-filter=.*",
			dbArg(t),
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://example.com",
			"--provisioner-daemons=3",
			"--provisioner-types=echo",
		}
		for _, sink := range sinks {
			args = append(args, sink.flag, sink.file)
		}
		root, _ := clitest.New(t, args...)
		startIgnoringPostgresQueryCancel(t, root)

		for _, sink := range sinks {
			loggingWaitFile(t, sink.file, testutil.WaitLong)
		}
	})

	t.Run("YAML", func(t *testing.T) {
		t.Parallel()

		t.Run("WriteThenReadConfig", func(t *testing.T) {
			t.Parallel()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			args := []string{
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--log-human", filepath.Join(t.TempDir(), "coder-logging-test-human"),
				// We use ecdsa here because it's the fastest alternative algorithm.
				"--ssh-keygen-algorithm", "ecdsa",
				"--cache-dir", t.TempDir(),
			}

			// First, we get the base config as set via flags (like users before
			// migrating).
			inv, cfg := clitest.New(t,
				args...,
			)
			inv = inv.WithContext(ctx)
			w := clitest.StartWithWaiter(t, inv)
			gotURL := waitAccessURL(t, cfg)
			client := codersdk.New(gotURL)

			_ = coderdtest.CreateFirstUser(t, client)
			wantConfig, err := client.DeploymentConfig(ctx)
			require.NoError(t, err)
			cancel()
			w.RequireSuccess()

			// Next, we instruct the same server to display the YAML config
			// and then save it.
			// Because this is literally the same invocation, DefaultFn sets the
			// value of 'Default'. Which triggers a mutually exclusive error
			// on the next parse.
			// Usually we only parse flags once, so this is not an issue
			for _, c := range inv.Command.Children {
				if c.Name() == "server" {
					for i := range c.Options {
						c.Options[i].DefaultFn = nil
					}
					break
				}
			}
			inv = inv.WithContext(testutil.Context(t, testutil.WaitMedium))
			//nolint:gocritic
			inv.Args = append(args, "--write-config")
			fi, err := os.OpenFile(testutil.TempFile(t, "", "coder-config-test-*"), os.O_WRONLY|os.O_CREATE, 0o600)
			require.NoError(t, err)
			defer fi.Close()
			var conf bytes.Buffer
			inv.Stdout = io.MultiWriter(fi, &conf)
			t.Logf("%+v", inv.Args)
			err = inv.Run()
			require.NoError(t, err)

			// Reset the context.
			ctx = testutil.Context(t, testutil.WaitMedium)
			// Finally, we restart the server with just the config and no flags
			// and ensure that the live configuration is equivalent.
			inv, cfg = clitest.New(t, "server", "--config="+fi.Name(), dbArg(t))
			w = clitest.StartWithWaiter(t, inv)
			client = codersdk.New(waitAccessURL(t, cfg))
			_ = coderdtest.CreateFirstUser(t, client)
			gotConfig, err := client.DeploymentConfig(ctx)
			require.NoError(t, err, "config:\n%s\nargs: %+v", conf.String(), inv.Args)
			gotConfig.Options.ByName("Config Path").Value.Set("")
			// We check the options individually for better error messages.
			for i := range wantConfig.Options {
				// ValueSource is not going to be correct on the `want`, so just
				// match that field.
				wantConfig.Options[i].ValueSource = gotConfig.Options[i].ValueSource

				// If there is a wrapped value with a validator, unwrap it.
				// The underlying doesn't compare well since it compares go pointers,
				// and not the actual value.
				if validator, isValidator := wantConfig.Options[i].Value.(interface{ Underlying() pflag.Value }); isValidator {
					wantConfig.Options[i].Value = validator.Underlying()
				}

				if validator, isValidator := gotConfig.Options[i].Value.(interface{ Underlying() pflag.Value }); isValidator {
					gotConfig.Options[i].Value = validator.Underlying()
				}

				assert.Equal(
					t, wantConfig.Options[i],
					gotConfig.Options[i],
					"option %q",
					wantConfig.Options[i].Name,
				)
			}
			w.Cancel()
			w.RequireSuccess()
		})
	})
}

// TestServer_InvalidSSHDeploymentConfig checks that unsafe SSH config flags are
// rejected at startup, before any database connection, so these invocations
// fail fast.
func TestServer_InvalidSSHDeploymentConfig(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name    string
		flag    string
		wantErr string
	}{
		{
			name:    "HostnameSuffixLeadingDot",
			flag:    "--workspace-hostname-suffix=.coder",
			wantErr: "workspace hostname suffix",
		},
		{
			name:    "HostnameSuffixNewline",
			flag:    "--workspace-hostname-suffix=coder\nHost *",
			wantErr: "workspace hostname suffix",
		},
		{
			name:    "HostnamePrefixNewline",
			flag:    "--ssh-hostname-prefix=coder.\nHost *",
			wantErr: "workspace hostname prefix",
		},
		{
			name:    "HostnamePrefixGlob",
			flag:    "--ssh-hostname-prefix=*",
			wantErr: `workspace hostname prefix "*" must not contain glob characters`,
		},
		{
			name:    "HostnamePrefixQuestionMark",
			flag:    "--ssh-hostname-prefix=coder?.",
			wantErr: `workspace hostname prefix "coder?." must not contain glob characters`,
		},
		{
			name:    "SSHOptionUnparseable",
			flag:    "--ssh-config-options=NoSeparatorOption",
			wantErr: "parse ssh config options",
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			inv, _ := clitest.New(t, "server", tc.flag)
			err := inv.WithContext(ctx).Run()
			require.Error(t, err)
			require.ErrorContains(t, err, tc.wantErr)
		})
	}
}

//nolint:tparallel,paralleltest // This test sets environment variables.
func TestServer_ExternalAuthGitHubDefaultProvider(t *testing.T) {
	type testCase struct {
		name               string
		args               []string
		env                map[string]string
		createUserPreStart bool
		expectedProviders  []string
	}

	run := func(t *testing.T, tc testCase) {
		ctx := testutil.Context(t, testutil.WaitLong)

		unsetPrefixedEnv := func(prefix string) {
			t.Helper()
			for _, envVar := range os.Environ() {
				envKey, _, found := strings.Cut(envVar, "=")
				if !found || !strings.HasPrefix(envKey, prefix) {
					continue
				}
				value, had := os.LookupEnv(envKey)
				require.True(t, had)
				require.NoError(t, os.Unsetenv(envKey))
				keyCopy := envKey
				valueCopy := value
				t.Cleanup(func() {
					// This is for setting/unsetting a number of prefixed env vars.
					// t.Setenv doesn't cover this use case.
					// nolint:usetesting
					_ = os.Setenv(keyCopy, valueCopy)
				})
			}
		}
		unsetPrefixedEnv("CODER_EXTERNAL_AUTH_")
		unsetPrefixedEnv("CODER_GITAUTH_")

		dbURL, err := dbtestutil.Open(t)
		require.NoError(t, err)
		db, _ := dbtestutil.NewDB(t, dbtestutil.WithURL(dbURL))

		const (
			existingUserEmail    = "existing-user@coder.com"
			existingUserUsername = "existing-user"
			existingUserPassword = "SomeSecurePassword!"
		)
		if tc.createUserPreStart {
			hashedPassword, err := userpassword.Hash(existingUserPassword)
			require.NoError(t, err)
			_ = dbgen.User(t, db, database.User{
				Email:          existingUserEmail,
				Username:       existingUserUsername,
				HashedPassword: []byte(hashedPassword),
			})
		}

		args := []string{
			"server",
			"--postgres-url", dbURL,
			"--http-address", "127.0.0.1:0",
			"--access-url", "https://example.com",
		}
		args = append(args, tc.args...)

		inv, cfg := clitest.New(t, args...)
		for envKey, value := range tc.env {
			t.Setenv(envKey, value)
		}
		clitest.Start(t, inv)

		accessURL := waitAccessURL(t, cfg)
		client := codersdk.New(accessURL)

		if tc.createUserPreStart {
			loginResp, err := client.LoginWithPassword(ctx, codersdk.LoginWithPasswordRequest{
				Email:    existingUserEmail,
				Password: existingUserPassword,
			})
			require.NoError(t, err)
			client.SetSessionToken(loginResp.SessionToken)
		} else {
			_ = coderdtest.CreateFirstUser(t, client)
		}

		externalAuthResp, err := client.ListExternalAuths(ctx)
		require.NoError(t, err)

		gotProviders := map[string]codersdk.ExternalAuthLinkProvider{}
		for _, provider := range externalAuthResp.Providers {
			gotProviders[provider.ID] = provider
		}
		require.Len(t, gotProviders, len(tc.expectedProviders))

		for _, providerID := range tc.expectedProviders {
			provider, ok := gotProviders[providerID]
			require.Truef(t, ok, "expected provider %q to be configured", providerID)
			if providerID == codersdk.EnhancedExternalAuthProviderGitHub.String() {
				require.Equal(t, codersdk.EnhancedExternalAuthProviderGitHub.String(), provider.Type)
				require.True(t, provider.Device)
			}
		}
	}

	for _, tc := range []testCase{
		{
			name:              "NewDeployment_NoExplicitProviders_InjectsDefaultGithub",
			expectedProviders: []string{codersdk.EnhancedExternalAuthProviderGitHub.String()},
		},
		{
			name:               "ExistingDeployment_DoesNotInjectDefaultGithub",
			createUserPreStart: true,
			expectedProviders:  nil,
		},
		{
			name: "DefaultProviderDisabled_DoesNotInjectDefaultGithub",
			args: []string{
				"--external-auth-github-default-provider-enable=false",
			},
			expectedProviders: nil,
		},
		{
			name: "ExplicitProviderViaConfig_DoesNotInjectDefaultGithub",
			args: []string{
				`--external-auth-providers=[{"type":"gitlab","client_id":"config-client-id"}]`,
			},
			expectedProviders: []string{codersdk.EnhancedExternalAuthProviderGitLab.String()},
		},
		{
			name: "ExplicitProviderViaEnv_DoesNotInjectDefaultGithub",
			env: map[string]string{
				"CODER_EXTERNAL_AUTH_0_TYPE":      codersdk.EnhancedExternalAuthProviderGitLab.String(),
				"CODER_EXTERNAL_AUTH_0_CLIENT_ID": "env-client-id",
			},
			expectedProviders: []string{codersdk.EnhancedExternalAuthProviderGitLab.String()},
		},
		{
			name: "ExplicitProviderViaLegacyEnv_DoesNotInjectDefaultGithub",
			env: map[string]string{
				"CODER_GITAUTH_0_TYPE":      codersdk.EnhancedExternalAuthProviderGitLab.String(),
				"CODER_GITAUTH_0_CLIENT_ID": "legacy-env-client-id",
			},
			expectedProviders: []string{codersdk.EnhancedExternalAuthProviderGitLab.String()},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run(t, tc)
		})
	}
}

//nolint:paralleltest // This test sets environment variables.
func TestServer_Logging_NoParallel(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(func() { server.Close() })

	// Speed up stackdriver test by using custom host. This is like
	// saying we're running on GCE, so extra checks are skipped.
	//
	// Note, that the server isn't actually hit by the test, unsure why
	// but kept just in case.
	//
	// From cloud.google.com/go/compute/metadata/metadata.go (used by coder/slog):
	//
	// metadataHostEnv is the environment variable specifying the
	// GCE metadata hostname.  If empty, the default value of
	// metadataIP ("169.254.169.254") is used instead.
	// This is variable name is not defined by any spec, as far as
	// I know; it was made up for the Go package.
	t.Setenv("GCE_METADATA_HOST", server.URL)

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitSuperLong)
	defer cancelFunc()

	sinks := []struct {
		flag string
		file string
	}{
		{flag: "--log-human", file: testutil.TempFile(t, "", "coder-logging-test-*")},
		{flag: "--log-json", file: testutil.TempFile(t, "", "coder-logging-test-*")},
		{flag: "--log-stackdriver", file: testutil.TempFile(t, "", "coder-logging-test-*")},
	}
	args := []string{
		"server",
		"--log-filter=.*",
		dbArg(t),
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		"--provisioner-daemons=3",
		"--provisioner-types=echo",
	}
	for _, sink := range sinks {
		args = append(args, sink.flag, sink.file)
	}

	// NOTE(mafredri): This test might end up downloading Terraform
	// which can take a long time and end up failing the test.
	// This is why we wait extra long below for server to listen on
	// HTTP.
	inv, _ := clitest.New(t, args...)
	// Attach expecter so we get debug output from the command if this test
	// fails.
	stdout := expecter.NewAttachedToInvocation(t, inv)

	startIgnoringPostgresQueryCancel(t, inv.WithContext(ctx))

	// Wait for server to listen on HTTP, this is a good
	// starting point for expecting logs.
	_ = stdout.ExpectMatch(ctx, "Started HTTP listener at")

	for _, sink := range sinks {
		loggingWaitFile(t, sink.file, testutil.WaitSuperLong)
	}
}

func loggingWaitFile(t *testing.T, fiName string, dur time.Duration) {
	var lastStat os.FileInfo
	require.Eventually(t, func() bool {
		var err error
		lastStat, err = os.Stat(fiName)
		if err != nil {
			if !os.IsNotExist(err) {
				t.Fatalf("unexpected error: %v", err)
			}
			return false
		}
		return lastStat.Size() > 0
	},
		dur, //nolint:gocritic
		testutil.IntervalFast,
		"file at %s should exist, last stat: %+v",
		fiName, lastStat,
	)
}

func TestServer_Production(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "linux" || testing.Short() {
		// Skip on non-Linux because it spawns a PostgreSQL instance.
		t.SkipNow()
	}

	// Postgres + race detector + CI = slow.
	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitSuperLong*3)
	defer cancelFunc()

	inv, cfg := clitest.New(t,
		"server",
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		dbArg(t),
		"--cache-dir", t.TempDir(),
	)
	clitest.Start(t, inv.WithContext(ctx))
	accessURL := waitAccessURL(t, cfg)
	client := codersdk.New(accessURL)

	_, err := client.CreateFirstUser(ctx, coderdtest.FirstUserParams)
	require.NoError(t, err)
}

//nolint:tparallel,paralleltest // This test sets environment variables.
func TestServer_TelemetryDisable(t *testing.T) {
	// Set the default telemetry to true (normally disabled in tests).
	t.Setenv("CODER_TEST_TELEMETRY_DEFAULT_ENABLE", "true")

	for _, tt := range []struct {
		key  string
		val  string
		want bool
	}{
		{"", "", true},
		{"CODER_TELEMETRY_ENABLE", "true", true},
		{"CODER_TELEMETRY_ENABLE", "false", false},
		{"CODER_TELEMETRY", "true", true},
		{"CODER_TELEMETRY", "false", false},
	} {
		t.Run(fmt.Sprintf("%s=%s", tt.key, tt.val), func(t *testing.T) {
			t.Parallel()
			var b bytes.Buffer
			inv, _ := clitest.New(t, "server", "--write-config")
			inv.Stdout = &b
			inv.Environ.Set(tt.key, tt.val)
			clitest.Run(t, inv)

			var dv codersdk.DeploymentValues
			err := yaml.Unmarshal(b.Bytes(), &dv)
			require.NoError(t, err)
			assert.Equal(t, tt.want, dv.Telemetry.Enable.Value())
		})
	}
}

//nolint:tparallel,paralleltest // This test cannot be run in parallel due to signal handling.
func TestServer_InterruptShutdown(t *testing.T) {
	t.Skip("This test issues an interrupt signal which will propagate to the test runner.")

	if runtime.GOOS == "windows" {
		// Sending interrupt signal isn't supported on Windows!
		t.SkipNow()
	}
	ctx, cancelFunc := context.WithCancel(context.Background())
	defer cancelFunc()

	root, cfg := clitest.New(t,
		"server",
		dbArg(t),
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		"--provisioner-daemons", "1",
		"--cache-dir", t.TempDir(),
	)
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- root.WithContext(ctx).Run()
	}()
	_ = waitAccessURL(t, cfg)
	currentProcess, err := os.FindProcess(os.Getpid())
	require.NoError(t, err)
	err = currentProcess.Signal(os.Interrupt)
	require.NoError(t, err)
	// We cannot send more signals here, because it's possible Coder
	// has already exited, which could cause the test to fail due to interrupt.
	err = <-serverErr
	require.NoError(t, err)
}

// TestServer_AIGatewayShutdownOrdering is a regression test for a shutdown
// ordering bug. The in-memory AI Gateway daemon registers itself with the
// API WebsocketWaitGroup, so it must be closed before coderAPICloser.Close()
// waits on that group. If it isn't, API.Close() blocks for the full 10s
// WebsocketWaitGroup timeout, logs "websocket shutdown timed out after 10
// seconds", and keeps heavy server-test state live for an extra 10s. On
// Windows test-go-pg this extra shutdown tail overlapped across concurrent
// package binaries and OOMed the runner.
func TestServer_AIGatewayShutdownOrdering(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitLong))
	defer cancel()

	inv, cfg := clitest.New(t,
		"server",
		dbArg(t),
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		"--cache-dir", t.TempDir(),
		// Explicit so the test catches the regression even if the
		// default for ai-gateway-enabled is ever flipped back to false.
		"--ai-gateway-enabled=true",
	)

	serverErr := make(chan error, 1)
	go func() {
		serverErr <- inv.WithContext(ctx).Run()
	}()

	// Wait for the server to come up so the in-memory AI Gateway daemon
	// is registered with the API and the WebsocketWaitGroup is nonzero.
	_ = waitAccessURL(t, cfg)

	// The WebsocketWaitGroup timeout in coderd.API.Close() is hard coded
	// to 10s, so any value comfortably below 10s catches the regression
	// while leaving headroom for slow CI runners.
	shutdownStart := time.Now()
	cancel()
	if err := <-serverErr; err != nil {
		require.ErrorIs(t, err, context.Canceled)
	}
	require.Less(t, time.Since(shutdownStart), 8*time.Second,
		"graceful shutdown took too long; the in-memory AI Gateway daemon is "+
			"likely not being closed before coderAPICloser.Close()")
}

// TestServer_AIGatewayEmbedded verifies that the in-memory AI Gateway starts
// only when both --ai-gateway-enabled and --ai-gateway-embedded-enabled are
// true.
func TestServer_AIGatewayEmbedded(t *testing.T) {
	t.Parallel()

	const embeddedStartLog = "starting in-memory aibridge daemon"

	for _, tc := range []struct {
		name          string
		enabled       string
		embedded      string
		expectStarted bool
	}{
		{name: "BothEnabled", enabled: "true", embedded: "true", expectStarted: true},
		{name: "EmbeddedDisabled", enabled: "true", embedded: "false", expectStarted: false},
		{name: "GatewayDisabled", enabled: "false", embedded: "true", expectStarted: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			inv, cfg := clitest.New(t,
				"server",
				dbArg(t),
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--cache-dir", t.TempDir(),
				"--verbose",
				"--ai-gateway-enabled="+tc.enabled,
				"--ai-gateway-embedded-enabled="+tc.embedded,
			)
			out := testutil.NewWaitBuffer()
			inv.Stdout = out
			inv.Stderr = out
			clitest.Start(t, inv)

			// The embedded daemon is created synchronously before the access
			// URL is written, so its startup log is present by then if it
			// started at all.
			_ = waitAccessURL(t, cfg)
			if tc.expectStarted {
				require.Contains(t, out.String(), embeddedStartLog)
			} else {
				require.NotContains(t, out.String(), embeddedStartLog)
			}
		})
	}
}

// The built-in provisioner daemons accept the job types that
// --provisioner-job-types gives.
func TestServer_ProvisionerJobTypes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		args []string
		want []database.ProvisionerJobType
	}{
		{
			name: "Default",
			want: []database.ProvisionerJobType{
				database.ProvisionerJobTypeTemplateVersionImport,
				database.ProvisionerJobTypeWorkspaceBuild,
				database.ProvisionerJobTypeTemplateVersionDryRun,
			},
		},
		{
			name: "Given",
			args: []string{"--provisioner-job-types", "foundation_build,workspace_build"},
			want: []database.ProvisionerJobType{
				database.ProvisionerJobTypeWorkspaceBuild,
				database.ProvisionerJobTypeFoundationBuild,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			dbURL, err := dbtestutil.Open(t)
			require.NoError(t, err)
			args := append([]string{
				"server",
				"--postgres-url", dbURL,
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--provisioner-daemons", "1",
				"--cache-dir", t.TempDir(),
			}, tc.args...)
			inv, cfg := clitest.New(t, args...)
			clitest.Start(t, inv)
			_ = waitAccessURL(t, cfg)

			sqlDB, err := cli.ConnectToPostgres(ctx, testutil.Logger(t), "postgres", dbURL, nil)
			require.NoError(t, err)
			defer sqlDB.Close()
			db := database.New(sqlDB)
			var daemons []database.ProvisionerDaemon
			testutil.Eventually(ctx, t, func(ctx context.Context) bool {
				daemons, err = db.GetProvisionerDaemons(ctx)
				return assert.NoError(t, err) && len(daemons) == 1
			}, testutil.IntervalFast)
			require.Equal(t, tc.want, daemons[0].JobTypes)
		})
	}

	// The server refuses a value that is no job type.
	t.Run("Unknown", func(t *testing.T) {
		t.Parallel()

		// The server refuses the value before it connects to the database.
		ctx := testutil.Context(t, testutil.WaitShort)
		inv, _ := clitest.New(t,
			"server",
			"--postgres-url", "postgres://example.com",
			"--provisioner-job-types", "unknown",
		)
		err := inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, `job type "unknown" is not supported`)
	})
}

// The server waits for a foundation Apply that one of its built-in
// provisioner daemons runs when it gets an interrupt, and does not cancel
// it. A second stop signal ends the wait.
func TestServer_InterruptWaitsForFoundationApply(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("The command of the resource is a POSIX shell command.")
	}

	// overFourMiB is the size of the value of the resource padding. With it
	// the state that Terraform returns, in the result of the Apply and in
	// its failure, is larger than 4 MiB.
	const overFourMiB = 5 << 20

	for _, tc := range []struct {
		name string
		// secondSignal ends the wait. Without it the Apply is let finish.
		secondSignal bool
	}{
		{name: "Finishes"},
		{name: "SecondSignal", secondSignal: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitSuperLong)
			dbURL, err := dbtestutil.Open(t)
			require.NoError(t, err)
			inv, cfg := clitest.New(t,
				"server",
				"--postgres-url", dbURL,
				"--http-address", "127.0.0.1:0",
				"--access-url", "http://example.com",
				"--provisioner-daemons", "1",
				"--provisioner-job-types", "foundation_build",
				"--experiments", "foundations",
				"--cache-dir", t.TempDir(),
				"--verbose",
			)
			// The server registers the stop signals with the interrupt
			// only after its first signal: they are then the second one.
			interrupt := make(chan context.CancelFunc, 1)
			secondSignal := make(chan context.CancelFunc, 4)
			inv = inv.WithTestSignalNotifyContext(t, func(parent context.Context, signals ...os.Signal) (context.Context, context.CancelFunc) {
				signalCtx, signal := context.WithCancel(parent)
				switch {
				case reflect.DeepEqual(cli.InterruptSignals, signals):
					interrupt <- signal
				case reflect.DeepEqual(cli.StopSignals, signals):
					secondSignal <- signal
				}
				return signalCtx, signal
			})
			stdout := expecter.NewAttachedToInvocation(t, inv)
			serverErr := make(chan error, 1)
			go func() {
				serverErr <- inv.WithContext(ctx).Run()
			}()
			client := codersdk.New(waitAccessURL(t, cfg))
			owner := coderdtest.CreateFirstUser(t, client)
			templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))
			admin := codersdk.NewExperimentalClient(templateAdmin)

			// The command of the second resource runs for as long as the
			// file hold exists.
			started := filepath.Join(t.TempDir(), "started")
			hold := filepath.Join(t.TempDir(), "hold")
			require.NoError(t, os.WriteFile(hold, nil, 0o600))
			t.Cleanup(func() { _ = os.Remove(hold) })
			foundation, err := admin.CreateFoundation(ctx, owner.OrganizationID, codersdk.CreateFoundationRequest{Name: "network"})
			require.NoError(t, err)
			// Terraform's range gives at most 1024 values.
			const paddingParts = 1024
			file, err := admin.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(testutil.CreateTar(t, map[string]string{
				"main.tf": fmt.Sprintf(`
resource "terraform_data" "network" {
  input = "10.0.0.0/16"
}

resource "terraform_data" "padding" {
  input = join("", [for i in range(%d) : %q])
}

resource "terraform_data" "slow" {
  depends_on = [terraform_data.network, terraform_data.padding]

  provisioner "local-exec" {
    command = "touch '%s'; while [ -e '%s' ]; do sleep 0.1; done"
  }
}
`, paddingParts, strings.Repeat("x", overFourMiB/paddingParts), started, hold),
			})))
			require.NoError(t, err)
			_, err = admin.CreateFoundationVersion(ctx, owner.OrganizationID, foundation.Name, codersdk.CreateFoundationVersionRequest{FileID: file.ID})
			require.NoError(t, err)
			plan, err := admin.CreateFoundationPlan(ctx, owner.OrganizationID, foundation.Name, codersdk.CreateFoundationPlanRequest{})
			require.NoError(t, err)
			testutil.Eventually(ctx, t, func(ctx context.Context) bool {
				plan, err = admin.FoundationBuild(ctx, owner.OrganizationID, foundation.Name, plan.ID.String())
				return assert.NoError(t, err) && plan.Job.CompletedAt != nil
			}, testutil.IntervalFast)
			require.Equal(t, codersdk.ProvisionerJobSucceeded, plan.Job.Status, plan.Job.Error)
			apply, err := admin.CreateFoundationApply(ctx, owner.OrganizationID, foundation.Name, codersdk.CreateFoundationApplyRequest{PlanBuildID: plan.ID})
			require.NoError(t, err)
			testutil.Eventually(ctx, t, func(context.Context) bool {
				_, err := os.Stat(started)
				return err == nil
			}, testutil.IntervalFast)

			testutil.TryReceive(ctx, t, interrupt)()
			// The server says which build it waits for, on its output
			// and in its log, before it shuts anything down.
			stdout.ExpectMatch(ctx, fmt.Sprintf("Waiting for the apply of foundation %q (build %s) to finish. A further stop signal ends the wait and kills Terraform: the state that Terraform wrote is then saved only if coderd takes the result.", foundation.Name, apply.ID))
			stdout.ExpectRegexMatch(ctx, "waiting for a foundation build to finish, a further stop signal ends the wait.*foundation_build_id="+apply.ID.String())
			stdout.ExpectMatch(ctx, "Shutting down API server")
			if tc.secondSignal {
				testutil.TryReceive(ctx, t, secondSignal)()
				stdout.ExpectMatch(ctx, fmt.Sprintf("Ending the wait for the apply of foundation %q (build %s): Terraform is killed", foundation.Name, apply.ID))
			} else {
				// The Apply runs on past the time that a canceled job
				// gets.
				stdout.ExpectMatch(ctx, "still waiting for a foundation build to finish")
				require.NoError(t, os.Remove(hold))
			}
			require.NoError(t, testutil.TryReceive(ctx, t, serverErr))

			// The server stored the result of the Apply before it exited.
			sqlDB, err := cli.ConnectToPostgres(ctx, testutil.Logger(t), "postgres", dbURL, nil)
			require.NoError(t, err)
			defer sqlDB.Close()
			db := database.New(sqlDB)
			job, err := db.GetProvisionerJobByID(ctx, apply.Job.ID)
			require.NoError(t, err)
			require.True(t, job.CompletedAt.Valid)
			stored, err := db.GetFoundationBuildProvisionerStateByID(ctx, apply.ID)
			require.NoError(t, err)
			var state struct {
				Resources []struct {
					Name string `json:"name"`
				} `json:"resources"`
			}
			require.NoError(t, json.Unmarshal(stored.ProvisionerState, &state))
			var resources []string
			for _, resource := range state.Resources {
				resources = append(resources, resource.Name)
			}
			require.Greater(t, len(stored.ProvisionerState), overFourMiB)
			if tc.secondSignal {
				// Terraform was killed while it created the last resource.
				require.Equal(t, string(codersdk.TerraformKilled), job.ErrorCode.String)
				require.ElementsMatch(t, []string{"network", "padding"}, resources)
			} else {
				require.False(t, job.Error.Valid, job.Error.String)
				require.ElementsMatch(t, []string{"network", "padding", "slow"}, resources)
			}
		})
	}
}

// The server cancels a workspace build that one of its built-in provisioner
// daemons runs when it gets an interrupt.
func TestServer_InterruptCancelsWorkspaceBuild(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitSuperLong)
	dbURL, err := dbtestutil.Open(t)
	require.NoError(t, err)
	inv, cfg := clitest.New(t,
		"server",
		"--postgres-url", dbURL,
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		"--provisioner-daemons", "1",
		"--provisioner-types", "echo",
		"--cache-dir", t.TempDir(),
	)
	interrupt := make(chan context.CancelFunc, 1)
	inv = inv.WithTestSignalNotifyContext(t, func(parent context.Context, signals ...os.Signal) (context.Context, context.CancelFunc) {
		signalCtx, signal := context.WithCancel(parent)
		if reflect.DeepEqual(cli.InterruptSignals, signals) {
			interrupt <- signal
		}
		return signalCtx, signal
	})
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- inv.WithContext(ctx).Run()
	}()
	client := codersdk.New(waitAccessURL(t, cfg))
	owner := coderdtest.CreateFirstUser(t, client)
	templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))

	// The apply step of the build logs a line and runs until it is
	// canceled.
	version := coderdtest.CreateTemplateVersion(t, templateAdmin, owner.OrganizationID, &echo.Responses{
		Parse:          echo.ParseComplete,
		ProvisionInit:  echo.InitComplete,
		ProvisionPlan:  echo.PlanComplete,
		ProvisionGraph: echo.GraphComplete,
		ProvisionApply: []*proto.Response{{Type: &proto.Response_Log{
			Log: &proto.Log{Level: proto.LogLevel_INFO, Output: "the apply runs"},
		}}},
	})
	coderdtest.AwaitTemplateVersionJobCompleted(t, templateAdmin, version.ID)
	template := coderdtest.CreateTemplate(t, templateAdmin, owner.OrganizationID, version.ID)
	workspace := coderdtest.CreateWorkspace(t, templateAdmin, template.ID)
	logs, closer, err := templateAdmin.WorkspaceBuildLogsAfter(ctx, workspace.LatestBuild.ID, 0)
	require.NoError(t, err)
	defer closer.Close()
	for {
		log := testutil.RequireReceive(ctx, t, logs)
		if log.Output == "the apply runs" {
			break
		}
	}

	testutil.TryReceive(ctx, t, interrupt)()
	require.NoError(t, testutil.TryReceive(ctx, t, serverErr))

	sqlDB, err := cli.ConnectToPostgres(ctx, testutil.Logger(t), "postgres", dbURL, nil)
	require.NoError(t, err)
	defer sqlDB.Close()
	job, err := database.New(sqlDB).GetProvisionerJobByID(ctx, workspace.LatestBuild.Job.ID)
	require.NoError(t, err)
	require.True(t, job.CompletedAt.Valid)
	require.Equal(t, "canceled", job.Error.String)
}

// A second stop signal changes nothing when no foundation Apply or Destroy
// runs: the server goes on waiting for the workspace build that one of its
// built-in provisioner daemons runs.
func TestServer_SecondSignalWithoutFoundationBuild(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("The command of the resource is a POSIX shell command.")
	}

	ctx := testutil.Context(t, testutil.WaitSuperLong)
	dbURL, err := dbtestutil.Open(t)
	require.NoError(t, err)
	inv, cfg := clitest.New(t,
		"server",
		"--postgres-url", dbURL,
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		"--provisioner-daemons", "1",
		"--cache-dir", t.TempDir(),
	)
	// A stop signal that is no interrupt has the server wait for the jobs
	// of its daemons.
	stop := make(chan context.CancelFunc, 1)
	secondSignal := make(chan context.CancelFunc, 4)
	inv = inv.WithTestSignalNotifyContext(t, func(parent context.Context, signals ...os.Signal) (context.Context, context.CancelFunc) {
		signalCtx, signal := context.WithCancel(parent)
		switch {
		case reflect.DeepEqual(cli.StopSignalsNoInterrupt, signals):
			stop <- signal
		case reflect.DeepEqual(cli.StopSignals, signals):
			secondSignal <- signal
		}
		return signalCtx, signal
	})
	stdout := expecter.NewAttachedToInvocation(t, inv)
	serverErr := make(chan error, 1)
	go func() {
		serverErr <- inv.WithContext(ctx).Run()
	}()
	client := codersdk.New(waitAccessURL(t, cfg))
	owner := coderdtest.CreateFirstUser(t, client)
	templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))

	// The command of the resource runs when a workspace starts, for as long
	// as the file hold exists. It answers the file ping with the file pong.
	dir := t.TempDir()
	started, hold, ping, pong := filepath.Join(dir, "started"), filepath.Join(dir, "hold"), filepath.Join(dir, "ping"), filepath.Join(dir, "pong")
	require.NoError(t, os.WriteFile(hold, nil, 0o600))
	t.Cleanup(func() { _ = os.Remove(hold) })
	file, err := templateAdmin.Upload(ctx, codersdk.ContentTypeTar, bytes.NewReader(testutil.CreateTar(t, map[string]string{
		"main.tf": fmt.Sprintf(`
resource "terraform_data" "slow" {
  provisioner "local-exec" {
    command = "touch '%s'; while [ -e '%s' ]; do if [ -e '%s' ]; then touch '%s'; fi; sleep 0.1; done"
  }
}
`, started, hold, ping, pong),
	})))
	require.NoError(t, err)
	version, err := templateAdmin.CreateTemplateVersion(ctx, owner.OrganizationID, codersdk.CreateTemplateVersionRequest{
		Name:          testutil.GetRandomName(t),
		FileID:        file.ID,
		StorageMethod: codersdk.ProvisionerStorageMethodFile,
		Provisioner:   codersdk.ProvisionerTypeTerraform,
	})
	require.NoError(t, err)
	coderdtest.AwaitTemplateVersionJobCompletedWithTimeout(t, templateAdmin, version.ID, testutil.WaitSuperLong)
	template := coderdtest.CreateTemplate(t, templateAdmin, owner.OrganizationID, version.ID)
	workspace := coderdtest.CreateWorkspace(t, templateAdmin, template.ID)
	exists := func(path string) func(context.Context) bool {
		return func(context.Context) bool {
			_, err := os.Stat(path)
			return err == nil
		}
	}
	testutil.Eventually(ctx, t, exists(started), testutil.IntervalFast)

	testutil.TryReceive(ctx, t, stop)()
	testutil.TryReceive(ctx, t, secondSignal)()
	// The build runs on after the second signal, and the server waits for
	// it to the end.
	require.NoError(t, os.WriteFile(ping, nil, 0o600))
	testutil.Eventually(ctx, t, exists(pong), testutil.IntervalFast)
	require.NoError(t, os.Remove(hold))
	stdout.ExpectNoMatchBefore(ctx, "Failed to shut down provisioner daemon", "Waiting for WebSocket connections to close")
	require.NoError(t, testutil.TryReceive(ctx, t, serverErr))

	// The server stored the result of the build before it exited.
	sqlDB, err := cli.ConnectToPostgres(ctx, testutil.Logger(t), "postgres", dbURL, nil)
	require.NoError(t, err)
	defer sqlDB.Close()
	job, err := database.New(sqlDB).GetProvisionerJobByID(ctx, workspace.LatestBuild.Job.ID)
	require.NoError(t, err)
	require.True(t, job.CompletedAt.Valid)
	require.False(t, job.Error.Valid, job.Error.String)
}

func TestServer_GracefulShutdown(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		// Sending interrupt signal isn't supported on Windows!
		t.SkipNow()
	}
	ctx, cancelFunc := context.WithCancel(context.Background())
	defer cancelFunc()

	root, cfg := clitest.New(t,
		"server",
		dbArg(t),
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		"--provisioner-daemons", "1",
		"--cache-dir", t.TempDir(),
	)
	var stopFunc context.CancelFunc
	root = root.WithTestSignalNotifyContext(t, func(parent context.Context, signals ...os.Signal) (context.Context, context.CancelFunc) {
		if !reflect.DeepEqual(cli.StopSignalsNoInterrupt, signals) {
			return context.WithCancel(ctx)
		}
		var ctx context.Context
		ctx, stopFunc = context.WithCancel(parent)
		return ctx, stopFunc
	})
	serverErr := make(chan error, 1)
	stdout := expecter.NewAttachedToInvocation(t, root)
	go func() {
		serverErr <- root.WithContext(ctx).Run()
	}()
	_ = waitAccessURL(t, cfg)
	// It's fair to assume `stopFunc` isn't nil here, because the server
	// has started and access URL is propagated.
	stopFunc()
	stdout.ExpectMatch(ctx, "waiting for provisioner jobs to complete")
	err := <-serverErr
	require.NoError(t, err)
}

func BenchmarkServerHelp(b *testing.B) {
	// server --help is a good proxy for measuring the
	// constant overhead of each command.

	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		inv, _ := clitest.New(b, "server", "--help")
		inv.Stdout = io.Discard
		inv.Stderr = io.Discard
		err := inv.Run()
		require.NoError(b, err)
	}
}

func generateTLSCertificate(t testing.TB, commonName ...string) (certPath, keyPath string) {
	dir := t.TempDir()

	commonNameStr := "localhost"
	if len(commonName) > 0 {
		commonNameStr = commonName[0]
	}
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	template := x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			Organization: []string{"Acme Co"},
			CommonName:   commonNameStr,
		},
		DNSNames:  []string{commonNameStr},
		NotBefore: time.Now(),
		NotAfter:  time.Now().Add(time.Hour * 24 * 180),

		KeyUsage:              x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
		IPAddresses:           []net.IP{net.ParseIP("127.0.0.1")},
	}

	derBytes, err := x509.CreateCertificate(rand.Reader, &template, &template, &privateKey.PublicKey, privateKey)
	require.NoError(t, err)
	certFile, err := os.CreateTemp(dir, "")
	require.NoError(t, err)
	defer certFile.Close()
	_, err = certFile.Write(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: derBytes}))
	require.NoError(t, err)
	privateKeyBytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	require.NoError(t, err)
	keyFile, err := os.CreateTemp(dir, "")
	require.NoError(t, err)
	defer keyFile.Close()
	err = pem.Encode(keyFile, &pem.Block{Type: "PRIVATE KEY", Bytes: privateKeyBytes})
	require.NoError(t, err)
	return certFile.Name(), keyFile.Name()
}

func waitAccessURL(t *testing.T, cfg config.Root) *url.URL {
	t.Helper()

	var err error
	var rawURL string
	require.Eventually(t, func() bool {
		rawURL, err = cfg.URL().Read()
		return err == nil && rawURL != ""
	}, testutil.WaitLong, testutil.IntervalFast, "failed to get access URL")

	accessURL, err := url.Parse(rawURL)
	require.NoError(t, err, "failed to parse access URL")

	return accessURL
}

func TestServerYAMLConfig(t *testing.T) {
	t.Parallel()

	var deployValues codersdk.DeploymentValues
	opts := deployValues.Options()

	err := opts.SetDefaults()
	require.NoError(t, err)

	n, err := opts.MarshalYAML()
	require.NoError(t, err)

	// Sanity-check that we can read the config back in.
	err = opts.UnmarshalYAML(n.(*yaml.Node))
	require.NoError(t, err)

	var wantBuf bytes.Buffer
	enc := yaml.NewEncoder(&wantBuf)
	enc.SetIndent(2)
	err = enc.Encode(n)
	require.NoError(t, err)

	clitest.TestGoldenFile(t, "server-config.yaml", wantBuf.Bytes(), nil)
}

func TestConnectToPostgres(t *testing.T) {
	t.Parallel()

	t.Run("Migrate", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
		t.Cleanup(cancel)

		sink := testutil.NewFakeSink(t)

		dbURL, err := dbtestutil.Open(t)
		require.NoError(t, err)

		sqlDB, err := cli.ConnectToPostgres(ctx, sink.Logger(), "postgres", dbURL, migrations.Up)
		require.NoError(t, err)
		t.Cleanup(func() {
			_ = sqlDB.Close()
		})
		require.NoError(t, sqlDB.PingContext(ctx))

		// The test database is already migrated, so the migrations report
		// that, under the "migrations" logger name operators filter on.
		upToDate := sink.Entries(func(e slog.SinkEntry) bool {
			return e.Message == "database schema is up to date"
		})
		require.Len(t, upToDate, 1)
		require.Equal(t, []string{"migrations"}, upToDate[0].LoggerNames)
	})

	t.Run("NoMigrate", func(t *testing.T) {
		t.Parallel()

		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
		t.Cleanup(cancel)

		log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

		dbURL, err := dbtestutil.Open(t)
		require.NoError(t, err)

		okDB, err := cli.ConnectToPostgres(ctx, log, "postgres", dbURL, nil)
		require.NoError(t, err)
		defer okDB.Close()

		// Set the migration number forward
		_, err = okDB.Exec(`UPDATE schema_migrations SET version = version + 1`)
		require.NoError(t, err)

		_, err = cli.ConnectToPostgres(ctx, log, "postgres", dbURL, nil)
		require.Error(t, err)
		require.ErrorContains(t, err, "database needs migration")

		require.NoError(t, okDB.PingContext(ctx))
	})
}

func TestServer_DisabledDERP_EmptyBaseMap(t *testing.T) {
	t.Parallel()

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitShort)
	defer cancelFunc()

	// Try to start a server with the built-in DERP server disabled and no
	// external DERP map.
	inv, cfg := clitest.New(t,
		"server",
		dbArg(t),
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		"--derp-server-enable=false",
	)
	startIgnoringPostgresQueryCancel(t, inv.WithContext(ctx))
	waitAccessURL(t, cfg)
}

func TestServer_DisabledDERP_ExternalMap(t *testing.T) {
	t.Parallel()

	derpMap, _ := tailnettest.RunDERPAndSTUN(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpapi.Write(context.Background(), w, http.StatusOK, derpMap)
	}))
	t.Cleanup(srv.Close)

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitShort)
	defer cancelFunc()

	// Try to start a server with the built-in DERP server disabled and an
	// external DERP map.
	inv, cfg := clitest.New(t,
		"server",
		dbArg(t),
		"--http-address", "127.0.0.1:0",
		"--access-url", "http://example.com",
		"--derp-server-enable=false",
		"--derp-config-url", srv.URL,
	)
	startIgnoringPostgresQueryCancel(t, inv.WithContext(ctx))
	accessURL := waitAccessURL(t, cfg)
	derpURL, err := accessURL.Parse("/derp")
	require.NoError(t, err)

	c, err := derphttp.NewClient(key.NewNode(), derpURL.String(), func(format string, args ...any) {})
	require.NoError(t, err)

	// DERP should fail to connect
	err = c.Connect(ctx)
	require.Error(t, err)
}

type runServerOpts struct {
	waitForSnapshot               bool
	telemetryDisabled             bool
	waitForTelemetryDisabledCheck bool
	name                          string
}

func TestServer_TelemetryDisabled_FinalReport(t *testing.T) {
	t.Parallel()

	telemetryServerURL, deployment, snapshot := mockTelemetryServer(t)
	dbConnURL, err := dbtestutil.Open(t)
	require.NoError(t, err)

	cacheDir := t.TempDir()
	runServer := func(t *testing.T, opts runServerOpts) (chan error, context.CancelFunc) {
		ctx, cancelFunc := context.WithCancel(context.Background())
		t.Cleanup(cancelFunc)
		inv, cfg := clitest.New(t,
			"server",
			"--postgres-url", dbConnURL,
			"--http-address", "127.0.0.1:0",
			"--access-url", "http://example.com",
			"--telemetry="+strconv.FormatBool(!opts.telemetryDisabled),
			"--telemetry-url", telemetryServerURL.String(),
			"--cache-dir", cacheDir,
			"--log-filter", ".*",
		)
		inv.Logger = inv.Logger.Named(opts.name)

		errChan := make(chan error, 1)
		stdout := expecter.NewAttachedToInvocation(t, inv)
		go func() {
			errChan <- inv.WithContext(ctx).Run()
			// close the pty here so that we can start tearing down resources. This test creates multiple servers with
			// associated ptys. There is a `t.Cleanup()` that does this, but it waits until the whole test is complete.
			stdout.Close("invocation complete")
		}()

		if opts.waitForSnapshot {
			stdout.ExpectMatch(testutil.Context(t, testutil.WaitLong), "submitted snapshot")
		}
		if opts.waitForTelemetryDisabledCheck {
			stdout.ExpectMatch(testutil.Context(t, testutil.WaitLong), "finished telemetry status check")
		}

		// Telemetry can initialize before the server is healthy.
		// Wait for HTTP serving so context cancellation does not interrupt startup.
		client := codersdk.New(waitAccessURL(t, cfg))
		healthCtx := testutil.Context(t, testutil.WaitLong)
		testutil.Eventually(healthCtx, t, func(ctx context.Context) bool {
			resp, err := client.Request(ctx, http.MethodGet, "/healthz", nil)
			if err != nil {
				return false
			}
			defer resp.Body.Close()
			return resp.StatusCode == http.StatusOK
		}, testutil.IntervalFast, "server did not become healthy")
		return errChan, cancelFunc
	}
	waitForShutdown := func(t *testing.T, errChan chan error) error {
		t.Helper()
		select {
		case err := <-errChan:
			return err
		case <-time.After(testutil.WaitMedium):
			t.Fatalf("timed out waiting for server to shutdown")
		}
		return nil
	}

	errChan, cancelFunc := runServer(t, runServerOpts{
		telemetryDisabled: true, waitForTelemetryDisabledCheck: true, name: "0disabled",
	})
	cancelFunc()
	require.NoError(t, waitForShutdown(t, errChan))

	// Since telemetry was disabled, we expect no deployments or snapshots.
	require.Empty(t, deployment)
	require.Empty(t, snapshot)

	errChan, cancelFunc = runServer(t, runServerOpts{waitForSnapshot: true, name: "1enabled"})
	cancelFunc()
	require.NoError(t, waitForShutdown(t, errChan))
	// we expect to see a deployment and a snapshot twice:
	// 1. the first pair is sent when the server starts
	// 2. the second pair is sent when the server shuts down
	for i := 0; i < 2; i++ {
		select {
		case <-snapshot:
		case <-time.After(testutil.WaitShort / 2):
			t.Fatalf("timed out waiting for snapshot")
		}
		select {
		case <-deployment:
		case <-time.After(testutil.WaitShort / 2):
			t.Fatalf("timed out waiting for deployment")
		}
	}

	errChan, cancelFunc = runServer(t, runServerOpts{
		telemetryDisabled: true, waitForTelemetryDisabledCheck: true, name: "2disabled",
	})
	cancelFunc()
	require.NoError(t, waitForShutdown(t, errChan))

	// Since telemetry is disabled, we expect no deployment. We expect a snapshot
	// with the telemetry disabled item.
	require.Empty(t, deployment)
	select {
	case ss := <-snapshot:
		require.Len(t, ss.TelemetryItems, 1)
		require.Equal(t, string(telemetry.TelemetryItemKeyTelemetryEnabled), ss.TelemetryItems[0].Key)
		require.Equal(t, "false", ss.TelemetryItems[0].Value)
	case <-time.After(testutil.WaitShort / 2):
		t.Fatalf("timed out waiting for snapshot")
	}

	errChan, cancelFunc = runServer(t, runServerOpts{
		telemetryDisabled: true, waitForTelemetryDisabledCheck: true, name: "3disabled",
	})
	cancelFunc()
	require.NoError(t, waitForShutdown(t, errChan))
	// Since telemetry is disabled and we've already sent a snapshot, we expect no
	// new deployments or snapshots.
	require.Empty(t, deployment)
	require.Empty(t, snapshot)
}

func mockTelemetryServer(t *testing.T) (*url.URL, chan *telemetry.Deployment, chan *telemetry.Snapshot) {
	t.Helper()
	deployment := make(chan *telemetry.Deployment, 64)
	snapshot := make(chan *telemetry.Snapshot, 64)
	r := chi.NewRouter()
	r.Post("/deployment", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, buildinfo.Version(), r.Header.Get(telemetry.VersionHeader))
		dd := &telemetry.Deployment{}
		err := json.NewDecoder(r.Body).Decode(dd)
		require.NoError(t, err)
		deployment <- dd
		// Ensure the header is sent only after deployment is sent
		w.WriteHeader(http.StatusAccepted)
	})
	r.Post("/snapshot", func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, buildinfo.Version(), r.Header.Get(telemetry.VersionHeader))
		ss := &telemetry.Snapshot{}
		err := json.NewDecoder(r.Body).Decode(ss)
		require.NoError(t, err)
		snapshot <- ss
		// Ensure the header is sent only after snapshot is sent
		w.WriteHeader(http.StatusAccepted)
	})
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	serverURL, err := url.Parse(server.URL)
	require.NoError(t, err)

	return serverURL, deployment, snapshot
}

// startIgnoringPostgresQueryCancel starts the Invocation, but excludes PostgreSQL query canceled and context
// cancellation errors. This prevents flakes in tests that only assert things that happen before PostgreSQL is fully
// initialized in the server.
func startIgnoringPostgresQueryCancel(t *testing.T, inv *serpent.Invocation) {
	t.Helper()
	clitest.StartWithAssert(t, inv, func(t *testing.T, err error) {
		if database.IsQueryCanceledError(err) {
			return
		}
		// specifically when making our initial connection to PostgreSQL, we ping the database.
		// Database driver.Conn instances can return driver.ErrBadConn on ping to remove the connection from the pool.
		// lib/pq does this no matter what the error is, including context.Canceled.
		// c.f. https://pkg.go.dev/database/sql/driver#Pinger
		if xerrors.Is(err, driver.ErrBadConn) {
			return
		}
		assert.NoError(t, err)
	})
}
