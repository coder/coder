package workspaceupdates_test

import (
	"io"
	"strconv"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/scaletest/createusers"
	"github.com/coder/coder/v2/scaletest/workspacebuild"
	"github.com/coder/coder/v2/scaletest/workspaceupdates"
	"github.com/coder/coder/v2/testutil"
)

func TestRun(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitSuperLong)

	client := coderdtest.New(t, &coderdtest.Options{
		IncludeProvisionerDaemon: true,
	})
	user := coderdtest.CreateFirstUser(t, client)

	numUsers := 2
	userWorkspaces := 2
	numWorkspaces := numUsers * userWorkspaces

	template := createTemplateWithAgent(t, client, user.OrganizationID)

	barrier := new(sync.WaitGroup)
	barrier.Add(numUsers)
	metrics := workspaceupdates.NewMetrics(prometheus.NewRegistry())

	eg, runCtx := errgroup.WithContext(ctx)

	runners := make([]*workspaceupdates.Runner, 0, numUsers)
	for i := range numUsers {
		cfg := workspaceupdates.Config{
			User: createusers.Config{
				OrganizationID: user.OrganizationID,
			},
			Workspace: workspacebuild.Config{
				OrganizationID: user.OrganizationID,
				Request: codersdk.CreateWorkspaceRequest{
					TemplateID: template.ID,
				},
				NoWaitForAgents: true,
			},
			WorkspaceCount:          int64(userWorkspaces),
			DialTimeout:             testutil.WaitMedium,
			WorkspaceUpdatesTimeout: testutil.WaitLong,
			Metrics:                 metrics,
			DialBarrier:             barrier,
		}
		err := cfg.Validate()
		require.NoError(t, err)

		runner := workspaceupdates.NewRunner(client, cfg)
		runners = append(runners, runner)
		eg.Go(func() error {
			return runner.Run(runCtx, strconv.Itoa(i), io.Discard)
		})
	}

	err := eg.Wait()
	require.NoError(t, err)

	users, err := client.Users(ctx, codersdk.UsersRequest{})
	require.NoError(t, err)
	require.Len(t, users.Users, 1+numUsers) // owner + created users

	workspaces, err := client.Workspaces(ctx, codersdk.WorkspaceFilter{})
	require.NoError(t, err)
	require.Len(t, workspaces.Workspaces, numWorkspaces)

	cleanupEg, cleanupCtx := errgroup.WithContext(ctx)
	for i, runner := range runners {
		cleanupEg.Go(func() error {
			return runner.Cleanup(cleanupCtx, strconv.Itoa(i), io.Discard)
		})
	}
	err = cleanupEg.Wait()
	require.NoError(t, err)

	workspaces, err = client.Workspaces(ctx, codersdk.WorkspaceFilter{})
	require.NoError(t, err)
	require.Len(t, workspaces.Workspaces, 0)

	users, err = client.Users(ctx, codersdk.UsersRequest{})
	require.NoError(t, err)
	require.Len(t, users.Users, 1) // owner

	for _, runner := range runners {
		metrics := runner.GetMetrics()
		require.Contains(t, metrics, workspaceupdates.WorkspaceUpdatesLatencyMetric)
		require.Len(t, metrics[workspaceupdates.WorkspaceUpdatesLatencyMetric], userWorkspaces)
	}
}

// TestRunReuseUserWithExistingWorkspaces verifies that a reused user's existing
// workspaces, which arrive in the initial updates snapshot, are not counted as
// workspaces the runner created, and that Cleanup leaves them in place.
func TestRunReuseUserWithExistingWorkspaces(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitSuperLong)

	client := coderdtest.New(t, &coderdtest.Options{
		IncludeProvisionerDaemon: true,
	})
	owner := coderdtest.CreateFirstUser(t, client)
	template := createTemplateWithAgent(t, client, owner.OrganizationID)

	reuseClient, reuseUser := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID)
	existing := coderdtest.CreateWorkspace(t, reuseClient, template.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, existing.LatestBuild.ID)

	const workspaceCount = 2
	barrier := new(sync.WaitGroup)
	barrier.Add(1)
	cfg := workspaceupdates.Config{
		User:           createusers.Config{OrganizationID: owner.OrganizationID},
		SessionToken:   reuseClient.SessionToken(),
		PreCreatedUser: reuseUser,
		Workspace: workspacebuild.Config{
			OrganizationID: owner.OrganizationID,
			Request: codersdk.CreateWorkspaceRequest{
				TemplateID: template.ID,
			},
			NoWaitForAgents: true,
		},
		WorkspaceCount:          workspaceCount,
		DialTimeout:             testutil.WaitMedium,
		WorkspaceUpdatesTimeout: testutil.WaitLong,
		Metrics:                 workspaceupdates.NewMetrics(prometheus.NewRegistry()),
		DialBarrier:             barrier,
	}
	require.NoError(t, cfg.Validate())

	runner := workspaceupdates.NewRunner(client, cfg)
	require.NoError(t, runner.Run(ctx, "0", io.Discard))

	latencies, ok := runner.GetMetrics()[workspaceupdates.WorkspaceUpdatesLatencyMetric].(map[string]float64)
	require.True(t, ok)
	require.Len(t, latencies, workspaceCount)
	require.NotContains(t, latencies, existing.Name)

	require.NoError(t, runner.Cleanup(ctx, "0", io.Discard))
	workspaces, err := client.Workspaces(ctx, codersdk.WorkspaceFilter{})
	require.NoError(t, err)
	require.Len(t, workspaces.Workspaces, 1)
	require.Equal(t, existing.ID, workspaces.Workspaces[0].ID)
}

func createTemplateWithAgent(t *testing.T, client *codersdk.Client, orgID uuid.UUID) codersdk.Template {
	t.Helper()

	version := coderdtest.CreateTemplateVersion(t, client, orgID, &echo.Responses{
		Parse:         echo.ParseComplete,
		ProvisionPlan: echo.PlanComplete,
		ProvisionGraph: []*proto.Response{
			{
				Type: &proto.Response_Graph{
					Graph: &proto.GraphComplete{
						Resources: []*proto.Resource{
							{
								Name: "example",
								Type: "aws_instance",
								Agents: []*proto.Agent{
									{
										Id:   uuid.NewString(),
										Name: "agent",
										Auth: &proto.Agent_Token{
											Token: uuid.NewString(),
										},
										Apps: []*proto.App{},
									},
								},
							},
						},
					},
				},
			},
		},
	})

	template := coderdtest.CreateTemplate(t, client, orgID, version.ID)
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	return template
}
