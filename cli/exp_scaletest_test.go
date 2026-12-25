package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/scaletest/loadtestutil"
	"github.com/coder/coder/v2/testutil"
)

func TestScaleTestCreateWorkspaces(t *testing.T) {
	t.Parallel()

	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	// This test only validates that the CLI command accepts known arguments.
	// More thorough testing is done in scaletest/createworkspaces/run_test.go.
	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitLong)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		// We are not including any provisioner daemons because we do not actually
		// build any workspaces here.
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	// Write a parameters file.
	tDir := t.TempDir()
	outputFile := filepath.Join(tDir, "output.json")

	inv, root := clitest.New(t, "exp", "scaletest", "create-workspaces",
		"--count", "2",
		"--template", "doesnotexist",
		"--no-cleanup",
		"--no-wait-for-agents",
		"--concurrency", "2",
		"--timeout", "30s",
		"--job-timeout", "15s",
		"--cleanup-concurrency", "1",
		"--cleanup-timeout", "30s",
		"--cleanup-job-timeout", "15s",
		"--output", "text",
		"--output", "json:"+outputFile,
		"--parameter", "foo=baz",
		"--rich-parameter-file", "/path/to/some/parameter/file.ext",
		"--max-failures", "1",
	)
	clitest.SetupConfig(t, client, root)
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "could not find template \"doesnotexist\" in any organization")
}

func TestScaleTestCreateUsers(t *testing.T) {
	t.Parallel()

	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitLong)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		// No provisioner daemons are required because this command only creates
		// users.
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	inv, root := clitest.New(t, "exp", "scaletest", "create-users",
		"--count", "3",
		"--template-admin-percentage", "34",
		"--no-cleanup",
		"--concurrency", "2",
		"--timeout", "30s",
		"--job-timeout", "15s",
		"--cleanup-concurrency", "1",
		"--cleanup-timeout", "30s",
		"--cleanup-job-timeout", "15s",
		"--output", "text",
	)
	clitest.SetupConfig(t, client, root)
	err := inv.WithContext(ctx).Run()
	require.NoError(t, err)

	// Verify the users were created and roughly the requested percentage are
	// template admins (34% of 3 rounds down to 1).
	res, err := client.Users(ctx, codersdk.UsersRequest{Search: loadtestutil.ScaleTestPrefix + "-"})
	require.NoError(t, err)

	var created, templateAdmins int
	for _, u := range res.Users {
		if !loadtestutil.IsScaleTestUser(u.Username, u.Email) {
			continue
		}
		created++
		for _, role := range u.Roles {
			if role.Name == codersdk.RoleTemplateAdmin {
				templateAdmins++
			}
		}
	}
	require.Equal(t, 3, created)
	require.Equal(t, 1, templateAdmins)
}

// TestScaleTestAutostart_FailedRunsCleanup verifies that runs failing before
// the autostart schedule is set still fail the command, and that the command
// deletes their workspaces unless --no-cleanup is set.
func TestScaleTestAutostart_FailedRunsCleanup(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		extraArgs      []string
		wantWorkspaces int
	}{
		{name: "Cleanup", wantWorkspaces: 0},
		{name: "NoCleanup", extraArgs: []string{"--no-cleanup"}, wantWorkspaces: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
			client := coderdtest.New(t, &coderdtest.Options{
				Logger:                   &log,
				IncludeProvisionerDaemon: true,
				DeploymentValues: coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
					dv.Experiments = []string{string(codersdk.ExperimentWorkspaceBuildUpdates)}
				}),
			})
			user := coderdtest.CreateFirstUser(t, client)

			// The initial start build fails, so every run fails before its
			// autostart schedule is set. Delete builds succeed.
			version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
				Parse:         echo.ParseComplete,
				ProvisionPlan: echo.PlanComplete,
				ProvisionApplyMap: map[proto.WorkspaceTransition][]*proto.Response{
					proto.WorkspaceTransition_START:   echo.ApplyFailed,
					proto.WorkspaceTransition_DESTROY: echo.ApplyComplete,
				},
			})
			coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
			template := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)

			args := append([]string{
				"exp", "scaletest", "autostart",
				"--workspace-count", "2",
				"--template", template.Name,
				"--workspace-job-timeout", testutil.WaitMedium.String(),
				"--cleanup-timeout", testutil.WaitMedium.String(),
			}, tc.extraArgs...)
			inv, root := clitest.New(t, args...)
			//nolint:gocritic // The scaletest autostart command requires an admin client.
			clitest.SetupConfig(t, client, root)
			err := inv.WithContext(ctx).Run()
			require.ErrorContains(t, err, "load test failed")

			workspaces, err := client.Workspaces(ctx, codersdk.WorkspaceFilter{})
			require.NoError(t, err)
			require.Len(t, workspaces.Workspaces, tc.wantWorkspaces)
		})
	}
}

