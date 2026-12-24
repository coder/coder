package notifications_test

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"text/template"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	notificationsLib "github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/notifications/dispatch"
	"github.com/coder/coder/v2/coderd/notifications/render"
	"github.com/coder/coder/v2/coderd/notifications/types"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/notifications"
	"github.com/coder/coder/v2/scaletest/smtpmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
	"github.com/coder/serpent"
)

func TestRun(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	logger := testutil.Logger(t)
	db, ps := dbtestutil.NewDB(t)

	inboxHandler := dispatch.NewInboxHandler(logger.Named("inbox"), db, ps)

	client := coderdtest.New(t, &coderdtest.Options{
		Database: db,
		Pubsub:   ps,
	})
	firstUser := coderdtest.CreateFirstUser(t, client)

	const numReceivingUsers = 2
	const numRegularUsers = 2
	dialBarrier := new(sync.WaitGroup)
	receivingWatchBarrier := new(sync.WaitGroup)
	dialBarrier.Add(numReceivingUsers + numRegularUsers)
	receivingWatchBarrier.Add(numReceivingUsers)
	metrics := notifications.NewMetrics(prometheus.NewRegistry())

	eg, runCtx := errgroup.WithContext(ctx)

	templateNames := []string{"Scaletest notifications 0a1b2c3d 0", "Scaletest notifications 0a1b2c3d 1"}

	// Start receiving runners who will receive notifications
	receivingRunners := make([]*notifications.Runner, 0, numReceivingUsers)
	receivingUsers := make([]codersdk.User, 0, numReceivingUsers)
	for i := range numReceivingUsers {
		userClient, user := coderdtest.CreateAnotherUser(t, client, firstUser.OrganizationID, rbac.RoleOwner())
		receivingUsers = append(receivingUsers, user)
		runnerCfg := notifications.Config{
			SessionToken:          userClient.SessionToken(),
			PreCreatedUser:        user,
			NotificationTimeout:   testutil.WaitLong,
			DialTimeout:           testutil.WaitLong,
			Metrics:               metrics,
			DialBarrier:           dialBarrier,
			ReceivingWatchBarrier: receivingWatchBarrier,
			IsTemplateAdmin:       true,
			ExpectedTemplateNames: templateNames,
		}
		err := runnerCfg.Validate()
		require.NoError(t, err)

		runner := notifications.NewRunner(client, runnerCfg)
		receivingRunners = append(receivingRunners, runner)
		eg.Go(func() error {
			return runner.Run(runCtx, "receiving-"+strconv.Itoa(i), io.Discard)
		})
	}

	// Start regular user runners who will maintain websocket connections
	regularRunners := make([]*notifications.Runner, 0, numRegularUsers)
	for i := range numRegularUsers {
		userClient, user := coderdtest.CreateAnotherUser(t, client, firstUser.OrganizationID)
		runnerCfg := notifications.Config{
			SessionToken:          userClient.SessionToken(),
			PreCreatedUser:        user,
			NotificationTimeout:   testutil.WaitLong,
			DialTimeout:           testutil.WaitLong,
			Metrics:               metrics,
			DialBarrier:           dialBarrier,
			ReceivingWatchBarrier: receivingWatchBarrier,
		}
		err := runnerCfg.Validate()
		require.NoError(t, err)

		runner := notifications.NewRunner(client, runnerCfg)
		regularRunners = append(regularRunners, runner)
		eg.Go(func() error {
			return runner.Run(runCtx, "regular-"+strconv.Itoa(i), io.Discard)
		})
	}

	// Deliver one deletion notification per template to each receiving user.
	eg.Go(func() error {
		// Wait for all runners to connect
		dialBarrier.Wait()

		for _, user := range receivingUsers {
			for _, name := range templateNames {
				if err := deliverTemplateDeleted(runCtx, db, inboxHandler, user, name); err != nil {
					return err
				}
			}
		}

		return nil
	})

	err := eg.Wait()
	require.NoError(t, err, "runner execution should complete successfully")

	cleanupEg, cleanupCtx := errgroup.WithContext(ctx)
	for i, runner := range receivingRunners {
		cleanupEg.Go(func() error {
			return runner.Cleanup(cleanupCtx, "receiving-"+strconv.Itoa(i), io.Discard)
		})
	}
	for i, runner := range regularRunners {
		cleanupEg.Go(func() error {
			return runner.Cleanup(cleanupCtx, "regular-"+strconv.Itoa(i), io.Discard)
		})
	}
	err = cleanupEg.Wait()
	require.NoError(t, err)

	// The runner reuses existing users and never deletes them, so every
	// pre-created user remains alongside the first user.
	users, err := client.Users(ctx, codersdk.UsersRequest{})
	require.NoError(t, err)
	require.Len(t, users.Users, 1+numReceivingUsers+numRegularUsers)

	for _, runner := range receivingRunners {
		metrics := runner.GetMetrics()
		websocketDeletionReceiptTimes := metrics[notifications.WebsocketNotificationReceiptTimeMetric].([]time.Time)

		require.Len(t, websocketDeletionReceiptTimes, len(templateNames))
	}
}

