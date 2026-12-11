package workspaceapps_test

import (
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/jwtutils"
	"github.com/coder/coder/v2/coderd/workspaceapps"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func Test_TokenMatchesRequest(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		req   workspaceapps.Request
		token workspaceapps.SignedToken
		want  bool
	}{
		{
			name: "OK",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodPath,
				BasePath:          "/app",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
				AgentNameOrID:     "baz",
				AppSlugOrPort:     "qux",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodPath,
					BasePath:          "/app",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "bar",
					AgentNameOrID:     "baz",
					AppSlugOrPort:     "qux",
				},
			},
			want: true,
		},
		{
			name: "NormalizePath",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodPath,
				BasePath:          "/app",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
				AgentNameOrID:     "baz",
				AppSlugOrPort:     "qux",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod: workspaceapps.AccessMethodPath,
					// With trailing slash
					BasePath:          "/app/",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "bar",
					AgentNameOrID:     "baz",
					AppSlugOrPort:     "qux",
				},
			},
			want: true,
		},
		{
			name: "DifferentAccessMethod",
			req: workspaceapps.Request{
				AccessMethod: workspaceapps.AccessMethodPath,
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod: workspaceapps.AccessMethodSubdomain,
				},
			},
			want: false,
		},
		{
			name: "DifferentBasePath",
			req: workspaceapps.Request{
				AccessMethod: workspaceapps.AccessMethodPath,
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod: workspaceapps.AccessMethodPath,
					BasePath:     "/app",
				},
			},
			want: false,
		},
		{
			name: "DifferentUsernameOrID",
			req: workspaceapps.Request{
				AccessMethod: workspaceapps.AccessMethodPath,
				BasePath:     "/app",
				UsernameOrID: "foo",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod: workspaceapps.AccessMethodPath,
					BasePath:     "/app",
					UsernameOrID: "bar",
				},
			},
			want: false,
		},
		{
			name: "DifferentWorkspaceNameOrID",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodPath,
				BasePath:          "/app",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodPath,
					BasePath:          "/app",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "baz",
				},
			},
			want: false,
		},
		{
			name: "DifferentAgentNameOrID",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodPath,
				BasePath:          "/app",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
				AgentNameOrID:     "baz",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodPath,
					BasePath:          "/app",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "bar",
					AgentNameOrID:     "qux",
				},
			},
			want: false,
		},
		{
			name: "DifferentAppSlugOrPort",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodPath,
				BasePath:          "/app",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
				AgentNameOrID:     "baz",
				AppSlugOrPort:     "qux",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodPath,
					BasePath:          "/app",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "bar",
					AgentNameOrID:     "baz",
					AppSlugOrPort:     "quux",
				},
			},
			want: false,
		},
		{
			name: "SamePrefix",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodSubdomain,
				Prefix:            "dean-was--here---",
				BasePath:          "/",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
				AgentNameOrID:     "baz",
				AppSlugOrPort:     "qux",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodSubdomain,
					Prefix:            "dean--was--here---",
					BasePath:          "/",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "bar",
					AgentNameOrID:     "baz",
					AppSlugOrPort:     "quux",
				},
			},
			want: false,
		},
		{
			name: "DifferentPrefix",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodSubdomain,
				Prefix:            "yolo--",
				BasePath:          "/",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
				AgentNameOrID:     "baz",
				AppSlugOrPort:     "qux",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodSubdomain,
					Prefix:            "swag--",
					BasePath:          "/",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "bar",
					AgentNameOrID:     "baz",
					AppSlugOrPort:     "quux",
				},
			},
			want: false,
		},
		{
			name: "PortPortocolHTTP",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodSubdomain,
				Prefix:            "yolo--",
				BasePath:          "/",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
				AgentNameOrID:     "baz",
				AppSlugOrPort:     "8080",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodSubdomain,
					Prefix:            "yolo--",
					BasePath:          "/",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "bar",
					AgentNameOrID:     "baz",
					AppSlugOrPort:     "8080",
				},
			},
			want: true,
		},
		{
			name: "PortPortocolHTTPS",
			req: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodSubdomain,
				Prefix:            "yolo--",
				BasePath:          "/",
				UsernameOrID:      "foo",
				WorkspaceNameOrID: "bar",
				AgentNameOrID:     "baz",
				AppSlugOrPort:     "8080s",
			},
			token: workspaceapps.SignedToken{
				Request: workspaceapps.Request{
					AccessMethod:      workspaceapps.AccessMethodSubdomain,
					Prefix:            "yolo--",
					BasePath:          "/",
					UsernameOrID:      "foo",
					WorkspaceNameOrID: "bar",
					AgentNameOrID:     "baz",
					AppSlugOrPort:     "8080s",
				},
			},
			want: true,
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			require.Equal(t, c.want, c.token.MatchesRequest(c.req))
		})
	}
}

