package coderd_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestUserDefaultWorkspaceSchedule(t *testing.T) {
	t.Parallel()

	t.Run("RoundTrip", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, nil)
		owner := coderdtest.CreateFirstUser(t, client)
		member, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
		ctx := testutil.Context(t, testutil.WaitShort)

		sched, err := member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
		require.NoError(t, err)
		require.False(t, sched.Set)
		require.Empty(t, sched.LinkedWorkspaceIDs)
		const cron = "CRON_TZ=America/Chicago 0 9 * * 1-5"
		// Sub-minute precision is truncated, like a workspace TTL.
		ttl := (8*time.Hour + 30*time.Second).Milliseconds()
		sched, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{
			AutostartSchedule: cron,
			TTLMillis:         &ttl,
		})
		require.NoError(t, err)
		require.True(t, sched.Set)
		require.Equal(t, cron, sched.AutostartSchedule)
		require.Equal(t, ptr.Ref((8 * time.Hour).Milliseconds()), sched.TTLMillis)

		// Both off: no autostart, and the template's default TTL.
		sched, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{})
		require.NoError(t, err)
		require.True(t, sched.Set)
		require.Empty(t, sched.AutostartSchedule)
		require.Nil(t, sched.TTLMillis)
		got, err := member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
		require.NoError(t, err)
		require.Equal(t, sched, got)
	})

	t.Run("Invalid", func(t *testing.T) {
		t.Parallel()
		client := coderdtest.New(t, nil)
		_ = coderdtest.CreateFirstUser(t, client)

		for _, tc := range []struct {
			name  string
			req   codersdk.UpdateUserDefaultWorkspaceScheduleRequest
			field string
		}{
			{
				name:  "Cron",
				req:   codersdk.UpdateUserDefaultWorkspaceScheduleRequest{AutostartSchedule: "not a cron"},
				field: "autostart_schedule",
			},
			{
				name:  "TTLTooShort",
				req:   codersdk.UpdateUserDefaultWorkspaceScheduleRequest{TTLMillis: ptr.Ref(time.Second.Milliseconds())},
				field: "ttl_ms",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitShort)
				_, err := client.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, tc.req)
				var apiErr *codersdk.Error
				require.ErrorAs(t, err, &apiErr)
				require.Equal(t, http.StatusBadRequest, apiErr.StatusCode())
				require.Len(t, apiErr.Validations, 1)
				require.Equal(t, tc.field, apiErr.Validations[0].Field)
			})
		}
	})
}

func TestUserDefaultWorkspaceScheduleLinks(t *testing.T) {
	t.Parallel()

	client, db := coderdtest.NewWithDatabase(t, nil)
	owner := coderdtest.CreateFirstUser(t, client)
	member, user := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	ctx := testutil.Context(t, testutil.WaitMedium)
	newWorkspace := func() codersdk.Workspace {
		ws := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OrganizationID: owner.OrganizationID,
			OwnerID:        user.ID,
		}).Do().Workspace
		got, err := member.Workspace(ctx, ws.ID)
		require.NoError(t, err)
		return got
	}
	followed, excluded, later := newWorkspace(), newWorkspace(), newWorkspace()

	// Linking needs a saved default.
	err := member.LinkWorkspaceToDefaultSchedule(ctx, later.ID)
	var apiErr *codersdk.Error
	require.ErrorAs(t, err, &apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode())

	cron := "CRON_TZ=UTC 0 9 * * 1-5"
	sched, err := member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{
		AutostartSchedule:         cron,
		TTLMillis:                 ptr.Ref(time.Hour.Milliseconds()),
		ApplyToExistingWorkspaces: true,
		ExcludedWorkspaceIDs:      []uuid.UUID{excluded.ID},
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{followed.ID, later.ID}, sched.LinkedWorkspaceIDs)
	requireSchedule := func(id uuid.UUID, cron *string, ttl *int64) {
		t.Helper()
		ws, err := member.Workspace(ctx, id)
		require.NoError(t, err)
		require.Equal(t, cron, ws.AutostartSchedule)
		require.Equal(t, ttl, ws.TTLMillis)
	}
	requireSchedule(followed.ID, &cron, ptr.Ref(time.Hour.Milliseconds()))
	requireSchedule(excluded.ID, excluded.AutostartSchedule, excluded.TTLMillis)

	// A schedule set on the workspace itself unlinks it.
	require.NoError(t, member.UpdateWorkspaceAutostart(ctx, later.ID, codersdk.UpdateWorkspaceAutostartRequest{}))

	// Saving again rewrites linked workspaces only. No TTL means the
	// template default.
	cron = "CRON_TZ=UTC 30 7 * * 1-6"
	sched, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{
		AutostartSchedule: cron,
	})
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{followed.ID}, sched.LinkedWorkspaceIDs)
	tpl, err := member.Template(ctx, followed.TemplateID)
	require.NoError(t, err)
	templateTTL := ptr.Ref(tpl.DefaultTTLMillis)
	requireSchedule(followed.ID, &cron, templateTTL)
	requireSchedule(later.ID, nil, ptr.Ref(time.Hour.Milliseconds()))

	require.NoError(t, member.LinkWorkspaceToDefaultSchedule(ctx, excluded.ID))
	requireSchedule(excluded.ID, &cron, templateTTL)
}

func TestCreateWorkspaceFollowsDefaultSchedule(t *testing.T) {
	t.Parallel()

	client := coderdtest.New(t, &coderdtest.Options{IncludeProvisionerDaemon: true})
	owner := coderdtest.CreateFirstUser(t, client)
	member, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	version := coderdtest.CreateTemplateVersion(t, client, owner.OrganizationID, nil)
	template := coderdtest.CreateTemplate(t, client, owner.OrganizationID, version.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	ctx := testutil.Context(t, testutil.WaitLong)

	cron := "CRON_TZ=UTC 0 9 * * 1-5"
	ttl := ptr.Ref(2 * time.Hour.Milliseconds())
	_, err := member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{
		AutostartSchedule: cron,
		TTLMillis:         ttl,
	})
	require.NoError(t, err)

	// No schedule in the request: the workspace follows the default.
	ws, err := member.CreateWorkspace(ctx, owner.OrganizationID, codersdk.Me, codersdk.CreateWorkspaceRequest{
		TemplateID: template.ID,
		Name:       "follows",
	})
	require.NoError(t, err)
	require.Equal(t, &cron, ws.AutostartSchedule)
	require.Equal(t, ttl, ws.TTLMillis)

	// A schedule in the request wins, and the workspace is not linked.
	custom, err := member.CreateWorkspace(ctx, owner.OrganizationID, codersdk.Me, codersdk.CreateWorkspaceRequest{
		TemplateID: template.ID,
		Name:       "custom",
		TTLMillis:  ptr.Ref(time.Hour.Milliseconds()),
	})
	require.NoError(t, err)
	require.Nil(t, custom.AutostartSchedule)

	sched, err := member.UserDefaultWorkspaceSchedule(ctx, codersdk.Me)
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{ws.ID}, sched.LinkedWorkspaceIDs)
}
