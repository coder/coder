package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	notificationsLib "github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/notifications/notificationstest"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/harness"
	"github.com/coder/coder/v2/scaletest/loadtestutil"
	"github.com/coder/coder/v2/scaletest/notifications"
	"github.com/coder/coder/v2/scaletest/workspacetraffic"
	"github.com/coder/coder/v2/testutil"
)

func TestWorkspaceTargetRangeStopsAfterMatchingPage(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v2/users/me", "/api/v2/deployment/config":
			_, _ = w.Write([]byte(`{}`))
		case "/api/v2/workspaces":
			switch r.URL.Query().Get("offset") {
			case "", "0":
				// Name search can match a substring. Only 99 rows qualify.
				_, _ = w.Write([]byte(`{"workspaces":[` + strings.Repeat(`{"name":"scaletest-first"},`, 99) + `{"name":"not-scaletest-first"}],"count":300}`))
			case "100":
				_, _ = w.Write([]byte(`{"workspaces":[{"name":"scaletest-next"},{"name":"scaletest-extra"}],"count":300}`))
			default:
				http.Error(w, "read beyond target", http.StatusInternalServerError)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	u, err := url.Parse(server.URL)
	require.NoError(t, err)
	flags := workspaceTargetFlags{targetWorkspaces: "99:100"}
	workspaces, err := flags.getTargetedWorkspaces(testutil.Context(t, testutil.WaitShort), codersdk.New(u), nil, io.Discard)
	require.NoError(t, err)
	require.Len(t, workspaces, 1)
	require.Equal(t, "scaletest-next", workspaces[0].Name)
}

func TestScaleTestWorkspaceTrafficMetrics(t *testing.T) {
	t.Parallel()

	const reads = "coderd_scaletest_bytes_read_total"
	recordReads := func(perWorkspace bool) *prometheus.Registry {
		reg := prometheus.NewRegistry()
		metrics := trafficMetrics{perWorkspace: perWorkspace}
		metrics.register(reg)
		a := workspacetraffic.Config{WorkspaceName: "a", AgentName: "main"}
		b := workspacetraffic.Config{WorkspaceName: "b", AgentName: "main"}
		metrics.configure(&a, "alice")
		metrics.configure(&b, "alice")
		a.ReadMetrics.AddTotal(3)
		b.ReadMetrics.AddTotal(5)
		return reg
	}

	aggregate := recordReads(false)
	require.Equal(t, 8, promhelp.CounterValue(t, aggregate, reads, nil))

	perWorkspace := recordReads(true)
	require.Equal(t, 3, promhelp.CounterValue(t, perWorkspace, reads, prometheus.Labels{
		"username": "alice", "workspace_name": "a", "agent_name": "main",
	}))
	require.Equal(t, 5, promhelp.CounterValue(t, perWorkspace, reads, prometheus.Labels{
		"username": "alice", "workspace_name": "b", "agent_name": "main",
	}))
}

func TestScaleTestWorkspaceTrafficDiagnostics(t *testing.T) {
	t.Parallel()

	handler := trafficMetricsHandler(prometheus.NewRegistry(), harness.NewTestHarness(nil, nil))
	scrape := func() string {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		return rec.Body.String()
	}
	// The duration of the first scrape is visible on the second.
	scrape()
	body := scrape()
	require.Contains(t, body, "\ngo_goroutines ")
	require.Contains(t, body, "\ncoderd_scaletest_log_buffer_bytes 0\n")
	require.Contains(t, body, "\ncoderd_scaletest_log_discarded_bytes_total 0\n")
	require.Contains(t, body, "\ncoderd_scaletest_scrape_duration_seconds_count 1\n")
}

func TestScaleTestWorkspaceTrafficProfiles(t *testing.T) {
	t.Parallel()

	handler := trafficProfiles()
	get := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/debug/pprof/"+path, nil)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		return resp
	}
	heap := get("heap")
	require.Equal(t, http.StatusOK, heap.Code)
	require.NotEmpty(t, heap.Body.Bytes())
	// The job passes credentials on its command line.
	require.Equal(t, http.StatusNotFound, get("cmdline").Code)
}

func TestScaleTestWorkspaceTrafficPathApp(t *testing.T) {
	t.Parallel()

	proxy := codersdk.New(&url.URL{Scheme: "https", Host: "proxy.example.com"})
	ws := codersdk.Workspace{OwnerName: "owner", Name: "workspace"}
	agent := codersdk.WorkspaceAgent{Name: "main", Apps: []codersdk.WorkspaceApp{{Slug: "wsec"}}}

	app, err := createWorkspaceAppConfig(proxy, "", "wsec", ws, agent)
	require.NoError(t, err)
	// The WebSocket handshake must target the app root without a redirect.
	require.Equal(t, "https://proxy.example.com/@owner/workspace.main/apps/wsec/", app.URL)
}

