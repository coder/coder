package smtpmock

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/quotedprintable"
	"net"
	"net/http"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	smtpmocklib "github.com/mocktools/go-smtp-mock/v2"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
)

// Server wraps the SMTP mock server and provides an HTTP API to retrieve emails.
type Server struct {
	smtpServer   *smtpmocklib.Server
	httpServer   *http.Server
	httpListener net.Listener
	logger       slog.Logger

	hostAddress string
	smtpPort    int
	apiPort     int

	// Serialize draining the SMTP inbox with lookups and explicit purges.
	indexMu sync.Mutex
	// Count accepted deliveries even if their summaries cannot be parsed.
	deliveries int
	// allSummaries holds every parsed message in arrival order.
	allSummaries []EmailSummary
	// summariesByRecipient holds parsed messages keyed by lowercased RCPT TO
	// address, in arrival order.
	summariesByRecipient map[string][]EmailSummary
}

type Config struct {
	HostAddress string
	SMTPPort    int
	APIPort     int
	Logger      slog.Logger
}

type EmailSummary struct {
	Subject                string    `json:"subject"`
	Date                   time.Time `json:"date"`
	MessageID              string    `json:"message_id,omitempty"`
	NotificationTemplateID uuid.UUID `json:"notification_template_id,omitempty"`
}

var notificationTemplateIDRegex = regexp.MustCompile(`notifications\?disabled=([a-f0-9-]+)`)

func (s *Server) Start(ctx context.Context, cfg Config) error {
	s.hostAddress = cfg.HostAddress
	s.smtpPort = cfg.SMTPPort
	s.apiPort = cfg.APIPort
	s.logger = cfg.Logger

	s.indexMu.Lock()
	s.resetIndexLocked()
	s.indexMu.Unlock()
	s.smtpServer = smtpmocklib.New(smtpmocklib.ConfigurationAttr{
		LogToStdout:       false,
		LogServerActivity: true,
		HostAddress:       s.hostAddress,
		PortNumber:        s.smtpPort,
	})
	if err := s.smtpServer.Start(); err != nil {
		return xerrors.Errorf("start SMTP server: %w", err)
	}
	s.smtpPort = s.smtpServer.PortNumber()

	if err := s.startAPIServer(ctx); err != nil {
		_ = s.smtpServer.Stop()
		return xerrors.Errorf("start API server: %w", err)
	}

	return nil
}

func (s *Server) Stop() error {
	var httpErr, smtpErr error

	if s.httpServer != nil {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.httpServer.Shutdown(shutdownCtx); err != nil {
			httpErr = xerrors.Errorf("shutdown HTTP server: %w", err)
		}
	}

	if s.smtpServer != nil {
		if err := s.smtpServer.Stop(); err != nil {
			smtpErr = xerrors.Errorf("stop SMTP server: %w", err)
		}
	}

	return errors.Join(httpErr, smtpErr)
}

func (s *Server) SMTPAddress() string {
	return fmt.Sprintf("%s:%d", s.hostAddress, s.smtpPort)
}

func (s *Server) APIAddress() string {
	return fmt.Sprintf("http://%s:%d", s.hostAddress, s.apiPort)
}

// MessageCount returns the number of accepted deliveries since the last purge.
func (s *Server) MessageCount() int {
	if s.smtpServer == nil {
		return 0
	}
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	s.drainLocked(context.Background())
	return s.deliveries
}

// Purge removes all stored messages. The index is reset under the same lock so
// no refresh can index messages that are about to be removed.
func (s *Server) Purge() {
	if s.smtpServer == nil {
		return
	}
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	s.smtpServer.MessagesAndPurge()
	s.resetIndexLocked()
}

func (s *Server) resetIndexLocked() {
	s.deliveries = 0
	s.allSummaries = nil
	s.summariesByRecipient = nil
}

func (s *Server) startAPIServer(ctx context.Context) error {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /purge", s.handlePurge)
	mux.HandleFunc("GET /messages", s.handleMessages)

	s.httpServer = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	listener, err := net.Listen("tcp", fmt.Sprintf("%s:%d", s.hostAddress, s.apiPort))
	if err != nil {
		return xerrors.Errorf("listen on %s:%d: %w", s.hostAddress, s.apiPort, err)
	}
	s.httpListener = listener

	tcpAddr, valid := listener.Addr().(*net.TCPAddr)
	if !valid {
		err := listener.Close()
		if err != nil {
			s.logger.Error(ctx, "failed to close listener", slog.Error(err))
		}
		return xerrors.Errorf("listener returned invalid address: %T", listener.Addr())
	}
	s.apiPort = tcpAddr.Port

	go func() {
		if err := s.httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.logger.Error(ctx, "http API server error", slog.Error(err))
		}
	}()

	return nil
}

