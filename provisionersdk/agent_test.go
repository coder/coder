//go:build !windows
// +build !windows

// There isn't a portable Windows binary equivalent to "echo".
// This can be tested, but it's a bit harder.

package provisionersdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/agentsdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

// controlledSleep intercepts shell sleep calls so tests never wait on real
// wall-clock timers or leave orphaned sleep processes behind. Short retry
// backoff sleeps return immediately, while long retry or exit-trap sleeps
// report the requested duration and block until released via stdin.
const controlledSleep = `sleep() {
	printf "sleep requested: %s seconds\n" "$*"
	case "$1" in
	1 | 2 | 5) return 0 ;;
	esac
	read -r release || exit 0
}
`

// mimicking the --version output which we use to test the binary (see provisionersdk/scripts/bootstrap_*).
const versionOutput = `Coder v2.11.0+8979bfe Tue May  7 17:30:19 UTC 2024`

// bashEcho is a script that calls the local `echo` with the arguments.  This is preferable to
// sending the real `echo` binary since macOS 14.4+ immediately sigkills `echo` if it is copied to
// another directory and run locally.
const bashEcho = `#!/usr/bin/env bash
echo "` + versionOutput + `"`

const unexpectedEcho = `#!/usr/bin/env bash
echo "this is not the agent you are looking for"`

