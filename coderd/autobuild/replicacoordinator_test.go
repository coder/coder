package autobuild_test

import (
	"context"
	"io"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/autobuild"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// fakeReplicaCoordinator lets tests decide which owners an executor acts on
// and how many quota-charged builds an owner may have in flight.
type fakeReplicaCoordinator struct {
	owns  func(ownerID uuid.UUID) bool
	limit int
}

func (f fakeReplicaCoordinator) WorkspaceOwnerFilter() func(ownerID uuid.UUID) bool {
	return f.owns
}

func (f fakeReplicaCoordinator) QuotaBuildInFlightLimit() int {
	return f.limit
}

func ownsAll(uuid.UUID) bool { return true }

func setReplicaCoordinator(api *coderd.API, c autobuild.ReplicaCoordinator) {
	api.AutobuildReplicaCoordinator.Store(&c)
}

func ownsOnly(ids ...uuid.UUID) func(uuid.UUID) bool {
	return func(id uuid.UUID) bool {
		for _, owned := range ids {
			if owned == id {
				return true
			}
		}
		return false
	}
}

// autostartExecutor is a coderd instance whose lifecycle executor is driven
// by the test.
type autostartExecutor struct {
	client  *codersdk.Client
	api     *coderd.API
	daemon  io.Closer
	tickCh  chan time.Time
	statsCh chan autobuild.Stats
}

func newAutostartExecutor(t *testing.T, db database.Store, ps pubsub.Pubsub, withDaemon bool) autostartExecutor {
	t.Helper()
	e := autostartExecutor{
		tickCh:  make(chan time.Time),
		statsCh: make(chan autobuild.Stats),
	}
	e.client, e.daemon, e.api = coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database:                 db,
		Pubsub:                   ps,
		AutobuildTicker:          e.tickCh,
		AutobuildStats:           e.statsCh,
		IncludeProvisionerDaemon: withDaemon,
	})
	return e
}

// tick runs one executor pass at the given time and returns its stats.
func (e autostartExecutor) tick(ctx context.Context, t *testing.T, db database.Store, orgID uuid.UUID, at time.Time) autobuild.Stats {
	t.Helper()
	// The executor skips autostart when no provisioner was seen recently
	// relative to the tick.
	p, err := coderdtest.GetProvisionerForTags(db, time.Now(), orgID, nil)
	require.NoError(t, err)
	coderdtest.UpdateProvisionerLastSeenAt(t, db, p.ID, at)
	testutil.RequireSend(ctx, t, e.tickCh, at)
	stats := testutil.RequireReceive(ctx, t, e.statsCh)
	require.Empty(t, stats.Errors)
	return stats
}

// autostartFixture creates stopped workspaces with an autostart schedule for
// several owners on one template.
type autostartFixture struct {
	admin      *codersdk.Client
	orgID      uuid.UUID
	templateID uuid.UUID
}

func newAutostartFixture(t *testing.T, admin *codersdk.Client) autostartFixture {
	t.Helper()
	first := coderdtest.CreateFirstUser(t, admin)
	version := coderdtest.CreateTemplateVersion(t, admin, first.OrganizationID, nil)
	coderdtest.AwaitTemplateVersionJobCompleted(t, admin, version.ID)
	template := coderdtest.CreateTemplate(t, admin, first.OrganizationID, version.ID)
	return autostartFixture{admin: admin, orgID: first.OrganizationID, templateID: template.ID}
}

func (f autostartFixture) owner(t *testing.T) (*codersdk.Client, codersdk.User) {
	t.Helper()
	return coderdtest.CreateAnotherUser(t, f.admin, f.orgID)
}

// stoppedWorkspace needs a running provisioner daemon.
func (f autostartFixture) stoppedWorkspace(t *testing.T, client *codersdk.Client) codersdk.Workspace {
	t.Helper()
	sched := mustSchedule(t, "CRON_TZ=UTC 0 * * * *")
	ws := coderdtest.CreateWorkspace(t, client, f.templateID, func(cwr *codersdk.CreateWorkspaceRequest) {
		cwr.AutostartSchedule = ptr.Ref(sched.String())
	})
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, ws.LatestBuild.ID)
	return coderdtest.MustTransitionWorkspace(t, client, ws.ID, codersdk.WorkspaceTransitionStart, codersdk.WorkspaceTransitionStop)
}

func TestExecutorReplicaCoordinatorOwnerFilter(t *testing.T) {
	t.Parallel()

	t.Run("SkippedOwnerStartsOnceOwned", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		exec := newAutostartExecutor(t, db, ps, true)
		f := newAutostartFixture(t, exec.client)
		ownerClient, owner := f.owner(t)
		ws := f.stoppedWorkspace(t, ownerClient)
		tickTime := coderdtest.NextAutostartTick(t, ws)

		// Another replica owns the user, for example while replicas
		// disagree on membership.
		setReplicaCoordinator(exec.api, fakeReplicaCoordinator{owns: ownsOnly()})
		stats := exec.tick(ctx, t, db, f.orgID, tickTime)
		require.Empty(t, stats.Transitions)
		ws = coderdtest.MustWorkspace(t, ownerClient, ws.ID)
		require.Equal(t, codersdk.WorkspaceTransitionStop, ws.LatestBuild.Transition)

		// Once this replica owns the user, the next tick starts the
		// workspace.
		setReplicaCoordinator(exec.api, fakeReplicaCoordinator{owns: ownsOnly(owner.ID)})
		stats = exec.tick(ctx, t, db, f.orgID, tickTime.Add(time.Minute))
		require.Equal(t, map[uuid.UUID]database.WorkspaceTransition{
			ws.ID: database.WorkspaceTransitionStart,
		}, stats.Transitions)
	})

	t.Run("ReplicasActOnTheirOwnOwners", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		execA := newAutostartExecutor(t, db, ps, true)
		execB := newAutostartExecutor(t, db, ps, false)
		f := newAutostartFixture(t, execA.client)
		clientA, ownerA := f.owner(t)
		clientB, ownerB := f.owner(t)
		wsA := f.stoppedWorkspace(t, clientA)
		wsB := f.stoppedWorkspace(t, clientB)
		tickTime := coderdtest.NextAutostartTick(t, wsA)

		setReplicaCoordinator(execA.api, fakeReplicaCoordinator{owns: ownsOnly(ownerA.ID)})
		setReplicaCoordinator(execB.api, fakeReplicaCoordinator{owns: ownsOnly(ownerB.ID)})

		statsA := execA.tick(ctx, t, db, f.orgID, tickTime)
		require.Equal(t, map[uuid.UUID]database.WorkspaceTransition{
			wsA.ID: database.WorkspaceTransitionStart,
		}, statsA.Transitions)

		statsB := execB.tick(ctx, t, db, f.orgID, tickTime)
		require.Equal(t, map[uuid.UUID]database.WorkspaceTransition{
			wsB.ID: database.WorkspaceTransitionStart,
		}, statsB.Transitions)
	})
}