func (s *Server) handlePurge(w http.ResponseWriter, _ *http.Request) {
	s.Purge()
	w.WriteHeader(http.StatusOK)
}

func (s *Server) handleMessages(w http.ResponseWriter, r *http.Request) {
	email := r.URL.Query().Get("email")
	summaries := s.summaries(r.Context(), email)

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(summaries); err != nil {
		s.logger.Warn(r.Context(), "failed to encode JSON response", slog.Error(err))
	}
}

// summaries returns a snapshot that can be encoded after releasing the lock.
func (s *Server) summaries(ctx context.Context, email string) []EmailSummary {
	s.indexMu.Lock()
	defer s.indexMu.Unlock()
	s.drainLocked(ctx)

	if email == "" {
		return slices.Clone(s.allSummaries)
	}
	return slices.Clone(s.summariesByRecipient[strings.ToLower(email)])
}

// drainLocked takes only new records. The library atomically copies and
// clears its inbox, so a concurrent arrival belongs to this drain or the
// next. HTTP reads keep seeing the summaries until an explicit purge.
func (s *Server) drainLocked(ctx context.Context) {
	for _, msg := range s.smtpServer.MessagesAndPurge() {
		// The mock records sessions that ended before DATA was accepted too.
		if !msg.IsConsistent() {
			continue
		}
		s.deliveries++
		recipients := recipientAddresses(msg.RcpttoRequestResponse())
		summary, err := parseEmailSummary(msg.MsgRequest())
		if err != nil {
			s.logger.Warn(ctx, "failed to parse email summary", slog.Error(err))
			continue
		}

		s.allSummaries = append(s.allSummaries, summary)
		if len(recipients) > 0 && s.summariesByRecipient == nil {
			s.summariesByRecipient = make(map[string][]EmailSummary)
		}
		for _, addr := range recipients {
			s.summariesByRecipient[addr] = append(s.summariesByRecipient[addr], summary)
		}
	}
}

// recipientAddresses returns the distinct lowercased RCPT TO addresses of a
// message, skipping entries that do not parse.
func recipientAddresses(recipients [][]string) []string {
	var addrs []string
	for _, rcptPair := range recipients {
		if len(rcptPair) == 0 {
			continue
		}

		addrPart, ok := strings.CutPrefix(rcptPair[0], "RCPT TO:")
		if !ok {
			continue
		}

		addr, err := mail.ParseAddress(addrPart)
		if err != nil {
			continue
		}

		key := strings.ToLower(addr.Address)
		if !slices.Contains(addrs, key) {
			addrs = append(addrs, key)
		}
	}
	return addrs
}

func parseEmailSummary(message string) (EmailSummary, error) {
	var summary EmailSummary

	// Decode quoted-printable message
	reader := quotedprintable.NewReader(strings.NewReader(message))
	content, err := io.ReadAll(reader)
	if err != nil {
		return summary, xerrors.Errorf("decode email content: %w", err)
	}

	contentStr := string(content)
	scanner := bufio.NewScanner(strings.NewReader(contentStr))

	// Extract Subject, Message-Id, and Date from headers. Date is used to measure
	// latency and Message-Id uniquely identifies an email for deduplication.
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			break
		}
		if prefix, found := strings.CutPrefix(line, "Subject: "); found {
			summary.Subject = prefix
		} else if prefix, found := strings.CutPrefix(line, "Message-Id: "); found {
			summary.MessageID = prefix
		} else if prefix, found := strings.CutPrefix(line, "Date: "); found {
			if parsedDate, err := time.Parse(time.RFC1123Z, prefix); err == nil {
				summary.Date = parsedDate
			}
		}
	}

	// Extract notification ID from decoded email content
	// Notification ID is present in the email footer like this
	// <p><a href="http://127.0.0.1:3000/settings/notifications?disabled=4e19c0ac-94e1-4532-9515-d1801aa283b2" style="color: #2563eb; text-decoration: none;">Stop receiving emails like this</a></p>
	if matches := notificationTemplateIDRegex.FindStringSubmatch(contentStr); len(matches) > 1 {
		summary.NotificationTemplateID, err = uuid.Parse(matches[1])
		if err != nil {
			return summary, xerrors.Errorf("parse notification ID: %w", err)
		}
	}

	return summary, nil
}
