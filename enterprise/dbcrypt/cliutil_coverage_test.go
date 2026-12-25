package dbcrypt_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/enterprise/dbcrypt"
	"github.com/coder/coder/v2/testutil"
)

type dbcryptFK struct {
	table  string
	column string
}

// queryDBCryptFKs discovers every column that references
// dbcrypt_keys(active_key_digest) in the live schema. A foreign key added by
// a future migration shows up here automatically, so a new table cannot be
// overlooked by the checks below.
func queryDBCryptFKs(t *testing.T, sqlDB *sql.DB) []dbcryptFK {
	t.Helper()

	const query = `
SELECT kcu.table_name, kcu.column_name
FROM information_schema.table_constraints tc
JOIN information_schema.key_column_usage kcu
  ON tc.constraint_catalog = kcu.constraint_catalog
 AND tc.constraint_schema = kcu.constraint_schema
 AND tc.constraint_name = kcu.constraint_name
JOIN information_schema.constraint_column_usage ccu
  ON tc.constraint_catalog = ccu.constraint_catalog
 AND tc.constraint_schema = ccu.constraint_schema
 AND tc.constraint_name = ccu.constraint_name
WHERE tc.constraint_type = 'FOREIGN KEY'
  AND tc.table_schema = 'public'
  AND ccu.table_name = 'dbcrypt_keys'
  AND ccu.column_name = 'active_key_digest'
ORDER BY kcu.table_name, kcu.column_name`

	rows, err := sqlDB.QueryContext(context.Background(), query)
	require.NoError(t, err)
	defer rows.Close()

	var fks []dbcryptFK
	for rows.Next() {
		var fk dbcryptFK
		require.NoError(t, rows.Scan(&fk.table, &fk.column))
		fks = append(fks, fk)
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, fks, "schema must contain foreign keys to dbcrypt_keys")
	return fks
}

// coverageState holds the parents shared by the per-table seeds. All rows are
// written through cryptDBA so their encrypted columns genuinely reference
// cipherA.
type coverageState struct {
	ctx         context.Context
	t           *testing.T
	rawDB       database.Store
	sqlDB       *sql.DB
	cryptDBA    database.Store
	cipherA     dbcrypt.Cipher
	user        database.User
	orgID       uuid.UUID
	provider    database.AIProvider
	config      database.MCPServerConfig
	workspaceID uuid.UUID
	buildID     uuid.UUID
}

func newCoverageState(ctx context.Context, t *testing.T, rawDB database.Store, sqlDB *sql.DB, cryptDBA database.Store, cipherA dbcrypt.Cipher) *coverageState {
	t.Helper()

	s := &coverageState{
		ctx:      ctx,
		t:        t,
		rawDB:    rawDB,
		sqlDB:    sqlDB,
		cryptDBA: cryptDBA,
		cipherA:  cipherA,
	}
	s.user = dbgen.User(t, rawDB, database.User{})
	defaultOrg, err := rawDB.GetDefaultOrganization(ctx)
	require.NoError(t, err)
	s.orgID = defaultOrg.ID

	s.provider = dbgen.AIProvider(t, cryptDBA, database.AIProvider{
		Settings: sql.NullString{String: "provider-settings", Valid: true},
	})
	s.config = dbgen.MCPServerConfig(t, cryptDBA, database.MCPServerConfig{
		OrganizationID:     s.orgID,
		DisplayName:        "Coverage MCP Server",
		AuthType:           "api_key",
		OAuth2ClientID:     "client-id",
		OAuth2ClientSecret: "oauth2-client-secret",
		APIKeyValue:        "api-key-value",
		CustomHeaders:      `{"X-Coverage":"value"}`,
		SigningSecret:      "signing-secret",
	})
	ws := seedWorkspaceBuild(t, rawDB)
	s.workspaceID = ws.Workspace.ID
	s.buildID = ws.Build.ID
	return s
}

