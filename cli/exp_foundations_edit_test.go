package cli_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// foundationEchoState is a Terraform state file with the lineage, the
// serial and the number of managed resources.
func foundationEchoState(t *testing.T, lineage string, serial int, managed int) []byte {
	t.Helper()
	resources := make([]map[string]any, 0, managed)
	for i := range managed {
		resources = append(resources, map[string]any{"mode": "managed", "type": "terraform_data", "name": fmt.Sprintf("network%d", i)})
	}
	state, err := json.Marshal(map[string]any{
		"version":   4,
		"serial":    serial,
		"lineage":   lineage,
		"resources": resources,
	})
	require.NoError(t, err)
	return state
}

// insertFoundationBuild inserts a version of the foundation and a build of
// that version, whose job is the given one with the build in its input.
func (f *foundationsCLI) insertFoundationBuild(t *testing.T, foundation codersdk.Foundation, build database.FoundationBuildTable, job database.ProvisionerJob) {
	t.Helper()
	file := dbgen.File(t, f.db, database.File{CreatedBy: f.ownerID, Hash: uuid.NewString()})
	version := dbgen.FoundationVersion(t, f.db, database.FoundationVersion{
		FoundationID: foundation.ID,
		FileID:       file.ID,
		CreatedBy:    f.ownerID,
	})
	build.ID = uuid.New()
	input, err := json.Marshal(map[string]string{"foundation_build_id": build.ID.String()})
	require.NoError(t, err)
	job.OrganizationID = f.orgID
	job.InitiatorID = f.ownerID
	job.Type = database.ProvisionerJobTypeFoundationBuild
	job.Input = input
	build.JobID = dbgen.ProvisionerJob(t, f.db, nil, job).ID
	build.FoundationID = foundation.ID
	build.FoundationVersionID = version.ID
	build.InitiatorID = f.ownerID
	dbgen.FoundationBuild(t, f.db, build)
}

// withManagedResourceState gives the foundation a Plan that holds a state
// with one managed resource, as a state push does.
func (f *foundationsCLI) withManagedResourceState(t *testing.T, foundation codersdk.Foundation) {
	t.Helper()
	f.insertFoundationBuild(t, foundation, database.FoundationBuildTable{
		ProvisionerState: foundationEchoState(t, uuid.NewString(), 1, 1),
	}, database.ProvisionerJob{})
}

func TestExpFoundationsEdit(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)

	t.Run("OnlyFlagsGiven", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{
			Description:     "The shared network.",
			ProvisionerTags: map[string]string{"region": "eu"},
		})
		newName := testutil.GetRandomNameHyphenated(t)

		stdout, stderr, err := f.run(t, "edit", foundation.Name, "--name", newName)
		require.NoError(t, err)
		assert.Equal(t, "Foundation \""+newName+"\" updated.\n", stdout)
		assert.Empty(t, stderr)

		edited, err := f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String())
		require.NoError(t, err)
		assert.Equal(t, newName, edited.Name)
		assert.Equal(t, "The shared network.", edited.Description)
		assert.Equal(t, map[string]string{"region": "eu"}, edited.ProvisionerTags)
		assert.True(t, edited.PreventDestroyWithWorkspaces)
	})

	t.Run("ProvisionerTags", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{
			ProvisionerTags: map[string]string{"region": "eu"},
		})

		_, _, err := f.run(t, "edit", foundation.Name, "--provisioner-tag", "pool=infra")
		require.NoError(t, err)
		edited, err := f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String())
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"pool": "infra"}, edited.ProvisionerTags)

		// An empty value is no tag at all, not a removal.
		_, _, err = f.run(t, "edit", foundation.Name, "--provisioner-tag=")
		require.ErrorContains(t, err, "--provisioner-tag=-")

		_, _, err = f.run(t, "edit", foundation.Name, "--provisioner-tag=-")
		require.NoError(t, err)
		edited, err = f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String())
		require.NoError(t, err)
		assert.Empty(t, edited.ProvisionerTags)
	})

	t.Run("DestroyProtectionOff", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})

		_, stderr, err := f.run(t, "edit", foundation.Name, "--destroy-protection=false")
		require.NoError(t, err)
		assert.Contains(t, stderr, "Destroy protection is off for foundation \""+foundation.Name+"\".")
		edited, err := f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String())
		require.NoError(t, err)
		assert.False(t, edited.PreventDestroyWithWorkspaces)
	})

	t.Run("NoFlag", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})

		_, _, err := f.run(t, "edit", foundation.Name)
		require.ErrorContains(t, err, "at least one flag")
		unchanged, err := f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String())
		require.NoError(t, err)
		assert.Equal(t, foundation.UpdatedAt, unchanged.UpdatedAt)
	})
}

