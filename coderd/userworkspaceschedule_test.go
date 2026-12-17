package coderd_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestUserDefaultWorkspaceSchedule(t *testing.T) {
	t.Parallel()

	t.Run("Unset", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, nil)
		owner := coderdtest.CreateFirstUser(t, client)
		member, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
		ctx := testutil.Context(t, testutil.WaitShort)

		sched, err := member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, codersdk.UserDefaultWorkspaceSchedule{}, sched)
	})

	t.Run("Update", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, nil)
		owner := coderdtest.CreateFirstUser(t, client)
		member, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
		ctx := testutil.Context(t, testutil.WaitShort)

		const cron = "CRON_TZ=America/Chicago 0 9 * * 1-5"
		// Sub-minute precision is truncated, like a workspace TTL.
		ttl := (8*time.Hour + 30*time.Second).Milliseconds()
		sched, err := member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{UserDefaultWorkspaceSchedule: codersdk.UserDefaultWorkspaceSchedule{
			AutostartSchedule: cron,
			TTLMillis:         &ttl,
		}})
		require.NoError(t, err)
		require.Equal(t, cron, sched.AutostartSchedule)
		require.Equal(t, ptr.Ref((8 * time.Hour).Milliseconds()), sched.TTLMillis)
		got, err := member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, sched, got)

		// A null body is rejected instead of clearing the default.
		res, err := member.Request(ctx, http.MethodPut, "/api/v2/users/me/workspace-schedule", json.RawMessage("null"))
		require.NoError(t, err)
		_ = res.Body.Close()
		require.Equal(t, http.StatusBadRequest, res.StatusCode)
		got, err = member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, sched, got)

		// Both off clears the default.
		sched, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{})
		require.NoError(t, err)
		require.Equal(t, codersdk.UserDefaultWorkspaceSchedule{}, sched)
		got, err = member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, sched, got)

		// A schedule without a timezone runs in UTC, so it is saved with one.
		sched, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{UserDefaultWorkspaceSchedule: codersdk.UserDefaultWorkspaceSchedule{
			AutostartSchedule: "0 9 * * 1-5",
		}})
		require.NoError(t, err)
		require.Equal(t, "CRON_TZ=UTC 0 9 * * 1-5", sched.AutostartSchedule)

		for field, req := range map[string]codersdk.UpdateUserDefaultWorkspaceScheduleRequest{
			"autostart_schedule": {UserDefaultWorkspaceSchedule: codersdk.UserDefaultWorkspaceSchedule{AutostartSchedule: "not a cron"}},
			"ttl_ms":             {UserDefaultWorkspaceSchedule: codersdk.UserDefaultWorkspaceSchedule{TTLMillis: ptr.Ref(time.Second.Milliseconds())}},
		} {
			_, err := member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, req)
			var apiErr *codersdk.Error
			require.ErrorAs(t, err, &apiErr)
			require.Equal(t, http.StatusBadRequest, apiErr.StatusCode())
			require.Len(t, apiErr.Validations, 1)
			require.Equal(t, field, apiErr.Validations[0].Field)
		}
	})

	// Template admins can read users, but not read or update their personal
	// settings.
	t.Run("Forbidden", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, nil)
		owner := coderdtest.CreateFirstUser(t, client)
		templateAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.RoleTemplateAdmin())
		_, member := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
		ctx := testutil.Context(t, testutil.WaitShort)

		_, err := templateAdmin.UserDefaultWorkspaceSchedule(ctx, member.ID.String())
		var apiErr *codersdk.Error
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, http.StatusForbidden, apiErr.StatusCode())

		_, err = templateAdmin.UpdateUserDefaultWorkspaceSchedule(ctx, member.ID.String(), codersdk.UpdateUserDefaultWorkspaceScheduleRequest{})
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, http.StatusForbidden, apiErr.StatusCode())
	})
}

