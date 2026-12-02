package coderd_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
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