func TestExecutorQuotaBuildInFlightLimit(t *testing.T) {
	t.Parallel()

	const workspaces = 5

	// setup creates stopped autostart workspaces for one owner and stops the
	// provisioner daemon, so the builds the executor enqueues stay pending
	// and uncharged.
	setup := func(t *testing.T, allowance int32, limit int) (autostartExecutor, database.Store, autostartFixture, []codersdk.Workspace) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		exec := newAutostartExecutor(t, db, ps, true)
		f := newAutostartFixture(t, exec.client)
		ownerClient, _ := f.owner(t)
		if allowance > 0 {
			// The Everyone group shares its ID with the organization.
			everyone, err := db.GetGroupByID(ctx, f.orgID)
			require.NoError(t, err)
			_, err = db.UpdateGroupByID(ctx, database.UpdateGroupByIDParams{
				ID:             everyone.ID,
				Name:           everyone.Name,
				DisplayName:    everyone.DisplayName,
				AvatarURL:      everyone.AvatarURL,
				QuotaAllowance: allowance,
			})
			require.NoError(t, err)
		}
		wss := make([]codersdk.Workspace, 0, workspaces)
		for range workspaces {
			wss = append(wss, f.stoppedWorkspace(t, ownerClient))
		}
		require.NoError(t, exec.daemon.Close())
		setReplicaCoordinator(exec.api, fakeReplicaCoordinator{owns: ownsAll, limit: limit})
		return exec, db, f, wss
	}

	t.Run("DefersUntilBuildsPassQuota", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		exec, db, f, wss := setup(t, 100, 2)
		tickTime := coderdtest.NextAutostartTick(t, wss[0])
		nextStartAt := make(map[uuid.UUID]time.Time, len(wss))
		for _, ws := range wss {
			got, err := db.GetWorkspaceByID(ctx, ws.ID)
			require.NoError(t, err)
			require.True(t, got.NextStartAt.Valid)
			nextStartAt[ws.ID] = got.NextStartAt.Time
		}

		// Only the limit is enqueued on the first tick.
		stats := exec.tick(ctx, t, db, f.orgID, tickTime)
		require.Len(t, stats.Transitions, 2)
		for _, ws := range wss {
			if _, started := stats.Transitions[ws.ID]; started {
				continue
			}
			// A deferred workspace is left untouched so it stays eligible.
			got, err := db.GetWorkspaceByID(ctx, ws.ID)
			require.NoError(t, err)
			require.True(t, got.NextStartAt.Valid)
			require.True(t, nextStartAt[ws.ID].Equal(got.NextStartAt.Time), "next_start_at changed for deferred workspace")
			build, err := db.GetLatestWorkspaceBuildByWorkspaceID(ctx, ws.ID)
			require.NoError(t, err)
			require.Equal(t, database.WorkspaceTransitionStop, build.Transition)
		}

		// The enqueued builds are still pending and uncharged.
		stats = exec.tick(ctx, t, db, f.orgID, tickTime.Add(time.Minute))
		require.Empty(t, stats.Transitions)

		// Once one build passes CommitQuota, one more start is enqueued.
		var charged uuid.UUID
		for _, ws := range wss {
			build, err := db.GetLatestWorkspaceBuildByWorkspaceID(ctx, ws.ID)
			require.NoError(t, err)
			if build.Transition == database.WorkspaceTransitionStart {
				charged = ws.ID
				require.NoError(t, db.UpdateWorkspaceBuildCostByID(ctx, database.UpdateWorkspaceBuildCostByIDParams{
					ID:        build.ID,
					DailyCost: 1,
				}))
				break
			}
		}
		require.NotEqual(t, uuid.Nil, charged)
		stats = exec.tick(ctx, t, db, f.orgID, tickTime.Add(2*time.Minute))
		require.Len(t, stats.Transitions, 1)
		require.NotContains(t, stats.Transitions, charged)
	})

	t.Run("NoAllowanceIsNotLimited", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		exec, db, f, wss := setup(t, 0, 2)
		stats := exec.tick(ctx, t, db, f.orgID, coderdtest.NextAutostartTick(t, wss[0]))
		require.Len(t, stats.Transitions, workspaces)
	})

	t.Run("NoLimit", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		exec, db, f, wss := setup(t, 100, 0)
		stats := exec.tick(ctx, t, db, f.orgID, coderdtest.NextAutostartTick(t, wss[0]))
		require.Len(t, stats.Transitions, workspaces)
	})
}
