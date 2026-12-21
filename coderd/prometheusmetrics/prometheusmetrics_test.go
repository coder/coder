package prometheusmetrics_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	"tailscale.com/tailcfg"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/agentmetrics"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/prometheusmetrics"
	"github.com/coder/coder/v2/coderd/workspacestats"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/agentsdk"
	"github.com/coder/coder/v2/cryptorand"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/tailnet"
	"github.com/coder/coder/v2/tailnet/tailnettest"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestActiveUsers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		Name     string
		Database func(t *testing.T) database.Store
		Count    int
	}{{
		Name: "None",
		Database: func(t *testing.T) database.Store {
			db, _ := dbtestutil.NewDB(t)
			return db
		},
		Count: 0,
	}, {
		Name: "One",
		Database: func(t *testing.T) database.Store {
			db, _ := dbtestutil.NewDB(t)
			dbtestutil.DisableForeignKeysAndTriggers(t, db)
			dbgen.APIKey(t, db, database.APIKey{
				LastUsed: dbtime.Now(),
			})
			return db
		},
		Count: 1,
	}, {
		Name: "OneWithExpired",
		Database: func(t *testing.T) database.Store {
			db, _ := dbtestutil.NewDB(t)
			dbtestutil.DisableForeignKeysAndTriggers(t, db)

			dbgen.APIKey(t, db, database.APIKey{
				LastUsed: dbtime.Now(),
			})

			// Because this API key hasn't been used in the past hour, this shouldn't
			// add to the user count.
			dbgen.APIKey(t, db, database.APIKey{
				LastUsed: dbtime.Now().Add(-2 * time.Hour),
			})
			return db
		},
		Count: 1,
	}, {
		Name: "Multiple",
		Database: func(t *testing.T) database.Store {
			db, _ := dbtestutil.NewDB(t)
			dbtestutil.DisableForeignKeysAndTriggers(t, db)
			dbgen.APIKey(t, db, database.APIKey{
				LastUsed: dbtime.Now(),
			})
			dbgen.APIKey(t, db, database.APIKey{
				LastUsed: dbtime.Now(),
			})
			return db
		},
		Count: 2,
	}} {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			registry := prometheus.NewRegistry()
			closeFunc, err := prometheusmetrics.ActiveUsers(context.Background(), testutil.Logger(t), registry, tc.Database(t), time.Millisecond)
			require.NoError(t, err)
			t.Cleanup(closeFunc)

			require.Eventually(t, func() bool {
				metrics, err := registry.Gather()
				assert.NoError(t, err)
				result := int(*metrics[0].Metric[0].Gauge.Value)
				return result == tc.Count
			}, testutil.WaitShort, testutil.IntervalFast)
		})
	}
}

func TestUsers(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		Name     string
		Database func(t *testing.T) database.Store
		Count    map[database.UserStatus]int
	}{{
		Name: "None",
		Database: func(t *testing.T) database.Store {
			db, _ := dbtestutil.NewDB(t)
			return db
		},
		Count: map[database.UserStatus]int{},
	}, {
		Name: "One",
		Database: func(t *testing.T) database.Store {
			db, _ := dbtestutil.NewDB(t)
			dbgen.User(t, db, database.User{Status: database.UserStatusActive})
			return db
		},
		Count: map[database.UserStatus]int{database.UserStatusActive: 1},
	}, {
		Name: "MultipleStatuses",
		Database: func(t *testing.T) database.Store {
			db, _ := dbtestutil.NewDB(t)

			dbgen.User(t, db, database.User{Status: database.UserStatusActive})
			dbgen.User(t, db, database.User{Status: database.UserStatusDormant})

			return db
		},
		Count: map[database.UserStatus]int{database.UserStatusActive: 1, database.UserStatusDormant: 1},
	}, {
		Name: "MultipleActive",
		Database: func(t *testing.T) database.Store {
			db, _ := dbtestutil.NewDB(t)
			dbgen.User(t, db, database.User{Status: database.UserStatusActive})
			dbgen.User(t, db, database.User{Status: database.UserStatusActive})
			dbgen.User(t, db, database.User{Status: database.UserStatusActive})
			return db
		},
		Count: map[database.UserStatus]int{database.UserStatusActive: 3},
	}} {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
			defer cancel()

			registry := prometheus.NewRegistry()
			mClock := quartz.NewMock(t)
			db := tc.Database(t)
			closeFunc, err := prometheusmetrics.Users(context.Background(), testutil.Logger(t), mClock, registry, db, time.Millisecond)
			require.NoError(t, err)
			t.Cleanup(closeFunc)

			_, w := mClock.AdvanceNext()
			w.MustWait(ctx)

			checkFn := func() bool {
				metrics, err := registry.Gather()
				if err != nil {
					return false
				}

				// If we get no metrics and we know none should exist, bail
				// early. If we get no metrics but we expect some, retry.
				if len(metrics) == 0 {
					return len(tc.Count) == 0
				}

				for _, metric := range metrics[0].Metric {
					if tc.Count[database.UserStatus(*metric.Label[0].Value)] != int(metric.Gauge.GetValue()) {
						return false
					}
				}

				return true
			}

			require.Eventually(t, checkFn, testutil.WaitShort, testutil.IntervalFast)

			// Add another dormant user and ensure it updates
			dbgen.User(t, db, database.User{Status: database.UserStatusDormant})
			tc.Count[database.UserStatusDormant]++

			_, w = mClock.AdvanceNext()
			w.MustWait(ctx)

			require.Eventually(t, checkFn, testutil.WaitShort, testutil.IntervalFast)
		})
	}
}

