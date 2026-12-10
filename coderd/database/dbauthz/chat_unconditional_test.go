package dbauthz_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
)

func TestAsChatdUnconditionalProof(t *testing.T) {
	t.Parallel()

	auth := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())
	uncond, ok := auth.(rbac.UnconditionalAuthorizer)
	require.True(t, ok)

	chatdActor, ok := dbauthz.ActorFromContext(dbauthz.AsChatd(context.Background()))
	require.True(t, ok)

	sysActor, ok := dbauthz.ActorFromContext(dbauthz.AsSystemRestricted(context.Background()))
	require.True(t, ok)

	check := func(t *testing.T, actor rbac.Subject, action policy.Action, resourceType string) bool {
		t.Helper()
		allowed, err := uncond.AlwaysAllowed(context.Background(), actor, action, resourceType)
		require.NoError(t, err)
		return allowed
	}

	// AsChatd has site-wide chat Read/Update/Create/Delete, but NOT Share.
	require.True(t, check(t, chatdActor, policy.ActionRead, rbac.ResourceChat.Type))
	require.True(t, check(t, chatdActor, policy.ActionUpdate, rbac.ResourceChat.Type))
	require.False(t, check(t, chatdActor, policy.ActionShare, rbac.ResourceChat.Type))

	// AsSystemRestricted has unconditional chat Read/Update as well.
	require.True(t, check(t, sysActor, policy.ActionRead, rbac.ResourceChat.Type))
	require.True(t, check(t, sysActor, policy.ActionUpdate, rbac.ResourceChat.Type))
}