// seedAllReferencingTables inserts one row in every table that references
// dbcrypt_keys. The registry is the one piece that must be extended when a
// new table appears; a missing entry fails the test with the exact
// table.column that needs handling in cliutil.go.
func seedAllReferencingTables(s *coverageState, fks []dbcryptFK) {
	s.t.Helper()

	seeders := map[string]func(*coverageState){
		"ai_providers": func(*coverageState) {
			// Seeded in newCoverageState because AI provider keys depend on it.
		},
		"ai_provider_keys": func(s *coverageState) {
			dbgen.AIProviderKey(s.t, s.cryptDBA, database.AIProviderKey{
				ProviderID: s.provider.ID,
				APIKey:     "provider-api-key",
			})
		},
		"chat_automation_webhook_secrets": func(s *coverageState) {
			// A webhook secret row needs its automation and subscription
			// parents; the secret itself is written through cryptDBA so its
			// key ID references cipherA.
			chatProvider := dbgen.ChatProvider(s.t, s.rawDB, database.ChatProvider{
				Provider:    "openai",
				DisplayName: "Coverage OpenAI",
			})
			model := dbgen.ChatModelConfig(s.t, s.rawDB, database.ChatModelConfig{
				OrganizationID: s.orgID,
				AIProviderID:   uuid.NullUUID{UUID: chatProvider.ID, Valid: true},
			})
			chat := dbgen.Chat(s.t, s.rawDB, database.Chat{
				OrganizationID:    s.orgID,
				OwnerID:           s.user.ID,
				LastModelConfigID: model.ID,
			})
			automation, err := s.rawDB.InsertChatAutomation(s.ctx, database.InsertChatAutomationParams{
				ID:             uuid.NullUUID{UUID: chat.ID, Valid: true},
				OrganizationID: s.orgID,
				Name:           "coverage-webhook",
				Kind:           database.ChatAutomationKindMcpEvent,
				Enabled:        true,
				Prompt:         "Review the coverage event.",
				TargetMode:     database.ChatAutomationTargetModeExistingChat,
				TargetChatID:   uuid.NullUUID{UUID: chat.ID, Valid: true},
				OwnerID:        s.user.ID,
			})
			require.NoError(s.t, err)
			_, err = s.rawDB.InsertChatAutomationMCPSubscription(s.ctx, database.InsertChatAutomationMCPSubscriptionParams{
				AutomationID:      automation.ID,
				MCPServerConfigID: s.config.ID,
				EventName:         "coverage.event",
				Arguments:         json.RawMessage(`{}`),
				Delivery:          database.ChatAutomationEventDeliveryWebhook,
				State:             database.ChatAutomationSubscriptionStateActive,
				RenewAt:           sql.NullTime{Time: time.Now(), Valid: true},
			})
			require.NoError(s.t, err)
			require.NoError(s.t, s.cryptDBA.InsertChatAutomationWebhookSecret(s.ctx, database.InsertChatAutomationWebhookSecretParams{
				AutomationID: automation.ID,
				Secret:       "webhook-secret",
			}))
		},
		"chat_mcp_servers": func(s *coverageState) {
			dbgen.ChatMCPServer(s.t, s.cryptDBA, database.ChatMCPServer{
				Headers: `{"Authorization":"token"}`,
			})
		},
		"crypto_keys": func(s *coverageState) {
			dbgen.CryptoKey(s.t, s.cryptDBA, database.CryptoKey{
				Feature: database.CryptoKeyFeatureWorkspaceAppsAPIKey,
				Secret:  sql.NullString{String: "crypto-key-secret", Valid: true},
			})
		},
		"external_auth_links": func(s *coverageState) {
			dbgen.ExternalAuthLink(s.t, s.cryptDBA, database.ExternalAuthLink{
				UserID:            s.user.ID,
				ProviderID:        "coverage-provider",
				OAuthAccessToken:  "external-access-token",
				OAuthRefreshToken: "external-refresh-token",
				OAuthExtra: pqtype.NullRawMessage{
					RawMessage: []byte(`{"key":"value"}`),
					Valid:      true,
				},
			})
		},
		"gitsshkeys": func(s *coverageState) {
			dbgen.GitSSHKey(s.t, s.cryptDBA, database.GitSSHKey{
				UserID:     s.user.ID,
				PrivateKey: "private-key",
				PublicKey:  "public-key",
			})
		},
		"mcp_server_configs": func(*coverageState) {
			// Seeded in newCoverageState because user tokens depend on it.
		},
		"mcp_server_user_tokens": func(s *coverageState) {
			_, err := s.cryptDBA.UpsertMCPServerUserToken(s.ctx, database.UpsertMCPServerUserTokenParams{
				MCPServerConfigID: s.config.ID,
				UserID:            s.user.ID,
				AccessToken:       "mcp-access-token",
				RefreshToken:      "mcp-refresh-token",
				TokenType:         "Bearer",
			})
			require.NoError(s.t, err)
		},
		"user_ai_provider_keys": func(s *coverageState) {
			upsertUserAIProviderKey(s.ctx, s.t, s.cryptDBA, s.user.ID, s.provider.ID, "user-ai-provider-key")
		},
		"user_links": func(s *coverageState) {
			dbgen.UserLink(s.t, s.cryptDBA, database.UserLink{
				UserID:            s.user.ID,
				LoginType:         s.user.LoginType,
				OAuthAccessToken:  "user-access-token",
				OAuthRefreshToken: "user-refresh-token",
			})
		},
		"user_secrets": func(s *coverageState) {
			dbgen.UserSecret(s.t, s.cryptDBA, database.UserSecret{
				UserID:   s.user.ID,
				Name:     "coverage-secret",
				Value:    "user-secret-value",
				EnvName:  "COVERAGE_SECRET",
				FilePath: "~/coverage-secret",
			})
		},
		"workspace_secrets": func(s *coverageState) {
			dbgen.WorkspaceSecret(s.t, s.cryptDBA, database.WorkspaceSecret{
				WorkspaceID:      s.workspaceID,
				WorkspaceBuildID: s.buildID,
				Name:             "coverage-workspace-secret",
				Value:            sql.NullString{String: "workspace-secret-value", Valid: true},
			})
		},
	}

	seeded := make(map[string]bool)
	for _, fk := range fks {
		seed, ok := seeders[fk.table]
		if !ok {
			s.t.Fatalf("no seed registered for %s.%s: add it to seedAllReferencingTables and handle it in cliutil.go", fk.table, fk.column)
		}
		if seeded[fk.table] {
			continue
		}
		seed(s)
		seeded[fk.table] = true
	}

	// Every discovered FK must actually be exercised by a seeded row. This
	// catches a seed that forgot one of a table's encrypted columns.
	for _, fk := range fks {
		var count int
		require.NoError(s.t, s.sqlDB.QueryRowContext(s.ctx,
			fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s IS NOT NULL", fk.table, fk.column),
		).Scan(&count))
		require.Positive(s.t, count, "seed for %s.%s did not set its key ID", fk.table, fk.column)
	}
}

