package workspacetraffic_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/agent/agenttest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/scaletest/workspacetraffic"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
)

func TestRun(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("Test not supported on windows.")
	}
	if testutil.RaceEnabled() {
		t.Skip("Race detector enabled, skipping time-sensitive test.")
	}

	//nolint:dupl
	t.Run("RPTY", func(t *testing.T) {
		t.Parallel()
		reg := prometheus.NewRegistry()
		const method = "web_terminal"
		// We need to stand up an in-memory coderd and run a fake workspace.
		var (
			client    = coderdtest.New(t, &coderdtest.Options{IncludeProvisionerDaemon: true})
			firstUser = coderdtest.CreateFirstUser(t, client)
			authToken = uuid.NewString()
			agentName = "agent"
			version   = coderdtest.CreateTemplateVersion(t, client, firstUser.OrganizationID, &echo.Responses{
				Parse:         echo.ParseComplete,
				ProvisionPlan: echo.PlanComplete,
				ProvisionGraph: []*proto.Response{{
					Type: &proto.Response_Graph{
						Graph: &proto.GraphComplete{
							Resources: []*proto.Resource{{
								Name: "example",
								Type: "aws_instance",
								Agents: []*proto.Agent{{
									// Agent ID gets generated no matter what we say ¯\_(ツ)_/¯
									Name: agentName,
									Auth: &proto.Agent_Token{
										Token: authToken,
									},
									Apps: []*proto.App{},
								}},
							}},
						},
					},
				}},
			})
			template = coderdtest.CreateTemplate(t, client, firstUser.OrganizationID, version.ID)
			_        = coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
			// In order to be picked up as a scaletest workspace, the workspace must be named specifically
			ws = coderdtest.CreateWorkspace(t, client, template.ID, func(cwr *codersdk.CreateWorkspaceRequest) {
				cwr.Name = "scaletest-test"
			})
			_ = coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, ws.LatestBuild.ID)
		)

		// We also need a running agent to run this test.
		_ = agenttest.New(t, client.URL, authToken)
		resources := coderdtest.AwaitWorkspaceAgents(t, client, ws.ID)
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		// Make sure the agent is connected before we go any further.
		var agentID uuid.UUID
		for _, res := range resources {
			for _, agt := range res.Agents {
				agentID = agt.ID
			}
		}
		require.NotEqual(t, uuid.Nil, agentID, "did not expect agentID to be nil")

		// Now we can start the runner.
		var (
			bytesPerTick = 1024
			tickInterval = 1000 * time.Millisecond
			readMetrics  = &testMetrics{}
			writeMetrics = &testMetrics{}
		)
		runner := workspacetraffic.NewRunner(client, workspacetraffic.Config{
			AgentID:           agentID,
			BytesPerTick:      int64(bytesPerTick),
			TickInterval:      tickInterval,
			Duration:          testutil.WaitLong,
			ReadMetrics:       readMetrics,
			WriteMetrics:      writeMetrics,
			ConnectionMetrics: workspacetraffic.NewMetrics(reg),
			SSH:               false,
			Echo:              false,
		})

		var logs strings.Builder

		runDone := make(chan struct{})
		go func() {
			defer close(runDone)
			err := runner.Run(ctx, "", &logs)
			assert.NoError(t, err, "RUN LOGS:\n%s\nEND RUN LOGS\n", logs.String())
		}()

		gotMetrics := make(chan struct{})
		go func() {
			defer close(gotMetrics)
			// Wait until we get some non-zero metrics before canceling.
			assert.Eventually(t, func() bool {
				readLatencies := readMetrics.Latencies()
				writeLatencies := writeMetrics.Latencies()
				return len(readLatencies) > 0 &&
					len(writeLatencies) > 0 &&
					slices.ContainsFunc(readLatencies, func(f float64) bool { return f > 0.0 }) &&
					slices.ContainsFunc(writeLatencies, func(f float64) bool { return f > 0.0 })
			}, testutil.WaitLong, testutil.IntervalMedium, "expected non-zero metrics")
		}()

		// Stop the test after we get some non-zero metrics.
		<-gotMetrics
		// Traffic flows only after the connection is established.
		assert.Equal(t, connectionCounts{attempts: 1, established: 1, active: 1, handshakes: 1}, gatherConnectionCounts(t, reg, method))
		cancel()
		<-runDone

		t.Logf("read errors: %.0f\n", readMetrics.Errors())
		t.Logf("write errors: %.0f\n", writeMetrics.Errors())
		t.Logf("bytes read total: %.0f\n", readMetrics.Total())
		t.Logf("bytes written total: %.0f\n", writeMetrics.Total())

		// Ensure something was both read and written.
		assert.NotZero(t, readMetrics.Total())
		assert.NotZero(t, writeMetrics.Total())
		// We want to ensure the metrics are somewhat accurate.
		assert.InDelta(t, writeMetrics.Total(), readMetrics.Total(), float64(bytesPerTick)*10)
		// Latency should report non-zero values.
		assert.NotEmpty(t, readMetrics.Latencies())
		assert.NotEmpty(t, writeMetrics.Latencies())
		// Should not report any errors!
		assert.Zero(t, readMetrics.Errors())
		assert.Zero(t, writeMetrics.Errors())
		// Run closes the connection before returning.
		assert.Zero(t, gatherConnectionCounts(t, reg, method).active)
	})

	//nolint:dupl
	t.Run("SSH", func(t *testing.T) {
		t.Parallel()
		reg := prometheus.NewRegistry()
		const method = "ssh"
		// We need to stand up an in-memory coderd and run a fake workspace.
		var (
			client    = coderdtest.New(t, &coderdtest.Options{IncludeProvisionerDaemon: true})
			firstUser = coderdtest.CreateFirstUser(t, client)
			authToken = uuid.NewString()
			agentName = "agent"
			version   = coderdtest.CreateTemplateVersion(t, client, firstUser.OrganizationID, &echo.Responses{
				Parse:         echo.ParseComplete,
				ProvisionPlan: echo.PlanComplete,
				ProvisionGraph: []*proto.Response{{
					Type: &proto.Response_Graph{
						Graph: &proto.GraphComplete{
							Resources: []*proto.Resource{{
								Name: "example",
								Type: "aws_instance",
								Agents: []*proto.Agent{{
									// Agent ID gets generated no matter what we say ¯\_(ツ)_/¯
									Name: agentName,
									Auth: &proto.Agent_Token{
										Token: authToken,
									},
									Apps: []*proto.App{},
								}},
							}},
						},
					},
				}},
			})
			template = coderdtest.CreateTemplate(t, client, firstUser.OrganizationID, version.ID)
			_        = coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
			// In order to be picked up as a scaletest workspace, the workspace must be named specifically
			ws = coderdtest.CreateWorkspace(t, client, template.ID, func(cwr *codersdk.CreateWorkspaceRequest) {
				cwr.Name = "scaletest-test"
			})
			_ = coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, ws.LatestBuild.ID)
		)

		// We also need a running agent to run this test.
		_ = agenttest.New(t, client.URL, authToken)
		resources := coderdtest.AwaitWorkspaceAgents(t, client, ws.ID)

		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)

		// Make sure the agent is connected before we go any further.
		var agentID uuid.UUID
		for _, res := range resources {
			for _, agt := range res.Agents {
				agentID = agt.ID
			}
		}
		require.NotEqual(t, uuid.Nil, agentID, "did not expect agentID to be nil")

		// Now we can start the runner.
		var (
			bytesPerTick = 1024
			tickInterval = 1000 * time.Millisecond
			readMetrics  = &testMetrics{}
			writeMetrics = &testMetrics{}
		)
		runner := workspacetraffic.NewRunner(client, workspacetraffic.Config{
			AgentID:           agentID,
			BytesPerTick:      int64(bytesPerTick),
			TickInterval:      tickInterval,
			Duration:          testutil.WaitLong,
			ReadMetrics:       readMetrics,
			WriteMetrics:      writeMetrics,
			ConnectionMetrics: workspacetraffic.NewMetrics(reg),
			SSH:               true,
			Echo:              true,
		})

		var logs strings.Builder

		runDone := make(chan struct{})
		go func() {
			defer close(runDone)
			err := runner.Run(ctx, "", &logs)
			assert.NoError(t, err, "RUN LOGS:\n%s\nEND RUN LOGS\n", logs.String())
		}()

		gotMetrics := make(chan struct{})
		go func() {
			defer close(gotMetrics)
			// Wait until we get some non-zero metrics before canceling.
			assert.Eventually(t, func() bool {
				readLatencies := readMetrics.Latencies()
				writeLatencies := writeMetrics.Latencies()
				return len(readLatencies) > 0 &&
					len(writeLatencies) > 0 &&
					slices.ContainsFunc(readLatencies, func(f float64) bool { return f > 0.0 }) &&
					slices.ContainsFunc(writeLatencies, func(f float64) bool { return f > 0.0 })
			}, testutil.WaitLong, testutil.IntervalMedium, "expected non-zero metrics")
		}()

		// Stop the test after we get some non-zero metrics.
		<-gotMetrics
		// Traffic flows only after the connection is established.
		assert.Equal(t, connectionCounts{attempts: 1, established: 1, active: 1, handshakes: 1}, gatherConnectionCounts(t, reg, method))
		cancel()
		<-runDone

		t.Logf("read errors: %.0f\n", readMetrics.Errors())
		t.Logf("write errors: %.0f\n", writeMetrics.Errors())
		t.Logf("bytes read total: %.0f\n", readMetrics.Total())
		t.Logf("bytes written total: %.0f\n", writeMetrics.Total())

		// Ensure something was both read and written.
		assert.NotZero(t, readMetrics.Total())
		assert.NotZero(t, writeMetrics.Total())
		// We want to ensure the metrics are somewhat accurate.
		assert.InDelta(t, writeMetrics.Total(), readMetrics.Total(), float64(bytesPerTick)*10)
		// Latency should report non-zero values.
		assert.NotEmpty(t, readMetrics.Latencies())
		assert.NotEmpty(t, writeMetrics.Latencies())
		// Should not report any errors!
		assert.Zero(t, readMetrics.Errors())
		assert.Zero(t, writeMetrics.Errors())
		// Run closes the connection before returning.
		assert.Zero(t, gatherConnectionCounts(t, reg, method).active)
	})

	t.Run("App", func(t *testing.T) {
		t.Parallel()
		reg := prometheus.NewRegistry()
		const method = "app"

		// Start a test server that will echo back the request body, this skips
		// the roundtrip to coderd/agent and simply tests the http request conn
		// directly.
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{})
			if err != nil {
				t.Error(err)
				return
			}

			nc := websocket.NetConn(context.Background(), c, websocket.MessageBinary)
			defer nc.Close()

			_, err = io.Copy(nc, nc)
			if err == nil || errors.Is(err, io.EOF) {
				return
			}
			// Ignore policy violations, we expect these, e.g.:
			//
			// 	failed to get reader: received close frame: status = StatusPolicyViolation and reason = "timed out"
			if websocket.CloseStatus(err) == websocket.StatusPolicyViolation {
				return
			}

			t.Error(err)
		}))
		defer srv.Close()

		// Now we can start the runner.
		var (
			bytesPerTick = 1024
			tickInterval = 1000 * time.Millisecond
			readMetrics  = &testMetrics{}
			writeMetrics = &testMetrics{}
		)
		client := codersdk.New(&url.URL{})
		runner := workspacetraffic.NewRunner(client, workspacetraffic.Config{
			BytesPerTick:      int64(bytesPerTick),
			TickInterval:      tickInterval,
			Duration:          testutil.WaitLong,
			ReadMetrics:       readMetrics,
			WriteMetrics:      writeMetrics,
			ConnectionMetrics: workspacetraffic.NewMetrics(reg),
			App: workspacetraffic.AppConfig{
				Name: "echo",
				URL:  srv.URL,
			},
		})

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		var logs strings.Builder

		runDone := make(chan struct{})
		go func() {
			defer close(runDone)
			err := runner.Run(ctx, "", &logs)
			assert.NoError(t, err, "RUN LOGS:\n%s\nEND RUN LOGS\n", logs.String())
		}()

		gotMetrics := make(chan struct{})
		go func() {
			defer close(gotMetrics)
			// Wait until we get some non-zero metrics before canceling.
			assert.Eventually(t, func() bool {
				readLatencies := readMetrics.Latencies()
				writeLatencies := writeMetrics.Latencies()
				return len(readLatencies) > 0 &&
					len(writeLatencies) > 0 &&
					slices.ContainsFunc(readLatencies, func(f float64) bool { return f > 0.0 }) &&
					slices.ContainsFunc(writeLatencies, func(f float64) bool { return f > 0.0 })
			}, testutil.WaitLong, testutil.IntervalMedium, "expected non-zero metrics")
		}()

		// Stop the test after we get some non-zero metrics.
		<-gotMetrics
		// Traffic flows only after the connection is established.
		assert.Equal(t, connectionCounts{attempts: 1, established: 1, active: 1, handshakes: 1}, gatherConnectionCounts(t, reg, method))
		cancel()
		<-runDone

		t.Logf("read errors: %.0f\n", readMetrics.Errors())
		t.Logf("write errors: %.0f\n", writeMetrics.Errors())
		t.Logf("bytes read total: %.0f\n", readMetrics.Total())
		t.Logf("bytes written total: %.0f\n", writeMetrics.Total())

		// Ensure something was both read and written.
		assert.NotZero(t, readMetrics.Total())
		assert.NotZero(t, writeMetrics.Total())
		// We want to ensure the metrics are somewhat accurate.
		assert.InDelta(t, writeMetrics.Total(), readMetrics.Total(), float64(bytesPerTick)*10)
		// Latency should report non-zero values.
		assert.NotEmpty(t, readMetrics.Latencies())
		assert.NotEmpty(t, writeMetrics.Latencies())
		// Should not report any errors!
		assert.Zero(t, readMetrics.Errors())
		assert.Zero(t, writeMetrics.Errors())
		// Run closes the connection before returning.
		assert.Zero(t, gatherConnectionCounts(t, reg, method).active)
	})
}

