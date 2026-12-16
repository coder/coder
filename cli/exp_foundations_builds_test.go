package cli_test

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/cli/cliui"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/jobreaper"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestExpFoundationsBuilds(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLIWith(t, foundationsCLIOptions{foundationBuilds: true})
	foundation := f.echoFoundation(t, foundationEchoResponses(t, uuid.NewString()))
	f.applied(t, foundation)
	f.planned(t, foundation, codersdk.CreateFoundationPlanRequest{PlanMode: codersdk.FoundationPlanModeDestroy})

	stdout, _, err := f.run(t, "builds", foundation.Name)
	require.NoError(t, err)
	var actions []string
	for _, line := range strings.Split(stdout, "\n")[1:] {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if fields[1] == "destroy" && fields[2] == "plan" {
			actions = append(actions, fields[0]+" destroy plan")
			continue
		}
		actions = append(actions, fields[0]+" "+fields[1])
	}
	assert.Equal(t, []string{"3 destroy plan", "2 apply", "1 plan"}, actions, stdout)
}

func TestExpFoundationsCancel(t *testing.T) {
	t.Parallel()
	f := newFoundationsCLI(t)

	// heldBuild gives a new foundation a build that a provisioner picked up
	// the given time ago and has not updated since.
	heldBuild := func(t *testing.T, action database.FoundationBuildAction, age time.Duration, completed bool) codersdk.Foundation {
		t.Helper()
		foundation := f.createFoundation(t, codersdk.CreateFoundationRequest{})
		// The pick-up sets the job's updated_at to its started_at.
		f.insertFoundationBuild(t, foundation, database.FoundationBuildTable{Action: action}, database.ProvisionerJob{
			Provisioner: database.ProvisionerTypeTerraform,
			StartedAt:   sql.NullTime{Time: dbtime.Now().Add(-age), Valid: true},
			WorkerID:    uuid.NullUUID{UUID: uuid.New(), Valid: true},
			// A tag of its own, so that the pick-up takes this job.
			Tags:        database.StringMap{provisionersdk.TagOwner: "", provisionersdk.TagScope: provisionersdk.ScopeOrganization, "job": uuid.NewString()},
			CompletedAt: sql.NullTime{Time: dbtime.Now(), Valid: completed},
		})
		return foundation
	}

	for _, tc := range []struct {
		name      string
		action    database.FoundationBuildAction
		age       time.Duration
		completed bool
		silent    bool
	}{
		{name: "SilentApply", action: database.FoundationBuildActionApply, age: jobreaper.HungJobDuration + time.Minute, silent: true},
		{name: "RecentApply", action: database.FoundationBuildActionApply, age: jobreaper.HungJobDuration - time.Minute},
		{name: "QuietPlan", action: database.FoundationBuildActionPlan, age: jobreaper.HungJobDuration + time.Minute},
		{name: "CompletedApply", action: database.FoundationBuildActionApply, age: jobreaper.HungJobDuration + time.Minute, completed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			foundation := heldBuild(t, tc.action, tc.age, tc.completed)

			stdout, stderr, err := f.run(t, "cancel", foundation.Name, "1", "--force", "--yes")
			if tc.completed {
				require.ErrorContains(t, err, "The build has ended.")
				assert.NotContains(t, stderr, "last heard from")
				return
			}
			require.NoError(t, err)
			assert.Contains(t, stdout, "The build was ended.")
			assert.Contains(t, stdout, "held the build.")
			if tc.silent {
				assert.Contains(t, stderr, "The provisioner of build 1 was last heard from ")
				assert.Contains(t, stderr, "Terraform may still be running on it.")
			} else {
				assert.NotContains(t, stderr, "last heard from")
			}
		})
	}

	t.Run("EmptyAnswerKeepsTheBuild", func(t *testing.T) {
		t.Parallel()
		foundation := heldBuild(t, database.FoundationBuildActionApply, time.Minute, false)

		_, err := f.runAnswering(t, "End build 1", "", "cancel", foundation.Name, "1", "--force")
		require.ErrorIs(t, err, cliui.ErrCanceled)
		build, err := f.sdk.FoundationBuild(testutil.Context(t, testutil.WaitShort), f.orgID, foundation.ID.String(), "1")
		require.NoError(t, err)
		assert.Nil(t, build.Job.CompletedAt)
	})
}
