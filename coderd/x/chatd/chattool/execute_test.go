package chattool_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
)

func TestExecuteTool(t *testing.T) {
	t.Parallel()
	newExec := func(conn *agentconnmock.MockAgentConn, browserSession string) fantasy.AgentTool {
		return chattool.Execute(chattool.ExecuteOptions{
			GetWorkspaceConn:    func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
			AgentBrowserSession: browserSession,
		})
	}
	runExec := func(t *testing.T, tool fantasy.AgentTool, input string) (fantasy.ToolResponse, chattool.ExecuteResult) {
		t.Helper()
		resp := runToolCtx(testutil.Context(t, testutil.WaitMedium), t, tool, "execute", input)
		var res chattool.ExecuteResult
		if !resp.IsError {
			res = decodeJSON[chattool.ExecuteResult](t, resp)
		}
		return resp, res
	}

	t.Run("SchemaEmptyAndConnErrors", func(t *testing.T) {
		t.Parallel()
		info := chattool.Execute(chattool.ExecuteOptions{}).Info()
		assert.Contains(t, info.Description, `Runs under "sh -c" (POSIX)`)
		cmdP := info.Parameters["command"].(map[string]any)
		assert.Equal(t, "string", cmdP["type"])
		assert.Contains(t, cmdP["description"], `Runs under "sh -c" (POSIX)`)

		resp, _ := runExec(t, newExec(newMockConn(t), ""), `{"command":""}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "command is required")

		for _, tc := range []struct {
			name, want string
			getConn    func(context.Context) (workspacesdk.AgentConn, error)
		}{
			{"NilConn", "not configured", nil},
			{"ConnErr", "workspace offline", func(context.Context) (workspacesdk.AgentConn, error) { return nil, xerrors.New("workspace offline") }},
		} {
			resp, _ := runExec(t, chattool.Execute(chattool.ExecuteOptions{GetWorkspaceConn: tc.getConn}), `{"command":"echo hi"}`)
			assert.True(t, resp.IsError, tc.name)
			assert.Contains(t, resp.Content, tc.want, tc.name)
		}
	})

	t.Run("AmpersandDetection", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, cmd, wantCmd string
			bgParam            *bool
			wantBG             bool
		}{
			{"SimpleBackground", "cmd &", "cmd", nil, true},
			{"TrailingDoubleAmpersand", "cmd &&", "cmd &&", nil, false},
			{"NoAmpersand", "cmd", "cmd", nil, false},
			{"ChainThenBackground", "cmd1 && cmd2 &", "cmd1 && cmd2", nil, true},
			{"BashPipeStderr", "cmd |&", "cmd |&", nil, false},
			{"AlreadyBackground", "cmd &", "cmd &", new(true), true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				var gotReq workspacesdk.StartProcessRequest
				conn.EXPECT().StartProcess(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req workspacesdk.StartProcessRequest) (workspacesdk.StartProcessResponse, error) {
					gotReq = req
					return workspacesdk.StartProcessResponse{ID: "proc-1"}, nil
				})
				exit0 := 0
				conn.EXPECT().ProcessOutput(gomock.Any(), "proc-1", gomock.Any()).Return(workspacesdk.ProcessOutputResponse{ExitCode: &exit0}, nil).AnyTimes()
				in := map[string]any{"command": tc.cmd}
				if tc.bgParam != nil {
					in["run_in_background"] = *tc.bgParam
				}
				raw, err := json.Marshal(in)
				require.NoError(t, err)
				resp, res := runExec(t, newExec(conn, ""), string(raw))
				assert.False(t, resp.IsError)
				assert.Equal(t, tc.wantCmd, gotReq.Command)
				assert.Equal(t, tc.wantBG, gotReq.Background)
				assert.Equal(t, tc.wantBG, res.BackgroundProcessID != "")
			})
		}
	})

	t.Run("ForegroundAndBackground", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, input, browser, out string
			exitCode                  int
			bg, wantSuccess           bool
		}{
			{"Success", `{"command":"echo hello"}`, "", "hello world", 0, false, true},
			{"BrowserSession", `{"command":"echo hello"}`, "chat-123", "", 0, false, true},
			{"NonZeroExit", `{"command":"exit 42"}`, "", "something failed", 42, false, false},
			{"Background", `{"command":"npm start","run_in_background":true}`, "", "", 0, true, true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				var gotReq workspacesdk.StartProcessRequest
				conn.EXPECT().StartProcess(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req workspacesdk.StartProcessRequest) (workspacesdk.StartProcessResponse, error) {
					gotReq = req
					return workspacesdk.StartProcessResponse{ID: "proc-bg"}, nil
				})
				if !tc.bg {
					ec := tc.exitCode
					conn.EXPECT().ProcessOutput(gomock.Any(), "proc-bg", gomock.Any()).Return(workspacesdk.ProcessOutputResponse{ExitCode: &ec, Output: tc.out}, nil)
				}
				resp, res := runExec(t, newExec(conn, tc.browser), tc.input)
				assert.False(t, resp.IsError)
				assert.Equal(t, tc.wantSuccess, res.Success)
				assert.Equal(t, "true", gotReq.Env["CODER_CHAT_AGENT"])
				if tc.browser != "" {
					assert.Equal(t, tc.browser, gotReq.Env["AGENT_BROWSER_SESSION"])
				} else {
					assert.NotContains(t, gotReq.Env, "AGENT_BROWSER_SESSION")
				}
				if tc.bg {
					assert.True(t, gotReq.Background && res.Backgrounded)
					assert.Equal(t, "proc-bg", res.BackgroundProcessID)
				} else {
					assert.Equal(t, tc.exitCode, res.ExitCode)
					assert.Equal(t, tc.out, res.Output)
					assert.Empty(t, res.BackgroundProcessID)
				}
			})
		}
	})

	t.Run("TimeoutsAndFallbackRecovery", func(t *testing.T) {
		t.Parallel()
		exit0 := 0
		for _, tc := range []struct {
			name, input                  string
			firstFn                      func(ctx context.Context, _ string, opts *workspacesdk.ProcessOutputOptions) (workspacesdk.ProcessOutputResponse, error)
			secondResp                   *workspacesdk.ProcessOutputResponse
			secondErr                    error
			wantSuccess                  bool
			wantExit                     int
			wantOut, wantBGID, wantErrIn string
			wantErrSub2                  string
		}{
			{
				name: "ClientTimeoutSnapshot", input: `{"command":"sleep 999","timeout":"50ms"}`,
				firstFn: func(ctx context.Context, _ string, _ *workspacesdk.ProcessOutputOptions) (workspacesdk.ProcessOutputResponse, error) {
					<-ctx.Done()
					return workspacesdk.ProcessOutputResponse{}, ctx.Err()
				},
				secondResp: &workspacesdk.ProcessOutputResponse{Running: true, Output: "partial output"},
				wantExit:   -1, wantOut: "partial output", wantErrIn: "timed out",
			},
			{
				name: "AgentExecuteTimeout", input: `{"command":"make test","timeout":"10m"}`,
				firstFn: func(ctx context.Context, _ string, opts *workspacesdk.ProcessOutputOptions) (workspacesdk.ProcessOutputResponse, error) {
					if opts != nil && opts.TimeoutFromStartProcess {
						return workspacesdk.ProcessOutputResponse{Running: true, TimedOut: true, Output: "partial output"}, nil
					}
					<-ctx.Done()
					return workspacesdk.ProcessOutputResponse{}, ctx.Err()
				},
				wantExit: -1, wantOut: "partial output", wantBGID: "proc-1", wantErrIn: "command timed out after 10m0s",
			},
			{
				name: "ProcessOutputError", input: `{"command":"echo hi"}`,
				firstFn: func(context.Context, string, *workspacesdk.ProcessOutputOptions) (workspacesdk.ProcessOutputResponse, error) {
					return workspacesdk.ProcessOutputResponse{}, xerrors.New("agent disconnected")
				},
				secondErr: xerrors.New("agent disconnected"),
				wantBGID:  "proc-1", wantErrIn: "agent disconnected",
			},
			{
				name: "TransportRecoveryDone", input: `{"command":"echo hello"}`,
				firstFn: func(context.Context, string, *workspacesdk.ProcessOutputOptions) (workspacesdk.ProcessOutputResponse, error) {
					return workspacesdk.ProcessOutputResponse{}, xerrors.New("EOF")
				},
				secondResp:  &workspacesdk.ProcessOutputResponse{Output: "hello\n", ExitCode: &exit0},
				wantSuccess: true, wantOut: "hello\n",
			},
			{
				name: "TransportRecoveryRunning", input: `{"command":"sleep 60"}`,
				firstFn: func(context.Context, string, *workspacesdk.ProcessOutputOptions) (workspacesdk.ProcessOutputResponse, error) {
					return workspacesdk.ProcessOutputResponse{}, xerrors.New("EOF")
				},
				secondResp: &workspacesdk.ProcessOutputResponse{Output: "partial output", Running: true},
				wantOut:    "partial output", wantBGID: "proc-1", wantErrIn: "process still running", wantErrSub2: "process_output",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				conn.EXPECT().StartProcess(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, req workspacesdk.StartProcessRequest) (workspacesdk.StartProcessResponse, error) {
					if tc.name == "AgentExecuteTimeout" {
						assert.Equal(t, int64((10*time.Minute)/time.Millisecond), req.TimeoutMs)
					}
					return workspacesdk.StartProcessResponse{ID: "proc-1"}, nil
				})
				conn.EXPECT().ProcessOutput(gomock.Any(), "proc-1", gomock.Any()).DoAndReturn(tc.firstFn)
				if tc.secondResp != nil || tc.secondErr != nil {
					var sr workspacesdk.ProcessOutputResponse
					if tc.secondResp != nil {
						sr = *tc.secondResp
					}
					conn.EXPECT().ProcessOutput(gomock.Any(), "proc-1", gomock.Any()).Return(sr, tc.secondErr)
				}
				resp, res := runExec(t, newExec(conn, ""), tc.input)
				assert.False(t, resp.IsError)
				assert.Equal(t, tc.wantSuccess, res.Success)
				if tc.wantExit != 0 {
					assert.Equal(t, tc.wantExit, res.ExitCode)
				}
				assert.Equal(t, tc.wantOut, res.Output)
				if tc.wantBGID != "" {
					assert.Equal(t, tc.wantBGID, res.BackgroundProcessID)
				} else if tc.wantSuccess {
					assert.Empty(t, res.BackgroundProcessID)
				}
				if tc.wantErrIn != "" {
					assert.Contains(t, res.Error, tc.wantErrIn)
				}
				if tc.wantErrSub2 != "" {
					assert.Contains(t, res.Error, tc.wantErrSub2)
				}
			})
		}
	})

	t.Run("StartProcessErrors", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, input, agentErr, wantPrefix string
			wantGitBash                       bool
		}{
			{"Generic", `{"command":"echo hi"}`, "connection lost", "connection lost", false},
			{"ForegroundWindows", `{"command":"echo hi"}`, "unexpected status code 500: Failed to start process.\n\tError: start process: exec: \"sh\": executable file not found in %PATH%", "start process:", true},
			{"BackgroundWindows", `{"command":"echo hi","run_in_background":true}`, "unexpected status code 500: Failed to start process.\n\tError: start process: exec: \"sh\": executable file not found in %PATH%", "start background process:", true},
			{"ForegroundPOSIX", `{"command":"echo hi"}`, "unexpected status code 500: Failed to start process.\n\tError: start process: exec: \"sh\": executable file not found in $PATH", "start process:", true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				conn.EXPECT().StartProcess(gomock.Any(), gomock.Any()).Return(workspacesdk.StartProcessResponse{}, xerrors.New(tc.agentErr))
				resp, res := runExec(t, newExec(conn, ""), tc.input)
				assert.False(t, resp.IsError)
				assert.False(t, res.Success)
				assert.Contains(t, res.Error, tc.wantPrefix)
				if tc.wantGitBash {
					assert.Contains(t, res.Error, `exec: "sh": executable file not found`)
					assert.Contains(t, res.Error, "Git Bash")
					assert.Contains(t, res.Error, "https://coder.com/docs/ai-coder/agents/architecture#windows-workspace-shell-requirement")
				} else {
					assert.NotContains(t, res.Error, "Git Bash")
					assert.NotContains(t, res.Error, "coder.com/docs")
				}
			})
		}
	})

	t.Run("ProcessOutputTool", func(t *testing.T) {
		t.Parallel()
		exit1 := 1
		for _, tc := range []struct {
			name    string
			outResp workspacesdk.ProcessOutputResponse
			wantOK  bool
			wantRun bool
			wantEC  int
			wantNot string
		}{
			{"StillRunning", workspacesdk.ProcessOutputResponse{Running: true, Output: "starting...", Command: "npm start"}, true, true, 0, "process is still running"},
			{"ExitedNonZero", workspacesdk.ProcessOutputResponse{ExitCode: &exit1, Output: "server exited: EADDRINUSE", Command: "npm start"}, false, false, 1, ""},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				conn.EXPECT().ProcessOutput(gomock.Any(), "proc-1", gomock.Any()).Return(tc.outResp, nil)
				tool := chattool.ProcessOutput(chattool.ProcessToolOptions{GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil }})
				resp := runToolCtx(testutil.Context(t, testutil.WaitMedium), t, tool, "process_output", `{"process_id":"proc-1","wait_timeout":"0s"}`)
				assert.False(t, resp.IsError)
				res := decodeJSON[chattool.ExecuteResult](t, resp)
				assert.Equal(t, tc.wantOK, res.Success)
				assert.Equal(t, tc.wantRun, res.Running)
				assert.Equal(t, tc.wantEC, res.ExitCode)
				assert.Equal(t, tc.wantNot, res.Note)
				assert.Equal(t, "npm start", res.Command)
			})
		}
	})

	t.Run("DetectFileDump", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			cmd     string
			wantHit bool
		}{
			{"cat foo.txt", true}, {"concatenate foo", false}, {"grep --include-all pattern", true},
			{"rg -l pattern", true}, {"grep -r pattern", false},
		} {
			conn := newMockConn(t)
			exit0 := 0
			conn.EXPECT().StartProcess(gomock.Any(), gomock.Any()).Return(workspacesdk.StartProcessResponse{ID: "proc-1"}, nil)
			conn.EXPECT().ProcessOutput(gomock.Any(), "proc-1", gomock.Any()).Return(workspacesdk.ProcessOutputResponse{ExitCode: &exit0, Output: "output"}, nil)
			raw, err := json.Marshal(map[string]any{"command": tc.cmd})
			require.NoError(t, err)
			_, res := runExec(t, newExec(conn, ""), string(raw))
			if tc.wantHit {
				assert.Contains(t, res.Note, "read_file", tc.cmd)
			} else {
				assert.Empty(t, res.Note, tc.cmd)
			}
		}
	})
}
