package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	notificationsLib "github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/harness"
	"github.com/coder/coder/v2/scaletest/loadtestutil"
	"github.com/coder/coder/v2/scaletest/smtpmock"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
)

type Runner struct {
	client *codersdk.Client
	cfg    Config

	websocketDeletionReceiptTimes   []time.Time
	websocketDeletionReceiptTimesMu sync.RWMutex

	smtpReceiptTimes   []time.Time
	smtpReceiptTimesMu sync.RWMutex

	clock quartz.Clock
}

func NewRunner(client *codersdk.Client, cfg Config) *Runner {
	return &Runner{
		client: client,
		cfg:    cfg,
		clock:  quartz.NewReal(),
	}
}

func (r *Runner) WithClock(clock quartz.Clock) *Runner {
	r.clock = clock
	return r
}

var (
	_ harness.Runnable    = &Runner{}
	_ harness.Cleanable   = &Runner{}
	_ harness.Collectable = &Runner{}
)

func (r *Runner) Run(ctx context.Context, _ string, logs io.Writer) error {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	reachedBarrier := false
	defer func() {
		if !reachedBarrier {
			r.cfg.DialBarrier.Done()
		}
	}()

	reachedReceivingWatchBarrier := false
	defer func() {
		if r.cfg.IsTemplateAdmin && !reachedReceivingWatchBarrier {
			r.cfg.ReceivingWatchBarrier.Done()
		}
	}()

	logs = loadtestutil.NewSyncWriter(logs)
	logger := slog.Make(sloghuman.Sink(logs)).Leveled(slog.LevelDebug)
	r.client.SetLogger(logger)
	r.client.SetLogBodies(true)

	// The runner always reuses an existing user; it never creates one. The user
	// must already hold any role needed to receive the notifications under test.
	newUser := r.cfg.PreCreatedUser
	newUserClient := codersdk.New(r.client.URL,
		codersdk.WithSessionToken(r.cfg.SessionToken),
		codersdk.WithLogger(logger),
		codersdk.WithLogBodies())

	logger.Info(ctx, "reusing existing user", slog.F("username", newUser.Username), slog.F("user_id", newUser.ID.String()))

	logger.Info(ctx, "notification runner is ready")

	dialCtx, cancel := context.WithTimeout(ctx, r.cfg.DialTimeout)
	defer cancel()

	logger.Info(ctx, "connecting to notification websocket")
	conn, err := r.dialNotificationWebsocket(dialCtx, newUserClient, logger)
	if err != nil {
		return xerrors.Errorf("dial notification websocket: %w", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")
	logger.Info(ctx, "connected to notification websocket")

	reachedBarrier = true
	r.cfg.DialBarrier.Done()
	r.cfg.DialBarrier.Wait()

	if !r.cfg.IsTemplateAdmin {
		logger.Info(ctx, "maintaining websocket connection, waiting for receiving users to complete")

		// Wait for receiving users to complete
		done := make(chan struct{})
		go func() {
			r.cfg.ReceivingWatchBarrier.Wait()
			close(done)
		}()

		select {
		case <-done:
			logger.Info(ctx, "receiving users complete, closing connection")
		case <-ctx.Done():
			logger.Info(ctx, "context canceled, closing connection")
		}
		return nil
	}

	logger.Info(ctx, "waiting for notifications", slog.F("timeout", r.cfg.NotificationTimeout))

	watchCtx, cancel := context.WithTimeout(ctx, r.cfg.NotificationTimeout)
	defer cancel()

	eg, egCtx := errgroup.WithContext(watchCtx)

	eg.Go(func() error {
		return r.watchNotifications(egCtx, conn, newUser, logger)
	})

	if r.cfg.SMTPApiURL != "" {
		logger.Info(ctx, "running SMTP notification watcher")
		eg.Go(func() error {
			return r.watchNotificationsSMTP(egCtx, newUser, logger)
		})
	}

	if err := eg.Wait(); err != nil {
		return xerrors.Errorf("notification watch failed: %w", err)
	}

	reachedReceivingWatchBarrier = true
	r.cfg.ReceivingWatchBarrier.Done()

	return nil
}

func (*Runner) Cleanup(_ context.Context, _ string, _ io.Writer) error {
	// The runner reuses an existing user and never creates one, so there is
	// nothing to clean up.
	return nil
}

const (
	WebsocketNotificationReceiptTimeMetric = "notification_websocket_receipt_time"
	SMTPNotificationReceiptTimeMetric      = "notification_smtp_receipt_time"
)

func (r *Runner) GetMetrics() map[string]any {
	r.websocketDeletionReceiptTimesMu.RLock()
	websocketDeletionReceiptTimes := slices.Clone(r.websocketDeletionReceiptTimes)
	r.websocketDeletionReceiptTimesMu.RUnlock()

	r.smtpReceiptTimesMu.RLock()
	smtpReceiptTimes := slices.Clone(r.smtpReceiptTimes)
	r.smtpReceiptTimesMu.RUnlock()

	return map[string]any{
		WebsocketNotificationReceiptTimeMetric: websocketDeletionReceiptTimes,
		SMTPNotificationReceiptTimeMetric:      smtpReceiptTimes,
	}
}

func (r *Runner) dialNotificationWebsocket(ctx context.Context, client *codersdk.Client, logger slog.Logger) (*websocket.Conn, error) {
	u, err := client.URL.Parse("/api/v2/notifications/inbox/watch")
	if err != nil {
		logger.Error(ctx, "parse notification URL", slog.Error(err))
		r.cfg.Metrics.AddError("parse_url")
		return nil, xerrors.Errorf("parse notification URL: %w", err)
	}

	conn, resp, err := websocket.Dial(ctx, u.String(), &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Coder-Session-Token": []string{client.SessionToken()},
		},
	})
	if err != nil {
		if resp != nil {
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusSwitchingProtocols {
				err = codersdk.ReadBodyAsError(resp)
			}
		}
		logger.Error(ctx, "dial notification websocket", slog.Error(err))
		r.cfg.Metrics.AddError("dial")
		return nil, xerrors.Errorf("dial notification websocket: %w", err)
	}

	return conn, nil
}