func TestAgentScript(t *testing.T) {
	t.Parallel()

	t.Run("Valid", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		script := serveScript(t, bashEcho)

		output := testutil.NewWaitBuffer()
		// This is intentionally ran in single quotes to mimic how a customer may
		// embed our script. Our scripts should not include any single quotes.
		// nolint:gosec
		cmd := exec.CommandContext(ctx, "sh", "-c", "sh -c '"+script+"'")
		cmd.Env = append(os.Environ(), "BINARY_DIR=", "TMPDIR="+t.TempDir())
		cmd.Stdout = output
		cmd.Stderr = output
		require.NoError(t, cmd.Start())

		err := cmd.Wait()
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				require.Equal(t, 0, exitErr.ExitCode())
			} else {
				t.Fatalf("unexpected err: %s", err)
			}
		}

		t.Log(output.String())
		require.NoError(t, err)
		// Ignore debug output from `set -x`, we're only interested in the last line.
		lines := strings.Split(strings.TrimSpace(output.String()), "\n")
		lastLine := lines[len(lines)-1]
		// When we use the "bashEcho" binary, we should expect the arguments provided
		// as the response to executing our script.
		require.Equal(t, versionOutput, lastLine)
	})

	t.Run("Invalid", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		script := serveScript(t, unexpectedEcho)

		cmd, output, stdin := startControlledScript(ctx, t, script)

		waitErr := output.WaitFor(ctx, "sleep requested: 86400 seconds")
		_, releaseErr := fmt.Fprintln(stdin, "release")
		err := cmd.Wait()
		t.Log(output.String())
		require.NoError(t, waitErr)
		require.NoError(t, releaseErr)
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.Equal(t, 2, exitErr.ExitCode())
		require.Contains(t, output.String(), "ERROR: Downloaded agent binary returned unexpected version output")
	})

	for _, targetOS := range []string{"linux", "darwin"} {
		t.Run("ReportsBootstrapErrorsAfterUnauthorizedRetry/"+targetOS, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
			expectedToken := uuid.NewString()

			// Choose a configured architecture that mismatches the current host so
			// the failing binary exercises the OS/architecture mismatch diagnostic.
			mismatchedArch := "arm64"
			if runtime.GOARCH == "arm64" {
				mismatchedArch = "amd64"
			}

			script, uploadedCh, logAttempts := serveBootstrapLogTest(
				t, targetOS, mismatchedArch, expectedToken, 1,
				func(rw http.ResponseWriter, _ *http.Request) {
					rw.WriteHeader(http.StatusOK)
					_, _ = rw.Write([]byte("#!/usr/bin/env sh\necho \"cannot execute binary file: Exec format error\" >&2\nexit 126\n"))
				},
			)

			cmd, output, stdin := startControlledScript(ctx, t, script, "CODER_AGENT_TOKEN="+expectedToken)

			waitErr := output.WaitFor(ctx, "sleep requested: 86400 seconds")
			_, releaseErr := fmt.Fprintln(stdin, "release")
			err := cmd.Wait()
			t.Log(output.String())
			require.NoError(t, waitErr)
			require.NoError(t, releaseErr)
			var exitErr *exec.ExitError
			require.ErrorAs(t, err, &exitErr)
			require.Equal(t, 2, exitErr.ExitCode())

			require.Equal(t, int32(2), logAttempts.Load())
			var uploaded agentsdk.PatchLogs
			select {
			case uploaded = <-uploadedCh:
			default:
				t.Fatalf("expected bootstrap logs to be uploaded, output:\n%s", output.String())
			}
			require.Equal(t, agentsdk.BootstrapLogSourceID, uploaded.LogSourceID)
			require.NotEmpty(t, uploaded.Logs)
			var combined strings.Builder
			for _, entry := range uploaded.Logs {
				require.Equal(t, codersdk.LogLevelError, entry.Level)
				combined.WriteString(entry.Output)
				combined.WriteByte('\n')
			}
			require.Contains(t, combined.String(), "CODER_BOOTSTRAP_ARCH_MISMATCH")
			require.Contains(t, combined.String(), fmt.Sprintf("%s/%s", targetOS, mismatchedArch))
			require.Contains(t, combined.String(), "/reference/api/initscript")
		})
	}

	t.Run("ReportsDownloadHTTPError", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		expectedToken := uuid.NewString()

		script, uploadedCh, _ := serveBootstrapLogTest(
			t, runtime.GOOS, runtime.GOARCH, expectedToken, 0,
			func(rw http.ResponseWriter, _ *http.Request) {
				rw.WriteHeader(http.StatusNotFound)
			},
		)

		cmd, output, stdin := startControlledScript(ctx, t, script, "CODER_AGENT_TOKEN="+expectedToken)

		waitErr := output.WaitFor(ctx, "sleep requested: 30 seconds")
		closeErr := stdin.Close()
		err := cmd.Wait()
		t.Log(output.String())
		require.NoError(t, waitErr)
		require.NoError(t, closeErr)
		require.NoError(t, err)

		var uploaded agentsdk.PatchLogs
		select {
		case uploaded = <-uploadedCh:
		default:
			t.Fatalf("expected HTTP download error log to be uploaded, output:\n%s", output.String())
		}
		require.Equal(t, agentsdk.BootstrapLogSourceID, uploaded.LogSourceID)
		require.Len(t, uploaded.Logs, 1)
		require.Equal(t, codersdk.LogLevelError, uploaded.Logs[0].Level)
		require.Contains(t, uploaded.Logs[0].Output, "CODER_BOOTSTRAP_DOWNLOAD_HTTP_ERROR")
		require.Contains(t, uploaded.Logs[0].Output, "/reference/api/initscript")
	})

	t.Run("EscapesControlCharsInBootstrapLogs", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		expectedToken := uuid.NewString()

		script, uploadedCh, _ := serveBootstrapLogTest(
			t, runtime.GOOS, runtime.GOARCH, expectedToken, 0,
			func(rw http.ResponseWriter, _ *http.Request) {
				rw.WriteHeader(http.StatusOK)
				_, _ = rw.Write([]byte("#!/usr/bin/env sh\nprintf 'esc:\\033[31m \"quote\" \\\\slash\\tctrl\\001\\n'\n"))
			},
		)

		cmd, output, stdin := startControlledScript(ctx, t, script, "CODER_AGENT_TOKEN="+expectedToken)

		waitErr := output.WaitFor(ctx, "sleep requested: 86400 seconds")
		_, releaseErr := fmt.Fprintln(stdin, "release")
		err := cmd.Wait()
		t.Log(output.String())
		require.NoError(t, waitErr)
		require.NoError(t, releaseErr)
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr)
		require.Equal(t, 2, exitErr.ExitCode())

		var uploaded agentsdk.PatchLogs
		select {
		case uploaded = <-uploadedCh:
		default:
			t.Fatalf("expected escaped bootstrap logs to be uploaded, output:\n%s", output.String())
		}
		require.Equal(t, agentsdk.BootstrapLogSourceID, uploaded.LogSourceID)
		var combined strings.Builder
		for _, entry := range uploaded.Logs {
			combined.WriteString(entry.Output)
			combined.WriteByte('\n')
		}
		require.Contains(t, combined.String(), `esc: [31m "quote" \slash ctrl `)
	})
}

