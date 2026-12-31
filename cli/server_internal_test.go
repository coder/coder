package cli

import (
	"bytes"
	"context"
	"crypto"
	"crypto/tls"
	"database/sql"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/google/uuid"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	"github.com/coder/coder/v2/cli/config"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/oidctest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/serpent"
)

func TestStartBuiltinPostgresReopen(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	// This test bypasses the server command's cleanup of idle connections
	// from the embedded-postgres download.
	t.Cleanup(http.DefaultClient.CloseIdleConnections)
	cfg := config.Root(t.TempDir())
	ctx := testutil.Context(t, testutil.WaitSuperLong*3)
	withPostgres := func(fn func(*sql.DB)) {
		t.Helper()
		pgURL, stop, err := startBuiltinPostgres(ctx, cfg, testutil.Logger(t), "")
		require.NoError(t, err)
		defer func() { assert.NoError(t, stop()) }()

		db, err := sql.Open("postgres", pgURL)
		require.NoError(t, err)
		defer func() { assert.NoError(t, db.Close()) }()
		fn(db)
	}

	withPostgres(func(db *sql.DB) {
		_, err := db.ExecContext(ctx, `CREATE TABLE sentinel AS SELECT 'preserved'::text AS value`)
		require.NoError(t, err)
	})
	// Another parallel test process can take the persisted port after the
	// first server stops, and reopening an existing data dir does not retry.
	// Drop the port so the reopen picks a free one just before starting; the
	// data dir does not depend on it.
	require.NoError(t, cfg.PostgresPort().Delete())
	withPostgres(func(db *sql.DB) {
		var value string
		err := db.QueryRowContext(ctx, `SELECT value FROM sentinel`).Scan(&value)
		require.NoError(t, err)
		require.Equal(t, "preserved", value)
	})
}

func TestStartBuiltinPostgresRejectsUnknownVersion(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		version string
		both    bool
		wantErr string
	}{
		{name: "Future19", version: "19\n", wantErr: "unsupported built-in PostgreSQL version"},
		{name: "MissingMarker", wantErr: "Do not create PG_VERSION manually"},
		{name: "Malformed13", version: "13 \n", wantErr: "unsupported built-in PostgreSQL version"},
		{name: "BothDirectories", version: "13\n", both: true, wantErr: "both built-in PostgreSQL data directories exist"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := config.Root(t.TempDir())
			dataDir := filepath.Join(cfg.PostgresPath(), "data")
			require.NoError(t, os.MkdirAll(dataDir, 0o700))
			if tc.version != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dataDir, "PG_VERSION"), []byte(tc.version), 0o600))
			}
			keepPath := filepath.Join(dataDir, "keep")
			require.NoError(t, os.WriteFile(keepPath, []byte("existing data"), 0o600))
			if tc.both {
				newDataDir := filepath.Join(cfg.PostgresPath(), "data-v2")
				require.NoError(t, os.Mkdir(newDataDir, 0o700))
				require.NoError(t, os.WriteFile(filepath.Join(newDataDir, "PG_VERSION"), []byte("18\n"), 0o600))
				require.NoError(t, os.WriteFile(filepath.Join(newDataDir, "keep"), []byte("new data"), 0o600))
			}
			require.NoError(t, cfg.PostgresPort().Write("59999"))

			_, stopPG, err := startBuiltinPostgres(t.Context(), cfg, testutil.Logger(t), "")
			if stopPG != nil {
				require.NoError(t, stopPG())
			}
			require.ErrorContains(t, err, tc.wantErr)
			contents, readErr := os.ReadFile(keepPath)
			require.NoError(t, readErr)
			require.Equal(t, "existing data", string(contents))
			if tc.both {
				contents, readErr = os.ReadFile(filepath.Join(cfg.PostgresPath(), "data-v2", "keep"))
				require.NoError(t, readErr)
				require.Equal(t, "new data", string(contents))
			}
			_, readErr = cfg.PostgresPassword().Read()
			require.ErrorIs(t, readErr, os.ErrNotExist)
		})
	}
}