func TestWorkspaceLatestBuildTotals(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		Name     string
		Database func() database.Store
		Total    int
		Status   map[codersdk.ProvisionerJobStatus]int
	}{{
		Name: "None",
		Database: func() database.Store {
			db, _ := dbtestutil.NewDB(t)
			return db
		},
		Total: 0,
	}, {
		Name: "Multiple",
		Database: func() database.Store {
			db, _ := dbtestutil.NewDB(t)
			u := dbgen.User(t, db, database.User{})
			org := dbgen.Organization(t, db, database.Organization{})
			insertCanceled(t, db, u, org)
			insertFailed(t, db, u, org)
			insertFailed(t, db, u, org)
			insertSuccess(t, db, u, org)
			insertSuccess(t, db, u, org)
			insertSuccess(t, db, u, org)
			insertRunning(t, db, u, org)
			return db
		},
		Total: 7,
		Status: map[codersdk.ProvisionerJobStatus]int{
			codersdk.ProvisionerJobCanceled:  1,
			codersdk.ProvisionerJobFailed:    2,
			codersdk.ProvisionerJobSucceeded: 3,
			codersdk.ProvisionerJobRunning:   1,
		},
	}, {
		Name: "MultipleWithDeleted",
		Database: func() database.Store {
			db, _ := dbtestutil.NewDB(t)
			u := dbgen.User(t, db, database.User{})
			org := dbgen.Organization(t, db, database.Organization{})
			insertCanceled(t, db, u, org)
			insertFailed(t, db, u, org)
			insertSuccess(t, db, u, org)
			insertRunning(t, db, u, org)

			// Verify that deleted workspaces/builds are NOT counted in metrics.
			n, err := cryptorand.Intn(5)
			require.NoError(t, err)
			for range 1 + n {
				insertDeleted(t, db, u, org)
			}
			return db
		},
		Total: 4, // Only non-deleted workspaces should be counted
		Status: map[codersdk.ProvisionerJobStatus]int{
			codersdk.ProvisionerJobCanceled:  1,
			codersdk.ProvisionerJobFailed:    1,
			codersdk.ProvisionerJobSucceeded: 1,
			codersdk.ProvisionerJobRunning:   1,
		},
	}} {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			registry := prometheus.NewRegistry()
			closeFunc, err := prometheusmetrics.Workspaces(context.Background(), testutil.Logger(t).Leveled(slog.LevelWarn), registry, tc.Database(), testutil.IntervalFast)
			require.NoError(t, err)
			t.Cleanup(closeFunc)

			require.Eventually(t, func() bool {
				metrics, err := registry.Gather()
				assert.NoError(t, err)
				sum := 0
				for _, m := range metrics {
					if m.GetName() != "coderd_api_workspace_latest_build" {
						continue
					}

					for _, metric := range m.Metric {
						count, ok := tc.Status[codersdk.ProvisionerJobStatus(metric.Label[0].GetValue())]
						if metric.Gauge.GetValue() == 0 {
							continue
						}
						if !ok {
							t.Fail()
						}
						if metric.Gauge.GetValue() != float64(count) {
							return false
						}
						sum += int(metric.Gauge.GetValue())
					}
				}
				t.Logf("sum %d == total %d", sum, tc.Total)
				return sum == tc.Total
			}, testutil.WaitShort, testutil.IntervalFast)
		})
	}
}

func TestWorkspaceLatestBuildStatuses(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		Name               string
		Database           func() database.Store
		ExpectedWorkspaces int
		ExpectedStatuses   map[codersdk.ProvisionerJobStatus]int
	}{{
		Name: "None",
		Database: func() database.Store {
			db, _ := dbtestutil.NewDB(t)
			return db
		},
		ExpectedWorkspaces: 0,
	}, {
		Name: "Multiple",
		Database: func() database.Store {
			db, _ := dbtestutil.NewDB(t)
			u := dbgen.User(t, db, database.User{})
			org := dbgen.Organization(t, db, database.Organization{})
			insertTemplates(t, db, u, org)
			insertCanceled(t, db, u, org)
			insertFailed(t, db, u, org)
			insertFailed(t, db, u, org)
			insertSuccess(t, db, u, org)
			insertSuccess(t, db, u, org)
			insertSuccess(t, db, u, org)
			insertRunning(t, db, u, org)
			return db
		},
		ExpectedWorkspaces: 7,
		ExpectedStatuses: map[codersdk.ProvisionerJobStatus]int{
			codersdk.ProvisionerJobCanceled:  1,
			codersdk.ProvisionerJobFailed:    2,
			codersdk.ProvisionerJobSucceeded: 3,
			codersdk.ProvisionerJobRunning:   1,
		},
	}, {
		Name: "MultipleWithDeleted",
		Database: func() database.Store {
			db, _ := dbtestutil.NewDB(t)
			u := dbgen.User(t, db, database.User{})
			org := dbgen.Organization(t, db, database.Organization{})
			insertTemplates(t, db, u, org)
			insertCanceled(t, db, u, org)
			insertFailed(t, db, u, org)
			insertSuccess(t, db, u, org)
			insertRunning(t, db, u, org)

			// Verify that deleted workspaces/builds are NOT counted in metrics.
			n, err := cryptorand.Intn(5)
			require.NoError(t, err)
			for range 1 + n {
				insertDeleted(t, db, u, org)
			}
			return db
		},
		ExpectedWorkspaces: 4, // Only non-deleted workspaces should be counted
		ExpectedStatuses: map[codersdk.ProvisionerJobStatus]int{
			codersdk.ProvisionerJobCanceled:  1,
			codersdk.ProvisionerJobFailed:    1,
			codersdk.ProvisionerJobSucceeded: 1,
			codersdk.ProvisionerJobRunning:   1,
		},
	}} {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			registry := prometheus.NewRegistry()
			closeFunc, err := prometheusmetrics.Workspaces(context.Background(), testutil.Logger(t), registry, tc.Database(), testutil.IntervalFast)
			require.NoError(t, err)
			t.Cleanup(closeFunc)

			require.Eventually(t, func() bool {
				metrics, err := registry.Gather()
				assert.NoError(t, err)

				stMap := map[codersdk.ProvisionerJobStatus]int{}
				for _, m := range metrics {
					if m.GetName() != "coderd_workspace_latest_build_status" {
						continue
					}

					for _, metric := range m.Metric {
						for _, l := range metric.Label {
							if l == nil {
								continue
							}

							if l.GetName() == "status" {
								status := codersdk.ProvisionerJobStatus(l.GetValue())
								stMap[status] += int(metric.Gauge.GetValue())
							}
						}
					}
				}

				stSum := 0
				for st, count := range stMap {
					if tc.ExpectedStatuses[st] != count {
						return false
					}

					stSum += count
				}

				t.Logf("status series = %d, expected == %d", stSum, tc.ExpectedWorkspaces)
				return stSum == tc.ExpectedWorkspaces
			}, testutil.WaitShort, testutil.IntervalFast)
		})
	}
}

