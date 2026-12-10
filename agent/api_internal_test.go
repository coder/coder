package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agentcontextconfig"
	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/agent/agentfiles"
	"github.com/coder/coder/v2/agent/agentgit"
	"github.com/coder/coder/v2/agent/agentpreview"
	"github.com/coder/coder/v2/agent/agentproc"
	"github.com/coder/coder/v2/agent/agenttoolcall"
	"github.com/coder/coder/v2/agent/x/agentacp"
	"github.com/coder/coder/v2/agent/x/agentdesktop"
	"github.com/coder/coder/v2/agent/x/agentmcp"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type stubListeningPortsGetter struct{}

func (stubListeningPortsGetter) GetListeningPorts() ([]codersdk.WorkspaceAgentListeningPort, error) {
	return nil, nil
}

type deadlineTracker struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (d *deadlineTracker) SetWriteDeadline(deadline time.Time) error {
	d.deadline = deadline
	return nil
}

func newTestAPIHandler(t *testing.T) (http.Handler, afero.Fs) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	clock := quartz.NewReal()
	fs := afero.NewMemMapFs()
	pathStore := agentgit.NewPathStore()

	mcpMgr := agentmcp.NewManager(ctx, logger, agentexec.DefaultExecer, fs, nil, nil, nil)
	t.Cleanup(func() { _ = mcpMgr.Close() })
	acpMgr := agentacp.NewManager(ctx, agentacp.Options{Logger: logger, Clock: clock, Execer: agentexec.DefaultExecer, Filesystem: fs})
	t.Cleanup(func() { _ = acpMgr.Close() })
	procAPI := agentproc.NewAPI(logger, agentexec.DefaultExecer, fs, pathStore, nil, nil, nil)
	t.Cleanup(func() { _ = procAPI.Close() })

	a := &agent{
		logger:                logger,
		clock:                 clock,
		filesystem:            fs,
		filesAPI:              agentfiles.NewAPI(logger, fs, pathStore),
		gitAPI:                agentgit.NewAPI(logger, pathStore),
		processAPI:            procAPI,
		previewAPI:            agentpreview.NewAPI(),
		toolCalls:             agenttoolcall.New(clock, procAPI.CancelToolCall),
		desktopAPI:            agentdesktop.NewAPI(logger, nil, clock),
		mcpAPI:                agentmcp.NewAPI(mcpMgr),
		acpAPI:                agentacp.NewAPI(acpMgr),
		contextConfigAPI:      agentcontextconfig.NewAPI(func() string { return "" }, agentcontextconfig.Config{}),
		listeningPortsHandler: listeningPortsHandler{getter: stubListeningPortsGetter{}},
	}
	return a.apiHandler(&httpUpgrader{}), fs
}