func Test_configureServerTLS(t *testing.T) {
	t.Parallel()
	t.Run("DefaultNoInsecureCiphers", func(t *testing.T) {
		t.Parallel()
		logger := testutil.Logger(t)
		cfg, err := configureServerTLS(context.Background(), logger, "tls12", "none", nil, nil, "", nil, false)
		require.NoError(t, err)

		require.NotEmpty(t, cfg)

		insecureCiphers := tls.InsecureCipherSuites()
		for _, cipher := range cfg.CipherSuites {
			for _, insecure := range insecureCiphers {
				if cipher == insecure.ID {
					t.Logf("Insecure cipher found by default: %s", insecure.Name)
					t.Fail()
				}
			}
		}
	})
}

func Test_configureCipherSuites(t *testing.T) {
	t.Parallel()

	cipherNames := func(ciphers []*tls.CipherSuite) []string {
		var names []string
		for _, c := range ciphers {
			names = append(names, c.Name)
		}
		return names
	}

	cipherIDs := func(ciphers []*tls.CipherSuite) []uint16 {
		var ids []uint16
		for _, c := range ciphers {
			ids = append(ids, c.ID)
		}
		return ids
	}

	cipherByName := func(cipher string) *tls.CipherSuite {
		for _, c := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
			if cipher == c.Name {
				return c
			}
		}
		return nil
	}

	tests := []struct {
		name          string
		wantErr       string
		wantWarnings  []string
		inputCiphers  []string
		minTLS        uint16
		maxTLS        uint16
		allowInsecure bool
		expectCiphers []uint16
	}{
		{
			name:          "AllSecure",
			minTLS:        tls.VersionTLS10,
			maxTLS:        tls.VersionTLS13,
			inputCiphers:  cipherNames(tls.CipherSuites()),
			wantWarnings:  []string{},
			expectCiphers: cipherIDs(tls.CipherSuites()),
		},
		{
			name:          "AllowInsecure",
			minTLS:        tls.VersionTLS10,
			maxTLS:        tls.VersionTLS13,
			inputCiphers:  append(cipherNames(tls.CipherSuites()), tls.InsecureCipherSuites()[0].Name),
			allowInsecure: true,
			wantWarnings: []string{
				"insecure tls cipher specified",
			},
			expectCiphers: append(cipherIDs(tls.CipherSuites()), tls.InsecureCipherSuites()[0].ID),
		},
		{
			name:          "AllInsecure",
			minTLS:        tls.VersionTLS10,
			maxTLS:        tls.VersionTLS13,
			inputCiphers:  append(cipherNames(tls.CipherSuites()), cipherNames(tls.InsecureCipherSuites())...),
			allowInsecure: true,
			wantWarnings: []string{
				"insecure tls cipher specified",
			},
			expectCiphers: append(cipherIDs(tls.CipherSuites()), cipherIDs(tls.InsecureCipherSuites())...),
		},
		{
			// Providing ciphers that are not compatible with any tls version
			// enabled should generate a warning.
			name:   "ExcessiveCiphers",
			minTLS: tls.VersionTLS10,
			maxTLS: tls.VersionTLS11,
			inputCiphers: []string{
				"TLS_RSA_WITH_AES_128_CBC_SHA",
				// Only for TLS 1.3
				"TLS_AES_128_GCM_SHA256",
			},
			allowInsecure: true,
			wantWarnings: []string{
				"cipher not supported for tls versions",
			},
			expectCiphers: cipherIDs([]*tls.CipherSuite{
				cipherByName("TLS_RSA_WITH_AES_128_CBC_SHA"),
				cipherByName("TLS_AES_128_GCM_SHA256"),
			}),
		},
		// Errors
		{
			name:         "NotRealCiphers",
			minTLS:       tls.VersionTLS10,
			maxTLS:       tls.VersionTLS13,
			inputCiphers: []string{"RSA-Fake"},
			wantErr:      "unsupported tls ciphers",
		},
		{
			name:    "NoCiphers",
			minTLS:  tls.VersionTLS10,
			maxTLS:  tls.VersionTLS13,
			wantErr: "no tls ciphers supported",
		},
		{
			name:         "InsecureNotAllowed",
			minTLS:       tls.VersionTLS10,
			maxTLS:       tls.VersionTLS13,
			inputCiphers: append(cipherNames(tls.CipherSuites()), tls.InsecureCipherSuites()[0].Name),
			wantErr:      "insecure tls ciphers specified",
		},
		{
			name:         "TLS1.3",
			minTLS:       tls.VersionTLS13,
			maxTLS:       tls.VersionTLS13,
			inputCiphers: cipherNames(tls.CipherSuites()),
			wantErr:      "'--tls-ciphers' cannot be specified when using minimum tls version 1.3",
		},
		{
			name:   "TLSUnsupported",
			minTLS: tls.VersionTLS10,
			maxTLS: tls.VersionTLS13,
			// TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256 only supports tls 1.2
			inputCiphers: []string{"TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256"},
			wantErr:      "no tls ciphers supported for tls versions",
		},
		{
			name:    "Min>Max",
			minTLS:  tls.VersionTLS13,
			maxTLS:  tls.VersionTLS12,
			wantErr: "minimum tls version (TLS 1.3) cannot be greater than maximum tls version (TLS 1.2)",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			var out bytes.Buffer
			logger := slog.Make(sloghuman.Sink(&out))

			found, err := configureCipherSuites(ctx, logger, tt.inputCiphers, tt.allowInsecure, tt.minTLS, tt.maxTLS)
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
			} else {
				require.NoError(t, err, "no error")
				require.ElementsMatch(t, tt.expectCiphers, found, "expected ciphers")
				if len(tt.wantWarnings) > 0 {
					logger.Sync()
					for _, w := range tt.wantWarnings {
						assert.Contains(t, out.String(), w, "expected warning")
					}
				}
			}
		})
	}
}