// deletedTemplateName extracts the template name from the inbox title or email
// subject of a TemplateTemplateDeleted notification, both rendered as
// `Template "<name>" deleted`.
func deletedTemplateName(title string) (string, bool) {
	start := strings.IndexByte(title, '"')
	end := strings.LastIndexByte(title, '"')
	if start < 0 || end <= start {
		return "", false
	}
	return title[start+1 : end], true
}

type receipt int

const (
	// receiptUnrelated is a deletion of a template outside this run.
	receiptUnrelated receipt = iota
	// receiptRepeat is another delivery for a template already received.
	receiptRepeat
	// receiptExpected is the first delivery for one of this run's templates.
	receiptExpected
)

// deletionReceipts tracks which of this run's template deletions one channel
// has delivered, so that unrelated deletions and repeat deliveries are never
// counted.
type deletionReceipts struct {
	// received is keyed by every expected template name.
	received  map[string]bool
	remaining int
}

func newDeletionReceipts(names []string) *deletionReceipts {
	received := make(map[string]bool, len(names))
	for _, name := range names {
		received[name] = false
	}
	return &deletionReceipts{received: received, remaining: len(received)}
}

// record classifies the deletion notification with the given title and marks
// its template as received when it is expected.
func (d *deletionReceipts) record(title string) receipt {
	name, ok := deletedTemplateName(title)
	if !ok {
		return receiptUnrelated
	}
	received, expected := d.received[name]
	switch {
	case !expected:
		return receiptUnrelated
	case received:
		return receiptRepeat
	}
	d.received[name] = true
	d.remaining--
	return receiptExpected
}

// watchNotifications reads notifications from the websocket and returns once a
// TemplateTemplateDeleted notification has arrived for every expected template
// name. Each template is counted once, and deletions of other templates and
// other notification types are ignored.
func (r *Runner) watchNotifications(ctx context.Context, conn *websocket.Conn, user codersdk.User, logger slog.Logger) error {
	logger.Info(ctx, "waiting for notifications",
		slog.F("username", user.Username),
		slog.F("expected_templates", r.cfg.ExpectedTemplateNames))

	receipts := newDeletionReceipts(r.cfg.ExpectedTemplateNames)

	for receipts.remaining > 0 {
		select {
		case <-ctx.Done():
			return xerrors.Errorf("context canceled while waiting for notifications: %w", ctx.Err())
		default:
		}

		notif, err := readNotification(ctx, conn)
		if err != nil {
			logger.Error(ctx, "read notification", slog.Error(err))
			r.cfg.Metrics.AddError("read_notification_websocket")
			return xerrors.Errorf("read notification: %w", err)
		}

		// This load generator only triggers template deletions, so ignore any
		// other notification type.
		if notif.Notification.TemplateID != notificationsLib.TemplateTemplateDeleted {
			logger.Debug(ctx, "ignoring non-deletion notification",
				slog.F("template_id", notif.Notification.TemplateID),
				slog.F("title", notif.Notification.Title))
			continue
		}

		switch receipts.record(notif.Notification.Title) {
		case receiptUnrelated:
			logger.Info(ctx, "ignoring deletion of a template outside this run",
				slog.F("notification_id", notif.Notification.ID),
				slog.F("title", notif.Notification.Title))
			continue
		case receiptRepeat:
			logger.Warn(ctx, "ignoring repeat deletion notification",
				slog.F("notification_id", notif.Notification.ID),
				slog.F("title", notif.Notification.Title))
			continue
		case receiptExpected:
		}

		receiptTime := time.Now()
		r.websocketDeletionReceiptTimesMu.Lock()
		r.websocketDeletionReceiptTimes = append(r.websocketDeletionReceiptTimes, receiptTime)
		r.websocketDeletionReceiptTimesMu.Unlock()

		logger.Info(ctx, "received expected notification",
			slog.F("notification_id", notif.Notification.ID),
			slog.F("remaining", receipts.remaining),
			slog.F("title", notif.Notification.Title),
			slog.F("receipt_time", receiptTime))
	}

	logger.Info(ctx, "received all expected notifications")
	return nil
}

