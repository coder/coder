package notifications

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	notificationsLib "github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/smtpmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
)

const (
	firstTemplateTitle  = `Template "Scaletest notifications 0a1b2c3d 0" deleted`
	secondTemplateTitle = `Template "Scaletest notifications 0a1b2c3d 1" deleted`
	// unrelatedTitle shares a prefix with an expected name, so a substring
	// match would wrongly count it.
	unrelatedTitle = `Template "Scaletest notifications 0a1b2c3d 10" deleted`
)

var expectedTemplateNames = []string{
	"Scaletest notifications 0a1b2c3d 0",
	"Scaletest notifications 0a1b2c3d 1",
}

// TestWatchNotifications_CountsOnlyThisRun verifies that the websocket watcher
// counts one deletion notification per expected template, ignoring repeat
// deliveries, deletions of other templates and other notification types.
func TestWatchNotifications_CountsOnlyThisRun(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := testutil.Logger(t)

	deletionType := notificationsLib.TemplateTemplateDeleted

	msgs := []codersdk.GetInboxNotificationResponse{
		{Notification: codersdk.InboxNotification{ID: uuid.New(), TemplateID: deletionType, Title: unrelatedTitle}},
		{Notification: codersdk.InboxNotification{ID: uuid.New(), TemplateID: deletionType, Title: firstTemplateTitle}},
		// A second delivery for the same template under a new ID.
		{Notification: codersdk.InboxNotification{ID: uuid.New(), TemplateID: deletionType, Title: firstTemplateTitle}},
		{Notification: codersdk.InboxNotification{ID: uuid.New(), TemplateID: uuid.New(), Title: secondTemplateTitle}},
		{Notification: codersdk.InboxNotification{ID: uuid.New(), TemplateID: deletionType, Title: secondTemplateTitle}},
	}

	// The server sends a sentinel only after the watcher returns. Reading it as
	// the next message shows the watcher consumed every scripted message, so an
	// unrelated or repeat delivery cannot have completed it early.
	const sentinelTitle = "sentinel"
	watcherDone := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "done")
		write := func(m codersdk.GetInboxNotificationResponse) error {
			b, err := json.Marshal(m)
			if err != nil {
				return err
			}
			return conn.Write(r.Context(), websocket.MessageText, b)
		}
		for _, m := range msgs {
			if err := write(m); err != nil {
				return
			}
		}
		select {
		case <-watcherDone:
		case <-r.Context().Done():
			return
		}
		if err := write(codersdk.GetInboxNotificationResponse{Notification: codersdk.InboxNotification{Title: sentinelTitle}}); err != nil {
			return
		}
		// Drain reads so the client's close handshake completes promptly instead
		// of waiting out the close grace period.
		for {
			if _, _, err := conn.Read(r.Context()); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	// nolint:bodyclose // The websocket upgrade response body is closed via conn.
	conn, _, err := websocket.Dial(ctx, srv.URL, nil)
	require.NoError(t, err)
	defer conn.Close(websocket.StatusNormalClosure, "done")

	runner := NewRunner(nil, Config{
		Metrics:               NewMetrics(prometheus.NewRegistry()),
		ExpectedTemplateNames: expectedTemplateNames,
	})

	err = runner.watchNotifications(ctx, conn, codersdk.User{}, logger)
	require.NoError(t, err)
	require.Len(t, runner.websocketDeletionReceiptTimes, len(expectedTemplateNames))

	close(watcherDone)
	next, err := readNotification(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, sentinelTitle, next.Notification.Title)
}

// TestWatchNotificationsSMTP_CountsOnlyThisRun verifies that the SMTP watcher
// counts one deletion email per expected template across polls, ignoring
// emails seen in an earlier poll, repeat deliveries, deletions of other
// templates and other notification types. The recipient contains a "+", which
// decodes to a space unless the watcher escapes the query.
func TestWatchNotificationsSMTP_CountsOnlyThisRun(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := testutil.Logger(t)

	deletionType := notificationsLib.TemplateTemplateDeleted
	now := time.Now()

	// The SMTP API returns every email to the recipient on each poll, so the
	// second poll repeats the first.
	firstPoll := []smtpmock.EmailSummary{
		{MessageID: "unrelated", Subject: unrelatedTitle, Date: now, NotificationTemplateID: deletionType},
		{MessageID: "first", Subject: firstTemplateTitle, Date: now, NotificationTemplateID: deletionType},
		{MessageID: "first-repeat", Subject: firstTemplateTitle, Date: now, NotificationTemplateID: deletionType},
		{MessageID: "other-type", Subject: secondTemplateTitle, Date: now, NotificationTemplateID: uuid.New()},
	}
	secondPoll := append(append([]smtpmock.EmailSummary{}, firstPoll...),
		smtpmock.EmailSummary{MessageID: "second", Subject: secondTemplateTitle, Date: now, NotificationTemplateID: deletionType},
	)

	const email = "admin+0@coder.com"
	var polls atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		summaries := []smtpmock.EmailSummary{}
		if r.URL.Query().Get("email") == email {
			summaries = firstPoll
			if polls.Add(1) > 1 {
				summaries = secondPoll
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(summaries)
	}))
	defer srv.Close()

	mClock := quartz.NewMock(t)
	tickerTrap := mClock.Trap().TickerFunc("smtp")
	defer tickerTrap.Close()

	runner := NewRunner(nil, Config{
		Metrics:               NewMetrics(prometheus.NewRegistry()),
		ExpectedTemplateNames: expectedTemplateNames,
		SMTPApiURL:            srv.URL,
		SMTPRequestTimeout:    testutil.WaitShort,
		SMTPHttpClient:        srv.Client(),
	}).WithClock(mClock)

	errCh := make(chan error, 1)
	go func() {
		errCh <- runner.watchNotificationsSMTP(ctx, codersdk.User{ReducedUser: codersdk.ReducedUser{Email: email}}, logger)
	}()
	tickerTrap.MustWait(ctx).MustRelease(ctx)

	// After the first poll only the first template has arrived.
	_, w := mClock.AdvanceNext()
	w.MustWait(ctx)
	runner.smtpReceiptTimesMu.RLock()
	require.Len(t, runner.smtpReceiptTimes, 1)
	runner.smtpReceiptTimesMu.RUnlock()

	_, w = mClock.AdvanceNext()
	w.MustWait(ctx)
	require.NoError(t, testutil.RequireReceive(ctx, t, errCh))

	require.Len(t, runner.smtpReceiptTimes, len(expectedTemplateNames))
	require.EqualValues(t, 2, polls.Load())
}