func TestScaleTestNotifications_TemplateDeletionCountValidation(t *testing.T) {
	t.Parallel()

	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitLong)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	inv, root := clitest.New(t, "exp", "scaletest", "notifications",
		"--user-count", "1",
		"--template-deletion-count", "0",
		"--dial-timeout", "5s",
		"--notification-timeout", "5s",
		"--scaletest-prometheus-address", "127.0.0.1:0",
		"--scaletest-prometheus-wait", "0s",
		"--output", "text",
	)
	clitest.SetupConfig(t, client, root)
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "--template-deletion-count must be at least 1")
}

// TestScaleTestNotifications_ReuseUsersInsufficient verifies that the
// notifications scaletest checks the user pool up front and exits with an
// actionable error when not enough scaletest users (or template admins) exist,
// rather than creating any.
func TestScaleTestNotifications_ReuseUsersInsufficient(t *testing.T) {
	t.Parallel()

	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitLong)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	inv, root := clitest.New(t, "exp", "scaletest", "notifications",
		"--user-count", "2",
		"--template-admin-percentage", "50",
		"--dial-timeout", "5s",
		"--notification-timeout", "5s",
		"--scaletest-prometheus-address", "127.0.0.1:0",
		"--scaletest-prometheus-wait", "0s",
		"--output", "text",
	)
	clitest.SetupConfig(t, client, root)
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "not enough scaletest users to reuse")
}

// TestScaleTestAIGateway_LegacyBridgeAliases verifies that the hidden legacy
// "bridge" command and "--mode=bridge" value still resolve to AI Gateway mode.
func TestScaleTestAIGateway_LegacyBridgeAliases(t *testing.T) {
	t.Parallel()

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitLong)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	first := coderdtest.CreateFirstUser(t, client)
	member, _ := coderdtest.CreateAnotherUser(t, client, first.OrganizationID)

	helpInv, _ := clitest.New(t, "exp", "scaletest", "--help")
	helpOut := new(bytes.Buffer)
	helpInv.Stdout = helpOut
	require.NoError(t, helpInv.WithContext(ctx).Run())
	require.Contains(t, helpOut.String(), "ai-gateway")
	require.NotContains(t, helpOut.String(), "bridge")

	cmdHelpInv, _ := clitest.New(t, "exp", "scaletest", "ai-gateway", "--help")
	cmdHelpOut := new(bytes.Buffer)
	cmdHelpInv.Stdout = cmdHelpOut
	require.NoError(t, cmdHelpInv.WithContext(ctx).Run())
	require.Contains(t, cmdHelpOut.String(), "ai-gateway|direct")
	require.NotContains(t, cmdHelpOut.String(), "enum[")

	inv, root := clitest.New(t, "exp", "scaletest", "bridge",
		"--mode", "bridge",
		"--provider", "completions",
		"--concurrent-users", "1",
		"--scaletest-prometheus-address", "127.0.0.1:0",
		"--scaletest-prometheus-wait", "0s",
	)
	clitest.SetupConfig(t, member, root)
	stderr := new(bytes.Buffer)
	inv.Stderr = stderr
	// Only AI Gateway mode requires a site owner, so this error shows that
	// "--mode=bridge" resolved to AI Gateway mode.
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "Scale testing is only available to site owners")
	require.Contains(t, stderr.String(), "use 'coder exp scaletest ai-gateway' instead")
}