func TestRunWithSMTP(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	logger := testutil.Logger(t)
	db, ps := dbtestutil.NewDB(t)

	inboxHandler := dispatch.NewInboxHandler(logger.Named("inbox"), db, ps)

	client := coderdtest.New(t, &coderdtest.Options{
		Database: db,
		Pubsub:   ps,
	})
	firstUser := coderdtest.CreateFirstUser(t, client)

	templateNames := []string{"Scaletest notifications 0a1b2c3d 0", "Scaletest notifications 0a1b2c3d 1"}

	// Emails travel through the real SMTP dispatcher to the SMTP mock, so the
	// runner parses the subject the deployment actually sends. The mock filters
	// by recipient, so each runner sees only its own emails.
	smtpServer := new(smtpmock.Server)
	require.NoError(t, smtpServer.Start(ctx, smtpmock.Config{
		HostAddress: "127.0.0.1",
		Logger:      logger.Named("smtpmock"),
	}))
	defer smtpServer.Stop()
	smtpHandler := dispatch.NewSMTPHandler(codersdk.NotificationsEmailConfig{
		From:      "system@coder.com",
		Smarthost: serpent.String(smtpServer.SMTPAddress()),
		Hello:     "localhost",
	}, logger.Named("smtp"))

	const numReceivingUsers = 2
	const numRegularUsers = 2
	dialBarrier := new(sync.WaitGroup)
	receivingWatchBarrier := new(sync.WaitGroup)
	dialBarrier.Add(numReceivingUsers + numRegularUsers)
	receivingWatchBarrier.Add(numReceivingUsers)
	metrics := notifications.NewMetrics(prometheus.NewRegistry())

	eg, runCtx := errgroup.WithContext(ctx)

	mClock := quartz.NewMock(t)
	smtpTrap := mClock.Trap().TickerFunc("smtp")
	defer smtpTrap.Close()

	httpClient := &http.Client{}

	// Start receiving runners who will receive notifications
	receivingRunners := make([]*notifications.Runner, 0, numReceivingUsers)
	receivingUsers := make([]codersdk.User, 0, numReceivingUsers)
	for i := range numReceivingUsers {
		// The SMTP mock rejects recipients with underscores, which generated
		// test emails contain.
		userClient, user := coderdtest.CreateAnotherUserMutators(t, client, firstUser.OrganizationID, []rbac.RoleIdentifier{rbac.RoleOwner()}, func(r *codersdk.CreateUserRequestWithOrgs) {
			r.Email = "receiver-" + strconv.Itoa(i) + "@coder.com"
		})
		receivingUsers = append(receivingUsers, user)
		runnerCfg := notifications.Config{
			SessionToken:          userClient.SessionToken(),
			PreCreatedUser:        user,
			NotificationTimeout:   testutil.WaitLong,
			DialTimeout:           testutil.WaitLong,
			Metrics:               metrics,
			DialBarrier:           dialBarrier,
			ReceivingWatchBarrier: receivingWatchBarrier,
			IsTemplateAdmin:       true,
			ExpectedTemplateNames: templateNames,
			SMTPApiURL:            smtpServer.APIAddress(),
			SMTPRequestTimeout:    testutil.WaitLong,
			SMTPHttpClient:        httpClient,
		}
		err := runnerCfg.Validate()
		require.NoError(t, err)

		runner := notifications.NewRunner(client, runnerCfg).WithClock(mClock)
		receivingRunners = append(receivingRunners, runner)
		eg.Go(func() error {
			return runner.Run(runCtx, "receiving-"+strconv.Itoa(i), io.Discard)
		})
	}

	// Start regular user runners who will maintain websocket connections
	regularRunners := make([]*notifications.Runner, 0, numRegularUsers)
	for i := range numRegularUsers {
		userClient, user := coderdtest.CreateAnotherUser(t, client, firstUser.OrganizationID)
		runnerCfg := notifications.Config{
			SessionToken:          userClient.SessionToken(),
			PreCreatedUser:        user,
			NotificationTimeout:   testutil.WaitLong,
			DialTimeout:           testutil.WaitLong,
			Metrics:               metrics,
			DialBarrier:           dialBarrier,
			ReceivingWatchBarrier: receivingWatchBarrier,
		}
		err := runnerCfg.Validate()
		require.NoError(t, err)

		runner := notifications.NewRunner(client, runnerCfg)
		regularRunners = append(regularRunners, runner)
		eg.Go(func() error {
			return runner.Run(runCtx, "regular-"+strconv.Itoa(i), io.Discard)
		})
	}

	// Deliver one deletion notification per template to each receiving user,
	// through both the inbox and SMTP.
	eg.Go(func() error {
		// Wait for all runners to connect
		dialBarrier.Wait()

		for i := 0; i < numReceivingUsers; i++ {
			smtpTrap.MustWait(runCtx).MustRelease(runCtx)
		}

		for _, user := range receivingUsers {
			for _, name := range templateNames {
				if err := deliverTemplateDeleted(runCtx, db, inboxHandler, user, name); err != nil {
					return err
				}
				if err := deliverTemplateDeleted(runCtx, db, smtpHandler, user, name); err != nil {
					return err
				}
			}
		}

		// Poll only once every email is indexed so a single tick completes the
		// SMTP watchers.
		wantEmails := numReceivingUsers * len(templateNames)
		if !testutil.Eventually(runCtx, t, func(context.Context) bool {
			return smtpServer.MessageCount() == wantEmails
		}, testutil.IntervalFast) {
			return xerrors.Errorf("SMTP mock received %d emails, want %d", smtpServer.MessageCount(), wantEmails)
		}

		_, w := mClock.AdvanceNext()
		w.MustWait(runCtx)

		return nil
	})

	err := eg.Wait()
	require.NoError(t, err, "runner execution with SMTP should complete successfully")

	cleanupEg, cleanupCtx := errgroup.WithContext(ctx)
	for i, runner := range receivingRunners {
		cleanupEg.Go(func() error {
			return runner.Cleanup(cleanupCtx, "receiving-"+strconv.Itoa(i), io.Discard)
		})
	}
	for i, runner := range regularRunners {
		cleanupEg.Go(func() error {
			return runner.Cleanup(cleanupCtx, "regular-"+strconv.Itoa(i), io.Discard)
		})
	}
	err = cleanupEg.Wait()
	require.NoError(t, err)

	// The runner reuses existing users and never deletes them, so every
	// pre-created user remains alongside the first user.
	users, err := client.Users(ctx, codersdk.UsersRequest{})
	require.NoError(t, err)
	require.Len(t, users.Users, 1+numReceivingUsers+numRegularUsers)

	// Verify that notifications were received via both websocket and SMTP
	for _, runner := range receivingRunners {
		metrics := runner.GetMetrics()
		websocketDeletionReceiptTimes := metrics[notifications.WebsocketNotificationReceiptTimeMetric].([]time.Time)
		smtpReceiptTimes := metrics[notifications.SMTPNotificationReceiptTimeMetric].([]time.Time)

		require.Len(t, websocketDeletionReceiptTimes, len(templateNames))
		require.Len(t, smtpReceiptTimes, len(templateNames))
	}
}

