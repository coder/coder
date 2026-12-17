package database_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/migrations"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/usage/usagetypes"
	"github.com/coder/coder/v2/coderd/util/slice"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestGetDeploymentWorkspaceAgentStats(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}
	t.Run("Aggregates", func(t *testing.T) {
		t.Parallel()
		sqlDB := testSQLDB(t)
		err := migrations.Up(sqlDB)
		require.NoError(t, err)
		db := database.New(sqlDB)
		ctx := context.Background()
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 2,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})
		stats, err := db.GetDeploymentWorkspaceAgentStats(ctx, dbtime.Now().Add(-time.Hour))
		require.NoError(t, err)

		require.Equal(t, int64(2), stats.WorkspaceTxBytes)
		require.Equal(t, int64(2), stats.WorkspaceRxBytes)
		require.Equal(t, 1.5, stats.WorkspaceConnectionLatency50)
		require.Equal(t, 1.95, stats.WorkspaceConnectionLatency95)
		require.Equal(t, int64(2), sessionFamilyCounts(t, stats.SessionCounts)["vscode"])
	})

	t.Run("GroupsByAgentID", func(t *testing.T) {
		t.Parallel()

		sqlDB := testSQLDB(t)
		err := migrations.Up(sqlDB)
		require.NoError(t, err)
		db := database.New(sqlDB)
		ctx := context.Background()
		agentID := uuid.New()
		insertTime := dbtime.Now()
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime.Add(-time.Second),
			AgentID:                   agentID,
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			// Ensure this stat is newer!
			CreatedAt:                 insertTime,
			AgentID:                   agentID,
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 2,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})
		stats, err := db.GetDeploymentWorkspaceAgentStats(ctx, dbtime.Now().Add(-time.Hour))
		require.NoError(t, err)

		require.Equal(t, int64(2), stats.WorkspaceTxBytes)
		require.Equal(t, int64(2), stats.WorkspaceRxBytes)
		require.Equal(t, 1.5, stats.WorkspaceConnectionLatency50)
		require.Equal(t, 1.95, stats.WorkspaceConnectionLatency95)
		require.Equal(t, int64(1), sessionFamilyCounts(t, stats.SessionCounts)["vscode"])
	})

	// The per-app sums live in their own subquery, because decomposing
	// session_counts in the FROM clause emits one row per app name and
	// multiplies every other aggregate.
	t.Run("MultipleAppNamesDoNotMultiplyAggregates", func(t *testing.T) {
		t.Parallel()

		sqlDB := testSQLDB(t)
		err := migrations.Up(sqlDB)
		require.NoError(t, err)
		db := database.New(sqlDB)
		ctx := context.Background()
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			AgentID:                   uuid.New(),
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 1, "jetbrains": 1, "ssh": 1}),
		})

		stats, err := db.GetDeploymentWorkspaceAgentStats(ctx, dbtime.Now().Add(-time.Hour))
		require.NoError(t, err)

		require.Equal(t, int64(1), stats.WorkspaceTxBytes, "bytes must not be multiplied by the app name count")
		require.Equal(t, int64(1), stats.WorkspaceRxBytes)
		require.Equal(t, float64(1), stats.WorkspaceConnectionLatency50)
		require.Equal(t, float64(1), stats.WorkspaceConnectionLatency95)
		counts := sessionFamilyCounts(t, stats.SessionCounts)
		require.Equal(t, int64(1), counts["vscode"])
		require.Equal(t, int64(1), counts["jetbrains"])
		require.Equal(t, int64(1), counts["ssh"])
	})
}

// The per-agent sessions come from a separate CTE that is joined back, so an
// agent whose latest row reports no sessions must keep its row with zero
// sessions instead of disappearing or inheriting the previous row's counts.
func TestGetWorkspaceAgentStats(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	require.NoError(t, migrations.Up(sqlDB))
	db := database.New(sqlDB)
	ctx := context.Background()
	now := dbtime.Now()

	// The query groups by the owner columns, so both rows must share them.
	owner := database.WorkspaceAgentStat{
		UserID:      uuid.New(),
		AgentID:     uuid.New(),
		WorkspaceID: uuid.New(),
		TemplateID:  uuid.New(),
	}

	stat := owner
	stat.CreatedAt = now.Add(-2 * time.Minute)
	stat.RxBytes = 10
	stat.TxBytes = 1
	stat.ConnectionMedianLatencyMS = 5
	stat.SessionCounts = dbgen.SessionCounts(t, map[string]int64{"vscode": 2})
	dbgen.WorkspaceAgentStat(t, db, stat)

	stat = owner
	stat.CreatedAt = now.Add(-time.Minute)
	stat.RxBytes = 10
	stat.TxBytes = 1
	stat.ConnectionMedianLatencyMS = 5
	dbgen.WorkspaceAgentStat(t, db, stat)

	stats, err := db.GetWorkspaceAgentStats(ctx, now.Add(-time.Hour))
	require.NoError(t, err)
	require.Len(t, stats, 1, "an agent whose latest row reports no sessions must keep its row")
	require.Equal(t, owner.AgentID, stats[0].AgentID)
	require.Empty(t, sessionFamilyCounts(t, stats[0].SessionCounts),
		"the previous row's sessions must not be resurrected")
	require.Equal(t, int64(20), stats[0].WorkspaceRxBytes)
	require.Equal(t, int64(2), stats[0].WorkspaceTxBytes)
}

func TestGetDeploymentWorkspaceAgentUsageStats(t *testing.T) {
	t.Parallel()

	t.Run("Aggregates", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		authz := rbac.NewAuthorizer(prometheus.NewRegistry())
		db = dbauthz.New(db, authz, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())
		ctx := context.Background()
		agentID := uuid.New()
		// Since the queries exclude the current minute
		insertTime := dbtime.Now().Add(-time.Minute)

		// Old stats
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime.Add(-time.Minute),
			AgentID:                   agentID,
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"ssh": 4, "vscode": 3}), // Should be ignored.
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime.Add(-time.Minute),
			AgentID:       agentID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime.Add(-time.Minute),
			AgentID:       agentID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"reconnecting_pty": 1}),
		})

		// Latest stats
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime,
			AgentID:                   agentID,
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 2,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"ssh": 3, "vscode": 1}), // Should be ignored.
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agentID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agentID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"ssh": 1}),
		})

		stats, err := db.GetDeploymentWorkspaceAgentUsageStats(ctx, dbtime.Now().Add(-time.Hour))
		require.NoError(t, err)

		require.Equal(t, int64(2), stats.WorkspaceTxBytes)
		require.Equal(t, int64(2), stats.WorkspaceRxBytes)
		require.Equal(t, 1.5, stats.WorkspaceConnectionLatency50)
		require.Equal(t, 1.95, stats.WorkspaceConnectionLatency95)
		require.Equal(t, int64(1), sessionFamilyCounts(t, stats.SessionCounts)["vscode"])
		require.Equal(t, int64(1), sessionFamilyCounts(t, stats.SessionCounts)["ssh"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats.SessionCounts)["reconnecting_pty"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats.SessionCounts)["jetbrains"])
	})

	t.Run("ExcludesStatsBeforeCutoffInSameMinute", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		authz := rbac.NewAuthorizer(prometheus.NewRegistry())
		db = dbauthz.New(db, authz, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())
		ctx := context.Background()
		agentID := uuid.New()
		minute := dbtime.Now().Add(-2 * time.Minute).Truncate(time.Minute)
		cutoff := minute.Add(30 * time.Second)

		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     minute.Add(10 * time.Second),
			AgentID:       agentID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"vscode": 4}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     minute.Add(40 * time.Second),
			AgentID:       agentID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"ssh": 1}),
		})

		stats, err := db.GetDeploymentWorkspaceAgentUsageStats(ctx, cutoff)
		require.NoError(t, err)
		require.Zero(t, sessionFamilyCounts(t, stats.SessionCounts)["vscode"])
		require.Equal(t, int64(1), sessionFamilyCounts(t, stats.SessionCounts)["ssh"])
	})

	t.Run("NoUsage", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		authz := rbac.NewAuthorizer(prometheus.NewRegistry())
		db = dbauthz.New(db, authz, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())
		ctx := context.Background()
		agentID := uuid.New()
		// Since the queries exclude the current minute
		insertTime := dbtime.Now().Add(-time.Minute)

		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime,
			AgentID:                   agentID,
			TxBytes:                   3,
			RxBytes:                   4,
			ConnectionMedianLatencyMS: 2,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"ssh": 3, "vscode": 1}), // Should be ignored.
		})

		stats, err := db.GetDeploymentWorkspaceAgentUsageStats(ctx, dbtime.Now().Add(-time.Hour))
		require.NoError(t, err)

		require.Equal(t, int64(3), stats.WorkspaceTxBytes)
		require.Equal(t, int64(4), stats.WorkspaceRxBytes)
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats.SessionCounts)["vscode"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats.SessionCounts)["ssh"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats.SessionCounts)["reconnecting_pty"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats.SessionCounts)["jetbrains"])
	})
}

func TestGetEligibleProvisionerDaemonsByProvisionerJobIDs(t *testing.T) {
	t.Parallel()

	t.Run("NoJobsReturnsEmpty", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		daemons, err := db.GetEligibleProvisionerDaemonsByProvisionerJobIDs(context.Background(), []uuid.UUID{})
		require.NoError(t, err)
		require.Empty(t, daemons)
	})

	t.Run("MatchesProvisionerType", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			Provisioner:    database.ProvisionerTypeEcho,
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			},
		})

		matchingDaemon := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "matching-daemon",
			OrganizationID: org.ID,
			Provisioners:   []database.ProvisionerType{database.ProvisionerTypeEcho},
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			},
		})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "non-matching-daemon",
			OrganizationID: org.ID,
			Provisioners:   []database.ProvisionerType{database.ProvisionerTypeTerraform},
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			},
		})

		daemons, err := db.GetEligibleProvisionerDaemonsByProvisionerJobIDs(context.Background(), []uuid.UUID{job.ID})
		require.NoError(t, err)
		require.Len(t, daemons, 1)
		require.Equal(t, matchingDaemon.ID, daemons[0].ProvisionerDaemon.ID)
	})

	t.Run("MatchesOrganizationScope", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			Provisioner:    database.ProvisionerTypeEcho,
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
				provisionersdk.TagOwner: "",
			},
		})

		orgDaemon := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "org-daemon",
			OrganizationID: org.ID,
			Provisioners:   []database.ProvisionerType{database.ProvisionerTypeEcho},
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
				provisionersdk.TagOwner: "",
			},
		})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "user-daemon",
			OrganizationID: org.ID,
			Provisioners:   []database.ProvisionerType{database.ProvisionerTypeEcho},
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeUser,
			},
		})

		daemons, err := db.GetEligibleProvisionerDaemonsByProvisionerJobIDs(context.Background(), []uuid.UUID{job.ID})
		require.NoError(t, err)
		require.Len(t, daemons, 1)
		require.Equal(t, orgDaemon.ID, daemons[0].ProvisionerDaemon.ID)
	})

	t.Run("MatchesMultipleProvisioners", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			Provisioner:    database.ProvisionerTypeEcho,
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			},
		})

		daemon1 := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "daemon-1",
			OrganizationID: org.ID,
			Provisioners:   []database.ProvisionerType{database.ProvisionerTypeEcho},
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			},
		})

		daemon2 := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "daemon-2",
			OrganizationID: org.ID,
			Provisioners:   []database.ProvisionerType{database.ProvisionerTypeEcho},
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			},
		})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "daemon-3",
			OrganizationID: org.ID,
			Provisioners:   []database.ProvisionerType{database.ProvisionerTypeTerraform},
			Tags: database.StringMap{
				provisionersdk.TagScope: provisionersdk.ScopeOrganization,
			},
		})

		daemons, err := db.GetEligibleProvisionerDaemonsByProvisionerJobIDs(context.Background(), []uuid.UUID{job.ID})
		require.NoError(t, err)
		require.Len(t, daemons, 2)

		daemonIDs := []uuid.UUID{daemons[0].ProvisionerDaemon.ID, daemons[1].ProvisionerDaemon.ID}
		require.ElementsMatch(t, []uuid.UUID{daemon1.ID, daemon2.ID}, daemonIDs)
	})

	t.Run("JobTypes", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		tags := database.StringMap{"pool": "a"}

		foundationBuild := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeFoundationBuild,
			Tags:           tags,
		})
		workspaceBuild := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			Tags:           tags,
		})
		importsOnly := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			OrganizationID: org.ID,
			Tags:           tags,
			JobTypes:       []database.ProvisionerJobType{database.ProvisionerJobTypeTemplateVersionImport},
		})
		defaultTypes := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			OrganizationID: org.ID,
			Tags:           tags,
		})
		withFoundationBuilds := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			OrganizationID: org.ID,
			Tags:           tags,
			JobTypes:       append(database.DefaultProvisionerDaemonJobTypes(), database.ProvisionerJobTypeFoundationBuild),
		})

		rows, err := db.GetEligibleProvisionerDaemonsByProvisionerJobIDs(context.Background(), []uuid.UUID{foundationBuild.ID, workspaceBuild.ID})
		require.NoError(t, err)

		daemonIDsByJob := map[uuid.UUID][]uuid.UUID{}
		for _, row := range rows {
			daemonIDsByJob[row.JobID] = append(daemonIDsByJob[row.JobID], row.ProvisionerDaemon.ID)
		}
		require.NotContains(t, daemonIDsByJob[workspaceBuild.ID], importsOnly.ID)
		require.ElementsMatch(t, []uuid.UUID{withFoundationBuilds.ID}, daemonIDsByJob[foundationBuild.ID])
		require.ElementsMatch(t, []uuid.UUID{defaultTypes.ID, withFoundationBuilds.ID}, daemonIDsByJob[workspaceBuild.ID])
	})
}

func TestGetProvisionerDaemonsWithStatusByOrganization(t *testing.T) {
	t.Parallel()

	t.Run("NoDaemonsInOrgReturnsEmpty", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		otherOrg := dbgen.Organization(t, db, database.Organization{})
		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "non-matching-daemon",
			OrganizationID: otherOrg.ID,
		})
		daemons, err := db.GetProvisionerDaemonsWithStatusByOrganization(context.Background(), database.GetProvisionerDaemonsWithStatusByOrganizationParams{
			OrganizationID: org.ID,
		})
		require.NoError(t, err)
		require.Empty(t, daemons)
	})

	t.Run("MatchesProvisionerIDs", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		matchingDaemon0 := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "matching-daemon0",
			OrganizationID: org.ID,
		})
		matchingDaemon1 := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "matching-daemon1",
			OrganizationID: org.ID,
		})
		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "non-matching-daemon",
			OrganizationID: org.ID,
		})

		daemons, err := db.GetProvisionerDaemonsWithStatusByOrganization(context.Background(), database.GetProvisionerDaemonsWithStatusByOrganizationParams{
			OrganizationID: org.ID,
			IDs:            []uuid.UUID{matchingDaemon0.ID, matchingDaemon1.ID},
			Offline:        sql.NullBool{Bool: true, Valid: true},
		})
		require.NoError(t, err)
		require.Len(t, daemons, 2)
		if daemons[0].ProvisionerDaemon.ID != matchingDaemon0.ID {
			daemons[0], daemons[1] = daemons[1], daemons[0]
		}
		require.Equal(t, matchingDaemon0.ID, daemons[0].ProvisionerDaemon.ID)
		require.Equal(t, matchingDaemon1.ID, daemons[1].ProvisionerDaemon.ID)
	})

	t.Run("MatchesTags", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		fooDaemon := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "foo-daemon",
			OrganizationID: org.ID,
			Tags: database.StringMap{
				"foo": "bar",
			},
		})
		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "baz-daemon",
			OrganizationID: org.ID,
			Tags: database.StringMap{
				"baz": "qux",
			},
		})

		daemons, err := db.GetProvisionerDaemonsWithStatusByOrganization(context.Background(), database.GetProvisionerDaemonsWithStatusByOrganizationParams{
			OrganizationID: org.ID,
			Tags:           database.StringMap{"foo": "bar"},
			Offline:        sql.NullBool{Bool: true, Valid: true},
		})
		require.NoError(t, err)
		require.Len(t, daemons, 1)
		require.Equal(t, fooDaemon.ID, daemons[0].ProvisionerDaemon.ID)
	})

	t.Run("UsesStaleInterval", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		daemon1 := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "stale-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-time.Hour),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-time.Hour),
			},
		})
		daemon2 := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "idle-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-(30 * time.Minute)),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-(30 * time.Minute)),
			},
		})

		daemons, err := db.GetProvisionerDaemonsWithStatusByOrganization(context.Background(), database.GetProvisionerDaemonsWithStatusByOrganizationParams{
			OrganizationID:  org.ID,
			StaleIntervalMS: 45 * time.Minute.Milliseconds(),
			Offline:         sql.NullBool{Bool: true, Valid: true},
		})
		require.NoError(t, err)
		require.Len(t, daemons, 2)

		if daemons[0].ProvisionerDaemon.ID != daemon1.ID {
			daemons[0], daemons[1] = daemons[1], daemons[0]
		}
		require.Equal(t, daemon1.ID, daemons[0].ProvisionerDaemon.ID)
		require.Equal(t, daemon2.ID, daemons[1].ProvisionerDaemon.ID)
		require.Equal(t, database.ProvisionerDaemonStatusOffline, daemons[0].Status)
		require.Equal(t, database.ProvisionerDaemonStatusIdle, daemons[1].Status)
	})

	t.Run("ExcludeOffline", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "offline-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-time.Hour),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-time.Hour),
			},
		})
		fooDaemon := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "foo-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-(30 * time.Minute)),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-(30 * time.Minute)),
			},
		})

		daemons, err := db.GetProvisionerDaemonsWithStatusByOrganization(context.Background(), database.GetProvisionerDaemonsWithStatusByOrganizationParams{
			OrganizationID:  org.ID,
			StaleIntervalMS: 45 * time.Minute.Milliseconds(),
		})
		require.NoError(t, err)
		require.Len(t, daemons, 1)

		require.Equal(t, fooDaemon.ID, daemons[0].ProvisionerDaemon.ID)
		require.Equal(t, database.ProvisionerDaemonStatusIdle, daemons[0].Status)
	})

	t.Run("IncludeOffline", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "offline-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-time.Hour),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-time.Hour),
			},
		})
		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "foo-daemon",
			OrganizationID: org.ID,
			Tags: database.StringMap{
				"foo": "bar",
			},
		})
		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "bar-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-(30 * time.Minute)),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-(30 * time.Minute)),
			},
		})

		daemons, err := db.GetProvisionerDaemonsWithStatusByOrganization(context.Background(), database.GetProvisionerDaemonsWithStatusByOrganizationParams{
			OrganizationID:  org.ID,
			StaleIntervalMS: 45 * time.Minute.Milliseconds(),
			Offline:         sql.NullBool{Bool: true, Valid: true},
		})
		require.NoError(t, err)
		require.Len(t, daemons, 3)

		statusCounts := make(map[database.ProvisionerDaemonStatus]int)
		for _, daemon := range daemons {
			statusCounts[daemon.Status]++
		}

		require.Equal(t, 2, statusCounts[database.ProvisionerDaemonStatusIdle])
		require.Equal(t, 1, statusCounts[database.ProvisionerDaemonStatusOffline])
	})

	t.Run("MatchesStatuses", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "offline-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-time.Hour),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-time.Hour),
			},
		})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "foo-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-(30 * time.Minute)),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-(30 * time.Minute)),
			},
		})

		type testCase struct {
			name        string
			statuses    []database.ProvisionerDaemonStatus
			expectedNum int
		}

		tests := []testCase{
			{
				name: "Get idle and offline",
				statuses: []database.ProvisionerDaemonStatus{
					database.ProvisionerDaemonStatusOffline,
					database.ProvisionerDaemonStatusIdle,
				},
				expectedNum: 2,
			},
			{
				name: "Get offline",
				statuses: []database.ProvisionerDaemonStatus{
					database.ProvisionerDaemonStatusOffline,
				},
				expectedNum: 1,
			},
			// Offline daemons should not be included without Offline param
			{
				name:        "Get idle - empty statuses",
				statuses:    []database.ProvisionerDaemonStatus{},
				expectedNum: 1,
			},
			{
				name:        "Get idle - nil statuses",
				statuses:    nil,
				expectedNum: 1,
			},
		}

		for _, tc := range tests {
			//nolint:tparallel,paralleltest
			t.Run(tc.name, func(t *testing.T) {
				daemons, err := db.GetProvisionerDaemonsWithStatusByOrganization(context.Background(), database.GetProvisionerDaemonsWithStatusByOrganizationParams{
					OrganizationID:  org.ID,
					StaleIntervalMS: 45 * time.Minute.Milliseconds(),
					Statuses:        tc.statuses,
				})
				require.NoError(t, err)
				require.Len(t, daemons, tc.expectedNum)
			})
		}
	})

	t.Run("FilterByMaxAge", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "foo-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-(45 * time.Minute)),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-(45 * time.Minute)),
			},
		})

		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:           "bar-daemon",
			OrganizationID: org.ID,
			CreatedAt:      dbtime.Now().Add(-(25 * time.Minute)),
			LastSeenAt: sql.NullTime{
				Valid: true,
				Time:  dbtime.Now().Add(-(25 * time.Minute)),
			},
		})

		type testCase struct {
			name        string
			maxAge      sql.NullInt64
			expectedNum int
		}

		tests := []testCase{
			{
				name:        "Max age 1 hour",
				maxAge:      sql.NullInt64{Int64: time.Hour.Milliseconds(), Valid: true},
				expectedNum: 2,
			},
			{
				name:        "Max age 30 minutes",
				maxAge:      sql.NullInt64{Int64: (30 * time.Minute).Milliseconds(), Valid: true},
				expectedNum: 1,
			},
			{
				name:        "Max age 15 minutes",
				maxAge:      sql.NullInt64{Int64: (15 * time.Minute).Milliseconds(), Valid: true},
				expectedNum: 0,
			},
			{
				name:        "No max age",
				maxAge:      sql.NullInt64{Valid: false},
				expectedNum: 2,
			},
		}
		for _, tc := range tests {
			//nolint:tparallel,paralleltest
			t.Run(tc.name, func(t *testing.T) {
				daemons, err := db.GetProvisionerDaemonsWithStatusByOrganization(context.Background(), database.GetProvisionerDaemonsWithStatusByOrganizationParams{
					OrganizationID:  org.ID,
					StaleIntervalMS: 60 * time.Minute.Milliseconds(),
					MaxAgeMs:        tc.maxAge,
				})
				require.NoError(t, err)
				require.Len(t, daemons, tc.expectedNum)
			})
		}
	})
}

func TestGetTemplateInsightsByTemplate(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := context.Background()
	startTime := dbtime.Now().Add(-10 * time.Minute).Truncate(time.Minute)
	endTime := startTime.Add(2 * time.Minute)

	insertStat := func(offset time.Duration, templateID, userID, workspaceID uuid.UUID, connections int64, counts map[string]int64) {
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:       startTime.Add(offset),
			TemplateID:      templateID,
			UserID:          userID,
			WorkspaceID:     workspaceID,
			AgentID:         uuid.New(),
			ConnectionCount: connections,
			SessionCounts:   dbgen.SessionCounts(t, counts),
		})
	}

	templateID := uuid.New()
	userID := uuid.New()
	workspaceID := uuid.New()
	otherWorkspaceID := uuid.New()

	// Activity is deduplicated by user and minute.
	insertStat(5*time.Second, templateID, userID, workspaceID, 1, map[string]int64{"ssh": 1, "vscode": 1})
	insertStat(20*time.Second, templateID, userID, workspaceID, 0, map[string]int64{"jetbrains": 1, "vscode": 1})
	insertStat(40*time.Second, templateID, userID, otherWorkspaceID, 0, map[string]int64{"reconnecting_pty": 1, "vscode": 1})
	insertStat(time.Minute+5*time.Second, templateID, userID, otherWorkspaceID, 1, map[string]int64{"ssh": 1, "vscode": 1})

	// A session without an app name is still activity.
	unattributedUserID := uuid.New()
	insertStat(10*time.Second, templateID, unattributedUserID, uuid.New(), 1, map[string]int64{"unknown": 1})

	// Connections are read across the whole minute, so an unattributed session
	// supplies the connection its user's attributed sessions lack.
	sharedConnectionTemplateID := uuid.New()
	sharedConnectionUserID := uuid.New()
	insertStat(15*time.Second, sharedConnectionTemplateID, sharedConnectionUserID, uuid.New(), 0, map[string]int64{"vscode": 1})
	insertStat(30*time.Second, sharedConnectionTemplateID, sharedConnectionUserID, uuid.New(), 1, map[string]int64{"unknown": 1})

	// Each app counts its own minutes, even when apps overlap.
	overlapTemplateID := uuid.New()
	overlapUserID := uuid.New()
	insertStat(5*time.Second, overlapTemplateID, overlapUserID, uuid.New(), 1, map[string]int64{"vscode": 1, "cursor": 1, "zed": 1, "ssh": 1})
	insertStat(10*time.Second, overlapTemplateID, overlapUserID, uuid.New(), 0, map[string]int64{"port_forwarding": 1, "some_new_ide": 1, "overflow": 1})
	insertStat(time.Minute+5*time.Second, overlapTemplateID, overlapUserID, uuid.New(), 0, map[string]int64{"cursor": 1})

	insights, err := db.GetTemplateInsightsByTemplate(ctx, templateInsightsByTemplateParams(t, startTime, endTime))
	require.NoError(t, err)
	byTemplate := make(map[uuid.UUID]database.GetTemplateInsightsByTemplateRow)
	for _, row := range insights {
		byTemplate[row.TemplateID] = row
	}
	require.Len(t, byTemplate, 3)
	require.EqualValues(t, 2, byTemplate[templateID].ActiveUsers)
	require.Equal(t, database.StringMapOfInt{"vscode": 120, "jetbrains": 60, "ssh": 120, "unknown": 60, "reconnecting_pty": 60}, byTemplate[templateID].SessionAppUsageSeconds)
	require.EqualValues(t, 1, byTemplate[sharedConnectionTemplateID].ActiveUsers)
	require.Equal(t, database.StringMapOfInt{"vscode": 60, "unknown": 60}, byTemplate[sharedConnectionTemplateID].SessionAppUsageSeconds)
	require.EqualValues(t, 1, byTemplate[overlapTemplateID].ActiveUsers)
	require.Equal(t, database.StringMapOfInt{"vscode": 60, "cursor": 120, "zed": 60, "ssh": 60, "some_new_ide": 60, "overflow": 60, "port_forwarding": 60}, byTemplate[overlapTemplateID].SessionAppUsageSeconds)
}

func templateInsightsByTemplateParams(t *testing.T, startTime, endTime time.Time) database.GetTemplateInsightsByTemplateParams {
	t.Helper()
	return database.GetTemplateInsightsByTemplateParams{StartTime: startTime, EndTime: endTime}
}

func TestGetTemplateParameterInsights(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	startTime := dbtime.Now().Add(-time.Hour).Truncate(time.Minute)
	endTime := startTime.Add(30 * time.Minute)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	newTemplate := func() (database.Template, database.TemplateVersion) {
		tpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID})
		ver := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
			TemplateID:     uuid.NullUUID{UUID: tpl.ID, Valid: true},
		})
		return tpl, ver
	}
	addParam := func(ver database.TemplateVersion, name, description string) {
		dbgen.TemplateVersionParameter(t, db, database.TemplateVersionParameter{
			TemplateVersionID: ver.ID,
			Name:              name,
			DisplayName:       name,
			Description:       description,
			Options:           []byte("[]"),
		})
	}
	newWorkspace := func(tpl database.Template) database.WorkspaceTable {
		return dbgen.Workspace(t, db, database.WorkspaceTable{OrganizationID: org.ID, TemplateID: tpl.ID, OwnerID: user.ID})
	}
	addBuild := func(ws database.WorkspaceTable, ver database.TemplateVersion, buildNumber int32, createdAt time.Time, values map[string]string) {
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{OrganizationID: org.ID, InitiatorID: user.ID})
		build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       ws.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       buildNumber,
			InitiatorID:       user.ID,
			JobID:             job.ID,
			CreatedAt:         createdAt,
		})
		params := make([]database.WorkspaceBuildParameter, 0, len(values))
		for name, value := range values {
			params = append(params, database.WorkspaceBuildParameter{WorkspaceBuildID: build.ID, Name: name, Value: value})
		}
		dbgen.WorkspaceBuildParameters(t, db, params)
	}

	// Templates A and B share an identical region definition, so they form one
	// group. Template C uses the same name with a different description, so it
	// forms its own group. Only template A has a size parameter.
	tplA, verA := newTemplate()
	tplB, verB := newTemplate()
	tplC, verC := newTemplate()
	addParam(verA, "region", "Shared region")
	addParam(verA, "size", "Size")
	addParam(verB, "region", "Shared region")
	addParam(verC, "region", "Other region")

	// Only the latest build inside the window counts for each workspace.
	wsA1 := newWorkspace(tplA)
	addBuild(wsA1, verA, 1, startTime.Add(-10*time.Minute), map[string]string{"region": "ap", "size": "small"})
	addBuild(wsA1, verA, 2, startTime.Add(5*time.Minute), map[string]string{"region": "eu", "size": "small"})
	addBuild(wsA1, verA, 3, startTime.Add(10*time.Minute), map[string]string{"region": "us", "size": "large"})
	addBuild(wsA1, verA, 4, endTime.Add(2*time.Minute), map[string]string{"region": "ap", "size": "small"})
	addBuild(newWorkspace(tplA), verA, 1, startTime.Add(15*time.Minute), map[string]string{"region": "us", "size": "small"})
	addBuild(newWorkspace(tplB), verB, 1, startTime.Add(20*time.Minute), map[string]string{"region": "eu"})
	addBuild(newWorkspace(tplC), verC, 1, startTime.Add(25*time.Minute), map[string]string{"region": "eu"})
	// Builds outside the window are ignored.
	addBuild(newWorkspace(tplB), verB, 1, endTime.Add(time.Minute), map[string]string{"region": "ap"})
	addBuild(newWorkspace(tplA), verA, 1, startTime.Add(-time.Minute), map[string]string{"region": "ap", "size": "large"})

	type paramCount struct {
		TemplateIDs string
		Name        string
		Description string
		Value       string
		Count       int64
	}
	// joinIDs makes template ID sets comparable regardless of order.
	joinIDs := func(ids ...uuid.UUID) string {
		s := make([]string, 0, len(ids))
		for _, id := range ids {
			s = append(s, id.String())
		}
		slices.Sort(s)
		return strings.Join(s, ",")
	}
	query := func(templateIDs []uuid.UUID) []paramCount {
		rows, err := db.GetTemplateParameterInsights(ctx, database.GetTemplateParameterInsightsParams{
			StartTime:   startTime,
			EndTime:     endTime,
			TemplateIDs: templateIDs,
		})
		require.NoError(t, err)
		got := make([]paramCount, 0, len(rows))
		for _, row := range rows {
			got = append(got, paramCount{joinIDs(row.TemplateIDs...), row.Name, row.Description, row.Value, row.Count})
		}
		return got
	}

	require.ElementsMatch(t, []paramCount{
		{joinIDs(tplA.ID, tplB.ID), "region", "Shared region", "us", 2},
		{joinIDs(tplA.ID, tplB.ID), "region", "Shared region", "eu", 1},
		{joinIDs(tplA.ID), "size", "Size", "large", 1},
		{joinIDs(tplA.ID), "size", "Size", "small", 1},
		{joinIDs(tplC.ID), "region", "Other region", "eu", 1},
	}, query(nil))

	require.ElementsMatch(t, []paramCount{
		{joinIDs(tplA.ID), "region", "Shared region", "us", 2},
		{joinIDs(tplA.ID), "size", "Size", "large", 1},
		{joinIDs(tplA.ID), "size", "Size", "small", 1},
		{joinIDs(tplC.ID), "region", "Other region", "eu", 1},
	}, query([]uuid.UUID{tplA.ID, tplC.ID}))
}

func TestGetWorkspaceAgentUsageStats(t *testing.T) {
	t.Parallel()

	t.Run("Aggregates", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		authz := rbac.NewAuthorizer(prometheus.NewRegistry())
		db = dbauthz.New(db, authz, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())
		ctx := context.Background()
		// Since the queries exclude the current minute
		insertTime := dbtime.Now().Add(-time.Minute)

		agentID1 := uuid.New()
		agentID2 := uuid.New()
		workspaceID1 := uuid.New()
		workspaceID2 := uuid.New()
		templateID1 := uuid.New()
		templateID2 := uuid.New()
		userID1 := uuid.New()
		userID2 := uuid.New()

		// Old workspace 1 stats
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime.Add(-time.Minute),
			AgentID:                   agentID1,
			WorkspaceID:               workspaceID1,
			TemplateID:                templateID1,
			UserID:                    userID1,
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 3, "ssh": 1}), // Should be ignored.
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime.Add(-time.Minute),
			AgentID:       agentID1,
			WorkspaceID:   workspaceID1,
			TemplateID:    templateID1,
			UserID:        userID1,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})

		// Latest workspace 1 stats
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime,
			AgentID:                   agentID1,
			WorkspaceID:               workspaceID1,
			TemplateID:                templateID1,
			UserID:                    userID1,
			TxBytes:                   2,
			RxBytes:                   2,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 3, "ssh": 4}), // Should be ignored.
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agentID1,
			WorkspaceID:   workspaceID1,
			TemplateID:    templateID1,
			UserID:        userID1,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agentID1,
			WorkspaceID:   workspaceID1,
			TemplateID:    templateID1,
			UserID:        userID1,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"jetbrains": 1}),
		})

		// Latest workspace 2 stats
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime,
			AgentID:                   agentID2,
			WorkspaceID:               workspaceID2,
			TemplateID:                templateID2,
			UserID:                    userID2,
			TxBytes:                   4,
			RxBytes:                   8,
			ConnectionMedianLatencyMS: 1,
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime,
			AgentID:                   agentID2,
			WorkspaceID:               workspaceID2,
			TemplateID:                templateID2,
			UserID:                    userID2,
			TxBytes:                   2,
			RxBytes:                   3,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 3, "ssh": 4}), // Should be ignored.
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agentID2,
			WorkspaceID:   workspaceID2,
			TemplateID:    templateID2,
			UserID:        userID2,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"ssh": 1}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agentID2,
			WorkspaceID:   workspaceID2,
			TemplateID:    templateID2,
			UserID:        userID2,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"jetbrains": 1}),
		})

		reqTime := dbtime.Now().Add(-time.Hour)
		stats, err := db.GetWorkspaceAgentUsageStats(ctx, reqTime)
		require.NoError(t, err)

		ws1Stats, ws2Stats := stats[0], stats[1]
		if ws1Stats.WorkspaceID != workspaceID1 {
			ws1Stats, ws2Stats = ws2Stats, ws1Stats
		}
		require.Equal(t, int64(3), ws1Stats.WorkspaceTxBytes)
		require.Equal(t, int64(3), ws1Stats.WorkspaceRxBytes)
		require.Equal(t, int64(1), sessionFamilyCounts(t, ws1Stats.SessionCounts)["vscode"])
		require.Equal(t, int64(1), sessionFamilyCounts(t, ws1Stats.SessionCounts)["jetbrains"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, ws1Stats.SessionCounts)["ssh"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, ws1Stats.SessionCounts)["reconnecting_pty"])

		require.Equal(t, int64(6), ws2Stats.WorkspaceTxBytes)
		require.Equal(t, int64(11), ws2Stats.WorkspaceRxBytes)
		require.Equal(t, int64(1), sessionFamilyCounts(t, ws2Stats.SessionCounts)["ssh"])
		require.Equal(t, int64(1), sessionFamilyCounts(t, ws2Stats.SessionCounts)["jetbrains"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, ws2Stats.SessionCounts)["vscode"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, ws2Stats.SessionCounts)["reconnecting_pty"])
	})

	t.Run("NoUsage", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		authz := rbac.NewAuthorizer(prometheus.NewRegistry())
		db = dbauthz.New(db, authz, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())
		ctx := context.Background()
		// Since the queries exclude the current minute
		insertTime := dbtime.Now().Add(-time.Minute)

		agentID := uuid.New()

		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime,
			AgentID:                   agentID,
			TxBytes:                   3,
			RxBytes:                   4,
			ConnectionMedianLatencyMS: 2,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"ssh": 3, "vscode": 1}), // Should be ignored.
		})

		stats, err := db.GetWorkspaceAgentUsageStats(ctx, dbtime.Now().Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, stats, 1)
		require.Equal(t, int64(3), stats[0].WorkspaceTxBytes)
		require.Equal(t, int64(4), stats[0].WorkspaceRxBytes)
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats[0].SessionCounts)["vscode"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats[0].SessionCounts)["ssh"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats[0].SessionCounts)["reconnecting_pty"])
		require.Equal(t, int64(0), sessionFamilyCounts(t, stats[0].SessionCounts)["jetbrains"])
	})
}

//nolint:tparallel,paralleltest // Subtests share one database seeded by the parent test.
func TestGetTemplatesWithUseClassicParameterFlowFilter(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	classic := dbgen.Template(t, db, database.Template{
		OrganizationID:          org.ID,
		CreatedBy:               user.ID,
		UseClassicParameterFlow: true,
	})
	dynamic := dbgen.Template(t, db, database.Template{
		OrganizationID:          org.ID,
		CreatedBy:               user.ID,
		UseClassicParameterFlow: false,
	})

	tests := []struct {
		name  string
		value sql.NullBool
		want  []uuid.UUID
	}{
		{
			name: "unset",
			want: []uuid.UUID{classic.ID, dynamic.ID},
		},
		{
			name:  "classic",
			value: sql.NullBool{Bool: true, Valid: true},
			want:  []uuid.UUID{classic.ID},
		},
		{
			name:  "dynamic",
			value: sql.NullBool{Bool: false, Valid: true},
			want:  []uuid.UUID{dynamic.ID},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := db.GetTemplatesWithFilter(ctx, database.GetTemplatesWithFilterParams{
				Deleted:                 false,
				OrganizationID:          org.ID,
				UseClassicParameterFlow: tt.value,
			})
			require.NoError(t, err)
			gotIDs := make([]uuid.UUID, 0, len(got))
			for _, template := range got {
				gotIDs = append(gotIDs, template.ID)
			}
			require.ElementsMatch(t, tt.want, gotIDs)
		})
	}
}

//nolint:tparallel,paralleltest // Subtests share one database seeded by the parent test.
func TestGetTemplatesWithAgentsAllowedFilter(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	allowed := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		AgentsAllowed:  true,
	})
	require.True(t, allowed.AgentsAllowed)
	blocked := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		AgentsAllowed:  false,
	})

	tests := []struct {
		name  string
		value sql.NullBool
		want  []uuid.UUID
	}{
		{
			name: "unset",
			want: []uuid.UUID{allowed.ID, blocked.ID},
		},
		{
			name:  "allowed",
			value: sql.NullBool{Bool: true, Valid: true},
			want:  []uuid.UUID{allowed.ID},
		},
		{
			name:  "blocked",
			value: sql.NullBool{Bool: false, Valid: true},
			want:  []uuid.UUID{blocked.ID},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := db.GetTemplatesWithFilter(ctx, database.GetTemplatesWithFilterParams{
				Deleted:        false,
				OrganizationID: org.ID,
				AgentsAllowed:  tt.value,
			})
			require.NoError(t, err)
			gotIDs := make([]uuid.UUID, 0, len(got))
			for _, template := range got {
				gotIDs = append(gotIDs, template.ID)
			}
			require.ElementsMatch(t, tt.want, gotIDs)
		})
	}

	byID, err := db.GetTemplateByID(ctx, blocked.ID)
	require.NoError(t, err)
	require.False(t, byID.AgentsAllowed)

	all, err := db.GetTemplates(ctx)
	require.NoError(t, err)
	require.Len(t, all, 2)
	for _, template := range all {
		if template.ID == blocked.ID {
			require.False(t, template.AgentsAllowed)
		}
	}

	prepared, err := (&coderdtest.FakeAuthorizer{}).Prepare(
		ctx,
		rbac.Subject{},
		policy.ActionRead,
		rbac.ResourceTemplate.Type,
	)
	require.NoError(t, err)
	authorized, err := db.GetAuthorizedTemplates(ctx, database.GetTemplatesWithFilterParams{
		Deleted:        false,
		OrganizationID: org.ID,
		AgentsAllowed:  sql.NullBool{Bool: false, Valid: true},
	}, prepared)
	require.NoError(t, err)
	require.Len(t, authorized, 1)
	require.Equal(t, blocked.ID, authorized[0].ID)
	require.False(t, authorized[0].AgentsAllowed)
}

func TestGetWorkspaceAgentUsageStatsAndLabels(t *testing.T) {
	t.Parallel()

	t.Run("Aggregates", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		insertTime := dbtime.Now()

		// Insert user, agent, template, workspace
		user1 := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		job1 := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
		})
		resource1 := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job1.ID,
		})
		agent1 := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource1.ID,
		})
		template1 := dbgen.Template(t, db, database.Template{
			OrganizationID: org.ID,
			CreatedBy:      user1.ID,
		})
		workspace1 := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        user1.ID,
			OrganizationID: org.ID,
			TemplateID:     template1.ID,
		})
		user2 := dbgen.User(t, db, database.User{})
		job2 := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
		})
		resource2 := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job2.ID,
		})
		agent2 := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource2.ID,
		})
		template2 := dbgen.Template(t, db, database.Template{
			CreatedBy:      user1.ID,
			OrganizationID: org.ID,
		})
		workspace2 := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        user2.ID,
			OrganizationID: org.ID,
			TemplateID:     template2.ID,
		})

		// Old workspace 1 stats
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime.Add(-time.Minute),
			AgentID:                   agent1.ID,
			WorkspaceID:               workspace1.ID,
			TemplateID:                template1.ID,
			UserID:                    user1.ID,
			TxBytes:                   1,
			RxBytes:                   1,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 3, "ssh": 1}), // Should be ignored.
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime.Add(-time.Minute),
			AgentID:       agent1.ID,
			WorkspaceID:   workspace1.ID,
			TemplateID:    template1.ID,
			UserID:        user1.ID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})

		// Latest workspace 1 stats
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime,
			AgentID:                   agent1.ID,
			WorkspaceID:               workspace1.ID,
			TemplateID:                template1.ID,
			UserID:                    user1.ID,
			TxBytes:                   2,
			RxBytes:                   2,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 4, "ssh": 3}), // Should be ignored.
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agent1.ID,
			WorkspaceID:   workspace1.ID,
			TemplateID:    template1.ID,
			UserID:        user1.ID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"jetbrains": 1}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agent1.ID,
			WorkspaceID:   workspace1.ID,
			TemplateID:    template1.ID,
			UserID:        user1.ID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"reconnecting_pty": 1}),
		})

		// Latest workspace 2 stats
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime,
			AgentID:                   agent2.ID,
			WorkspaceID:               workspace2.ID,
			TemplateID:                template2.ID,
			UserID:                    user2.ID,
			TxBytes:                   4,
			RxBytes:                   8,
			ConnectionMedianLatencyMS: 1,
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agent2.ID,
			WorkspaceID:   workspace2.ID,
			TemplateID:    template2.ID,
			UserID:        user2.ID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"vscode": 1}),
		})
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:     insertTime,
			AgentID:       agent2.ID,
			WorkspaceID:   workspace2.ID,
			TemplateID:    template2.ID,
			UserID:        user2.ID,
			Usage:         true,
			SessionCounts: dbgen.SessionCounts(t, map[string]int64{"ssh": 1}),
		})

		stats, err := db.GetWorkspaceAgentUsageStatsAndLabels(ctx, insertTime.Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, stats, 2)
		require.Contains(t, stats, database.GetWorkspaceAgentUsageStatsAndLabelsRow{
			Username:                  user1.Username,
			AgentName:                 agent1.Name,
			WorkspaceName:             workspace1.Name,
			TxBytes:                   3,
			RxBytes:                   3,
			SessionCounts:             json.RawMessage(`{"jetbrains": 1, "reconnecting_pty": 1}`),
			ConnectionMedianLatencyMS: 1,
		})

		require.Contains(t, stats, database.GetWorkspaceAgentUsageStatsAndLabelsRow{
			Username:                  user2.Username,
			AgentName:                 agent2.Name,
			WorkspaceName:             workspace2.Name,
			RxBytes:                   8,
			TxBytes:                   4,
			SessionCounts:             json.RawMessage(`{"ssh": 1, "vscode": 1}`),
			ConnectionMedianLatencyMS: 1,
		})
	})

	t.Run("NoUsage", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		insertTime := dbtime.Now()
		// Insert user, agent, template, workspace
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job.ID,
		})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource.ID,
		})
		template := dbgen.Template(t, db, database.Template{
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
			TemplateID:     template.ID,
		})

		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 insertTime.Add(-time.Minute),
			AgentID:                   agent.ID,
			WorkspaceID:               workspace.ID,
			TemplateID:                template.ID,
			UserID:                    user.ID,
			RxBytes:                   4,
			TxBytes:                   5,
			ConnectionMedianLatencyMS: 1,
			SessionCounts:             dbgen.SessionCounts(t, map[string]int64{"vscode": 3, "ssh": 1}), // Should be ignored.
		})

		stats, err := db.GetWorkspaceAgentUsageStatsAndLabels(ctx, insertTime.Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, stats, 1)
		require.Contains(t, stats, database.GetWorkspaceAgentUsageStatsAndLabelsRow{
			Username:                  user.Username,
			AgentName:                 agent.Name,
			WorkspaceName:             workspace.Name,
			RxBytes:                   4,
			TxBytes:                   5,
			SessionCounts:             json.RawMessage(`{}`),
			ConnectionMedianLatencyMS: 1,
		})
	})
}

// A deleted user's username can be reused, so the requester's own
// workspaces must be matched by owner ID, not by owner username.
func TestGetWorkspacesOrderIgnoresDeletedUserWithRequesterUsername(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	deletedWorkspace := func(owner database.User, name string) database.WorkspaceTable {
		return dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			Name:           name,
			OwnerID:        owner.ID,
			OrganizationID: org.ID,
			Deleted:        true,
		}).Seed(database.WorkspaceBuild{
			Transition: database.WorkspaceTransitionDelete,
		}).Do().Workspace
	}

	formerUser := dbgen.User(t, db, database.User{Username: "reused-username"})
	formerWorkspace := deletedWorkspace(formerUser, "aaa")
	err := db.FavoriteWorkspace(ctx, formerWorkspace.ID)
	require.NoError(t, err)
	err = db.UpdateUserDeletedByID(ctx, formerUser.ID)
	require.NoError(t, err)

	requester := dbgen.User(t, db, database.User{Username: formerUser.Username})
	requesterWorkspace := deletedWorkspace(requester, "zzz")

	rows, err := db.GetWorkspaces(ctx, database.GetWorkspacesParams{
		Deleted:        true,
		OrganizationID: org.ID,
		RequesterID:    requester.ID,
	})
	require.NoError(t, err)
	names := make([]string, 0, len(rows))
	for _, row := range rows {
		names = append(names, row.Name)
	}
	require.Equal(t, []string{requesterWorkspace.Name, formerWorkspace.Name}, names,
		"the requester's workspace sorts first, the former user's favorite does not")
}

func TestGetAuthorizedWorkspacesAndAgentsByOwnerID(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	authorizer := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{
		RBACRoles: []string{rbac.RoleOwner().String()},
	})
	user := dbgen.User(t, db, database.User{})
	tpl := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      owner.ID,
	})

	pendingID := uuid.New()
	createTemplateVersion(t, db, tpl, tvArgs{
		Status:          database.ProvisionerJobStatusPending,
		CreateWorkspace: true,
		WorkspaceID:     pendingID,
		CreateAgent:     true,
	})
	failedID := uuid.New()
	createTemplateVersion(t, db, tpl, tvArgs{
		Status:          database.ProvisionerJobStatusFailed,
		CreateWorkspace: true,
		CreateAgent:     true,
		WorkspaceID:     failedID,
	})
	succeededID := uuid.New()
	createTemplateVersion(t, db, tpl, tvArgs{
		Status:              database.ProvisionerJobStatusSucceeded,
		WorkspaceTransition: database.WorkspaceTransitionStart,
		CreateWorkspace:     true,
		WorkspaceID:         succeededID,
		CreateAgent:         true,
		ExtraAgents:         1,
		ExtraBuilds:         2,
	})
	deletedID := uuid.New()
	createTemplateVersion(t, db, tpl, tvArgs{
		Status:              database.ProvisionerJobStatusSucceeded,
		WorkspaceTransition: database.WorkspaceTransitionDelete,
		CreateWorkspace:     true,
		WorkspaceID:         deletedID,
		CreateAgent:         false,
	})

	ownerCheckFn := func(ownerRows []database.GetWorkspacesAndAgentsByOwnerIDRow) {
		require.Len(t, ownerRows, 4)
		for _, row := range ownerRows {
			switch row.ID {
			case pendingID:
				require.Len(t, row.Agents, 1)
				require.Equal(t, database.ProvisionerJobStatusPending, row.JobStatus)
			case failedID:
				require.Len(t, row.Agents, 1)
				require.Equal(t, database.ProvisionerJobStatusFailed, row.JobStatus)
			case succeededID:
				require.Len(t, row.Agents, 2)
				require.Equal(t, database.ProvisionerJobStatusSucceeded, row.JobStatus)
				require.Equal(t, database.WorkspaceTransitionStart, row.Transition)
			case deletedID:
				require.Len(t, row.Agents, 0)
				require.Equal(t, database.ProvisionerJobStatusSucceeded, row.JobStatus)
				require.Equal(t, database.WorkspaceTransitionDelete, row.Transition)
			default:
				t.Fatalf("unexpected workspace ID: %s", row.ID)
			}
		}
	}
	t.Run("sqlQuerier", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		userSubject, _, err := httpmw.UserRBACSubject(ctx, db, user.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		preparedUser, err := authorizer.Prepare(ctx, userSubject, policy.ActionRead, rbac.ResourceWorkspace.Type)
		require.NoError(t, err)
		userCtx := dbauthz.As(ctx, userSubject)
		userRows, err := db.GetAuthorizedWorkspacesAndAgentsByOwnerID(userCtx, owner.ID, preparedUser)
		require.NoError(t, err)
		require.Len(t, userRows, 0)

		ownerSubject, _, err := httpmw.UserRBACSubject(ctx, db, owner.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		preparedOwner, err := authorizer.Prepare(ctx, ownerSubject, policy.ActionRead, rbac.ResourceWorkspace.Type)
		require.NoError(t, err)
		ownerCtx := dbauthz.As(ctx, ownerSubject)
		ownerRows, err := db.GetAuthorizedWorkspacesAndAgentsByOwnerID(ownerCtx, owner.ID, preparedOwner)
		require.NoError(t, err)
		ownerCheckFn(ownerRows)
	})

	t.Run("dbauthz", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		authzdb := dbauthz.New(db, authorizer, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())

		userSubject, _, err := httpmw.UserRBACSubject(ctx, authzdb, user.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		userCtx := dbauthz.As(ctx, userSubject)

		ownerSubject, _, err := httpmw.UserRBACSubject(ctx, authzdb, owner.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		ownerCtx := dbauthz.As(ctx, ownerSubject)

		userRows, err := authzdb.GetWorkspacesAndAgentsByOwnerID(userCtx, owner.ID)
		require.NoError(t, err)
		require.Len(t, userRows, 0)

		ownerRows, err := authzdb.GetWorkspacesAndAgentsByOwnerID(ownerCtx, owner.ID)
		require.NoError(t, err)
		ownerCheckFn(ownerRows)
	})
}

func TestChatContextHydration(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	require.NoError(t, migrations.Up(sqlDB))
	db := database.New(sqlDB)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	_ = dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "test-model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		IsDefault:            true,
		CompressionThreshold: 80,
	})

	// Chats are scoped per agent, so build two independent agents.
	newAgent := func() database.WorkspaceAgent {
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{OrganizationID: org.ID})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{JobID: job.ID})
		return dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{ResourceID: resource.ID})
	}
	agent := newAgent()
	otherAgent := newAgent()

	newChat := func(status database.ChatStatus, agentID uuid.UUID) database.Chat {
		return dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			AgentID:           uuid.NullUUID{UUID: agentID, Valid: true},
			Status:            status,
		})
	}

	hashH := []byte{0x01, 0x02, 0x03}
	hashOther := []byte{0xff, 0xee}

	chatNull := newChat(database.ChatStatusWaiting, agent.ID)     // never hydrated
	chatMatch := newChat(database.ChatStatusRunning, agent.ID)    // already at hashH
	chatDrift := newChat(database.ChatStatusRunning, agent.ID)    // drifted, active
	chatTerminal := newChat(database.ChatStatusError, agent.ID)   // drifted, terminal
	chatArchived := newChat(database.ChatStatusRunning, agent.ID) // drifted, archived
	chatOtherAgent := newChat(database.ChatStatusRunning, otherAgent.ID)

	// Pin starting hashes; chatNull is intentionally left NULL.
	require.NoError(t, db.SetChatContextSnapshot(ctx, database.SetChatContextSnapshotParams{ID: chatMatch.ID, AggregateHash: hashH}))
	for _, id := range []uuid.UUID{chatDrift.ID, chatTerminal.ID, chatArchived.ID, chatOtherAgent.ID} {
		require.NoError(t, db.SetChatContextSnapshot(ctx, database.SetChatContextSnapshotParams{ID: id, AggregateHash: hashOther}))
	}
	_, err := db.ArchiveChatByID(ctx, chatArchived.ID)
	require.NoError(t, err)

	// Hydrate stamps only the NULL-hash chat for this agent and returns
	// exactly the chats it pinned.
	hydrated, err := db.HydrateAgentChatsContext(ctx, database.HydrateAgentChatsContextParams{
		AgentID:       agent.ID,
		AggregateHash: hashH,
	})
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{chatNull.ID}, hydrated)
	gotNull, err := db.GetChatByID(ctx, chatNull.ID)
	require.NoError(t, err)
	require.Equal(t, hashH, gotNull.ContextAggregateHash, "NULL-hash chat is hydrated")
	gotDrift, err := db.GetChatByID(ctx, chatDrift.ID)
	require.NoError(t, err)
	require.Equal(t, hashOther, gotDrift.ContextAggregateHash, "hydrate must not overwrite an already-pinned hash")

	// Mark dirty: only the active, pinned, drifted chat for THIS agent flips.
	// chatNull (now matches), chatMatch (matches), chatTerminal (status
	// excluded), chatArchived (archived), and chatOtherAgent (other agent)
	// are all left clean.
	now := dbtime.Now()
	flipped, err := db.MarkChatsContextDirtyByAgent(ctx, database.MarkChatsContextDirtyByAgentParams{
		AgentID:       agent.ID,
		AggregateHash: hashH,
		DirtySince:    sql.NullTime{Time: now, Valid: true},
	})
	require.NoError(t, err)
	flippedIDs := make([]uuid.UUID, 0, len(flipped))
	for _, f := range flipped {
		flippedIDs = append(flippedIDs, f.ID)
	}
	require.ElementsMatch(t, []uuid.UUID{chatDrift.ID}, flippedIDs)

	gotDrift, err = db.GetChatByID(ctx, chatDrift.ID)
	require.NoError(t, err)
	require.True(t, gotDrift.ContextDirtySince.Valid, "drifted chat is marked dirty")

	// Refresh re-pins to the latest hash and clears the dirty marker.
	require.NoError(t, db.SetChatContextSnapshot(ctx, database.SetChatContextSnapshotParams{ID: chatDrift.ID, AggregateHash: hashH}))
	gotDrift, err = db.GetChatByID(ctx, chatDrift.ID)
	require.NoError(t, err)
	require.Equal(t, hashH, gotDrift.ContextAggregateHash)
	require.False(t, gotDrift.ContextDirtySince.Valid, "refresh clears the dirty marker")

	// With every chat now matching, a second mark is a no-op.
	flipped, err = db.MarkChatsContextDirtyByAgent(ctx, database.MarkChatsContextDirtyByAgentParams{
		AgentID:       agent.ID,
		AggregateHash: hashH,
		DirtySince:    sql.NullTime{Time: now, Valid: true},
	})
	require.NoError(t, err)
	require.Empty(t, flipped)

	// The other agent's chat is never touched by this agent's push.
	gotOther, err := db.GetChatByID(ctx, chatOtherAgent.ID)
	require.NoError(t, err)
	require.Equal(t, hashOther, gotOther.ContextAggregateHash)
	require.False(t, gotOther.ContextDirtySince.Valid)
}

func TestChatContextResourcesCopyPluginName(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	_ = dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "test-model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		IsDefault:            true,
		CompressionThreshold: 80,
	})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{OrganizationID: org.ID})
	resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{JobID: job.ID})
	agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{ResourceID: resource.ID})
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
		AgentID:           uuid.NullUUID{UUID: agent.ID, Valid: true},
		Status:            database.ChatStatusRunning,
	})

	upsert := func(source string, kind database.WorkspaceAgentContextBodyKind, status database.WorkspaceAgentContextResourceStatus, pluginName string) {
		t.Helper()
		_, err := db.UpsertWorkspaceAgentContextResource(ctx, database.UpsertWorkspaceAgentContextResourceParams{
			WorkspaceAgentID: agent.ID,
			Source:           source,
			BodyKind:         kind,
			Body:             []byte(`{}`),
			ContentHash:      []byte(source),
			Status:           status,
			PluginName:       pluginName,
			Now:              dbtime.Now(),
		})
		require.NoError(t, err)
	}
	pinnedPluginNames := func() map[string]string {
		t.Helper()
		rows, err := db.ListChatContextResourcesByChatID(ctx, chat.ID)
		require.NoError(t, err)
		got := make(map[string]string, len(rows))
		for _, r := range rows {
			got[r.Source] = r.PluginName
		}
		return got
	}

	statusOK := database.WorkspaceAgentContextResourceStatusOk
	upsert("/w/plugins/acme", database.WorkspaceAgentContextBodyKindPlugin, statusOK, "acme")
	upsert("/w/plugins/acme/skills/deploy", database.WorkspaceAgentContextBodyKindSkill, statusOK, "acme")
	upsert("acme/echo", database.WorkspaceAgentContextBodyKindMcpServer, statusOK, "acme")
	upsert("/w/AGENTS.md", database.WorkspaceAgentContextBodyKindInstructionFile, statusOK, "")
	want := map[string]string{
		"/w/plugins/acme":               "acme",
		"/w/plugins/acme/skills/deploy": "acme",
		"acme/echo":                     "acme",
		"/w/AGENTS.md":                  "",
	}

	_, err := db.HydrateAgentChatsContext(ctx, database.HydrateAgentChatsContextParams{
		AgentID:       agent.ID,
		AggregateHash: []byte{0x01},
	})
	require.NoError(t, err)
	require.Equal(t, want, pinnedPluginNames(), "hydrate")

	upsert("acme/other", database.WorkspaceAgentContextBodyKindMcpServer, statusOK, "acme")
	_, err = db.SyncAgentChatsContextLiveResources(ctx, agent.ID)
	require.NoError(t, err)
	want["acme/other"] = "acme"
	require.Equal(t, want, pinnedPluginNames(), "MCP sync")

	// Same source, content hash, and status: only plugin_name differs.
	upsert("acme/echo", database.WorkspaceAgentContextBodyKindMcpServer, statusOK, "renamed")
	_, err = db.SyncAgentChatsContextLiveResources(ctx, agent.ID)
	require.NoError(t, err)
	want["acme/echo"] = "renamed"
	require.Equal(t, want, pinnedPluginNames(), "MCP sync of a plugin_name change")

	upsert("/w/plugins/acme", database.WorkspaceAgentContextBodyKindPlugin, database.WorkspaceAgentContextResourceStatusExcluded, "")
	want["/w/plugins/acme"] = ""

	require.NoError(t, db.DeleteChatContextResourcesByChatID(ctx, chat.ID))
	require.NoError(t, db.InsertAgentContextResourcesIntoChat(ctx, database.InsertAgentContextResourcesIntoChatParams{
		ChatID:  chat.ID,
		AgentID: agent.ID,
	}))
	require.Equal(t, want, pinnedPluginNames(), "re-pin")
}

func TestGetAuthorizedChats(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	authorizer := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())

	// Create users with different roles.
	owner := dbgen.User(t, db, database.User{
		RBACRoles: []string{rbac.RoleOwner().String()},
	})
	member := dbgen.User(t, db, database.User{})
	secondMember := dbgen.User(t, db, database.User{})

	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: owner.ID, OrganizationID: org.ID})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: member.ID, OrganizationID: org.ID})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: secondMember.ID, OrganizationID: org.ID})

	// Create FK dependencies: a chat provider and model config.
	_ = dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:    "openai",
		DisplayName: "OpenAI",
	})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "test-model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		IsDefault:            true,
		CompressionThreshold: 80,
	})

	// Create 3 chats owned by owner.
	for i := range 3 {
		dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             fmt.Sprintf("owner chat %d", i+1),
		})
	}

	// Create 2 chats owned by member.
	for i := range 2 {
		dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           member.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             fmt.Sprintf("member chat %d", i+1),
		})
	}

	t.Run("sqlQuerier", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		// Member should only see their own 2 chats.
		memberSubject, _, err := httpmw.UserRBACSubject(ctx, db, member.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		preparedMember, err := authorizer.Prepare(ctx, memberSubject, policy.ActionRead, rbac.ResourceChat.Type)
		require.NoError(t, err)
		memberRows, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{}, preparedMember)
		require.NoError(t, err)
		require.Len(t, memberRows, 2)
		for _, row := range memberRows {
			require.Equal(t, member.ID, row.Chat.OwnerID, "member should only see own chats")
		}

		// Owner should see at least the 5 pre-created chats (site-wide
		// access). Parallel subtests may add more, so use GreaterOrEqual.
		ownerSubject, _, err := httpmw.UserRBACSubject(ctx, db, owner.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		preparedOwner, err := authorizer.Prepare(ctx, ownerSubject, policy.ActionRead, rbac.ResourceChat.Type)
		require.NoError(t, err)
		ownerRows, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{}, preparedOwner)
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(ownerRows), 5)

		// secondMember has no chats and should see 0.
		secondSubject, _, err := httpmw.UserRBACSubject(ctx, db, secondMember.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		preparedSecond, err := authorizer.Prepare(ctx, secondSubject, policy.ActionRead, rbac.ResourceChat.Type)
		require.NoError(t, err)
		secondRows, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{}, preparedSecond)
		require.NoError(t, err)
		require.Len(t, secondRows, 0)

		// Org admin should NOT see other users' chats when they are
		// in a different org than the chat owner.
		orgs, err := db.GetOrganizations(ctx, database.GetOrganizationsParams{})
		require.NoError(t, err)
		require.NotEmpty(t, orgs)
		orgAdmin := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         orgAdmin.ID,
			OrganizationID: orgs[0].ID,
			Roles:          []string{rbac.RoleOrgAdmin()},
		})
		orgAdminSubject, _, err := httpmw.UserRBACSubject(ctx, db, orgAdmin.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		preparedOrgAdmin, err := authorizer.Prepare(ctx, orgAdminSubject, policy.ActionRead, rbac.ResourceChat.Type)
		require.NoError(t, err)
		orgAdminRows, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{}, preparedOrgAdmin)
		require.NoError(t, err)
		require.Len(t, orgAdminRows, 0, "org admin with no chats should see 0 chats")

		// Org admin in SAME org should see all chats in that org.
		sameOrgAdmin := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         sameOrgAdmin.ID,
			OrganizationID: org.ID,
			Roles:          []string{rbac.RoleOrgAdmin()},
		})
		sameOrgAdminSubject, _, err := httpmw.UserRBACSubject(ctx, db, sameOrgAdmin.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		preparedSameOrgAdmin, err := authorizer.Prepare(ctx, sameOrgAdminSubject, policy.ActionRead, rbac.ResourceChat.Type)
		require.NoError(t, err)
		sameOrgAdminRows, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{}, preparedSameOrgAdmin)
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(sameOrgAdminRows), 5, "same-org admin should see all chats in their org")

		// OwnedOnly filter: member queries their own chats.
		memberFilterSelf, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{
			OwnedOnly: true,
			ViewerID:  member.ID,
		}, preparedMember)
		require.NoError(t, err)
		require.Len(t, memberFilterSelf, 2)

		// OwnedOnly filter: member queries owner's chats and sees 0.
		memberFilterOwner, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{
			OwnedOnly: true,
			ViewerID:  owner.ID,
		}, preparedMember)
		require.NoError(t, err)
		require.Len(t, memberFilterOwner, 0)

		_, err = db.GetAuthorizedChats(ctx, database.GetChatsParams{
			OwnedOnly: true,
		}, preparedMember)
		require.ErrorContains(t, err, "viewer_id required")

		_, err = db.GetAuthorizedChats(ctx, database.GetChatsParams{
			SharedOnly: true,
		}, preparedMember)
		require.ErrorContains(t, err, "viewer_id required")

		_, err = db.GetAuthorizedChats(ctx, database.GetChatsParams{
			SharedOnly: true,
			ViewerID:   member.ID,
		}, preparedMember)
		require.ErrorContains(t, err, "shared_with_user_id or shared_with_group_ids required")
	})

	t.Run("dbauthz", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		authzdb := dbauthz.New(db, authorizer, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())

		// As member: should see only own 2 chats.
		memberSubject, _, err := httpmw.UserRBACSubject(ctx, authzdb, member.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		memberCtx := dbauthz.As(ctx, memberSubject)
		memberRows, err := authzdb.GetChats(memberCtx, database.GetChatsParams{})
		require.NoError(t, err)
		require.Len(t, memberRows, 2)
		for _, row := range memberRows {
			require.Equal(t, member.ID, row.Chat.OwnerID, "member should only see own chats")
		}

		// As owner: should see at least the 5 pre-created chats.
		ownerSubject, _, err := httpmw.UserRBACSubject(ctx, authzdb, owner.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		ownerCtx := dbauthz.As(ctx, ownerSubject)
		ownerRows, err := authzdb.GetChats(ownerCtx, database.GetChatsParams{})
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(ownerRows), 5)

		ownerSharedRows, err := authzdb.GetChats(ownerCtx, database.GetChatsParams{
			SharedOnly:         true,
			ViewerID:           owner.ID,
			SharedWithUserID:   owner.ID,
			SharedWithGroupIds: []string{},
		})
		require.NoError(t, err)
		require.Empty(t, ownerSharedRows, "shared-only must not include chats visible through owner RBAC")

		// As secondMember: should see 0 chats.
		secondSubject, _, err := httpmw.UserRBACSubject(ctx, authzdb, secondMember.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		secondCtx := dbauthz.As(ctx, secondSubject)
		secondRows, err := authzdb.GetChats(secondCtx, database.GetChatsParams{})
		require.NoError(t, err)
		require.Len(t, secondRows, 0)
	})

	t.Run("pagination", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		// Use a dedicated user for pagination to avoid interference
		// with the other parallel subtests.
		paginationUser := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: paginationUser.ID, OrganizationID: org.ID})
		for i := range 7 {
			dbgen.Chat(t, db, database.Chat{
				OrganizationID:    org.ID,
				OwnerID:           paginationUser.ID,
				LastModelConfigID: modelCfg.ID,
				Title:             fmt.Sprintf("pagination chat %d", i+1),
			})
		}

		pagUserSubject, _, err := httpmw.UserRBACSubject(ctx, db, paginationUser.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err)
		preparedMember, err := authorizer.Prepare(ctx, pagUserSubject, policy.ActionRead, rbac.ResourceChat.Type)
		require.NoError(t, err)

		// Fetch first page with limit=2.
		page1, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{
			LimitOpt: 2,
		}, preparedMember)
		require.NoError(t, err)
		require.Len(t, page1, 2)
		for _, row := range page1 {
			require.Equal(t, paginationUser.ID, row.Chat.OwnerID, "paginated results must belong to pagination user")
		}

		// Fetch remaining pages and collect all chat IDs.
		allIDs := make(map[uuid.UUID]struct{})
		for _, row := range page1 {
			allIDs[row.Chat.ID] = struct{}{}
		}
		offset := int32(2)
		for {
			page, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{
				LimitOpt:  2,
				OffsetOpt: offset,
			}, preparedMember)
			require.NoError(t, err)
			for _, row := range page {
				require.Equal(t, paginationUser.ID, row.Chat.OwnerID, "paginated results must belong to pagination user")
				allIDs[row.Chat.ID] = struct{}{}
			}
			if len(page) < 2 {
				break
			}
			offset += int32(len(page)) //nolint:gosec // Test code, pagination values are small.
		}

		// All 7 member chats should be accounted for with no leakage.
		require.Len(t, allIDs, 7, "pagination should return all member chats exactly once")
	})
}

//nolint:tparallel,paralleltest // It toggles the global chat ACL flag.
func TestGetAuthorizedChatsACLSharing(t *testing.T) {
	if testing.Short() {
		t.SkipNow()
	}

	rbac.SetChatACLDisabled(false)
	t.Cleanup(func() { rbac.SetChatACLDisabled(false) })

	ctx := testutil.Context(t, testutil.WaitMedium)
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	authorizer := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())

	owner := dbgen.User(t, db, database.User{})
	recipient := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         owner.ID,
		OrganizationID: org.ID,
	})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         recipient.ID,
		OrganizationID: org.ID,
	})

	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "test-model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		IsDefault:            true,
		CompressionThreshold: 80,
	})

	ownerChat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "shared owner chat",
	})
	recipientChat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           recipient.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "recipient chat",
	})

	sharedACL := database.ChatACL{
		recipient.ID.String(): database.ChatACLEntry{Permissions: []policy.Action{policy.ActionRead}},
	}
	err = db.UpdateChatACLByID(ctx, database.UpdateChatACLByIDParams{
		ID:       ownerChat.ID,
		UserACL:  sharedACL,
		GroupACL: database.ChatACL{},
	})
	require.NoError(t, err)

	recipientSubject, _, err := httpmw.UserRBACSubject(ctx, db, recipient.ID, rbac.ExpandableScope(rbac.ScopeAll))
	require.NoError(t, err)
	preparedRecipient, err := authorizer.Prepare(ctx, recipientSubject, policy.ActionRead, rbac.ResourceChat.Type)
	require.NoError(t, err)

	chatIDs := func(rows []database.GetChatsRow) []uuid.UUID {
		ids := make([]uuid.UUID, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.Chat.ID)
		}
		return ids
	}

	rows, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{}, preparedRecipient)
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{ownerChat.ID, recipientChat.ID}, chatIDs(rows))

	sharedOnly, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{
		SharedOnly:       true,
		ViewerID:         recipient.ID,
		SharedWithUserID: recipient.ID,
	}, preparedRecipient)
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{ownerChat.ID}, chatIDs(sharedOnly))
	require.Equal(t, sharedACL, sharedOnly[0].Chat.UserACL)
	require.Empty(t, sharedOnly[0].Chat.GroupACL)

	ownedAndShared, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{
		OwnedOnly:        true,
		SharedOnly:       true,
		ViewerID:         recipient.ID,
		SharedWithUserID: recipient.ID,
	}, preparedRecipient)
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{ownerChat.ID, recipientChat.ID}, chatIDs(ownedAndShared))

	authzdb := dbauthz.New(db, authorizer, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())
	recipientCtx := dbauthz.As(ctx, recipientSubject)
	authzRows, err := authzdb.GetChats(recipientCtx, database.GetChatsParams{})
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{ownerChat.ID, recipientChat.ID}, chatIDs(authzRows))

	authzSharedOnly, err := authzdb.GetChats(recipientCtx, database.GetChatsParams{
		SharedOnly:       true,
		ViewerID:         recipient.ID,
		SharedWithUserID: recipient.ID,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{ownerChat.ID}, chatIDs(authzSharedOnly))

	rbac.SetChatACLDisabled(true)
	disabledRows, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{}, preparedRecipient)
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{recipientChat.ID}, chatIDs(disabledRows))
}

func TestChatProjectUserACLDroppedOnOrgMemberDelete(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	sharee := dbgen.User(t, db, database.User{})
	stays := dbgen.User(t, db, database.User{})
	for _, user := range []database.User{owner, sharee, stays} {
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	}
	for _, user := range []database.User{owner, sharee} {
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: otherOrg.ID})
	}
	project := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	otherProject := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: otherOrg.ID, OwnerID: owner.ID})
	admin := database.ChatACLEntry{Permissions: []policy.Action{policy.ActionRead, policy.ActionUpdate, policy.ActionShare}}
	require.NoError(t, db.UpdateChatProjectACLByID(ctx, database.UpdateChatProjectACLByIDParams{
		ID:       project.ID,
		UserACL:  database.ChatACL{sharee.ID.String(): admin, stays.ID.String(): admin},
		GroupACL: database.ChatACL{},
	}))
	require.NoError(t, db.UpdateChatProjectACLByID(ctx, database.UpdateChatProjectACLByIDParams{
		ID:       otherProject.ID,
		UserACL:  database.ChatACL{sharee.ID.String(): admin},
		GroupACL: database.ChatACL{},
	}))

	// The trigger only drops grants in the organization the user left.
	require.NoError(t, db.DeleteOrganizationMember(ctx, database.DeleteOrganizationMemberParams{OrganizationID: otherOrg.ID, UserID: sharee.ID}))
	gotOther, err := db.GetChatProjectByID(ctx, otherProject.ID)
	require.NoError(t, err)
	require.NotContains(t, gotOther.UserACL, sharee.ID.String())
	got, err := db.GetChatProjectByID(ctx, project.ID)
	require.NoError(t, err)
	require.Contains(t, got.UserACL, sharee.ID.String())
	usable, err := db.IsChatProjectUsableByUserID(ctx, database.IsChatProjectUsableByUserIDParams{ProjectID: project.ID, UserID: sharee.ID})
	require.NoError(t, err)
	require.True(t, usable)

	require.NoError(t, db.DeleteOrganizationMember(ctx, database.DeleteOrganizationMemberParams{OrganizationID: org.ID, UserID: sharee.ID}))
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: sharee.ID, OrganizationID: org.ID})

	got, err = db.GetChatProjectByID(ctx, project.ID)
	require.NoError(t, err)
	require.Equal(t, database.ChatACL{stays.ID.String(): admin}, got.UserACL, "rejoining does not restore the grant")
	usable, err = db.IsChatProjectUsableByUserID(ctx, database.IsChatProjectUsableByUserIDParams{ProjectID: project.ID, UserID: sharee.ID})
	require.NoError(t, err)
	require.False(t, usable)
}

// A PATCH that omits the template settings must not write back the project
// snapshot it loaded, or it would undo a concurrent change to them.
func TestUpdateChatProjectByIDKeepsOmittedTemplateSettings(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	db, _ := dbtestutil.NewDB(t)

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	tpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: owner.ID})
	project := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})

	// Another request changes the settings after this one loaded the project.
	_, err := db.UpdateChatProjectByID(ctx, database.UpdateChatProjectByIDParams{
		ID:                    project.ID,
		Name:                  project.Name,
		LimitTemplates:        sql.NullBool{Bool: true, Valid: true},
		UpdateDefaultTemplate: true,
		DefaultTemplateID:     uuid.NullUUID{UUID: tpl.ID, Valid: true},
		DefaultParameters:     pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"region":"us"}`), Valid: true},
	})
	require.NoError(t, err)

	renamed, err := db.UpdateChatProjectByID(ctx, database.UpdateChatProjectByIDParams{
		ID:   project.ID,
		Name: "renamed",
	})
	require.NoError(t, err)
	require.Equal(t, "renamed", renamed.Name)
	require.True(t, renamed.LimitTemplates)
	require.Equal(t, uuid.NullUUID{UUID: tpl.ID, Valid: true}, renamed.DefaultTemplateID)
	require.JSONEq(t, `{"region":"us"}`, string(renamed.DefaultParameters))
}

// Templates no chat can use are left out of a project's attachments for
// every reader, so they are never counted as hidden from one of them.
func TestGetChatProjectTemplatesByProjectIDsSkipsUnusableTemplates(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	db, _ := dbtestutil.NewDB(t)

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	project := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	attach := func(seed database.Template) database.Template {
		seed.OrganizationID, seed.CreatedBy = org.ID, owner.ID
		tpl := dbgen.Template(t, db, seed)
		dbgen.ChatProjectTemplate(t, db, database.ChatProjectTemplate{ProjectID: project.ID, TemplateID: tpl.ID, CreatedBy: owner.ID})
		return tpl
	}
	usable := attach(database.Template{AgentsAllowed: true})
	attach(database.Template{AgentsAllowed: false})
	deprecated := attach(database.Template{AgentsAllowed: true})
	require.NoError(t, db.UpdateTemplateAccessControlByID(ctx, database.UpdateTemplateAccessControlByIDParams{ID: deprecated.ID, Deprecated: "Use another template."}))
	deleted := attach(database.Template{AgentsAllowed: true})
	require.NoError(t, db.UpdateTemplateDeletedByID(ctx, database.UpdateTemplateDeletedByIDParams{ID: deleted.ID, Deleted: true}))

	rows, err := db.GetChatProjectTemplatesByProjectIDs(ctx, []uuid.UUID{project.ID})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, usable.ID, rows[0].ChatProjectTemplate.TemplateID)
	require.Equal(t, owner.ID, rows[0].ChatProjectTemplate.CreatedBy)
}

// An attachment never crosses organizations, whichever caller asks for it,
// so a template outside the project's organization is not attached.
func TestInsertChatProjectTemplatesSkipsOtherOrganizations(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	db, _ := dbtestutil.NewDB(t)

	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	project := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	local := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: owner.ID})
	foreign := dbgen.Template(t, db, database.Template{OrganizationID: otherOrg.ID, CreatedBy: owner.ID})

	attached, err := db.InsertChatProjectTemplates(ctx, database.InsertChatProjectTemplatesParams{
		ProjectID:   project.ID,
		TemplateIDs: []uuid.UUID{local.ID, foreign.ID},
		CreatedBy:   owner.ID,
	})
	require.NoError(t, err)
	require.Len(t, attached, 1)
	require.Equal(t, local.ID, attached[0].TemplateID)
}

// Detaching a template clears the project's defaults only when it removes an
// attachment, so a detach that finds nothing leaves the project as it was.
func TestDeleteChatProjectTemplateClearsDefaultsOnlyWhenDetached(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	db, _ := dbtestutil.NewDB(t)

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	tpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: owner.ID})
	project := dbgen.ChatProject(t, db, database.ChatProject{
		OrganizationID:    org.ID,
		OwnerID:           owner.ID,
		DefaultTemplateID: uuid.NullUUID{UUID: tpl.ID, Valid: true},
	})
	detach := database.DeleteChatProjectTemplateParams{ProjectID: project.ID, TemplateID: tpl.ID}

	_, err := db.DeleteChatProjectTemplate(ctx, detach)
	require.ErrorIs(t, err, sql.ErrNoRows)
	project, err = db.GetChatProjectByID(ctx, project.ID)
	require.NoError(t, err)
	require.Equal(t, tpl.ID, project.DefaultTemplateID.UUID)

	dbgen.ChatProjectTemplate(t, db, database.ChatProjectTemplate{ProjectID: project.ID, TemplateID: tpl.ID, CreatedBy: owner.ID})
	_, err = db.DeleteChatProjectTemplate(ctx, detach)
	require.NoError(t, err)
	project, err = db.GetChatProjectByID(ctx, project.ID)
	require.NoError(t, err)
	require.False(t, project.DefaultTemplateID.Valid)
}

func TestGetChatProjectsOwnedOrSharedWithUserID(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	db, _ := dbtestutil.NewDB(t)

	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	direct := dbgen.User(t, db, database.User{})
	groupMember := dbgen.User(t, db, database.User{})
	orgMember := dbgen.User(t, db, database.User{})
	wildcard := dbgen.User(t, db, database.User{})
	outsider := dbgen.User(t, db, database.User{})
	for _, user := range []database.User{owner, direct, groupMember, orgMember, wildcard} {
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	}
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: outsider.ID, OrganizationID: otherOrg.ID})
	group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
	dbgen.GroupMember(t, db, database.GroupMemberTable{UserID: groupMember.ID, GroupID: group.ID})

	read := database.ChatACLEntry{Permissions: []policy.Action{policy.ActionRead}}
	share := func(project database.ChatProject, users, groups database.ChatACL) {
		t.Helper()
		require.NoError(t, db.UpdateChatProjectACLByID(ctx, database.UpdateChatProjectACLByIDParams{
			ID: project.ID, UserACL: users, GroupACL: groups,
		}))
	}
	private := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	userShared := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(userShared, database.ChatACL{direct.ID.String(): read}, database.ChatACL{})
	groupShared := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(groupShared, database.ChatACL{}, database.ChatACL{group.ID.String(): read})
	everyoneShared := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(everyoneShared, database.ChatACL{}, database.ChatACL{org.ID.String(): read})
	outsiderShared := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(outsiderShared, database.ChatACL{outsider.ID.String(): read}, database.ChatACL{})
	noReadEntry := database.ChatACLEntry{Permissions: []policy.Action{policy.ActionShare}}
	noRead := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(noRead, database.ChatACL{direct.ID.String(): noReadEntry}, database.ChatACL{})
	groupNoRead := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(groupNoRead, database.ChatACL{}, database.ChatACL{group.ID.String(): noReadEntry})
	everyoneNoRead := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(everyoneNoRead, database.ChatACL{}, database.ChatACL{org.ID.String(): noReadEntry})
	wildcardShared := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	wildcardEntry := database.ChatACLEntry{Permissions: []policy.Action{policy.WildcardSymbol}}
	share(wildcardShared, database.ChatACL{wildcard.ID.String(): wildcardEntry}, database.ChatACL{})
	groupWildcard := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(groupWildcard, database.ChatACL{}, database.ChatACL{group.ID.String(): wildcardEntry})
	everyoneWildcard := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: owner.ID})
	share(everyoneWildcard, database.ChatACL{}, database.ChatACL{org.ID.String(): wildcardEntry})
	all := []uuid.UUID{private.ID, userShared.ID, groupShared.ID, everyoneShared.ID, outsiderShared.ID, noRead.ID, groupNoRead.ID, everyoneNoRead.ID, wildcardShared.ID, groupWildcard.ID, everyoneWildcard.ID}

	authorizer := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())
	authzdb := dbauthz.New(db, authorizer, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())
	ids := func(projects []database.ChatProject) []uuid.UUID {
		got := make([]uuid.UUID, 0, len(projects))
		for _, project := range projects {
			got = append(got, project.ID)
		}
		return got
	}

	for _, tc := range []struct {
		name       string
		user       database.User
		raw        []uuid.UUID
		authorized []uuid.UUID
	}{
		{"Direct", direct, []uuid.UUID{userShared.ID, everyoneShared.ID, noRead.ID, everyoneNoRead.ID, everyoneWildcard.ID}, []uuid.UUID{userShared.ID, everyoneShared.ID, everyoneWildcard.ID}},
		{"Group", groupMember, []uuid.UUID{groupShared.ID, everyoneShared.ID, groupNoRead.ID, everyoneNoRead.ID, groupWildcard.ID, everyoneWildcard.ID}, []uuid.UUID{groupShared.ID, everyoneShared.ID, groupWildcard.ID, everyoneWildcard.ID}},
		{"Everyone", orgMember, []uuid.UUID{everyoneShared.ID, everyoneNoRead.ID, everyoneWildcard.ID}, []uuid.UUID{everyoneShared.ID, everyoneWildcard.ID}},
		{"Wildcard", wildcard, []uuid.UUID{wildcardShared.ID, everyoneShared.ID, everyoneNoRead.ID, everyoneWildcard.ID}, []uuid.UUID{wildcardShared.ID, everyoneShared.ID, everyoneWildcard.ID}},
		{"Outsider", outsider, nil, nil},
	} {
		projects, err := db.GetChatProjectsOwnedOrSharedWithUserID(ctx, tc.user.ID)
		require.NoError(t, err, tc.name)
		require.ElementsMatch(t, tc.raw, ids(projects), tc.name)

		subject, _, err := httpmw.UserRBACSubject(ctx, db, tc.user.ID, rbac.ExpandableScope(rbac.ScopeAll))
		require.NoError(t, err, tc.name)
		projects, err = authzdb.GetChatProjectsOwnedOrSharedWithUserID(dbauthz.As(ctx, subject), tc.user.ID)
		require.NoError(t, err, tc.name)
		require.ElementsMatch(t, tc.authorized, ids(projects), tc.name)

		for _, projectID := range all {
			accessible, err := db.IsChatProjectUsableByUserID(ctx, database.IsChatProjectUsableByUserIDParams{
				ProjectID: projectID,
				UserID:    tc.user.ID,
			})
			require.NoError(t, err, tc.name)
			require.Equal(t, slices.Contains(tc.authorized, projectID), accessible, "%s: project %s", tc.name, projectID)
		}
	}

	projects, err := db.GetChatProjectsOwnedOrSharedWithUserID(ctx, owner.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, all, ids(projects))
	for _, projectID := range all {
		accessible, err := db.IsChatProjectUsableByUserID(ctx, database.IsChatProjectUsableByUserIDParams{ProjectID: projectID, UserID: owner.ID})
		require.NoError(t, err)
		require.True(t, accessible)
	}
}

//nolint:tparallel,paralleltest // It toggles the global chat ACL flag.
func TestGetAuthorizedChatsACLSharingGroupACL(t *testing.T) {
	if testing.Short() {
		t.SkipNow()
	}

	rbac.SetChatACLDisabled(false)
	t.Cleanup(func() { rbac.SetChatACLDisabled(false) })

	ctx := testutil.Context(t, testutil.WaitMedium)
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	authorizer := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())

	owner := dbgen.User(t, db, database.User{})
	recipient := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         owner.ID,
		OrganizationID: org.ID,
	})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         recipient.ID,
		OrganizationID: org.ID,
	})
	group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
	dbgen.GroupMember(t, db, database.GroupMemberTable{UserID: recipient.ID, GroupID: group.ID})

	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "test-model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		IsDefault:            true,
		CompressionThreshold: 80,
	})

	ownerChat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "shared owner chat",
	})
	recipientChat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           recipient.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "recipient chat",
	})

	sharedGroupACL := database.ChatACL{
		group.ID.String(): database.ChatACLEntry{Permissions: []policy.Action{policy.ActionRead}},
	}
	err = db.UpdateChatACLByID(ctx, database.UpdateChatACLByIDParams{
		ID:       ownerChat.ID,
		UserACL:  database.ChatACL{},
		GroupACL: sharedGroupACL,
	})
	require.NoError(t, err)

	recipientSubject, _, err := httpmw.UserRBACSubject(ctx, db, recipient.ID, rbac.ExpandableScope(rbac.ScopeAll))
	require.NoError(t, err)
	preparedRecipient, err := authorizer.Prepare(ctx, recipientSubject, policy.ActionRead, rbac.ResourceChat.Type)
	require.NoError(t, err)

	chatIDs := func(rows []database.GetChatsRow) []uuid.UUID {
		ids := make([]uuid.UUID, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.Chat.ID)
		}
		return ids
	}

	rows, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{}, preparedRecipient)
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{ownerChat.ID, recipientChat.ID}, chatIDs(rows))

	sharedOnly, err := db.GetAuthorizedChats(ctx, database.GetChatsParams{
		SharedOnly:         true,
		ViewerID:           recipient.ID,
		SharedWithGroupIds: []string{group.ID.String()},
	}, preparedRecipient)
	require.NoError(t, err)
	require.Len(t, sharedOnly, 1)
	require.Equal(t, ownerChat.ID, sharedOnly[0].Chat.ID)
	require.Empty(t, sharedOnly[0].Chat.UserACL)
	require.Equal(t, sharedGroupACL, sharedOnly[0].Chat.GroupACL)

	authzdb := dbauthz.New(db, authorizer, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())
	recipientCtx := dbauthz.As(ctx, recipientSubject)
	authzSharedOnly, err := authzdb.GetChats(recipientCtx, database.GetChatsParams{
		SharedOnly:         true,
		ViewerID:           recipient.ID,
		SharedWithGroupIds: []string{group.ID.String()},
	})
	require.NoError(t, err)
	require.Len(t, authzSharedOnly, 1)
	require.Equal(t, ownerChat.ID, authzSharedOnly[0].Chat.ID)
}

//nolint:tparallel,paralleltest // It toggles the global chat ACL flag.
func TestGetAuthorizedChatsByChatFileIDACLSharing(t *testing.T) {
	if testing.Short() {
		t.SkipNow()
	}

	rbac.SetChatACLDisabled(false)
	t.Cleanup(func() { rbac.SetChatACLDisabled(false) })

	ctx := testutil.Context(t, testutil.WaitMedium)
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	authorizer := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())

	owner := dbgen.User(t, db, database.User{})
	recipient := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         owner.ID,
		OrganizationID: org.ID,
	})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         recipient.ID,
		OrganizationID: org.ID,
	})

	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:                "test-model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		IsDefault:            true,
		CompressionThreshold: 80,
	})

	ownerChat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "shared owner chat",
	})
	sharedACL := database.ChatACL{
		recipient.ID.String(): database.ChatACLEntry{Permissions: []policy.Action{policy.ActionRead}},
	}
	err = db.UpdateChatACLByID(ctx, database.UpdateChatACLByIDParams{
		ID:       ownerChat.ID,
		UserACL:  sharedACL,
		GroupACL: database.ChatACL{},
	})
	require.NoError(t, err)

	fileRow, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
		OwnerID:        owner.ID,
		OrganizationID: org.ID,
		Name:           "shared.txt",
		Mimetype:       "text/plain",
		Data:           []byte("shared file"),
	})
	require.NoError(t, err)

	rejected, err := db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       ownerChat.ID,
		FileIds:      []uuid.UUID{fileRow.ID},
		MaxFileLinks: 10,
	})
	require.NoError(t, err)
	require.Zero(t, rejected)

	recipientSubject, _, err := httpmw.UserRBACSubject(ctx, db, recipient.ID, rbac.ExpandableScope(rbac.ScopeAll))
	require.NoError(t, err)
	preparedRecipient, err := authorizer.Prepare(ctx, recipientSubject, policy.ActionRead, rbac.ResourceChat.Type)
	require.NoError(t, err)

	rows, err := db.GetAuthorizedChatsByChatFileID(ctx, fileRow.ID, preparedRecipient)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, ownerChat.ID, rows[0].ID)
	require.Equal(t, sharedACL, rows[0].UserACL)
	require.Empty(t, rows[0].GroupACL)
}

func TestLinkChatFilesDeduplicatesInput(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: model.ID,
	})
	file, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
		OwnerID:        user.ID,
		OrganizationID: org.ID,
		Name:           "duplicate.txt",
		Mimetype:       "text/plain",
		Data:           []byte("duplicate"),
	})
	require.NoError(t, err)

	rejected, err := db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       chat.ID,
		FileIds:      []uuid.UUID{file.ID, file.ID},
		MaxFileLinks: 1,
	})
	require.NoError(t, err)
	require.Zero(t, rejected)

	files, err := db.GetChatFileMetadataByChatID(ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, file.ID, files[0].ID)
}

// TestLinkChatFilesRejectsOverCapBatchOfLinkedFiles verifies that a batch
// larger than the cap is rejected even when every file in it is already
// linked, which happens after the cap is lowered below a chat's file count.
func TestLinkChatFilesRejectsOverCapBatchOfLinkedFiles(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: model.ID,
	})
	fileIDs := make([]uuid.UUID, 0, 3)
	for i := range 3 {
		file, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
			OwnerID:        user.ID,
			OrganizationID: org.ID,
			Name:           fmt.Sprintf("linked-%d.txt", i),
			Mimetype:       "text/plain",
			Data:           []byte("linked"),
		})
		require.NoError(t, err)
		fileIDs = append(fileIDs, file.ID)
	}
	rejected, err := db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       chat.ID,
		FileIds:      fileIDs,
		MaxFileLinks: 5,
	})
	require.NoError(t, err)
	require.Zero(t, rejected)

	rejected, err = db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       chat.ID,
		FileIds:      fileIDs,
		MaxFileLinks: 2,
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, rejected, "a batch above the lowered cap must be rejected even though nothing is new")
}

func TestChatTitleSource(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	newChat := func(t *testing.T, db database.Store, seed database.Chat) database.Chat {
		t.Helper()
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})
		seed.OrganizationID = org.ID
		seed.OwnerID = user.ID
		seed.LastModelConfigID = model.ID
		return dbgen.Chat(t, db, seed)
	}

	// Two writes in one transaction share NOW(), so this proves the stamp
	// advances even when the clock does not.
	t.Run("TitleUpdatedAtStrictlyIncreasesPerWrite", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		db, _ := dbtestutil.NewDB(t)
		chat := newChat(t, db, database.Chat{Title: "before"})
		require.Equal(t, database.ChatTitleSourceFallback, chat.TitleSource, "insert without a source must default to fallback")

		var first, second database.Chat
		err := db.InTx(func(tx database.Store) error {
			var err error
			first, err = tx.UpdateChatTitleByID(ctx, database.UpdateChatTitleByIDParams{
				ID: chat.ID, Title: "first", TitleSource: database.ChatTitleSourceUser,
			})
			if err != nil {
				return err
			}
			second, err = tx.UpdateChatTitleByID(ctx, database.UpdateChatTitleByIDParams{
				ID: chat.ID, Title: "second", TitleSource: database.ChatTitleSourceUser,
			})
			return err
		}, nil)
		require.NoError(t, err)
		require.True(t, first.TitleUpdatedAt.After(chat.TitleUpdatedAt))
		require.True(t, second.TitleUpdatedAt.After(first.TitleUpdatedAt))
	})

	t.Run("WritesOnlyAtOrAboveCurrentSource", func(t *testing.T) {
		t.Parallel()

		// Ascending rank.
		sources := []database.ChatTitleSource{
			database.ChatTitleSourceFallback,
			database.ChatTitleSourceGenerated,
			database.ChatTitleSourceUser,
		}
		for currentRank, current := range sources {
			for incomingRank, incoming := range sources {
				wantWrite := incomingRank >= currentRank
				t.Run(string(current)+"_then_"+string(incoming), func(t *testing.T) {
					t.Parallel()
					ctx := testutil.Context(t, testutil.WaitMedium)
					db, _ := dbtestutil.NewDB(t)
					chat := newChat(t, db, database.Chat{Title: "before", TitleSource: current})

					updated, err := db.UpdateChatTitleByID(ctx, database.UpdateChatTitleByIDParams{
						ID:          chat.ID,
						Title:       "after",
						TitleSource: incoming,
					})
					fetched, fetchErr := db.GetChatByID(ctx, chat.ID)
					require.NoError(t, fetchErr)
					if !wantWrite {
						require.ErrorIs(t, err, sql.ErrNoRows)
						require.Equal(t, "before", fetched.Title)
						require.Equal(t, current, fetched.TitleSource)
						return
					}
					require.NoError(t, err)
					require.Equal(t, "after", updated.Title)
					require.Equal(t, incoming, updated.TitleSource)
					require.Equal(t, incoming, fetched.TitleSource)
					require.True(t, updated.UpdatedAt.Equal(chat.UpdatedAt), "title writes must not reorder chat lists")
				})
			}
		}
	})
}

func TestLinkChatFilesEvictsOldest(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})
	newChat := func() database.Chat {
		return dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			LastModelConfigID: model.ID,
		})
	}
	const maxLinks = 3
	base := dbtime.Now().Add(-time.Hour)
	newFiles := func(n int) []uuid.UUID {
		ids := make([]uuid.UUID, 0, n)
		for i := 0; i < n; i++ {
			file, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
				OwnerID:        user.ID,
				OrganizationID: org.ID,
				Name:           fmt.Sprintf("file-%d.txt", i),
				Mimetype:       "text/plain",
				Data:           []byte("data"),
			})
			require.NoError(t, err)
			_, err = sqlDB.ExecContext(ctx,
				"UPDATE chat_files SET created_at = $1 WHERE id = $2",
				base.Add(time.Duration(i)*time.Second), file.ID)
			require.NoError(t, err)
			ids = append(ids, file.ID)
		}
		return ids
	}
	linkedIDs := func(chatID uuid.UUID) []uuid.UUID {
		files, err := db.GetChatFileMetadataByChatID(ctx, chatID)
		require.NoError(t, err)
		ids := make([]uuid.UUID, 0, len(files))
		for _, f := range files {
			ids = append(ids, f.ID)
		}
		return ids
	}

	// Linking one file past the cap deletes the oldest file.
	chat := newChat()
	files := newFiles(maxLinks + 1)
	rejected, err := db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       chat.ID,
		FileIds:      files[:maxLinks],
		MaxFileLinks: maxLinks,
	})
	require.NoError(t, err)
	require.Zero(t, rejected)
	rejected, err = db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       chat.ID,
		FileIds:      files[maxLinks:],
		MaxFileLinks: maxLinks,
	})
	require.NoError(t, err)
	require.Zero(t, rejected)
	require.Equal(t, files[1:], linkedIDs(chat.ID))
	_, err = db.GetChatFileByID(ctx, files[0])
	require.ErrorIs(t, err, sql.ErrNoRows)

	// A single batch over the cap is rejected and deletes nothing.
	chat = newChat()
	files = newFiles(maxLinks + 1)
	rejected, err = db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       chat.ID,
		FileIds:      files,
		MaxFileLinks: maxLinks,
	})
	require.NoError(t, err)
	require.EqualValues(t, maxLinks+1, rejected)
	require.Empty(t, linkedIDs(chat.ID))
	for _, id := range files {
		_, err = db.GetChatFileByID(ctx, id)
		require.NoError(t, err)
	}

	// A file links to one chat only.
	chat = newChat()
	files = newFiles(1)
	rejected, err = db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       chat.ID,
		FileIds:      files,
		MaxFileLinks: maxLinks,
	})
	require.NoError(t, err)
	require.Zero(t, rejected)
	_, err = db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       newChat().ID,
		FileIds:      files,
		MaxFileLinks: maxLinks,
	})
	require.True(t, database.IsUniqueViolation(err, database.UniqueChatFileLinksFileIDKey))
	require.Equal(t, files, linkedIDs(chat.ID))
}

func TestGetChatFileDataPrefixesByIDs(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	ctx := testutil.Context(t, testutil.WaitMedium)
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	owner := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})

	longData := bytes.Repeat([]byte("a"), 100)
	longFile, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
		OwnerID:        owner.ID,
		OrganizationID: org.ID,
		Name:           "long.txt",
		Mimetype:       "text/plain",
		Data:           longData,
	})
	require.NoError(t, err)
	shortFile, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
		OwnerID:        owner.ID,
		OrganizationID: org.ID,
		Name:           "short.txt",
		Mimetype:       "text/plain",
		Data:           []byte("tiny"),
	})
	require.NoError(t, err)

	rows, err := db.GetChatFileDataPrefixesByIDs(ctx, database.GetChatFileDataPrefixesByIDsParams{
		IDs:         []uuid.UUID{longFile.ID, shortFile.ID},
		PrefixBytes: 16,
	})
	require.NoError(t, err)
	require.Len(t, rows, 2)

	prefixes := make(map[uuid.UUID]database.GetChatFileDataPrefixesByIDsRow, len(rows))
	for _, row := range rows {
		prefixes[row.ID] = row
	}
	require.Equal(t, longData[:16], prefixes[longFile.ID].DataPrefix)
	require.Equal(t, []byte("tiny"), prefixes[shortFile.ID].DataPrefix)
	require.Equal(t, owner.ID, prefixes[longFile.ID].OwnerID)
	require.Equal(t, org.ID, prefixes[longFile.ID].OrganizationID)
}

func TestInsertWorkspaceAgentLogs(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}
	sqlDB := testSQLDB(t)
	ctx := context.Background()
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	org := dbgen.Organization(t, db, database.Organization{})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
	})
	resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		JobID: job.ID,
	})
	agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
		ResourceID: resource.ID,
	})
	source := dbgen.WorkspaceAgentLogSource(t, db, database.WorkspaceAgentLogSource{
		WorkspaceAgentID: agent.ID,
	})
	logs, err := db.InsertWorkspaceAgentLogs(ctx, database.InsertWorkspaceAgentLogsParams{
		AgentID:     agent.ID,
		CreatedAt:   dbtime.Now(),
		Output:      []string{"first"},
		Level:       []database.LogLevel{database.LogLevelInfo},
		LogSourceID: source.ID,
		// 1 MB is the max
		OutputLength: 1 << 20,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), logs[0].ID)

	_, err = db.InsertWorkspaceAgentLogs(ctx, database.InsertWorkspaceAgentLogsParams{
		AgentID:      agent.ID,
		CreatedAt:    dbtime.Now(),
		Output:       []string{"second"},
		Level:        []database.LogLevel{database.LogLevelInfo},
		LogSourceID:  source.ID,
		OutputLength: 1,
	})
	require.True(t, database.IsWorkspaceAgentLogsLimitError(err))
}

func TestProxyByHostname(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	// Insert a bunch of different proxies.
	proxies := []struct {
		name             string
		accessURL        string
		wildcardHostname string
	}{
		{
			name:             "one",
			accessURL:        "https://one.coder.com",
			wildcardHostname: "*.wildcard.one.coder.com",
		},
		{
			name:             "two",
			accessURL:        "https://two.coder.com",
			wildcardHostname: "*--suffix.two.coder.com",
		},
		{
			name:             "three",
			accessURL:        "https://three.coder.com:8443",
			wildcardHostname: "*.wildcard.three.coder.com",
		},
		{
			name:             "four",
			accessURL:        "https://four.coder.com/",
			wildcardHostname: "*.wildcard.four.coder.com",
		},
	}
	for _, p := range proxies {
		dbgen.WorkspaceProxy(t, db, database.WorkspaceProxy{
			Name:             p.name,
			Url:              p.accessURL,
			WildcardHostname: p.wildcardHostname,
		})
	}

	cases := []struct {
		name              string
		testHostname      string
		allowAccessURL    bool
		allowWildcardHost bool
		matchProxyName    string
	}{
		{
			name:              "NoMatch",
			testHostname:      "test.com",
			allowAccessURL:    true,
			allowWildcardHost: true,
			matchProxyName:    "",
		},
		{
			name:              "MatchAccessURL",
			testHostname:      "one.coder.com",
			allowAccessURL:    true,
			allowWildcardHost: true,
			matchProxyName:    "one",
		},
		{
			name:              "MatchAccessURLWithPort",
			testHostname:      "three.coder.com",
			allowAccessURL:    true,
			allowWildcardHost: false,
			matchProxyName:    "three",
		},
		{
			name:              "MatchAccessURLWithTrailingSlash",
			testHostname:      "four.coder.com",
			allowAccessURL:    true,
			allowWildcardHost: false,
			matchProxyName:    "four",
		},
		{
			name:              "RejectAccessURLPrefix",
			testHostname:      "one.coder",
			allowAccessURL:    true,
			allowWildcardHost: false,
			matchProxyName:    "",
		},
		{
			name:              "RejectAccessURLTLDPrefix",
			testHostname:      "one.coder.co",
			allowAccessURL:    true,
			allowWildcardHost: false,
			matchProxyName:    "",
		},
		{
			name:              "MatchWildcard",
			testHostname:      "something.wildcard.one.coder.com",
			allowAccessURL:    true,
			allowWildcardHost: true,
			matchProxyName:    "one",
		},
		{
			name:              "RejectWildcardHostnamePrefix",
			testHostname:      "something.wildcard.one.coder",
			allowAccessURL:    false,
			allowWildcardHost: true,
			matchProxyName:    "",
		},
		{
			name:              "MatchSuffix",
			testHostname:      "something--suffix.two.coder.com",
			allowAccessURL:    true,
			allowWildcardHost: true,
			matchProxyName:    "two",
		},
		{
			name:              "RejectSuffixHostnamePrefix",
			testHostname:      "something--suffix.two.coder",
			allowAccessURL:    false,
			allowWildcardHost: true,
			matchProxyName:    "",
		},
		{
			name:              "ValidateHostname/1",
			testHostname:      ".*ne.coder.com",
			allowAccessURL:    true,
			allowWildcardHost: true,
			matchProxyName:    "",
		},
		{
			name:              "ValidateHostname/2",
			testHostname:      "https://one.coder.com",
			allowAccessURL:    true,
			allowWildcardHost: true,
			matchProxyName:    "",
		},
		{
			name:              "ValidateHostname/3",
			testHostname:      "one.coder.com:8080/hello",
			allowAccessURL:    true,
			allowWildcardHost: true,
			matchProxyName:    "",
		},
		{
			name:              "IgnoreAccessURLMatch",
			testHostname:      "one.coder.com",
			allowAccessURL:    false,
			allowWildcardHost: true,
			matchProxyName:    "",
		},
		{
			name:              "IgnoreWildcardMatch",
			testHostname:      "hi.wildcard.one.coder.com",
			allowAccessURL:    true,
			allowWildcardHost: false,
			matchProxyName:    "",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			proxy, err := db.GetWorkspaceProxyByHostname(context.Background(), database.GetWorkspaceProxyByHostnameParams{
				Hostname:              c.testHostname,
				AllowAccessUrl:        c.allowAccessURL,
				AllowWildcardHostname: c.allowWildcardHost,
			})
			if c.matchProxyName == "" {
				require.ErrorIs(t, err, sql.ErrNoRows)
				require.Empty(t, proxy)
			} else {
				require.NoError(t, err)
				require.NotEmpty(t, proxy)
				require.Equal(t, c.matchProxyName, proxy.Name)
			}
		})
	}
}

func TestDefaultProxy(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	ctx := testutil.Context(t, testutil.WaitLong)
	depID := uuid.NewString()
	err = db.InsertDeploymentID(ctx, depID)
	require.NoError(t, err, "insert deployment id")

	// Fetch empty proxy values
	defProxy, err := db.GetDefaultProxyConfig(ctx)
	require.NoError(t, err, "get def proxy")

	require.Equal(t, defProxy.DisplayName, "Default")
	require.Equal(t, defProxy.IconURL, "/emojis/1f3e1.png")

	// Set the proxy values
	args := database.UpsertDefaultProxyParams{
		DisplayName: "displayname",
		IconURL:     "/icon.png",
	}
	err = db.UpsertDefaultProxy(ctx, args)
	require.NoError(t, err, "insert def proxy")

	defProxy, err = db.GetDefaultProxyConfig(ctx)
	require.NoError(t, err, "get def proxy")
	require.Equal(t, defProxy.DisplayName, args.DisplayName)
	require.Equal(t, defProxy.IconURL, args.IconURL)

	// Upsert values
	args = database.UpsertDefaultProxyParams{
		DisplayName: "newdisplayname",
		IconURL:     "/newicon.png",
	}
	err = db.UpsertDefaultProxy(ctx, args)
	require.NoError(t, err, "upsert def proxy")

	defProxy, err = db.GetDefaultProxyConfig(ctx)
	require.NoError(t, err, "get def proxy")
	require.Equal(t, defProxy.DisplayName, args.DisplayName)
	require.Equal(t, defProxy.IconURL, args.IconURL)

	// Ensure other site configs are the same
	found, err := db.GetDeploymentID(ctx)
	require.NoError(t, err, "get deployment id")
	require.Equal(t, depID, found)
}

func TestQueuePosition(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.SkipNow()
	}
	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	ctx := testutil.Context(t, testutil.WaitLong)

	org := dbgen.Organization(t, db, database.Organization{})
	jobCount := 10
	jobs := []database.ProvisionerJob{}
	jobIDs := []uuid.UUID{}
	for i := 0; i < jobCount; i++ {
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Tags:           database.StringMap{},
		})
		jobs = append(jobs, job)
		jobIDs = append(jobIDs, job.ID)

		// We need a slight amount of time between each insertion to ensure that
		// the queue position is correct... it's sorted by `created_at`.
		time.Sleep(time.Millisecond)
	}

	// Create default provisioner daemon:
	dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
		Name:         "default_provisioner",
		Provisioners: []database.ProvisionerType{database.ProvisionerTypeEcho},
		// Ensure the `tags` field is NOT NULL for the default provisioner;
		// otherwise, it won't be able to pick up any jobs.
		Tags: database.StringMap{},
	})

	queued, err := db.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
		IDs:             jobIDs,
		StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
	})
	require.NoError(t, err)
	require.Len(t, queued, jobCount)
	sort.Slice(queued, func(i, j int) bool {
		return queued[i].QueuePosition < queued[j].QueuePosition
	})
	// Ensure that the queue positions are correct based on insertion ID!
	for index, job := range queued {
		require.Equal(t, job.QueuePosition, int64(index+1))
		require.Equal(t, job.ProvisionerJob.ID, jobs[index].ID)
	}

	job, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
		OrganizationID: org.ID,
		StartedAt: sql.NullTime{
			Time:  dbtime.Now(),
			Valid: true,
		},
		Types:    database.AllProvisionerTypeValues(),
		JobTypes: database.DefaultProvisionerDaemonJobTypes(),
		WorkerID: uuid.NullUUID{
			UUID:  uuid.New(),
			Valid: true,
		},
		ProvisionerTags: json.RawMessage("{}"),
	})
	require.NoError(t, err)
	require.Equal(t, jobs[0].ID, job.ID)

	queued, err = db.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
		IDs:             jobIDs,
		StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
	})
	require.NoError(t, err)
	require.Len(t, queued, jobCount)
	sort.Slice(queued, func(i, j int) bool {
		return queued[i].QueuePosition < queued[j].QueuePosition
	})
	// Ensure that queue positions are updated now that the first job has been acquired!
	for index, job := range queued {
		if index == 0 {
			require.Equal(t, job.QueuePosition, int64(0))
			continue
		}
		require.Equal(t, job.QueuePosition, int64(index))
		require.Equal(t, job.ProvisionerJob.ID, jobs[index].ID)
	}
}

func TestAcquireProvisionerJob(t *testing.T) {
	t.Parallel()

	t.Run("HumanInitiatedJobsFirst", func(t *testing.T) {
		t.Parallel()
		var (
			db, _       = dbtestutil.NewDB(t)
			ctx         = testutil.Context(t, testutil.WaitMedium)
			org         = dbgen.Organization(t, db, database.Organization{})
			_           = dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{}) // Required for queue position
			now         = dbtime.Now()
			numJobs     = 10
			humanIDs    = make([]uuid.UUID, 0, numJobs/2)
			prebuildIDs = make([]uuid.UUID, 0, numJobs/2)
		)

		// Given: a number of jobs in the queue, with prebuilds and non-prebuilds interleaved
		for idx := range numJobs {
			var initiator uuid.UUID
			if idx%2 == 0 {
				initiator = database.PrebuildsSystemUserID
			} else {
				initiator = uuid.MustParse("c0dec0de-c0de-c0de-c0de-c0dec0dec0de")
			}
			pj, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
				ID:             uuid.MustParse(fmt.Sprintf("00000000-0000-0000-0000-00000000000%x", idx+1)),
				CreatedAt:      time.Now().Add(-time.Second * time.Duration(idx)),
				UpdatedAt:      time.Now().Add(-time.Second * time.Duration(idx)),
				InitiatorID:    initiator,
				OrganizationID: org.ID,
				Provisioner:    database.ProvisionerTypeEcho,
				Type:           database.ProvisionerJobTypeWorkspaceBuild,
				StorageMethod:  database.ProvisionerStorageMethodFile,
				FileID:         uuid.New(),
				Input:          json.RawMessage(`{}`),
				Tags:           database.StringMap{},
				TraceMetadata:  pqtype.NullRawMessage{},
			})
			require.NoError(t, err)
			// We expected prebuilds to be acquired after human-initiated jobs.
			if initiator == database.PrebuildsSystemUserID {
				prebuildIDs = append([]uuid.UUID{pj.ID}, prebuildIDs...)
			} else {
				humanIDs = append([]uuid.UUID{pj.ID}, humanIDs...)
			}
			t.Logf("created job id=%q initiator=%q created_at=%q", pj.ID.String(), pj.InitiatorID.String(), pj.CreatedAt.String())
		}

		expectedIDs := append(humanIDs, prebuildIDs...) //nolint:gocritic // not the same slice

		// When: we query the queue positions for the jobs
		qjs, err := db.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
			IDs:             expectedIDs,
			StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
		})
		require.NoError(t, err)
		require.Len(t, qjs, numJobs)
		// Ensure the jobs are sorted by queue position.
		sort.Slice(qjs, func(i, j int) bool {
			return qjs[i].QueuePosition < qjs[j].QueuePosition
		})

		// Then: the queue positions for the jobs should indicate the order in which
		// they will be acquired, with human-initiated jobs first.
		for idx, qj := range qjs {
			t.Logf("queued job %d/%d id=%q initiator=%q created_at=%q queue_position=%d", idx+1, numJobs, qj.ProvisionerJob.ID.String(), qj.ProvisionerJob.InitiatorID.String(), qj.ProvisionerJob.CreatedAt.String(), qj.QueuePosition)
			require.Equal(t, expectedIDs[idx].String(), qj.ProvisionerJob.ID.String(), "job %d/%d should match expected id", idx+1, numJobs)
			require.Equal(t, int64(idx+1), qj.QueuePosition, "job %d/%d should have queue position %d", idx+1, numJobs, idx+1)
		}

		// When: the jobs are acquired
		// Then: human-initiated jobs are prioritized first.
		for idx := range numJobs {
			acquired, err := db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
				OrganizationID:  org.ID,
				StartedAt:       sql.NullTime{Time: time.Now(), Valid: true},
				WorkerID:        uuid.NullUUID{UUID: uuid.New(), Valid: true},
				Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
				JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
				ProvisionerTags: json.RawMessage(`{}`),
			})
			require.NoError(t, err)
			require.Equal(t, expectedIDs[idx].String(), acquired.ID.String(), "acquired job %d/%d with initiator %q", idx+1, numJobs, acquired.InitiatorID.String())
			t.Logf("acquired job id=%q initiator=%q created_at=%q", acquired.ID.String(), acquired.InitiatorID.String(), acquired.CreatedAt.String())
			err = db.UpdateProvisionerJobWithCompleteByID(ctx, database.UpdateProvisionerJobWithCompleteByIDParams{
				ID:          acquired.ID,
				UpdatedAt:   now,
				CompletedAt: sql.NullTime{Time: now, Valid: true},
				Error:       sql.NullString{},
				ErrorCode:   sql.NullString{},
			})
			require.NoError(t, err, "mark job %d/%d as complete", idx+1, numJobs)
		}
	})

	t.Run("SkipsCanceledPendingJobs", func(t *testing.T) {
		t.Parallel()
		var (
			db, _ = dbtestutil.NewDB(t)
			ctx   = testutil.Context(t, testutil.WaitMedium)
			org   = dbgen.Organization(t, db, database.Organization{})
			now   = dbtime.Now()
		)

		// Insert a pending job (started_at is NULL).
		job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
			ID:             uuid.New(),
			CreatedAt:      now,
			UpdatedAt:      now,
			InitiatorID:    uuid.New(),
			OrganizationID: org.ID,
			Provisioner:    database.ProvisionerTypeEcho,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			StorageMethod:  database.ProvisionerStorageMethodFile,
			FileID:         uuid.New(),
			Input:          json.RawMessage(`{}`),
			Tags:           database.StringMap{},
			TraceMetadata:  pqtype.NullRawMessage{},
		})
		require.NoError(t, err)

		// Cancel it while still pending. In production (workspacebuilds.go), canceling
		// a pending build sets completed_at but leaves started_at NULL since no
		// provisioner ever started the job.
		err = db.UpdateProvisionerJobWithCancelByID(ctx, database.UpdateProvisionerJobWithCancelByIDParams{
			ID:          job.ID,
			CanceledAt:  sql.NullTime{Time: now, Valid: true},
			CompletedAt: sql.NullTime{Time: now, Valid: true},
		})
		require.NoError(t, err)

		// AcquireProvisionerJob should skip this job since it's already completed.
		_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
			OrganizationID:  org.ID,
			StartedAt:       sql.NullTime{Time: now, Valid: true},
			WorkerID:        uuid.NullUUID{UUID: uuid.New(), Valid: true},
			Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
			JobTypes:        database.DefaultProvisionerDaemonJobTypes(),
			ProvisionerTags: json.RawMessage(`{}`),
		})
		require.ErrorIs(t, err, sql.ErrNoRows)
	})

	t.Run("JobTypes", func(t *testing.T) {
		t.Parallel()
		var (
			db, _ = dbtestutil.NewDB(t)
			ctx   = testutil.Context(t, testutil.WaitMedium)
			org   = dbgen.Organization(t, db, database.Organization{})
			now   = dbtime.Now()
		)

		// Given: a foundation build and a template version import queued
		// ahead of a workspace build.
		foundationBuild := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeFoundationBuild,
			CreatedAt:      now.Add(-2 * time.Minute),
			Tags:           database.StringMap{},
		})
		templateImport := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
			CreatedAt:      now.Add(-time.Minute),
			Tags:           database.StringMap{},
		})
		workspaceBuild := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			CreatedAt:      now,
			Tags:           database.StringMap{},
		})
		acquire := func(jobTypes ...database.ProvisionerJobType) (database.ProvisionerJob, error) {
			return db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
				OrganizationID:  org.ID,
				StartedAt:       sql.NullTime{Time: now, Valid: true},
				WorkerID:        uuid.NullUUID{UUID: uuid.New(), Valid: true},
				Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
				JobTypes:        jobTypes,
				ProvisionerTags: json.RawMessage(`{}`),
			})
		}

		// A caller that accepts no job type takes nothing.
		_, err := acquire()
		require.ErrorIs(t, err, sql.ErrNoRows)

		// A caller skips the jobs of types it does not accept and takes the
		// job queued behind them.
		acquired, err := acquire(database.ProvisionerJobTypeWorkspaceBuild)
		require.NoError(t, err)
		require.Equal(t, workspaceBuild.ID, acquired.ID)
		_, err = acquire(database.ProvisionerJobTypeWorkspaceBuild)
		require.ErrorIs(t, err, sql.ErrNoRows)

		// A caller takes the oldest job among the types it accepts.
		acquired, err = acquire(database.ProvisionerJobTypeTemplateVersionImport, database.ProvisionerJobTypeFoundationBuild)
		require.NoError(t, err)
		require.Equal(t, foundationBuild.ID, acquired.ID)
		acquired, err = acquire(database.ProvisionerJobTypeTemplateVersionImport, database.ProvisionerJobTypeFoundationBuild)
		require.NoError(t, err)
		require.Equal(t, templateImport.ID, acquired.ID)
	})

	t.Run("ProvisionerKeyLock", func(t *testing.T) {
		t.Parallel()
		var (
			db, _ = dbtestutil.NewDB(t)
			ctx   = testutil.Context(t, testutil.WaitMedium)
			org   = dbgen.Organization(t, db, database.Organization{})
			key   = dbgen.ProvisionerKey(t, db, database.ProvisionerKey{OrganizationID: org.ID})
		)

		// While the key exists, the lock returns its ID.
		id, err := db.LockProvisionerKeyByIDForShare(ctx, key.ID)
		require.NoError(t, err)
		require.Equal(t, key.ID, id)

		// Once the key is deleted, the lock reports no rows.
		err = db.DeleteProvisionerKey(ctx, key.ID)
		require.NoError(t, err)
		_, err = db.LockProvisionerKeyByIDForShare(ctx, key.ID)
		require.ErrorIs(t, err, sql.ErrNoRows)
	})
}

func TestUserLastSeenFilter(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}
	t.Run("Before", func(t *testing.T) {
		t.Parallel()
		sqlDB := testSQLDB(t)
		err := migrations.Up(sqlDB)
		require.NoError(t, err)
		db := database.New(sqlDB)
		ctx := context.Background()
		now := dbtime.Now()

		yesterday := dbgen.User(t, db, database.User{
			LastSeenAt: now.Add(time.Hour * -25),
		})
		today := dbgen.User(t, db, database.User{
			LastSeenAt: now,
		})
		lastWeek := dbgen.User(t, db, database.User{
			LastSeenAt: now.Add((time.Hour * -24 * 7) + (-1 * time.Hour)),
		})

		beforeToday, err := db.GetUsers(ctx, database.GetUsersParams{
			LastSeenBefore: now.Add(time.Hour * -24),
		})
		require.NoError(t, err)
		database.ConvertUserRows(beforeToday)

		requireUsersMatch(t, []database.User{yesterday, lastWeek}, beforeToday, "before today")

		justYesterday, err := db.GetUsers(ctx, database.GetUsersParams{
			LastSeenBefore: now.Add(time.Hour * -24),
			LastSeenAfter:  now.Add(time.Hour * -24 * 2),
		})
		require.NoError(t, err)
		requireUsersMatch(t, []database.User{yesterday}, justYesterday, "just yesterday")

		all, err := db.GetUsers(ctx, database.GetUsersParams{
			LastSeenBefore: now.Add(time.Hour),
		})
		require.NoError(t, err)
		requireUsersMatch(t, []database.User{today, yesterday, lastWeek}, all, "all")

		allAfterLastWeek, err := db.GetUsers(ctx, database.GetUsersParams{
			LastSeenAfter: now.Add(time.Hour * -24 * 7),
		})
		require.NoError(t, err)
		requireUsersMatch(t, []database.User{today, yesterday}, allAfterLastWeek, "after last week")
	})
}

func TestGetUsers_IncludeSystem(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		includeSystem  bool
		wantSystemUser bool
	}{
		{
			name:           "include system users",
			includeSystem:  true,
			wantSystemUser: true,
		},
		{
			name:           "exclude system users",
			includeSystem:  false,
			wantSystemUser: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)

			// Given: a system user
			// postgres: introduced by migration coderd/database/migrations/00030*_system_user.up.sql
			db, _ := dbtestutil.NewDB(t)
			other := dbgen.User(t, db, database.User{})
			users, err := db.GetUsers(ctx, database.GetUsersParams{
				IncludeSystem: tt.includeSystem,
			})
			require.NoError(t, err)

			// Should always find the regular user
			foundRegularUser := false
			foundSystemUser := false

			for _, u := range users {
				if u.IsSystem {
					foundSystemUser = true
					require.Equal(t, database.PrebuildsSystemUserID, u.ID)
				} else {
					foundRegularUser = true
					require.Equalf(t, other.ID.String(), u.ID.String(), "found unexpected regular user")
				}
			}

			require.True(t, foundRegularUser, "regular user should always be found")
			require.Equal(t, tt.wantSystemUser, foundSystemUser, "system user presence should match includeSystem setting")
			require.Equal(t, tt.wantSystemUser, len(users) == 2, "should have 2 users when including system user, 1 otherwise")
		})
	}
}

func TestUpdateSystemUser(t *testing.T) {
	t.Parallel()

	// TODO (sasswart): We've disabled the protection that prevents updates to system users
	// while we reassess the mechanism to do so. Rather than skip the test, we've just inverted
	// the assertions to ensure that the behavior is as desired.
	// Once we've re-enabeld the system user protection, we'll revert the assertions.

	ctx := testutil.Context(t, testutil.WaitLong)

	// Given: a system user introduced by migration coderd/database/migrations/00030*_system_user.up.sql
	db, _ := dbtestutil.NewDB(t)
	users, err := db.GetUsers(ctx, database.GetUsersParams{
		IncludeSystem: true,
	})
	require.NoError(t, err)
	var systemUser database.GetUsersRow
	for _, u := range users {
		if u.IsSystem {
			systemUser = u
		}
	}
	require.NotNil(t, systemUser)

	// When: attempting to update a system user's name.
	_, err = db.UpdateUserProfile(ctx, database.UpdateUserProfileParams{
		ID:        systemUser.ID,
		Email:     systemUser.Email,
		Username:  systemUser.Username,
		AvatarURL: systemUser.AvatarURL,
		Name:      "not prebuilds",
	})
	// Then: the attempt is rejected by a postgres trigger.
	// require.ErrorContains(t, err, "Cannot modify or delete system users")
	require.NoError(t, err)

	// When: attempting to delete a system user.
	err = db.UpdateUserDeletedByID(ctx, systemUser.ID)
	// Then: the attempt is rejected by a postgres trigger.
	// require.ErrorContains(t, err, "Cannot modify or delete system users")
	require.NoError(t, err)

	// When: attempting to update a user's roles.
	_, err = db.UpdateUserRoles(ctx, database.UpdateUserRolesParams{
		ID:           systemUser.ID,
		GrantedRoles: []string{rbac.RoleAuditor().String()},
	})
	// Then: the attempt is rejected by a postgres trigger.
	// require.ErrorContains(t, err, "Cannot modify or delete system users")
	require.NoError(t, err)
}

func TestInsertUserServiceAccountConstraints(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)

	// Happy path: should succeed.
	t.Run("ServiceAccountWithEmptyEmailAndLoginNone", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		user, err := db.InsertUser(ctx, database.InsertUserParams{
			Email:            "",
			LoginType:        database.LoginTypeNone,
			ID:               uuid.New(),
			Username:         "sa-ok",
			RBACRoles:        []string{},
			IsServiceAccount: true,
		})
		require.NoError(t, err)
		require.True(t, user.IsServiceAccount)
		require.Empty(t, user.Email)
	})

	// Service account with a non-empty email should be rejected
	// by the users_email_not_empty constraint.
	t.Run("ServiceAccountWithNonEmptyEmail", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		_, err := db.InsertUser(ctx, database.InsertUserParams{
			Email:            "sa@coder.com",
			LoginType:        database.LoginTypeNone,
			ID:               uuid.New(),
			Username:         "sa-with-email",
			RBACRoles:        []string{},
			IsServiceAccount: true,
		})
		require.Error(t, err)
		require.True(t, database.IsCheckViolation(err, database.CheckUsersEmailNotEmpty))
	})

	// A non-service-account with empty email should be rejected
	// by the users_email_not_empty constraint.
	t.Run("RegularUserWithEmptyEmail", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		_, err := db.InsertUser(ctx, database.InsertUserParams{
			Email:            "",
			LoginType:        database.LoginTypePassword,
			ID:               uuid.New(),
			Username:         "regular-no-email",
			RBACRoles:        []string{},
			IsServiceAccount: false,
		})
		require.Error(t, err)
		require.True(t, database.IsCheckViolation(err, database.CheckUsersEmailNotEmpty))
	})

	// Service account with login_type!=none should be rejected
	// by the users_service_account_login_type constraint.
	t.Run("ServiceAccountWithPasswordLoginType", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		_, err := db.InsertUser(ctx, database.InsertUserParams{
			Email:            "",
			LoginType:        database.LoginTypePassword,
			ID:               uuid.New(),
			Username:         "sa-with-password",
			RBACRoles:        []string{},
			IsServiceAccount: true,
		})
		require.Error(t, err)
		require.True(t, database.IsCheckViolation(err, database.CheckUsersServiceAccountLoginType))
	})
}

func TestGetActiveUserCount(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	// Seed users: 2 active humans, 1 active service account,
	// 1 dormant, 1 deleted. Only the 2 active humans should
	// be counted for license seat purposes.
	_ = dbgen.User(t, db, database.User{
		Status: database.UserStatusActive,
	})
	_ = dbgen.User(t, db, database.User{
		Status: database.UserStatusActive,
	})
	_ = dbgen.User(t, db, database.User{
		Status:           database.UserStatusActive,
		IsServiceAccount: true,
	})
	_ = dbgen.User(t, db, database.User{
		Status: database.UserStatusDormant,
	})
	_ = dbgen.User(t, db, database.User{
		Status:  database.UserStatusActive,
		Deleted: true,
	})

	count, err := db.GetActiveUserCount(ctx, false)
	require.NoError(t, err)
	require.Equal(t, int64(2), count)
}

func TestUserChangeLoginType(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	ctx := context.Background()

	alice := dbgen.User(t, db, database.User{
		LoginType: database.LoginTypePassword,
	})
	bob := dbgen.User(t, db, database.User{
		LoginType: database.LoginTypePassword,
	})
	bobExpPass := bob.HashedPassword
	require.NotEmpty(t, alice.HashedPassword, "hashed password should not start empty")
	require.NotEmpty(t, bob.HashedPassword, "hashed password should not start empty")

	alice, err = db.UpdateUserLoginType(ctx, database.UpdateUserLoginTypeParams{
		NewLoginType: database.LoginTypeOIDC,
		UserID:       alice.ID,
	})
	require.NoError(t, err)

	require.Empty(t, alice.HashedPassword, "hashed password should be empty")

	// First check other users are not affected
	bob, err = db.GetUserByID(ctx, bob.ID)
	require.NoError(t, err)
	require.Equal(t, bobExpPass, bob.HashedPassword, "hashed password should not change")

	// Then check password -> password is a noop
	bob, err = db.UpdateUserLoginType(ctx, database.UpdateUserLoginTypeParams{
		NewLoginType: database.LoginTypePassword,
		UserID:       bob.ID,
	})
	require.NoError(t, err)

	bob, err = db.GetUserByID(ctx, bob.ID)
	require.NoError(t, err)
	require.Equal(t, bobExpPass, bob.HashedPassword, "hashed password should not change")
}

func TestDefaultOrg(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	ctx := context.Background()

	// Should start with the default org
	all, err := db.GetOrganizations(ctx, database.GetOrganizationsParams{})
	require.NoError(t, err)
	require.Len(t, all, 1)
	require.True(t, all[0].IsDefault, "first org should always be default")
}

func TestAuditLogDefaultLimit(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	for i := 0; i < 110; i++ {
		dbgen.AuditLog(t, db, database.AuditLog{})
	}

	ctx := testutil.Context(t, testutil.WaitShort)
	rows, err := db.GetAuditLogsOffset(ctx, database.GetAuditLogsOffsetParams{})
	require.NoError(t, err)
	// The length should match the default limit of the SQL query.
	// Updating the sql query requires changing the number below to match.
	require.Len(t, rows, 100)
}

func TestAuditLogCount(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	ctx := testutil.Context(t, testutil.WaitLong)

	dbgen.AuditLog(t, db, database.AuditLog{})

	count, err := db.CountAuditLogs(ctx, database.CountAuditLogsParams{})
	require.NoError(t, err)
	require.Equal(t, int64(1), count)
}

func TestWorkspaceQuotas(t *testing.T) {
	t.Parallel()
	orgMemberIDs := func(o database.OrganizationMember) uuid.UUID {
		return o.UserID
	}
	groupMemberIDs := func(m database.GroupMember) uuid.UUID {
		return m.UserID
	}

	t.Run("CorruptedEveryone", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)

		db, _ := dbtestutil.NewDB(t)
		// Create an extra org as a distraction
		distract := dbgen.Organization(t, db, database.Organization{})
		_, err := db.InsertAllUsersGroup(ctx, distract.ID)
		require.NoError(t, err)

		_, err = db.UpdateGroupByID(ctx, database.UpdateGroupByIDParams{
			QuotaAllowance: 15,
			ID:             distract.ID,
		})
		require.NoError(t, err)

		// Create an org with 2 users
		org := dbgen.Organization(t, db, database.Organization{})

		everyoneGroup, err := db.InsertAllUsersGroup(ctx, org.ID)
		require.NoError(t, err)

		// Add a quota to the everyone group
		_, err = db.UpdateGroupByID(ctx, database.UpdateGroupByIDParams{
			QuotaAllowance: 50,
			ID:             everyoneGroup.ID,
		})
		require.NoError(t, err)

		// Add people to the org
		one := dbgen.User(t, db, database.User{})
		two := dbgen.User(t, db, database.User{})
		memOne := dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         one.ID,
		})
		memTwo := dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         two.ID,
		})

		// Fetch the 'Everyone' group members
		everyoneMembers, err := db.GetGroupMembersByGroupID(ctx, database.GetGroupMembersByGroupIDParams{
			GroupID:       everyoneGroup.ID,
			IncludeSystem: false,
		})
		require.NoError(t, err)

		require.ElementsMatch(t, slice.List(everyoneMembers, groupMemberIDs),
			slice.List([]database.OrganizationMember{memOne, memTwo}, orgMemberIDs))

		// Check the quota is correct.
		allowance, err := db.GetQuotaAllowanceForUser(ctx, database.GetQuotaAllowanceForUserParams{
			UserID:         one.ID,
			OrganizationID: org.ID,
		})
		require.NoError(t, err)
		require.Equal(t, int64(50), allowance)

		// Now try to corrupt the DB
		// Insert rows into the everyone group
		err = db.InsertGroupMember(ctx, database.InsertGroupMemberParams{
			UserID:  memOne.UserID,
			GroupID: org.ID,
		})
		require.NoError(t, err)

		// Ensure allowance remains the same
		allowance, err = db.GetQuotaAllowanceForUser(ctx, database.GetQuotaAllowanceForUserParams{
			UserID:         one.ID,
			OrganizationID: org.ID,
		})
		require.NoError(t, err)
		require.Equal(t, int64(50), allowance)
	})
}

// TestReadCustomRoles tests the input params returns the correct set of roles.
func TestReadCustomRoles(t *testing.T) {
	t.Parallel()

	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)

	db := database.New(sqlDB)
	ctx := testutil.Context(t, testutil.WaitLong)

	// Make a few site roles, and a few org roles
	orgIDs := make([]uuid.UUID, 3)
	for i := range orgIDs {
		orgIDs[i] = uuid.New()
	}

	allRoles := make([]database.CustomRole, 0)
	siteRoles := make([]database.CustomRole, 0)
	orgRoles := make([]database.CustomRole, 0)
	for i := 0; i < 15; i++ {
		orgID := uuid.NullUUID{
			UUID:  orgIDs[i%len(orgIDs)],
			Valid: true,
		}
		if i%4 == 0 {
			// Some should be site wide
			orgID = uuid.NullUUID{}
		}

		role, err := db.InsertCustomRole(ctx, database.InsertCustomRoleParams{
			Name:           fmt.Sprintf("role-%d", i),
			OrganizationID: orgID,
		})
		require.NoError(t, err)
		allRoles = append(allRoles, role)
		if orgID.Valid {
			orgRoles = append(orgRoles, role)
		} else {
			siteRoles = append(siteRoles, role)
		}
	}

	// normalizedRoleName allows for the simple ElementsMatch to work properly.
	normalizedRoleName := func(role database.CustomRole) string {
		return role.Name + ":" + role.OrganizationID.UUID.String()
	}

	roleToLookup := func(role database.CustomRole) database.NameOrganizationPair {
		return database.NameOrganizationPair{
			Name:           role.Name,
			OrganizationID: role.OrganizationID.UUID,
		}
	}

	testCases := []struct {
		Name   string
		Params database.CustomRolesParams
		Match  func(role database.CustomRole) bool
	}{
		{
			Name: "NilRoles",
			Params: database.CustomRolesParams{
				LookupRoles:     nil,
				ExcludeOrgRoles: false,
				OrganizationID:  uuid.UUID{},
			},
			Match: func(role database.CustomRole) bool {
				return true
			},
		},
		{
			// Empty params should return all roles
			Name: "Empty",
			Params: database.CustomRolesParams{
				LookupRoles:     []database.NameOrganizationPair{},
				ExcludeOrgRoles: false,
				OrganizationID:  uuid.UUID{},
			},
			Match: func(role database.CustomRole) bool {
				return true
			},
		},
		{
			Name: "Organization",
			Params: database.CustomRolesParams{
				LookupRoles:     []database.NameOrganizationPair{},
				ExcludeOrgRoles: false,
				OrganizationID:  orgIDs[1],
			},
			Match: func(role database.CustomRole) bool {
				return role.OrganizationID.UUID == orgIDs[1]
			},
		},
		{
			Name: "SpecificOrgRole",
			Params: database.CustomRolesParams{
				LookupRoles: []database.NameOrganizationPair{
					{
						Name:           orgRoles[0].Name,
						OrganizationID: orgRoles[0].OrganizationID.UUID,
					},
				},
			},
			Match: func(role database.CustomRole) bool {
				return role.Name == orgRoles[0].Name && role.OrganizationID.UUID == orgRoles[0].OrganizationID.UUID
			},
		},
		{
			Name: "SpecificSiteRole",
			Params: database.CustomRolesParams{
				LookupRoles: []database.NameOrganizationPair{
					{
						Name:           siteRoles[0].Name,
						OrganizationID: siteRoles[0].OrganizationID.UUID,
					},
				},
			},
			Match: func(role database.CustomRole) bool {
				return role.Name == siteRoles[0].Name && role.OrganizationID.UUID == siteRoles[0].OrganizationID.UUID
			},
		},
		{
			Name: "FewSpecificRoles",
			Params: database.CustomRolesParams{
				LookupRoles: []database.NameOrganizationPair{
					{
						Name:           orgRoles[0].Name,
						OrganizationID: orgRoles[0].OrganizationID.UUID,
					},
					{
						Name:           orgRoles[1].Name,
						OrganizationID: orgRoles[1].OrganizationID.UUID,
					},
					{
						Name:           siteRoles[0].Name,
						OrganizationID: siteRoles[0].OrganizationID.UUID,
					},
				},
			},
			Match: func(role database.CustomRole) bool {
				return (role.Name == orgRoles[0].Name && role.OrganizationID.UUID == orgRoles[0].OrganizationID.UUID) ||
					(role.Name == orgRoles[1].Name && role.OrganizationID.UUID == orgRoles[1].OrganizationID.UUID) ||
					(role.Name == siteRoles[0].Name && role.OrganizationID.UUID == siteRoles[0].OrganizationID.UUID)
			},
		},
		{
			Name: "AllRolesByLookup",
			Params: database.CustomRolesParams{
				LookupRoles: slice.List(allRoles, roleToLookup),
			},
			Match: func(role database.CustomRole) bool {
				return true
			},
		},
		{
			Name: "NotExists",
			Params: database.CustomRolesParams{
				LookupRoles: []database.NameOrganizationPair{
					{
						Name:           "not-exists",
						OrganizationID: uuid.New(),
					},
					{
						Name:           "not-exists",
						OrganizationID: uuid.Nil,
					},
				},
			},
			Match: func(role database.CustomRole) bool {
				return false
			},
		},
		{
			Name: "Mixed",
			Params: database.CustomRolesParams{
				LookupRoles: []database.NameOrganizationPair{
					{
						Name:           "not-exists",
						OrganizationID: uuid.New(),
					},
					{
						Name:           "not-exists",
						OrganizationID: uuid.Nil,
					},
					{
						Name:           orgRoles[0].Name,
						OrganizationID: orgRoles[0].OrganizationID.UUID,
					},
					{
						Name: siteRoles[0].Name,
					},
				},
			},
			Match: func(role database.CustomRole) bool {
				return (role.Name == orgRoles[0].Name && role.OrganizationID.UUID == orgRoles[0].OrganizationID.UUID) ||
					(role.Name == siteRoles[0].Name && role.OrganizationID.UUID == siteRoles[0].OrganizationID.UUID)
			},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			found, err := db.CustomRoles(ctx, tc.Params)
			require.NoError(t, err)
			filtered := make([]database.CustomRole, 0)
			for _, role := range allRoles {
				if tc.Match(role) {
					filtered = append(filtered, role)
				}
			}

			// Names are unique, so this matches ORDER BY name, organization_id.
			slices.SortFunc(filtered, func(x, y database.CustomRole) int {
				return strings.Compare(x.Name, y.Name)
			})
			a := slice.List(filtered, normalizedRoleName)
			b := slice.List(found, normalizedRoleName)
			require.Equal(t, a, b)
		})
	}
}

func TestDeleteCustomRoleDoesNotDeleteSystemRole(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})

	ctx := testutil.Context(t, testutil.WaitShort)

	systemRole, err := db.InsertCustomRole(ctx, database.InsertCustomRoleParams{
		Name:        "test-system-role",
		DisplayName: "",
		OrganizationID: uuid.NullUUID{
			UUID:  org.ID,
			Valid: true,
		},
		SitePermissions:   database.CustomRolePermissions{},
		OrgPermissions:    database.CustomRolePermissions{},
		UserPermissions:   database.CustomRolePermissions{},
		MemberPermissions: database.CustomRolePermissions{},
		IsSystem:          true,
	})
	require.NoError(t, err)

	nonSystemRole, err := db.InsertCustomRole(ctx, database.InsertCustomRoleParams{
		Name:        "test-custom-role",
		DisplayName: "",
		OrganizationID: uuid.NullUUID{
			UUID:  org.ID,
			Valid: true,
		},
		SitePermissions:   database.CustomRolePermissions{},
		OrgPermissions:    database.CustomRolePermissions{},
		UserPermissions:   database.CustomRolePermissions{},
		MemberPermissions: database.CustomRolePermissions{},
		IsSystem:          false,
	})
	require.NoError(t, err)

	err = db.DeleteCustomRole(ctx, database.DeleteCustomRoleParams{
		Name: systemRole.Name,
		OrganizationID: uuid.NullUUID{
			UUID:  org.ID,
			Valid: true,
		},
	})
	require.NoError(t, err)

	err = db.DeleteCustomRole(ctx, database.DeleteCustomRoleParams{
		Name: nonSystemRole.Name,
		OrganizationID: uuid.NullUUID{
			UUID:  org.ID,
			Valid: true,
		},
	})
	require.NoError(t, err)

	roles, err := db.CustomRoles(ctx, database.CustomRolesParams{
		LookupRoles: []database.NameOrganizationPair{
			{
				Name:           systemRole.Name,
				OrganizationID: org.ID,
			},
			{
				Name:           nonSystemRole.Name,
				OrganizationID: org.ID,
			},
		},
		IncludeSystemRoles: true,
	})
	require.NoError(t, err)

	require.Len(t, roles, 1)
	require.Equal(t, systemRole.Name, roles[0].Name)
	require.True(t, roles[0].IsSystem)
}

func TestGetAuthorizationUserRolesImpliedOrgRole(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})

	regularUser := dbgen.User(t, db, database.User{})
	saUser := dbgen.User(t, db, database.User{IsServiceAccount: true})

	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         regularUser.ID,
	})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         saUser.ID,
	})

	ctx := testutil.Context(t, testutil.WaitShort)

	wantMember := rbac.RoleOrgMember() + ":" + org.ID.String()
	wantSA := rbac.RoleOrgServiceAccount() + ":" + org.ID.String()

	// Regular users get the implied organization-member role.
	regularRoles, err := db.GetAuthorizationUserRoles(ctx, regularUser.ID)
	require.NoError(t, err)
	require.Contains(t, regularRoles.Roles, wantMember)
	require.NotContains(t, regularRoles.Roles, wantSA)

	// Service accounts get the implied organization-service-account role.
	saRoles, err := db.GetAuthorizationUserRoles(ctx, saUser.ID)
	require.NoError(t, err)
	require.Contains(t, saRoles.Roles, wantSA)
	require.NotContains(t, saRoles.Roles, wantMember)
}

// TestGetAuthorizationUserRolesUnionsDefaultOrgMemberRoles verifies the
// resolve-at-read semantics for organizations.default_org_member_roles:
// every member's effective roles include the org's defaults, and changes
// to the column propagate on the next request. The union applies to
// regular users and to service accounts; the SQL array_cats the column
// for both code paths (minus agents-access for service accounts).
func TestGetAuthorizationUserRolesUnionsDefaultOrgMemberRoles(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	saUser := dbgen.User(t, db, database.User{IsServiceAccount: true})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         user.ID,
	})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         saUser.ID,
	})

	ctx := testutil.Context(t, testutil.WaitShort)

	// New orgs default to organization-workspace-access; both the regular
	// user's and the service account's effective roles must include the
	// scoped form.
	wantWorkspaceAccess := rbac.RoleOrgWorkspaceAccess() + ":" + org.ID.String()
	initial, err := db.GetAuthorizationUserRoles(ctx, user.ID)
	require.NoError(t, err)
	require.Contains(t, initial.Roles, wantWorkspaceAccess)
	initialSA, err := db.GetAuthorizationUserRoles(ctx, saUser.ID)
	require.NoError(t, err)
	require.Contains(t, initialSA.Roles, wantWorkspaceAccess)

	// Shrinking the org default to empty must immediately drop the role
	// from both effective sets.
	_, err = db.UpdateOrganization(ctx, database.UpdateOrganizationParams{
		ID:                    org.ID,
		UpdatedAt:             dbtime.Now(),
		Name:                  org.Name,
		DisplayName:           org.DisplayName,
		Description:           org.Description,
		Icon:                  org.Icon,
		DefaultOrgMemberRoles: []string{},
	})
	require.NoError(t, err)

	shrunk, err := db.GetAuthorizationUserRoles(ctx, user.ID)
	require.NoError(t, err)
	require.NotContains(t, shrunk.Roles, wantWorkspaceAccess)
	shrunkSA, err := db.GetAuthorizationUserRoles(ctx, saUser.ID)
	require.NoError(t, err)
	require.NotContains(t, shrunkSA.Roles, wantWorkspaceAccess)
}

// TestGetAuthorizationUserRolesServiceAccountAgentsAccess verifies service
// accounts do not inherit agents-access from the org defaults but keep an
// explicit grant.
func TestGetAuthorizationUserRolesServiceAccountAgentsAccess(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	require.Contains(t, org.DefaultOrgMemberRoles, rbac.RoleAgentsAccess())
	user := dbgen.User(t, db, database.User{})
	sa := dbgen.User(t, db, database.User{IsServiceAccount: true})
	grantedSA := dbgen.User(t, db, database.User{IsServiceAccount: true})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: sa.ID})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		OrganizationID: org.ID,
		UserID:         grantedSA.ID,
		Roles:          []string{rbac.RoleAgentsAccess()},
	})

	ctx := testutil.Context(t, testutil.WaitShort)
	wantAgentsAccess := rbac.ScopedRoleAgentsAccess(org.ID).String()
	wantWorkspaceAccess := rbac.ScopedRoleOrgWorkspaceAccess(org.ID).String()

	userRoles, err := db.GetAuthorizationUserRoles(ctx, user.ID)
	require.NoError(t, err)
	require.Contains(t, userRoles.Roles, wantAgentsAccess)

	saRoles, err := db.GetAuthorizationUserRoles(ctx, sa.ID)
	require.NoError(t, err)
	require.NotContains(t, saRoles.Roles, wantAgentsAccess)
	require.Contains(t, saRoles.Roles, wantWorkspaceAccess)

	grantedRoles, err := db.GetAuthorizationUserRoles(ctx, grantedSA.ID)
	require.NoError(t, err)
	require.Contains(t, grantedRoles.Roles, wantAgentsAccess)
}

func TestUpdateOrganizationWorkspaceSharingSettings(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})

	ctx := testutil.Context(t, testutil.WaitShort)

	updated, err := db.UpdateOrganizationWorkspaceSharingSettings(ctx, database.UpdateOrganizationWorkspaceSharingSettingsParams{
		ID:                       org.ID,
		ShareableWorkspaceOwners: database.ShareableWorkspaceOwnersNone,
		UpdatedAt:                dbtime.Now(),
	})
	require.NoError(t, err)
	require.Equal(t, database.ShareableWorkspaceOwnersNone, updated.ShareableWorkspaceOwners)

	got, err := db.GetOrganizationByID(ctx, org.ID)
	require.NoError(t, err)
	require.Equal(t, database.ShareableWorkspaceOwnersNone, got.ShareableWorkspaceOwners)
}

func TestDeleteWorkspaceACLsByOrganization(t *testing.T) {
	t.Parallel()

	t.Run("DeletesAll", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		org1 := dbgen.Organization(t, db, database.Organization{})
		org2 := dbgen.Organization(t, db, database.Organization{})

		owner1 := dbgen.User(t, db, database.User{})
		owner2 := dbgen.User(t, db, database.User{})
		sharedUser := dbgen.User(t, db, database.User{})
		sharedGroup := dbgen.Group(t, db, database.Group{
			OrganizationID: org1.ID,
		})

		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org1.ID,
			UserID:         owner1.ID,
		})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org2.ID,
			UserID:         owner2.ID,
		})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org1.ID,
			UserID:         sharedUser.ID,
		})

		ws1 := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        owner1.ID,
			OrganizationID: org1.ID,
			UserACL: database.WorkspaceACL{
				sharedUser.ID.String(): {
					Permissions: []policy.Action{policy.ActionRead},
				},
			},
			GroupACL: database.WorkspaceACL{
				sharedGroup.ID.String(): {
					Permissions: []policy.Action{policy.ActionRead},
				},
			},
		}).Do().Workspace

		ws2 := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        owner2.ID,
			OrganizationID: org2.ID,
			UserACL: database.WorkspaceACL{
				uuid.NewString(): {
					Permissions: []policy.Action{policy.ActionRead},
				},
			},
		}).Do().Workspace

		ctx := testutil.Context(t, testutil.WaitShort)

		err := db.DeleteWorkspaceACLsByOrganization(ctx, database.DeleteWorkspaceACLsByOrganizationParams{
			OrganizationID:         org1.ID,
			ExcludeServiceAccounts: false,
		})
		require.NoError(t, err)

		got1, err := db.GetWorkspaceByID(ctx, ws1.ID)
		require.NoError(t, err)
		require.Empty(t, got1.UserACL)
		require.Empty(t, got1.GroupACL)

		got2, err := db.GetWorkspaceByID(ctx, ws2.ID)
		require.NoError(t, err)
		require.NotEmpty(t, got2.UserACL)
	})

	t.Run("ExcludesServiceAccounts", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		regularUser := dbgen.User(t, db, database.User{})
		saUser := dbgen.User(t, db, database.User{IsServiceAccount: true})
		sharedUser := dbgen.User(t, db, database.User{})

		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         regularUser.ID,
		})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         saUser.ID,
		})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         sharedUser.ID,
		})

		regularWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        regularUser.ID,
			OrganizationID: org.ID,
			UserACL: database.WorkspaceACL{
				sharedUser.ID.String(): {
					Permissions: []policy.Action{policy.ActionRead},
				},
			},
		}).Do().Workspace

		saWS := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OwnerID:        saUser.ID,
			OrganizationID: org.ID,
			UserACL: database.WorkspaceACL{
				sharedUser.ID.String(): {
					Permissions: []policy.Action{policy.ActionRead},
				},
			},
		}).Do().Workspace

		ctx := testutil.Context(t, testutil.WaitShort)

		err := db.DeleteWorkspaceACLsByOrganization(ctx, database.DeleteWorkspaceACLsByOrganizationParams{
			OrganizationID:         org.ID,
			ExcludeServiceAccounts: true,
		})
		require.NoError(t, err)

		// Regular user workspace ACLs should be cleared.
		gotRegular, err := db.GetWorkspaceByID(ctx, regularWS.ID)
		require.NoError(t, err)
		require.Empty(t, gotRegular.UserACL)

		// Service account workspace ACLs should be preserved.
		gotSA, err := db.GetWorkspaceByID(ctx, saWS.ID)
		require.NoError(t, err)
		require.Equal(t, database.WorkspaceACL{
			sharedUser.ID.String(): {
				Permissions: []policy.Action{policy.ActionRead},
			},
		}, gotSA.UserACL)
	})
}

func TestAuthorizedAuditLogs(t *testing.T) {
	t.Parallel()

	var allLogs []database.AuditLog
	db, _ := dbtestutil.NewDB(t)
	authz := rbac.NewAuthorizer(prometheus.NewRegistry())
	db = dbauthz.New(db, authz, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())

	siteWideIDs := []uuid.UUID{uuid.New(), uuid.New()}
	for _, id := range siteWideIDs {
		allLogs = append(allLogs, dbgen.AuditLog(t, db, database.AuditLog{
			ID:             id,
			OrganizationID: uuid.Nil,
		}))
	}

	// This map is a simple way to insert a given number of organizations
	// and audit logs for each organization.
	// map[orgID][]AuditLogID
	orgAuditLogs := map[uuid.UUID][]uuid.UUID{
		uuid.New(): {uuid.New(), uuid.New()},
		uuid.New(): {uuid.New(), uuid.New()},
	}
	orgIDs := make([]uuid.UUID, 0, len(orgAuditLogs))
	for orgID := range orgAuditLogs {
		orgIDs = append(orgIDs, orgID)
	}
	for orgID, ids := range orgAuditLogs {
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		for _, id := range ids {
			allLogs = append(allLogs, dbgen.AuditLog(t, db, database.AuditLog{
				ID:             id,
				OrganizationID: orgID,
			}))
		}
	}

	// Now fetch all the logs
	auditorRole, err := rbac.RoleByName(rbac.RoleAuditor())
	require.NoError(t, err)

	memberRole, err := rbac.RoleByName(rbac.RoleMember())
	require.NoError(t, err)

	orgAuditorRoles := func(t *testing.T, orgID uuid.UUID) rbac.Role {
		t.Helper()

		role, err := rbac.RoleByName(rbac.ScopedRoleOrgAuditor(orgID))
		require.NoError(t, err)
		return role
	}

	t.Run("NoAccess", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A user who is a member of 0 organizations
		memberCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "member",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{memberRole},
			Scope:        rbac.ScopeAll,
		})

		// When: The user queries for audit logs
		count, err := db.CountAuditLogs(memberCtx, database.CountAuditLogsParams{})
		require.NoError(t, err)
		logs, err := db.GetAuditLogsOffset(memberCtx, database.GetAuditLogsOffsetParams{})
		require.NoError(t, err)

		// Then: No logs returned and count is 0
		require.Equal(t, int64(0), count, "count should be 0")
		require.Len(t, logs, 0, "no logs should be returned")
	})

	t.Run("SiteWideAuditor", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A site wide auditor
		siteAuditorCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "owner",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{auditorRole},
			Scope:        rbac.ScopeAll,
		})

		// When: the auditor queries for audit logs
		count, err := db.CountAuditLogs(siteAuditorCtx, database.CountAuditLogsParams{})
		require.NoError(t, err)
		logs, err := db.GetAuditLogsOffset(siteAuditorCtx, database.GetAuditLogsOffsetParams{})
		require.NoError(t, err)

		// Then: All logs are returned and count matches
		require.Equal(t, int64(len(allLogs)), count, "count should match total number of logs")
		require.ElementsMatch(t, auditOnlyIDs(allLogs), auditOnlyIDs(logs), "all logs should be returned")
	})

	t.Run("SingleOrgAuditor", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		orgID := orgIDs[0]
		// Given: An organization scoped auditor
		orgAuditCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "org-auditor",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{orgAuditorRoles(t, orgID)},
			Scope:        rbac.ScopeAll,
		})

		// When: The auditor queries for audit logs
		count, err := db.CountAuditLogs(orgAuditCtx, database.CountAuditLogsParams{})
		require.NoError(t, err)
		logs, err := db.GetAuditLogsOffset(orgAuditCtx, database.GetAuditLogsOffsetParams{})
		require.NoError(t, err)

		// Then: Only the logs for the organization are returned and count matches
		require.Equal(t, int64(len(orgAuditLogs[orgID])), count, "count should match organization logs")
		require.ElementsMatch(t, orgAuditLogs[orgID], auditOnlyIDs(logs), "only organization logs should be returned")
	})

	t.Run("TwoOrgAuditors", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		first := orgIDs[0]
		second := orgIDs[1]
		// Given: A user who is an auditor for two organizations
		multiOrgAuditCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "org-auditor",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{orgAuditorRoles(t, first), orgAuditorRoles(t, second)},
			Scope:        rbac.ScopeAll,
		})

		// When: The user queries for audit logs
		count, err := db.CountAuditLogs(multiOrgAuditCtx, database.CountAuditLogsParams{})
		require.NoError(t, err)
		logs, err := db.GetAuditLogsOffset(multiOrgAuditCtx, database.GetAuditLogsOffsetParams{})
		require.NoError(t, err)

		// Then: All logs for both organizations are returned and count matches
		expectedLogs := append([]uuid.UUID{}, orgAuditLogs[first]...)
		expectedLogs = append(expectedLogs, orgAuditLogs[second]...)
		require.Equal(t, int64(len(expectedLogs)), count, "count should match sum of both organizations")
		require.ElementsMatch(t, expectedLogs, auditOnlyIDs(logs), "logs from both organizations should be returned")
	})

	t.Run("ErroneousOrg", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A user who is an auditor for an organization that has 0 logs
		userCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "org-auditor",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{orgAuditorRoles(t, uuid.New())},
			Scope:        rbac.ScopeAll,
		})

		// When: The user queries for audit logs
		count, err := db.CountAuditLogs(userCtx, database.CountAuditLogsParams{})
		require.NoError(t, err)
		logs, err := db.GetAuditLogsOffset(userCtx, database.GetAuditLogsOffsetParams{})
		require.NoError(t, err)

		// Then: No logs are returned and count is 0
		require.Equal(t, int64(0), count, "count should be 0")
		require.Len(t, logs, 0, "no logs should be returned")
	})
}

func auditOnlyIDs[T database.AuditLog | database.GetAuditLogsOffsetRow](logs []T) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(logs))
	for _, log := range logs {
		switch log := any(log).(type) {
		case database.AuditLog:
			ids = append(ids, log.ID)
		case database.GetAuditLogsOffsetRow:
			ids = append(ids, log.AuditLog.ID)
		default:
			panic("unreachable")
		}
	}
	return ids
}

func TestGetAuthorizedConnectionLogsOffset(t *testing.T) {
	t.Parallel()

	var allLogs []database.ConnectionLog
	db, _ := dbtestutil.NewDB(t)
	authz := rbac.NewAuthorizer(prometheus.NewRegistry())
	authDB := dbauthz.New(db, authz, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())

	orgA := dbfake.Organization(t, db).Do()
	orgB := dbfake.Organization(t, db).Do()

	user := dbgen.User(t, db, database.User{})

	tpl := dbgen.Template(t, db, database.Template{
		OrganizationID: orgA.Org.ID,
		CreatedBy:      user.ID,
	})

	wsID := uuid.New()
	createTemplateVersion(t, db, tpl, tvArgs{
		WorkspaceTransition: database.WorkspaceTransitionStart,
		Status:              database.ProvisionerJobStatusSucceeded,
		CreateWorkspace:     true,
		WorkspaceID:         wsID,
	})

	// This map is a simple way to insert a given number of organizations
	// and audit logs for each organization.
	// map[orgID][]ConnectionLogID
	orgConnectionLogs := map[uuid.UUID][]uuid.UUID{
		orgA.Org.ID: {uuid.New(), uuid.New()},
		orgB.Org.ID: {uuid.New(), uuid.New()},
	}
	orgIDs := make([]uuid.UUID, 0, len(orgConnectionLogs))
	for orgID := range orgConnectionLogs {
		orgIDs = append(orgIDs, orgID)
	}
	for orgID, ids := range orgConnectionLogs {
		for _, id := range ids {
			allLogs = append(allLogs, dbgen.ConnectionLog(t, authDB, database.UpsertConnectionLogParams{
				WorkspaceID:      wsID,
				WorkspaceOwnerID: user.ID,
				ID:               id,
				OrganizationID:   orgID,
			}))
		}
	}

	// Now fetch all the logs
	auditorRole, err := rbac.RoleByName(rbac.RoleAuditor())
	require.NoError(t, err)

	memberRole, err := rbac.RoleByName(rbac.RoleMember())
	require.NoError(t, err)

	orgAuditorRoles := func(t *testing.T, orgID uuid.UUID) rbac.Role {
		t.Helper()

		role, err := rbac.RoleByName(rbac.ScopedRoleOrgAuditor(orgID))
		require.NoError(t, err)
		return role
	}

	t.Run("NoAccess", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A user who is a member of 0 organizations
		memberCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "member",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{memberRole},
			Scope:        rbac.ScopeAll,
		})

		// When: The user queries for connection logs
		logs, err := authDB.GetConnectionLogsOffset(memberCtx, database.GetConnectionLogsOffsetParams{})
		require.NoError(t, err)
		// Then: No logs returned
		require.Len(t, logs, 0, "no logs should be returned")
		// And: The count matches the number of logs returned
		count, err := authDB.CountConnectionLogs(memberCtx, database.CountConnectionLogsParams{})
		require.NoError(t, err)
		require.EqualValues(t, len(logs), count)
	})

	t.Run("SiteWideAuditor", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A site wide auditor
		siteAuditorCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "owner",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{auditorRole},
			Scope:        rbac.ScopeAll,
		})

		// When: the auditor queries for connection logs
		logs, err := authDB.GetConnectionLogsOffset(siteAuditorCtx, database.GetConnectionLogsOffsetParams{})
		require.NoError(t, err)
		// Then: All logs are returned
		require.ElementsMatch(t, connectionOnlyIDs(allLogs), connectionOnlyIDs(logs))
		// And: The count matches the number of logs returned
		count, err := authDB.CountConnectionLogs(siteAuditorCtx, database.CountConnectionLogsParams{})
		require.NoError(t, err)
		require.EqualValues(t, len(logs), count)
	})

	t.Run("SingleOrgAuditor", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		orgID := orgIDs[0]
		// Given: An organization scoped auditor
		orgAuditCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "org-auditor",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{orgAuditorRoles(t, orgID)},
			Scope:        rbac.ScopeAll,
		})

		// When: The auditor queries for connection logs
		logs, err := authDB.GetConnectionLogsOffset(orgAuditCtx, database.GetConnectionLogsOffsetParams{})
		require.NoError(t, err)
		// Then: Only the logs for the organization are returned
		require.ElementsMatch(t, orgConnectionLogs[orgID], connectionOnlyIDs(logs))
		// And: The count matches the number of logs returned
		count, err := authDB.CountConnectionLogs(orgAuditCtx, database.CountConnectionLogsParams{})
		require.NoError(t, err)
		require.EqualValues(t, len(logs), count)
	})

	t.Run("TwoOrgAuditors", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		first := orgIDs[0]
		second := orgIDs[1]
		// Given: A user who is an auditor for two organizations
		multiOrgAuditCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "org-auditor",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{orgAuditorRoles(t, first), orgAuditorRoles(t, second)},
			Scope:        rbac.ScopeAll,
		})

		// When: The user queries for connection logs
		logs, err := authDB.GetConnectionLogsOffset(multiOrgAuditCtx, database.GetConnectionLogsOffsetParams{})
		require.NoError(t, err)
		// Then: All logs for both organizations are returned
		require.ElementsMatch(t, append(orgConnectionLogs[first], orgConnectionLogs[second]...), connectionOnlyIDs(logs))
		// And: The count matches the number of logs returned
		count, err := authDB.CountConnectionLogs(multiOrgAuditCtx, database.CountConnectionLogsParams{})
		require.NoError(t, err)
		require.EqualValues(t, len(logs), count)
	})

	t.Run("ErroneousOrg", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A user who is an auditor for an organization that has 0 logs
		userCtx := dbauthz.As(ctx, rbac.Subject{
			FriendlyName: "org-auditor",
			ID:           uuid.NewString(),
			Roles:        rbac.Roles{orgAuditorRoles(t, uuid.New())},
			Scope:        rbac.ScopeAll,
		})

		// When: The user queries for audit logs
		logs, err := authDB.GetConnectionLogsOffset(userCtx, database.GetConnectionLogsOffsetParams{})
		require.NoError(t, err)
		// Then: No logs are returned
		require.Len(t, logs, 0, "no logs should be returned")
		// And: The count matches the number of logs returned
		count, err := authDB.CountConnectionLogs(userCtx, database.CountConnectionLogsParams{})
		require.NoError(t, err)
		require.EqualValues(t, len(logs), count)
	})
}

func TestCountConnectionLogs(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	db, _ := dbtestutil.NewDB(t)

	orgA := dbfake.Organization(t, db).Do()
	userA := dbgen.User(t, db, database.User{})
	tplA := dbgen.Template(t, db, database.Template{OrganizationID: orgA.Org.ID, CreatedBy: userA.ID})
	wsA := dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: userA.ID, OrganizationID: orgA.Org.ID, TemplateID: tplA.ID})

	orgB := dbfake.Organization(t, db).Do()
	userB := dbgen.User(t, db, database.User{})
	tplB := dbgen.Template(t, db, database.Template{OrganizationID: orgB.Org.ID, CreatedBy: userB.ID})
	wsB := dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: userB.ID, OrganizationID: orgB.Org.ID, TemplateID: tplB.ID})

	// Create logs for two different orgs.
	for i := 0; i < 20; i++ {
		dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
			OrganizationID:   wsA.OrganizationID,
			WorkspaceOwnerID: wsA.OwnerID,
			WorkspaceID:      wsA.ID,
			ConnectionMethod: database.ConnectionLogMethodSSH,
		})
	}
	for i := 0; i < 10; i++ {
		dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
			OrganizationID:   wsB.OrganizationID,
			WorkspaceOwnerID: wsB.OwnerID,
			WorkspaceID:      wsB.ID,
			ConnectionMethod: database.ConnectionLogMethodSSH,
		})
	}

	// Count with a filter for orgA.
	countParams := database.CountConnectionLogsParams{
		OrganizationID: orgA.Org.ID,
	}
	totalCount, err := db.CountConnectionLogs(ctx, countParams)
	require.NoError(t, err)
	require.Equal(t, int64(20), totalCount)

	// Get a paginated result for the same filter.
	getParams := database.GetConnectionLogsOffsetParams{
		OrganizationID: orgA.Org.ID,
		LimitOpt:       5,
		OffsetOpt:      10,
	}
	logs, err := db.GetConnectionLogsOffset(ctx, getParams)
	require.NoError(t, err)
	require.Len(t, logs, 5)

	// The count with the filter should remain the same, independent of pagination.
	countAfterGet, err := db.CountConnectionLogs(ctx, countParams)
	require.NoError(t, err)
	require.Equal(t, int64(20), countAfterGet)
}

func TestConnectionLogsOffsetFilters(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)

	orgA := dbfake.Organization(t, db).Do()
	orgB := dbfake.Organization(t, db).Do()

	user1 := dbgen.User(t, db, database.User{
		Username: "user1",
		Email:    "user1@test.com",
	})
	user2 := dbgen.User(t, db, database.User{
		Username: "user2",
		Email:    "user2@test.com",
	})
	user3 := dbgen.User(t, db, database.User{
		Username: "user3",
		Email:    "user3@test.com",
	})

	ws1Tpl := dbgen.Template(t, db, database.Template{OrganizationID: orgA.Org.ID, CreatedBy: user1.ID})
	ws1 := dbgen.Workspace(t, db, database.WorkspaceTable{
		OwnerID:        user1.ID,
		OrganizationID: orgA.Org.ID,
		TemplateID:     ws1Tpl.ID,
	})
	ws2Tpl := dbgen.Template(t, db, database.Template{OrganizationID: orgB.Org.ID, CreatedBy: user2.ID})
	ws2 := dbgen.Workspace(t, db, database.WorkspaceTable{
		OwnerID:        user2.ID,
		OrganizationID: orgB.Org.ID,
		TemplateID:     ws2Tpl.ID,
	})

	now := dbtime.Now()
	const (
		sessionA = "0123456789abcdef0123456789abcdef"
		sessionB = "fedcba9876543210fedcba9876543210"
	)
	log1ConnID := uuid.New()
	log1 := dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
		Time:             now.Add(-4 * time.Hour),
		OrganizationID:   ws1.OrganizationID,
		WorkspaceOwnerID: ws1.OwnerID,
		WorkspaceID:      ws1.ID,
		WorkspaceName:    ws1.Name,
		ConnectionMethod: database.ConnectionLogMethodWorkspaceApp,
		ConnectionStatus: database.ConnectionStatusConnected,
		UserID:           uuid.NullUUID{UUID: user1.ID, Valid: true},
		UserAgent:        sql.NullString{String: "Mozilla/5.0", Valid: true},
		AppNameOrPort:    sql.NullString{String: "code-server", Valid: true},
		ConnectionID:     uuid.NullUUID{UUID: log1ConnID, Valid: true},
	})

	log2ConnID := uuid.New()
	log2 := dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
		Time:             now.Add(-3 * time.Hour),
		OrganizationID:   ws1.OrganizationID,
		WorkspaceOwnerID: ws1.OwnerID,
		WorkspaceID:      ws1.ID,
		WorkspaceName:    ws1.Name,
		ConnectionMethod: database.ConnectionLogMethodSSH,
		AppNameOrPort:    sql.NullString{String: "vscode", Valid: true},
		ConnectionStatus: database.ConnectionStatusConnected,
		ConnectionID:     uuid.NullUUID{UUID: log2ConnID, Valid: true},
		ClientSessionID:  sql.NullString{String: sessionA, Valid: true},
	})

	// Mark log2 as disconnected
	log2 = dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
		Time:             now.Add(-2 * time.Hour),
		ConnectionID:     log2.ConnectionID,
		WorkspaceID:      ws1.ID,
		WorkspaceOwnerID: ws1.OwnerID,
		AgentName:        log2.AgentName,
		ConnectionStatus: database.ConnectionStatusDisconnected,

		OrganizationID: log2.OrganizationID,
	})

	log3ConnID := uuid.New()
	log3 := dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
		Time:             now.Add(-2 * time.Hour),
		OrganizationID:   ws2.OrganizationID,
		WorkspaceOwnerID: ws2.OwnerID,
		WorkspaceID:      ws2.ID,
		WorkspaceName:    ws2.Name,
		ConnectionMethod: database.ConnectionLogMethodSSH,
		ConnectionStatus: database.ConnectionStatusConnected,
		UserID:           uuid.NullUUID{UUID: user2.ID, Valid: true},
		ConnectionID:     uuid.NullUUID{UUID: log3ConnID, Valid: true},
		ClientSessionID:  sql.NullString{String: sessionB, Valid: true},
	})

	// Mark log3 as disconnected
	log3 = dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
		Time:             now.Add(-1 * time.Hour),
		ConnectionID:     log3.ConnectionID,
		WorkspaceOwnerID: log3.WorkspaceOwnerID,
		WorkspaceID:      ws2.ID,
		AgentName:        log3.AgentName,
		ConnectionStatus: database.ConnectionStatusDisconnected,

		OrganizationID: log3.OrganizationID,
	})

	log4 := dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
		Time:             now.Add(-1 * time.Hour),
		OrganizationID:   ws2.OrganizationID,
		WorkspaceOwnerID: ws2.OwnerID,
		WorkspaceID:      ws2.ID,
		WorkspaceName:    ws2.Name,
		ConnectionMethod: database.ConnectionLogMethodSSH,
		AppNameOrPort:    sql.NullString{String: "vscode", Valid: true},
		ConnectionStatus: database.ConnectionStatusConnected,
		UserID:           uuid.NullUUID{UUID: user3.ID, Valid: true},
		ClientSessionID:  sql.NullString{String: sessionA, Valid: true},
	})

	// Tunnel events are point-in-time (no disconnect event is ever
	// reported), so despite having a NULL disconnect_time they must be
	// excluded from both status filters.
	log5 := dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
		Time:             now.Add(-30 * time.Minute),
		OrganizationID:   ws1.OrganizationID,
		WorkspaceOwnerID: ws1.OwnerID,
		WorkspaceID:      ws1.ID,
		WorkspaceName:    ws1.Name,
		ConnectionMethod: database.ConnectionLogMethodTunnel,
		ConnectionStatus: database.ConnectionStatusConnected,
		UserID:           uuid.NullUUID{UUID: user1.ID, Valid: true},
	})

	agentLog := func(ago time.Duration, method database.ConnectionLogMethod, appName string) database.ConnectionLog {
		return dbgen.ConnectionLog(t, db, database.UpsertConnectionLogParams{
			Time:             now.Add(-ago),
			OrganizationID:   ws1.OrganizationID,
			WorkspaceOwnerID: ws1.OwnerID,
			WorkspaceID:      ws1.ID,
			WorkspaceName:    ws1.Name,
			ConnectionMethod: method,
			AppNameOrPort:    sql.NullString{String: appName, Valid: appName != ""},
			ConnectionStatus: database.ConnectionStatusConnected,
			ConnectionID:     uuid.NullUUID{UUID: uuid.New(), Valid: true},
		})
	}
	log6 := agentLog(15*time.Minute, database.ConnectionLogMethodSSH, "cursor")
	log7 := agentLog(10*time.Minute, database.ConnectionLogMethodSSH, "an_unregistered_ide")
	log8 := agentLog(5*time.Minute, database.ConnectionLogMethodReconnectingPTY, "")
	log9 := agentLog(4*time.Minute, database.ConnectionLogMethodSSH, "goland")
	// An app name reported over the web terminal.
	log10 := agentLog(3*time.Minute, database.ConnectionLogMethodReconnectingPTY, "cursor")

	testCases := []struct {
		name           string
		params         database.GetConnectionLogsOffsetParams
		expectedLogIDs []uuid.UUID
	}{
		{
			name:   "NoFilter",
			params: database.GetConnectionLogsOffsetParams{},
			expectedLogIDs: []uuid.UUID{
				log1.ID, log2.ID, log3.ID, log4.ID, log5.ID, log6.ID, log7.ID, log8.ID, log9.ID, log10.ID,
			},
		},
		{
			name: "OrganizationID",
			params: database.GetConnectionLogsOffsetParams{
				OrganizationID: orgB.Org.ID,
			},
			expectedLogIDs: []uuid.UUID{log3.ID, log4.ID},
		},
		{
			name: "WorkspaceOwner",
			params: database.GetConnectionLogsOffsetParams{
				WorkspaceOwner: user1.Username,
			},
			expectedLogIDs: []uuid.UUID{log1.ID, log2.ID, log5.ID, log6.ID, log7.ID, log8.ID, log9.ID, log10.ID},
		},
		{
			name: "WorkspaceOwnerID",
			params: database.GetConnectionLogsOffsetParams{
				WorkspaceOwnerID: user1.ID,
			},
			expectedLogIDs: []uuid.UUID{log1.ID, log2.ID, log5.ID, log6.ID, log7.ID, log8.ID, log9.ID, log10.ID},
		},
		{
			name: "WorkspaceOwnerEmail",
			params: database.GetConnectionLogsOffsetParams{
				WorkspaceOwnerEmail: user2.Email,
			},
			expectedLogIDs: []uuid.UUID{log3.ID, log4.ID},
		},
		{
			name: "MethodSSH",
			params: database.GetConnectionLogsOffsetParams{
				ConnectionMethod: string(database.ConnectionLogMethodSSH),
			},
			expectedLogIDs: []uuid.UUID{log2.ID, log3.ID, log4.ID, log6.ID, log7.ID, log9.ID},
		},
		{
			name: "MethodReconnectingPTY",
			params: database.GetConnectionLogsOffsetParams{
				ConnectionMethod: string(database.ConnectionLogMethodReconnectingPTY),
			},
			expectedLogIDs: []uuid.UUID{log8.ID, log10.ID},
		},
		{
			name: "MethodWorkspaceApp",
			params: database.GetConnectionLogsOffsetParams{
				ConnectionMethod: string(database.ConnectionLogMethodWorkspaceApp),
			},
			expectedLogIDs: []uuid.UUID{log1.ID},
		},
		{
			name: "MethodTunnel",
			params: database.GetConnectionLogsOffsetParams{
				ConnectionMethod: string(database.ConnectionLogMethodTunnel),
			},
			expectedLogIDs: []uuid.UUID{log5.ID},
		},
		{
			// Matches the app name over any agent method.
			name: "AppNames",
			params: database.GetConnectionLogsOffsetParams{
				AppNames: []string{"vscode", "cursor"},
			},
			expectedLogIDs: []uuid.UUID{log2.ID, log4.ID, log6.ID, log10.ID},
		},
		{
			// A workspace app slug is a destination, not the connecting app.
			name: "AppNamesDoNotMatchDestination",
			params: database.GetConnectionLogsOffsetParams{
				AppNames: []string{"code-server"},
			},
			expectedLogIDs: []uuid.UUID{},
		},
		{
			// An empty list, unlike nil, filters out every row.
			name: "EmptyAppNames",
			params: database.GetConnectionLogsOffsetParams{
				AppNames: []string{},
			},
			expectedLogIDs: []uuid.UUID{},
		},
		{
			name: "MethodAndAppNames",
			params: database.GetConnectionLogsOffsetParams{
				ConnectionMethod: string(database.ConnectionLogMethodSSH),
				AppNames:         []string{"cursor"},
			},
			expectedLogIDs: []uuid.UUID{log6.ID},
		},
		{
			// An absent or unregistered app name is never excluded.
			name: "MethodAndExcludedAppNames",
			params: database.GetConnectionLogsOffsetParams{
				ConnectionMethod: string(database.ConnectionLogMethodSSH),
				ExcludedAppNames: []string{"vscode", "cursor", "goland"},
			},
			expectedLogIDs: []uuid.UUID{log3.ID, log7.ID},
		},
		{
			name: "UserID",
			params: database.GetConnectionLogsOffsetParams{
				UserID: user1.ID,
			},
			expectedLogIDs: []uuid.UUID{log1.ID, log5.ID},
		},
		{
			name: "Username",
			params: database.GetConnectionLogsOffsetParams{
				Username: user1.Username,
			},
			expectedLogIDs: []uuid.UUID{log1.ID, log5.ID},
		},
		{
			name: "UserEmail",
			params: database.GetConnectionLogsOffsetParams{
				UserEmail: user3.Email,
			},
			expectedLogIDs: []uuid.UUID{log4.ID},
		},
		{
			name: "ConnectedAfter",
			params: database.GetConnectionLogsOffsetParams{
				ConnectedAfter: now.Add(-90 * time.Minute), // 1.5 hours ago
			},
			expectedLogIDs: []uuid.UUID{log4.ID, log5.ID, log6.ID, log7.ID, log8.ID, log9.ID, log10.ID},
		},
		{
			name: "ConnectedBefore",
			params: database.GetConnectionLogsOffsetParams{
				ConnectedBefore: now.Add(-150 * time.Minute),
			},
			expectedLogIDs: []uuid.UUID{log1.ID, log2.ID},
		},
		{
			name: "WorkspaceID",
			params: database.GetConnectionLogsOffsetParams{
				WorkspaceID: ws2.ID,
			},
			expectedLogIDs: []uuid.UUID{log3.ID, log4.ID},
		},
		{
			name: "ConnectionID",
			params: database.GetConnectionLogsOffsetParams{
				ConnectionID: log1.ConnectionID.UUID,
			},
			expectedLogIDs: []uuid.UUID{log1.ID},
		},
		{
			name: "ClientSessionID",
			params: database.GetConnectionLogsOffsetParams{
				ClientSessionID: sessionA,
			},
			expectedLogIDs: []uuid.UUID{log2.ID, log4.ID},
		},
		{
			name: "StatusOngoing",
			params: database.GetConnectionLogsOffsetParams{
				Status: string(codersdk.ConnectionLogStatusOngoing),
			},
			// Web and tunnel events have no lifecycle, so they are excluded.
			expectedLogIDs: []uuid.UUID{log4.ID, log6.ID, log7.ID, log8.ID, log9.ID, log10.ID},
		},
		{
			name: "StatusCompleted",
			params: database.GetConnectionLogsOffsetParams{
				Status: string(codersdk.ConnectionLogStatusCompleted),
			},
			expectedLogIDs: []uuid.UUID{log2.ID, log3.ID},
		},
		{
			name: "OrganizationAndAppNamesAndStatus",
			params: database.GetConnectionLogsOffsetParams{
				OrganizationID: orgA.Org.ID,
				AppNames:       []string{"vscode", "cursor"},
				Status:         string(codersdk.ConnectionLogStatusCompleted),
			},
			expectedLogIDs: []uuid.UUID{log2.ID},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			logs, err := db.GetConnectionLogsOffset(ctx, tc.params)
			require.NoError(t, err)
			count, err := db.CountConnectionLogs(ctx, database.CountConnectionLogsParams{
				OrganizationID:      tc.params.OrganizationID,
				WorkspaceOwner:      tc.params.WorkspaceOwner,
				ConnectionMethod:    tc.params.ConnectionMethod,
				AppNames:            tc.params.AppNames,
				ExcludedAppNames:    tc.params.ExcludedAppNames,
				UserID:              tc.params.UserID,
				Username:            tc.params.Username,
				UserEmail:           tc.params.UserEmail,
				ConnectedAfter:      tc.params.ConnectedAfter,
				ConnectedBefore:     tc.params.ConnectedBefore,
				WorkspaceID:         tc.params.WorkspaceID,
				ConnectionID:        tc.params.ConnectionID,
				ClientSessionID:     tc.params.ClientSessionID,
				Status:              tc.params.Status,
				WorkspaceOwnerID:    tc.params.WorkspaceOwnerID,
				WorkspaceOwnerEmail: tc.params.WorkspaceOwnerEmail,
			})
			require.NoError(t, err)
			require.ElementsMatch(t, tc.expectedLogIDs, connectionOnlyIDs(logs))
			require.Equal(t, len(tc.expectedLogIDs), int(count), "CountConnectionLogs should match the number of returned logs (no offset or limit)")
		})
	}
}

func connectionOnlyIDs[T database.ConnectionLog | database.GetConnectionLogsOffsetRow](logs []T) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(logs))
	for _, log := range logs {
		switch log := any(log).(type) {
		case database.ConnectionLog:
			ids = append(ids, log.ID)
		case database.GetConnectionLogsOffsetRow:
			ids = append(ids, log.ConnectionLog.ID)
		default:
			panic("unreachable")
		}
	}
	return ids
}

func TestBatchUpsertConnectionLogs(t *testing.T) {
	t.Parallel()

	createWorkspace := func(t *testing.T, db database.Store) database.WorkspaceTable {
		t.Helper()
		u := dbgen.User(t, db, database.User{})
		o := dbgen.Organization(t, db, database.Organization{})
		tpl := dbgen.Template(t, db, database.Template{
			OrganizationID: o.ID,
			CreatedBy:      u.ID,
		})
		return dbgen.Workspace(t, db, database.WorkspaceTable{
			ID:               uuid.New(),
			OwnerID:          u.ID,
			OrganizationID:   o.ID,
			AutomaticUpdates: database.AutomaticUpdatesNever,
			TemplateID:       tpl.ID,
		})
	}

	// zeroTime is the sentinel value that the SQL treats as "no
	// connect/disconnect time provided".
	zeroTime := time.Time{}

	defaultIP := pqtype.Inet{
		IPNet: net.IPNet{
			IP:   net.IPv4(127, 0, 0, 1),
			Mask: net.IPv4Mask(255, 255, 255, 255),
		},
		Valid: true,
	}

	t.Run("SingleConnect", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)
		connID := uuid.New()
		connectTime := dbtime.Now()

		err := db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
			ID:               []uuid.UUID{uuid.New()},
			ConnectTime:      []time.Time{connectTime},
			OrganizationID:   []uuid.UUID{ws.OrganizationID},
			WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
			WorkspaceID:      []uuid.UUID{ws.ID},
			WorkspaceName:    []string{ws.Name},
			AgentName:        []string{"agent"},
			ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodSSH},
			Code:             []int32{0},
			CodeValid:        []bool{false},
			Ip:               []pqtype.Inet{defaultIP},
			UserAgent:        []string{""},
			UserID:           []uuid.UUID{uuid.Nil},
			AppNameOrPort:    []string{""},
			ConnectionID:     []uuid.UUID{connID},
			DisconnectReason: []string{""},
			DisconnectTime:   []time.Time{zeroTime},
			ClientSessionID:  []string{""},
			RxBytes:          []int64{0},
			RxBytesValid:     []bool{false},
			TxBytes:          []int64{0},
			TxBytesValid:     []bool{false},
		})
		require.NoError(t, err)

		rows, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.True(t, connectTime.Equal(rows[0].ConnectionLog.ConnectTime))
		require.False(t, rows[0].ConnectionLog.DisconnectTime.Valid,
			"disconnect_time should be NULL for a connect-only event")
	})

	t.Run("ConnectThenDisconnect", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)
		connID := uuid.New()
		connectTime := dbtime.Now()

		// Insert connect.
		err := db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
			ID:               []uuid.UUID{uuid.New()},
			ConnectTime:      []time.Time{connectTime},
			OrganizationID:   []uuid.UUID{ws.OrganizationID},
			WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
			WorkspaceID:      []uuid.UUID{ws.ID},
			WorkspaceName:    []string{ws.Name},
			AgentName:        []string{"agent"},
			ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodSSH},
			Code:             []int32{0},
			CodeValid:        []bool{false},
			Ip:               []pqtype.Inet{defaultIP},
			UserAgent:        []string{""},
			UserID:           []uuid.UUID{uuid.Nil},
			AppNameOrPort:    []string{""},
			ConnectionID:     []uuid.UUID{connID},
			DisconnectReason: []string{""},
			DisconnectTime:   []time.Time{zeroTime},
			ClientSessionID:  []string{""},
			RxBytes:          []int64{0},
			RxBytesValid:     []bool{false},
			TxBytes:          []int64{0},
			TxBytesValid:     []bool{false},
		})
		require.NoError(t, err)

		// Insert disconnect for same connection.
		disconnectTime := connectTime.Add(time.Second)
		err = db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
			ID:               []uuid.UUID{uuid.New()},
			ConnectTime:      []time.Time{zeroTime},
			OrganizationID:   []uuid.UUID{ws.OrganizationID},
			WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
			WorkspaceID:      []uuid.UUID{ws.ID},
			WorkspaceName:    []string{ws.Name},
			AgentName:        []string{"agent"},
			ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodSSH},
			Code:             []int32{1},
			CodeValid:        []bool{true},
			Ip:               []pqtype.Inet{defaultIP},
			UserAgent:        []string{""},
			UserID:           []uuid.UUID{uuid.Nil},
			AppNameOrPort:    []string{""},
			ConnectionID:     []uuid.UUID{connID},
			DisconnectReason: []string{"test disconnect"},
			DisconnectTime:   []time.Time{disconnectTime},
			ClientSessionID:  []string{""},
			RxBytes:          []int64{10},
			RxBytesValid:     []bool{true},
			TxBytes:          []int64{20},
			TxBytesValid:     []bool{true},
		})
		require.NoError(t, err)

		rows, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		row := rows[0].ConnectionLog
		require.True(t, connectTime.Equal(row.ConnectTime))
		require.True(t, row.DisconnectTime.Valid)
		require.True(t, disconnectTime.Equal(row.DisconnectTime.Time))
		require.Equal(t, "test disconnect", row.DisconnectReason.String)
		require.Equal(t, int32(1), row.Code.Int32)
		require.Equal(t, int64(10), row.RxBytes.Int64)
		require.Equal(t, int64(20), row.TxBytes.Int64)
	})

	t.Run("DuplicateConnectIsNoOp", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)
		connID := uuid.New()
		connectTime := dbtime.Now()

		mkParams := func(ct time.Time, ip pqtype.Inet) database.BatchUpsertConnectionLogsParams {
			return database.BatchUpsertConnectionLogsParams{
				ID:               []uuid.UUID{uuid.New()},
				ConnectTime:      []time.Time{ct},
				OrganizationID:   []uuid.UUID{ws.OrganizationID},
				WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
				WorkspaceID:      []uuid.UUID{ws.ID},
				WorkspaceName:    []string{ws.Name},
				AgentName:        []string{"agent"},
				ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodSSH},
				Code:             []int32{0},
				CodeValid:        []bool{false},
				Ip:               []pqtype.Inet{ip},
				UserAgent:        []string{""},
				UserID:           []uuid.UUID{uuid.Nil},
				AppNameOrPort:    []string{""},
				ConnectionID:     []uuid.UUID{connID},
				DisconnectReason: []string{""},
				DisconnectTime:   []time.Time{zeroTime},
				ClientSessionID:  []string{""},
				RxBytes:          []int64{0},
				RxBytesValid:     []bool{false},
				TxBytes:          []int64{0},
				TxBytesValid:     []bool{false},
			}
		}

		err := db.BatchUpsertConnectionLogs(ctx, mkParams(connectTime, defaultIP))
		require.NoError(t, err)

		rows1, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows1, 1)

		// Second connect with later time and different IP.
		otherIP := pqtype.Inet{
			IPNet: net.IPNet{
				IP:   net.IPv4(10, 0, 0, 1),
				Mask: net.IPv4Mask(255, 255, 255, 255),
			},
			Valid: true,
		}
		err = db.BatchUpsertConnectionLogs(ctx, mkParams(connectTime.Add(time.Second), otherIP))
		require.NoError(t, err)

		rows2, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows2, 1)

		// The LEAST logic should pick the earlier connect_time; IP and
		// other fields are not updated on conflict.
		require.True(t, connectTime.Equal(rows2[0].ConnectionLog.ConnectTime),
			"connect_time should remain the original (earlier) value")
	})

	t.Run("OrderIndependentConnectTime", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)
		connID := uuid.New()
		disconnectTime := dbtime.Now()
		connectTime := disconnectTime.Add(-5 * time.Second)

		// Disconnect arrives first.
		err := db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
			ID:               []uuid.UUID{uuid.New()},
			ConnectTime:      []time.Time{disconnectTime},
			OrganizationID:   []uuid.UUID{ws.OrganizationID},
			WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
			WorkspaceID:      []uuid.UUID{ws.ID},
			WorkspaceName:    []string{ws.Name},
			AgentName:        []string{"agent"},
			ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodSSH},
			Code:             []int32{0},
			CodeValid:        []bool{true},
			Ip:               []pqtype.Inet{defaultIP},
			UserAgent:        []string{""},
			UserID:           []uuid.UUID{uuid.Nil},
			AppNameOrPort:    []string{""},
			ConnectionID:     []uuid.UUID{connID},
			DisconnectReason: []string{"bye"},
			DisconnectTime:   []time.Time{disconnectTime},
			ClientSessionID:  []string{""},
			RxBytes:          []int64{10},
			RxBytesValid:     []bool{true},
			TxBytes:          []int64{20},
			TxBytesValid:     []bool{true},
		})
		require.NoError(t, err)

		// Connect arrives second with the real (earlier) connect_time.
		err = db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
			ID:               []uuid.UUID{uuid.New()},
			ConnectTime:      []time.Time{connectTime},
			OrganizationID:   []uuid.UUID{ws.OrganizationID},
			WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
			WorkspaceID:      []uuid.UUID{ws.ID},
			WorkspaceName:    []string{ws.Name},
			AgentName:        []string{"agent"},
			ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodSSH},
			Code:             []int32{0},
			CodeValid:        []bool{false},
			Ip:               []pqtype.Inet{defaultIP},
			UserAgent:        []string{""},
			UserID:           []uuid.UUID{uuid.Nil},
			AppNameOrPort:    []string{""},
			ConnectionID:     []uuid.UUID{connID},
			DisconnectReason: []string{""},
			DisconnectTime:   []time.Time{zeroTime},
			ClientSessionID:  []string{""},
			RxBytes:          []int64{0},
			RxBytesValid:     []bool{false},
			TxBytes:          []int64{0},
			TxBytesValid:     []bool{false},
		})
		require.NoError(t, err)

		rows, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.True(t, connectTime.Equal(rows[0].ConnectionLog.ConnectTime),
			"LEAST should pick the earlier connect_time")
	})

	t.Run("DisconnectFieldsAreWriteOnce", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)
		connID := uuid.New()
		disconnectTime := dbtime.Now()

		mkDisconnect := func(reason string, code int32, rxBytes, txBytes int64) database.BatchUpsertConnectionLogsParams {
			return database.BatchUpsertConnectionLogsParams{
				ID:               []uuid.UUID{uuid.New()},
				ConnectTime:      []time.Time{disconnectTime},
				OrganizationID:   []uuid.UUID{ws.OrganizationID},
				WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
				WorkspaceID:      []uuid.UUID{ws.ID},
				WorkspaceName:    []string{ws.Name},
				AgentName:        []string{"agent"},
				ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodSSH},
				Code:             []int32{code},
				CodeValid:        []bool{true},
				Ip:               []pqtype.Inet{defaultIP},
				UserAgent:        []string{""},
				UserID:           []uuid.UUID{uuid.Nil},
				AppNameOrPort:    []string{""},
				ConnectionID:     []uuid.UUID{connID},
				DisconnectReason: []string{reason},
				DisconnectTime:   []time.Time{disconnectTime},
				ClientSessionID:  []string{""},
				RxBytes:          []int64{rxBytes},
				RxBytesValid:     []bool{true},
				TxBytes:          []int64{txBytes},
				TxBytesValid:     []bool{true},
			}
		}

		err := db.BatchUpsertConnectionLogs(ctx, mkDisconnect("first reason", 1, 33, 44))
		require.NoError(t, err)

		// Second disconnect with different reason, code, and bytes.
		err = db.BatchUpsertConnectionLogs(ctx, mkDisconnect("second reason", 2, 55, 66))
		require.NoError(t, err)

		rows, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		row := rows[0].ConnectionLog
		require.Equal(t, "first reason", row.DisconnectReason.String,
			"disconnect_reason should not be overwritten")
		require.Equal(t, int32(1), row.Code.Int32,
			"code should not be overwritten")
		require.Equal(t, int64(33), row.RxBytes.Int64,
			"rx bytes should not be overwritten")
		require.Equal(t, int64(44), row.TxBytes.Int64,
			"tx bytes should not be overwritten")
	})

	// A later report for the same connection, such as its disconnect, cannot
	// change how the connection was established or who opened it.
	t.Run("ConnectionOriginIsWriteOnce", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ws := createWorkspace(t, db)
		connID := uuid.New()
		report := func(seed database.UpsertConnectionLogParams) database.ConnectionLog {
			seed.OrganizationID = ws.OrganizationID
			seed.WorkspaceOwnerID = ws.OwnerID
			seed.WorkspaceID = ws.ID
			seed.WorkspaceName = ws.Name
			seed.AgentName = "agent"
			seed.ConnectionID = uuid.NullUUID{UUID: connID, Valid: true}
			return dbgen.ConnectionLog(t, db, seed)
		}

		report(database.UpsertConnectionLogParams{
			ConnectionMethod: database.ConnectionLogMethodSSH,
			AppNameOrPort:    sql.NullString{String: "cursor", Valid: true},
			ClientSessionID:  sql.NullString{String: "0123456789abcdef0123456789abcdef", Valid: true},
		})
		disconnectTime := dbtime.Now().Add(time.Second)
		report(database.UpsertConnectionLogParams{
			Time:             disconnectTime,
			ConnectionMethod: database.ConnectionLogMethodReconnectingPTY,
			AppNameOrPort:    sql.NullString{String: "vscode", Valid: true},
			ClientSessionID:  sql.NullString{String: "fedcba9876543210fedcba9876543210", Valid: true},
			ConnectionStatus: database.ConnectionStatusDisconnected,
			DisconnectReason: sql.NullString{String: "bye", Valid: true},
		})
		// An overlapping report with no app name does not clear it either.
		row := report(database.UpsertConnectionLogParams{})

		require.Equal(t, database.ConnectionLogMethodSSH, row.ConnectionMethod)
		require.Equal(t, sql.NullString{String: "cursor", Valid: true}, row.AppNameOrPort)
		require.Equal(t, sql.NullString{String: "0123456789abcdef0123456789abcdef", Valid: true}, row.ClientSessionID)
		require.True(t, disconnectTime.Equal(row.DisconnectTime.Time))
		require.Equal(t, "bye", row.DisconnectReason.String)
	})
	t.Run("NullConnectionIDEvents", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)
		now := dbtime.Now()

		// Insert two web events with NULL connection_id (uuid.Nil →
		// NULL via NULLIF) for the same workspace/agent.
		for i := range 2 {
			err := db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
				ID:               []uuid.UUID{uuid.New()},
				ConnectTime:      []time.Time{now.Add(time.Duration(i) * time.Second)},
				OrganizationID:   []uuid.UUID{ws.OrganizationID},
				WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
				WorkspaceID:      []uuid.UUID{ws.ID},
				WorkspaceName:    []string{ws.Name},
				AgentName:        []string{"agent"},
				ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodWorkspaceApp},
				Code:             []int32{200},
				CodeValid:        []bool{true},
				Ip:               []pqtype.Inet{defaultIP},
				UserAgent:        []string{"Mozilla/5.0"},
				UserID:           []uuid.UUID{uuid.Nil},
				AppNameOrPort:    []string{"web-terminal"},
				ConnectionID:     []uuid.UUID{uuid.Nil},
				DisconnectReason: []string{""},
				DisconnectTime:   []time.Time{zeroTime},
				ClientSessionID:  []string{""},
				RxBytes:          []int64{0},
				RxBytesValid:     []bool{false},
				TxBytes:          []int64{0},
				TxBytesValid:     []bool{false},
			})
			require.NoError(t, err)
		}

		rows, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows, 2,
			"NULL connection_id rows should not conflict with each other")
	})

	t.Run("InvalidClientSessionID", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)

		err := db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
			ID:               []uuid.UUID{uuid.New()},
			ConnectTime:      []time.Time{dbtime.Now()},
			OrganizationID:   []uuid.UUID{ws.OrganizationID},
			WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
			WorkspaceID:      []uuid.UUID{ws.ID},
			WorkspaceName:    []string{ws.Name},
			AgentName:        []string{"agent"},
			ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodSSH},
			Code:             []int32{42},
			CodeValid:        []bool{true},
			Ip:               []pqtype.Inet{defaultIP},
			UserAgent:        []string{""},
			UserID:           []uuid.UUID{uuid.Nil},
			AppNameOrPort:    []string{""},
			ConnectionID:     []uuid.UUID{uuid.New()},
			DisconnectReason: []string{""},
			DisconnectTime:   []time.Time{zeroTime},
			ClientSessionID:  []string{"invalid"},
			RxBytes:          []int64{0},
			RxBytesValid:     []bool{false},
			TxBytes:          []int64{0},
			TxBytesValid:     []bool{false},
		})
		require.Error(t, err)
		require.ErrorContains(t, err, "violates check constraint")
	})

	// Test that nullable fields can properly differentiate between a value, the
	// empty value, and null.  For null tests, specifically set a non-empty value,
	// just as a sanity check that it properly comes back as {empty value, false}
	// rather than {original value, false} somehow.
	t.Run("NullableFields", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name string
			seed func(*database.UpsertConnectionLogParams)
		}{
			{
				name: "CodeNull",
				seed: func(seed *database.UpsertConnectionLogParams) {
					seed.Code = sql.NullInt32{Int32: 10, Valid: false}
				},
			},
			{
				name: "CodeZero",
				seed: func(seed *database.UpsertConnectionLogParams) {
					seed.Code = sql.NullInt32{Int32: 0, Valid: true}
				},
			},
			{
				name: "RxBytesNull",
				seed: func(seed *database.UpsertConnectionLogParams) {
					seed.RxBytes = sql.NullInt64{Int64: 20, Valid: false}
				},
			},
			{
				name: "RxBytesZero",
				seed: func(seed *database.UpsertConnectionLogParams) {
					seed.RxBytes = sql.NullInt64{Int64: 0, Valid: true}
				},
			},
			{
				name: "TxBytesNull",
				seed: func(seed *database.UpsertConnectionLogParams) {
					seed.TxBytes = sql.NullInt64{Int64: 30, Valid: false}
				},
			},
			{
				name: "TxBytesZero",
				seed: func(seed *database.UpsertConnectionLogParams) {
					seed.TxBytes = sql.NullInt64{Int64: 0, Valid: true}
				},
			},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				db, _ := dbtestutil.NewDB(t)
				ws := createWorkspace(t, db)
				connID := uuid.New()
				// Base seed has non-null and > 0 values for every field.
				seed := database.UpsertConnectionLogParams{
					OrganizationID:   ws.OrganizationID,
					WorkspaceOwnerID: ws.OwnerID,
					WorkspaceID:      ws.ID,
					WorkspaceName:    ws.Name,
					AgentName:        "agent",
					ConnectionID:     uuid.NullUUID{UUID: connID, Valid: true},
					UserAgent:        sql.NullString{String: "Mozilla/5.0", Valid: true},
					UserID:           uuid.NullUUID{UUID: uuid.Nil, Valid: true},
					ConnectionMethod: database.ConnectionLogMethodSSH,
					AppNameOrPort:    sql.NullString{String: "test", Valid: true},
					ClientSessionID:  sql.NullString{String: "0123456789abcdef0123456789abcdef", Valid: true},
					DisconnectReason: sql.NullString{String: "test", Valid: true},
					Code:             sql.NullInt32{Int32: 10, Valid: true},
					RxBytes:          sql.NullInt64{Int64: 20, Valid: true},
					TxBytes:          sql.NullInt64{Int64: 30, Valid: true},
				}
				tc.seed(&seed)
				log := dbgen.ConnectionLog(t, db, seed)
				if !seed.Code.Valid {
					seed.Code.Int32 = 0
				}
				require.Equal(t, seed.Code, log.Code)
				if !seed.RxBytes.Valid {
					seed.RxBytes.Int64 = 0
				}
				require.Equal(t, seed.RxBytes, log.RxBytes)
				if !seed.TxBytes.Valid {
					seed.TxBytes.Int64 = 0
				}
				require.Equal(t, seed.TxBytes, log.TxBytes)
			})
		}
	})

	t.Run("NullConnectionIDEvents", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)
		now := dbtime.Now()

		// Insert two web events with NULL connection_id (uuid.Nil →
		// NULL via NULLIF) for the same workspace/agent.
		for i := range 2 {
			err := db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
				ID:               []uuid.UUID{uuid.New()},
				ConnectTime:      []time.Time{now.Add(time.Duration(i) * time.Second)},
				OrganizationID:   []uuid.UUID{ws.OrganizationID},
				WorkspaceOwnerID: []uuid.UUID{ws.OwnerID},
				WorkspaceID:      []uuid.UUID{ws.ID},
				WorkspaceName:    []string{ws.Name},
				AgentName:        []string{"agent"},
				ConnectionMethod: []database.ConnectionLogMethod{database.ConnectionLogMethodWorkspaceApp},
				Code:             []int32{200},
				CodeValid:        []bool{true},
				Ip:               []pqtype.Inet{defaultIP},
				UserAgent:        []string{"Mozilla/5.0"},
				UserID:           []uuid.UUID{uuid.Nil},
				AppNameOrPort:    []string{"web-terminal"},
				ConnectionID:     []uuid.UUID{uuid.Nil},
				DisconnectReason: []string{""},
				DisconnectTime:   []time.Time{zeroTime},
				ClientSessionID:  []string{""},
				RxBytes:          []int64{0},
				RxBytesValid:     []bool{true},
				TxBytes:          []int64{0},
				TxBytesValid:     []bool{true},
			})
			require.NoError(t, err)
		}

		rows, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows, 2,
			"NULL connection_id rows should not conflict with each other")
	})

	t.Run("MultipleIndependentConnections", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()
		ws := createWorkspace(t, db)
		now := dbtime.Now()

		n := 5
		ids := make([]uuid.UUID, n)
		connectTimes := make([]time.Time, n)
		orgIDs := make([]uuid.UUID, n)
		ownerIDs := make([]uuid.UUID, n)
		wsIDs := make([]uuid.UUID, n)
		wsNames := make([]string, n)
		agentNames := make([]string, n)
		methods := make([]database.ConnectionLogMethod, n)
		codes := make([]int32, n)
		codeValids := make([]bool, n)
		ips := make([]pqtype.Inet, n)
		userAgents := make([]string, n)
		userIDs := make([]uuid.UUID, n)
		slugOrPorts := make([]string, n)
		connIDs := make([]uuid.UUID, n)
		disconnectReasons := make([]string, n)
		disconnectTimes := make([]time.Time, n)
		clientSessionIDs := make([]string, n)
		rxBytes := make([]int64, n)
		rxBytesValids := make([]bool, n)
		txBytes := make([]int64, n)
		txBytesValids := make([]bool, n)

		for i := range n {
			ids[i] = uuid.New()
			connectTimes[i] = now.Add(time.Duration(i) * time.Second)
			orgIDs[i] = ws.OrganizationID
			ownerIDs[i] = ws.OwnerID
			wsIDs[i] = ws.ID
			wsNames[i] = ws.Name
			agentNames[i] = "agent"
			methods[i] = database.ConnectionLogMethodSSH
			codes[i] = 0
			codeValids[i] = false
			ips[i] = defaultIP
			userAgents[i] = ""
			userIDs[i] = uuid.Nil
			slugOrPorts[i] = ""
			connIDs[i] = uuid.New()
			disconnectReasons[i] = ""
			disconnectTimes[i] = zeroTime
			clientSessionIDs[i] = ""
			rxBytes[i] = 0
			rxBytesValids[i] = false
			txBytes[i] = 0
			txBytesValids[i] = false
		}

		err := db.BatchUpsertConnectionLogs(ctx, database.BatchUpsertConnectionLogsParams{
			ID:               ids,
			ConnectTime:      connectTimes,
			OrganizationID:   orgIDs,
			WorkspaceOwnerID: ownerIDs,
			WorkspaceID:      wsIDs,
			WorkspaceName:    wsNames,
			AgentName:        agentNames,
			ConnectionMethod: methods,
			Code:             codes,
			CodeValid:        codeValids,
			Ip:               ips,
			UserAgent:        userAgents,
			UserID:           userIDs,
			AppNameOrPort:    slugOrPorts,
			ConnectionID:     connIDs,
			DisconnectReason: disconnectReasons,
			DisconnectTime:   disconnectTimes,
			ClientSessionID:  clientSessionIDs,
			RxBytes:          rxBytes,
			RxBytesValid:     rxBytesValids,
			TxBytes:          txBytes,
			TxBytesValid:     txBytesValids,
		})
		require.NoError(t, err)

		rows, err := db.GetConnectionLogsOffset(ctx, database.GetConnectionLogsOffsetParams{LimitOpt: 10})
		require.NoError(t, err)
		require.Len(t, rows, n, "each unique connection_id should produce its own row")
	})
}

type tvArgs struct {
	Status database.ProvisionerJobStatus
	// CreateWorkspace is true if we should create a workspace for the template version
	CreateWorkspace     bool
	WorkspaceID         uuid.UUID
	CreateAgent         bool
	WorkspaceTransition database.WorkspaceTransition
	ExtraAgents         int
	ExtraBuilds         int
}

// createTemplateVersion is a helper function to create a version with its dependencies.
func createTemplateVersion(t testing.TB, db database.Store, tpl database.Template, args tvArgs) database.TemplateVersion {
	t.Helper()
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID: uuid.NullUUID{
			UUID:  tpl.ID,
			Valid: true,
		},
		OrganizationID: tpl.OrganizationID,
		CreatedAt:      dbtime.Now(),
		UpdatedAt:      dbtime.Now(),
		CreatedBy:      tpl.CreatedBy,
	})

	latestJob := database.ProvisionerJob{
		ID:             version.JobID,
		Error:          sql.NullString{},
		OrganizationID: tpl.OrganizationID,
		InitiatorID:    tpl.CreatedBy,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
	}
	setJobStatus(t, args.Status, &latestJob)
	dbgen.ProvisionerJob(t, db, nil, latestJob)
	if args.CreateWorkspace {
		wrk := dbgen.Workspace(t, db, database.WorkspaceTable{
			ID:             args.WorkspaceID,
			CreatedAt:      time.Time{},
			UpdatedAt:      time.Time{},
			OwnerID:        tpl.CreatedBy,
			OrganizationID: tpl.OrganizationID,
			TemplateID:     tpl.ID,
		})
		trans := database.WorkspaceTransitionStart
		if args.WorkspaceTransition != "" {
			trans = args.WorkspaceTransition
		}
		latestJob = database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    tpl.CreatedBy,
			OrganizationID: tpl.OrganizationID,
		}
		setJobStatus(t, args.Status, &latestJob)
		latestJob = dbgen.ProvisionerJob(t, db, nil, latestJob)
		latestResource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: latestJob.ID,
		})
		dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       wrk.ID,
			TemplateVersionID: version.ID,
			BuildNumber:       1,
			Transition:        trans,
			InitiatorID:       tpl.CreatedBy,
			JobID:             latestJob.ID,
		})
		for i := 0; i < args.ExtraBuilds; i++ {
			latestJob = database.ProvisionerJob{
				Type:           database.ProvisionerJobTypeWorkspaceBuild,
				InitiatorID:    tpl.CreatedBy,
				OrganizationID: tpl.OrganizationID,
			}
			setJobStatus(t, args.Status, &latestJob)
			latestJob = dbgen.ProvisionerJob(t, db, nil, latestJob)
			latestResource = dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
				JobID: latestJob.ID,
			})
			dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
				WorkspaceID:       wrk.ID,
				TemplateVersionID: version.ID,
				// #nosec G115 - Safe conversion as build number is expected to be within int32 range
				BuildNumber: int32(i) + 2,
				Transition:  trans,
				InitiatorID: tpl.CreatedBy,
				JobID:       latestJob.ID,
			})
		}

		if args.CreateAgent {
			dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
				ResourceID: latestResource.ID,
			})
		}
		for i := 0; i < args.ExtraAgents; i++ {
			dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
				ResourceID: latestResource.ID,
			})
		}
	}
	return version
}

func setJobStatus(t testing.TB, status database.ProvisionerJobStatus, j *database.ProvisionerJob) {
	t.Helper()

	earlier := sql.NullTime{
		Time:  dbtime.Now().Add(time.Second * -30),
		Valid: true,
	}
	now := sql.NullTime{
		Time:  dbtime.Now(),
		Valid: true,
	}
	switch status {
	case database.ProvisionerJobStatusRunning:
		j.StartedAt = earlier
	case database.ProvisionerJobStatusPending:
	case database.ProvisionerJobStatusFailed:
		j.StartedAt = earlier
		j.CompletedAt = now
		j.Error = sql.NullString{
			String: "failed",
			Valid:  true,
		}
		j.ErrorCode = sql.NullString{
			String: "failed",
			Valid:  true,
		}
	case database.ProvisionerJobStatusSucceeded:
		j.StartedAt = earlier
		j.CompletedAt = now
	default:
		t.Fatalf("invalid status: %s", status)
	}
}

func TestArchiveVersions(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	t.Run("ArchiveFailedVersions", func(t *testing.T) {
		t.Parallel()
		sqlDB := testSQLDB(t)
		err := migrations.Up(sqlDB)
		require.NoError(t, err)
		db := database.New(sqlDB)
		ctx := context.Background()

		org := dbgen.Organization(t, db, database.Organization{})
		user := dbgen.User(t, db, database.User{})
		tpl := dbgen.Template(t, db, database.Template{
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		// Create some versions
		failed := createTemplateVersion(t, db, tpl, tvArgs{
			Status:          database.ProvisionerJobStatusFailed,
			CreateWorkspace: false,
		})
		unused := createTemplateVersion(t, db, tpl, tvArgs{
			Status:          database.ProvisionerJobStatusSucceeded,
			CreateWorkspace: false,
		})
		createTemplateVersion(t, db, tpl, tvArgs{
			Status:          database.ProvisionerJobStatusSucceeded,
			CreateWorkspace: true,
		})
		deleted := createTemplateVersion(t, db, tpl, tvArgs{
			Status:              database.ProvisionerJobStatusSucceeded,
			CreateWorkspace:     true,
			WorkspaceTransition: database.WorkspaceTransitionDelete,
		})

		// Now archive failed versions
		archived, err := db.ArchiveUnusedTemplateVersions(ctx, database.ArchiveUnusedTemplateVersionsParams{
			UpdatedAt:  dbtime.Now(),
			TemplateID: tpl.ID,
			// All versions
			TemplateVersionID: uuid.Nil,
			JobStatus: database.NullProvisionerJobStatus{
				ProvisionerJobStatus: database.ProvisionerJobStatusFailed,
				Valid:                true,
			},
		})
		require.NoError(t, err, "archive failed versions")
		require.Len(t, archived, 1, "should only archive one version")
		require.Equal(t, failed.ID, archived[0], "should archive failed version")

		// Archive all unused versions
		archived, err = db.ArchiveUnusedTemplateVersions(ctx, database.ArchiveUnusedTemplateVersionsParams{
			UpdatedAt:  dbtime.Now(),
			TemplateID: tpl.ID,
			// All versions
			TemplateVersionID: uuid.Nil,
		})
		require.NoError(t, err, "archive failed versions")
		require.Len(t, archived, 2)
		require.ElementsMatch(t, []uuid.UUID{deleted.ID, unused.ID}, archived, "should archive unused versions")
	})
}

func TestExpectOne(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	t.Run("ErrNoRows", func(t *testing.T) {
		t.Parallel()
		sqlDB := testSQLDB(t)
		err := migrations.Up(sqlDB)
		require.NoError(t, err)
		db := database.New(sqlDB)
		ctx := context.Background()

		_, err = database.ExpectOne(db.GetUsers(ctx, database.GetUsersParams{}))
		require.ErrorIs(t, err, sql.ErrNoRows)
	})

	t.Run("TooMany", func(t *testing.T) {
		t.Parallel()
		sqlDB := testSQLDB(t)
		err := migrations.Up(sqlDB)
		require.NoError(t, err)
		db := database.New(sqlDB)
		ctx := context.Background()

		// Create 2 organizations so the query returns >1
		dbgen.Organization(t, db, database.Organization{})
		dbgen.Organization(t, db, database.Organization{})

		// Organizations is an easy table without foreign key dependencies
		_, err = database.ExpectOne(db.GetOrganizations(ctx, database.GetOrganizationsParams{}))
		require.ErrorContains(t, err, "too many rows returned")
	})
}

func TestGetProvisionerJobsByIDsWithQueuePosition(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name           string
		jobTags        []database.StringMap
		daemonTags     []database.StringMap
		queueSizes     []int64
		queuePositions []int64
		// GetProvisionerJobsByIDsWithQueuePosition takes jobIDs as a parameter.
		// If skipJobIDs is empty, all jobs are passed to the function; otherwise, the specified jobs are skipped.
		// NOTE: Skipping job IDs means they will be excluded from the result,
		// but this should not affect the queue position or queue size of other jobs.
		skipJobIDs map[int]struct{}
	}{
		// Baseline test case
		{
			name: "test-case-1",
			jobTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "c": "3"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
			},
			queueSizes:     []int64{2, 2, 0},
			queuePositions: []int64{1, 1, 0},
		},
		// Includes an additional provisioner
		{
			name: "test-case-2",
			jobTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "c": "3"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "b": "2", "c": "3"},
			},
			queueSizes:     []int64{3, 3, 3},
			queuePositions: []int64{1, 1, 3},
		},
		// Skips job at index 0
		{
			name: "test-case-3",
			jobTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "c": "3"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "b": "2", "c": "3"},
			},
			queueSizes:     []int64{3, 3},
			queuePositions: []int64{1, 3},
			skipJobIDs: map[int]struct{}{
				0: {},
			},
		},
		// Skips job at index 1
		{
			name: "test-case-4",
			jobTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "c": "3"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "b": "2", "c": "3"},
			},
			queueSizes:     []int64{3, 3},
			queuePositions: []int64{1, 3},
			skipJobIDs: map[int]struct{}{
				1: {},
			},
		},
		// Skips job at index 2
		{
			name: "test-case-5",
			jobTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "c": "3"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "b": "2", "c": "3"},
			},
			queueSizes:     []int64{3, 3},
			queuePositions: []int64{1, 1},
			skipJobIDs: map[int]struct{}{
				2: {},
			},
		},
		// Skips jobs at indexes 0 and 2
		{
			name: "test-case-6",
			jobTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "c": "3"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "b": "2", "c": "3"},
			},
			queueSizes:     []int64{3},
			queuePositions: []int64{1},
			skipJobIDs: map[int]struct{}{
				0: {},
				2: {},
			},
		},
		// Includes two additional jobs that any provisioner can execute.
		{
			name: "test-case-7",
			jobTags: []database.StringMap{
				{},
				{},
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "c": "3"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "b": "2", "c": "3"},
			},
			queueSizes:     []int64{5, 5, 5, 5, 5},
			queuePositions: []int64{1, 2, 3, 3, 5},
		},
		// Includes two additional jobs that any provisioner can execute, but they are intentionally skipped.
		{
			name: "test-case-8",
			jobTags: []database.StringMap{
				{},
				{},
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "c": "3"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1"},
				{"a": "1", "b": "2", "c": "3"},
			},
			queueSizes:     []int64{5, 5, 5},
			queuePositions: []int64{3, 3, 5},
			skipJobIDs: map[int]struct{}{
				0: {},
				1: {},
			},
		},
		// N jobs (1 job with 0 tags) & 0 provisioners exist
		{
			name: "test-case-9",
			jobTags: []database.StringMap{
				{},
				{"a": "1"},
				{"b": "2"},
			},
			daemonTags:     []database.StringMap{},
			queueSizes:     []int64{0, 0, 0},
			queuePositions: []int64{0, 0, 0},
		},
		// N jobs (1 job with 0 tags) & N provisioners
		{
			name: "test-case-10",
			jobTags: []database.StringMap{
				{},
				{"a": "1"},
				{"b": "2"},
			},
			daemonTags: []database.StringMap{
				{},
				{"a": "1"},
				{"b": "2"},
			},
			queueSizes:     []int64{2, 2, 2},
			queuePositions: []int64{1, 2, 2},
		},
		// (N + 1) jobs (1 job with 0 tags) & N provisioners
		// 1 job not matching any provisioner (first in the list)
		{
			name: "test-case-11",
			jobTags: []database.StringMap{
				{"c": "3"},
				{},
				{"a": "1"},
				{"b": "2"},
			},
			daemonTags: []database.StringMap{
				{},
				{"a": "1"},
				{"b": "2"},
			},
			queueSizes:     []int64{0, 2, 2, 2},
			queuePositions: []int64{0, 1, 2, 2},
		},
		// 0 jobs & 0 provisioners
		{
			name:           "test-case-12",
			jobTags:        []database.StringMap{},
			daemonTags:     []database.StringMap{},
			queueSizes:     nil, // TODO(yevhenii): should it be empty array instead?
			queuePositions: nil,
		},
		// Many daemons with identical tags should produce same results as one.
		{
			name: "duplicate-daemons-same-tags",
			jobTags: []database.StringMap{
				{"a": "1"},
				{"a": "1", "b": "2"},
			},
			daemonTags: []database.StringMap{
				{"a": "1", "b": "2"},
				{"a": "1", "b": "2"},
				{"a": "1", "b": "2"},
			},
			queueSizes:     []int64{2, 2},
			queuePositions: []int64{1, 2},
		},
		// Jobs that don't match any queried job's daemon should still
		// have correct queue positions.
		{
			name: "irrelevant-daemons-filtered",
			jobTags: []database.StringMap{
				{"a": "1"},
				{"x": "9"},
			},
			daemonTags: []database.StringMap{
				{"a": "1"},
				{"x": "9"},
			},
			queueSizes:     []int64{1},
			queuePositions: []int64{1},
			skipJobIDs:     map[int]struct{}{1: {}},
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			now := dbtime.Now()
			ctx := testutil.Context(t, testutil.WaitShort)

			// Create provisioner jobs based on provided tags:
			allJobs := make([]database.ProvisionerJob, len(tc.jobTags))
			for idx, tags := range tc.jobTags {
				// Make sure jobs are stored in correct order, first job should have the earliest createdAt timestamp.
				// Example for 3 jobs:
				// job_1 createdAt: now - 3 minutes
				// job_2 createdAt: now - 2 minutes
				// job_3 createdAt: now - 1 minute
				timeOffsetInMinutes := len(tc.jobTags) - idx
				timeOffset := time.Duration(timeOffsetInMinutes) * time.Minute
				createdAt := now.Add(-timeOffset)

				allJobs[idx] = dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
					CreatedAt: createdAt,
					Tags:      tags,
				})
			}

			// Create provisioner daemons based on provided tags:
			for idx, tags := range tc.daemonTags {
				dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
					Name:         fmt.Sprintf("prov_%v", idx),
					Provisioners: []database.ProvisionerType{database.ProvisionerTypeEcho},
					Tags:         tags,
				})
			}

			// Assert invariant: the jobs are in pending status
			for idx, job := range allJobs {
				require.Equal(t, database.ProvisionerJobStatusPending, job.JobStatus, "expected job %d to have status %s", idx, database.ProvisionerJobStatusPending)
			}

			filteredJobs := make([]database.ProvisionerJob, 0)
			filteredJobIDs := make([]uuid.UUID, 0)
			for idx, job := range allJobs {
				if _, skip := tc.skipJobIDs[idx]; skip {
					continue
				}

				filteredJobs = append(filteredJobs, job)
				filteredJobIDs = append(filteredJobIDs, job.ID)
			}

			// When: we fetch the jobs by their IDs
			actualJobs, err := db.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
				IDs:             filteredJobIDs,
				StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
			})
			require.NoError(t, err)
			require.Len(t, actualJobs, len(filteredJobs), "should return all unskipped jobs")

			// Then: the jobs should be returned in the correct order (sorted by createdAt)
			sort.Slice(filteredJobs, func(i, j int) bool {
				return filteredJobs[i].CreatedAt.Before(filteredJobs[j].CreatedAt)
			})
			for idx, job := range actualJobs {
				assert.EqualValues(t, filteredJobs[idx], job.ProvisionerJob)
			}

			// Then: the queue size should be set correctly
			var queueSizes []int64
			for _, job := range actualJobs {
				queueSizes = append(queueSizes, job.QueueSize)
			}
			assert.EqualValues(t, tc.queueSizes, queueSizes, "expected queue positions to be set correctly")

			// Then: the queue position should be set correctly:
			var queuePositions []int64
			for _, job := range actualJobs {
				queuePositions = append(queuePositions, job.QueuePosition)
			}
			assert.EqualValues(t, tc.queuePositions, queuePositions, "expected queue positions to be set correctly")
		})
	}
}

func TestGetProvisionerJobsByIDsWithQueuePosition_MixedStatuses(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	now := dbtime.Now()
	ctx := testutil.Context(t, testutil.WaitShort)

	// Create the following provisioner jobs:
	allJobs := []database.ProvisionerJob{
		// Pending. This will be the last in the queue because
		// it was created most recently.
		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt:   now.Add(-time.Minute),
			StartedAt:   sql.NullTime{},
			CanceledAt:  sql.NullTime{},
			CompletedAt: sql.NullTime{},
			Error:       sql.NullString{},
			// Ensure the `tags` field is NOT NULL for both provisioner jobs and provisioner daemons;
			// otherwise, provisioner daemons won't be able to pick up any jobs.
			Tags: database.StringMap{},
		}),

		// Another pending. This will come first in the queue
		// because it was created before the previous job.
		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt:   now.Add(-2 * time.Minute),
			StartedAt:   sql.NullTime{},
			CanceledAt:  sql.NullTime{},
			CompletedAt: sql.NullTime{},
			Error:       sql.NullString{},
			Tags:        database.StringMap{},
		}),

		// Running
		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt:   now.Add(-3 * time.Minute),
			StartedAt:   sql.NullTime{Valid: true, Time: now},
			CanceledAt:  sql.NullTime{},
			CompletedAt: sql.NullTime{},
			Error:       sql.NullString{},
			Tags:        database.StringMap{},
		}),

		// Succeeded
		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt:   now.Add(-4 * time.Minute),
			StartedAt:   sql.NullTime{Valid: true, Time: now},
			CanceledAt:  sql.NullTime{},
			CompletedAt: sql.NullTime{Valid: true, Time: now},
			Error:       sql.NullString{},
			Tags:        database.StringMap{},
		}),

		// Canceling
		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt:   now.Add(-5 * time.Minute),
			StartedAt:   sql.NullTime{},
			CanceledAt:  sql.NullTime{Valid: true, Time: now},
			CompletedAt: sql.NullTime{},
			Error:       sql.NullString{},
			Tags:        database.StringMap{},
		}),

		// Canceled
		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt:   now.Add(-6 * time.Minute),
			StartedAt:   sql.NullTime{},
			CanceledAt:  sql.NullTime{Valid: true, Time: now},
			CompletedAt: sql.NullTime{Valid: true, Time: now},
			Error:       sql.NullString{},
			Tags:        database.StringMap{},
		}),

		// Failed
		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt:   now.Add(-7 * time.Minute),
			StartedAt:   sql.NullTime{},
			CanceledAt:  sql.NullTime{},
			CompletedAt: sql.NullTime{},
			Error:       sql.NullString{String: "failed", Valid: true},
			Tags:        database.StringMap{},
		}),
	}

	// Create default provisioner daemon:
	dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
		Name:         "default_provisioner",
		Provisioners: []database.ProvisionerType{database.ProvisionerTypeEcho},
		Tags:         database.StringMap{},
	})

	// Assert invariant: the jobs are in the expected order
	require.Len(t, allJobs, 7, "expected 7 jobs")
	for idx, status := range []database.ProvisionerJobStatus{
		database.ProvisionerJobStatusPending,
		database.ProvisionerJobStatusPending,
		database.ProvisionerJobStatusRunning,
		database.ProvisionerJobStatusSucceeded,
		database.ProvisionerJobStatusCanceling,
		database.ProvisionerJobStatusCanceled,
		database.ProvisionerJobStatusFailed,
	} {
		require.Equal(t, status, allJobs[idx].JobStatus, "expected job %d to have status %s", idx, status)
	}

	var jobIDs []uuid.UUID
	for _, job := range allJobs {
		jobIDs = append(jobIDs, job.ID)
	}

	// When: we fetch the jobs by their IDs
	actualJobs, err := db.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
		IDs:             jobIDs,
		StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
	})
	require.NoError(t, err)
	require.Len(t, actualJobs, len(allJobs), "should return all jobs")

	// Then: the jobs should be returned in the correct order (sorted by createdAt)
	sort.Slice(allJobs, func(i, j int) bool {
		return allJobs[i].CreatedAt.Before(allJobs[j].CreatedAt)
	})
	for idx, job := range actualJobs {
		assert.EqualValues(t, allJobs[idx], job.ProvisionerJob)
	}

	// Then: the queue size should be set correctly
	var queueSizes []int64
	for _, job := range actualJobs {
		queueSizes = append(queueSizes, job.QueueSize)
	}
	assert.EqualValues(t, []int64{0, 0, 0, 0, 0, 2, 2}, queueSizes, "expected queue positions to be set correctly")

	// Then: the queue position should be set correctly:
	var queuePositions []int64
	for _, job := range actualJobs {
		queuePositions = append(queuePositions, job.QueuePosition)
	}
	assert.EqualValues(t, []int64{0, 0, 0, 0, 0, 1, 2}, queuePositions, "expected queue positions to be set correctly")
}

func TestGetProvisionerJobsByIDsWithQueuePosition_OrderValidation(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	now := dbtime.Now()
	ctx := testutil.Context(t, testutil.WaitShort)

	// Create the following provisioner jobs:
	allJobs := []database.ProvisionerJob{
		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt: now.Add(-4 * time.Minute),
			// Ensure the `tags` field is NOT NULL for both provisioner jobs and provisioner daemons;
			// otherwise, provisioner daemons won't be able to pick up any jobs.
			Tags: database.StringMap{},
		}),

		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt: now.Add(-5 * time.Minute),
			Tags:      database.StringMap{},
		}),

		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt: now.Add(-6 * time.Minute),
			Tags:      database.StringMap{},
		}),

		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt: now.Add(-3 * time.Minute),
			Tags:      database.StringMap{},
		}),

		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt: now.Add(-2 * time.Minute),
			Tags:      database.StringMap{},
		}),

		dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt: now.Add(-1 * time.Minute),
			Tags:      database.StringMap{},
		}),
	}

	// Create default provisioner daemon:
	dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
		Name:         "default_provisioner",
		Provisioners: []database.ProvisionerType{database.ProvisionerTypeEcho},
		Tags:         database.StringMap{},
	})

	// Assert invariant: the jobs are in the expected order
	require.Len(t, allJobs, 6, "expected 7 jobs")
	for idx, status := range []database.ProvisionerJobStatus{
		database.ProvisionerJobStatusPending,
		database.ProvisionerJobStatusPending,
		database.ProvisionerJobStatusPending,
		database.ProvisionerJobStatusPending,
		database.ProvisionerJobStatusPending,
		database.ProvisionerJobStatusPending,
	} {
		require.Equal(t, status, allJobs[idx].JobStatus, "expected job %d to have status %s", idx, status)
	}

	var jobIDs []uuid.UUID
	for _, job := range allJobs {
		jobIDs = append(jobIDs, job.ID)
	}

	// When: we fetch the jobs by their IDs
	actualJobs, err := db.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
		IDs:             jobIDs,
		StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
	})
	require.NoError(t, err)
	require.Len(t, actualJobs, len(allJobs), "should return all jobs")

	// Then: the jobs should be returned in the correct order (sorted by createdAt)
	sort.Slice(allJobs, func(i, j int) bool {
		return allJobs[i].CreatedAt.Before(allJobs[j].CreatedAt)
	})
	for idx, job := range actualJobs {
		assert.EqualValues(t, allJobs[idx], job.ProvisionerJob)
		assert.EqualValues(t, allJobs[idx].CreatedAt, job.ProvisionerJob.CreatedAt)
	}

	// Then: the queue size should be set correctly
	var queueSizes []int64
	for _, job := range actualJobs {
		queueSizes = append(queueSizes, job.QueueSize)
	}
	assert.EqualValues(t, []int64{6, 6, 6, 6, 6, 6}, queueSizes, "expected queue positions to be set correctly")

	// Then: the queue position should be set correctly:
	var queuePositions []int64
	for _, job := range actualJobs {
		queuePositions = append(queuePositions, job.QueuePosition)
	}
	assert.EqualValues(t, []int64{1, 2, 3, 4, 5, 6}, queuePositions, "expected queue positions to be set correctly")
}

func TestGetProvisionerJobsByIDsWithQueuePosition_DuplicateDaemons(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	now := dbtime.Now()
	ctx := testutil.Context(t, testutil.WaitShort)

	// Create 3 pending jobs with the same tags.
	jobs := make([]database.ProvisionerJob, 3)
	for i := range jobs {
		jobs[i] = dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			CreatedAt: now.Add(-time.Duration(3-i) * time.Minute),
			Tags:      database.StringMap{"scope": "organization", "owner": ""},
		})
	}

	// Create 50 daemons with identical tags (simulates scale).
	for i := range 50 {
		dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
			Name:         fmt.Sprintf("daemon_%d", i),
			Provisioners: []database.ProvisionerType{database.ProvisionerTypeEcho},
			Tags:         database.StringMap{"scope": "organization", "owner": ""},
		})
	}

	jobIDs := make([]uuid.UUID, len(jobs))
	for i, j := range jobs {
		jobIDs[i] = j.ID
	}

	results, err := db.GetProvisionerJobsByIDsWithQueuePosition(ctx,
		database.GetProvisionerJobsByIDsWithQueuePositionParams{
			IDs:             jobIDs,
			StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
		})
	require.NoError(t, err)
	require.Len(t, results, 3)

	// All daemons have identical tags, so queue should be same as
	// if there were just one daemon.
	for i, r := range results {
		assert.Equal(t, int64(3), r.QueueSize, "job %d queue size", i)
		assert.Equal(t, int64(i+1), r.QueuePosition, "job %d queue position", i)
	}
}

// TestGetProvisionerJobsByIDsWithQueuePosition_JobTypes tests that a job is
// queued only for the daemons that accept its type.
func TestGetProvisionerJobsByIDsWithQueuePosition_JobTypes(t *testing.T) {
	t.Parallel()

	defaultTypes := database.DefaultProvisionerDaemonJobTypes()
	withFoundationBuilds := append(database.DefaultProvisionerDaemonJobTypes(), database.ProvisionerJobTypeFoundationBuild)
	importsOnly := []database.ProvisionerJobType{database.ProvisionerJobTypeTemplateVersionImport}
	for _, tc := range []struct {
		name           string
		daemonJobTypes [][]database.ProvisionerJobType
		// Queue position and size of a foundation build, of the two
		// workspace builds queued behind it, and of the template import
		// queued last.
		wantPositions [4]int64
		wantSizes     [4]int64
	}{
		{
			name:           "NoDaemonAcceptsFoundationBuilds",
			daemonJobTypes: [][]database.ProvisionerJobType{defaultTypes},
			wantPositions:  [4]int64{0, 1, 2, 3},
			wantSizes:      [4]int64{0, 3, 3, 3},
		},
		{
			name:           "DaemonAcceptsFoundationBuilds",
			daemonJobTypes: [][]database.ProvisionerJobType{withFoundationBuilds},
			wantPositions:  [4]int64{1, 2, 3, 4},
			wantSizes:      [4]int64{4, 4, 4, 4},
		},
		{
			name:           "BothDaemons",
			daemonJobTypes: [][]database.ProvisionerJobType{defaultTypes, withFoundationBuilds},
			wantPositions:  [4]int64{1, 1, 2, 3},
			wantSizes:      [4]int64{4, 4, 4, 4},
		},
		{
			name:           "DaemonAcceptsImportsOnly",
			daemonJobTypes: [][]database.ProvisionerJobType{importsOnly},
			wantPositions:  [4]int64{0, 0, 0, 1},
			wantSizes:      [4]int64{0, 0, 0, 1},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, _ := dbtestutil.NewDB(t)
			org := dbgen.Organization(t, db, database.Organization{})
			tags := database.StringMap{"pool": "a"}
			now := dbtime.Now()

			var jobIDs []uuid.UUID
			for i, jobType := range []database.ProvisionerJobType{
				database.ProvisionerJobTypeFoundationBuild,
				database.ProvisionerJobTypeWorkspaceBuild,
				database.ProvisionerJobTypeWorkspaceBuild,
				database.ProvisionerJobTypeTemplateVersionImport,
			} {
				job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
					OrganizationID: org.ID,
					Type:           jobType,
					CreatedAt:      now.Add(time.Duration(i-4) * time.Minute),
					Tags:           tags,
				})
				jobIDs = append(jobIDs, job.ID)
			}
			for _, jobTypes := range tc.daemonJobTypes {
				dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
					OrganizationID: org.ID,
					Tags:           tags,
					JobTypes:       jobTypes,
				})
			}

			ctx := testutil.Context(t, testutil.WaitShort)
			rows, err := db.GetProvisionerJobsByIDsWithQueuePosition(ctx, database.GetProvisionerJobsByIDsWithQueuePositionParams{
				IDs:             jobIDs,
				StaleIntervalMS: provisionerdserver.StaleInterval.Milliseconds(),
			})
			require.NoError(t, err)
			require.Len(t, rows, len(jobIDs))
			for i, row := range rows {
				require.Equal(t, jobIDs[i], row.ProvisionerJob.ID, "job %d", i)
				assert.Equal(t, tc.wantPositions[i], row.QueuePosition, "job %d queue position", i)
				assert.Equal(t, tc.wantSizes[i], row.QueueSize, "job %d queue size", i)
			}
		})
	}
}

// TestGetProvisionerJobsByOrganizationAndStatusWithQueuePositionAndProvisioner_JobTypes
// tests that the available workers of a job are the daemons that accept its
// type.
func TestGetProvisionerJobsByOrganizationAndStatusWithQueuePositionAndProvisioner_JobTypes(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	tags := database.StringMap{"pool": "a"}
	now := dbtime.Now()

	foundationBuild := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeFoundationBuild,
		Tags:           tags,
	})
	workspaceBuild := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		Tags:           tags,
	})
	dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
		OrganizationID: org.ID,
		Tags:           tags,
		JobTypes:       []database.ProvisionerJobType{database.ProvisionerJobTypeTemplateVersionImport},
		CreatedAt:      now.Add(-3 * time.Minute),
	})
	defaultTypes := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
		OrganizationID: org.ID,
		Tags:           tags,
		CreatedAt:      now.Add(-2 * time.Minute),
	})
	withFoundationBuilds := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
		OrganizationID: org.ID,
		Tags:           tags,
		JobTypes:       append(database.DefaultProvisionerDaemonJobTypes(), database.ProvisionerJobTypeFoundationBuild),
		CreatedAt:      now.Add(-time.Minute),
	})

	ctx := testutil.Context(t, testutil.WaitShort)
	rows, err := db.GetProvisionerJobsByOrganizationAndStatusWithQueuePositionAndProvisioner(ctx, database.GetProvisionerJobsByOrganizationAndStatusWithQueuePositionAndProvisionerParams{
		OrganizationID: org.ID,
	})
	require.NoError(t, err)

	availableWorkers := map[uuid.UUID][]uuid.UUID{}
	for _, row := range rows {
		availableWorkers[row.ProvisionerJob.ID] = row.AvailableWorkers
	}
	require.Equal(t, []uuid.UUID{withFoundationBuilds.ID}, availableWorkers[foundationBuild.ID])
	require.Equal(t, []uuid.UUID{defaultTypes.ID, withFoundationBuilds.ID}, availableWorkers[workspaceBuild.ID])
}

// TestGetProvisionerJobsToBeReaped_JobTypes tests that a pending job is
// reaped when no daemon that is online and making progress accepts its type.
func TestGetProvisionerJobsToBeReaped_JobTypes(t *testing.T) {
	t.Parallel()

	defaultTypes := database.DefaultProvisionerDaemonJobTypes()
	withFoundationBuilds := append(database.DefaultProvisionerDaemonJobTypes(), database.ProvisionerJobTypeFoundationBuild)
	importsOnly := []database.ProvisionerJobType{database.ProvisionerJobTypeTemplateVersionImport}
	for _, tc := range []struct {
		name           string
		daemonJobTypes [][]database.ProvisionerJobType
		// Whether the pending foundation build and the pending workspace
		// build next to it are reaped.
		wantFoundationBuildReaped bool
		wantWorkspaceBuildReaped  bool
	}{
		{name: "NoDaemonAcceptsFoundationBuilds", daemonJobTypes: [][]database.ProvisionerJobType{defaultTypes}, wantFoundationBuildReaped: true},
		{name: "DaemonAcceptsFoundationBuilds", daemonJobTypes: [][]database.ProvisionerJobType{withFoundationBuilds}},
		{name: "BothDaemons", daemonJobTypes: [][]database.ProvisionerJobType{defaultTypes, withFoundationBuilds}},
		{name: "DaemonAcceptsImportsOnly", daemonJobTypes: [][]database.ProvisionerJobType{importsOnly}, wantFoundationBuildReaped: true, wantWorkspaceBuildReaped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, _ := dbtestutil.NewDB(t)
			org := dbgen.Organization(t, db, database.Organization{})
			tags := database.StringMap{"pool": "a"}
			now := dbtime.Now()
			queuedAt := now.Add(-35 * time.Minute)

			foundationBuild := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
				OrganizationID: org.ID,
				Type:           database.ProvisionerJobTypeFoundationBuild,
				CreatedAt:      queuedAt,
				UpdatedAt:      queuedAt,
				Tags:           tags,
			})
			workspaceBuild := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
				OrganizationID: org.ID,
				Type:           database.ProvisionerJobTypeWorkspaceBuild,
				CreatedAt:      queuedAt,
				UpdatedAt:      queuedAt,
				Tags:           tags,
			})
			for _, jobTypes := range tc.daemonJobTypes {
				daemon := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
					OrganizationID: org.ID,
					Tags:           tags,
					JobTypes:       jobTypes,
				})
				// The daemon completed a job recently, so it is making progress.
				dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
					OrganizationID: org.ID,
					WorkerID:       uuid.NullUUID{UUID: daemon.ID, Valid: true},
					StartedAt:      sql.NullTime{Time: now.Add(-10 * time.Minute), Valid: true},
					CompletedAt:    sql.NullTime{Time: now.Add(-5 * time.Minute), Valid: true},
				})
			}

			ctx := testutil.Context(t, testutil.WaitShort)
			jobs, err := db.GetProvisionerJobsToBeReaped(ctx, database.GetProvisionerJobsToBeReapedParams{
				PendingSince:             now.Add(-30 * time.Minute),
				ProvisionerSeenSince:     now.Add(-3 * time.Minute),
				ProvisionerProgressSince: now.Add(-15 * time.Minute),
				HungSince:                now.Add(-5 * time.Minute),
				MaxJobs:                  10,
			})
			require.NoError(t, err)

			reaped := make([]uuid.UUID, 0, len(jobs))
			for _, job := range jobs {
				reaped = append(reaped, job.ID)
			}
			want := []uuid.UUID{}
			if tc.wantFoundationBuildReaped {
				want = append(want, foundationBuild.ID)
			}
			if tc.wantWorkspaceBuildReaped {
				want = append(want, workspaceBuild.ID)
			}
			require.ElementsMatch(t, want, reaped)
		})
	}
}

// TestDefaultProvisionerDaemonJobTypes tests that a daemon that declares no
// job types accepts the ones that a daemon row written without job types
// holds, in the same order. The queue position query compares the lists as
// arrays.
func TestDefaultProvisionerDaemonJobTypes(t *testing.T) {
	t.Parallel()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	daemon := dbgen.ProvisionerDaemon(t, db, database.ProvisionerDaemon{
		JobTypes: []database.ProvisionerJobType{database.ProvisionerJobTypeFoundationBuild},
	})

	_, err := sqlDB.ExecContext(ctx, `UPDATE provisioner_daemons SET job_types = DEFAULT WHERE id = $1`, daemon.ID)
	require.NoError(t, err)

	daemons, err := db.GetProvisionerDaemons(ctx)
	require.NoError(t, err)
	index := slices.IndexFunc(daemons, func(d database.ProvisionerDaemon) bool { return d.ID == daemon.ID })
	require.NotEqual(t, -1, index)
	require.Equal(t, database.DefaultProvisionerDaemonJobTypes(), daemons[index].JobTypes)
}

func TestGroupRemovalTrigger(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)

	orgA := dbgen.Organization(t, db, database.Organization{})
	_, err := db.InsertAllUsersGroup(context.Background(), orgA.ID)
	require.NoError(t, err)

	orgB := dbgen.Organization(t, db, database.Organization{})
	_, err = db.InsertAllUsersGroup(context.Background(), orgB.ID)
	require.NoError(t, err)

	orgs := []database.Organization{orgA, orgB}

	user := dbgen.User(t, db, database.User{})
	extra := dbgen.User(t, db, database.User{})
	users := []database.User{user, extra}

	groupA1 := dbgen.Group(t, db, database.Group{
		OrganizationID: orgA.ID,
	})
	groupA2 := dbgen.Group(t, db, database.Group{
		OrganizationID: orgA.ID,
	})

	groupB1 := dbgen.Group(t, db, database.Group{
		OrganizationID: orgB.ID,
	})
	groupB2 := dbgen.Group(t, db, database.Group{
		OrganizationID: orgB.ID,
	})

	groups := []database.Group{groupA1, groupA2, groupB1, groupB2}

	// Add users to all organizations
	for _, u := range users {
		for _, o := range orgs {
			dbgen.OrganizationMember(t, db, database.OrganizationMember{
				OrganizationID: o.ID,
				UserID:         u.ID,
			})
		}
	}

	// Add users to all groups
	for _, u := range users {
		for _, g := range groups {
			dbgen.GroupMember(t, db, database.GroupMemberTable{
				GroupID: g.ID,
				UserID:  u.ID,
			})
		}
	}

	// Verify user is in all groups
	ctx := testutil.Context(t, testutil.WaitLong)
	onlyGroupIDs := func(row database.GetGroupsRow) uuid.UUID {
		return row.Group.ID
	}
	userGroups, err := db.GetGroups(ctx, database.GetGroupsParams{
		HasMemberID: user.ID,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{
		orgA.ID, orgB.ID, // Everyone groups
		groupA1.ID, groupA2.ID, groupB1.ID, groupB2.ID, // Org groups
	}, slice.List(userGroups, onlyGroupIDs))

	// Remove the user from org A
	err = db.DeleteOrganizationMember(ctx, database.DeleteOrganizationMemberParams{
		OrganizationID: orgA.ID,
		UserID:         user.ID,
	})
	require.NoError(t, err)

	// Verify user is no longer in org A groups
	userGroups, err = db.GetGroups(ctx, database.GetGroupsParams{
		HasMemberID: user.ID,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{
		orgB.ID,                // Everyone group
		groupB1.ID, groupB2.ID, // Org groups
	}, slice.List(userGroups, onlyGroupIDs))

	// Verify extra user is unchanged
	extraUserGroups, err := db.GetGroups(ctx, database.GetGroupsParams{
		HasMemberID: extra.ID,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{
		orgA.ID, orgB.ID, // Everyone groups
		groupA1.ID, groupA2.ID, groupB1.ID, groupB2.ID, // Org groups
	}, slice.List(extraUserGroups, onlyGroupIDs))
}

func TestGetUserStatusCounts(t *testing.T) {
	t.Parallel()

	// Every leaf subtest runs in its own rolled-back transaction, so one
	// database serves the whole timezone x date matrix.
	store, _ := dbtestutil.NewDB(t)

	type testCase struct {
		timezone    string
		location    *time.Location
		reportFrom  time.Time
		reportUntil time.Time
	}
	testCases := []testCase{}

	// GetUserStatusCounts is sensitive to DST transitions, because it generates timestamps exactly
	// one day apart from one another, and specific days can have varying lengths depending on the timezone.
	// Therefore, we test with a variety of timezones.
	timezones := []string{
		"America/St_Johns",
		"Africa/Johannesburg",
		"America/New_York",
		"Europe/London",
		"Asia/Tokyo",
		"Australia/Sydney",
	}

	// assemble test cases
	for _, tz := range timezones {
		location, err := time.LoadLocation(tz)
		if err != nil {
			t.Fatalf("failed to load location: %v", err)
		}

		// Testing based on the current system date will flake due to DST transitions.
		// Instead, we test with a fixed range of dates that is large enough to span multiple DST transitions.
		startOfTestDateRange := time.Date(2025, 1, 1, 0, 0, 0, 0, location)
		endOfTestDateRange := time.Date(2026, 1, 1, 0, 0, 0, 0, location)
		// To keep the number of test cases manageable given the large date range,
		// we test with a suitable large interval. This interval is also the length of each report.
		// this ensures we have full coverage of the date range.
		testDateRangeInterval := 60

		for reportFrom := startOfTestDateRange; !reportFrom.After(endOfTestDateRange); reportFrom = reportFrom.AddDate(0, 0, testDateRangeInterval) {
			testCases = append(testCases, testCase{
				timezone:    tz,
				location:    location,
				reportFrom:  dbtime.Time(reportFrom),
				reportUntil: dbtime.Time(reportFrom.AddDate(0, 0, testDateRangeInterval)),
			})
		}
	}

	for _, tc := range testCases {
		t.Run(fmt.Sprintf("%s/%s", tc.timezone, tc.reportUntil.Format("2006-01-02T15:04:05Z")), func(t *testing.T) {
			t.Parallel()

			userCreatedAt := tc.reportUntil.AddDate(0, 0, -60)
			firstStatusChange := userCreatedAt.AddDate(0, 0, 29)
			secondStatusChange := firstStatusChange.AddDate(0, 0, 29)

			t.Run("No Users", func(t *testing.T) {
				t.Parallel()
				db := dbtestutil.StartRolledBackTx(t, store)
				ctx := testutil.Context(t, testutil.WaitShort)

				counts, err := db.GetUserStatusCounts(ctx, database.GetUserStatusCountsParams{
					Tz:        tc.timezone,
					StartTime: tc.reportFrom,
					EndTime:   tc.reportUntil,
				})
				require.NoError(t, err)
				require.Empty(t, counts, "should return no results when there are no users")
			})

			t.Run("One User/Creation Only", func(t *testing.T) {
				t.Parallel()

				subTestCases := []struct {
					name   string
					status database.UserStatus
				}{
					{
						name:   "Active Only",
						status: database.UserStatusActive,
					},
					{
						name:   "Dormant Only",
						status: database.UserStatusDormant,
					},
					{
						name:   "Suspended Only",
						status: database.UserStatusSuspended,
					},
				}

				for _, stc := range subTestCases {
					t.Run(stc.name, func(t *testing.T) {
						t.Parallel()
						db := dbtestutil.StartRolledBackTx(t, store)
						ctx := testutil.Context(t, testutil.WaitShort)

						dbgen.User(t, db, database.User{
							Status:    stc.status,
							CreatedAt: userCreatedAt,
							UpdatedAt: userCreatedAt,
						})

						startTime := dbtime.StartOfDay(userCreatedAt)
						endTime := dbtime.StartOfDay(tc.reportUntil)
						userStatusChanges, err := db.GetUserStatusCounts(ctx, database.GetUserStatusCountsParams{
							Tz:        tc.timezone,
							StartTime: startTime,
							EndTime:   endTime,
						})
						require.NoError(t, err)

						numDays := 0
						for d := startTime; !d.After(endTime); d = d.AddDate(0, 0, 1) {
							numDays++
						}
						assert.Len(
							t,
							userStatusChanges,
							numDays,
							"should have 1 entry per day between the start and end time, including the end time",
						)

						for i, row := range userStatusChanges {
							require.Equal(t, stc.status, row.Status, "should have the correct status")

							rowDate := row.Date.In(tc.location)
							expectedDate := dbtime.StartOfDay(userCreatedAt).AddDate(0, 0, i)
							assert.True(
								t,
								rowDate.Equal(expectedDate),
								"expected date %s, but got %s for row %n",
								expectedDate.String(),
								rowDate.String(),
								i,
							)

							if row.Date.Before(userCreatedAt) {
								assert.Equal(t, int64(0), row.Count, "should have 0 users before creation")
							} else {
								assert.Equal(t, int64(1), row.Count, "should have 1 user after creation")
							}
						}
					})
				}
			})

			t.Run("One User/One Transition", func(t *testing.T) {
				t.Parallel()

				subTestCases := []struct {
					name           string
					initialStatus  database.UserStatus
					targetStatus   database.UserStatus
					expectedCounts map[time.Time]map[database.UserStatus]int64
				}{
					{
						name:          "Active to Dormant",
						initialStatus: database.UserStatusActive,
						targetStatus:  database.UserStatusDormant,
						expectedCounts: map[time.Time]map[database.UserStatus]int64{
							userCreatedAt: {
								database.UserStatusActive:  1,
								database.UserStatusDormant: 0,
							},
							firstStatusChange: {
								database.UserStatusDormant: 1,
								database.UserStatusActive:  0,
							},
							tc.reportUntil: {
								database.UserStatusDormant: 1,
								database.UserStatusActive:  0,
							},
						},
					},
					{
						name:          "Active to Suspended",
						initialStatus: database.UserStatusActive,
						targetStatus:  database.UserStatusSuspended,
						expectedCounts: map[time.Time]map[database.UserStatus]int64{
							userCreatedAt: {
								database.UserStatusActive:    1,
								database.UserStatusSuspended: 0,
							},
							firstStatusChange: {
								database.UserStatusSuspended: 1,
								database.UserStatusActive:    0,
							},
							tc.reportUntil: {
								database.UserStatusSuspended: 1,
								database.UserStatusActive:    0,
							},
						},
					},
					{
						name:          "Dormant to Active",
						initialStatus: database.UserStatusDormant,
						targetStatus:  database.UserStatusActive,
						expectedCounts: map[time.Time]map[database.UserStatus]int64{
							userCreatedAt: {
								database.UserStatusDormant: 1,
								database.UserStatusActive:  0,
							},
							firstStatusChange: {
								database.UserStatusActive:  1,
								database.UserStatusDormant: 0,
							},
							tc.reportUntil: {
								database.UserStatusActive:  1,
								database.UserStatusDormant: 0,
							},
						},
					},
					{
						name:          "Dormant to Suspended",
						initialStatus: database.UserStatusDormant,
						targetStatus:  database.UserStatusSuspended,
						expectedCounts: map[time.Time]map[database.UserStatus]int64{
							userCreatedAt: {
								database.UserStatusDormant:   1,
								database.UserStatusSuspended: 0,
							},
							firstStatusChange: {
								database.UserStatusSuspended: 1,
								database.UserStatusDormant:   0,
							},
							tc.reportUntil: {
								database.UserStatusSuspended: 1,
								database.UserStatusDormant:   0,
							},
						},
					},
					{
						name:          "Suspended to Active",
						initialStatus: database.UserStatusSuspended,
						targetStatus:  database.UserStatusActive,
						expectedCounts: map[time.Time]map[database.UserStatus]int64{
							userCreatedAt: {
								database.UserStatusSuspended: 1,
								database.UserStatusActive:    0,
							},
							firstStatusChange: {
								database.UserStatusActive:    1,
								database.UserStatusSuspended: 0,
							},
							tc.reportUntil: {
								database.UserStatusActive:    1,
								database.UserStatusSuspended: 0,
							},
						},
					},
					{
						name:          "Suspended to Dormant",
						initialStatus: database.UserStatusSuspended,
						targetStatus:  database.UserStatusDormant,
						expectedCounts: map[time.Time]map[database.UserStatus]int64{
							userCreatedAt: {
								database.UserStatusSuspended: 1,
								database.UserStatusDormant:   0,
							},
							firstStatusChange: {
								database.UserStatusDormant:   1,
								database.UserStatusSuspended: 0,
							},
							tc.reportUntil: {
								database.UserStatusDormant:   1,
								database.UserStatusSuspended: 0,
							},
						},
					},
				}

				for _, stc := range subTestCases {
					t.Run(stc.name, func(t *testing.T) {
						t.Parallel()
						db := dbtestutil.StartRolledBackTx(t, store)
						ctx := testutil.Context(t, testutil.WaitShort)

						user := dbgen.User(t, db, database.User{
							Status:    stc.initialStatus,
							CreatedAt: userCreatedAt,
							UpdatedAt: userCreatedAt,
						})

						user, err := db.UpdateUserStatus(ctx, database.UpdateUserStatusParams{
							ID:        user.ID,
							Status:    stc.targetStatus,
							UpdatedAt: firstStatusChange,
						})
						require.NoError(t, err)

						userStatusChanges, err := db.GetUserStatusCounts(ctx, database.GetUserStatusCountsParams{
							Tz:        tc.timezone,
							StartTime: dbtime.StartOfDay(userCreatedAt),
							EndTime:   dbtime.StartOfDay(tc.reportUntil),
						})
						require.NoError(t, err)

						for i, row := range userStatusChanges {
							rowDate := row.Date.In(tc.location)
							expectedDate := dbtime.StartOfDay(userCreatedAt).AddDate(0, 0, i/2)
							require.True(
								t,
								rowDate.Equal(expectedDate),
								"expected date %s, but got %s for row %n",
								expectedDate.String(),
								rowDate.String(),
								i,
							)
							switch {
							case row.Date.Before(userCreatedAt):
								require.Equal(t, int64(0), row.Count)
							case row.Date.Before(firstStatusChange):
								switch row.Status {
								case stc.initialStatus:
									require.Equal(t, int64(1), row.Count)
								case stc.targetStatus:
									require.Equal(t, int64(0), row.Count)
								}
							case !row.Date.After(tc.reportUntil):
								switch row.Status {
								case stc.initialStatus:
									require.Equal(t, int64(0), row.Count)
								case stc.targetStatus:
									require.Equal(t, int64(1), row.Count)
								}
							default:
								t.Errorf("date %q beyond expected range end %q", row.Date, tc.reportUntil)
							}
						}
					})
				}
			})

			t.Run("Two Users/One Transition", func(t *testing.T) {
				t.Parallel()

				type transition struct {
					from database.UserStatus
					to   database.UserStatus
				}

				type testCase struct {
					name            string
					user1Transition transition
					user2Transition transition
				}

				subTestCases := []testCase{
					{
						name: "Active->Dormant and Dormant->Suspended",
						user1Transition: transition{
							from: database.UserStatusActive,
							to:   database.UserStatusDormant,
						},
						user2Transition: transition{
							from: database.UserStatusDormant,
							to:   database.UserStatusSuspended,
						},
					},
					{
						name: "Suspended->Active and Active->Dormant",
						user1Transition: transition{
							from: database.UserStatusSuspended,
							to:   database.UserStatusActive,
						},
						user2Transition: transition{
							from: database.UserStatusActive,
							to:   database.UserStatusDormant,
						},
					},
					{
						name: "Dormant->Active and Suspended->Dormant",
						user1Transition: transition{
							from: database.UserStatusDormant,
							to:   database.UserStatusActive,
						},
						user2Transition: transition{
							from: database.UserStatusSuspended,
							to:   database.UserStatusDormant,
						},
					},
					{
						name: "Active->Suspended and Suspended->Active",
						user1Transition: transition{
							from: database.UserStatusActive,
							to:   database.UserStatusSuspended,
						},
						user2Transition: transition{
							from: database.UserStatusSuspended,
							to:   database.UserStatusActive,
						},
					},
					{
						name: "Dormant->Suspended and Dormant->Active",
						user1Transition: transition{
							from: database.UserStatusDormant,
							to:   database.UserStatusSuspended,
						},
						user2Transition: transition{
							from: database.UserStatusDormant,
							to:   database.UserStatusActive,
						},
					},
				}

				for _, stc := range subTestCases {
					t.Run(stc.name, func(t *testing.T) {
						t.Parallel()

						db := dbtestutil.StartRolledBackTx(t, store)
						ctx := testutil.Context(t, testutil.WaitShort)

						user1 := dbgen.User(t, db, database.User{
							Status:    stc.user1Transition.from,
							CreatedAt: userCreatedAt,
							UpdatedAt: userCreatedAt,
						})
						user2 := dbgen.User(t, db, database.User{
							Status:    stc.user2Transition.from,
							CreatedAt: userCreatedAt,
							UpdatedAt: userCreatedAt,
						})

						user1, err := db.UpdateUserStatus(ctx, database.UpdateUserStatusParams{
							ID:        user1.ID,
							Status:    stc.user1Transition.to,
							UpdatedAt: firstStatusChange,
						})
						require.NoError(t, err)

						user2, err = db.UpdateUserStatus(ctx, database.UpdateUserStatusParams{
							ID:        user2.ID,
							Status:    stc.user2Transition.to,
							UpdatedAt: secondStatusChange,
						})
						require.NoError(t, err)

						userStatusChanges, err := db.GetUserStatusCounts(ctx, database.GetUserStatusCountsParams{
							Tz:        tc.timezone,
							StartTime: dbtime.StartOfDay(userCreatedAt),
							EndTime:   dbtime.StartOfDay(tc.reportUntil),
						})
						require.NoError(t, err)
						require.NotEmpty(t, userStatusChanges)
						gotCounts := map[time.Time]map[database.UserStatus]int64{}
						for _, row := range userStatusChanges {
							dateInLocation := row.Date.In(tc.location)
							if gotCounts[dateInLocation] == nil {
								gotCounts[dateInLocation] = map[database.UserStatus]int64{}
							}
							gotCounts[dateInLocation][row.Status] = row.Count
						}

						expectedCounts := map[time.Time]map[database.UserStatus]int64{}
						for d := dbtime.StartOfDay(userCreatedAt); !d.After(dbtime.StartOfDay(tc.reportUntil)); d = d.AddDate(0, 0, 1) {
							expectedCounts[d] = map[database.UserStatus]int64{}

							// Default values
							expectedCounts[d][stc.user1Transition.from] = 0
							expectedCounts[d][stc.user1Transition.to] = 0
							expectedCounts[d][stc.user2Transition.from] = 0
							expectedCounts[d][stc.user2Transition.to] = 0

							// Counted Values
							switch {
							case d.Before(userCreatedAt):
								continue
							case d.Before(firstStatusChange):
								expectedCounts[d][stc.user1Transition.from]++
								expectedCounts[d][stc.user2Transition.from]++
							case d.Before(secondStatusChange):
								expectedCounts[d][stc.user1Transition.to]++
								expectedCounts[d][stc.user2Transition.from]++
							case !d.After(tc.reportUntil):
								expectedCounts[d][stc.user1Transition.to]++
								expectedCounts[d][stc.user2Transition.to]++
							default:
								t.Fatalf("date %q beyond expected range end %q", d, tc.reportUntil)
							}
						}

						require.Equal(t, expectedCounts, gotCounts)
					})
				}
			})

			t.Run("User precedes and survives query range", func(t *testing.T) {
				t.Parallel()
				db := dbtestutil.StartRolledBackTx(t, store)
				ctx := testutil.Context(t, testutil.WaitShort)

				_ = dbgen.User(t, db, database.User{
					Status:    database.UserStatusActive,
					CreatedAt: userCreatedAt,
					UpdatedAt: userCreatedAt,
				})

				userStatusChanges, err := db.GetUserStatusCounts(ctx, database.GetUserStatusCountsParams{
					Tz:        tc.timezone,
					StartTime: dbtime.StartOfDay(userCreatedAt.Add(time.Hour * 24)),
					EndTime:   dbtime.StartOfDay(tc.reportUntil),
				})
				require.NoError(t, err)

				for i, row := range userStatusChanges {
					require.True(
						t,
						row.Date.In(tc.location).Equal(dbtime.StartOfDay(userCreatedAt).AddDate(0, 0, 1+i)),
						"expected date %s, but got %s for row %n",
						dbtime.StartOfDay(userCreatedAt).AddDate(0, 0, 1+i),
						row.Date.In(tc.location).String(),
						i,
					)
					require.Equal(t, database.UserStatusActive, row.Status)
					require.Equal(t, int64(1), row.Count)
				}
			})

			t.Run("User deleted before query range", func(t *testing.T) {
				t.Parallel()
				db := dbtestutil.StartRolledBackTx(t, store)
				ctx := testutil.Context(t, testutil.WaitShort)

				user := dbgen.User(t, db, database.User{
					Status:    database.UserStatusActive,
					CreatedAt: userCreatedAt,
					UpdatedAt: userCreatedAt,
				})

				// The deletion trigger records users.updated_at as deleted_at.
				_, err := db.UpdateUserStatus(ctx, database.UpdateUserStatusParams{
					ID:        user.ID,
					Status:    user.Status,
					UpdatedAt: tc.reportUntil,
				})
				require.NoError(t, err)
				err = db.UpdateUserDeletedByID(ctx, user.ID)
				require.NoError(t, err)

				userStatusChanges, err := db.GetUserStatusCounts(ctx, database.GetUserStatusCountsParams{
					Tz:        tc.timezone,
					StartTime: tc.reportUntil.Add(time.Hour * 24),
					EndTime:   tc.reportUntil.Add(time.Hour * 48),
				})
				require.NoError(t, err)
				require.Empty(t, userStatusChanges)
			})

			t.Run("User deleted during query range", func(t *testing.T) {
				t.Parallel()

				db := dbtestutil.StartRolledBackTx(t, store)
				ctx := testutil.Context(t, testutil.WaitShort)

				user := dbgen.User(t, db, database.User{
					Status:    database.UserStatusActive,
					CreatedAt: userCreatedAt,
					UpdatedAt: userCreatedAt,
				})

				// The deletion trigger records users.updated_at as deleted_at.
				_, err := db.UpdateUserStatus(ctx, database.UpdateUserStatusParams{
					ID:        user.ID,
					Status:    user.Status,
					UpdatedAt: tc.reportUntil,
				})
				require.NoError(t, err)
				err = db.UpdateUserDeletedByID(ctx, user.ID)
				require.NoError(t, err)

				userStatusChanges, err := db.GetUserStatusCounts(ctx, database.GetUserStatusCountsParams{
					Tz:        tc.timezone,
					StartTime: dbtime.StartOfDay(userCreatedAt),
					EndTime:   dbtime.StartOfDay(tc.reportUntil.Add(time.Hour * 24)),
				})
				require.NoError(t, err)
				for i, row := range userStatusChanges {
					row.Date = row.Date.In(tc.location)
					userStatusChanges[i] = row
					target := dbtime.StartOfDay(userCreatedAt).AddDate(0, 0, i)
					assert.True(
						t,
						row.Date.Equal(target),
						"expected date %s, but got %s for row %n",
						target.String(),
						row.Date.String(),
						i,
					)
					require.Equal(t, database.UserStatusActive, row.Status)
					switch {
					case row.Date.Before(userCreatedAt):
						require.Equal(t, int64(0), row.Count)
					case !row.Date.Before(tc.reportUntil):
						// On or after the deletion date, the user should not be counted.
						require.Equal(t, int64(0), row.Count)
					default:
						require.Equal(t, int64(1), row.Count)
					}
				}
			})
		})
	}
}

func TestGetChatOrganizationModelOverridesByContext(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	availableOrg := dbgen.Organization(t, db, database.Organization{})
	availableModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "bulk-available-" + uuid.NewString(),
		Enabled:        true,
		OrganizationID: availableOrg.ID,
	})
	require.NoError(t, db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID: availableOrg.ID,
		Context:        "general",
		ModelConfigID:  availableModel.ID,
	}))

	// An override referencing a disabled model reports the model unavailable.
	// dbgen coerces Enabled=false to true, so disable it after insertion.
	disabledOrg := dbgen.Organization(t, db, database.Organization{})
	disabledModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "bulk-disabled-" + uuid.NewString(),
		OrganizationID: disabledOrg.ID,
	})
	_, err := db.UpdateChatModelConfig(ctx, database.UpdateChatModelConfigParams{
		ID:                   disabledModel.ID,
		Model:                disabledModel.Model,
		DisplayName:          disabledModel.DisplayName,
		Enabled:              false,
		IsDefault:            disabledModel.IsDefault,
		ContextLimit:         disabledModel.ContextLimit,
		CompressionThreshold: disabledModel.CompressionThreshold,
		Options:              disabledModel.Options,
		AIProviderID:         disabledModel.AIProviderID,
	})
	require.NoError(t, err)
	require.NoError(t, db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID: disabledOrg.ID,
		Context:        "general",
		ModelConfigID:  disabledModel.ID,
	}))

	// Deleted organizations are excluded from the bulk read.
	deletedOrg := dbgen.Organization(t, db, database.Organization{})
	deletedOrgModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "bulk-deleted-org-" + uuid.NewString(),
		Enabled:        true,
		OrganizationID: deletedOrg.ID,
	})
	require.NoError(t, db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID: deletedOrg.ID,
		Context:        "general",
		ModelConfigID:  deletedOrgModel.ID,
	}))
	require.NoError(t, db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
		ID:        deletedOrg.ID,
		UpdatedAt: dbtime.Now(),
	}))

	rows, err := db.GetChatOrganizationModelOverridesByContext(ctx, "general")
	require.NoError(t, err)
	require.Len(t, rows, 2)
	byOrg := make(map[uuid.UUID]database.GetChatOrganizationModelOverridesByContextRow, len(rows))
	for _, row := range rows {
		byOrg[row.OrganizationID] = row
	}
	available := byOrg[availableOrg.ID]
	require.True(t, available.ModelAvailable)
	require.Equal(t, availableModel.Model, available.Model)
	require.NotEmpty(t, available.ProviderType)
	unavailable := byOrg[disabledOrg.ID]
	require.False(t, unavailable.ModelAvailable)
	require.Empty(t, unavailable.Model)

	otherContext, err := db.GetChatOrganizationModelOverridesByContext(ctx, "advisor")
	require.NoError(t, err)
	require.Empty(t, otherContext)
}

func TestOrganizationDeleteTrigger(t *testing.T) {
	t.Parallel()

	t.Run("WorkspaceExists", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)

		orgA := dbfake.Organization(t, db).Do()

		user := dbgen.User(t, db, database.User{})

		dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OrganizationID: orgA.Org.ID,
			OwnerID:        user.ID,
		}).Do()

		ctx := testutil.Context(t, testutil.WaitShort)
		err := db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgA.Org.ID,
		})
		require.Error(t, err)
		// cannot delete organization: organization has 1 workspaces and 1 templates that must be deleted first
		require.ErrorContains(t, err, "cannot delete organization")
		require.ErrorContains(t, err, "has 1 workspaces")
		require.ErrorContains(t, err, "1 templates")
	})

	t.Run("TemplateExists", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)

		orgA := dbfake.Organization(t, db).Do()

		user := dbgen.User(t, db, database.User{})

		dbgen.Template(t, db, database.Template{
			OrganizationID: orgA.Org.ID,
			CreatedBy:      user.ID,
		})

		ctx := testutil.Context(t, testutil.WaitShort)
		err := db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgA.Org.ID,
		})
		require.Error(t, err)
		// cannot delete organization: organization has 0 workspaces and 1 templates that must be deleted first
		require.ErrorContains(t, err, "cannot delete organization")
		require.ErrorContains(t, err, "1 templates")
	})

	t.Run("FoundationExists", func(t *testing.T) {
		t.Parallel()
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)

		orgA := dbfake.Organization(t, db).Do()

		user := dbgen.User(t, db, database.User{})

		ctx := testutil.Context(t, testutil.WaitShort)
		foundationID := uuid.New()
		_, err := sqlDB.ExecContext(ctx,
			`INSERT INTO foundations (id, organization_id, name, created_by, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $5)`,
			foundationID, orgA.Org.ID, testutil.GetRandomName(t), user.ID, dbtime.Now(),
		)
		require.NoError(t, err)

		err = db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgA.Org.ID,
		})
		require.Error(t, err)
		// cannot delete organization: organization has 1 foundations that must be deleted first
		require.ErrorContains(t, err, "cannot delete organization")
		require.ErrorContains(t, err, "1 foundations")

		// A foundation in another organization does not block the deletion.
		orgB := dbfake.Organization(t, db).Do()
		err = db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgB.Org.ID,
		})
		require.NoError(t, err)

		// A deleted foundation does not block the deletion.
		_, err = sqlDB.ExecContext(ctx, `UPDATE foundations SET deleted = true WHERE id = $1`, foundationID)
		require.NoError(t, err)
		err = db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgA.Org.ID,
		})
		require.NoError(t, err)
	})

	t.Run("ProvisionerKeyExists", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)

		orgA := dbfake.Organization(t, db).Do()

		dbgen.ProvisionerKey(t, db, database.ProvisionerKey{
			OrganizationID: orgA.Org.ID,
		})

		ctx := testutil.Context(t, testutil.WaitShort)
		err := db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgA.Org.ID,
		})
		require.Error(t, err)
		// cannot delete organization: organization has 1 provisioner keys that must be deleted first
		require.ErrorContains(t, err, "cannot delete organization")
		require.ErrorContains(t, err, "1 provisioner keys")
	})

	t.Run("GroupExists", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)

		orgA := dbfake.Organization(t, db).Do()

		dbgen.Group(t, db, database.Group{
			OrganizationID: orgA.Org.ID,
		})

		ctx := testutil.Context(t, testutil.WaitShort)
		err := db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgA.Org.ID,
		})
		require.Error(t, err)
		// cannot delete organization: organization has 1 groups that must be deleted first
		require.ErrorContains(t, err, "cannot delete organization")
		require.ErrorContains(t, err, "has 1 groups")
	})

	t.Run("MemberExists", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)

		orgA := dbfake.Organization(t, db).Do()

		userA := dbgen.User(t, db, database.User{})
		userB := dbgen.User(t, db, database.User{})

		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: orgA.Org.ID,
			UserID:         userA.ID,
		})

		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: orgA.Org.ID,
			UserID:         userB.ID,
		})

		ctx := testutil.Context(t, testutil.WaitShort)
		err := db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgA.Org.ID,
		})
		require.Error(t, err)
		// cannot delete organization: organization has 1 members that must be deleted first
		require.ErrorContains(t, err, "cannot delete organization")
		require.ErrorContains(t, err, "has 1 members")
	})

	t.Run("UserDeletedButNotRemovedFromOrg", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)

		orgA := dbfake.Organization(t, db).Do()

		userA := dbgen.User(t, db, database.User{})
		userB := dbgen.User(t, db, database.User{})
		userC := dbgen.User(t, db, database.User{})

		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: orgA.Org.ID,
			UserID:         userA.ID,
		})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: orgA.Org.ID,
			UserID:         userB.ID,
		})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: orgA.Org.ID,
			UserID:         userC.ID,
		})

		// Delete one of the users but don't remove them from the org
		ctx := testutil.Context(t, testutil.WaitShort)
		db.UpdateUserDeletedByID(ctx, userB.ID)

		err := db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
			UpdatedAt: dbtime.Now(),
			ID:        orgA.Org.ID,
		})
		require.Error(t, err)
		// cannot delete organization: organization has 1 members that must be deleted first
		require.ErrorContains(t, err, "cannot delete organization")
		require.ErrorContains(t, err, "has 1 members")
	})
}

type templateVersionWithPreset struct {
	database.TemplateVersion
	preset database.TemplateVersionPreset
}

func createTemplate(t *testing.T, db database.Store, orgID uuid.UUID, userID uuid.UUID) database.Template {
	// create template
	tmpl := dbgen.Template(t, db, database.Template{
		OrganizationID:  orgID,
		CreatedBy:       userID,
		ActiveVersionID: uuid.New(),
	})

	return tmpl
}

type tmplVersionOpts struct {
	DesiredInstances int32
}

func createTmplVersionAndPreset(
	t *testing.T,
	db database.Store,
	tmpl database.Template,
	versionID uuid.UUID,
	now time.Time,
	opts *tmplVersionOpts,
) templateVersionWithPreset {
	// Create template version with corresponding preset and preset prebuild
	tmplVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		ID: versionID,
		TemplateID: uuid.NullUUID{
			UUID:  tmpl.ID,
			Valid: true,
		},
		OrganizationID: tmpl.OrganizationID,
		CreatedAt:      now,
		UpdatedAt:      now,
		CreatedBy:      tmpl.CreatedBy,
	})
	desiredInstances := int32(1)
	if opts != nil {
		desiredInstances = opts.DesiredInstances
	}
	preset := dbgen.Preset(t, db, database.InsertPresetParams{
		TemplateVersionID: tmplVersion.ID,
		Name:              "preset",
		DesiredInstances: sql.NullInt32{
			Int32: desiredInstances,
			Valid: true,
		},
	})

	return templateVersionWithPreset{
		TemplateVersion: tmplVersion,
		preset:          preset,
	}
}

type createPrebuiltWorkspaceOpts struct {
	failedJob      bool
	succeededJob   bool
	createdAt      time.Time
	readyAgents    int
	notReadyAgents int
}

func createPrebuiltWorkspace(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	tmpl database.Template,
	extTmplVersion templateVersionWithPreset,
	orgID uuid.UUID,
	now time.Time,
	opts *createPrebuiltWorkspaceOpts,
) {
	// Create job with corresponding resource and agent
	jobError := sql.NullString{}
	if opts != nil && opts.failedJob {
		jobError = sql.NullString{String: "failed", Valid: true}
	}
	var jobStartedAt, jobCompletedAt sql.NullTime
	if opts != nil && opts.succeededJob {
		jobStartedAt = sql.NullTime{Time: now.Add(-1 * time.Minute), Valid: true}
		jobCompletedAt = sql.NullTime{Time: now, Valid: true}
	}
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		OrganizationID: orgID,

		CreatedAt:   now.Add(-1 * time.Minute),
		StartedAt:   jobStartedAt,
		CompletedAt: jobCompletedAt,
		Error:       jobError,
	})

	// create ready agents
	readyAgents := 0
	if opts != nil {
		readyAgents = opts.readyAgents
	}
	for i := 0; i < readyAgents; i++ {
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job.ID,
		})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource.ID,
		})
		err := db.UpdateWorkspaceAgentLifecycleStateByID(ctx, database.UpdateWorkspaceAgentLifecycleStateByIDParams{
			ID:             agent.ID,
			LifecycleState: database.WorkspaceAgentLifecycleStateReady,
		})
		require.NoError(t, err)
	}

	// create not ready agents
	notReadyAgents := 1
	if opts != nil {
		notReadyAgents = opts.notReadyAgents
	}
	for i := 0; i < notReadyAgents; i++ {
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job.ID,
		})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource.ID,
		})
		err := db.UpdateWorkspaceAgentLifecycleStateByID(ctx, database.UpdateWorkspaceAgentLifecycleStateByIDParams{
			ID:             agent.ID,
			LifecycleState: database.WorkspaceAgentLifecycleStateCreated,
		})
		require.NoError(t, err)
	}

	// Create corresponding workspace and workspace build
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OwnerID:        uuid.MustParse("c42fdf75-3097-471c-8c33-fb52454d81c0"),
		OrganizationID: tmpl.OrganizationID,
		TemplateID:     tmpl.ID,
	})
	createdAt := now
	if opts != nil {
		createdAt = opts.createdAt
	}
	dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		CreatedAt:         createdAt,
		WorkspaceID:       workspace.ID,
		TemplateVersionID: extTmplVersion.ID,
		BuildNumber:       1,
		Transition:        database.WorkspaceTransitionStart,
		InitiatorID:       tmpl.CreatedBy,
		JobID:             job.ID,
		TemplateVersionPresetID: uuid.NullUUID{
			UUID:  extTmplVersion.preset.ID,
			Valid: true,
		},
	})
}

func TestWorkspacePrebuildsView(t *testing.T) {
	t.Parallel()

	now := dbtime.Now()
	orgID := uuid.New()
	userID := uuid.New()

	type workspacePrebuild struct {
		ID              uuid.UUID
		Name            string
		CreatedAt       time.Time
		Ready           bool
		CurrentPresetID uuid.UUID
	}
	getWorkspacePrebuilds := func(sqlDB *sql.DB) []*workspacePrebuild {
		rows, err := sqlDB.Query("SELECT id, name, created_at, ready, current_preset_id FROM workspace_prebuilds")
		require.NoError(t, err)
		defer rows.Close()

		workspacePrebuilds := make([]*workspacePrebuild, 0)
		for rows.Next() {
			var wp workspacePrebuild
			err := rows.Scan(&wp.ID, &wp.Name, &wp.CreatedAt, &wp.Ready, &wp.CurrentPresetID)
			require.NoError(t, err)

			workspacePrebuilds = append(workspacePrebuilds, &wp)
		}

		return workspacePrebuilds
	}

	testCases := []struct {
		name           string
		readyAgents    int
		notReadyAgents int
		expectReady    bool
	}{
		{
			name:           "one ready agent",
			readyAgents:    1,
			notReadyAgents: 0,
			expectReady:    true,
		},
		{
			name:           "one not ready agent",
			readyAgents:    0,
			notReadyAgents: 1,
			expectReady:    false,
		},
		{
			name:           "one ready, one not ready",
			readyAgents:    1,
			notReadyAgents: 1,
			expectReady:    false,
		},
		{
			name:           "both ready",
			readyAgents:    2,
			notReadyAgents: 0,
			expectReady:    true,
		},
		{
			name:           "five ready, one not ready",
			readyAgents:    5,
			notReadyAgents: 1,
			expectReady:    false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			sqlDB := testSQLDB(t)
			err := migrations.Up(sqlDB)
			require.NoError(t, err)
			db := database.New(sqlDB)

			ctx := testutil.Context(t, testutil.WaitShort)

			dbgen.Organization(t, db, database.Organization{
				ID: orgID,
			})
			dbgen.User(t, db, database.User{
				ID: userID,
			})

			tmpl := createTemplate(t, db, orgID, userID)
			tmplV1 := createTmplVersionAndPreset(t, db, tmpl, tmpl.ActiveVersionID, now, nil)
			createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
				readyAgents:    tc.readyAgents,
				notReadyAgents: tc.notReadyAgents,
			})

			workspacePrebuilds := getWorkspacePrebuilds(sqlDB)
			require.Len(t, workspacePrebuilds, 1)
			require.Equal(t, tc.expectReady, workspacePrebuilds[0].Ready)
		})
	}
}

// claimTestPreset is a template whose active version has a preset, for testing
// ClaimPrebuiltWorkspace.
type claimTestPreset struct {
	sqlDB   *sql.DB
	db      database.Store
	orgID   uuid.UUID
	tmpl    database.Template
	version templateVersionWithPreset
}

func newClaimTestPreset(t *testing.T) claimTestPreset {
	t.Helper()
	sqlDB := testSQLDB(t)
	require.NoError(t, migrations.Up(sqlDB))
	db := database.New(sqlDB)
	orgID, adminID := uuid.New(), uuid.New()
	dbgen.Organization(t, db, database.Organization{ID: orgID})
	dbgen.User(t, db, database.User{ID: adminID})
	tmpl := createTemplate(t, db, orgID, adminID)
	version := createTmplVersionAndPreset(t, db, tmpl, tmpl.ActiveVersionID, dbtime.Now(), nil)
	return claimTestPreset{sqlDB: sqlDB, db: db, orgID: orgID, tmpl: tmpl, version: version}
}

// claimTestBuild is a workspace build whose agents share one resource.
type claimTestBuild struct {
	transition database.WorkspaceTransition
	succeeded  bool
	versionID  uuid.UUID
	presetID   uuid.UUID
	agents     []database.WorkspaceAgentLifecycleState
	// agentsDeleted marks all of the build's agents deleted.
	agentsDeleted bool
}

// readyBuild returns a succeeded start of the active version with one ready agent.
func (p claimTestPreset) readyBuild() claimTestBuild {
	return claimTestBuild{
		transition: database.WorkspaceTransitionStart,
		succeeded:  true,
		versionID:  p.version.ID,
		presetID:   p.version.preset.ID,
		agents:     []database.WorkspaceAgentLifecycleState{database.WorkspaceAgentLifecycleStateReady},
	}
}

// addWorkspace creates a workspace with the given builds. The prebuilds user
// owns it unless ws sets an owner.
func (p claimTestPreset) addWorkspace(ctx context.Context, t *testing.T, ws database.WorkspaceTable, builds ...claimTestBuild) uuid.UUID {
	t.Helper()
	if ws.OwnerID == uuid.Nil {
		ws.OwnerID = database.PrebuildsSystemUserID
	}
	if ws.TemplateID == uuid.Nil {
		ws.TemplateID = p.tmpl.ID
	}
	ws.OrganizationID = p.orgID
	workspace := dbgen.Workspace(t, p.db, ws)
	for i, b := range builds {
		job := dbgen.ProvisionerJob(t, p.db, nil, database.ProvisionerJob{OrganizationID: p.orgID, InitiatorID: database.PrebuildsSystemUserID})
		if b.succeeded {
			_, err := p.sqlDB.ExecContext(ctx, "UPDATE provisioner_jobs SET started_at = now(), completed_at = now() WHERE id = $1", job.ID)
			require.NoError(t, err)
		}
		if len(b.agents) > 0 {
			resource := dbgen.WorkspaceResource(t, p.db, database.WorkspaceResource{JobID: job.ID})
			for _, state := range b.agents {
				agent := dbgen.WorkspaceAgent(t, p.db, database.WorkspaceAgent{ResourceID: resource.ID})
				require.NoError(t, p.db.UpdateWorkspaceAgentLifecycleStateByID(ctx, database.UpdateWorkspaceAgentLifecycleStateByIDParams{
					ID:             agent.ID,
					LifecycleState: state,
				}))
				if b.agentsDeleted {
					_, err := p.sqlDB.ExecContext(ctx, "UPDATE workspace_agents SET deleted = true WHERE id = $1", agent.ID)
					require.NoError(t, err)
				}
			}
		}
		dbgen.WorkspaceBuild(t, p.db, database.WorkspaceBuild{
			WorkspaceID:             workspace.ID,
			TemplateVersionID:       b.versionID,
			BuildNumber:             int32(i + 1), //nolint:gosec // Tests use a handful of builds.
			Transition:              b.transition,
			InitiatorID:             database.PrebuildsSystemUserID,
			JobID:                   job.ID,
			TemplateVersionPresetID: uuid.NullUUID{UUID: b.presetID, Valid: b.presetID != uuid.Nil},
		})
	}
	return workspace.ID
}

// addReadyPrebuilds creates n claimable prebuilds and returns their IDs, oldest first.
func (p claimTestPreset) addReadyPrebuilds(ctx context.Context, t *testing.T, n int) []uuid.UUID {
	t.Helper()
	ids := make([]uuid.UUID, n)
	now := dbtime.Now()
	for i := range n {
		ids[i] = p.addWorkspace(ctx, t, database.WorkspaceTable{CreatedAt: now.Add(time.Duration(i) * time.Second)}, p.readyBuild())
	}
	return ids
}

func (claimTestPreset) claim(ctx context.Context, store database.Store, presetID, userID uuid.UUID) (uuid.UUID, error) {
	row, err := store.ClaimPrebuiltWorkspace(ctx, database.ClaimPrebuiltWorkspaceParams{
		NewUserID: userID,
		NewName:   "claimed-" + uuid.NewString()[:8],
		Now:       dbtime.Now(),
		PresetID:  presetID,
	})
	return row.ID, err
}

// holdClaim claims a prebuild in a transaction that stays open until release
// is called or the test ends.
func (p claimTestPreset) holdClaim(ctx context.Context, t *testing.T, userID uuid.UUID) (id uuid.UUID, release func()) {
	t.Helper()
	claimed := make(chan uuid.UUID, 1)
	releaseCh := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- p.db.InTx(func(tx database.Store) error {
			id, err := p.claim(ctx, tx, p.version.preset.ID, userID)
			claimed <- id
			<-releaseCh
			return err
		}, nil)
	}()
	var once sync.Once
	release = func() {
		once.Do(func() {
			close(releaseCh)
			assert.NoError(t, testutil.TryReceive(ctx, t, done))
		})
	}
	t.Cleanup(release)
	id = testutil.TryReceive(ctx, t, claimed)
	require.NotEqual(t, uuid.Nil, id, "held claim failed")
	return id, release
}

// TestClaimPrebuiltWorkspaceConcurrent checks that claims racing an open claim
// skip its locked prebuild without waiting, and that claims take the oldest
// prebuild first.
func TestClaimPrebuiltWorkspaceConcurrent(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	p := newClaimTestPreset(t)
	ids := p.addReadyPrebuilds(ctx, t, 2)
	userA := dbgen.User(t, p.db, database.User{})
	userB := dbgen.User(t, p.db, database.User{})

	idA, release := p.holdClaim(ctx, t, userA.ID)
	require.Equal(t, ids[0], idA, "a claim must take the oldest prebuild")

	// Each claim must return while claim A still holds its lock.
	claimWithoutWaiting := func(userID uuid.UUID) (uuid.UUID, error) {
		type result struct {
			id  uuid.UUID
			err error
		}
		ch := make(chan result, 1)
		go func() {
			id, err := p.claim(ctx, p.db, p.version.preset.ID, userID)
			ch <- result{id, err}
		}()
		res := testutil.TryReceive(testutil.Context(t, testutil.WaitShort), t, ch)
		return res.id, res.err
	}
	idB, err := claimWithoutWaiting(userB.ID)
	require.NoError(t, err)
	require.Equal(t, ids[1], idB)
	_, err = claimWithoutWaiting(userB.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	release()
	for id, owner := range map[uuid.UUID]uuid.UUID{idA: userA.ID, idB: userB.ID} {
		ws, err := p.db.GetWorkspaceByID(ctx, id)
		require.NoError(t, err)
		require.Equal(t, owner, ws.OwnerID)
	}
}

// TestClaimPrebuiltWorkspaceClaimsOne guards against one claim taking two
// prebuilds. With w.id IN (...) and statistics from when only one prebuild
// existed, Postgres reran the SKIP LOCKED subquery per workspace row, and the
// rerun returned a second prebuild that the scan reached later.
func TestClaimPrebuiltWorkspaceClaimsOne(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	p := newClaimTestPreset(t)
	p.addReadyPrebuilds(ctx, t, 1)
	_, err := p.sqlDB.ExecContext(ctx, "ANALYZE")
	require.NoError(t, err)
	// Newer, so the claim takes the first prebuild and the scan reaches this one after it.
	p.addWorkspace(ctx, t, database.WorkspaceTable{CreatedAt: dbtime.Now().Add(time.Hour)}, p.readyBuild())

	user := dbgen.User(t, p.db, database.User{})
	_, err = p.claim(ctx, p.db, p.version.preset.ID, user.ID)
	require.NoError(t, err)
	var owned int
	require.NoError(t, p.sqlDB.QueryRowContext(ctx, "SELECT count(*) FROM workspaces WHERE owner_id = $1", user.ID).Scan(&owned))
	require.Equal(t, 1, owned)
}

// TestClaimPrebuiltWorkspaceEligibilityMatchesView checks that the claim query,
// which repeats the workspace_prebuilds logic per workspace, claims exactly the
// prebuilds that the view reports as ready.
func TestClaimPrebuiltWorkspaceEligibilityMatchesView(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	p := newClaimTestPreset(t)
	preset := p.version.preset.ID
	otherPreset := dbgen.Preset(t, p.db, database.InsertPresetParams{TemplateVersionID: p.version.ID, Name: "other"})
	inactive := createTmplVersionAndPreset(t, p.db, p.tmpl, uuid.New(), dbtime.Now(), nil)
	deletedTmpl := createTemplate(t, p.db, p.orgID, p.tmpl.CreatedBy)
	deletedTmplVersion := createTmplVersionAndPreset(t, p.db, deletedTmpl, deletedTmpl.ActiveVersionID, dbtime.Now(), nil)
	_, err := p.sqlDB.ExecContext(ctx, "UPDATE templates SET deleted = true WHERE id = $1", deletedTmpl.ID)
	require.NoError(t, err)
	user := dbgen.User(t, p.db, database.User{})

	ready := p.readyBuild()
	build := func(modify func(*claimTestBuild)) claimTestBuild {
		b := p.readyBuild()
		modify(&b)
		return b
	}
	cases := []struct {
		name         string
		ws           database.WorkspaceTable
		builds       []claimTestBuild
		claimableFor uuid.UUID
	}{
		{name: "Ready", builds: []claimTestBuild{ready}, claimableFor: preset},
		{name: "AgentStarting", builds: []claimTestBuild{build(func(b *claimTestBuild) {
			b.agents = append(b.agents, database.WorkspaceAgentLifecycleStateStarting)
		})}},
		{name: "NoAgents", builds: []claimTestBuild{build(func(b *claimTestBuild) { b.agents = nil })}},
		{name: "OnlyDeletedAgents", builds: []claimTestBuild{build(func(b *claimTestBuild) { b.agentsDeleted = true })}},
		{name: "LatestBuildStop", builds: []claimTestBuild{ready, build(func(b *claimTestBuild) { b.transition = database.WorkspaceTransitionStop })}},
		{name: "LatestBuildPending", builds: []claimTestBuild{ready, build(func(b *claimTestBuild) { b.succeeded = false })}},
		{name: "InactiveTemplateVersion", builds: []claimTestBuild{build(func(b *claimTestBuild) {
			b.versionID, b.presetID = inactive.ID, inactive.preset.ID
		})}},
		{name: "TemplateDeleted", ws: database.WorkspaceTable{TemplateID: deletedTmpl.ID}, builds: []claimTestBuild{build(func(b *claimTestBuild) {
			b.versionID, b.presetID = deletedTmplVersion.ID, deletedTmplVersion.preset.ID
		})}},
		{name: "PresetChanged", builds: []claimTestBuild{ready, build(func(b *claimTestBuild) { b.presetID = otherPreset.ID })}, claimableFor: otherPreset.ID},
		{name: "LatestBuildNoPreset", builds: []claimTestBuild{ready, build(func(b *claimTestBuild) { b.presetID = uuid.Nil })}, claimableFor: preset},
		{name: "WorkspaceDeleted", ws: database.WorkspaceTable{Deleted: true}, builds: []claimTestBuild{ready}},
		{name: "OwnedByUser", ws: database.WorkspaceTable{OwnerID: user.ID}, builds: []claimTestBuild{ready}},
	}
	names := make(map[uuid.UUID]string, len(cases))
	want := make(map[uuid.UUID][]string)
	for _, tc := range cases {
		names[p.addWorkspace(ctx, t, tc.ws, tc.builds...)] = tc.name
		if tc.claimableFor != uuid.Nil {
			want[tc.claimableFor] = append(want[tc.claimableFor], tc.name)
		}
	}

	for _, presetID := range []uuid.UUID{preset, otherPreset.ID, inactive.preset.ID, deletedTmplVersion.preset.ID} {
		// The view's ready prebuilds, filtered as the claim filtered them when it read the view.
		rows, err := p.sqlDB.QueryContext(ctx, `
			SELECT p.id
			FROM workspace_prebuilds p
				INNER JOIN workspaces w ON w.id = p.id
				INNER JOIN workspace_latest_builds b ON b.workspace_id = p.id
				INNER JOIN templates t ON t.id = p.template_id
			WHERE p.ready
				AND p.current_preset_id = $1
				AND NOT w.deleted
				AND NOT t.deleted
				AND b.transition = 'start'::workspace_transition
				AND b.job_status = 'succeeded'::provisioner_job_status
				AND b.template_version_id = t.active_version_id`, presetID)
		require.NoError(t, err)
		var inView []string
		for rows.Next() {
			var id uuid.UUID
			require.NoError(t, rows.Scan(&id))
			inView = append(inView, names[id])
		}
		require.NoError(t, rows.Err())
		require.NoError(t, rows.Close())

		// Claim until no prebuild is left, then roll back.
		var claimed []string
		err = p.db.InTx(func(tx database.Store) error {
			for range len(cases) + 1 {
				id, err := p.claim(ctx, tx, presetID, user.ID)
				if err != nil {
					return err
				}
				claimed = append(claimed, names[id])
			}
			return xerrors.New("claims did not run out")
		}, nil)
		require.ErrorIs(t, err, sql.ErrNoRows)
		require.ElementsMatch(t, want[presetID], inView, "workspace_prebuilds for preset %s", presetID)
		require.ElementsMatch(t, inView, claimed, "claims for preset %s", presetID)
	}
}

func TestGetPresetsBackoff(t *testing.T) {
	t.Parallel()

	now := dbtime.Now()
	orgID := uuid.New()
	userID := uuid.New()

	findBackoffByTmplVersionID := func(backoffs []database.GetPresetsBackoffRow, tmplVersionID uuid.UUID) *database.GetPresetsBackoffRow {
		for _, backoff := range backoffs {
			if backoff.TemplateVersionID == tmplVersionID {
				return &backoff
			}
		}

		return nil
	}

	t.Run("Single Workspace Build", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl := createTemplate(t, db, orgID, userID)
		tmplV1 := createTmplVersionAndPreset(t, db, tmpl, tmpl.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, backoffs, 1)
		backoff := backoffs[0]
		require.Equal(t, backoff.TemplateVersionID, tmpl.ActiveVersionID)
		require.Equal(t, backoff.PresetID, tmplV1.preset.ID)
		require.Equal(t, int32(1), backoff.NumFailed)
	})

	t.Run("Multiple Workspace Builds", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl := createTemplate(t, db, orgID, userID)
		tmplV1 := createTmplVersionAndPreset(t, db, tmpl, tmpl.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, backoffs, 1)
		backoff := backoffs[0]
		require.Equal(t, backoff.TemplateVersionID, tmpl.ActiveVersionID)
		require.Equal(t, backoff.PresetID, tmplV1.preset.ID)
		require.Equal(t, int32(3), backoff.NumFailed)
	})

	t.Run("Ignore Inactive Version", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl := createTemplate(t, db, orgID, userID)
		tmplV1 := createTmplVersionAndPreset(t, db, tmpl, uuid.New(), now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		// Active Version
		tmplV2 := createTmplVersionAndPreset(t, db, tmpl, tmpl.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, backoffs, 1)
		backoff := backoffs[0]
		require.Equal(t, backoff.TemplateVersionID, tmpl.ActiveVersionID)
		require.Equal(t, backoff.PresetID, tmplV2.preset.ID)
		require.Equal(t, int32(2), backoff.NumFailed)
	})

	t.Run("Multiple Templates", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		tmpl2 := createTemplate(t, db, orgID, userID)
		tmpl2V1 := createTmplVersionAndPreset(t, db, tmpl2, tmpl2.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl2, tmpl2V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, backoffs, 2)
		{
			backoff := findBackoffByTmplVersionID(backoffs, tmpl1.ActiveVersionID)
			require.Equal(t, backoff.TemplateVersionID, tmpl1.ActiveVersionID)
			require.Equal(t, backoff.PresetID, tmpl1V1.preset.ID)
			require.Equal(t, int32(1), backoff.NumFailed)
		}
		{
			backoff := findBackoffByTmplVersionID(backoffs, tmpl2.ActiveVersionID)
			require.Equal(t, backoff.TemplateVersionID, tmpl2.ActiveVersionID)
			require.Equal(t, backoff.PresetID, tmpl2V1.preset.ID)
			require.Equal(t, int32(1), backoff.NumFailed)
		}
	})

	t.Run("Multiple Templates, Versions and Workspace Builds", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		tmpl2 := createTemplate(t, db, orgID, userID)
		tmpl2V1 := createTmplVersionAndPreset(t, db, tmpl2, tmpl2.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl2, tmpl2V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl2, tmpl2V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		tmpl3 := createTemplate(t, db, orgID, userID)
		tmpl3V1 := createTmplVersionAndPreset(t, db, tmpl3, uuid.New(), now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl3, tmpl3V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		tmpl3V2 := createTmplVersionAndPreset(t, db, tmpl3, tmpl3.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl3, tmpl3V2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl3, tmpl3V2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl3, tmpl3V2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, backoffs, 3)
		{
			backoff := findBackoffByTmplVersionID(backoffs, tmpl1.ActiveVersionID)
			require.Equal(t, backoff.TemplateVersionID, tmpl1.ActiveVersionID)
			require.Equal(t, backoff.PresetID, tmpl1V1.preset.ID)
			require.Equal(t, int32(1), backoff.NumFailed)
		}
		{
			backoff := findBackoffByTmplVersionID(backoffs, tmpl2.ActiveVersionID)
			require.Equal(t, backoff.TemplateVersionID, tmpl2.ActiveVersionID)
			require.Equal(t, backoff.PresetID, tmpl2V1.preset.ID)
			require.Equal(t, int32(2), backoff.NumFailed)
		}
		{
			backoff := findBackoffByTmplVersionID(backoffs, tmpl3.ActiveVersionID)
			require.Equal(t, backoff.TemplateVersionID, tmpl3.ActiveVersionID)
			require.Equal(t, backoff.PresetID, tmpl3V2.preset.ID)
			require.Equal(t, int32(3), backoff.NumFailed)
		}
	})

	t.Run("No Workspace Builds", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, nil)

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)
		require.Nil(t, backoffs)
	})

	t.Run("No Failed Workspace Builds", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, nil)
		successfulJobOpts := createPrebuiltWorkspaceOpts{}
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &successfulJobOpts)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &successfulJobOpts)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &successfulJobOpts)

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)
		require.Nil(t, backoffs)
	})

	t.Run("Last job is successful - no backoff", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, &tmplVersionOpts{
			DesiredInstances: 1,
		})
		failedJobOpts := createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-2 * time.Minute),
		}
		successfulJobOpts := createPrebuiltWorkspaceOpts{
			failedJob: false,
			createdAt: now.Add(-1 * time.Minute),
		}
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &failedJobOpts)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &successfulJobOpts)

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)
		require.Nil(t, backoffs)
	})

	t.Run("Last 3 jobs are successful - no backoff", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, &tmplVersionOpts{
			DesiredInstances: 3,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-4 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: false,
			createdAt: now.Add(-3 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: false,
			createdAt: now.Add(-2 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: false,
			createdAt: now.Add(-1 * time.Minute),
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)
		require.Nil(t, backoffs)
	})

	t.Run("1 job failed out of 3 - backoff", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, &tmplVersionOpts{
			DesiredInstances: 3,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-3 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: false,
			createdAt: now.Add(-2 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: false,
			createdAt: now.Add(-1 * time.Minute),
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-time.Hour))
		require.NoError(t, err)

		require.Len(t, backoffs, 1)
		{
			backoff := backoffs[0]
			require.Equal(t, backoff.TemplateVersionID, tmpl1.ActiveVersionID)
			require.Equal(t, backoff.PresetID, tmpl1V1.preset.ID)
			require.Equal(t, int32(1), backoff.NumFailed)
		}
	})

	t.Run("3 job failed out of 5 - backoff", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})
		lookbackPeriod := time.Hour

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, &tmplVersionOpts{
			DesiredInstances: 3,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-lookbackPeriod - time.Minute), // earlier than lookback period - skipped
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-4 * time.Minute), // within lookback period - counted as failed job
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-3 * time.Minute), // within lookback period - counted as failed job
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: false,
			createdAt: now.Add(-2 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: false,
			createdAt: now.Add(-1 * time.Minute),
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-lookbackPeriod))
		require.NoError(t, err)

		require.Len(t, backoffs, 1)
		{
			backoff := backoffs[0]
			require.Equal(t, backoff.TemplateVersionID, tmpl1.ActiveVersionID)
			require.Equal(t, backoff.PresetID, tmpl1V1.preset.ID)
			require.Equal(t, int32(2), backoff.NumFailed)
		}
	})

	t.Run("check LastBuildAt timestamp", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})
		lookbackPeriod := time.Hour

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, &tmplVersionOpts{
			DesiredInstances: 6,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-lookbackPeriod - time.Minute), // earlier than lookback period - skipped
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-4 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-0 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-3 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-1 * time.Minute),
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-2 * time.Minute),
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-lookbackPeriod))
		require.NoError(t, err)

		require.Len(t, backoffs, 1)
		{
			backoff := backoffs[0]
			require.Equal(t, backoff.TemplateVersionID, tmpl1.ActiveVersionID)
			require.Equal(t, backoff.PresetID, tmpl1V1.preset.ID)
			require.Equal(t, int32(5), backoff.NumFailed)
			// make sure LastBuildAt is equal to latest failed build timestamp
			require.Equal(t, 0, now.Compare(backoff.LastBuildAt))
		}
	})

	t.Run("failed job outside lookback period", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})
		lookbackPeriod := time.Hour

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, &tmplVersionOpts{
			DesiredInstances: 1,
		})

		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
			createdAt: now.Add(-lookbackPeriod - time.Minute), // earlier than lookback period - skipped
		})

		backoffs, err := db.GetPresetsBackoff(ctx, now.Add(-lookbackPeriod))
		require.NoError(t, err)
		require.Len(t, backoffs, 0)
	})
}

func TestGetPresetsAtFailureLimit(t *testing.T) {
	t.Parallel()

	now := dbtime.Now()
	hourBefore := now.Add(-time.Hour)
	orgID := uuid.New()
	userID := uuid.New()

	findPresetByTmplVersionID := func(hardLimitedPresets []database.GetPresetsAtFailureLimitRow, tmplVersionID uuid.UUID) *database.GetPresetsAtFailureLimitRow {
		for _, preset := range hardLimitedPresets {
			if preset.TemplateVersionID == tmplVersionID {
				return &preset
			}
		}

		return nil
	}

	testCases := []struct {
		name string
		// true - build is successful
		// false - build is unsuccessful
		buildSuccesses []bool
		// newestInFlight adds a pending build after buildSuccesses, as the reconciler sees while it is still creating.
		newestInFlight  bool
		hardLimit       int64
		expHitHardLimit bool
	}{
		{
			name:            "failed build",
			buildSuccesses:  []bool{false},
			hardLimit:       1,
			expHitHardLimit: true,
		},
		{
			name:            "2 failed builds",
			buildSuccesses:  []bool{false, false},
			hardLimit:       1,
			expHitHardLimit: true,
		},
		{
			name:            "successful build",
			buildSuccesses:  []bool{true},
			hardLimit:       1,
			expHitHardLimit: false,
		},
		{
			name:            "last build is failed",
			buildSuccesses:  []bool{true, true, false},
			hardLimit:       1,
			expHitHardLimit: true,
		},
		{
			name:            "last build is successful",
			buildSuccesses:  []bool{false, false, true},
			hardLimit:       1,
			expHitHardLimit: false,
		},
		{
			name:            "last 3 builds are failed - hard limit is reached",
			buildSuccesses:  []bool{true, true, false, false, false},
			hardLimit:       3,
			expHitHardLimit: true,
		},
		{
			name:            "1 out of 3 last build is successful - hard limit is NOT reached",
			buildSuccesses:  []bool{false, false, true, false, false},
			hardLimit:       3,
			expHitHardLimit: false,
		},
		{
			name:            "last 3 builds are failed and a newer one is in flight - hard limit is reached",
			buildSuccesses:  []bool{false, false, false},
			newestInFlight:  true,
			hardLimit:       3,
			expHitHardLimit: true,
		},
		{
			name:            "last build is successful and a newer one is in flight - hard limit is NOT reached",
			buildSuccesses:  []bool{false, false, true},
			newestInFlight:  true,
			hardLimit:       3,
			expHitHardLimit: false,
		},
		// hardLimit set to zero, implicitly disables the hard limit.
		{
			name:            "despite 5 failed builds, the hard limit is not reached because it's disabled.",
			buildSuccesses:  []bool{false, false, false, false, false},
			hardLimit:       0,
			expHitHardLimit: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)
			dbgen.Organization(t, db, database.Organization{
				ID: orgID,
			})
			dbgen.User(t, db, database.User{
				ID: userID,
			})

			tmpl := createTemplate(t, db, orgID, userID)
			tmplV1 := createTmplVersionAndPreset(t, db, tmpl, tmpl.ActiveVersionID, now, nil)
			for idx, buildSuccess := range tc.buildSuccesses {
				createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
					failedJob:    !buildSuccess,
					succeededJob: buildSuccess,
					createdAt:    hourBefore.Add(time.Duration(idx) * time.Second),
				})
			}
			if tc.newestInFlight {
				createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
					createdAt: hourBefore.Add(time.Duration(len(tc.buildSuccesses)) * time.Second),
				})
			}

			hardLimitedPresets, err := db.GetPresetsAtFailureLimit(ctx, tc.hardLimit)
			require.NoError(t, err)

			if !tc.expHitHardLimit {
				require.Len(t, hardLimitedPresets, 0)
				return
			}

			require.Len(t, hardLimitedPresets, 1)
			hardLimitedPreset := hardLimitedPresets[0]
			require.Equal(t, hardLimitedPreset.TemplateVersionID, tmpl.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.PresetID, tmplV1.preset.ID)
		})
	}

	t.Run("Ignore Inactive Version", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl := createTemplate(t, db, orgID, userID)
		tmplV1 := createTmplVersionAndPreset(t, db, tmpl, uuid.New(), now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		// Active Version
		tmplV2 := createTmplVersionAndPreset(t, db, tmpl, tmpl.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl, tmplV2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		hardLimitedPresets, err := db.GetPresetsAtFailureLimit(ctx, 1)
		require.NoError(t, err)

		require.Len(t, hardLimitedPresets, 1)
		hardLimitedPreset := hardLimitedPresets[0]
		require.Equal(t, hardLimitedPreset.TemplateVersionID, tmpl.ActiveVersionID)
		require.Equal(t, hardLimitedPreset.PresetID, tmplV2.preset.ID)
	})

	t.Run("Multiple Templates", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		tmpl2 := createTemplate(t, db, orgID, userID)
		tmpl2V1 := createTmplVersionAndPreset(t, db, tmpl2, tmpl2.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl2, tmpl2V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		hardLimitedPresets, err := db.GetPresetsAtFailureLimit(ctx, 1)

		require.NoError(t, err)

		require.Len(t, hardLimitedPresets, 2)
		{
			hardLimitedPreset := findPresetByTmplVersionID(hardLimitedPresets, tmpl1.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.TemplateVersionID, tmpl1.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.PresetID, tmpl1V1.preset.ID)
		}
		{
			hardLimitedPreset := findPresetByTmplVersionID(hardLimitedPresets, tmpl2.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.TemplateVersionID, tmpl2.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.PresetID, tmpl2V1.preset.ID)
		}
	})

	t.Run("Multiple Templates, Versions and Workspace Builds", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		tmpl2 := createTemplate(t, db, orgID, userID)
		tmpl2V1 := createTmplVersionAndPreset(t, db, tmpl2, tmpl2.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl2, tmpl2V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl2, tmpl2V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		tmpl3 := createTemplate(t, db, orgID, userID)
		tmpl3V1 := createTmplVersionAndPreset(t, db, tmpl3, uuid.New(), now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl3, tmpl3V1, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		tmpl3V2 := createTmplVersionAndPreset(t, db, tmpl3, tmpl3.ActiveVersionID, now, nil)
		createPrebuiltWorkspace(ctx, t, db, tmpl3, tmpl3V2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})
		createPrebuiltWorkspace(ctx, t, db, tmpl3, tmpl3V2, orgID, now, &createPrebuiltWorkspaceOpts{
			failedJob: true,
		})

		hardLimit := int64(2)
		hardLimitedPresets, err := db.GetPresetsAtFailureLimit(ctx, hardLimit)
		require.NoError(t, err)

		require.Len(t, hardLimitedPresets, 3)
		{
			hardLimitedPreset := findPresetByTmplVersionID(hardLimitedPresets, tmpl1.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.TemplateVersionID, tmpl1.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.PresetID, tmpl1V1.preset.ID)
		}
		{
			hardLimitedPreset := findPresetByTmplVersionID(hardLimitedPresets, tmpl2.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.TemplateVersionID, tmpl2.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.PresetID, tmpl2V1.preset.ID)
		}
		{
			hardLimitedPreset := findPresetByTmplVersionID(hardLimitedPresets, tmpl3.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.TemplateVersionID, tmpl3.ActiveVersionID)
			require.Equal(t, hardLimitedPreset.PresetID, tmpl3V2.preset.ID)
		}
	})

	t.Run("No Workspace Builds", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, nil)

		hardLimitedPresets, err := db.GetPresetsAtFailureLimit(ctx, 1)
		require.NoError(t, err)
		require.Nil(t, hardLimitedPresets)
	})

	t.Run("No Failed Workspace Builds", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		dbgen.Organization(t, db, database.Organization{
			ID: orgID,
		})
		dbgen.User(t, db, database.User{
			ID: userID,
		})

		tmpl1 := createTemplate(t, db, orgID, userID)
		tmpl1V1 := createTmplVersionAndPreset(t, db, tmpl1, tmpl1.ActiveVersionID, now, nil)
		successfulJobOpts := createPrebuiltWorkspaceOpts{}
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &successfulJobOpts)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &successfulJobOpts)
		createPrebuiltWorkspace(ctx, t, db, tmpl1, tmpl1V1, orgID, now, &successfulJobOpts)

		hardLimitedPresets, err := db.GetPresetsAtFailureLimit(ctx, 1)
		require.NoError(t, err)
		require.Nil(t, hardLimitedPresets)
	})
}

func TestWorkspaceAgentNameUniqueTrigger(t *testing.T) {
	t.Parallel()

	createWorkspaceWithAgent := func(t *testing.T, db database.Store, org database.Organization, agentName string) (database.WorkspaceBuild, database.WorkspaceResource, database.WorkspaceAgent) {
		t.Helper()

		user := dbgen.User(t, db, database.User{})
		template := dbgen.Template(t, db, database.Template{
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			TemplateID:     uuid.NullUUID{Valid: true, UUID: template.ID},
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OrganizationID: org.ID,
			TemplateID:     template.ID,
			OwnerID:        user.ID,
		})
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			OrganizationID: org.ID,
		})
		build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			BuildNumber:       1,
			JobID:             job.ID,
			WorkspaceID:       workspace.ID,
			TemplateVersionID: templateVersion.ID,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: build.JobID,
		})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource.ID,
			Name:       agentName,
		})

		return build, resource, agent
	}

	t.Run("DuplicateNamesInSameWorkspaceResource", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A workspace with an agent
		_, resource, _ := createWorkspaceWithAgent(t, db, org, "duplicate-agent")

		// When: Another agent is created for that workspace with the same name.
		_, err := db.InsertWorkspaceAgent(ctx, database.InsertWorkspaceAgentParams{
			ID:              uuid.New(),
			CreatedAt:       time.Now(),
			UpdatedAt:       time.Now(),
			Name:            "duplicate-agent", // Same name as agent1
			ResourceID:      resource.ID,
			AuthToken:       uuid.New(),
			Architecture:    "amd64",
			OperatingSystem: "linux",
			APIKeyScope:     database.AgentKeyScopeEnumAll,
		})

		// Then: We expect it to fail.
		require.Error(t, err)
		var pqErr *pq.Error
		require.True(t, errors.As(err, &pqErr))
		require.Equal(t, pq.ErrorCode("23505"), pqErr.Code) // unique_violation
		require.Contains(t, pqErr.Message, `workspace agent name "duplicate-agent" already exists in this workspace build`)
	})

	t.Run("DuplicateNamesInSameProvisionerJob", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A workspace with an agent
		_, resource, agent := createWorkspaceWithAgent(t, db, org, "duplicate-agent")

		// When: A child agent is created for that workspace with the same name.
		_, err := db.InsertWorkspaceAgent(ctx, database.InsertWorkspaceAgentParams{
			ID:              uuid.New(),
			CreatedAt:       time.Now(),
			UpdatedAt:       time.Now(),
			Name:            agent.Name,
			ResourceID:      resource.ID,
			AuthToken:       uuid.New(),
			Architecture:    "amd64",
			OperatingSystem: "linux",
			APIKeyScope:     database.AgentKeyScopeEnumAll,
		})

		// Then: We expect it to fail.
		require.Error(t, err)
		var pqErr *pq.Error
		require.True(t, errors.As(err, &pqErr))
		require.Equal(t, pq.ErrorCode("23505"), pqErr.Code) // unique_violation
		require.Contains(t, pqErr.Message, `workspace agent name "duplicate-agent" already exists in this workspace build`)
	})

	t.Run("DuplicateChildNamesOverMultipleResources", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A workspace with two agents
		_, resource1, agent1 := createWorkspaceWithAgent(t, db, org, "parent-agent-1")

		resource2 := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{JobID: resource1.JobID})
		agent2 := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource2.ID,
			Name:       "parent-agent-2",
		})

		// Given: One agent has a child agent
		agent1Child := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ParentID:   uuid.NullUUID{Valid: true, UUID: agent1.ID},
			Name:       "child-agent",
			ResourceID: resource1.ID,
		})

		// When: A child agent is inserted for the other parent.
		_, err := db.InsertWorkspaceAgent(ctx, database.InsertWorkspaceAgentParams{
			ID:              uuid.New(),
			ParentID:        uuid.NullUUID{Valid: true, UUID: agent2.ID},
			CreatedAt:       time.Now(),
			UpdatedAt:       time.Now(),
			Name:            agent1Child.Name,
			ResourceID:      resource2.ID,
			AuthToken:       uuid.New(),
			Architecture:    "amd64",
			OperatingSystem: "linux",
			APIKeyScope:     database.AgentKeyScopeEnumAll,
		})

		// Then: We expect it to fail.
		require.Error(t, err)
		var pqErr *pq.Error
		require.True(t, errors.As(err, &pqErr))
		require.Equal(t, pq.ErrorCode("23505"), pqErr.Code) // unique_violation
		require.Contains(t, pqErr.Message, `workspace agent name "child-agent" already exists in this workspace build`)
	})

	t.Run("SameNamesInDifferentWorkspaces", func(t *testing.T) {
		t.Parallel()

		agentName := "same-name-different-workspace"

		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})

		// Given: A workspace with an agent
		_, _, agent1 := createWorkspaceWithAgent(t, db, org, agentName)
		require.Equal(t, agentName, agent1.Name)

		// When: A second workspace is created with an agent having the same name
		_, _, agent2 := createWorkspaceWithAgent(t, db, org, agentName)
		require.Equal(t, agentName, agent2.Name)

		// Then: We expect there to be different agents with the same name.
		require.NotEqual(t, agent1.ID, agent2.ID)
		require.Equal(t, agent1.Name, agent2.Name)
	})

	t.Run("NullWorkspaceID", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: A resource that does not belong to a workspace build (simulating template import)
		orphanJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
			OrganizationID: org.ID,
		})
		orphanResource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: orphanJob.ID,
		})

		// And this resource has a workspace agent.
		agent1, err := db.InsertWorkspaceAgent(ctx, database.InsertWorkspaceAgentParams{
			ID:              uuid.New(),
			CreatedAt:       time.Now(),
			UpdatedAt:       time.Now(),
			Name:            "orphan-agent",
			ResourceID:      orphanResource.ID,
			AuthToken:       uuid.New(),
			Architecture:    "amd64",
			OperatingSystem: "linux",
			APIKeyScope:     database.AgentKeyScopeEnumAll,
		})
		require.NoError(t, err)
		require.Equal(t, "orphan-agent", agent1.Name)

		// When: We created another resource that does not belong to a workspace build.
		orphanJob2 := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
			OrganizationID: org.ID,
		})
		orphanResource2 := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: orphanJob2.ID,
		})

		// Then: We expect to be able to create an agent in this new resource that has the same name.
		agent2, err := db.InsertWorkspaceAgent(ctx, database.InsertWorkspaceAgentParams{
			ID:              uuid.New(),
			CreatedAt:       time.Now(),
			UpdatedAt:       time.Now(),
			Name:            "orphan-agent", // Same name as agent1
			ResourceID:      orphanResource2.ID,
			AuthToken:       uuid.New(),
			Architecture:    "amd64",
			OperatingSystem: "linux",
			APIKeyScope:     database.AgentKeyScopeEnumAll,
		})
		require.NoError(t, err)
		require.Equal(t, "orphan-agent", agent2.Name)
		require.NotEqual(t, agent1.ID, agent2.ID)
	})
}

func TestUpsertWorkspaceAppCannotRebindAcrossWorkspaces(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	ctx := testutil.Context(t, testutil.WaitShort)

	// createWorkspace builds the owner -> template -> version -> workspace chain
	// and returns the workspace plus its template version so callers can create
	// additional builds (and thus agents) within the same workspace.
	createWorkspace := func(t *testing.T) (database.WorkspaceTable, uuid.UUID) {
		t.Helper()
		user := dbgen.User(t, db, database.User{})
		template := dbgen.Template(t, db, database.Template{
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			TemplateID:     uuid.NullUUID{Valid: true, UUID: template.ID},
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OrganizationID: org.ID,
			TemplateID:     template.ID,
			OwnerID:        user.ID,
		})
		return workspace, version.ID
	}

	// addAgent creates a build, resource, and agent for the workspace. The
	// build's JobID matches the resource's JobID so the upsert's
	// agent -> resource -> workspace_builds(job_id) -> workspace_id traversal
	// resolves to the workspace.
	addAgent := func(t *testing.T, workspace database.WorkspaceTable, versionID uuid.UUID, buildNumber int32) database.WorkspaceAgent {
		t.Helper()
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			OrganizationID: org.ID,
		})
		dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			BuildNumber:       buildNumber,
			JobID:             job.ID,
			WorkspaceID:       workspace.ID,
			TemplateVersionID: versionID,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job.ID,
		})
		return dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource.ID,
		})
	}

	upsertApp := func(appID, agentID uuid.UUID, slug string) (database.WorkspaceApp, error) {
		return db.UpsertWorkspaceApp(ctx, database.UpsertWorkspaceAppParams{
			ID:           appID,
			CreatedAt:    dbtime.Now(),
			AgentID:      agentID,
			Slug:         slug,
			DisplayName:  "Code Server",
			Icon:         "/icon.png",
			SharingLevel: database.AppSharingLevelOwner,
			Health:       database.WorkspaceAppHealthDisabled,
			OpenIn:       database.WorkspaceAppOpenInSlimWindow,
		})
	}

	// Given: two independent workspaces, each with an agent that resolves to its
	// own workspace.
	workspaceA, versionA := createWorkspace(t)
	workspaceB, versionB := createWorkspace(t)
	agentA := addAgent(t, workspaceA, versionA, 1)
	agentB := addAgent(t, workspaceB, versionB, 1)

	gotA, err := db.GetWorkspaceByAgentID(ctx, agentA.ID)
	require.NoError(t, err)
	require.Equal(t, workspaceA.ID, gotA.ID)
	gotB, err := db.GetWorkspaceByAgentID(ctx, agentB.ID)
	require.NoError(t, err)
	require.Equal(t, workspaceB.ID, gotB.ID)

	appID := uuid.New()
	const originalSlug = "code-server"

	// Initial insert under workspace A's agent succeeds (no conflict).
	app, err := upsertApp(appID, agentA.ID, originalSlug)
	require.NoError(t, err)
	require.Equal(t, appID, app.ID)
	require.Equal(t, agentA.ID, app.AgentID)
	require.Equal(t, originalSlug, app.Slug)

	// Upserting the same app id onto workspace B's agent is rejected because the
	// existing row and the incoming agent resolve to different workspaces. The
	// guard updates zero rows, so the :one query returns sql.ErrNoRows.
	_, err = upsertApp(appID, agentB.ID, "hijacked")
	require.ErrorIs(t, err, sql.ErrNoRows)

	// The app remains bound to workspace A's agent, unchanged.
	appsA, err := db.GetWorkspaceAppsByAgentID(ctx, agentA.ID)
	require.NoError(t, err)
	require.Len(t, appsA, 1)
	require.Equal(t, appID, appsA[0].ID)
	require.Equal(t, agentA.ID, appsA[0].AgentID)
	require.Equal(t, originalSlug, appsA[0].Slug)

	// Workspace B's agent has no app.
	appsB, err := db.GetWorkspaceAppsByAgentID(ctx, agentB.ID)
	require.NoError(t, err)
	require.Empty(t, appsB)

	// A legitimate rebuild of workspace A produces a new agent (agent IDs are
	// regenerated every build). Rebinding the persistent app to it succeeds
	// because both agents resolve to workspace A.
	agentA2 := addAgent(t, workspaceA, versionA, 2)
	app, err = upsertApp(appID, agentA2.ID, "code-server-v2")
	require.NoError(t, err)
	require.Equal(t, agentA2.ID, app.AgentID)
	require.Equal(t, "code-server-v2", app.Slug)

	appsA2, err := db.GetWorkspaceAppsByAgentID(ctx, agentA2.ID)
	require.NoError(t, err)
	require.Len(t, appsA2, 1)
	require.Equal(t, appID, appsA2[0].ID)

	// Set up a template-import agent. It is intentionally not associated with
	// a workspace build, so it resolves to no workspace.
	importJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
		OrganizationID: org.ID,
	})
	importResource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		JobID: importJob.ID,
	})
	importAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
		ResourceID: importResource.ID,
	})
	_, err = db.GetWorkspaceByAgentID(ctx, importAgent.ID)
	require.ErrorIs(t, err, sql.ErrNoRows, "import agent must not resolve to a workspace")

	// An app that already belongs to a workspace cannot be rebound to a
	// template-import agent. Otherwise a second update could move it from
	// the import agent to a different workspace.
	_, err = upsertApp(appID, importAgent.ID, "hijacked-by-import")
	require.ErrorIs(t, err, sql.ErrNoRows)

	appsA2, err = db.GetWorkspaceAppsByAgentID(ctx, agentA2.ID)
	require.NoError(t, err)
	require.Len(t, appsA2, 1)
	require.Equal(t, appID, appsA2[0].ID)
	require.Equal(t, agentA2.ID, appsA2[0].AgentID)
	require.Equal(t, "code-server-v2", appsA2[0].Slug)

	appsImport, err := db.GetWorkspaceAppsByAgentID(ctx, importAgent.ID)
	require.NoError(t, err)
	require.Empty(t, appsImport)

	_, err = upsertApp(appID, agentB.ID, "hijacked-after-import")
	require.ErrorIs(t, err, sql.ErrNoRows)

	unownedAppID := uuid.New()
	_, err = upsertApp(unownedAppID, importAgent.ID, "import-app")
	require.NoError(t, err)

	// An app whose existing agent belongs to a template-import job resolves to
	// no workspace, so rebinding it is permitted. It is not a cross-tenant
	// victim.
	rebound, err := upsertApp(unownedAppID, agentA.ID, "import-app")
	require.NoError(t, err)
	require.Equal(t, agentA.ID, rebound.AgentID)
}

func TestGetWorkspaceAgentsByParentID(t *testing.T) {
	t.Parallel()

	t.Run("NilParentDoesNotReturnAllParentAgents", func(t *testing.T) {
		t.Parallel()

		// Given: A workspace agent
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
			OrganizationID: org.ID,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job.ID,
		})
		_ = dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resource.ID,
		})

		ctx := testutil.Context(t, testutil.WaitShort)

		// When: We attempt to select agents with a null parent id
		agents, err := db.GetWorkspaceAgentsByParentID(ctx, uuid.Nil)
		require.NoError(t, err)

		// Then: We expect to see no agents.
		require.Len(t, agents, 0)
	})
}

func setupWorkspaceAgentQueryResources(t *testing.T, db database.Store, count int) []database.WorkspaceResource {
	t.Helper()

	org := dbgen.Organization(t, db, database.Organization{})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
		OrganizationID: org.ID,
	})

	resources := make([]database.WorkspaceResource, 0, count)
	for i := 0; i < count; i++ {
		resources = append(resources, dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job.ID,
		}))
	}

	return resources
}

func markWorkspaceAgentDeleted(ctx context.Context, t *testing.T, sqlDB *sql.DB, agentID uuid.UUID) {
	t.Helper()

	_, err := sqlDB.ExecContext(ctx, "UPDATE workspace_agents SET deleted = TRUE WHERE id = $1", agentID)
	require.NoError(t, err)
}

type workspaceBuildAgentQueryFixture struct {
	Workspace database.WorkspaceTable
	Build     database.WorkspaceBuild
	Agent     database.WorkspaceAgent
}

func setupWorkspaceBuildAgentQueryWorkspace(t testing.TB, db database.Store, deleted bool) database.WorkspaceTable {
	t.Helper()

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	template := dbgen.Template(t, db, database.Template{
		CreatedBy:      user.ID,
		OrganizationID: org.ID,
	})
	return dbgen.Workspace(t, db, database.WorkspaceTable{
		OwnerID:        user.ID,
		OrganizationID: org.ID,
		TemplateID:     template.ID,
		Deleted:        deleted,
	})
}

func setupWorkspaceBuildAgentQueryFixture(
	t testing.TB,
	db database.Store,
	authInstanceID string,
	name string,
	createdAt time.Time,
	workspace database.WorkspaceTable,
) workspaceBuildAgentQueryFixture {
	t.Helper()

	if workspace.ID == uuid.Nil {
		workspace = setupWorkspaceBuildAgentQueryWorkspace(t, db, false)
	}
	templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{UUID: workspace.TemplateID, Valid: true},
		OrganizationID: workspace.OrganizationID,
		CreatedBy:      workspace.OwnerID,
	})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: workspace.OrganizationID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
	})
	build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: templateVersion.ID,
		JobID:             job.ID,
	})
	resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		JobID: job.ID,
	})
	agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
		Name:       name,
		ResourceID: resource.ID,
		CreatedAt:  createdAt,
		AuthInstanceID: sql.NullString{
			String: authInstanceID,
			Valid:  true,
		},
	})

	return workspaceBuildAgentQueryFixture{
		Workspace: workspace,
		Build:     build,
		Agent:     agent,
	}
}

func setupProvisionerJobAgentQueryFixture(
	t testing.TB,
	db database.Store,
	authInstanceID string,
	name string,
	createdAt time.Time,
	jobType database.ProvisionerJobType,
) database.WorkspaceAgent {
	t.Helper()

	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		Type: jobType,
	})
	resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		JobID: job.ID,
	})
	return dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
		Name:       name,
		ResourceID: resource.ID,
		CreatedAt:  createdAt,
		AuthInstanceID: sql.NullString{
			String: authInstanceID,
			Valid:  true,
		},
	})
}

func TestGetWorkspaceAgentsByInstanceID(t *testing.T) {
	t.Parallel()

	t.Run("ReturnsAllMatchingRootAgents", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		resources := setupWorkspaceAgentQueryResources(t, db, 2)
		authInstanceID := fmt.Sprintf("instance-%s-%d", t.Name(), time.Now().UnixNano())
		olderCreatedAt := dbtime.Now().Add(-time.Hour)
		newerCreatedAt := dbtime.Now()

		olderAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resources[0].ID,
			CreatedAt:  olderCreatedAt,
			AuthInstanceID: sql.NullString{
				String: authInstanceID,
				Valid:  true,
			},
		})
		newerAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resources[1].ID,
			CreatedAt:  newerCreatedAt,
			AuthInstanceID: sql.NullString{
				String: authInstanceID,
				Valid:  true,
			},
		})

		ctx := testutil.Context(t, testutil.WaitShort)

		agents, err := db.GetWorkspaceAgentsByInstanceID(ctx, authInstanceID)
		require.NoError(t, err)
		require.Len(t, agents, 2)
		assert.Equal(t, []uuid.UUID{newerAgent.ID, olderAgent.ID}, []uuid.UUID{agents[0].ID, agents[1].ID})
	})

	t.Run("ExcludesDeletedAndSubAgents", func(t *testing.T) {
		t.Parallel()

		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		resources := setupWorkspaceAgentQueryResources(t, db, 2)
		authInstanceID := fmt.Sprintf("instance-%s-%d", t.Name(), time.Now().UnixNano())
		baseCreatedAt := dbtime.Now()

		rootAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resources[0].ID,
			CreatedAt:  baseCreatedAt.Add(-time.Hour),
			AuthInstanceID: sql.NullString{
				String: authInstanceID,
				Valid:  true,
			},
		})
		_ = dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ParentID:   uuid.NullUUID{UUID: rootAgent.ID, Valid: true},
			ResourceID: resources[0].ID,
			CreatedAt:  baseCreatedAt,
			AuthInstanceID: sql.NullString{
				String: authInstanceID,
				Valid:  true,
			},
		})
		deletedRootAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resources[1].ID,
			CreatedAt:  baseCreatedAt.Add(time.Minute),
			AuthInstanceID: sql.NullString{
				String: authInstanceID,
				Valid:  true,
			},
		})

		ctx := testutil.Context(t, testutil.WaitShort)
		markWorkspaceAgentDeleted(ctx, t, sqlDB, deletedRootAgent.ID)

		agents, err := db.GetWorkspaceAgentsByInstanceID(ctx, authInstanceID)
		require.NoError(t, err)
		require.Len(t, agents, 1)
		assert.Equal(t, rootAgent.ID, agents[0].ID)
		assert.False(t, agents[0].ParentID.Valid)
	})

	t.Run("OrdersNewestFirst", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		resources := setupWorkspaceAgentQueryResources(t, db, 2)
		authInstanceID := fmt.Sprintf("instance-%s-%d", t.Name(), time.Now().UnixNano())
		olderCreatedAt := dbtime.Now().Add(-time.Hour)
		newerCreatedAt := dbtime.Now()

		olderAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resources[0].ID,
			CreatedAt:  olderCreatedAt,
			AuthInstanceID: sql.NullString{
				String: authInstanceID,
				Valid:  true,
			},
		})
		newerAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: resources[1].ID,
			CreatedAt:  newerCreatedAt,
			AuthInstanceID: sql.NullString{
				String: authInstanceID,
				Valid:  true,
			},
		})

		ctx := testutil.Context(t, testutil.WaitShort)

		agents, err := db.GetWorkspaceAgentsByInstanceID(ctx, authInstanceID)
		require.NoError(t, err)
		require.Len(t, agents, 2)
		assert.Equal(t, newerAgent.ID, agents[0].ID)
		assert.Equal(t, olderAgent.ID, agents[1].ID)
	})
}

func TestGetWorkspaceBuildAgentsByInstanceID(t *testing.T) {
	t.Parallel()

	t.Run("ReturnsWorkspaceBuildRootAgentsNewestFirst", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		authInstanceID := fmt.Sprintf("instance-%s-%d", t.Name(), time.Now().UnixNano())
		olderCreatedAt := dbtime.Now().Add(-time.Hour)
		newerCreatedAt := dbtime.Now()

		older := setupWorkspaceBuildAgentQueryFixture(t, db, authInstanceID, "older", olderCreatedAt, database.WorkspaceTable{})
		newer := setupWorkspaceBuildAgentQueryFixture(t, db, authInstanceID, "newer", newerCreatedAt, database.WorkspaceTable{})

		ctx := testutil.Context(t, testutil.WaitShort)

		agents, err := db.GetWorkspaceBuildAgentsByInstanceID(ctx, authInstanceID)
		require.NoError(t, err)
		require.Len(t, agents, 2)
		assert.Equal(t, []uuid.UUID{newer.Agent.ID, older.Agent.ID}, []uuid.UUID{agents[0].WorkspaceAgent.ID, agents[1].WorkspaceAgent.ID})
		assert.Equal(t, []uuid.UUID{newer.Build.ID, older.Build.ID}, []uuid.UUID{agents[0].WorkspaceBuildID, agents[1].WorkspaceBuildID})
		assert.Equal(t, newer.Workspace.ID, agents[0].WorkspaceTable.ID)
		assert.Equal(t, older.Workspace.ID, agents[1].WorkspaceTable.ID)
		assert.Equal(t, newer.Workspace.OwnerID, agents[0].WorkspaceTable.OwnerID)
		assert.Equal(t, older.Workspace.OwnerID, agents[1].WorkspaceTable.OwnerID)
		assert.Equal(t, newer.Workspace.OrganizationID, agents[0].WorkspaceTable.OrganizationID)
		assert.Equal(t, older.Workspace.OrganizationID, agents[1].WorkspaceTable.OrganizationID)
		assert.False(t, agents[0].WorkspaceTable.Deleted)
		assert.False(t, agents[1].WorkspaceTable.Deleted)
	})

	t.Run("ExcludesDeletedAgentsSubAgentsAndNonWorkspaceBuildJobs", func(t *testing.T) {
		t.Parallel()

		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
		authInstanceID := fmt.Sprintf("instance-%s-%d", t.Name(), time.Now().UnixNano())
		baseCreatedAt := dbtime.Now()

		root := setupWorkspaceBuildAgentQueryFixture(t, db, authInstanceID, "root", baseCreatedAt.Add(-time.Hour), database.WorkspaceTable{})
		_ = dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ParentID:   uuid.NullUUID{UUID: root.Agent.ID, Valid: true},
			Name:       "sub",
			ResourceID: root.Agent.ResourceID,
			CreatedAt:  baseCreatedAt.Add(time.Minute),
			AuthInstanceID: sql.NullString{
				String: authInstanceID,
				Valid:  true,
			},
		})
		deletedAgent := setupWorkspaceBuildAgentQueryFixture(t, db, authInstanceID, "deleted", baseCreatedAt.Add(2*time.Minute), database.WorkspaceTable{})
		_ = setupProvisionerJobAgentQueryFixture(t, db, authInstanceID, "template-import", baseCreatedAt.Add(3*time.Minute), database.ProvisionerJobTypeTemplateVersionImport)
		_ = setupProvisionerJobAgentQueryFixture(t, db, authInstanceID, "dry-run", baseCreatedAt.Add(4*time.Minute), database.ProvisionerJobTypeTemplateVersionDryRun)

		ctx := testutil.Context(t, testutil.WaitShort)
		markWorkspaceAgentDeleted(ctx, t, sqlDB, deletedAgent.Agent.ID)

		agents, err := db.GetWorkspaceBuildAgentsByInstanceID(ctx, authInstanceID)
		require.NoError(t, err)
		require.Len(t, agents, 1)
		assert.Equal(t, root.Agent.ID, agents[0].WorkspaceAgent.ID)
		assert.False(t, agents[0].WorkspaceAgent.ParentID.Valid)
		assert.Equal(t, root.Build.ID, agents[0].WorkspaceBuildID)
	})

	t.Run("ExcludesDeletedWorkspaces", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		authInstanceID := fmt.Sprintf("instance-%s-%d", t.Name(), time.Now().UnixNano())
		baseCreatedAt := dbtime.Now()
		active := setupWorkspaceBuildAgentQueryFixture(t, db, authInstanceID, "active", baseCreatedAt, database.WorkspaceTable{})
		deletedWorkspace := setupWorkspaceBuildAgentQueryWorkspace(t, db, true)
		_ = setupWorkspaceBuildAgentQueryFixture(t, db, authInstanceID, "deleted-workspace", baseCreatedAt.Add(time.Minute), deletedWorkspace)

		ctx := testutil.Context(t, testutil.WaitShort)

		agents, err := db.GetWorkspaceBuildAgentsByInstanceID(ctx, authInstanceID)
		require.NoError(t, err)
		require.Len(t, agents, 1)
		assert.Equal(t, active.Agent.ID, agents[0].WorkspaceAgent.ID)
		assert.Equal(t, active.Workspace.ID, agents[0].WorkspaceTable.ID)
	})
}

func requireUsersMatch(t testing.TB, expected []database.User, found []database.GetUsersRow, msg string) {
	t.Helper()
	require.ElementsMatch(t, expected, database.ConvertUserRows(found), msg)
}

// TestGetRunningPrebuiltWorkspaces ensures the correct behavior of the
// GetRunningPrebuiltWorkspaces query.
func TestGetRunningPrebuiltWorkspaces(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, _ := dbtestutil.NewDB(t)
	now := dbtime.Now()

	// Given: a prebuilt workspace with a successful start build and a stop build.
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	template := dbgen.Template(t, db, database.Template{
		CreatedBy:      user.ID,
		OrganizationID: org.ID,
	})
	templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	preset := dbgen.Preset(t, db, database.InsertPresetParams{
		TemplateVersionID: templateVersion.ID,
		DesiredInstances:  sql.NullInt32{Int32: 1, Valid: true},
	})

	setupFixture := func(t *testing.T, db database.Store, name string, deleted bool, transition database.WorkspaceTransition, jobStatus database.ProvisionerJobStatus) database.WorkspaceTable {
		t.Helper()
		ws := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:    database.PrebuildsSystemUserID,
			TemplateID: template.ID,
			Name:       name,
			Deleted:    deleted,
		})
		var canceledAt sql.NullTime
		var jobError sql.NullString
		switch jobStatus {
		case database.ProvisionerJobStatusFailed:
			jobError = sql.NullString{String: assert.AnError.Error(), Valid: true}
		case database.ProvisionerJobStatusCanceled:
			canceledAt = sql.NullTime{Time: now, Valid: true}
		}
		pj := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			InitiatorID:    database.PrebuildsSystemUserID,
			Provisioner:    database.ProvisionerTypeEcho,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			StartedAt:      sql.NullTime{Time: now.Add(-time.Minute), Valid: true},
			CanceledAt:     canceledAt,
			CompletedAt:    sql.NullTime{Time: now, Valid: true},
			Error:          jobError,
		})
		wb := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:             ws.ID,
			TemplateVersionID:       templateVersion.ID,
			TemplateVersionPresetID: uuid.NullUUID{UUID: preset.ID, Valid: true},
			JobID:                   pj.ID,
			BuildNumber:             1,
			Transition:              transition,
			InitiatorID:             database.PrebuildsSystemUserID,
			Reason:                  database.BuildReasonInitiator,
		})
		// Ensure things are set up as expectd
		require.Equal(t, transition, wb.Transition)
		require.Equal(t, int32(1), wb.BuildNumber)
		require.Equal(t, jobStatus, pj.JobStatus)
		require.Equal(t, deleted, ws.Deleted)

		return ws
	}

	// Given: a number of prebuild workspaces with different states exist.
	runningPrebuild := setupFixture(t, db, "running-prebuild", false, database.WorkspaceTransitionStart, database.ProvisionerJobStatusSucceeded)
	_ = setupFixture(t, db, "stopped-prebuild", false, database.WorkspaceTransitionStop, database.ProvisionerJobStatusSucceeded)
	_ = setupFixture(t, db, "failed-prebuild", false, database.WorkspaceTransitionStart, database.ProvisionerJobStatusFailed)
	_ = setupFixture(t, db, "canceled-prebuild", false, database.WorkspaceTransitionStart, database.ProvisionerJobStatusCanceled)
	_ = setupFixture(t, db, "deleted-prebuild", true, database.WorkspaceTransitionStart, database.ProvisionerJobStatusSucceeded)

	// Given: a regular workspace also exists.
	_ = dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OwnerID:    user.ID,
		TemplateID: template.ID,
		Name:       "test-running-regular-workspace",
		Deleted:    false,
	})

	// When: we query for running prebuild workspaces
	runningPrebuilds, err := db.GetRunningPrebuiltWorkspaces(ctx)
	require.NoError(t, err)

	// Then: only the running prebuild workspace should be returned.
	require.Len(t, runningPrebuilds, 1, "expected only one running prebuilt workspace")
	require.Equal(t, runningPrebuild.ID, runningPrebuilds[0].ID, "expected the running prebuilt workspace to be returned")
}

func TestUserSecretsCRUDOperations(t *testing.T) {
	t.Parallel()

	// Use raw database without dbauthz wrapper for this test
	db, _ := dbtestutil.NewDB(t)

	t.Run("FullCRUDWorkflow", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		// Create a new user for this test
		testUser := dbgen.User(t, db, database.User{})

		// 1. CREATE
		secretID := uuid.New()
		createParams := database.CreateUserSecretParams{
			ID:          secretID,
			UserID:      testUser.ID,
			Name:        "workflow-secret",
			Description: "Secret for full CRUD workflow",
			Value:       "workflow-value",
			EnvName:     "WORKFLOW_ENV",
			FilePath:    "/workflow/path",
		}

		createdSecret, err := db.CreateUserSecret(ctx, createParams)
		require.NoError(t, err)
		assert.Equal(t, secretID, createdSecret.ID)

		// 2. READ by UserID and Name
		readByNameParams := database.GetUserSecretByUserIDAndNameParams{
			UserID: testUser.ID,
			Name:   "workflow-secret",
		}
		readByNameSecret, err := db.GetUserSecretByUserIDAndName(ctx, readByNameParams)
		require.NoError(t, err)
		assert.Equal(t, createdSecret.ID, readByNameSecret.ID)
		assert.Equal(t, "workflow-secret", readByNameSecret.Name)

		// 3. LIST (metadata only)
		secrets, err := db.ListUserSecrets(ctx, testUser.ID)
		require.NoError(t, err)
		require.Len(t, secrets, 1)
		assert.Equal(t, createdSecret.ID, secrets[0].ID)

		// 4. LIST with values
		secretsWithValues, err := db.ListUserSecretsWithValues(ctx, testUser.ID)
		require.NoError(t, err)
		require.Len(t, secretsWithValues, 1)
		assert.Equal(t, "workflow-value", secretsWithValues[0].Value)

		// 5. UPDATE (partial - only description)
		updateParams := database.UpdateUserSecretByUserIDAndNameParams{
			UserID:            testUser.ID,
			Name:              "workflow-secret",
			UpdateDescription: true,
			Description:       "Updated workflow description",
		}

		updatedSecret, err := db.UpdateUserSecretByUserIDAndName(ctx, updateParams)
		require.NoError(t, err)
		assert.Equal(t, "Updated workflow description", updatedSecret.Description)
		assert.Equal(t, "workflow-value", updatedSecret.Value) // Value unchanged
		assert.Equal(t, "WORKFLOW_ENV", updatedSecret.EnvName) // EnvName unchanged

		// 6. DELETE
		_, err = db.DeleteUserSecretByUserIDAndName(ctx, database.DeleteUserSecretByUserIDAndNameParams{
			UserID: testUser.ID,
			Name:   "workflow-secret",
		})
		require.NoError(t, err)

		// Verify deletion
		_, err = db.GetUserSecretByUserIDAndName(ctx, readByNameParams)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "no rows in result set")

		// Verify list is empty
		secrets, err = db.ListUserSecrets(ctx, testUser.ID)
		require.NoError(t, err)
		assert.Len(t, secrets, 0)
	})

	t.Run("UniqueConstraints", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		// Create a new user for this test
		testUser := dbgen.User(t, db, database.User{})

		// Create first secret
		secret1 := dbgen.UserSecret(t, db, database.UserSecret{
			UserID:      testUser.ID,
			Name:        "unique-test",
			Description: "First secret",
			Value:       "value1",
			EnvName:     "UNIQUE_ENV",
			FilePath:    "/unique/path",
		})

		// Try to create another secret with the same name (should fail)
		_, err := db.CreateUserSecret(ctx, database.CreateUserSecretParams{
			UserID:      testUser.ID,
			Name:        "unique-test", // Same name
			Description: "Second secret",
			Value:       "value2",
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicate key value")

		// Try to create another secret with the same env_name (should fail)
		_, err = db.CreateUserSecret(ctx, database.CreateUserSecretParams{
			UserID:      testUser.ID,
			Name:        "unique-test-2",
			Description: "Second secret",
			Value:       "value2",
			EnvName:     "UNIQUE_ENV", // Same env_name
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicate key value")

		// Try to create another secret with the same file_path (should fail)
		_, err = db.CreateUserSecret(ctx, database.CreateUserSecretParams{
			UserID:      testUser.ID,
			Name:        "unique-test-3",
			Description: "Second secret",
			Value:       "value2",
			FilePath:    "/unique/path", // Same file_path
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "duplicate key value")

		// Create secret with empty env_name and file_path. A target-less
		// secret must be disabled to satisfy the
		// user_secrets_enabled_requires_target constraint.
		secret2 := dbgen.UserSecret(t, db, database.UserSecret{
			UserID:      testUser.ID,
			Name:        "unique-test-4",
			Description: "Second secret",
			Value:       "value2",
			EnvName:     "", // Empty env_name
			FilePath:    "", // Empty file_path
		}, func(params *database.CreateUserSecretParams) {
			params.Enabled = false
		})

		// Verify both secrets exist
		_, err = db.GetUserSecretByUserIDAndName(ctx, database.GetUserSecretByUserIDAndNameParams{
			UserID: testUser.ID, Name: secret1.Name,
		})
		require.NoError(t, err)
		_, err = db.GetUserSecretByUserIDAndName(ctx, database.GetUserSecretByUserIDAndNameParams{
			UserID: testUser.ID, Name: secret2.Name,
		})
		require.NoError(t, err)
	})
}

// TestUserSecretsEnabledRequiresTargetConstraint verifies the
// user_secrets_enabled_requires_target CHECK constraint. It is the
// race-safe backstop for the injection-target invariant: the API's
// post-state check can be defeated by two concurrent PATCHes that each
// clear a different target, so the database must reject an enabled row
// with no target.
func TestUserSecretsEnabledRequiresTargetConstraint(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)
	user := dbgen.User(t, db, database.User{})

	// A disabled secret may have no target.
	disabled, err := db.CreateUserSecret(ctx, database.CreateUserSecretParams{
		ID:       uuid.New(),
		UserID:   user.ID,
		Name:     "disabled-no-target",
		Value:    "v",
		EnvName:  "",
		FilePath: "",
		Enabled:  false,
	})
	require.NoError(t, err)

	// Enabling a target-less secret must be rejected by the constraint.
	_, err = db.UpdateUserSecretByUserIDAndName(ctx, database.UpdateUserSecretByUserIDAndNameParams{
		UserID:        user.ID,
		Name:          disabled.Name,
		UpdateEnabled: true,
		Enabled:       true,
	})
	require.True(t, database.IsCheckViolation(err, database.CheckUserSecretsEnabledRequiresTarget),
		"enabling a target-less secret should violate the constraint, got: %v", err)

	// An enabled secret with both targets set.
	enabled, err := db.CreateUserSecret(ctx, database.CreateUserSecretParams{
		ID:       uuid.New(),
		UserID:   user.ID,
		Name:     "enabled-both",
		Value:    "v",
		EnvName:  "ENABLED_BOTH",
		FilePath: "~/enabled-both",
		Enabled:  true,
	})
	require.NoError(t, err)

	// Clearing both targets while the secret stays enabled (the race
	// outcome) must be rejected.
	_, err = db.UpdateUserSecretByUserIDAndName(ctx, database.UpdateUserSecretByUserIDAndNameParams{
		UserID:         user.ID,
		Name:           enabled.Name,
		UpdateEnvName:  true,
		EnvName:        "",
		UpdateFilePath: true,
		FilePath:       "",
	})
	require.True(t, database.IsCheckViolation(err, database.CheckUserSecretsEnabledRequiresTarget),
		"clearing both targets of an enabled secret should violate the constraint, got: %v", err)

	// Clearing both targets and disabling in the same update is allowed.
	updated, err := db.UpdateUserSecretByUserIDAndName(ctx, database.UpdateUserSecretByUserIDAndNameParams{
		UserID:         user.ID,
		Name:           enabled.Name,
		UpdateEnvName:  true,
		EnvName:        "",
		UpdateFilePath: true,
		FilePath:       "",
		UpdateEnabled:  true,
		Enabled:        false,
	})
	require.NoError(t, err)
	require.False(t, updated.Enabled)
	require.Empty(t, updated.EnvName)
	require.Empty(t, updated.FilePath)
}

// TestUserSecretsSoftDeleteTrigger verifies that a user's secrets
// are deleted when the user is soft-deleted.
func TestUserSecretsSoftDeleteTrigger(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	// userA will be soft-deleted.
	userA := dbgen.User(t, db, database.User{})
	secretA1 := dbgen.UserSecret(t, db, database.UserSecret{
		UserID:   userA.ID,
		Name:     "secret-a-1",
		Value:    "value-a-1",
		EnvName:  "SECRET_A_1",
		FilePath: "/secrets/a/1",
	})
	secretA2 := dbgen.UserSecret(t, db, database.UserSecret{
		UserID:   userA.ID,
		Name:     "secret-a-2",
		Value:    "value-a-2",
		EnvName:  "SECRET_A_2",
		FilePath: "/secrets/a/2",
	})

	// Sanity-check the existing trigger behavior. An API key for
	// userA should also be wiped on soft-delete.
	_, _ = dbgen.APIKey(t, db, database.APIKey{UserID: userA.ID})

	userB := dbgen.User(t, db, database.User{})
	secretB := dbgen.UserSecret(t, db, database.UserSecret{
		UserID:   userB.ID,
		Name:     "secret-b",
		Value:    "value-b",
		EnvName:  "SECRET_B",
		FilePath: "/secrets/b",
	})

	require.NoError(t, db.UpdateUserDeletedByID(ctx, userA.ID))

	// userA's secrets are removed after soft-deletion.
	_, err := db.GetUserSecretByID(ctx, secretA1.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
	_, err = db.GetUserSecretByID(ctx, secretA2.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// userA's API key is also removed.
	apiKeysA, err := db.GetAPIKeysByUserID(ctx, database.GetAPIKeysByUserIDParams{
		UserID:    userA.ID,
		LoginType: userA.LoginType,
	})
	require.NoError(t, err)
	require.Empty(t, apiKeysA)

	// userB's secret is unaffected.
	got, err := db.GetUserSecretByID(ctx, secretB.ID)
	require.NoError(t, err)
	require.Equal(t, secretB.ID, got.ID)

	// Trying to insert a new secret for the soft-deleted userA must fail.
	_, err = db.CreateUserSecret(ctx, database.CreateUserSecretParams{
		ID:       uuid.New(),
		UserID:   userA.ID,
		Name:     "post-delete",
		Value:    "value",
		EnvName:  "POST_DELETE_ENV",
		FilePath: "/secrets/post-delete",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "Cannot create user_secret for deleted user")
}

// TestOrgMembersSoftDeleteTrigger verifies that a user's organization
// memberships (and transitively their group memberships) are deleted
// when the user is soft-deleted.
func TestOrgMembersSoftDeleteTrigger(t *testing.T) {
	t.Parallel()

	// SingleOrg verifies the basic case: one org, one group, and a
	// control user whose membership must survive.
	t.Run("SingleOrg", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitMedium)

		org := dbgen.Organization(t, db, database.Organization{})

		// userA will be soft-deleted.
		userA := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         userA.ID,
		})

		// Add userA to a group in the org (should be cleaned up transitively).
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{
			UserID:  userA.ID,
			GroupID: group.ID,
		})

		// userB is a control; their membership must not be touched.
		userB := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org.ID,
			UserID:         userB.ID,
		})
		dbgen.GroupMember(t, db, database.GroupMemberTable{
			UserID:  userB.ID,
			GroupID: group.ID,
		})

		// Soft-delete userA.
		require.NoError(t, db.UpdateUserDeletedByID(ctx, userA.ID))

		// userA should no longer appear in the organization.
		orgMembers, err := db.OrganizationMembers(ctx, database.OrganizationMembersParams{
			OrganizationID: org.ID,
		})
		require.NoError(t, err)
		var memberIDs []uuid.UUID
		for _, m := range orgMembers {
			memberIDs = append(memberIDs, m.OrganizationMember.UserID)
		}
		require.NotContains(t, memberIDs, userA.ID)
		require.Contains(t, memberIDs, userB.ID)

		// The raw org membership rows should also be gone (not just hidden).
		rawOrgs, err := db.GetOrganizationIDsByMemberIDs(ctx, []uuid.UUID{userA.ID})
		require.NoError(t, err)
		require.Empty(t, rawOrgs, "zombie org membership rows should not exist after soft-delete")

		// userA's group membership should also be removed by the cascading trigger.
		groupMembers, err := db.GetGroupMembersByGroupID(ctx, database.GetGroupMembersByGroupIDParams{
			GroupID:       group.ID,
			IncludeSystem: true,
		})
		require.NoError(t, err)
		var groupMemberIDs []uuid.UUID
		for _, gm := range groupMembers {
			groupMemberIDs = append(groupMemberIDs, gm.UserID)
		}
		require.NotContains(t, groupMemberIDs, userA.ID)
		require.Contains(t, groupMemberIDs, userB.ID)
	})

	// MultipleOrgs verifies that memberships are cleaned up across
	// every organization the deleted user belonged to.
	t.Run("MultipleOrgs", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitMedium)

		org1 := dbgen.Organization(t, db, database.Organization{})
		org2 := dbgen.Organization(t, db, database.Organization{})

		// userA will be soft-deleted. They belong to both orgs.
		userA := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org1.ID,
			UserID:         userA.ID,
		})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org2.ID,
			UserID:         userA.ID,
		})

		// Add userA to a group in each org.
		group1 := dbgen.Group(t, db, database.Group{OrganizationID: org1.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{
			UserID:  userA.ID,
			GroupID: group1.ID,
		})
		group2 := dbgen.Group(t, db, database.Group{OrganizationID: org2.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{
			UserID:  userA.ID,
			GroupID: group2.ID,
		})

		// userB stays in org1 as a control.
		userB := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: org1.ID,
			UserID:         userB.ID,
		})
		dbgen.GroupMember(t, db, database.GroupMemberTable{
			UserID:  userB.ID,
			GroupID: group1.ID,
		})

		// Soft-delete userA.
		require.NoError(t, db.UpdateUserDeletedByID(ctx, userA.ID))

		// userA should be gone from both orgs.
		for _, org := range []database.Organization{org1, org2} {
			members, err := db.OrganizationMembers(ctx, database.OrganizationMembersParams{
				OrganizationID: org.ID,
			})
			require.NoError(t, err)
			for _, m := range members {
				require.NotEqual(t, userA.ID, m.OrganizationMember.UserID,
					"userA should not appear in org %s", org.ID)
			}
		}

		// No raw org membership rows should remain.
		rawOrgs, err := db.GetOrganizationIDsByMemberIDs(ctx, []uuid.UUID{userA.ID})
		require.NoError(t, err)
		require.Empty(t, rawOrgs, "zombie org membership rows should not exist after soft-delete")

		// Group memberships in both orgs should be cleaned up.
		for _, g := range []struct {
			name    string
			groupID uuid.UUID
		}{
			{"org1-group", group1.ID},
			{"org2-group", group2.ID},
		} {
			groupMembers, err := db.GetGroupMembersByGroupID(ctx, database.GetGroupMembersByGroupIDParams{
				GroupID:       g.groupID,
				IncludeSystem: true,
			})
			require.NoError(t, err, g.name)
			for _, gm := range groupMembers {
				require.NotEqual(t, userA.ID, gm.UserID, g.name)
			}
		}

		// userB's memberships are unaffected.
		org1Members, err := db.OrganizationMembers(ctx, database.OrganizationMembersParams{
			OrganizationID: org1.ID,
		})
		require.NoError(t, err)
		var org1MemberIDs []uuid.UUID
		for _, m := range org1Members {
			org1MemberIDs = append(org1MemberIDs, m.OrganizationMember.UserID)
		}
		require.Contains(t, org1MemberIDs, userB.ID)
	})
}

func TestUserSecretsAuthorization(t *testing.T) {
	t.Parallel()

	// Use raw database and wrap with dbauthz for authorization testing
	db, _ := dbtestutil.NewDB(t)
	authorizer := rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry())
	authDB := dbauthz.New(db, authorizer, slogtest.Make(t, &slogtest.Options{}), coderdtest.AccessControlStorePointer())

	// Create test users
	user1 := dbgen.User(t, db, database.User{})
	user2 := dbgen.User(t, db, database.User{})
	owner := dbgen.User(t, db, database.User{})
	orgAdmin := dbgen.User(t, db, database.User{})

	// Create organization for org-scoped roles
	org := dbgen.Organization(t, db, database.Organization{})

	// Create secrets for users
	_ = dbgen.UserSecret(t, db, database.UserSecret{
		UserID:      user1.ID,
		Name:        "user1-secret",
		Description: "User 1's secret",
		Value:       "user1-value",
	})

	_ = dbgen.UserSecret(t, db, database.UserSecret{
		UserID:      user2.ID,
		Name:        "user2-secret",
		Description: "User 2's secret",
		Value:       "user2-value",
	})

	testCases := []struct {
		name           string
		subject        rbac.Subject
		lookupUserID   uuid.UUID
		lookupName     string
		expectedAccess bool
	}{
		{
			name: "UserCanAccessOwnSecrets",
			subject: rbac.Subject{
				ID:    user1.ID.String(),
				Roles: rbac.RoleIdentifiers{rbac.RoleMember()},
				Scope: rbac.ScopeAll,
			},
			lookupUserID:   user1.ID,
			lookupName:     "user1-secret",
			expectedAccess: true,
		},
		{
			name: "UserCannotAccessOtherUserSecrets",
			subject: rbac.Subject{
				ID:    user1.ID.String(),
				Roles: rbac.RoleIdentifiers{rbac.RoleMember()},
				Scope: rbac.ScopeAll,
			},
			lookupUserID:   user2.ID,
			lookupName:     "user2-secret",
			expectedAccess: false,
		},
		{
			name: "OwnerCannotAccessUserSecrets",
			subject: rbac.Subject{
				ID:    owner.ID.String(),
				Roles: rbac.RoleIdentifiers{rbac.RoleOwner()},
				Scope: rbac.ScopeAll,
			},
			lookupUserID:   user1.ID,
			lookupName:     "user1-secret",
			expectedAccess: false,
		},
		{
			name: "OrgAdminCannotAccessUserSecrets",
			subject: rbac.Subject{
				ID:    orgAdmin.ID.String(),
				Roles: rbac.RoleIdentifiers{rbac.ScopedRoleOrgAdmin(org.ID)},
				Scope: rbac.ScopeAll,
			},
			lookupUserID:   user1.ID,
			lookupName:     "user1-secret",
			expectedAccess: false,
		},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitMedium)

			authCtx := dbauthz.As(ctx, tc.subject)

			_, err := authDB.GetUserSecretByUserIDAndName(authCtx, database.GetUserSecretByUserIDAndNameParams{
				UserID: tc.lookupUserID,
				Name:   tc.lookupName,
			})

			if tc.expectedAccess {
				require.NoError(t, err, "expected access to be granted")
			} else {
				require.Error(t, err, "expected access to be denied")
				assert.True(t, dbauthz.IsNotAuthorizedError(err), "expected authorization error")
			}
		})
	}
}

func TestUpdateWorkspaceBuildOrchestrationRetryByIDMaxAttempts(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	versionJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
	})
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		JobID:          versionJob.ID,
	})
	template := dbgen.Template(t, db, database.Template{
		OrganizationID:  org.ID,
		ActiveVersionID: version.ID,
		CreatedBy:       user.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		TemplateID:     template.ID,
	})
	buildJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
	})
	parentBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: version.ID,
		InitiatorID:       user.ID,
		JobID:             buildJob.ID,
		Transition:        database.WorkspaceTransitionStop,
	})

	// Given: a pending orchestration row.
	now := dbtime.Now()
	orchestration, err := db.InsertWorkspaceBuildOrchestration(ctx, database.InsertWorkspaceBuildOrchestrationParams{
		ID:                       uuid.New(),
		CreatedAt:                now,
		UpdatedAt:                now,
		ParentBuildID:            parentBuild.ID,
		ChildTransition:          database.WorkspaceTransitionStart,
		ChildRichParameterValues: json.RawMessage("[]"),
	})
	require.NoError(t, err)
	require.Equal(t, workspace.ID, orchestration.WorkspaceID)

	const maxAttemptCount = 3
	const retryError = "some retryable child build failure"
	recordRetry := func(t *testing.T, wantAttempt int32, wantStatus string, wantNextRetry bool) {
		t.Helper()

		now := dbtime.Now()
		nextRetryAfter := now.Add(time.Minute)
		got, err := db.UpdateWorkspaceBuildOrchestrationRetryByID(ctx, database.UpdateWorkspaceBuildOrchestrationRetryByIDParams{
			Error: sql.NullString{
				String: retryError,
				Valid:  true,
			},
			NextRetryAfter:  nextRetryAfter,
			UpdatedAt:       now,
			ID:              orchestration.ID,
			MaxAttemptCount: maxAttemptCount,
		})
		require.NoError(t, err)
		require.Equal(t, wantAttempt, got.AttemptCount)
		require.Equal(t, wantStatus, got.Status)
		require.True(t, got.Error.Valid)
		require.Equal(t, retryError, got.Error.String)
		require.Equal(t, wantNextRetry, got.NextRetryAfter.Valid)
		if wantNextRetry {
			require.False(t, got.NextRetryAfter.Time.Before(nextRetryAfter))
		}
	}

	// When: retryable child build failures are recorded until one
	// attempt remains.
	recordRetry(t, 1, "pending", true)
	recordRetry(t, 2, "pending", true)

	// Then: the next attempt fails the row, clears its retry delay,
	// and prevents further retry updates.
	recordRetry(t, 3, "failed", false)
	_, err = db.UpdateWorkspaceBuildOrchestrationRetryByID(ctx, database.UpdateWorkspaceBuildOrchestrationRetryByIDParams{
		Error: sql.NullString{
			String: retryError,
			Valid:  true,
		},
		NextRetryAfter:  dbtime.Now().Add(time.Minute),
		UpdatedAt:       dbtime.Now(),
		ID:              orchestration.ID,
		MaxAttemptCount: maxAttemptCount,
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestUpdateWorkspaceBuildOrchestrationRetryByIDPendingGateUnderContention(t *testing.T) {
	t.Parallel()

	db, _, _ := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	versionJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
	})
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		JobID:          versionJob.ID,
	})
	template := dbgen.Template(t, db, database.Template{
		OrganizationID:  org.ID,
		ActiveVersionID: version.ID,
		CreatedBy:       user.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		TemplateID:     template.ID,
	})
	buildJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
	})
	parentBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: version.ID,
		InitiatorID:       user.ID,
		JobID:             buildJob.ID,
		Transition:        database.WorkspaceTransitionStop,
	})

	// Given: a pending orchestration row.
	now := dbtime.Now()
	orchestration, err := db.InsertWorkspaceBuildOrchestration(ctx, database.InsertWorkspaceBuildOrchestrationParams{
		ID:                       uuid.New(),
		CreatedAt:                now,
		UpdatedAt:                now,
		ParentBuildID:            parentBuild.ID,
		ChildTransition:          database.WorkspaceTransitionStart,
		ChildRichParameterValues: json.RawMessage("[]"),
	})
	require.NoError(t, err)

	const retryError = "some retryable child build failure"
	type retryResult struct {
		orchestration database.WorkspaceBuildOrchestration
		err           error
	}
	firstUpdated := make(chan retryResult, 1)
	releaseFirst := make(chan struct{})
	firstErr := make(chan error, 1)
	secondStarted := make(chan struct{}, 1)
	secondErr := make(chan error, 1)
	secondDone := make(chan struct{})

	// When: one retry update terminalizes the row while another
	// worker races to retry the same pending row.
	go func() {
		err := db.InTx(func(tx database.Store) error {
			got, err := tx.UpdateWorkspaceBuildOrchestrationRetryByID(ctx, database.UpdateWorkspaceBuildOrchestrationRetryByIDParams{
				Error: sql.NullString{
					String: retryError,
					Valid:  true,
				},
				NextRetryAfter: dbtime.Now().Add(time.Minute),
				UpdatedAt:      dbtime.Now(),
				ID:             orchestration.ID,
				// Use a single allowed retry so the winning update
				// immediately terminalizes the row.
				MaxAttemptCount: 1,
			})
			if err != nil {
				firstUpdated <- retryResult{err: err}
				return err
			}
			firstUpdated <- retryResult{orchestration: got}
			<-releaseFirst
			return nil
		}, nil)
		firstErr <- err
	}()

	firstResult := <-firstUpdated
	require.NoError(t, firstResult.err)

	go func() {
		secondStarted <- struct{}{}
		_, err := db.UpdateWorkspaceBuildOrchestrationRetryByID(ctx, database.UpdateWorkspaceBuildOrchestrationRetryByIDParams{
			Error: sql.NullString{
				String: retryError,
				Valid:  true,
			},
			NextRetryAfter:  dbtime.Now().Add(time.Minute),
			UpdatedAt:       dbtime.Now(),
			ID:              orchestration.ID,
			MaxAttemptCount: 1,
		})
		secondErr <- err
		close(secondDone)
	}()

	<-secondStarted
	// Then: while the first transaction is held open, the second
	// update does not complete.
	require.Never(t, func() bool {
		select {
		case <-secondDone:
			return true
		default:
			return false
		}
	}, time.Second, testutil.IntervalFast)

	close(releaseFirst)
	require.NoError(t, <-firstErr)

	// Then: after the first transaction commits the failed status, the
	// second update rechecks the pending gate and affects no rows.
	require.ErrorIs(t, <-secondErr, sql.ErrNoRows)
}

func TestGetNextPendingWorkspaceBuildOrchestrationForUpdateRetryDelay(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	versionJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
	})
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		JobID:          versionJob.ID,
	})
	template := dbgen.Template(t, db, database.Template{
		OrganizationID:  org.ID,
		ActiveVersionID: version.ID,
		CreatedBy:       user.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		TemplateID:     template.ID,
	})

	var buildNumber int32
	createOrchestration := func(t *testing.T, createdAt time.Time) database.WorkspaceBuildOrchestration {
		t.Helper()

		buildNumber++
		buildJob := database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
		}
		setJobStatus(t, database.ProvisionerJobStatusSucceeded, &buildJob)
		buildJob = dbgen.ProvisionerJob(t, db, nil, buildJob)
		parentBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: version.ID,
			InitiatorID:       user.ID,
			JobID:             buildJob.ID,
			BuildNumber:       buildNumber,
			Transition:        database.WorkspaceTransitionStop,
		})

		orchestration, err := db.InsertWorkspaceBuildOrchestration(ctx, database.InsertWorkspaceBuildOrchestrationParams{
			ID:                       uuid.New(),
			CreatedAt:                createdAt,
			UpdatedAt:                createdAt,
			ParentBuildID:            parentBuild.ID,
			ChildTransition:          database.WorkspaceTransitionStart,
			ChildRichParameterValues: json.RawMessage("[]"),
		})
		require.NoError(t, err)
		require.Equal(t, workspace.ID, orchestration.WorkspaceID)
		return orchestration
	}

	claimNext := func(t *testing.T) (database.WorkspaceBuildOrchestration, error) {
		t.Helper()

		var orchestration database.WorkspaceBuildOrchestration
		err := db.InTx(func(tx database.Store) error {
			var err error
			orchestration, err = tx.GetNextPendingWorkspaceBuildOrchestrationForUpdate(ctx)
			return err
		}, nil)
		return orchestration, err
	}

	baseTime := dbtime.Now().Add(-time.Hour)

	// Given: an old pending orchestration row with a future retry delay.
	delayed := createOrchestration(t, baseTime)
	_, err := db.UpdateWorkspaceBuildOrchestrationRetryByID(ctx, database.UpdateWorkspaceBuildOrchestrationRetryByIDParams{
		Error: sql.NullString{
			String: "retry later",
			Valid:  true,
		},
		NextRetryAfter:  dbtime.Now().Add(time.Hour),
		UpdatedAt:       dbtime.Now(),
		ID:              delayed.ID,
		MaxAttemptCount: 3,
	})
	require.NoError(t, err)

	// When: the orchestrator claims the next eligible row.
	_, err = claimNext(t)

	// Then: no row is claimed before the retry time.
	require.ErrorIs(t, err, sql.ErrNoRows)

	// When: a later row is eligible immediately.
	eligible := createOrchestration(t, baseTime.Add(time.Minute))

	// Then: the old delayed row does not block the later eligible row.
	got, err := claimNext(t)
	require.NoError(t, err)
	require.Equal(t, eligible.ID, got.ID)

	// When: the delayed row's retry time has passed.
	_, err = db.UpdateWorkspaceBuildOrchestrationRetryByID(ctx, database.UpdateWorkspaceBuildOrchestrationRetryByIDParams{
		Error: sql.NullString{
			String: "retry now",
			Valid:  true,
		},
		NextRetryAfter:  dbtime.Now().Add(-time.Minute),
		UpdatedAt:       dbtime.Now(),
		ID:              delayed.ID,
		MaxAttemptCount: 3,
	})
	require.NoError(t, err)

	// Then: the delayed row is eligible again and is claimed first
	// because it is older than the later row.
	got, err = claimNext(t)
	require.NoError(t, err)
	require.Equal(t, delayed.ID, got.ID)
}

func TestUpdateWorkspaceBuildOrchestrationCompletedByIDWorkspaceMismatch(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	versionJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
	})
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		JobID:          versionJob.ID,
	})
	template := dbgen.Template(t, db, database.Template{
		OrganizationID:  org.ID,
		ActiveVersionID: version.ID,
		CreatedBy:       user.ID,
	})

	parentWorkspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		TemplateID:     template.ID,
	})
	otherWorkspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		TemplateID:     template.ID,
	})

	parentJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
	})
	parentBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		WorkspaceID:       parentWorkspace.ID,
		TemplateVersionID: version.ID,
		InitiatorID:       user.ID,
		JobID:             parentJob.ID,
		Transition:        database.WorkspaceTransitionStop,
	})

	// Given: a pending orchestration row.
	orchestration, err := db.InsertWorkspaceBuildOrchestration(ctx, database.InsertWorkspaceBuildOrchestrationParams{
		ID:                       uuid.New(),
		CreatedAt:                dbtime.Now(),
		UpdatedAt:                dbtime.Now(),
		ParentBuildID:            parentBuild.ID,
		ChildTransition:          database.WorkspaceTransitionStart,
		ChildRichParameterValues: json.RawMessage("[]"),
	})
	require.NoError(t, err)
	require.Equal(t, parentWorkspace.ID, orchestration.WorkspaceID)

	// Given: a child build whose workspace does not match the parent
	// build's workspace.
	childJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
	})
	childBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		WorkspaceID:       otherWorkspace.ID,
		TemplateVersionID: version.ID,
		InitiatorID:       user.ID,
		JobID:             childJob.ID,
		Transition:        database.WorkspaceTransitionStart,
	})

	// When: the orchestration is completed with the child build.
	_, err = db.UpdateWorkspaceBuildOrchestrationCompletedByID(ctx, database.UpdateWorkspaceBuildOrchestrationCompletedByIDParams{
		ID:           orchestration.ID,
		ChildBuildID: uuid.NullUUID{UUID: childBuild.ID, Valid: true},
		UpdatedAt:    dbtime.Now(),
	})

	// Then: the composite foreign key rejects the mismatched child build.
	require.Error(t, err)
	require.True(t, database.IsForeignKeyViolation(err))
}

func TestInsertWorkspaceBuildOrchestrationPresetRequiresVersion(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	versionJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
	})
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		JobID:          versionJob.ID,
	})
	template := dbgen.Template(t, db, database.Template{
		OrganizationID:  org.ID,
		ActiveVersionID: version.ID,
		CreatedBy:       user.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		TemplateID:     template.ID,
	})
	parentJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
	})

	// Given: a parent build, a child preset, no child template
	// version.
	parentBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: version.ID,
		InitiatorID:       user.ID,
		JobID:             parentJob.ID,
		Transition:        database.WorkspaceTransitionStop,
	})
	preset := dbgen.Preset(t, db, database.InsertPresetParams{
		TemplateVersionID: version.ID,
	})

	// When: the orchestration row is inserted.
	_, err := db.InsertWorkspaceBuildOrchestration(ctx, database.InsertWorkspaceBuildOrchestrationParams{
		ID:              uuid.New(),
		CreatedAt:       dbtime.Now(),
		UpdatedAt:       dbtime.Now(),
		ParentBuildID:   parentBuild.ID,
		ChildTransition: database.WorkspaceTransitionStart,
		ChildTemplateVersionPresetID: uuid.NullUUID{
			UUID:  preset.ID,
			Valid: true,
		},
		ChildRichParameterValues: json.RawMessage("[]"),
	})

	// Then: the check constraint rejects the missing child template
	// version.
	require.Error(t, err)
	require.True(t, database.IsCheckViolation(err))
}

func TestInsertWorkspaceBuildOrchestrationPresetVersionMismatch(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	versionOneJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
	})
	versionOne := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		JobID:          versionOneJob.ID,
	})
	versionTwoJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeTemplateVersionImport,
	})
	versionTwo := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		JobID:          versionTwoJob.ID,
	})
	template := dbgen.Template(t, db, database.Template{
		OrganizationID:  org.ID,
		ActiveVersionID: versionOne.ID,
		CreatedBy:       user.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		TemplateID:     template.ID,
	})
	parentJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
	})

	// Given: a parent build and a child preset.
	parentBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: versionOne.ID,
		InitiatorID:       user.ID,
		JobID:             parentJob.ID,
		Transition:        database.WorkspaceTransitionStop,
	})
	preset := dbgen.Preset(t, db, database.InsertPresetParams{
		TemplateVersionID: versionOne.ID,
	})

	// When: the orchestration row is inserted with a different child
	// template version.
	_, err := db.InsertWorkspaceBuildOrchestration(ctx, database.InsertWorkspaceBuildOrchestrationParams{
		ID:              uuid.New(),
		CreatedAt:       dbtime.Now(),
		UpdatedAt:       dbtime.Now(),
		ParentBuildID:   parentBuild.ID,
		ChildTransition: database.WorkspaceTransitionStart,
		ChildTemplateVersionID: uuid.NullUUID{
			UUID:  versionTwo.ID,
			Valid: true,
		},
		ChildTemplateVersionPresetID: uuid.NullUUID{
			UUID:  preset.ID,
			Valid: true,
		},
		ChildRichParameterValues: json.RawMessage("[]"),
	})

	// Then: the composite foreign key rejects the preset/version
	// mismatch.
	require.Error(t, err)
	require.True(t, database.IsForeignKeyViolation(err))
}

func TestWorkspaceBuildDeadlineConstraint(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	template := dbgen.Template(t, db, database.Template{
		CreatedBy:      user.ID,
		OrganizationID: org.ID,
	})
	templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OwnerID:    user.ID,
		TemplateID: template.ID,
		Name:       "test-workspace",
		Deleted:    false,
	})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID: org.ID,
		InitiatorID:    database.PrebuildsSystemUserID,
		Provisioner:    database.ProvisionerTypeEcho,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		StartedAt:      sql.NullTime{Time: time.Now().Add(-time.Minute), Valid: true},
		CompletedAt:    sql.NullTime{Time: time.Now(), Valid: true},
	})
	workspaceBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: templateVersion.ID,
		JobID:             job.ID,
		BuildNumber:       1,
	})

	cases := []struct {
		name        string
		deadline    time.Time
		maxDeadline time.Time
		expectOK    bool
	}{
		{
			name:        "no deadline or max_deadline",
			deadline:    time.Time{},
			maxDeadline: time.Time{},
			expectOK:    true,
		},
		{
			name:        "deadline set when max_deadline is not set",
			deadline:    time.Now().Add(time.Hour),
			maxDeadline: time.Time{},
			expectOK:    true,
		},
		{
			name:        "deadline before max_deadline",
			deadline:    time.Now().Add(-time.Hour),
			maxDeadline: time.Now().Add(time.Hour),
			expectOK:    true,
		},
		{
			name:        "deadline is max_deadline",
			deadline:    time.Now().Add(time.Hour),
			maxDeadline: time.Now().Add(time.Hour),
			expectOK:    true,
		},

		{
			name:        "deadline after max_deadline",
			deadline:    time.Now().Add(time.Hour),
			maxDeadline: time.Now().Add(-time.Hour),
			expectOK:    false,
		},
		{
			name:        "deadline is not set when max_deadline is set",
			deadline:    time.Time{},
			maxDeadline: time.Now().Add(time.Hour),
			expectOK:    false,
		},
	}

	for _, c := range cases {
		err := db.UpdateWorkspaceBuildDeadlineByID(ctx, database.UpdateWorkspaceBuildDeadlineByIDParams{
			ID:          workspaceBuild.ID,
			Deadline:    c.deadline,
			MaxDeadline: c.maxDeadline,
			UpdatedAt:   time.Now(),
		})
		if c.expectOK {
			require.NoError(t, err)
		} else {
			require.Error(t, err)
			require.True(t, database.IsCheckViolation(err, database.CheckWorkspaceBuildsDeadlineBelowMaxDeadline))
		}
	}
}

func TestWorkspaceACLObjectConstraint(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	template := dbgen.Template(t, db, database.Template{
		CreatedBy:      user.ID,
		OrganizationID: org.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OwnerID:    user.ID,
		TemplateID: template.ID,
		Deleted:    false,
	})

	t.Run("GroupACLNull", func(t *testing.T) {
		t.Parallel()

		var nilACL database.WorkspaceACL

		ctx := testutil.Context(t, testutil.WaitLong)
		err := db.UpdateWorkspaceACLByID(ctx, database.UpdateWorkspaceACLByIDParams{
			ID:       workspace.ID,
			GroupACL: nilACL,
			UserACL:  database.WorkspaceACL{},
		})
		require.Error(t, err)
		require.True(t, database.IsCheckViolation(err, database.CheckGroupAclIsObject))
	})

	t.Run("UserACLNull", func(t *testing.T) {
		t.Parallel()

		var nilACL database.WorkspaceACL

		ctx := testutil.Context(t, testutil.WaitLong)
		err := db.UpdateWorkspaceACLByID(ctx, database.UpdateWorkspaceACLByIDParams{
			ID:       workspace.ID,
			GroupACL: database.WorkspaceACL{},
			UserACL:  nilACL,
		})
		require.Error(t, err)
		require.True(t, database.IsCheckViolation(err, database.CheckUserAclIsObject))
	})

	t.Run("ValidEmptyObjects", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		err := db.UpdateWorkspaceACLByID(ctx, database.UpdateWorkspaceACLByIDParams{
			ID:       workspace.ID,
			GroupACL: database.WorkspaceACL{},
			UserACL:  database.WorkspaceACL{},
		})
		require.NoError(t, err)
	})
}

// TestGetLatestWorkspaceBuildsByWorkspaceIDs populates the database with
// workspaces and builds. It then tests that
// GetLatestWorkspaceBuildsByWorkspaceIDs returns the latest build for some
// subset of the workspaces.
func TestGetLatestWorkspaceBuildsByWorkspaceIDs(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)

	org := dbgen.Organization(t, db, database.Organization{})
	admin := dbgen.User(t, db, database.User{})

	tv := dbfake.TemplateVersion(t, db).
		Seed(database.TemplateVersion{
			OrganizationID: org.ID,
			CreatedBy:      admin.ID,
		}).
		Do()

	users := make([]database.User, 5)
	wrks := make([][]database.WorkspaceTable, len(users))
	exp := make(map[uuid.UUID]database.WorkspaceBuild)
	for i := range users {
		users[i] = dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         users[i].ID,
			OrganizationID: org.ID,
		})

		// Each user gets 2 workspaces.
		wrks[i] = make([]database.WorkspaceTable, 2)
		for wi := range wrks[i] {
			wrks[i][wi] = dbgen.Workspace(t, db, database.WorkspaceTable{
				TemplateID: tv.Template.ID,
				OwnerID:    users[i].ID,
			})

			// Choose a deterministic number of builds per workspace
			// No more than 5 builds though, that would be excessive.
			for j := int32(1); int(j) <= (i+wi)%5; j++ {
				wb := dbfake.WorkspaceBuild(t, db, wrks[i][wi]).
					Seed(database.WorkspaceBuild{
						WorkspaceID: wrks[i][wi].ID,
						BuildNumber: j + 1,
					}).
					Do()

				exp[wrks[i][wi].ID] = wb.Build // Save the final workspace build
			}
		}
	}

	// Only take half the users. And only take 1 workspace per user for the test.
	// The others are just noice. This just queries a subset of workspaces and builds
	// to make sure the noise doesn't interfere with the results.
	assertWrks := wrks[:len(users)/2]
	ctx := testutil.Context(t, testutil.WaitLong)
	ids := slice.Convert[[]database.WorkspaceTable, uuid.UUID](assertWrks, func(pair []database.WorkspaceTable) uuid.UUID {
		return pair[0].ID
	})

	require.Greater(t, len(ids), 0, "expected some workspace ids for test")
	builds, err := db.GetLatestWorkspaceBuildsByWorkspaceIDs(ctx, ids)
	require.NoError(t, err)
	for _, b := range builds {
		expB, ok := exp[b.WorkspaceID]
		require.Truef(t, ok, "unexpected workspace build for workspace id %s", b.WorkspaceID)
		require.Equalf(t, expB.ID, b.ID, "unexpected workspace build id for workspace id %s", b.WorkspaceID)
		require.Equal(t, expB.BuildNumber, b.BuildNumber, "unexpected build number")
	}
}

func TestUsageEventsTrigger(t *testing.T) {
	t.Parallel()

	// This is not exposed in the querier interface intentionally.
	getDailyRows := func(ctx context.Context, sqlDB *sql.DB) []database.UsageEventsDaily {
		t.Helper()
		rows, err := sqlDB.QueryContext(ctx, "SELECT day, event_type, usage_data FROM usage_events_daily ORDER BY day ASC")
		require.NoError(t, err, "perform query")
		defer rows.Close()

		var out []database.UsageEventsDaily
		for rows.Next() {
			var row database.UsageEventsDaily
			err := rows.Scan(&row.Day, &row.EventType, &row.UsageData)
			require.NoError(t, err, "scan row")
			out = append(out, row)
		}
		return out
	}

	t.Run("OK", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)

		// Assert there are no daily rows.
		rows := getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 0)

		// Insert a usage event.
		err := db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "1",
			EventType: "dc_managed_agents_v1",
			EventData: []byte(`{"count": 41}`),
			CreatedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)

		// Assert there is one daily row that contains the correct data.
		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 1)
		require.Equal(t, "dc_managed_agents_v1", rows[0].EventType)
		require.JSONEq(t, `{"count": 41}`, string(rows[0].UsageData))
		// The read row might be `+0000` rather than `UTC` specifically, so just
		// ensure it's within 1 second of the expected time.
		require.WithinDuration(t, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), rows[0].Day, time.Second)

		// Insert a new usage event on the same UTC day, should increment the count.
		locSydney, err := time.LoadLocation("Australia/Sydney")
		require.NoError(t, err)
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "2",
			EventType: "dc_managed_agents_v1",
			EventData: []byte(`{"count": 1}`),
			// Insert it at a random point during the same day. Sydney is +1000 or
			// +1100, so 8am in Sydney is the previous day in UTC.
			CreatedAt: time.Date(2025, 1, 2, 8, 38, 57, 0, locSydney),
		})
		require.NoError(t, err)

		// There should still be only one daily row with the incremented count.
		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 1)
		require.Equal(t, "dc_managed_agents_v1", rows[0].EventType)
		require.JSONEq(t, `{"count": 42}`, string(rows[0].UsageData))
		require.WithinDuration(t, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), rows[0].Day, time.Second)

		// TODO: when we have a new event type, we should test that adding an
		// event with a different event type on the same day creates a new daily
		// row.

		// Insert a new usage event on a different day, should create a new daily
		// row.
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "3",
			EventType: "dc_managed_agents_v1",
			EventData: []byte(`{"count": 1}`),
			CreatedAt: time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)

		// There should now be two daily rows.
		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 2)
		// Output is sorted by day ascending, so the first row should be the
		// previous day's row.
		require.Equal(t, "dc_managed_agents_v1", rows[0].EventType)
		require.JSONEq(t, `{"count": 42}`, string(rows[0].UsageData))
		require.WithinDuration(t, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC), rows[0].Day, time.Second)
		require.Equal(t, "dc_managed_agents_v1", rows[1].EventType)
		require.JSONEq(t, `{"count": 1}`, string(rows[1].UsageData))
		require.WithinDuration(t, time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC), rows[1].Day, time.Second)
	})

	t.Run("HeartbeatAISeats", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)

		// Insert a heartbeat event.
		err := db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "hb-1",
			EventType: "hb_ai_seats_v1",
			EventData: []byte(`{"count": 10}`),
			CreatedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)

		rows := getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 1)
		require.Equal(t, "hb_ai_seats_v1", rows[0].EventType)
		require.JSONEq(t, `{"count": 10}`, string(rows[0].UsageData))

		// Insert a higher count on the same day. It should take the max.
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "hb-2",
			EventType: "hb_ai_seats_v1",
			EventData: []byte(`{"count": 50}`),
			CreatedAt: time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)

		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 1)
		require.JSONEq(t, `{"count": 50}`, string(rows[0].UsageData))

		// Insert a lower count on the same day. It should keep the max (50).
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "hb-3",
			EventType: "hb_ai_seats_v1",
			EventData: []byte(`{"count": 25}`),
			CreatedAt: time.Date(2025, 1, 1, 18, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)

		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 1)
		require.JSONEq(t, `{"count": 50}`, string(rows[0].UsageData))

		// Insert on a different day.
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "hb-4",
			EventType: "hb_ai_seats_v1",
			EventData: []byte(`{"count": 5}`),
			CreatedAt: time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)

		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 2)
		require.JSONEq(t, `{"count": 50}`, string(rows[0].UsageData))
		require.JSONEq(t, `{"count": 5}`, string(rows[1].UsageData))

		// Also insert a dc_managed_agents_v1 on the same first day to
		// verify different event types get separate daily rows.
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "dc-1",
			EventType: "dc_managed_agents_v1",
			EventData: []byte(`{"count": 7}`),
			CreatedAt: time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC),
		})
		require.NoError(t, err)

		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 3)
	})

	t.Run("HeartbeatAgentRuntime", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)

		insert := func(id, eventType, eventData string, createdAt time.Time) {
			t.Helper()
			err := db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
				ID:        id,
				EventType: eventType,
				EventData: []byte(eventData),
				CreatedAt: createdAt,
			})
			require.NoError(t, err)
		}
		requireDaily := func(wantUsageData ...string) {
			t.Helper()
			rows := getDailyRows(ctx, sqlDB)
			require.Len(t, rows, len(wantUsageData))
			for i, want := range wantUsageData {
				require.JSONEq(t, want, string(rows[i].UsageData))
			}
		}

		day1 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
		day2 := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC)

		insert("hb_agent_runtime_v1:2025-01-01_00:00:00", "hb_agent_runtime_v1", `{"runtime_ms": 1000}`, day1)
		requireDaily(`{"runtime_ms": 1000}`)

		// Unlike hb_ai_seats_v1, hourly runtime events are summed per day.
		insert("hb_agent_runtime_v1:2025-01-01_12:00:00", "hb_agent_runtime_v1", `{"runtime_ms": 500}`, day1.Add(12*time.Hour))
		requireDaily(`{"runtime_ms": 1500}`)

		// Zero-valued events (idle hours) do not change the sum.
		insert("hb_agent_runtime_v1:2025-01-01_18:00:00", "hb_agent_runtime_v1", `{"runtime_ms": 0}`, day1.Add(18*time.Hour))
		requireDaily(`{"runtime_ms": 1500}`)

		insert("hb_agent_runtime_v1:2025-01-02_00:00:00", "hb_agent_runtime_v1", `{"runtime_ms": 250}`, day2)
		requireDaily(`{"runtime_ms": 1500}`, `{"runtime_ms": 250}`)

		// Re-inserting a bucket under its deterministic id must not
		// double-count it: the daily rollup's AFTER INSERT trigger does not
		// fire for rows suppressed by the insert's ON CONFLICT (id)
		// arbiter.
		insert("hb_agent_runtime_v1:2025-01-01_00:00:00", "hb_agent_runtime_v1", `{"runtime_ms": 1000}`, day1)
		requireDaily(`{"runtime_ms": 1500}`, `{"runtime_ms": 250}`)

		// A different event type on the same day gets its own daily row.
		insert("hb-seats-1", "hb_ai_seats_v1", `{"count": 3}`, day2)
		rows := getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 3)

		// The same bucket under a different id is not an idempotent
		// re-insert but a duplicate that would double the SUM in
		// GetTotalUsageHBAgentRuntimeV1; the unique partial index
		// idx_usage_events_agent_runtime rejects it loudly instead of the
		// (id) arbiter silently dropping it.
		err := db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "different-id-same-bucket",
			EventType: "hb_agent_runtime_v1",
			EventData: []byte(`{"runtime_ms": 9999}`),
			CreatedAt: day1,
		})
		require.True(t, database.IsUniqueViolation(err, database.UniqueIndexUsageEventsAgentRuntime),
			"expected unique violation on idx_usage_events_agent_runtime, got %v", err)
		// The rejected row must not have reached the daily rollup either.
		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 3)
		require.JSONEq(t, `{"runtime_ms": 1500}`, string(rows[0].UsageData))

		// created_at must be the exact UTC hourly bucket start;
		// usage_events_agent_runtime_hour_aligned rejects a misaligned row
		// so it cannot skew the period a bucket is attributed to.
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "hb_agent_runtime_v1:misaligned",
			EventType: "hb_agent_runtime_v1",
			EventData: []byte(`{"runtime_ms": 100}`),
			CreatedAt: day1.Add(30 * time.Minute),
		})
		require.ErrorContains(t, err, string(database.CheckUsageEventsAgentRuntimeHourAligned))
		rows = getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 3)
		require.JSONEq(t, `{"runtime_ms": 1500}`, string(rows[0].UsageData))
	})

	t.Run("UnknownEventType", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)

		// Relax the usage_events.event_type check constraint to see what
		// happens when we insert a usage event that the trigger doesn't know
		// about.
		_, err := sqlDB.ExecContext(ctx, "ALTER TABLE usage_events DROP CONSTRAINT usage_event_type_check")
		require.NoError(t, err)

		// Insert a usage event with an unknown event type.
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        "broken",
			EventType: "dean's cool event",
			EventData: []byte(`{"my": "cool json"}`),
			CreatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		})
		require.ErrorContains(t, err, "Unhandled usage event type in aggregate_usage_event")

		// The event should've been blocked.
		var count int
		err = sqlDB.QueryRowContext(ctx, "SELECT COUNT(*) FROM usage_events WHERE id = 'broken'").Scan(&count)
		require.NoError(t, err)
		require.Equal(t, 0, count)

		// We should not have any daily rows.
		rows := getDailyRows(ctx, sqlDB)
		require.Len(t, rows, 0)
	})
}

func TestGetUsageEventsStats(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, _ := dbtestutil.NewDB(t)

	now := time.Date(2025, 6, 15, 12, 0, 0, 0, time.UTC)
	insert := func(id string, createdAt time.Time) {
		t.Helper()
		err := db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        id,
			EventType: "dc_managed_agents_v1",
			EventData: []byte(`{"count": 1}`),
			CreatedAt: createdAt,
		})
		require.NoError(t, err)
	}

	pendingNew := now.Add(-time.Hour)
	pendingOld := now.Add(-29 * 24 * time.Hour)
	insert("pending-new", pendingNew)
	insert("pending-old", pendingOld)
	// Exactly 30 days is no longer eligible to publish.
	insert("at-30d", now.Add(-30*24*time.Hour))
	insert("expired-old", now.Add(-59*24*time.Hour))
	// Exactly 60 days and older are outside the stats window.
	insert("at-60d", now.Add(-60*24*time.Hour))
	insert("too-old", now.Add(-61*24*time.Hour))
	insert("published", now.Add(-2*24*time.Hour))
	err := db.UpdateUsageEventsPostPublish(ctx, database.UpdateUsageEventsPostPublishParams{
		Now:             now,
		IDs:             []string{"published"},
		FailureMessages: []string{""},
		SetPublishedAts: []bool{true},
	})
	require.NoError(t, err)

	stats, err := db.GetUsageEventsStats(ctx, now)
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.PendingCount)
	require.EqualValues(t, 2, stats.ExpiredCount)
	require.WithinDuration(t, pendingOld, stats.OldestPendingCreatedAt, time.Second)
}

func TestGetTotalUsageHBAgentRuntimeV1(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, _ := dbtestutil.NewDB(t)

	// hb_agent_runtime_v1 events are one row per hourly bucket, created_at
	// set to the bucket start.
	hour := func(d, h int) time.Time {
		return time.Date(2025, 1, d, h, 0, 0, 0, time.UTC)
	}
	// The event type and payload are built from the producer's types rather
	// than hand-written literals, so a rename in usagetypes fails this test
	// instead of leaving the query silently summing a key nothing writes.
	insert := func(id string, runtimeMs int64, createdAt time.Time) {
		t.Helper()
		event := usagetypes.HBAgentRuntime{RuntimeMs: runtimeMs}
		eventData, err := json.Marshal(event.Fields())
		require.NoError(t, err)
		err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        id,
			EventType: string(event.EventType()),
			EventData: eventData,
			CreatedAt: createdAt,
		})
		require.NoError(t, err)
	}
	total := func(start, end time.Time) int64 {
		t.Helper()
		got, err := db.GetTotalUsageHBAgentRuntimeV1(ctx, database.GetTotalUsageHBAgentRuntimeV1Params{
			StartTime: start,
			EndTime:   end,
		})
		require.NoError(t, err)
		return got
	}

	// No events at all sums to zero rather than NULL.
	require.EqualValues(t, 0, total(hour(1, 0), hour(5, 0)))

	insert("rt-d1h0", 1000, hour(1, 0))
	insert("rt-d1h12", 500, hour(1, 12))
	insert("rt-d1h18", 0, hour(1, 18))
	insert("rt-d2h0", 250, hour(2, 0))
	insert("rt-d4h0", 7, hour(4, 0))

	// A multi-day range sums every bucket it covers.
	require.EqualValues(t, 1757, total(hour(1, 0), hour(5, 0)))

	// The start bound is inclusive and the end bound is exclusive: a bucket
	// starting exactly at the end timestamp belongs to the next period.
	require.EqualValues(t, 1500, total(hour(1, 0), hour(2, 0)))
	require.EqualValues(t, 1750, total(hour(1, 0), hour(2, 1)))
	require.EqualValues(t, 250, total(hour(2, 0), hour(4, 0)))
	require.EqualValues(t, 0, total(hour(3, 0), hour(4, 0)))

	// Bounds are exact timestamps rather than whole days: a period starting
	// mid-day excludes that day's earlier buckets.
	require.EqualValues(t, 757, total(hour(1, 12), hour(5, 0)))

	// A non-UTC timestamp addresses the same instant. Sydney is UTC+11 in
	// January, so 23:00 on Jan 1 in Sydney is 12:00 on Jan 1 in UTC.
	locSydney, err := time.LoadLocation("Australia/Sydney")
	require.NoError(t, err)
	require.EqualValues(t, 750, total(
		time.Date(2025, 1, 1, 23, 0, 0, 0, locSydney),
		time.Date(2025, 1, 2, 12, 0, 0, 0, locSydney),
	))

	// Other event types are never mixed in, even when they carry a
	// runtime_ms key: without the event_type filter this would add 9999.
	err = db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
		ID:        "seats-1",
		EventType: "hb_ai_seats_v1",
		EventData: []byte(`{"count": 1, "runtime_ms": 9999}`),
		CreatedAt: hour(1, 0),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1757, total(hour(1, 0), hour(5, 0)))
}

func TestGetTotalChatMessageRuntimeMsInRange(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)

	rangeStart := time.Date(2025, 3, 10, 10, 0, 0, 0, time.UTC)
	rangeEnd := rangeStart.Add(time.Hour)

	total, err := db.GetTotalChatMessageRuntimeMsInRange(ctx, database.GetTotalChatMessageRuntimeMsInRangeParams{
		StartTime: rangeStart,
		EndTime:   rangeEnd,
	})
	require.NoError(t, err)
	require.EqualValues(t, 0, total)

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	_ = dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	_ = dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:    "openai",
		DisplayName: "OpenAI",
	})
	mc := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:        "test-model",
		ContextLimit: 8192,
	})
	chat1 := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: mc.ID,
	})
	chat2 := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: mc.ID,
	})

	insertMessage := func(chatID uuid.UUID, role database.ChatMessageRole, runtimeMs int64, createdAt time.Time, deleted bool) {
		t.Helper()
		msg := dbgen.ChatMessage(t, db, database.ChatMessage{
			ChatID:        chatID,
			CreatedBy:     uuid.NullUUID{UUID: user.ID, Valid: true},
			ModelConfigID: uuid.NullUUID{UUID: mc.ID, Valid: true},
			Role:          role,
			RuntimeMs:     sql.NullInt64{Int64: runtimeMs, Valid: true},
		})
		_, err := sqlDB.ExecContext(ctx, "UPDATE chat_messages SET created_at = $1, deleted = $2 WHERE id = $3", createdAt, deleted, msg.ID)
		require.NoError(t, err)
	}

	// Counted: on the inclusive start boundary, in the middle (across two
	// chats), soft-deleted, and just before the exclusive end boundary.
	insertMessage(chat1.ID, database.ChatMessageRoleAssistant, 1, rangeStart, false)
	insertMessage(chat2.ID, database.ChatMessageRoleAssistant, 2, rangeStart.Add(30*time.Minute), false)
	insertMessage(chat1.ID, database.ChatMessageRoleAssistant, 4, rangeStart.Add(45*time.Minute), true)
	insertMessage(chat1.ID, database.ChatMessageRoleAssistant, 8, rangeEnd.Add(-time.Second), false)
	// Tool rows count because runtime totals are role-agnostic.
	insertMessage(chat1.ID, database.ChatMessageRoleTool, 64, rangeStart.Add(20*time.Minute), false)
	// Not counted: before the range, on the exclusive end boundary, and a
	// NULL runtime (runtime 0 is stored as NULL).
	insertMessage(chat1.ID, database.ChatMessageRoleAssistant, 16, rangeStart.Add(-time.Second), false)
	insertMessage(chat1.ID, database.ChatMessageRoleAssistant, 32, rangeEnd, false)
	insertMessage(chat1.ID, database.ChatMessageRoleAssistant, 0, rangeStart.Add(10*time.Minute), false)

	total, err = db.GetTotalChatMessageRuntimeMsInRange(ctx, database.GetTotalChatMessageRuntimeMsInRangeParams{
		StartTime: rangeStart,
		EndTime:   rangeEnd,
	})
	require.NoError(t, err)
	require.EqualValues(t, 79, total)
}

func TestListUsageEventCreatedAtsByTypeSince(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, _ := dbtestutil.NewDB(t)

	since := time.Date(2025, 3, 10, 0, 0, 0, 0, time.UTC)

	insertEvent := func(id, eventType string, eventData string, createdAt time.Time) {
		t.Helper()
		err := db.InsertUsageEvent(ctx, database.InsertUsageEventParams{
			ID:        id,
			EventType: eventType,
			EventData: []byte(eventData),
			CreatedAt: createdAt,
		})
		require.NoError(t, err)
	}

	// Matching type: one before since (excluded), one exactly at since
	// (included), one after (included).
	insertEvent("rt-old", "hb_agent_runtime_v1", `{"runtime_ms": 1}`, since.Add(-time.Hour))
	insertEvent("rt-at", "hb_agent_runtime_v1", `{"runtime_ms": 2}`, since)
	insertEvent("rt-new", "hb_agent_runtime_v1", `{"runtime_ms": 3}`, since.Add(time.Hour))
	// Different type after since: excluded.
	insertEvent("seats-new", "hb_ai_seats_v1", `{"count": 1}`, since.Add(time.Hour))

	createdAts, err := db.ListUsageEventCreatedAtsByTypeSince(ctx, database.ListUsageEventCreatedAtsByTypeSinceParams{
		EventType: "hb_agent_runtime_v1",
		Since:     since,
	})
	require.NoError(t, err)
	require.Len(t, createdAts, 2)
	normalized := make([]time.Time, len(createdAts))
	for i, ts := range createdAts {
		normalized[i] = ts.UTC()
	}
	require.ElementsMatch(t, []time.Time{since, since.Add(time.Hour)}, normalized)
}

func TestUpdateAIBridgeInterceptionEnded(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)

	t.Run("NonExistingInterception", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		got, err := db.UpdateAIBridgeInterceptionEnded(ctx, database.UpdateAIBridgeInterceptionEndedParams{
			ID:             uuid.New(),
			EndedAt:        time.Now(),
			CredentialHint: "sk-a...efgh",
		})
		require.ErrorContains(t, err, "no rows in result set")
		require.EqualValues(t, database.AIBridgeInterception{}, got)
	})

	t.Run("OK", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		interceptions := []database.AIBridgeInterception{}

		for _, uid := range []uuid.UUID{{1}, {2}, {3}} {
			insertParams := database.InsertAIBridgeInterceptionParams{
				ID:             uid,
				InitiatorID:    user.ID,
				Metadata:       json.RawMessage("{}"),
				Client:         sql.NullString{String: "client", Valid: true},
				CredentialKind: database.CredentialKindCentralized,
			}

			intc, err := db.InsertAIBridgeInterception(ctx, insertParams)
			require.NoError(t, err)
			require.Equal(t, uid, intc.ID)
			require.False(t, intc.EndedAt.Valid)
			require.True(t, intc.Client.Valid)
			require.Equal(t, "client", intc.Client.String)
			interceptions = append(interceptions, intc)
		}

		intc0 := interceptions[0]
		endedAt := time.Now()
		// Mark first interception as done
		updated, err := db.UpdateAIBridgeInterceptionEnded(ctx, database.UpdateAIBridgeInterceptionEndedParams{
			ID:             intc0.ID,
			EndedAt:        endedAt,
			CredentialHint: "sk-a...efgh",
		})
		require.NoError(t, err)
		require.EqualValues(t, updated.ID, intc0.ID)
		require.True(t, updated.EndedAt.Valid)
		require.WithinDuration(t, endedAt, updated.EndedAt.Time, 5*time.Second)
		require.Equal(t, "sk-a...efgh", updated.CredentialHint)

		// Updating first interception again should fail
		updated, err = db.UpdateAIBridgeInterceptionEnded(ctx, database.UpdateAIBridgeInterceptionEndedParams{
			ID:             intc0.ID,
			EndedAt:        endedAt.Add(time.Hour),
			CredentialHint: "sk-a...efgh",
		})
		require.ErrorIs(t, err, sql.ErrNoRows)

		// Other interceptions should not have ended_at set
		for _, intc := range interceptions[1:] {
			got, err := db.GetAIBridgeInterceptionByID(ctx, intc.ID)
			require.NoError(t, err)
			require.False(t, got.EndedAt.Valid)
		}
	})

	t.Run("CentralizedHintUpdated", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		intc, err := db.InsertAIBridgeInterception(ctx, database.InsertAIBridgeInterceptionParams{
			ID:             uuid.New(),
			InitiatorID:    user.ID,
			Metadata:       json.RawMessage("{}"),
			CredentialKind: database.CredentialKindCentralized,
			CredentialHint: "",
		})
		require.NoError(t, err)

		updated, err := db.UpdateAIBridgeInterceptionEnded(ctx, database.UpdateAIBridgeInterceptionEndedParams{
			ID:             intc.ID,
			EndedAt:        time.Now(),
			CredentialHint: "sk-a...efgh",
		})
		require.NoError(t, err)
		require.Equal(t, "sk-a...efgh", updated.CredentialHint)
	})

	t.Run("BYOKHintPreserved", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		intc, err := db.InsertAIBridgeInterception(ctx, database.InsertAIBridgeInterceptionParams{
			ID:             uuid.New(),
			InitiatorID:    user.ID,
			Metadata:       json.RawMessage("{}"),
			CredentialKind: database.CredentialKindByok,
			CredentialHint: "sk-u...byok",
		})
		require.NoError(t, err)

		updated, err := db.UpdateAIBridgeInterceptionEnded(ctx, database.UpdateAIBridgeInterceptionEndedParams{
			ID:             intc.ID,
			EndedAt:        time.Now(),
			CredentialHint: "sk-a...efgh",
		})
		require.NoError(t, err)
		require.Equal(t, "sk-u...byok", updated.CredentialHint)
	})

	t.Run("ErrorRecorded", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		intc, err := db.InsertAIBridgeInterception(ctx, database.InsertAIBridgeInterceptionParams{
			ID:             uuid.New(),
			InitiatorID:    user.ID,
			Metadata:       json.RawMessage("{}"),
			CredentialKind: database.CredentialKindCentralized,
		})
		require.NoError(t, err)
		require.False(t, intc.ErrorType.Valid)
		require.False(t, intc.ErrorMessage.Valid)

		updated, err := db.UpdateAIBridgeInterceptionEnded(ctx, database.UpdateAIBridgeInterceptionEndedParams{
			ID:      intc.ID,
			EndedAt: time.Now(),
			ErrorType: database.NullAIBridgeInterceptionErrorType{
				AIBridgeInterceptionErrorType: database.AibridgeInterceptionErrorTypeOverloaded,
				Valid:                         true,
			},
			ErrorMessage: sql.NullString{String: "upstream overloaded", Valid: true},
		})
		require.NoError(t, err)
		require.True(t, updated.ErrorType.Valid)
		require.Equal(t, database.AibridgeInterceptionErrorTypeOverloaded, updated.ErrorType.AIBridgeInterceptionErrorType)
		require.True(t, updated.ErrorMessage.Valid)
		require.Equal(t, "upstream overloaded", updated.ErrorMessage.String)
	})

	t.Run("NoErrorLeavesColumnsNull", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		intc, err := db.InsertAIBridgeInterception(ctx, database.InsertAIBridgeInterceptionParams{
			ID:             uuid.New(),
			InitiatorID:    user.ID,
			Metadata:       json.RawMessage("{}"),
			CredentialKind: database.CredentialKindCentralized,
		})
		require.NoError(t, err)

		updated, err := db.UpdateAIBridgeInterceptionEnded(ctx, database.UpdateAIBridgeInterceptionEndedParams{
			ID:      intc.ID,
			EndedAt: time.Now(),
		})
		require.NoError(t, err)
		require.False(t, updated.ErrorType.Valid)
		require.False(t, updated.ErrorMessage.Valid)
	})
}

func TestListAIBridgeClients(t *testing.T) {
	t.Parallel()

	t.Run("ExactMatchFirst", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		user := dbgen.User(t, db, database.User{})
		endedAt := dbtime.Now()

		// The clients filter resolves a selected value with a substring search and
		// limit 1, so longer siblings recorded before the exact client must not
		// win that single slot.
		for _, client := range []string{
			"claude-code-router",
			"claude-code-ext",
			"claude-code-desktop",
			"claude-code-cli",
			"claude-code-web",
			"claude-code",
		} {
			dbgen.AIBridgeInterception(t, db, database.InsertAIBridgeInterceptionParams{
				InitiatorID: user.ID,
				Client:      sql.NullString{String: client, Valid: true},
			}, &endedAt)
		}

		clients, err := db.ListAIBridgeClients(ctx, database.ListAIBridgeClientsParams{
			Client: "claude-code",
			Limit:  1,
		})
		require.NoError(t, err)
		require.Equal(t, []string{"claude-code"}, clients)

		clients, err = db.ListAIBridgeClients(ctx, database.ListAIBridgeClientsParams{
			Client: "claude-code",
		})
		require.NoError(t, err)
		require.Equal(t, []string{
			"claude-code",
			"claude-code-cli",
			"claude-code-desktop",
			"claude-code-ext",
			"claude-code-router",
			"claude-code-web",
		}, clients)

		clients, err = db.ListAIBridgeClients(ctx, database.ListAIBridgeClientsParams{
			Client: "CODE-CLI",
		})
		require.NoError(t, err)
		require.Equal(t, []string{"claude-code-cli"}, clients)
	})
}

func TestAIBridgeInterceptionAgentFirewallColumns(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)

	afwSessionID := uuid.New()

	t.Run("InsertAndReadWithFirewallFieldsSet", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})

		inserted, err := db.InsertAIBridgeInterception(ctx, database.InsertAIBridgeInterceptionParams{
			ID:                          uuid.New(),
			InitiatorID:                 user.ID,
			Metadata:                    json.RawMessage("{}"),
			CredentialKind:              database.CredentialKindCentralized,
			AgentFirewallSessionID:      uuid.NullUUID{UUID: afwSessionID, Valid: true},
			AgentFirewallSequenceNumber: sql.NullInt32{Int32: 5, Valid: true},
		})
		require.NoError(t, err)
		require.Equal(t, uuid.NullUUID{UUID: afwSessionID, Valid: true}, inserted.AgentFirewallSessionID)
		require.Equal(t, sql.NullInt32{Int32: 5, Valid: true}, inserted.AgentFirewallSequenceNumber)

		got, err := db.GetAIBridgeInterceptionByID(ctx, inserted.ID)
		require.NoError(t, err)
		require.Equal(t, uuid.NullUUID{UUID: afwSessionID, Valid: true}, got.AgentFirewallSessionID)
		require.Equal(t, sql.NullInt32{Int32: 5, Valid: true}, got.AgentFirewallSequenceNumber)
	})

	t.Run("InsertAndReadWithFirewallFieldsNull", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})

		inserted, err := db.InsertAIBridgeInterception(ctx, database.InsertAIBridgeInterceptionParams{
			ID:             uuid.New(),
			InitiatorID:    user.ID,
			Metadata:       json.RawMessage("{}"),
			CredentialKind: database.CredentialKindCentralized,
			// AgentFirewallSessionID and AgentFirewallSequenceNumber omitted (zero → NULL).
		})
		require.NoError(t, err)
		require.False(t, inserted.AgentFirewallSessionID.Valid)
		require.False(t, inserted.AgentFirewallSequenceNumber.Valid)

		got, err := db.GetAIBridgeInterceptionByID(ctx, inserted.ID)
		require.NoError(t, err)
		require.False(t, got.AgentFirewallSessionID.Valid)
		require.False(t, got.AgentFirewallSequenceNumber.Valid)
	})

	t.Run("UpdatePreservesFields", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})

		inserted, err := db.InsertAIBridgeInterception(ctx, database.InsertAIBridgeInterceptionParams{
			ID:                          uuid.New(),
			InitiatorID:                 user.ID,
			Metadata:                    json.RawMessage("{}"),
			CredentialKind:              database.CredentialKindCentralized,
			AgentFirewallSessionID:      uuid.NullUUID{UUID: afwSessionID, Valid: true},
			AgentFirewallSequenceNumber: sql.NullInt32{Int32: 5, Valid: true},
		})
		require.NoError(t, err)

		updated, err := db.UpdateAIBridgeInterceptionEnded(ctx, database.UpdateAIBridgeInterceptionEndedParams{
			ID:      inserted.ID,
			EndedAt: time.Now(),
		})
		require.NoError(t, err)
		require.True(t, updated.EndedAt.Valid)
		// UpdateAIBridgeInterceptionEnded must not clobber the agent firewall fields.
		require.Equal(t, uuid.NullUUID{UUID: afwSessionID, Valid: true}, updated.AgentFirewallSessionID)
		require.Equal(t, sql.NullInt32{Int32: 5, Valid: true}, updated.AgentFirewallSequenceNumber)
	})
}

func TestAIBridgeInterceptionOrganizationColumns(t *testing.T) {
	t.Parallel()
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)

	insert := func(ctx context.Context, t *testing.T, orgID uuid.NullUUID, source database.NullAIBridgeInterceptionOrganizationSource) (database.AIBridgeInterception, error) {
		t.Helper()
		user := dbgen.User(t, db, database.User{})
		return db.InsertAIBridgeInterception(ctx, database.InsertAIBridgeInterceptionParams{
			ID:                 uuid.New(),
			InitiatorID:        user.ID,
			Metadata:           json.RawMessage("{}"),
			CredentialKind:     database.CredentialKindCentralized,
			OrganizationID:     orgID,
			OrganizationSource: source,
		})
	}

	existingOrg := func(t *testing.T) uuid.NullUUID {
		org := dbgen.Organization(t, db, database.Organization{})
		return uuid.NullUUID{UUID: org.ID, Valid: true}
	}
	missingOrg := func(*testing.T) uuid.NullUUID { return uuid.NullUUID{UUID: uuid.New(), Valid: true} }
	noOrg := func(*testing.T) uuid.NullUUID { return uuid.NullUUID{} }
	sourceOf := func(source database.AIBridgeInterceptionOrganizationSource) database.NullAIBridgeInterceptionOrganizationSource {
		return database.NullAIBridgeInterceptionOrganizationSource{AIBridgeInterceptionOrganizationSource: source, Valid: true}
	}
	failsCheck := func(err error) bool {
		return database.IsCheckViolation(err, database.CheckAibridgeInterceptionsOrganizationSourceCheck)
	}
	failsForeignKey := func(err error) bool {
		return database.IsForeignKeyViolation(err, database.ForeignKeyAibridgeInterceptionsOrganizationID)
	}

	type testCase struct {
		name   string
		orgID  func(t *testing.T) uuid.NullUUID
		source database.NullAIBridgeInterceptionOrganizationSource
		// wantErr is nil when the insert must succeed and round-trip.
		wantErr func(error) bool
	}
	var tests []testCase
	for _, source := range database.AllAIBridgeInterceptionOrganizationSourceValues() {
		tests = append(tests, testCase{name: "RoundTrip/" + string(source), orgID: existingOrg, source: sourceOf(source)})
	}
	tests = append(tests,
		testCase{name: "RoundTripNull", orgID: noOrg},
		testCase{name: "OrganizationWithoutSourceFailsCheck", orgID: existingOrg, wantErr: failsCheck},
		testCase{name: "SourceWithoutOrganizationFailsCheck", orgID: noOrg, source: sourceOf(database.AibridgeInterceptionOrganizationSourceWorkspace), wantErr: failsCheck},
		testCase{name: "MissingOrganizationFailsForeignKey", orgID: missingOrg, source: sourceOf(database.AibridgeInterceptionOrganizationSourceWorkspace), wantErr: failsForeignKey},
	)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)

			orgID := tt.orgID(t)
			inserted, err := insert(ctx, t, orgID, tt.source)
			if tt.wantErr != nil {
				require.True(t, tt.wantErr(err), "unexpected error: %v", err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, orgID, inserted.OrganizationID)
			require.Equal(t, tt.source, inserted.OrganizationSource)

			got, err := db.GetAIBridgeInterceptionByID(ctx, inserted.ID)
			require.NoError(t, err)
			require.Equal(t, orgID, got.OrganizationID)
			require.Equal(t, tt.source, got.OrganizationSource)
		})
	}

	t.Run("OrganizationHardDeleteBlocked", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		org := dbgen.Organization(t, db, database.Organization{})
		_, err := insert(ctx, t, uuid.NullUUID{UUID: org.ID, Valid: true}, database.NullAIBridgeInterceptionOrganizationSource{
			AIBridgeInterceptionOrganizationSource: database.AibridgeInterceptionOrganizationSourceChatd,
			Valid:                                  true,
		})
		require.NoError(t, err)

		_, err = sqlDB.ExecContext(ctx, "DELETE FROM organizations WHERE id = $1", org.ID)
		require.True(t, database.IsForeignKeyViolation(err, database.ForeignKeyAibridgeInterceptionsOrganizationID), "unexpected error: %v", err)
	})
}

func TestDeleteExpiredAPIKeys(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)

	// Constant time for testing
	now := time.Date(2025, 11, 20, 12, 0, 0, 0, time.UTC)
	expiredBefore := now.Add(-time.Hour) // Anything before this is expired

	ctx := testutil.Context(t, testutil.WaitLong)

	user := dbgen.User(t, db, database.User{})

	expiredTimes := []time.Time{
		expiredBefore.Add(-time.Hour * 24 * 365),
		expiredBefore.Add(-time.Hour * 24),
		expiredBefore.Add(-time.Hour),
		expiredBefore.Add(-time.Minute),
		expiredBefore.Add(-time.Second),
	}
	for _, exp := range expiredTimes {
		// Expired api keys
		dbgen.APIKey(t, db, database.APIKey{UserID: user.ID, ExpiresAt: exp})
	}

	unexpiredTimes := []time.Time{
		expiredBefore.Add(time.Hour * 24 * 365),
		expiredBefore.Add(time.Hour * 24),
		expiredBefore.Add(time.Hour),
		expiredBefore.Add(time.Minute),
		expiredBefore.Add(time.Second),
	}
	for _, unexp := range unexpiredTimes {
		// Unexpired api keys
		dbgen.APIKey(t, db, database.APIKey{UserID: user.ID, ExpiresAt: unexp})
	}

	// All keys are present before deletion
	keys, err := db.GetAPIKeysByUserID(ctx, database.GetAPIKeysByUserIDParams{
		LoginType:      user.LoginType,
		UserID:         user.ID,
		IncludeExpired: true,
	})
	require.NoError(t, err)
	require.Len(t, keys, len(expiredTimes)+len(unexpiredTimes))

	// Delete expired keys
	// First verify the limit works by deleting one at a time
	deletedCount, err := db.DeleteExpiredAPIKeys(ctx, database.DeleteExpiredAPIKeysParams{
		Before:     expiredBefore,
		LimitCount: 1,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), deletedCount)

	// Ensure it was deleted
	remaining, err := db.GetAPIKeysByUserID(ctx, database.GetAPIKeysByUserIDParams{
		LoginType:      user.LoginType,
		UserID:         user.ID,
		IncludeExpired: true,
	})
	require.NoError(t, err)
	require.Len(t, remaining, len(expiredTimes)+len(unexpiredTimes)-1)

	// Delete the rest of the expired keys
	deletedCount, err = db.DeleteExpiredAPIKeys(ctx, database.DeleteExpiredAPIKeysParams{
		Before:     expiredBefore,
		LimitCount: 100,
	})
	require.NoError(t, err)
	require.Equal(t, int64(len(expiredTimes)-1), deletedCount)

	// Ensure only unexpired keys remain
	remaining, err = db.GetAPIKeysByUserID(ctx, database.GetAPIKeysByUserIDParams{
		LoginType:      user.LoginType,
		UserID:         user.ID,
		IncludeExpired: true,
	})
	require.NoError(t, err)
	require.Len(t, remaining, len(unexpiredTimes))
}

func TestGetAuthenticatedWorkspaceAgentAndBuildByAuthToken_ShutdownScripts(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	tpl := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      owner.ID,
	})
	ver := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID: uuid.NullUUID{
			UUID:  tpl.ID,
			Valid: true,
		},
		OrganizationID: tpl.OrganizationID,
		CreatedBy:      owner.ID,
	})

	for name, transition := range map[string]database.WorkspaceTransition{
		"Stop":   database.WorkspaceTransitionStop,
		"Delete": database.WorkspaceTransitionDelete,
	} {
		t.Run("During"+name+"Build", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitMedium)
			workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
				OwnerID:        owner.ID,
				OrganizationID: org.ID,
				TemplateID:     tpl.ID,
			})

			// Create start build with succeeded job (already completed).
			startJob := database.ProvisionerJob{
				Type:           database.ProvisionerJobTypeWorkspaceBuild,
				InitiatorID:    owner.ID,
				OrganizationID: org.ID,
			}
			setJobStatus(t, database.ProvisionerJobStatusSucceeded, &startJob)
			startJob = dbgen.ProvisionerJob(t, db, nil, startJob)
			startResource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
				JobID:      startJob.ID,
				Transition: database.WorkspaceTransitionStart,
			})
			startBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
				WorkspaceID:       workspace.ID,
				TemplateVersionID: ver.ID,
				BuildNumber:       1,
				Transition:        database.WorkspaceTransitionStart,
				InitiatorID:       owner.ID,
				JobID:             startJob.ID,
			})
			agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
				ResourceID: startResource.ID,
			})

			// Create the stop or delete build (becomes latest).
			stopJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
				Type:           database.ProvisionerJobTypeWorkspaceBuild,
				InitiatorID:    owner.ID,
				OrganizationID: org.ID,
				JobStatus:      database.ProvisionerJobStatusRunning,
			})
			_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
				WorkspaceID:       workspace.ID,
				TemplateVersionID: ver.ID,
				BuildNumber:       2,
				Transition:        transition,
				InitiatorID:       owner.ID,
				JobID:             stopJob.ID,
			})

			// Agent should still authenticate during stop build execution.
			row, err := db.GetAuthenticatedWorkspaceAgentAndBuildByAuthToken(ctx, agent.AuthToken)
			require.NoError(t, err, "agent should authenticate during %s build execution", transition)
			require.Equal(t, agent.ID, row.WorkspaceAgent.ID)
			require.Equal(t, startBuild.ID, row.WorkspaceBuild.ID, "should return start build, not %s build", transition)
		})
	}

	t.Run("AfterStopJobCompletes", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        owner.ID,
			OrganizationID: org.ID,
			TemplateID:     tpl.ID,
		})

		// Create start build with completed job.
		startJob := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusSucceeded, &startJob)
		startJob = dbgen.ProvisionerJob(t, db, nil, startJob)

		startResource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID:      startJob.ID,
			Transition: database.WorkspaceTransitionStart,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       1,
			Transition:        database.WorkspaceTransitionStart,
			InitiatorID:       owner.ID,
			JobID:             startJob.ID,
		})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: startResource.ID,
		})

		// Create stop build (becomes latest) with completed job.
		stopJob := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusSucceeded, &stopJob)
		stopJob = dbgen.ProvisionerJob(t, db, nil, stopJob)
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       2,
			Transition:        database.WorkspaceTransitionStop,
			InitiatorID:       owner.ID,
			JobID:             stopJob.ID,
		})

		// Agent should NOT authenticate after stop job completes.
		_, err := db.GetAuthenticatedWorkspaceAgentAndBuildByAuthToken(ctx, agent.AuthToken)
		require.ErrorIs(t, err, sql.ErrNoRows, "agent should not authenticate after stop job completes")
	})

	t.Run("FailedStartBuild", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        owner.ID,
			OrganizationID: org.ID,
			TemplateID:     tpl.ID,
		})

		// Create START build with FAILED job.
		startJob := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusFailed, &startJob)
		startJob = dbgen.ProvisionerJob(t, db, nil, startJob)
		startResource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID:      startJob.ID,
			Transition: database.WorkspaceTransitionStart,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       1,
			Transition:        database.WorkspaceTransitionStart,
			InitiatorID:       owner.ID,
			JobID:             startJob.ID,
		})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: startResource.ID,
		})

		// Create STOP build with running job.
		stopJob := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
			JobStatus:      database.ProvisionerJobStatusRunning,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       2,
			Transition:        database.WorkspaceTransitionStop,
			InitiatorID:       owner.ID,
			JobID:             stopJob.ID,
		})

		// Agent should NOT authenticate (start build failed).
		_, err := db.GetAuthenticatedWorkspaceAgentAndBuildByAuthToken(ctx, agent.AuthToken)
		require.ErrorIs(t, err, sql.ErrNoRows, "agent from failed start build should not authenticate")
	})

	t.Run("PendingStopBuild", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        owner.ID,
			OrganizationID: org.ID,
			TemplateID:     tpl.ID,
		})

		// Create start build with succeeded job.
		startJob := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusSucceeded, &startJob)
		startJob = dbgen.ProvisionerJob(t, db, nil, startJob)
		startResource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID:      startJob.ID,
			Transition: database.WorkspaceTransitionStart,
		})
		startBuild := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       1,
			Transition:        database.WorkspaceTransitionStart,
			InitiatorID:       owner.ID,
			JobID:             startJob.ID,
		})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: startResource.ID,
		})

		// Create stop build with pending job (not started yet).
		stopJob := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusPending, &stopJob)
		stopJob = dbgen.ProvisionerJob(t, db, nil, stopJob)
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       2,
			Transition:        database.WorkspaceTransitionStop,
			InitiatorID:       owner.ID,
			JobID:             stopJob.ID,
		})

		// Agent should authenticate during pending stop build.
		row, err := db.GetAuthenticatedWorkspaceAgentAndBuildByAuthToken(ctx, agent.AuthToken)
		require.NoError(t, err, "agent should authenticate during pending stop build")
		require.Equal(t, agent.ID, row.WorkspaceAgent.ID)
		require.Equal(t, startBuild.ID, row.WorkspaceBuild.ID, "should return start build")
	})

	t.Run("MultipleStartStopCycles", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        owner.ID,
			OrganizationID: org.ID,
			TemplateID:     tpl.ID,
		})

		// Build 1: START (succeeded).
		startJob1 := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusSucceeded, &startJob1)
		startJob1 = dbgen.ProvisionerJob(t, db, nil, startJob1)
		startResource1 := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID:      startJob1.ID,
			Transition: database.WorkspaceTransitionStart,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       1,
			Transition:        database.WorkspaceTransitionStart,
			InitiatorID:       owner.ID,
			JobID:             startJob1.ID,
		})
		agent1 := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: startResource1.ID,
		})

		// Build 2: STOP (succeeded).
		stopJob1 := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusSucceeded, &stopJob1)
		stopJob1 = dbgen.ProvisionerJob(t, db, nil, stopJob1)
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       2,
			Transition:        database.WorkspaceTransitionStop,
			InitiatorID:       owner.ID,
			JobID:             stopJob1.ID,
		})

		// Build 3: START (succeeded).
		startJob2 := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusSucceeded, &startJob2)
		startJob2 = dbgen.ProvisionerJob(t, db, nil, startJob2)
		startResource2 := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID:      startJob2.ID,
			Transition: database.WorkspaceTransitionStart,
		})
		startBuild2 := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       3,
			Transition:        database.WorkspaceTransitionStart,
			InitiatorID:       owner.ID,
			JobID:             startJob2.ID,
		})
		agent2 := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: startResource2.ID,
		})

		// Build 4: STOP (running).
		stopJob2 := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
			JobStatus:      database.ProvisionerJobStatusRunning,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       4,
			Transition:        database.WorkspaceTransitionStop,
			InitiatorID:       owner.ID,
			JobID:             stopJob2.ID,
		})

		// Agent from build 3 should authenticate.
		row, err := db.GetAuthenticatedWorkspaceAgentAndBuildByAuthToken(ctx, agent2.AuthToken)
		require.NoError(t, err, "agent from most recent start should authenticate during stop")
		require.Equal(t, agent2.ID, row.WorkspaceAgent.ID)
		require.Equal(t, startBuild2.ID, row.WorkspaceBuild.ID)

		// Agent from build 1 should NOT authenticate.
		_, err = db.GetAuthenticatedWorkspaceAgentAndBuildByAuthToken(ctx, agent1.AuthToken)
		require.ErrorIs(t, err, sql.ErrNoRows, "agent from old cycle should not authenticate")
	})

	t.Run("WrongTransitionType", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
			OwnerID:        owner.ID,
			OrganizationID: org.ID,
			TemplateID:     tpl.ID,
		})

		// Create first start build.
		startJob1 := database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
		}
		setJobStatus(t, database.ProvisionerJobStatusSucceeded, &startJob1)
		startJob1 = dbgen.ProvisionerJob(t, db, nil, startJob1)
		startResource1 := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID:      startJob1.ID,
			Transition: database.WorkspaceTransitionStart,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       1,
			Transition:        database.WorkspaceTransitionStart,
			InitiatorID:       owner.ID,
			JobID:             startJob1.ID,
		})
		agent1 := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID: startResource1.ID,
		})

		// Create another START build as latest (not STOP).
		startJob2 := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
			InitiatorID:    owner.ID,
			OrganizationID: org.ID,
			JobStatus:      database.ProvisionerJobStatusRunning,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       workspace.ID,
			TemplateVersionID: ver.ID,
			BuildNumber:       2,
			Transition:        database.WorkspaceTransitionStart,
			InitiatorID:       owner.ID,
			JobID:             startJob2.ID,
		})

		// Agent from build 1 should NOT authenticate (latest is not STOP).
		_, err := db.GetAuthenticatedWorkspaceAgentAndBuildByAuthToken(ctx, agent1.AuthToken)
		require.ErrorIs(t, err, sql.ErrNoRows, "agent should not authenticate when latest build is not STOP")
	})
}

// Our `InsertWorkspaceAgentDevcontainers` query should ideally be `[]uuid.NullUUID` but unfortunately
// sqlc infers it as `[]uuid.UUID`. To ensure we don't insert a `uuid.Nil`, the query inserts NULL when
// passed with `uuid.Nil`. This test ensures we keep this behavior without regression.
func TestInsertWorkspaceAgentDevcontainers(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		name          string
		validSubagent []bool
	}{
		{"BothValid", []bool{true, true}},
		{"FirstValidSecondInvalid", []bool{true, false}},
		{"FirstInvalidSecondValid", []bool{false, true}},
		{"BothInvalid", []bool{false, false}},
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			var (
				db, _ = dbtestutil.NewDB(t)
				org   = dbgen.Organization(t, db, database.Organization{})
				job   = dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
					Type:           database.ProvisionerJobTypeTemplateVersionImport,
					OrganizationID: org.ID,
				})
				resource = dbgen.WorkspaceResource(t, db, database.WorkspaceResource{JobID: job.ID})
				agent    = dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{ResourceID: resource.ID})
			)

			ids := make([]uuid.UUID, len(tc.validSubagent))
			names := make([]string, len(tc.validSubagent))
			workspaceFolders := make([]string, len(tc.validSubagent))
			configPaths := make([]string, len(tc.validSubagent))
			subagentIDs := make([]uuid.UUID, len(tc.validSubagent))

			for i, valid := range tc.validSubagent {
				ids[i] = uuid.New()
				names[i] = fmt.Sprintf("test-devcontainer-%d", i)
				workspaceFolders[i] = fmt.Sprintf("/workspace%d", i)
				configPaths[i] = fmt.Sprintf("/workspace%d/.devcontainer/devcontainer.json", i)

				if valid {
					subagentIDs[i] = dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
						ResourceID: resource.ID,
						ParentID:   uuid.NullUUID{UUID: agent.ID, Valid: true},
					}).ID
				} else {
					subagentIDs[i] = uuid.Nil
				}
			}

			ctx := testutil.Context(t, testutil.WaitShort)

			// Given: We insert multiple devcontainer records.
			devcontainers, err := db.InsertWorkspaceAgentDevcontainers(ctx, database.InsertWorkspaceAgentDevcontainersParams{
				WorkspaceAgentID: agent.ID,
				CreatedAt:        dbtime.Now(),
				ID:               ids,
				Name:             names,
				WorkspaceFolder:  workspaceFolders,
				ConfigPath:       configPaths,
				SubagentID:       subagentIDs,
			})
			require.NoError(t, err)
			require.Len(t, devcontainers, len(tc.validSubagent))

			// Then: Verify each devcontainer has the correct SubagentID validity.
			// - When we pass `uuid.Nil`, we get a `uuid.NullUUID{Valid: false}`
			// - When we pass a valid UUID, we get a `uuid.NullUUID{Valid: true}`
			for i, valid := range tc.validSubagent {
				require.Equal(t, valid, devcontainers[i].SubagentID.Valid, "devcontainer %d: subagent_id validity mismatch", i)
				if valid {
					require.Equal(t, subagentIDs[i], devcontainers[i].SubagentID.UUID, "devcontainer %d: subagent_id UUID mismatch", i)
				}
			}

			// Perform the same check on data returned by
			// `GetWorkspaceAgentDevcontainersByAgentID` to ensure the fix is at
			// the data storage layer, instead of just at a query level.
			fetched, err := db.GetWorkspaceAgentDevcontainersByAgentID(ctx, agent.ID)
			require.NoError(t, err)
			require.Len(t, fetched, len(tc.validSubagent))

			// Sort fetched by name to ensure consistent ordering for comparison.
			slices.SortFunc(fetched, func(a, b database.WorkspaceAgentDevcontainer) int {
				return strings.Compare(a.Name, b.Name)
			})

			for i, valid := range tc.validSubagent {
				require.Equal(t, valid, fetched[i].SubagentID.Valid, "fetched devcontainer %d: subagent_id validity mismatch", i)
				if valid {
					require.Equal(t, subagentIDs[i], fetched[i].SubagentID.UUID, "fetched devcontainer %d: subagent_id UUID mismatch", i)
				}
			}
		})
	}
}

func TestDeleteChatModelConfigByID(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)
	config := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{})

	deletedID, err := store.DeleteChatModelConfigByID(ctx, config.ID)
	require.NoError(t, err)
	require.Equal(t, config.ID, deletedID)

	_, err = store.DeleteChatModelConfigByID(ctx, config.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestUpdateChatModelConfigACLByID(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)

	tests := []struct {
		name     string
		groupACL database.ChatACL
		userACL  database.ChatACL
	}{
		{
			name: "Replace",
			groupACL: database.ChatACL{
				uuid.NewString(): {Permissions: []policy.Action{policy.ActionRead}},
			},
			userACL: database.ChatACL{
				uuid.NewString(): {Permissions: []policy.Action{policy.ActionRead}},
			},
		},
		{
			name:     "Clear",
			groupACL: database.ChatACL{},
			userACL:  database.ChatACL{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitMedium)
			organization := dbgen.Organization(t, store, database.Organization{})
			creator := dbgen.User(t, store, database.User{})
			updater := dbgen.User(t, store, database.User{})
			config := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{
				Model:                "acl-model-" + uuid.NewString(),
				DisplayName:          "ACL model " + uuid.NewString(),
				CreatedBy:            uuid.NullUUID{UUID: creator.ID, Valid: true},
				UpdatedBy:            uuid.NullUUID{UUID: creator.ID, Valid: true},
				IsDefault:            true,
				ContextLimit:         4242,
				CompressionThreshold: 37,
				Options:              json.RawMessage(`{"temperature":0.25}`),
				OrganizationID:       organization.ID,
				GroupACL: database.ChatACL{
					organization.ID.String(): {Permissions: []policy.Action{policy.ActionRead}},
				},
				UserACL: database.ChatACL{
					creator.ID.String(): {Permissions: []policy.Action{policy.ActionRead}},
				},
			})

			before, err := store.GetChatModelConfigByID(ctx, config.ID)
			require.NoError(t, err)

			updated, err := store.UpdateChatModelConfigACLByID(ctx, database.UpdateChatModelConfigACLByIDParams{
				ID:        config.ID,
				GroupACL:  tt.groupACL,
				UserACL:   tt.userACL,
				UpdatedBy: uuid.NullUUID{UUID: updater.ID, Valid: true},
			})
			require.NoError(t, err)
			require.Equal(t, tt.groupACL, updated.GroupACL)
			require.Equal(t, tt.userACL, updated.UserACL)
			require.Equal(t, uuid.NullUUID{UUID: updater.ID, Valid: true}, updated.UpdatedBy)
			require.True(t, updated.UpdatedAt.After(before.UpdatedAt))

			expected := before
			expected.GroupACL = tt.groupACL
			expected.UserACL = tt.userACL
			expected.UpdatedBy = uuid.NullUUID{UUID: updater.ID, Valid: true}
			expected.UpdatedAt = updated.UpdatedAt
			require.Equal(t, expected, updated)
		})
	}
}

func TestGetEnabledChatModelConfigsUsesAIProviders(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	enabledProvider := dbgen.AIProvider(t, store, database.AIProvider{
		Type: database.AIProviderTypeOpenrouter,
		Name: "openrouter-" + uuid.NewString(),
	})
	disabledProvider := dbgen.AIProvider(t, store, database.AIProvider{
		Type: database.AIProviderTypeVercel,
		Name: "vercel-" + uuid.NewString(),
	}, func(params *database.InsertAIProviderParams) {
		params.Enabled = false
	})
	enabledConfig := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{
		Model: "openrouter-model-" + uuid.NewString(),
		AIProviderID: uuid.NullUUID{
			UUID:  enabledProvider.ID,
			Valid: true,
		},
	})
	disabledProviderConfig := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{
		Model: "vercel-model-" + uuid.NewString(),
		AIProviderID: uuid.NullUUID{
			UUID:  disabledProvider.ID,
			Valid: true,
		},
	})
	disabledModelConfig := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{
		Model: "disabled-model-" + uuid.NewString(),
		AIProviderID: uuid.NullUUID{
			UUID:  enabledProvider.ID,
			Valid: true,
		},
	}, func(params *database.InsertChatModelConfigParams) {
		params.Enabled = false
	})

	configs, err := store.GetEnabledChatModelConfigsByOrganization(ctx, enabledConfig.OrganizationID)
	require.NoError(t, err)
	require.True(t, slices.ContainsFunc(configs, func(row database.GetEnabledChatModelConfigsByOrganizationRow) bool {
		return row.ChatModelConfig.ID == enabledConfig.ID
	}))
	require.False(t, slices.ContainsFunc(configs, func(row database.GetEnabledChatModelConfigsByOrganizationRow) bool {
		return row.ChatModelConfig.ID == disabledProviderConfig.ID
	}))
	require.False(t, slices.ContainsFunc(configs, func(row database.GetEnabledChatModelConfigsByOrganizationRow) bool {
		return row.ChatModelConfig.ID == disabledModelConfig.ID
	}))

	config, err := store.GetEnabledChatModelConfigByID(ctx, enabledConfig.ID)
	require.NoError(t, err)
	require.Equal(t, enabledConfig.ID, config.ID)

	_, err = store.GetEnabledChatModelConfigByID(ctx, disabledProviderConfig.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	_, err = store.GetEnabledChatModelConfigByID(ctx, disabledModelConfig.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestGetEnabledChatModelConfigsByOrganization(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)
	defaultOrg, err := store.GetDefaultOrganization(ctx)
	require.NoError(t, err)
	provider := dbgen.AIProvider(t, store, database.AIProvider{
		Type: database.AIProviderTypeOpenrouter,
		Name: "effective-openrouter-" + uuid.NewString(),
	})
	defaultConfig := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{
		Model:          "default-model-" + uuid.NewString(),
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: defaultOrg.ID,
		IsDefault:      true,
	})
	localOrg := dbgen.Organization(t, store, database.Organization{})
	localDefault := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{
		Model:          "local-default-" + uuid.NewString(),
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: localOrg.ID,
		IsDefault:      true,
	})
	localConfig := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{
		Model:          "local-model-" + uuid.NewString(),
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: localOrg.ID,
	})
	thirdOrg := dbgen.Organization(t, store, database.Organization{})
	thirdConfig := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{
		Model:          "third-model-" + uuid.NewString(),
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: thirdOrg.ID,
	})

	rows, err := store.GetEnabledChatModelConfigsByOrganization(ctx, localOrg.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		require.Equal(t, localOrg.ID, row.ChatModelConfig.OrganizationID)
		ids = append(ids, row.ChatModelConfig.ID)
	}
	require.ElementsMatch(t, []uuid.UUID{localDefault.ID, localConfig.ID}, ids)
	require.NotContains(t, ids, defaultConfig.ID)
	require.NotContains(t, ids, thirdConfig.ID)

	emptyOrg := dbgen.Organization(t, store, database.Organization{})
	rows, err = store.GetEnabledChatModelConfigsByOrganization(ctx, emptyOrg.ID)
	require.NoError(t, err)
	require.Empty(t, rows)
}

func insertChatModelConfigForTest(
	ctx context.Context,
	t testing.TB,
	store database.Store,
	providerType string,
	params database.InsertChatModelConfigParams,
) (database.ChatModelConfig, error) {
	t.Helper()
	if !params.AIProviderID.Valid {
		providerName := providerType
		if providerName == "" {
			providerName = "openai"
		}
		providers, err := store.GetAIProviders(ctx, database.GetAIProvidersParams{IncludeDisabled: true})
		if err != nil {
			return database.ChatModelConfig{}, err
		}
		var provider database.AIProvider
		for _, candidate := range providers {
			if candidate.Type != database.AIProviderType(providerName) {
				continue
			}
			if provider.ID == uuid.Nil || candidate.CreatedAt.After(provider.CreatedAt) {
				provider = candidate
			}
		}
		if provider.ID == uuid.Nil {
			provider = dbgen.AIProvider(t, store, database.AIProvider{
				Type: database.AIProviderType(providerName),
			})
		}
		params.AIProviderID = uuid.NullUUID{UUID: provider.ID, Valid: true}
	}
	if params.OrganizationID == uuid.Nil {
		defaultOrg, err := store.GetDefaultOrganization(ctx)
		if err != nil {
			return database.ChatModelConfig{}, err
		}
		params.OrganizationID = defaultOrg.ID
	}
	if params.GroupACL == nil {
		params.GroupACL = database.ChatACL{
			params.OrganizationID.String(): {Permissions: []policy.Action{policy.ActionRead}},
		}
	}
	if params.UserACL == nil {
		params.UserACL = database.ChatACL{}
	}
	return store.InsertChatModelConfig(ctx, params)
}

func TestInsertChatMessages(t *testing.T) {
	t.Parallel()

	insertModelConfig := func(
		t *testing.T,
		store database.Store,
		ctx context.Context,
		userID uuid.UUID,
		provider string,
		model string,
		displayName string,
		isDefault bool,
	) database.ChatModelConfig {
		t.Helper()

		modelConfig, err := insertChatModelConfigForTest(ctx, t, store, provider, database.InsertChatModelConfigParams{
			Model:                model,
			DisplayName:          displayName,
			CreatedBy:            uuid.NullUUID{UUID: userID, Valid: true},
			UpdatedBy:            uuid.NullUUID{UUID: userID, Valid: true},
			Enabled:              true,
			IsDefault:            isDefault,
			ContextLimit:         128000,
			CompressionThreshold: 80,
			Options:              json.RawMessage(`{}`),
		})
		require.NoError(t, err)

		return modelConfig
	}

	setupChat := func(t *testing.T) (database.Store, context.Context, database.User, database.Chat, string, database.ChatModelConfig) {
		t.Helper()

		store, _ := dbtestutil.NewDB(t)
		ctx := context.Background()

		org := dbgen.Organization(t, store, database.Organization{})
		user := dbgen.User(t, store, database.User{})
		dbgen.OrganizationMember(t, store, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		provider := "openai"

		dbgen.ChatProvider(t, store, database.ChatProvider{
			Provider:             provider,
			DisplayName:          "OpenAI",
			APIKey:               "test-key",
			Enabled:              true,
			CentralApiKeyEnabled: true,
		})

		modelConfigA := insertModelConfig(
			t,
			store,
			ctx,
			user.ID,
			provider,
			"test-model-a-"+uuid.NewString(),
			"Test Model A",
			true,
		)

		chat, err := store.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           user.ID,
			LastModelConfigID: modelConfigA.ID,
			Title:             "test-chat-" + uuid.NewString(),
		})
		require.NoError(t, err)

		return store, ctx, user, chat, provider, modelConfigA
	}

	insertMessage := func(t *testing.T, store database.Store, ctx context.Context, chatID, userID, modelConfigID uuid.UUID, content string) {
		t.Helper()
		_, err := store.InsertChatMessages(ctx, database.InsertChatMessagesParams{
			ChatID:              chatID,
			CreatedBy:           []uuid.UUID{userID},
			ModelConfigID:       []uuid.UUID{modelConfigID},
			Role:                []database.ChatMessageRole{database.ChatMessageRoleUser},
			ContentVersion:      []int16{chatprompt.CurrentContentVersion},
			Visibility:          []database.ChatMessageVisibility{database.ChatMessageVisibilityBoth},
			Content:             []string{fmt.Sprintf("%q", content)},
			InputTokens:         []int64{0},
			OutputTokens:        []int64{0},
			TotalTokens:         []int64{0},
			ReasoningTokens:     []int64{0},
			CacheCreationTokens: []int64{0},
			CacheReadTokens:     []int64{0},
			ContextLimit:        []int64{0},
			Compressed:          []bool{false},
			RuntimeMs:           []int64{0},
		})
		require.NoError(t, err)
	}

	t.Run("ModelSwitchUpdatesLastModelConfigID", func(t *testing.T) {
		t.Parallel()

		store, ctx, user, chat, provider, modelConfigA := setupChat(t)
		modelConfigB := insertModelConfig(
			t,
			store,
			ctx,
			user.ID,
			provider,
			"test-model-b-"+uuid.NewString(),
			"Test Model B",
			false,
		)

		insertMessage(t, store, ctx, chat.ID, user.ID, modelConfigB.ID, "switch models")

		gotChat, err := store.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, modelConfigA.ID, chat.LastModelConfigID)
		require.Equal(t, modelConfigB.ID, gotChat.LastModelConfigID)
	})

	t.Run("SameModelDoesNotBreakAnything", func(t *testing.T) {
		t.Parallel()

		store, ctx, user, chat, _, modelConfigA := setupChat(t)

		insertMessage(t, store, ctx, chat.ID, user.ID, modelConfigA.ID, "same model")

		gotChat, err := store.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, modelConfigA.ID, gotChat.LastModelConfigID)
	})

	t.Run("BatchInsertMultipleMessages", func(t *testing.T) {
		t.Parallel()

		store, ctx, user, chat, _, modelConfigA := setupChat(t)
		msgs, err := store.InsertChatMessages(ctx, database.InsertChatMessagesParams{
			ChatID:              chat.ID,
			CreatedBy:           []uuid.UUID{user.ID, uuid.Nil, uuid.Nil},
			ModelConfigID:       []uuid.UUID{modelConfigA.ID, modelConfigA.ID, modelConfigA.ID},
			Role:                []database.ChatMessageRole{database.ChatMessageRoleUser, database.ChatMessageRoleAssistant, database.ChatMessageRoleTool},
			ContentVersion:      []int16{chatprompt.CurrentContentVersion, chatprompt.CurrentContentVersion, chatprompt.CurrentContentVersion},
			Visibility:          []database.ChatMessageVisibility{database.ChatMessageVisibilityBoth, database.ChatMessageVisibilityBoth, database.ChatMessageVisibilityBoth},
			Content:             []string{`"hello"`, `"response"`, `"tool result"`},
			InputTokens:         []int64{10, 0, 0},
			OutputTokens:        []int64{0, 20, 0},
			TotalTokens:         []int64{10, 20, 0},
			ReasoningTokens:     []int64{0, 5, 0},
			CacheCreationTokens: []int64{0, 0, 0},
			CacheReadTokens:     []int64{0, 0, 0},
			ContextLimit:        []int64{0, 0, 0},
			Compressed:          []bool{false, false, false},
			RuntimeMs:           []int64{0, 500, 0},
		})
		require.NoError(t, err)
		require.Len(t, msgs, 3)

		// Verify ordering and roles.
		require.Equal(t, database.ChatMessageRoleUser, msgs[0].Role)
		require.Equal(t, database.ChatMessageRoleAssistant, msgs[1].Role)
		require.Equal(t, database.ChatMessageRoleTool, msgs[2].Role)

		// Verify IDs are sequential.
		require.Less(t, msgs[0].ID, msgs[1].ID)
		require.Less(t, msgs[1].ID, msgs[2].ID)

		// Verify nullable fields: user message has CreatedBy set.
		require.True(t, msgs[0].CreatedBy.Valid)
		require.Equal(t, user.ID, msgs[0].CreatedBy.UUID)
		// Assistant and tool messages have NULL CreatedBy.
		require.False(t, msgs[1].CreatedBy.Valid)
		require.False(t, msgs[2].CreatedBy.Valid)

		// Verify token fields stored as NULL when zero.
		require.True(t, msgs[0].InputTokens.Valid)
		require.Equal(t, int64(10), msgs[0].InputTokens.Int64)
		require.False(t, msgs[0].OutputTokens.Valid) // 0 → NULL
		require.True(t, msgs[1].OutputTokens.Valid)
		require.Equal(t, int64(20), msgs[1].OutputTokens.Int64)

		// Verify cost: assistant has cost, others NULL.

		// Verify runtime_ms on assistant message.
		require.True(t, msgs[1].RuntimeMs.Valid)
		require.Equal(t, int64(500), msgs[1].RuntimeMs.Int64)
		require.False(t, msgs[0].RuntimeMs.Valid)
	})
}

// The returned ids are in insert order, which the inverted created_at values
// deliberately contradict.
func insertChatMessagesInvertedTimestamps(t *testing.T, db database.Store, sqlDB *sql.DB, roles []database.ChatMessageRole) (database.Chat, []int64) {
	t.Helper()

	ctx := context.Background()
	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		CreatedBy: uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy: uuid.NullUUID{UUID: owner.ID, Valid: true},
	})
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    org.ID,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
	})

	count := len(roles)
	inserted, err := db.InsertChatMessages(ctx, database.InsertChatMessagesParams{
		ChatID:              chat.ID,
		CreatedBy:           slices.Repeat([]uuid.UUID{owner.ID}, count),
		ModelConfigID:       slices.Repeat([]uuid.UUID{modelCfg.ID}, count),
		Role:                roles,
		ContentVersion:      slices.Repeat([]int16{chatprompt.CurrentContentVersion}, count),
		Visibility:          slices.Repeat([]database.ChatMessageVisibility{database.ChatMessageVisibilityBoth}, count),
		Content:             slices.Repeat([]string{`"message"`}, count),
		InputTokens:         make([]int64, count),
		OutputTokens:        make([]int64, count),
		TotalTokens:         make([]int64, count),
		ReasoningTokens:     make([]int64, count),
		CacheCreationTokens: make([]int64, count),
		CacheReadTokens:     make([]int64, count),
		ContextLimit:        make([]int64, count),
		Compressed:          make([]bool, count),
		RuntimeMs:           make([]int64, count),
	})
	require.NoError(t, err)
	require.Len(t, inserted, count)

	insertedIDs := make([]int64, count)
	for i, message := range inserted {
		insertedIDs[i] = message.ID
		_, err := sqlDB.ExecContext(ctx,
			"UPDATE chat_messages SET created_at = $1 WHERE id = $2",
			message.CreatedAt.Add(time.Duration(count-i)*time.Minute), message.ID)
		require.NoError(t, err)
	}

	return chat, insertedIDs
}

func chatMessageIDs(messages []database.ChatMessage) []int64 {
	ids := make([]int64, len(messages))
	for i, message := range messages {
		ids[i] = message.ID
	}
	return ids
}

func TestGetChatMessagesByChatIDOrdersByID(t *testing.T) {
	t.Parallel()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := context.Background()

	chat, insertedIDs := insertChatMessagesInvertedTimestamps(t, db, sqlDB,
		slices.Repeat([]database.ChatMessageRole{database.ChatMessageRoleUser}, 3))

	messages, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{
		ChatID:  chat.ID,
		AfterID: 0,
	})
	require.NoError(t, err)
	require.Equal(t, insertedIDs, chatMessageIDs(messages))
}

func TestGetChatMessagesByRevisionForStreamOrdersByID(t *testing.T) {
	t.Parallel()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := context.Background()

	chat, insertedIDs := insertChatMessagesInvertedTimestamps(t, db, sqlDB,
		slices.Repeat([]database.ChatMessageRole{database.ChatMessageRoleUser}, 3))

	messages, err := db.GetChatMessagesByRevisionForStream(ctx, database.GetChatMessagesByRevisionForStreamParams{
		ChatID:        chat.ID,
		AfterRevision: 0,
	})
	require.NoError(t, err)
	require.Equal(t, insertedIDs, chatMessageIDs(messages))
}

func TestGetLastChatMessageByRoleOrdersByID(t *testing.T) {
	t.Parallel()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := context.Background()

	chat, insertedIDs := insertChatMessagesInvertedTimestamps(t, db, sqlDB,
		slices.Repeat([]database.ChatMessageRole{database.ChatMessageRoleAssistant}, 3))

	last, err := db.GetLastChatMessageByRole(ctx, database.GetLastChatMessageByRoleParams{
		ChatID: chat.ID,
		Role:   database.ChatMessageRoleAssistant,
	})
	require.NoError(t, err)
	require.Equal(t, insertedIDs[len(insertedIDs)-1], last.ID)
}

// Sequence cache blocks are handed out per session, so above cache 1 a backend
// holding stale cached values can take the chat row lock second and still commit
// lower ids. Bumping a sequence cache is an ordinary throughput tweak.
func TestChatMessagesSequenceCacheIsOne(t *testing.T) {
	t.Parallel()

	_, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := context.Background()

	var cacheSize int64
	err := sqlDB.QueryRowContext(ctx,
		"SELECT cache_size FROM pg_sequences WHERE sequencename = 'chat_messages_id_seq'").
		Scan(&cacheSize)
	require.NoError(t, err)
	require.Equal(t, int64(1), cacheSize, "chat_messages_id_seq must use cache 1")
}

func TestGetChatMessagesForPromptByChatID(t *testing.T) {
	t.Parallel()

	// This test exercises a complex CTE query for prompt
	// reconstruction after compaction. It requires Postgres.
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := context.Background()

	// Helper: create a chat model config (required FK for chats).
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})

	// An AI provider row is required as a FK for model configs.
	provider := dbgen.AIProvider(t, db, database.AIProvider{
		Type:        database.AIProviderTypeOpenai,
		Name:        "test-" + uuid.NewString(),
		DisplayName: sql.NullString{String: "OpenAI", Valid: true},
		Enabled:     true,
	})
	dbgen.AIProviderKey(t, db, database.AIProviderKey{
		ProviderID: provider.ID,
		APIKey:     "test-key",
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, db, "openai", database.InsertChatModelConfigParams{
		AIProviderID:         uuid.NullUUID{UUID: provider.ID, Valid: true},
		Model:                "test-model",
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	newChat := func(t *testing.T) database.Chat {
		t.Helper()
		chat, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           user.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "test-chat-" + uuid.NewString(),
		})
		require.NoError(t, err)
		return chat
	}

	insertMsg := func(
		t *testing.T,
		chatID uuid.UUID,
		role database.ChatMessageRole,
		vis database.ChatMessageVisibility,
		compressed bool,
		content string,
	) database.ChatMessage {
		t.Helper()
		results, err := db.InsertChatMessages(ctx, database.InsertChatMessagesParams{
			ChatID:              chatID,
			CreatedBy:           []uuid.UUID{uuid.Nil},
			ModelConfigID:       []uuid.UUID{uuid.Nil},
			Role:                []database.ChatMessageRole{role},
			ContentVersion:      []int16{chatprompt.CurrentContentVersion},
			Visibility:          []database.ChatMessageVisibility{vis},
			Compressed:          []bool{compressed},
			Content:             []string{`"` + content + `"`},
			InputTokens:         []int64{0},
			OutputTokens:        []int64{0},
			TotalTokens:         []int64{0},
			ReasoningTokens:     []int64{0},
			CacheCreationTokens: []int64{0},
			CacheReadTokens:     []int64{0},
			ContextLimit:        []int64{0},
			RuntimeMs:           []int64{0},
		})
		require.NoError(t, err)
		return database.ChatMessage(results[0])
	}

	invertCreatedAt := func(t *testing.T, chatID uuid.UUID) {
		t.Helper()
		_, err := sqlDB.ExecContext(ctx,
			"UPDATE chat_messages SET created_at = now() - (id || ' seconds')::interval WHERE chat_id = $1",
			chatID)
		require.NoError(t, err)
	}

	t.Run("OrdersByIDWhenTimestampsDisagree", func(t *testing.T) {
		t.Parallel()
		chat := newChat(t)

		sys := insertMsg(t, chat.ID, database.ChatMessageRoleSystem, database.ChatMessageVisibilityModel, false, "system prompt")
		usr := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "question")
		ast := insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, false, "tool call")
		tool := insertMsg(t, chat.ID, database.ChatMessageRoleTool, database.ChatMessageVisibilityBoth, false, "tool result")
		invertCreatedAt(t, chat.ID)

		got, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, []int64{sys.ID, usr.ID, ast.ID, tool.ID}, chatMessageIDs(got),
			"the prompt must keep append order so a tool result follows its assistant call")
	})

	t.Run("CompactionBoundaryUsesID", func(t *testing.T) {
		t.Parallel()
		chat := newChat(t)

		sys := insertMsg(t, chat.ID, database.ChatMessageRoleSystem, database.ChatMessageVisibilityModel, false, "system prompt")
		insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "before first summary")
		staleSummary := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, true, "first summary")
		insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "between summaries")
		latestSummary := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, true, "second summary")
		afterLatest := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "after second summary")
		invertCreatedAt(t, chat.ID)

		got, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, []int64{sys.ID, latestSummary.ID, afterLatest.ID}, chatMessageIDs(got),
			"the boundary is compared with id, so it must also be selected by id")
		require.NotContains(t, chatMessageIDs(got), staleSummary.ID)
	})

	t.Run("NoCompaction", func(t *testing.T) {
		t.Parallel()
		chat := newChat(t)

		sys := insertMsg(t, chat.ID, database.ChatMessageRoleSystem, database.ChatMessageVisibilityModel, false, "system prompt")
		usr := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "hello")
		ast := insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, false, "hi there")

		got, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, []int64{sys.ID, usr.ID, ast.ID}, chatMessageIDs(got))
	})

	t.Run("UserOnlyVisibilityExcluded", func(t *testing.T) {
		t.Parallel()
		chat := newChat(t)

		// Messages with visibility=user should NOT appear in the
		// prompt (they are only for the UI).
		insertMsg(t, chat.ID, database.ChatMessageRoleSystem, database.ChatMessageVisibilityModel, false, "system prompt")
		insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityUser, false, "user-only msg")
		usr := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "hello")

		got, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		for _, m := range got {
			require.NotEqual(t, database.ChatMessageVisibilityUser, m.Visibility,
				"visibility=user messages should not appear in the prompt")
		}
		require.Contains(t, chatMessageIDs(got), usr.ID)
	})

	t.Run("AfterCompaction", func(t *testing.T) {
		t.Parallel()
		chat := newChat(t)

		// Pre-compaction conversation.
		sys := insertMsg(t, chat.ID, database.ChatMessageRoleSystem, database.ChatMessageVisibilityModel, false, "system prompt")
		preUser := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "old question")
		preAsst := insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, false, "old answer")

		// Compaction messages:
		// 1. Summary (role=user, visibility=model, compressed=true).
		summary := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, true, "compaction summary")
		// 2. Compressed assistant tool-call (visibility=user).
		insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityUser, true, "tool call")
		// 3. Compressed tool result (visibility=both).
		insertMsg(t, chat.ID, database.ChatMessageRoleTool, database.ChatMessageVisibilityBoth, true, "tool result")

		// Post-compaction messages.
		postUser := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "new question")
		postAsst := insertMsg(t, chat.ID, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, false, "new answer")

		got, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)

		gotIDs := chatMessageIDs(got)

		// Must include: system prompt, summary, post-compaction.
		require.Contains(t, gotIDs, sys.ID, "system prompt must be included")
		require.Contains(t, gotIDs, summary.ID, "compaction summary must be included")
		require.Contains(t, gotIDs, postUser.ID, "post-compaction user msg must be included")
		require.Contains(t, gotIDs, postAsst.ID, "post-compaction assistant msg must be included")

		// Must exclude: pre-compaction non-system messages.
		require.NotContains(t, gotIDs, preUser.ID, "pre-compaction user msg must be excluded")
		require.NotContains(t, gotIDs, preAsst.ID, "pre-compaction assistant msg must be excluded")

		// Verify ordering.
		require.Equal(t, []int64{sys.ID, summary.ID, postUser.ID, postAsst.ID}, gotIDs)
	})

	t.Run("AfterCompactionSummaryIsUserRole", func(t *testing.T) {
		t.Parallel()
		chat := newChat(t)

		// After compaction the summary must appear as role=user so
		// that LLM APIs (e.g. Anthropic) see at least one
		// non-system message in the prompt.
		insertMsg(t, chat.ID, database.ChatMessageRoleSystem, database.ChatMessageVisibilityModel, false, "system prompt")
		summary := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, true, "summary text")
		newUsr := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "new question")

		got, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)

		hasNonSystem := false
		for _, m := range got {
			if m.Role != "system" {
				hasNonSystem = true
				break
			}
		}
		require.True(t, hasNonSystem,
			"prompt must contain at least one non-system message after compaction")
		require.Contains(t, chatMessageIDs(got), summary.ID)
		require.Contains(t, chatMessageIDs(got), newUsr.ID)
	})

	t.Run("CompressedToolResultNotPickedAsSummary", func(t *testing.T) {
		t.Parallel()
		chat := newChat(t)

		// The CTE uses visibility='model' (exact match). If it
		// used IN ('model','both'), the compressed tool result
		// (visibility=both) would be picked as the "summary"
		// instead of the actual summary.
		insertMsg(t, chat.ID, database.ChatMessageRoleSystem, database.ChatMessageVisibilityModel, false, "system prompt")
		summary := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, true, "real summary")
		compressedTool := insertMsg(t, chat.ID, database.ChatMessageRoleTool, database.ChatMessageVisibilityBoth, true, "tool result")
		postUser := insertMsg(t, chat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, false, "follow-up")

		got, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)

		gotIDs := chatMessageIDs(got)
		require.Contains(t, gotIDs, summary.ID, "real summary must be included")
		require.NotContains(t, gotIDs, compressedTool.ID,
			"compressed tool result must not be included")
		require.Contains(t, gotIDs, postUser.ID)
	})
}

func TestGetWorkspaceBuildMetricsByResourceID(t *testing.T) {
	t.Parallel()

	t.Run("OK", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()

		org := dbgen.Organization(t, db, database.Organization{})
		user := dbgen.User(t, db, database.User{})
		tmpl := dbgen.Template(t, db, database.Template{
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			OrganizationID: org.ID,
			TemplateID:     uuid.NullUUID{UUID: tmpl.ID, Valid: true},
			CreatedBy:      user.ID,
		})
		ws := dbgen.Workspace(t, db, database.WorkspaceTable{
			OrganizationID:   org.ID,
			TemplateID:       tmpl.ID,
			OwnerID:          user.ID,
			AutomaticUpdates: database.AutomaticUpdatesNever,
		})
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       ws.ID,
			TemplateVersionID: tv.ID,
			JobID:             job.ID,
			InitiatorID:       user.ID,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job.ID,
		})

		parentReadyAt := dbtime.Now()
		parentStartedAt := parentReadyAt.Add(-time.Second)
		_ = dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID:     resource.ID,
			StartedAt:      sql.NullTime{Time: parentStartedAt, Valid: true},
			ReadyAt:        sql.NullTime{Time: parentReadyAt, Valid: true},
			LifecycleState: database.WorkspaceAgentLifecycleStateReady,
		})

		row, err := db.GetWorkspaceBuildMetricsByResourceID(ctx, resource.ID)
		require.NoError(t, err)
		require.True(t, row.AllAgentsReady)
		require.True(t, parentReadyAt.Equal(row.LastAgentReadyAt))
		require.Equal(t, "success", row.WorstStatus)
	})

	t.Run("SubAgentExcluded", func(t *testing.T) {
		t.Parallel()

		db, _ := dbtestutil.NewDB(t)
		ctx := context.Background()

		org := dbgen.Organization(t, db, database.Organization{})
		user := dbgen.User(t, db, database.User{})
		tmpl := dbgen.Template(t, db, database.Template{
			OrganizationID: org.ID,
			CreatedBy:      user.ID,
		})
		tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
			OrganizationID: org.ID,
			TemplateID:     uuid.NullUUID{UUID: tmpl.ID, Valid: true},
			CreatedBy:      user.ID,
		})
		ws := dbgen.Workspace(t, db, database.WorkspaceTable{
			OrganizationID:   org.ID,
			TemplateID:       tmpl.ID,
			OwnerID:          user.ID,
			AutomaticUpdates: database.AutomaticUpdatesNever,
		})
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
		})
		_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       ws.ID,
			TemplateVersionID: tv.ID,
			JobID:             job.ID,
			InitiatorID:       user.ID,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
			JobID: job.ID,
		})

		parentReadyAt := dbtime.Now()
		parentStartedAt := parentReadyAt.Add(-time.Second)
		parentAgent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID:     resource.ID,
			StartedAt:      sql.NullTime{Time: parentStartedAt, Valid: true},
			ReadyAt:        sql.NullTime{Time: parentReadyAt, Valid: true},
			LifecycleState: database.WorkspaceAgentLifecycleStateReady,
		})

		// Sub-agent with ready_at 1 hour later should be excluded.
		subAgentReadyAt := parentReadyAt.Add(time.Hour)
		subAgentStartedAt := subAgentReadyAt.Add(-time.Second)
		_ = dbgen.WorkspaceSubAgent(t, db, parentAgent, database.WorkspaceAgent{
			StartedAt:      sql.NullTime{Time: subAgentStartedAt, Valid: true},
			ReadyAt:        sql.NullTime{Time: subAgentReadyAt, Valid: true},
			LifecycleState: database.WorkspaceAgentLifecycleStateReady,
		})

		row, err := db.GetWorkspaceBuildMetricsByResourceID(ctx, resource.ID)
		require.NoError(t, err)
		require.True(t, row.AllAgentsReady)
		// LastAgentReadyAt should be the parent's, not the sub-agent's.
		require.True(t, parentReadyAt.Equal(row.LastAgentReadyAt))
		require.Equal(t, "success", row.WorstStatus)
	})
}

// TestUpsertAISeats verifies 'UpsertAISeatState' only returns true when a new
// row is inserted.
func TestUpsertAISeats(t *testing.T) {
	t.Parallel()

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	ctx := testutil.Context(t, testutil.WaitShort)

	now := dbtime.Now()

	user := dbgen.User(t, db, database.User{})
	newRow, err := db.UpsertAISeatState(ctx, database.UpsertAISeatStateParams{
		UserID:        user.ID,
		FirstUsedAt:   now.Add(time.Hour * -24),
		LastEventType: database.AISeatUsageReasonTask,
	})
	require.NoError(t, err)
	require.True(t, newRow)

	alreadyExists, err := db.UpsertAISeatState(ctx, database.UpsertAISeatStateParams{
		UserID:        user.ID,
		FirstUsedAt:   now.Add(time.Hour * -23),
		LastEventType: database.AISeatUsageReasonTask,
	})
	require.NoError(t, err)
	require.False(t, alreadyExists)

	alreadyExists, err = db.UpsertAISeatState(ctx, database.UpsertAISeatStateParams{
		UserID:        user.ID,
		FirstUsedAt:   now,
		LastEventType: database.AISeatUsageReasonTask,
	})
	require.NoError(t, err)
	require.False(t, alreadyExists)
}

func TestIncrementUserAIDailySpend(t *testing.T) {
	t.Parallel()

	// Use fixed dates to keep the test deterministic.
	day := time.Date(2024, 6, 15, 0, 0, 0, 0, time.UTC)
	nextDay := day.AddDate(0, 0, 1)

	// Given a sequence of costs upserted to the same (user, group, day),
	// when applied in order, then they accumulate into a single row.
	tests := []struct {
		name      string
		costs     []int64
		wantTotal int64
		wantErr   bool
	}{
		{name: "InsertsNewRow", costs: []int64{100}, wantTotal: 100},
		{name: "AccumulatesAcrossCalls", costs: []int64{100, 50, 30, 20}, wantTotal: 200},
		{name: "SchemaRejectsNegativeSpend", costs: []int64{-100}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)
			user := dbgen.User(t, db, database.User{})
			org := dbgen.Organization(t, db, database.Organization{})
			group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

			var row database.AIUserDailySpend
			var err error
			for _, cost := range tt.costs {
				row, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
					UserID:           user.ID,
					EffectiveGroupID: group.ID,
					Day:              day,
					CostMicros:       cost,
				})
				if err != nil {
					break
				}
			}
			if tt.wantErr {
				require.Error(t, err)
				require.True(t, database.IsCheckViolation(err, database.CheckAIUserDailySpendSpendMicrosCheck))
				return
			}
			require.NoError(t, err)
			require.Equal(t, user.ID, row.UserID)
			require.Equal(t, group.ID, row.EffectiveGroupID)
			require.Equal(t, tt.wantTotal, row.SpendMicros)
			require.True(t, row.Day.Equal(day),
				"row.Day = %s, want = %s", row.Day, day)
		})
	}

	// Given two users in the same group on the same day, when each upserts, then each gets its own row.
	t.Run("SeparateRowPerUser", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		userA := dbgen.User(t, db, database.User{})
		userB := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		userARow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: userA.ID, EffectiveGroupID: group.ID, Day: day, CostMicros: 100,
		})
		require.NoError(t, err)
		require.Equal(t, int64(100), userARow.SpendMicros)

		userBRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: userB.ID, EffectiveGroupID: group.ID, Day: day, CostMicros: 25,
		})
		require.NoError(t, err)
		require.Equal(t, int64(25), userBRow.SpendMicros,
			"userB row must not include userA spend")
	})

	// Given one user across two groups on the same day, when each upserts, then each gets its own row.
	t.Run("SeparateRowPerEffectiveGroup", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		groupA := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		groupB := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		groupARow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: groupA.ID, Day: day, CostMicros: 100,
		})
		require.NoError(t, err)
		require.Equal(t, int64(100), groupARow.SpendMicros)

		groupBRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: groupB.ID, Day: day, CostMicros: 25,
		})
		require.NoError(t, err)
		require.Equal(t, int64(25), groupBRow.SpendMicros,
			"groupB row must not include groupA spend")
	})

	// Given existing spend on day, when the same user upserts on the next day, then a new row is created.
	t.Run("SeparateRowPerDay", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		dayRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: day, CostMicros: 100,
		})
		require.NoError(t, err)
		require.Equal(t, int64(100), dayRow.SpendMicros)

		// The ON CONFLICT target is the full PK including day, so this upsert
		// cannot modify the previous day's row by construction.
		nextDayRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: nextDay, CostMicros: 25,
		})
		require.NoError(t, err)
		require.Equal(t, int64(25), nextDayRow.SpendMicros,
			"nextDay row must not include day spend")
		require.True(t, nextDayRow.Day.Equal(nextDay))
	})

	// Given a non-midnight UTC time, when upserted, then it lands on the same row as the truncated day.
	t.Run("TruncatesDayToUTCMidnight", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: day, CostMicros: 100,
		})
		require.NoError(t, err)

		dayNonTruncated := day.Add(14*time.Hour + 30*time.Minute)
		nonTruncatedRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: dayNonTruncated, CostMicros: 50,
		})
		require.NoError(t, err)
		require.Equal(t, int64(150), nonTruncatedRow.SpendMicros,
			"non-midnight UTC time should accumulate on the truncated day's row")
		require.True(t, nonTruncatedRow.Day.Equal(day),
			"row.Day = %s, want truncated = %s", nonTruncatedRow.Day, day)
	})

	// Given a non-UTC time that crosses the UTC date boundary, when upserted, then it lands on the UTC calendar day.
	t.Run("NormalizesNonUTCTimezones", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		// 2024-06-15 23:00 in UTC-5 is 2024-06-16 04:00 UTC, so this should land on nextDay (2024-06-16).
		localLate := time.Date(2024, 6, 15, 23, 0, 0, 0, time.FixedZone("UTC-5", -5*3600))
		nonUTCRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: localLate, CostMicros: 100,
		})
		require.NoError(t, err)
		require.True(t, nonUTCRow.Day.Equal(nextDay),
			"non-UTC input should land on the UTC calendar day (%s), got %s", nextDay, nonUTCRow.Day)
	})

	// Given a zero-cost upsert, when applied, then it is idempotent (creates a zero-spend row or leaves an existing one unchanged).
	t.Run("ZeroCostIsIdempotent", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		// Zero-cost upsert on a fresh key creates a row with spend = 0.
		newRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: day, CostMicros: 0,
		})
		require.NoError(t, err)
		require.Equal(t, int64(0), newRow.SpendMicros)

		// After a real upsert, the row has spend = 100.
		updatedRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: day, CostMicros: 100,
		})
		require.NoError(t, err)
		require.Equal(t, int64(100), updatedRow.SpendMicros)

		// Zero-cost upsert on the existing row leaves spend unchanged.
		sameRow, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: day, CostMicros: 0,
		})
		require.NoError(t, err)
		require.Equal(t, int64(100), sameRow.SpendMicros,
			"zero-cost upsert must not change existing spend")
	})
}

func TestGetUserAISpendSince(t *testing.T) {
	t.Parallel()

	// Use fixed dates to keep the test deterministic.
	monthStart := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	today := monthStart.AddDate(0, 0, 14)            // 2024-06-15
	prevMonthLastDay := monthStart.AddDate(0, 0, -1) // 2024-05-31

	type seedRow struct {
		day   time.Time
		spend int64
	}

	// Given seeded rows for a single (user, group), when querying since
	// monthStart, then the period sum is returned.
	tests := []struct {
		name      string
		rows      []seedRow
		wantSpend int64
	}{
		{name: "NoRows", wantSpend: 0},
		{name: "SingleRowOnToday", rows: []seedRow{{today, 100}}, wantSpend: 100},
		{name: "FirstOfMonthIncluded", rows: []seedRow{{monthStart, 50}}, wantSpend: 50},
		{name: "SumsMultipleDaysInMonth", rows: []seedRow{{monthStart, 50}, {today, 100}}, wantSpend: 150},
		{name: "ExcludesRowsBeforePeriodStart", rows: []seedRow{{prevMonthLastDay, 999}, {monthStart, 25}}, wantSpend: 25},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)
			user := dbgen.User(t, db, database.User{})
			org := dbgen.Organization(t, db, database.Organization{})
			group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

			for _, r := range tt.rows {
				_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
					UserID:           user.ID,
					EffectiveGroupID: group.ID,
					Day:              r.day,
					CostMicros:       r.spend,
				})
				require.NoError(t, err)
			}

			got, err := db.GetUserAISpendSince(ctx, database.GetUserAISpendSinceParams{
				UserID:           user.ID,
				EffectiveGroupID: group.ID,
				PeriodStart:      monthStart,
			})
			require.NoError(t, err)
			require.Equal(t, user.ID, got.UserID)
			require.Equal(t, group.ID, got.EffectiveGroupID)
			require.True(t, got.PeriodStart.Equal(monthStart),
				"PeriodStart = %s, want = %s", got.PeriodStart, monthStart)
			require.Equal(t, tt.wantSpend, got.SpendMicros)
		})
	}

	// Given two users with spend in the same group on the same day, when querying one user, then the other's spend is excluded.
	t.Run("SumExcludesOtherUsers", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		userA := dbgen.User(t, db, database.User{})
		userB := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: userA.ID, EffectiveGroupID: group.ID, Day: today, CostMicros: 100,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: userB.ID, EffectiveGroupID: group.ID, Day: today, CostMicros: 25,
		})
		require.NoError(t, err)

		got, err := db.GetUserAISpendSince(ctx, database.GetUserAISpendSinceParams{
			UserID:           userB.ID,
			EffectiveGroupID: group.ID,
			PeriodStart:      monthStart,
		})
		require.NoError(t, err)
		require.Equal(t, int64(25), got.SpendMicros,
			"userB sum must not include userA spend")
	})

	// Given one user with spend in two groups on the same day, when querying one group, then the other's spend is excluded.
	t.Run("SumExcludesOtherEffectiveGroups", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		groupA := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		groupB := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: groupA.ID, Day: today, CostMicros: 100,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: groupB.ID, Day: today, CostMicros: 25,
		})
		require.NoError(t, err)

		got, err := db.GetUserAISpendSince(ctx, database.GetUserAISpendSinceParams{
			UserID:           user.ID,
			EffectiveGroupID: groupB.ID,
			PeriodStart:      monthStart,
		})
		require.NoError(t, err)
		require.Equal(t, int64(25), got.SpendMicros,
			"groupB sum must not include groupA spend")
	})

	// Given a non-UTC period_start that lands on the previous UTC day, when queried, then it normalizes and excludes the prior day's row.
	t.Run("NormalizesNonUTCPeriodStart", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		// Seed a row on prevMonthLastDay (which lies on May 31 UTC). A naive
		// query that does not normalize the period_start would include it.
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: prevMonthLastDay, CostMicros: 999,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: monthStart, CostMicros: 25,
		})
		require.NoError(t, err)

		// 2024-05-31 23:00 in UTC-5 is 2024-06-01 04:00 UTC, so the
		// normalized period_start lands on June 1.
		localLate := time.Date(2024, 5, 31, 23, 0, 0, 0, time.FixedZone("UTC-5", -5*3600))
		got, err := db.GetUserAISpendSince(ctx, database.GetUserAISpendSinceParams{
			UserID:           user.ID,
			EffectiveGroupID: group.ID,
			PeriodStart:      localLate,
		})
		require.NoError(t, err)
		require.True(t, got.PeriodStart.Equal(monthStart),
			"PeriodStart should be normalized to 2024-06-01 UTC, got %s", got.PeriodStart)
		require.Equal(t, int64(25), got.SpendMicros,
			"sum must exclude prevMonthLastDay row after normalization")
	})
}

func TestGetUserAISpendByEffectiveGroupsSince(t *testing.T) {
	t.Parallel()

	monthStart := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	today := monthStart.AddDate(0, 0, 14)
	prevMonthLastDay := monthStart.AddDate(0, 0, -1)

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	user := dbgen.User(t, db, database.User{})
	otherUser := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	spentGroup := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
	idleGroup := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
	unrequestedGroup := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

	for _, row := range []database.IncrementUserAIDailySpendParams{
		{UserID: user.ID, EffectiveGroupID: spentGroup.ID, Day: prevMonthLastDay, CostMicros: 999},
		{UserID: user.ID, EffectiveGroupID: spentGroup.ID, Day: monthStart, CostMicros: 50},
		{UserID: user.ID, EffectiveGroupID: spentGroup.ID, Day: today, CostMicros: 100},
		{UserID: otherUser.ID, EffectiveGroupID: spentGroup.ID, Day: today, CostMicros: 7},
		{UserID: otherUser.ID, EffectiveGroupID: idleGroup.ID, Day: today, CostMicros: 7},
		{UserID: user.ID, EffectiveGroupID: unrequestedGroup.ID, Day: today, CostMicros: 3},
	} {
		_, err := db.IncrementUserAIDailySpend(ctx, row)
		require.NoError(t, err)
	}

	// Spend before the period, other users' spend and unrequested groups are
	// excluded. A requested group without spend still returns a row.
	got, err := db.GetUserAISpendByEffectiveGroupsSince(ctx, database.GetUserAISpendByEffectiveGroupsSinceParams{
		UserID:            user.ID,
		EffectiveGroupIds: []uuid.UUID{spentGroup.ID, idleGroup.ID},
		PeriodStart:       monthStart,
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []database.GetUserAISpendByEffectiveGroupsSinceRow{
		{EffectiveGroupID: spentGroup.ID, SpendMicros: 150},
		{EffectiveGroupID: idleGroup.ID, SpendMicros: 0},
	}, got)
}

func TestGetOrganizationGroupsAISpend(t *testing.T) {
	t.Parallel()

	// Use fixed dates to keep the test deterministic.
	monthStart := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	now := monthStart.AddDate(0, 0, 14)              // 2024-06-15
	prevMonthLastDay := monthStart.AddDate(0, 0, -1) // 2024-05-31

	// nullInt64 keeps the expectations below readable.
	nullInt64 := func(v int64) sql.NullInt64 {
		return sql.NullInt64{Int64: v, Valid: true}
	}

	type groupBudget struct {
		group string
		limit int64
	}
	type membership struct {
		user  string
		group string
	}
	type override struct {
		user  string
		group string
		limit int64
	}
	type spendRow struct {
		user  string
		group string
		day   time.Time
		spend int64
	}
	type wantGroup struct {
		spendLimit sql.NullInt64
		totalLimit sql.NullInt64
		spend      int64
	}

	// A case declares its groups, members, overrides and spend by name. Every
	// named group is created in one org and queried, and every named user is an
	// org member.
	tests := []struct {
		name      string
		budgets   []groupBudget
		members   []membership
		overrides []override
		spend     []spendRow
		want      map[string]wantGroup
	}{
		{
			name: "NoBudgetNoSpend",
			want: map[string]wantGroup{
				"eng": {spendLimit: sql.NullInt64{}, totalLimit: sql.NullInt64{}},
			},
		},
		{
			name:    "ZeroLimitBudget",
			budgets: []groupBudget{{group: "eng", limit: 0}},
			want: map[string]wantGroup{
				"eng": {spendLimit: nullInt64(0), totalLimit: nullInt64(0)},
			},
		},
		{
			// The group has no members, so nothing is attributed to it and the
			// total is zero despite the budget.
			name:    "BudgetZeroSpend",
			budgets: []groupBudget{{group: "eng", limit: 1_000_000}},
			want: map[string]wantGroup{
				"eng": {spendLimit: nullInt64(1_000_000), totalLimit: nullInt64(0)},
			},
		},
		{
			// alice has spend attributed to the group but is currently not a member, so the
			// total stays zero while the spend counts.
			name:    "BudgetWithSpend",
			budgets: []groupBudget{{group: "eng", limit: 1_000_000}},
			spend:   []spendRow{{user: "alice", group: "eng", day: now, spend: 250}},
			want: map[string]wantGroup{
				"eng": {spendLimit: nullInt64(1_000_000), totalLimit: nullInt64(0), spend: 250},
			},
		},
		{
			name:  "NoBudgetWithSpend",
			spend: []spendRow{{user: "alice", group: "eng", day: now, spend: 100}},
			want: map[string]wantGroup{
				"eng": {spendLimit: sql.NullInt64{}, totalLimit: sql.NullInt64{}, spend: 100},
			},
		},
		{
			name:    "BudgetedTwoPlainMembers",
			budgets: []groupBudget{{group: "eng", limit: 100}},
			members: []membership{{user: "alice", group: "eng"}, {user: "bob", group: "eng"}},
			want: map[string]wantGroup{
				"eng": {spendLimit: nullInt64(100), totalLimit: nullInt64(200)},
			},
		},
		{
			name:      "BudgetedPlainMemberPlusOverride",
			budgets:   []groupBudget{{group: "eng", limit: 100}},
			members:   []membership{{user: "alice", group: "eng"}, {user: "bob", group: "eng"}},
			overrides: []override{{user: "alice", group: "eng", limit: 1000}},
			// The override replaces its holder's share of the group limit.
			want: map[string]wantGroup{
				"eng": {spendLimit: nullInt64(100), totalLimit: nullInt64(1100)},
			},
		},
		{
			name:      "BudgetedOnlyOverrideMember",
			budgets:   []groupBudget{{group: "eng", limit: 100}},
			members:   []membership{{user: "alice", group: "eng"}},
			overrides: []override{{user: "alice", group: "eng", limit: 1000}},
			want: map[string]wantGroup{
				"eng": {spendLimit: nullInt64(100), totalLimit: nullInt64(1000)},
			},
		},
		{
			name:    "BudgetedZeroLimitWithMembers",
			budgets: []groupBudget{{group: "eng", limit: 0}},
			members: []membership{{user: "alice", group: "eng"}, {user: "bob", group: "eng"}},
			want: map[string]wantGroup{
				"eng": {spendLimit: nullInt64(0), totalLimit: nullInt64(0)},
			},
		},
		{
			name:    "UnbudgetedWithMembers",
			members: []membership{{user: "alice", group: "eng"}, {user: "bob", group: "eng"}},
			want: map[string]wantGroup{
				"eng": {spendLimit: sql.NullInt64{}, totalLimit: sql.NullInt64{}},
			},
		},
		{
			name:      "UnbudgetedWithOverride",
			members:   []membership{{user: "alice", group: "eng"}},
			overrides: []override{{user: "alice", group: "eng", limit: 1000}},
			// Members of a group with no budget spend without a cap, so the
			// override does not make the group's total finite.
			want: map[string]wantGroup{
				"eng": {spendLimit: sql.NullInt64{}, totalLimit: sql.NullInt64{}},
			},
		},
		{
			name: "MemberResolvesToHigherBudgetGroup",
			budgets: []groupBudget{
				{group: "eng", limit: 100},
				{group: "platform", limit: 500},
			},
			members: []membership{
				{user: "alice", group: "eng"},
				{user: "bob", group: "eng"},
				{user: "alice", group: "platform"},
			},
			// alice is attributed to the higher-limit group, so only bob counts
			// toward eng.
			want: map[string]wantGroup{
				"eng":      {spendLimit: nullInt64(100), totalLimit: nullInt64(100)},
				"platform": {spendLimit: nullInt64(500), totalLimit: nullInt64(500)},
			},
		},
		{
			name: "OverrideChargedToOtherGroup",
			budgets: []groupBudget{
				{group: "eng", limit: 100},
				{group: "platform", limit: 50},
			},
			members: []membership{
				{user: "alice", group: "eng"},
				{user: "bob", group: "eng"},
				{user: "alice", group: "platform"},
			},
			overrides: []override{{user: "alice", group: "platform", limit: 1000}},
			// The override attributes alice to platform even though eng carries
			// the higher group limit.
			want: map[string]wantGroup{
				"eng":      {spendLimit: nullInt64(100), totalLimit: nullInt64(100)},
				"platform": {spendLimit: nullInt64(50), totalLimit: nullInt64(1000)},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)

			// Given: the groups, members, overrides and spend the case declares.
			org := dbgen.Organization(t, db, database.Organization{})
			groupIDs := make(map[string]uuid.UUID)
			groupID := func(name string) uuid.UUID {
				if id, ok := groupIDs[name]; ok {
					return id
				}
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				groupIDs[name] = group.ID
				return group.ID
			}
			userIDs := make(map[string]uuid.UUID)
			userID := func(name string) uuid.UUID {
				if id, ok := userIDs[name]; ok {
					return id
				}
				user := dbgen.User(t, db, database.User{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{
					UserID:         user.ID,
					OrganizationID: org.ID,
				})
				userIDs[name] = user.ID
				return user.ID
			}

			for name := range tt.want {
				groupID(name)
			}
			for _, b := range tt.budgets {
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
					GroupID:          groupID(b.group),
					SpendLimitMicros: b.limit,
				})
				require.NoError(t, err)
			}
			for _, m := range tt.members {
				dbgen.GroupMember(t, db, database.GroupMemberTable{
					GroupID: groupID(m.group),
					UserID:  userID(m.user),
				})
			}
			for _, o := range tt.overrides {
				_, err := db.UpsertUserAIBudgetOverride(ctx, database.UpsertUserAIBudgetOverrideParams{
					UserID:           userID(o.user),
					GroupID:          groupID(o.group),
					SpendLimitMicros: o.limit,
				})
				require.NoError(t, err)
			}
			for _, s := range tt.spend {
				_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
					UserID:           userID(s.user),
					EffectiveGroupID: groupID(s.group),
					Day:              s.day,
					CostMicros:       s.spend,
				})
				require.NoError(t, err)
			}

			// When: querying every group the case declares.
			queried := make([]uuid.UUID, 0, len(groupIDs))
			for _, id := range groupIDs {
				queried = append(queried, id)
			}
			got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
				OrganizationID: org.ID,
				GroupIds:       queried,
				PeriodStart:    monthStart,
			})
			require.NoError(t, err)

			// Then: each group reports its own limit, spend, and the combined
			// limit of the members attributed to it.
			require.Len(t, got, len(groupIDs))
			byID := make(map[uuid.UUID]database.GetOrganizationGroupsAISpendRow, len(got))
			for _, r := range got {
				byID[r.GroupID] = r
			}
			for name, want := range tt.want {
				row, ok := byID[groupIDs[name]]
				require.True(t, ok, "group %q missing from response", name)
				require.Equal(t, org.ID, row.OrganizationID)
				require.Equal(t, want.spendLimit, row.SpendLimitMicros, "%s spend_limit_micros", name)
				require.Equal(t, want.totalLimit, row.TotalSpendLimitMicros, "%s total_spend_limit_micros", name)
				require.Equal(t, want.spend, row.CurrentSpendMicros, "%s current_spend_micros", name)
			}
		})
	}

	t.Run("MultipleGroupsInSameOrg", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: two groups in the same org with different budget and spend.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		groupA := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		groupB := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          groupA.ID,
			SpendLimitMicros: 1_000_000,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: groupA.ID, Day: now, CostMicros: 250,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: groupB.ID, Day: now, CostMicros: 500,
		})
		require.NoError(t, err)

		// When: querying spend for both groups in one call.
		got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
			OrganizationID: org.ID,
			GroupIds:       []uuid.UUID{groupA.ID, groupB.ID},
			PeriodStart:    monthStart,
		})
		require.NoError(t, err)

		// Then: both are returned with their own budget and spend aggregates.
		require.Len(t, got, 2)
		byID := make(map[uuid.UUID]database.GetOrganizationGroupsAISpendRow, len(got))
		for _, r := range got {
			byID[r.GroupID] = r
		}
		rowA, ok := byID[groupA.ID]
		require.True(t, ok, "groupA missing from response")
		require.Equal(t, sql.NullInt64{Int64: 1_000_000, Valid: true}, rowA.SpendLimitMicros)
		// Neither group has members, so the budgeted group totals zero and the
		// unbudgeted one is null.
		require.Equal(t, sql.NullInt64{Int64: 0, Valid: true}, rowA.TotalSpendLimitMicros)
		require.Equal(t, int64(250), rowA.CurrentSpendMicros)
		rowB, ok := byID[groupB.ID]
		require.True(t, ok, "groupB missing from response")
		require.Equal(t, sql.NullInt64{}, rowB.SpendLimitMicros)
		require.Equal(t, sql.NullInt64{}, rowB.TotalSpendLimitMicros)
		require.Equal(t, int64(500), rowB.CurrentSpendMicros)
	})

	t.Run("ExcludesGroupsInOtherOrgs", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a group in a different org with its own budget and spend.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		otherOrg := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		otherOrgGroup := dbgen.Group(t, db, database.Group{OrganizationID: otherOrg.ID})
		_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          otherOrgGroup.ID,
			SpendLimitMicros: 9_999_999,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: otherOrgGroup.ID, Day: now, CostMicros: 999,
		})
		require.NoError(t, err)

		// When: querying the primary org with both group IDs.
		got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
			OrganizationID: org.ID,
			GroupIds:       []uuid.UUID{group.ID, otherOrgGroup.ID},
			PeriodStart:    monthStart,
		})
		require.NoError(t, err)

		// Then: only the primary-org group is returned, and the cross-org group's budget and spend are absent.
		require.Len(t, got, 1)
		require.Equal(t, group.ID, got[0].GroupID)
		require.Equal(t, sql.NullInt64{}, got[0].SpendLimitMicros,
			"cross-org group's budget must not leak")
		require.Equal(t, int64(0), got[0].CurrentSpendMicros,
			"cross-org group's spend must not leak")
	})

	t.Run("ExcludesGroupIDsNotInList", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: two groups in the same org.
		org := dbgen.Organization(t, db, database.Organization{})
		groupA := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		_ = dbgen.Group(t, db, database.Group{OrganizationID: org.ID})

		// When: querying with only one of the group IDs.
		got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
			OrganizationID: org.ID,
			GroupIds:       []uuid.UUID{groupA.ID},
			PeriodStart:    monthStart,
		})
		require.NoError(t, err)

		// Then: only the requested group is returned.
		require.Len(t, got, 1)
		require.Equal(t, groupA.ID, got[0].GroupID)
	})

	t.Run("ExcludesSpendBeforePeriodStart", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: spend both in the prior period and in the current period.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: prevMonthLastDay, CostMicros: 999,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: monthStart, CostMicros: 25,
		})
		require.NoError(t, err)

		// When: querying since monthStart.
		got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
			OrganizationID: org.ID,
			GroupIds:       []uuid.UUID{group.ID},
			PeriodStart:    monthStart,
		})
		require.NoError(t, err)

		// Then: only the current-period spend is aggregated.
		require.Len(t, got, 1)
		require.Equal(t, int64(25), got[0].CurrentSpendMicros)
	})

	t.Run("AggregatesSpendAcrossUsers", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: spend from two users attributed to the same group.
		userA := dbgen.User(t, db, database.User{})
		userB := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: userA.ID, EffectiveGroupID: group.ID, Day: now, CostMicros: 100,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: userB.ID, EffectiveGroupID: group.ID, Day: now, CostMicros: 25,
		})
		require.NoError(t, err)

		// When: querying the group's spend.
		got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
			OrganizationID: org.ID,
			GroupIds:       []uuid.UUID{group.ID},
			PeriodStart:    monthStart,
		})
		require.NoError(t, err)

		// Then: the group's aggregate sums both users' spend.
		require.Len(t, got, 1)
		require.Equal(t, int64(125), got[0].CurrentSpendMicros)
	})

	t.Run("NormalizesNonUTCPeriodStart", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: spend both in the prior UTC day and the first day of the current UTC month.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: prevMonthLastDay, CostMicros: 999,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: monthStart, CostMicros: 25,
		})
		require.NoError(t, err)

		// When: querying with a non-UTC period_start that normalizes to June 1 UTC.
		// 2024-05-31 23:00 in UTC-5 is 2024-06-01 04:00 UTC.
		localLate := time.Date(2024, 5, 31, 23, 0, 0, 0, time.FixedZone("UTC-5", -5*3600))
		got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
			OrganizationID: org.ID,
			GroupIds:       []uuid.UUID{group.ID},
			PeriodStart:    localLate,
		})
		require.NoError(t, err)

		// Then: the prior UTC day's spend is excluded from the aggregate.
		require.Len(t, got, 1)
		require.Equal(t, int64(25), got[0].CurrentSpendMicros,
			"sum must exclude prevMonthLastDay row after normalization")
	})

	t.Run("EveryoneGroupCountsOrgMembers", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: an org with two members and the prebuilds system user whose
		// implicit Everyone group carries the only budget.
		org := dbgen.Organization(t, db, database.Organization{})
		for range 2 {
			user := dbgen.User(t, db, database.User{})
			dbgen.OrganizationMember(t, db, database.OrganizationMember{
				UserID:         user.ID,
				OrganizationID: org.ID,
			})
		}
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			UserID:         database.PrebuildsSystemUserID,
			OrganizationID: org.ID,
		})
		// The Everyone group has ID equal to the organization ID and must be
		// inserted explicitly for the group_ai_budgets FK constraint.
		//nolint:gocritic // Requires system context.
		_, err := db.InsertAllUsersGroup(dbauthz.AsSystemRestricted(ctx), org.ID)
		require.NoError(t, err)
		_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          org.ID,
			SpendLimitMicros: 100,
		})
		require.NoError(t, err)

		// When: querying the Everyone group.
		got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
			OrganizationID: org.ID,
			GroupIds:       []uuid.UUID{org.ID},
			PeriodStart:    monthStart,
		})
		require.NoError(t, err)

		// Then: only non-system org members count toward the total.
		require.Len(t, got, 1)
		require.Equal(t, sql.NullInt64{Int64: 100, Valid: true}, got[0].SpendLimitMicros, "spend_limit_micros")
		require.Equal(t, sql.NullInt64{Int64: 200, Valid: true}, got[0].TotalSpendLimitMicros, "total_spend_limit_micros")
		require.Equal(t, int64(0), got[0].CurrentSpendMicros, "current_spend_micros")
	})

	t.Run("EveryoneGroupWithoutBudgetIsUnlimited", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: an org with two members and no budget anywhere, which is where
		// uncapped users are attributed.
		org := dbgen.Organization(t, db, database.Organization{})
		for range 2 {
			user := dbgen.User(t, db, database.User{})
			dbgen.OrganizationMember(t, db, database.OrganizationMember{
				UserID:         user.ID,
				OrganizationID: org.ID,
			})
		}
		//nolint:gocritic // Requires system context.
		_, err := db.InsertAllUsersGroup(dbauthz.AsSystemRestricted(ctx), org.ID)
		require.NoError(t, err)

		// When: querying the Everyone group.
		got, err := db.GetOrganizationGroupsAISpend(ctx, database.GetOrganizationGroupsAISpendParams{
			OrganizationID: org.ID,
			GroupIds:       []uuid.UUID{org.ID},
			PeriodStart:    monthStart,
		})
		require.NoError(t, err)

		// Then: the total is null, so the group reads as unlimited.
		require.Len(t, got, 1)
		require.Equal(t, sql.NullInt64{}, got[0].SpendLimitMicros, "spend_limit_micros")
		require.Equal(t, sql.NullInt64{}, got[0].TotalSpendLimitMicros, "total_spend_limit_micros")
		require.Equal(t, int64(0), got[0].CurrentSpendMicros, "current_spend_micros")
	})
}

func TestGetGroupMembersAISpend(t *testing.T) {
	t.Parallel()

	// Use fixed dates to keep the test deterministic.
	monthStart := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
	now := monthStart.AddDate(0, 0, 14)              // 2024-06-15
	prevMonthLastDay := monthStart.AddDate(0, 0, -1) // 2024-05-31

	tests := []struct {
		name                string
		groupLimit          int64
		overrideLimit       int64
		spend               int64
		wantEffectiveGroup  bool
		wantEffectiveLimit  sql.NullInt64
		wantEffectiveSource sql.NullString
		wantSpend           int64
	}{
		{
			name:                "NoBudgetNoSpend",
			wantEffectiveGroup:  false,
			wantEffectiveLimit:  sql.NullInt64{},
			wantEffectiveSource: sql.NullString{},
			wantSpend:           0,
		},
		{
			name:                "GroupBudget",
			groupLimit:          1_000_000,
			wantEffectiveGroup:  true,
			wantEffectiveLimit:  sql.NullInt64{Int64: 1_000_000, Valid: true},
			wantEffectiveSource: sql.NullString{String: "group", Valid: true},
			wantSpend:           0,
		},
		{
			name:                "OverrideBudget",
			overrideLimit:       500_000,
			wantEffectiveGroup:  true,
			wantEffectiveLimit:  sql.NullInt64{Int64: 500_000, Valid: true},
			wantEffectiveSource: sql.NullString{String: "user_override", Valid: true},
			wantSpend:           0,
		},
		{
			name:                "NoBudgetWithSpend",
			spend:               250,
			wantEffectiveGroup:  false,
			wantEffectiveLimit:  sql.NullInt64{},
			wantEffectiveSource: sql.NullString{},
			wantSpend:           250,
		},
		{
			name:                "BudgetWithSpend",
			groupLimit:          1_000_000,
			spend:               250,
			wantEffectiveGroup:  true,
			wantEffectiveLimit:  sql.NullInt64{Int64: 1_000_000, Valid: true},
			wantEffectiveSource: sql.NullString{String: "group", Valid: true},
			wantSpend:           250,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)

			// Given: a member of the queried group, optionally with a group
			// budget, a user override, and seeded spend.
			user := dbgen.User(t, db, database.User{})
			org := dbgen.Organization(t, db, database.Organization{})
			group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
			dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
			dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
			if tt.groupLimit > 0 {
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
					GroupID:          group.ID,
					SpendLimitMicros: tt.groupLimit,
				})
				require.NoError(t, err)
			}
			if tt.overrideLimit > 0 {
				_, err := db.UpsertUserAIBudgetOverride(ctx, database.UpsertUserAIBudgetOverrideParams{
					UserID:           user.ID,
					GroupID:          group.ID,
					SpendLimitMicros: tt.overrideLimit,
				})
				require.NoError(t, err)
			}
			if tt.spend > 0 {
				_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
					UserID: user.ID, EffectiveGroupID: group.ID, Day: now, CostMicros: tt.spend,
				})
				require.NoError(t, err)
			}

			// When: querying spend for the user.
			got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
				GroupID:     group.ID,
				UserIds:     []uuid.UUID{user.ID},
				PeriodStart: monthStart,
			})
			require.NoError(t, err)

			// Then: one row with the expected effective group, limit, source, and spend.
			require.Len(t, got, 1)
			require.Equal(t, user.ID, got[0].UserID)
			require.Equal(t, org.ID, got[0].OrganizationID)
			if tt.wantEffectiveGroup {
				require.Equal(t, uuid.NullUUID{UUID: group.ID, Valid: true}, got[0].EffectiveGroupID)
			} else {
				require.False(t, got[0].EffectiveGroupID.Valid, "expected no effective group")
			}
			require.Equal(t, tt.wantEffectiveLimit, got[0].EffectiveSpendLimitMicros)
			require.Equal(t, tt.wantEffectiveSource, got[0].EffectiveLimitSource)
			require.Equal(t, tt.wantSpend, got[0].GroupSpendMicros)
		})
	}

	t.Run("MultipleMembers", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: two group members with different spend attributed to the group.
		userA := dbgen.User(t, db, database.User{})
		userB := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: userA.ID, OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: userB.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: userA.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: userB.ID})
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: userA.ID, EffectiveGroupID: group.ID, Day: now, CostMicros: 100,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: userB.ID, EffectiveGroupID: group.ID, Day: now, CostMicros: 250,
		})
		require.NoError(t, err)

		// When: querying spend for both users.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     group.ID,
			UserIds:     []uuid.UUID{userA.ID, userB.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: both users are returned with their own aggregate spend.
		require.Len(t, got, 2)
		byID := make(map[uuid.UUID]database.GetGroupMembersAISpendRow, len(got))
		for _, row := range got {
			byID[row.UserID] = row
		}
		require.Equal(t, int64(100), byID[userA.ID].GroupSpendMicros)
		require.Equal(t, int64(250), byID[userB.ID].GroupSpendMicros)
		for _, row := range got {
			require.False(t, row.EffectiveGroupID.Valid)
		}
	})

	t.Run("AggregatesSpendAcrossDays", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a group member with spend on multiple days in the period.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
		days := []time.Time{monthStart, monthStart.AddDate(0, 0, 7), monthStart.AddDate(0, 0, 14)}
		for i, day := range days {
			_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
				UserID: user.ID, EffectiveGroupID: group.ID, Day: day, CostMicros: int64((i + 1) * 100),
			})
			require.NoError(t, err)
		}

		// When: querying the group's member spend.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     group.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: per-user spend is summed across all days in the period.
		require.Len(t, got, 1)
		require.False(t, got[0].EffectiveGroupID.Valid)
		require.Equal(t, int64(600), got[0].GroupSpendMicros)
	})

	t.Run("OverrideWins", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a member of the queried group who is also in two other
		// budgeted groups, one being the natural highest-limit and the other
		// set via a user override.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		queried := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		overrideTarget := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		highestLimit := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: queried.ID, UserID: user.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: overrideTarget.ID, UserID: user.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: highestLimit.ID, UserID: user.ID})
		_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          overrideTarget.ID,
			SpendLimitMicros: 1_000_000,
		})
		require.NoError(t, err)
		_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          highestLimit.ID,
			SpendLimitMicros: 5_000_000,
		})
		require.NoError(t, err)
		_, err = db.UpsertUserAIBudgetOverride(ctx, database.UpsertUserAIBudgetOverrideParams{
			UserID:           user.ID,
			GroupID:          overrideTarget.ID,
			SpendLimitMicros: 500_000,
		})
		require.NoError(t, err)

		// When: querying spend for the user.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     queried.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: the override target wins over the highest-limit group.
		require.Len(t, got, 1)
		require.Equal(t, uuid.NullUUID{UUID: overrideTarget.ID, Valid: true}, got[0].EffectiveGroupID)
		require.Equal(t, sql.NullInt64{Int64: 500_000, Valid: true}, got[0].EffectiveSpendLimitMicros)
		require.Equal(t, sql.NullString{String: "user_override", Valid: true}, got[0].EffectiveLimitSource)
		require.Equal(t, int64(0), got[0].GroupSpendMicros)
	})

	t.Run("EqualBudgetTieBreak", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a member of the queried group who is in two same-org groups
		// with identical spend limits.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		queried := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		groupA := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		groupB := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: queried.ID, UserID: user.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: groupA.ID, UserID: user.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: groupB.ID, UserID: user.ID})
		_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          groupA.ID,
			SpendLimitMicros: 1_000_000,
		})
		require.NoError(t, err)
		_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          groupB.ID,
			SpendLimitMicros: 1_000_000,
		})
		require.NoError(t, err)

		// Both groups are in the same org, so both resolve to the same
		// organization membership and the tie falls to the lowest group ID.
		winner := groupA.ID
		// Postgres orders the uuid type by its bytes.
		if bytes.Compare(groupB.ID[:], groupA.ID[:]) < 0 {
			winner = groupB.ID
		}

		// When: querying spend for the user.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     queried.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: the tie falls to the lowest group ID.
		require.Len(t, got, 1)
		require.Equal(t, uuid.NullUUID{UUID: winner, Valid: true}, got[0].EffectiveGroupID)
		require.Equal(t, sql.NullInt64{Int64: 1_000_000, Valid: true}, got[0].EffectiveSpendLimitMicros)
		require.Equal(t, sql.NullString{String: "group", Valid: true}, got[0].EffectiveLimitSource)
		require.Equal(t, int64(0), got[0].GroupSpendMicros)
	})

	t.Run("EveryoneGroupCounts", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a member of the queried group whose only budgeted group is
		// the org's implicit Everyone group.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		queried := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: queried.ID, UserID: user.ID})
		// The Everyone group has ID equal to the organization ID and must be
		// inserted explicitly for this test's FK constraint on group_ai_budgets.
		//nolint:gocritic // Requires system context.
		_, err := db.InsertAllUsersGroup(dbauthz.AsSystemRestricted(ctx), org.ID)
		require.NoError(t, err)
		_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          org.ID,
			SpendLimitMicros: 1_000_000,
		})
		require.NoError(t, err)

		// When: querying spend for the user.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     queried.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: effective_group_id resolves to the Everyone group and exposes
		// its effective budget without treating it as the queried group's budget.
		require.Len(t, got, 1)
		require.Equal(t, uuid.NullUUID{UUID: org.ID, Valid: true}, got[0].EffectiveGroupID)
		require.Equal(t, sql.NullInt64{Int64: 1_000_000, Valid: true}, got[0].EffectiveSpendLimitMicros)
		require.Equal(t, sql.NullString{String: "group", Valid: true}, got[0].EffectiveLimitSource)
		require.Equal(t, int64(0), got[0].GroupSpendMicros)
	})

	t.Run("FallbackToEveryoneGroup", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: an unbudgeted member of the queried group whose org has an
		// Everyone group but no override or budgeted group.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		queried := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: queried.ID, UserID: user.ID})
		// The Everyone group (id == org id) must exist for the effective group
		// join to resolve the fallback.
		//nolint:gocritic // Requires system context.
		_, err := db.InsertAllUsersGroup(dbauthz.AsSystemRestricted(ctx), org.ID)
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: queried.ID, Day: now, CostMicros: 250,
		})
		require.NoError(t, err)

		// When: querying spend for the user.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     queried.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: with no budget, the effective group falls back to the Everyone
		// group. The effective and queried-group budgets are null, and
		// queried-group spend is returned.
		require.Len(t, got, 1)
		require.Equal(t, uuid.NullUUID{UUID: org.ID, Valid: true}, got[0].EffectiveGroupID)
		require.False(t, got[0].EffectiveSpendLimitMicros.Valid)
		require.False(t, got[0].EffectiveLimitSource.Valid)
		require.Equal(t, int64(250), got[0].GroupSpendMicros)
	})

	t.Run("CrossOrgFallbackMasked", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: an unbudgeted member of the queried group who joined another
		// org earlier. The fallback picks the earlier org's Everyone group.
		user := dbgen.User(t, db, database.User{})
		queriedOrg := dbgen.Organization(t, db, database.Organization{})
		otherOrg := dbgen.Organization(t, db, database.Organization{})
		queried := dbgen.Group(t, db, database.Group{OrganizationID: queriedOrg.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: otherOrg.ID, CreatedAt: dbtime.Now().Add(-time.Hour)})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: queriedOrg.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: queried.ID, UserID: user.ID})
		// Both orgs have an Everyone group (id == org id), as in production.
		//nolint:gocritic // Requires system context.
		_, err := db.InsertAllUsersGroup(dbauthz.AsSystemRestricted(ctx), queriedOrg.ID)
		require.NoError(t, err)
		//nolint:gocritic // Requires system context.
		_, err = db.InsertAllUsersGroup(dbauthz.AsSystemRestricted(ctx), otherOrg.ID)
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: queried.ID, Day: now, CostMicros: 250,
		})
		require.NoError(t, err)

		// When: querying spend for the user.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     queried.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: the fallback resolves to the other org's Everyone group, so
		// effective_group_id is masked to null, while queried-group spend still
		// returns.
		require.Len(t, got, 1)
		require.False(t, got[0].EffectiveGroupID.Valid, "cross-org effective group must be masked")
		require.False(t, got[0].EffectiveSpendLimitMicros.Valid)
		require.False(t, got[0].EffectiveLimitSource.Valid)
		require.Equal(t, int64(250), got[0].GroupSpendMicros)
	})

	t.Run("SpendWithDifferentEffectiveGroup", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a group member with spend attributed to the queried group,
		// whose current effective group is a different same-org group.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		queried := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		other := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: queried.ID, UserID: user.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: other.ID, UserID: user.ID})
		_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          other.ID,
			SpendLimitMicros: 1_000_000,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: queried.ID, Day: now, CostMicros: 250,
		})
		require.NoError(t, err)

		// When: querying the queried group's spend for the user.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     queried.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: queried-group spend is returned, effective_group_id and its
		// budget identify the other group, and the queried-group budget is null.
		require.Len(t, got, 1)
		require.Equal(t, uuid.NullUUID{UUID: other.ID, Valid: true}, got[0].EffectiveGroupID)
		require.Equal(t, sql.NullInt64{Int64: 1_000_000, Valid: true}, got[0].EffectiveSpendLimitMicros)
		require.Equal(t, sql.NullString{String: "group", Valid: true}, got[0].EffectiveLimitSource)
		require.Equal(t, int64(250), got[0].GroupSpendMicros)
	})

	t.Run("ExcludesOtherGroupSpend", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a group member with spend attributed to a different group in the same org.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		otherGroup := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: otherGroup.ID, Day: now, CostMicros: 500,
		})
		require.NoError(t, err)

		// When: querying spend for the queried group.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     group.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: spend attributed to the other group is not counted.
		require.Len(t, got, 1)
		require.False(t, got[0].EffectiveGroupID.Valid)
		require.Equal(t, int64(0), got[0].GroupSpendMicros)
	})

	t.Run("ExcludesNonMembers", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a member of the queried group and a non-member in the same org.
		member := dbgen.User(t, db, database.User{})
		nonMember := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: member.ID, OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: nonMember.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: member.ID})

		// When: querying with both user IDs.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     group.ID,
			UserIds:     []uuid.UUID{member.ID, nonMember.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: only the group member is returned.
		require.Len(t, got, 1)
		require.Equal(t, member.ID, got[0].UserID)
		require.False(t, got[0].EffectiveGroupID.Valid)
		require.Equal(t, int64(0), got[0].GroupSpendMicros)
	})

	t.Run("HidesFormerMember", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a user who has historical spend attributed to the queried
		// group but is not currently a member of it.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		queried := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: queried.ID, Day: now, CostMicros: 500,
		})
		require.NoError(t, err)

		// When: querying the queried group's spend for the user.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     queried.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: the user is filtered out and their historical spend is not returned.
		require.Empty(t, got)
	})

	t.Run("CrossOrgEffectiveGroupMasked", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a member of the queried group whose highest-limit budget
		// group is in a different org.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		otherOrg := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		otherOrgGroup := dbgen.Group(t, db, database.Group{OrganizationID: otherOrg.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: otherOrg.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: otherOrgGroup.ID, UserID: user.ID})
		_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
			GroupID:          otherOrgGroup.ID,
			SpendLimitMicros: 9_999_999,
		})
		require.NoError(t, err)
		// Seed spend attributed to the queried group so we can assert it is
		// still returned even when the effective group is masked.
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: now, CostMicros: 250,
		})
		require.NoError(t, err)

		// When: querying spend for the user in the queried group's org.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     group.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: effective_group_id is masked to NULL, the highest-limit group is cross-org.
		// The queried-group spend is still returned.
		require.Len(t, got, 1)
		require.False(t, got[0].EffectiveGroupID.Valid, "cross-org effective group must be masked")
		require.False(t, got[0].EffectiveSpendLimitMicros.Valid)
		require.False(t, got[0].EffectiveLimitSource.Valid)
		require.Equal(t, int64(250), got[0].GroupSpendMicros)
	})

	t.Run("ExcludesSpendBeforePeriodStart", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a group member with spend both in the prior period and in the current period.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: prevMonthLastDay, CostMicros: 999,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: monthStart, CostMicros: 25,
		})
		require.NoError(t, err)

		// When: querying since monthStart.
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     group.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: monthStart,
		})
		require.NoError(t, err)

		// Then: only current-period spend is aggregated.
		require.Len(t, got, 1)
		require.False(t, got[0].EffectiveGroupID.Valid)
		require.Equal(t, int64(25), got[0].GroupSpendMicros)
	})

	t.Run("NormalizesNonUTCPeriodStart", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Given: a group member with spend on the prior UTC day and on the first day of the current UTC month.
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: prevMonthLastDay, CostMicros: 999,
		})
		require.NoError(t, err)
		_, err = db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: user.ID, EffectiveGroupID: group.ID, Day: monthStart, CostMicros: 25,
		})
		require.NoError(t, err)

		// When: querying with a non-UTC period_start that normalizes to June 1 UTC.
		// 2024-05-31 23:00 in UTC-5 is 2024-06-01 04:00 UTC.
		localLate := time.Date(2024, 5, 31, 23, 0, 0, 0, time.FixedZone("UTC-5", -5*3600))
		got, err := db.GetGroupMembersAISpend(ctx, database.GetGroupMembersAISpendParams{
			GroupID:     group.ID,
			UserIds:     []uuid.UUID{user.ID},
			PeriodStart: localLate,
		})
		require.NoError(t, err)

		// Then: the prior UTC day's spend is excluded from the aggregate.
		require.Len(t, got, 1)
		require.False(t, got[0].EffectiveGroupID.Valid)
		require.Equal(t, int64(25), got[0].GroupSpendMicros,
			"sum must exclude prevMonthLastDay row after normalization")
	})
}

func TestGetHighestGroupAIBudgetByUser(t *testing.T) {
	t.Parallel()

	// Each subtest uses its own database, so the cases can share this ID.
	orgA := uuid.New()
	scopedToA := uuid.NullUUID{UUID: orgA, Valid: true}

	tests := []struct {
		name    string
		org     uuid.NullUUID
		setup   func(t *testing.T, ctx context.Context, db database.Store) (userID uuid.UUID, want database.GetHighestGroupAIBudgetByUserRow)
		wantErr error
	}{
		{
			// Among the user's budgeted groups, the highest limit wins.
			name: "HighestWins",
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, database.GetHighestGroupAIBudgetByUserRow) {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				lower := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				higher := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: lower.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: higher.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: lower.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: higher.ID, SpendLimitMicros: 2_000_000})
				require.NoError(t, err)
				return user.ID, database.GetHighestGroupAIBudgetByUserRow{GroupID: higher.ID, SpendLimitMicros: 2_000_000, OrganizationID: org.ID}
			},
		},
		{
			// The highest limit wins across the user's orgs, not just within one.
			name: "HighestWinsAcrossOrgs",
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, database.GetHighestGroupAIBudgetByUserRow) {
				user := dbgen.User(t, db, database.User{})
				orgA := dbgen.Organization(t, db, database.Organization{})
				orgB := dbgen.Organization(t, db, database.Organization{})
				lower := dbgen.Group(t, db, database.Group{OrganizationID: orgA.ID})
				higher := dbgen.Group(t, db, database.Group{OrganizationID: orgB.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgA.ID, UserID: user.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgB.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: lower.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: higher.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: lower.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: higher.ID, SpendLimitMicros: 2_000_000})
				require.NoError(t, err)
				return user.ID, database.GetHighestGroupAIBudgetByUserRow{GroupID: higher.ID, SpendLimitMicros: 2_000_000, OrganizationID: orgB.ID}
			},
		},
		{
			// A budgeted group in a soft-deleted org is excluded even when its
			// limit is higher.
			name: "ExcludesDeletedOrg",
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, database.GetHighestGroupAIBudgetByUserRow) {
				user := dbgen.User(t, db, database.User{})
				liveOrg := dbgen.Organization(t, db, database.Organization{Name: "live-org"})
				deletedOrg := dbgen.Organization(t, db, database.Organization{Name: "deleted-org"})
				liveGroup := dbgen.Group(t, db, database.Group{OrganizationID: liveOrg.ID})
				deletedGroup := dbgen.Group(t, db, database.Group{OrganizationID: deletedOrg.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: liveOrg.ID, UserID: user.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: deletedOrg.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: liveGroup.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: deletedGroup.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: liveGroup.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: deletedGroup.ID, SpendLimitMicros: 5_000_000})
				require.NoError(t, err)
				err = db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
					ID:        deletedOrg.ID,
					UpdatedAt: dbtime.Now(),
				})
				require.NoError(t, err)
				return user.ID, database.GetHighestGroupAIBudgetByUserRow{GroupID: liveGroup.ID, SpendLimitMicros: 1_000_000, OrganizationID: liveOrg.ID}
			},
		},
		{
			// Equal limits across orgs break by the earliest organization
			// membership.
			name: "TieByEarliestOrgMembership",
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, database.GetHighestGroupAIBudgetByUserRow) {
				user := dbgen.User(t, db, database.User{})
				earlyOrg := dbgen.Organization(t, db, database.Organization{})
				lateOrg := dbgen.Organization(t, db, database.Organization{})
				earlyGroup := dbgen.Group(t, db, database.Group{OrganizationID: earlyOrg.ID})
				lateGroup := dbgen.Group(t, db, database.Group{OrganizationID: lateOrg.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: earlyOrg.ID, UserID: user.ID, CreatedAt: dbtime.Now().Add(-time.Hour)})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: lateOrg.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: earlyGroup.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: lateGroup.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: earlyGroup.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: lateGroup.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				return user.ID, database.GetHighestGroupAIBudgetByUserRow{GroupID: earlyGroup.ID, SpendLimitMicros: 1_000_000, OrganizationID: earlyOrg.ID}
			},
		},
		{
			// A user with no budgeted group has no highest budget.
			name:    "NoBudgetedGroup",
			wantErr: sql.ErrNoRows,
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, database.GetHighestGroupAIBudgetByUserRow) {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				return user.ID, database.GetHighestGroupAIBudgetByUserRow{}
			},
		},
		{
			// With an organization, only groups in that org count, even when
			// another org has a higher limit.
			name: "ScopedToOrg",
			org:  scopedToA,
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, database.GetHighestGroupAIBudgetByUserRow) {
				user := dbgen.User(t, db, database.User{})
				dbgen.Organization(t, db, database.Organization{ID: orgA})
				orgB := dbgen.Organization(t, db, database.Organization{})
				groupA := dbgen.Group(t, db, database.Group{OrganizationID: orgA})
				groupB := dbgen.Group(t, db, database.Group{OrganizationID: orgB.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgA, UserID: user.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgB.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: groupA.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: groupB.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: groupA.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: groupB.ID, SpendLimitMicros: 5_000_000})
				require.NoError(t, err)
				return user.ID, database.GetHighestGroupAIBudgetByUserRow{GroupID: groupA.ID, SpendLimitMicros: 1_000_000, OrganizationID: orgA}
			},
		},
		{
			// With an organization the user is not a member of, there is no
			// budget, even with budgets elsewhere.
			name:    "ScopedNotMember",
			org:     scopedToA,
			wantErr: sql.ErrNoRows,
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, database.GetHighestGroupAIBudgetByUserRow) {
				user := dbgen.User(t, db, database.User{})
				dbgen.Organization(t, db, database.Organization{ID: orgA})
				orgB := dbgen.Organization(t, db, database.Organization{})
				groupB := dbgen.Group(t, db, database.Group{OrganizationID: orgB.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgB.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: groupB.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: groupB.ID, SpendLimitMicros: 5_000_000})
				require.NoError(t, err)
				return user.ID, database.GetHighestGroupAIBudgetByUserRow{}
			},
		},
		{
			name:    "ScopedDeletedOrg",
			org:     scopedToA,
			wantErr: sql.ErrNoRows,
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, database.GetHighestGroupAIBudgetByUserRow) {
				user := dbgen.User(t, db, database.User{})
				dbgen.Organization(t, db, database.Organization{ID: orgA})
				groupA := dbgen.Group(t, db, database.Group{OrganizationID: orgA})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgA, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: groupA.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: groupA.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				err = db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
					ID:        orgA,
					UpdatedAt: dbtime.Now(),
				})
				require.NoError(t, err)
				return user.ID, database.GetHighestGroupAIBudgetByUserRow{}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)

			userID, want := tt.setup(t, ctx, db)
			got, err := db.GetHighestGroupAIBudgetByUser(ctx, database.GetHighestGroupAIBudgetByUserParams{
				UserID:         userID,
				OrganizationID: tt.org,
			})
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

func TestGetOverBudgetUsersPerGroup(t *testing.T) {
	t.Parallel()

	periodStart := dbtime.Now().UTC().Truncate(24 * time.Hour)

	// seedSpendOnDay attributes micros of spend to (user, effectiveGroup) on a
	// specific day.
	seedSpendOnDay := func(t *testing.T, ctx context.Context, db database.Store, userID, effectiveGroupID uuid.UUID, day time.Time, micros int64) {
		t.Helper()
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID:           userID,
			EffectiveGroupID: effectiveGroupID,
			Day:              day,
			CostMicros:       micros,
		})
		require.NoError(t, err)
	}

	// seedSpend attributes micros of spend to (user, effectiveGroup) within the
	// current period.
	seedSpend := func(t *testing.T, ctx context.Context, db database.Store, userID, effectiveGroupID uuid.UUID, micros int64) {
		t.Helper()
		seedSpendOnDay(t, ctx, db, userID, effectiveGroupID, periodStart, micros)
	}

	tests := []struct {
		name  string
		setup func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow
	}{
		{
			// A user whose spend exceeds their group budget is counted.
			name: "OverBudgetCounted",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: group.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				seedSpend(t, ctx, db, user.ID, group.ID, 1_500_000)
				return []database.GetOverBudgetUsersPerGroupRow{{GroupID: group.ID, OverBudgetUsers: 1}}
			},
		},
		{
			// A user under their group budget is not counted.
			name: "UnderBudgetNotCounted",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: group.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				seedSpend(t, ctx, db, user.ID, group.ID, 500_000)
				return nil
			},
		},
		{
			// Spend exactly at the limit counts, since the check is inclusive.
			name: "AtLimitCounted",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: group.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				seedSpend(t, ctx, db, user.ID, group.ID, 1_000_000)
				return []database.GetOverBudgetUsersPerGroupRow{{GroupID: group.ID, OverBudgetUsers: 1}}
			},
		},
		{
			// A zero limit blocks a user with no spend, since zero spend is at the
			// limit.
			name: "ZeroLimitCounted",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: group.ID, SpendLimitMicros: 0})
				require.NoError(t, err)
				return []database.GetOverBudgetUsersPerGroupRow{{GroupID: group.ID, OverBudgetUsers: 1}}
			},
		},
		{
			// A system user in a budgeted group is not counted.
			name: "SystemUserNotCounted",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				org := dbgen.Organization(t, db, database.Organization{})
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{
					OrganizationID: org.ID,
					UserID:         database.PrebuildsSystemUserID,
				})
				dbgen.GroupMember(t, db, database.GroupMemberTable{
					GroupID: group.ID,
					UserID:  database.PrebuildsSystemUserID,
				})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{
					GroupID:          group.ID,
					SpendLimitMicros: 0,
				})
				require.NoError(t, err)
				return nil
			},
		},
		{
			// A per-user override overrides the group budget, both for the limit
			// and the group the spend is attributed to.
			name: "OverrideWins",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				overrideGroup := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: overrideGroup.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: group.ID, SpendLimitMicros: 5_000_000})
				require.NoError(t, err)
				_, err = db.UpsertUserAIBudgetOverride(ctx, database.UpsertUserAIBudgetOverrideParams{UserID: user.ID, GroupID: overrideGroup.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				// Over the override limit but under the group limit.
				seedSpend(t, ctx, db, user.ID, overrideGroup.ID, 1_500_000)
				return []database.GetOverBudgetUsersPerGroupRow{{GroupID: overrideGroup.ID, OverBudgetUsers: 1}}
			},
		},
		{
			// A user in multiple budgeted groups is attributed to their
			// highest-limit group.
			name: "HighestGroupWins",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				lower := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				higher := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: lower.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: higher.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: lower.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				_, err = db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: higher.ID, SpendLimitMicros: 2_000_000})
				require.NoError(t, err)
				seedSpend(t, ctx, db, user.ID, higher.ID, 2_000_000)
				return []database.GetOverBudgetUsersPerGroupRow{{GroupID: higher.ID, OverBudgetUsers: 1}}
			},
		},
		{
			// A user with only the unlimited Everyone fallback is never counted.
			name: "EveryoneFallbackNotCounted",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				// Spend attributed to the Everyone group (id == organization_id).
				seedSpend(t, ctx, db, user.ID, org.ID, 9_000_000)
				return nil
			},
		},
		{
			// Multiple over-budget users in the same group are summed.
			name: "AggregatesUsersPerGroup",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				org := dbgen.Organization(t, db, database.Organization{})
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: group.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				for range 2 {
					user := dbgen.User(t, db, database.User{})
					dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
					dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
					seedSpend(t, ctx, db, user.ID, group.ID, 2_000_000)
				}
				return []database.GetOverBudgetUsersPerGroupRow{{GroupID: group.ID, OverBudgetUsers: 2}}
			},
		},
		{
			// Spend on days before the period start is excluded, so a user whose
			// only over-limit spend predates the period is not counted.
			name: "SpendBeforePeriodNotCounted",
			setup: func(t *testing.T, ctx context.Context, db database.Store) []database.GetOverBudgetUsersPerGroupRow {
				user := dbgen.User(t, db, database.User{})
				org := dbgen.Organization(t, db, database.Organization{})
				group := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
				_, err := db.UpsertGroupAIBudget(ctx, database.UpsertGroupAIBudgetParams{GroupID: group.ID, SpendLimitMicros: 1_000_000})
				require.NoError(t, err)
				seedSpendOnDay(t, ctx, db, user.ID, group.ID, periodStart.AddDate(0, 0, -1), 1_500_000)
				return nil
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)

			want := tt.setup(t, ctx, db)
			got, err := db.GetOverBudgetUsersPerGroup(ctx, periodStart)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

func TestGetUserEveryoneFallbackGroup(t *testing.T) {
	t.Parallel()

	// Each subtest uses its own database, so the cases can share this ID.
	orgA := uuid.New()
	scopedToA := uuid.NullUUID{UUID: orgA, Valid: true}

	tests := []struct {
		name    string
		org     uuid.NullUUID
		setup   func(t *testing.T, ctx context.Context, db database.Store) (userID uuid.UUID, wantGroupID uuid.UUID)
		wantErr error
	}{
		{
			// A single-org member falls back to that org's Everyone group.
			name: "SingleOrg",
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, uuid.UUID) {
				org := dbgen.Organization(t, db, database.Organization{})
				user := dbgen.User(t, db, database.User{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: org.ID, UserID: user.ID})
				return user.ID, org.ID
			},
		},
		{
			// The default org is preferred even over an org joined earlier.
			name: "PrefersDefaultOrg",
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, uuid.UUID) {
				defaultOrg, err := db.GetDefaultOrganization(ctx)
				require.NoError(t, err)
				otherOrg := dbgen.Organization(t, db, database.Organization{})
				user := dbgen.User(t, db, database.User{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: otherOrg.ID, UserID: user.ID, CreatedAt: dbtime.Now().Add(-time.Hour)})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: defaultOrg.ID, UserID: user.ID})
				return user.ID, defaultOrg.ID
			},
		},
		{
			// Among non-default orgs, ties break by the earliest organization
			// membership.
			name: "TieByEarliestOrgMembership",
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, uuid.UUID) {
				user := dbgen.User(t, db, database.User{})
				earlyOrg := dbgen.Organization(t, db, database.Organization{})
				lateOrg := dbgen.Organization(t, db, database.Organization{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: earlyOrg.ID, UserID: user.ID, CreatedAt: dbtime.Now().Add(-time.Hour)})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: lateOrg.ID, UserID: user.ID})
				return user.ID, earlyOrg.ID
			},
		},
		{
			// A soft-deleted org is excluded even when it was joined earlier.
			name: "ExcludesDeletedOrg",
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, uuid.UUID) {
				user := dbgen.User(t, db, database.User{})
				liveOrg := dbgen.Organization(t, db, database.Organization{Name: "live-org"})
				deletedOrg := dbgen.Organization(t, db, database.Organization{Name: "deleted-org"})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: liveOrg.ID, UserID: user.ID})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: deletedOrg.ID, UserID: user.ID, CreatedAt: dbtime.Now().Add(-time.Hour)})
				err := db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
					ID:        deletedOrg.ID,
					UpdatedAt: dbtime.Now(),
				})
				require.NoError(t, err)
				return user.ID, liveOrg.ID
			},
		},
		{
			// A user with no org membership has no fallback group.
			name:    "NoOrgMembership",
			wantErr: sql.ErrNoRows,
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, uuid.UUID) {
				user := dbgen.User(t, db, database.User{})
				return user.ID, uuid.Nil
			},
		},
		{
			// With an organization, its Everyone group wins over the default
			// org.
			name: "ScopedNonDefaultOrg",
			org:  scopedToA,
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, uuid.UUID) {
				defaultOrg, err := db.GetDefaultOrganization(ctx)
				require.NoError(t, err)
				dbgen.Organization(t, db, database.Organization{ID: orgA})
				user := dbgen.User(t, db, database.User{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: defaultOrg.ID, UserID: user.ID, CreatedAt: dbtime.Now().Add(-time.Hour)})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgA, UserID: user.ID})
				return user.ID, orgA
			},
		},
		{
			// With an organization the user is not a member of, there is no
			// fallback group.
			name:    "ScopedNotMember",
			org:     scopedToA,
			wantErr: sql.ErrNoRows,
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, uuid.UUID) {
				dbgen.Organization(t, db, database.Organization{ID: orgA})
				orgB := dbgen.Organization(t, db, database.Organization{})
				user := dbgen.User(t, db, database.User{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgB.ID, UserID: user.ID})
				return user.ID, uuid.Nil
			},
		},
		{
			name:    "ScopedDeletedOrg",
			org:     scopedToA,
			wantErr: sql.ErrNoRows,
			setup: func(t *testing.T, ctx context.Context, db database.Store) (uuid.UUID, uuid.UUID) {
				dbgen.Organization(t, db, database.Organization{ID: orgA})
				user := dbgen.User(t, db, database.User{})
				dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgA, UserID: user.ID})
				err := db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
					ID:        orgA,
					UpdatedAt: dbtime.Now(),
				})
				require.NoError(t, err)
				return user.ID, uuid.Nil
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)

			userID, wantGroupID := tt.setup(t, ctx, db)
			got, err := db.GetUserEveryoneFallbackGroup(ctx, database.GetUserEveryoneFallbackGroupParams{
				UserID:         userID,
				OrganizationID: tt.org,
			})
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, wantGroupID, got)
		})
	}
}

func TestGetUserAIBudgetOverrideWithOrganization(t *testing.T) {
	t.Parallel()

	// setupOverride creates an org with a group, makes the user a member of
	// both, sets the user's override on the group, and soft-deletes the org
	// when deleted is true. Returns the override row the query should return.
	setupOverride := func(t *testing.T, ctx context.Context, db database.Store, orgID uuid.UUID, deleted bool) database.GetUserAIBudgetOverrideWithOrganizationRow {
		t.Helper()
		user := dbgen.User(t, db, database.User{})
		dbgen.Organization(t, db, database.Organization{ID: orgID})
		group := dbgen.Group(t, db, database.Group{OrganizationID: orgID})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{OrganizationID: orgID, UserID: user.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{GroupID: group.ID, UserID: user.ID})
		_, err := db.UpsertUserAIBudgetOverride(ctx, database.UpsertUserAIBudgetOverrideParams{
			UserID:           user.ID,
			GroupID:          group.ID,
			SpendLimitMicros: 1_000_000,
		})
		require.NoError(t, err)
		if deleted {
			err = db.UpdateOrganizationDeletedByID(ctx, database.UpdateOrganizationDeletedByIDParams{
				ID:        orgID,
				UpdatedAt: dbtime.Now(),
			})
			require.NoError(t, err)
		}
		return database.GetUserAIBudgetOverrideWithOrganizationRow{
			UserID:           user.ID,
			GroupID:          group.ID,
			SpendLimitMicros: 1_000_000,
			OrganizationID:   orgID,
		}
	}

	// Each subtest uses its own database, so the cases can share these IDs.
	// The override is always in overrideOrg.
	overrideOrg := uuid.New()
	otherOrg := uuid.New()

	tests := []struct {
		name    string
		org     uuid.NullUUID
		deleted bool
		wantErr error
	}{
		{
			// With no organization, the override is returned with its group's
			// org.
			name: "NullOrg",
		},
		{
			// With no organization, an override in a soft-deleted org is not
			// returned, matching the group budget and Everyone fallback queries.
			name:    "NullOrgDeletedOrg",
			deleted: true,
			wantErr: sql.ErrNoRows,
		},
		{
			name: "SameOrg",
			org:  uuid.NullUUID{UUID: overrideOrg, Valid: true},
		},
		{
			name:    "OtherOrg",
			org:     uuid.NullUUID{UUID: otherOrg, Valid: true},
			wantErr: sql.ErrNoRows,
		},
		{
			name:    "DeletedOrg",
			org:     uuid.NullUUID{UUID: overrideOrg, Valid: true},
			deleted: true,
			wantErr: sql.ErrNoRows,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitShort)

			want := setupOverride(t, ctx, db, overrideOrg, tt.deleted)
			dbgen.Organization(t, db, database.Organization{ID: otherOrg})
			got, err := db.GetUserAIBudgetOverrideWithOrganization(ctx, database.GetUserAIBudgetOverrideWithOrganizationParams{
				UserID:         want.UserID,
				OrganizationID: tt.org,
			})
			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

func TestChatPinOrderQueries(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	setup := func(t *testing.T) (context.Context, database.Store, uuid.UUID, uuid.UUID, uuid.UUID) {
		t.Helper()

		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		owner := dbgen.User(t, db, database.User{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: owner.ID, OrganizationID: org.ID})

		// Use background context for fixture setup so the
		// timed test context doesn't tick during DB init.
		bg := context.Background()
		dbgen.ChatProvider(t, db, database.ChatProvider{
			Provider:             "openai",
			DisplayName:          "OpenAI",
			APIKey:               "test-key",
			Enabled:              true,
			CentralApiKeyEnabled: true,
		})

		modelCfg, err := insertChatModelConfigForTest(bg, t, db, "openai", database.InsertChatModelConfigParams{
			Model:                "test-model",
			DisplayName:          "Test Model",
			CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
			UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
			Enabled:              true,
			IsDefault:            true,
			ContextLimit:         128000,
			CompressionThreshold: 80,
			Options:              json.RawMessage(`{}`),
		})
		require.NoError(t, err)

		ctx := testutil.Context(t, testutil.WaitMedium)
		return ctx, db, owner.ID, modelCfg.ID, org.ID
	}

	createChat := func(t *testing.T, ctx context.Context, db database.Store, ownerID, modelCfgID, orgID uuid.UUID, title string) database.Chat {
		t.Helper()

		chat, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    orgID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           ownerID,
			LastModelConfigID: modelCfgID,
			Title:             title,
		})
		require.NoError(t, err)
		return chat
	}

	requirePinOrders := func(t *testing.T, ctx context.Context, db database.Store, want map[uuid.UUID]int32) {
		t.Helper()

		for chatID, wantPinOrder := range want {
			chat, err := db.GetChatByID(ctx, chatID)
			require.NoError(t, err)
			require.EqualValues(t, wantPinOrder, chat.PinOrder)
		}
	}

	t.Run("PinChatByIDAppendsWithinOwner", func(t *testing.T) {
		t.Parallel()

		ctx, db, ownerID, modelCfgID, orgID := setup(t)
		first := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "first")
		second := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "second")
		third := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "third")

		otherOwner := dbgen.User(t, db, database.User{})
		other := createChat(t, ctx, db, otherOwner.ID, modelCfgID, orgID, "other-owner")

		require.NoError(t, db.PinChatByID(ctx, other.ID))
		require.NoError(t, db.PinChatByID(ctx, first.ID))
		require.NoError(t, db.PinChatByID(ctx, second.ID))
		require.NoError(t, db.PinChatByID(ctx, third.ID))

		requirePinOrders(t, ctx, db, map[uuid.UUID]int32{
			first.ID:  1,
			second.ID: 2,
			third.ID:  3,
			other.ID:  1,
		})
	})

	t.Run("UpdateChatPinOrderShiftsNeighborsAndClamps", func(t *testing.T) {
		t.Parallel()

		ctx, db, ownerID, modelCfgID, orgID := setup(t)
		first := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "first")
		second := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "second")
		third := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "third")

		for _, chat := range []database.Chat{first, second, third} {
			require.NoError(t, db.PinChatByID(ctx, chat.ID))
		}

		require.NoError(t, db.UpdateChatPinOrder(ctx, database.UpdateChatPinOrderParams{
			ID:       third.ID,
			PinOrder: 1,
		}))
		requirePinOrders(t, ctx, db, map[uuid.UUID]int32{
			first.ID:  2,
			second.ID: 3,
			third.ID:  1,
		})

		require.NoError(t, db.UpdateChatPinOrder(ctx, database.UpdateChatPinOrderParams{
			ID:       third.ID,
			PinOrder: 99,
		}))
		requirePinOrders(t, ctx, db, map[uuid.UUID]int32{
			first.ID:  1,
			second.ID: 2,
			third.ID:  3,
		})
	})

	t.Run("UnpinChatByIDCompactsPinnedChats", func(t *testing.T) {
		t.Parallel()

		ctx, db, ownerID, modelCfgID, orgID := setup(t)
		first := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "first")
		second := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "second")
		third := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "third")

		for _, chat := range []database.Chat{first, second, third} {
			require.NoError(t, db.PinChatByID(ctx, chat.ID))
		}

		require.NoError(t, db.UnpinChatByID(ctx, second.ID))
		requirePinOrders(t, ctx, db, map[uuid.UUID]int32{
			first.ID:  1,
			second.ID: 0,
			third.ID:  2,
		})
	})

	t.Run("ArchiveClearsPinAndExcludesFromRanking", func(t *testing.T) {
		t.Parallel()

		ctx, db, ownerID, modelCfgID, orgID := setup(t)
		first := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "first")
		second := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "second")
		third := createChat(t, ctx, db, ownerID, modelCfgID, orgID, "third")

		for _, chat := range []database.Chat{first, second, third} {
			require.NoError(t, db.PinChatByID(ctx, chat.ID))
		}

		// Archive the middle pin.
		_, err := db.ArchiveChatByID(ctx, second.ID)
		require.NoError(t, err)

		// Archived chat should have pin_order cleared. Remaining
		// pins keep their original positions; the next mutation
		// compacts via ROW_NUMBER().
		requirePinOrders(t, ctx, db, map[uuid.UUID]int32{
			first.ID:  1,
			second.ID: 0,
			third.ID:  3,
		})

		// Reorder among remaining active pins — archived chat
		// should not interfere with position calculation.
		require.NoError(t, db.UpdateChatPinOrder(ctx, database.UpdateChatPinOrderParams{
			ID:       third.ID,
			PinOrder: 1,
		}))
		// After reorder, ROW_NUMBER() compacts the sequence.
		requirePinOrders(t, ctx, db, map[uuid.UUID]int32{
			first.ID:  2,
			second.ID: 0,
			third.ID:  1,
		})
	})
}

func TestChatPinOrderConstraints(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: owner.ID, OrganizationID: org.ID})

	bg := context.Background()
	dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:             "openai",
		DisplayName:          "OpenAI",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(bg, t, db, "openai", database.InsertChatModelConfigParams{
		Model:                "test-model",
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	t.Run("ChildChatCannotBePinned", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		parent, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "parent",
		})
		require.NoError(t, err)

		child, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "child",
			ParentChatID:      uuid.NullUUID{UUID: parent.ID, Valid: true},
			RootChatID:        uuid.NullUUID{UUID: parent.ID, Valid: true},
		})
		require.NoError(t, err)

		err = db.PinChatByID(ctx, child.ID)
		require.Error(t, err)
		require.True(t, database.IsCheckViolation(err, database.CheckChatsPinOrderParentCheck))
	})

	t.Run("ArchivedChatCannotBePinned", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		chat, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "will be archived",
		})
		require.NoError(t, err)

		_, err = db.ArchiveChatByID(ctx, chat.ID)
		require.NoError(t, err)

		err = db.PinChatByID(ctx, chat.ID)
		require.Error(t, err)
		require.True(t, database.IsCheckViolation(err, database.CheckChatsPinOrderArchivedCheck))
	})
}

func TestChatLabels(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	ctx := testutil.Context(t, testutil.WaitMedium)
	owner := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: owner.ID, OrganizationID: org.ID})

	dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:             "openai",
		DisplayName:          "OpenAI",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, db, "openai", database.InsertChatModelConfigParams{
		Model:                "test-model",
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	t.Run("CreateWithLabels", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		labels := database.StringMap{"github.repo": "coder/coder", "env": "prod"}
		labelsJSON, err := json.Marshal(labels)
		require.NoError(t, err)

		chat, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "labeled-chat",
			Labels: pqtype.NullRawMessage{
				RawMessage: labelsJSON,
				Valid:      true,
			},
		})
		require.NoError(t, err)
		require.Equal(t, database.StringMap{"github.repo": "coder/coder", "env": "prod"}, chat.Labels)
		require.Equal(t, owner.Username, chat.OwnerUsername)
		require.Equal(t, owner.Name, chat.OwnerName)

		// Read back and verify.
		fetched, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, chat.Labels, fetched.Labels)
		require.Equal(t, owner.Username, fetched.OwnerUsername)
		require.Equal(t, owner.Name, fetched.OwnerName)
	})

	t.Run("CreateWithoutLabels", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		chat, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "no-labels-chat",
		})
		require.NoError(t, err)
		// Default should be an empty map, not nil.
		require.NotNil(t, chat.Labels)
		require.Empty(t, chat.Labels)
	})

	t.Run("ListReturnsOwnerFields", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		chat, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "owner-fields-chat-" + uuid.NewString(),
		})
		require.NoError(t, err)

		rows, err := db.GetChats(ctx, database.GetChatsParams{
			OwnedOnly: true,
			ViewerID:  owner.ID,
		})
		require.NoError(t, err)

		chatIndex := slices.IndexFunc(rows, func(row database.GetChatsRow) bool {
			return row.Chat.ID == chat.ID
		})
		require.NotEqual(t, -1, chatIndex, "chat not found in GetChats result")
		require.Equal(t, owner.Username, rows[chatIndex].Chat.OwnerUsername)
		require.Equal(t, owner.Name, rows[chatIndex].Chat.OwnerName)
	})

	t.Run("ChildrenReturnOwnerFields", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		parent, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "owner-fields-parent-" + uuid.NewString(),
		})
		require.NoError(t, err)
		child, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "owner-fields-child-" + uuid.NewString(),
			ParentChatID:      uuid.NullUUID{UUID: parent.ID, Valid: true},
			RootChatID:        uuid.NullUUID{UUID: parent.ID, Valid: true},
		})
		require.NoError(t, err)

		rows, err := db.GetChildChatsByParentIDs(ctx, database.GetChildChatsByParentIDsParams{
			ParentIds: []uuid.UUID{parent.ID},
		})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, child.ID, rows[0].Chat.ID)
		require.Equal(t, owner.Username, rows[0].Chat.OwnerUsername)
		require.Equal(t, owner.Name, rows[0].Chat.OwnerName)
	})

	t.Run("UpdateLabels", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		chat, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "update-labels-chat",
		})
		require.NoError(t, err)
		require.Empty(t, chat.Labels)

		// Set labels.
		newLabels, err := json.Marshal(database.StringMap{"team": "backend"})
		require.NoError(t, err)
		updated, err := db.UpdateChatLabelsByID(ctx, database.UpdateChatLabelsByIDParams{
			ID:     chat.ID,
			Labels: newLabels,
		})
		require.NoError(t, err)
		require.Equal(t, database.StringMap{"team": "backend"}, updated.Labels)

		// Title should be unchanged.
		require.Equal(t, "update-labels-chat", updated.Title)

		// Clear labels by setting empty object.
		emptyLabels, err := json.Marshal(database.StringMap{})
		require.NoError(t, err)
		cleared, err := db.UpdateChatLabelsByID(ctx, database.UpdateChatLabelsByIDParams{
			ID:     chat.ID,
			Labels: emptyLabels,
		})
		require.NoError(t, err)
		require.Empty(t, cleared.Labels)
	})

	t.Run("UpdateTitleDoesNotAffectLabels", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		labels := database.StringMap{"pr": "1234"}
		labelsJSON, err := json.Marshal(labels)
		require.NoError(t, err)

		chat, err := db.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           owner.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             "original-title",
			Labels: pqtype.NullRawMessage{
				RawMessage: labelsJSON,
				Valid:      true,
			},
		})
		require.NoError(t, err)

		// Update title only; labels must survive.
		updated, err := db.UpdateChatTitleByID(ctx, database.UpdateChatTitleByIDParams{
			ID:          chat.ID,
			Title:       "new-title",
			TitleSource: database.ChatTitleSourceUser,
		})
		require.NoError(t, err)
		require.Equal(t, "new-title", updated.Title)
		require.Equal(t, database.StringMap{"pr": "1234"}, updated.Labels)
		require.Equal(t, owner.Username, updated.OwnerUsername)
		require.Equal(t, owner.Name, updated.OwnerName)
	})

	t.Run("FilterByLabels", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)

		// Create three chats with different labels.
		for _, tc := range []struct {
			title  string
			labels database.StringMap
		}{
			{"filter-a", database.StringMap{"env": "prod", "team": "backend"}},
			{"filter-b", database.StringMap{"env": "prod", "team": "frontend"}},
			{"filter-c", database.StringMap{"env": "staging"}},
		} {
			labelsJSON, err := json.Marshal(tc.labels)
			require.NoError(t, err)
			_, err = db.InsertChat(ctx, database.InsertChatParams{
				OrganizationID:    org.ID,
				Status:            database.ChatStatusWaiting,
				ClientType:        database.ChatClientTypeUi,
				OwnerID:           owner.ID,
				LastModelConfigID: modelCfg.ID, Title: tc.title,
				Labels: pqtype.NullRawMessage{
					RawMessage: labelsJSON,
					Valid:      true,
				},
			})
			require.NoError(t, err)
		}

		// Filter by env=prod — should match filter-a and filter-b.
		filterJSON, err := json.Marshal(database.StringMap{"env": "prod"})
		require.NoError(t, err)
		results, err := db.GetChats(ctx, database.GetChatsParams{
			OwnedOnly: true,
			ViewerID:  owner.ID,
			LabelFilter: pqtype.NullRawMessage{
				RawMessage: filterJSON,
				Valid:      true,
			},
		})
		require.NoError(t, err)

		titles := make([]string, 0, len(results))
		for _, c := range results {
			titles = append(titles, c.Chat.Title)
		}
		require.Contains(t, titles, "filter-a")
		require.Contains(t, titles, "filter-b")
		require.NotContains(t, titles, "filter-c")

		// Filter by env=prod AND team=backend — should match only filter-a.
		filterJSON, err = json.Marshal(database.StringMap{"env": "prod", "team": "backend"})
		require.NoError(t, err)
		results, err = db.GetChats(ctx, database.GetChatsParams{
			OwnedOnly: true,
			ViewerID:  owner.ID,
			LabelFilter: pqtype.NullRawMessage{
				RawMessage: filterJSON,
				Valid:      true,
			},
		})
		require.NoError(t, err)
		require.Len(t, results, 1)
		require.Equal(t, "filter-a", results[0].Chat.Title)
		// No filter should return all chats for this owner.
		allChats, err := db.GetChats(ctx, database.GetChatsParams{
			OwnedOnly: true,
			ViewerID:  owner.ID,
		})
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(allChats), 3)
	})
}

func TestUpdateChatLastTurnSummary(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	ctx := testutil.Context(t, testutil.WaitMedium)
	owner := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: owner.ID, OrganizationID: org.ID})

	dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:             "openai",
		DisplayName:          "OpenAI",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, db, "openai", database.InsertChatModelConfigParams{
		Model:                "test-model",
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := db.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "summary-chat",
	})
	require.NoError(t, err)

	affected, err := db.UpdateChatLastTurnSummary(ctx, database.UpdateChatLastTurnSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		LastTurnSummary:        sql.NullString{String: "resolved the issue", Valid: true},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, affected)

	fetched, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, sql.NullString{String: "resolved the issue", Valid: true}, fetched.LastTurnSummary)
	require.Equal(t, chat.UpdatedAt, fetched.UpdatedAt)

	affected, err = db.UpdateChatLastTurnSummary(ctx, database.UpdateChatLastTurnSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		LastTurnSummary:        sql.NullString{String: " \n\t ", Valid: true},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, affected)

	fetched, err = db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.False(t, fetched.LastTurnSummary.Valid)
	require.Equal(t, chat.UpdatedAt, fetched.UpdatedAt)

	affected, err = db.UpdateChatLastTurnSummary(ctx, database.UpdateChatLastTurnSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		LastTurnSummary:        sql.NullString{String: "fresh summary", Valid: true},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, affected)

	// Advance updated_at with a labels write so the next assertion can
	// prove the summary update preserves the stored value.
	advanced, err := db.UpdateChatLabelsByID(ctx, database.UpdateChatLabelsByIDParams{
		ID:     chat.ID,
		Labels: json.RawMessage(`{"advanced":"true"}`),
	})
	require.NoError(t, err)

	affected, err = db.UpdateChatLastTurnSummary(ctx, database.UpdateChatLastTurnSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		LastTurnSummary:        sql.NullString{String: "still fresh summary", Valid: true},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, affected)

	fetched, err = db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, sql.NullString{String: "still fresh summary", Valid: true}, fetched.LastTurnSummary)
	require.Equal(t, advanced.UpdatedAt, fetched.UpdatedAt)

	_, err = db.LockChatAndBumpSnapshotVersion(ctx, chat.ID)
	require.NoError(t, err)
	_, err = db.InsertChatMessages(ctx, database.InsertChatMessagesParams{
		ChatID:              chat.ID,
		CreatedBy:           []uuid.UUID{owner.ID},
		ModelConfigID:       []uuid.UUID{modelCfg.ID},
		Role:                []database.ChatMessageRole{database.ChatMessageRoleUser},
		Content:             []string{`[{"type":"text","text":"new request"}]`},
		ContentVersion:      []int16{chatprompt.CurrentContentVersion},
		Visibility:          []database.ChatMessageVisibility{database.ChatMessageVisibilityBoth},
		InputTokens:         []int64{0},
		OutputTokens:        []int64{0},
		TotalTokens:         []int64{0},
		ReasoningTokens:     []int64{0},
		CacheCreationTokens: []int64{0},
		CacheReadTokens:     []int64{0},
		ContextLimit:        []int64{0},
		Compressed:          []bool{false},
		RuntimeMs:           []int64{0},
	})
	require.NoError(t, err)

	affected, err = db.UpdateChatLastTurnSummary(ctx, database.UpdateChatLastTurnSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		LastTurnSummary:        sql.NullString{String: "stale summary", Valid: true},
	})
	require.NoError(t, err)
	require.Zero(t, affected)

	fetched, err = db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, sql.NullString{String: "still fresh summary", Valid: true}, fetched.LastTurnSummary)
	require.NotEqual(t, chat.HistoryVersion, fetched.HistoryVersion)
}

func TestUpdateChatSummary(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	owner := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: owner.ID, OrganizationID: org.ID})

	dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:             "openai",
		DisplayName:          "OpenAI",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	ctx := testutil.Context(t, testutil.WaitMedium)
	modelCfg, err := insertChatModelConfigForTest(ctx, t, db, "openai", database.InsertChatModelConfigParams{
		Model:                "test-model",
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := db.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "summary-chat",
	})
	require.NoError(t, err)
	require.False(t, chat.Summary.Valid)
	require.False(t, chat.SummaryGeneratedAt.Valid)

	affected, err := db.UpdateChatSummary(ctx, database.UpdateChatSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		Summary:                sql.NullString{String: "Implemented the whole-chat summary feature.", Valid: true},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, affected)

	fetched, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, sql.NullString{String: "Implemented the whole-chat summary feature.", Valid: true}, fetched.Summary)
	require.True(t, fetched.SummaryGeneratedAt.Valid)
	require.Equal(t, chat.UpdatedAt, fetched.UpdatedAt)

	affected, err = db.UpdateChatSummary(ctx, database.UpdateChatSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		Summary:                sql.NullString{},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, affected)

	fetched, err = db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.False(t, fetched.Summary.Valid)
	require.Equal(t, chat.UpdatedAt, fetched.UpdatedAt)

	// Background summaries generated from stale history must lose to newer turns.
	affected, err = db.UpdateChatSummary(ctx, database.UpdateChatSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		Summary:                sql.NullString{String: "Fresh whole-chat summary.", Valid: true},
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, affected)

	_, err = db.LockChatAndBumpSnapshotVersion(ctx, chat.ID)
	require.NoError(t, err)
	_, err = db.InsertChatMessages(ctx, database.InsertChatMessagesParams{
		ChatID:              chat.ID,
		CreatedBy:           []uuid.UUID{owner.ID},
		ModelConfigID:       []uuid.UUID{modelCfg.ID},
		Role:                []database.ChatMessageRole{database.ChatMessageRoleUser},
		Content:             []string{`[{"type":"text","text":"new request"}]`},
		ContentVersion:      []int16{chatprompt.CurrentContentVersion},
		Visibility:          []database.ChatMessageVisibility{database.ChatMessageVisibilityBoth},
		InputTokens:         []int64{0},
		OutputTokens:        []int64{0},
		TotalTokens:         []int64{0},
		ReasoningTokens:     []int64{0},
		CacheCreationTokens: []int64{0},
		CacheReadTokens:     []int64{0},
		ContextLimit:        []int64{0},
		Compressed:          []bool{false},
		RuntimeMs:           []int64{0},
	})
	require.NoError(t, err)

	affected, err = db.UpdateChatSummary(ctx, database.UpdateChatSummaryParams{
		ID:                     chat.ID,
		ExpectedHistoryVersion: chat.HistoryVersion,
		Summary:                sql.NullString{String: "Stale whole-chat summary.", Valid: true},
	})
	require.NoError(t, err)
	require.Zero(t, affected)

	fetched, err = db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, sql.NullString{String: "Fresh whole-chat summary.", Valid: true}, fetched.Summary)
	require.NotEqual(t, chat.HistoryVersion, fetched.HistoryVersion)
}

func TestUpdateChatWorkspaceBindingNoOp(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)

	ctx := testutil.Context(t, testutil.WaitMedium)
	owner := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: owner.ID, OrganizationID: org.ID})

	dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:             "openai",
		DisplayName:          "OpenAI",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, db, "openai", database.InsertChatModelConfigParams{
		Model:                "test-model",
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: owner.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := db.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           owner.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "binding-chat",
	})
	require.NoError(t, err)

	template := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      owner.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OwnerID:        owner.ID,
		OrganizationID: org.ID,
		TemplateID:     template.ID,
	})
	workspaceID := workspace.ID

	bound, err := db.UpdateChatWorkspaceBinding(ctx, database.UpdateChatWorkspaceBindingParams{
		ID:          chat.ID,
		WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
	})
	require.NoError(t, err)
	require.Equal(t, workspaceID, bound.WorkspaceID.UUID)
	require.False(t, bound.UpdatedAt.Before(chat.UpdatedAt))

	// Rebinding to the same workspace/build/agent is a no-op and must
	// preserve updated_at so chat list ordering and watch events stay
	// stable.
	rebound, err := db.UpdateChatWorkspaceBinding(ctx, database.UpdateChatWorkspaceBindingParams{
		ID:          chat.ID,
		WorkspaceID: uuid.NullUUID{UUID: workspaceID, Valid: true},
	})
	require.NoError(t, err)
	require.Equal(t, workspaceID, rebound.WorkspaceID.UUID)
	require.Equal(t, bound.UpdatedAt, rebound.UpdatedAt)

	// Clearing the binding is a real change and must advance updated_at.
	cleared, err := db.UpdateChatWorkspaceBinding(ctx, database.UpdateChatWorkspaceBindingParams{
		ID: chat.ID,
	})
	require.NoError(t, err)
	require.False(t, cleared.WorkspaceID.Valid)
	require.True(t, cleared.UpdatedAt.After(bound.UpdatedAt))
}

func TestDeleteChatDebugDataAfterMessageIDIncludesTriggeredRuns(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})

	providerName := "openai"
	modelName := "debug-model-" + uuid.NewString()

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             providerName,
		DisplayName:          "Debug Provider",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, providerName, database.InsertChatModelConfigParams{
		Model:                modelName,
		DisplayName:          "Debug Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-debug-rollback-" + uuid.NewString(),
	})
	require.NoError(t, err)

	const cutoff int64 = 50

	affectedRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:              chat.ID,
		ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		TriggerMessageID:    sql.NullInt64{Int64: cutoff + 10, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff - 5, Valid: true},
		Kind:                "chat_turn",
		Status:              "in_progress",
		Provider:            sql.NullString{String: providerName, Valid: true},
		Model:               sql.NullString{String: modelName, Valid: true},
	})
	require.NoError(t, err)

	_, err = store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:      affectedRun.ID,
		ChatID:     chat.ID,
		StepNumber: 1,
		Operation:  "stream",
		Status:     "in_progress",
	})
	require.NoError(t, err)

	affectedByStepHistoryTipRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:              chat.ID,
		ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		TriggerMessageID:    sql.NullInt64{Int64: cutoff - 1, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff - 1, Valid: true},
		Kind:                "chat_turn",
		Status:              "in_progress",
		Provider:            sql.NullString{String: providerName, Valid: true},
		Model:               sql.NullString{String: modelName, Valid: true},
	})
	require.NoError(t, err)

	_, err = store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:               affectedByStepHistoryTipRun.ID,
		ChatID:              chat.ID,
		StepNumber:          1,
		Operation:           "stream",
		Status:              "interrupted",
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff + 7, Valid: true},
	})
	require.NoError(t, err)

	// affectedByStepAssistantMsgRun: run-level fields are at/below
	// the cutoff, but its step has assistant_message_id above the
	// cutoff.  This exercises the step.assistant_message_id > cutoff
	// branch of the UNION independently of history_tip_message_id.
	affectedByStepAssistantMsgRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:              chat.ID,
		ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		TriggerMessageID:    sql.NullInt64{Int64: cutoff - 2, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff - 2, Valid: true},
		Kind:                "chat_turn",
		Status:              "in_progress",
		Provider:            sql.NullString{String: providerName, Valid: true},
		Model:               sql.NullString{String: modelName, Valid: true},
	})
	require.NoError(t, err)

	_, err = store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:              affectedByStepAssistantMsgRun.ID,
		ChatID:             chat.ID,
		StepNumber:         1,
		Operation:          "stream",
		Status:             "completed",
		AssistantMessageID: sql.NullInt64{Int64: cutoff + 3, Valid: true},
	})
	require.NoError(t, err)

	unaffectedRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:              chat.ID,
		ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		TriggerMessageID:    sql.NullInt64{Int64: cutoff, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff, Valid: true},
		Kind:                "chat_turn",
		Status:              "in_progress",
		Provider:            sql.NullString{String: providerName, Valid: true},
		Model:               sql.NullString{String: modelName, Valid: true},
	})
	require.NoError(t, err)

	unaffectedStep, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:              unaffectedRun.ID,
		ChatID:             chat.ID,
		StepNumber:         1,
		Operation:          "stream",
		Status:             "in_progress",
		AssistantMessageID: sql.NullInt64{Int64: cutoff, Valid: true},
	})
	require.NoError(t, err)

	deletedRows, err := store.DeleteChatDebugDataAfterMessageID(ctx, database.DeleteChatDebugDataAfterMessageIDParams{
		ChatID:        chat.ID,
		MessageID:     cutoff,
		StartedBefore: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, deletedRows)

	_, err = store.GetChatDebugRunByID(ctx, affectedRun.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	affectedSteps, err := store.GetChatDebugStepsByRunID(ctx, affectedRun.ID)
	require.NoError(t, err)
	require.Empty(t, affectedSteps)

	_, err = store.GetChatDebugRunByID(ctx, affectedByStepHistoryTipRun.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	affectedByStepHistoryTipSteps, err := store.GetChatDebugStepsByRunID(ctx, affectedByStepHistoryTipRun.ID)
	require.NoError(t, err)
	require.Empty(t, affectedByStepHistoryTipSteps)

	// Verify the run caught by step-level assistant_message_id is
	// also deleted.  This would survive if the
	// step.assistant_message_id > @message_id clause were removed.
	_, err = store.GetChatDebugRunByID(ctx, affectedByStepAssistantMsgRun.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	affectedByStepAssistantMsgSteps, err := store.GetChatDebugStepsByRunID(ctx, affectedByStepAssistantMsgRun.ID)
	require.NoError(t, err)
	require.Empty(t, affectedByStepAssistantMsgSteps)

	remainingRuns, err := store.GetChatDebugRunsByChatID(ctx, database.GetChatDebugRunsByChatIDParams{
		ChatID:   chat.ID,
		LimitVal: 100,
	})
	require.NoError(t, err)
	require.Len(t, remainingRuns, 1)
	require.Equal(t, unaffectedRun.ID, remainingRuns[0].ID)

	remainingRun, err := store.GetChatDebugRunByID(ctx, unaffectedRun.ID)
	require.NoError(t, err)
	require.Equal(t, unaffectedRun.ID, remainingRun.ID)

	remainingSteps, err := store.GetChatDebugStepsByRunID(ctx, unaffectedRun.ID)
	require.NoError(t, err)
	require.Len(t, remainingSteps, 1)
	require.Equal(t, unaffectedStep.ID, remainingSteps[0].ID)
}

// TestDeleteChatDebugDataAfterMessageIDStepLevelFieldBoundariesAndNulls
// verifies that DeleteChatDebugDataAfterMessageID handles step-level
// field boundaries and NULL combinations when run-level message IDs are
// below the cutoff. This complements the triggered-runs test with extra
// coverage for strict step-level comparisons and SQL NULL behavior.
func TestDeleteChatDebugDataAfterMessageIDStepLevelFieldBoundariesAndNulls(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})

	providerName := "openai"
	modelName := "debug-model-step-boundaries-" + uuid.NewString()

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             providerName,
		DisplayName:          "Debug Provider",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, providerName, database.InsertChatModelConfigParams{
		Model:                modelName,
		DisplayName:          "Debug Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-debug-step-boundaries-" + uuid.NewString(),
	})
	require.NoError(t, err)

	const cutoff int64 = 100

	// insertRunBelowRunLevelCutoff creates a run whose run-level message
	// IDs cannot match the deletion query. The step-level fields decide
	// whether the run is deleted.
	insertRunBelowRunLevelCutoff := func(t *testing.T) database.ChatDebugRun {
		t.Helper()
		run, runErr := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
			ChatID:              chat.ID,
			ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
			TriggerMessageID:    sql.NullInt64{Int64: cutoff - 10, Valid: true},
			HistoryTipMessageID: sql.NullInt64{Int64: cutoff - 10, Valid: true},
			Kind:                "chat_turn",
			Status:              "in_progress",
			Provider:            sql.NullString{String: providerName, Valid: true},
			Model:               sql.NullString{String: modelName, Valid: true},
		})
		require.NoError(t, runErr)
		return run
	}

	// assistantAboveWithNullHistoryTipRun is deleted only through the
	// step.assistant_message_id clause.
	assistantAboveWithNullHistoryTipRun := insertRunBelowRunLevelCutoff(t)
	_, err = store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:              assistantAboveWithNullHistoryTipRun.ID,
		ChatID:             chat.ID,
		StepNumber:         1,
		Operation:          "stream",
		Status:             "completed",
		AssistantMessageID: sql.NullInt64{Int64: cutoff + 5, Valid: true},
		// HistoryTipMessageID intentionally omitted (NULL).
	})
	require.NoError(t, err)

	// Add a nonmatching step to verify that one matching step is enough
	// to delete the run and cascade all of its steps.
	_, err = store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:              assistantAboveWithNullHistoryTipRun.ID,
		ChatID:             chat.ID,
		StepNumber:         2,
		Operation:          "stream",
		Status:             "completed",
		AssistantMessageID: sql.NullInt64{Int64: cutoff - 5, Valid: true},
		// HistoryTipMessageID intentionally omitted (NULL).
	})
	require.NoError(t, err)

	// assistantAboveWithHistoryTipBelowRun is deleted through the
	// step.assistant_message_id clause while the step history tip stays
	// below the cutoff.
	assistantAboveWithHistoryTipBelowRun := insertRunBelowRunLevelCutoff(t)
	_, err = store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:               assistantAboveWithHistoryTipBelowRun.ID,
		ChatID:              chat.ID,
		StepNumber:          1,
		Operation:           "stream",
		Status:              "completed",
		AssistantMessageID:  sql.NullInt64{Int64: cutoff + 20, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff - 3, Valid: true},
	})
	require.NoError(t, err)

	// assistantBelowWithNullHistoryTipRun survives because its step
	// assistant_message_id is below the cutoff and step history tip is
	// NULL.
	assistantBelowWithNullHistoryTipRun := insertRunBelowRunLevelCutoff(t)
	assistantBelowWithNullHistoryTipStep, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:              assistantBelowWithNullHistoryTipRun.ID,
		ChatID:             chat.ID,
		StepNumber:         1,
		Operation:          "stream",
		Status:             "completed",
		AssistantMessageID: sql.NullInt64{Int64: cutoff - 3, Valid: true},
	})
	require.NoError(t, err)

	// assistantAtBoundaryWithNullHistoryTipRun survives because the
	// query uses strict greater-than, not greater-than-or-equal.
	assistantAtBoundaryWithNullHistoryTipRun := insertRunBelowRunLevelCutoff(t)
	assistantAtBoundaryWithNullHistoryTipStep, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:              assistantAtBoundaryWithNullHistoryTipRun.ID,
		ChatID:             chat.ID,
		StepNumber:         1,
		Operation:          "stream",
		Status:             "completed",
		AssistantMessageID: sql.NullInt64{Int64: cutoff, Valid: true},
	})
	require.NoError(t, err)

	// historyTipAboveWithNullAssistantRun is deleted through the
	// step.history_tip_message_id clause while assistant_message_id is
	// NULL.
	historyTipAboveWithNullAssistantRun := insertRunBelowRunLevelCutoff(t)
	_, err = store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:               historyTipAboveWithNullAssistantRun.ID,
		ChatID:              chat.ID,
		StepNumber:          1,
		Operation:           "stream",
		Status:              "completed",
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff + 2, Valid: true},
		// AssistantMessageID intentionally omitted (NULL).
	})
	require.NoError(t, err)

	// historyTipAtBoundaryWithNullAssistantRun survives because the
	// step history tip uses strict greater-than, not greater-than-or-equal.
	historyTipAtBoundaryWithNullAssistantRun := insertRunBelowRunLevelCutoff(t)
	historyTipAtBoundaryWithNullAssistantStep, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:               historyTipAtBoundaryWithNullAssistantRun.ID,
		ChatID:              chat.ID,
		StepNumber:          1,
		Operation:           "stream",
		Status:              "completed",
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff, Valid: true},
		// AssistantMessageID intentionally omitted (NULL).
	})
	require.NoError(t, err)

	// bothStepMessageIDsNullRun survives because NULL > N evaluates to
	// NULL, not TRUE, in SQL.
	bothStepMessageIDsNullRun := insertRunBelowRunLevelCutoff(t)
	bothStepMessageIDsNullStep, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:      bothStepMessageIDsNullRun.ID,
		ChatID:     chat.ID,
		StepNumber: 1,
		Operation:  "stream",
		Status:     "completed",
		// Both message IDs intentionally omitted (NULL).
	})
	require.NoError(t, err)

	deletedRows, err := store.DeleteChatDebugDataAfterMessageID(ctx, database.DeleteChatDebugDataAfterMessageIDParams{
		ChatID:        chat.ID,
		MessageID:     cutoff,
		StartedBefore: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)
	require.EqualValues(t, 3, deletedRows)

	_, err = store.GetChatDebugRunByID(ctx, assistantAboveWithNullHistoryTipRun.ID)
	require.ErrorIs(t, err, sql.ErrNoRows,
		"assistant above cutoff with NULL history tip must be deleted")

	_, err = store.GetChatDebugRunByID(ctx, assistantAboveWithHistoryTipBelowRun.ID)
	require.ErrorIs(t, err, sql.ErrNoRows,
		"assistant above cutoff with history tip below cutoff must be deleted")

	_, err = store.GetChatDebugRunByID(ctx, historyTipAboveWithNullAssistantRun.ID)
	require.ErrorIs(t, err, sql.ErrNoRows,
		"NULL assistant with history tip above cutoff must be deleted")

	for _, deletedRun := range []struct {
		name string
		id   uuid.UUID
	}{
		{name: "assistant above cutoff with NULL history tip", id: assistantAboveWithNullHistoryTipRun.ID},
		{name: "assistant above cutoff with history tip below cutoff", id: assistantAboveWithHistoryTipBelowRun.ID},
		{name: "NULL assistant with history tip above cutoff", id: historyTipAboveWithNullAssistantRun.ID},
	} {
		steps, stepsErr := store.GetChatDebugStepsByRunID(ctx, deletedRun.id)
		require.NoError(t, stepsErr, "%s: get cascaded steps", deletedRun.name)
		require.Empty(t, steps, "%s: deleted run steps must cascade", deletedRun.name)
	}

	remainingAssistantBelowRun, err := store.GetChatDebugRunByID(ctx, assistantBelowWithNullHistoryTipRun.ID)
	require.NoError(t, err)
	require.Equal(t, assistantBelowWithNullHistoryTipRun.ID, remainingAssistantBelowRun.ID,
		"assistant below cutoff with NULL history tip must survive")

	remainingAssistantAtBoundaryRun, err := store.GetChatDebugRunByID(ctx, assistantAtBoundaryWithNullHistoryTipRun.ID)
	require.NoError(t, err)
	require.Equal(t, assistantAtBoundaryWithNullHistoryTipRun.ID, remainingAssistantAtBoundaryRun.ID,
		"assistant at cutoff boundary with NULL history tip must survive")

	remainingHistoryTipAtBoundaryRun, err := store.GetChatDebugRunByID(ctx, historyTipAtBoundaryWithNullAssistantRun.ID)
	require.NoError(t, err)
	require.Equal(t, historyTipAtBoundaryWithNullAssistantRun.ID, remainingHistoryTipAtBoundaryRun.ID,
		"history tip at cutoff boundary with NULL assistant must survive")

	remainingBothStepMessageIDsNullRun, err := store.GetChatDebugRunByID(ctx, bothStepMessageIDsNullRun.ID)
	require.NoError(t, err)
	require.Equal(t, bothStepMessageIDsNullRun.ID, remainingBothStepMessageIDsNullRun.ID,
		"both step message IDs NULL must survive")

	assistantBelowSteps, err := store.GetChatDebugStepsByRunID(ctx, assistantBelowWithNullHistoryTipRun.ID)
	require.NoError(t, err)
	require.Len(t, assistantBelowSteps, 1)
	require.Equal(t, assistantBelowWithNullHistoryTipStep.ID, assistantBelowSteps[0].ID)

	assistantAtBoundarySteps, err := store.GetChatDebugStepsByRunID(ctx, assistantAtBoundaryWithNullHistoryTipRun.ID)
	require.NoError(t, err)
	require.Len(t, assistantAtBoundarySteps, 1)
	require.Equal(t, assistantAtBoundaryWithNullHistoryTipStep.ID, assistantAtBoundarySteps[0].ID)

	historyTipAtBoundarySteps, err := store.GetChatDebugStepsByRunID(ctx, historyTipAtBoundaryWithNullAssistantRun.ID)
	require.NoError(t, err)
	require.Len(t, historyTipAtBoundarySteps, 1)
	require.Equal(t, historyTipAtBoundaryWithNullAssistantStep.ID, historyTipAtBoundarySteps[0].ID)

	bothStepMessageIDsNullSteps, err := store.GetChatDebugStepsByRunID(ctx, bothStepMessageIDsNullRun.ID)
	require.NoError(t, err)
	require.Len(t, bothStepMessageIDsNullSteps, 1)
	require.Equal(t, bothStepMessageIDsNullStep.ID, bothStepMessageIDsNullSteps[0].ID)

	remaining, err := store.GetChatDebugRunsByChatID(ctx, database.GetChatDebugRunsByChatIDParams{
		ChatID:   chat.ID,
		LimitVal: 100,
	})
	require.NoError(t, err)
	require.Len(t, remaining, 4)
}

func TestChatDebugSQLGuards(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})

	providerName := "openai"
	modelName := "debug-model-guards-" + uuid.NewString()

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             providerName,
		DisplayName:          "Debug Provider",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, providerName, database.InsertChatModelConfigParams{
		Model:                modelName,
		DisplayName:          "Debug Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chatA, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-guard-A-" + uuid.NewString(),
	})
	require.NoError(t, err)

	chatB, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-guard-B-" + uuid.NewString(),
	})
	require.NoError(t, err)

	runA, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:              chatA.ID,
		ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		TriggerMessageID:    sql.NullInt64{Int64: 1, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: 1, Valid: true},
		Kind:                "chat_turn",
		Status:              "in_progress",
		Provider:            sql.NullString{String: providerName, Valid: true},
		Model:               sql.NullString{String: modelName, Valid: true},
	})
	require.NoError(t, err)

	stepA, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:      runA.ID,
		ChatID:     chatA.ID,
		StepNumber: 1,
		Operation:  "stream",
		Status:     "in_progress",
	})
	require.NoError(t, err)

	// InsertChatDebugStep: valid run_id but chat_id belongs to a
	// different chat.  The INSERT...SELECT guard should produce zero
	// rows, surfacing as sql.ErrNoRows.
	t.Run("InsertChatDebugStep_MismatchedChatID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		_, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
			RunID:      runA.ID,
			ChatID:     chatB.ID, // wrong chat
			StepNumber: 2,
			Operation:  "stream",
			Status:     "in_progress",
		})
		require.ErrorIs(t, err, sql.ErrNoRows,
			"InsertChatDebugStep should fail when chat_id does not match the run's chat_id")
	})

	// UpdateChatDebugRun: valid run ID but wrong chat_id.
	t.Run("UpdateChatDebugRun_MismatchedChatID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		_, err := store.UpdateChatDebugRun(ctx, database.UpdateChatDebugRunParams{
			ID:     runA.ID,
			ChatID: chatB.ID, // wrong chat
			Status: sql.NullString{String: "completed", Valid: true},
			FinishedAt: sql.NullTime{
				Time:  time.Now(),
				Valid: true,
			},
			Now: time.Now(),
		})
		require.ErrorIs(t, err, sql.ErrNoRows,
			"UpdateChatDebugRun should fail when chat_id does not match")
	})

	// UpdateChatDebugStep: valid step ID but wrong chat_id.
	t.Run("UpdateChatDebugStep_MismatchedChatID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		_, err := store.UpdateChatDebugStep(ctx, database.UpdateChatDebugStepParams{
			ID:     stepA.ID,
			ChatID: chatB.ID, // wrong chat
			Status: sql.NullString{String: "completed", Valid: true},
			FinishedAt: sql.NullTime{
				Time:  time.Now(),
				Valid: true,
			},
			Now: time.Now(),
		})
		require.ErrorIs(t, err, sql.ErrNoRows,
			"UpdateChatDebugStep should fail when chat_id does not match")
	})
}

// TestChatDebugRunCOALESCEPreservation verifies that the COALESCE
// pattern in UpdateChatDebugRun preserves every field that was not
// explicitly supplied in the update.  If COALESCE were removed from
// any column, the corresponding field would silently null out.
func TestChatDebugRunCOALESCEPreservation(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})

	providerName := "openai"
	modelName := "debug-model-coalesce-" + uuid.NewString()

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             providerName,
		DisplayName:          "Debug Provider",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, providerName, database.InsertChatModelConfigParams{
		Model:                modelName,
		DisplayName:          "Debug Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-debug-coalesce-" + uuid.NewString(),
	})
	require.NoError(t, err)

	rootChatID := uuid.New()
	parentChatID := uuid.New()

	// Insert a fully-populated run so every nullable field has a value.
	original, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:              chat.ID,
		RootChatID:          uuid.NullUUID{UUID: rootChatID, Valid: true},
		ParentChatID:        uuid.NullUUID{UUID: parentChatID, Valid: true},
		ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		TriggerMessageID:    sql.NullInt64{Int64: 42, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: 41, Valid: true},
		Kind:                "chat_turn",
		Status:              "in_progress",
		Provider:            sql.NullString{String: providerName, Valid: true},
		Model:               sql.NullString{String: modelName, Valid: true},
		Summary:             pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"key":"val"}`), Valid: true},
	})
	require.NoError(t, err)

	// Update only Status and FinishedAt. Every other nullable param
	// is left as its Go zero value (Valid: false → SQL NULL), which
	// the COALESCE pattern should interpret as "keep existing."
	now := time.Now()
	updated, err := store.UpdateChatDebugRun(ctx, database.UpdateChatDebugRunParams{
		ID:     original.ID,
		ChatID: chat.ID,
		Status: sql.NullString{String: "completed", Valid: true},
		FinishedAt: sql.NullTime{
			Time:  now,
			Valid: true,
		},
		Now: now,
	})
	require.NoError(t, err)

	// Status and FinishedAt should be updated.
	require.Equal(t, "completed", updated.Status)
	require.True(t, updated.FinishedAt.Valid)

	// UpdatedAt should be set to the @now value we passed in.
	require.WithinDuration(t, now, updated.UpdatedAt, time.Millisecond,
		"updated_at should equal the @now parameter")

	// Every field not in the update call must be preserved exactly.
	require.Equal(t, original.RootChatID, updated.RootChatID,
		"RootChatID should survive a partial update")
	require.Equal(t, original.ParentChatID, updated.ParentChatID,
		"ParentChatID should survive a partial update")
	require.Equal(t, original.ModelConfigID, updated.ModelConfigID,
		"ModelConfigID should survive a partial update")
	require.Equal(t, original.TriggerMessageID, updated.TriggerMessageID,
		"TriggerMessageID should survive a partial update")
	require.Equal(t, original.HistoryTipMessageID, updated.HistoryTipMessageID,
		"HistoryTipMessageID should survive a partial update")
	require.Equal(t, original.Provider, updated.Provider,
		"Provider should survive a partial update")
	require.Equal(t, original.Model, updated.Model,
		"Model should survive a partial update")
	require.JSONEq(t, string(original.Summary), string(updated.Summary),
		"Summary should survive a partial update")
	require.Equal(t, original.Kind, updated.Kind,
		"Kind should survive a partial update")
	require.Equal(t, original.StartedAt.UTC(), updated.StartedAt.UTC(),
		"StartedAt should survive a partial update")
}

// TestChatDebugStepCOALESCEPreservation verifies that the COALESCE
// pattern in UpdateChatDebugStep preserves every field that was not
// explicitly supplied in the update. If COALESCE were removed from
// any column, the corresponding field would silently null out.
func TestChatDebugStepCOALESCEPreservation(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})

	providerName := "openai"
	modelName := "debug-step-coalesce-" + uuid.NewString()

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             providerName,
		DisplayName:          "Debug Provider",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, providerName, database.InsertChatModelConfigParams{
		Model:                modelName,
		DisplayName:          "Debug Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-step-coalesce-" + uuid.NewString(),
	})
	require.NoError(t, err)

	run, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID: chat.ID,
		Kind:   "chat_turn",
		Status: "in_progress",
	})
	require.NoError(t, err)

	// Insert a fully-populated step so every nullable field has a value.
	original, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:               run.ID,
		ChatID:              chat.ID,
		StepNumber:          1,
		Operation:           "llm_call",
		Status:              "in_progress",
		HistoryTipMessageID: sql.NullInt64{Int64: 10, Valid: true},
		AssistantMessageID:  sql.NullInt64{Int64: 11, Valid: true},
		NormalizedRequest:   pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"prompt":"hello"}`), Valid: true},
		NormalizedResponse:  pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"text":"world"}`), Valid: true},
		Usage:               pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"tokens":42}`), Valid: true},
		Attempts:            pqtype.NullRawMessage{RawMessage: json.RawMessage(`[{"n":1}]`), Valid: true},
		Error:               pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"code":"transient"}`), Valid: true},
		Metadata:            pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"trace_id":"abc"}`), Valid: true},
	})
	require.NoError(t, err)

	// Update only Status and FinishedAt. Every other nullable param
	// is left as its Go zero value (Valid: false -> SQL NULL), which
	// the COALESCE pattern should interpret as "keep existing."
	now := time.Now()
	updated, err := store.UpdateChatDebugStep(ctx, database.UpdateChatDebugStepParams{
		ID:     original.ID,
		ChatID: chat.ID,
		Status: sql.NullString{String: "completed", Valid: true},
		FinishedAt: sql.NullTime{
			Time:  now,
			Valid: true,
		},
		Now: now,
	})
	require.NoError(t, err)

	// Status and FinishedAt should be updated.
	require.Equal(t, "completed", updated.Status)
	require.True(t, updated.FinishedAt.Valid)

	// UpdatedAt should be set to the @now value we passed in.
	require.WithinDuration(t, now, updated.UpdatedAt, time.Millisecond,
		"updated_at should equal the @now parameter")

	// Every field not in the update call must be preserved exactly.
	require.Equal(t, original.HistoryTipMessageID, updated.HistoryTipMessageID,
		"HistoryTipMessageID should survive a partial update")
	require.Equal(t, original.AssistantMessageID, updated.AssistantMessageID,
		"AssistantMessageID should survive a partial update")
	require.JSONEq(t, string(original.NormalizedRequest), string(updated.NormalizedRequest),
		"NormalizedRequest should survive a partial update")
	require.JSONEq(t, string(original.NormalizedResponse.RawMessage), string(updated.NormalizedResponse.RawMessage),
		"NormalizedResponse should survive a partial update")
	require.JSONEq(t, string(original.Usage.RawMessage), string(updated.Usage.RawMessage),
		"Usage should survive a partial update")
	require.JSONEq(t, string(original.Attempts), string(updated.Attempts),
		"Attempts should survive a partial update")
	require.JSONEq(t, string(original.Error.RawMessage), string(updated.Error.RawMessage),
		"Error should survive a partial update")
	require.JSONEq(t, string(original.Metadata), string(updated.Metadata),
		"Metadata should survive a partial update")
	require.Equal(t, original.Operation, updated.Operation,
		"Operation should survive a partial update")
	require.Equal(t, original.StepNumber, updated.StepNumber,
		"StepNumber should survive a partial update")
	require.Equal(t, original.StartedAt.UTC(), updated.StartedAt.UTC(),
		"StartedAt should survive a partial update")
}

// TestDeleteChatDebugDataAfterMessageIDNullMessagesSurvive verifies
// that runs whose message ID columns are all NULL are never matched
// by DeleteChatDebugDataAfterMessageID.  SQL's three-valued logic
// means NULL > N evaluates to NULL (not TRUE), so these rows must
// survive.  Without this test a future change could break the
// invariant with no test failure.
func TestDeleteChatDebugDataAfterMessageIDNullMessagesSurvive(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})

	providerName := "openai"
	modelName := "debug-model-null-msg-" + uuid.NewString()

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             providerName,
		DisplayName:          "Debug Provider",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, providerName, database.InsertChatModelConfigParams{
		Model:                modelName,
		DisplayName:          "Debug Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-debug-null-msg-" + uuid.NewString(),
	})
	require.NoError(t, err)

	// Insert a run with all message ID columns left as NULL (Valid: false).
	nullMsgRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:        chat.ID,
		ModelConfigID: uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		Kind:          "chat_turn",
		Status:        "in_progress",
		Provider:      sql.NullString{String: providerName, Valid: true},
		Model:         sql.NullString{String: modelName, Valid: true},
		// TriggerMessageID and HistoryTipMessageID intentionally
		// omitted (zero-value → SQL NULL).
	})
	require.NoError(t, err)

	// Attach a step with NULL message IDs too.
	nullMsgStep, err := store.InsertChatDebugStep(ctx, database.InsertChatDebugStepParams{
		RunID:      nullMsgRun.ID,
		ChatID:     chat.ID,
		StepNumber: 1,
		Operation:  "stream",
		Status:     "in_progress",
		// HistoryTipMessageID and AssistantMessageID intentionally
		// omitted (zero-value → SQL NULL).
	})
	require.NoError(t, err)

	// Delete with an arbitrary cutoff. The run and its step should
	// survive because NULL > cutoff evaluates to NULL, not TRUE.
	deletedRows, err := store.DeleteChatDebugDataAfterMessageID(ctx, database.DeleteChatDebugDataAfterMessageIDParams{
		ChatID:        chat.ID,
		MessageID:     1,
		StartedBefore: time.Now().Add(time.Minute),
	})
	require.NoError(t, err)
	require.EqualValues(t, 0, deletedRows, "rows with NULL message IDs must not be deleted")

	// Verify run still exists.
	remaining, err := store.GetChatDebugRunByID(ctx, nullMsgRun.ID)
	require.NoError(t, err)
	require.Equal(t, nullMsgRun.ID, remaining.ID)

	// Verify step still exists.
	remainingSteps, err := store.GetChatDebugStepsByRunID(ctx, nullMsgRun.ID)
	require.NoError(t, err)
	require.Len(t, remainingSteps, 1)
	require.Equal(t, nullMsgStep.ID, remainingSteps[0].ID)
}

// TestDeleteChatDebugDataAfterMessageIDStartedBeforeFiltersNewerRuns
// verifies the started_before bound on DeleteChatDebugDataAfterMessageID.
// The bound exists so that retried cleanup (e.g. after edit or archive)
// cannot delete runs started by a replacement turn that races ahead of
// the retry window. Without this filter, a stale cleanup would wipe
// fresh debug rows.
func TestDeleteChatDebugDataAfterMessageIDStartedBeforeFiltersNewerRuns(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})

	providerName := "openai"
	modelName := "debug-model-started-before-" + uuid.NewString()

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             providerName,
		DisplayName:          "Debug Provider",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, providerName, database.InsertChatModelConfigParams{
		Model:                modelName,
		DisplayName:          "Debug Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-debug-started-before-" + uuid.NewString(),
	})
	require.NoError(t, err)

	const cutoff int64 = 50

	// oldRun started an hour ago: must be deleted because it started
	// before the bound.
	oldStartedAt := time.Now().Add(-1 * time.Hour).UTC().
		Truncate(time.Microsecond)
	oldRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:              chat.ID,
		ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		TriggerMessageID:    sql.NullInt64{Int64: cutoff + 1, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff + 1, Valid: true},
		Kind:                "chat_turn",
		Status:              "in_progress",
		Provider:            sql.NullString{String: providerName, Valid: true},
		Model:               sql.NullString{String: modelName, Valid: true},
		StartedAt:           sql.NullTime{Time: oldStartedAt, Valid: true},
		UpdatedAt:           sql.NullTime{Time: oldStartedAt, Valid: true},
	})
	require.NoError(t, err)

	// Bound sits between the two runs. Any run whose started_at is at
	// or after this instant must survive.
	cutoffTime := time.Now().Add(-30 * time.Minute).UTC().
		Truncate(time.Microsecond)

	// newRun started after cutoffTime with identical message_id values
	// that would otherwise match the delete predicate. It must survive
	// because started_before excludes it.
	newStartedAt := time.Now().UTC().Truncate(time.Microsecond)
	newRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:              chat.ID,
		ModelConfigID:       uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		TriggerMessageID:    sql.NullInt64{Int64: cutoff + 1, Valid: true},
		HistoryTipMessageID: sql.NullInt64{Int64: cutoff + 1, Valid: true},
		Kind:                "chat_turn",
		Status:              "in_progress",
		Provider:            sql.NullString{String: providerName, Valid: true},
		Model:               sql.NullString{String: modelName, Valid: true},
		StartedAt:           sql.NullTime{Time: newStartedAt, Valid: true},
		UpdatedAt:           sql.NullTime{Time: newStartedAt, Valid: true},
	})
	require.NoError(t, err)

	deletedRows, err := store.DeleteChatDebugDataAfterMessageID(ctx, database.DeleteChatDebugDataAfterMessageIDParams{
		ChatID:        chat.ID,
		MessageID:     cutoff,
		StartedBefore: cutoffTime,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, deletedRows,
		"only the pre-cutoff run should be deleted")

	// oldRun must be gone.
	_, err = store.GetChatDebugRunByID(ctx, oldRun.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	// newRun must survive the retry window.
	remaining, err := store.GetChatDebugRunByID(ctx, newRun.ID)
	require.NoError(t, err)
	require.Equal(t, newRun.ID, remaining.ID)
}

// TestDeleteChatDebugDataByChatIDStartedBeforeFiltersNewerRuns verifies
// the started_before bound on DeleteChatDebugDataByChatID. Archive
// cleanup retries rely on this bound to avoid deleting runs created
// by a replacement turn that starts after an unarchive races ahead of
// the retry window.
func TestDeleteChatDebugDataByChatIDStartedBeforeFiltersNewerRuns(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})

	providerName := "openai"
	modelName := "debug-model-by-chat-started-before-" + uuid.NewString()

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             providerName,
		DisplayName:          "Debug Provider",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, providerName, database.InsertChatModelConfigParams{
		Model:                modelName,
		DisplayName:          "Debug Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "chat-debug-by-chat-" + uuid.NewString(),
	})
	require.NoError(t, err)

	oldStartedAt := time.Now().Add(-1 * time.Hour).UTC().
		Truncate(time.Microsecond)
	oldRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:        chat.ID,
		ModelConfigID: uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		Kind:          "chat_turn",
		Status:        "in_progress",
		Provider:      sql.NullString{String: providerName, Valid: true},
		Model:         sql.NullString{String: modelName, Valid: true},
		StartedAt:     sql.NullTime{Time: oldStartedAt, Valid: true},
		UpdatedAt:     sql.NullTime{Time: oldStartedAt, Valid: true},
	})
	require.NoError(t, err)

	cutoffTime := time.Now().Add(-30 * time.Minute).UTC().
		Truncate(time.Microsecond)

	newStartedAt := time.Now().UTC().Truncate(time.Microsecond)
	newRun, err := store.InsertChatDebugRun(ctx, database.InsertChatDebugRunParams{
		ChatID:        chat.ID,
		ModelConfigID: uuid.NullUUID{UUID: modelCfg.ID, Valid: true},
		Kind:          "chat_turn",
		Status:        "in_progress",
		Provider:      sql.NullString{String: providerName, Valid: true},
		Model:         sql.NullString{String: modelName, Valid: true},
		StartedAt:     sql.NullTime{Time: newStartedAt, Valid: true},
		UpdatedAt:     sql.NullTime{Time: newStartedAt, Valid: true},
	})
	require.NoError(t, err)

	deletedRows, err := store.DeleteChatDebugDataByChatID(ctx, database.DeleteChatDebugDataByChatIDParams{
		ChatID:        chat.ID,
		StartedBefore: cutoffTime,
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, deletedRows,
		"only the pre-cutoff run should be deleted")

	_, err = store.GetChatDebugRunByID(ctx, oldRun.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	remaining, err := store.GetChatDebugRunByID(ctx, newRun.ID)
	require.NoError(t, err)
	require.Equal(t, newRun.ID, remaining.ID)
}

func TestAcquireStaleChatDiffStatusesRootChatsOnly(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	store, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, store, database.User{})
	org := dbgen.Organization(t, store, database.Organization{})
	model := dbgen.ChatModelConfig(t, store, database.ChatModelConfig{OrganizationID: org.ID})

	newChat := func(parentID, rootID uuid.UUID) database.Chat {
		t.Helper()
		return dbgen.Chat(t, store, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			LastModelConfigID: model.ID,
			ParentChatID:      uuid.NullUUID{UUID: parentID, Valid: parentID != uuid.Nil},
			RootChatID:        uuid.NullUUID{UUID: rootID, Valid: rootID != uuid.Nil},
		})
	}

	root := newChat(uuid.Nil, uuid.Nil)
	child := newChat(root.ID, root.ID)
	grandchild := newChat(child.ID, root.ID)
	withoutRootID := newChat(root.ID, uuid.Nil)
	withoutParentID := newChat(uuid.Nil, root.ID)

	// Archived root chats remain excluded from diff-status refresh.
	archived := newChat(uuid.Nil, uuid.Nil)
	_, err := store.ArchiveChatByID(ctx, archived.ID)
	require.NoError(t, err)

	seedRef := func(chat database.Chat, staleAt time.Time) database.ChatDiffStatus {
		t.Helper()
		status, err := store.UpsertChatDiffStatusReference(ctx, database.UpsertChatDiffStatusReferenceParams{
			ChatID:          chat.ID,
			GitRemoteOrigin: "https://github.com/coder/coder",
			GitBranch:       "feature",
			StaleAt:         staleAt,
		})
		require.NoError(t, err)
		return status
	}

	// Rows on subagent chats and the archived root chat are due before the
	// active root row. They must not prevent its acquisition with a limit of one.
	olderStaleAt := dbtime.Now().Add(-2 * time.Minute)
	rootStaleAt := olderStaleAt.Add(time.Minute)
	excluded := []database.ChatDiffStatus{
		seedRef(child, olderStaleAt),
		seedRef(grandchild, olderStaleAt),
		seedRef(withoutRootID, olderStaleAt),
		seedRef(withoutParentID, olderStaleAt),
		seedRef(archived, olderStaleAt),
	}
	seedRef(root, rootStaleAt)

	rows, err := store.AcquireStaleChatDiffStatuses(ctx, 1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, root.ID, rows[0].ChatID)
	require.Equal(t, user.ID, rows[0].OwnerID)
	require.True(t, rows[0].StaleAt.After(dbtime.Now()))

	// The root row is claimed, and the excluded rows cannot be acquired.
	rows, err = store.AcquireStaleChatDiffStatuses(ctx, 50)
	require.NoError(t, err)
	require.Empty(t, rows)

	// Excluded rows keep their original stale_at.
	for _, want := range excluded {
		statuses, err := store.GetChatDiffStatusesByChatID(ctx, want.ChatID)
		require.NoError(t, err)
		require.Equal(t, []database.ChatDiffStatus{want}, statuses)
	}
}

func TestGetChatsFilter(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := context.Background()

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})
	dbgen.OrganizationMember(t, store, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})

	provider := dbgen.AIProviderWithOptionalKey(t, store, database.AIProvider{
		Type: database.AIProviderTypeOpenai,
	}, "test-key")

	modelCfg, err := store.InsertChatModelConfig(ctx, database.InsertChatModelConfigParams{
		AIProviderID:         uuid.NullUUID{UUID: provider.ID, Valid: true},
		Model:                "test-model-" + uuid.NewString(),
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
		OrganizationID:       org.ID,
		GroupACL:             database.ChatACL{},
		UserACL:              database.ChatACL{},
	})
	require.NoError(t, err)

	// --- helpers ---

	createRoot := func(title string) database.Chat {
		t.Helper()
		chat, err := store.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           user.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             title,
		})
		require.NoError(t, err)
		return chat
	}

	createChild := func(root database.Chat, title string) database.Chat {
		t.Helper()
		chat, err := store.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           user.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             title,
			ParentChatID:      uuid.NullUUID{UUID: root.ID, Valid: true},
			RootChatID:        uuid.NullUUID{UUID: root.ID, Valid: true},
		})
		require.NoError(t, err)
		return chat
	}

	linkPR := func(chatID uuid.UUID, url, state string, draft bool) {
		t.Helper()
		now := time.Now()
		_, err := store.UpsertChatDiffStatus(ctx, database.UpsertChatDiffStatusParams{
			ChatID:           chatID,
			GitRemoteOrigin:  "https://github.com/coder/coder.git",
			GitBranch:        "main",
			Url:              sql.NullString{String: url, Valid: true},
			PullRequestState: sql.NullString{String: state, Valid: true},
			PullRequestTitle: "PR " + state,
			PullRequestDraft: draft,
			Additions:        1,
			Deletions:        1,
			ChangedFiles:     1,
			RefreshedAt:      now,
			StaleAt:          now.Add(time.Hour),
		})
		require.NoError(t, err)
	}

	linkPRFull := func(chatID uuid.UUID, url, state string, draft bool, prNumber int32, gitRemoteOrigin string, prTitle string) {
		t.Helper()
		now := time.Now()
		// First set the git remote origin via the reference upsert.
		if gitRemoteOrigin != "" {
			_, err := store.UpsertChatDiffStatusReference(ctx, database.UpsertChatDiffStatusReferenceParams{
				ChatID:          chatID,
				Url:             sql.NullString{String: url, Valid: url != ""},
				GitBranch:       "main",
				GitRemoteOrigin: gitRemoteOrigin,
				StaleAt:         now.Add(time.Hour),
			})
			require.NoError(t, err)
		}
		// Then set PR metadata via the status upsert.
		_, err := store.UpsertChatDiffStatus(ctx, database.UpsertChatDiffStatusParams{
			ChatID:           chatID,
			GitRemoteOrigin:  gitRemoteOrigin,
			GitBranch:        "main",
			Url:              sql.NullString{String: url, Valid: url != ""},
			PullRequestState: sql.NullString{String: state, Valid: state != ""},
			PullRequestTitle: prTitle,
			PullRequestDraft: draft,
			PrNumber:         sql.NullInt32{Int32: prNumber, Valid: prNumber > 0},
			Additions:        1,
			Deletions:        1,
			ChangedFiles:     1,
			RefreshedAt:      now,
			StaleAt:          now.Add(time.Hour),
		})
		require.NoError(t, err)
	}

	makeUnread := func(chatID uuid.UUID) {
		t.Helper()
		_, err := store.InsertChatMessages(ctx, database.InsertChatMessagesParams{
			ChatID:              chatID,
			CreatedBy:           []uuid.UUID{user.ID},
			ModelConfigID:       []uuid.UUID{modelCfg.ID},
			Role:                []database.ChatMessageRole{database.ChatMessageRoleAssistant},
			Content:             []string{`[{"type":"text","text":"hello"}]`},
			ContentVersion:      []int16{0},
			Visibility:          []database.ChatMessageVisibility{database.ChatMessageVisibilityBoth},
			InputTokens:         []int64{0},
			OutputTokens:        []int64{0},
			TotalTokens:         []int64{0},
			ReasoningTokens:     []int64{0},
			CacheCreationTokens: []int64{0},
			CacheReadTokens:     []int64{0},
			ContextLimit:        []int64{0},
			Compressed:          []bool{false},
			RuntimeMs:           []int64{0},
		})
		require.NoError(t, err)
	}

	markRead := func(chatID uuid.UUID) {
		t.Helper()
		lastMsg, err := store.GetLastChatMessageByRole(ctx, database.GetLastChatMessageByRoleParams{
			ChatID: chatID,
			Role:   database.ChatMessageRoleAssistant,
		})
		require.NoError(t, err)
		err = store.UpdateChatLastReadMessageID(ctx, database.UpdateChatLastReadMessageIDParams{
			ID:                chatID,
			LastReadMessageID: sql.NullInt64{Int64: lastMsg.ID, Valid: true},
		})
		require.NoError(t, err)
	}

	// --- fixtures ---

	// Title-only chats (no PR, no unread).
	alphaProject := createRoot("alpha project")
	betaProject := createRoot("beta project")
	gammaUnrelated := createRoot("gamma unrelated")
	percentComplete := createRoot("100% complete")
	thousandOne := createRoot("1001 things")
	underscoreConfig := createRoot("user_name config")
	hyphenConfig := createRoot("user-name config")

	// PR-linked chats.
	draftPR := createRoot("draft pr chat")
	linkPR(draftPR.ID, "https://github.com/coder/coder/pull/1001", "open", true)
	makeUnread(draftPR.ID) // also unread

	openPR := createRoot("open pr chat")
	linkPR(openPR.ID, "https://github.com/coder/coder/pull/1002", "open", false)

	mergedPR := createRoot("merged pr chat")
	linkPR(mergedPR.ID, "https://github.com/coder/coder/pull/1003", "merged", false)

	closedPR := createRoot("closed pr chat")
	linkPR(closedPR.ID, "https://github.com/coder/coder/pull/1004", "closed", false)

	// Unread chat without PR.
	unreadNoPR := createRoot("unread no pr")
	makeUnread(unreadNoPR.ID)

	setStatus := func(chat database.Chat, status database.ChatStatus) {
		t.Helper()
		_, err := store.UpdateChatStatus(ctx, database.UpdateChatStatusParams{
			ID:     chat.ID,
			Status: status,
		})
		require.NoError(t, err)
	}

	// Inbox status is computed from lifecycle status, then unread.
	// A running chat with unread messages stays working.
	workingUnread := createRoot("working unread chat")
	makeUnread(workingUnread.ID)
	setStatus(workingUnread, database.ChatStatusRunning)
	needsAttention := createRoot("needs attention chat")
	setStatus(needsAttention, database.ChatStatusRequiresAction)
	failedChat := createRoot("failed chat")
	setStatus(failedChat, database.ChatStatusError)
	interruptingChat := createRoot("interrupting chat")
	setStatus(interruptingChat, database.ChatStatusInterrupting)
	pausedChat := createRoot("paused chat")
	setStatus(pausedChat, database.ChatStatusPaused)

	// Read chat (message exists but marked read).
	readChat := createRoot("read chat")
	makeUnread(readChat.ID)
	markRead(readChat.ID)

	// Child with draft PR (must not surface its parent).
	childParent := createRoot("child parent")
	makeUnread(childParent.ID)
	markRead(childParent.ID)
	childWithDraftPR := createChild(childParent, "child draft pr")
	linkPR(childWithDraftPR.ID, "https://github.com/coder/coder/pull/1005", "open", true)
	makeUnread(childWithDraftPR.ID)

	// Chats with specific PR numbers and repos for new filter tests.
	// Use "acme/widget" and "acme/other-repo" origins to avoid overlapping
	// with the "coder/coder" URLs in the earlier PR fixtures.
	prNumberChat := createRoot("pr number 42 chat")
	linkPRFull(prNumberChat.ID, "https://github.com/acme/widget/pull/42", "open", false, 42, "https://github.com/acme/widget.git", "Fix authentication bug")

	repoChat := createRoot("repo filter chat")
	linkPRFull(repoChat.ID, "https://github.com/acme/other-repo/pull/7", "merged", false, 7, "https://github.com/acme/other-repo.git", "Add feature X")

	prTitleChat := createRoot("pr title filter chat")
	linkPRFull(prTitleChat.ID, "https://github.com/acme/widget/pull/99", "open", false, 99, "https://github.com/acme/widget.git", "Deploy new dashboard")

	// Diff status exists, but the pull request was cleared.
	clearedPR := createRoot("cleared pr chat")
	now := time.Now()
	_, err = store.UpsertChatDiffStatus(ctx, database.UpsertChatDiffStatusParams{
		ChatID:      clearedPR.ID,
		RefreshedAt: now,
		StaleAt:     now.Add(time.Hour),
	})
	require.NoError(t, err)

	// All root chat IDs (for "returns everything" baseline).
	allRootIDs := []uuid.UUID{
		alphaProject.ID, betaProject.ID, gammaUnrelated.ID,
		percentComplete.ID, thousandOne.ID, underscoreConfig.ID, hyphenConfig.ID,
		draftPR.ID, openPR.ID, mergedPR.ID, closedPR.ID,
		unreadNoPR.ID, readChat.ID, childParent.ID,
		prNumberChat.ID, repoChat.ID, prTitleChat.ID, clearedPR.ID,
		workingUnread.ID, needsAttention.ID, failedChat.ID, interruptingChat.ID,
		pausedChat.ID,
	}
	noPRRootIDs := []uuid.UUID{
		alphaProject.ID, betaProject.ID, gammaUnrelated.ID,
		percentComplete.ID, thousandOne.ID, underscoreConfig.ID, hyphenConfig.ID,
		unreadNoPR.ID, readChat.ID, childParent.ID, clearedPR.ID,
		workingUnread.ID, needsAttention.ID, failedChat.ID, interruptingChat.ID,
		pausedChat.ID,
	}
	noPROrOpenRootIDs := append(append([]uuid.UUID{}, noPRRootIDs...),
		openPR.ID, prNumberChat.ID, prTitleChat.ID)

	// --- test cases ---

	tests := []struct {
		name   string
		params database.GetChatsParams
		want   []uuid.UUID
	}{
		// Title filter.
		{"Title/SubstringMatch", database.GetChatsParams{TitleQuery: "project"}, []uuid.UUID{alphaProject.ID, betaProject.ID}},
		{"Title/SingleResult", database.GetChatsParams{TitleQuery: "gamma"}, []uuid.UUID{gammaUnrelated.ID}},
		{"Title/CaseInsensitive", database.GetChatsParams{TitleQuery: "ALPHA"}, []uuid.UUID{alphaProject.ID}},
		{"Title/MultiWord", database.GetChatsParams{TitleQuery: "alpha project"}, []uuid.UUID{alphaProject.ID}},
		{"Title/NoMatch", database.GetChatsParams{TitleQuery: "nonexistent"}, nil},
		{"Title/EmptyReturnsAll", database.GetChatsParams{TitleQuery: ""}, allRootIDs},
		// % acts as wildcard since we don't escape ILIKE metacharacters.
		{"Title/PercentWildcard", database.GetChatsParams{TitleQuery: "100%"}, []uuid.UUID{percentComplete.ID, thousandOne.ID}},
		// _ acts as single-char wildcard.
		{"Title/UnderscoreWildcard", database.GetChatsParams{TitleQuery: "user_name"}, []uuid.UUID{underscoreConfig.ID, hyphenConfig.ID}},

		// PR status filter.
		{"PRStatus/Draft", database.GetChatsParams{PullRequestStatuses: []string{"draft"}}, []uuid.UUID{draftPR.ID}},
		{"PRStatus/Open", database.GetChatsParams{PullRequestStatuses: []string{"open"}}, []uuid.UUID{openPR.ID, prNumberChat.ID, prTitleChat.ID}},
		{"PRStatus/Merged", database.GetChatsParams{PullRequestStatuses: []string{"merged"}}, []uuid.UUID{mergedPR.ID, repoChat.ID}},
		{"PRStatus/Closed", database.GetChatsParams{PullRequestStatuses: []string{"closed"}}, []uuid.UUID{closedPR.ID}},
		{"PRStatus/MultiStatus", database.GetChatsParams{PullRequestStatuses: []string{"draft", "closed"}}, []uuid.UUID{draftPR.ID, closedPR.ID}},
		{"PRStatus/None", database.GetChatsParams{PullRequestStatuses: []string{"none"}}, noPRRootIDs},
		{"PRStatus/NoneAndOpen", database.GetChatsParams{PullRequestStatuses: []string{"none", "open"}}, noPROrOpenRootIDs},

		// Unread filter.
		{"Unread/MatchesUnread", database.GetChatsParams{HasUnread: sql.NullBool{Bool: true, Valid: true}}, []uuid.UUID{draftPR.ID, unreadNoPR.ID, workingUnread.ID}},
		// HasUnread=false returns chats without unread messages.
		{"Unread/ExcludesRead", database.GetChatsParams{HasUnread: sql.NullBool{Bool: false, Valid: true}}, []uuid.UUID{alphaProject.ID, betaProject.ID, gammaUnrelated.ID, percentComplete.ID, thousandOne.ID, underscoreConfig.ID, hyphenConfig.ID, openPR.ID, mergedPR.ID, closedPR.ID, readChat.ID, childParent.ID, prNumberChat.ID, repoChat.ID, prTitleChat.ID, clearedPR.ID, needsAttention.ID, failedChat.ID, interruptingChat.ID, pausedChat.ID}},

		// chat_status enum, the same value the sidebar row icon uses.
		{"Status/Running", database.GetChatsParams{ChatStatuses: []string{"running"}}, []uuid.UUID{workingUnread.ID}},
		{"Status/Interrupting", database.GetChatsParams{ChatStatuses: []string{"interrupting"}}, []uuid.UUID{interruptingChat.ID}},
		{"Status/RequiresAction", database.GetChatsParams{ChatStatuses: []string{"requires_action"}}, []uuid.UUID{needsAttention.ID}},
		{"Status/Error", database.GetChatsParams{ChatStatuses: []string{"error"}}, []uuid.UUID{failedChat.ID}},
		{"Status/Waiting", database.GetChatsParams{ChatStatuses: []string{"waiting"}}, []uuid.UUID{alphaProject.ID, betaProject.ID, gammaUnrelated.ID, percentComplete.ID, thousandOne.ID, underscoreConfig.ID, hyphenConfig.ID, openPR.ID, mergedPR.ID, closedPR.ID, draftPR.ID, unreadNoPR.ID, readChat.ID, childParent.ID, prNumberChat.ID, repoChat.ID, prTitleChat.ID, clearedPR.ID}},
		{"Status/Paused", database.GetChatsParams{ChatStatuses: []string{"paused"}}, []uuid.UUID{pausedChat.ID}},
		{"Status/RunningAndError", database.GetChatsParams{ChatStatuses: []string{"running", "error"}}, []uuid.UUID{workingUnread.ID, failedChat.ID}},
		{"Status/EmptyIsNoOp", database.GetChatsParams{ChatStatuses: nil}, allRootIDs},

		// PR number filter.
		{"PRNumber/ExactMatch", database.GetChatsParams{PrNumber: 42}, []uuid.UUID{prNumberChat.ID}},
		{"PRNumber/NoMatch", database.GetChatsParams{PrNumber: 999}, nil},
		{"PRNumber/ZeroIsNoOp", database.GetChatsParams{PrNumber: 0}, allRootIDs},

		// Repo filter.
		{"Repo/SubstringMatch", database.GetChatsParams{RepoQuery: "acme/widget"}, []uuid.UUID{prNumberChat.ID, prTitleChat.ID}},
		{"Repo/DifferentRepo", database.GetChatsParams{RepoQuery: "acme/other-repo"}, []uuid.UUID{repoChat.ID}},
		{"Repo/NoMatch", database.GetChatsParams{RepoQuery: "nonexistent/repo"}, nil},
		{"Repo/CaseInsensitive", database.GetChatsParams{RepoQuery: "ACME/WIDGET"}, []uuid.UUID{prNumberChat.ID, prTitleChat.ID}},
		{"Repo/MatchesViaURL", database.GetChatsParams{RepoQuery: "coder/coder"}, []uuid.UUID{draftPR.ID, openPR.ID, mergedPR.ID, closedPR.ID}},

		// PR title filter.
		{"PRTitle/SubstringMatch", database.GetChatsParams{PrTitleQuery: "auth"}, []uuid.UUID{prNumberChat.ID}},
		{"PRTitle/CaseInsensitive", database.GetChatsParams{PrTitleQuery: "DEPLOY"}, []uuid.UUID{prTitleChat.ID}},
		{"PRTitle/NoMatch", database.GetChatsParams{PrTitleQuery: "nonexistent title"}, nil},

		// Composed filters.
		{"Composed/TitleAndPRStatus", database.GetChatsParams{TitleQuery: "draft", PullRequestStatuses: []string{"draft"}}, []uuid.UUID{draftPR.ID}},
		{"Composed/TitleAndUnread", database.GetChatsParams{TitleQuery: "draft pr", HasUnread: sql.NullBool{Bool: true, Valid: true}}, []uuid.UUID{draftPR.ID}},
		{"Composed/PRStatusAndUnread", database.GetChatsParams{PullRequestStatuses: []string{"draft"}, HasUnread: sql.NullBool{Bool: true, Valid: true}}, []uuid.UUID{draftPR.ID}},
		{"Composed/AllFilters", database.GetChatsParams{TitleQuery: "draft", PullRequestStatuses: []string{"draft"}, HasUnread: sql.NullBool{Bool: true, Valid: true}}, []uuid.UUID{draftPR.ID}},
		{"Composed/TitleNarrowsUnread", database.GetChatsParams{TitleQuery: "no pr", HasUnread: sql.NullBool{Bool: true, Valid: true}}, []uuid.UUID{unreadNoPR.ID}},
		{"Composed/PRNumberAndStatus", database.GetChatsParams{PrNumber: 42, PullRequestStatuses: []string{"closed"}}, nil},
		{"Composed/RepoAndPRTitle", database.GetChatsParams{RepoQuery: "acme/widget", PrTitleQuery: "auth"}, []uuid.UUID{prNumberChat.ID}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			// Always scope to this user.
			params := tt.params
			params.OwnedOnly = true
			params.ViewerID = user.ID

			rows, err := store.GetChats(ctx, params)
			require.NoError(t, err)

			got := make([]uuid.UUID, 0, len(rows))
			for _, row := range rows {
				got = append(got, row.Chat.ID)
			}

			if tt.want == nil {
				require.Empty(t, got)
			} else {
				require.ElementsMatch(t, tt.want, got)
			}
		})
	}
}

func TestGetChatsSearch(t *testing.T) {
	t.Parallel()

	store, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := context.Background()

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})
	dbgen.OrganizationMember(t, store, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})

	provider := dbgen.AIProviderWithOptionalKey(t, store, database.AIProvider{
		Type: database.AIProviderTypeOpenai,
	}, "test-key")

	modelCfg, err := store.InsertChatModelConfig(ctx, database.InsertChatModelConfigParams{
		AIProviderID:         uuid.NullUUID{UUID: provider.ID, Valid: true},
		Model:                "test-model-" + uuid.NewString(),
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
		OrganizationID:       org.ID,
		GroupACL:             database.ChatACL{},
		UserACL:              database.ChatACL{},
	})
	require.NoError(t, err)

	createRoot := func(title string) database.Chat {
		t.Helper()
		chat, err := store.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           user.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             title,
		})
		require.NoError(t, err)
		return chat
	}

	createChild := func(root database.Chat, title string) database.Chat {
		t.Helper()
		chat, err := store.InsertChat(ctx, database.InsertChatParams{
			OrganizationID:    org.ID,
			Status:            database.ChatStatusWaiting,
			ClientType:        database.ChatClientTypeUi,
			OwnerID:           user.ID,
			LastModelConfigID: modelCfg.ID,
			Title:             title,
			ParentChatID:      uuid.NullUUID{UUID: root.ID, Valid: true},
			RootChatID:        uuid.NullUUID{UUID: root.ID, Valid: true},
		})
		require.NoError(t, err)
		return chat
	}

	insertMsg := func(chatID uuid.UUID, role database.ChatMessageRole, visibility database.ChatMessageVisibility, text string) database.ChatMessage {
		t.Helper()
		msgs, err := store.InsertChatMessages(ctx, database.InsertChatMessagesParams{
			ChatID:              chatID,
			CreatedBy:           []uuid.UUID{user.ID},
			ModelConfigID:       []uuid.UUID{modelCfg.ID},
			Role:                []database.ChatMessageRole{role},
			Content:             []string{`[{"type":"text","text":` + strconv.Quote(text) + `}]`},
			ContentVersion:      []int16{1},
			Visibility:          []database.ChatMessageVisibility{visibility},
			InputTokens:         []int64{0},
			OutputTokens:        []int64{0},
			TotalTokens:         []int64{0},
			ReasoningTokens:     []int64{0},
			CacheCreationTokens: []int64{0},
			CacheReadTokens:     []int64{0},
			ContextLimit:        []int64{0},
			Compressed:          []bool{false},
			RuntimeMs:           []int64{0},
		})
		require.NoError(t, err)
		require.Len(t, msgs, 1)
		return database.ChatMessage(msgs[0])
	}

	linkPR := func(chatID uuid.UUID, url, state, prTitle string, prNumber int32, gitRemoteOrigin string) {
		t.Helper()
		now := time.Now()
		_, err := store.UpsertChatDiffStatusReference(ctx, database.UpsertChatDiffStatusReferenceParams{
			ChatID:          chatID,
			Url:             sql.NullString{String: url, Valid: true},
			GitBranch:       "main",
			GitRemoteOrigin: gitRemoteOrigin,
			StaleAt:         now.Add(time.Hour),
		})
		require.NoError(t, err)
		_, err = store.UpsertChatDiffStatus(ctx, database.UpsertChatDiffStatusParams{
			ChatID:           chatID,
			Url:              sql.NullString{String: url, Valid: true},
			PullRequestState: sql.NullString{String: state, Valid: true},
			PullRequestTitle: prTitle,
			PrNumber:         sql.NullInt32{Int32: prNumber, Valid: prNumber > 0},
			Additions:        1,
			Deletions:        1,
			ChangedFiles:     1,
			RefreshedAt:      now,
			StaleAt:          now.Add(time.Hour),
		})
		require.NoError(t, err)
	}

	titleChat := createRoot("deploy pipeline alpha")

	archivedChat := createRoot("deploy pipeline beta")

	prTitleChat := createRoot("widget work")
	linkPR(prTitleChat.ID, "https://github.com/acme/widget/pull/42", "open", "Fix authentication bug", 42, "https://github.com/acme/widget.git")

	mergedChat := createRoot("other work")
	linkPR(mergedChat.ID, "https://github.com/acme/other-repo/pull/7", "merged", "Fix authentication flow", 7, "https://github.com/acme/other-repo.git")

	msgChat := createRoot("plain one")
	insertMsg(msgChat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, "kubernetes cluster restart")

	assistantMsgChat := createRoot("plain assistant")
	insertMsg(assistantMsgChat.ID, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, "grafana dashboard tuning")

	userVisMsgChat := createRoot("plain uservis")
	insertMsg(userVisMsgChat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityUser, "vault token rotation")

	assistantUserVisMsgChat := createRoot("plain assistant uservis")
	insertMsg(assistantUserVisMsgChat.ID, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityUser, "redis eviction policy")

	deletedMsgChat := createRoot("plain two")
	deletedMsg := insertMsg(deletedMsgChat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, "terraform apply failure")

	childParent := createRoot("plain parent")
	childChat := createChild(childParent, "plain child")
	insertMsg(childChat.ID, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityUser, "orchestrator saga")

	ineligibleChat := createRoot("plain three")
	toolMsg := insertMsg(ineligibleChat.ID, database.ChatMessageRoleTool, database.ChatMessageVisibilityBoth, "forbidden secret token")
	modelOnlyMsg := insertMsg(ineligibleChat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, "forbidden secret token")

	// Ineligible rows keep search_tsv NULL after backfill.
	_, err = store.BackfillChatMessagesSearchTsv(ctx, 1000)
	require.NoError(t, err)

	// Soft-deleted rows stay excluded even though search_tsv remains
	// populated.
	err = store.SoftDeleteChatMessagesAfterID(ctx, database.SoftDeleteChatMessagesAfterIDParams{
		ChatID:  deletedMsgChat.ID,
		AfterID: deletedMsg.ID - 1,
	})
	require.NoError(t, err)

	// Inserted after backfill: search_tsv IS NULL, must match nothing.
	pendingChat := createRoot("plain four")
	insertMsg(pendingChat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, "elasticsearch indexing")

	// Simulates the post-migration drain window: a vector produced with
	// the 'simple' config whose search_tsv_config was never stamped
	// (pre-migration backfill or an old binary mid rolling upgrade).
	// Such rows must keep their pre-migration exact-form matching until
	// the sweep rewrites them.
	staleChat := createRoot("plain stale")
	staleMsg := insertMsg(staleChat.ID, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, "refactoring codebase")
	_, err = sqlDB.ExecContext(ctx,
		`UPDATE chat_messages SET search_tsv = to_tsvector('simple', 'refactoring codebase'), search_tsv_config = NULL WHERE id = $1`,
		staleMsg.ID)
	require.NoError(t, err)

	// Prove role/visibility predicates exclude rows even when search_tsv
	// is set.
	_, err = sqlDB.ExecContext(ctx,
		`UPDATE chat_messages SET search_tsv = to_tsvector('english', 'forbidden secret token') WHERE id = ANY($1)`,
		pq.Array([]int64{toolMsg.ID, modelOnlyMsg.ID}))
	require.NoError(t, err)

	_, err = store.ArchiveChatByID(ctx, archivedChat.ID)
	require.NoError(t, err)

	allRootIDs := []uuid.UUID{
		titleChat.ID, archivedChat.ID, prTitleChat.ID, mergedChat.ID,
		msgChat.ID, assistantMsgChat.ID, userVisMsgChat.ID,
		assistantUserVisMsgChat.ID, deletedMsgChat.ID, childParent.ID,
		ineligibleChat.ID, pendingChat.ID, staleChat.ID,
	}

	tests := []struct {
		name   string
		params database.GetChatsParams
		want   []uuid.UUID
	}{
		{"Title/Match", database.GetChatsParams{Search: "pipeline alpha"}, []uuid.UUID{titleChat.ID}},
		{"Title/CaseInsensitiveMultiWord", database.GetChatsParams{Search: "ALPHA DEPLOY"}, []uuid.UUID{titleChat.ID}},
		{"Title/AndSemantics", database.GetChatsParams{Search: "deploy nonexistent"}, nil},
		// Titles keep the 'simple' config, which does not stem, so
		// inflected query forms only match message bodies.
		{"Title/NoStemming", database.GetChatsParams{Search: "deploying pipelines"}, nil},
		{"PRTitle/Match", database.GetChatsParams{Search: "authentication"}, []uuid.UUID{prTitleChat.ID, mergedChat.ID}},
		{"PRTitle/NoStemming", database.GetChatsParams{Search: "authenticating"}, nil},
		{"Message/Match", database.GetChatsParams{Search: "kubernetes restart"}, []uuid.UUID{msgChat.ID}},
		// The 'english' config stems both sides, so inflected query forms
		// match the stored words.
		{"Message/StemmedMatch", database.GetChatsParams{Search: "restarting clusters"}, []uuid.UUID{msgChat.ID}},
		// Stale 'simple' vectors are queried with their own config: the
		// exact form matches like before the migration, the stemmed form
		// does not until the sweep rewrites the row.
		{"Message/StaleVectorExactFormMatch", database.GetChatsParams{Search: "refactoring codebase"}, []uuid.UUID{staleChat.ID}},
		{"Message/StaleVectorNoStemming", database.GetChatsParams{Search: "refactor"}, nil},
		{"Message/AssistantRoleMatch", database.GetChatsParams{Search: "grafana tuning"}, []uuid.UUID{assistantMsgChat.ID}},
		{"Message/UserVisibilityMatch", database.GetChatsParams{Search: "vault rotation"}, []uuid.UUID{userVisMsgChat.ID}},
		{"Message/AssistantUserVisibilityMatch", database.GetChatsParams{Search: "redis eviction"}, []uuid.UUID{assistantUserVisMsgChat.ID}},
		{"PRNumber/Match", database.GetChatsParams{Search: "42"}, []uuid.UUID{prTitleChat.ID}},
		{"PRNumber/PrefixMatch", database.GetChatsParams{Search: "4"}, []uuid.UUID{prTitleChat.ID}},
		{"PRNumber/NotSubstringMatch", database.GetChatsParams{Search: "2"}, nil},
		{"PRNumber/LikeWildcardNoMatch", database.GetChatsParams{Search: "4%"}, nil},
		{"PRNumber/OversizedDigitsNoError", database.GetChatsParams{Search: "1111111111111111111111111"}, nil},
		{"NoMatch", database.GetChatsParams{Search: "zzzqqq"}, nil},
		{"Message/PendingBackfillNoMatch", database.GetChatsParams{Search: "elasticsearch"}, nil},
		{"Message/DeletedNoMatch", database.GetChatsParams{Search: "terraform"}, nil},
		// Parent also excluded: EXISTS is per-chat, not per-tree.
		{"Message/ChildNotSurfaced", database.GetChatsParams{Search: "orchestrator saga"}, nil},
		{"Message/IneligibleMessagesNoMatch", database.GetChatsParams{Search: "forbidden secret"}, nil},
		{"Composed/ArchivedDefaultIncludesAll", database.GetChatsParams{Search: "deploy pipeline"}, []uuid.UUID{titleChat.ID, archivedChat.ID}},
		{"Composed/ArchivedFalseExcludes", database.GetChatsParams{Search: "deploy pipeline", Archived: sql.NullBool{Bool: false, Valid: true}}, []uuid.UUID{titleChat.ID}},
		{"Composed/ArchivedTrueOnly", database.GetChatsParams{Search: "deploy pipeline", Archived: sql.NullBool{Bool: true, Valid: true}}, []uuid.UUID{archivedChat.ID}},
		{"Composed/SearchAndRepo", database.GetChatsParams{Search: "authentication", RepoQuery: "acme/widget"}, []uuid.UUID{prTitleChat.ID}},
		{"Composed/SearchAndPRStatus", database.GetChatsParams{Search: "authentication", PullRequestStatuses: []string{"merged"}}, []uuid.UUID{mergedChat.ID}},
		{"EmptySearch/ReturnsAll", database.GetChatsParams{Search: ""}, allRootIDs},
		{"WhitespaceSearch/ReturnsNothing", database.GetChatsParams{Search: "   "}, nil},
		{"TabOnlySearch/ReturnsNothing", database.GetChatsParams{Search: "\t\t"}, nil},
		{"EmptySearch/TitleQueryStillWorks", database.GetChatsParams{Search: "", TitleQuery: "pipeline alpha"}, []uuid.UUID{titleChat.ID}},
		{"EmptySearch/PRTitleQueryStillWorks", database.GetChatsParams{Search: "", PrTitleQuery: "authentication bug"}, []uuid.UUID{prTitleChat.ID}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			params := tt.params
			params.OwnedOnly = true
			params.ViewerID = user.ID

			rows, err := store.GetChats(ctx, params)
			require.NoError(t, err)

			got := make([]uuid.UUID, 0, len(rows))
			for _, row := range rows {
				got = append(got, row.Chat.ID)
			}

			if tt.want == nil {
				require.Empty(t, got)
			} else {
				require.ElementsMatch(t, tt.want, got)
			}
		})
	}
}

func TestChatHasUnread(t *testing.T) {
	t.Parallel()

	store, _ := dbtestutil.NewDB(t)
	ctx := context.Background()

	org := dbgen.Organization(t, store, database.Organization{})
	user := dbgen.User(t, store, database.User{})
	dbgen.OrganizationMember(t, store, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})

	dbgen.ChatProvider(t, store, database.ChatProvider{
		Provider:             "openai",
		DisplayName:          "OpenAI",
		APIKey:               "test-key",
		Enabled:              true,
		CentralApiKeyEnabled: true,
	})

	modelCfg, err := insertChatModelConfigForTest(ctx, t, store, "openai", database.InsertChatModelConfigParams{
		Model:                "test-model-" + uuid.NewString(),
		DisplayName:          "Test Model",
		CreatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		UpdatedBy:            uuid.NullUUID{UUID: user.ID, Valid: true},
		Enabled:              true,
		IsDefault:            true,
		ContextLimit:         128000,
		CompressionThreshold: 80,
		Options:              json.RawMessage(`{}`),
	})
	require.NoError(t, err)

	chat, err := store.InsertChat(ctx, database.InsertChatParams{
		OrganizationID:    org.ID,
		Status:            database.ChatStatusWaiting,
		ClientType:        database.ChatClientTypeUi,
		OwnerID:           user.ID,
		LastModelConfigID: modelCfg.ID,
		Title:             "test-chat-" + uuid.NewString(),
	})
	require.NoError(t, err)

	getHasUnread := func() bool {
		rows, err := store.GetChats(ctx, database.GetChatsParams{
			OwnedOnly: true,
			ViewerID:  user.ID,
		})
		require.NoError(t, err)
		for _, row := range rows {
			if row.Chat.ID == chat.ID {
				return row.HasUnread
			}
		}
		t.Fatal("chat not found in GetChats result")
		return false
	}

	// New chat with no messages: not unread.
	require.False(t, getHasUnread(), "new chat with no messages should not be unread")

	// Helper to insert a single chat message.
	insertMsg := func(role database.ChatMessageRole, text string) {
		t.Helper()
		_, err := store.InsertChatMessages(ctx, database.InsertChatMessagesParams{
			ChatID:              chat.ID,
			CreatedBy:           []uuid.UUID{user.ID},
			ModelConfigID:       []uuid.UUID{modelCfg.ID},
			Role:                []database.ChatMessageRole{role},
			Content:             []string{fmt.Sprintf(`[{"type":"text","text":%q}]`, text)},
			ContentVersion:      []int16{0},
			Visibility:          []database.ChatMessageVisibility{database.ChatMessageVisibilityBoth},
			InputTokens:         []int64{0},
			OutputTokens:        []int64{0},
			TotalTokens:         []int64{0},
			ReasoningTokens:     []int64{0},
			CacheCreationTokens: []int64{0},
			CacheReadTokens:     []int64{0},
			ContextLimit:        []int64{0},
			Compressed:          []bool{false},
			RuntimeMs:           []int64{0},
		})
		require.NoError(t, err)
	}

	// Insert an assistant message: becomes unread.
	insertMsg(database.ChatMessageRoleAssistant, "hello")
	require.True(t, getHasUnread(), "chat with unread assistant message should be unread")

	// Mark as read: no longer unread.
	lastMsg, err := store.GetLastChatMessageByRole(ctx, database.GetLastChatMessageByRoleParams{
		ChatID: chat.ID,
		Role:   database.ChatMessageRoleAssistant,
	})
	require.NoError(t, err)
	err = store.UpdateChatLastReadMessageID(ctx, database.UpdateChatLastReadMessageIDParams{
		ID:                chat.ID,
		LastReadMessageID: sql.NullInt64{Int64: lastMsg.ID, Valid: true},
	})
	require.NoError(t, err)
	require.False(t, getHasUnread(), "chat should not be unread after marking as read")

	// Insert another assistant message: becomes unread again.
	insertMsg(database.ChatMessageRoleAssistant, "new message")
	require.True(t, getHasUnread(), "new assistant message after read should be unread")

	// Mark as read again, then verify user messages don't
	// trigger unread.
	lastMsg, err = store.GetLastChatMessageByRole(ctx, database.GetLastChatMessageByRoleParams{
		ChatID: chat.ID,
		Role:   database.ChatMessageRoleAssistant,
	})
	require.NoError(t, err)
	err = store.UpdateChatLastReadMessageID(ctx, database.UpdateChatLastReadMessageIDParams{
		ID:                chat.ID,
		LastReadMessageID: sql.NullInt64{Int64: lastMsg.ID, Valid: true},
	})
	require.NoError(t, err)
	insertMsg(database.ChatMessageRoleUser, "user msg")
	require.False(t, getHasUnread(), "user messages should not trigger unread")
}

// TestSoftDeletePriorWorkspaceAgents verifies the invariant maintained by
// wsbuilder.Builder.Build: when a new build of a workspace is created, all
// agents belonging to prior builds of that same workspace are soft-deleted,
// and agents belonging to *other* workspaces are untouched.
func TestSoftDeletePriorWorkspaceAgents(t *testing.T) {
	t.Parallel()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	// Helper: create a workspace + one build + its agent. Returns the IDs we
	// need to assert on. The agent uses the shared EC2-style auth_instance_id
	// so we can prove per-workspace scoping.
	type buildBundle struct {
		workspaceID uuid.UUID
		buildID     uuid.UUID
		agentID     uuid.UUID
	}

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	tpl := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	tplVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{UUID: tpl.ID, Valid: true},
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})

	newBuild := func(t *testing.T, wsID uuid.UUID, buildNumber int32, instanceID string) buildBundle {
		t.Helper()
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
		})
		build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       wsID,
			JobID:             job.ID,
			TemplateVersionID: tplVersion.ID,
			BuildNumber:       buildNumber,
			Transition:        database.WorkspaceTransitionStart,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{JobID: job.ID})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID:     resource.ID,
			AuthInstanceID: sql.NullString{String: instanceID, Valid: true},
		})
		return buildBundle{workspaceID: wsID, buildID: build.ID, agentID: agent.ID}
	}

	// Read `deleted` via raw SQL. GetWorkspaceAgentByID filters deleted rows
	// out, which is exactly what we want to observe here.
	agentDeleted := func(id uuid.UUID) bool {
		t.Helper()
		var deleted bool
		err := sqlDB.QueryRowContext(ctx,
			`SELECT deleted FROM workspace_agents WHERE id = $1`, id).Scan(&deleted)
		require.NoError(t, err)
		return deleted
	}

	// Two workspaces share a single EC2 instance ID across their lifetimes.
	wsA := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		TemplateID:     tpl.ID,
		OwnerID:        user.ID,
	}).ID
	wsB := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		TemplateID:     tpl.ID,
		OwnerID:        user.ID,
	}).ID
	instance := "i-shared"

	a1 := newBuild(t, wsA, 1, instance)
	a2 := newBuild(t, wsA, 2, instance)
	a3 := newBuild(t, wsA, 3, instance)
	b1 := newBuild(t, wsB, 1, instance)
	b2 := newBuild(t, wsB, 2, instance)

	// Sanity check: all agents start non-deleted.
	require.False(t, agentDeleted(a1.agentID))
	require.False(t, agentDeleted(a2.agentID))
	require.False(t, agentDeleted(a3.agentID))
	require.False(t, agentDeleted(b1.agentID))
	require.False(t, agentDeleted(b2.agentID))

	// Run: "wsA's current build is a3; soft-delete all other wsA agents."
	err := db.SoftDeletePriorWorkspaceAgents(ctx, database.SoftDeletePriorWorkspaceAgentsParams{
		WorkspaceID:    wsA,
		CurrentBuildID: a3.buildID,
	})
	require.NoError(t, err)

	assert.True(t, agentDeleted(a1.agentID), "wsA build 1 agent should be soft-deleted")
	assert.True(t, agentDeleted(a2.agentID), "wsA build 2 agent should be soft-deleted")
	assert.False(t, agentDeleted(a3.agentID), "wsA current build's agent must stay")
	assert.False(t, agentDeleted(b1.agentID), "wsB build 1 agent must not be touched")
	assert.False(t, agentDeleted(b2.agentID), "wsB build 2 agent must not be touched")

	// Idempotency: re-running with the same params is a no-op.
	err = db.SoftDeletePriorWorkspaceAgents(ctx, database.SoftDeletePriorWorkspaceAgentsParams{
		WorkspaceID:    wsA,
		CurrentBuildID: a3.buildID,
	})
	require.NoError(t, err)
	assert.False(t, agentDeleted(a3.agentID))

	// Now age wsB: new current build is b2; b1's agent should flip.
	err = db.SoftDeletePriorWorkspaceAgents(ctx, database.SoftDeletePriorWorkspaceAgentsParams{
		WorkspaceID:    wsB,
		CurrentBuildID: b2.buildID,
	})
	require.NoError(t, err)
	assert.True(t, agentDeleted(b1.agentID))
	assert.False(t, agentDeleted(b2.agentID))
}

// TestSoftDeleteWorkspaceAgentsByWorkspaceID verifies the delete-path
// invariant: when a workspace is soft-deleted, every one of its agents
// (across all builds) gets soft-deleted in the same transaction. Agents on
// *other* workspaces, even ones sharing an auth_instance_id, must be
// untouched.
func TestSoftDeleteWorkspaceAgentsByWorkspaceID(t *testing.T) {
	t.Parallel()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	type buildBundle struct {
		workspaceID uuid.UUID
		buildID     uuid.UUID
		agentID     uuid.UUID
	}

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	tpl := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	tplVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{UUID: tpl.ID, Valid: true},
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})

	newBuild := func(t *testing.T, wsID uuid.UUID, buildNumber int32, instanceID string) buildBundle {
		t.Helper()
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
		})
		build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       wsID,
			JobID:             job.ID,
			TemplateVersionID: tplVersion.ID,
			BuildNumber:       buildNumber,
			Transition:        database.WorkspaceTransitionStart,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{JobID: job.ID})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
			ResourceID:     resource.ID,
			AuthInstanceID: sql.NullString{String: instanceID, Valid: true},
		})
		return buildBundle{workspaceID: wsID, buildID: build.ID, agentID: agent.ID}
	}

	agentDeleted := func(id uuid.UUID) bool {
		t.Helper()
		var deleted bool
		err := sqlDB.QueryRowContext(ctx,
			`SELECT deleted FROM workspace_agents WHERE id = $1`, id).Scan(&deleted)
		require.NoError(t, err)
		return deleted
	}

	// wsA: 3 builds (so multiple agents to sweep on delete).
	// wsB: 1 build, same auth_instance_id as wsA (proves scoping).
	wsA := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		TemplateID:     tpl.ID,
		OwnerID:        user.ID,
	}).ID
	wsB := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		TemplateID:     tpl.ID,
		OwnerID:        user.ID,
	}).ID
	instance := "i-shared"

	a1 := newBuild(t, wsA, 1, instance)
	a2 := newBuild(t, wsA, 2, instance)
	a3 := newBuild(t, wsA, 3, instance)
	b1 := newBuild(t, wsB, 1, instance)

	// Sanity: all 4 agents start non-deleted.
	for _, id := range []uuid.UUID{a1.agentID, a2.agentID, a3.agentID, b1.agentID} {
		require.False(t, agentDeleted(id))
	}

	err := db.SoftDeleteWorkspaceAgentsByWorkspaceID(ctx, wsA)
	require.NoError(t, err)

	// All wsA agents flipped; wsB's agent untouched.
	assert.True(t, agentDeleted(a1.agentID), "wsA build 1 agent")
	assert.True(t, agentDeleted(a2.agentID), "wsA build 2 agent")
	assert.True(t, agentDeleted(a3.agentID), "wsA build 3 agent")
	assert.False(t, agentDeleted(b1.agentID), "wsB agent must not be affected")

	// Idempotency: re-running is a no-op.
	err = db.SoftDeleteWorkspaceAgentsByWorkspaceID(ctx, wsA)
	require.NoError(t, err)
	assert.False(t, agentDeleted(b1.agentID))

	// Calling on an empty workspace (no agents) is a no-op and does not error.
	wsEmpty := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		TemplateID:     tpl.ID,
		OwnerID:        user.ID,
	}).ID
	err = db.SoftDeleteWorkspaceAgentsByWorkspaceID(ctx, wsEmpty)
	require.NoError(t, err)
}

// TestSoftDeleteWorkspaceAgentsPurgesContext verifies that both agent
// soft-delete queries hard-delete the agents' pushed context rows
// (workspace_agent_context_snapshots and
// workspace_agent_context_resources). Agents are only ever
// soft-deleted, so without this the context rows would accumulate
// forever.
func TestSoftDeleteWorkspaceAgentsPurgesContext(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	tpl := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	tplVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{UUID: tpl.ID, Valid: true},
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})

	type buildBundle struct {
		buildID uuid.UUID
		agentID uuid.UUID
		agent   database.WorkspaceAgent
	}

	newBuild := func(t *testing.T, wsID uuid.UUID, buildNumber int32) buildBundle {
		t.Helper()
		job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			Type:           database.ProvisionerJobTypeWorkspaceBuild,
		})
		build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
			WorkspaceID:       wsID,
			JobID:             job.ID,
			TemplateVersionID: tplVersion.ID,
			BuildNumber:       buildNumber,
			Transition:        database.WorkspaceTransitionStart,
		})
		resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{JobID: job.ID})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{ResourceID: resource.ID})
		return buildBundle{buildID: build.ID, agentID: agent.ID, agent: agent}
	}

	pushContext := func(t *testing.T, agentID uuid.UUID) {
		t.Helper()
		_, err := db.UpsertWorkspaceAgentContextSnapshot(ctx, database.UpsertWorkspaceAgentContextSnapshotParams{
			WorkspaceAgentID: agentID,
			Version:          1,
			AggregateHash:    []byte{0x01},
			ReceivedAt:       dbtime.Now(),
		})
		require.NoError(t, err)
		_, err = db.UpsertWorkspaceAgentContextResource(ctx, database.UpsertWorkspaceAgentContextResourceParams{
			WorkspaceAgentID: agentID,
			Source:           "/workspace/AGENTS.md",
			BodyKind:         database.WorkspaceAgentContextBodyKindInstructionFile,
			Body:             []byte(`{}`),
			ContentHash:      []byte{0x02},
			SizeBytes:        2,
			Status:           database.WorkspaceAgentContextResourceStatusOk,
			Now:              dbtime.Now(),
		})
		require.NoError(t, err)
	}

	hasContext := func(t *testing.T, agentID uuid.UUID) bool {
		t.Helper()
		_, err := db.GetLatestWorkspaceAgentContextSnapshot(ctx, agentID)
		if errors.Is(err, sql.ErrNoRows) {
			resources, err := db.ListWorkspaceAgentContextResources(ctx, agentID)
			require.NoError(t, err)
			require.Empty(t, resources, "snapshot and resource rows must be deleted together")
			return false
		}
		require.NoError(t, err)
		return true
	}

	wsA := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		TemplateID:     tpl.ID,
		OwnerID:        user.ID,
	}).ID
	wsB := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		TemplateID:     tpl.ID,
		OwnerID:        user.ID,
	}).ID

	a1 := newBuild(t, wsA, 1)
	a2 := newBuild(t, wsA, 2)
	b1 := newBuild(t, wsB, 1)

	pushContext(t, a1.agentID)
	pushContext(t, a2.agentID)
	pushContext(t, b1.agentID)

	// Soft-deleting wsA's prior agents purges a1's context but leaves
	// the current build's agent and other workspaces untouched.
	err := db.SoftDeletePriorWorkspaceAgents(ctx, database.SoftDeletePriorWorkspaceAgentsParams{
		WorkspaceID:    wsA,
		CurrentBuildID: a2.buildID,
	})
	require.NoError(t, err)
	assert.False(t, hasContext(t, a1.agentID), "prior build agent context must be purged")
	assert.True(t, hasContext(t, a2.agentID), "current build agent context must remain")
	assert.True(t, hasContext(t, b1.agentID), "other workspace agent context must remain")

	// Soft-deleting all of wsB's agents purges b1's context.
	err = db.SoftDeleteWorkspaceAgentsByWorkspaceID(ctx, wsB)
	require.NoError(t, err)
	assert.True(t, hasContext(t, a2.agentID), "other workspace agent context must remain")
	assert.False(t, hasContext(t, b1.agentID), "deleted workspace agent context must be purged")

	// Removing a sub-agent mid-build via DeleteWorkspaceSubAgentByID purges
	// only that sub-agent's context. The rebuild-time queries skip
	// already-deleted agents, so this is the sole cleanup opportunity.
	c1 := newBuild(t, wsA, 3)
	subAgent := dbgen.WorkspaceSubAgent(t, db, c1.agent, database.WorkspaceAgent{})
	pushContext(t, c1.agentID)
	pushContext(t, subAgent.ID)

	err = db.DeleteWorkspaceSubAgentByID(ctx, subAgent.ID)
	require.NoError(t, err)
	assert.True(t, hasContext(t, c1.agentID), "parent agent context must remain")
	assert.False(t, hasContext(t, subAgent.ID), "deleted sub-agent context must be purged")
}

func TestAIGatewayKeysTableConstraints(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitMedium)

	preExisting := database.InsertAIGatewayKeyParams{
		ID:           uuid.New(),
		Name:         "name",
		SecretPrefix: "key_test__1",
		HashedSecret: []byte("first-secret"),
	}
	_, err := db.InsertAIGatewayKey(ctx, preExisting)
	require.NoError(t, err)

	tests := []struct {
		name            string
		params          database.InsertAIGatewayKeyParams
		expectUniqueErr database.UniqueConstraint
		expectCheckErr  database.CheckConstraint
	}{
		{
			name:            "duplicate name",
			params:          aiGatewayKeyParams(preExisting.Name, "key_test002"),
			expectUniqueErr: database.UniqueAIGatewayKeysNameIndex,
		},
		{
			name:            "duplicate secret prefix",
			params:          aiGatewayKeyParams("different-key", preExisting.SecretPrefix),
			expectUniqueErr: database.UniqueAIGatewayKeysSecretPrefixIndex,
		},
		{
			name:            "duplicate hashed secret",
			params:          database.InsertAIGatewayKeyParams{ID: uuid.New(), Name: "other-name", SecretPrefix: "key_1234567", HashedSecret: preExisting.HashedSecret},
			expectUniqueErr: database.UniqueAIGatewayKeysHashedSecretIndex,
		},
		{
			name:           "empty name",
			params:         aiGatewayKeyParams("", "key_empty__"),
			expectCheckErr: database.CheckAIGatewayKeysNameCheck,
		},
		{
			name:           "name with trailing dash",
			params:         aiGatewayKeyParams("other-name-", "key_trail__"),
			expectCheckErr: database.CheckAIGatewayKeysNameCheck,
		},
		{
			name:           "name with consecutive dashes",
			params:         aiGatewayKeyParams("other--name", "key_consec_"),
			expectCheckErr: database.CheckAIGatewayKeysNameCheck,
		},
		{
			name:           "name with underscore",
			params:         aiGatewayKeyParams("other_name", "key_undersc"),
			expectCheckErr: database.CheckAIGatewayKeysNameCheck,
		},
		{
			name:           "name with space",
			params:         aiGatewayKeyParams("other name", "key_spacen_"),
			expectCheckErr: database.CheckAIGatewayKeysNameCheck,
		},
		{
			name:           "name with leading dash",
			params:         aiGatewayKeyParams("-other-name", "key_leadng_"),
			expectCheckErr: database.CheckAIGatewayKeysNameCheck,
		},
		{
			name:           "name longer than 64 characters",
			params:         aiGatewayKeyParams(strings.Repeat("a", 65), "key_longna_"),
			expectCheckErr: database.CheckAIGatewayKeysNameCheck,
		},
		{
			name:           "empty secret prefix",
			params:         aiGatewayKeyParams("check-empty-pfx", ""),
			expectCheckErr: database.CheckAIGatewayKeysSecretPrefixCheck,
		},
		{
			name:           "invalid secret prefix length",
			params:         aiGatewayKeyParams("check-short-pfx", "key_short"),
			expectCheckErr: database.CheckAIGatewayKeysSecretPrefixCheck,
		},
		{
			name:           "empty hashed secret",
			params:         database.InsertAIGatewayKeyParams{ID: uuid.New(), Name: "check-empty-hash", SecretPrefix: "key_ehash__", HashedSecret: []byte{}},
			expectCheckErr: database.CheckAIGatewayKeysHashedSecretCheck,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)

			_, err := db.InsertAIGatewayKey(ctx, tc.params)
			require.Error(t, err)
			requireAIGatewayKeysViolation(t, err, tc.expectUniqueErr, tc.expectCheckErr)
		})
	}
}

func TestAIGatewayKeysQueries(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	first := aiGatewayKeyParams("first-key", "key_first__")
	second := aiGatewayKeyParams("second-key", "key_second_")
	second.HashedSecret = []byte("second-secret")

	firstRow, err := db.InsertAIGatewayKey(ctx, first)
	require.NoError(t, err)
	require.Equal(t, first.ID, firstRow.ID)

	require.Equal(t, "first-key", firstRow.Name)
	require.Equal(t, first.SecretPrefix, firstRow.SecretPrefix)

	secondRow, err := db.InsertAIGatewayKey(ctx, second)
	require.NoError(t, err)
	require.Equal(t, second.ID, secondRow.ID)

	require.Equal(t, "second-key", secondRow.Name)
	require.Equal(t, second.SecretPrefix, secondRow.SecretPrefix)

	keys, err := db.ListAIGatewayKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 2)

	requireAIGatewayKeysRow(t, keys[0], first, firstRow.CreatedAt)
	require.False(t, keys[0].LastHeartbeatAt.Valid)
	requireAIGatewayKeysRow(t, keys[1], second, secondRow.CreatedAt)
	require.False(t, keys[1].LastHeartbeatAt.Valid)

	deleted, err := db.DeleteAIGatewayKey(ctx, first.ID)
	require.NoError(t, err)
	require.Equal(t, first.ID, deleted.ID)
	require.Equal(t, first.Name, deleted.Name)
	require.Equal(t, first.SecretPrefix, deleted.SecretPrefix)
	require.Equal(t, firstRow.CreatedAt, deleted.CreatedAt)

	_, err = db.DeleteAIGatewayKey(ctx, first.ID)
	require.ErrorIs(t, err, sql.ErrNoRows)

	keys, err = db.ListAIGatewayKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	requireAIGatewayKeysRow(t, keys[0], second, secondRow.CreatedAt)
}

func TestGetAIGatewayKeyByHashedSecret(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	first := aiGatewayKeyParams("lookup-first", "key_lookup1")
	second := aiGatewayKeyParams("lookup-second", "key_lookup2")

	_, err := db.InsertAIGatewayKey(ctx, first)
	require.NoError(t, err)
	_, err = db.InsertAIGatewayKey(ctx, second)
	require.NoError(t, err)

	key, err := db.GetAIGatewayKeyByHashedSecret(ctx, first.HashedSecret)
	require.NoError(t, err)
	require.Equal(t, first.ID, key.ID)
	require.Equal(t, first.Name, key.Name)
	require.Equal(t, first.SecretPrefix, key.SecretPrefix)
	require.Equal(t, first.HashedSecret, key.HashedSecret)

	key, err = db.GetAIGatewayKeyByHashedSecret(ctx, second.HashedSecret)
	require.NoError(t, err)
	require.Equal(t, second.ID, key.ID)

	// An unknown secret returns no rows
	key, err = db.GetAIGatewayKeyByHashedSecret(ctx, []byte("does-not-exist"))
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Empty(t, key.ID)
}

func TestUpdateAIGatewayKeyLastHeartbeatAt(t *testing.T) {
	t.Parallel()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	params := aiGatewayKeyParams("liveness-key", "key_live___")
	row, err := db.InsertAIGatewayKey(ctx, params)
	require.NoError(t, err)

	// last_heartbeat_at starts NULL until a session records liveness.
	keys, err := db.ListAIGatewayKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.False(t, keys[0].LastHeartbeatAt.Valid)

	rows, err := db.UpdateAIGatewayKeyLastHeartbeatAt(ctx, params.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)

	keys, err = db.ListAIGatewayKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.True(t, keys[0].LastHeartbeatAt.Valid)
	// The database stamps the timestamp, so compare against the row's
	// DB-generated CreatedAt to avoid client clock skew.
	require.False(t, keys[0].LastHeartbeatAt.Time.Before(row.CreatedAt))

	// Updating a key that does not exist is a no-op, not an error.
	rows, err = db.UpdateAIGatewayKeyLastHeartbeatAt(ctx, uuid.New())
	require.NoError(t, err)
	require.EqualValues(t, 0, rows)

	// Set last_heartbeat_at to old time to confirm the update overwrites it with a fresh timestamp.
	staleTime := row.CreatedAt.Add(-time.Hour)
	_, err = sqlDB.ExecContext(ctx, "UPDATE ai_gateway_keys SET last_heartbeat_at = $1 WHERE id = $2", staleTime, params.ID)
	require.NoError(t, err)

	rows, err = db.UpdateAIGatewayKeyLastHeartbeatAt(ctx, params.ID)
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)

	keys, err = db.ListAIGatewayKeys(ctx)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	require.True(t, keys[0].LastHeartbeatAt.Time.After(staleTime))
}

func aiGatewayKeyParams(name string, secretPrefix string) database.InsertAIGatewayKeyParams {
	return database.InsertAIGatewayKeyParams{
		ID:           uuid.New(),
		Name:         name,
		SecretPrefix: secretPrefix,
		HashedSecret: []byte("secret-" + name + "-" + secretPrefix),
	}
}

func requireAIGatewayKeysRow(t *testing.T, listRow database.ListAIGatewayKeysRow, insertParams database.InsertAIGatewayKeyParams, insertCreatedAt time.Time) {
	t.Helper()

	require.Equal(t, insertParams.ID, listRow.ID)
	require.Equal(t, insertParams.Name, listRow.Name)
	require.Equal(t, insertParams.SecretPrefix, listRow.SecretPrefix)
	require.Equal(t, insertCreatedAt, listRow.CreatedAt)
}

func requireAIGatewayKeysViolation(
	t *testing.T,
	err error,
	uniqueConstraint database.UniqueConstraint,
	checkConstraint database.CheckConstraint,
) {
	t.Helper()

	switch {
	case uniqueConstraint != "":
		require.True(t, database.IsUniqueViolation(err, uniqueConstraint), "expected %q unique violation, got %v", uniqueConstraint, err)
	case checkConstraint != "":
		require.True(t, database.IsCheckViolation(err, checkConstraint), "expected %q check violation, got %v", checkConstraint, err)
	default:
		require.FailNow(t, "test case must expect a constraint error")
	}
}

// TestGetActiveUsersAuthorizationRolesParity verifies that the bulk
// GetActiveUsersAuthorizationRoles query returns, for every eligible
// user, the same roles and groups as the per-user
// GetAuthorizationUserRoles query. The two queries encode the implied
// member roles, organization default roles, and group memberships
// independently and must not drift.
func TestGetActiveUsersAuthorizationRolesParity(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	orgA := dbgen.Organization(t, db, database.Organization{})
	orgB := dbgen.Organization(t, db, database.Organization{})

	activeUser := func(seed database.User) database.User {
		seed.Status = database.UserStatusActive
		return dbgen.User(t, db, seed)
	}
	member := func(orgID uuid.UUID, user database.User, roles ...string) {
		dbgen.OrganizationMember(t, db, database.OrganizationMember{
			OrganizationID: orgID,
			UserID:         user.ID,
			Roles:          roles,
		})
	}

	// Site-wide role, zero org memberships.
	owner := activeUser(database.User{RBACRoles: []string{rbac.RoleOwner().Name}})

	// Plain single-org member; effective roles come from the implied
	// member role plus the org's default member roles.
	plain := activeUser(database.User{})
	member(orgA.ID, plain)

	// Explicit org roles across two organizations.
	multiOrg := activeUser(database.User{})
	member(orgA.ID, multiOrg, rbac.RoleOrgAdmin())
	member(orgB.ID, multiOrg)

	// Custom org role.
	customRole, err := db.InsertCustomRole(ctx, database.InsertCustomRoleParams{
		Name:           "parity-role",
		DisplayName:    "Parity Role",
		OrganizationID: uuid.NullUUID{UUID: orgA.ID, Valid: true},
		OrgPermissions: []database.CustomRolePermission{{
			ResourceType: rbac.ResourceWorkspace.Type,
			Action:       policy.ActionCreate,
		}},
	})
	require.NoError(t, err)
	custom := activeUser(database.User{})
	member(orgA.ID, custom, customRole.Name)

	// Group memberships.
	grouped := activeUser(database.User{})
	member(orgA.ID, grouped)
	for range 2 {
		group := dbgen.Group(t, db, database.Group{OrganizationID: orgA.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{
			UserID:  grouped.ID,
			GroupID: group.ID,
		})
	}

	// Excluded from the bulk query: service accounts and non-active
	// users.
	sa := activeUser(database.User{IsServiceAccount: true})
	member(orgA.ID, sa)
	suspended := dbgen.User(t, db, database.User{Status: database.UserStatusSuspended})
	member(orgA.ID, suspended)

	rows, err := db.GetActiveUsersAuthorizationRoles(ctx)
	require.NoError(t, err)

	gotIDs := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		gotIDs = append(gotIDs, row.ID)
	}
	require.ElementsMatch(t, []uuid.UUID{owner.ID, plain.ID, multiOrg.ID, custom.ID, grouped.ID}, gotIDs)

	for _, row := range rows {
		single, err := db.GetAuthorizationUserRoles(ctx, row.ID)
		require.NoError(t, err)
		require.ElementsMatch(t, single.Roles, row.Roles, "roles diverged for user %s", row.ID)
		require.ElementsMatch(t, single.Groups, row.Groups, "groups diverged for user %s", row.ID)
	}
}

func TestOAuth2ProviderScopeNotEmpty(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	// An unrestricted grant is recorded as an explicit sentinel rather than as
	// an absent value, so an insert that fails to carry the negotiated scope
	// forward is rejected instead of silently issuing full access.
	t.Run("Code", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{})

		_, err := db.InsertOAuth2ProviderAppCode(ctx, database.InsertOAuth2ProviderAppCodeParams{
			ID:                  uuid.New(),
			CreatedAt:           dbtime.Now(),
			ExpiresAt:           dbtime.Now().Add(time.Minute),
			SecretPrefix:        []byte("prefix"),
			HashedSecret:        []byte("hashed-secret"),
			AppID:               app.ID,
			UserID:              user.ID,
			ResourceUri:         sql.NullString{},
			CodeChallenge:       sql.NullString{},
			CodeChallengeMethod: sql.NullString{},
			StateHash:           sql.NullString{},
			RedirectUri:         sql.NullString{},
			Scope:               "",
		})
		require.True(t, database.IsCheckViolation(err, database.CheckOauth2ProviderAppCodesScopeNotEmpty),
			"empty scope must be rejected, got %v", err)
	})

	t.Run("Token", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{})
		secret := dbgen.OAuth2ProviderAppSecret(t, db, database.OAuth2ProviderAppSecret{AppID: app.ID})
		key, _ := dbgen.APIKey(t, db, database.APIKey{UserID: user.ID})

		_, err := db.InsertOAuth2ProviderAppToken(ctx, database.InsertOAuth2ProviderAppTokenParams{
			ID:          uuid.New(),
			CreatedAt:   dbtime.Now(),
			ExpiresAt:   dbtime.Now().Add(time.Minute),
			HashPrefix:  []byte("prefix"),
			RefreshHash: []byte("hashed-secret"),
			AppID:       app.ID,
			AppSecretID: uuid.NullUUID{UUID: secret.ID, Valid: true},
			APIKeyID:    key.ID,
			UserID:      user.ID,
			Audience:    sql.NullString{},
			Scope:       "",
		})
		require.True(t, database.IsCheckViolation(err, database.CheckOauth2ProviderAppTokensScopeNotEmpty),
			"empty scope must be rejected, got %v", err)
	})
}

func TestSingleUseDelete(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	// Callers rely on this delete to arbitrate single use, so a delete that
	// removed nothing must report sql.ErrNoRows rather than succeed.
	t.Run("OAuth2ProviderAppCode", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		app := dbgen.OAuth2ProviderApp(t, db, database.OAuth2ProviderApp{})
		code := dbgen.OAuth2ProviderAppCode(t, db, database.OAuth2ProviderAppCode{
			AppID:  app.ID,
			UserID: user.ID,
		})

		deleted, err := db.DeleteOAuth2ProviderAppCodeByID(ctx, code.ID)
		require.NoError(t, err)
		require.Equal(t, code, deleted)

		_, err = db.DeleteOAuth2ProviderAppCodeByID(ctx, code.ID)
		require.ErrorIs(t, err, sql.ErrNoRows)
	})

	t.Run("APIKey", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)

		user := dbgen.User(t, db, database.User{})
		key, _ := dbgen.APIKey(t, db, database.APIKey{UserID: user.ID})

		deleted, err := db.DeleteAPIKeyByIDReturningRow(ctx, key.ID)
		require.NoError(t, err)
		require.Equal(t, key, deleted)

		_, err = db.DeleteAPIKeyByIDReturningRow(ctx, key.ID)
		require.ErrorIs(t, err, sql.ErrNoRows)
	})
}

func TestGetUnpricedAIModels(t *testing.T) {
	t.Parallel()

	// Use fixed dates to keep every case deterministic.
	periodStart := time.Date(2030, time.January, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := periodStart.AddDate(0, 0, 7)
	inPeriod := periodStart.Add(time.Hour)

	type fixture struct {
		ctx context.Context
		db  database.Store
		// anthropic and anthropicDev share a type, so they share site-wide
		// prices.
		anthropic    database.AIProvider
		anthropicDev database.AIProvider
		openaiCompat database.AIProvider
		// Usage is attributed to orgA or orgB through groupA or groupB.
		orgA, orgB     database.Organization
		groupA, groupB database.Group
	}
	type usage struct {
		provider database.AIProvider
		model    string
		// group is the effective group the usage was attributed to, and zero
		// means none.
		group database.Group
		// startedAt is when the interception started, and zero means createdAt.
		startedAt time.Time
		createdAt time.Time
		// inputTokens and outputTokens must be non-zero, since dbgen replaces a
		// zero count with a default.
		inputTokens  int64
		outputTokens int64
		// providerModel is the model the provider reported serving.
		providerModel string
		// pricedModel and cost are the price snapshot taken when the usage was
		// recorded. Both are unset when no price was found.
		pricedModel string
		cost        int64
	}
	recordTokenUsage := func(t *testing.T, f fixture, u usage) {
		t.Helper()
		startedAt := u.startedAt
		if startedAt.IsZero() {
			startedAt = u.createdAt
		}
		interception := dbgen.AIBridgeInterception(t, f.db, database.InsertAIBridgeInterceptionParams{
			InitiatorID:  dbgen.User(t, f.db, database.User{}).ID,
			Provider:     string(u.provider.Type),
			ProviderName: u.provider.Name,
			Model:        u.model,
			StartedAt:    startedAt,
		}, nil)
		dbgen.AIBridgeTokenUsage(t, f.db, database.InsertAIBridgeTokenUsageParams{
			InterceptionID:   interception.ID,
			EffectiveGroupID: uuid.NullUUID{UUID: u.group.ID, Valid: u.group.ID != uuid.Nil},
			InputTokens:      u.inputTokens,
			OutputTokens:     u.outputTokens,
			CreatedAt:        u.createdAt,
			ProviderModel:    sql.NullString{String: u.providerModel, Valid: u.providerModel != ""},
			PricedModel:      sql.NullString{String: u.pricedModel, Valid: u.pricedModel != ""},
			CostMicros:       sql.NullInt64{Int64: u.cost, Valid: u.cost != 0},
		})
	}
	priceSiteWide := func(t *testing.T, f fixture, providerType database.AIProviderType, model string) {
		t.Helper()
		seed, err := json.Marshal([]map[string]any{{
			"provider": providerType, "model": model,
			"input_price": 3_000_000, "output_price": 15_000_000, "cache_read_price": 300_000, "cache_write_price": 3_750_000,
		}})
		require.NoError(t, err)
		require.NoError(t, f.db.UpsertAIModelPrices(f.ctx, database.UpsertAIModelPricesParams{
			Seed:   seed,
			Source: database.AIModelPriceSourceCustom,
		}))
	}
	// configureOrgModel sets an organization config for the model on the
	// provider, priced only when price is set.
	configureOrgModel := func(t *testing.T, f fixture, org database.Organization, provider database.AIProvider, model string, price sql.NullInt64) {
		t.Helper()
		require.NoError(t, f.db.UpsertOrganizationAIProviderModelConfig(f.ctx, database.UpsertOrganizationAIProviderModelConfigParams{
			OrganizationID: org.ID,
			ProviderID:     provider.ID,
			Model:          model,
			InputPrice:     price,
		}))
	}
	orgInputPrice := sql.NullInt64{Int64: 3_000_000, Valid: true}
	unpricedModel := func(provider database.AIProvider, model string, tokens int64) database.GetUnpricedAIModelsRow {
		return database.GetUnpricedAIModelsRow{
			ProviderName:        provider.Name,
			ProviderDisplayName: provider.DisplayName,
			ProviderIcon:        provider.Icon,
			ProviderType:        string(provider.Type),
			Model:               model,
			TokenCount:          tokens,
		}
	}
	// withCount sets the count of every model, since each row carries it.
	withCount := func(count int64, rows ...database.GetUnpricedAIModelsRow) []database.GetUnpricedAIModelsRow {
		for i := range rows {
			rows[i].Count = count
		}
		return rows
	}

	newFixture := func(t *testing.T) fixture {
		db, _ := dbtestutil.NewDB(t)
		orgA := dbgen.Organization(t, db, database.Organization{})
		orgB := dbgen.Organization(t, db, database.Organization{})
		return fixture{
			ctx: testutil.Context(t, testutil.WaitLong),
			db:  db,
			anthropic: dbgen.AIProvider(t, db, database.AIProvider{
				Name: "anthropic-prod", Type: database.AIProviderTypeAnthropic, Icon: "/icon/anthropic.svg",
			}),
			anthropicDev: dbgen.AIProvider(t, db, database.AIProvider{Name: "anthropic-dev", Type: database.AIProviderTypeAnthropic}),
			openaiCompat: dbgen.AIProvider(t, db, database.AIProvider{Name: "self-hosted", Type: database.AIProviderTypeOpenaiCompat}),
			orgA:         orgA,
			orgB:         orgB,
			groupA:       dbgen.Group(t, db, database.Group{OrganizationID: orgA.ID}),
			groupB:       dbgen.Group(t, db, database.Group{OrganizationID: orgB.ID}),
		}
	}
	listUnpricedModels := func(t *testing.T, f fixture, org uuid.NullUUID) []database.GetUnpricedAIModelsRow {
		t.Helper()
		got, err := f.db.GetUnpricedAIModels(f.ctx, database.GetUnpricedAIModelsParams{
			OrganizationID: org,
			PeriodStart:    periodStart,
			PeriodEnd:      periodEnd,
			PriceableProviders: []string{
				string(database.AIProviderTypeAnthropic),
				string(database.AIProviderTypeOpenai),
			},
		})
		require.NoError(t, err)
		return got
	}

	t.Run("AllOrganizations", func(t *testing.T) {
		t.Parallel()

		tests := []struct {
			name  string
			given func(t *testing.T, f fixture)
			want  func(f fixture) []database.GetUnpricedAIModelsRow
		}{
			{
				// Given usage of models without a price on two providers of the
				// same type, then each provider lists its models, most used first.
				name: "UnpricedUsageIsListedPerProviderMostUsedFirst",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", createdAt: inPeriod, inputTokens: 120, outputTokens: 80})
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-b", createdAt: inPeriod, inputTokens: 30, outputTokens: 20})
					recordTokenUsage(t, f, usage{provider: f.anthropicDev, model: "model-a", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(f fixture) []database.GetUnpricedAIModelsRow {
					return withCount(3,
						unpricedModel(f.anthropic, "model-a", 300),
						unpricedModel(f.anthropicDev, "model-a", 100),
						unpricedModel(f.anthropic, "model-b", 50),
					)
				},
			},
			{
				// Given models with the same usage, then they are sorted by
				// provider name, then by model ignoring case.
				name: "TiesSortedByProviderNameThenModel",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "Model-C", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-b", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					recordTokenUsage(t, f, usage{provider: f.anthropicDev, model: "model-a", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(f fixture) []database.GetUnpricedAIModelsRow {
					return withCount(3,
						unpricedModel(f.anthropicDev, "model-a", 100),
						unpricedModel(f.anthropic, "model-b", 100),
						unpricedModel(f.anthropic, "Model-C", 100),
					)
				},
			},
			{
				// Given usage priced when it was recorded, then the model is not
				// listed.
				name: "PricedUsageIsNotListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", createdAt: inPeriod, inputTokens: 60, outputTokens: 40, pricedModel: "model-a", cost: 10})
				},
				want: func(fixture) []database.GetUnpricedAIModelsRow { return nil },
			},
			{
				// Given usage priced through the model reported by the provider,
				// then the requested model is not listed, even though it has no
				// price of its own.
				name: "UsagePricedThroughProviderModelIsNotListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", providerModel: "model-y", createdAt: inPeriod, inputTokens: 60, outputTokens: 40, pricedModel: "model-y", cost: 10})
				},
				want: func(fixture) []database.GetUnpricedAIModelsRow { return nil },
			},
			{
				// Given usage whose price was found but whose cost could not be
				// computed, then the model is not listed, since it is not missing a
				// price.
				name: "UsageWithUncomputableCostIsNotListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", createdAt: inPeriod, inputTokens: 60, outputTokens: 40, pricedModel: "model-a"})
				},
				want: func(fixture) []database.GetUnpricedAIModelsRow { return nil },
			},
			{
				// Given unpriced usage of a model that was priced site-wide since,
				// then the model is not listed.
				name: "ModelPricedSinceIsNotListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					priceSiteWide(t, f, database.AIProviderTypeAnthropic, "model-a")
				},
				want: func(fixture) []database.GetUnpricedAIModelsRow { return nil },
			},
			{
				// Given unpriced usage of a model whose provider model was priced
				// since, then the requested model is still listed, since the
				// provider may not serve that model next time.
				name: "ModelWhoseProviderModelWasPricedSinceIsListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", providerModel: "model-y", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					priceSiteWide(t, f, database.AIProviderTypeAnthropic, "model-y")
				},
				want: func(f fixture) []database.GetUnpricedAIModelsRow {
					return withCount(1, unpricedModel(f.anthropic, "model-x", 100))
				},
			},
			{
				// Given prices that match only the provider type or only the
				// model, then the model is still listed.
				name: "PriceMustMatchProviderTypeAndModel",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					priceSiteWide(t, f, database.AIProviderTypeOpenai, "model-a")
					priceSiteWide(t, f, database.AIProviderTypeAnthropic, "model-b")
				},
				want: func(f fixture) []database.GetUnpricedAIModelsRow {
					return withCount(1, unpricedModel(f.anthropic, "model-a", 100))
				},
			},
			{
				// Given unpriced usage recorded before the period and at its
				// exclusive end, then neither is listed.
				name: "UsageOutsidePeriodIsNotListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", createdAt: periodStart.Add(-time.Second), inputTokens: 60, outputTokens: 40})
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-b", createdAt: periodEnd, inputTokens: 60, outputTokens: 40})
				},
				want: func(fixture) []database.GetUnpricedAIModelsRow { return nil },
			},
			{
				// Given unpriced usage recorded in the period by an interception
				// that started before it, then the model is listed, since the
				// period applies to when the usage was recorded.
				name: "UsageRecordedInPeriodIsListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", startedAt: periodStart.Add(-time.Hour), createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(f fixture) []database.GetUnpricedAIModelsRow {
					return withCount(1, unpricedModel(f.anthropic, "model-a", 100))
				},
			},
			{
				// Given unpriced usage on an openai-compat provider, which cannot be
				// priced, then the model is not listed.
				name: "UnpriceableProviderIsNotListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.openaiCompat, model: "llama-4", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(fixture) []database.GetUnpricedAIModelsRow { return nil },
			},
			{
				// Given unpriced usage on a provider deleted since, then the model
				// is not listed.
				name: "DeletedProviderIsNotListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-a", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					require.NoError(t, f.db.DeleteAIProviderByID(f.ctx, f.anthropic.ID))
				},
				want: func(fixture) []database.GetUnpricedAIModelsRow { return nil },
			},
			{
				// Given an interception without token usage, then its model is not
				// listed, since nothing was used.
				name: "InterceptionWithoutUsageIsNotListed",
				given: func(t *testing.T, f fixture) {
					dbgen.AIBridgeInterception(t, f.db, database.InsertAIBridgeInterceptionParams{
						InitiatorID:  dbgen.User(t, f.db, database.User{}).ID,
						Provider:     string(f.anthropic.Type),
						ProviderName: f.anthropic.Name,
						Model:        "model-a",
						StartedAt:    inPeriod,
					}, nil)
				},
				want: func(fixture) []database.GetUnpricedAIModelsRow { return nil },
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				tc.given(t, f)

				// When listing the unpriced models of the period for every
				// organization.
				got := listUnpricedModels(t, f, uuid.NullUUID{})

				// Then only the expected models are listed.
				require.Equal(t, tc.want(f), got)
			})
		}
	})

	t.Run("OrganizationPrices", func(t *testing.T) {
		t.Parallel()

		// unpricedModelsByScope is the unpriced models listed for every
		// organization, for orgA, and for orgB.
		type unpricedModelsByScope struct {
			all, orgA, orgB []database.GetUnpricedAIModelsRow
		}
		tests := []struct {
			name  string
			given func(t *testing.T, f fixture)
			want  func(f fixture) unpricedModelsByScope
		}{
			{
				// Given unpriced usage in orgA, then it is listed for all organizations and
				// for orgA, but not for orgB.
				name: "UsageIsListedOnlyForItsOrganization",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", group: f.groupA, createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(f fixture) unpricedModelsByScope {
					return unpricedModelsByScope{
						all:  withCount(1, unpricedModel(f.anthropic, "model-x", 100)),
						orgA: withCount(1, unpricedModel(f.anthropic, "model-x", 100)),
						orgB: nil,
					}
				},
			},
			{
				// Given unpriced usage without an effective group, then it is listed only for
				// all organizations.
				name: "UsageWithoutEffectiveGroupIsListedOnlyForAllOrganizations",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(f fixture) unpricedModelsByScope {
					return unpricedModelsByScope{
						all:  withCount(1, unpricedModel(f.anthropic, "model-x", 100)),
						orgA: nil,
						orgB: nil,
					}
				},
			},
			{
				// Given orgA priced the model after using it unpriced, then it is not
				// listed, since it now has a price.
				name: "ModelPricedInOrganizationSinceIsNotListed",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", group: f.groupA, createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					configureOrgModel(t, f, f.orgA, f.anthropic, "model-x", orgInputPrice)
				},
				want: func(f fixture) unpricedModelsByScope {
					return unpricedModelsByScope{
						all:  nil,
						orgA: nil,
						orgB: nil,
					}
				},
			},
			{
				// Given orgA priced the model and orgB did not, and both used it,
				// then it is listed for every organization and orgB only.
				name: "ModelPricedInOneOrganizationIsListedForTheOther",
				given: func(t *testing.T, f fixture) {
					configureOrgModel(t, f, f.orgA, f.anthropic, "model-x", orgInputPrice)
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", group: f.groupA, createdAt: inPeriod, inputTokens: 60, outputTokens: 40, pricedModel: "model-x", cost: 10})
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", group: f.groupB, createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(f fixture) unpricedModelsByScope {
					return unpricedModelsByScope{
						all:  withCount(1, unpricedModel(f.anthropic, "model-x", 100)),
						orgA: nil,
						orgB: withCount(1, unpricedModel(f.anthropic, "model-x", 100)),
					}
				},
			},
			{
				// Given orgA priced the provider model and orgB did not, and the
				// provider served it for both, then the requested model is listed for
				// every organization and orgB only.
				name: "UsagePricedThroughProviderModelInOneOrganizationIsListedForTheOther",
				given: func(t *testing.T, f fixture) {
					configureOrgModel(t, f, f.orgA, f.anthropic, "model-y", orgInputPrice)
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", providerModel: "model-y", group: f.groupA, createdAt: inPeriod, inputTokens: 60, outputTokens: 40, pricedModel: "model-y", cost: 10})
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", providerModel: "model-y", group: f.groupB, createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(f fixture) unpricedModelsByScope {
					return unpricedModelsByScope{
						all:  withCount(1, unpricedModel(f.anthropic, "model-x", 100)),
						orgA: nil,
						orgB: withCount(1, unpricedModel(f.anthropic, "model-x", 100)),
					}
				},
			},
			{
				// Given unpriced usage in both organizations whose provider model was
				// priced site-wide after the usage, then the requested model is still
				// listed for each of them.
				name: "ModelWhoseProviderModelWasPricedSinceIsListedForEachOrganization",
				given: func(t *testing.T, f fixture) {
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", providerModel: "model-y", group: f.groupA, createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", providerModel: "model-y", group: f.groupB, createdAt: inPeriod, inputTokens: 30, outputTokens: 20})
					priceSiteWide(t, f, database.AIProviderTypeAnthropic, "model-y")
				},
				want: func(f fixture) unpricedModelsByScope {
					return unpricedModelsByScope{
						all:  withCount(1, unpricedModel(f.anthropic, "model-x", 150)),
						orgA: withCount(1, unpricedModel(f.anthropic, "model-x", 100)),
						orgB: withCount(1, unpricedModel(f.anthropic, "model-x", 50)),
					}
				},
			},
			{
				// Given orgA priced the model on one provider only, then its usage
				// on the other provider of the same type is still listed.
				name: "OrganizationPriceMustMatchProvider",
				given: func(t *testing.T, f fixture) {
					configureOrgModel(t, f, f.orgA, f.anthropic, "model-x", orgInputPrice)
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", group: f.groupA, createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					recordTokenUsage(t, f, usage{provider: f.anthropicDev, model: "model-x", group: f.groupA, createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
				},
				want: func(f fixture) unpricedModelsByScope {
					return unpricedModelsByScope{
						all:  withCount(1, unpricedModel(f.anthropicDev, "model-x", 100)),
						orgA: withCount(1, unpricedModel(f.anthropicDev, "model-x", 100)),
						orgB: nil,
					}
				},
			},
			{
				// Given orgA configured the model without any price, or priced it
				// and deleted the config since, then it is still listed.
				name: "OrganizationConfigWithoutPriceIsListed",
				given: func(t *testing.T, f fixture) {
					configureOrgModel(t, f, f.orgA, f.anthropic, "model-x", sql.NullInt64{})
					configureOrgModel(t, f, f.orgA, f.anthropic, "model-y", orgInputPrice)
					_, err := f.db.DeleteOrganizationAIProviderModelConfig(f.ctx, database.DeleteOrganizationAIProviderModelConfigParams{
						OrganizationID: f.orgA.ID, ProviderID: f.anthropic.ID, Model: "model-y",
					})
					require.NoError(t, err)
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-x", group: f.groupA, createdAt: inPeriod, inputTokens: 60, outputTokens: 40})
					recordTokenUsage(t, f, usage{provider: f.anthropic, model: "model-y", group: f.groupA, createdAt: inPeriod, inputTokens: 30, outputTokens: 20})
				},
				want: func(f fixture) unpricedModelsByScope {
					return unpricedModelsByScope{
						all:  withCount(2, unpricedModel(f.anthropic, "model-x", 100), unpricedModel(f.anthropic, "model-y", 50)),
						orgA: withCount(2, unpricedModel(f.anthropic, "model-x", 100), unpricedModel(f.anthropic, "model-y", 50)),
						orgB: nil,
					}
				},
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				f := newFixture(t)
				tc.given(t, f)

				// When listing the unpriced models of the period for every
				// organization, for orgA, and for orgB.
				want := tc.want(f)
				for _, scope := range []struct {
					name string
					org  uuid.NullUUID
					want []database.GetUnpricedAIModelsRow
				}{
					{name: "AllOrganizations", want: want.all},
					{name: "OrgA", org: uuid.NullUUID{UUID: f.orgA.ID, Valid: true}, want: want.orgA},
					{name: "OrgB", org: uuid.NullUUID{UUID: f.orgB.ID, Valid: true}, want: want.orgB},
				} {
					got := listUnpricedModels(t, f, scope.org)

					// Then only the expected models are listed.
					require.Equal(t, scope.want, got, scope.name)
				}
			})
		}
	})

	t.Run("Pagination", func(t *testing.T) {
		t.Parallel()
		f := newFixture(t)
		// Given three unpriced models with different token counts.
		for _, u := range []usage{
			{provider: f.anthropic, model: "model-a", createdAt: inPeriod, inputTokens: 300, outputTokens: 300},
			{provider: f.anthropic, model: "model-b", createdAt: inPeriod, inputTokens: 200, outputTokens: 200},
			{provider: f.anthropic, model: "model-c", createdAt: inPeriod, inputTokens: 100, outputTokens: 100},
		} {
			recordTokenUsage(t, f, u)
		}

		tests := []struct {
			name   string
			limit  int32
			offset int32
			want   []database.GetUnpricedAIModelsRow
		}{
			{
				name:  "FirstPage",
				limit: 2,
				want:  withCount(3, unpricedModel(f.anthropic, "model-a", 600), unpricedModel(f.anthropic, "model-b", 400)),
			},
			{
				name:   "LastPage",
				limit:  2,
				offset: 2,
				want:   withCount(3, unpricedModel(f.anthropic, "model-c", 200)),
			},
			{
				name:   "PastLastModel",
				limit:  2,
				offset: 3,
				want:   nil,
			},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				// When listing one page of the models.
				got, err := f.db.GetUnpricedAIModels(testutil.Context(t, testutil.WaitLong), database.GetUnpricedAIModelsParams{
					PeriodStart:        periodStart,
					PeriodEnd:          periodEnd,
					PriceableProviders: []string{string(database.AIProviderTypeAnthropic)},
					LimitOpt:           tc.limit,
					OffsetOpt:          tc.offset,
				})

				// Then only the models on that page are listed, each with the
				// count of every model.
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			})
		}
	})
}

func TestGetAIModelPrices(t *testing.T) {
	t.Parallel()

	// Two anthropic models, and an openai model sharing a name with one of
	// them, so provider and model can be told apart.
	const seed = `[
		{"provider":"anthropic","model":"model-a","input_price":1,"output_price":null,"cache_read_price":null,"cache_write_price":null},
		{"provider":"anthropic","model":"model-b","input_price":2,"output_price":null,"cache_read_price":null,"cache_write_price":null},
		{"provider":"openai","model":"model-a","input_price":3,"output_price":null,"cache_read_price":null,"cache_write_price":null}
	]`

	// A custom price for anthropic/model-a, which the seed above also covers.
	const customSeed = `[{"provider":"anthropic","model":"model-a","input_price":9,"output_price":null,"cache_read_price":null,"cache_write_price":null}]`

	tests := []struct {
		name       string
		customSeed string
		params     database.GetAIModelPricesParams
		want       []string
		wantPrices []int64
	}{
		{
			name:       "NoFilterReturnsEveryPrice",
			params:     database.GetAIModelPricesParams{},
			want:       []string{"anthropic/model-a", "anthropic/model-b", "openai/model-a"},
			wantPrices: []int64{1, 2, 3},
		},
		{
			name:   "ByProvider",
			params: database.GetAIModelPricesParams{Provider: "anthropic"},
			want:   []string{"anthropic/model-a", "anthropic/model-b"},
		},
		{
			name:   "ByModelSpansProviders",
			params: database.GetAIModelPricesParams{Model: "model-a"},
			want:   []string{"anthropic/model-a", "openai/model-a"},
		},
		{
			name:   "ByProviderAndModel",
			params: database.GetAIModelPricesParams{Provider: "anthropic", Model: "model-a"},
			want:   []string{"anthropic/model-a"},
		},
		{
			name:   "UnknownProviderMatchesNothing",
			params: database.GetAIModelPricesParams{Provider: "unknown-provider"},
			want:   nil,
		},
		{
			name:   "MismatchedProviderAndModel",
			params: database.GetAIModelPricesParams{Provider: "openai", Model: "model-b"},
			want:   nil,
		},
		{
			// The anthropic/model-a is reported once, at the custom one.
			name:       "ResolvesToTheCustomPrice",
			customSeed: customSeed,
			params:     database.GetAIModelPricesParams{},
			want:       []string{"anthropic/model-a", "anthropic/model-b", "openai/model-a"},
			wantPrices: []int64{9, 2, 3},
		},
		{
			// anthropic/model-a reports the price book's row, which the
			// unfiltered listing hides.
			name:       "BySourceDefault",
			customSeed: customSeed,
			params:     database.GetAIModelPricesParams{Source: string(database.AIModelPriceSourceDefault)},
			want:       []string{"anthropic/model-a", "anthropic/model-b", "openai/model-a"},
			wantPrices: []int64{1, 2, 3},
		},
		{
			name:       "BySourceCustom",
			customSeed: customSeed,
			params:     database.GetAIModelPricesParams{Source: string(database.AIModelPriceSourceCustom)},
			want:       []string{"anthropic/model-a"},
			wantPrices: []int64{9},
		},
		{
			// anthropic/model-a reports twice, custom ahead of the price book.
			name:       "BySourceAll",
			customSeed: customSeed,
			params: database.GetAIModelPricesParams{
				Provider: "anthropic",
				Model:    "model-a",
				Source:   string(codersdk.AIModelPriceSourceFilterAll),
			},
			want:       []string{"anthropic/model-a", "anthropic/model-a"},
			wantPrices: []int64{9, 1},
		},
		{
			name:       "BySourceAndProvider",
			customSeed: customSeed,
			params: database.GetAIModelPricesParams{
				Provider: "openai",
				Source:   string(database.AIModelPriceSourceCustom),
			},
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			db, _ := dbtestutil.NewDB(t)
			require.NoError(t, db.UpsertAIModelPrices(ctx, database.UpsertAIModelPricesParams{Seed: []byte(seed), Source: database.AIModelPriceSourceDefault}))
			if tt.customSeed != "" {
				require.NoError(t, db.UpsertAIModelPrices(ctx, database.UpsertAIModelPricesParams{Seed: []byte(tt.customSeed), Source: database.AIModelPriceSourceCustom}))
			}

			prices, err := db.GetAIModelPrices(ctx, tt.params)
			require.NoError(t, err)

			got := make([]string, 0, len(prices))
			for _, price := range prices {
				got = append(got, price.Provider+"/"+price.Model)
			}
			if len(tt.want) == 0 {
				require.Empty(t, got)
				return
			}
			require.Equal(t, tt.want, got)

			if tt.wantPrices != nil {
				gotPrices := make([]int64, 0, len(prices))
				for _, price := range prices {
					gotPrices = append(gotPrices, price.InputPrice.Int64)
				}
				require.Equal(t, tt.wantPrices, gotPrices)
			}
		})
	}
}

// aiModelPriceSeed returns a one-element batch for a model price upsert, keyed
// by keys and with only an input price set.
func aiModelPriceSeed(t *testing.T, keys map[string]string, inputPrice int64) json.RawMessage {
	t.Helper()
	elem := map[string]any{
		"input_price":       inputPrice,
		"output_price":      nil,
		"cache_read_price":  nil,
		"cache_write_price": nil,
	}
	for k, v := range keys {
		elem[k] = v
	}
	raw, err := json.Marshal([]any{elem})
	require.NoError(t, err)
	return raw
}

// upsertOrgProviderPrice sets an organization's price for a model on a
// configured provider, with only an input price.
func upsertOrgProviderPrice(ctx context.Context, t *testing.T, db database.Store, orgID, providerID uuid.UUID, model string, inputPrice int64) {
	t.Helper()
	require.NoError(t, db.UpsertOrganizationAIProviderModelConfig(ctx, database.UpsertOrganizationAIProviderModelConfigParams{
		OrganizationID: orgID,
		ProviderID:     providerID,
		Model:          model,
		InputPrice:     sql.NullInt64{Int64: inputPrice, Valid: true},
	}))
}

func TestGetAIModelPriceForProvider(t *testing.T) {
	t.Parallel()

	const model = "model-a"

	// Each kind of price carries its own input price, so the match is
	// identifiable from the price alone.
	const (
		siteDefault      int64 = 1
		siteCustom       int64 = 2
		orgProvider      int64 = 3
		otherOrgProvider int64 = 4
	)

	type kinds struct {
		siteDefault, siteCustom, orgProvider, otherProvider bool
	}
	all := kinds{siteDefault: true, siteCustom: true, orgProvider: true}

	tests := []struct {
		name string
		kinds
		// noOrg looks the price up without organization context.
		noOrg bool
		// otherOrg looks the price up for an organization holding no prices.
		otherOrg  bool
		wantPrice int64
		// wantNone expects no price to match.
		wantNone bool
	}{
		{name: "SiteDefault", kinds: kinds{siteDefault: true}, wantPrice: siteDefault},
		{name: "SiteCustomBeatsSiteDefault", kinds: kinds{siteDefault: true, siteCustom: true}, wantPrice: siteCustom},
		{name: "OrgProviderBeatsAll", kinds: all, wantPrice: orgProvider},
		{name: "OrgProviderWithoutSitePrice", kinds: kinds{orgProvider: true}, wantPrice: orgProvider},
		{name: "NoOrgContextFallsBackToSite", kinds: all, noOrg: true, wantPrice: siteCustom},
		{name: "OtherOrgFallsBackToSite", kinds: all, otherOrg: true, wantPrice: siteCustom},
		// A price for another provider of the same type does not apply.
		{name: "OtherProviderPriceDoesNotApply", kinds: kinds{siteDefault: true, otherProvider: true}, wantPrice: siteDefault},
		{name: "NoPrice", kinds: kinds{otherProvider: true}, wantNone: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			db, _ := dbtestutil.NewDB(t)
			org := dbgen.Organization(t, db, database.Organization{})
			otherOrg := dbgen.Organization(t, db, database.Organization{})
			provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})
			otherProvider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})
			providerType := string(provider.Type)

			if tt.siteDefault {
				require.NoError(t, db.UpsertAIModelPrices(ctx, database.UpsertAIModelPricesParams{
					Seed:   aiModelPriceSeed(t, map[string]string{"provider": providerType, "model": model}, siteDefault),
					Source: database.AIModelPriceSourceDefault,
				}))
			}
			if tt.siteCustom {
				require.NoError(t, db.UpsertAIModelPrices(ctx, database.UpsertAIModelPricesParams{
					Seed:   aiModelPriceSeed(t, map[string]string{"provider": providerType, "model": model}, siteCustom),
					Source: database.AIModelPriceSourceCustom,
				}))
			}
			if tt.orgProvider {
				upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, model, orgProvider)
			}
			if tt.otherProvider {
				upsertOrgProviderPrice(ctx, t, db, org.ID, otherProvider.ID, model, otherOrgProvider)
			}

			orgID := uuid.NullUUID{UUID: org.ID, Valid: true}
			switch {
			case tt.noOrg:
				orgID = uuid.NullUUID{}
			case tt.otherOrg:
				orgID = uuid.NullUUID{UUID: otherOrg.ID, Valid: true}
			}

			got, err := db.GetAIModelPriceForProvider(ctx, database.GetAIModelPriceForProviderParams{
				ProviderType:   providerType,
				Model:          model,
				OrganizationID: orgID,
				ProviderID:     provider.ID,
			})
			if tt.wantNone {
				require.ErrorIs(t, err, sql.ErrNoRows)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.wantPrice, got.InputPrice.Int64)
			require.Equal(t, model, got.Model)
		})
	}
}

// The requested model is preferred over the model reported by the provider
// whatever the kind of price, and organization prices for the reported model
// are still used when the requested model has none.
func TestGetAIModelPriceForProviderProviderModel(t *testing.T) {
	t.Parallel()

	const (
		requested = "model-alias"
		reported  = "model-alias-20260101"
	)

	ctx := testutil.Context(t, testutil.WaitShort)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})
	providerType := string(provider.Type)
	lookup := database.GetAIModelPriceForProviderParams{
		ProviderType:   providerType,
		Model:          requested,
		ProviderModel:  reported,
		OrganizationID: uuid.NullUUID{UUID: org.ID, Valid: true},
		ProviderID:     provider.ID,
	}

	// Only the reported model is priced, by the organization for the provider.
	upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, reported, 4)
	got, err := db.GetAIModelPriceForProvider(ctx, lookup)
	require.NoError(t, err)
	require.Equal(t, reported, got.Model)
	require.Equal(t, int64(4), got.InputPrice.Int64)

	// A price book price for the requested model beats the organization's
	// price for the reported model.
	require.NoError(t, db.UpsertAIModelPrices(ctx, database.UpsertAIModelPricesParams{
		Seed:   aiModelPriceSeed(t, map[string]string{"provider": providerType, "model": requested}, 1),
		Source: database.AIModelPriceSourceDefault,
	}))
	got, err = db.GetAIModelPriceForProvider(ctx, lookup)
	require.NoError(t, err)
	require.Equal(t, requested, got.Model)
	require.Equal(t, int64(1), got.InputPrice.Int64)
}

// An organization price is used as a whole, and an organization config that
// sets no price falls back to the site-wide price.
func TestGetAIModelPriceForProviderOrganizationConfig(t *testing.T) {
	t.Parallel()

	const model = "model-a"

	setup := func(t *testing.T) (context.Context, database.Store, database.GetAIModelPriceForProviderParams) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitShort)
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})

		// The site-wide price sets all four prices.
		seed, err := json.Marshal([]map[string]any{{
			"provider":          string(provider.Type),
			"model":             model,
			"input_price":       1,
			"output_price":      2,
			"cache_read_price":  3,
			"cache_write_price": 4,
		}})
		require.NoError(t, err)
		require.NoError(t, db.UpsertAIModelPrices(ctx, database.UpsertAIModelPricesParams{
			Seed:   seed,
			Source: database.AIModelPriceSourceCustom,
		}))

		return ctx, db, database.GetAIModelPriceForProviderParams{
			ProviderType:   string(provider.Type),
			Model:          model,
			OrganizationID: uuid.NullUUID{UUID: org.ID, Valid: true},
			ProviderID:     provider.ID,
		}
	}

	t.Run("PriceIsUsedWhole", func(t *testing.T) {
		t.Parallel()
		ctx, db, lookup := setup(t)
		upsertOrgProviderPrice(ctx, t, db, lookup.OrganizationID.UUID, lookup.ProviderID, model, 10)

		got, err := db.GetAIModelPriceForProvider(ctx, lookup)
		require.NoError(t, err)
		require.Equal(t, sql.NullInt64{Int64: 10, Valid: true}, got.InputPrice)
		require.False(t, got.OutputPrice.Valid)
		require.False(t, got.CacheReadPrice.Valid)
		require.False(t, got.CacheWritePrice.Valid)
	})

	t.Run("NoPricesFallsBackToSite", func(t *testing.T) {
		t.Parallel()
		ctx, db, lookup := setup(t)
		require.NoError(t, db.UpsertOrganizationAIProviderModelConfig(ctx, database.UpsertOrganizationAIProviderModelConfigParams{
			OrganizationID: lookup.OrganizationID.UUID,
			ProviderID:     lookup.ProviderID,
			Model:          model,
		}))

		got, err := db.GetAIModelPriceForProvider(ctx, lookup)
		require.NoError(t, err)
		require.Equal(t, sql.NullInt64{Int64: 1, Valid: true}, got.InputPrice)
		require.Equal(t, sql.NullInt64{Int64: 2, Valid: true}, got.OutputPrice)
		require.Equal(t, sql.NullInt64{Int64: 3, Valid: true}, got.CacheReadPrice)
		require.Equal(t, sql.NullInt64{Int64: 4, Valid: true}, got.CacheWritePrice)
	})
}

func TestOrganizationAIModelPricesOpenAICompat(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	gateway := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeOpenaiCompat})
	const model = "bedrock/claude-sonnet-4-5"

	// A price for one gateway is matched.
	upsertOrgProviderPrice(ctx, t, db, org.ID, gateway.ID, model, 7)
	got, err := db.GetAIModelPriceForProvider(ctx, database.GetAIModelPriceForProviderParams{
		ProviderType:   string(database.AIProviderTypeOpenaiCompat),
		Model:          model,
		OrganizationID: uuid.NullUUID{UUID: org.ID, Valid: true},
		ProviderID:     gateway.ID,
	})
	require.NoError(t, err)
	require.Equal(t, int64(7), got.InputPrice.Int64)

	// Without organization context the gateway's model stays unpriced.
	_, err = db.GetAIModelPriceForProvider(ctx, database.GetAIModelPriceForProviderParams{
		ProviderType: string(database.AIProviderTypeOpenaiCompat),
		Model:        model,
		ProviderID:   gateway.ID,
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestGetOrganizationAIProviderModelConfig(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})
	otherProvider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})

	upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "model-a", 1)
	upsertOrgProviderPrice(ctx, t, db, otherOrg.ID, provider.ID, "model-a", 2)
	upsertOrgProviderPrice(ctx, t, db, org.ID, otherProvider.ID, "model-a", 3)
	upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "model-b", 4)

	got, err := db.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: org.ID, ProviderID: provider.ID, Model: "model-a",
	})
	require.NoError(t, err)
	require.Equal(t, org.ID, got.OrganizationID)
	require.Equal(t, provider.ID, got.ProviderID)
	require.Equal(t, "model-a", got.Model)
	require.Equal(t, sql.NullInt64{Int64: 1, Valid: true}, got.InputPrice)
	require.False(t, got.OutputPrice.Valid)

	_, err = db.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: org.ID, ProviderID: provider.ID, Model: "model-c",
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestUpsertOrganizationAIProviderModelConfig(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})

	get := func(ctx context.Context, t *testing.T, model string) database.AIModelConfig {
		t.Helper()
		got, err := db.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
			OrganizationID: org.ID, ProviderID: provider.ID, Model: model,
		})
		require.NoError(t, err)
		return got
	}

	t.Run("IdenticalPricesKeepUpdatedAt", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "identical", 1)
		before := get(ctx, t, "identical")

		upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "identical", 1)
		require.Equal(t, before, get(ctx, t, "identical"))
	})

	t.Run("ChangedPricesAdvanceUpdatedAt", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "changed", 1)
		before := get(ctx, t, "changed")

		upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "changed", 2)
		after := get(ctx, t, "changed")
		require.Equal(t, int64(2), after.InputPrice.Int64)
		require.Equal(t, before.CreatedAt, after.CreatedAt)
		require.True(t, after.UpdatedAt.After(before.UpdatedAt), "updated_at must advance")
	})

	t.Run("EmptyModel", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		err := db.UpsertOrganizationAIProviderModelConfig(ctx, database.UpsertOrganizationAIProviderModelConfigParams{
			OrganizationID: org.ID,
			ProviderID:     provider.ID,
			Model:          "",
			InputPrice:     sql.NullInt64{Int64: 1, Valid: true},
		})
		require.True(t, database.IsCheckViolation(err, database.CheckAIModelConfigsModelCheck), "got %v", err)
	})
}

func TestDeleteOrganizationAIProviderModelConfig(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})

	upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "model-a", 1)
	upsertOrgProviderPrice(ctx, t, db, otherOrg.ID, provider.ID, "model-a", 2)
	deletedRow, err := db.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: org.ID, ProviderID: provider.ID, Model: "model-a",
	})
	require.NoError(t, err)

	del := func(orgID uuid.UUID, model string) int64 {
		t.Helper()
		n, err := db.DeleteOrganizationAIProviderModelConfig(ctx, database.DeleteOrganizationAIProviderModelConfigParams{
			OrganizationID: orgID, ProviderID: provider.ID, Model: model,
		})
		require.NoError(t, err)
		return n
	}

	require.EqualValues(t, 1, del(org.ID, "model-a"))
	_, err = db.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: org.ID, ProviderID: provider.ID, Model: "model-a",
	})
	require.ErrorIs(t, err, sql.ErrNoRows)

	// The other organization's price for the same model is untouched.
	_, err = db.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: otherOrg.ID, ProviderID: provider.ID, Model: "model-a",
	})
	require.NoError(t, err)

	// Deleting a price that is already soft deleted matches nothing.
	require.Zero(t, del(org.ID, "model-a"))

	// readRow reads a row by ID, including soft-deleted rows, which the
	// queries under test cannot see.
	readRow := func(id uuid.UUID) (deleted bool, inputPrice int64) {
		t.Helper()
		require.NoError(t, sqlDB.QueryRowContext(ctx,
			`SELECT deleted, input_price FROM ai_model_configs WHERE id = $1`, id,
		).Scan(&deleted, &inputPrice))
		return deleted, inputPrice
	}
	deleted, inputPrice := readRow(deletedRow.ID)
	require.True(t, deleted, "the row must be kept and flagged as deleted")
	require.EqualValues(t, 1, inputPrice)

	// Setting the price again inserts a new live row and leaves the
	// soft-deleted row untouched.
	upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "model-a", 5)
	live, err := db.GetOrganizationAIProviderModelConfig(ctx, database.GetOrganizationAIProviderModelConfigParams{
		OrganizationID: org.ID, ProviderID: provider.ID, Model: "model-a",
	})
	require.NoError(t, err)
	require.NotEqual(t, deletedRow.ID, live.ID)
	require.False(t, live.Deleted)
	require.EqualValues(t, 5, live.InputPrice.Int64)
	deleted, inputPrice = readRow(deletedRow.ID)
	require.True(t, deleted)
	require.EqualValues(t, 1, inputPrice)
}

// Deleting an organization price makes the lookup fall back to the site-wide
// price, which the delete leaves in place.
func TestGetAIModelPriceForProviderAfterDelete(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	provider := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderTypeAnthropic})

	require.NoError(t, db.UpsertAIModelPrices(ctx, database.UpsertAIModelPricesParams{
		Seed:   aiModelPriceSeed(t, map[string]string{"provider": "anthropic", "model": "model-a"}, 1),
		Source: database.AIModelPriceSourceDefault,
	}))
	upsertOrgProviderPrice(ctx, t, db, org.ID, provider.ID, "model-a", 2)

	lookup := func() int64 {
		t.Helper()
		got, err := db.GetAIModelPriceForProvider(ctx, database.GetAIModelPriceForProviderParams{
			ProviderType:   "anthropic",
			Model:          "model-a",
			OrganizationID: uuid.NullUUID{UUID: org.ID, Valid: true},
			ProviderID:     provider.ID,
		})
		require.NoError(t, err)
		return got.InputPrice.Int64
	}
	require.Equal(t, int64(2), lookup())

	n, err := db.DeleteOrganizationAIProviderModelConfig(ctx, database.DeleteOrganizationAIProviderModelConfigParams{
		OrganizationID: org.ID, ProviderID: provider.ID, Model: "model-a",
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	// The site-wide price is untouched.
	require.Equal(t, int64(1), lookup())
}

func TestGetChatSiteConfigValue(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	db, _ := dbtestutil.NewDB(t)

	require.NoError(t, db.UpsertRuntimeConfig(ctx, database.UpsertRuntimeConfigParams{
		Key:   "agents_chat_retention_days",
		Value: "30",
	}))
	require.NoError(t, db.UpsertRuntimeConfig(ctx, database.UpsertRuntimeConfigParams{
		Key:   "agents_unset",
		Value: "not a chat setting",
	}))
	require.NoError(t, db.UpsertRuntimeConfig(ctx, database.UpsertRuntimeConfigParams{
		Key:   "derp_mesh_key",
		Value: "secret",
	}))

	value, err := db.GetChatSiteConfigValue(ctx, "agents_chat_retention_days")
	require.NoError(t, err)
	require.Equal(t, database.GetChatSiteConfigValueRow{Value: "30", Exists: true}, value)

	value, err = db.GetChatSiteConfigValue(ctx, "agents_unset")
	require.NoError(t, err)
	require.Equal(t, database.GetChatSiteConfigValueRow{}, value)

	value, err = db.GetChatSiteConfigValue(ctx, "derp_mesh_key")
	require.NoError(t, err)
	require.Equal(t, database.GetChatSiteConfigValueRow{}, value)
}

func TestSessionCountsAttributeByFamily(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	ctx := context.Background()

	for _, counts := range []map[string]int64{
		{"cursor": 2},
		{"zed": 1},
		{"some_new_ide": 5},
	} {
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			TemplateID:                uuid.New(),
			UserID:                    uuid.New(),
			AgentID:                   uuid.New(),
			ConnectionCount:           1,
			ConnectionMedianLatencyMS: 1,
			Usage:                     true,
			SessionCounts:             dbgen.SessionCounts(t, counts),
		})
	}

	// A VS Code fork counts as VS Code, and Zed counts as SSH.
	stats, err := db.GetDeploymentWorkspaceAgentStats(ctx, dbtime.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.Equal(t, int64(2), sessionFamilyCounts(t, stats.SessionCounts)["vscode"])
	require.Equal(t, int64(1), sessionFamilyCounts(t, stats.SessionCounts)["ssh"])
	require.Zero(t, sessionFamilyCounts(t, stats.SessionCounts)["jetbrains"])
	require.Zero(t, sessionFamilyCounts(t, stats.SessionCounts)["reconnecting_pty"])
}

// The rollup stores the app name the agent reported, whether or not the
// registry knows it. Callers group the names into families.
func TestUpsertTemplateUsageStatsStoresReportedAppNames(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	ctx := context.Background()

	cursorTemplate := uuid.New()
	zedTemplate := uuid.New()
	unknownTemplate := uuid.New()
	// Stats must land in a bucket the rollup has already closed, and only rows
	// reporting a connection are rolled up.
	createdAt := dbtime.Now().Add(-time.Hour)
	for _, tc := range []struct {
		templateID uuid.UUID
		counts     map[string]int64
	}{
		{cursorTemplate, map[string]int64{"cursor": 2}},
		{zedTemplate, map[string]int64{"zed": 1}},
		{unknownTemplate, map[string]int64{"some_new_ide": 5}},
	} {
		dbgen.WorkspaceAgentStat(t, db, database.WorkspaceAgentStat{
			CreatedAt:                 createdAt,
			TemplateID:                tc.templateID,
			UserID:                    uuid.New(),
			AgentID:                   uuid.New(),
			ConnectionCount:           1,
			ConnectionMedianLatencyMS: 1,
			Usage:                     true,
			SessionCounts:             dbgen.SessionCounts(t, tc.counts),
		})
	}

	require.NoError(t, db.UpsertTemplateUsageStats(ctx))

	stats, err := db.GetTemplateUsageStats(ctx, database.GetTemplateUsageStatsParams{
		StartTime: createdAt.Add(-time.Hour),
		EndTime:   dbtime.Now().Add(time.Hour),
	})
	require.NoError(t, err)

	byTemplate := make(map[uuid.UUID]database.TemplateUsageStat, len(stats))
	for _, row := range stats {
		byTemplate[row.TemplateID] = row
	}

	cursor, ok := byTemplate[cursorTemplate]
	require.True(t, ok, "a VS Code fork must be rolled up")
	require.Equal(t, int16(1), cursor.UsageMins)
	require.Equal(t, map[string]int64{"cursor": 1}, sessionUsageMins(ctx, t, sqlDB, cursor.StartTime, cursor.UserID, cursorTemplate))

	zed, ok := byTemplate[zedTemplate]
	require.True(t, ok, "an SSH-speaking editor must be rolled up")
	require.Equal(t, int16(1), zed.UsageMins)
	require.Equal(t, map[string]int64{"zed": 1}, sessionUsageMins(ctx, t, sqlDB, zed.StartTime, zed.UserID, zedTemplate))

	// An app the registry does not know is still activity, and keeps the name
	// the agent reported so a later registry entry can attribute it.
	unknown, ok := byTemplate[unknownTemplate]
	require.True(t, ok, "a session with no family must still appear as usage")
	require.Equal(t, int16(1), unknown.UsageMins)
	require.Equal(t, map[string]int64{"some_new_ide": 1}, sessionUsageMins(ctx, t, sqlDB, unknown.StartTime, unknown.UserID, unknownTemplate))
}

func sessionFamilyCounts(t *testing.T, data json.RawMessage) map[codersdk.AppFamilyName]int64 {
	t.Helper()
	counts, err := codersdk.DecodeAppMap[int64](data)
	require.NoError(t, err)
	return codersdk.SumByFamily(counts)
}

func TestUpdateUserEmail(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.SkipNow()
	}

	sqlDB := testSQLDB(t)
	err := migrations.Up(sqlDB)
	require.NoError(t, err)
	db := database.New(sqlDB)
	ctx := context.Background()

	// SQL-specific: the WHERE clause matches old_email case-insensitively.
	t.Run("MatchesCaseInsensitively", func(t *testing.T) {
		t.Parallel()
		origEmail := "CaseSensitive" + testutil.GetRandomName(t) + "@example.com"
		user := dbgen.User(t, db, database.User{Email: origEmail})
		updated, err := db.UpdateUserEmail(ctx, database.UpdateUserEmailParams{
			OldEmail:  strings.ToLower(origEmail),
			NewEmail:  "newcase" + testutil.GetRandomName(t) + "@example.com",
			UpdatedAt: dbtime.Now(),
		})
		require.NoError(t, err)
		require.Equal(t, user.ID, updated.ID, "should match the same user case-insensitively")
	})

	// SQL-specific: the WHERE clause excludes soft-deleted users.
	t.Run("DoesNotMatchDeletedUsers", func(t *testing.T) {
		t.Parallel()
		user := dbgen.User(t, db, database.User{})
		err := db.UpdateUserDeletedByID(ctx, user.ID)
		require.NoError(t, err)

		_, err = db.UpdateUserEmail(ctx, database.UpdateUserEmailParams{
			OldEmail:  user.Email,
			NewEmail:  "shouldfail@example.com",
			UpdatedAt: dbtime.Now(),
		})
		require.ErrorIs(t, err, sql.ErrNoRows)
	})

	// SQL-specific: new_email is stored verbatim (no lower-casing on write).
	t.Run("PreservesNewEmailCasing", func(t *testing.T) {
		t.Parallel()
		user := dbgen.User(t, db, database.User{})
		mixedCase := "Mixed.Case." + testutil.GetRandomName(t) + "@Example.COM"
		updated, err := db.UpdateUserEmail(ctx, database.UpdateUserEmailParams{
			OldEmail:  user.Email,
			NewEmail:  mixedCase,
			UpdatedAt: dbtime.Now(),
		})
		require.NoError(t, err)
		require.Equal(t, mixedCase, updated.Email, "new email casing must be preserved exactly")
	})

	// SQL-specific: the unique index name is users_email_lower_idx and the
	// constraint fires on a case-variant collision.
	t.Run("RejectsUniqueEmailCollision", func(t *testing.T) {
		t.Parallel()
		user1 := dbgen.User(t, db, database.User{})
		user2 := dbgen.User(t, db, database.User{})
		_, err := db.UpdateUserEmail(ctx, database.UpdateUserEmailParams{
			OldEmail:  user1.Email,
			NewEmail:  strings.ToUpper(user2.Email),
			UpdatedAt: dbtime.Now(),
		})
		require.True(t, database.IsUniqueViolation(err, database.UniqueUsersEmailLowerIndex),
			"expected unique_violation on users_email_lower_idx, got: %v", err)
	})
}

func TestOrganizationAISpendOverviewQueries(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)

	start := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 0, 3)

	org := dbgen.Organization(t, db, database.Organization{})
	alpha := dbgen.Group(t, db, database.Group{OrganizationID: org.ID, Name: "alpha", DisplayName: "Alpha"})
	beta := dbgen.Group(t, db, database.Group{OrganizationID: org.ID, Name: "beta"})
	gamma := dbgen.Group(t, db, database.Group{OrganizationID: org.ID, Name: "Gamma"})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	otherGroup := dbgen.Group(t, db, database.Group{OrganizationID: otherOrg.ID})

	alice := dbgen.User(t, db, database.User{Username: "alice", Name: "Alice Liddell", AvatarURL: "https://example.com/alice.png"})
	bob := dbgen.User(t, db, database.User{Username: "bob"})
	carol := dbgen.User(t, db, database.User{Username: "carol"})
	dave := dbgen.User(t, db, database.User{Username: "dave"})

	ctx := testutil.Context(t, testutil.WaitLong)
	for _, s := range []struct {
		user  database.User
		group database.Group
		day   time.Time
		spend int64
	}{
		// alice: 400 split across two groups.
		{user: alice, group: alpha, day: start, spend: 100},
		{user: alice, group: beta, day: start.AddDate(0, 0, 1), spend: 300},
		// bob ties with alice and sorts after her by username.
		{user: bob, group: alpha, day: start, spend: 400},
		// carol spends the least, on the last day in the window, split evenly
		// so her groups tie.
		{user: carol, group: gamma, day: start.AddDate(0, 0, 2), spend: 50},
		{user: carol, group: alpha, day: start.AddDate(0, 0, 2), spend: 50},
		// Excluded: without spend.
		{user: dave, group: alpha, day: start, spend: 0},
		// Excluded: before the window.
		{user: bob, group: alpha, day: start.AddDate(0, 0, -1), spend: 99_999},
		// Excluded: at the exclusive end.
		{user: bob, group: alpha, day: end, spend: 99_999},
		// Excluded: attributed to another organization.
		{user: bob, group: otherGroup, day: start, spend: 99_999},
	} {
		_, err := db.IncrementUserAIDailySpend(ctx, database.IncrementUserAIDailySpendParams{
			UserID: s.user.ID, EffectiveGroupID: s.group.ID, Day: s.day, CostMicros: s.spend,
		})
		require.NoError(t, err)
	}

	t.Run("GetOrganizationAISpendPerDay", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name           string
			organizationID uuid.UUID
			periodEnd      time.Time
			want           []int64
		}{
			{
				// Day 1: alice 100 and bob 400. Day 2: alice 300. Day 3: carol 100.
				name:           "Organization",
				organizationID: org.ID,
				periodEnd:      end,
				want:           []int64{500, 300, 100},
			},
			{
				// The other organization only has bob's 99_999 on day 1, so
				// day 2 is zero.
				name:           "OtherOrganization",
				organizationID: otherOrg.ID,
				periodEnd:      start.AddDate(0, 0, 2),
				want:           []int64{99_999, 0},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				got, err := db.GetOrganizationAISpendPerDay(ctx, database.GetOrganizationAISpendPerDayParams{
					OrganizationID: tc.organizationID, PeriodStart: start, PeriodEnd: tc.periodEnd,
				})
				require.NoError(t, err)
				require.Len(t, got, len(tc.want))
				for i, d := range got {
					require.True(t, d.Day.Equal(start.AddDate(0, 0, i)), "day %d = %s", i, d.Day)
					require.Equal(t, tc.want[i], d.SpendMicros, "day %d", i)
				}
			})
		}
	})

	t.Run("GetOrganizationAISpendTotals", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			periodStart time.Time
			periodEnd   time.Time
			want        database.GetOrganizationAISpendTotalsRow
		}{
			{
				// alice 400, bob 400 and carol 100: 3 users, 900 in total, and
				// a median of 400.
				name:        "WithSpend",
				periodStart: start,
				periodEnd:   end,
				want:        database.GetOrganizationAISpendTotalsRow{UserCount: 3, SpendMicros: 900, MedianSpendMicros: 400},
			},
			{
				// No spend after the window, so every total is zero.
				name:        "WithoutSpend",
				periodStart: end.AddDate(0, 0, 1),
				periodEnd:   end.AddDate(0, 0, 2),
				want:        database.GetOrganizationAISpendTotalsRow{},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				got, err := db.GetOrganizationAISpendTotals(ctx, database.GetOrganizationAISpendTotalsParams{
					OrganizationID: org.ID, PeriodStart: tc.periodStart, PeriodEnd: tc.periodEnd,
				})
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("ListOrganizationAISpendPerUser", func(t *testing.T) {
		t.Parallel()
		userGroupSpend := func(user database.User, userSpend int64, group database.Group, groupSpend int64) database.ListOrganizationAISpendPerUserRow {
			return database.ListOrganizationAISpendPerUserRow{
				UserID: user.ID, Username: user.Username, Name: user.Name, AvatarURL: user.AvatarURL, SpendMicros: userSpend,
				GroupID: group.ID, GroupName: group.Name, GroupDisplayName: group.DisplayName, GroupSpendMicros: groupSpend,
			}
		}
		for _, tc := range []struct {
			name   string
			limit  int32
			offset int32
			want   []database.ListOrganizationAISpendPerUserRow
		}{
			{
				// alice and bob tie at 400 and sort by username, then carol at
				// 100. alice's rows are ordered by group spend: beta 300, then
				// alpha 100. carol's groups tie and sort by name, ignoring case:
				// alpha, then Gamma.
				name: "AllUsers",
				want: []database.ListOrganizationAISpendPerUserRow{
					userGroupSpend(alice, 400, beta, 300),
					userGroupSpend(alice, 400, alpha, 100),
					userGroupSpend(bob, 400, alpha, 400),
					userGroupSpend(carol, 100, alpha, 50),
					userGroupSpend(carol, 100, gamma, 50),
				},
			},
			{
				// The offset and limit count users, not groups: offset 1 skips
				// both of alice's rows, and limit 1 returns only bob.
				name:   "Pagination",
				limit:  1,
				offset: 1,
				want:   []database.ListOrganizationAISpendPerUserRow{userGroupSpend(bob, 400, alpha, 400)},
			},
			{
				// Offset 3 skips alice, bob and carol, the only users with
				// spend, so the page is empty.
				name:   "PaginationPastLastUser",
				limit:  1,
				offset: 3,
				want:   nil,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				got, err := db.ListOrganizationAISpendPerUser(ctx, database.ListOrganizationAISpendPerUserParams{
					OrganizationID: org.ID, PeriodStart: start, PeriodEnd: end, LimitOpt: tc.limit, OffsetOpt: tc.offset,
				})
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			})
		}
	})
}

func TestListOrganizationAISpendUsers(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)

	periodStart := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := periodStart.Add(24 * time.Hour)

	org := dbgen.Organization(t, db, database.Organization{})
	firstGroup := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
	secondGroup := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	otherOrgGroup := dbgen.Group(t, db, database.Group{OrganizationID: otherOrg.ID})

	alice := dbgen.User(t, db, database.User{Username: "alice", Name: "Alice Liddell", AvatarURL: "https://example.com/alice.png"})
	bob := dbgen.User(t, db, database.User{Username: "bob", Name: "Bob Builder"})
	carol := dbgen.User(t, db, database.User{Username: "carol", Name: "Carol Idle"})
	// Deleted users keep their historical spend, matching the CSV export.
	dave := dbgen.User(t, db, database.User{Username: "dave", Deleted: true})

	// anthropic-prod was deleted and its name reused, so the live provider
	// wins. openai-prod is deleted. legacy-prod was never configured.
	setupCtx := testutil.Context(t, testutil.WaitLong)
	replacedAnthropic := dbgen.AIProvider(t, db, database.AIProvider{
		Name: "anthropic-prod", Type: database.AIProviderTypeAnthropic,
		DisplayName: sql.NullString{String: "Old Anthropic", Valid: true}, Icon: "/icon/old.svg",
	})
	require.NoError(t, db.DeleteAIProviderByID(setupCtx, replacedAnthropic.ID))
	dbgen.AIProvider(t, db, database.AIProvider{
		Name: "anthropic-prod", Type: database.AIProviderTypeAnthropic,
		DisplayName: sql.NullString{String: "Anthropic", Valid: true}, Icon: "/icon/claude.svg",
	})
	deletedOpenAI := dbgen.AIProvider(t, db, database.AIProvider{
		Name: "openai-prod", Type: database.AIProviderTypeOpenai,
		DisplayName: sql.NullString{String: "OpenAI", Valid: true}, Icon: "/icon/openai.svg",
	})
	require.NoError(t, db.DeleteAIProviderByID(setupCtx, deletedOpenAI.ID))

	// tokenUsage is one token usage record and the interception it belongs
	// to. The interception starts when the usage is recorded unless
	// interceptionStartedAt says otherwise.
	type tokenUsage struct {
		user                  database.User
		effectiveGroupID      uuid.NullUUID
		recordedAt            time.Time
		interceptionStartedAt time.Time
		providerName          string
		model                 string
		client                sql.NullString
		costMicros            sql.NullInt64
	}
	pricedCost := func(costMicros int64) sql.NullInt64 { return sql.NullInt64{Int64: costMicros, Valid: true} }
	inFirstGroup := uuid.NullUUID{UUID: firstGroup.ID, Valid: true}
	inSecondGroup := uuid.NullUUID{UUID: secondGroup.ID, Valid: true}
	inOtherOrgGroup := uuid.NullUUID{UUID: otherOrgGroup.ID, Valid: true}
	fromVSCode := sql.NullString{String: "vscode", Valid: true}
	fromCursor := sql.NullString{String: "cursor", Valid: true}
	for _, seed := range []tokenUsage{
		// alice: 1500 priced, plus unpriced usage of gpt-4o through two
		// providers and of o3 from two hours in.
		{user: alice, effectiveGroupID: inFirstGroup, recordedAt: periodStart, providerName: "anthropic-prod", model: "claude", client: fromVSCode, costMicros: pricedCost(1000)},
		{user: alice, effectiveGroupID: inSecondGroup, recordedAt: periodStart.Add(time.Hour), providerName: "openai-prod", model: "gpt-4", costMicros: pricedCost(500)},
		{user: alice, effectiveGroupID: inFirstGroup, recordedAt: periodStart.Add(2 * time.Hour), providerName: "openai-prod", model: "gpt-4o"},
		{user: alice, effectiveGroupID: inFirstGroup, recordedAt: periodStart.Add(2 * time.Hour), providerName: "anthropic-prod", model: "gpt-4o", client: fromVSCode},
		{user: alice, effectiveGroupID: inFirstGroup, recordedAt: periodStart.Add(2 * time.Hour), providerName: "openai-prod", model: "o3"},
		// bob: the most expensive user.
		{user: bob, effectiveGroupID: inFirstGroup, recordedAt: periodStart.Add(time.Hour), providerName: "anthropic-prod", model: "claude", client: fromCursor, costMicros: pricedCost(3000)},
		// carol ties with alice on cost and sorts after her by username.
		{user: carol, effectiveGroupID: inFirstGroup, recordedAt: periodStart.Add(time.Hour), providerName: "anthropic-prod", model: "claude", client: fromCursor, costMicros: pricedCost(1500)},
		// dave spent through a provider that was never configured.
		{user: dave, effectiveGroupID: inFirstGroup, recordedAt: periodStart.Add(time.Hour), providerName: "legacy-prod", model: "claude", costMicros: pricedCost(100)},
		// Excluded: before the period, at the exclusive end, without an
		// effective group, and attributed to another organization.
		{user: bob, effectiveGroupID: inFirstGroup, recordedAt: periodStart.Add(-time.Second), providerName: "anthropic-prod", model: "claude", costMicros: pricedCost(99_999)},
		{user: bob, effectiveGroupID: inFirstGroup, recordedAt: periodEnd, providerName: "anthropic-prod", model: "claude", costMicros: pricedCost(99_999)},
		{user: bob, recordedAt: periodStart.Add(time.Hour), providerName: "anthropic-prod", model: "claude", costMicros: pricedCost(99_999)},
		{user: bob, effectiveGroupID: inOtherOrgGroup, recordedAt: periodStart.Add(time.Hour), providerName: "anthropic-prod", model: "claude", costMicros: pricedCost(99_999)},
		// Excluded: the interception started inside the period but its token
		// usage was recorded after it, and the period applies to the usage.
		{user: carol, effectiveGroupID: inFirstGroup, recordedAt: periodEnd.Add(time.Hour), interceptionStartedAt: periodStart.Add(time.Hour), providerName: "anthropic-prod", model: "claude", client: fromCursor, costMicros: pricedCost(700)},
	} {
		interceptionStartedAt := seed.interceptionStartedAt
		if interceptionStartedAt.IsZero() {
			interceptionStartedAt = seed.recordedAt
		}
		interception := dbgen.AIBridgeInterception(t, db, database.InsertAIBridgeInterceptionParams{
			InitiatorID: seed.user.ID, Provider: strings.TrimSuffix(seed.providerName, "-prod"), ProviderName: seed.providerName, Model: seed.model, StartedAt: interceptionStartedAt, Client: seed.client,
		}, nil)
		dbgen.AIBridgeTokenUsage(t, db, database.InsertAIBridgeTokenUsageParams{
			InterceptionID: interception.ID, CreatedAt: seed.recordedAt, EffectiveGroupID: seed.effectiveGroupID, CostMicros: seed.costMicros,
		})
	}

	// itemSpend is a user's spend through one provider, model, or client.
	type itemSpend struct {
		name             string
		costMicros       int64
		hasUnpricedUsage bool
	}
	type userSpend struct {
		userID        uuid.UUID
		costMicros    int64
		providerSpend []itemSpend
		modelSpend    []itemSpend
		clientSpend   []itemSpend
	}
	type spendReport struct {
		count                 int64
		totalCostMicros       int64
		totalHasUnpricedUsage bool
		users                 []userSpend
	}
	// toSpendReport groups the rows by user, keeping their order, so each
	// case reads like the report the endpoint returns.
	toSpendReport := func(rows []database.ListOrganizationAISpendUsersRow) spendReport {
		var report spendReport
		for _, row := range rows {
			report.count = row.Count
			report.totalCostMicros = row.TotalCostMicros
			report.totalHasUnpricedUsage = row.TotalHasUnpricedUsage
			if len(report.users) == 0 || report.users[len(report.users)-1].userID != row.UserID {
				report.users = append(report.users, userSpend{
					userID:     row.UserID,
					costMicros: row.CostMicros,
				})
			}
			user := &report.users[len(report.users)-1]
			item := itemSpend{
				name:             row.DimensionName,
				costMicros:       row.DimensionCostMicros,
				hasUnpricedUsage: row.DimensionHasUnpricedUsage,
			}
			switch row.Dimension {
			case "provider":
				user.providerSpend = append(user.providerSpend, item)
			case "model":
				user.modelSpend = append(user.modelSpend, item)
			case "client":
				user.clientSpend = append(user.clientSpend, item)
			}
		}
		return report
	}
	// spendThroughOneOfEach is a user who spent through a single provider,
	// model, and client, all of it priced.
	spendThroughOneOfEach := func(user database.User, providerName, model, client string, costMicros int64) userSpend {
		return userSpend{
			userID:        user.ID,
			costMicros:    costMicros,
			providerSpend: []itemSpend{{name: providerName, costMicros: costMicros}},
			modelSpend:    []itemSpend{{name: model, costMicros: costMicros}},
			clientSpend:   []itemSpend{{name: client, costMicros: costMicros}},
		}
	}
	aliceSpend := userSpend{
		userID: alice.ID, costMicros: 1500,
		providerSpend: []itemSpend{{name: "anthropic-prod", costMicros: 1000, hasUnpricedUsage: true}, {name: "openai-prod", costMicros: 500, hasUnpricedUsage: true}},
		modelSpend:    []itemSpend{{name: "claude", costMicros: 1000}, {name: "gpt-4", costMicros: 500}, {name: "gpt-4o", hasUnpricedUsage: true}, {name: "o3", hasUnpricedUsage: true}},
		clientSpend:   []itemSpend{{name: "vscode", costMicros: 1000, hasUnpricedUsage: true}, {name: "Unknown", costMicros: 500, hasUnpricedUsage: true}},
	}
	aliceOpenAISpend := userSpend{
		userID: alice.ID, costMicros: 500,
		providerSpend: []itemSpend{{name: "openai-prod", costMicros: 500, hasUnpricedUsage: true}},
		modelSpend:    []itemSpend{{name: "gpt-4", costMicros: 500}, {name: "gpt-4o", hasUnpricedUsage: true}, {name: "o3", hasUnpricedUsage: true}},
		clientSpend:   []itemSpend{{name: "Unknown", costMicros: 500, hasUnpricedUsage: true}},
	}
	aliceClaudeSpend := spendThroughOneOfEach(alice, "anthropic-prod", "claude", "vscode", 1000)
	bobSpend := spendThroughOneOfEach(bob, "anthropic-prod", "claude", "cursor", 3000)
	carolSpend := spendThroughOneOfEach(carol, "anthropic-prod", "claude", "cursor", 1500)
	daveSpend := spendThroughOneOfEach(dave, "legacy-prod", "claude", "Unknown", 100)
	baseParams := database.ListOrganizationAISpendUsersParams{OrganizationID: org.ID, PeriodStart: periodStart, PeriodEnd: periodEnd}

	t.Run("AllUsers", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		rows, err := db.ListOrganizationAISpendUsers(ctx, baseParams)
		require.NoError(t, err)
		require.Equal(t, spendReport{
			count: 4, totalCostMicros: 6100, totalHasUnpricedUsage: true,
			users: []userSpend{bobSpend, aliceSpend, carolSpend, daveSpend},
		}, toSpendReport(rows))
	})

	t.Run("Pagination", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		params := baseParams
		params.LimitOpt = 2
		rows, err := db.ListOrganizationAISpendUsers(ctx, params)
		require.NoError(t, err)
		// Count and totals cover every matching user, not only the page.
		require.Equal(t, spendReport{
			count: 4, totalCostMicros: 6100, totalHasUnpricedUsage: true,
			users: []userSpend{bobSpend, aliceSpend},
		}, toSpendReport(rows))

		params.OffsetOpt = 2
		rows, err = db.ListOrganizationAISpendUsers(ctx, params)
		require.NoError(t, err)
		require.Equal(t, spendReport{
			count: 4, totalCostMicros: 6100, totalHasUnpricedUsage: true,
			users: []userSpend{carolSpend, daveSpend},
		}, toSpendReport(rows))

		params.OffsetOpt = 4
		rows, err = db.ListOrganizationAISpendUsers(ctx, params)
		require.NoError(t, err)
		require.Empty(t, rows)
	})

	t.Run("Filters", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name   string
			filter func(*database.ListOrganizationAISpendUsersParams)
			want   spendReport
		}{
			{
				name: "UserIDs",
				filter: func(params *database.ListOrganizationAISpendUsersParams) {
					params.UserIds = []uuid.UUID{carol.ID, dave.ID}
				},
				want: spendReport{count: 2, totalCostMicros: 1600, users: []userSpend{carolSpend, daveSpend}},
			},
			{
				// Only alice's gpt-4 usage is attributed to the second group.
				name:   "GroupID",
				filter: func(params *database.ListOrganizationAISpendUsersParams) { params.GroupID = secondGroup.ID },
				want:   spendReport{count: 1, totalCostMicros: 500, users: []userSpend{spendThroughOneOfEach(alice, "openai-prod", "gpt-4", "Unknown", 500)}},
			},
			{
				// A group of another organization matches no usage in this one.
				name:   "OtherOrganizationGroup",
				filter: func(params *database.ListOrganizationAISpendUsersParams) { params.GroupID = otherOrgGroup.ID },
				want:   spendReport{},
			},
			{
				name:   "ProviderName",
				filter: func(params *database.ListOrganizationAISpendUsersParams) { params.ProviderName = "openai-prod" },
				want:   spendReport{count: 1, totalCostMicros: 500, totalHasUnpricedUsage: true, users: []userSpend{aliceOpenAISpend}},
			},
			{
				name:   "Model",
				filter: func(params *database.ListOrganizationAISpendUsersParams) { params.Model = "claude" },
				want:   spendReport{count: 4, totalCostMicros: 5600, users: []userSpend{bobSpend, carolSpend, aliceClaudeSpend, daveSpend}},
			},
			{
				name:   "Client",
				filter: func(params *database.ListOrganizationAISpendUsersParams) { params.Client = "cursor" },
				want:   spendReport{count: 2, totalCostMicros: 4500, users: []userSpend{bobSpend, carolSpend}},
			},
			{
				// A missing client is reported as Unknown, like the sessions list.
				name:   "UnknownClient",
				filter: func(params *database.ListOrganizationAISpendUsersParams) { params.Client = "Unknown" },
				want:   spendReport{count: 2, totalCostMicros: 600, totalHasUnpricedUsage: true, users: []userSpend{aliceOpenAISpend, daveSpend}},
			},
			{
				name: "Combined",
				filter: func(params *database.ListOrganizationAISpendUsersParams) {
					params.ProviderName = "anthropic-prod"
					params.Model = "claude"
					params.Client = "vscode"
				},
				want: spendReport{count: 1, totalCostMicros: 1000, users: []userSpend{aliceClaudeSpend}},
			},
			{
				name:   "NoMatch",
				filter: func(params *database.ListOrganizationAISpendUsersParams) { params.Model = "missing" },
				want:   spendReport{},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				params := baseParams
				tc.filter(&params)
				ctx := testutil.Context(t, testutil.WaitLong)
				rows, err := db.ListOrganizationAISpendUsers(ctx, params)
				require.NoError(t, err)
				require.Equal(t, tc.want, toSpendReport(rows))
			})
		}
	})

	t.Run("PeriodWindow", func(t *testing.T) {
		t.Parallel()
		cases := []struct {
			name        string
			periodStart time.Time
			periodEnd   time.Time
			want        spendReport
		}{
			{
				// Only alice's unpriced usage is recorded from two hours in.
				name:        "LaterStart",
				periodStart: periodStart.Add(2 * time.Hour),
				periodEnd:   periodEnd,
				want: spendReport{count: 1, totalHasUnpricedUsage: true, users: []userSpend{{
					userID:        alice.ID,
					providerSpend: []itemSpend{{name: "anthropic-prod", hasUnpricedUsage: true}, {name: "openai-prod", hasUnpricedUsage: true}},
					modelSpend:    []itemSpend{{name: "gpt-4o", hasUnpricedUsage: true}, {name: "o3", hasUnpricedUsage: true}},
					clientSpend:   []itemSpend{{name: "Unknown", hasUnpricedUsage: true}, {name: "vscode", hasUnpricedUsage: true}},
				}}},
			},
			{
				// The usage one second before the base period is inside a
				// period that ends where the base period starts.
				name:        "EarlierWindow",
				periodStart: periodStart.Add(-time.Hour),
				periodEnd:   periodStart,
				want:        spendReport{count: 1, totalCostMicros: 99_999, users: []userSpend{spendThroughOneOfEach(bob, "anthropic-prod", "claude", "Unknown", 99_999)}},
			},
			{
				// Usage is attributed by when it was recorded, not by when
				// its interception started: carol's interception started in
				// the base period but its usage counts here, alongside bob's
				// usage at the base period's exclusive end.
				name:        "TokenUsageCreatedAt",
				periodStart: periodEnd,
				periodEnd:   periodEnd.Add(2 * time.Hour),
				want: spendReport{count: 2, totalCostMicros: 100_699, users: []userSpend{
					spendThroughOneOfEach(bob, "anthropic-prod", "claude", "Unknown", 99_999),
					spendThroughOneOfEach(carol, "anthropic-prod", "claude", "cursor", 700),
				}},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				params := baseParams
				params.PeriodStart, params.PeriodEnd = tc.periodStart, tc.periodEnd
				rows, err := db.ListOrganizationAISpendUsers(ctx, params)
				require.NoError(t, err)
				require.Equal(t, tc.want, toSpendReport(rows))
			})
		}
	})

	t.Run("ProviderDetails", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		rows, err := db.ListOrganizationAISpendUsers(ctx, baseParams)
		require.NoError(t, err)

		type providerDetails struct {
			displayName  string
			icon         string
			providerType string
		}
		// Several users spent through the same provider, so collect each
		// provider once.
		providers := map[string]providerDetails{}
		for _, row := range rows {
			if row.Dimension == "provider" {
				providers[row.DimensionName] = providerDetails{
					displayName:  row.ProviderDisplayName,
					icon:         row.ProviderIcon,
					providerType: row.ProviderType,
				}
			}
		}
		require.Equal(t, map[string]providerDetails{
			"anthropic-prod": {displayName: "Anthropic", icon: "/icon/claude.svg", providerType: "anthropic"},
			"openai-prod":    {displayName: "OpenAI", icon: "/icon/openai.svg", providerType: "openai"},
			"legacy-prod":    {displayName: "", icon: "", providerType: ""},
		}, providers)
	})

	t.Run("OtherOrganization", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		params := baseParams
		params.OrganizationID = otherOrg.ID
		rows, err := db.ListOrganizationAISpendUsers(ctx, params)
		require.NoError(t, err)
		require.Equal(t, spendReport{
			count: 1, totalCostMicros: 99_999,
			users: []userSpend{spendThroughOneOfEach(bob, "anthropic-prod", "claude", "Unknown", 99_999)},
		}, toSpendReport(rows))
	})
}

func TestExportOrganizationAISpend(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	groupA := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
	groupB := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
	otherGroup := dbgen.Group(t, db, database.Group{OrganizationID: otherOrg.ID})
	userA := dbgen.User(t, db, database.User{})
	userB := dbgen.User(t, db, database.User{})
	periodStart := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	periodEnd := periodStart.AddDate(0, 1, 0)

	seedUsage := func(userID, groupID uuid.UUID, providerName, model, client string, startedAt, createdAt time.Time, costMicros int64) {
		t.Helper()
		interception := dbgen.AIBridgeInterception(t, db, database.InsertAIBridgeInterceptionParams{
			InitiatorID:  userID,
			Provider:     "anthropic",
			ProviderName: providerName,
			Model:        model,
			Client:       sql.NullString{String: client, Valid: client != ""},
			StartedAt:    startedAt,
		}, nil)
		dbgen.AIBridgeTokenUsage(t, db, database.InsertAIBridgeTokenUsageParams{
			InterceptionID:   interception.ID,
			CreatedAt:        createdAt,
			EffectiveGroupID: uuid.NullUUID{UUID: groupID, Valid: groupID != uuid.Nil},
			CostMicros:       sql.NullInt64{Int64: costMicros, Valid: true},
		})
	}

	// Given: three exportable rows across users, groups, models, and clients.
	inPeriod := periodStart.Add(time.Hour)
	seedUsage(userA.ID, groupA.ID, "provider-one", "model-one", "", periodStart.Add(-time.Hour), inPeriod, 100)
	seedUsage(userA.ID, groupB.ID, "provider-two", "model-two", "cursor", inPeriod, inPeriod, 200)
	seedUsage(userB.ID, groupA.ID, "provider-one", "model-two", "", inPeriod, inPeriod, 300)

	// Given: rows excluded because they have no effective group, belong to
	// another organization, or have usage outside the requested time window.
	seedUsage(userA.ID, uuid.Nil, "provider-one", "model-one", "", inPeriod, inPeriod, 400)
	seedUsage(userA.ID, otherGroup.ID, "provider-one", "model-one", "", inPeriod, inPeriod, 500)
	seedUsage(userB.ID, groupB.ID, "provider-two", "model-one", "", inPeriod, periodEnd, 600)

	base := database.ExportOrganizationAISpendParams{
		OrganizationID: org.ID,
		PeriodStart:    periodStart,
		PeriodEnd:      periodEnd,
	}

	t.Run("Filters", func(t *testing.T) {
		t.Parallel()
		type spendRow struct {
			userID       uuid.UUID
			groupID      uuid.UUID
			providerName string
			model        string
			client       string
			costMicros   int64
		}
		userAGroupA := spendRow{userA.ID, groupA.ID, "provider-one", "model-one", "Unknown", 100}
		userAGroupB := spendRow{userA.ID, groupB.ID, "provider-two", "model-two", "cursor", 200}
		userBGroupA := spendRow{userB.ID, groupA.ID, "provider-one", "model-two", "Unknown", 300}

		tests := []struct {
			name     string
			filters  database.ExportOrganizationAISpendParams
			wantRows []spendRow
		}{
			{name: "Unfiltered", wantRows: []spendRow{userAGroupA, userAGroupB, userBGroupA}},
			{name: "User", filters: database.ExportOrganizationAISpendParams{UserID: userA.ID}, wantRows: []spendRow{userAGroupA, userAGroupB}},
			{name: "EffectiveGroup", filters: database.ExportOrganizationAISpendParams{GroupID: groupA.ID}, wantRows: []spendRow{userAGroupA, userBGroupA}},
			{name: "ProviderName", filters: database.ExportOrganizationAISpendParams{ProviderName: "provider-one"}, wantRows: []spendRow{userAGroupA, userBGroupA}},
			{name: "Model", filters: database.ExportOrganizationAISpendParams{Model: "model-two"}, wantRows: []spendRow{userAGroupB, userBGroupA}},
			{name: "Client", filters: database.ExportOrganizationAISpendParams{Client: "cursor"}, wantRows: []spendRow{userAGroupB}},
			{name: "UnknownClient", filters: database.ExportOrganizationAISpendParams{Client: "Unknown"}, wantRows: []spendRow{userAGroupA, userBGroupA}},
			{
				name: "Combined",
				filters: database.ExportOrganizationAISpendParams{
					UserID: userA.ID, GroupID: groupB.ID,
					ProviderName: "provider-two", Model: "model-two",
				},
				wantRows: []spendRow{userAGroupB},
			},
			{name: "NoMatch", filters: database.ExportOrganizationAISpendParams{ProviderName: "missing"}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				params := base
				params.UserID = tt.filters.UserID
				params.GroupID = tt.filters.GroupID
				params.ProviderName = tt.filters.ProviderName
				params.Model = tt.filters.Model
				params.Client = tt.filters.Client

				// When: exporting with the selected filters.
				got, err := db.ExportOrganizationAISpend(ctx, params)
				require.NoError(t, err)

				// Then: the filter fields, costs, and full count match.
				rows := make([]spendRow, 0, len(got))
				for _, row := range got {
					rows = append(rows, spendRow{row.UserID, row.GroupID.UUID, row.ProviderName, row.Model, row.Client, row.CostMicros})
					require.Equal(t, int64(len(tt.wantRows)), row.Count)
				}
				require.ElementsMatch(t, tt.wantRows, rows)
			})
		}
	})

	t.Run("Pagination", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// Given: the three matching rows in export order.
		unpaginated, err := db.ExportOrganizationAISpend(ctx, base)
		require.NoError(t, err)
		require.Len(t, unpaginated, 3)

		// When: requesting the second row as a one-row page.
		params := base
		params.LimitOpt = 1
		params.OffsetOpt = 1
		paged, err := db.ExportOrganizationAISpend(ctx, params)
		require.NoError(t, err)

		// Then: it matches the second export row and keeps the full count.
		require.Len(t, paged, 1)
		require.Equal(t, unpaginated[1], paged[0])
		require.Equal(t, int64(3), paged[0].Count)

		// When: requesting a page beyond the matching rows.
		params.OffsetOpt = 3
		outOfRange, err := db.ExportOrganizationAISpend(ctx, params)
		require.NoError(t, err)

		// Then: the page is empty.
		require.Empty(t, outOfRange)
	})
}

func TestClearWorkspaceSecretsBeforeBuild(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	first := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
	}).Do()
	ws := first.Workspace
	build1 := first.Build
	build2 := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{BuildNumber: 2}).Do().Build
	build3 := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{BuildNumber: 3}).Do().Build

	for _, b := range []database.WorkspaceBuild{build1, build2, build3} {
		dbgen.WorkspaceSecret(t, db, database.WorkspaceSecret{
			WorkspaceID:      ws.ID,
			WorkspaceBuildID: b.ID,
			Name:             "api-key",
		})
	}

	live := func(buildID uuid.UUID) int {
		rows, err := db.ListActiveWorkspaceSecrets(ctx, buildID)
		require.NoError(t, err)
		return len(rows)
	}

	// A cutoff build from another workspace must clear nothing, even though
	// its build number is higher than every build of this workspace.
	otherBuild := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
	}).Seed(database.WorkspaceBuild{BuildNumber: 10}).Do().Build
	err := db.ClearWorkspaceSecretsBeforeBuild(ctx, database.ClearWorkspaceSecretsBeforeBuildParams{
		WorkspaceID:      ws.ID,
		WorkspaceBuildID: otherBuild.ID,
	})
	require.NoError(t, err)
	for _, b := range []database.WorkspaceBuild{build1, build2, build3} {
		require.Equal(t, 1, live(b.ID), "another workspace's build clears nothing")
	}

	// Build 2 clearing late must not touch build 3, which is newer.
	err = db.ClearWorkspaceSecretsBeforeBuild(ctx, database.ClearWorkspaceSecretsBeforeBuildParams{
		WorkspaceID:      ws.ID,
		WorkspaceBuildID: build2.ID,
	})
	require.NoError(t, err)
	require.Equal(t, 0, live(build1.ID), "earlier build is cleared")
	require.Equal(t, 1, live(build2.ID), "the clearing build keeps its own secrets")
	require.Equal(t, 1, live(build3.ID), "a later build is untouched")

	history, err := db.GetWorkspaceSecretsHistory(ctx, database.GetWorkspaceSecretsHistoryParams{WorkspaceID: ws.ID})
	require.NoError(t, err)
	require.Len(t, history, 3, "cleared rows are kept as history")
	for _, row := range history {
		require.Equal(t, row.WorkspaceBuildID == build1.ID, row.ClearedAt.Valid,
			"only build 1's row is cleared")
	}

	// Filtering by build includes that build's cleared rows.
	build1History, err := db.GetWorkspaceSecretsHistory(ctx, database.GetWorkspaceSecretsHistoryParams{WorkspaceID: ws.ID, WorkspaceBuildID: build1.ID})
	require.NoError(t, err)
	require.Len(t, build1History, 1)
	require.Equal(t, build1.ID, build1History[0].WorkspaceBuildID)
	require.True(t, build1History[0].ClearedAt.Valid)
}

// TestInsertWorkspaceSecretBuildMismatch checks that a secret cannot name a
// build of another workspace. Inserts are authorized by workspace_id while
// reads select by workspace_build_id, so the pair must come from one build.
func TestInsertWorkspaceSecretBuildMismatch(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	newWorkspace := func() dbfake.WorkspaceResponse {
		return dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
		}).Do()
	}
	first := newWorkspace()
	second := newWorkspace()

	_, err := db.InsertWorkspaceSecret(ctx, database.InsertWorkspaceSecretParams{
		ID:               uuid.New(),
		WorkspaceID:      first.Workspace.ID,
		WorkspaceBuildID: second.Build.ID,
		Name:             "api-key",
		Value:            sql.NullString{String: "secret", Valid: true},
		EnvName:          "API_KEY",
		Source:           database.WorkspaceSecretSourceRequest,
	})
	require.True(t, database.IsForeignKeyViolation(err, database.ForeignKeyWorkspaceSecretsBuildWorkspace), err)
}

// TestWorkspaceSecretLimits exercises the per-build caps enforced by
// enforce_workspace_secrets_per_build_limits: the accepted value at each cap,
// the first rejected value past it, and that a second build of the same
// workspace has its own budget.
func TestWorkspaceSecretLimits(t *testing.T) {
	t.Parallel()

	const (
		countLimit      = 50
		totalBytesLimit = 204800
		envBytesLimit   = 24576
	)

	setup := func(t *testing.T) (database.Store, context.Context, dbfake.WorkspaceResponse) {
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		first := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OrganizationID: dbgen.Organization(t, db, database.Organization{}).ID,
			OwnerID:        dbgen.User(t, db, database.User{}).ID,
		}).Do()
		return db, ctx, first
	}
	insert := func(ctx context.Context, db database.Store, ws database.WorkspaceTable, build database.WorkspaceBuild, name string, valueBytes int, env bool) error {
		params := database.InsertWorkspaceSecretParams{
			ID:               uuid.New(),
			WorkspaceID:      ws.ID,
			WorkspaceBuildID: build.ID,
			Name:             name,
			Value:            sql.NullString{String: strings.Repeat("a", valueBytes), Valid: true},
			Source:           database.WorkspaceSecretSourceRequest,
		}
		if env {
			params.EnvName = strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
		} else {
			params.FilePath = "/tmp/" + name
		}
		_, err := db.InsertWorkspaceSecret(ctx, params)
		return err
	}
	requireLimit := func(t *testing.T, err error, constraint string) {
		t.Helper()
		require.True(t, database.IsCheckViolation(err, database.CheckConstraint(constraint)), err)
	}

	t.Run("Count", func(t *testing.T) {
		t.Parallel()
		db, ctx, first := setup(t)
		ws, build := first.Workspace, first.Build

		for i := range countLimit {
			require.NoError(t, insert(ctx, db, ws, build, fmt.Sprintf("count-%02d", i), 1, true))
		}
		err := insert(ctx, db, ws, build, "count-over", 1, true)
		requireLimit(t, err, "workspace_secrets_per_build_count_limit")

		// The budget is per build.
		second := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{BuildNumber: 2}).Do().Build
		require.NoError(t, insert(ctx, db, ws, second, "count-next-build", 1, true))
	})

	t.Run("TotalBytes", func(t *testing.T) {
		t.Parallel()
		db, ctx, first := setup(t)
		ws, build := first.Workspace, first.Build

		// File secrets do not count toward the env budget, so the total
		// budget can be filled exactly.
		require.NoError(t, insert(ctx, db, ws, build, "total-a", totalBytesLimit-1, false))
		require.NoError(t, insert(ctx, db, ws, build, "total-b", 1, false))
		err := insert(ctx, db, ws, build, "total-over", 1, false)
		requireLimit(t, err, "workspace_secrets_per_build_total_bytes_limit")

		second := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{BuildNumber: 2}).Do().Build
		require.NoError(t, insert(ctx, db, ws, second, "total-next-build", totalBytesLimit, false))
	})

	t.Run("EnvBytes", func(t *testing.T) {
		t.Parallel()
		db, ctx, first := setup(t)
		ws, build := first.Workspace, first.Build

		require.NoError(t, insert(ctx, db, ws, build, "env-a", envBytesLimit-1, true))
		require.NoError(t, insert(ctx, db, ws, build, "env-b", 1, true))
		err := insert(ctx, db, ws, build, "env-over", 1, true)
		requireLimit(t, err, "workspace_secrets_per_build_env_bytes_limit")
		// The env budget is full, but the total budget is not.
		require.NoError(t, insert(ctx, db, ws, build, "env-full-file", 1, false))

		second := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{BuildNumber: 2}).Do().Build
		require.NoError(t, insert(ctx, db, ws, second, "env-next-build", envBytesLimit, true))
	})
}

func TestClearWorkspaceSecretsByWorkspaceID(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	newWorkspace := func() dbfake.WorkspaceResponse {
		resp := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
		}).Do()
		dbgen.WorkspaceSecret(t, db, database.WorkspaceSecret{
			WorkspaceID:      resp.Workspace.ID,
			WorkspaceBuildID: resp.Build.ID,
		})
		return resp
	}
	deleted := newWorkspace()
	other := newWorkspace()

	require.NoError(t, db.ClearWorkspaceSecretsByWorkspaceID(ctx, deleted.Workspace.ID))

	live, err := db.ListActiveWorkspaceSecrets(ctx, deleted.Build.ID)
	require.NoError(t, err)
	require.Empty(t, live, "the workspace's secrets are cleared")
	history, err := db.GetWorkspaceSecretsHistory(ctx, database.GetWorkspaceSecretsHistoryParams{WorkspaceID: deleted.Workspace.ID})
	require.NoError(t, err)
	require.Len(t, history, 1, "cleared rows are kept as history")
	require.True(t, history[0].ClearedAt.Valid)

	live, err = db.ListActiveWorkspaceSecrets(ctx, other.Build.ID)
	require.NoError(t, err)
	require.Len(t, live, 1, "other workspaces are untouched")
}

func TestGetWorkspaceSecretsPaginates(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	first := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OrganizationID: dbgen.Organization(t, db, database.Organization{}).ID,
		OwnerID:        dbgen.User(t, db, database.User{}).ID,
	}).Do()
	ws := first.Workspace
	second := dbfake.WorkspaceBuild(t, db, ws).Seed(database.WorkspaceBuild{BuildNumber: 2}).Do().Build

	// Build 1's secret is cleared below and must not be listed.
	dbgen.WorkspaceSecret(t, db, database.WorkspaceSecret{
		WorkspaceID:      ws.ID,
		WorkspaceBuildID: first.Build.ID,
		Name:             "cleared",
	})
	var want []uuid.UUID
	for i := range 5 {
		secret := dbgen.WorkspaceSecret(t, db, database.WorkspaceSecret{
			WorkspaceID:      ws.ID,
			WorkspaceBuildID: second.ID,
			Name:             fmt.Sprintf("secret-%d", i),
			EnvName:          fmt.Sprintf("SECRET_%d", i),
		})
		want = append(want, secret.ID)
	}
	require.NoError(t, db.ClearWorkspaceSecretsBeforeBuild(ctx, database.ClearWorkspaceSecretsBeforeBuildParams{
		WorkspaceID:      ws.ID,
		WorkspaceBuildID: second.ID,
	}))
	slices.SortFunc(want, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })

	var got []uuid.UUID
	var pages int
	afterID := uuid.Nil
	for {
		page, err := db.GetWorkspaceSecrets(ctx, database.GetWorkspaceSecretsParams{
			AfterID:    afterID,
			LimitCount: 2,
		})
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		pages++
		for _, secret := range page {
			got = append(got, secret.ID)
		}
		afterID = page[len(page)-1].ID
	}
	require.Equal(t, want, got, "every live secret is listed once, in id order")
	require.Equal(t, 3, pages)
}

func TestGetWorkspaceBuildParametersByBuildIDsAndNames(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	newBuild := func(params ...database.WorkspaceBuildParameter) uuid.UUID {
		return dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
		}).Params(params...).Do().Build.ID
	}
	queried := newBuild(
		database.WorkspaceBuildParameter{Name: "agent_relay_session_id", Value: "session"},
		database.WorkspaceBuildParameter{Name: "agent_relay_cursor_pool_name", Value: "pool"},
		// An underscore in a prefix must not match any character.
		database.WorkspaceBuildParameter{Name: "agent_relayXcursor_pool_name", Value: "wildcard"},
		database.WorkspaceBuildParameter{Name: "agent_relay_credential", Value: "token"},
		database.WorkspaceBuildParameter{Name: "region", Value: "us-east"},
	)
	// A matching parameter on another build must not be returned.
	_ = newBuild(database.WorkspaceBuildParameter{Name: "agent_relay_session_id", Value: "other"})

	params, err := db.GetWorkspaceBuildParametersByBuildIDsAndNames(ctx, database.GetWorkspaceBuildParametersByBuildIDsAndNamesParams{
		WorkspaceBuildIds: []uuid.UUID{queried},
		Names:             []string{"agent_relay_session_id"},
		NamePrefixes:      []string{"agent_relay_cursor_"},
	})
	require.NoError(t, err)
	got := make(map[string]string, len(params))
	for _, param := range params {
		require.Equal(t, queried, param.WorkspaceBuildID)
		got[param.Name] = param.Value
	}
	require.Equal(t, map[string]string{
		"agent_relay_session_id":       "session",
		"agent_relay_cursor_pool_name": "pool",
	}, got)
}

func TestGetFoundationByOrganizationAndName(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	ctx := testutil.Context(t, testutil.WaitShort)

	foundation := dbgen.Foundation(t, db, database.Foundation{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		Name:           "Network",
	})
	dbgen.Foundation(t, db, database.Foundation{
		OrganizationID: otherOrg.ID,
		CreatedBy:      user.ID,
		Name:           "network",
	})

	byName := func(name string) (database.Foundation, error) {
		return db.GetFoundationByOrganizationAndName(ctx, database.GetFoundationByOrganizationAndNameParams{
			OrganizationID: org.ID,
			Name:           name,
		})
	}

	// The name matches in any case, within the organization.
	got, err := byName("nETWORK")
	require.NoError(t, err)
	require.Equal(t, foundation.ID, got.ID)

	err = db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
		ID:        foundation.ID,
		UpdatedAt: dbtime.Now(),
	})
	require.NoError(t, err)

	// A deleted foundation is found by ID and not by name.
	_, err = byName("Network")
	require.ErrorIs(t, err, sql.ErrNoRows)
	got, err = db.GetFoundationByID(ctx, foundation.ID)
	require.NoError(t, err)
	require.True(t, got.Deleted)

	// Its name is free for a new foundation, which the name then finds.
	replacement := dbgen.Foundation(t, db, database.Foundation{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		Name:           "network",
	})
	got, err = byName("Network")
	require.NoError(t, err)
	require.Equal(t, replacement.ID, got.ID)
}

func TestGetFoundationsByOrganizationID(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	ctx := testutil.Context(t, testutil.WaitShort)

	for _, name := range []string{"Bravo", "alpha", "charlie"} {
		dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID, Name: name})
	}
	dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID, Name: "delta", Deleted: true})
	dbgen.Foundation(t, db, database.Foundation{OrganizationID: otherOrg.ID, CreatedBy: user.ID, Name: "echo"})

	names := func(deleted bool) []string {
		foundations, err := db.GetFoundationsByOrganizationID(ctx, database.GetFoundationsByOrganizationIDParams{
			OrganizationID: org.ID,
			Deleted:        deleted,
		})
		require.NoError(t, err)
		return slice.List(foundations, func(f database.Foundation) string { return f.Name })
	}

	require.Equal(t, []string{"alpha", "Bravo", "charlie"}, names(false))
	require.Equal(t, []string{"delta"}, names(true))
}

func TestInsertFoundationVersion(t *testing.T) {
	t.Parallel()

	type fixture struct {
		db         database.Store
		foundation database.Foundation
		insert     func(ctx context.Context, db database.Store, foundation database.Foundation) (database.FoundationVersion, error)
	}
	setup := func(t *testing.T) fixture {
		db, _ := dbtestutil.NewDB(t)
		org := dbgen.Organization(t, db, database.Organization{})
		user := dbgen.User(t, db, database.User{})
		file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
		foundation := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
		return fixture{
			db:         db,
			foundation: foundation,
			insert: func(ctx context.Context, db database.Store, foundation database.Foundation) (database.FoundationVersion, error) {
				return db.InsertFoundationVersion(ctx, database.InsertFoundationVersionParams{
					ID:             uuid.New(),
					FoundationID:   foundation.ID,
					OrganizationID: foundation.OrganizationID,
					Name:           uuid.NewString(),
					FileID:         file.ID,
					CreatedBy:      user.ID,
					CreatedAt:      dbtime.Now(),
				})
			},
		}
	}

	t.Run("NumbersFromOnePerFoundation", func(t *testing.T) {
		t.Parallel()

		f := setup(t)
		other := dbgen.Foundation(t, f.db, database.Foundation{
			OrganizationID: f.foundation.OrganizationID,
			CreatedBy:      f.foundation.CreatedBy,
		})
		ctx := testutil.Context(t, testutil.WaitShort)

		first, err := f.insert(ctx, f.db, f.foundation)
		require.NoError(t, err)
		require.EqualValues(t, 1, first.VersionNumber)
		second, err := f.insert(ctx, f.db, f.foundation)
		require.NoError(t, err)
		require.EqualValues(t, 2, second.VersionNumber)

		// Another foundation has its own numbers.
		otherFirst, err := f.insert(ctx, f.db, other)
		require.NoError(t, err)
		require.EqualValues(t, 1, otherFirst.VersionNumber)

		// The newest version is first in the list.
		versions, err := f.db.GetFoundationVersionsByFoundationID(ctx, database.GetFoundationVersionsByFoundationIDParams{FoundationID: f.foundation.ID})
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{second.ID, first.ID}, slice.List(versions, func(v database.FoundationVersion) uuid.UUID { return v.ID }))
	})

	// Inserts that hold the foundation's row lock take consecutive numbers,
	// however many run at once.
	t.Run("ConcurrentUnderRowLock", func(t *testing.T) {
		t.Parallel()

		const inserts = 8
		f := setup(t)
		ctx := testutil.Context(t, testutil.WaitMedium)

		start := make(chan struct{})
		numbers := make(chan int32, inserts)
		var eg errgroup.Group
		for range inserts {
			eg.Go(func() error {
				<-start
				return f.db.InTx(func(tx database.Store) error {
					locked, err := tx.GetFoundationByIDForUpdate(ctx, f.foundation.ID)
					if err != nil {
						return xerrors.Errorf("lock foundation: %w", err)
					}
					version, err := f.insert(ctx, tx, locked)
					if err != nil {
						return xerrors.Errorf("insert version: %w", err)
					}
					numbers <- version.VersionNumber
					return nil
				}, nil)
			})
		}
		close(start)
		require.NoError(t, eg.Wait())
		close(numbers)

		var got []int32
		for number := range numbers {
			got = append(got, number)
		}
		slices.Sort(got)
		require.Equal(t, []int32{1, 2, 3, 4, 5, 6, 7, 8}, got)
	})
}

func TestGetFoundationVersionsByFoundationID(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
	foundation := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
	versions := make([]database.FoundationVersion, 5)
	for i := range versions {
		versions[i] = dbgen.FoundationVersion(t, db, database.FoundationVersion{
			FoundationID: foundation.ID,
			FileID:       file.ID,
			CreatedBy:    user.ID,
		})
	}
	ctx := testutil.Context(t, testutil.WaitShort)

	numbers := func(arg database.GetFoundationVersionsByFoundationIDParams) []int32 {
		arg.FoundationID = foundation.ID
		page, err := db.GetFoundationVersionsByFoundationID(ctx, arg)
		require.NoError(t, err)
		return slice.List(page, func(v database.FoundationVersion) int32 { return v.VersionNumber })
	}

	// A limit of 0 returns every version.
	require.Equal(t, []int32{5, 4, 3, 2, 1}, numbers(database.GetFoundationVersionsByFoundationIDParams{}))
	require.Equal(t, []int32{4, 3}, numbers(database.GetFoundationVersionsByFoundationIDParams{OffsetOpt: 1, LimitOpt: 2}))
	// The page after version 4 starts at version 3.
	require.Equal(t, []int32{3, 2}, numbers(database.GetFoundationVersionsByFoundationIDParams{AfterID: versions[3].ID, LimitOpt: 2}))
}

func TestGetFoundationVersionsByIDs(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	file := dbgen.File(t, db, database.File{CreatedBy: user.ID})
	version := func(foundation database.Foundation) database.FoundationVersion {
		return dbgen.FoundationVersion(t, db, database.FoundationVersion{FoundationID: foundation.ID, FileID: file.ID, CreatedBy: user.ID})
	}
	foundation := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
	other := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
	first, second, third := version(foundation), version(foundation), version(foundation)
	otherFirst := version(other)
	ctx := testutil.Context(t, testutil.WaitShort)

	// An ID that is no version's gets no row, and an ID given twice gets
	// one. Versions of one foundation come newest first.
	got, err := db.GetFoundationVersionsByIDs(ctx, []uuid.UUID{first.ID, otherFirst.ID, uuid.New(), third.ID, first.ID})
	require.NoError(t, err)
	require.Len(t, got, 3)
	byFoundation := make(map[uuid.UUID][]uuid.UUID)
	for _, v := range got {
		byFoundation[v.FoundationID] = append(byFoundation[v.FoundationID], v.ID)
	}
	require.Equal(t, []uuid.UUID{third.ID, first.ID}, byFoundation[foundation.ID])
	require.Equal(t, []uuid.UUID{otherFirst.ID}, byFoundation[other.ID])
	for _, v := range got {
		require.NotEqual(t, second.ID, v.ID)
	}

	got, err = db.GetFoundationVersionsByIDs(ctx, nil)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestTemplateFoundationID(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	otherOrg := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	ctx := testutil.Context(t, testutil.WaitShort)

	foundation := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
	otherFoundation := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
	nullable := func(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: true} }

	template := func() database.Template {
		return dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID})
	}
	// set moves a template from the foundation named as current to another.
	set := func(tpl database.Template, current, foundationID uuid.NullUUID) (int64, error) {
		return db.UpdateTemplateFoundationIDByID(ctx, database.UpdateTemplateFoundationIDByIDParams{
			ID:                  tpl.ID,
			FoundationID:        foundationID,
			CurrentFoundationID: current,
			UpdatedAt:           dbtime.Now(),
		})
	}
	attach := func(tpl database.Template, foundationID uuid.UUID) {
		rows, err := set(tpl, uuid.NullUUID{}, nullable(foundationID))
		require.NoError(t, err)
		require.EqualValues(t, 1, rows)
	}
	foundationOf := func(tpl database.Template) uuid.NullUUID {
		got, err := db.GetTemplateByID(ctx, tpl.ID)
		require.NoError(t, err)
		return got.FoundationID
	}
	attachedIDs := func(foundationID uuid.UUID) []uuid.UUID {
		ids, err := db.GetTemplateIDsByFoundationID(ctx, foundationID)
		require.NoError(t, err)
		return ids
	}

	attached := template()
	deleted := template()
	elsewhere := template()
	unattached := template()
	attach(attached, foundation.ID)
	attach(deleted, foundation.ID)
	attach(elsewhere, otherFoundation.ID)
	require.NoError(t, db.UpdateTemplateDeletedByID(ctx, database.UpdateTemplateDeletedByIDParams{
		ID:        deleted.ID,
		Deleted:   true,
		UpdatedAt: dbtime.Now(),
	}))

	// The read leaves out the deleted template and the other foundation's.
	require.Equal(t, []uuid.UUID{attached.ID}, attachedIDs(foundation.ID))

	// A write that names the wrong current foundation changes no row.
	rows, err := set(attached, nullable(otherFoundation.ID), uuid.NullUUID{})
	require.NoError(t, err)
	require.Zero(t, rows)
	rows, err = set(attached, uuid.NullUUID{}, nullable(otherFoundation.ID))
	require.NoError(t, err)
	require.Zero(t, rows)
	require.Equal(t, nullable(foundation.ID), foundationOf(attached))

	// A foundation of another organization is refused by the foreign key.
	foreign := dbgen.Foundation(t, db, database.Foundation{OrganizationID: otherOrg.ID, CreatedBy: user.ID})
	_, err = set(attached, nullable(foundation.ID), nullable(foreign.ID))
	require.True(t, database.IsForeignKeyViolation(err, database.ForeignKeyTemplatesFoundationID), "unexpected error: %v", err)

	// A NULL foundation detaches the template.
	rows, err = set(attached, nullable(foundation.ID), uuid.NullUUID{})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	require.Empty(t, attachedIDs(foundation.ID))

	// The clear detaches every template of its foundation, the deleted one
	// included, and no other.
	attach(attached, foundation.ID)
	cleared, err := db.ClearTemplateFoundationIDByFoundationID(ctx, database.ClearTemplateFoundationIDByFoundationIDParams{
		FoundationID: foundation.ID,
		UpdatedAt:    dbtime.Now(),
	})
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{attached.ID, deleted.ID}, cleared)
	require.False(t, foundationOf(attached).Valid)
	require.False(t, foundationOf(deleted).Valid)
	require.Equal(t, nullable(otherFoundation.ID), foundationOf(elsewhere))
	require.False(t, foundationOf(unattached).Valid)
}

// foundationDependentsFixture is two foundations, each with one build that
// workspace builds can pin. The tests count the workspaces that depend on
// the first.
type foundationDependentsFixture struct {
	db    database.Store
	sqlDB *sql.DB
	org   database.Organization
	user  database.User
	file  database.File
	// templateVersion is the version of every workspace build.
	templateVersion database.TemplateVersion

	foundation      database.Foundation
	build           database.FoundationBuild
	otherFoundation database.Foundation
	otherBuild      database.FoundationBuild
}

func newFoundationDependentsFixture(t *testing.T) foundationDependentsFixture {
	t.Helper()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	f := foundationDependentsFixture{
		db:    db,
		sqlDB: sqlDB,
		org:   dbgen.Organization(t, db, database.Organization{}),
		user:  dbgen.User(t, db, database.User{}),
	}
	f.file = dbgen.File(t, db, database.File{CreatedBy: f.user.ID})
	f.templateVersion = dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: f.org.ID,
		CreatedBy:      f.user.ID,
	})
	f.foundation, f.build = f.newFoundation(t)
	f.otherFoundation, f.otherBuild = f.newFoundation(t)
	return f
}

func (f foundationDependentsFixture) newFoundation(t *testing.T) (database.Foundation, database.FoundationBuild) {
	t.Helper()

	foundation := dbgen.Foundation(t, f.db, database.Foundation{OrganizationID: f.org.ID, CreatedBy: f.user.ID})
	version := dbgen.FoundationVersion(t, f.db, database.FoundationVersion{
		FoundationID: foundation.ID,
		FileID:       f.file.ID,
		CreatedBy:    f.user.ID,
	})
	job := dbgen.ProvisionerJob(t, f.db, nil, database.ProvisionerJob{
		OrganizationID: f.org.ID,
		InitiatorID:    f.user.ID,
		Type:           database.ProvisionerJobTypeFoundationBuild,
	})
	build := dbgen.FoundationBuild(t, f.db, database.FoundationBuildTable{
		FoundationID:        foundation.ID,
		OrganizationID:      foundation.OrganizationID,
		FoundationVersionID: version.ID,
		Action:              database.FoundationBuildActionApply,
		InitiatorID:         f.user.ID,
		JobID:               job.ID,
	})
	return foundation, build
}

// template inserts a template and attaches it to the given foundation.
// uuid.Nil leaves it attached to none.
func (f foundationDependentsFixture) template(ctx context.Context, t *testing.T, name string, foundationID uuid.UUID) database.Template {
	t.Helper()

	return f.templateWithID(ctx, t, uuid.New(), name, foundationID)
}

func (f foundationDependentsFixture) templateWithID(ctx context.Context, t *testing.T, id uuid.UUID, name string, foundationID uuid.UUID) database.Template {
	t.Helper()

	template := dbgen.Template(t, f.db, database.Template{ID: id, OrganizationID: f.org.ID, CreatedBy: f.user.ID, Name: name})
	if foundationID != uuid.Nil {
		_, err := f.sqlDB.ExecContext(ctx, `UPDATE templates SET foundation_id = $1 WHERE id = $2`, foundationID, template.ID)
		require.NoError(t, err)
	}
	return template
}

func (f foundationDependentsFixture) deleteTemplate(ctx context.Context, t *testing.T, template database.Template) {
	t.Helper()

	err := f.db.UpdateTemplateDeletedByID(ctx, database.UpdateTemplateDeletedByIDParams{
		ID:        template.ID,
		Deleted:   true,
		UpdatedAt: dbtime.Now(),
	})
	require.NoError(t, err)
}

func (f foundationDependentsFixture) workspace(t *testing.T, template database.Template) database.WorkspaceTable {
	t.Helper()

	return dbgen.Workspace(t, f.db, database.WorkspaceTable{
		OwnerID:        f.user.ID,
		OrganizationID: f.org.ID,
		TemplateID:     template.ID,
	})
}

// workspaceBuild inserts a build of the workspace whose job has the given
// status. The build pins the given foundation build, or none for uuid.Nil.
func (f foundationDependentsFixture) workspaceBuild(
	ctx context.Context, t *testing.T, workspace database.WorkspaceTable, number int32,
	transition database.WorkspaceTransition, status database.ProvisionerJobStatus, foundationBuildID uuid.UUID,
) {
	t.Helper()

	now := sql.NullTime{Time: dbtime.Now(), Valid: true}
	seed := database.ProvisionerJob{
		OrganizationID: f.org.ID,
		InitiatorID:    f.user.ID,
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
	}
	switch status {
	case database.ProvisionerJobStatusPending:
	case database.ProvisionerJobStatusRunning:
		seed.StartedAt = now
	case database.ProvisionerJobStatusSucceeded:
		seed.StartedAt = now
		seed.CompletedAt = now
	case database.ProvisionerJobStatusFailed:
		seed.StartedAt = now
		seed.CompletedAt = now
		seed.Error = sql.NullString{String: "terraform failed", Valid: true}
	case database.ProvisionerJobStatusCanceling:
		seed.StartedAt = now
		seed.CanceledAt = now
	case database.ProvisionerJobStatusCanceled:
		seed.StartedAt = now
		seed.CanceledAt = now
		seed.CompletedAt = now
	default:
		t.Fatalf("unsupported job status %q", status)
	}
	job := dbgen.ProvisionerJob(t, f.db, nil, seed)
	require.Equal(t, status, job.JobStatus)

	build := dbgen.WorkspaceBuild(t, f.db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: f.templateVersion.ID,
		BuildNumber:       number,
		Transition:        transition,
		InitiatorID:       f.user.ID,
		JobID:             job.ID,
	})
	if foundationBuildID != uuid.Nil {
		f.pin(ctx, t, build.ID, foundationBuildID)
	}
}

// pin pins the foundation build to the workspace build, whatever the
// template of the build's workspace is attached to.
// InsertWorkspaceBuildFoundationBuild writes only a pin of an apply of the
// template's foundation, and the tests need pins that a later detach or
// switch leaves behind.
func (f foundationDependentsFixture) pin(ctx context.Context, t *testing.T, workspaceBuildID, foundationBuildID uuid.UUID) {
	t.Helper()

	pinned, err := f.sqlDB.ExecContext(ctx, `
		INSERT INTO workspace_build_foundation_builds (workspace_build_id, foundation_id, foundation_build_id)
		SELECT $1, foundation_id, id FROM foundation_builds WHERE id = $2`, workspaceBuildID, foundationBuildID)
	require.NoError(t, err)
	rows, err := pinned.RowsAffected()
	require.NoError(t, err)
	require.EqualValues(t, 1, rows, "pinned foundation builds")
}

// requireDependents reads both queries for the foundation. The rows must equal
// want, and the yes-or-no test must be true exactly when their totals are
// above zero.
func (f foundationDependentsFixture) requireDependents(
	ctx context.Context, t *testing.T, foundationID uuid.UUID, want []database.GetFoundationDependentWorkspaceCountsByTemplateRow,
) {
	t.Helper()

	rows, err := f.db.GetFoundationDependentWorkspaceCountsByTemplate(ctx, foundationID)
	require.NoError(t, err)
	require.Equal(t, want, rows)

	var total int64
	for _, row := range want {
		total += row.DependentWorkspaces
	}
	hasDependents, err := f.db.HasFoundationDependentWorkspaces(ctx, foundationID)
	require.NoError(t, err)
	require.Equal(t, total > 0, hasDependents)

	var withoutFoundation int64
	err = f.sqlDB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_foundation_dependencies WHERE foundation_id IS NULL`).Scan(&withoutFoundation)
	require.NoError(t, err)
	require.Zero(t, withoutFoundation, "view rows without a foundation")
}

func TestFoundationDependentWorkspaces(t *testing.T) {
	t.Parallel()

	const (
		start     = database.WorkspaceTransitionStart
		stop      = database.WorkspaceTransitionStop
		pending   = database.ProvisionerJobStatusPending
		running   = database.ProvisionerJobStatusRunning
		succeeded = database.ProvisionerJobStatusSucceeded
		failed    = database.ProvisionerJobStatusFailed
		canceling = database.ProvisionerJobStatusCanceling
		canceled  = database.ProvisionerJobStatusCanceled
	)
	type row = database.GetFoundationDependentWorkspaceCountsByTemplateRow
	var unpinned, unattached uuid.UUID

	for _, tc := range []struct {
		name string
		// setup inserts the templates and workspaces of the case and
		// returns the rows expected for the fixture's first foundation.
		setup func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row
	}{
		{
			// Attached templates are listed in name order, with or without
			// workspaces. The names sort against the IDs.
			name: "AttachedTemplatesWithoutWorkspaces",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				ids := []uuid.UUID{uuid.New(), uuid.New()}
				slices.SortFunc(ids, func(a, b uuid.UUID) int { return bytes.Compare(a[:], b[:]) })
				bravo := f.templateWithID(ctx, t, ids[0], "bravo", f.foundation.ID)
				alpha := f.templateWithID(ctx, t, ids[1], "alpha", f.foundation.ID)
				return []row{
					{TemplateID: alpha.ID, TemplateName: "alpha", Attached: true},
					{TemplateID: bravo.ID, TemplateName: "bravo", Attached: true},
				}
			},
		},
		{
			name: "AttachedTemplateWorkspaceWithoutPinnedBuild",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "attached", f.foundation.ID)
				f.workspaceBuild(ctx, t, f.workspace(t, template), 1, start, succeeded, unpinned)
				return []row{{TemplateID: template.ID, TemplateName: "attached", Attached: true, DependentWorkspaces: 1, RunningWorkspaces: 1}}
			},
		},
		{
			name: "AttachedTemplateWorkspaceWithoutBuilds",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "attached", f.foundation.ID)
				f.workspace(t, template)
				return []row{{TemplateID: template.ID, TemplateName: "attached", Attached: true, DependentWorkspaces: 1}}
			},
		},
		{
			// The only dependent is neither running nor stopped.
			name: "AttachedTemplateFailedLatestBuild",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "attached", f.foundation.ID)
				f.workspaceBuild(ctx, t, f.workspace(t, template), 1, start, failed, unpinned)
				return []row{{TemplateID: template.ID, TemplateName: "attached", Attached: true, DependentWorkspaces: 1}}
			},
		},
		{
			name: "DetachedTemplatePinnedLatestBuild",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "detached", unattached)
				f.workspaceBuild(ctx, t, f.workspace(t, template), 1, stop, succeeded, f.build.ID)
				return []row{{TemplateID: template.ID, TemplateName: "detached", DependentWorkspaces: 1, StoppedWorkspaces: 1}}
			},
		},
		{
			name: "SwitchedTemplatePinnedLatestBuild",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "switched", f.otherFoundation.ID)
				f.workspaceBuild(ctx, t, f.workspace(t, template), 1, start, succeeded, f.build.ID)
				// The workspace also depends on the foundation its template
				// is attached to.
				f.requireDependents(ctx, t, f.otherFoundation.ID, []row{
					{TemplateID: template.ID, TemplateName: "switched", Attached: true, DependentWorkspaces: 1, RunningWorkspaces: 1},
				})
				return []row{{TemplateID: template.ID, TemplateName: "switched", DependentWorkspaces: 1, RunningWorkspaces: 1}}
			},
		},
		{
			name: "DeletedTemplatePinnedLatestBuild",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "deleted", f.foundation.ID)
				f.workspaceBuild(ctx, t, f.workspace(t, template), 1, start, succeeded, f.build.ID)
				f.deleteTemplate(ctx, t, template)
				return []row{{TemplateID: template.ID, TemplateName: "deleted", DependentWorkspaces: 1, RunningWorkspaces: 1}}
			},
		},
		{
			// A build that is queued with the foundation's outputs makes its
			// workspace depend on the foundation.
			name: "DetachedTemplateQueuedBuild",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "detached", unattached)
				f.workspaceBuild(ctx, t, f.workspace(t, template), 1, start, pending, f.build.ID)
				return []row{{TemplateID: template.ID, TemplateName: "detached", DependentWorkspaces: 1, ActiveBuilds: 1}}
			},
		},
		{
			name: "AttachedTemplatePinnedLatestBuildCountsOnce",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "attached", f.foundation.ID)
				f.workspaceBuild(ctx, t, f.workspace(t, template), 1, start, succeeded, f.build.ID)
				return []row{{TemplateID: template.ID, TemplateName: "attached", Attached: true, DependentWorkspaces: 1, RunningWorkspaces: 1}}
			},
		},
		{
			// A prebuilt workspace that is not claimed and a dormant
			// workspace depend like any other.
			name: "PrebuiltAndDormantWorkspaces",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				attached := f.template(ctx, t, "attached", f.foundation.ID)
				detached := f.template(ctx, t, "detached", unattached)
				for _, template := range []database.Template{attached, detached} {
					prebuilt := dbgen.Workspace(t, f.db, database.WorkspaceTable{
						OwnerID:        database.PrebuildsSystemUserID,
						OrganizationID: f.org.ID,
						TemplateID:     template.ID,
					})
					f.workspaceBuild(ctx, t, prebuilt, 1, start, succeeded, f.build.ID)
					dormant := dbgen.Workspace(t, f.db, database.WorkspaceTable{
						OwnerID:        f.user.ID,
						OrganizationID: f.org.ID,
						TemplateID:     template.ID,
						DormantAt:      sql.NullTime{Time: dbtime.Now(), Valid: true},
					})
					f.workspaceBuild(ctx, t, dormant, 1, stop, succeeded, f.build.ID)
				}
				return []row{
					{TemplateID: attached.ID, TemplateName: "attached", Attached: true, DependentWorkspaces: 2, RunningWorkspaces: 1, StoppedWorkspaces: 1},
					{TemplateID: detached.ID, TemplateName: "detached", DependentWorkspaces: 2, RunningWorkspaces: 1, StoppedWorkspaces: 1},
				}
			},
		},
		{
			name: "OlderPinnedBuild",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "detached", unattached)
				workspace := f.workspace(t, template)
				f.workspaceBuild(ctx, t, workspace, 1, start, succeeded, f.build.ID)
				f.workspaceBuild(ctx, t, workspace, 2, start, succeeded, unpinned)
				return nil
			},
		},
		{
			name: "DeletedWorkspaces",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				attached := f.template(ctx, t, "attached", f.foundation.ID)
				detached := f.template(ctx, t, "detached", unattached)
				for _, template := range []database.Template{attached, detached} {
					workspace := f.workspace(t, template)
					f.workspaceBuild(ctx, t, workspace, 1, start, succeeded, f.build.ID)
					require.NoError(t, f.db.UpdateWorkspaceDeletedByID(ctx, database.UpdateWorkspaceDeletedByIDParams{
						ID:      workspace.ID,
						Deleted: true,
					}))
				}
				return []row{{TemplateID: attached.ID, TemplateName: "attached", Attached: true}}
			},
		},
		{
			name: "DeletedTemplate",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "deleted", f.foundation.ID)
				f.workspaceBuild(ctx, t, f.workspace(t, template), 1, start, succeeded, unpinned)
				f.deleteTemplate(ctx, t, template)
				return nil
			},
		},
		{
			name: "OtherFoundation",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				attached := f.template(ctx, t, "attached", f.otherFoundation.ID)
				f.workspaceBuild(ctx, t, f.workspace(t, attached), 1, start, succeeded, f.otherBuild.ID)
				detached := f.template(ctx, t, "detached", unattached)
				f.workspaceBuild(ctx, t, f.workspace(t, detached), 1, start, succeeded, f.otherBuild.ID)
				return nil
			},
		},
		{
			// One workspace for each state of a latest build. Each has an
			// older build that is in none of the counts.
			name: "CountsByLatestBuild",
			setup: func(ctx context.Context, t *testing.T, f foundationDependentsFixture) []row {
				template := f.template(ctx, t, "attached", f.foundation.ID)
				latestBuilds := []struct {
					transition        database.WorkspaceTransition
					status            database.ProvisionerJobStatus
					foundationBuildID uuid.UUID
				}{
					// Running.
					{start, succeeded, f.build.ID},
					// Stopped.
					{stop, succeeded, f.build.ID},
					// Active builds.
					{start, pending, f.build.ID},
					{stop, running, f.build.ID},
					{start, canceling, f.build.ID},
					// In the total only: these builds are active with no
					// outputs or another foundation's, or not active.
					{start, pending, unpinned},
					{stop, running, f.otherBuild.ID},
					{start, failed, f.build.ID},
					{start, canceled, f.build.ID},
					{stop, failed, f.build.ID},
					{stop, canceled, f.build.ID},
				}
				for _, latest := range latestBuilds {
					workspace := f.workspace(t, template)
					f.workspaceBuild(ctx, t, workspace, 1, start, failed, unpinned)
					f.workspaceBuild(ctx, t, workspace, 2, latest.transition, latest.status, latest.foundationBuildID)
				}
				return []row{{
					TemplateID:          template.ID,
					TemplateName:        "attached",
					Attached:            true,
					DependentWorkspaces: int64(len(latestBuilds)),
					RunningWorkspaces:   1,
					StoppedWorkspaces:   1,
					ActiveBuilds:        3,
				}}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := newFoundationDependentsFixture(t)
			ctx := testutil.Context(t, testutil.WaitShort)
			want := tc.setup(ctx, t, f)
			f.requireDependents(ctx, t, f.foundation.ID, want)
		})
	}
}

// foundationBuildFixture is a foundation with one version, ready for builds.
type foundationBuildFixture struct {
	db         database.Store
	sqlDB      *sql.DB
	org        database.Organization
	user       database.User
	file       database.File
	foundation database.Foundation
	version    database.FoundationVersion
}

func newFoundationBuildFixture(t *testing.T) foundationBuildFixture {
	t.Helper()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	f := foundationBuildFixture{
		db:    db,
		sqlDB: sqlDB,
		org:   dbgen.Organization(t, db, database.Organization{}),
		user:  dbgen.User(t, db, database.User{}),
	}
	f.file = dbgen.File(t, db, database.File{CreatedBy: f.user.ID})
	f.foundation, f.version = f.newFoundation(t)
	return f
}

func (f foundationBuildFixture) newFoundation(t *testing.T) (database.Foundation, database.FoundationVersion) {
	t.Helper()

	foundation := dbgen.Foundation(t, f.db, database.Foundation{OrganizationID: f.org.ID, CreatedBy: f.user.ID})
	version := dbgen.FoundationVersion(t, f.db, database.FoundationVersion{
		FoundationID:   foundation.ID,
		OrganizationID: f.org.ID,
		FileID:         f.file.ID,
		CreatedBy:      f.user.ID,
	})
	return foundation, version
}

type foundationJobState string

const (
	// foundationJobQueued has not been picked up by a provisioner.
	foundationJobQueued foundationJobState = "queued"
	// foundationJobRunning was picked up and has not completed.
	foundationJobRunning foundationJobState = "running"
	// foundationJobSucceeded was picked up and completed with no error.
	foundationJobSucceeded foundationJobState = "succeeded"
	// foundationJobFailed was picked up and completed with an error.
	foundationJobFailed foundationJobState = "failed"
	// foundationJobCanceledWhileQueued completed without being picked up.
	foundationJobCanceledWhileQueued foundationJobState = "canceled-while-queued"
	// foundationJobCanceling was picked up and canceled, and has not
	// completed.
	foundationJobCanceling foundationJobState = "canceling"
	// foundationJobCanceledWhileRunning was picked up and canceled, and
	// completed with no error.
	foundationJobCanceledWhileRunning foundationJobState = "canceled-while-running"
)

// foundationJobErrorCode is the error code of a job in foundationJobFailed.
var foundationJobErrorCode = sql.NullString{String: "TEST_ERROR_CODE", Valid: true}

func (f foundationBuildFixture) job(t *testing.T, state foundationJobState) database.ProvisionerJob {
	t.Helper()

	now := sql.NullTime{Time: dbtime.Now(), Valid: true}
	seed := database.ProvisionerJob{
		OrganizationID: f.org.ID,
		InitiatorID:    f.user.ID,
		Type:           database.ProvisionerJobTypeFoundationBuild,
	}
	if state != foundationJobQueued && state != foundationJobCanceledWhileQueued {
		seed.StartedAt = now
		seed.WorkerID = uuid.NullUUID{UUID: uuid.New(), Valid: true}
	}
	switch state {
	case foundationJobQueued, foundationJobRunning:
	case foundationJobSucceeded:
		seed.CompletedAt = now
	case foundationJobFailed:
		seed.CompletedAt = now
		seed.Error = sql.NullString{String: "terraform failed", Valid: true}
		seed.ErrorCode = foundationJobErrorCode
	case foundationJobCanceledWhileQueued, foundationJobCanceledWhileRunning:
		seed.CanceledAt = now
		seed.CompletedAt = now
	case foundationJobCanceling:
		seed.CanceledAt = now
	default:
		t.Fatalf("unknown job state %q", state)
	}
	return dbgen.ProvisionerJob(t, f.db, nil, seed)
}

// buildParams returns the arguments for a build of the given foundation,
// with a new job in the given state.
func (f foundationBuildFixture) buildParams(t *testing.T, foundation database.Foundation, version database.FoundationVersion, action database.FoundationBuildAction, state foundationJobState) database.InsertFoundationBuildParams {
	t.Helper()

	now := dbtime.Now()
	params := database.InsertFoundationBuildParams{
		ID:                  uuid.New(),
		CreatedAt:           now,
		UpdatedAt:           now,
		FoundationID:        foundation.ID,
		OrganizationID:      foundation.OrganizationID,
		FoundationVersionID: version.ID,
		Action:              action,
		InitiatorID:         f.user.ID,
		JobID:               f.job(t, state).ID,
	}
	if action == database.FoundationBuildActionPlan {
		params.PlanMode = database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeNormal, Valid: true}
	}
	return params
}

// build inserts a build of the fixture's foundation with the payload the seed
// holds and a new job in the given state.
func (f foundationBuildFixture) build(t *testing.T, seed database.FoundationBuildTable, state foundationJobState) database.FoundationBuild {
	t.Helper()

	seed.FoundationID = f.foundation.ID
	seed.FoundationVersionID = f.version.ID
	seed.InitiatorID = f.user.ID
	seed.JobID = f.job(t, state).ID
	return dbgen.FoundationBuild(t, f.db, seed)
}

// newFoundationBuild inserts a successful Apply of the foundation.
func (f foundationDependentsFixture) newFoundationBuild(t *testing.T, foundation database.Foundation) database.FoundationBuild {
	t.Helper()

	version := dbgen.FoundationVersion(t, f.db, database.FoundationVersion{
		FoundationID: foundation.ID,
		FileID:       f.file.ID,
		CreatedBy:    f.user.ID,
	})
	job := dbgen.ProvisionerJob(t, f.db, nil, database.ProvisionerJob{
		OrganizationID: f.org.ID,
		InitiatorID:    f.user.ID,
		Type:           database.ProvisionerJobTypeFoundationBuild,
	})
	return dbgen.FoundationBuild(t, f.db, database.FoundationBuildTable{
		FoundationID:        foundation.ID,
		OrganizationID:      foundation.OrganizationID,
		FoundationVersionID: version.ID,
		Action:              database.FoundationBuildActionApply,
		InitiatorID:         f.user.ID,
		JobID:               job.ID,
	})
}

// pinnedBuild inserts a build of the workspace whose job has the given status
// and which stores the given state. It pins the given foundation builds.
func (f foundationDependentsFixture) pinnedBuild(
	t *testing.T, workspace database.WorkspaceTable, number int32, transition database.WorkspaceTransition,
	status database.ProvisionerJobStatus, state []byte, pins ...database.FoundationBuild,
) database.WorkspaceBuild {
	t.Helper()

	return f.pinnedBuildWithJob(t, workspace, f.templateVersion.ID, number, transition, jobWithStatus(t, status), state, pins...)
}

// jobWithStatus returns a job that has the given status once it is inserted.
func jobWithStatus(t *testing.T, status database.ProvisionerJobStatus) database.ProvisionerJob {
	t.Helper()

	now := sql.NullTime{Time: dbtime.Now(), Valid: true}
	job := database.ProvisionerJob{StartedAt: now}
	switch status {
	case database.ProvisionerJobStatusRunning:
	case database.ProvisionerJobStatusSucceeded:
		job.CompletedAt = now
	case database.ProvisionerJobStatusFailed:
		job.CompletedAt = now
		job.Error = sql.NullString{String: "terraform failed", Valid: true}
	case database.ProvisionerJobStatusCanceling:
		job.CanceledAt = now
	case database.ProvisionerJobStatusCanceled:
		job.CanceledAt = now
		job.CompletedAt = now
	default:
		t.Fatalf("unsupported job status %q", status)
	}
	return job
}

// pinnedBuildWithJob is pinnedBuild with the given template version and job.
func (f foundationDependentsFixture) pinnedBuildWithJob(
	t *testing.T, workspace database.WorkspaceTable, templateVersionID uuid.UUID, number int32,
	transition database.WorkspaceTransition, job database.ProvisionerJob, state []byte, pins ...database.FoundationBuild,
) database.WorkspaceBuild {
	t.Helper()

	job.OrganizationID = f.org.ID
	job.InitiatorID = f.user.ID
	job.Type = database.ProvisionerJobTypeWorkspaceBuild
	build := dbgen.WorkspaceBuild(t, f.db, database.WorkspaceBuild{
		WorkspaceID:       workspace.ID,
		TemplateVersionID: templateVersionID,
		BuildNumber:       number,
		Transition:        transition,
		InitiatorID:       f.user.ID,
		JobID:             dbgen.ProvisionerJob(t, f.db, nil, job).ID,
	})
	if state == nil {
		// The update query stores a nil state as zero bytes.
		_, err := f.sqlDB.ExecContext(context.Background(), `UPDATE workspace_builds SET provisioner_state = NULL WHERE id = $1`, build.ID)
		require.NoError(t, err)
	} else {
		err := f.db.UpdateWorkspaceBuildProvisionerStateByID(context.Background(), database.UpdateWorkspaceBuildProvisionerStateByIDParams{
			ID:               build.ID,
			ProvisionerState: state,
			UpdatedAt:        dbtime.Now(),
		})
		require.NoError(t, err)
	}
	for _, pin := range pins {
		f.pin(context.Background(), t, build.ID, pin.ID)
	}
	return build
}

func (f foundationDependentsFixture) pins(ctx context.Context, t *testing.T, buildIDs ...uuid.UUID) []database.WorkspaceBuildFoundationBuild {
	t.Helper()

	pins, err := f.db.GetWorkspaceBuildFoundationBuildsByWorkspaceBuildIDs(ctx, buildIDs)
	require.NoError(t, err)
	return pins
}

func pinOf(buildID uuid.UUID, foundationBuild database.FoundationBuild) database.WorkspaceBuildFoundationBuild {
	return database.WorkspaceBuildFoundationBuild{
		WorkspaceBuildID:  buildID,
		FoundationID:      foundationBuild.FoundationID,
		FoundationBuildID: foundationBuild.ID,
	}
}

func TestWorkspaceBuildFoundationBuilds(t *testing.T) {
	t.Parallel()

	f := newFoundationDependentsFixture(t)
	setupCtx := testutil.Context(t, testutil.WaitShort)
	attached := f.template(setupCtx, t, "attached", f.foundation.ID)
	detached := f.template(setupCtx, t, "detached", uuid.Nil)

	t.Run("Insert", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		start := f.pinnedBuild(t, f.workspace(t, attached), 1, database.WorkspaceTransitionStart, database.ProvisionerJobStatusRunning, nil)
		insert := func(buildID, foundationBuildID uuid.UUID) int64 {
			rows, err := f.db.InsertWorkspaceBuildFoundationBuild(ctx, database.InsertWorkspaceBuildFoundationBuildParams{
				WorkspaceBuildID:  buildID,
				FoundationBuildID: foundationBuildID,
			})
			require.NoError(t, err)
			return rows
		}

		// Only an apply of the foundation of the template of the build's
		// workspace is written.
		plan := dbgen.FoundationBuild(t, f.db, database.FoundationBuildTable{
			FoundationID:        f.foundation.ID,
			OrganizationID:      f.org.ID,
			FoundationVersionID: f.build.FoundationVersionID,
			Action:              database.FoundationBuildActionPlan,
			InitiatorID:         f.user.ID,
			JobID: dbgen.ProvisionerJob(t, f.db, nil, database.ProvisionerJob{
				OrganizationID: f.org.ID,
				InitiatorID:    f.user.ID,
				Type:           database.ProvisionerJobTypeFoundationBuild,
			}).ID,
		})
		require.EqualValues(t, 0, insert(start.ID, plan.ID), "a plan of the template's foundation")
		require.EqualValues(t, 0, insert(start.ID, f.otherBuild.ID), "an apply of another foundation")
		unattached := f.pinnedBuild(t, f.workspace(t, detached), 1, database.WorkspaceTransitionStart, database.ProvisionerJobStatusRunning, nil)
		require.EqualValues(t, 0, insert(unattached.ID, f.build.ID), "a template attached to no foundation")
		require.Empty(t, f.pins(ctx, t, start.ID, unattached.ID))

		require.EqualValues(t, 1, insert(start.ID, f.build.ID))
		require.Equal(t, []database.WorkspaceBuildFoundationBuild{pinOf(start.ID, f.build)}, f.pins(ctx, t, start.ID))

		// A build pins at most one build of each foundation.
		_, err := f.db.InsertWorkspaceBuildFoundationBuild(ctx, database.InsertWorkspaceBuildFoundationBuildParams{
			WorkspaceBuildID:  start.ID,
			FoundationBuildID: f.newFoundationBuild(t, f.foundation).ID,
		})
		require.True(t, database.IsUniqueViolation(err, database.UniqueWorkspaceBuildFoundationBuildsPkey), "got %v", err)
	})

	t.Run("Get", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		workspace := f.workspace(t, attached)
		first := f.pinnedBuild(t, workspace, 1, database.WorkspaceTransitionStart, database.ProvisionerJobStatusSucceeded, nil, f.build, f.otherBuild)
		second := f.pinnedBuild(t, workspace, 2, database.WorkspaceTransitionStop, database.ProvisionerJobStatusSucceeded, nil, f.build)
		unlisted := f.pinnedBuild(t, workspace, 3, database.WorkspaceTransitionStart, database.ProvisionerJobStatusSucceeded, nil, f.build)

		want := []database.WorkspaceBuildFoundationBuild{
			pinOf(first.ID, f.build),
			pinOf(first.ID, f.otherBuild),
			pinOf(second.ID, f.build),
		}
		slices.SortFunc(want, func(a, b database.WorkspaceBuildFoundationBuild) int {
			if c := bytes.Compare(a.WorkspaceBuildID[:], b.WorkspaceBuildID[:]); c != 0 {
				return c
			}
			return bytes.Compare(a.FoundationID[:], b.FoundationID[:])
		})
		require.Equal(t, want, f.pins(ctx, t, second.ID, first.ID))
		require.Equal(t, []database.WorkspaceBuildFoundationBuild{pinOf(unlisted.ID, f.build)}, f.pins(ctx, t, unlisted.ID))
	})

	// The copy finds the previous build: the build of the same workspace
	// with the build number one lower.
	t.Run("Copy", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		copyPins := func(build database.WorkspaceBuild) []database.WorkspaceBuildFoundationBuild {
			copied, err := f.db.CopyWorkspaceBuildFoundationBuilds(ctx, build.ID)
			require.NoError(t, err)
			return copied
		}
		workspace := f.workspace(t, attached)
		first := f.pinnedBuild(t, workspace, 1, database.WorkspaceTransitionStart, database.ProvisionerJobStatusSucceeded, nil, f.build, f.otherBuild)
		require.Empty(t, copyPins(first), "a first build")

		second := f.pinnedBuild(t, workspace, 2, database.WorkspaceTransitionStop, database.ProvisionerJobStatusRunning, nil)
		want := []database.WorkspaceBuildFoundationBuild{pinOf(second.ID, f.build), pinOf(second.ID, f.otherBuild)}
		require.ElementsMatch(t, want, copyPins(second))
		require.ElementsMatch(t, want, f.pins(ctx, t, second.ID))
		require.Len(t, f.pins(ctx, t, first.ID), 2, "the copy leaves the previous build as it is")

		// The build two lower is not read: the previous build here pins
		// nothing.
		third := f.pinnedBuild(t, workspace, 3, database.WorkspaceTransitionStart, database.ProvisionerJobStatusSucceeded, nil)
		fourth := f.pinnedBuild(t, workspace, 4, database.WorkspaceTransitionStop, database.ProvisionerJobStatusRunning, nil)
		require.Empty(t, copyPins(fourth))
		require.Empty(t, f.pins(ctx, t, third.ID, fourth.ID))

		// A build of another workspace copies from its own previous build.
		other := f.workspace(t, attached)
		f.pinnedBuild(t, other, 1, database.WorkspaceTransitionStart, database.ProvisionerJobStatusSucceeded, nil)
		otherSecond := f.pinnedBuild(t, other, 2, database.WorkspaceTransitionStop, database.ProvisionerJobStatusRunning, nil)
		require.Empty(t, copyPins(otherSecond))
	})
}

func TestGetFoundationByIDForShare(t *testing.T) {
	t.Parallel()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	foundation := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})

	const (
		shareLock       = "SELECT id FROM foundations WHERE id = $1 FOR SHARE NOWAIT"
		noKeyUpdateLock = "SELECT id FROM foundations WHERE id = $1 FOR NO KEY UPDATE NOWAIT"
	)
	// tryLock runs one of the queries above, which take a row lock on the
	// foundation and wait for none, in a transaction of its own.
	tryLock := func(ctx context.Context, query string) error {
		tx, err := sqlDB.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = tx.Rollback() }()
		_, err = tx.ExecContext(ctx, query, foundation.ID)
		return err
	}

	ctx := testutil.Context(t, testutil.WaitShort)
	err := db.InTx(func(tx database.Store) error {
		got, err := tx.GetFoundationByIDForShare(ctx, foundation.ID)
		require.NoError(t, err)
		require.Equal(t, foundation.ID, got.ID)

		// Another share lock is granted, and an update lock is not.
		require.NoError(t, tryLock(ctx, shareLock))
		var pqErr *pq.Error
		err = tryLock(ctx, noKeyUpdateLock)
		require.ErrorAs(t, err, &pqErr)
		require.Equal(t, "lock_not_available", pqErr.Code.Name())
		return nil
	}, nil)
	require.NoError(t, err)

	// The lock ends with the transaction.
	require.NoError(t, tryLock(ctx, noKeyUpdateLock))
}

func TestGetFileFoundations(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	ctx := testutil.Context(t, testutil.WaitShort)
	newFile := func() database.File {
		return dbgen.File(t, db, database.File{CreatedBy: user.ID, Hash: uuid.NewString()})
	}

	// A foundation with two versions of the file, and a deleted foundation
	// with one.
	file := newFile()
	foundation := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
	deleted := dbgen.Foundation(t, db, database.Foundation{OrganizationID: org.ID, CreatedBy: user.ID})
	for _, foundationID := range []uuid.UUID{foundation.ID, foundation.ID, deleted.ID} {
		dbgen.FoundationVersion(t, db, database.FoundationVersion{FoundationID: foundationID, FileID: file.ID, CreatedBy: user.ID})
	}
	require.NoError(t, db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{
		ID:        deleted.ID,
		UpdatedAt: dbtime.Now(),
	}))

	got, err := db.GetFileFoundations(ctx, file.ID)
	require.NoError(t, err)
	require.Equal(t, []database.GetFileFoundationsRow{{ID: foundation.ID, OrganizationID: org.ID}}, got)

	// The file of a template version.
	templateFile := newFile()
	dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
		JobID: dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
			OrganizationID: org.ID,
			InitiatorID:    user.ID,
			FileID:         templateFile.ID,
			Type:           database.ProvisionerJobTypeTemplateVersionImport,
		}).ID,
	})
	got, err = db.GetFileFoundations(ctx, templateFile.ID)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestUpdateWorkspaceBuildFoundationBuildsFromPreviousBuild(t *testing.T) {
	t.Parallel()

	f := newFoundationDependentsFixture(t)
	template := f.template(testutil.Context(t, testutil.WaitShort), t, "set-back", f.foundation.ID)
	newer := f.newFoundationBuild(t, f.foundation)
	otherVersion := dbgen.TemplateVersion(t, f.db, database.TemplateVersion{
		OrganizationID: f.org.ID,
		CreatedBy:      f.user.ID,
	})
	state := []byte("state")
	now := sql.NullTime{Time: dbtime.Now(), Valid: true}

	type build struct {
		transition database.WorkspaceTransition
		status     database.ProvisionerJobStatus
		// job, when set, is the build's job in place of one with status.
		job *database.ProvisionerJob
		// otherVersion gives the build another template version than the
		// previous build's.
		otherVersion bool
		state        []byte
		pins         []database.FoundationBuild
	}
	succeeded := func(state []byte, pins ...database.FoundationBuild) *build {
		return &build{transition: database.WorkspaceTransitionStart, status: database.ProvisionerJobStatusSucceeded, state: state, pins: pins}
	}
	start := func(status database.ProvisionerJobStatus, state []byte, pins ...database.FoundationBuild) build {
		return build{transition: database.WorkspaceTransitionStart, status: status, state: state, pins: pins}
	}
	type result = database.UpdateWorkspaceBuildFoundationBuildsFromPreviousBuildRow

	for _, tc := range []struct {
		name string
		// beforePrevious, when set, is the build before the previous build.
		beforePrevious *build
		previous       *build
		build          build
		// managedResourcesEqual is the statement's argument.
		managedResourcesEqual bool
		// want is what the statement returns. The build has the previous
		// build's pins after it when it wrote any, and its own otherwise.
		want result
	}{
		{
			name:     "Failed",
			previous: succeeded(state, f.build),
			build:    start(database.ProvisionerJobStatusFailed, state, newer),
			want:     result{Written: 1, AllButStateHeld: true},
		},
		{
			name:     "Canceled",
			previous: succeeded(state, f.build),
			build:    start(database.ProvisionerJobStatusCanceled, state, newer),
			want:     result{Written: 1, AllButStateHeld: true},
		},
		{
			name:     "StateChanged",
			previous: succeeded(state, f.build),
			build:    start(database.ProvisionerJobStatusFailed, []byte("other state"), newer),
			want:     result{AllButStateHeld: true},
		},
		{
			name:                  "ManagedResourcesEqual",
			previous:              succeeded(state, f.build),
			build:                 start(database.ProvisionerJobStatusFailed, []byte("other state"), newer),
			managedResourcesEqual: true,
			want:                  result{Written: 1, AllButStateHeld: true},
		},
		{
			name:     "PreviousBuildWithoutPin",
			previous: succeeded(state),
			build:    start(database.ProvisionerJobStatusFailed, state, newer),
		},
		{
			// A start with no pin takes the previous build's pins whatever
			// its state and its template version.
			name:     "BuildWithoutPin",
			previous: succeeded(state, f.build),
			build: build{
				transition:   database.WorkspaceTransitionStart,
				status:       database.ProvisionerJobStatusFailed,
				otherVersion: true,
				state:        []byte("other state"),
			},
			want: result{Written: 1, AllButStateHeld: true},
		},
		{
			name:     "OtherFoundation",
			previous: succeeded(state, f.build),
			build:    start(database.ProvisionerJobStatusFailed, state, f.otherBuild),
			want:     result{Removed: 1, Written: 1, AllButStateHeld: true},
		},
		{
			name:     "OtherTemplateVersion",
			previous: succeeded(state, f.build),
			build: build{
				transition:   database.WorkspaceTransitionStart,
				status:       database.ProvisionerJobStatusFailed,
				otherVersion: true,
				state:        state,
				pins:         []database.FoundationBuild{newer},
			},
			managedResourcesEqual: true,
		},
		{
			name:     "SamePins",
			previous: succeeded(state, f.build),
			build:    start(database.ProvisionerJobStatusFailed, state, f.build),
		},
		{
			name:     "Succeeded",
			previous: succeeded(state, f.build),
			build:    start(database.ProvisionerJobStatusSucceeded, state, newer),
		},
		{
			name:     "Canceling",
			previous: succeeded(state, f.build),
			build:    start(database.ProvisionerJobStatusCanceling, state, newer),
		},
		{
			name:     "Stop",
			previous: succeeded(state, f.build),
			build: build{
				transition: database.WorkspaceTransitionStop,
				status:     database.ProvisionerJobStatusFailed,
				state:      state,
				pins:       []database.FoundationBuild{newer},
			},
		},
		{
			name:  "NoPreviousBuild",
			build: start(database.ProvisionerJobStatusFailed, state, newer),
		},
		{
			name:     "NullStateEqualsEmptyState",
			previous: succeeded(nil, f.build),
			build:    start(database.ProvisionerJobStatusFailed, []byte{}, newer),
			want:     result{Written: 1, AllButStateHeld: true},
		},
		{
			name:     "EmptyStateEqualsNullState",
			previous: succeeded([]byte{}, f.build),
			build:    start(database.ProvisionerJobStatusFailed, nil, newer),
			want:     result{Written: 1, AllButStateHeld: true},
		},
		{
			name:     "NullStateEqualsNullState",
			previous: succeeded(nil, f.build),
			build:    start(database.ProvisionerJobStatusFailed, nil, newer),
			want:     result{Written: 1, AllButStateHeld: true},
		},
		{
			// The build two lower is not read: the previous build here pins
			// nothing.
			name:           "BuildBeforePreviousNotRead",
			beforePrevious: succeeded(state, f.build),
			previous:       succeeded(state),
			build:          start(database.ProvisionerJobStatusFailed, state, newer),
		},
		{
			name:     "Running",
			previous: succeeded(state, f.build),
			build:    start(database.ProvisionerJobStatusRunning, state, newer),
		},
		{
			// A job with an error is failed before it completes.
			name:     "FailedNotCompleted",
			previous: succeeded(state, f.build),
			build: build{
				transition: database.WorkspaceTransitionStart,
				job: &database.ProvisionerJob{
					StartedAt: now,
					Error:     sql.NullString{String: "terraform failed", Valid: true},
				},
				state: state,
				pins:  []database.FoundationBuild{newer},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
			workspace := f.workspace(t, template)
			number := int32(1)
			for _, earlier := range []*build{tc.beforePrevious, tc.previous} {
				if earlier == nil {
					continue
				}
				f.pinnedBuild(t, workspace, number, earlier.transition, earlier.status, earlier.state, earlier.pins...)
				number++
			}
			job := tc.build.job
			if job == nil {
				job = new(jobWithStatus(t, tc.build.status))
			}
			versionID := f.templateVersion.ID
			if tc.build.otherVersion {
				versionID = otherVersion.ID
			}
			build := f.pinnedBuildWithJob(t, workspace, versionID, number, tc.build.transition, *job, tc.build.state, tc.build.pins...)
			before := f.pins(ctx, t, build.ID)

			arg := database.UpdateWorkspaceBuildFoundationBuildsFromPreviousBuildParams{
				WorkspaceBuildID:      build.ID,
				ManagedResourcesEqual: tc.managedResourcesEqual,
			}
			got, err := f.db.UpdateWorkspaceBuildFoundationBuildsFromPreviousBuild(ctx, arg)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
			if tc.want.Written == 0 {
				require.Equal(t, before, f.pins(ctx, t, build.ID))
				return
			}
			want := make([]database.WorkspaceBuildFoundationBuild, 0, len(tc.previous.pins))
			for _, pin := range tc.previous.pins {
				want = append(want, pinOf(build.ID, pin))
			}
			require.ElementsMatch(t, want, f.pins(ctx, t, build.ID))

			// A second call finds the pins equal and changes nothing.
			got, err = f.db.UpdateWorkspaceBuildFoundationBuildsFromPreviousBuild(ctx, arg)
			require.NoError(t, err)
			require.Zero(t, got)
		})
	}
}

func TestInsertFoundationBuild(t *testing.T) {
	t.Parallel()

	t.Run("NumbersFromOnePerFoundation", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		other, otherVersion := f.newFoundation(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		insert := func(foundation database.Foundation, version database.FoundationVersion) database.FoundationBuild {
			params := f.buildParams(t, foundation, version, database.FoundationBuildActionPlan, foundationJobQueued)
			// A time no other write to the foundation uses.
			params.UpdatedAt = params.CreatedAt.Add(time.Hour)
			require.NoError(t, f.db.InsertFoundationBuild(ctx, params))
			build, err := f.db.GetFoundationBuildByID(ctx, params.ID)
			require.NoError(t, err)
			return build
		}

		first := insert(f.foundation, f.version)
		require.EqualValues(t, 1, first.BuildNumber)
		second := insert(f.foundation, f.version)
		require.EqualValues(t, 2, second.BuildNumber)

		// Another foundation has its own numbers.
		otherFirst := insert(other, otherVersion)
		require.EqualValues(t, 1, otherFirst.BuildNumber)

		// The insert writes the foundation's row.
		foundation, err := f.db.GetFoundationByID(ctx, f.foundation.ID)
		require.NoError(t, err)
		require.True(t, second.UpdatedAt.Equal(foundation.UpdatedAt), "foundation updated_at %s, build updated_at %s", foundation.UpdatedAt, second.UpdatedAt)
	})

	// Inserts that hold the foundation's row lock take consecutive numbers,
	// however many run at once.
	t.Run("ConcurrentUnderRowLock", func(t *testing.T) {
		t.Parallel()

		const inserts = 8
		f := newFoundationBuildFixture(t)
		params := make([]database.InsertFoundationBuildParams, inserts)
		for i := range params {
			params[i] = f.buildParams(t, f.foundation, f.version, database.FoundationBuildActionPlan, foundationJobQueued)
		}
		ctx := testutil.Context(t, testutil.WaitMedium)

		start := make(chan struct{})
		var eg errgroup.Group
		for _, arg := range params {
			eg.Go(func() error {
				<-start
				return f.db.InTx(func(tx database.Store) error {
					if _, err := tx.GetFoundationByIDForUpdate(ctx, arg.FoundationID); err != nil {
						return xerrors.Errorf("lock foundation: %w", err)
					}
					if err := tx.InsertFoundationBuild(ctx, arg); err != nil {
						return xerrors.Errorf("insert build: %w", err)
					}
					return nil
				}, nil)
			})
		}
		close(start)
		require.NoError(t, eg.Wait())

		builds, err := f.db.GetFoundationBuildsByFoundationID(ctx, database.GetFoundationBuildsByFoundationIDParams{FoundationID: f.foundation.ID})
		require.NoError(t, err)
		require.Equal(t, []int32{8, 7, 6, 5, 4, 3, 2, 1}, slice.List(builds, func(b database.FoundationBuild) int32 { return b.BuildNumber }))
	})

	// An insert without the row lock waits for the holder of the lock, and
	// fails on the build number once the holder has inserted. The holder's
	// insert does not wait for it.
	t.Run("WithoutRowLockFailsAlone", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		holderParams := f.buildParams(t, f.foundation, f.version, database.FoundationBuildActionPlan, foundationJobQueued)
		unlockedParams := f.buildParams(t, f.foundation, f.version, database.FoundationBuildActionPlan, foundationJobQueued)
		ctx := testutil.Context(t, testutil.WaitMedium)

		locked := make(chan struct{})
		unlockedWaits := make(chan struct{})
		holderErr := make(chan error, 1)
		go func() {
			holderErr <- f.db.InTx(func(tx database.Store) error {
				if _, err := tx.GetFoundationByIDForUpdate(ctx, holderParams.FoundationID); err != nil {
					return xerrors.Errorf("lock foundation: %w", err)
				}
				close(locked)
				select {
				case <-unlockedWaits:
				case <-ctx.Done():
					return ctx.Err()
				}
				return tx.InsertFoundationBuild(ctx, holderParams)
			}, nil)
		}()
		select {
		case <-locked:
		case err := <-holderErr:
			require.FailNow(t, "transaction ended before it took the lock", "error: %v", err)
		case <-ctx.Done():
			require.FailNow(t, "timed out waiting for the lock")
		}

		unlockedErr := make(chan error, 1)
		go func() {
			unlockedErr <- f.db.InsertFoundationBuild(ctx, unlockedParams)
		}()
		// The holder inserts only after the other insert waits, so the two
		// cannot run one after the other by chance.
		require.Eventually(t, func() bool {
			if len(unlockedErr) > 0 {
				return true
			}
			var waiting bool
			err := f.sqlDB.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%InsertFoundationBuild%'
			)`).Scan(&waiting)
			return err == nil && waiting
		}, testutil.WaitShort, testutil.IntervalFast)
		close(unlockedWaits)

		require.NoError(t, testutil.RequireReceive(ctx, t, holderErr))
		err := testutil.RequireReceive(ctx, t, unlockedErr)
		require.True(t, database.IsUniqueViolation(err, database.UniqueFoundationBuildsFoundationIDBuildNumberKey), "unexpected error: %v", err)
	})

	// A repeatable read transaction that began before a build was inserted
	// cannot lock the foundation afterwards.
	t.Run("FailsLockOfEarlierRepeatableRead", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		snapshotTaken := make(chan struct{})
		buildInserted := make(chan struct{})
		txErr := make(chan error, 1)
		go func() {
			txErr <- f.db.InTx(func(tx database.Store) error {
				// The first read fixes the transaction's snapshot.
				if _, err := tx.GetFoundationByID(ctx, f.foundation.ID); err != nil {
					return xerrors.Errorf("read foundation: %w", err)
				}
				close(snapshotTaken)
				select {
				case <-buildInserted:
				case <-ctx.Done():
					return ctx.Err()
				}
				_, err := tx.GetFoundationByIDForUpdate(ctx, f.foundation.ID)
				return err
			}, &database.TxOptions{Isolation: sql.LevelRepeatableRead})
		}()

		select {
		case <-snapshotTaken:
		case err := <-txErr:
			require.FailNow(t, "transaction ended before its first read", "error: %v", err)
		case <-ctx.Done():
			require.FailNow(t, "timed out waiting for the transaction's first read")
		}
		// Another transaction inserts a build.
		f.build(t, database.FoundationBuildTable{}, foundationJobQueued)
		close(buildInserted)

		err := testutil.RequireReceive(ctx, t, txErr)
		require.True(t, database.IsSerializedError(err), "unexpected error: %v", err)
	})
}

func TestFoundationBuildPayloads(t *testing.T) {
	t.Parallel()

	f := newFoundationBuildFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	// A key ID that no dbcrypt key has. Storing it would break a foreign key.
	missingKey := sql.NullString{String: "missing-key", Valid: true}
	require.NoError(t, f.db.InsertDBCryptKey(ctx, database.InsertDBCryptKeyParams{Number: 1, ActiveKeyDigest: "key", Test: "test"}))
	key := sql.NullString{String: "key", Valid: true}

	// An empty state is no state: the build holds none, and the key ID given
	// with it is dropped.
	plan := f.build(t, database.FoundationBuildTable{
		Action:                database.FoundationBuildActionPlan,
		ProvisionerState:      []byte{},
		ProvisionerStateKeyID: missingKey,
	}, foundationJobSucceeded)
	require.False(t, plan.HasState)
	require.False(t, plan.HasPlanFile)
	require.False(t, plan.HasOutputs)
	require.Equal(t, database.NullFoundationPlanMode{FoundationPlanMode: database.FoundationPlanModeNormal, Valid: true}, plan.PlanMode)
	state, err := f.db.GetFoundationBuildProvisionerStateByID(ctx, plan.ID)
	require.NoError(t, err)
	require.Empty(t, state.ProvisionerState)
	require.False(t, state.ProvisionerStateKeyID.Valid)

	// The same holds for the plan file. A plan result with no plan file
	// stores its diff.
	rows, err := f.db.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
		ID:            plan.ID,
		PlanFile:      []byte{},
		PlanFileKeyID: missingKey,
		PlanDiff:      sql.NullString{String: "diff", Valid: true},
		UpdatedAt:     dbtime.Now(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	plan, err = f.db.GetFoundationBuildByID(ctx, plan.ID)
	require.NoError(t, err)
	require.False(t, plan.HasPlanFile)
	planFile, err := f.db.GetFoundationBuildPlanFileByID(ctx, plan.ID)
	require.NoError(t, err)
	require.Empty(t, planFile.PlanFile)
	require.False(t, planFile.PlanFileKeyID.Valid)
	require.Equal(t, f.foundation.ID, planFile.FoundationID)
	require.Equal(t, f.foundation.OrganizationID, planFile.OrganizationID)
	diff, err := f.db.GetFoundationBuildPlanDiffByID(ctx, plan.ID)
	require.NoError(t, err)
	require.Equal(t, sql.NullString{String: "diff", Valid: true}, diff.PlanDiff)
	require.False(t, diff.PlanDiffKeyID.Valid)
	require.Equal(t, f.foundation.ID, diff.FoundationID)
	require.Equal(t, f.foundation.OrganizationID, diff.OrganizationID)

	// A plan result with a plan file stores it with the key ID, the module
	// files and the summary. Its diff is stored with the key ID too.
	rows, err = f.db.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
		ID:            plan.ID,
		PlanFile:      []byte("plan file"),
		PlanFileKeyID: key,
		ModuleFilesID: uuid.NullUUID{UUID: f.file.ID, Valid: true},
		PlanSummary:   pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"add": 1}`), Valid: true},
		PlanDiff:      sql.NullString{String: "diff", Valid: true},
		PlanDiffKeyID: key,
		UpdatedAt:     dbtime.Now(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	plan, err = f.db.GetFoundationBuildByID(ctx, plan.ID)
	require.NoError(t, err)
	require.True(t, plan.HasPlanFile)
	require.Equal(t, uuid.NullUUID{UUID: f.file.ID, Valid: true}, plan.ModuleFilesID)
	require.JSONEq(t, `{"add": 1}`, string(plan.PlanSummary.RawMessage))
	planFile, err = f.db.GetFoundationBuildPlanFileByID(ctx, plan.ID)
	require.NoError(t, err)
	require.Equal(t, []byte("plan file"), planFile.PlanFile)
	require.Equal(t, key, planFile.PlanFileKeyID)
	diff, err = f.db.GetFoundationBuildPlanDiffByID(ctx, plan.ID)
	require.NoError(t, err)
	require.Equal(t, sql.NullString{String: "diff", Valid: true}, diff.PlanDiff)
	require.Equal(t, key, diff.PlanDiffKeyID)

	// An empty diff is no diff, and the key ID given with it is dropped.
	rows, err = f.db.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
		ID:            plan.ID,
		PlanFile:      []byte("plan file"),
		PlanFileKeyID: key,
		PlanDiff:      sql.NullString{String: "", Valid: true},
		PlanDiffKeyID: missingKey,
		UpdatedAt:     dbtime.Now(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	diff, err = f.db.GetFoundationBuildPlanDiffByID(ctx, plan.ID)
	require.NoError(t, err)
	require.False(t, diff.PlanDiff.Valid)
	require.False(t, diff.PlanDiffKeyID.Valid)

	// An Apply that stores state and outputs holds both, with their key IDs.
	apply := f.build(t, database.FoundationBuildTable{
		Action:                database.FoundationBuildActionApply,
		PlanBuildID:           uuid.NullUUID{UUID: plan.ID, Valid: true},
		ProvisionerState:      []byte("state of the apply"),
		ProvisionerStateKeyID: key,
		Outputs:               []byte("outputs of the apply"),
		OutputsKeyID:          key,
	}, foundationJobSucceeded)
	require.True(t, apply.HasState)
	require.True(t, apply.HasOutputs)
	require.Equal(t, uuid.NullUUID{UUID: plan.ID, Valid: true}, apply.PlanBuildID)
	requireApplyHoldsBoth := func() {
		t.Helper()
		state, err := f.db.GetFoundationBuildProvisionerStateByID(ctx, apply.ID)
		require.NoError(t, err)
		require.Equal(t, []byte("state of the apply"), state.ProvisionerState)
		require.Equal(t, key, state.ProvisionerStateKeyID)
		outputs, err := f.db.GetFoundationBuildOutputsByID(ctx, apply.ID)
		require.NoError(t, err)
		require.Equal(t, []byte("outputs of the apply"), outputs.Outputs)
		require.Equal(t, key, outputs.OutputsKeyID)
	}
	requireApplyHoldsBoth()

	// A second store with no state and no outputs keeps what the Apply
	// holds, with the key IDs.
	rows, err = f.db.UpdateFoundationBuildStateAndOutputsByID(ctx, database.UpdateFoundationBuildStateAndOutputsByIDParams{
		ID:                    apply.ID,
		ProvisionerState:      []byte{},
		ProvisionerStateKeyID: missingKey,
		Outputs:               []byte{},
		OutputsKeyID:          missingKey,
		UpdatedAt:             dbtime.Now(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	requireApplyHoldsBoth()

	// A build's state is written once: a second store with another state
	// keeps the state that the Apply holds, with its key ID.
	rows, err = f.db.UpdateFoundationBuildStateAndOutputsByID(ctx, database.UpdateFoundationBuildStateAndOutputsByIDParams{
		ID:                    apply.ID,
		ProvisionerState:      []byte("another state"),
		ProvisionerStateKeyID: missingKey,
		Outputs:               []byte{},
		OutputsKeyID:          missingKey,
		UpdatedAt:             dbtime.Now(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	requireApplyHoldsBoth()

	// A later Apply that stores no state and no outputs holds neither.
	failed := f.build(t, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, foundationJobFailed)
	rows, err = f.db.UpdateFoundationBuildStateAndOutputsByID(ctx, database.UpdateFoundationBuildStateAndOutputsByIDParams{
		ID:                    failed.ID,
		ProvisionerState:      []byte{},
		ProvisionerStateKeyID: missingKey,
		Outputs:               []byte{},
		OutputsKeyID:          missingKey,
		UpdatedAt:             dbtime.Now(),
	})
	require.NoError(t, err)
	require.EqualValues(t, 1, rows)
	failed, err = f.db.GetFoundationBuildByID(ctx, failed.ID)
	require.NoError(t, err)
	require.False(t, failed.HasState)
	require.False(t, failed.HasOutputs)

	// At pick-up a build records the state build it starts from.
	require.NoError(t, f.db.UpdateFoundationBuildInputStateBuildIDByID(ctx, database.UpdateFoundationBuildInputStateBuildIDByIDParams{
		ID:                failed.ID,
		InputStateBuildID: uuid.NullUUID{UUID: apply.ID, Valid: true},
		UpdatedAt:         dbtime.Now(),
	}))
	failed, err = f.db.GetFoundationBuildByID(ctx, failed.ID)
	require.NoError(t, err)
	require.Equal(t, uuid.NullUUID{UUID: apply.ID, Valid: true}, failed.InputStateBuildID)

	// A Plan inserted with state holds it at once, and can name itself as the
	// build whose state it read.
	pushedID := uuid.New()
	pushed := f.build(t, database.FoundationBuildTable{
		ID:                    pushedID,
		Action:                database.FoundationBuildActionPlan,
		InputStateBuildID:     uuid.NullUUID{UUID: pushedID, Valid: true},
		ProvisionerState:      []byte("pushed state"),
		ProvisionerStateKeyID: key,
	}, foundationJobQueued)
	require.True(t, pushed.HasState)
	require.Equal(t, uuid.NullUUID{UUID: pushedID, Valid: true}, pushed.InputStateBuildID)
	state, err = f.db.GetFoundationBuildProvisionerStateByID(ctx, pushed.ID)
	require.NoError(t, err)
	require.Equal(t, []byte("pushed state"), state.ProvisionerState)
	require.Equal(t, key, state.ProvisionerStateKeyID)
}

// TestFoundationBuildResultStores checks which builds each of the two result
// stores writes, and the row count each reports.
func TestFoundationBuildResultStores(t *testing.T) {
	t.Parallel()

	f := newFoundationBuildFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	plan := f.build(t, database.FoundationBuildTable{Action: database.FoundationBuildActionPlan}, foundationJobSucceeded)
	apply := f.build(t, database.FoundationBuildTable{Action: database.FoundationBuildActionApply}, foundationJobSucceeded)
	destroy := f.build(t, database.FoundationBuildTable{Action: database.FoundationBuildActionDestroy}, foundationJobSucceeded)
	missing := uuid.New()

	storePlanResult := func(id uuid.UUID) int64 {
		rows, err := f.db.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
			ID:        id,
			PlanFile:  []byte("plan file"),
			PlanDiff:  sql.NullString{String: "diff", Valid: true},
			UpdatedAt: dbtime.Now(),
		})
		require.NoError(t, err)
		return rows
	}
	storeStateAndOutputs := func(id uuid.UUID) int64 {
		rows, err := f.db.UpdateFoundationBuildStateAndOutputsByID(ctx, database.UpdateFoundationBuildStateAndOutputsByIDParams{
			ID:               id,
			ProvisionerState: []byte("state"),
			Outputs:          []byte("outputs"),
			UpdatedAt:        dbtime.Now(),
		})
		require.NoError(t, err)
		return rows
	}
	stored := func(id uuid.UUID) database.FoundationBuild {
		build, err := f.db.GetFoundationBuildByID(ctx, id)
		require.NoError(t, err)
		return build
	}

	require.EqualValues(t, 1, storePlanResult(plan.ID))
	require.EqualValues(t, 0, storePlanResult(apply.ID))
	require.EqualValues(t, 0, storePlanResult(destroy.ID))
	require.EqualValues(t, 0, storePlanResult(missing))

	require.EqualValues(t, 1, storeStateAndOutputs(apply.ID))
	require.EqualValues(t, 1, storeStateAndOutputs(destroy.ID))
	require.EqualValues(t, 0, storeStateAndOutputs(plan.ID))
	require.EqualValues(t, 0, storeStateAndOutputs(missing))

	// A build that a store reported no row for holds none of its values.
	plan = stored(plan.ID)
	require.True(t, plan.HasPlanFile)
	require.False(t, plan.HasState)
	require.False(t, plan.HasOutputs)
	for _, id := range []uuid.UUID{apply.ID, destroy.ID} {
		build := stored(id)
		require.True(t, build.HasState)
		require.False(t, build.HasPlanFile)
	}
}

func TestGetFoundationJobPayloadSizes(t *testing.T) {
	t.Parallel()

	f := newFoundationBuildFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	// A second version of the foundation with files of 5 bytes.
	file := dbgen.File(t, f.db, database.File{Hash: uuid.NewString(), CreatedBy: f.user.ID, Data: []byte("files")})
	version := dbgen.FoundationVersion(t, f.db, database.FoundationVersion{
		FoundationID:   f.foundation.ID,
		OrganizationID: f.org.ID,
		FileID:         file.ID,
		CreatedBy:      f.user.ID,
	})
	plan := f.build(t, database.FoundationBuildTable{
		Action:   database.FoundationBuildActionPlan,
		PlanFile: []byte("a plan file"),
	}, foundationJobSucceeded)
	apply := f.build(t, database.FoundationBuildTable{
		Action:           database.FoundationBuildActionApply,
		ProvisionerState: []byte("a state"),
	}, foundationJobSucceeded)
	nullID := func(id uuid.UUID) uuid.NullUUID { return uuid.NullUUID{UUID: id, Valid: true} }

	sizes, err := f.db.GetFoundationJobPayloadSizes(ctx, database.GetFoundationJobPayloadSizesParams{
		FoundationVersionID: version.ID,
		PlanBuildID:         nullID(plan.ID),
		StateBuildID:        nullID(apply.ID),
	})
	require.NoError(t, err)
	require.Equal(t, database.GetFoundationJobPayloadSizesRow{
		FoundationID:      f.foundation.ID,
		OrganizationID:    f.org.ID,
		VersionFilesBytes: 5,
		PlanFileBytes:     11,
		StateBytes:        7,
	}, sizes)

	// A build that is not named counts 0, and so does one that holds no
	// such payload: the Apply holds no plan file, and the Plan no state.
	for _, arg := range []database.GetFoundationJobPayloadSizesParams{
		{FoundationVersionID: version.ID},
		{FoundationVersionID: version.ID, PlanBuildID: nullID(apply.ID), StateBuildID: nullID(plan.ID)},
	} {
		sizes, err = f.db.GetFoundationJobPayloadSizes(ctx, arg)
		require.NoError(t, err)
		require.EqualValues(t, 5, sizes.VersionFilesBytes)
		require.Zero(t, sizes.PlanFileBytes)
		require.Zero(t, sizes.StateBytes)
	}

	// The builds of another foundation count 0 with a version of this one.
	other, otherVersion := f.newFoundation(t)
	sizes, err = f.db.GetFoundationJobPayloadSizes(ctx, database.GetFoundationJobPayloadSizesParams{
		FoundationVersionID: otherVersion.ID,
		PlanBuildID:         nullID(plan.ID),
		StateBuildID:        nullID(apply.ID),
	})
	require.NoError(t, err)
	require.Equal(t, database.GetFoundationJobPayloadSizesRow{
		FoundationID:   other.ID,
		OrganizationID: f.org.ID,
	}, sizes)

	_, err = f.db.GetFoundationJobPayloadSizes(ctx, database.GetFoundationJobPayloadSizesParams{FoundationVersionID: uuid.New()})
	require.ErrorIs(t, err, sql.ErrNoRows)
}

func TestGetFoundationBuildsByFoundationID(t *testing.T) {
	t.Parallel()

	f := newFoundationBuildFixture(t)
	builds := make([]database.FoundationBuild, 5)
	for i := range builds {
		builds[i] = f.build(t, database.FoundationBuildTable{}, foundationJobQueued)
	}
	// Another foundation, with builds of its own.
	other := f
	other.foundation, other.version = f.newFoundation(t)
	var otherNewest database.FoundationBuild
	for range 3 {
		otherNewest = other.build(t, database.FoundationBuildTable{}, foundationJobQueued)
	}
	ctx := testutil.Context(t, testutil.WaitShort)

	numbers := func(arg database.GetFoundationBuildsByFoundationIDParams) []int32 {
		arg.FoundationID = f.foundation.ID
		page, err := f.db.GetFoundationBuildsByFoundationID(ctx, arg)
		require.NoError(t, err)
		return slice.List(page, func(b database.FoundationBuild) int32 { return b.BuildNumber })
	}

	require.Equal(t, []int32{5, 4, 3, 2, 1}, numbers(database.GetFoundationBuildsByFoundationIDParams{}))
	require.Equal(t, []int32{4, 3}, numbers(database.GetFoundationBuildsByFoundationIDParams{OffsetOpt: 1, LimitOpt: 2}))
	// The page after build 4 starts at build 3.
	require.Equal(t, []int32{3, 2}, numbers(database.GetFoundationBuildsByFoundationIDParams{AfterID: builds[3].ID, LimitOpt: 2}))
	// A build of another foundation is not a cursor.
	require.Empty(t, numbers(database.GetFoundationBuildsByFoundationIDParams{AfterID: otherNewest.ID}))
}

func TestGetLatestSucceededFoundationApplyByFoundationID(t *testing.T) {
	t.Parallel()

	const (
		plan    = database.FoundationBuildActionPlan
		apply   = database.FoundationBuildActionApply
		destroy = database.FoundationBuildActionDestroy
	)
	type buildSpec struct {
		action database.FoundationBuildAction
		job    foundationJobState
	}

	// Each case lists builds in build number order, starting at 1, and names
	// the build number of the build the query returns. 0 means none.
	testCases := []struct {
		name   string
		builds []buildSpec
		want   int32
	}{
		{
			name: "NoBuilds",
		},
		{
			name:   "NewestOfTwo",
			builds: []buildSpec{{apply, foundationJobSucceeded}, {apply, foundationJobSucceeded}},
			want:   2,
		},
		{
			name: "LaterAppliesThatDidNotSucceed",
			builds: []buildSpec{
				{apply, foundationJobSucceeded},
				{apply, foundationJobFailed},
				{apply, foundationJobCanceledWhileQueued},
				{apply, foundationJobCanceledWhileRunning},
				{apply, foundationJobCanceling},
				{apply, foundationJobRunning},
				{apply, foundationJobQueued},
			},
			want: 1,
		},
		{
			name:   "LaterPlan",
			builds: []buildSpec{{apply, foundationJobSucceeded}, {plan, foundationJobSucceeded}},
			want:   1,
		},
		{
			name:   "LaterDestroy",
			builds: []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobSucceeded}},
			want:   1,
		},
		{
			name:   "PlanAndDestroyOnly",
			builds: []buildSpec{{plan, foundationJobSucceeded}, {destroy, foundationJobSucceeded}},
		},
		{
			name:   "NoApplySucceeded",
			builds: []buildSpec{{apply, foundationJobFailed}, {apply, foundationJobCanceledWhileRunning}, {apply, foundationJobRunning}},
		},
	}

	fixture := newFoundationBuildFixture(t)
	// Another foundation of the same organization, whose newest successful
	// Apply has a higher build number than any of the cases.
	other := fixture
	other.foundation, other.version = fixture.newFoundation(t)
	for range 8 {
		other.build(t, database.FoundationBuildTable{Action: apply}, foundationJobSucceeded)
	}

	for _, tc := range testCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			f := fixture
			f.foundation, f.version = fixture.newFoundation(t)
			builds := make([]database.FoundationBuild, 0, len(tc.builds))
			for _, spec := range tc.builds {
				builds = append(builds, f.build(t, database.FoundationBuildTable{Action: spec.action}, spec.job))
			}
			ctx := testutil.Context(t, testutil.WaitShort)

			got, err := f.db.GetLatestSucceededFoundationApplyByFoundationID(ctx, f.foundation.ID)
			if tc.want == 0 {
				require.ErrorIs(t, err, sql.ErrNoRows)
				return
			}
			require.NoError(t, err)
			want, err := f.db.GetFoundationBuildByID(ctx, builds[tc.want-1].ID)
			require.NoError(t, err)
			require.Equal(t, want, got)
		})
	}
}

func TestGetFoundationSummariesByIDs(t *testing.T) {
	t.Parallel()

	const (
		plan    = database.FoundationBuildActionPlan
		apply   = database.FoundationBuildActionApply
		destroy = database.FoundationBuildActionDestroy
	)

	summarize := func(ctx context.Context, t *testing.T, db database.Store, foundationID uuid.UUID) database.GetFoundationSummariesByIDsRow {
		t.Helper()
		rows, err := db.GetFoundationSummariesByIDs(ctx, []uuid.UUID{foundationID})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, foundationID, rows[0].FoundationID)
		return rows[0]
	}

	t.Run("ApplyOrDestroy", func(t *testing.T) {
		t.Parallel()

		type buildSpec struct {
			action database.FoundationBuildAction
			job    foundationJobState
		}

		// Each case lists builds in build number order, starting at 1, and
		// names the build number of each build the query picks. 0 means no
		// build.
		testCases := []struct {
			name               string
			builds             []buildSpec
			unfinished         int32
			unfinishedPickedUp bool
			finished           int32
			finishedStatus     database.ProvisionerJobStatus
			applied            int32
		}{
			{
				name:   "PlansOnly",
				builds: []buildSpec{{plan, foundationJobSucceeded}, {plan, foundationJobRunning}},
			},
			{
				name:           "SuccessfulApply",
				builds:         []buildSpec{{plan, foundationJobSucceeded}, {apply, foundationJobSucceeded}, {plan, foundationJobSucceeded}},
				finished:       2,
				finishedStatus: database.ProvisionerJobStatusSucceeded,
				applied:        2,
			},
			{
				name:           "ApplyCanceledWhileQueued",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {apply, foundationJobCanceledWhileQueued}},
				finished:       1,
				finishedStatus: database.ProvisionerJobStatusSucceeded,
				applied:        1,
			},
			{
				name:           "DestroyCanceledWhileQueued",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobCanceledWhileQueued}},
				finished:       1,
				finishedStatus: database.ProvisionerJobStatusSucceeded,
				applied:        1,
			},
			{
				name:               "RunningApply",
				builds:             []buildSpec{{apply, foundationJobSucceeded}, {apply, foundationJobRunning}},
				unfinished:         2,
				unfinishedPickedUp: true,
				finished:           1,
				finishedStatus:     database.ProvisionerJobStatusSucceeded,
				applied:            1,
			},
			{
				name:           "FailedApply",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {apply, foundationJobFailed}},
				finished:       2,
				finishedStatus: database.ProvisionerJobStatusFailed,
				applied:        1,
			},
			{
				name:           "QueuedDestroy",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobQueued}},
				unfinished:     2,
				finished:       1,
				finishedStatus: database.ProvisionerJobStatusSucceeded,
			},
			{
				name:               "RunningDestroy",
				builds:             []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobRunning}},
				unfinished:         2,
				unfinishedPickedUp: true,
				finished:           1,
				finishedStatus:     database.ProvisionerJobStatusSucceeded,
			},
			{
				name:           "FailedDestroy",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobFailed}},
				finished:       2,
				finishedStatus: database.ProvisionerJobStatusFailed,
			},
			{
				name:           "ApplyAfterDestroy",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobSucceeded}, {apply, foundationJobSucceeded}},
				finished:       3,
				finishedStatus: database.ProvisionerJobStatusSucceeded,
				applied:        3,
			},
			{
				name:           "FailedApplyAfterDestroy",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobSucceeded}, {apply, foundationJobFailed}},
				finished:       3,
				finishedStatus: database.ProvisionerJobStatusFailed,
			},
			{
				// A build that is being canceled has not finished.
				name:               "CancelingApply",
				builds:             []buildSpec{{apply, foundationJobSucceeded}, {apply, foundationJobCanceling}},
				unfinished:         2,
				unfinishedPickedUp: true,
				finished:           1,
				finishedStatus:     database.ProvisionerJobStatusSucceeded,
				applied:            1,
			},
			{
				name:               "CancelingDestroy",
				builds:             []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobCanceling}},
				unfinished:         2,
				unfinishedPickedUp: true,
				finished:           1,
				finishedStatus:     database.ProvisionerJobStatusSucceeded,
			},
			{
				name:           "ApplyCanceledWhileRunning",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {apply, foundationJobCanceledWhileRunning}},
				finished:       2,
				finishedStatus: database.ProvisionerJobStatusCanceled,
				applied:        1,
			},
			{
				name:           "DestroyCanceledWhileRunning",
				builds:         []buildSpec{{apply, foundationJobSucceeded}, {destroy, foundationJobCanceledWhileRunning}},
				finished:       2,
				finishedStatus: database.ProvisionerJobStatusCanceled,
			},
			{
				// The newest unfinished build is picked, also behind a
				// finished one.
				name:           "UnfinishedBehindFinished",
				builds:         []buildSpec{{apply, foundationJobQueued}, {apply, foundationJobSucceeded}},
				unfinished:     1,
				finished:       2,
				finishedStatus: database.ProvisionerJobStatusSucceeded,
				applied:        2,
			},
			{
				// Of two unfinished builds the newest is picked.
				name:               "TwoUnfinished",
				builds:             []buildSpec{{apply, foundationJobQueued}, {destroy, foundationJobRunning}},
				unfinished:         2,
				unfinishedPickedUp: true,
			},
		}

		fixture := newFoundationBuildFixture(t)
		for _, tc := range testCases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				f := fixture
				f.foundation, f.version = fixture.newFoundation(t)
				builds := make([]database.FoundationBuild, 0, len(tc.builds))
				for _, spec := range tc.builds {
					builds = append(builds, f.build(t, database.FoundationBuildTable{Action: spec.action}, spec.job))
				}
				// byNumber returns the picked build, or nothing for 0.
				byNumber := func(number int32) (uuid.NullUUID, sql.NullInt32) {
					if number == 0 {
						return uuid.NullUUID{}, sql.NullInt32{}
					}
					return uuid.NullUUID{UUID: builds[number-1].ID, Valid: true}, sql.NullInt32{Int32: number, Valid: true}
				}
				ctx := testutil.Context(t, testutil.WaitShort)

				got := summarize(ctx, t, f.db, f.foundation.ID)

				unfinishedID, unfinishedNumber := byNumber(tc.unfinished)
				require.Equal(t, unfinishedID, got.UnfinishedBuildID)
				require.Equal(t, unfinishedNumber, got.UnfinishedBuildNumber)
				require.Equal(t, tc.unfinishedPickedUp, got.UnfinishedJobWorkerID.Valid)
				if tc.unfinished == 0 {
					require.False(t, got.UnfinishedBuildAction.Valid)
					require.False(t, got.UnfinishedJobUpdatedAt.Valid)
				} else {
					unfinished := builds[tc.unfinished-1]
					require.Equal(t, database.NullFoundationBuildAction{FoundationBuildAction: unfinished.Action, Valid: true}, got.UnfinishedBuildAction)
					job, err := f.db.GetProvisionerJobByID(ctx, unfinished.JobID)
					require.NoError(t, err)
					require.Equal(t, job.WorkerID, got.UnfinishedJobWorkerID)
					require.True(t, got.UnfinishedJobUpdatedAt.Valid)
					require.True(t, job.UpdatedAt.Equal(got.UnfinishedJobUpdatedAt.Time))
				}

				finishedID, finishedNumber := byNumber(tc.finished)
				require.Equal(t, finishedID, got.FinishedBuildID)
				require.Equal(t, finishedNumber, got.FinishedBuildNumber)
				require.False(t, got.FinishedBuildHasState)
				if tc.finished == 0 {
					require.False(t, got.FinishedBuildAction.Valid)
					require.False(t, got.FinishedJobStatus.Valid)
					require.False(t, got.FinishedJobErrorCode.Valid)
					require.False(t, got.FinishedJobCompletedAt.Valid)
				} else {
					finished := builds[tc.finished-1]
					require.Equal(t, database.NullFoundationBuildAction{FoundationBuildAction: finished.Action, Valid: true}, got.FinishedBuildAction)
					require.Equal(t, database.NullProvisionerJobStatus{ProvisionerJobStatus: tc.finishedStatus, Valid: true}, got.FinishedJobStatus)
					wantErrorCode := sql.NullString{}
					if tc.finishedStatus == database.ProvisionerJobStatusFailed {
						wantErrorCode = foundationJobErrorCode
					}
					require.Equal(t, wantErrorCode, got.FinishedJobErrorCode)
					job, err := f.db.GetProvisionerJobByID(ctx, finished.JobID)
					require.NoError(t, err)
					require.True(t, got.FinishedJobCompletedAt.Valid)
					require.True(t, job.CompletedAt.Time.Equal(got.FinishedJobCompletedAt.Time))
				}

				appliedID, _ := byNumber(tc.applied)
				require.Equal(t, appliedID, got.AppliedBuildID)

				// None of these builds holds state.
				require.False(t, got.StateBuildID.Valid)
				require.False(t, got.StateBuildNumber.Valid)
			})
		}
	})

	t.Run("StateBuild", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// Another foundation holds state. It is never this foundation's state
		// build.
		other := f
		other.foundation, other.version = f.newFoundation(t)
		otherPlan := other.build(t, database.FoundationBuildTable{
			Action:           plan,
			ProvisionerState: []byte("state of another foundation"),
		}, foundationJobQueued)

		requireStateBuild := func(want database.FoundationBuild) {
			t.Helper()
			got := summarize(ctx, t, f.db, f.foundation.ID)
			require.Equal(t, uuid.NullUUID{UUID: want.ID, Valid: true}, got.StateBuildID)
			require.Equal(t, sql.NullInt32{Int32: want.BuildNumber, Valid: true}, got.StateBuildNumber)
		}

		// An empty state is no state.
		f.build(t, database.FoundationBuildTable{Action: plan, ProvisionerState: []byte{}}, foundationJobSucceeded)
		got := summarize(ctx, t, f.db, f.foundation.ID)
		require.False(t, got.StateBuildID.Valid)
		require.False(t, got.StateBuildNumber.Valid)

		// An Apply that stores state is the state build, and holds state as
		// the finished build.
		applied := f.build(t, database.FoundationBuildTable{Action: apply, ProvisionerState: []byte("state of the apply")}, foundationJobSucceeded)
		requireStateBuild(applied)
		got = summarize(ctx, t, f.db, f.foundation.ID)
		require.Equal(t, uuid.NullUUID{UUID: applied.ID, Valid: true}, got.FinishedBuildID)
		require.True(t, got.FinishedBuildHasState)

		// A second store with no state keeps what the Apply holds.
		rows, err := f.db.UpdateFoundationBuildStateAndOutputsByID(ctx, database.UpdateFoundationBuildStateAndOutputsByIDParams{
			ID:               applied.ID,
			ProvisionerState: []byte{},
			Outputs:          []byte{},
			UpdatedAt:        dbtime.Now(),
		})
		require.NoError(t, err)
		require.EqualValues(t, 1, rows)
		requireStateBuild(applied)

		// A later Apply that stores no state is the finished build, and the
		// state build stays the same.
		failed := f.build(t, database.FoundationBuildTable{Action: apply}, foundationJobFailed)
		requireStateBuild(applied)
		got = summarize(ctx, t, f.db, f.foundation.ID)
		require.Equal(t, uuid.NullUUID{UUID: failed.ID, Valid: true}, got.FinishedBuildID)
		require.False(t, got.FinishedBuildHasState)

		// A Plan inserted with state is the state build at once.
		pushed := f.build(t, database.FoundationBuildTable{Action: plan, ProvisionerState: []byte("pushed state")}, foundationJobQueued)
		requireStateBuild(pushed)

		// The other foundation's state build is its own.
		got = summarize(ctx, t, f.db, other.foundation.ID)
		require.Equal(t, uuid.NullUUID{UUID: otherPlan.ID, Valid: true}, got.StateBuildID)
	})

	t.Run("LatestVersion", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// The fixture's foundation has one version. A second one is the
		// latest.
		got := summarize(ctx, t, f.db, f.foundation.ID)
		require.Equal(t, uuid.NullUUID{UUID: f.version.ID, Valid: true}, got.LatestVersionID)
		second := dbgen.FoundationVersion(t, f.db, database.FoundationVersion{
			FoundationID: f.foundation.ID,
			FileID:       f.file.ID,
			CreatedBy:    f.user.ID,
		})
		got = summarize(ctx, t, f.db, f.foundation.ID)
		require.Equal(t, uuid.NullUUID{UUID: second.ID, Valid: true}, got.LatestVersionID)

		// Another foundation has its own latest version.
		other, otherVersion := f.newFoundation(t)
		got = summarize(ctx, t, f.db, other.ID)
		require.Equal(t, uuid.NullUUID{UUID: otherVersion.ID, Valid: true}, got.LatestVersionID)
	})

	t.Run("ManyFoundations", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)

		// A foundation with no version and no build.
		empty := dbgen.Foundation(t, f.db, database.Foundation{OrganizationID: f.org.ID, CreatedBy: f.user.ID})
		// A deleted foundation with an applied build.
		deleted := f
		deleted.foundation, deleted.version = f.newFoundation(t)
		deletedApply := deleted.build(t, database.FoundationBuildTable{Action: apply}, foundationJobSucceeded)
		require.NoError(t, f.db.UpdateFoundationDeletedByID(ctx, database.UpdateFoundationDeletedByIDParams{ID: deleted.foundation.ID, UpdatedAt: dbtime.Now()}))
		// The fixture's foundation, with an applied build and a queued
		// Destroy.
		f.build(t, database.FoundationBuildTable{Action: apply}, foundationJobSucceeded)
		queued := f.build(t, database.FoundationBuildTable{Action: destroy}, foundationJobQueued)

		// An ID that is no foundation's gets no row, and an ID given twice
		// gets one.
		ids := []uuid.UUID{f.foundation.ID, uuid.New(), empty.ID, deleted.foundation.ID, f.foundation.ID}
		rows, err := f.db.GetFoundationSummariesByIDs(ctx, ids)
		require.NoError(t, err)
		require.Len(t, rows, 3)
		byID := make(map[uuid.UUID]database.GetFoundationSummariesByIDsRow, len(rows))
		for _, row := range rows {
			require.Equal(t, f.org.ID, row.OrganizationID)
			byID[row.FoundationID] = row
		}
		require.Len(t, byID, 3)

		require.Equal(t, database.GetFoundationSummariesByIDsRow{
			FoundationID:   empty.ID,
			OrganizationID: f.org.ID,
		}, byID[empty.ID])
		require.Equal(t, uuid.NullUUID{UUID: deletedApply.ID, Valid: true}, byID[deleted.foundation.ID].AppliedBuildID)
		require.Equal(t, uuid.NullUUID{UUID: deleted.version.ID, Valid: true}, byID[deleted.foundation.ID].LatestVersionID)
		require.False(t, byID[deleted.foundation.ID].UnfinishedBuildID.Valid)
		require.Equal(t, uuid.NullUUID{UUID: queued.ID, Valid: true}, byID[f.foundation.ID].UnfinishedBuildID)
		require.False(t, byID[f.foundation.ID].AppliedBuildID.Valid)

		// No ID gets no row.
		rows, err = f.db.GetFoundationSummariesByIDs(ctx, nil)
		require.NoError(t, err)
		require.Empty(t, rows)
	})
}

func TestGetFoundationBuildPayloadsForUpdate(t *testing.T) {
	t.Parallel()

	pageIDs := func(ctx context.Context, t *testing.T, db database.Store, arg database.GetFoundationBuildPayloadsForUpdateParams) []uuid.UUID {
		t.Helper()
		rows, err := db.GetFoundationBuildPayloadsForUpdate(ctx, arg)
		require.NoError(t, err)
		return slice.List(rows, func(row database.GetFoundationBuildPayloadsForUpdateRow) uuid.UUID { return row.ID })
	}
	// A key ID that no payload of these tests has.
	unusedKey := sql.NullString{String: "unused-key", Valid: true}

	t.Run("SkipKeyID", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		ctx := testutil.Context(t, testutil.WaitMedium)

		const (
			inClear = "in-clear"
			keyA    = "key-a"
			keyB    = "key-b"
		)
		for _, key := range []database.InsertDBCryptKeyParams{
			{Number: 1, ActiveKeyDigest: keyA, Test: "test"},
			{Number: 2, ActiveKeyDigest: keyB, Test: "test"},
		} {
			require.NoError(t, f.db.InsertDBCryptKey(ctx, key))
		}
		// payload returns a payload and its key ID. An empty key is no payload.
		payload := func(key string) ([]byte, sql.NullString) {
			switch key {
			case "":
				return nil, sql.NullString{}
			case inClear:
				return []byte("payload"), sql.NullString{}
			default:
				return []byte("payload"), sql.NullString{String: key, Valid: true}
			}
		}

		plan, apply := database.FoundationBuildActionPlan, database.FoundationBuildActionApply
		builds := []struct {
			name   string
			action database.FoundationBuildAction
			// The key of each payload the build holds.
			state, planFile, planDiff, outputs string
			// Whether a page holds the build when skip_key_id is key B, and
			// when it is NULL.
			withKeyB, withNull bool
		}{
			{name: "NoPayload", action: apply},
			{name: "OnlyStateInClear", action: plan, state: inClear, withKeyB: true},
			{name: "OnlyPlanFileInClear", action: plan, planFile: inClear, withKeyB: true},
			{name: "OnlyPlanDiffInClear", action: plan, planDiff: inClear, withKeyB: true},
			{name: "OnlyOutputsInClear", action: apply, outputs: inClear, withKeyB: true},
			{name: "PlanUnderKeyB", action: plan, state: keyB, planFile: keyB, planDiff: keyB, withNull: true},
			{name: "ApplyUnderKeyB", action: apply, state: keyB, outputs: keyB, withNull: true},
			{name: "OnlyStateUnderKeyA", action: plan, state: keyA, planFile: keyB, withKeyB: true, withNull: true},
			{name: "OnlyPlanFileUnderKeyA", action: plan, state: keyB, planFile: keyA, withKeyB: true, withNull: true},
			{name: "OnlyPlanDiffUnderKeyA", action: plan, state: keyB, planDiff: keyA, withKeyB: true, withNull: true},
			{name: "OnlyOutputsUnderKeyA", action: apply, state: keyB, outputs: keyA, withKeyB: true, withNull: true},
		}
		names := make(map[uuid.UUID]string, len(builds))
		var wantWithKeyB, wantWithNull []string
		for _, b := range builds {
			seed := database.FoundationBuildTable{Action: b.action}
			seed.ProvisionerState, seed.ProvisionerStateKeyID = payload(b.state)
			seed.PlanFile, seed.PlanFileKeyID = payload(b.planFile)
			planDiff, planDiffKeyID := payload(b.planDiff)
			seed.PlanDiff, seed.PlanDiffKeyID = sql.NullString{String: string(planDiff), Valid: planDiff != nil}, planDiffKeyID
			seed.Outputs, seed.OutputsKeyID = payload(b.outputs)
			names[f.build(t, seed, foundationJobSucceeded).ID] = b.name
			if b.withKeyB {
				wantWithKeyB = append(wantWithKeyB, b.name)
			}
			if b.withNull {
				wantWithNull = append(wantWithNull, b.name)
			}
		}

		page := func(skipKeyID sql.NullString) []string {
			ids := pageIDs(ctx, t, f.db, database.GetFoundationBuildPayloadsForUpdateParams{
				SkipKeyID:  skipKeyID,
				LimitCount: 10,
				MaxBytes:   1 << 20,
			})
			return slice.List(ids, func(id uuid.UUID) string { return names[id] })
		}
		require.ElementsMatch(t, wantWithKeyB, page(sql.NullString{String: keyB, Valid: true}))
		require.ElementsMatch(t, wantWithNull, page(sql.NullString{}))
	})

	t.Run("MaxBytes", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		ctx := testutil.Context(t, testutil.WaitMedium)

		sized := func(n int) []byte { return bytes.Repeat([]byte{'x'}, n) }

		// A build wholly under skippedKey, with the ID that sorts first.
		skippedKey := sql.NullString{String: "skipped-key", Valid: true}
		require.NoError(t, f.db.InsertDBCryptKey(ctx, database.InsertDBCryptKeyParams{Number: 1, ActiveKeyDigest: skippedKey.String, Test: "test"}))
		f.build(t, database.FoundationBuildTable{
			ID:                    uuid.UUID{15: 1},
			Action:                database.FoundationBuildActionApply,
			ProvisionerState:      sized(100),
			ProvisionerStateKeyID: skippedKey,
		}, foundationJobSucceeded)

		// The builds get IDs that sort after it in this order, with payloads
		// of these sizes in bytes.
		seeds := []database.FoundationBuildTable{
			{Action: database.FoundationBuildActionPlan, ProvisionerState: sized(20), PlanFile: sized(20), PlanDiff: sql.NullString{String: string(sized(20)), Valid: true}},
			{Action: database.FoundationBuildActionApply, ProvisionerState: sized(20), Outputs: sized(20)},
			{Action: database.FoundationBuildActionApply, ProvisionerState: sized(1)},
			{Action: database.FoundationBuildActionApply, ProvisionerState: sized(150)},
			{Action: database.FoundationBuildActionApply, ProvisionerState: sized(10)},
		}
		ids := make([]uuid.UUID, len(seeds))
		for i := range seeds {
			ids[i] = uuid.UUID{15: byte(i + 2)}
		}
		// Inserted last to first, so the order of insertion is not the order
		// of the IDs.
		for i := len(seeds) - 1; i >= 0; i-- {
			seed := seeds[i]
			seed.ID = ids[i]
			f.build(t, seed, foundationJobSucceeded)
		}

		// With 100 bytes a page, the first two builds fill the first page to
		// the byte, and the fourth build is a page of its own.
		var pages [][]uuid.UUID
		afterID := uuid.Nil
		for len(pages) <= len(seeds) {
			page := pageIDs(ctx, t, f.db, database.GetFoundationBuildPayloadsForUpdateParams{
				AfterID:    afterID,
				SkipKeyID:  skippedKey,
				LimitCount: 10,
				MaxBytes:   100,
			})
			if len(page) == 0 {
				break
			}
			pages = append(pages, page)
			afterID = page[len(page)-1]
		}
		require.Equal(t, [][]uuid.UUID{{ids[0], ids[1]}, {ids[2]}, {ids[3]}, {ids[4]}}, pages)

		// The row limit applies as well.
		require.Equal(t, ids[:1], pageIDs(ctx, t, f.db, database.GetFoundationBuildPayloadsForUpdateParams{
			SkipKeyID:  skippedKey,
			LimitCount: 1,
			MaxBytes:   100,
		}))
	})

	t.Run("LocksRows", func(t *testing.T) {
		t.Parallel()

		f := newFoundationBuildFixture(t)
		ctx := testutil.Context(t, testutil.WaitMedium)

		withState := f.build(t, database.FoundationBuildTable{
			Action:           database.FoundationBuildActionPlan,
			ProvisionerState: []byte("state"),
		}, foundationJobQueued)
		arg := database.GetFoundationBuildPayloadsForUpdateParams{
			SkipKeyID:  unusedKey,
			LimitCount: 10,
			MaxBytes:   1 << 20,
		}

		// A store on a build of the page waits until the transaction that read
		// the page ends.
		pageRead := make(chan struct{})
		release := make(chan struct{})
		txErr := make(chan error, 1)
		go func() {
			txErr <- f.db.InTx(func(tx database.Store) error {
				page, err := tx.GetFoundationBuildPayloadsForUpdate(ctx, arg)
				if err != nil {
					return xerrors.Errorf("read page: %w", err)
				}
				if len(page) != 1 || page[0].ID != withState.ID {
					return xerrors.Errorf("page does not hold the build: %v", page)
				}
				close(pageRead)
				select {
				case <-release:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}, nil)
		}()
		select {
		case <-pageRead:
		case err := <-txErr:
			require.FailNow(t, "transaction ended before it read the page", "error: %v", err)
		case <-ctx.Done():
			require.FailNow(t, "timed out waiting for the page")
		}

		storeErr := make(chan error, 1)
		go func() {
			_, err := f.db.UpdateFoundationBuildPlanResultByID(ctx, database.UpdateFoundationBuildPlanResultByIDParams{
				ID:        withState.ID,
				PlanFile:  []byte("plan file"),
				UpdatedAt: dbtime.Now(),
			})
			storeErr <- err
		}()
		require.Eventually(t, func() bool {
			var waiting bool
			err := f.sqlDB.QueryRowContext(ctx, `SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock' AND query LIKE '%UpdateFoundationBuildPlanResultByID%'
			)`).Scan(&waiting)
			return err == nil && waiting
		}, testutil.WaitShort, testutil.IntervalFast)
		close(release)

		require.NoError(t, testutil.RequireReceive(ctx, t, txErr))
		require.NoError(t, testutil.RequireReceive(ctx, t, storeErr))
		stored, err := f.db.GetFoundationBuildByID(ctx, withState.ID)
		require.NoError(t, err)
		require.True(t, stored.HasState)
		require.True(t, stored.HasPlanFile)
	})
}
