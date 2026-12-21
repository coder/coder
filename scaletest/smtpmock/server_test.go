package smtpmock_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/smtp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/scaletest/smtpmock"
	"github.com/coder/coder/v2/testutil"
)

func TestServer_StartStop(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	srv := new(smtpmock.Server)
	err := srv.Start(ctx, smtpmock.Config{
		HostAddress: "127.0.0.1",
		SMTPPort:    0,
		APIPort:     0,
		Logger:      slogtest.Make(t, nil),
	})
	require.NoError(t, err)
	require.NotEmpty(t, srv.SMTPAddress())
	require.NotEmpty(t, srv.APIAddress())

	const recipient = "test@example.com"
	require.NoError(t, sendTestEmail(srv.SMTPAddress(), recipient, "Before restart", "Body"))
	require.Eventually(t, func() bool { return srv.MessageCount() == 1 }, testutil.WaitShort, testutil.IntervalMedium)
	require.Len(t, getMessages(ctx, t, srv, recipient), 1)
	require.NoError(t, srv.Stop())

	// The new inbox reaches the same length before the first read.
	require.NoError(t, srv.Start(ctx, smtpmock.Config{HostAddress: "127.0.0.1", Logger: slogtest.Make(t, nil)}))
	defer srv.Stop()
	require.NoError(t, sendTestEmail(srv.SMTPAddress(), recipient, "After restart", "Body"))
	require.Eventually(t, func() bool { return srv.MessageCount() == 1 }, testutil.WaitShort, testutil.IntervalMedium)
	got := getMessages(ctx, t, srv, recipient)
	require.Len(t, got, 1)
	require.Equal(t, "After restart", got[0].Subject)
}

func TestServer_SendAndReceiveEmail(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	srv := new(smtpmock.Server)
	err := srv.Start(ctx, smtpmock.Config{
		HostAddress: "127.0.0.1",
		SMTPPort:    0,
		APIPort:     0,
		Logger:      slogtest.Make(t, nil),
	})
	require.NoError(t, err)
	defer srv.Stop()

	client, err := smtp.Dial(srv.SMTPAddress())
	require.NoError(t, err)
	defer client.Close()
	require.NoError(t, client.Mail("from@example.com"))
	require.NoError(t, client.Rcpt("test@example.com"))
	data, err := client.Data()
	require.NoError(t, err)
	_, err = fmt.Fprint(data, "Subject: Test Subject\r\n\r\nTest Body")
	require.NoError(t, err)
	// Poll while DATA is open, then finish the very same transaction.
	require.Empty(t, getMessages(ctx, t, srv, "test@example.com"))
	require.NoError(t, data.Close())
	require.NoError(t, client.Quit())

	require.Eventually(t, func() bool {
		return srv.MessageCount() == 1
	}, testutil.WaitShort, testutil.IntervalMedium)

	url := fmt.Sprintf("%s/messages", srv.APIAddress())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	require.Equal(t, http.StatusOK, resp.StatusCode)

	var summaries []smtpmock.EmailSummary
	err = json.NewDecoder(resp.Body).Decode(&summaries)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.Equal(t, "Test Subject", summaries[0].Subject)
}

func TestServer_AbortedDelivery(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	srv := new(smtpmock.Server)
	require.NoError(t, srv.Start(ctx, smtpmock.Config{HostAddress: "127.0.0.1", Logger: slogtest.Make(t, nil)}))
	client, err := smtp.Dial(srv.SMTPAddress())
	require.NoError(t, err)
	require.NoError(t, client.Mail("from@example.com"))
	require.NoError(t, client.Rcpt("test@example.com"))
	require.NoError(t, client.Quit())
	// Stop waits for the session handler to publish its final record.
	require.NoError(t, srv.Stop())
	require.Zero(t, srv.MessageCount(), "a recipient without DATA is not a delivery")
}

func TestServer_FilterByEmail(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	srv := new(smtpmock.Server)
	err := srv.Start(ctx, smtpmock.Config{
		HostAddress: "127.0.0.1",
		SMTPPort:    0,
		APIPort:     0,
		Logger:      slogtest.Make(t, nil),
	})
	require.NoError(t, err)
	defer srv.Stop()

	err = sendTestEmail(srv.SMTPAddress(), "admin@coder.com", "Email for admin", "Body 1")
	require.NoError(t, err)

	err = sendTestEmail(srv.SMTPAddress(), "test-user@coder.com", "Email for test-user", "Body 2")
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return srv.MessageCount() == 2
	}, testutil.WaitShort, testutil.IntervalMedium)

	url := fmt.Sprintf("%s/messages?email=admin@coder.com", srv.APIAddress())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	var summaries []smtpmock.EmailSummary
	err = json.NewDecoder(resp.Body).Decode(&summaries)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.Equal(t, "Email for admin", summaries[0].Subject)

	// Mail arriving after a lookup is returned by the next lookup, and the
	// recipient match ignores case.
	err = sendTestEmail(srv.SMTPAddress(), "admin@coder.com", "Second email for admin", "Body 3")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return srv.MessageCount() == 3
	}, testutil.WaitShort, testutil.IntervalMedium)

	summaries = getMessages(ctx, t, srv, "ADMIN@coder.com")
	require.Len(t, summaries, 2)
	require.Equal(t, "Email for admin", summaries[0].Subject)
	require.Equal(t, "Second email for admin", summaries[1].Subject)
}