func Test_FromRequest(t *testing.T) {
	t.Parallel()

	t.Run("MultipleTokens", func(t *testing.T) {
		t.Parallel()
		r := httptest.NewRequest("GET", "/", nil)

		// Add an invalid token
		r.AddCookie(&http.Cookie{
			Name:  codersdk.SignedAppTokenCookie,
			Value: "invalid",
		})

		ctx := testutil.Context(t, testutil.WaitShort)
		signer := newSigner(t)

		token := workspaceapps.SignedToken{
			RegisteredClaims: jwtutils.RegisteredClaims{
				Expiry: jwt.NewNumericDate(time.Now().Add(time.Hour)),
			},
			Request: workspaceapps.Request{
				AccessMethod:      workspaceapps.AccessMethodSubdomain,
				BasePath:          "/",
				UsernameOrID:      "user",
				WorkspaceAndAgent: "workspace/agent",
				WorkspaceNameOrID: "workspace",
				AgentNameOrID:     "agent",
				AppSlugOrPort:     "app",
			},
			UserID:      uuid.New(),
			WorkspaceID: uuid.New(),
			AgentID:     uuid.New(),
			AppURL:      "/",
		}

		// Add an expired cookie
		expired := token
		expired.Expiry = jwt.NewNumericDate(time.Now().Add(time.Hour * -1))
		expiredStr, err := jwtutils.Sign(ctx, signer, expired)
		require.NoError(t, err)
		r.AddCookie(&http.Cookie{
			Name:  codersdk.SignedAppTokenCookie,
			Value: expiredStr,
		})

		validStr, err := jwtutils.Sign(ctx, signer, token)
		require.NoError(t, err)

		r.AddCookie(&http.Cookie{
			Name:  codersdk.SignedAppTokenCookie,
			Value: validStr,
		})

		signed, ok := workspaceapps.FromRequest(r, signer)
		require.True(t, ok, "expected a token to be found")
		// Confirm it is the correct token.
		require.Equal(t, signed.UserID, token.UserID)
	})
}