func requireNoDBCryptFKRefs(ctx context.Context, t *testing.T, sqlDB *sql.DB, fks []dbcryptFK) {
	t.Helper()
	for _, fk := range fks {
		var count int
		require.NoError(t, sqlDB.QueryRowContext(ctx,
			fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s IS NOT NULL", fk.table, fk.column),
		).Scan(&count))
		require.Zero(t, count, "%s.%s still references a dbcrypt key", fk.table, fk.column)
	}
}

// TestDBCryptFKCoverage verifies that Rotate, Decrypt and Delete clear every
// column with a foreign key to dbcrypt_keys(active_key_digest) before they
// revoke keys. The set of columns comes from the live schema, so adding a new
// encrypted column without updating cliutil.go breaks these tests.
func TestDBCryptFKCoverage(t *testing.T) {
	t.Parallel()

	t.Run("Decrypt", func(t *testing.T) {
		ctx := testutil.Context(t, testutil.WaitLong)
		rawDB, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		ciphersA, err := dbcrypt.NewCiphers([]byte(testutil.MustRandString(t, 32)))
		require.NoError(t, err)
		cipherA := ciphersA[0]
		cryptDBA, err := dbcrypt.New(ctx, rawDB, cipherA)
		require.NoError(t, err)

		fks := queryDBCryptFKs(t, sqlDB)
		state := newCoverageState(ctx, t, rawDB, sqlDB, cryptDBA, cipherA)
		seedAllReferencingTables(state, fks)

		require.NoError(t, dbcrypt.Decrypt(ctx, testutil.Logger(t), sqlDB, []dbcrypt.Cipher{cipherA}),
			"decrypt must revoke cipherA with every referencing table populated")
		requireNoDBCryptFKRefs(ctx, t, sqlDB, fks)
	})

	t.Run("Rotate", func(t *testing.T) {
		ctx := testutil.Context(t, testutil.WaitLong)
		rawDB, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		ciphersA, err := dbcrypt.NewCiphers([]byte(testutil.MustRandString(t, 32)))
		require.NoError(t, err)
		ciphersB, err := dbcrypt.NewCiphers([]byte(testutil.MustRandString(t, 32)))
		require.NoError(t, err)
		cipherA, cipherB := ciphersA[0], ciphersB[0]
		cryptDBA, err := dbcrypt.New(ctx, rawDB, cipherA)
		require.NoError(t, err)

		fks := queryDBCryptFKs(t, sqlDB)
		state := newCoverageState(ctx, t, rawDB, sqlDB, cryptDBA, cipherA)
		seedAllReferencingTables(state, fks)

		require.NoError(t, dbcrypt.Rotate(ctx, testutil.Logger(t), sqlDB, []dbcrypt.Cipher{cipherB, cipherA}),
			"rotate must revoke cipherA with every referencing table populated")
		for _, fk := range fks {
			var old int
			require.NoError(t, sqlDB.QueryRowContext(ctx,
				fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = $1", fk.table, fk.column), cipherA.HexDigest(),
			).Scan(&old))
			require.Zero(t, old, "%s.%s still references the revoked key", fk.table, fk.column)

			var current int
			require.NoError(t, sqlDB.QueryRowContext(ctx,
				fmt.Sprintf("SELECT COUNT(*) FROM %s WHERE %s = $1", fk.table, fk.column), cipherB.HexDigest(),
			).Scan(&current))
			require.Positive(t, current, "%s.%s was not re-encrypted under the new key", fk.table, fk.column)
		}
	})

	t.Run("Delete", func(t *testing.T) {
		ctx := testutil.Context(t, testutil.WaitLong)
		rawDB, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		ciphersA, err := dbcrypt.NewCiphers([]byte(testutil.MustRandString(t, 32)))
		require.NoError(t, err)
		cipherA := ciphersA[0]
		cryptDBA, err := dbcrypt.New(ctx, rawDB, cipherA)
		require.NoError(t, err)

		fks := queryDBCryptFKs(t, sqlDB)
		state := newCoverageState(ctx, t, rawDB, sqlDB, cryptDBA, cipherA)
		seedAllReferencingTables(state, fks)

		require.NoError(t, dbcrypt.Delete(ctx, testutil.Logger(t), sqlDB),
			"delete must revoke all keys with every referencing table populated")
		requireNoDBCryptFKRefs(ctx, t, sqlDB, fks)
	})
}
