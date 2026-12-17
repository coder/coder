package cli

import (
	"net/url"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/harness"
	"github.com/coder/coder/v2/scaletest/notifications"
	"github.com/coder/coder/v2/testutil"
)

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
