package dbcrypt

import (
	"context"
	"database/sql"
	"encoding/base64"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
)

// Rotate rotates the database encryption keys by re-encrypting all user tokens
// with the first cipher and revoking all other ciphers.
func Rotate(ctx context.Context, log slog.Logger, sqlDB *sql.DB, ciphers []Cipher) error {
	db := database.New(sqlDB)
	cryptDB, err := New(ctx, db, ciphers...)
	if err != nil {
		return xerrors.Errorf("create cryptdb: %w", err)
	}

	userIDs, err := db.AllUserIDs(ctx, false)
	if err != nil {
		return xerrors.Errorf("get users: %w", err)
	}
	log.Info(ctx, "encrypting user tokens", slog.F("user_count", len(userIDs)))
	for idx, uid := range userIDs {
		err := cryptDB.InTx(func(cryptTx database.Store) error {
			userLinks, err := cryptTx.GetUserLinksByUserID(ctx, uid)
			if err != nil {
				return xerrors.Errorf("get user links for user: %w", err)
			}
			for _, userLink := range userLinks {
				if userLink.OAuthAccessTokenKeyID.String == ciphers[0].HexDigest() && userLink.OAuthRefreshTokenKeyID.String == ciphers[0].HexDigest() {
					log.Debug(ctx, "skipping user link", slog.F("user_id", uid), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
					continue
				}
				if _, err := cryptTx.UpdateUserLink(ctx, database.UpdateUserLinkParams{
					OAuthAccessToken:       userLink.OAuthAccessToken,
					OAuthAccessTokenKeyID:  sql.NullString{}, // dbcrypt will update as required
					OAuthRefreshToken:      userLink.OAuthRefreshToken,
					OAuthRefreshTokenKeyID: sql.NullString{}, // dbcrypt will update as required
					OAuthExpiry:            userLink.OAuthExpiry,
					UserID:                 uid,
					LoginType:              userLink.LoginType,
					Claims:                 userLink.Claims,
				}); err != nil {
					return xerrors.Errorf("update user link user_id=%s linked_id=%s: %w", userLink.UserID, userLink.LinkedID, err)
				}
			}

			externalAuthLinks, err := cryptTx.GetExternalAuthLinksByUserID(ctx, uid)
			if err != nil {
				return xerrors.Errorf("get git auth links for user: %w", err)
			}
			for _, externalAuthLink := range externalAuthLinks {
				extraCurrent := !extraHasContent(externalAuthLink.OAuthExtra) || externalAuthLink.OAuthExtraKeyID.String == ciphers[0].HexDigest()
				if externalAuthLink.OAuthAccessTokenKeyID.String == ciphers[0].HexDigest() && externalAuthLink.OAuthRefreshTokenKeyID.String == ciphers[0].HexDigest() && extraCurrent {
					log.Debug(ctx, "skipping external auth link", slog.F("user_id", uid), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
					continue
				}
				if _, err := cryptTx.UpdateExternalAuthLink(ctx, database.UpdateExternalAuthLinkParams{
					ProviderID:                externalAuthLink.ProviderID,
					UserID:                    uid,
					UpdatedAt:                 externalAuthLink.UpdatedAt,
					OAuthAccessToken:          externalAuthLink.OAuthAccessToken,
					OAuthAccessTokenKeyID:     sql.NullString{}, // dbcrypt will update as required
					OAuthRefreshToken:         externalAuthLink.OAuthRefreshToken,
					OAuthRefreshTokenKeyID:    sql.NullString{}, // dbcrypt will update as required
					OAuthExpiry:               externalAuthLink.OAuthExpiry,
					OAuthExtra:                externalAuthLink.OAuthExtra,
					OAuthExtraKeyID:           sql.NullString{}, // dbcrypt will update as required
					OauthRefreshFailureReason: "",
					RefreshLeaseExpiresAt:     sql.NullTime{},
				}); err != nil {
					return xerrors.Errorf("update external auth link user_id=%s provider_id=%s: %w", externalAuthLink.UserID, externalAuthLink.ProviderID, err)
				}
			}

			userSecrets, err := cryptTx.ListUserSecretsWithValues(ctx, uid)
			if err != nil {
				return xerrors.Errorf("get user secrets for user %s: %w", uid, err)
			}
			for _, secret := range userSecrets {
				if secret.ValueKeyID.Valid && secret.ValueKeyID.String == ciphers[0].HexDigest() {
					log.Debug(ctx, "skipping user secret", slog.F("user_id", uid), slog.F("secret_name", secret.Name), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
					continue
				}
				if _, err := cryptTx.UpdateUserSecretByUserIDAndName(ctx, database.UpdateUserSecretByUserIDAndNameParams{
					UserID:            uid,
					Name:              secret.Name,
					UpdateValue:       true,
					Value:             secret.Value,
					ValueKeyID:        sql.NullString{}, // dbcrypt will re-encrypt
					UpdateDescription: false,
					Description:       "",
					UpdateEnvName:     false,
					EnvName:           "",
					UpdateFilePath:    false,
					FilePath:          "",
					UpdateEnabled:     false,
					Enabled:           false,
				}); err != nil {
					return xerrors.Errorf("rotate user secret user_id=%s name=%s: %w", uid, secret.Name, err)
				}
				log.Debug(ctx, "rotated user secret", slog.F("user_id", uid), slog.F("secret_name", secret.Name), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
			}

			sshKey, err := cryptTx.GetGitSSHKey(ctx, uid)
			if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
				return xerrors.Errorf("get gitsshkey for user %s: %w", uid, err)
			}
			if err == nil {
				switch {
				case sshKey.PrivateKey == "":
					// Post-Delete wipes the private_key and key_id; nothing to encrypt.
					log.Debug(ctx, "skipping empty gitsshkey", slog.F("user_id", uid), slog.F("current", idx+1))
				case sshKey.PrivateKeyKeyID.Valid && sshKey.PrivateKeyKeyID.String == ciphers[0].HexDigest():
					log.Debug(ctx, "skipping gitsshkey", slog.F("user_id", uid), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
				default:
					if _, err := cryptTx.UpdateGitSSHKey(ctx, database.UpdateGitSSHKeyParams{
						UserID:          uid,
						UpdatedAt:       sshKey.UpdatedAt,
						PrivateKey:      sshKey.PrivateKey,
						PrivateKeyKeyID: sql.NullString{}, // dbcrypt will re-encrypt
						PublicKey:       sshKey.PublicKey,
					}); err != nil {
						return xerrors.Errorf("rotate gitsshkey user_id=%s: %w", uid, err)
					}
					log.Debug(ctx, "rotated gitsshkey", slog.F("user_id", uid), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
				}
			}

			chatMCPServers, err := cryptTx.GetChatMCPServersByChatOwnerID(ctx, uid)
			if err != nil {
				return xerrors.Errorf("get chat MCP servers for user %s: %w", uid, err)
			}
			for _, server := range chatMCPServers {
				trimmed := strings.TrimSpace(server.Headers)
				switch {
				case trimmed == "" || trimmed == "{}":
					log.Debug(ctx, "skipping empty chat MCP server headers", slog.F("user_id", uid), slog.F("chat_id", server.ChatID), slog.F("slug", server.Slug), slog.F("current", idx+1))
				case server.HeadersKeyID.Valid && server.HeadersKeyID.String == ciphers[0].HexDigest():
					log.Debug(ctx, "skipping chat MCP server headers", slog.F("user_id", uid), slog.F("chat_id", server.ChatID), slog.F("slug", server.Slug), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
				default:
					if err := cryptTx.UpdateEncryptedChatMCPServerHeaders(ctx, database.UpdateEncryptedChatMCPServerHeadersParams{
						ID:           server.ID,
						Headers:      server.Headers,
						HeadersKeyID: sql.NullString{}, // dbcrypt will re-encrypt
					}); err != nil {
						return xerrors.Errorf("rotate chat MCP server headers chat_id=%s slug=%s: %w", server.ChatID, server.Slug, err)
					}
					log.Debug(ctx, "rotated chat MCP server headers", slog.F("user_id", uid), slog.F("chat_id", server.ChatID), slog.F("slug", server.Slug), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
				}
			}

			return nil
		}, &database.TxOptions{
			Isolation: sql.LevelRepeatableRead,
		})
		if err != nil {
			return xerrors.Errorf("update user tokens and chat provider keys: %w", err)
		}
		log.Debug(ctx, "encrypted user tokens", slog.F("user_id", uid), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
	}

	aiProviders, err := cryptDB.GetAIProviders(ctx, database.GetAIProvidersParams{IncludeDeleted: true, IncludeDisabled: true})
	if err != nil {
		return xerrors.Errorf("get ai providers: %w", err)
	}
	log.Info(ctx, "encrypting ai provider settings", slog.F("provider_count", len(aiProviders)))
	for idx, ap := range aiProviders {
		if !ap.Settings.Valid || strings.TrimSpace(ap.Settings.String) == "" {
			continue
		}
		if ap.SettingsKeyID.Valid && ap.SettingsKeyID.String == ciphers[0].HexDigest() {
			log.Debug(ctx, "skipping ai provider", slog.F("ai_provider_id", ap.ID), slog.F("name", ap.Name), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
			continue
		}
		if _, err := cryptDB.UpdateEncryptedAIProviderSettings(ctx, database.UpdateEncryptedAIProviderSettingsParams{
			ID:            ap.ID,
			Settings:      ap.Settings,
			SettingsKeyID: sql.NullString{}, // dbcrypt will update as required
		}); err != nil {
			return xerrors.Errorf("update ai provider id=%s name=%s: %w", ap.ID, ap.Name, err)
		}
		log.Debug(ctx, "encrypted ai provider settings", slog.F("ai_provider_id", ap.ID), slog.F("name", ap.Name), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
	}

	aiProviderKeys, err := cryptDB.GetAIProviderKeys(ctx, true)
	if err != nil {
		return xerrors.Errorf("get ai provider keys: %w", err)
	}
	log.Info(ctx, "encrypting ai provider keys", slog.F("key_count", len(aiProviderKeys)))
	for idx, apk := range aiProviderKeys {
		if strings.TrimSpace(apk.APIKey) == "" {
			continue
		}
		if apk.ApiKeyKeyID.Valid && apk.ApiKeyKeyID.String == ciphers[0].HexDigest() {
			log.Debug(ctx, "skipping ai provider key", slog.F("ai_provider_key_id", apk.ID), slog.F("provider_id", apk.ProviderID), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
			continue
		}
		if _, err := cryptDB.UpdateEncryptedAIProviderKey(ctx, database.UpdateEncryptedAIProviderKeyParams{
			ID:          apk.ID,
			APIKey:      apk.APIKey,
			ApiKeyKeyID: sql.NullString{}, // dbcrypt will update as required
		}); err != nil {
			return xerrors.Errorf("update ai provider key id=%s provider_id=%s: %w", apk.ID, apk.ProviderID, err)
		}
		log.Debug(ctx, "encrypted ai provider key", slog.F("ai_provider_key_id", apk.ID), slog.F("provider_id", apk.ProviderID), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
	}

	userAIProviderKeys, err := cryptDB.GetUserAIProviderKeys(ctx)
	if err != nil {
		return xerrors.Errorf("get user ai provider keys: %w", err)
	}
	log.Info(ctx, "encrypting user ai provider keys", slog.F("key_count", len(userAIProviderKeys)))
	for idx, key := range userAIProviderKeys {
		if strings.TrimSpace(key.APIKey) == "" {
			continue
		}
		if key.ApiKeyKeyID.Valid && key.ApiKeyKeyID.String == ciphers[0].HexDigest() {
			log.Debug(ctx, "skipping user ai provider key", slog.F("user_ai_provider_key_id", key.ID), slog.F("ai_provider_id", key.AIProviderID), slog.F("user_id", key.UserID), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
			continue
		}
		if _, err := cryptDB.UpdateEncryptedUserAIProviderKey(ctx, database.UpdateEncryptedUserAIProviderKeyParams{
			ID:          key.ID,
			APIKey:      key.APIKey,
			ApiKeyKeyID: sql.NullString{}, // dbcrypt will update as required
		}); err != nil {
			return xerrors.Errorf("update user ai provider key id=%s ai_provider_id=%s user_id=%s: %w", key.ID, key.AIProviderID, key.UserID, err)
		}
		log.Debug(ctx, "encrypted user ai provider key", slog.F("user_ai_provider_key_id", key.ID), slog.F("ai_provider_id", key.AIProviderID), slog.F("user_id", key.UserID), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
	}

	webhookSecrets, err := cryptDB.GetChatAutomationWebhookSecrets(ctx)
	if err != nil {
		return xerrors.Errorf("get chat automation webhook secrets: %w", err)
	}
	log.Info(ctx, "encrypting chat automation webhook secrets", slog.F("secret_count", len(webhookSecrets)))
	for _, secret := range webhookSecrets {
		if secret.SecretKeyID.Valid && secret.SecretKeyID.String == ciphers[0].HexDigest() {
			continue
		}
		if err := cryptDB.UpdateEncryptedChatAutomationWebhookSecret(ctx, database.UpdateEncryptedChatAutomationWebhookSecretParams{
			AutomationID: secret.AutomationID,
			Secret:       secret.Secret,
			SecretKeyID:  sql.NullString{}, // dbcrypt will update as required
		}); err != nil {
			return xerrors.Errorf("update chat automation webhook secret automation_id=%s: %w", secret.AutomationID, err)
		}
	}

	log.Info(ctx, "encrypting workspace secrets")
	err = forEachWorkspaceSecret(ctx, cryptDB, func(secret database.WorkspaceSecret) error {
		if secret.ValueKeyID.Valid && secret.ValueKeyID.String == ciphers[0].HexDigest() {
			log.Debug(ctx, "skipping workspace secret", slog.F("workspace_id", secret.WorkspaceID), slog.F("secret_name", secret.Name), slog.F("cipher", ciphers[0].HexDigest()))
			return nil
		}
		if _, err := cryptDB.UpdateEncryptedWorkspaceSecretValue(ctx, database.UpdateEncryptedWorkspaceSecretValueParams{
			ID:         secret.ID,
			Value:      secret.Value,
			ValueKeyID: sql.NullString{}, // dbcrypt will re-encrypt
		}); err != nil {
			if xerrors.Is(err, sql.ErrNoRows) {
				// A build cleared the row after it was listed; there is no
				// value left to rotate.
				log.Debug(ctx, "skipping cleared workspace secret", slog.F("workspace_id", secret.WorkspaceID), slog.F("secret_name", secret.Name))
				return nil
			}
			return xerrors.Errorf("rotate workspace secret workspace_id=%s name=%s: %w", secret.WorkspaceID, secret.Name, err)
		}
		log.Debug(ctx, "rotated workspace secret", slog.F("workspace_id", secret.WorkspaceID), slog.F("secret_name", secret.Name), slog.F("cipher", ciphers[0].HexDigest()))
		return nil
	})
	if err != nil {
		return err
	}

	// Tables without a dbcrypt-wrapped Store method still hold encrypted
	// values with a foreign key to dbcrypt_keys. Re-encrypt them under the
	// new key so the old key can be revoked below.
	if err := rewriteExtraEncryptedFields(ctx, sqlDB, log, ciphers, ciphers[0]); err != nil {
		return err
	}

	// Revoke old keys
	for _, c := range ciphers[1:] {
		if err := db.RevokeDBCryptKey(ctx, c.HexDigest()); err != nil {
			return xerrors.Errorf("revoke key: %w", err)
		}
		log.Info(ctx, "revoked unused key", slog.F("digest", c.HexDigest()))
	}

	return nil
}

// Decrypt decrypts all user tokens and revokes all ciphers.
func Decrypt(ctx context.Context, log slog.Logger, sqlDB *sql.DB, ciphers []Cipher) error {
	db := database.New(sqlDB)
	cdb, err := New(ctx, db, ciphers...)
	if err != nil {
		return xerrors.Errorf("create cryptdb: %w", err)
	}

	// HACK: instead of adding logic to configure the primary cipher, we just
	// set it to the empty string so that it will not encrypt anything.
	cryptDB, ok := cdb.(*dbCrypt)
	if !ok {
		return xerrors.Errorf("developer error: dbcrypt.New did not return *dbCrypt")
	}
	cryptDB.primaryCipherDigest = ""

	userIDs, err := db.AllUserIDs(ctx, false)
	if err != nil {
		return xerrors.Errorf("get users: %w", err)
	}
	log.Info(ctx, "decrypting user tokens", slog.F("user_count", len(userIDs)))
	for idx, uid := range userIDs {
		err := cryptDB.InTx(func(tx database.Store) error {
			userLinks, err := tx.GetUserLinksByUserID(ctx, uid)
			if err != nil {
				return xerrors.Errorf("get user links for user: %w", err)
			}
			for _, userLink := range userLinks {
				if !userLink.OAuthAccessTokenKeyID.Valid && !userLink.OAuthRefreshTokenKeyID.Valid {
					log.Debug(ctx, "skipping user link", slog.F("user_id", uid), slog.F("current", idx+1))
					continue
				}
				if _, err := tx.UpdateUserLink(ctx, database.UpdateUserLinkParams{
					OAuthAccessToken:       userLink.OAuthAccessToken,
					OAuthAccessTokenKeyID:  sql.NullString{}, // we explicitly want to clear the key id
					OAuthRefreshToken:      userLink.OAuthRefreshToken,
					OAuthRefreshTokenKeyID: sql.NullString{}, // we explicitly want to clear the key id
					OAuthExpiry:            userLink.OAuthExpiry,
					UserID:                 uid,
					LoginType:              userLink.LoginType,
					Claims:                 userLink.Claims,
				}); err != nil {
					return xerrors.Errorf("update user link user_id=%s linked_id=%s: %w", userLink.UserID, userLink.LinkedID, err)
				}
			}

			externalAuthLinks, err := tx.GetExternalAuthLinksByUserID(ctx, uid)
			if err != nil {
				return xerrors.Errorf("get git auth links for user: %w", err)
			}
			for _, externalAuthLink := range externalAuthLinks {
				if !externalAuthLink.OAuthAccessTokenKeyID.Valid && !externalAuthLink.OAuthRefreshTokenKeyID.Valid && !externalAuthLink.OAuthExtraKeyID.Valid {
					log.Debug(ctx, "skipping external auth link", slog.F("user_id", uid), slog.F("current", idx+1))
					continue
				}
				if _, err := tx.UpdateExternalAuthLink(ctx, database.UpdateExternalAuthLinkParams{
					ProviderID:                externalAuthLink.ProviderID,
					UserID:                    uid,
					UpdatedAt:                 externalAuthLink.UpdatedAt,
					OAuthAccessToken:          externalAuthLink.OAuthAccessToken,
					OAuthAccessTokenKeyID:     sql.NullString{}, // we explicitly want to clear the key id
					OAuthRefreshToken:         externalAuthLink.OAuthRefreshToken,
					OAuthRefreshTokenKeyID:    sql.NullString{}, // we explicitly want to clear the key id
					OAuthExpiry:               externalAuthLink.OAuthExpiry,
					OAuthExtra:                externalAuthLink.OAuthExtra,
					OAuthExtraKeyID:           sql.NullString{}, // we explicitly want to clear the key id
					OauthRefreshFailureReason: "",
					RefreshLeaseExpiresAt:     sql.NullTime{},
				}); err != nil {
					return xerrors.Errorf("update external auth link user_id=%s provider_id=%s: %w", externalAuthLink.UserID, externalAuthLink.ProviderID, err)
				}
			}

			userSecrets, err := tx.ListUserSecretsWithValues(ctx, uid)
			if err != nil {
				return xerrors.Errorf("get user secrets for user %s: %w", uid, err)
			}
			for _, secret := range userSecrets {
				if !secret.ValueKeyID.Valid {
					log.Debug(ctx, "skipping user secret", slog.F("user_id", uid), slog.F("secret_name", secret.Name), slog.F("current", idx+1))
					continue
				}
				if _, err := tx.UpdateUserSecretByUserIDAndName(ctx, database.UpdateUserSecretByUserIDAndNameParams{
					UserID:            uid,
					Name:              secret.Name,
					UpdateValue:       true,
					Value:             secret.Value,
					ValueKeyID:        sql.NullString{}, // clear the key ID
					UpdateDescription: false,
					Description:       "",
					UpdateEnvName:     false,
					EnvName:           "",
					UpdateFilePath:    false,
					FilePath:          "",
					UpdateEnabled:     false,
					Enabled:           false,
				}); err != nil {
					return xerrors.Errorf("decrypt user secret user_id=%s name=%s: %w", uid, secret.Name, err)
				}
				log.Debug(ctx, "decrypted user secret", slog.F("user_id", uid), slog.F("secret_name", secret.Name), slog.F("current", idx+1))
			}

			sshKey, err := tx.GetGitSSHKey(ctx, uid)
			if err != nil && !xerrors.Is(err, sql.ErrNoRows) {
				return xerrors.Errorf("get gitsshkey for user %s: %w", uid, err)
			}
			if err == nil && sshKey.PrivateKeyKeyID.Valid {
				if _, err := tx.UpdateGitSSHKey(ctx, database.UpdateGitSSHKeyParams{
					UserID:          uid,
					UpdatedAt:       sshKey.UpdatedAt,
					PrivateKey:      sshKey.PrivateKey,
					PrivateKeyKeyID: sql.NullString{}, // clear the key ID
					PublicKey:       sshKey.PublicKey,
				}); err != nil {
					return xerrors.Errorf("decrypt gitsshkey user_id=%s: %w", uid, err)
				}
				log.Debug(ctx, "decrypted gitsshkey", slog.F("user_id", uid), slog.F("current", idx+1))
			}

			chatMCPServers, err := tx.GetChatMCPServersByChatOwnerID(ctx, uid)
			if err != nil {
				return xerrors.Errorf("get chat MCP servers for user %s: %w", uid, err)
			}
			for _, server := range chatMCPServers {
				if !server.HeadersKeyID.Valid {
					log.Debug(ctx, "skipping chat MCP server headers", slog.F("user_id", uid), slog.F("chat_id", server.ChatID), slog.F("slug", server.Slug), slog.F("current", idx+1))
					continue
				}
				if err := tx.UpdateEncryptedChatMCPServerHeaders(ctx, database.UpdateEncryptedChatMCPServerHeadersParams{
					ID:           server.ID,
					Headers:      server.Headers,
					HeadersKeyID: sql.NullString{}, // clear the key ID
				}); err != nil {
					return xerrors.Errorf("decrypt chat MCP server headers chat_id=%s slug=%s: %w", server.ChatID, server.Slug, err)
				}
				log.Debug(ctx, "decrypted chat MCP server headers", slog.F("user_id", uid), slog.F("chat_id", server.ChatID), slog.F("slug", server.Slug), slog.F("current", idx+1))
			}

			return nil
		}, &database.TxOptions{
			Isolation: sql.LevelRepeatableRead,
		})
		if err != nil {
			return xerrors.Errorf("update user tokens and chat provider keys: %w", err)
		}
		log.Debug(ctx, "decrypted user tokens", slog.F("user_id", uid), slog.F("current", idx+1), slog.F("cipher", ciphers[0].HexDigest()))
	}

	aiProviders, err := cryptDB.GetAIProviders(ctx, database.GetAIProvidersParams{IncludeDeleted: true, IncludeDisabled: true})
	if err != nil {
		return xerrors.Errorf("get ai providers: %w", err)
	}
	log.Info(ctx, "decrypting ai provider settings", slog.F("provider_count", len(aiProviders)))
	for idx, ap := range aiProviders {
		if !ap.SettingsKeyID.Valid {
			log.Debug(ctx, "skipping ai provider", slog.F("ai_provider_id", ap.ID), slog.F("name", ap.Name), slog.F("current", idx+1))
			continue
		}
		if _, err := cryptDB.UpdateEncryptedAIProviderSettings(ctx, database.UpdateEncryptedAIProviderSettingsParams{
			ID:            ap.ID,
			Settings:      ap.Settings,
			SettingsKeyID: sql.NullString{}, // explicitly clear the key id
		}); err != nil {
			return xerrors.Errorf("decrypt ai provider id=%s name=%s: %w", ap.ID, ap.Name, err)
		}
		log.Debug(ctx, "decrypted ai provider", slog.F("ai_provider_id", ap.ID), slog.F("name", ap.Name), slog.F("current", idx+1))
	}

	aiProviderKeys, err := cryptDB.GetAIProviderKeys(ctx, true)
	if err != nil {
		return xerrors.Errorf("get ai provider keys: %w", err)
	}
	log.Info(ctx, "decrypting ai provider keys", slog.F("key_count", len(aiProviderKeys)))
	for idx, apk := range aiProviderKeys {
		if !apk.ApiKeyKeyID.Valid {
			log.Debug(ctx, "skipping ai provider key", slog.F("ai_provider_key_id", apk.ID), slog.F("provider_id", apk.ProviderID), slog.F("current", idx+1))
			continue
		}
		if _, err := cryptDB.UpdateEncryptedAIProviderKey(ctx, database.UpdateEncryptedAIProviderKeyParams{
			ID:          apk.ID,
			APIKey:      apk.APIKey,
			ApiKeyKeyID: sql.NullString{}, // explicitly clear the key id
		}); err != nil {
			return xerrors.Errorf("decrypt ai provider key id=%s provider_id=%s: %w", apk.ID, apk.ProviderID, err)
		}
		log.Debug(ctx, "decrypted ai provider key", slog.F("ai_provider_key_id", apk.ID), slog.F("provider_id", apk.ProviderID), slog.F("current", idx+1))
	}

	userAIProviderKeys, err := cryptDB.GetUserAIProviderKeys(ctx)
	if err != nil {
		return xerrors.Errorf("get user ai provider keys: %w", err)
	}
	log.Info(ctx, "decrypting user ai provider keys", slog.F("key_count", len(userAIProviderKeys)))
	for idx, key := range userAIProviderKeys {
		if !key.ApiKeyKeyID.Valid {
			log.Debug(ctx, "skipping user ai provider key", slog.F("user_ai_provider_key_id", key.ID), slog.F("ai_provider_id", key.AIProviderID), slog.F("user_id", key.UserID), slog.F("current", idx+1))
			continue
		}
		if _, err := cryptDB.UpdateEncryptedUserAIProviderKey(ctx, database.UpdateEncryptedUserAIProviderKeyParams{
			ID:          key.ID,
			APIKey:      key.APIKey,
			ApiKeyKeyID: sql.NullString{}, // explicitly clear the key id
		}); err != nil {
			return xerrors.Errorf("decrypt user ai provider key id=%s ai_provider_id=%s user_id=%s: %w", key.ID, key.AIProviderID, key.UserID, err)
		}
		log.Debug(ctx, "decrypted user ai provider key", slog.F("user_ai_provider_key_id", key.ID), slog.F("ai_provider_id", key.AIProviderID), slog.F("user_id", key.UserID), slog.F("current", idx+1))
	}

	webhookSecrets, err := cryptDB.GetChatAutomationWebhookSecrets(ctx)
	if err != nil {
		return xerrors.Errorf("get chat automation webhook secrets: %w", err)
	}
	log.Info(ctx, "decrypting chat automation webhook secrets", slog.F("secret_count", len(webhookSecrets)))
	for _, secret := range webhookSecrets {
		if !secret.SecretKeyID.Valid {
			continue
		}
		if err := cryptDB.UpdateEncryptedChatAutomationWebhookSecret(ctx, database.UpdateEncryptedChatAutomationWebhookSecretParams{
			AutomationID: secret.AutomationID,
			Secret:       secret.Secret,
			SecretKeyID:  sql.NullString{}, // explicitly clear the key id
		}); err != nil {
			return xerrors.Errorf("decrypt chat automation webhook secret automation_id=%s: %w", secret.AutomationID, err)
		}
	}

	log.Info(ctx, "decrypting workspace secrets")
	err = forEachWorkspaceSecret(ctx, cryptDB, func(secret database.WorkspaceSecret) error {
		if !secret.ValueKeyID.Valid {
			log.Debug(ctx, "skipping workspace secret", slog.F("workspace_id", secret.WorkspaceID), slog.F("secret_name", secret.Name))
			return nil
		}
		if _, err := cryptDB.UpdateEncryptedWorkspaceSecretValue(ctx, database.UpdateEncryptedWorkspaceSecretValueParams{
			ID:         secret.ID,
			Value:      secret.Value,
			ValueKeyID: sql.NullString{}, // primaryCipherDigest is empty, so dbcrypt writes this value as plaintext.
		}); err != nil {
			if xerrors.Is(err, sql.ErrNoRows) {
				// A build cleared the row after it was listed; there is no
				// value left to decrypt.
				log.Debug(ctx, "skipping cleared workspace secret", slog.F("workspace_id", secret.WorkspaceID), slog.F("secret_name", secret.Name))
				return nil
			}
			return xerrors.Errorf("decrypt workspace secret workspace_id=%s name=%s: %w", secret.WorkspaceID, secret.Name, err)
		}
		log.Debug(ctx, "decrypted workspace secret", slog.F("workspace_id", secret.WorkspaceID), slog.F("secret_name", secret.Name))
		return nil
	})
	if err != nil {
		return err
	}

	// Write plaintext back for the tables that have no dbcrypt-wrapped Store
	// method, clearing their key IDs before the keys are revoked below.
	if err := rewriteExtraEncryptedFields(ctx, sqlDB, log, ciphers, nil); err != nil {
		return err
	}

	// Revoke _all_ keys
	for _, c := range ciphers {
		if err := db.RevokeDBCryptKey(ctx, c.HexDigest()); err != nil {
			return xerrors.Errorf("revoke key: %w", err)
		}
		log.Info(ctx, "revoked unused key", slog.F("digest", c.HexDigest()))
	}

	return nil
}

// workspaceSecretsPageSize bounds how many workspace secrets Rotate and
// Decrypt hold in memory at once.
const workspaceSecretsPageSize = 1000

// forEachWorkspaceSecret calls fn for every workspace secret that still holds
// a value, one page at a time.
func forEachWorkspaceSecret(ctx context.Context, store database.Store, fn func(database.WorkspaceSecret) error) error {
	afterID := uuid.Nil
	for {
		page, err := store.GetWorkspaceSecrets(ctx, database.GetWorkspaceSecretsParams{
			AfterID:    afterID,
			LimitCount: workspaceSecretsPageSize,
		})
		if err != nil {
			return xerrors.Errorf("get workspace secrets after id=%s: %w", afterID, err)
		}
		for _, secret := range page {
			if err := fn(secret); err != nil {
				return err
			}
		}
		if len(page) < workspaceSecretsPageSize {
			return nil
		}
		afterID = page[len(page)-1].ID
	}
}

// dbcryptPlaintext decodes and decrypts a value read straight from the
// database. A NULL digest marks a plaintext value, which is returned as-is.
func dbcryptPlaintext(value, keyID sql.NullString, byDigest map[string]Cipher) (string, error) {
	if !keyID.Valid || keyID.String == "" {
		return value.String, nil
	}
	cipher, ok := byDigest[keyID.String]
	if !ok {
		return "", &DecryptFailedError{
			Inner: xerrors.Errorf("no cipher with digest %q", keyID.String),
		}
	}
	data, err := base64.StdEncoding.DecodeString(value.String)
	if err != nil {
		return "", &DecryptFailedError{
			Inner: xerrors.Errorf("malformed encrypted field: %w", err),
		}
	}
	decrypted, err := cipher.Decrypt(data)
	if err != nil {
		return "", &DecryptFailedError{Inner: err}
	}
	return string(decrypted), nil
}

// dbcryptCiphertext encrypts a value with target using the same encoding as
// the dbcrypt-wrapped Store methods. Empty values are never encrypted, so
// they keep a NULL key ID.
func dbcryptCiphertext(plaintext string, target Cipher) (string, sql.NullString, error) {
	if strings.TrimSpace(plaintext) == "" {
		return plaintext, sql.NullString{}, nil
	}
	encrypted, err := target.Encrypt([]byte(plaintext))
	if err != nil {
		return "", sql.NullString{}, err
	}
	return base64.StdEncoding.EncodeToString(encrypted), sql.NullString{String: target.HexDigest(), Valid: true}, nil
}

// rewriteCryptoKeys rewrites crypto_keys.secret, which has a foreign key to
// dbcrypt_keys but no Store method that can replace its ciphertext.
func rewriteCryptoKeys(ctx context.Context, sqlDB *sql.DB, log slog.Logger, byDigest map[string]Cipher, target Cipher) error {
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT feature, sequence, secret, secret_key_id
		FROM crypto_keys
		WHERE secret IS NOT NULL`)
	if err != nil {
		return xerrors.Errorf("get crypto keys: %w", err)
	}
	type cryptoKeyRow struct {
		feature  string
		sequence int32
		secret   sql.NullString
		keyID    sql.NullString
	}
	var keys []cryptoKeyRow
	for rows.Next() {
		var k cryptoKeyRow
		if err := rows.Scan(&k.feature, &k.sequence, &k.secret, &k.keyID); err != nil {
			_ = rows.Close()
			return xerrors.Errorf("scan crypto key: %w", err)
		}
		keys = append(keys, k)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return xerrors.Errorf("iterate crypto keys: %w", err)
	}
	_ = rows.Close()

	for _, k := range keys {
		if target != nil && k.keyID.Valid && k.keyID.String == target.HexDigest() {
			continue
		}
		plaintext, err := dbcryptPlaintext(k.secret, k.keyID, byDigest)
		if err != nil {
			return xerrors.Errorf("decrypt crypto key %s/%d: %w", k.feature, k.sequence, err)
		}
		if target == nil {
			if _, err := sqlDB.ExecContext(ctx, `
				UPDATE crypto_keys SET secret = $1, secret_key_id = NULL
				WHERE feature = $2 AND sequence = $3`, plaintext, k.feature, k.sequence); err != nil {
				return xerrors.Errorf("decrypt crypto key %s/%d: %w", k.feature, k.sequence, err)
			}
		} else {
			encrypted, digest, err := dbcryptCiphertext(plaintext, target)
			if err != nil {
				return xerrors.Errorf("encrypt crypto key %s/%d: %w", k.feature, k.sequence, err)
			}
			if _, err := sqlDB.ExecContext(ctx, `
				UPDATE crypto_keys SET secret = $1, secret_key_id = $2
				WHERE feature = $3 AND sequence = $4`, encrypted, digest, k.feature, k.sequence); err != nil {
				return xerrors.Errorf("rotate crypto key %s/%d: %w", k.feature, k.sequence, err)
			}
		}
		log.Debug(ctx, "rewrote crypto key secret", slog.F("feature", k.feature), slog.F("sequence", k.sequence))
	}
	return nil
}

// rewriteMCPServerConfigs rewrites the four encrypted columns of
// mcp_server_configs. The table has no "list all configs" Store method, so
// the rows are read and written with SQL.
func rewriteMCPServerConfigs(ctx context.Context, sqlDB *sql.DB, log slog.Logger, byDigest map[string]Cipher, target Cipher) error {
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT id,
			oauth2_client_secret, oauth2_client_secret_key_id,
			api_key_value, api_key_value_key_id,
			custom_headers, custom_headers_key_id,
			signing_secret, signing_secret_key_id
		FROM mcp_server_configs
		WHERE oauth2_client_secret_key_id IS NOT NULL
			OR api_key_value_key_id IS NOT NULL
			OR custom_headers_key_id IS NOT NULL
			OR signing_secret_key_id IS NOT NULL`)
	if err != nil {
		return xerrors.Errorf("get MCP server configs: %w", err)
	}
	type configRow struct {
		id     uuid.UUID
		values [4]sql.NullString
		keyIDs [4]sql.NullString
	}
	var configs []configRow
	for rows.Next() {
		var c configRow
		if err := rows.Scan(&c.id,
			&c.values[0], &c.keyIDs[0],
			&c.values[1], &c.keyIDs[1],
			&c.values[2], &c.keyIDs[2],
			&c.values[3], &c.keyIDs[3]); err != nil {
			_ = rows.Close()
			return xerrors.Errorf("scan MCP server config: %w", err)
		}
		configs = append(configs, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return xerrors.Errorf("iterate MCP server configs: %w", err)
	}
	_ = rows.Close()

	for _, c := range configs {
		changed := false
		for i := range c.values {
			if !c.keyIDs[i].Valid || (target != nil && c.keyIDs[i].String == target.HexDigest()) {
				continue
			}
			plaintext, err := dbcryptPlaintext(c.values[i], c.keyIDs[i], byDigest)
			if err != nil {
				return xerrors.Errorf("decrypt MCP server config %s field %d: %w", c.id, i, err)
			}
			if target == nil {
				c.values[i] = sql.NullString{String: plaintext, Valid: true}
				c.keyIDs[i] = sql.NullString{}
			} else {
				encrypted, digest, err := dbcryptCiphertext(plaintext, target)
				if err != nil {
					return xerrors.Errorf("encrypt MCP server config %s field %d: %w", c.id, i, err)
				}
				c.values[i] = sql.NullString{String: encrypted, Valid: true}
				c.keyIDs[i] = digest
			}
			changed = true
		}
		if !changed {
			continue
		}
		if _, err := sqlDB.ExecContext(ctx, `
			UPDATE mcp_server_configs SET
				oauth2_client_secret = $1, oauth2_client_secret_key_id = $2,
				api_key_value = $3, api_key_value_key_id = $4,
				custom_headers = $5, custom_headers_key_id = $6,
				signing_secret = $7, signing_secret_key_id = $8
			WHERE id = $9`,
			c.values[0], c.keyIDs[0], c.values[1], c.keyIDs[1],
			c.values[2], c.keyIDs[2], c.values[3], c.keyIDs[3], c.id); err != nil {
			return xerrors.Errorf("rewrite MCP server config %s: %w", c.id, err)
		}
		log.Debug(ctx, "rewrote MCP server config", slog.F("id", c.id))
	}
	return nil
}

// rewriteMCPServerUserTokens rewrites the two encrypted token columns of
// mcp_server_user_tokens. Soft-deleted users are included here because the
// tokens are read directly rather than by user ID.
func rewriteMCPServerUserTokens(ctx context.Context, sqlDB *sql.DB, log slog.Logger, byDigest map[string]Cipher, target Cipher) error {
	rows, err := sqlDB.QueryContext(ctx, `
		SELECT id, access_token, access_token_key_id, refresh_token, refresh_token_key_id
		FROM mcp_server_user_tokens
		WHERE access_token_key_id IS NOT NULL OR refresh_token_key_id IS NOT NULL`)
	if err != nil {
		return xerrors.Errorf("get MCP server user tokens: %w", err)
	}
	type tokenRow struct {
		id     uuid.UUID
		values [2]string
		keyIDs [2]sql.NullString
	}
	var tokens []tokenRow
	for rows.Next() {
		var t tokenRow
		if err := rows.Scan(&t.id, &t.values[0], &t.keyIDs[0], &t.values[1], &t.keyIDs[1]); err != nil {
			_ = rows.Close()
			return xerrors.Errorf("scan MCP server user token: %w", err)
		}
		tokens = append(tokens, t)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return xerrors.Errorf("iterate MCP server user tokens: %w", err)
	}
	_ = rows.Close()

	for _, t := range tokens {
		changed := false
		for i := range t.values {
			if !t.keyIDs[i].Valid || (target != nil && t.keyIDs[i].String == target.HexDigest()) {
				continue
			}
			plaintext, err := dbcryptPlaintext(sql.NullString{String: t.values[i], Valid: true}, t.keyIDs[i], byDigest)
			if err != nil {
				return xerrors.Errorf("decrypt MCP server user token %s field %d: %w", t.id, i, err)
			}
			if target == nil {
				t.values[i] = plaintext
				t.keyIDs[i] = sql.NullString{}
			} else {
				encrypted, digest, err := dbcryptCiphertext(plaintext, target)
				if err != nil {
					return xerrors.Errorf("encrypt MCP server user token %s field %d: %w", t.id, i, err)
				}
				t.values[i] = encrypted
				t.keyIDs[i] = digest
			}
			changed = true
		}
		if !changed {
			continue
		}
		if _, err := sqlDB.ExecContext(ctx, `
			UPDATE mcp_server_user_tokens SET
				access_token = $1, access_token_key_id = $2,
				refresh_token = $3, refresh_token_key_id = $4
			WHERE id = $5`,
			t.values[0], t.keyIDs[0], t.values[1], t.keyIDs[1], t.id); err != nil {
			return xerrors.Errorf("rewrite MCP server user token %s: %w", t.id, err)
		}
		log.Debug(ctx, "rewrote MCP server user token", slog.F("id", t.id))
	}
	return nil
}

// rewriteExtraEncryptedFields handles every table with an FK to
// dbcrypt_keys(active_key_digest) that is not covered by the Store loops
// above. A nil target writes plaintext and clears the key IDs (Decrypt); a
// non-nil target re-encrypts under that cipher (Rotate).
//
// TestDBCryptFKCoverage discovers the foreign keys from the live schema and
// fails if a new one is added without being handled here.
func rewriteExtraEncryptedFields(ctx context.Context, sqlDB *sql.DB, log slog.Logger, ciphers []Cipher, target Cipher) error {
	byDigest := make(map[string]Cipher, len(ciphers))
	for _, c := range ciphers {
		byDigest[c.HexDigest()] = c
	}
	for _, fn := range []func(context.Context, *sql.DB, slog.Logger, map[string]Cipher, Cipher) error{
		rewriteCryptoKeys,
		rewriteMCPServerConfigs,
		rewriteMCPServerUserTokens,
	} {
		if err := fn(ctx, sqlDB, log, byDigest, target); err != nil {
			return err
		}
	}
	return nil
}

// nolint: gosec
const sqlDeleteEncryptedUserTokens = `
BEGIN;
DELETE FROM user_links
  WHERE oauth_access_token_key_id IS NOT NULL
	OR oauth_refresh_token_key_id IS NOT NULL;
DELETE FROM external_auth_links
	WHERE oauth_access_token_key_id IS NOT NULL
	OR oauth_refresh_token_key_id IS NOT NULL
	OR oauth_extra_key_id IS NOT NULL;
DELETE FROM user_ai_provider_keys
	WHERE api_key_key_id IS NOT NULL;
DELETE FROM user_secrets
	WHERE value_key_id IS NOT NULL;
-- Keep workspace_secrets rows as build history.
UPDATE workspace_secrets
	SET value = NULL, value_key_id = NULL, cleared_at = CURRENT_TIMESTAMP
	WHERE value_key_id IS NOT NULL;
DELETE FROM chat_mcp_servers
	WHERE headers_key_id IS NOT NULL;
-- gitsshkeys has no delete path in product code: rows are inserted on
-- user creation and only ever mutated by regenerate. dbcrypt's 'delete'
-- command is the one operation that needs to wipe encrypted content,
-- and it does so by clearing the value rather than deleting the row,
-- so users can regenerate via the UI.
UPDATE gitsshkeys
	SET private_key = '',
		private_key_key_id = NULL
	WHERE private_key_key_id IS NOT NULL;
UPDATE ai_providers
	SET settings = NULL,
		settings_key_id = NULL,
		supports_keyless_auth = FALSE
	WHERE settings_key_id IS NOT NULL;
DELETE FROM ai_provider_keys
	WHERE api_key_key_id IS NOT NULL;
-- A webhook subscription cannot verify deliveries without its secret, so it
-- ends; the agent can subscribe again.
UPDATE chat_automation_mcp_subscriptions
	SET state = 'terminated',
		last_error = 'dbcrypt delete removed the webhook secret',
		updated_at = CURRENT_TIMESTAMP
	WHERE automation_id IN (
		SELECT automation_id FROM chat_automation_webhook_secrets
		WHERE secret_key_id IS NOT NULL
	);
DELETE FROM chat_automation_webhook_secrets
	WHERE secret_key_id IS NOT NULL;
-- Crypto keys have no product delete path, so clear the secret and let the
-- feature generate a new key on demand.
UPDATE crypto_keys
	SET secret = NULL, secret_key_id = NULL
	WHERE secret_key_id IS NOT NULL;
-- Wipe the secrets stored on MCP server configs rather than deleting the
-- configs themselves; organizations may still rely on their settings.
UPDATE mcp_server_configs
	SET oauth2_client_secret = '', oauth2_client_secret_key_id = NULL,
		api_key_value = '', api_key_value_key_id = NULL,
		custom_headers = '{}', custom_headers_key_id = NULL,
		signing_secret = '', signing_secret_key_id = NULL
	WHERE oauth2_client_secret_key_id IS NOT NULL
		OR api_key_value_key_id IS NOT NULL
		OR custom_headers_key_id IS NOT NULL
		OR signing_secret_key_id IS NOT NULL;
DELETE FROM mcp_server_user_tokens
	WHERE access_token_key_id IS NOT NULL
		OR refresh_token_key_id IS NOT NULL;
COMMIT;
`

// Delete deletes all user tokens and revokes all ciphers.
// This is a destructive operation and should only be used
// as a last resort, for example, if the database encryption key has been
// lost.
func Delete(ctx context.Context, log slog.Logger, sqlDB *sql.DB) error {
	store := database.New(sqlDB)
	_, err := sqlDB.ExecContext(ctx, sqlDeleteEncryptedUserTokens)
	if err != nil {
		return xerrors.Errorf("delete encrypted tokens and AI provider keys: %w", err)
	}
	log.Info(ctx, "deleted encrypted user tokens and AI provider API keys")

	log.Info(ctx, "revoking all active keys")
	keys, err := store.GetDBCryptKeys(ctx)
	if err != nil {
		return xerrors.Errorf("get db crypt keys: %w", err)
	}
	for _, k := range keys {
		if !k.ActiveKeyDigest.Valid {
			continue
		}
		if err := store.RevokeDBCryptKey(ctx, k.ActiveKeyDigest.String); err != nil {
			return xerrors.Errorf("revoke key: %w", err)
		}
		log.Info(ctx, "revoked unused key", slog.F("digest", k.ActiveKeyDigest.String))
	}

	return nil
}
