package coderd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestChatModelOverrideAuditFailures(t *testing.T) {
	t.Parallel()
	for _, failRead := range []bool{true, false} {
		name := "BaselineReadFailure"
		if !failRead {
			name = "ExportFailure"
		}
		for _, personal := range []bool{false, true} {
			kind := "Organization"
			if personal {
				kind = "Personal"
			}
			t.Run(name+kind, func(t *testing.T) {
				t.Parallel()
				db, ps := dbtestutil.NewDB(t)
				var store database.Store = failedChatAuditExport{db}
				if failRead {
					store = failedChatAuditRead{db}
				}
				f := newChatAuditFixtureWithDB(t, store, ps)
				model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
					Options: json.RawMessage(`{"reasoning_effort":{"default":"medium","max":"high"}}`),
				})
				dbgen.AIProviderKey(t, db, database.AIProviderKey{ProviderID: model.AIProviderID.UUID})
				orgID := model.OrganizationID
				rt := database.ResourceTypeChatOrganizationModelOverride
				var rowID uuid.UUID
				var writeErr error
				if personal {
					rt = database.ResourceTypeChatUserModelOverride
					_, member := coderdtest.CreateAnotherUser(t, f.client.Client, orgID)
					old, err := db.UpsertChatUserModelOverride(f.systemCtx, database.UpsertChatUserModelOverrideParams{
						UserID: member.ID, OrganizationID: orgID, Context: "general", Mode: "chat_default",
					})
					require.NoError(t, err)
					rowID = old.ID
					writeErr = f.client.UpdateUserChatPersonalModelOverride(f.ctx, orgID, member.ID.String(), codersdk.ChatPersonalModelOverrideContextGeneral, codersdk.UpdateUserChatPersonalModelOverrideRequest{
						Mode: codersdk.ChatPersonalModelOverrideModeModel, ModelConfigID: model.ID.String(), ReasoningEffort: new("high"),
					})
					row, err := db.GetChatUserModelOverride(f.systemCtx, database.GetChatUserModelOverrideParams{
						UserID: member.ID, OrganizationID: orgID, Context: "general",
					})
					require.NoError(t, err)
					require.Equal(t, rowID, row.ID)
					if failRead {
						require.Equal(t, old, row)
					} else {
						require.Equal(t, "model", row.Mode)
						require.Equal(t, uuid.NullUUID{UUID: model.ID, Valid: true}, row.ModelConfigID)
						require.Equal(t, sql.NullString{String: "high", Valid: true}, row.ReasoningEffort)
					}
				} else {
					old, err := db.UpsertChatOrganizationModelOverride(f.systemCtx, database.UpsertChatOrganizationModelOverrideParams{
						OrganizationID: orgID, Context: "advisor", ModelConfigID: model.ID,
					})
					require.NoError(t, err)
					rowID = old.ID
					_, writeErr = f.client.UpdateOrganizationChatModelOverride(f.ctx, orgID, codersdk.ChatModelOverrideContextAdvisor, codersdk.UpdateChatModelOverrideRequest{
						ModelConfigID: model.ID.String(), ReasoningEffort: new("high"),
					})
					row, err := db.GetChatOrganizationModelOverride(f.systemCtx, database.GetChatOrganizationModelOverrideParams{
						OrganizationID: orgID, Context: "advisor",
					})
					require.NoError(t, err)
					require.Equal(t, rowID, row.ID)
					if failRead {
						require.Equal(t, old, row)
					} else {
						require.Equal(t, model.ID, row.ModelConfigID)
						require.Equal(t, sql.NullString{String: "high", Valid: true}, row.ReasoningEffort)
					}
				}
				if failRead {
					var sdkErr *codersdk.Error
					require.ErrorAs(t, writeErr, &sdkErr)
					require.Equal(t, 500, sdkErr.StatusCode())
				} else {
					require.NoError(t, writeErr)
				}
				testutil.TryReceive(f.ctx, t, f.completed)
				require.Empty(t, f.auditLogs(t, rt))
			})
		}
	}
}