func TestServer_NotificationTemplateID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	srv := new(smtpmock.Server)
	err := srv.Start(ctx, smtpmock.Config{
		HostAddress: "127.0.0.1",
		SMTPPort:    0,
		APIPort:     0,
		Logger:      slogtest.Make(t, nil),
	})
	require.NoError(t, err)
	defer srv.Stop()

	notificationID := uuid.New()
	body := fmt.Sprintf(`<p><a href=3D"http://127.0.0.1:3000/settings/notifications?disabled=3D%s">Unsubscribe</a></p>`, notificationID.String())

	err = sendTestEmail(srv.SMTPAddress(), "test-user@coder.com", "Notification", body)
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return srv.MessageCount() == 1
	}, testutil.WaitShort, testutil.IntervalMedium)

	url := fmt.Sprintf("%s/messages", srv.APIAddress())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	var summaries []smtpmock.EmailSummary
	err = json.NewDecoder(resp.Body).Decode(&summaries)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.Equal(t, notificationID, summaries[0].NotificationTemplateID)
}

func TestServer_MessageID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	srv := new(smtpmock.Server)
	err := srv.Start(ctx, smtpmock.Config{
		HostAddress: "127.0.0.1",
		SMTPPort:    0,
		APIPort:     0,
		Logger:      slogtest.Make(t, nil),
	})
	require.NoError(t, err)
	defer srv.Stop()

	messageID := "abc123@coder.com"
	err = sendTestEmailWithMessageID(srv.SMTPAddress(), "test-user@coder.com", "Notification", messageID, "Body")
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return srv.MessageCount() == 1
	}, testutil.WaitShort, testutil.IntervalMedium)

	url := fmt.Sprintf("%s/messages", srv.APIAddress())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	var summaries []smtpmock.EmailSummary
	err = json.NewDecoder(resp.Body).Decode(&summaries)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.Equal(t, messageID, summaries[0].MessageID)
}

func TestServer_Purge(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	srv := new(smtpmock.Server)
	err := srv.Start(ctx, smtpmock.Config{
		HostAddress: "127.0.0.1",
		SMTPPort:    0,
		APIPort:     0,
		Logger:      slogtest.Make(t, nil),
	})
	require.NoError(t, err)
	defer srv.Stop()

	err = sendTestEmail(srv.SMTPAddress(), "test-user@coder.com", "Test", "Body")
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		return srv.MessageCount() == 1
	}, testutil.WaitShort, testutil.IntervalMedium)
	require.Len(t, getMessages(ctx, t, srv, "test-user@coder.com"), 1)

	url := fmt.Sprintf("%s/purge", srv.APIAddress())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Equal(t, 0, srv.MessageCount())

	// Mail received after a purge is returned without the purged mail, even
	// when no lookup happened in between.
	err = sendTestEmail(srv.SMTPAddress(), "test-user@coder.com", "After purge", "Body")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return srv.MessageCount() == 1
	}, testutil.WaitShort, testutil.IntervalMedium)

	summaries := getMessages(ctx, t, srv, "test-user@coder.com")
	require.Len(t, summaries, 1)
	require.Equal(t, "After purge", summaries[0].Subject)
}

func getMessages(ctx context.Context, t *testing.T, srv *smtpmock.Server, email string) []smtpmock.EmailSummary {
	t.Helper()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.APIAddress()+"/messages?email="+email, nil)
	require.NoError(t, err)

	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var summaries []smtpmock.EmailSummary
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&summaries))
	return summaries
}

func sendTestEmail(smtpAddr, to, subject, body string) error {
	from := "noreply@coder.com"
	now := time.Now().Format(time.RFC1123Z)

	msg := strings.Builder{}
	_, _ = msg.WriteString(fmt.Sprintf("From: %s\r\n", from))
	_, _ = msg.WriteString(fmt.Sprintf("To: %s\r\n", to))
	_, _ = msg.WriteString(fmt.Sprintf("Subject: %s\r\n", subject))
	_, _ = msg.WriteString(fmt.Sprintf("Date: %s\r\n", now))
	_, _ = msg.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	_, _ = msg.WriteString("\r\n")
	_, _ = msg.WriteString(body)

	return smtp.SendMail(smtpAddr, nil, from, []string{to}, []byte(msg.String()))
}

func sendTestEmailWithMessageID(smtpAddr, to, subject, messageID, body string) error {
	from := "noreply@coder.com"
	now := time.Now().Format(time.RFC1123Z)

	msg := strings.Builder{}
	_, _ = msg.WriteString(fmt.Sprintf("From: %s\r\n", from))
	_, _ = msg.WriteString(fmt.Sprintf("To: %s\r\n", to))
	_, _ = msg.WriteString(fmt.Sprintf("Subject: %s\r\n", subject))
	_, _ = msg.WriteString(fmt.Sprintf("Message-Id: %s\r\n", messageID))
	_, _ = msg.WriteString(fmt.Sprintf("Date: %s\r\n", now))
	_, _ = msg.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	_, _ = msg.WriteString("\r\n")
	_, _ = msg.WriteString(body)

	return smtp.SendMail(smtpAddr, nil, from, []string{to}, []byte(msg.String()))
}
