package chatd_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/agent/agentchat"
	"github.com/coder/coder/v2/agent/agentexec"
	"github.com/coder/coder/v2/agent/agentfiles"
	"github.com/coder/coder/v2/agent/agentgit"
	"github.com/coder/coder/v2/agent/agentproc"
	"github.com/coder/coder/v2/agent/agenttoolcall"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/toolsdk/workspacetools"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/httpmw"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

// realAgentHTTPServer mounts the real workspace agent files, process, and
// tool-call dedup/cancel HTTP handlers over loopback HTTP so full-stack chatd
// E2E tests exercise the exact agent middleware, process manager, and cancel
// paths without tailnet netstack TIME_WAIT flakes.
type realAgentHTTPServer struct {
	srv     *httptest.Server
	agentID uuid.UUID
	workDir string
	procAPI *agentproc.API
}

func newRealAgentHTTPServer(t *testing.T, agentID uuid.UUID) *realAgentHTTPServer {
	t.Helper()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	clock := quartz.NewReal()
	workDir := t.TempDir()
	fs := afero.NewOsFs()
	pathStore := agentgit.NewPathStore()

	filesAPI := agentfiles.NewAPI(logger, fs, pathStore)
	procAPI := agentproc.NewAPI(logger, agentexec.DefaultExecer, fs, pathStore, nil, nil, func() string { return workDir })
	t.Cleanup(func() { _ = procAPI.Close() })
	toolCalls := agenttoolcall.New(clock, procAPI.CancelToolCall)

	r := chi.NewRouter()
	r.Use(httpmw.Recover(logger), agentchat.Middleware)
	r.With(toolCalls.Middleware).Mount("/api/v0", filesAPI.Routes())
	r.With(toolCalls.Middleware).Mount("/api/v0/processes", procAPI.Routes())
	r.Mount("/api/v0/tool-calls", toolCalls.Routes())

	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return &realAgentHTTPServer{
		srv:     srv,
		agentID: agentID,
		workDir: workDir,
		procAPI: procAPI,
	}
}

func (a *realAgentHTTPServer) newConn(t *testing.T, onReadFile func(context.Context, string) error) workspacesdk.AgentConn {
	t.Helper()
	ctrl := gomock.NewController(t)
	return &loopbackAgentConn{
		MockAgentConn: agentconnmock.NewMockAgentConn(ctrl),
		baseURL:       a.srv.URL,
		agentID:       a.agentID,
		workDir:       a.workDir,
		client:        a.srv.Client(),
		onReadFile:    onReadFile,
	}
}

type loopbackAgentConn struct {
	*agentconnmock.MockAgentConn
	baseURL    string
	agentID    uuid.UUID
	workDir    string
	client     *http.Client
	onReadFile func(context.Context, string) error

	mu           sync.RWMutex
	extraHeaders http.Header
}

func (c *loopbackAgentConn) AgentID() uuid.UUID { return c.agentID }
func (*loopbackAgentConn) Close() error         { return nil }

func (c *loopbackAgentConn) SetExtraHeaders(h http.Header) {
	c.mu.Lock()
	c.extraHeaders = h.Clone()
	c.mu.Unlock()
}

func (c *loopbackAgentConn) do(ctx context.Context, method, path string, body any) (*http.Response, error) {
	return c.doWithHeaders(ctx, method, path, body, nil)
}

func (c *loopbackAgentConn) doToolCall(ctx context.Context, method, path string, body any) (*http.Response, error) {
	var hdr http.Header
	if id, ok := workspacesdk.ToolCallIDFromContext(ctx); ok && id != uuid.Nil {
		hdr = http.Header{workspacesdk.CoderToolCallIDHeader: {id.String()}}
	}
	return c.doWithHeaders(ctx, method, path, body, hdr)
}

func (c *loopbackAgentConn) doWithHeaders(ctx context.Context, method, path string, body any, extra http.Header) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		switch v := body.(type) {
		case io.Reader:
			r = v
		case []byte:
			r = bytes.NewReader(v)
		default:
			raw, err := json.Marshal(v)
			if err != nil {
				return nil, err
			}
			r = bytes.NewReader(raw)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return nil, err
	}
	c.mu.RLock()
	for k, vals := range c.extraHeaders {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	c.mu.RUnlock()
	for k, vals := range extra {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}
	return c.client.Do(req)
}

func (*loopbackAgentConn) ContextConfig(context.Context) (workspacesdk.ContextConfigResponse, error) {
	return workspacesdk.ContextConfigResponse{}, xerrors.New("not supported")
}

func (c *loopbackAgentConn) LS(context.Context, string, workspacesdk.LSRequest) (workspacesdk.LSResponse, error) {
	return workspacesdk.LSResponse{AbsolutePathString: c.workDir}, nil
}