func TestChatModelOverrideAuditUpdateOnly(t *testing.T) {
	t.Parallel()
	for _, personal := range []bool{false, true} {
		name := "Organization"
		if personal {
			name = "Personal"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newChatAuditFixture(t)
			model := dbgen.ChatModelConfig(t, f.db, database.ChatModelConfig{
				Options: json.RawMessage(`{"reasoning_effort":{"default":"medium","max":"high"}}`),
			})
			orgID := model.OrganizationID
			writerOrgID := orgID
			permissions := database.CustomRolePermissions{{ResourceType: rbac.ResourceUser.Type, Action: policy.ActionUpdatePersonal}}
			if !personal {
				// A target-org member can read through its everyone-group ACL.
				writerOrgID = dbgen.Organization(t, f.db, database.Organization{}).ID
				permissions = database.CustomRolePermissions{
					{ResourceType: rbac.ResourceChatModelConfig.Type, Action: policy.ActionUpdate},
					{ResourceType: rbac.ResourceOrganization.Type, Action: policy.ActionRead},
				}
			}
			writer, user := coderdtest.CreateAnotherUser(t, f.client.Client, writerOrgID)
			// Public custom-role APIs are organization-only. Seed a real site
			// role to exercise the supported runtime permission gap, not a mock.
			role, err := f.db.InsertCustomRole(f.systemCtx, database.InsertCustomRoleParams{
				Name: testutil.GetRandomName(t), SitePermissions: permissions,
			})
			require.NoError(t, err)
			_, err = f.db.UpdateUserRoles(f.systemCtx, database.UpdateUserRolesParams{ID: user.ID, GrantedRoles: []string{role.Name}})
			require.NoError(t, err)
			rt := database.ResourceTypeChatOrganizationModelOverride
			status := 200
			target := "advisor"
			var rowID uuid.UUID
			var diff audit.Map
			if personal {
				rt = database.ResourceTypeChatUserModelOverride
				status = 204
				_, member := coderdtest.CreateAnotherUser(t, f.client.Client, orgID)
				target = member.Username + "/general"
				old, err := f.db.UpsertChatUserModelOverride(f.systemCtx, database.UpsertChatUserModelOverrideParams{
					UserID: member.ID, OrganizationID: orgID, Context: "general", Mode: "chat_default",
				})
				require.NoError(t, err)
				rowID = old.ID
				_, err = writer.UserChatPersonalModelOverrides(f.ctx, orgID, member.ID.String())
				var sdkErr *codersdk.Error
				require.ErrorAs(t, err, &sdkErr)
				require.Equal(t, 404, sdkErr.StatusCode())
				require.NoError(t, writer.UpdateUserChatPersonalModelOverride(f.ctx, orgID, member.ID.String(), codersdk.ChatPersonalModelOverrideContextGeneral, codersdk.UpdateUserChatPersonalModelOverrideRequest{Mode: codersdk.ChatPersonalModelOverrideModeDeploymentDefault}))
				row, err := f.db.GetChatUserModelOverride(f.systemCtx, database.GetChatUserModelOverrideParams{UserID: member.ID, OrganizationID: orgID, Context: "general"})
				require.NoError(t, err)
				require.Equal(t, rowID, row.ID)
				require.Equal(t, "deployment_default", row.Mode)
				diff = audit.Map{"mode": {Old: "chat_default", New: "deployment_default"}}
			} else {
				old, err := f.db.UpsertChatOrganizationModelOverride(f.systemCtx, database.UpsertChatOrganizationModelOverrideParams{OrganizationID: orgID, Context: "advisor", ModelConfigID: model.ID})
				require.NoError(t, err)
				rowID = old.ID
				_, err = writer.OrganizationChatModelOverrides(f.ctx, orgID)
				var sdkErr *codersdk.Error
				require.ErrorAs(t, err, &sdkErr)
				require.Equal(t, 404, sdkErr.StatusCode())
				response, err := writer.UpdateOrganizationChatModelOverride(f.ctx, orgID, codersdk.ChatModelOverrideContextAdvisor, codersdk.UpdateChatModelOverrideRequest{ModelConfigID: model.ID.String(), ReasoningEffort: new("high")})
				require.NoError(t, err)
				require.Equal(t, new("high"), response.ReasoningEffort)
				row, err := f.db.GetChatOrganizationModelOverride(f.systemCtx, database.GetChatOrganizationModelOverrideParams{OrganizationID: orgID, Context: "advisor"})
				require.NoError(t, err)
				require.Equal(t, rowID, row.ID)
				require.Equal(t, "high", row.ReasoningEffort.String)
				diff = audit.Map{"reasoning_effort": {Old: "null", New: "high"}}
			}
			logs := f.auditLogs(t, rt)
			require.Len(t, logs, 1)
			log := logs[0].AuditLog
			require.Equal(t, database.AuditActionWrite, log.Action)
			require.Equal(t, user.ID, log.UserID)
			require.Equal(t, orgID, log.OrganizationID)
			require.Equal(t, rowID, log.ResourceID)
			require.Equal(t, target, log.ResourceTarget)
			require.EqualValues(t, status, log.StatusCode)
			requireChatAuditDiff(t, log, diff)
		})
	}
}

