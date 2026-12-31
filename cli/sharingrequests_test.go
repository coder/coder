package cli_test

import (
	"bytes"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestSharingRequests(t *testing.T) {
	t.Parallel()

	dv := coderdtest.DeploymentValues(t)
	dv.Experiments = []string{string(codersdk.ExperimentWorkspaceAccessRequests)}
	client, db := coderdtest.NewWithDatabase(t, &coderdtest.Options{DeploymentValues: dv})
	first := coderdtest.CreateFirstUser(t, client)
	adminClient, admin := coderdtest.CreateAnotherUser(t, client, first.OrganizationID, rbac.RoleOwner())
	ownerClient, owner := coderdtest.CreateAnotherUser(t, client, first.OrganizationID)
	workspace := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OwnerID:        owner.ID,
		OrganizationID: first.OrganizationID,
	}).Do().Workspace

	run := func(as *codersdk.Client, args ...string) string {
		t.Helper()
		inv, root := clitest.New(t, args...)
		clitest.SetupConfig(t, as, root)
		out := new(bytes.Buffer)
		inv.Stdout = out
		require.NoError(t, inv.WithContext(testutil.Context(t, testutil.WaitMedium)).Run())
		return out.String()
	}

	out := run(adminClient, "sharing", "request", owner.Username+"/"+workspace.Name, "--reason", "Build 42 is stuck.", "--duration", "30m")
	require.Contains(t, out, "waiting")
	require.Contains(t, out, "Build 42 is stuck.")

	ctx := testutil.Context(t, testutil.WaitMedium)
	requests, err := codersdk.NewExperimentalClient(ownerClient).WorkspaceAccessRequests(ctx)
	require.NoError(t, err)
	require.Len(t, requests, 1)

	out = run(ownerClient, "sharing", "requests")
	require.Contains(t, out, requests[0].ID.String())
	require.Contains(t, out, admin.Username)

	out = run(ownerClient, "sharing", "accept", requests[0].ID.String())
	require.Contains(t, out, "accepted")

	out = run(ownerClient, "sharing", "status", workspace.Name)
	require.Contains(t, out, admin.Username)
	require.Contains(t, out, "EXPIRES")

	acl, err := ownerClient.WorkspaceACL(ctx, workspace.ID)
	require.NoError(t, err)
	require.Len(t, acl.Users, 1)
	require.NotNil(t, acl.Users[0].ExpiresAt)
	require.WithinDuration(t, time.Now().Add(30*time.Minute), *acl.Users[0].ExpiresAt, time.Minute)
}

func TestSharingAddExpiresIn(t *testing.T) {
	t.Parallel()

	dv := coderdtest.DeploymentValues(t)
	dv.Experiments = []string{string(codersdk.ExperimentWorkspaceAccessRequests)}
	client, db := coderdtest.NewWithDatabase(t, &coderdtest.Options{DeploymentValues: dv})
	first := coderdtest.CreateFirstUser(t, client)
	ownerClient, owner := coderdtest.CreateAnotherUser(t, client, first.OrganizationID)
	_, other := coderdtest.CreateAnotherUser(t, client, first.OrganizationID)
	workspace := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OwnerID:        owner.ID,
		OrganizationID: first.OrganizationID,
	}).Do().Workspace

	ctx := testutil.Context(t, testutil.WaitMedium)
	inv, root := clitest.New(t, "sharing", "add", workspace.Name, "--user", other.Username, "--expires-in", "45m")
	clitest.SetupConfig(t, ownerClient, root)
	out := new(bytes.Buffer)
	inv.Stdout = out
	require.NoError(t, inv.WithContext(ctx).Run())
	require.Contains(t, out.String(), "EXPIRES")

	acl, err := ownerClient.WorkspaceACL(ctx, workspace.ID)
	require.NoError(t, err)
	require.Len(t, acl.Users, 1)
	require.NotNil(t, acl.Users[0].ExpiresAt)
	require.WithinDuration(t, time.Now().Add(45*time.Minute), *acl.Users[0].ExpiresAt, time.Minute)
}

// A refusal names the user the way the caller typed it. The API names
// users by ID.
func TestSharingAddExpiresInOverMaximum(t *testing.T) {
	t.Parallel()

	dv := coderdtest.DeploymentValues(t)
	dv.Experiments = []string{string(codersdk.ExperimentWorkspaceAccessRequests)}
	client, db := coderdtest.NewWithDatabase(t, &coderdtest.Options{DeploymentValues: dv})
	first := coderdtest.CreateFirstUser(t, client)
	ownerClient, owner := coderdtest.CreateAnotherUser(t, client, first.OrganizationID)
	_, other := coderdtest.CreateAnotherUser(t, client, first.OrganizationID)
	workspace := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OwnerID:        owner.ID,
		OrganizationID: first.OrganizationID,
	}).Do().Workspace

	ctx := testutil.Context(t, testutil.WaitMedium)
	inv, root := clitest.New(t, "sharing", "add", workspace.Name, "--user", other.Username, "--expires-in", "3h")
	clitest.SetupConfig(t, ownerClient, root)
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "The duration for user "+other.Username+" is longer than the maximum of 2 hours.")
	require.NotContains(t, err.Error(), other.ID.String())

	acl, err := ownerClient.WorkspaceACL(ctx, workspace.ID)
	require.NoError(t, err)
	require.Empty(t, acl.Users)
}

// A share list with no end time prints the same columns as before the
// end time existed, so scripts that read the table keep working.
func TestSharingStatusHidesExpiresWithoutEndTime(t *testing.T) {
	t.Parallel()

	client, db := coderdtest.NewWithDatabase(t, nil)
	first := coderdtest.CreateFirstUser(t, client)
	ownerClient, owner := coderdtest.CreateAnotherUser(t, client, first.OrganizationID)
	_, other := coderdtest.CreateAnotherUser(t, client, first.OrganizationID)
	workspace := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OwnerID:        owner.ID,
		OrganizationID: first.OrganizationID,
	}).Do().Workspace

	ctx := testutil.Context(t, testutil.WaitMedium)
	for _, args := range [][]string{
		{"sharing", "add", workspace.Name, "--user", other.Username},
		{"sharing", "status", workspace.Name},
		{"sharing", "remove", workspace.Name, "--user", other.Username},
	} {
		inv, root := clitest.New(t, args...)
		clitest.SetupConfig(t, ownerClient, root)
		out := new(bytes.Buffer)
		inv.Stdout = out
		require.NoError(t, inv.WithContext(ctx).Run())
		// Removing the only entry leaves no rows, so no table is printed.
		if args[1] != "remove" {
			require.Contains(t, out.String(), "ROLE", args[1])
		}
		require.NotContains(t, out.String(), "EXPIRES", args[1])
	}
}
