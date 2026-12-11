//go:build !windows

package terraform

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/testutil"
)

// The wait of a kill for the state file ends when the file is whole, at the
// timeout with the group stopped, and when the group is gone.
func TestStateFileKill_stop(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		// state is the content of the state file.
		state string
		// timeout is the bound of the wait. Only the case that waits it
		// out has a short one, so no case rests on the time a look takes.
		timeout time.Duration
		// fails is the signal that cannot be sent: the group is gone.
		fails syscall.Signal
		// wantSignals are the first signals sent, and wantLast the last.
		wantSignals []syscall.Signal
		wantLast    syscall.Signal
		// atTimeout is set when the wait ends at the timeout.
		atTimeout bool
	}{
		{
			name:        "Whole",
			state:       `{"version": 4, "serial": 1}`,
			timeout:     testutil.WaitLong,
			wantSignals: []syscall.Signal{syscall.SIGSTOP},
			wantLast:    syscall.SIGSTOP,
		},
		{
			name:        "Timeout",
			timeout:     30 * time.Millisecond,
			wantSignals: []syscall.Signal{syscall.SIGSTOP},
			wantLast:    syscall.SIGSTOP,
			atTimeout:   true,
		},
		{
			name:        "StopFails",
			timeout:     testutil.WaitLong,
			fails:       syscall.SIGSTOP,
			wantSignals: []syscall.Signal{syscall.SIGSTOP},
			wantLast:    syscall.SIGSTOP,
		},
		{
			name:        "ContinueFails",
			timeout:     testutil.WaitLong,
			fails:       syscall.SIGCONT,
			wantSignals: []syscall.Signal{syscall.SIGSTOP, syscall.SIGCONT},
			wantLast:    syscall.SIGCONT,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "terraform.tfstate")
			require.NoError(t, os.WriteFile(path, []byte(tc.state), 0o600))
			kill := &stateFileKill{path: path, limit: 1 << 20, timeout: tc.timeout}

			var signals []syscall.Signal
			start := time.Now()
			kill.stop(func(sig syscall.Signal) error {
				signals = append(signals, sig)
				if sig == tc.fails {
					return syscall.ESRCH
				}
				return nil
			})

			waited := time.Since(start)

			require.True(t, kill.entered.Load())
			require.GreaterOrEqual(t, len(signals), len(tc.wantSignals))
			require.Equal(t, tc.wantSignals, signals[:len(tc.wantSignals)])
			require.Equal(t, tc.wantLast, signals[len(signals)-1])
			if tc.atTimeout {
				require.GreaterOrEqual(t, waited, tc.timeout)
			} else {
				require.Len(t, signals, len(tc.wantSignals))
			}
		})
	}
}