type chatAuditReadBarrier struct {
	active atomic.Bool
	reads  atomic.Int64
	read   chan struct{}
	resume chan struct{}
}

func (b *chatAuditReadBarrier) afterRead(ctx context.Context) {
	if !b.active.Load() || b.reads.Add(1) != 1 {
		return
	}
	close(b.read)
	select {
	case <-b.resume:
	case <-ctx.Done():
	}
}

type pausedChatAuditRead struct {
	database.Store
	barrier *chatAuditReadBarrier
}

func (s pausedChatAuditRead) InTx(f func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return f(pausedChatAuditRead{Store: tx, barrier: s.barrier})
	}, opts)
}

func (s pausedChatAuditRead) GetChatOrganizationModelOverride(ctx context.Context, arg database.GetChatOrganizationModelOverrideParams) (database.ChatOrganizationModelOverride, error) {
	row, err := s.Store.GetChatOrganizationModelOverride(ctx, arg)
	if err == nil {
		s.barrier.afterRead(ctx)
	}
	return row, err
}

func (s pausedChatAuditRead) GetChatUserModelOverride(ctx context.Context, arg database.GetChatUserModelOverrideParams) (database.ChatUserModelOverride, error) {
	row, err := s.Store.GetChatUserModelOverride(ctx, arg)
	if err == nil {
		s.barrier.afterRead(ctx)
	}
	return row, err
}

func (s pausedChatAuditRead) GetChatAdvisorConfig(ctx context.Context) (string, error) {
	row, err := s.Store.GetChatAdvisorConfig(ctx)
	if err == nil {
		s.barrier.afterRead(ctx)
	}
	return row, err
}

