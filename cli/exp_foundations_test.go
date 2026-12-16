package cli_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// foundationsCLI is a deployment with the foundations experiment on, whose
// commands a template admin of the organization runs.
type foundationsCLI struct {
	orgID uuid.UUID
	// admin is the template admin.
	admin *codersdk.Client
	// sdk is the experimental client of the template admin.
	sdk *codersdk.ExperimentalClient
}

func newFoundationsCLI(t *testing.T) *foundationsCLI {
	t.Helper()
	ownerClient := coderdtest.New(t, &coderdtest.Options{
		DeploymentValues: coderdtest.DeploymentValues(t, func(v *codersdk.DeploymentValues) {
			v.Experiments = []string{string(codersdk.ExperimentFoundations)}
		}),
	})
	owner := coderdtest.CreateFirstUser(t, ownerClient)
	admin, _ := coderdtest.CreateAnotherUser(t, ownerClient, owner.OrganizationID, rbac.ScopedRoleOrgTemplateAdmin(owner.OrganizationID))
	return &foundationsCLI{
		orgID: owner.OrganizationID,
		admin: admin,
		sdk:   codersdk.NewExperimentalClient(admin),
	}
}

// run runs coder exp foundations with the arguments as the template admin,
// and returns what the command wrote to stdout and to stderr.
func (f *foundationsCLI) run(t *testing.T, args ...string) (stdout string, stderr string, err error) {
	t.Helper()
	inv, root := clitest.New(t, append([]string{"exp", "foundations"}, args...)...)
	clitest.SetupConfig(t, f.admin, root)
	var outBuf, errBuf bytes.Buffer
	inv.Stdout = &outBuf
	inv.Stderr = &errBuf
	err = inv.WithContext(testutil.Context(t, testutil.WaitLong)).Run()
	return outBuf.String(), errBuf.String(), err
}

// tableRow returns the fields of the line of a table that starts with the
// name, or fails the test.
func tableRow(t *testing.T, table string, name string) []string {
	t.Helper()
	for _, line := range strings.Split(table, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[0] == name {
			return fields
		}
	}
	require.FailNowf(t, "no row in the table", "row %q in:\n%s", name, table)
	return nil
}

func TestExpFoundationsCreate(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)
	name := testutil.GetRandomNameHyphenated(t)

	stdout, _, err := f.run(t, "create", name,
		"--display-name", "Network",
		"--description", "The shared network.",
		"--icon", "/icon/network.svg",
		"--provisioner-tag", "region=eu",
		"--provisioner-tag", "pool=infra",
	)
	require.NoError(t, err)
	assert.Equal(t, "Foundation \""+name+"\" created.\n", stdout)

	foundation, err := f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, name)
	require.NoError(t, err)
	assert.Equal(t, "Network", foundation.DisplayName)
	assert.Equal(t, "The shared network.", foundation.Description)
	assert.Equal(t, "/icon/network.svg", foundation.Icon)
	assert.Equal(t, map[string]string{"region": "eu", "pool": "infra"}, foundation.ProvisionerTags)
}

func TestExpFoundationsList(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	protected, err := f.sdk.CreateFoundation(ctx, f.orgID, codersdk.CreateFoundationRequest{Name: testutil.GetRandomNameHyphenated(t)})
	require.NoError(t, err)
	unprotected, err := f.sdk.CreateFoundation(ctx, f.orgID, codersdk.CreateFoundationRequest{Name: testutil.GetRandomNameHyphenated(t)})
	require.NoError(t, err)
	unprotected, err = f.sdk.UpdateFoundation(ctx, f.orgID, unprotected.Name, codersdk.UpdateFoundationRequest{PreventDestroyWithWorkspaces: ptr.Ref(false)})
	require.NoError(t, err)

	t.Run("Table", func(t *testing.T) {
		t.Parallel()
		stdout, _, err := f.run(t, "list")
		require.NoError(t, err)
		header := strings.Fields(strings.SplitN(stdout, "\n", 2)[0])
		assert.Equal(t, []string{"NAME", "STATUS", "DESTROY", "PROTECTION", "LAST", "UPDATED"}, header)
		assert.Equal(t, []string{protected.Name, "never_applied", "on"}, tableRow(t, stdout, protected.Name)[:3])
		assert.Equal(t, []string{unprotected.Name, "never_applied", "off"}, tableRow(t, stdout, unprotected.Name)[:3])
	})

	t.Run("JSON", func(t *testing.T) {
		t.Parallel()
		stdout, _, err := f.run(t, "list", "-o", "json")
		require.NoError(t, err)
		var foundations []codersdk.Foundation
		require.NoError(t, json.Unmarshal([]byte(stdout), &foundations))
		ids := make([]uuid.UUID, 0, len(foundations))
		for _, foundation := range foundations {
			ids = append(ids, foundation.ID)
		}
		assert.ElementsMatch(t, []uuid.UUID{protected.ID, unprotected.ID}, ids)
	})
}

// With no foundation, the table form prints a hint to stderr, and the JSON
// form an empty list.
func TestExpFoundationsListNone(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)

	stdout, stderr, err := f.run(t, "list")
	require.NoError(t, err)
	assert.Empty(t, stdout)
	assert.Contains(t, stderr, "No foundations found.")

	stdout, stderr, err = f.run(t, "list", "-o", "json")
	require.NoError(t, err)
	assert.JSONEq(t, "[]", stdout)
	assert.Empty(t, stderr)
}