// TestRun_SharedAggregateMetrics covers one label-free Metrics shared by
// all runners: series aggregate, but results and zero-read validation stay
// per runner.
func TestRun_SharedAggregateMetrics(t *testing.T) {
	t.Parallel()

	reg := prometheus.NewRegistry()
	metrics := workspacetraffic.NewMetrics(reg)
	newRunner := func(echoReads bool) *workspacetraffic.Runner {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			nc := websocket.NetConn(context.Background(), c, websocket.MessageBinary)
			defer nc.Close()
			dst := io.Discard
			if echoReads {
				dst = nc
			}
			_, _ = io.Copy(dst, nc)
		}))
		t.Cleanup(srv.Close)
		return workspacetraffic.NewRunner(codersdk.New(&url.URL{}), workspacetraffic.Config{
			BytesPerTick:      1024,
			TickInterval:      50 * time.Millisecond,
			Duration:          time.Second,
			ReadMetrics:       metrics.ReadMetrics(),
			WriteMetrics:      metrics.WriteMetrics(),
			ConnectionMetrics: metrics,
			App:               workspacetraffic.AppConfig{Name: "app", URL: srv.URL},
		})
	}
	echoRunner, silentRunner := newRunner(true), newRunner(false)

	ctx := testutil.Context(t, testutil.WaitLong)
	var echoErr, silentErr error
	var wg sync.WaitGroup
	wg.Go(func() { echoErr = echoRunner.Run(ctx, "", io.Discard) })
	wg.Go(func() { silentErr = silentRunner.Run(ctx, "", io.Discard) })
	wg.Wait()
	require.NoError(t, echoErr)
	require.ErrorContains(t, silentErr, "zero bytes read from agent")

	echoRead := echoRunner.GetMetrics()[workspacetraffic.BytesReadMetric].(int64)
	require.Positive(t, echoRead)
	require.Zero(t, silentRunner.GetMetrics()[workspacetraffic.BytesReadMetric])
	require.Equal(t, int(echoRead), promhelp.CounterValue(t, reg, "coderd_scaletest_bytes_read_total", nil))
	require.Equal(t, connectionCounts{attempts: 2, established: 2, handshakes: 2}, gatherConnectionCounts(t, reg, "app"))
}