func TestWorkspaceCreationTotal(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		Name               string
		Database           func() database.Store
		ExpectedWorkspaces int
	}{
		{
			Name: "None",
			Database: func() database.Store {
				db, _ := dbtestutil.NewDB(t)
				return db
			},
			ExpectedWorkspaces: 0,
		},
		{
			// Should count only the successfully created workspaces
			Name: "Multiple",
			Database: func() database.Store {
				db, _ := dbtestutil.NewDB(t)
				u := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				insertTemplates(t, db, u, org)
				insertCanceled(t, db, u, org)
				insertFailed(t, db, u, org)
				insertFailed(t, db, u, org)
				insertSuccess(t, db, u, org)
				insertSuccess(t, db, u, org)
				insertSuccess(t, db, u, org)
				insertRunning(t, db, u, org)
				return db
			},
			ExpectedWorkspaces: 3,
		},
		{
			// Should not include prebuilt workspaces
			Name: "MultipleWithPrebuild",
			Database: func() database.Store {
				ctx := context.Background()
				db, _ := dbtestutil.NewDB(t)
				u := dbgen.User(t, db, database.User{})
				prebuildUser, err := db.GetUserByID(ctx, database.PrebuildsSystemUserID)
				require.NoError(t, err)
				org := dbgen.Organization(t, db, database.Organization{})
				insertTemplates(t, db, u, org)
				insertCanceled(t, db, u, org)
				insertFailed(t, db, u, org)
				insertSuccess(t, db, u, org)
				insertSuccess(t, db, prebuildUser, org)
				insertRunning(t, db, u, org)
				return db
			},
			ExpectedWorkspaces: 1,
		},
		{
			// Should include deleted workspaces
			Name: "MultipleWithDeleted",
			Database: func() database.Store {
				db, _ := dbtestutil.NewDB(t)
				u := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				insertTemplates(t, db, u, org)
				insertCanceled(t, db, u, org)
				insertFailed(t, db, u, org)
				insertSuccess(t, db, u, org)
				insertRunning(t, db, u, org)
				insertDeleted(t, db, u, org)
				return db
			},
			ExpectedWorkspaces: 2,
		},
	} {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			registry := prometheus.NewRegistry()
			closeFunc, err := prometheusmetrics.Workspaces(context.Background(), testutil.Logger(t), registry, tc.Database(), testutil.IntervalFast)
			require.NoError(t, err)
			t.Cleanup(closeFunc)

			require.Eventually(t, func() bool {
				metrics, err := registry.Gather()
				assert.NoError(t, err)

				sum := 0
				for _, m := range metrics {
					if m.GetName() != "coderd_workspace_creation_total" {
						continue
					}
					for _, metric := range m.Metric {
						sum += int(metric.GetCounter().GetValue())
					}
				}

				t.Logf("count = %d, expected == %d", sum, tc.ExpectedWorkspaces)
				return sum == tc.ExpectedWorkspaces
			}, testutil.WaitShort, testutil.IntervalFast)
		})
	}
}

func TestWorkspaceStats(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	prebuildsUser, err := db.GetUserByID(ctx, database.PrebuildsSystemUserID)
	require.NoError(t, err)
	tpl := dbfake.TemplateVersion(t, db).Seed(database.TemplateVersion{OrganizationID: org.ID, CreatedBy: user.ID}).Do().Template

	now := dbtime.Now().Truncate(time.Second)
	createWorkspace := func(owner database.User, transition database.WorkspaceTransition, lastUsedAt time.Time, deleted bool) database.WorkspaceTable {
		return dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        owner.ID,
			OrganizationID: org.ID,
			TemplateID:     tpl.ID,
			LastUsedAt:     lastUsedAt,
			Deleted:        deleted,
		}).Seed(database.WorkspaceBuild{Transition: transition}).Do().Workspace
	}
	running := createWorkspace(user, database.WorkspaceTransitionStart, now.Add(-time.Minute), false)
	stopped := createWorkspace(user, database.WorkspaceTransitionStop, now.Add(-30*24*time.Hour), false)
	prebuild := createWorkspace(prebuildsUser, database.WorkspaceTransitionStart, now.Add(-time.Hour), false)
	createWorkspace(user, database.WorkspaceTransitionStart, now, true)
	deletedUser := dbgen.User(t, db, database.User{})
	createWorkspace(deletedUser, database.WorkspaceTransitionStart, now, false)
	require.NoError(t, db.UpdateUserDeletedByID(ctx, deletedUser.ID))
	owners := map[uuid.UUID]string{user.ID: user.Username, prebuildsUser.ID: prebuildsUser.Username}

	reg := prometheus.NewRegistry()
	requireLastUsed := func(want ...database.WorkspaceTable) {
		t.Helper()
		const metricName = "coderd_workspace_last_used_timestamp_seconds"
		count, err := promtest.GatherAndCount(reg, metricName)
		require.NoError(t, err)
		require.Equal(t, len(want), count)
		for _, ws := range want {
			metric := promhelp.MetricValue(t, reg, metricName, prometheus.Labels{
				"organization_name": org.Name,
				"template_name":     tpl.Name,
				"workspace_owner":   owners[ws.OwnerID],
				"workspace_name":    ws.Name,
				"workspace_id":      ws.ID.String(),
			})
			require.NotNil(t, metric, "workspace %q", ws.Name)
			require.Equal(t, float64(ws.LastUsedAt.Unix()), metric.GetGauge().GetValue())
		}
	}

	clock := quartz.NewMock(t)
	// The ticker is created after the first collect, so releasing the trapped
	// call guarantees the first collect has finished and the ticker is armed.
	tickerTrap := clock.Trap().TickerFunc("workspace_stats")
	defer tickerTrap.Close()
	closeFunc, err := prometheusmetrics.WorkspaceStats(ctx, testutil.Logger(t), clock, reg, db, time.Minute)
	require.NoError(t, err)
	t.Cleanup(closeFunc)
	tickerTrap.MustWait(ctx).MustRelease(ctx)
	requireLastUsed(running, stopped, prebuild)

	stopped.LastUsedAt = now
	require.NoError(t, db.UpdateWorkspaceLastUsedAt(ctx, database.UpdateWorkspaceLastUsedAtParams{
		ID:         stopped.ID,
		LastUsedAt: stopped.LastUsedAt,
	}))
	require.NoError(t, db.UpdateWorkspaceDeletedByID(ctx, database.UpdateWorkspaceDeletedByIDParams{
		ID:      running.ID,
		Deleted: true,
	}))
	recreated := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OwnerID:        user.ID,
		OrganizationID: org.ID,
		TemplateID:     tpl.ID,
		Name:           running.Name,
		LastUsedAt:     now.Add(-2 * time.Minute),
	}).Do().Workspace
	clock.Advance(time.Minute).MustWait(ctx)
	requireLastUsed(stopped, prebuild, recreated)
}