func TestRedirectHTTPToHTTPSDeprecation(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		name     string
		environ  serpent.Environ
		flags    []string
		expected bool
	}{
		{
			name:     "AllUnset",
			environ:  serpent.Environ{},
			flags:    []string{},
			expected: false,
		},
		{
			name:     "CODER_TLS_REDIRECT_HTTP=true",
			environ:  serpent.Environ{{Name: "CODER_TLS_REDIRECT_HTTP", Value: "true"}},
			flags:    []string{},
			expected: true,
		},
		{
			name:     "CODER_TLS_REDIRECT_HTTP_TO_HTTPS=true",
			environ:  serpent.Environ{{Name: "CODER_TLS_REDIRECT_HTTP_TO_HTTPS", Value: "true"}},
			flags:    []string{},
			expected: true,
		},
		{
			name:     "CODER_TLS_REDIRECT_HTTP=false",
			environ:  serpent.Environ{{Name: "CODER_TLS_REDIRECT_HTTP", Value: "false"}},
			flags:    []string{},
			expected: false,
		},
		{
			name:     "CODER_TLS_REDIRECT_HTTP_TO_HTTPS=false",
			environ:  serpent.Environ{{Name: "CODER_TLS_REDIRECT_HTTP_TO_HTTPS", Value: "false"}},
			flags:    []string{},
			expected: false,
		},
		{
			name:     "--tls-redirect-http-to-https",
			environ:  serpent.Environ{},
			flags:    []string{"--tls-redirect-http-to-https"},
			expected: true,
		},
	}

	for _, tc := range testcases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			logger := testutil.Logger(t)
			flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
			_ = flags.Bool("tls-redirect-http-to-https", true, "")
			err := flags.Parse(tc.flags)
			require.NoError(t, err)
			inv := (&serpent.Invocation{Environ: tc.environ}).WithTestParsedFlags(t, flags)
			cfg := &codersdk.DeploymentValues{}
			opts := cfg.Options()
			err = opts.SetDefaults()
			require.NoError(t, err)
			redirectHTTPToHTTPSDeprecation(ctx, logger, inv, cfg)
			require.Equal(t, tc.expected, cfg.RedirectToAccessURL.Value())
		})
	}
}

