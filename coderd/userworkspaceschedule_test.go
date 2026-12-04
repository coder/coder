package coderd_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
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
}