func TestAgents(t *testing.T) {
	t.Parallel()

	// Build a sample workspace with test agent and fake application
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{IncludeProvisionerDaemon: true})
	db := api.Database

	user := coderdtest.CreateFirstUser(t, client)
	version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
		Parse:         echo.ParseComplete,
		ProvisionPlan: echo.PlanComplete,
		ProvisionGraph: []*proto.Response{{
			Type: &proto.Response_Graph{
				Graph: &proto.GraphComplete{
					Resources: []*proto.Resource{{
						Name: "example",
						Type: "aws_instance",
						Agents: []*proto.Agent{{
							Id:        uuid.NewString(),
							Name:      "testagent",
							Directory: t.TempDir(),
							Auth: &proto.Agent_Token{
								Token: uuid.NewString(),
							},
							Apps: []*proto.App{
								{
									Slug:         "fake-app",
									DisplayName:  "Fake application",
									SharingLevel: proto.AppSharingLevel_OWNER,
									// Hopefully this IP and port doesn't exist.
									Url: "http://127.1.0.1:65535",
								},
							},
						}},
					}},
				},
			},
		}},
	})
	template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	workspace := coderdtest.CreateWorkspace(t, client, template.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)

	// given
	derpMap, _ := tailnettest.RunDERPAndSTUN(t)
	derpMapFn := func() *tailcfg.DERPMap {
		return derpMap
	}
	coordinator := tailnet.NewCoordinator(testutil.Logger(t))
	coordinatorPtr := atomic.Pointer[tailnet.Coordinator]{}
	coordinatorPtr.Store(&coordinator)
	agentInactiveDisconnectTimeout := 1 * time.Hour // don't need to focus on this value in tests
	registry := prometheus.NewRegistry()

	ctx, cancelFunc := context.WithCancel(context.Background())
	defer cancelFunc()

	// when
	closeFunc, err := prometheusmetrics.Agents(ctx, slogtest.Make(t, &slogtest.Options{
		IgnoreErrors: true,
	}), registry, db, &coordinatorPtr, derpMapFn, agentInactiveDisconnectTimeout, 50*time.Millisecond)
	require.NoError(t, err)
	t.Cleanup(closeFunc)

	// then
	var agentsUp bool
	var agentsConnections bool
	var agentsApps bool
	var agentsExecutionInSeconds bool
	require.Eventually(t, func() bool {
		metrics, err := registry.Gather()
		assert.NoError(t, err)

		if len(metrics) < 1 {
			return false
		}

		for _, metric := range metrics {
			switch metric.GetName() {
			case "coderd_agents_up":
				assert.Equal(t, template.Name, metric.Metric[0].Label[0].GetValue())  // Template name
				assert.Equal(t, version.Name, metric.Metric[0].Label[1].GetValue())   // Template version name
				assert.Equal(t, "testuser", metric.Metric[0].Label[2].GetValue())     // Username
				assert.Equal(t, workspace.Name, metric.Metric[0].Label[3].GetValue()) // Workspace name
				assert.Equal(t, 1, int(metric.Metric[0].Gauge.GetValue()))            // Metric value
				agentsUp = true
			case "coderd_agents_connections":
				assert.Equal(t, "testagent", metric.Metric[0].Label[0].GetValue())    // Agent name
				assert.Equal(t, "created", metric.Metric[0].Label[1].GetValue())      // Lifecycle state
				assert.Equal(t, "connecting", metric.Metric[0].Label[2].GetValue())   // Status
				assert.Equal(t, "unknown", metric.Metric[0].Label[3].GetValue())      // Tailnet node
				assert.Equal(t, "testuser", metric.Metric[0].Label[4].GetValue())     // Username
				assert.Equal(t, workspace.Name, metric.Metric[0].Label[5].GetValue()) // Workspace name
				assert.Equal(t, 1, int(metric.Metric[0].Gauge.GetValue()))            // Metric value
				agentsConnections = true
			case "coderd_agents_apps":
				assert.Equal(t, "testagent", metric.Metric[0].Label[0].GetValue())        // Agent name
				assert.Equal(t, "Fake application", metric.Metric[0].Label[1].GetValue()) // App name
				assert.Equal(t, "disabled", metric.Metric[0].Label[2].GetValue())         // Health
				assert.Equal(t, "testuser", metric.Metric[0].Label[3].GetValue())         // Username
				assert.Equal(t, workspace.Name, metric.Metric[0].Label[4].GetValue())     // Workspace name
				assert.Equal(t, 1, int(metric.Metric[0].Gauge.GetValue()))                // Metric value
				agentsApps = true
			case "coderd_prometheusmetrics_agents_execution_seconds":
				agentsExecutionInSeconds = true
			default:
				require.FailNowf(t, "unexpected metric collected", "metric: %s", metric.GetName())
			}
		}
		return agentsUp && agentsConnections && agentsApps && agentsExecutionInSeconds
	}, testutil.WaitShort, testutil.IntervalFast)
}

