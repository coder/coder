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
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type chatAuditEndpoint struct {
	orgID, rowID               uuid.UUID
	field                      string
	change                     audit.OldNew
	read                       func() (any, error)
	writeInitial, writeChanged func(*codersdk.Client) error
}

func newChatAuditEndpoint(t *testing.T, f chatAuditFixture, db database.Store, resourceType database.ResourceType) chatAuditEndpoint {
	t.Helper()
	var endpoint chatAuditEndpoint
	switch resourceType {
	case database.ResourceTypeChatOrganizationModelOverride:
		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			Options: json.RawMessage(`{"reasoning_effort":{"default":"medium","max":"high"}}`),
		})
		key := database.GetChatOrganizationModelOverrideParams{OrganizationID: model.OrganizationID, Context: "advisor"}
		row, err := db.UpsertChatOrganizationModelOverride(f.systemCtx, database.UpsertChatOrganizationModelOverrideParams{
			OrganizationID: key.OrganizationID, Context: key.Context, ModelConfigID: model.ID,
			ReasoningEffort: sql.NullString{String: "medium", Valid: true},
		})
		require.NoError(t, err)
		endpoint.orgID, endpoint.rowID = model.OrganizationID, row.ID
		endpoint.field, endpoint.change = "reasoning_effort", audit.OldNew{Old: "medium", New: "high"}
		endpoint.read = func() (any, error) { return db.GetChatOrganizationModelOverride(f.systemCtx, key) }
		write := func(client *codersdk.Client, effort string) error {
			_, err := client.UpdateOrganizationChatModelOverride(f.ctx, key.OrganizationID, codersdk.ChatModelOverrideContextAdvisor,
				codersdk.UpdateChatModelOverrideRequest{ModelConfigID: model.ID.String(), ReasoningEffort: &effort})
			return err
		}
		endpoint.writeInitial = func(client *codersdk.Client) error { return write(client, "medium") }
		endpoint.writeChanged = func(client *codersdk.Client) error { return write(client, "high") }
	case database.ResourceTypeChatUserModelOverride:
		org := dbgen.Organization(t, db, database.Organization{})
		_, member := coderdtest.CreateAnotherUser(t, f.client.Client, org.ID)
		key := database.GetChatUserModelOverrideParams{UserID: member.ID, OrganizationID: org.ID, Context: "general"}
		row, err := db.UpsertChatUserModelOverride(f.systemCtx, database.UpsertChatUserModelOverrideParams{
			UserID: key.UserID, OrganizationID: key.OrganizationID, Context: key.Context, Mode: "chat_default",
		})
		require.NoError(t, err)
		endpoint.orgID, endpoint.rowID = org.ID, row.ID
		endpoint.field, endpoint.change = "mode", audit.OldNew{Old: "chat_default", New: "deployment_default"}
		endpoint.read = func() (any, error) { return db.GetChatUserModelOverride(f.systemCtx, key) }
		write := func(client *codersdk.Client, mode codersdk.ChatPersonalModelOverrideMode) error {
			return client.UpdateUserChatPersonalModelOverride(f.ctx, org.ID, member.ID.String(), codersdk.ChatPersonalModelOverrideContextGeneral,
				codersdk.UpdateUserChatPersonalModelOverrideRequest{Mode: mode})
		}
		endpoint.writeInitial = func(client *codersdk.Client) error {
			return write(client, codersdk.ChatPersonalModelOverrideModeChatDefault)
		}
		endpoint.writeChanged = func(client *codersdk.Client) error {
			return write(client, codersdk.ChatPersonalModelOverrideModeDeploymentDefault)
		}
	case database.ResourceTypeChatOperationalSettings:
		require.NoError(t, db.UpsertChatAdvisorConfig(f.systemCtx, `{"max_uses_per_run":2,"max_output_tokens":128}`))
		endpoint.field, endpoint.change = "advisor_max_uses_per_run", audit.OldNew{Old: float64(2), New: float64(4)}
		endpoint.read = func() (any, error) {
			raw, err := db.GetChatAdvisorConfig(f.systemCtx)
			if err != nil {
				return nil, err
			}
			var config codersdk.AdvisorConfig
			err = json.Unmarshal([]byte(raw), &config)
			return config, err
		}
		write := func(client *codersdk.Client, uses int) error {
			return client.UpdateChatAdvisorConfig(f.ctx, codersdk.UpdateAdvisorConfigRequest{MaxUsesPerRun: uses, MaxOutputTokens: 128})
		}
		endpoint.writeInitial = func(client *codersdk.Client) error { return write(client, 2) }
		endpoint.writeChanged = func(client *codersdk.Client) error { return write(client, 4) }
	default:
		t.Fatalf("unsupported chat audit resource type %q", resourceType)
	}
	return endpoint
}