func TestExpFoundationsDelete(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)

	// requireDeleted fails the test unless the foundation is gone.
	requireDeleted := func(t *testing.T, id uuid.UUID, deleted bool) {
		t.Helper()
		_, err := f.sdk.Foundation(testutil.Context(t, testutil.WaitShort), f.orgID, id.String())
		if !deleted {
			require.NoError(t, err)
			return
		}
		var sdkErr *codersdk.Error
		require.ErrorAs(t, err, &sdkErr)
		require.Equal(t, http.StatusNotFound, sdkErr.StatusCode())
	}

	t.Run("Yes", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})

		stdout, _, err := f.run(t, "delete", foundation.Name, "--yes")
		require.NoError(t, err)
		assert.Contains(t, stdout, "Foundation \""+foundation.Name+"\" deleted.")
		requireDeleted(t, foundation.ID, true)
	})

	t.Run("EmptyAnswerKeepsIt", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})

		_, err := f.runAnswering(t, "Delete foundation", "", "delete", foundation.Name)
		require.ErrorIs(t, err, cliui.ErrCanceled)
		requireDeleted(t, foundation.ID, false)
	})

	t.Run("ClosedStdin", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})

		_, _, err := f.run(t, "delete", foundation.Name)
		require.ErrorContains(t, err, "no answer on stdin; pass --yes")
		requireDeleted(t, foundation.ID, false)
	})

	t.Run("Orphan", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
		f.withManagedResourceState(t, foundation)

		_, _, err := f.run(t, "delete", foundation.Name, "--yes")
		require.ErrorContains(t, err, "The foundation's state holds resources.")
		requireDeleted(t, foundation.ID, false)

		_, stderr, err := f.run(t, "delete", foundation.Name, "--orphan", "--yes")
		require.NoError(t, err)
		assert.Contains(t, stderr, "no command reads its state. Run state pull first to keep it.")
		requireDeleted(t, foundation.ID, true)
	})

	t.Run("Force", func(t *testing.T) {
		t.Parallel()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
		template := dbgen.Template(t, f.db, database.Template{OrganizationID: f.orgID, CreatedBy: f.ownerID})
		_, err := f.sdk.UpdateTemplateFoundation(testutil.Context(t, testutil.WaitShort), template.ID, codersdk.UpdateTemplateFoundationRequest{FoundationID: foundation.ID})
		require.NoError(t, err)

		// The attached template stops the delete before the prompt: the
		// invocation has no stdin to answer one.
		_, _, err = f.run(t, "delete", foundation.Name)
		require.ErrorContains(t, err, template.Name)
		require.ErrorContains(t, err, "--force")
		requireDeleted(t, foundation.ID, false)

		_, stderr, err := f.run(t, "delete", foundation.Name, "--force", "--yes")
		require.NoError(t, err)
		assert.Contains(t, stderr, "The delete detaches the templates \""+template.Name+"\".")
		requireDeleted(t, foundation.ID, true)
		detached, err := f.admin.Template(testutil.Context(t, testutil.WaitShort), template.ID)
		require.NoError(t, err)
		assert.Nil(t, detached.FoundationID)
	})
}