// This test just validates that the CLI command accepts its known arguments.
// A more comprehensive test is performed in workspacetraffic/run_test.go
func TestScaleTestWorkspaceTraffic(t *testing.T) {
	t.Parallel()

	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitMedium)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	inv, root := clitest.New(t, "exp", "scaletest", "workspace-traffic",
		"--timeout", "1s",
		"--bytes-per-tick", "1024",
		"--tick-interval", "100ms",
		"--scaletest-prometheus-address", "127.0.0.1:0",
		"--scaletest-prometheus-wait", "0s",
		"--ssh",
	)
	clitest.SetupConfig(t, client, root)
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "no scaletest workspaces exist")
}

// This test just validates that the CLI command accepts its known arguments.
func TestScaleTestWorkspaceTraffic_Template(t *testing.T) {
	t.Parallel()

	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitMedium)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	inv, root := clitest.New(t, "exp", "scaletest", "workspace-traffic",
		"--template", "doesnotexist",
	)
	clitest.SetupConfig(t, client, root)
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "could not find template \"doesnotexist\" in any organization")
}

// This test just validates that the CLI command accepts its known arguments.
func TestScaleTestWorkspaceTraffic_TargetWorkspaces(t *testing.T) {
	t.Parallel()

	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitMedium)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	inv, root := clitest.New(t, "exp", "scaletest", "workspace-traffic",
		"--target-workspaces", "0:0",
	)
	clitest.SetupConfig(t, client, root)
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "invalid target workspaces \"0:0\": start and end cannot be equal")
}

// This test just validates that the CLI command accepts its known arguments.
func TestScaleTestCleanup_Template(t *testing.T) {
	t.Parallel()

	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitMedium)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	inv, root := clitest.New(t, "exp", "scaletest", "cleanup",
		"--template", "doesnotexist",
	)
	clitest.SetupConfig(t, client, root)
	err := inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "could not find template \"doesnotexist\" in any organization")
}

func TestScaleTestCleanup_ReportsProgress(t *testing.T) {
	t.Parallel()

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitLong)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	first := coderdtest.CreateFirstUser(t, client)

	const userCount = 2
	for i := range userCount {
		username, email, err := loadtestutil.GenerateUserIdentifier(strconv.Itoa(i))
		require.NoError(t, err)
		_, err = client.CreateUserWithOrgs(ctx, codersdk.CreateUserRequestWithOrgs{
			Email:           email,
			Username:        username,
			Password:        "SomeSecurePassword!",
			OrganizationIDs: []uuid.UUID{first.OrganizationID},
		})
		require.NoError(t, err)
	}

	// Pausing prebuilds is an enterprise endpoint, so accept it in front of
	// the AGPL test server.
	coderdProxy := httputil.NewSingleHostReverseProxy(client.URL)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/v2/prebuilds/settings" {
			w.WriteHeader(http.StatusOK)
			return
		}
		coderdProxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	srvURL, err := url.Parse(srv.URL)
	require.NoError(t, err)
	srvClient := codersdk.New(srvURL, codersdk.WithSessionToken(client.SessionToken()))

	inv, root := clitest.New(t, "exp", "scaletest", "cleanup")
	clitest.SetupConfig(t, srvClient, root)
	stderr := new(bytes.Buffer)
	inv.Stderr = stderr
	require.NoError(t, inv.WithContext(ctx).Run())

	require.Contains(t, stderr.String(), fmt.Sprintf("harness: starting %d runs", userCount))
	require.Contains(t, stderr.String(), fmt.Sprintf("harness: finished: %d/%d done (%d pass, 0 fail)", userCount, userCount, userCount))
	res, err := client.Users(ctx, codersdk.UsersRequest{Search: loadtestutil.ScaleTestPrefix + "-"})
	require.NoError(t, err)
	for _, u := range res.Users {
		require.False(t, loadtestutil.IsScaleTestUser(u.Username, u.Email), "scaletest user %q was not deleted", u.Username)
	}
}

