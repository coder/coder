package runner

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/provisionerd/proto"
)

func TestFailedWorkspaceBuildfDoesNotInferQuotaErrorCode(t *testing.T) {
	t.Parallel()

	r := &Runner{job: &proto.AcquiredJob{JobId: "job"}}
	failed := r.failedWorkspaceBuildf(
		"provider failed: insufficient quota in us-east1",
	)

	require.Empty(t, failed.ErrorCode)
}

func Test_resultResend_failed(t *testing.T) {
	t.Parallel()

	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var resend resultResend
	for _, try := range []struct {
		after time.Duration
		warn  bool
	}{
		{after: 0, warn: true},
		{after: time.Second, warn: false},
		{after: 59 * time.Second, warn: false},
		{after: time.Minute, warn: true},
		{after: time.Minute + 59*time.Second, warn: false},
		{after: 2 * time.Minute, warn: true},
		{after: 10 * time.Minute, warn: true},
	} {
		require.Equal(t, try.warn, resend.failed(start.Add(try.after)), "after %s", try.after)
	}
	require.Equal(t, 7, resend.tries)
}