func TestChatUnconditionalFastPathSkipsPreRead(t *testing.T) {
	t.Parallel()

	orgID := uuid.New()
	ownerID := uuid.New()
	otherUserID := uuid.New()
	chatID := uuid.New()
	chat := database.Chat{
		ID:             chatID,
		OwnerID:        ownerID,
		OrganizationID: orgID,
	}

	allScope, err := rbac.ScopeAll.Expand()
	require.NoError(t, err)

	ownerActor := rbac.Subject{
		ID:    uuid.NewString(),
		Roles: rbac.RoleIdentifiers{rbac.RoleMember(), rbac.RoleOwner()},
		Scope: rbac.ScopeAll,
	}
	idScopedOwner := rbac.Subject{
		ID:    ownerActor.ID,
		Roles: ownerActor.Roles,
		Scope: rbac.Scope{
			Role:        allScope.Role,
			AllowIDList: []rbac.AllowListElement{{Type: rbac.ResourceChat.Type, ID: chatID.String()}},
		},
	}
	orgMemberOwner := rbac.Subject{
		ID: ownerID.String(),
		Roles: rbac.RoleIdentifiers{
			rbac.RoleMember(),
			rbac.ScopedRoleAgentsAccess(orgID),
		},
		Scope: rbac.ScopeAll,
	}
	aclRecipient := rbac.Subject{
		ID: otherUserID.String(),
		Roles: rbac.RoleIdentifiers{
			rbac.RoleMember(),
			rbac.ScopedRoleAgentsAccess(orgID),
		},
		Scope: rbac.ScopeAll,
	}
	deniedSiteActor := rbac.Subject{
		ID: uuid.NewString(),
		Roles: rbac.Roles{
			{
				Identifier: rbac.RoleIdentifier{Name: "site-denied"},
				Site: []rbac.Permission{
					{ResourceType: rbac.ResourceChat.Type, Action: policy.ActionUpdate},
					{Negate: true, ResourceType: rbac.ResourceChat.Type, Action: policy.ActionUpdate},
				},
				User:    []rbac.Permission{},
				ByOrgID: map[string]rbac.OrgPermissions{},
			},
		},
		Scope: rbac.ScopeAll,
	}

	authz := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())

	// Positive cases: unconditional actors skip GetChatByID on converted wrappers.
	for _, tc := range []struct {
		name string
		ctx  context.Context
	}{
		{name: "AsChatd", ctx: dbauthz.AsChatd(context.Background())},
		{name: "AsSystemRestricted", ctx: dbauthz.AsSystemRestricted(context.Background())},
		{name: "UnrestrictedOwner", ctx: dbauthz.As(context.Background(), ownerActor)},
	} {
		t.Run("SkipPreRead/"+tc.name, func(t *testing.T) {
			t.Parallel()

			ctrl := gomock.NewController(t)
			mockDB := dbmock.NewMockStore(ctrl)
			mockDB.EXPECT().Wrappers().Return([]string{})
			// Strict mock: GetChatByID is intentionally NOT expected on any of
			// these calls.
			mockDB.EXPECT().LockChatAndBumpSnapshotVersion(gomock.Any(), chatID).Return(chat, nil)
			mockDB.EXPECT().IncrementChatGenerationAttempt(gomock.Any(), chatID).Return(int64(2), nil)
			mockDB.EXPECT().UpdateChatExecutionState(gomock.Any(), database.UpdateChatExecutionStateParams{ID: chatID}).Return(chat, nil)
			mockDB.EXPECT().UpdateChatRetryState(gomock.Any(), database.UpdateChatRetryStateParams{ID: chatID}).Return(chat, nil)
			mockDB.EXPECT().GetChatQueuedMessageHead(gomock.Any(), chatID).Return(database.ChatQueuedMessage{ChatID: chatID}, nil)
			mockDB.EXPECT().IsChatHeartbeatStale(gomock.Any(), database.IsChatHeartbeatStaleParams{ChatID: chatID}).Return(false, nil)
			mockDB.EXPECT().CountChatQueuedMessages(gomock.Any(), chatID).Return(int64(1), nil)
			mockDB.EXPECT().GetChatMessageByID(gomock.Any(), int64(42)).Return(database.ChatMessage{ID: 42, ChatID: chatID}, nil)
			mockDB.EXPECT().GetChatDebugRunByID(gomock.Any(), chatID).Return(database.ChatDebugRun{ID: chatID, ChatID: chatID}, nil)

			q := dbauthz.New(mockDB, authz, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())

			_, err := q.LockChatAndBumpSnapshotVersion(tc.ctx, chatID)
			require.NoError(t, err)
			_, err = q.IncrementChatGenerationAttempt(tc.ctx, chatID)
			require.NoError(t, err)
			_, err = q.UpdateChatExecutionState(tc.ctx, database.UpdateChatExecutionStateParams{ID: chatID})
			require.NoError(t, err)
			_, err = q.UpdateChatRetryState(tc.ctx, database.UpdateChatRetryStateParams{ID: chatID})
			require.NoError(t, err)
			_, err = q.GetChatQueuedMessageHead(tc.ctx, chatID)
			require.NoError(t, err)
			_, err = q.IsChatHeartbeatStale(tc.ctx, database.IsChatHeartbeatStaleParams{ChatID: chatID})
			require.NoError(t, err)
			_, err = q.CountChatQueuedMessages(tc.ctx, chatID)
			require.NoError(t, err)
			_, err = q.GetChatMessageByID(tc.ctx, int64(42))
			require.NoError(t, err)
			_, err = q.GetChatDebugRunByID(tc.ctx, chatID)
			require.NoError(t, err)
		})
	}

	// Negative / fallback cases: scoped actors MUST fetch GetChatByID and
	// authorize against the concrete chat row.
	t.Run("Fallback/OrgScopedOwner", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		mockDB := dbmock.NewMockStore(ctrl)
		mockDB.EXPECT().Wrappers().Return([]string{})
		mockDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(chat, nil)
		mockDB.EXPECT().LockChatAndBumpSnapshotVersion(gomock.Any(), chatID).Return(chat, nil)

		q := dbauthz.New(mockDB, authz, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())
		_, err := q.LockChatAndBumpSnapshotVersion(dbauthz.As(context.Background(), orgMemberOwner), chatID)
		require.NoError(t, err)
	})

	t.Run("Fallback/IDScopedOwnerToken", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		mockDB := dbmock.NewMockStore(ctrl)
		mockDB.EXPECT().Wrappers().Return([]string{})
		mockDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(chat, nil)
		mockDB.EXPECT().LockChatAndBumpSnapshotVersion(gomock.Any(), chatID).Return(chat, nil)

		q := dbauthz.New(mockDB, authz, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())
		_, err := q.LockChatAndBumpSnapshotVersion(dbauthz.As(context.Background(), idScopedOwner), chatID)
		require.NoError(t, err)
	})

	t.Run("Fallback/ACLGrantAndDeny", func(t *testing.T) {
		t.Parallel()
		// Chat shared with otherUserID for read, NOT update.
		sharedChat := chat
		sharedChat.UserACL = database.ChatACL{
			otherUserID.String(): database.ChatACLEntry{Permissions: []policy.Action{policy.ActionRead}},
		}

		ctrl := gomock.NewController(t)
		mockDB := dbmock.NewMockStore(ctrl)
		mockDB.EXPECT().Wrappers().Return([]string{})
		// Read succeeds via fallback GetChatByID + ACL check.
		mockDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(sharedChat, nil)
		mockDB.EXPECT().GetChatQueuedMessageHead(gomock.Any(), chatID).Return(database.ChatQueuedMessage{ChatID: chatID}, nil)
		// Update falls back to GetChatByID and is denied before calling the mutation.
		mockDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(sharedChat, nil)

		q := dbauthz.New(mockDB, authz, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())
		ctx := dbauthz.As(context.Background(), aclRecipient)

		_, err := q.GetChatQueuedMessageHead(ctx, chatID)
		require.NoError(t, err)
		_, err = q.LockChatAndBumpSnapshotVersion(ctx, chatID)
		require.True(t, dbauthz.IsNotAuthorizedError(err))
	})

	t.Run("Fallback/SiteReadOnlySkipsReadButDeniesUpdate", func(t *testing.T) {
		t.Parallel()
		readOnlySiteActor := rbac.Subject{
			ID: uuid.NewString(),
			Roles: rbac.Roles{
				{
					Identifier: rbac.RoleIdentifier{Name: "site-chat-read-only"},
					Site: rbac.Permissions(map[string][]policy.Action{
						rbac.ResourceChat.Type: {policy.ActionRead},
					}),
					User:    []rbac.Permission{},
					ByOrgID: map[string]rbac.OrgPermissions{},
				},
			},
			Scope: rbac.ScopeAll,
		}

		ctrl := gomock.NewController(t)
		mockDB := dbmock.NewMockStore(ctrl)
		mockDB.EXPECT().Wrappers().Return([]string{})
		// Read skips GetChatByID and succeeds directly.
		mockDB.EXPECT().GetChatQueuedMessageHead(gomock.Any(), chatID).Return(database.ChatQueuedMessage{ChatID: chatID}, nil)
		// Update falls back to GetChatByID once and is denied before calling the mutation.
		mockDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(chat, nil).Times(1)

		q := dbauthz.New(mockDB, authz, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())
		ctx := dbauthz.As(context.Background(), readOnlySiteActor)

		_, err := q.GetChatQueuedMessageHead(ctx, chatID)
		require.NoError(t, err)
		_, err = q.LockChatAndBumpSnapshotVersion(ctx, chatID)
		require.True(t, dbauthz.IsNotAuthorizedError(err))
	})

	t.Run("Fallback/ExplicitSiteDeny", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		mockDB := dbmock.NewMockStore(ctrl)
		mockDB.EXPECT().Wrappers().Return([]string{})
		mockDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(chat, nil)

		q := dbauthz.New(mockDB, authz, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())
		_, err := q.LockChatAndBumpSnapshotVersion(dbauthz.As(context.Background(), deniedSiteActor), chatID)
		require.True(t, dbauthz.IsNotAuthorizedError(err))
	})

	t.Run("Fallback/NoActorReturnsErrNoActorWithoutDBRead", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		mockDB := dbmock.NewMockStore(ctrl)
		mockDB.EXPECT().Wrappers().Return([]string{})
		// Strict mock: GetChatByID must NOT be called when no actor is in context.

		q := dbauthz.New(mockDB, authz, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())
		_, err := q.LockChatAndBumpSnapshotVersion(context.Background(), chatID)
		require.ErrorIs(t, err, dbauthz.ErrNoActor)
	})

	t.Run("Fallback/UnknownAuthorizerImplementation", func(t *testing.T) {
		t.Parallel()
		ctrl := gomock.NewController(t)
		mockDB := dbmock.NewMockStore(ctrl)
		mockDB.EXPECT().Wrappers().Return([]string{})
		// FakeAuthorizer does not implement rbac.UnconditionalAuthorizer, so
		// dbauthz must fall back to GetChatByID.
		mockDB.EXPECT().GetChatByID(gomock.Any(), chatID).Return(chat, nil)
		mockDB.EXPECT().LockChatAndBumpSnapshotVersion(gomock.Any(), chatID).Return(chat, nil)

		q := dbauthz.New(mockDB, &coderdtest.FakeAuthorizer{}, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())
		_, err := q.LockChatAndBumpSnapshotVersion(dbauthz.AsChatd(context.Background()), chatID)
		require.NoError(t, err)
	})
}