func TestIsDERPPath(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		path     string
		expected bool
	}{
		//{
		//	path:     "/derp",
		//	expected: true,
		// },
		{
			path:     "/derp/",
			expected: true,
		},
		{
			path:     "/derp/latency-check",
			expected: true,
		},
		{
			path:     "/derp/latency-check/",
			expected: true,
		},
		{
			path:     "",
			expected: false,
		},
		{
			path:     "/",
			expected: false,
		},
		{
			path:     "/derptastic",
			expected: false,
		},
		{
			path:     "/api/v2/derp",
			expected: false,
		},
		{
			path:     "//",
			expected: false,
		},
	}
	for _, tc := range testcases {
		t.Run(tc.path, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.expected, isDERPPath(tc.path))
		})
	}
}

func TestIsReplicaRelayRequest(t *testing.T) {
	t.Parallel()

	t.Run("WithHeader", func(t *testing.T) {
		t.Parallel()
		r, _ := http.NewRequestWithContext(context.Background(), "GET", "/api/v2/chats/abc/stream", nil)
		r.Header.Set("X-Coder-Relay-Source-Replica", "some-uuid")
		require.True(t, isReplicaRelayRequest(r))
	})

	t.Run("WithoutHeader", func(t *testing.T) {
		t.Parallel()
		r, _ := http.NewRequestWithContext(context.Background(), "GET", "/api/v2/chats/abc/stream", nil)
		require.False(t, isReplicaRelayRequest(r))
	})

	t.Run("EmptyHeader", func(t *testing.T) {
		t.Parallel()
		r, _ := http.NewRequestWithContext(context.Background(), "GET", "/api/v2/chats/abc/stream", nil)
		r.Header.Set("X-Coder-Relay-Source-Replica", "")
		require.False(t, isReplicaRelayRequest(r))
	})
}