func TestPreviewSessionToken(t *testing.T) {
	t.Parallel()

	encrypter := jwtutils.StaticKey{ID: "test", Key: generateSecret(t, 32)}
	now := time.Now()
	valid := workspaceapps.PreviewSessionToken{
		APIKey:      "key-secret",
		WorkspaceID: uuid.New(),
		AgentName:   "dev",
		PreviewSlug: "preview--8080",
	}
	valid.Fill(now, now.Add(time.Hour))

	t.Run("RoundTrip", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		encrypted, err := jwtutils.Encrypt(ctx, encrypter, valid)
		require.NoError(t, err)
		require.NotContains(t, encrypted, valid.APIKey)
		var got workspaceapps.PreviewSessionToken
		require.NoError(t, jwtutils.Decrypt(ctx, encrypter, encrypted, &got))
		require.Equal(t, valid.APIKey, got.APIKey)
		require.Equal(t, valid.WorkspaceID, got.WorkspaceID)
		require.Equal(t, valid.AgentName, got.AgentName)
		require.Equal(t, valid.PreviewSlug, got.PreviewSlug)
	})

	t.Run("RejectedCases", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name    string
			mutate  func(*workspaceapps.PreviewSessionToken)
			wantErr string
		}{
			{name: "MissingAPIKey", mutate: func(p *workspaceapps.PreviewSessionToken) { p.APIKey = "" }, wantErr: "api_key"},
			{name: "MissingWorkspaceID", mutate: func(p *workspaceapps.PreviewSessionToken) { p.WorkspaceID = uuid.Nil }, wantErr: "workspace_id"},
			{name: "MissingAgentName", mutate: func(p *workspaceapps.PreviewSessionToken) { p.AgentName = "" }, wantErr: "agent_name"},
			{name: "MissingPreviewSlug", mutate: func(p *workspaceapps.PreviewSessionToken) { p.PreviewSlug = "" }, wantErr: "preview_slug"},
			{name: "MissingExpiry", mutate: func(p *workspaceapps.PreviewSessionToken) { p.Expiry = nil }, wantErr: "expiry"},
			{name: "MissingNotBefore", mutate: func(p *workspaceapps.PreviewSessionToken) { p.NotBefore = nil }, wantErr: "not before"},
			{name: "Expired", mutate: func(p *workspaceapps.PreviewSessionToken) { p.Expiry = jwt.NewNumericDate(now.Add(-time.Hour)) }},
			{name: "WrongIssuer", mutate: func(p *workspaceapps.PreviewSessionToken) { p.Issuer = "other" }},
			{name: "WrongAudience", mutate: func(p *workspaceapps.PreviewSessionToken) { p.Audience = jwt.Audience{"coder_preview"} }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitShort)
				tok := valid
				tc.mutate(&tok)
				encrypted, err := jwtutils.Encrypt(ctx, encrypter, tok)
				require.NoError(t, err)
				var got workspaceapps.PreviewSessionToken
				err = jwtutils.Decrypt(ctx, encrypter, encrypted, &got)
				require.Error(t, err)
				if tc.wantErr != "" {
					require.ErrorContains(t, err, tc.wantErr)
				}
			})
		}
	})

	t.Run("NoCrossTokenConfusion", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		// All three JWE payloads share AppEncryptionKeyCache and must stay
		// separated by audience even when their JSON fields overlap.
		previewWithHost := struct {
			workspaceapps.PreviewSessionToken
			Host string `json:"host"`
		}{
			PreviewSessionToken: valid,
			Host:                "preview--8080--dev--ws--alice.apps.example.com",
		}
		encryptedPreview, err := jwtutils.Encrypt(ctx, encrypter, previewWithHost)
		require.NoError(t, err)

		var signInGot workspaceapps.PreviewSignInPayload
		require.Error(t, jwtutils.Decrypt(ctx, encrypter, encryptedPreview, &signInGot))

		var appKeyGot workspaceapps.EncryptedAPIKeyPayload
		require.Error(t, jwtutils.Decrypt(ctx, encrypter, encryptedPreview, &appKeyGot))

		// Other JWE payloads sharing the same key with all required
		// PreviewSessionToken fields present must still be rejected by audience.
		signInPayload := struct {
			workspaceapps.PreviewSignInPayload
			WorkspaceID uuid.UUID `json:"workspace_id"`
			AgentName   string    `json:"agent_name"`
			PreviewSlug string    `json:"preview_slug"`
		}{
			PreviewSignInPayload: workspaceapps.PreviewSignInPayload{
				Host:         "preview--8080--dev--ws--alice.apps.example.com",
				SessionToken: valid.APIKey,
			},
			WorkspaceID: valid.WorkspaceID,
			AgentName:   valid.AgentName,
			PreviewSlug: valid.PreviewSlug,
		}
		signInPayload.Fill(now)
		encryptedSignIn, err := jwtutils.Encrypt(ctx, encrypter, signInPayload)
		require.NoError(t, err)
		var sessionGot workspaceapps.PreviewSessionToken
		require.Error(t, jwtutils.Decrypt(ctx, encrypter, encryptedSignIn, &sessionGot))

		appKeyPayload := struct {
			workspaceapps.EncryptedAPIKeyPayload
			WorkspaceID uuid.UUID `json:"workspace_id"`
			AgentName   string    `json:"agent_name"`
			PreviewSlug string    `json:"preview_slug"`
		}{
			EncryptedAPIKeyPayload: workspaceapps.EncryptedAPIKeyPayload{
				APIKey: valid.APIKey,
			},
			WorkspaceID: valid.WorkspaceID,
			AgentName:   valid.AgentName,
			PreviewSlug: valid.PreviewSlug,
		}
		appKeyPayload.Fill(now)
		encryptedAppKey, err := jwtutils.Encrypt(ctx, encrypter, appKeyPayload)
		require.NoError(t, err)
		require.Error(t, jwtutils.Decrypt(ctx, encrypter, encryptedAppKey, &sessionGot))
	})
}

func newSigner(t *testing.T) jwtutils.StaticKey {
	t.Helper()

	return jwtutils.StaticKey{
		ID:  "test",
		Key: generateSecret(t, 64),
	}
}

func generateSecret(t *testing.T, size int) []byte {
	t.Helper()

	secret := make([]byte, size)
	_, err := rand.Read(secret)
	require.NoError(t, err)
	return secret
}
