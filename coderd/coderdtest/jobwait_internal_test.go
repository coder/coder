package coderdtest

import (
	"context"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// Use virtual time at the wait loop boundary so a slow CI host cannot
// turn a notification into a passing poll or vice versa.
func TestAwaitJobCompleted(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		closeAt time.Duration
	}{
		{"NotificationBeforeFirstPoll", time.Millisecond},
		{"PrematureClose", 0},
		{"MissedNotification", -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), testutil.WaitShort)
				defer cancel()
				start := time.Now()
				var confirmed bool
				awaitJobCompleted(ctx, t, uuid.New(), func(context.Context, uuid.UUID, int64) (<-chan codersdk.ProvisionerJobLog, io.Closer, error) {
					logs := make(chan codersdk.ProvisionerJobLog)
					if tc.closeAt >= 0 {
						time.AfterFunc(tc.closeAt, func() { close(logs) })
					}
					return logs, io.NopCloser(strings.NewReader("")), nil
				}, func(context.Context) bool {
					confirmed = time.Since(start) >= time.Millisecond
					return confirmed
				})
				require.True(t, confirmed, "stream closure alone does not prove completion")
				if tc.closeAt > 0 {
					require.Less(t, time.Since(start), testutil.IntervalFast)
				}
			})
		})
	}
}