func TestChatAuditConcurrentReversal(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"Organization", "Personal", "Advisor"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			barrier := &chatAuditReadBarrier{read: make(chan struct{}), resume: make(chan struct{}, 1)}
			countedPS := &chatAuditPubsub{Pubsub: ps}
			f := newChatAuditFixtureWithDB(t, pausedChatAuditRead{Store: db, barrier: barrier}, countedPS)
			defer close(barrier.resume)
			actor, err := f.client.User(f.ctx, "me")
			require.NoError(t, err)
			var (
				write              func(bool) error
				checkRow           func()
				orgID, rowID       uuid.UUID
				target, field      string
				oldValue, newValue any
				rt                 database.ResourceType
			)
			status := 204
			switch kind {
			case "Organization":
				model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
					Options: json.RawMessage(`{"reasoning_effort":{"default":"medium","max":"high"}}`),
				})
				orgID = model.OrganizationID
				row, err := db.UpsertChatOrganizationModelOverride(f.systemCtx, database.UpsertChatOrganizationModelOverrideParams{
					OrganizationID: orgID, Context: "advisor", ModelConfigID: model.ID,
					ReasoningEffort: sql.NullString{String: "medium", Valid: true},
				})
				require.NoError(t, err)
				rowID, rt, target, field = row.ID, database.ResourceTypeChatOrganizationModelOverride, "advisor", "reasoning_effort"
				oldValue, newValue, status = "medium", "high", 200
				write = func(intervening bool) error {
					effort := "medium"
					if intervening {
						effort = "high"
					}
					_, err := f.client.UpdateOrganizationChatModelOverride(f.ctx, orgID, codersdk.ChatModelOverrideContextAdvisor,
						codersdk.UpdateChatModelOverrideRequest{ModelConfigID: model.ID.String(), ReasoningEffort: &effort})
					return err
				}
				checkRow = func() {
					got, err := db.GetChatOrganizationModelOverride(f.systemCtx, database.GetChatOrganizationModelOverrideParams{OrganizationID: orgID, Context: "advisor"})
					require.NoError(t, err)
					// The reversal preserves the persisted resource identity.
					require.Equal(t, row, got)
				}
			case "Personal":
				org := dbgen.Organization(t, db, database.Organization{})
				orgID = org.ID
				_, member := coderdtest.CreateAnotherUser(t, f.client.Client, orgID)
				row, err := db.UpsertChatUserModelOverride(f.systemCtx, database.UpsertChatUserModelOverrideParams{
					UserID: member.ID, OrganizationID: orgID, Context: "general", Mode: "chat_default",
				})
				require.NoError(t, err)
				rowID, rt, target, field = row.ID, database.ResourceTypeChatUserModelOverride, member.Username+"/general", "mode"
				oldValue, newValue = "chat_default", "deployment_default"
				write = func(intervening bool) error {
					mode := codersdk.ChatPersonalModelOverrideModeChatDefault
					if intervening {
						mode = codersdk.ChatPersonalModelOverrideModeDeploymentDefault
					}
					return f.client.UpdateUserChatPersonalModelOverride(f.ctx, orgID, member.ID.String(), codersdk.ChatPersonalModelOverrideContextGeneral,
						codersdk.UpdateUserChatPersonalModelOverrideRequest{Mode: mode})
				}
				checkRow = func() {
					got, err := db.GetChatUserModelOverride(f.systemCtx, database.GetChatUserModelOverrideParams{UserID: member.ID, OrganizationID: orgID, Context: "general"})
					require.NoError(t, err)
					require.Equal(t, row, got)
				}
			case "Advisor":
				rt, field = database.ResourceTypeChatOperationalSettings, "advisor_max_uses_per_run"
				oldValue, newValue = float64(2), float64(4)
				require.NoError(t, db.UpsertChatAdvisorConfig(f.systemCtx, `{"max_uses_per_run":2,"max_output_tokens":128}`))
				write = func(intervening bool) error {
					uses := 2
					if intervening {
						uses = 4
					}
					return f.client.UpdateChatAdvisorConfig(f.ctx, codersdk.UpdateAdvisorConfigRequest{MaxUsesPerRun: uses, MaxOutputTokens: 128})
				}
				checkRow = func() {
					raw, err := db.GetChatAdvisorConfig(f.systemCtx)
					require.NoError(t, err)
					var got codersdk.AdvisorConfig
					require.NoError(t, json.Unmarshal([]byte(raw), &got))
					require.Equal(t, codersdk.AdvisorConfig{MaxUsesPerRun: 2, MaxOutputTokens: 128}, got)
				}
			}

			// A request to restore A reads A, then B commits before it writes.
			// Retrying must capture B as the baseline, not discard the reversal
			// as an identical PUT or export effects from the aborted attempt.
			barrier.active.Store(true)
			result := make(chan error, 1)
			go func() { result <- write(false) }()
			testutil.TryReceive(f.ctx, t, barrier.read)
			require.NoError(t, write(true))
			testutil.TryReceive(f.ctx, t, f.completed)
			barrier.resume <- struct{}{}
			require.NoError(t, testutil.TryReceive(f.ctx, t, result))
			testutil.TryReceive(f.ctx, t, f.completed)
			checkRow()

			logs := f.auditLogs(t, rt)
			require.Len(t, logs, 2, "both the A-to-B write and B-to-A reversal must be audited")
			for i, entry := range logs {
				log := entry.AuditLog
				require.Equal(t, database.AuditActionWrite, log.Action)
				require.Equal(t, actor.ID, log.UserID)
				require.Equal(t, rt, log.ResourceType)
				require.Equal(t, orgID, log.OrganizationID)
				require.Equal(t, target, log.ResourceTarget)
				require.EqualValues(t, status, log.StatusCode)
				if kind == "Advisor" {
					require.NotEqual(t, uuid.Nil, log.ResourceID)
				} else {
					require.Equal(t, rowID, log.ResourceID)
				}
				change := audit.OldNew{Old: newValue, New: oldValue}
				if i == 1 {
					change = audit.OldNew{Old: oldValue, New: newValue}
				}
				requireChatAuditDiff(t, log, audit.Map{field: change})
			}
			if kind == "Advisor" {
				require.EqualValues(t, 2, countedPS.advisorPublications.Load(), "an aborted attempt must not publish")
			}
		})
	}
}

