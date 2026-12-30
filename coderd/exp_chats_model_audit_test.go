package coderd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

//nolint:tparallel,paralleltest // Subtests share one audit fixture at a time and run sequentially.
func TestChatModelConfigAudit(t *testing.T) {
	t.Parallel()

	newAuditor := func() *audit.MockAuditor {
		return audit.NewMockWithDiffFn(func(old, newVal any) audit.Map {
			oldConfig, oldOK := old.(database.ChatModelConfig)
			newConfig, newOK := newVal.(database.ChatModelConfig)
			if !oldOK || !newOK {
				return audit.Map{}
			}
			return audit.Map{
				"is_default": {Old: oldConfig.IsDefault, New: newConfig.IsDefault},
			}
		})
	}

	newFixture := func(t *testing.T) (context.Context, *codersdk.ExperimentalClient, *audit.MockAuditor, codersdk.CreateFirstUserResponse, codersdk.AIProvider) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		mAudit := newAuditor()
		client := newChatClient(t, func(opts *coderdtest.Options) {
			opts.Auditor = mAudit
		})
		firstUser := coderdtest.CreateFirstUser(t, client.Client)
		provider := createAIProviderForTest(t, client, "openai", "test-api-key")
		mAudit.ResetLogs()
		return ctx, client, mAudit, firstUser, provider
	}

	createModel := func(t *testing.T, ctx context.Context, client *codersdk.ExperimentalClient, organizationID, providerID uuid.UUID, displayName string, isDefault bool) codersdk.ChatModel {
		t.Helper()
		contextLimit := int64(4096)
		model, err := client.CreateChatModel(ctx, organizationID, codersdk.CreateChatModelRequest{
			AIProviderID: &providerID,
			Model:        "audit-model-" + uuid.NewString(),
			DisplayName:  displayName,
			ContextLimit: &contextLimit,
			IsDefault:    &isDefault,
		})
		require.NoError(t, err)
		return model
	}

	findLog := func(t *testing.T, logs []database.AuditLog, id uuid.UUID, action database.AuditAction) database.AuditLog {
		t.Helper()
		for _, log := range logs {
			if log.ResourceID == id && log.Action == action {
				return log
			}
		}
		t.Fatalf("audit log not found for %s %s", id, action)
		return database.AuditLog{}
	}

	isDefaultDiff := func(t *testing.T, log database.AuditLog, oldValue, newValue bool) {
		t.Helper()
		var diff map[string]codersdk.AuditDiffField
		require.NoError(t, json.Unmarshal(log.Diff, &diff))
		require.Equal(t, codersdk.AuditDiffField{Old: oldValue, New: newValue}, diff["is_default"])
	}

	t.Run("Create", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		model := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Audited Model", false)
		logs := mAudit.AuditLogs()
		require.Len(t, logs, 1)
		log := findLog(t, logs, model.ID, database.AuditActionCreate)
		require.Equal(t, database.ResourceTypeChatModelConfig, log.ResourceType)
		require.Equal(t, "Audited Model", log.ResourceTarget)
		require.Equal(t, firstUser.UserID, log.UserID)
		require.Equal(t, firstUser.OrganizationID, log.OrganizationID)
		require.EqualValues(t, http.StatusCreated, log.StatusCode)
	})

	// The AI Governance create endpoint creates several configs in one
	// transaction through the exported steps, then audits them after the
	// commit.
	t.Run("CreateSeveralInOneTransaction", func(t *testing.T) {
		ctx := testutil.Context(t, testutil.WaitLong)
		mAudit := newAuditor()
		client, api := newChatClientWithAPI(t, func(opts *coderdtest.Options) {
			opts.Auditor = mAudit
		})
		firstUser := coderdtest.CreateFirstUser(t, client.Client)
		provider := createAIProviderForTest(t, client, "openai", "test-api-key")
		mAudit.ResetLogs()

		prepare := func(displayName string, isDefault bool) coderd.ChatModelConfigInsert {
			insert, invalid := coderd.PrepareChatModelConfigInsert(firstUser.OrganizationID, firstUser.UserID, codersdk.CreateChatModelRequest{
				AIProviderID: &provider.ID,
				Model:        "audit-model-" + uuid.NewString(),
				DisplayName:  displayName,
				ContextLimit: ptr.Ref[int64](4096),
				IsDefault:    &isDefault,
			})
			require.Nil(t, invalid)
			return insert
		}
		inserts := []coderd.ChatModelConfigInsert{prepare("First", false), prepare("Second", true)}

		// The handlers run these steps as the requesting user, after
		// authorizing the create.
		owner, err := client.User(ctx, codersdk.Me)
		require.NoError(t, err)
		ownerCtx := dbauthz.As(ctx, coderdtest.AuthzUserSubject(owner))
		var created []coderd.CreatedChatModelConfig
		err = api.WithChatModelConfigWriteLock(ownerCtx, firstUser.OrganizationID, func(tx database.Store) error {
			for _, insert := range inserts {
				config, err := coderd.CreateChatModelConfigInTx(ownerCtx, tx, insert)
				if err != nil {
					return err
				}
				created = append(created, config)
			}
			return nil
		})
		require.NoError(t, err)
		require.Len(t, created, 2)

		// The first config became the default of the empty organization, then
		// the second one took the flag from it.
		storedFirst, err := api.Database.GetChatModelConfigByID(ownerCtx, created[0].Config.ID)
		require.NoError(t, err)
		require.False(t, storedFirst.IsDefault)
		storedSecond, err := api.Database.GetChatModelConfigByID(ownerCtx, created[1].Config.ID)
		require.NoError(t, err)
		require.True(t, storedSecond.IsDefault)

		requestID := uuid.New()
		r := httptest.NewRequestWithContext(httpmw.WithRequestID(ctx, requestID), http.MethodPost, "/", nil)
		for _, config := range created {
			api.AfterChatModelConfigCreated(ctx, r, firstUser.UserID, config)
		}

		logs := mAudit.AuditLogs()
		require.Len(t, logs, 3)
		for _, config := range created {
			log := findLog(t, logs, config.Config.ID, database.AuditActionCreate)
			require.Equal(t, firstUser.OrganizationID, log.OrganizationID)
			require.Equal(t, firstUser.UserID, log.UserID)
			require.Equal(t, requestID, log.RequestID)
			require.EqualValues(t, http.StatusCreated, log.StatusCode)
		}
		demotion := findLog(t, logs, created[0].Config.ID, database.AuditActionWrite)
		require.Equal(t, requestID, demotion.RequestID)
		isDefaultDiff(t, demotion, true, false)
	})

	t.Run("CreateTargetFallbackUsesID", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		model := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "", false)
		log := findLog(t, mAudit.AuditLogs(), model.ID, database.AuditActionCreate)
		require.Equal(t, model.ID.String(), log.ResourceTarget)
		require.NotEqual(t, model.Model, log.ResourceTarget)
	})

	t.Run("CreateDefaultDemotesSibling", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		first := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "First", false)
		mAudit.ResetLogs()
		second := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Second", true)
		logs := mAudit.AuditLogs()
		require.Len(t, logs, 2)
		isDefaultDiff(t, findLog(t, logs, first.ID, database.AuditActionWrite), true, false)
		findLog(t, logs, second.ID, database.AuditActionCreate)
	})

	t.Run("UpdatePromoteDemotesSibling", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		first := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "First", false)
		second := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Second", false)
		mAudit.ResetLogs()
		_, err := client.UpdateChatModel(ctx, firstUser.OrganizationID, second.ID, codersdk.UpdateChatModelRequest{IsDefault: ptr.Ref(true)})
		require.NoError(t, err)
		logs := mAudit.AuditLogs()
		require.Len(t, logs, 2)
		isDefaultDiff(t, findLog(t, logs, second.ID, database.AuditActionWrite), false, true)
		isDefaultDiff(t, findLog(t, logs, first.ID, database.AuditActionWrite), true, false)
	})

	t.Run("UpdateDemotePromotesSibling", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		first := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "First", false)
		second := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Second", false)
		mAudit.ResetLogs()
		_, err := client.UpdateChatModel(ctx, firstUser.OrganizationID, first.ID, codersdk.UpdateChatModelRequest{IsDefault: ptr.Ref(false)})
		require.NoError(t, err)
		logs := mAudit.AuditLogs()
		require.Len(t, logs, 2)
		isDefaultDiff(t, findLog(t, logs, first.ID, database.AuditActionWrite), true, false)
		isDefaultDiff(t, findLog(t, logs, second.ID, database.AuditActionWrite), false, true)
	})

	t.Run("UpdateSoleDemoteRemainsDefault", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		model := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Only", false)
		mAudit.ResetLogs()
		updated, err := client.UpdateChatModel(ctx, firstUser.OrganizationID, model.ID, codersdk.UpdateChatModelRequest{IsDefault: ptr.Ref(false)})
		require.NoError(t, err)
		require.True(t, updated.IsDefault)
		logs := mAudit.AuditLogs()
		require.Len(t, logs, 1)
		isDefaultDiff(t, findLog(t, logs, model.ID, database.AuditActionWrite), true, true)
	})

	t.Run("DeleteNonDefault", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		_ = createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "First", false)
		second := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Second", false)
		mAudit.ResetLogs()
		require.NoError(t, client.DeleteChatModel(ctx, firstUser.OrganizationID, second.ID))
		logs := mAudit.AuditLogs()
		require.Len(t, logs, 1)
		findLog(t, logs, second.ID, database.AuditActionDelete)
	})

	t.Run("DeleteDefaultPromotesSibling", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		first := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "First", false)
		second := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Second", false)
		mAudit.ResetLogs()
		require.NoError(t, client.DeleteChatModel(ctx, firstUser.OrganizationID, first.ID))
		logs := mAudit.AuditLogs()
		require.Len(t, logs, 2)
		findLog(t, logs, first.ID, database.AuditActionDelete)
		isDefaultDiff(t, findLog(t, logs, second.ID, database.AuditActionWrite), false, true)
	})

	t.Run("DeniedUpdateHasNoAudit", func(t *testing.T) {
		ctx, client, mAudit, firstUser, provider := newFixture(t)
		model := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Denied", false)
		memberRaw, _ := coderdtest.CreateAnotherUser(t, client.Client, firstUser.OrganizationID)
		member := codersdk.NewExperimentalClient(memberRaw)
		mAudit.ResetLogs()
		_, err := member.UpdateChatModel(ctx, firstUser.OrganizationID, model.ID, codersdk.UpdateChatModelRequest{DisplayName: "Nope"})
		requireSDKError(t, err, http.StatusNotFound)
		require.Empty(t, mAudit.AuditLogs())
	})

	t.Run("RollbackHasNoSiblingAudit", func(t *testing.T) {
		ctx := testutil.Context(t, testutil.WaitLong)
		mAudit := audit.NewMock()
		rawDB, pubsub := dbtestutil.NewDB(t)
		store := newChatModelConfigHookStore(rawDB)
		client := newChatClient(t, func(opts *coderdtest.Options) {
			opts.Auditor = mAudit
			opts.Database = store
			opts.Pubsub = pubsub
		})
		firstUser := coderdtest.CreateFirstUser(t, client.Client)
		provider := createAIProviderForTest(t, client, "openai", "test-api-key")
		first := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "First", false)
		second := createModel(t, ctx, client, firstUser.OrganizationID, provider.ID, "Second", false)
		mAudit.ResetLogs()
		store.armFailNextUpdate(second.ID)
		_, err := client.UpdateChatModel(ctx, firstUser.OrganizationID, second.ID, codersdk.UpdateChatModelRequest{IsDefault: ptr.Ref(true)})
		requireSDKError(t, err, http.StatusNotFound)
		for _, log := range mAudit.AuditLogs() {
			require.NotEqual(t, first.ID, log.ResourceID)
			require.NotEqualValues(t, http.StatusOK, log.StatusCode)
		}
	})
}