func TestEscapePostgresURLUserInfo(t *testing.T) {
	t.Parallel()

	testcases := []struct {
		input  string
		output string
		err    error
	}{
		{
			input:  "postgres://coder:coder@localhost:5432/coder",
			output: "postgres://coder:coder@localhost:5432/coder",
			err:    nil,
		},
		{
			input:  "postgres://coder:co{der@localhost:5432/coder",
			output: "postgres://coder:co%7Bder@localhost:5432/coder",
			err:    nil,
		},
		{
			input:  "postgres://coder:co:der@localhost:5432/coder",
			output: "postgres://coder:co:der@localhost:5432/coder",
			err:    nil,
		},
		{
			input:  "postgres://coder:co der@localhost:5432/coder",
			output: "postgres://coder:co%20der@localhost:5432/coder",
			err:    nil,
		},
		{
			input:  "postgres://local host:5432/coder",
			output: "",
			err:    xerrors.New("parse postgres url: parse \"postgres://local host:5432/coder\": invalid character \" \" in host name"),
		},
		{
			input:  "postgres://coder:co?der@localhost:5432/coder",
			output: "postgres://coder:co%3Fder@localhost:5432/coder",
			err:    nil,
		},
		{
			input:  "postgres://coder:co#der@localhost:5432/coder",
			output: "postgres://coder:co%23der@localhost:5432/coder",
			err:    nil,
		},
	}
	for _, tc := range testcases {
		t.Run(tc.input, func(t *testing.T) {
			t.Parallel()
			o, err := escapePostgresURLUserInfo(tc.input)
			assert.Equal(t, tc.output, o)
			if tc.err != nil {
				require.Error(t, err)
				require.EqualValues(t, tc.err.Error(), err.Error())
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestCreateOIDCConfigPublicClient(t *testing.T) {
	t.Parallel()

	// oidcValues configures the fake IdP the way a deployment would. The fake
	// IdP's discovery document does not list code_challenge_methods_supported,
	// as with providers that support PKCE without advertising it.
	oidcValues := func(t *testing.T, fake *oidctest.FakeIDP) *codersdk.DeploymentValues {
		t.Helper()
		clientID, _ := fake.AppCredentials()
		vals := &codersdk.DeploymentValues{}
		require.NoError(t, vals.AccessURL.Set("http://127.0.0.1"))
		require.NoError(t, vals.OIDC.IssuerURL.Set(fake.IssuerURL().String()))
		vals.OIDC.ClientID = serpent.String(clientID)
		vals.OIDC.Scopes = []string{"openid", "profile", "email"}
		vals.OIDC.EmailField = "email"
		vals.OIDC.UsernameField = "preferred_username"
		vals.OIDC.AllowSignups = true
		// Send the IdP back to whichever port the test server listens on.
		vals.OIDC.RedirectAllowedHosts = []string{"127.0.0.1"}
		return vals
	}

	t.Run("SignsInWithPKCEAndNoSecret", func(t *testing.T) {
		t.Parallel()
		var fake *oidctest.FakeIDP
		fake = oidctest.NewFakeIDP(t,
			oidctest.WithServing(),
			// Refuses an authorize request without a code challenge, and a
			// code without its verifier.
			oidctest.WithPKCE(),
			oidctest.WithCustomClientAuth(func(t testing.TB, req *http.Request) (url.Values, error) {
				// Auto-detection would recover from a rejected Basic header,
				// but a public client has nothing to send in one.
				if _, _, ok := req.BasicAuth(); ok {
					t.Error("public client sent a Basic authorization header")
					return nil, xerrors.New("unexpected Basic authorization header")
				}
				if err := req.ParseForm(); err != nil {
					return nil, err
				}
				clientID, _ := fake.AppCredentials()
				if req.PostForm.Get("client_id") != clientID {
					return nil, xerrors.New("client_id missing from the request body")
				}
				if req.PostForm.Has("client_secret") {
					return nil, xerrors.New("public client sent a client_secret")
				}
				return req.PostForm, nil
			}),
		)
		vals := oidcValues(t, fake)
		vals.OIDC.PublicClient = true

		cfg, err := createOIDCConfig(context.Background(), testutil.Logger(t), vals)
		require.NoError(t, err)
		// The fake IdP's JWKS labels its key "RSA" rather than "RS256", so
		// verify ID tokens against its key directly, as its other users do.
		cfg.Verifier = oidc.NewVerifier(fake.WellknownConfig().Issuer, &oidc.StaticKeySet{
			PublicKeys: []crypto.PublicKey{fake.PublicKey()},
		}, &oidc.Config{ClientID: vals.OIDC.ClientID.String()})
		owner := coderdtest.New(t, &coderdtest.Options{OIDCConfig: cfg})

		//nolint:bodyclose
		user, _ := fake.Login(t, owner, map[string]any{
			"email":              "alice@coder.com",
			"email_verified":     true,
			"preferred_username": "alice",
			"sub":                uuid.NewString(),
		})
		me, err := user.User(testutil.Context(t, testutil.WaitShort), codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, codersdk.LoginTypeOIDC, me.LoginType)
	})

	t.Run("OffKeepsPKCEDetection", func(t *testing.T) {
		t.Parallel()
		fake := oidctest.NewFakeIDP(t, oidctest.WithServing())
		vals := oidcValues(t, fake)
		_, secret := fake.AppCredentials()
		vals.OIDC.ClientSecret = serpent.String(secret)

		cfg, err := createOIDCConfig(context.Background(), testutil.Logger(t), vals)
		require.NoError(t, err)
		require.Empty(t, cfg.PKCESupported())
	})

	t.Run("RejectsCredentials", func(t *testing.T) {
		t.Parallel()
		fake := oidctest.NewFakeIDP(t, oidctest.WithServing())
		for _, set := range []func(*codersdk.DeploymentValues){
			func(v *codersdk.DeploymentValues) { v.OIDC.ClientSecret = "secret" },
			func(v *codersdk.DeploymentValues) { v.OIDC.ClientKeyFile = "client.key" },
		} {
			vals := oidcValues(t, fake)
			vals.OIDC.PublicClient = true
			set(vals)
			_, err := createOIDCConfig(context.Background(), testutil.Logger(t), vals)
			require.ErrorContains(t, err, "oidc-public-client")
		}
	})
}