func TestAgentStats(t *testing.T) {
	t.Parallel()

	ctx, cancelFunc := context.WithCancel(context.Background())
	t.Cleanup(cancelFunc)

	db, pubsub := dbtestutil.NewDB(t)
	log := testutil.Logger(t)

	batcher, closeBatcher, err := workspacestats.NewBatcher(ctx,
		// We had previously set the batch size to 1 here, but that caused
		// intermittent test flakes due to a race between the batcher completing
		// its flush and the test asserting that the metrics were collected.
		// Instead, we close the batcher after all stats have been posted, which
		// forces a flush.
		workspacestats.BatcherWithStore(db),
		workspacestats.BatcherWithLogger(log),
	)
	require.NoError(t, err, "create stats batcher failed")
	t.Cleanup(closeBatcher)

	tLogger := testutil.Logger(t)
	// Build sample workspaces with test agents and fake agent client
	client, _, _ := coderdtest.NewWithAPI(t, &coderdtest.Options{
		Database:                 db,
		IncludeProvisionerDaemon: true,
		Pubsub:                   pubsub,
		StatsBatcher:             batcher,
		Logger:                   &tLogger,
	})

	user := coderdtest.CreateFirstUser(t, client)

	agent1 := prepareWorkspaceAndAgent(ctx, t, client, user, 1)
	agent2 := prepareWorkspaceAndAgent(ctx, t, client, user, 2)
	agent3 := prepareWorkspaceAndAgent(ctx, t, client, user, 3)
	defer agent1.DRPCConn().Close()
	defer agent2.DRPCConn().Close()
	defer agent3.DRPCConn().Close()

	registry := prometheus.NewRegistry()

	// given
	var i int64
	for i = 0; i < 3; i++ {
		_, err = agent1.UpdateStats(ctx, &agentproto.UpdateStatsRequest{
			Stats: &agentproto.Stats{
				TxBytes: 1 + i, RxBytes: 2 + i,
				SessionCountVscode: 3 + i, SessionCountJetbrains: 4 + i, SessionCountReconnectingPty: 5 + i, SessionCountSsh: 6 + i,
				ConnectionCount: 7 + i, ConnectionMedianLatencyMs: 8000,
				ConnectionsByProto: map[string]int64{"TCP": 1},
			},
		})
		require.NoError(t, err)

		_, err = agent2.UpdateStats(ctx, &agentproto.UpdateStatsRequest{
			Stats: &agentproto.Stats{
				TxBytes: 2 + i, RxBytes: 4 + i,
				SessionCountVscode: 6 + i, SessionCountJetbrains: 8 + i, SessionCountReconnectingPty: 10 + i, SessionCountSsh: 12 + i,
				ConnectionCount: 8 + i, ConnectionMedianLatencyMs: 10000,
				ConnectionsByProto: map[string]int64{"TCP": 1},
			},
		})
		require.NoError(t, err)

		_, err = agent3.UpdateStats(ctx, &agentproto.UpdateStatsRequest{
			Stats: &agentproto.Stats{
				TxBytes: 3 + i, RxBytes: 6 + i,
				SessionCountVscode: 12 + i, SessionCountJetbrains: 14 + i, SessionCountReconnectingPty: 16 + i, SessionCountSsh: 18 + i,
				ConnectionCount: 9 + i, ConnectionMedianLatencyMs: 12000,
				ConnectionsByProto: map[string]int64{"TCP": 1},
			},
		})
		require.NoError(t, err)
	}

	// Ensure that all stats are flushed to the database
	// before we query them. We do not expect any more stats
	// to be posted after this.
	closeBatcher()

	// when
	//
	// Set initialCreateAfter to some time in the past, so that AgentStats would include all above PostStats,
	// and it doesn't depend on the real time.
	closeFunc, err := prometheusmetrics.AgentStats(ctx, slogtest.Make(t, &slogtest.Options{
		IgnoreErrors: true,
	}), registry, db, time.Now().Add(-time.Minute), time.Millisecond, agentmetrics.LabelAll, false)
	require.NoError(t, err)
	t.Cleanup(closeFunc)

	// then
	goldenFile, err := os.ReadFile("testdata/agent-stats.json")
	require.NoError(t, err)
	golden := map[string]int{}
	err = json.Unmarshal(goldenFile, &golden)
	require.NoError(t, err)

	collected := map[string]int{}
	var executionSeconds bool
	assert.Eventually(t, func() bool {
		metrics, err := registry.Gather()
		assert.NoError(t, err)

		if len(metrics) < 1 {
			return false
		}

		for _, metric := range metrics {
			switch metric.GetName() {
			case "coderd_prometheusmetrics_agentstats_execution_seconds":
				executionSeconds = true
			case "coderd_agentstats_app_info":
				// Registry metadata is independent of the agent statistics.
			case "coderd_agentstats_session_count":
				for _, m := range metric.Metric {
					labels := map[string]string{}
					for _, label := range m.Label {
						labels[label.GetName()] = label.GetValue()
					}
					require.NotContains(t, labels, "family")
					// username:workspace:agent:metric_app=value = count
					key := labels["username"] + ":" + labels["workspace_name"] + ":" + labels["agent_name"] +
						":" + metric.GetName() + "_app=" + labels["app_name"]
					collected[key] = int(m.Gauge.GetValue())
				}
			case "coderd_agentstats_connection_count",
				"coderd_agentstats_connection_median_latency_seconds",
				"coderd_agentstats_rx_bytes",
				"coderd_agentstats_tx_bytes",
				"coderd_agentstats_session_count_jetbrains",
				"coderd_agentstats_session_count_reconnecting_pty",
				"coderd_agentstats_session_count_ssh",
				"coderd_agentstats_session_count_vscode":
				for _, m := range metric.Metric {
					// Keys have the form username:workspace:agent:metric.
					collected[m.Label[1].GetValue()+":"+m.Label[2].GetValue()+":"+m.Label[0].GetValue()+":"+metric.GetName()] = int(m.Gauge.GetValue())
				}
			default:
				require.FailNowf(t, "unexpected metric collected", "metric: %s", metric.GetName())
			}
		}
		return executionSeconds && reflect.DeepEqual(golden, collected)
	}, testutil.WaitShort, testutil.IntervalFast)

	// Keep this assertion, so that "go test" can print differences instead of "Condition never satisfied"
	assert.EqualValues(t, golden, collected)
}

// sessionStatsStore hands each poll the next scripted response.
type sessionStatsStore struct {
	database.Store
	responses chan sessionStatsResponse
}

type sessionStatsResponse struct {
	rows []database.GetWorkspaceAgentStatsAndLabelsRow
	err  error
}

