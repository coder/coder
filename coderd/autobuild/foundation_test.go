package autobuild_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/autobuild"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// TestExecutorAutostartFoundationAPIMinor ensures that autostart only starts
// a workspace whose template is attached to a foundation when a daemon that
// supplies foundation outputs is available.
func TestExecutorAutostartFoundationAPIMinor(t *testing.T) {
	t.Parallel()

	var (
		sched   = mustSchedule(t, "CRON_TZ=UTC 0 * * * *")
		tickCh  = make(chan time.Time)
		statsCh = make(chan autobuild.Stats)
		tags    = map[string]string{"foundation-test": uuid.NewString()}
	)

	db, ps := dbtestutil.NewDB(t)
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   ps,
		IncludeProvisionerDaemon: false,
		AutobuildTicker:          tickCh,
		AutobuildStats:           statsCh,
	})
	daemonCloser := coderdtest.NewTaggedProvisionerDaemon(t, api, "foundation-test", tags)
	workspace := mustProvisionWorkspaceWithProvisionerTags(t, client, tags, func(cwr *codersdk.CreateWorkspaceRequest) {
		cwr.AutostartSchedule = ptr.Ref(sched.String())
	})
	workspace = coderdtest.MustTransitionWorkspace(t, client, workspace.ID, codersdk.WorkspaceTransitionStart, codersdk.WorkspaceTransitionStop)
	daemon, err := coderdtest.GetProvisionerForTags(db, time.Now(), workspace.OrganizationID, tags)
	require.NoError(t, err)
	// The daemon's row stays behind, so the test controls the API version
	// it reports.
	require.NoError(t, daemonCloser.Close())

	ctx := testutil.Context(t, testutil.WaitLong)
	f := dbgen.Foundation(t, db, database.Foundation{OrganizationID: workspace.OrganizationID})
	require.NoError(t, db.UpdateTemplateFoundationByID(ctx, database.UpdateTemplateFoundationByIDParams{
		ID:           workspace.TemplateID,
		FoundationID: uuid.NullUUID{UUID: f.ID, Valid: true},
		UpdatedAt:    dbtime.Now(),
	}))

	next := coderdtest.NextAutostartTick(t, workspace)
	setAPIVersion := func(apiVersion string) {
		t.Helper()
		_, err := db.UpsertProvisionerDaemon(ctx, database.UpsertProvisionerDaemonParams{
			CreatedAt:      daemon.CreatedAt,
			Name:           daemon.Name,
			Provisioners:   daemon.Provisioners,
			Tags:           daemon.Tags,
			LastSeenAt:     sql.NullTime{Time: next, Valid: true},
			Version:        daemon.Version,
			OrganizationID: daemon.OrganizationID,
			APIVersion:     apiVersion,
			KeyID:          daemon.KeyID,
			JobTypes:       daemon.JobTypes,
		})
		require.NoError(t, err)
	}

	// A daemon that predates foundations would start the workspace without
	// outputs, so autostart skips it.
	setAPIVersion("1.20")
	tickCh <- next
	stats := <-statsCh
	require.Empty(t, stats.Errors)
	require.Empty(t, stats.Transitions)

	setAPIVersion("1.21")
	go func() {
		tickCh <- next
		close(tickCh)
	}()
	stats = <-statsCh
	require.Empty(t, stats.Errors)
	require.Equal(t, map[uuid.UUID]database.WorkspaceTransition{workspace.ID: database.WorkspaceTransitionStart}, stats.Transitions)

	build, err := db.GetLatestWorkspaceBuildByWorkspaceID(ctx, workspace.ID)
	require.NoError(t, err)
	job, err := db.GetProvisionerJobByID(ctx, build.JobID)
	require.NoError(t, err)
	require.EqualValues(t, 21, job.RequiredAPIMinor)
}