func TestCreateWorkspaceUsesDefaultSchedule(t *testing.T) {
	t.Parallel()

	client := coderdtest.New(t, &coderdtest.Options{IncludeProvisionerDaemon: true})
	owner := coderdtest.CreateFirstUser(t, client)
	member, memberUser := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	orgAdmin, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.ScopedRoleOrgAdmin(owner.OrganizationID))
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	ctx := testutil.Context(t, testutil.WaitLong)

	cron := "CRON_TZ=UTC 0 9 * * 1-5"
	ttl := ptr.Ref(2 * time.Hour.Milliseconds())
	_, err := member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{UserDefaultWorkspaceSchedule: codersdk.UserDefaultWorkspaceSchedule{
		AutostartSchedule: cron,
		TTLMillis:         ttl,
	}})
	require.NoError(t, err)

	// No schedule in the request: the workspace gets the default, also when
	// an org admin, who cannot read the member's default, creates it for them.
	for _, c := range []*codersdk.Client{member, orgAdmin} {
		ws, err := c.CreateWorkspace(ctx, owner.OrganizationID, memberUser.ID.String(), codersdk.CreateWorkspaceRequest{
			TemplateID: template.ID,
			Name:       testutil.GetRandomNameHyphenated(t),
		})
		require.NoError(t, err)
		require.Equal(t, &cron, ws.AutostartSchedule)
		require.Equal(t, ttl, ws.TTLMillis)
		require.NotNil(t, ws.NextStartAt)
	}

	// A schedule in the request replaces the whole default.
	custom, err := member.CreateWorkspace(ctx, owner.OrganizationID, codersdk.Me, codersdk.CreateWorkspaceRequest{
		TemplateID: template.ID,
		Name:       "custom",
		TTLMillis:  ptr.Ref(time.Hour.Milliseconds()),
	})
	require.NoError(t, err)
	require.Nil(t, custom.AutostartSchedule)
	require.Equal(t, ptr.Ref(time.Hour.Milliseconds()), custom.TTLMillis)
}

func TestApplyDefaultScheduleToExistingWorkspaces(t *testing.T) {
	t.Parallel()

	auditor := audit.NewMock()
	client := coderdtest.New(t, &coderdtest.Options{IncludeProvisionerDaemon: true, Auditor: auditor})
	owner := coderdtest.CreateFirstUser(t, client)
	member, memberUser := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	// Both workspaces start on coderdtest's default schedule.
	applied := coderdtest.CreateWorkspace(t, member, template.ID)
	excluded := coderdtest.CreateWorkspace(t, member, template.ID)
	ctx := testutil.Context(t, testutil.WaitLong)

	cron := "CRON_TZ=UTC 0 7 * * 1-5"
	req := codersdk.UpdateUserDefaultWorkspaceScheduleRequest{UserDefaultWorkspaceSchedule: codersdk.UserDefaultWorkspaceSchedule{AutostartSchedule: cron, TTLMillis: ptr.Ref(2 * time.Hour.Milliseconds())}}
	// Without the flag, existing workspaces keep their schedule.
	_, err := member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, req)
	require.NoError(t, err)
	got, err := member.Workspace(ctx, applied.ID)
	require.NoError(t, err)
	require.Equal(t, applied.AutostartSchedule, got.AutostartSchedule)

	auditor.ResetLogs()
	req.ApplyToExistingWorkspaces = true
	req.ExcludedWorkspaceIDs = []uuid.UUID{excluded.ID}
	// Only the member can apply their default, so an admin is refused and
	// nothing is saved.
	_, err = client.UpdateUserDefaultWorkspaceSchedule(ctx, memberUser.ID.String(), req)
	var sdkErr *codersdk.Error
	require.ErrorAs(t, err, &sdkErr)
	require.Equal(t, http.StatusForbidden, sdkErr.StatusCode())
	saved, err := member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
	require.NoError(t, err)
	require.False(t, saved.ApplyToExistingWorkspaces)

	_, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, req)
	require.NoError(t, err)
	saved, err = member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
	require.NoError(t, err)
	require.True(t, saved.ApplyToExistingWorkspaces)
	require.Equal(t, req.ExcludedWorkspaceIDs, saved.ExcludedWorkspaceIDs)

	got, err = member.Workspace(ctx, applied.ID)
	require.NoError(t, err)
	require.Equal(t, &cron, got.AutostartSchedule)
	require.Equal(t, req.TTLMillis, got.TTLMillis)
	got, err = member.Workspace(ctx, excluded.ID)
	require.NoError(t, err)
	require.Equal(t, excluded.AutostartSchedule, got.AutostartSchedule)
	require.Equal(t, excluded.TTLMillis, got.TTLMillis)

	require.True(t, auditor.Contains(t, database.AuditLog{
		ResourceID: applied.ID,
		Action:     database.AuditActionWrite,
	}))
	require.False(t, auditor.Contains(t, database.AuditLog{ResourceID: excluded.ID}))
}