func (endpoint chatAuditEndpoint) state(t *testing.T) any {
	t.Helper()
	row, err := endpoint.read()
	require.NoError(t, err)
	return row
}

func TestChatModelOverrideAuditFailures(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		rt   database.ResourceType
	}{
		{"BaselineReadFailureOrganization", database.ResourceTypeChatOrganizationModelOverride},
		{"BaselineReadFailurePersonal", database.ResourceTypeChatUserModelOverride},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			f := newChatAuditFixtureWithDB(t, failedChatAuditRead{db}, ps)
			endpoint := newChatAuditEndpoint(t, f, db, tc.rt)
			before := endpoint.state(t)
			var sdkErr *codersdk.Error
			require.ErrorAs(t, endpoint.writeChanged(f.client.Client), &sdkErr)
			require.Equal(t, 500, sdkErr.StatusCode())
			testutil.TryReceive(f.ctx, t, f.completed)
			require.Equal(t, before, endpoint.state(t))
			require.Empty(t, f.auditLogs(t, tc.rt))
		})
	}
}

func TestChatModelOverrideUpsertRequiresRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		rt          database.ResourceType
		permissions database.CustomRolePermissions
	}{
		{"Organization", database.ResourceTypeChatOrganizationModelOverride, database.CustomRolePermissions{
			{ResourceType: rbac.ResourceChatModelConfig.Type, Action: policy.ActionUpdate},
			{ResourceType: rbac.ResourceOrganization.Type, Action: policy.ActionRead},
		}},
		{"Personal", database.ResourceTypeChatUserModelOverride, database.CustomRolePermissions{
			{ResourceType: rbac.ResourceUser.Type, Action: policy.ActionUpdatePersonal},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newChatAuditFixture(t)
			endpoint := newChatAuditEndpoint(t, f, f.db, tc.rt)
			writerOrgID := endpoint.orgID
			if tc.rt == database.ResourceTypeChatOrganizationModelOverride {
				// A target-org member can read through its everyone-group ACL.
				writerOrgID = dbgen.Organization(t, f.db, database.Organization{}).ID
			}
			writer, user := coderdtest.CreateAnotherUser(t, f.client.Client, writerOrgID)
			// The custom-role API does not create site roles.
			role, err := f.db.InsertCustomRole(f.systemCtx, database.InsertCustomRoleParams{
				Name: testutil.GetRandomName(t), SitePermissions: tc.permissions,
			})
			require.NoError(t, err)
			_, err = f.db.UpdateUserRoles(f.systemCtx, database.UpdateUserRolesParams{ID: user.ID, GrantedRoles: []string{role.Name}})
			require.NoError(t, err)
			before := endpoint.state(t)
			var sdkErr *codersdk.Error
			require.ErrorAs(t, endpoint.writeChanged(writer), &sdkErr)
			require.Equal(t, 404, sdkErr.StatusCode())
			testutil.TryReceive(f.ctx, t, f.completed)
			require.Equal(t, before, endpoint.state(t))
			require.Empty(t, f.auditLogs(t, tc.rt))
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
	for _, tc := range []struct {
		name string
		rt   database.ResourceType
	}{
		{"Organization", database.ResourceTypeChatOrganizationModelOverride},
		{"Personal", database.ResourceTypeChatUserModelOverride},
		{"Advisor", database.ResourceTypeChatOperationalSettings},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			barrier := &chatAuditReadBarrier{read: make(chan struct{}), resume: make(chan struct{}, 1)}
			countedPS := &chatAuditPubsub{Pubsub: ps}
			f := newChatAuditFixtureWithDB(t, pausedChatAuditRead{Store: db, barrier: barrier}, countedPS)
			defer close(barrier.resume)
			endpoint := newChatAuditEndpoint(t, f, db, tc.rt)
			before := endpoint.state(t)

			// A request to restore A reads A, then B commits before it writes.
			// Retrying must capture B as the baseline, not discard the reversal
			// as an identical PUT or export effects from the aborted attempt.
			barrier.active.Store(true)
			result := make(chan error, 1)
			go func() { result <- endpoint.writeInitial(f.client.Client) }()
			testutil.TryReceive(f.ctx, t, barrier.read)
			require.NoError(t, endpoint.writeChanged(f.client.Client))
			testutil.TryReceive(f.ctx, t, f.completed)
			barrier.resume <- struct{}{}
			require.NoError(t, testutil.TryReceive(f.ctx, t, result))
			testutil.TryReceive(f.ctx, t, f.completed)
			require.Equal(t, before, endpoint.state(t))

			logs := f.auditLogs(t, tc.rt)
			require.Len(t, logs, 2, "both the A-to-B write and B-to-A reversal must be audited")
			// Both writes can share an audit timestamp, so compare the diffs
			// without relying on the order of the returned rows.
			diffs := make([]audit.Map, 0, len(logs))
			for _, log := range logs {
				var diff audit.Map
				require.NoError(t, json.Unmarshal(log.AuditLog.Diff, &diff))
				diffs = append(diffs, diff)
			}
			require.ElementsMatch(t, []audit.Map{
				{endpoint.field: endpoint.change},
				{endpoint.field: {Old: endpoint.change.New, New: endpoint.change.Old}},
			}, diffs)
			if tc.rt == database.ResourceTypeChatOperationalSettings {
				require.EqualValues(t, 2, countedPS.advisorPublications.Load(), "an aborted attempt must not publish")
			} else {
				for _, log := range logs {
					require.Equal(t, endpoint.rowID, log.AuditLog.ResourceID)
				}
			}
		})
	}
}