func startControlledScript(ctx context.Context, t *testing.T, script string, extraEnv ...string) (*exec.Cmd, *testutil.WaitBuffer, io.WriteCloser) {
	t.Helper()

	output := testutil.NewWaitBuffer()
	// This is intentionally ran in single quotes to mimic how a customer may
	// embed our script. Our scripts should not include any single quotes.
	//nolint:gosec // Executes embedded bootstrap script against a local httptest server.
	cmd := exec.CommandContext(ctx, "sh", "-c", "exec sh -c '"+controlledSleep+script+"'")
	cmd.Env = append(os.Environ(), "BINARY_DIR=", "TMPDIR="+t.TempDir())
	cmd.Env = append(cmd.Env, extraEnv...)
	cmd.WaitDelay = time.Second
	cmd.Stdout = output
	cmd.Stderr = output
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	require.NoError(t, cmd.Start())
	return cmd, output, stdin
}

func serveBootstrapLogTest(
	t *testing.T,
	targetOS, targetArch, expectedToken string,
	unauthorizedAttempts int32,
	binHandler http.HandlerFunc,
) (script string, uploadedCh <-chan agentsdk.PatchLogs, logAttempts *atomic.Int32) {
	t.Helper()

	attempts := &atomic.Int32{}
	ch := make(chan agentsdk.PatchLogs, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/bin/") {
			binHandler(rw, r)
			return
		}
		if r.URL.Path == "/api/v2/workspaceagents/me/logs" {
			if r.Header.Get(codersdk.SessionTokenHeader) != expectedToken {
				rw.WriteHeader(http.StatusForbidden)
				return
			}
			// Optionally reject initial attempts with 401 to simulate the
			// bootstrap script failing before terraform commits the agent token.
			if attempts.Add(1) <= unauthorizedAttempts {
				rw.WriteHeader(http.StatusUnauthorized)
				return
			}
			var payload agentsdk.PatchLogs
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
				rw.WriteHeader(http.StatusBadRequest)
				return
			}
			rw.WriteHeader(http.StatusOK)
			select {
			case ch <- payload:
			default:
			}
			return
		}
		rw.WriteHeader(http.StatusNotFound)
	}))
	t.Cleanup(srv.Close)

	scriptKey := fmt.Sprintf("CODER_AGENT_SCRIPT_%s_%s", targetOS, targetArch)
	s, exists := provisionersdk.AgentScriptEnv()[scriptKey]
	if !exists {
		t.Skipf("Agent script %s not supported", scriptKey)
	}
	s = strings.ReplaceAll(s, "${ACCESS_URL}", srv.URL+"/")
	s = strings.ReplaceAll(s, "${AUTH_TYPE}", "token")
	return s, ch, attempts
}

// serveScript creates a fake HTTP server which serves a requested "agent binary" (which is actually the given input string)
// which will be attempted to run to verify that it is correct.
func serveScript(t *testing.T, in string) string {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.WriteHeader(http.StatusOK)
		_, _ = rw.Write([]byte(in))
	}))
	t.Cleanup(srv.Close)
	srvURL, err := url.Parse(srv.URL)
	require.NoError(t, err)

	script, exists := provisionersdk.AgentScriptEnv()[fmt.Sprintf("CODER_AGENT_SCRIPT_%s_%s", runtime.GOOS, runtime.GOARCH)]
	if !exists {
		t.Skip("Agent not supported...")
		return ""
	}
	script = strings.ReplaceAll(script, "${ACCESS_URL}", srvURL.String()+"/")
	script = strings.ReplaceAll(script, "${AUTH_TYPE}", "token")
	return script
}