func (s *sessionStatsStore) GetWorkspaceAgentStatsAndLabels(ctx context.Context, _ time.Time) ([]database.GetWorkspaceAgentStatsAndLabelsRow, error) {
	select {
	case response := <-s.responses:
		return response.rows, response.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *sessionStatsStore) GetWorkspaceAgentUsageStatsAndLabels(ctx context.Context, since time.Time) ([]database.GetWorkspaceAgentUsageStatsAndLabelsRow, error) {
	rows, err := s.GetWorkspaceAgentStatsAndLabels(ctx, since)
	converted := make([]database.GetWorkspaceAgentUsageStatsAndLabelsRow, len(rows))
	for i, row := range rows {
		converted[i] = database.GetWorkspaceAgentUsageStatsAndLabelsRow(row)
	}
	return converted, err
}

func TestAgentStatsSessionCounts(t *testing.T) {
	t.Parallel()

	for name, usage := range map[string]bool{"Stats": false, "Usage": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			store := &sessionStatsStore{responses: make(chan sessionStatsResponse)}
			registry := prometheus.NewRegistry()
			closeFn, err := prometheusmetrics.AgentStats(ctx, slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), registry, store,
				time.Now().Add(-time.Minute), time.Millisecond, []string{agentmetrics.LabelUsername}, usage)
			require.NoError(t, err)
			t.Cleanup(closeFn)

			// Registry metadata is available before any statistics arrive,
			// including apps without sessions and regardless of identity labels.
			appInfo := func() map[string]codersdk.AppFamilyName {
				t.Helper()
				metrics, err := registry.Gather()
				require.NoError(t, err)
				result := map[string]codersdk.AppFamilyName{}
				for _, metric := range metrics {
					if metric.GetName() != "coderd_agentstats_app_info" {
						continue
					}
					for _, m := range metric.Metric {
						labels := map[string]string{}
						for _, label := range m.Label {
							labels[label.GetName()] = label.GetValue()
						}
						require.Len(t, labels, 2)
						require.Contains(t, labels, "app_name")
						require.Contains(t, labels, "family")
						require.NotContains(t, result, labels["app_name"])
						require.Equal(t, float64(1), m.GetGauge().GetValue())
						result[labels["app_name"]] = codersdk.AppFamilyName(labels["family"])
					}
				}
				return result
			}
			require.Equal(t, codersdk.SessionCountAppFamilies(), appInfo())

			polls := uint64(0)
			poll := func(response sessionStatsResponse) {
				t.Helper()
				select {
				case store.responses <- response:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				polls++
				// The histogram sample is the only signal that the collector
				// finished this cycle. The phases asserting unchanged counts rely
				// on AgentStats recording it after committing the gauges. If that
				// order changes, those phases still pass but no longer prove
				// anything. See "Wait for Full Completion before Asserting" in
				// .claude/docs/TESTING.md.
				require.Eventually(t, func() bool {
					executions := promhelp.MetricValue(t, registry,
						"coderd_prometheusmetrics_agentstats_execution_seconds", prometheus.Labels{})
					return executions.GetHistogram().GetSampleCount() >= polls
				}, testutil.WaitShort, testutil.IntervalFast)
			}
			counts := func(t require.TestingT) map[string]float64 {
				if h, ok := t.(interface{ Helper() }); ok {
					h.Helper()
				}
				metrics, err := registry.Gather()
				require.NoError(t, err)
				result := map[string]float64{}
				for _, family := range metrics {
					if family.GetName() != "coderd_agentstats_session_count" {
						continue
					}
					for _, m := range family.Metric {
						labels := map[string]string{}
						for _, label := range m.Label {
							labels[label.GetName()] = label.GetValue()
						}
						require.Len(t, labels, 2, "username plus app_name")
						require.NotContains(t, labels, "family")
						require.Equal(t, "alice", labels["username"])
						result[labels["app_name"]] = m.GetGauge().GetValue()
					}
				}
				return result
			}
			row := func(raw string) database.GetWorkspaceAgentStatsAndLabelsRow {
				return database.GetWorkspaceAgentStatsAndLabelsRow{Username: "alice", SessionCounts: json.RawMessage(raw)}
			}

			poll(sessionStatsResponse{rows: []database.GetWorkspaceAgentStatsAndLabelsRow{
				row(`{"cursor":2,"vscode":1,"future_ide":4}`),
				row(`{"cursor":3}`),
				row(`not-json`),
			}})
			expected := map[string]float64{"cursor": 5, "vscode": 1, "future_ide": 4}
			// The session counts are committed separately from the execution
			// histogram that poll waits on, so the poll waits for the counts
			// themselves.
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				assert.Equal(c, expected, counts(c))
			}, testutil.WaitShort, testutil.IntervalFast)

			poll(sessionStatsResponse{err: xerrors.New("query failed")})
			require.Equal(t, expected, counts(t), "failed query must retain the last snapshot")

			poll(sessionStatsResponse{})
			require.Equal(t, expected, counts(t), "empty window must retain the last snapshot")
			require.Equal(t, codersdk.SessionCountAppFamilies(), appInfo(), "statistics must not change registry metadata")

			poll(sessionStatsResponse{rows: []database.GetWorkspaceAgentStatsAndLabelsRow{row(`{"vscode":7}`)}})
			// As in the first phase, the poll waits for the counts themselves.
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				assert.Equal(c, map[string]float64{"vscode": 7}, counts(c), "apps no longer reported must be dropped")
			}, testutil.WaitShort, testutil.IntervalFast)
		})
	}
}

func TestAgentStatsAggregatedCounts(t *testing.T) {
	t.Parallel()

	alice := database.GetWorkspaceAgentStatsAndLabelsRow{
		Username: "alice", WorkspaceName: "ws-a", AgentName: "main",
		ConnectionCount: 2,
		SessionCounts:   json.RawMessage(`{"vscode":1,"intellij":2,"reconnecting_pty":3,"ssh":4}`),
	}
	bob := database.GetWorkspaceAgentStatsAndLabelsRow{
		Username: "bob", WorkspaceName: "ws-b", AgentName: "main",
		ConnectionCount: 5,
		SessionCounts:   json.RawMessage(`{"cursor":10,"goland":20,"reconnecting_pty":30,"zed":40}`),
	}
	// A fast restart reports the old build's agent next to its replacement
	// under the same username, workspace name, and agent name.
	aliceReplacement := bob
	aliceReplacement.Username, aliceReplacement.WorkspaceName = alice.Username, alice.WorkspaceName

	for _, tc := range []struct {
		name   string
		labels []string
		rows   []database.GetWorkspaceAgentStatsAndLabelsRow
		series prometheus.Labels
		// want holds one value per count gauge, in the order of countGauges.
		want []int
	}{
		{
			// Agents sharing a name collapse onto one series when aggregating
			// by agent name, so each count gauge reports their total.
			// template_name is accepted but dropped, leaving agent_name.
			name:   "AggregatedAgentsSum",
			labels: []string{agentmetrics.LabelAgentName, agentmetrics.LabelTemplateName},
			rows:   []database.GetWorkspaceAgentStatsAndLabelsRow{alice, bob},
			series: prometheus.Labels{agentmetrics.LabelAgentName: "main"},
			want:   []int{7, 11, 22, 33, 44, 33},
		},
		{
			// The default labels give each live agent its own series, so a
			// superseded agent must not add its last counts to its replacement.
			name:   "SupersededAgentNotSummed",
			rows:   []database.GetWorkspaceAgentStatsAndLabelsRow{alice, aliceReplacement},
			series: prometheus.Labels{agentmetrics.LabelUsername: "alice", agentmetrics.LabelWorkspaceName: "ws-a", agentmetrics.LabelAgentName: "main"},
			want:   []int{5, 10, 20, 30, 40, 30},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			store := &sessionStatsStore{responses: make(chan sessionStatsResponse)}
			registry := prometheus.NewRegistry()
			closeFn, err := prometheusmetrics.AgentStats(ctx, slogtest.Make(t, nil), registry, store,
				time.Now().Add(-time.Minute), time.Millisecond, tc.labels, false)
			require.NoError(t, err)
			t.Cleanup(closeFn)

			select {
			case store.responses <- sessionStatsResponse{rows: tc.rows}:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			// AgentStats records the execution sample after committing the gauges.
			require.Eventually(t, func() bool {
				executions := promhelp.MetricValue(t, registry,
					"coderd_prometheusmetrics_agentstats_execution_seconds", prometheus.Labels{})
				return executions.GetHistogram().GetSampleCount() >= 1
			}, testutil.WaitShort, testutil.IntervalFast)

			appSeries := maps.Clone(tc.series)
			appSeries["app_name"] = "reconnecting_pty"
			countGauges := []struct {
				name   string
				labels prometheus.Labels
			}{
				{"coderd_agentstats_connection_count", tc.series},
				{"coderd_agentstats_session_count_vscode", tc.series},
				{"coderd_agentstats_session_count_jetbrains", tc.series},
				{"coderd_agentstats_session_count_reconnecting_pty", tc.series},
				{"coderd_agentstats_session_count_ssh", tc.series},
				{"coderd_agentstats_session_count", appSeries},
			}
			require.Len(t, tc.want, len(countGauges))
			for i, gauge := range countGauges {
				assert.Equal(t, tc.want[i], promhelp.GaugeValue(t, registry, gauge.name, gauge.labels), gauge.name)
			}
		})
	}
}