func TestChatOrganizationModelOverrideConcurrentClear(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	barrier := &chatAuditReadBarrier{read: make(chan struct{}), resume: make(chan struct{}, 1)}
	f := newChatAuditFixtureWithDB(t, pausedChatAuditRead{Store: db, barrier: barrier}, ps)
	defer close(barrier.resume)
	const resourceType = database.ResourceTypeChatOrganizationModelOverride
	endpoint := newChatAuditEndpoint(t, f, db, resourceType)

	// Clear the old row after the set has read it, but before it writes.
	barrier.active.Store(true)
	result := make(chan error, 1)
	go func() { result <- endpoint.writeChanged(f.client.Client) }()
	testutil.TryReceive(f.ctx, t, barrier.read)
	_, err := f.client.UpdateOrganizationChatModelOverride(f.ctx, endpoint.orgID,
		codersdk.ChatModelOverrideContextAdvisor, codersdk.UpdateChatModelOverrideRequest{})
	require.NoError(t, err)
	testutil.TryReceive(f.ctx, t, f.completed)
	barrier.resume <- struct{}{}
	require.NoError(t, testutil.TryReceive(f.ctx, t, result))
	testutil.TryReceive(f.ctx, t, f.completed)

	saved := endpoint.state(t).(database.ChatOrganizationModelOverride)
	require.NotEqual(t, endpoint.rowID, saved.ID)
	type event struct {
		action database.AuditAction
		id     uuid.UUID
	}
	var events []event
	for _, log := range f.auditLogs(t, resourceType) {
		events = append(events, event{log.AuditLog.Action, log.AuditLog.ResourceID})
	}
	require.ElementsMatch(t, []event{
		{database.AuditActionDelete, endpoint.rowID},
		{database.AuditActionCreate, saved.ID},
	}, events)
}