func TestChatUnconditionalFastPathMissingRowSemanticsPG(t *testing.T) {
	t.Parallel()

	rawDB, _ := dbtestutil.NewDB(t)
	authz := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())
	store := dbauthz.New(rawDB, authz, slogtest.Make(t, nil), coderdtest.AccessControlStorePointer())

	ctx := dbauthz.AsChatd(context.Background())
	missingChatID := uuid.New()
	missingUserID := uuid.New()

	// Create a real user and chat so we can test both existing-empty and
	// missing-parent cases side by side.
	org := dbgen.Organization(t, rawDB, database.Organization{})
	user := dbgen.User(t, rawDB, database.User{})
	dbgen.OrganizationMember(t, rawDB, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.ChatProvider(t, rawDB, database.ChatProvider{})
	modelCfg := dbgen.ChatModelConfig(t, rawDB, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true}})
	chat := dbgen.Chat(t, rawDB, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
	})

	// Missing chat returns sql.ErrNoRows for all anchored scalar/update queries.
	_, err := store.LockChatAndBumpSnapshotVersion(ctx, missingChatID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.IncrementChatGenerationAttempt(ctx, missingChatID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{
		ID:     missingChatID,
		Status: database.ChatStatusWaiting,
	})
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.GetChatQueuedMessageHead(ctx, missingChatID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.CountChatQueuedMessages(ctx, missingChatID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.IsChatHeartbeatStale(ctx, database.IsChatHeartbeatStaleParams{
		ChatID:       missingChatID,
		RunnerID:     uuid.New(),
		StaleSeconds: 30,
	})
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Existing chat with no queued messages / no heartbeats returns 0 and true.
	count, err := store.CountChatQueuedMessages(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, int64(0), count)

	stale, err := store.IsChatHeartbeatStale(ctx, database.IsChatHeartbeatStaleParams{
		ChatID:       chat.ID,
		RunnerID:     uuid.New(),
		StaleSeconds: 30,
	})
	require.NoError(t, err)
	require.True(t, stale)

	// User personal settings: missing user returns sql.ErrNoRows; existing user
	// with no debug logging row returns false (no error).
	_, err = store.GetUserChatDebugLoggingEnabled(ctx, missingUserID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	debugEnabled, err := store.GetUserChatDebugLoggingEnabled(ctx, user.ID)
	require.NoError(t, err)
	require.False(t, debugEnabled)

	_, err = store.GetUserChatCustomPrompt(ctx, missingUserID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.GetUserChatCompactionThreshold(ctx, database.GetUserChatCompactionThresholdParams{
		UserID: missingUserID,
		Key:    "chat_compaction_threshold_pct:test",
	})
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.GetUserAIProviderKeyByProviderID(ctx, database.GetUserAIProviderKeyByProviderIDParams{
		UserID:       missingUserID,
		AIProviderID: uuid.New(),
	})
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.GetChatUserModelOverride(ctx, database.GetChatUserModelOverrideParams{
		UserID:         missingUserID,
		OrganizationID: org.ID,
		Context:        "root",
	})
	require.ErrorIs(t, err, sql.ErrNoRows)

	// Verify transaction remains usable after missing-row sql.ErrNoRows inside InTx.
	err = store.InTx(func(tx database.Store) error {
		_, txErr := tx.IsChatHeartbeatStale(ctx, database.IsChatHeartbeatStaleParams{
			ChatID:       missingChatID,
			RunnerID:     uuid.New(),
			StaleSeconds: 30,
		})
		require.ErrorIs(t, txErr, sql.ErrNoRows)

		_, txErr = tx.CountChatQueuedMessages(ctx, missingChatID)
		require.ErrorIs(t, txErr, sql.ErrNoRows)

		// Subsequent query in the same tx must still succeed.
		got, txErr := tx.CountChatQueuedMessages(ctx, chat.ID)
		require.NoError(t, txErr)
		require.Equal(t, int64(0), got)
		return nil
	}, nil)
	require.NoError(t, err)
}