// TestComputeNotificationLatencies verifies that every recorded receipt produces
// its own latency sample measured against the batch trigger time, and that
// failed runs are skipped entirely.
func TestComputeNotificationLatencies(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := testutil.Logger(t)

	triggerTime := time.Date(2024, time.January, 1, 0, 0, 0, 0, time.UTC)

	results := harness.Results{
		Runs: map[string]harness.RunResult{
			// Failed runs are skipped, so their receipts must not be measured.
			"failed": {
				Error: xerrors.New("run failed"),
				Metrics: map[string]any{
					notifications.WebsocketNotificationReceiptTimeMetric: []time.Time{triggerTime.Add(time.Second)},
				},
			},
			// Two websocket receipts must yield two samples.
			"websocket": {
				Metrics: map[string]any{
					notifications.WebsocketNotificationReceiptTimeMetric: []time.Time{triggerTime.Add(3 * time.Second), triggerTime.Add(5 * time.Second)},
				},
			},
			// SMTP receipts are also measured against the batch trigger time.
			"smtp": {
				Metrics: map[string]any{
					notifications.SMTPNotificationReceiptTimeMetric: []time.Time{triggerTime.Add(4 * time.Second)},
				},
			},
		},
	}

	reg := prometheus.NewRegistry()
	metrics := notifications.NewMetrics(reg)

	require.NoError(t, computeNotificationLatencies(ctx, logger, triggerTime, results, metrics))

	require.Equal(t, uint64(2), latencySampleCount(t, reg, notifications.NotificationTypeWebsocket),
		"each websocket receipt should produce its own latency sample")
	require.Equal(t, uint64(1), latencySampleCount(t, reg, notifications.NotificationTypeSMTP),
		"each SMTP receipt should produce a latency sample")
}

// latencySampleCount returns how many latency observations were recorded for the
// given notification type across all label sets.
func latencySampleCount(t *testing.T, reg *prometheus.Registry, notificationType notifications.NotificationType) uint64 {
	t.Helper()

	mfs, err := reg.Gather()
	require.NoError(t, err)

	var total uint64
	for _, mf := range mfs {
		if mf.GetName() != "coderd_scaletest_notification_delivery_latency_seconds" {
			continue
		}
		for _, m := range mf.GetMetric() {
			for _, label := range m.GetLabel() {
				if label.GetName() == "notification_type" && label.GetValue() == string(notificationType) {
					total += m.GetHistogram().GetSampleCount()
				}
			}
		}
	}
	return total
}

// TestTriggerNotificationsUsesDisplayNames verifies that each template the
// generator deletes notifies template admins with the display name that
// receivers wait for, so receipts can be tied to this run, and that templates
// from other runs survive even when their names share the generator's prefix.
func TestTriggerNotificationsUsesDisplayNames(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	logger := testutil.Logger(t)

	enqueuer := notificationstest.NewFakeEnqueuer()
	client := coderdtest.New(t, &coderdtest.Options{NotificationsEnqueuer: enqueuer})
	first := coderdtest.CreateFirstUser(t, client)
	_, admin := coderdtest.CreateAnotherUser(t, client, first.OrganizationID, rbac.RoleTemplateAdmin())
	unrelated := createUnrelatedNotificationTemplates(t, client, first.OrganizationID)

	pending := pendingNotificationImports(t, client, first.OrganizationID)
	templates, err := newNotificationTemplates(2)
	require.NoError(t, err)

	triggerCh := make(chan time.Time, 1)
	triggerNotifications(ctx, logger, client, first.OrganizationID, new(sync.WaitGroup), testutil.WaitShort, templates, triggerCh)
	require.False(t, testutil.RequireReceive(ctx, t, triggerCh).IsZero(), "templates should have been deleted")

	var want, notified []string
	for _, tmpl := range templates {
		want = append(want, tmpl.DisplayName)
	}
	for _, sent := range enqueuer.Sent(notificationstest.WithTemplateID(notificationsLib.TemplateTemplateDeleted)) {
		if sent.UserID == admin.ID {
			notified = append(notified, sent.Labels["name"])
		}
	}
	require.ElementsMatch(t, want, notified)
	requireTemplateNames(ctx, t, client, first.OrganizationID, unrelated)
	require.ElementsMatch(t, pending, pendingNotificationImports(t, client, first.OrganizationID))
}