func TestRun_ConnectionFailures(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		method   string
		status   int    // Response status; zero means the server is closed.
		redirect string // If set, the dialed path redirects here first.
		// appOnOwnHost serves the app from a host other than the Coder URL.
		appOnOwnHost bool
		canceled     bool // Run with a canceled context.
		reason       string
	}{
		{name: "AppForbidden", method: "app", status: http.StatusForbidden, reason: "auth"},
		{name: "AppAuthRedirect", method: "app", status: http.StatusOK, redirect: "/api/v2/applications/auth-redirect", reason: "auth"},
		{name: "AppLoginRedirect", method: "app", status: http.StatusOK, redirect: "/login", reason: "auth"},
		// Other redirects are still followed, so the reason comes from the
		// final response.
		{name: "AppOtherRedirect", method: "app", status: http.StatusNotFound, redirect: "/other", reason: "http_4xx"},
		{name: "AppOwnLoginRedirect", method: "app", status: http.StatusNotFound, redirect: "/login", appOnOwnHost: true, reason: "http_4xx"},
		{name: "AppNotFound", method: "app", status: http.StatusNotFound, reason: "http_4xx"},
		{name: "AppNoUpgrade", method: "app", status: http.StatusOK, reason: "http_other"},
		{name: "AppRefused", method: "app", reason: "network"},
		{name: "AppCanceled", method: "app", status: http.StatusOK, canceled: true, reason: "canceled"},
		{name: "WebTerminalUnauthorized", method: "web_terminal", status: http.StatusUnauthorized, reason: "auth"},
		{name: "SSHServerError", method: "ssh", status: http.StatusInternalServerError, reason: "http_5xx"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.redirect != "" && r.URL.Path == "/" {
					http.Redirect(w, r, tt.redirect, http.StatusSeeOther)
					return
				}
				w.WriteHeader(tt.status)
			}))
			t.Cleanup(srv.Close)
			if tt.status == 0 {
				srv.Close()
			}
			srvURL, err := url.Parse(srv.URL)
			require.NoError(t, err)
			coderURL := srvURL
			if tt.appOnOwnHost {
				coderURL = &url.URL{Scheme: "http", Host: "coder.invalid"}
			}

			reg := prometheus.NewRegistry()
			cfg := workspacetraffic.Config{
				AgentID:           uuid.New(),
				BytesPerTick:      1024,
				TickInterval:      time.Second,
				Duration:          testutil.WaitLong,
				ReadMetrics:       &testMetrics{},
				WriteMetrics:      &testMetrics{},
				ConnectionMetrics: workspacetraffic.NewMetrics(reg),
				SSH:               tt.method == "ssh",
			}
			if tt.method == "app" {
				cfg.App = workspacetraffic.AppConfig{Name: "app", URL: srv.URL}
			}
			ctx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitLong))
			defer cancel()
			if tt.canceled {
				cancel()
			}

			// A parallel server's Close can close idle connections on the
			// default transport between the redirect and its follow-up.
			client := codersdk.New(coderURL, codersdk.WithHTTPClient(srv.Client()))
			err = workspacetraffic.NewRunner(client, cfg).Run(ctx, "", io.Discard)
			require.Error(t, err)
			require.Equal(t, connectionCounts{attempts: 1, failures: map[string]int{tt.reason: 1}},
				gatherConnectionCounts(t, reg, tt.method), "run error: %v", err)
		})
	}
}

