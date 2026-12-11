package coderd_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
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
		sched, err := member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{
			AutostartSchedule: cron,
			TTLMillis:         &ttl,
		})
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
		sched, err = member.UpdateUserDefaultWorkspaceSchedule(ctx, codersdk.Me, codersdk.UpdateUserDefaultWorkspaceScheduleRequest{
			AutostartSchedule: "0 9 * * 1-5",
		})
		require.NoError(t, err)
		require.Equal(t, "CRON_TZ=UTC 0 9 * * 1-5", sched.AutostartSchedule)

		for field, req := range map[string]codersdk.UpdateUserDefaultWorkspaceScheduleRequest{
			"autostart_schedule": {AutostartSchedule: "not a cron"},
			"ttl_ms":             {TTLMillis: ptr.Ref(time.Second.Milliseconds())},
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