// TestTriggerNotificationsCleansUpOnFailure verifies that when the run aborts
// part way, cleanup deletes only the templates this run created.
func TestTriggerNotificationsCleansUpOnFailure(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	// The aborted run logs the failed creation.
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	client := coderdtest.New(t, nil)
	first := coderdtest.CreateFirstUser(t, client)
	unrelated := createUnrelatedNotificationTemplates(t, client, first.OrganizationID)

	pending := pendingNotificationImports(t, client, first.OrganizationID)
	templates, err := newNotificationTemplates(2)
	require.NoError(t, err)
	// The server rejects a display name with trailing whitespace, so the run
	// aborts after creating the first template.
	templates[1].DisplayName += " "

	triggerCh := make(chan time.Time, 1)
	triggerNotifications(ctx, logger, client, first.OrganizationID, new(sync.WaitGroup), testutil.WaitShort, templates, triggerCh)
	require.True(t, testutil.RequireReceive(ctx, t, triggerCh).IsZero(), "no deletion batch should have started")

	requireTemplateNames(ctx, t, client, first.OrganizationID, unrelated)
	require.ElementsMatch(t, pending, pendingNotificationImports(t, client, first.OrganizationID))
}

func pendingNotificationImports(t *testing.T, client *codersdk.Client, orgID uuid.UUID) []uuid.UUID {
	t.Helper()
	jobs, err := client.OrganizationProvisionerJobs(t.Context(), orgID, &codersdk.OrganizationProvisionerJobsOptions{
		Status: []codersdk.ProvisionerJobStatus{codersdk.ProvisionerJobPending},
	})
	require.NoError(t, err)
	var ids []uuid.UUID
	for _, job := range jobs {
		ids = append(ids, job.ID)
	}
	return ids
}

// createUnrelatedNotificationTemplates creates templates that another run, or
// an earlier version of the generator, could have left behind, and returns
// their names.
func createUnrelatedNotificationTemplates(t *testing.T, client *codersdk.Client, orgID uuid.UUID) []string {
	t.Helper()

	names := []string{"scaletest-test-template-0", "scaletest-notif-00000000-0"}
	for _, name := range names {
		version := coderdtest.CreateTemplateVersion(t, client, orgID, nil)
		coderdtest.CreateTemplate(t, client, orgID, version.ID, func(r *codersdk.CreateTemplateRequest) {
			r.Name = name
		})
	}
	return names
}

// requireTemplateNames requires the organization's templates to be exactly the
// named ones.
func requireTemplateNames(ctx context.Context, t *testing.T, client *codersdk.Client, orgID uuid.UUID, want []string) {
	t.Helper()

	remaining, err := client.Templates(ctx, codersdk.TemplateFilter{OrganizationID: orgID})
	require.NoError(t, err)
	got := make([]string, 0, len(remaining))
	for _, tmpl := range remaining {
		got = append(got, tmpl.Name)
	}
	require.ElementsMatch(t, want, got)
}

// TestFilterScaletestUsersByPrefix covers the pure user-selection logic behind
// the notifications scaletest user reuse: an infix pool must not pick up users
// from the default pool (isolation), non-scaletest users are ignored, and the
// username guard rejects users that only match the prefix in another field.
func TestFilterScaletestUsersByPrefix(t *testing.T) {
	t.Parallel()

	users := []codersdk.User{
		scaletestUser("scaletest-notif-aaaaaaaa-0", "aaaaaaaa-0@scaletest.local"),
		scaletestUser("scaletest-notif-bbbbbbbb-1", "bbbbbbbb-1@scaletest.local"),
		// Default pool: a scaletest user that is NOT in the notif pool.
		scaletestUser("scaletest-cccccccc-0", "cccccccc-0@scaletest.local"),
		// Not a scaletest user at all.
		scaletestUser("regular-user", "regular@example.com"),
		// Scaletest email but a username that does not start with the prefix; the
		// guard must reject it even though a search could surface it.
		scaletestUser("admin", "scaletest-notif-dddddddd-9@scaletest.local"),
	}

	cases := []struct {
		name   string
		prefix string
		want   []string
	}{
		{
			name:   "infix isolates its own pool",
			prefix: "scaletest-notif-",
			want: []string{
				"scaletest-notif-aaaaaaaa-0",
				"scaletest-notif-bbbbbbbb-1",
			},
		},
		{
			name:   "default prefix selects all scaletest users",
			prefix: loadtestutil.ScaleTestPrefix + "-",
			want: []string{
				"scaletest-notif-aaaaaaaa-0",
				"scaletest-notif-bbbbbbbb-1",
				"scaletest-cccccccc-0",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := filterScaletestUsersByPrefix(users, tc.prefix)

			gotNames := make([]string, 0, len(got))
			for _, u := range got {
				gotNames = append(gotNames, u.Username)
			}
			require.ElementsMatch(t, tc.want, gotNames)
		})
	}
}

func scaletestUser(username, email string) codersdk.User {
	return codersdk.User{
		ReducedUser: codersdk.ReducedUser{
			MinimalUser: codersdk.MinimalUser{Username: username},
			Email:       email,
		},
	}
}