func TestExperimentsMetric(t *testing.T) {
	t.Parallel()

	if len(codersdk.ExperimentsSafe) == 0 {
		t.Skip("No experiments are currently defined; skipping test.")
	}

	tests := []struct {
		name        string
		experiments codersdk.Experiments
		expected    map[codersdk.Experiment]float64
	}{
		{
			name: "Enabled experiment is exported in metrics",
			experiments: codersdk.Experiments{
				codersdk.ExperimentsSafe[0],
			},
			expected: map[codersdk.Experiment]float64{
				codersdk.ExperimentsSafe[0]: 1,
			},
		},
		{
			name:        "Disabled experiment is exported in metrics",
			experiments: codersdk.Experiments{},
			expected: map[codersdk.Experiment]float64{
				codersdk.ExperimentsSafe[0]: 0,
			},
		},
		{
			name:        "Unknown experiment is not exported in metrics",
			experiments: codersdk.Experiments{codersdk.Experiment("bob")},
			expected:    map[codersdk.Experiment]float64{},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			reg := prometheus.NewRegistry()

			require.NoError(t, prometheusmetrics.Experiments(reg, tc.experiments))

			out, err := reg.Gather()
			require.NoError(t, err)
			require.Lenf(t, out, 1, "unexpected number of registered metrics")

			seen := make(map[codersdk.Experiment]float64)

			for _, metric := range out[0].GetMetric() {
				require.Equal(t, "coderd_experiments", out[0].GetName())

				labels := metric.GetLabel()
				require.Lenf(t, labels, 1, "unexpected number of labels")

				experiment := codersdk.Experiment(labels[0].GetValue())
				value := metric.GetGauge().GetValue()

				seen[experiment] = value

				expectedValue := 0

				// Find experiment we expect to be enabled.
				for _, exp := range tc.experiments {
					if experiment == exp {
						expectedValue = 1
						break
					}
				}

				require.EqualValuesf(t, expectedValue, value, "expected %d value for experiment %q", expectedValue, experiment)
			}

			// We don't want to define the state of all experiments because codersdk.ExperimentAll will change at some
			// point and break these tests; so we only validate the experiments we know about.
			for exp, val := range seen {
				expectedVal, found := tc.expected[exp]
				if !found {
					t.Logf("ignoring experiment %q; it is not listed in expectations", exp)
					continue
				}
				require.Equalf(t, expectedVal, val, "experiment %q did not match expected value %v", exp, expectedVal)
			}
		})
	}
}

func TestBuildInfo(t *testing.T) {
	t.Parallel()

	reg := prometheus.NewRegistry()
	version := "v2.15.0+abc1234"
	revision := "abc1234def5678"

	require.NoError(t, prometheusmetrics.BuildInfo(reg, version, revision))

	out, err := reg.Gather()
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.Equal(t, "coderd_build_info", out[0].GetName())

	metrics := out[0].GetMetric()
	require.Len(t, metrics, 1)

	// Labels are sorted alphabetically by Prometheus.
	labels := metrics[0].GetLabel()
	require.Len(t, labels, 2)
	require.Equal(t, "revision", labels[0].GetName())
	require.Equal(t, revision, labels[0].GetValue())
	require.Equal(t, "version", labels[1].GetName())
	require.Equal(t, version, labels[1].GetValue())
	require.Equal(t, float64(1), metrics[0].GetGauge().GetValue())
}

func prepareWorkspaceAndAgent(ctx context.Context, t *testing.T, client *codersdk.Client, user codersdk.CreateFirstUserResponse, workspaceNum int) agentproto.DRPCAgentClient {
	authToken := uuid.NewString()

	version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
		Parse:          echo.ParseComplete,
		ProvisionPlan:  echo.PlanComplete,
		ProvisionGraph: echo.ProvisionGraphWithAgent(authToken),
	})
	template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	workspace := coderdtest.CreateWorkspace(t, client, template.ID, func(cwr *codersdk.CreateWorkspaceRequest) {
		cwr.Name = fmt.Sprintf("workspace-%d", workspaceNum)
	})
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)

	ac := agentsdk.New(client.URL, agentsdk.WithFixedToken(authToken))
	conn, err := ac.ConnectRPC(ctx)
	require.NoError(t, err)
	agentAPI := agentproto.NewDRPCAgentClient(conn)
	return agentAPI
}

var (
	templateA        = uuid.New()
	templateVersionA = uuid.New()
	templateB        = uuid.New()
	templateVersionB = uuid.New()
)