// TestRun_EarlyDisconnect covers a server that ends an established app
// connection mid-test. Run fails on the read side as soon as the read ends,
// instead of waiting for the next write or the deadline.
func TestRun_EarlyDisconnect(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		close func(c *websocket.Conn)
		// errContains is a substring of the read error.
		errContains string
	}{
		// A clean close, such as coderd shutting down, reads as io.EOF.
		{name: "GoingAway", close: func(c *websocket.Conn) {
			_ = c.Close(websocket.StatusGoingAway, "shutting down")
		}, errContains: "connection closed before test duration elapsed"},
		// An abnormal close status is also reported as an early close; the
		// read loop treats every close frame as the end of the stream.
		{name: "InternalError", close: func(c *websocket.Conn) {
			_ = c.Close(websocket.StatusInternalError, "boom")
		}, errContains: "connection closed before test duration elapsed"},
		// Dropping TCP without a close frame, such as a proxy reset.
		{name: "DropTCP", close: func(c *websocket.Conn) {
			_ = c.CloseNow()
		}, errContains: "read from agent"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				// Send data so the failure is not the zero bytes check.
				if err := c.Write(r.Context(), websocket.MessageBinary, []byte("hello\n")); err != nil {
					return
				}
				tt.close(c)
			}))
			t.Cleanup(srv.Close)

			readMetrics := &testMetrics{}
			runner := workspacetraffic.NewRunner(codersdk.New(&url.URL{}), workspacetraffic.Config{
				BytesPerTick: 1024,
				// No write happens before the read ends, so only the read
				// side can detect the disconnect.
				TickInterval:      time.Hour,
				Duration:          time.Hour,
				ReadMetrics:       readMetrics,
				WriteMetrics:      &testMetrics{},
				ConnectionMetrics: workspacetraffic.NewMetrics(prometheus.NewRegistry()),
				App:               workspacetraffic.AppConfig{Name: "app", URL: srv.URL},
			})

			ctx := testutil.Context(t, testutil.WaitLong)
			errCh := make(chan error, 1)
			go func() { errCh <- runner.Run(ctx, "", io.Discard) }()
			err := testutil.RequireReceive(ctx, t, errCh)
			require.ErrorContains(t, err, "read from agent")
			require.ErrorContains(t, err, tt.errContains)
			require.Positive(t, readMetrics.GetTotalBytes())
		})
	}
}