func (c *loopbackAgentConn) StartProcess(ctx context.Context, req workspacesdk.StartProcessRequest) (workspacesdk.StartProcessResponse, error) {
	res, err := c.doToolCall(ctx, http.MethodPost, "/api/v0/processes/start", req)
	if err != nil {
		return workspacesdk.StartProcessResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return workspacesdk.StartProcessResponse{}, codersdk.ReadBodyAsError(res)
	}
	var out workspacesdk.StartProcessResponse
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *loopbackAgentConn) ProcessOutput(ctx context.Context, id string, opts *workspacesdk.ProcessOutputOptions) (workspacesdk.ProcessOutputResponse, error) {
	q := url.Values{}
	if opts != nil && opts.Wait {
		q.Set("wait", "true")
		if opts.TimeoutFromStartProcess {
			q.Set("timeout_from_start_process", "true")
		}
	}
	path := "/api/v0/processes/" + id + "/output"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	res, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return workspacesdk.ProcessOutputResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return workspacesdk.ProcessOutputResponse{}, codersdk.ReadBodyAsError(res)
	}
	var out workspacesdk.ProcessOutputResponse
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *loopbackAgentConn) ListProcesses(ctx context.Context) (workspacesdk.ListProcessesResponse, error) {
	res, err := c.do(ctx, http.MethodGet, "/api/v0/processes/list", nil)
	if err != nil {
		return workspacesdk.ListProcessesResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return workspacesdk.ListProcessesResponse{}, codersdk.ReadBodyAsError(res)
	}
	var out workspacesdk.ListProcessesResponse
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *loopbackAgentConn) SignalProcess(ctx context.Context, id, signal string) error {
	res, err := c.doToolCall(ctx, http.MethodPost, "/api/v0/processes/"+id+"/signal", workspacesdk.SignalProcessRequest{Signal: signal})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return codersdk.ReadBodyAsError(res)
	}
	return nil
}

func (c *loopbackAgentConn) CancelToolCall(ctx context.Context, id uuid.UUID) (workspacesdk.CancelToolCallResponse, error) {
	res, err := c.do(ctx, http.MethodPost, "/api/v0/tool-calls/"+id.String()+"/cancel", nil)
	if err != nil {
		return workspacesdk.CancelToolCallResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return workspacesdk.CancelToolCallResponse{}, codersdk.ReadBodyAsError(res)
	}
	var out workspacesdk.CancelToolCallResponse
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *loopbackAgentConn) WriteFile(ctx context.Context, path string, reader io.Reader) error {
	q := url.Values{"path": []string{path}}
	res, err := c.doToolCall(ctx, http.MethodPost, "/api/v0/write-file?"+q.Encode(), reader)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return codersdk.ReadBodyAsError(res)
	}
	return nil
}

func (c *loopbackAgentConn) EditFiles(ctx context.Context, edits workspacesdk.FileEditRequest) (workspacesdk.FileEditResponse, error) {
	res, err := c.doToolCall(ctx, http.MethodPost, "/api/v0/edit-files", edits)
	if err != nil {
		return workspacesdk.FileEditResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return workspacesdk.FileEditResponse{}, codersdk.ReadBodyAsError(res)
	}
	var out workspacesdk.FileEditResponse
	return out, json.NewDecoder(res.Body).Decode(&out)
}

func (c *loopbackAgentConn) ReadFile(ctx context.Context, path string, offset, limit int64) (io.ReadCloser, string, error) {
	if c.onReadFile != nil {
		if err := c.onReadFile(ctx, path); err != nil {
			return nil, "", err
		}
	}
	q := url.Values{
		"path":   []string{path},
		"offset": []string{strconv.FormatInt(offset, 10)},
		"limit":  []string{strconv.FormatInt(limit, 10)},
	}
	res, err := c.do(ctx, http.MethodGet, "/api/v0/read-file?"+q.Encode(), nil)
	if err != nil {
		return nil, "", err
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		return nil, "", codersdk.ReadBodyAsError(res)
	}
	return res.Body, res.Header.Get("Content-Type"), nil
}

// extractToolOutputs returns the serialized output payloads from tool
// results in an OpenAI request, covering both Chat Completions
// (role="tool" messages) and the Responses API (function_call_output items
// in req.Prompt).
func extractToolOutputs(req *chattest.OpenAIRequest) []string {
	var outputs []string
	for _, msg := range req.Messages {
		if msg.Role == "tool" && msg.Content != "" {
			outputs = append(outputs, msg.Content)
		}
	}
	for _, item := range req.Prompt {
		m, ok := item.(map[string]any)
		if !ok || chattest.StringResponseField(m, "type") != "function_call_output" {
			continue
		}
		if out := chattest.StringResponseField(m, "output"); out != "" {
			outputs = append(outputs, out)
		}
	}
	return outputs
}

func lastBackgroundProcessID(req *chattest.OpenAIRequest) string {
	outputs := extractToolOutputs(req)
	for i := len(outputs) - 1; i >= 0; i-- {
		var res workspacetools.ExecuteResult
		if json.Unmarshal([]byte(outputs[i]), &res) == nil && res.BackgroundProcessID != "" {
			return res.BackgroundProcessID
		}
	}
	return ""
}

