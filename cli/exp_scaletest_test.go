package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/cli/clitest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/loadtestutil"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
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

// Each app sends one fixed payload and stays connected while we scrape.
func newTrafficAppServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v2/users/me", func(w http.ResponseWriter, r *http.Request) {
		httpapi.Write(r.Context(), w, http.StatusOK, codersdk.User{Roles: []codersdk.SlimRole{{Name: "owner"}}})
	})
	mux.HandleFunc("/api/v2/workspaces", func(w http.ResponseWriter, r *http.Request) {
		var page codersdk.WorkspacesResponse
		if r.URL.Query().Get("offset") == "" {
			for _, name := range []string{"scaletest-a", "scaletest-b"} {
				agent := codersdk.WorkspaceAgent{ID: uuid.New(), Name: "main", Apps: []codersdk.WorkspaceApp{{Slug: "test"}}}
				ws := codersdk.Workspace{ID: uuid.New(), OwnerName: "alice", Name: name}
				ws.LatestBuild.Resources = []codersdk.WorkspaceResource{{Agents: []codersdk.WorkspaceAgent{agent}}}
				page.Workspaces = append(page.Workspaces, ws)
			}
		}
		httpapi.Write(r.Context(), w, http.StatusOK, page)
	})
	for _, path := range []string{"/api/v2/deployment/config", "/api/v2/applications/host"} {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			httpapi.Write(r.Context(), w, http.StatusOK, struct{}{})
		})
	}
	mux.HandleFunc("/@alice/{workspace}/apps/test/", func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		nc := websocket.NetConn(r.Context(), conn, websocket.MessageBinary)
		defer nc.Close()
		if _, err := io.WriteString(nc, "abc"); err == nil {
			_, _ = io.Copy(io.Discard, nc)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestScaleTestWorkspaceTraffic_Metrics(t *testing.T) {
	t.Parallel()

	srv := newTrafficAppServer(t)
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	client := codersdk.New(u, codersdk.WithSessionToken("test"))

	const reads = "coderd_scaletest_bytes_read_total"
	for _, tc := range []struct {
		name string
		args []string
		want model.Vector
	}{
		{
			name: "Aggregate",
			want: model.Vector{{Metric: model.Metric{model.MetricNameLabel: reads}, Value: 6}},
		},
		{
			name: "PerWorkspace",
			args: []string{"--per-workspace-metrics"},
			want: model.Vector{
				{Metric: model.Metric{model.MetricNameLabel: reads, "username": "alice", "workspace_name": "scaletest-a", "agent_name": "main"}, Value: 3},
				{Metric: model.Metric{model.MetricNameLabel: reads, "username": "alice", "workspace_name": "scaletest-b", "agent_name": "main"}, Value: 3},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitMedium)
			addr := fmt.Sprintf("127.0.0.1:%d", testutil.RandomPort(t))
			args := []string{
				"exp", "scaletest", "workspace-traffic", "--app", "test", "--concurrency", "2",
				"--scaletest-prometheus-address", addr, "--scaletest-prometheus-wait", "0s",
			}
			inv, root := clitest.New(t, append(args, tc.args...)...)
			clitest.SetupConfig(t, client, root)
			waiter := clitest.StartWithWaiter(t, inv.WithContext(ctx))
			defer waiter.Cancel()

			// Scrape duration is reported on the following scrape.
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/metrics", nil)
				require.NoError(c, err)
				resp, err := srv.Client().Do(req)
				require.NoError(c, err)
				defer resp.Body.Close()
				parser := expfmt.NewTextParser(model.UTF8Validation)
				metrics, err := parser.TextToMetricFamilies(resp.Body)
				require.NoError(c, err)
				for _, name := range []string{"go_goroutines", "coderd_scaletest_log_buffer_bytes", "coderd_scaletest_log_discarded_bytes_total"} {
					require.NotEmpty(c, metrics[name].GetMetric(), name)
				}
				scrapes := metrics["coderd_scaletest_scrape_duration_seconds"].GetMetric()
				require.Len(c, scrapes, 1)
				require.Positive(c, scrapes[0].GetHistogram().GetSampleCount())
				require.Contains(c, metrics, reads)
				got, err := expfmt.ExtractSamples(&expfmt.DecodeOptions{}, metrics[reads])
				require.NoError(c, err)
				require.ElementsMatch(c, tc.want, got)
			}, testutil.WaitShort, testutil.IntervalFast)
		})
	}
}

func TestScaleTestWorkspaceTraffic_PprofPortInUse(t *testing.T) {
	t.Parallel()

	ctx, cancelFunc := context.WithTimeout(context.Background(), testutil.WaitMedium)
	defer cancelFunc()

	log := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	client := coderdtest.New(t, &coderdtest.Options{
		Logger: &log,
	})
	_ = coderdtest.CreateFirstUser(t, client)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer ln.Close()
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)

	inv, root := clitest.New(t, "exp", "scaletest", "workspace-traffic",
		"--pprof-port", port,
		"--scaletest-prometheus-address", "127.0.0.1:0",
		"--scaletest-prometheus-wait", "0s",
	)
	clitest.SetupConfig(t, client, root)
	err = inv.WithContext(ctx).Run()
	require.ErrorContains(t, err, "--pprof-port")
	require.ErrorContains(t, err, "127.0.0.1:"+port)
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

// This test just validates that the CLI command accepts its known arguments.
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

	t.Run("OK", func(t *testing.T) {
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
		require.NoError(t, err, "")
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