func TestApplyDefaultScheduleKeepsPendingStart(t *testing.T) {
	t.Parallel()

	client, db := coderdtest.NewWithDatabase(t, &coderdtest.Options{IncludeProvisionerDaemon: true})
	owner := coderdtest.CreateFirstUser(t, client)
	member, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	weekdays := "CRON_TZ=UTC 0 9 * * 1-5"
	workspace := coderdtest.CreateWorkspace(t, member, template.ID, func(cwr *codersdk.CreateWorkspaceRequest) {
		cwr.AutostartSchedule = &weekdays
	})
	// The finished build sets next_start_at, so wait for it before setting a
	// pending start.
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, member, workspace.LatestBuild.ID)
	ctx := testutil.Context(t, testutil.WaitLong)
	// A start that is due, but the lifecycle executor has not run it yet.
	due := dbtime.Now().Add(-time.Minute)
	err := db.UpdateWorkspaceNextStartAt(dbauthz.AsSystemRestricted(ctx), database.UpdateWorkspaceNextStartAtParams{
		ID:          workspace.ID,
		NextStartAt: sql.NullTime{Valid: true, Time: due},
	})
	require.NoError(t, err)

	// Only the TTL changes, so the pending start stays.
	_, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{UserDefaultWorkspaceSchedule: codersdk.UserDefaultWorkspaceSchedule{
		AutostartSchedule:         weekdays,
		TTLMillis:                 ptr.Ref(3 * time.Hour.Milliseconds()),
		ApplyToExistingWorkspaces: true,
	}})
	require.NoError(t, err)
	got, err := member.Workspace(ctx, workspace.ID)
	require.NoError(t, err)
	require.WithinDuration(t, due, *got.NextStartAt, time.Second)
}

func TestApplyDefaultScheduleAuditsSavedDormantWorkspace(t *testing.T) {
	t.Parallel()

	// Record the next start each workspace audit log shows.
	auditor := audit.NewMockWithDiffFn(func(_, newVal any) audit.Map {
		ws, ok := newVal.(database.WorkspaceTable)
		if !ok {
			return audit.Map{}
		}
		return audit.Map{"next_start_at": {New: ws.NextStartAt.Valid}}
	})
	client := coderdtest.New(t, &coderdtest.Options{IncludeProvisionerDaemon: true, Auditor: auditor})
	owner := coderdtest.CreateFirstUser(t, client)
	member, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	workspace := coderdtest.CreateWorkspace(t, member, template.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, member, workspace.LatestBuild.ID)
	ctx := testutil.Context(t, testutil.WaitLong)
	err := member.UpdateWorkspaceDormancy(ctx, workspace.ID, codersdk.UpdateWorkspaceDormancy{Dormant: true})
	require.NoError(t, err)

	auditor.ResetLogs()
	_, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{UserDefaultWorkspaceSchedule: codersdk.UserDefaultWorkspaceSchedule{
		AutostartSchedule:         "CRON_TZ=UTC 0 7 * * 1-5",
		ApplyToExistingWorkspaces: true,
	}})
	require.NoError(t, err)

	// The database clears the next start of a dormant workspace, and the
	// audit log matches the saved workspace.
	got, err := member.Workspace(ctx, workspace.ID)
	require.NoError(t, err)
	require.Nil(t, got.NextStartAt)
	var found bool
	for _, log := range auditor.AuditLogs() {
		if log.ResourceID != workspace.ID {
			continue
		}
		found = true
		var diff audit.Map
		require.NoError(t, json.Unmarshal(log.Diff, &diff))
		require.Equal(t, false, diff["next_start_at"].New)
	}
	require.True(t, found)
}