func TestChatModelOverrideAudit(t *testing.T) {
	t.Parallel()

	f := newChatAuditFixture(t)
	model := dbgen.ChatModelConfig(t, f.db, database.ChatModelConfig{
		Options: json.RawMessage(`{"reasoning_effort":{"default":"medium","max":"high"}}`),
	})
	dbgen.AIProviderKey(t, f.db, database.AIProviderKey{ProviderID: model.AIProviderID.UUID})
	orgID := model.OrganizationID

	check := func(t *testing.T, log database.AuditLog, action database.AuditAction, rowID uuid.UUID, target string, diff audit.Map) {
		t.Helper()
		require.Equal(t, action, log.Action)
		require.Equal(t, orgID, log.OrganizationID)
		require.Equal(t, rowID, log.ResourceID)
		require.Equal(t, target, log.ResourceTarget)
		requireChatAuditDiff(t, log, diff)
	}

	t.Run("Organization", func(t *testing.T) {
		t.Parallel()

		f := f
		f.ctx = testutil.Context(t, testutil.WaitLong)
		f.systemCtx = dbauthz.AsSystemRestricted(f.ctx)
		const override = codersdk.ChatModelOverrideContextAdvisor
		write := func(req codersdk.UpdateChatModelOverrideRequest) {
			t.Helper()
			_, err := f.client.UpdateOrganizationChatModelOverride(f.ctx, orgID, override, req)
			require.NoError(t, err)
		}
		req := codersdk.UpdateChatModelOverrideRequest{ModelConfigID: model.ID.String()}
		write(req)
		row, err := f.db.GetChatOrganizationModelOverride(f.systemCtx, database.GetChatOrganizationModelOverrideParams{
			OrganizationID: orgID, Context: string(override),
		})
		require.NoError(t, err)
		req.ReasoningEffort = new("high")
		write(req)
		write(req)
		write(codersdk.UpdateChatModelOverrideRequest{})
		write(codersdk.UpdateChatModelOverrideRequest{})

		logs := f.auditLogs(t, "chat_organization_model_override")
		require.Len(t, logs, 3)
		check(t, logs[2].AuditLog, database.AuditActionCreate, row.ID, string(override), audit.Map{
			"model_config_id": {Old: "", New: model.ID.String()},
		})
		check(t, logs[1].AuditLog, database.AuditActionWrite, row.ID, string(override), audit.Map{
			"reasoning_effort": {Old: "null", New: "high"},
		})
		check(t, logs[0].AuditLog, database.AuditActionDelete, row.ID, string(override), audit.Map{
			"model_config_id":  {Old: model.ID.String(), New: ""},
			"reasoning_effort": {Old: "high", New: "null"},
		})
	})

	t.Run("Personal", func(t *testing.T) {
		t.Parallel()

		f := f
		f.ctx = testutil.Context(t, testutil.WaitLong)
		f.systemCtx = dbauthz.AsSystemRestricted(f.ctx)
		_, member := coderdtest.CreateAnotherUser(t, f.client.Client, orgID)
		const override = codersdk.ChatPersonalModelOverrideContextGeneral
		write := func(req codersdk.UpdateUserChatPersonalModelOverrideRequest) {
			t.Helper()
			require.NoError(t, f.client.UpdateUserChatPersonalModelOverride(f.ctx, orgID, member.ID.String(), override, req))
		}
		write(codersdk.UpdateUserChatPersonalModelOverrideRequest{Mode: codersdk.ChatPersonalModelOverrideModeChatDefault})
		row, err := f.db.GetChatUserModelOverride(f.systemCtx, database.GetChatUserModelOverrideParams{
			UserID: member.ID, OrganizationID: orgID, Context: string(override),
		})
		require.NoError(t, err)
		req := codersdk.UpdateUserChatPersonalModelOverrideRequest{
			Mode: codersdk.ChatPersonalModelOverrideModeModel, ModelConfigID: model.ID.String(), ReasoningEffort: new("medium"),
		}
		write(req)
		write(req)

		logs := f.auditLogs(t, "chat_user_model_override")
		require.Len(t, logs, 2)
		target := member.Username + "/" + string(override)
		check(t, logs[1].AuditLog, database.AuditActionCreate, row.ID, target, audit.Map{
			"mode": {Old: "", New: "chat_default"},
		})
		check(t, logs[0].AuditLog, database.AuditActionWrite, row.ID, target, audit.Map{
			"mode":             {Old: "chat_default", New: "model"},
			"model_config_id":  {Old: "null", New: model.ID.String()},
			"reasoning_effort": {Old: "null", New: "medium"},
		})
	})
}
