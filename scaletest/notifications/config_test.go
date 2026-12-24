package notifications_test

import (
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/notifications"
)

// TestConfigValidate covers Config.Validate, focusing on the template-admin
// expected names: a template admin with no names would treat itself as already
// satisfied, and duplicate names would let fewer deletions satisfy it, so both
// must be rejected. A regular user ignores the names.
func TestConfigValidate(t *testing.T) {
	t.Parallel()

	baseConfig := func() notifications.Config {
		return notifications.Config{
			SessionToken: "session-token",
			PreCreatedUser: codersdk.User{
				ReducedUser: codersdk.ReducedUser{
					MinimalUser: codersdk.MinimalUser{ID: uuid.New()},
				},
			},
			NotificationTimeout:   time.Minute,
			DialTimeout:           time.Minute,
			DialBarrier:           new(sync.WaitGroup),
			ReceivingWatchBarrier: new(sync.WaitGroup),
			Metrics:               notifications.NewMetrics(prometheus.NewRegistry()),
		}
	}

	t.Run("ValidTemplateAdmin", func(t *testing.T) {
		t.Parallel()

		cfg := baseConfig()
		cfg.IsTemplateAdmin = true
		cfg.ExpectedTemplateNames = []string{"a", "b"}
		require.NoError(t, cfg.Validate())
	})

	t.Run("TemplateAdminNoNames", func(t *testing.T) {
		t.Parallel()

		cfg := baseConfig()
		cfg.IsTemplateAdmin = true

		err := cfg.Validate()
		require.ErrorContains(t, err, "expected_template_names must not be empty")
	})

	t.Run("TemplateAdminDuplicateNames", func(t *testing.T) {
		t.Parallel()

		cfg := baseConfig()
		cfg.IsTemplateAdmin = true
		cfg.ExpectedTemplateNames = []string{"a", "a"}

		err := cfg.Validate()
		require.ErrorContains(t, err, "duplicate name")
	})

	t.Run("ValidRegularUser", func(t *testing.T) {
		t.Parallel()

		cfg := baseConfig()
		cfg.IsTemplateAdmin = false
		require.NoError(t, cfg.Validate())
	})
}