func TestDashboardPartialSetupRevokesTokens(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	client := coderdtest.New(t, nil)
	first := coderdtest.CreateFirstUser(t, client)
	for i := range 2 {
		username, email, err := loadtestutil.GenerateUserIdentifier(strconv.Itoa(i))
		require.NoError(t, err)
		_, err = client.CreateUserWithOrgs(ctx, codersdk.CreateUserRequestWithOrgs{
			Email: email, Username: username, Password: "SomeSecurePassword!",
			OrganizationIDs: []uuid.UUID{first.OrganizationID},
		})
		require.NoError(t, err)
	}
	proxy := httputil.NewSingleHostReverseProxy(client.URL)
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/keys/tokens") && requests.Add(1) == 2 {
			http.Error(w, "second token rejected", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	inv, root := clitest.New(t, "exp", "scaletest", "dashboard", "--scaletest-prometheus-address", "127.0.0.1:0", "--scaletest-prometheus-wait", "0s")
	clitest.SetupConfig(t, codersdk.New(u, codersdk.WithSessionToken(client.SessionToken())), root)
	require.ErrorContains(t, inv.WithContext(ctx).Run(), "create token for user")
	require.EqualValues(t, 2, requests.Load())
	tokens, err := client.Tokens(ctx, codersdk.Me, codersdk.TokensFilter{IncludeAll: true})
	require.NoError(t, err)
	require.Empty(t, tokens)
}

func TestScaleTestDashboard(t *testing.T) {
	t.Parallel()
	if testutil.RaceEnabled() {
		t.Skip("Skipping due to race detector")
	}

	t.Run("MinWait", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitShort)
		defer cancelFunc()

		log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		client := coderdtest.New(t, &coderdtest.Options{
			Logger: &log,
		})
		_ = coderdtest.CreateFirstUser(t, client)

		inv, root := clitest.New(t, "exp", "scaletest", "dashboard",
			"--interval", "0s",
		)
		clitest.SetupConfig(t, client, root)
		err := inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "--interval must be greater than zero")
	})

	t.Run("MaxWait", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitShort)
		defer cancelFunc()

		log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		client := coderdtest.New(t, &coderdtest.Options{
			Logger: &log,
		})
		_ = coderdtest.CreateFirstUser(t, client)

		inv, root := clitest.New(t, "exp", "scaletest", "dashboard",
			"--interval", "1s",
			"--jitter", "1s",
		)
		clitest.SetupConfig(t, client, root)
		err := inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "--jitter must be less than --interval")
	})

	t.Run("NoUsers", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitMedium)
		defer cancelFunc()

		log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		client := coderdtest.New(t, &coderdtest.Options{
			Logger: &log,
		})
		_ = coderdtest.CreateFirstUser(t, client)

		inv, root := clitest.New(t, "exp", "scaletest", "dashboard",
			"--interval", "1s",
			"--jitter", "500ms",
			"--timeout", "5s",
			"--scaletest-prometheus-address", "127.0.0.1:0",
			"--scaletest-prometheus-wait", "0s",
			"--rand-seed", "1234567890",
		)
		clitest.SetupConfig(t, client, root)
		err := inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "insufficient dashboard users")
	})

	t.Run("TargetUsers", func(t *testing.T) {
		t.Parallel()
		ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitMedium)
		defer cancelFunc()

		log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		client := coderdtest.New(t, &coderdtest.Options{
			Logger: &log,
		})
		_ = coderdtest.CreateFirstUser(t, client)

		inv, root := clitest.New(t, "exp", "scaletest", "dashboard",
			"--target-users", "0:0",
		)
		clitest.SetupConfig(t, client, root)
		err := inv.WithContext(ctx).Run()
		require.ErrorContains(t, err, "invalid target users \"0:0\": start and end cannot be equal")
	})
}
