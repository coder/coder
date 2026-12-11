package foundations_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/testutil"
)

func TestCheckJobFits(t *testing.T) {
	t.Parallel()

	limit := int64(foundations.MaxJobPayloadBytes)
	// The limit leaves room in a message to a provisioner daemon.
	require.Less(t, limit, int64(32<<20))
	require.Greater(t, limit, int64(31<<20))

	require.NoError(t, foundations.CheckJobFits(foundations.JobPayload{}))
	require.NoError(t, foundations.CheckJobFits(foundations.JobPayload{VersionFilesBytes: limit - 2, StateBytes: 1, PlanFileBytes: 1}))

	// Each of the three parts counts.
	for _, payload := range []foundations.JobPayload{
		{VersionFilesBytes: limit - 1, StateBytes: 1, PlanFileBytes: 1},
		{VersionFilesBytes: 1, StateBytes: limit - 1, PlanFileBytes: 1},
		{VersionFilesBytes: 1, StateBytes: 1, PlanFileBytes: limit - 1},
	} {
		err := foundations.CheckJobFits(payload)
		var tooLarge foundations.JobTooLargeError
		require.ErrorAs(t, err, &tooLarge)
		require.Equal(t, payload, tooLarge.Payload)
		require.Equal(t, limit+1, tooLarge.Payload.Bytes())
	}
}

// TestLocked_JobTooLarge checks the sizes that CheckRun and CheckStatePush
// read of what is stored.
func TestLocked_JobTooLarge(t *testing.T) {
	t.Parallel()

	f := newFixture(t)
	ctx := f.asAdmin(testutil.Context(t, testutil.WaitLong))

	// The version's files, the state and a plan file are about a third each
	// of what just does not fit, so that any two of them fit. The three
	// differ in size.
	limit := int64(foundations.MaxJobPayloadBytes)
	third := limit/3 + 1
	stateBytes, planFileBytes := third+1, third-1
	foundation := f.foundationWithFiles(t, make([]byte, third))
	apply := foundation.build(t, database.FoundationBuildTable{
		Action:           actionApply,
		ProvisionerState: make([]byte, stateBytes),
	}, succeededJob(minute(0), minute(1)))
	planOf := func(planFile []byte) database.FoundationBuild {
		return foundation.build(t, database.FoundationBuildTable{
			Action:            actionPlan,
			PlanMode:          planModeNormal,
			InputStateBuildID: nullUUID(apply.ID),
			PlanFile:          planFile,
		}, succeededJob(minute(2), minute(3)))
	}
	tooLarge := planOf(make([]byte, planFileBytes))
	fits := planOf(make([]byte, limit-third-stateBytes))
	checkRun := func(plan database.FoundationBuild) error {
		return f.withLock(ctx, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
			_, err := locked.CheckRun(ctx, plan.ID, actionApply)
			return err
		})
	}

	err := checkRun(tooLarge)
	var refused foundations.JobTooLargeError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, foundations.JobPayload{VersionFilesBytes: third, StateBytes: stateBytes, PlanFileBytes: planFileBytes}, refused.Payload)
	require.NoError(t, checkRun(fits))

	// A pushed state travels with the version's files. The push is forced,
	// so the state it replaces is not read.
	push := func(stateBytes int64) error {
		return f.withLock(ctx, foundation, policy.ActionApply, func(_ database.Store, locked *foundations.Locked) error {
			_, err := locked.CheckStatePush(ctx, foundations.StatePush{
				State:                foundations.State{Lineage: "a", Serial: 1},
				StateBytes:           stateBytes,
				ExpectedStateBuildID: nullUUID(apply.ID),
				Force:                true,
			})
			return err
		})
	}
	err = push(limit - third + 1)
	require.ErrorAs(t, err, &refused)
	require.Equal(t, foundations.JobPayload{VersionFilesBytes: third, StateBytes: limit - third + 1}, refused.Payload)
	require.NoError(t, push(limit-third))
}
