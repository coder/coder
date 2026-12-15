package coderdtest_test

import (
	"context"
	"strings"
	"testing"
	"unicode"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database/dbmetrics"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/testutil"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m, testutil.GoleakOptions...)
}

func TestNew(t *testing.T) {
	t.Parallel()
	client := coderdtest.New(t, &coderdtest.Options{
		IncludeProvisionerDaemon: true,
	})
	user := coderdtest.CreateFirstUser(t, client)
	version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, nil)
	_ = coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
	workspace := coderdtest.CreateWorkspace(t, client, template.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, workspace.LatestBuild.ID)
	coderdtest.AwaitWorkspaceAgents(t, client, workspace.ID)
	_, _ = coderdtest.NewGoogleInstanceIdentity(t, "example", false, "coder")
	_, _ = coderdtest.NewAWSInstanceIdentity(t, "an-instance")
}

func TestFixtureBackgroundWork(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		lightweight bool
	}{
		{name: "Default"},
		{name: "Lightweight", lightweight: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, _ := dbtestutil.NewDB(t, dbtestutil.WithLazyPubsub())
			reg := prometheus.NewRegistry()
			db = dbmetrics.NewQueryMetrics(db, testutil.Logger(t), reg)
			queryRan := func(name string) bool {
				return promhelp.MetricValue(t, reg, "coderd_db_query_latencies_seconds", prometheus.Labels{"query": name}) != nil
			}
			rollupRan := func() bool {
				return promhelp.MetricValue(t, reg, "coderd_db_tx_duration_seconds", prometheus.Labels{
					"tx_id": "db_rollup", "success": "true",
				}) != nil
			}
			if tc.lightweight {
				// Check after API shutdown so a slow start cannot hide worker activity.
				t.Cleanup(func() {
					require.False(t, queryRan("GetDeploymentWorkspaceStats"))
					require.False(t, queryRan("GetChatWorkerAcquisitionCandidates"))
					require.False(t, rollupRan())
				})
			}
			client := coderdtest.New(t, &coderdtest.Options{Database: db, Lightweight: tc.lightweight})
			coderdtest.CreateFirstUser(t, client)
			if !tc.lightweight {
				ctx := testutil.Context(t, testutil.WaitLong)
				require.True(t, testutil.Eventually(ctx, t, func(context.Context) bool {
					return queryRan("GetDeploymentWorkspaceStats") && queryRan("GetChatWorkerAcquisitionCandidates") && rollupRan()
				}, testutil.IntervalFast))
			}
		})
	}
}

func TestRandomName(t *testing.T) {
	t.Parallel()

	for range 10 {
		name := coderdtest.RandomName(t)

		require.NotEmpty(t, name, "name should not be empty")
		require.NotContains(t, name, "_", "name should not contain underscores")

		// Should be title cased (e.g., "Happy Einstein").
		words := strings.Split(name, " ")
		require.Len(t, words, 2, "name should have exactly two words")
		for _, word := range words {
			firstRune := []rune(word)[0]
			require.True(t, unicode.IsUpper(firstRune), "word %q should start with uppercase letter", word)
		}
	}
}
