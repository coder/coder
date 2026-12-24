package notifications

import (
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
)

type Config struct {
	// SessionToken authenticates the runner as PreCreatedUser.
	SessionToken string `json:"-"`

	// PreCreatedUser is the existing user to run as. It must already hold any
	// role needed to receive the notifications under test. Only ID, Username and
	// Email are used.
	PreCreatedUser codersdk.User `json:"-"`

	// NotificationTimeout is how long to wait for notifications after triggering.
	NotificationTimeout time.Duration `json:"notification_timeout"`

	// DialTimeout is how long to wait for websocket connection.
	DialTimeout time.Duration `json:"dial_timeout"`

	// IsTemplateAdmin marks a runner that watches for and counts notifications.
	// Regular users leave it false and only hold a websocket connection open.
	IsTemplateAdmin bool `json:"-"`

	// ExpectedTemplateNames are the display names of the templates this run
	// deletes. A template admin waits for one TemplateTemplateDeleted
	// notification per name on each watched channel and ignores deletions of any
	// other template. It is ignored unless IsTemplateAdmin is set, in which case
	// it must hold at least one name and no duplicates.
	ExpectedTemplateNames []string `json:"-"`

	Metrics *Metrics `json:"-"`

	// DialBarrier ensures all runners are connected before notifications are triggered.
	DialBarrier *sync.WaitGroup `json:"-"`

	// ReceivingWatchBarrier is the barrier for receiving users. Regular users wait on this to disconnect after receiving users complete.
	ReceivingWatchBarrier *sync.WaitGroup `json:"-"`

	// SMTPApiUrl is the URL of the SMTP mock HTTP API
	SMTPApiURL string `json:"smtp_api_url"`

	// SMTPRequestTimeout is the timeout for SMTP requests.
	SMTPRequestTimeout time.Duration `json:"smtp_request_timeout"`

	// SMTPHttpClient is the HTTP client for SMTP requests.
	SMTPHttpClient *http.Client `json:"-"`
}

func (c Config) Validate() error {
	// The runner always reuses an existing user; it never creates one.
	if c.SessionToken == "" {
		return xerrors.New("session_token must be set")
	}
	if c.PreCreatedUser.ID == uuid.Nil {
		return xerrors.New("pre_created_user must be set")
	}

	if c.DialBarrier == nil {
		return xerrors.New("dial barrier must be set")
	}

	if c.ReceivingWatchBarrier == nil {
		return xerrors.New("receiving_watch_barrier must be set")
	}

	if c.NotificationTimeout <= 0 {
		return xerrors.New("notification_timeout must be greater than 0")
	}

	if c.IsTemplateAdmin {
		if len(c.ExpectedTemplateNames) == 0 {
			return xerrors.New("expected_template_names must not be empty for a template admin")
		}
		seen := make(map[string]struct{}, len(c.ExpectedTemplateNames))
		for _, name := range c.ExpectedTemplateNames {
			if name == "" {
				return xerrors.New("expected_template_names must not contain an empty name")
			}
			if _, ok := seen[name]; ok {
				return xerrors.Errorf("expected_template_names contains duplicate name %q", name)
			}
			seen[name] = struct{}{}
		}
	}

	if c.SMTPApiURL != "" && c.SMTPRequestTimeout <= 0 {
		return xerrors.New("smtp_request_timeout must be set if smtp_api_url is set")
	}

	if c.SMTPApiURL != "" && c.SMTPHttpClient == nil {
		return xerrors.New("smtp_http_client must be set if smtp_api_url is set")
	}

	if c.DialTimeout <= 0 {
		return xerrors.New("dial_timeout must be greater than 0")
	}

	if c.Metrics == nil {
		return xerrors.New("metrics must be set")
	}

	return nil
}