func insertTemplates(t *testing.T, db database.Store, u database.User, org database.Organization) {
	require.NoError(t, db.InsertTemplate(context.Background(), database.InsertTemplateParams{
		ID:                  templateA,
		Name:                "template-a",
		Provisioner:         database.ProvisionerTypeTerraform,
		MaxPortSharingLevel: database.AppSharingLevelAuthenticated,
		CreatedBy:           u.ID,
		OrganizationID:      org.ID,
		CorsBehavior:        database.CorsBehaviorSimple,
	}))
	pj := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{})

	require.NoError(t, db.InsertTemplateVersion(context.Background(), database.InsertTemplateVersionParams{
		ID:             templateVersionA,
		TemplateID:     uuid.NullUUID{UUID: templateA},
		Name:           "version-1a",
		JobID:          pj.ID,
		OrganizationID: org.ID,
		CreatedBy:      u.ID,
	}))

	require.NoError(t, db.InsertTemplate(context.Background(), database.InsertTemplateParams{
		ID:                  templateB,
		Name:                "template-b",
		Provisioner:         database.ProvisionerTypeTerraform,
		MaxPortSharingLevel: database.AppSharingLevelAuthenticated,
		CreatedBy:           u.ID,
		OrganizationID:      org.ID,
		CorsBehavior:        database.CorsBehaviorSimple,
	}))

	require.NoError(t, db.InsertTemplateVersion(context.Background(), database.InsertTemplateVersionParams{
		ID:             templateVersionB,
		TemplateID:     uuid.NullUUID{UUID: templateB},
		Name:           "version-1b",
		JobID:          pj.ID,
		OrganizationID: org.ID,
		CreatedBy:      u.ID,
	}))
}

func insertRunning(t *testing.T, db database.Store, u database.User, org database.Organization) database.ProvisionerJob {
	var templateID, templateVersionID uuid.UUID
	rnd, err := cryptorand.Intn(10)
	require.NoError(t, err)

	pairs := []struct {
		tplID     uuid.UUID
		versionID uuid.UUID
	}{
		{templateA, templateVersionA},
		{templateB, templateVersionB},
	}
	for _, pair := range pairs {
		_, err := db.GetTemplateByID(context.Background(), pair.tplID)
		if errors.Is(err, sql.ErrNoRows) {
			_ = dbgen.Template(t, db, database.Template{
				ID:             pair.tplID,
				OrganizationID: org.ID,
				CreatedBy:      u.ID,
			})
			_ = dbgen.TemplateVersion(t, db, database.TemplateVersion{
				ID:             pair.versionID,
				OrganizationID: org.ID,
				CreatedBy:      u.ID,
			})
		} else {
			require.NoError(t, err)
		}
	}

	if rnd > 5 {
		templateID = templateB
		templateVersionID = templateVersionB
	} else {
		templateID = templateA
		templateVersionID = templateVersionA
	}

	workspace, err := db.InsertWorkspace(context.Background(), database.InsertWorkspaceParams{
		ID:               uuid.New(),
		OwnerID:          u.ID,
		Name:             uuid.NewString(),
		TemplateID:       templateID,
		AutomaticUpdates: database.AutomaticUpdatesNever,
		OrganizationID:   org.ID,
	})
	require.NoError(t, err)

	job, err := db.InsertProvisionerJob(context.Background(), database.InsertProvisionerJobParams{
		ID:             uuid.New(),
		CreatedAt:      dbtime.Now(),
		UpdatedAt:      dbtime.Now(),
		Provisioner:    database.ProvisionerTypeEcho,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		Input:          json.RawMessage("{}"),
		OrganizationID: org.ID,
	})
	require.NoError(t, err)
	err = db.InsertWorkspaceBuild(context.Background(), database.InsertWorkspaceBuildParams{
		DeadlineReason:    database.WorkspaceBuildDeadlineReasonBuild,
		ID:                uuid.New(),
		WorkspaceID:       workspace.ID,
		JobID:             job.ID,
		BuildNumber:       1,
		Transition:        database.WorkspaceTransitionStart,
		Reason:            database.BuildReasonInitiator,
		TemplateVersionID: templateVersionID,
		InitiatorID:       u.ID,
	})
	require.NoError(t, err)
	// This marks the job as started.
	_, err = db.AcquireProvisionerJob(context.Background(), database.AcquireProvisionerJobParams{
		OrganizationID: job.OrganizationID,
		StartedAt: sql.NullTime{
			Time:  dbtime.Now(),
			Valid: true,
		},
		Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
		ProvisionerTags: must(json.Marshal(job.Tags)),
	})
	require.NoError(t, err)
	return job
}

func insertCanceled(t *testing.T, db database.Store, u database.User, org database.Organization) {
	job := insertRunning(t, db, u, org)
	err := db.UpdateProvisionerJobWithCancelByID(context.Background(), database.UpdateProvisionerJobWithCancelByIDParams{
		ID: job.ID,
		CanceledAt: sql.NullTime{
			Time:  dbtime.Now(),
			Valid: true,
		},
	})
	require.NoError(t, err)
	err = db.UpdateProvisionerJobWithCompleteByID(context.Background(), database.UpdateProvisionerJobWithCompleteByIDParams{
		ID: job.ID,
		CompletedAt: sql.NullTime{
			Time:  dbtime.Now(),
			Valid: true,
		},
	})
	require.NoError(t, err)
}

func insertFailed(t *testing.T, db database.Store, u database.User, org database.Organization) {
	job := insertRunning(t, db, u, org)
	err := db.UpdateProvisionerJobWithCompleteByID(context.Background(), database.UpdateProvisionerJobWithCompleteByIDParams{
		ID: job.ID,
		CompletedAt: sql.NullTime{
			Time:  dbtime.Now(),
			Valid: true,
		},
		Error: sql.NullString{
			String: "failed",
			Valid:  true,
		},
	})
	require.NoError(t, err)
}

func insertSuccess(t *testing.T, db database.Store, u database.User, org database.Organization) {
	job := insertRunning(t, db, u, org)
	err := db.UpdateProvisionerJobWithCompleteByID(context.Background(), database.UpdateProvisionerJobWithCompleteByIDParams{
		ID: job.ID,
		CompletedAt: sql.NullTime{
			Time:  dbtime.Now(),
			Valid: true,
		},
	})
	require.NoError(t, err)
}

func insertDeleted(t *testing.T, db database.Store, u database.User, org database.Organization) {
	job := insertRunning(t, db, u, org)
	err := db.UpdateProvisionerJobWithCompleteByID(context.Background(), database.UpdateProvisionerJobWithCompleteByIDParams{
		ID: job.ID,
		CompletedAt: sql.NullTime{
			Time:  dbtime.Now(),
			Valid: true,
		},
	})
	require.NoError(t, err)

	build, err := db.GetWorkspaceBuildByJobID(context.Background(), job.ID)
	require.NoError(t, err)

	err = db.UpdateWorkspaceDeletedByID(context.Background(), database.UpdateWorkspaceDeletedByIDParams{
		ID:      build.WorkspaceID,
		Deleted: true,
	})
	require.NoError(t, err)
}