// deliverTemplateDeleted renders the stored TemplateTemplateDeleted title and
// body for templateName the way the notifier does, then delivers the message to
// user through handler. This keeps the runner's matching tied to the payloads
// the deployment sends.
func deliverTemplateDeleted(ctx context.Context, db database.Store, handler notificationsLib.Handler, user codersdk.User, templateName string) error {
	tmpl, err := db.GetNotificationTemplateByID(ctx, notificationsLib.TemplateTemplateDeleted)
	if err != nil {
		return xerrors.Errorf("get notification template: %w", err)
	}

	helpers := template.FuncMap{
		"base_url":     func() string { return "http://test.com" },
		"current_year": func() string { return "2024" },
		"logo_url":     func() string { return "https://coder.com/coder-logo-horizontal.png" },
		"app_name":     func() string { return "Coder" },
	}
	payload := types.MessagePayload{
		NotificationName:       tmpl.Name,
		NotificationTemplateID: tmpl.ID.String(),
		UserID:                 user.ID.String(),
		UserEmail:              user.Email,
		UserName:               user.Name,
		UserUsername:           user.Username,
		Labels: map[string]string{
			"name":      templateName,
			"initiator": "admin",
		},
	}
	escaped := payload.EscapedForMarkdown()
	title, err := render.GoTemplate(tmpl.TitleTemplate, escaped, helpers)
	if err != nil {
		return xerrors.Errorf("render title: %w", err)
	}
	body, err := render.GoTemplate(tmpl.BodyTemplate, escaped, helpers)
	if err != nil {
		return xerrors.Errorf("render body: %w", err)
	}

	deliver, err := handler.Dispatcher(payload, title, body, helpers)
	if err != nil {
		return xerrors.Errorf("create dispatcher: %w", err)
	}
	if _, err := deliver(ctx, uuid.New()); err != nil {
		return xerrors.Errorf("deliver notification: %w", err)
	}
	return nil
}