// connectionCounts holds the connection series for one method. failures
// holds only non-zero reasons and is nil when there are none.
type connectionCounts struct {
	attempts, established, active int
	handshakes                    uint64
	failures                      map[string]int
}

// gatherConnectionCounts reads all connection series for method in one
// gather so the values are consistent with each other.
func gatherConnectionCounts(t *testing.T, reg prometheus.Gatherer, method string) connectionCounts {
	t.Helper()
	families, err := reg.Gather()
	require.NoError(t, err)

	var c connectionCounts
	for _, f := range families {
		name := strings.TrimPrefix(f.GetName(), "coderd_scaletest_workspace_traffic_")
		for _, m := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range m.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}
			if labels["method"] != method {
				continue
			}
			switch name {
			case "connection_attempts_total":
				c.attempts = int(m.GetCounter().GetValue())
			case "connections_established_total":
				c.established = int(m.GetCounter().GetValue())
			case "connections_active":
				c.active = int(m.GetGauge().GetValue())
			case "connection_handshake_latency_seconds":
				c.handshakes = m.GetHistogram().GetSampleCount()
			case "connection_failures_total":
				if v := int(m.GetCounter().GetValue()); v > 0 {
					if c.failures == nil {
						c.failures = map[string]int{}
					}
					c.failures[labels["reason"]] = v
				}
			}
		}
	}
	return c
}

type testMetrics struct {
	sync.Mutex
	errors    float64
	latencies []float64
	total     float64
}

var _ workspacetraffic.ConnMetrics = (*testMetrics)(nil)

func (m *testMetrics) AddError(f float64) {
	m.Lock()
	defer m.Unlock()
	m.errors += f
}

func (m *testMetrics) ObserveLatency(f float64) {
	m.Lock()
	defer m.Unlock()
	m.latencies = append(m.latencies, f)
}

func (m *testMetrics) AddTotal(f float64) {
	m.Lock()
	defer m.Unlock()
	m.total += f
}

func (m *testMetrics) Total() float64 {
	m.Lock()
	defer m.Unlock()
	return m.total
}

func (m *testMetrics) Errors() float64 {
	m.Lock()
	defer m.Unlock()
	return m.errors
}

func (m *testMetrics) Latencies() []float64 {
	m.Lock()
	defer m.Unlock()
	return m.latencies
}

func (m *testMetrics) GetTotalBytes() int64 {
	m.Lock()
	defer m.Unlock()
	return int64(m.total)
}