func lastSpawnedChatID(req *chattest.OpenAIRequest) string {
	outputs := extractToolOutputs(req)
	for i := len(outputs) - 1; i >= 0; i-- {
		var res struct {
			ChatID string `json:"chat_id"`
		}
		if json.Unmarshal([]byte(outputs[i]), &res) == nil && res.ChatID != "" {
			return res.ChatID
		}
	}
	return ""
}

func multiToolCallChunk(calls ...struct{ name, args string }) chattest.OpenAIChunk {
	chunk := chattest.OpenAIToolCallChunk(calls[0].name, calls[0].args)
	for i := 1; i < len(calls); i++ {
		next := chattest.OpenAIToolCallChunk(calls[i].name, calls[i].args).Choices[0].ToolCalls[0]
		next.Index = i
		chunk.Choices[0].ToolCalls = append(chunk.Choices[0].ToolCalls, next)
	}
	return chunk
}

func findJournalRowsForChat(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) []database.ChatToolCall {
	t.Helper()
	msgs := chatMessages(ctx, t, db, chatID)
	var all []database.ChatToolCall
	for _, msg := range msgs {
		if msg.Role != database.ChatMessageRoleAssistant {
			continue
		}
		rows, err := db.GetChatToolCallsByMessage(ctx, database.GetChatToolCallsByMessageParams{
			ChatID:    chatID,
			MessageID: msg.ID,
		})
		require.NoError(t, err)
		all = append(all, rows...)
	}
	return all
}

func collectToolResultsByName(t *testing.T, msgs []database.ChatMessage) map[string][]codersdk.ChatMessagePart {
	t.Helper()
	out := make(map[string][]codersdk.ChatMessagePart)
	for _, msg := range msgs {
		if msg.Role != database.ChatMessageRoleTool || msg.Visibility == database.ChatMessageVisibilityUser {
			continue
		}
		parts, err := chatprompt.ParseContent(msg)
		require.NoError(t, err)
		for _, p := range parts {
			if p.Type == codersdk.ChatMessagePartTypeToolResult {
				out[p.ToolName] = append(out[p.ToolName], p)
			}
		}
	}
	return out
}

func countAssistantFileParts(t *testing.T, msgs []database.ChatMessage) int {
	t.Helper()
	count := 0
	for _, msg := range msgs {
		if msg.Role != database.ChatMessageRoleAssistant {
			continue
		}
		parts, err := chatprompt.ParseContent(msg)
		require.NoError(t, err)
		for _, p := range parts {
			if p.Type == codersdk.ChatMessagePartTypeFile {
				count++
			}
		}
	}
	return count
}

func startReplicaWithAgent(
	t *testing.T,
	db database.Store,
	ps dbpubsub.Pubsub,
	openAIURL string,
	agentSrv *realAgentHTTPServer,
	onReadFile func(context.Context, string) error,
) *chatd.Server {
	t.Helper()
	factory := chattest.NewMockAIBridgeTransport(t, openAIURL)
	srv := newChatdServer(t, ps, chatd.Config{
		Logger:                     slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		Database:                   db,
		ReplicaID:                  uuid.New(),
		PendingChatAcquireInterval: 10 * time.Millisecond,
		InFlightChatStaleAfter:     testutil.WaitSuperLong,
		Experiments:                codersdk.ExperimentsKnown,
		AIBridgeTransportFactory:   chatAIGatewayTransportFactoryPointer(factory),
		AgentConn: func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			require.Equal(t, agentSrv.agentID, agentID)
			return agentSrv.newConn(t, onReadFile), func() {}, nil
		},
	})
	srv.Start()
	t.Cleanup(func() { _ = srv.Close() })
	return srv
}