//nolint:tparallel,paralleltest // Subtests share a completion channel.
func TestChatModelOverrideAudit(t *testing.T) {
	t.Parallel()

	f := newChatAuditFixture(t)
	model := dbgen.ChatModelConfig(t, f.db, database.ChatModelConfig{
		Options: json.RawMessage(`{"reasoning_effort":{"default":"medium","max":"high"}}`),
	})
	dbgen.AIProviderKey(t, f.db, database.AIProviderKey{ProviderID: model.AIProviderID.UUID})
	orgID := model.OrganizationID
	actor, err := f.client.User(f.ctx, "me")
	require.NoError(t, err)

	check := func(t *testing.T, log database.AuditLog, action database.AuditAction, status int, rowID uuid.UUID, target string, diff audit.Map) {
		t.Helper()
		require.Equal(t, action, log.Action)
		require.Equal(t, actor.ID, log.UserID)
		require.EqualValues(t, status, log.StatusCode)
		require.Equal(t, orgID, log.OrganizationID)
		require.Equal(t, rowID, log.ResourceID)
		require.Equal(t, target, log.ResourceTarget)
		requireChatAuditDiff(t, log, diff)
	}

	t.Run("Organization", func(t *testing.T) {
		const override = codersdk.ChatModelOverrideContextAdvisor
		write := func(req codersdk.UpdateChatModelOverrideRequest) {
			t.Helper()
			_, err := f.client.UpdateOrganizationChatModelOverride(f.ctx, orgID, override, req)
			require.NoError(t, err)
			testutil.TryReceive(f.ctx, t, f.completed)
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

		logs := f.auditLogs(t, database.ResourceTypeChatOrganizationModelOverride)
		require.Len(t, logs, 3)
		check(t, logs[2].AuditLog, database.AuditActionCreate, 200, row.ID, string(override), audit.Map{
			"model_config_id": {Old: "", New: model.ID.String()},
		})
		check(t, logs[1].AuditLog, database.AuditActionWrite, 200, row.ID, string(override), audit.Map{
			"reasoning_effort": {Old: "null", New: "high"},
		})
		check(t, logs[0].AuditLog, database.AuditActionDelete, 200, row.ID, string(override), audit.Map{
			"model_config_id":  {Old: model.ID.String(), New: ""},
			"reasoning_effort": {Old: "high", New: "null"},
		})
	})

	t.Run("Personal", func(t *testing.T) {
		_, member := coderdtest.CreateAnotherUser(t, f.client.Client, orgID)
		const override = codersdk.ChatPersonalModelOverrideContextGeneral
		write := func(req codersdk.UpdateUserChatPersonalModelOverrideRequest) {
			t.Helper()
			require.NoError(t, f.client.UpdateUserChatPersonalModelOverride(f.ctx, orgID, member.ID.String(), override, req))
			testutil.TryReceive(f.ctx, t, f.completed)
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

		logs := f.auditLogs(t, database.ResourceTypeChatUserModelOverride)
		require.Len(t, logs, 2)
		target := member.Username + "/" + string(override)
		check(t, logs[1].AuditLog, database.AuditActionCreate, 204, row.ID, target, audit.Map{
			"mode": {Old: "", New: "chat_default"},
		})
		check(t, logs[0].AuditLog, database.AuditActionWrite, 204, row.ID, target, audit.Map{
			"mode":             {Old: "chat_default", New: "model"},
			"model_config_id":  {Old: "null", New: model.ID.String()},
			"reasoning_effort": {Old: "null", New: "medium"},
		})
	})
}