// TestAPIHandler_RoutingAndWriteDeadlines verifies that mounting toolCalls.Middleware
// on /api/v0 (filesAPI) does not shadow sibling /api/v0/* routes, that all four
// tool-call mounts deduplicate requests, and that MCP and tool-call cancel routes
// extend their response write deadlines.
func TestAPIHandler_RoutingAndWriteDeadlines(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	handler, fs := newTestAPIHandler(t)

	doToolCall := func(method, target, chatID, toolID string, body []byte) *deadlineTracker {
		r := httptest.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
		if chatID != "" {
			r.Header.Set(workspacesdk.CoderChatIDHeader, chatID)
		}
		if toolID != "" {
			r.Header.Set(workspacesdk.CoderToolCallIDHeader, toolID)
		}
		w := &deadlineTracker{ResponseRecorder: httptest.NewRecorder()}
		handler.ServeHTTP(w, r)
		return w
	}

	// Sibling routes alongside the /api/v0 filesAPI mount must stay reachable.
	require.Equal(t, http.StatusOK, doToolCall(http.MethodGet, "/api/v0/listening-ports", uuid.NewString(), uuid.NewString(), nil).Code)
	require.Equal(t, http.StatusOK, doToolCall(http.MethodGet, "/api/v0/context-config", "", "", nil).Code)

	chatID := uuid.NewString()

	// 1. filesAPI mount (/api/v0/write-file): deduplicated.
	targetPath := filepath.Join(t.TempDir(), "hello.txt")
	writeTarget := "/api/v0/write-file?path=" + url.QueryEscape(targetPath)
	writeToolID := uuid.NewString()
	require.Equal(t, http.StatusOK, doToolCall(http.MethodPost, writeTarget, chatID, writeToolID, []byte("first")).Code)
	require.Equal(t, http.StatusOK, doToolCall(http.MethodPost, writeTarget, chatID, writeToolID, []byte("second")).Code)
	gotFile, err := afero.ReadFile(fs, targetPath)
	require.NoError(t, err)
	require.Equal(t, "first", string(gotFile))

	// 2. processAPI mount (/api/v0/processes/{id}/signal): deduplicated.
	// First call sends an invalid signal (400); second call with same tool-call ID
	// and a valid signal against an unknown process (would be 404) must replay 400.
	signalToolID := uuid.NewString()
	firstSignal := doToolCall(http.MethodPost, "/api/v0/processes/missing/signal", chatID, signalToolID, []byte(`{"signal":"bogus"}`))
	require.Equal(t, http.StatusBadRequest, firstSignal.Code)
	replaySignal := doToolCall(http.MethodPost, "/api/v0/processes/missing/signal", chatID, signalToolID, []byte(`{"signal":"terminate"}`))
	require.Equal(t, http.StatusBadRequest, replaySignal.Code)
	require.Equal(t, firstSignal.Body.Bytes(), replaySignal.Body.Bytes())

	// 3. mcpAPI mount (/api/v0/mcp/call-tool): extends write deadline and deduplicates.
	// First call uses an unknown server (404); second call with same tool-call ID
	// and an invalid tool name (would be 400) must replay 404.
	mcpToolID := uuid.NewString()
	unknownServerBody, err := json.Marshal(workspacesdk.CallMCPToolRequest{ToolName: "ghost__echo"})
	require.NoError(t, err)
	invalidNameBody, err := json.Marshal(workspacesdk.CallMCPToolRequest{ToolName: "noseparator"})
	require.NoError(t, err)
	before := time.Now()
	firstMCP := doToolCall(http.MethodPost, "/api/v0/mcp/call-tool", chatID, mcpToolID, unknownServerBody)
	require.Equal(t, http.StatusNotFound, firstMCP.Code)
	require.True(t, firstMCP.deadline.After(before.Add(mcpCallToolWriteTimeout-5*time.Second)),
		"expected MCP write deadline >= %s ahead, got %s", mcpCallToolWriteTimeout-5*time.Second, time.Until(firstMCP.deadline))
	replayMCP := doToolCall(http.MethodPost, "/api/v0/mcp/call-tool", chatID, mcpToolID, invalidNameBody)
	require.Equal(t, http.StatusNotFound, replayMCP.Code)
	require.Equal(t, firstMCP.Body.Bytes(), replayMCP.Body.Bytes())

	// 4. acpAPI mount (/api/v0/acp/sessions): deduplicated.
	// First call uses a malformed JSON body (400 with JSON syntax detail); second
	// call with same tool-call ID and a valid JSON unknown-harness body (would
	// return a different error message) must replay the first response verbatim.
	acpToolID := uuid.NewString()
	firstACP := doToolCall(http.MethodPost, "/api/v0/acp/sessions", chatID, acpToolID, []byte(`{bad json`))
	require.Equal(t, http.StatusBadRequest, firstACP.Code)
	acpCreateBody, err := json.Marshal(workspacesdk.ACPCreateSessionRequest{
		HarnessSlug:      "unknown-harness",
		WorkingDirectory: t.TempDir(),
	})
	require.NoError(t, err)
	replayACP := doToolCall(http.MethodPost, "/api/v0/acp/sessions", chatID, acpToolID, acpCreateBody)
	require.Equal(t, http.StatusBadRequest, replayACP.Code)
	require.Equal(t, firstACP.Body.Bytes(), replayACP.Body.Bytes())
	require.Contains(t, replayACP.Body.String(), "valid JSON")

	// /api/v0/tool-calls/{id}/cancel must extend the write deadline and return the saved write-file response.
	before = time.Now()
	cancelRec := doToolCall(http.MethodPost, "/api/v0/tool-calls/"+writeToolID+"/cancel", chatID, "", nil)
	require.Equal(t, http.StatusOK, cancelRec.Code)
	require.True(t, cancelRec.deadline.After(before.Add(55*time.Second)),
		"expected cancel write deadline >= 55s ahead, got %s", time.Until(cancelRec.deadline))
	var cancelResp workspacesdk.CancelToolCallResponse
	require.NoError(t, json.Unmarshal(cancelRec.Body.Bytes(), &cancelResp))
	require.True(t, cancelResp.Received)
	require.Equal(t, http.StatusOK, cancelResp.Status)
}