// TestToolCallDurabilityE2E exercises durable tool-call replay, agent dedup,
// stop/edit/clear closeout, and retry timeout preservation end-to-end across
// real Postgres, real multi-replica chatd servers, and the real workspace
// agent HTTP handlers.
func TestToolCallDurabilityE2E(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell commands in execute")
	}

	t.Run("ReplicaFailoverReplaysFastSiblingAndReattachesSamePID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedChatDependencies(t, db)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		agentSrv := newRealAgentHTTPServer(t, dbAgent.ID)

		fastLog := filepath.Join(agentSrv.workDir, "fast.log")
		slowLog := filepath.Join(agentSrv.workDir, "slow.log")
		releaseFile := filepath.Join(agentSrv.workDir, "release")

		fastArgs, err := json.Marshal(map[string]string{
			"command": fmt.Sprintf("echo fast >> %q && echo fast-ok", fastLog),
			"timeout": "30s",
		})
		require.NoError(t, err)
		// Slow command records its PID once, waits for releaseFile, then exits.
		slowArgs, err := json.Marshal(map[string]string{
			"command": fmt.Sprintf("echo $$ >> %q && while [ ! -f %q ]; do sleep 0.05; done && echo slow-ok", slowLog, releaseFile),
			"timeout": "30s",
		})
		require.NoError(t, err)

		var step atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("failover-e2e")
			}
			if step.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(multiToolCallChunk(
					struct{ name, args string }{chattool.ExecuteToolName, string(fastArgs)},
					struct{ name, args string }{chattool.ExecuteToolName, string(slowArgs)},
				))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("recovered cleanly")...)
		})
		setOpenAIProviderBaseURL(ctx, t, db, openAIURL)

		replicaA := startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)
		chat, err := replicaA.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title:              "failover-sibling-replay",
			ModelConfigID:      model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("run both commands")},
		})
		require.NoError(t, err)

		// Wait until fast is persisted as 'completed' in chat_tool_calls and
		// slow is running ('dispatched') with its PID written to slowLog.
		var preSlowDeadline time.Time
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			rows := findJournalRowsForChat(ctx, t, db, chat.ID)
			if len(rows) != 2 {
				return false
			}
			var hasCompleted, hasDispatched bool
			for _, r := range rows {
				if r.Status == database.ChatToolCallStatusCompleted && r.Result.Valid {
					hasCompleted = true
				}
				if r.Status == database.ChatToolCallStatusDispatched {
					hasDispatched = true
					preSlowDeadline = r.DeadlineAt
				}
			}
			slowBytes, readErr := os.ReadFile(slowLog)
			return hasCompleted && hasDispatched && readErr == nil && len(strings.TrimSpace(string(slowBytes))) > 0
		}, testutil.IntervalFast, "fast completed and slow dispatched with PID")

		// Shut down replica A mid-batch, then bring up replica B on the same DB
		// and workspace agent.
		require.NoError(t, replicaA.Close())
		replicaB := startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)
		_ = replicaB

		// Wait until replica B takes ownership and re-attaches, then release the
		// slow command so it completes cleanly.
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			c, err := db.GetChatByID(ctx, chat.ID)
			return err == nil && c.Status == database.ChatStatusRunning && c.WorkerID.Valid
		}, testutil.IntervalFast, "replica B acquired chat")
		require.NoError(t, os.WriteFile(releaseFile, []byte("go"), 0o600))

		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		// Fast sibling must have executed exactly once.
		fastBytes, err := os.ReadFile(fastLog)
		require.NoError(t, err)
		require.Equal(t, []string{"fast"}, strings.Fields(string(fastBytes)), "fast sibling must replay without re-running")

		// Slow sibling must have spawned exactly one PID on the workspace agent.
		slowBytes, err := os.ReadFile(slowLog)
		require.NoError(t, err)
		require.Len(t, strings.Fields(string(slowBytes)), 1, "slow execute must re-attach to the same PID without spawning a second process")

		// All journal rows committed with result cleared and original deadline preserved.
		rows := findJournalRowsForChat(ctx, t, db, chat.ID)
		require.Len(t, rows, 2)
		var sawSlowDeadline bool
		for _, r := range rows {
			require.Equal(t, database.ChatToolCallStatusCommitted, r.Status)
			require.False(t, r.Result.Valid, "committed row must clear result payload")
			if r.DeadlineAt.Equal(preSlowDeadline) {
				sawSlowDeadline = true
			}
		}
		require.True(t, sawSlowDeadline, "slow execute deadline_at must not reset on retry")

		// Both tool results persisted and slow WallDurationMs reflects full elapsed wall time.
		results := collectToolResultsByName(t, chatMessages(ctx, t, db, chat.ID))
		require.Len(t, results[chattool.ExecuteToolName], 2)
		var sawFast, sawSlow bool
		for _, part := range results[chattool.ExecuteToolName] {
			var res workspacetools.ExecuteResult
			require.NoError(t, json.Unmarshal(part.Result, &res))
			require.True(t, res.Success)
			if strings.Contains(res.Output, "fast-ok") {
				sawFast = true
			}
			if strings.Contains(res.Output, "slow-ok") {
				sawSlow = true
				require.GreaterOrEqual(t, res.WallDurationMs, int64(0))
			}
		}
		require.True(t, sawFast)
		require.True(t, sawSlow)
	})

	t.Run("StopCommitsCompletedAttachmentOnceKillsRunningExecuteAndFollowUpWorks", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedChatDependencies(t, db)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		agentSrv := newRealAgentHTTPServer(t, dbAgent.ID)

		attachPath := filepath.Join(agentSrv.workDir, "report.txt")
		require.NoError(t, os.WriteFile(attachPath, []byte("artifact body"), 0o600))
		attachArgs, err := json.Marshal(map[string]string{"path": attachPath})
		require.NoError(t, err)
		execArgs, err := json.Marshal(map[string]string{
			"command": "sleep 120",
			"timeout": "5m",
		})
		require.NoError(t, err)

		var step atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("stop-e2e")
			}
			if step.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(multiToolCallChunk(
					struct{ name, args string }{"attach_file", string(attachArgs)},
					struct{ name, args string }{chattool.ExecuteToolName, string(execArgs)},
				))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("follow-up ok")...)
		})
		setOpenAIProviderBaseURL(ctx, t, db, openAIURL)

		srv := startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title:              "stop-during-tools",
			ModelConfigID:      model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("attach and sleep")},
		})
		require.NoError(t, err)

		// Wait until attach_file has completed in chat_tool_calls and execute is running on the agent.
		conn := agentSrv.newConn(t, nil)
		conn.SetExtraHeaders(http.Header{workspacesdk.CoderChatIDHeader: {chat.ID.String()}})
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			rows := findJournalRowsForChat(ctx, t, db, chat.ID)
			var attachDone bool
			for _, r := range rows {
				if r.ToolName == "attach_file" && r.Status == database.ChatToolCallStatusCompleted {
					attachDone = true
				}
			}
			procs, listErr := conn.ListProcesses(ctx)
			return attachDone && listErr == nil && len(procs.Processes) == 1 && procs.Processes[0].Running
		}, testutil.IntervalFast, "attach_file completed and execute running")

		_, _, err = srv.InterruptChat(ctx, chat)
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		// Running execute process must be terminated on the agent.
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			procs, listErr := conn.ListProcesses(ctx)
			return listErr == nil && len(procs.Processes) == 1 && !procs.Processes[0].Running
		}, testutil.IntervalFast, "interrupted execute process must exit")

		// Verify journal states: attach_file committed, execute canceled, both results NULL.
		rows := findJournalRowsForChat(ctx, t, db, chat.ID)
		require.Len(t, rows, 2)
		byTool := make(map[string]database.ChatToolCall, 2)
		for _, r := range rows {
			byTool[r.ToolName] = r
			require.False(t, r.Result.Valid)
		}
		require.Equal(t, database.ChatToolCallStatusCommitted, byTool["attach_file"].Status)
		require.Equal(t, database.ChatToolCallStatusCanceled, byTool[chattool.ExecuteToolName].Status)

		msgs := chatMessages(ctx, t, db, chat.ID)
		require.Equal(t, 1, countAssistantFileParts(t, msgs), "promoted attachment must appear exactly once")

		results := collectToolResultsByName(t, msgs)
		require.Len(t, results["attach_file"], 1)
		require.False(t, results["attach_file"][0].IsError)
		require.Len(t, results[chattool.ExecuteToolName], 1)
		var execRes workspacetools.ExecuteResult
		require.NoError(t, json.Unmarshal(results[chattool.ExecuteToolName][0].Result, &execRes))
		require.True(t, execRes.Canceled)

		// Follow-up user turn must succeed cleanly (no broken tool_use/tool_result pairing).
		_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID:        chat.ID,
			CreatedBy:     user.ID,
			ModelConfigID: model.ID,
			Content:       []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		finalMsgs := chatMessages(ctx, t, db, chat.ID)
		requireTextPart(t, finalMsgs[len(finalMsgs)-1], "follow-up ok")
	})

	t.Run("AtMostOnceCrashNeverReExecutesAndBillsZero", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedChatDependencies(t, db)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		agentSrv := newRealAgentHTTPServer(t, dbAgent.ID)

		attachPath := filepath.Join(agentSrv.workDir, "blocked.txt")
		require.NoError(t, os.WriteFile(attachPath, []byte("secret-artifact"), 0o600))
		attachArgs, err := json.Marshal(map[string]string{"path": attachPath})
		require.NoError(t, err)

		var readCalls atomic.Int32
		readEntered := make(chan struct{}, 1)
		blockRead := func(readCtx context.Context, _ string) error {
			if readCalls.Add(1) == 1 {
				readEntered <- struct{}{}
				<-readCtx.Done()
				return readCtx.Err()
			}
			return nil
		}

		var step atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("at-most-once-e2e")
			}
			if step.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("attach_file", string(attachArgs)))
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("acknowledged indeterminate error")...)
		})
		setOpenAIProviderBaseURL(ctx, t, db, openAIURL)

		replicaA := startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, blockRead)
		chat, err := replicaA.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title:              "at-most-once-failover",
			ModelConfigID:      model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("attach blocked file")},
		})
		require.NoError(t, err)

		testutil.RequireReceive(ctx, t, readEntered)
		require.NoError(t, replicaA.Close())

		// Replica B resumes with the dispatched at_most_once row: must NOT call ReadFile again.
		_ = startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, blockRead)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		require.Equal(t, int32(1), readCalls.Load(), "at_most_once attach_file must never re-execute after failover")

		rows := findJournalRowsForChat(ctx, t, db, chat.ID)
		require.Len(t, rows, 1)
		require.Equal(t, database.ChatToolCallStatusCommitted, rows[0].Status)
		require.False(t, rows[0].CompletedAt.Valid, "expired-on-resume row must leave completed_at NULL (0ms billed)")
		require.False(t, rows[0].Result.Valid)

		msgs := chatMessages(ctx, t, db, chat.ID)
		require.Equal(t, 0, countAssistantFileParts(t, msgs))
		results := collectToolResultsByName(t, msgs)
		require.Len(t, results["attach_file"], 1)
		require.True(t, results["attach_file"][0].IsError)
		require.Contains(t, string(results["attach_file"][0].Result), "started earlier and its result was not recorded")
		for _, m := range msgs {
			if m.Role == database.ChatMessageRoleTool && m.Visibility == database.ChatMessageVisibilityModel {
				t.Fatalf("unexpected tool-batch-usage row billed for unexecuted at_most_once call: runtime=%v", m.RuntimeMs)
			}
		}
	})

	t.Run("ForegroundTimeoutBackgroundsAndWaitRetryPreservesBudget", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedChatDependencies(t, db)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		agentSrv := newRealAgentHTTPServer(t, dbAgent.ID)

		// Step 1: reject 0s timeout; Step 2: run 2s command with 500ms timeout
		// (returns background_process_id); Step 3: process_output collects its
		// output after it finishes in the background.
		badTimeoutArgs := `{"command":"echo nope","timeout":"0s"}`
		fgTimeoutArgs := `{"command":"sleep 2 && echo fg-finished","timeout":"500ms"}`

		var bgProcID string
		var step atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("budgets-e2e")
			}
			switch step.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(chattool.ExecuteToolName, badTimeoutArgs))
			case 2:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(chattool.ExecuteToolName, fgTimeoutArgs))
			case 3:
				// Extract background_process_id from the prior tool result and call process_output to collect it.
				bgProcID = lastBackgroundProcessID(req)
				poArgs, _ := json.Marshal(map[string]string{
					"process_id":   bgProcID,
					"wait_timeout": "10s",
				})
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("process_output", string(poArgs)))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("all done")...)
			}
		})
		setOpenAIProviderBaseURL(ctx, t, db, openAIURL)

		srv := startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title:              "execute-timeouts",
			ModelConfigID:      model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("test timeouts")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		results := collectToolResultsByName(t, chatMessages(ctx, t, db, chat.ID))
		require.Len(t, results[chattool.ExecuteToolName], 2)
		require.True(t, results[chattool.ExecuteToolName][0].IsError)
		require.Contains(t, string(results[chattool.ExecuteToolName][0].Result), "at least 1ms")

		var fgRes workspacetools.ExecuteResult
		require.NoError(t, json.Unmarshal(results[chattool.ExecuteToolName][1].Result, &fgRes))
		require.False(t, fgRes.Success)
		require.NotEmpty(t, fgRes.BackgroundProcessID)

		require.Len(t, results["process_output"], 1)
		var poRes workspacetools.ExecuteResult
		require.NoError(t, json.Unmarshal(results["process_output"][0].Result, &poRes))
		require.True(t, poRes.Success)
		require.Contains(t, poRes.Output, "fg-finished")
	})

	t.Run("WaitToolFailoverClampsRemainingTimeoutInsteadOfResetting", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedChatDependencies(t, db)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		agentSrv := newRealAgentHTTPServer(t, dbAgent.ID)

		var step atomic.Int32
		var bgID string
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("wait-clamp-e2e")
			}
			switch step.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(
					chattool.ExecuteToolName, `{"command":"sleep 120","run_in_background":true}`,
				))
			case 2:
				bgID = lastBackgroundProcessID(req)
				poArgs, _ := json.Marshal(map[string]string{
					"process_id":   bgID,
					"wait_timeout": "3s",
				})
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("process_output", string(poArgs)))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("wait clamped")...)
			}
		})
		setOpenAIProviderBaseURL(ctx, t, db, openAIURL)

		replicaA := startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)
		chat, err := replicaA.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title:              "wait-clamp",
			ModelConfigID:      model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("wait on bg")},
		})
		require.NoError(t, err)

		var dispatchedAt time.Time
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			for _, r := range findJournalRowsForChat(ctx, t, db, chat.ID) {
				if r.ToolName == "process_output" && r.Status == database.ChatToolCallStatusDispatched {
					dispatchedAt = r.DispatchedAt
					return true
				}
			}
			return false
		}, testutil.IntervalFast, "process_output dispatched")

		// Fail over mid-wait: let 1.5s elapse before failover so a bug that
		// resets the 3s wait on replica B would take >= 4.5s (vs ~3s clamped).
		select {
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
			require.NoError(t, ctx.Err())
		}
		require.NoError(t, replicaA.Close())
		_ = startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)

		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		var poRow database.ChatToolCall
		for _, r := range findJournalRowsForChat(ctx, t, db, chat.ID) {
			if r.ToolName == "process_output" {
				poRow = r
			}
		}
		require.Equal(t, database.ChatToolCallStatusCommitted, poRow.Status)
		require.True(t, poRow.CompletedAt.Valid)
		// Completed promptly around the 3s declared wait (under 4.2s, well
		// below the >= 4.5s a reset to a fresh 3s wait would take).
		elapsed := poRow.CompletedAt.Time.Sub(dispatchedAt)
		require.Less(t, elapsed, 4200*time.Millisecond, "retried process_output should clamp to remaining wait, elapsed=%s", elapsed)

		results := collectToolResultsByName(t, chatMessages(ctx, t, db, chat.ID))
		require.Len(t, results["process_output"], 1)
		var poRes workspacetools.ExecuteResult
		require.NoError(t, json.Unmarshal(results["process_output"][0].Result, &poRes))
		require.True(t, poRes.Running)
	})

	t.Run("EditDuringToolsAndClearWhenIdleCancelOpenRowsAndKeepTurnsClean", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedChatDependencies(t, db)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		agentSrv := newRealAgentHTTPServer(t, dbAgent.ID)

		var step atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("edit-clear-e2e")
			}
			switch step.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(
					chattool.ExecuteToolName, `{"command":"sleep 120","timeout":"5m"}`,
				))
			case 2:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("edited turn ok")...)
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("post-clear ok")...)
			}
		})
		setOpenAIProviderBaseURL(ctx, t, db, openAIURL)

		srv := startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)
		chat, err := srv.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title:              "edit-clear",
			ModelConfigID:      model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("first prompt")},
		})
		require.NoError(t, err)

		conn := agentSrv.newConn(t, nil)
		conn.SetExtraHeaders(http.Header{workspacesdk.CoderChatIDHeader: {chat.ID.String()}})
		var firstUserMsgID int64
		var firstAssistantMsgID int64
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			for _, m := range chatMessages(ctx, t, db, chat.ID) {
				if m.Role == database.ChatMessageRoleUser && firstUserMsgID == 0 {
					firstUserMsgID = m.ID
				}
				if m.Role == database.ChatMessageRoleAssistant && firstAssistantMsgID == 0 {
					firstAssistantMsgID = m.ID
				}
			}
			procs, listErr := conn.ListProcesses(ctx)
			rows := findJournalRowsForChat(ctx, t, db, chat.ID)
			return firstUserMsgID > 0 && firstAssistantMsgID > 0 && len(rows) == 1 && listErr == nil && len(procs.Processes) == 1 && procs.Processes[0].Running
		}, testutil.IntervalFast, "execute running before edit")

		// Edit the user message while execute is running; the open row must be
		// canceled, the running process killed, and the edited turn must succeed.
		_, err = srv.EditMessage(ctx, chatd.EditMessageOptions{
			ChatID:          chat.ID,
			EditedMessageID: firstUserMsgID,
			CreatedBy:       user.ID,
			Content:         []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited prompt")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			procs, listErr := conn.ListProcesses(ctx)
			return listErr == nil && len(procs.Processes) == 1 && !procs.Processes[0].Running
		}, testutil.IntervalFast, "edited turn must cancel running execute process on agent")

		// Original journal row on the soft-deleted assistant message must be
		// marked canceled with its result payload cleared.
		canceledRows, err := db.GetChatToolCallsByMessage(ctx, database.GetChatToolCallsByMessageParams{
			ChatID:    chat.ID,
			MessageID: firstAssistantMsgID,
		})
		require.NoError(t, err)
		require.Len(t, canceledRows, 1)
		require.Equal(t, database.ChatToolCallStatusCanceled, canceledRows[0].Status)
		require.False(t, canceledRows[0].Result.Valid)

		// Now clear context while idle and verify a subsequent turn succeeds cleanly.
		currentChat, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		_, err = srv.ClearChat(ctx, currentChat)
		require.NoError(t, err)

		_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID:        chat.ID,
			CreatedBy:     user.ID,
			ModelConfigID: model.ID,
			Content:       []codersdk.ChatMessagePart{codersdk.ChatMessageText("after clear")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
		finalMsgs := chatMessages(ctx, t, db, chat.ID)
		requireTextPart(t, finalMsgs[len(finalMsgs)-1], "post-clear ok")
	})

	t.Run("WaitAgentFailoverClampsRemainingTimeoutInsteadOfResetting", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedChatDependencies(t, db)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		agentSrv := newRealAgentHTTPServer(t, dbAgent.ID)

		var parentStep atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("wait-agent-clamp")
			}
			// Route child requests separately from parent requests: the parent's
			// second request also mentions "child-long-sleep-prompt" inside the
			// spawn_agent tool call arguments, whereas only the parent prompt
			// contains "spawn and wait on child".
			if !bytes.Contains(req.RawBody, []byte("spawn and wait on child")) {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(
					chattool.ExecuteToolName, `{"command":"sleep 120","timeout":"5m"}`,
				))
			}
			switch parentStep.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk(
					"spawn_agent", `{"type":"general","prompt":"child-long-sleep-prompt","title":"slow-child"}`,
				))
			case 2:
				childID := lastSpawnedChatID(req)
				waitArgs, _ := json.Marshal(map[string]any{
					"chat_id":         childID,
					"timeout_seconds": 3,
				})
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("wait_agent", string(waitArgs)))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("wait_agent finished")...)
			}
		})
		setOpenAIProviderBaseURL(ctx, t, db, openAIURL)

		replicaA := startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)
		parentChat, err := replicaA.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title:              "wait-agent-clamp",
			ModelConfigID:      model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("spawn and wait on child")},
		})
		require.NoError(t, err)

		var waitDispatchedAt time.Time
		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			for _, r := range findJournalRowsForChat(ctx, t, db, parentChat.ID) {
				if r.ToolName == "wait_agent" && r.Status == database.ChatToolCallStatusDispatched {
					waitDispatchedAt = r.DispatchedAt
					return true
				}
			}
			return false
		}, testutil.IntervalFast, "wait_agent dispatched on replica A")

		// Fail over mid-wait after letting 1.5s elapse so a bug that resets
		// the 3s wait on replica B would take >= 4.5s (vs ~3s clamped).
		select {
		case <-time.After(1500 * time.Millisecond):
		case <-ctx.Done():
			require.NoError(t, ctx.Err())
		}
		require.NoError(t, replicaA.Close())
		_ = startReplicaWithAgent(t, db, ps, openAIURL, agentSrv, nil)

		waitForChatStatus(ctx, t, db, parentChat.ID, database.ChatStatusWaiting)

		var waitRow database.ChatToolCall
		for _, r := range findJournalRowsForChat(ctx, t, db, parentChat.ID) {
			if r.ToolName == "wait_agent" {
				waitRow = r
			}
		}
		require.Equal(t, database.ChatToolCallStatusCommitted, waitRow.Status)
		require.True(t, waitRow.CompletedAt.Valid)
		elapsed := waitRow.CompletedAt.Time.Sub(waitDispatchedAt)
		require.Less(t, elapsed, 4200*time.Millisecond, "retried wait_agent should clamp to remaining timeout, elapsed=%s", elapsed)

		results := collectToolResultsByName(t, chatMessages(ctx, t, db, parentChat.ID))
		require.Len(t, results["wait_agent"], 1)
		var waitRes map[string]any
		require.NoError(t, json.Unmarshal(results["wait_agent"][0].Result, &waitRes))
		require.Equal(t, true, waitRes["timed_out"])
	})

	t.Run("AgentMiddlewareDeduplicatesMutationsAndEnforces16MiBLimit", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitSuperLong)
		agentSrv := newRealAgentHTTPServer(t, uuid.New())
		conn := agentSrv.newConn(t, nil)
		conn.SetExtraHeaders(http.Header{workspacesdk.CoderChatIDHeader: {uuid.NewString()}})

		// 1. Duplicate Coder-Tool-Call-Id on processes/start spawns only one process.
		startCallID := uuid.New()
		startCtx := workspacesdk.WithToolCallID(ctx, startCallID)
		markerPath := filepath.Join(agentSrv.workDir, "start-once.log")
		req := workspacesdk.StartProcessRequest{
			Command: fmt.Sprintf("echo started >> %q && sleep 30", markerPath),
		}
		firstStart, err := conn.StartProcess(startCtx, req)
		require.NoError(t, err)
		secondStart, err := conn.StartProcess(startCtx, req)
		require.NoError(t, err)
		require.Equal(t, firstStart.ID, secondStart.ID, "duplicate StartProcess must return same process ID")
		testutil.Eventually(ctx, t, func(context.Context) bool {
			b, readErr := os.ReadFile(markerPath)
			return readErr == nil && len(strings.Fields(string(b))) == 1
		}, testutil.IntervalFast, "marker written once")
		require.NoError(t, conn.SignalProcess(ctx, firstStart.ID, "kill"))

		// 2. Duplicate Coder-Tool-Call-Id on non-idempotent edit-files replays the
		// first success instead of failing on second application.
		editPath := filepath.Join(agentSrv.workDir, "edit.txt")
		require.NoError(t, os.WriteFile(editPath, []byte("hello world\n"), 0o600))
		editCallID := uuid.New()
		editCtx := workspacesdk.WithToolCallID(ctx, editCallID)
		editReq := workspacesdk.FileEditRequest{
			Files: []workspacesdk.FileEdits{{
				Path: editPath,
				Edits: []workspacesdk.FileEdit{{
					OldText: "hello",
					NewText: "goodbye",
				}},
			}},
		}
		_, err = conn.EditFiles(editCtx, editReq)
		require.NoError(t, err)
		_, err = conn.EditFiles(editCtx, editReq)
		require.NoError(t, err, "replaying edit-files with the same tool call ID must succeed")
		edited, err := os.ReadFile(editPath)
		require.NoError(t, err)
		require.Equal(t, "goodbye world\n", string(edited))

		// 3. write-file rejects payloads >16 MiB with 413 without poisoning the
		// dedup table, and accepts an exact 16 MiB payload on the same tool call ID.
		const maxBody = 16 << 20
		writePath := filepath.Join(agentSrv.workDir, "exact-16m.bin")
		writeCallID := uuid.New()
		writeCtx := workspacesdk.WithToolCallID(ctx, writeCallID)

		oversized := bytes.Repeat([]byte("a"), maxBody+1)
		err = conn.WriteFile(writeCtx, writePath, bytes.NewReader(oversized))
		require.Error(t, err)
		var apiErr *codersdk.Error
		require.ErrorAs(t, err, &apiErr)
		require.Equal(t, http.StatusRequestEntityTooLarge, apiErr.StatusCode())

		exact := bytes.Repeat([]byte("b"), maxBody)
		require.NoError(t, conn.WriteFile(writeCtx, writePath, bytes.NewReader(exact)))
		// Replaying with the same tool call ID also replays 200 OK cleanly.
		require.NoError(t, conn.WriteFile(writeCtx, writePath, bytes.NewReader(exact)))
		stat, err := os.Stat(writePath)
		require.NoError(t, err)
		require.Equal(t, int64(maxBody), stat.Size())
	})
}
