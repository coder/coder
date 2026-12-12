//go:build !windows
// +build !windows

// There isn't a portable Windows binary equivalent to "echo".
// This can be tested, but it's a bit harder.

package provisionersdk_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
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

		output := testutil.NewWaitBuffer()
		// This is intentionally ran in single quotes to mimic how a customer may
		// embed our script. Our scripts should not include any single quotes.
		// nolint:gosec
		cmd := exec.CommandContext(ctx, "sh", "-c", "sh -c '"+script+"'")
		cmd.WaitDelay = time.Second
		cmd.Stdout = output
		cmd.Stderr = output
		require.NoError(t, cmd.Start())

		done := make(chan error, 1)
		var wg sync.WaitGroup
		wg.Go(func() {
			// The bootstrap scripts trap exit codes to allow operators to view the script logs and debug the process
			// while it is still running. We do not expect Wait() to complete.
			err := cmd.Wait()
			done <- err
		})

		select {
		case <-ctx.Done():
			// Timeout.
			break
		case err := <-done:
			// If done signals before context times out, script behaved in an unexpected way.
			if err != nil {
				t.Fatalf("unexpected err: %s", err)
			}
		}

		// Kill the command, wait for the command to yield.
		err := cmd.Cancel()
		if errors.Is(err, os.ErrProcessDone) {
			t.Log("script has already finished execution")
		} else if err != nil {
			t.Fatalf("unable to cancel the command: %v, see logs:\n%s", err, output.String())
		}
		wg.Wait()

		t.Log(output.String())

		output.RequireWaitFor(ctx, t, "ERROR: Downloaded agent binary returned unexpected version output")
	})

	for _, targetOS := range []string{"linux", "darwin"} {
		t.Run("ReportsBootstrapErrorsAfterUnauthorizedRetry/"+targetOS, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			expectedToken := uuid.NewString()
			var logAttempts atomic.Int32
			uploadedCh := make(chan agentsdk.PatchLogs, 1)

			// Choose a configured architecture that mismatches the current host so
			// the failing binary exercises the OS/architecture mismatch diagnostic.
			mismatchedArch := "arm64"
			if runtime.GOARCH == "arm64" {
				mismatchedArch = "amd64"
			}

			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/bin/") {
					rw.WriteHeader(http.StatusOK)
					_, _ = rw.Write([]byte("#!/usr/bin/env sh\necho \"cannot execute binary file: Exec format error\" >&2\nexit 126\n"))
					return
				}
				if r.URL.Path == "/api/v2/workspaceagents/me/logs" {
					if r.Header.Get(codersdk.SessionTokenHeader) != expectedToken {
						rw.WriteHeader(http.StatusForbidden)
						return
					}
					// Reject the first attempt with 401 to simulate the bootstrap script
					// failing before terraform finishes committing the agent token.
					if logAttempts.Add(1) == 1 {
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
					case uploadedCh <- payload:
					default:
					}
					return
				}
				rw.WriteHeader(http.StatusNotFound)
			}))
			t.Cleanup(srv.Close)

			scriptKey := fmt.Sprintf("CODER_AGENT_SCRIPT_%s_%s", targetOS, mismatchedArch)
			script, exists := provisionersdk.AgentScriptEnv()[scriptKey]
			require.True(t, exists, "missing script %s", scriptKey)
			script = strings.ReplaceAll(script, "${ACCESS_URL}", srv.URL+"/")
			script = strings.ReplaceAll(script, "${AUTH_TYPE}", "token")

			output := testutil.NewWaitBuffer()
			//nolint:gosec // Executes embedded bootstrap script against a local httptest server.
			cmd := exec.CommandContext(ctx, "sh", "-c", "sh -c '"+script+"'")
			cmd.Env = append(os.Environ(), "CODER_AGENT_TOKEN="+expectedToken)
			cmd.WaitDelay = time.Second
			cmd.Stdout = output
			cmd.Stderr = output
			require.NoError(t, cmd.Start())

			var uploaded agentsdk.PatchLogs
			select {
			case <-ctx.Done():
				_ = cmd.Cancel()
				t.Fatalf("timed out waiting for bootstrap log upload, logs:\n%s", output.String())
			case uploaded = <-uploadedCh:
			}

			err := cmd.Cancel()
			if err != nil && !errors.Is(err, os.ErrProcessDone) {
				t.Fatalf("unable to cancel the command: %v", err)
			}
			_ = cmd.Wait()

			require.GreaterOrEqual(t, logAttempts.Load(), int32(2))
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
		})
	}

	t.Run("ReportsDownloadHTTPError", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		expectedToken := uuid.NewString()
		uploadedCh := make(chan agentsdk.PatchLogs, 1)

		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/bin/") {
				rw.WriteHeader(http.StatusNotFound)
				return
			}
			if r.URL.Path == "/api/v2/workspaceagents/me/logs" {
				if r.Header.Get(codersdk.SessionTokenHeader) != expectedToken {
					rw.WriteHeader(http.StatusForbidden)
					return
				}
				var payload agentsdk.PatchLogs
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					rw.WriteHeader(http.StatusBadRequest)
					return
				}
				rw.WriteHeader(http.StatusOK)
				select {
				case uploadedCh <- payload:
				default:
				}
				return
			}
			rw.WriteHeader(http.StatusNotFound)
		}))
		t.Cleanup(srv.Close)

		scriptKey := fmt.Sprintf("CODER_AGENT_SCRIPT_%s_%s", runtime.GOOS, runtime.GOARCH)
		script, exists := provisionersdk.AgentScriptEnv()[scriptKey]
		if !exists {
			t.Skipf("Agent script %s not supported", scriptKey)
		}
		script = strings.ReplaceAll(script, "${ACCESS_URL}", srv.URL+"/")
		script = strings.ReplaceAll(script, "${AUTH_TYPE}", "token")

		output := testutil.NewWaitBuffer()
		//nolint:gosec // Executes embedded bootstrap script against a local httptest server.
		cmd := exec.CommandContext(ctx, "sh", "-c", "sh -c '"+script+"'")
		cmd.Env = append(os.Environ(), "CODER_AGENT_TOKEN="+expectedToken)
		cmd.WaitDelay = time.Second
		cmd.Stdout = output
		cmd.Stderr = output
		require.NoError(t, cmd.Start())

		var uploaded agentsdk.PatchLogs
		select {
		case <-ctx.Done():
			_ = cmd.Cancel()
			t.Fatalf("timed out waiting for HTTP download error upload, logs:\n%s", output.String())
		case uploaded = <-uploadedCh:
		}

		err := cmd.Cancel()
		if err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Fatalf("unable to cancel the command: %v", err)
		}
		_ = cmd.Wait()

		require.Equal(t, agentsdk.BootstrapLogSourceID, uploaded.LogSourceID)
		require.Len(t, uploaded.Logs, 1)
		require.Equal(t, codersdk.LogLevelError, uploaded.Logs[0].Level)
		require.Contains(t, uploaded.Logs[0].Output, "CODER_BOOTSTRAP_DOWNLOAD_HTTP_ERROR")
	})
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