// watchNotificationsSMTP polls the SMTP HTTP API and returns once a
// TemplateTemplateDeleted email has arrived for every expected template name.
// Each poll returns every email to the user, so messages already seen are
// skipped by message ID. Each template is counted once, and deletions of other
// templates and other notification types are ignored.
func (r *Runner) watchNotificationsSMTP(ctx context.Context, user codersdk.User, logger slog.Logger) error {
	logger.Info(ctx, "polling SMTP API for notifications",
		slog.F("email", user.Email),
		slog.F("expected_templates", r.cfg.ExpectedTemplateNames))

	seen := make(map[string]bool)
	receipts := newDeletionReceipts(r.cfg.ExpectedTemplateNames)

	apiURL := fmt.Sprintf("%s/messages?%s", r.cfg.SMTPApiURL, url.Values{"email": {user.Email}}.Encode())
	httpClient := r.cfg.SMTPHttpClient

	const smtpPollInterval = 2 * time.Second
	done := xerrors.New("done")

	tkr := r.clock.TickerFunc(ctx, smtpPollInterval, func() error {
		reqCtx, cancel := context.WithTimeout(ctx, r.cfg.SMTPRequestTimeout)
		defer cancel()

		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, apiURL, nil)
		if err != nil {
			logger.Error(ctx, "create SMTP API request", slog.Error(err))
			r.cfg.Metrics.AddError("smtp_create_request")
			return xerrors.Errorf("create SMTP API request: %w", err)
		}

		resp, err := httpClient.Do(req)
		if err != nil {
			logger.Error(ctx, "poll smtp api for notifications", slog.Error(err))
			r.cfg.Metrics.AddError("smtp_poll")
			return nil
		}

		if resp.StatusCode != http.StatusOK {
			// discard the response to allow reusing of the connection
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			logger.Error(ctx, "smtp api returned non-200 status", slog.F("status", resp.StatusCode))
			r.cfg.Metrics.AddError("smtp_bad_status")
			return nil
		}

		var summaries []smtpmock.EmailSummary
		if err := json.NewDecoder(resp.Body).Decode(&summaries); err != nil {
			_ = resp.Body.Close()
			logger.Error(ctx, "decode smtp api response", slog.Error(err))
			r.cfg.Metrics.AddError("smtp_decode")
			return xerrors.Errorf("decode smtp api response: %w", err)
		}
		_ = resp.Body.Close()

		for _, summary := range summaries {
			if seen[summary.MessageID] {
				continue
			}
			seen[summary.MessageID] = true

			// This load generator only triggers template deletions, so ignore any
			// other notification type.
			if summary.NotificationTemplateID != notificationsLib.TemplateTemplateDeleted {
				continue
			}

			switch receipts.record(summary.Subject) {
			case receiptUnrelated:
				logger.Info(ctx, "ignoring deletion email for a template outside this run",
					slog.F("message_id", summary.MessageID),
					slog.F("subject", summary.Subject))
				continue
			case receiptRepeat:
				logger.Warn(ctx, "ignoring repeat deletion email",
					slog.F("message_id", summary.MessageID),
					slog.F("subject", summary.Subject))
				continue
			case receiptExpected:
			}

			receiptTime := summary.Date
			if receiptTime.IsZero() {
				receiptTime = time.Now()
			}

			r.smtpReceiptTimesMu.Lock()
			r.smtpReceiptTimes = append(r.smtpReceiptTimes, receiptTime)
			r.smtpReceiptTimesMu.Unlock()

			logger.Info(ctx, "received expected notification via SMTP",
				slog.F("message_id", summary.MessageID),
				slog.F("subject", summary.Subject),
				slog.F("remaining", receipts.remaining),
				slog.F("receipt_time", receiptTime))
		}

		if receipts.remaining == 0 {
			logger.Info(ctx, "received all expected notifications via SMTP")
			return done
		}

		return nil
	}, "smtp")

	err := tkr.Wait()
	if errors.Is(err, done) {
		return nil
	}

	return err
}

func readNotification(ctx context.Context, conn *websocket.Conn) (codersdk.GetInboxNotificationResponse, error) {
	_, message, err := conn.Read(ctx)
	if err != nil {
		return codersdk.GetInboxNotificationResponse{}, err
	}

	var notif codersdk.GetInboxNotificationResponse
	if err := json.Unmarshal(message, &notif); err != nil {
		return codersdk.GetInboxNotificationResponse{}, xerrors.Errorf("unmarshal notification: %w", err)
	}

	return notif, nil
}
