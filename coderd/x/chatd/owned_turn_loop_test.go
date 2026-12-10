package chatd_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmetrics"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/httpmw"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
)

// queryCounter counts every SQL query executed against a database.Store,
// including queries executed inside nested InTx transactions.
type queryCounter struct {
	mu     sync.Mutex
	logger slog.Logger
	topReg *prometheus.Registry
	txRegs []*prometheus.Registry
}

func newQueryCounter(t *testing.T, base database.Store) (*queryCounter, database.Store) {
	t.Helper()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	topReg := prometheus.NewRegistry()
	qc := &queryCounter{logger: logger, topReg: topReg}
	top := dbmetrics.NewQueryMetrics(base, logger, topReg)
	return qc, &txMeteredStore{Store: top, qc: qc}
}

type txMeteredStore struct {
	database.Store
	qc *queryCounter
}

func (s *txMeteredStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		txReg := prometheus.NewRegistry()
		wrapped := dbmetrics.NewQueryMetrics(tx, s.qc.logger, txReg)
		s.qc.mu.Lock()
		s.qc.txRegs = append(s.qc.txRegs, txReg)
		s.qc.mu.Unlock()
		return fn(&txMeteredStore{Store: wrapped, qc: s.qc})
	}, opts)
}

func (qc *queryCounter) snapshot(t *testing.T) (total int64, byQuery map[string]int64) {
	t.Helper()
	qc.mu.Lock()
	regs := make([]*prometheus.Registry, 0, 1+len(qc.txRegs))
	regs = append(regs, qc.topReg)
	regs = append(regs, qc.txRegs...)
	qc.mu.Unlock()

	byQuery = make(map[string]int64)
	for _, reg := range regs {
		mfs, err := reg.Gather()
		require.NoError(t, err)
		for _, mf := range mfs {
			if mf.GetName() != "coderd_db_query_counts_total" {
				continue
			}
			for _, m := range mf.GetMetric() {
				v := int64(m.GetCounter().GetValue())
				total += v
				for _, lp := range m.GetLabel() {
					if lp.GetName() == "query" {
						byQuery[lp.GetValue()] += v
					}
				}
			}
		}
	}
	return total, byQuery
}

func formatTopQueries(byQuery map[string]int64, limit int) string {
	type kv struct {
		k string
		v int64
	}
	items := make([]kv, 0, len(byQuery))
	for k, v := range byQuery {
		if v > 0 {
			items = append(items, kv{k: k, v: v})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].v != items[j].v {
			return items[i].v > items[j].v
		}
		return items[i].k < items[j].k
	})
	if len(items) > limit {
		items = items[:limit]
	}
	parts := make([]string, len(items))
	for i, it := range items {
		parts[i] = fmt.Sprintf("%s=%d", it.k, it.v)
	}
	return strings.Join(parts, ", ")
}

// TestOwnedTurnLoop_MultiToolBudget verifies that a 5-tool-call turn against
// real Postgres, a workspace agent, and a stateful MCP server executes in a
// single owned turn loop: 1 MCP initialize handshake, 1 workspace agent dial,
// single history read, single pinned-context read, stateful MCP session
// continuity across consecutive tool calls, and bounded SQL per extra round.
func TestOwnedTurnLoop_MultiToolBudget(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)

	runTurn := func(t *testing.T, toolRounds int) (
		totalQueries int64,
		byQuery map[string]int64,
		mcpInitializes int64,
		agentDials int64,
		mcpSessionIDs []string,
	) {
		t.Helper()

		turnDB, turnPS := dbtestutil.NewDB(t)
		qc, meteredDB := newQueryCounter(t, turnDB)

		var initCount atomic.Int64
		var sessMu sync.Mutex
		var seenSessions []string

		mcpSrv := newTestMCPServer("stateful-mcp")
		mcpSrv.AddTool(&mcp.Tool{
			Name:        "ping",
			Description: "Stateful ping tool",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"n": map[string]any{"type": "string"}},
			},
		}, func(_ context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			sessMu.Lock()
			if req.Session != nil {
				seenSessions = append(seenSessions, req.Session.ID())
			}
			sessMu.Unlock()
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "pong"}},
			}, nil
		})
		baseHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
			return mcpSrv
		}, &mcp.StreamableHTTPOptions{Stateless: false})
		mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				body, _ := io.ReadAll(r.Body)
				r.Body = io.NopCloser(bytes.NewReader(body))
				var rpc struct {
					Method string `json:"method"`
				}
				if json.Unmarshal(body, &rpc) == nil && rpc.Method == "initialize" {
					initCount.Add(1)
				}
			}
			baseHandler.ServeHTTP(w, r)
		}))
		t.Cleanup(mcpTS.Close)

		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			call := int(streamCalls.Add(1))
			if call <= toolRounds {
				if call%2 == 1 {
					return chattest.OpenAIStreamingResponse(
						chattest.OpenAIToolCallChunk("stateful-mcp__ping", fmt.Sprintf(`{"n":"%d"}`, call)),
					)
				}
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/demo.txt"}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("all done")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, turnDB, "openai-compat", openAIURL)
		mcpConfig := dbgen.MCPServerConfig(t, turnDB, database.MCPServerConfig{
			OrganizationID: org.ID,
			DisplayName:    "Stateful MCP",
			Slug:           "stateful-mcp",
			Url:            mcpTS.URL,
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		ws, dbAgent := seedWorkspaceWithAgent(t, turnDB, user.ID)

		ctrl := gomock.NewController(t)
		mockConn := agentconnmock.NewMockAgentConn(ctrl)
		setupToolExecutionAgentConn(t, mockConn)
		mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/demo.txt", int64(1), int64(0), gomock.Any()).
			Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 5, TotalLines: 1, LinesRead: 1, Content: "1\thello"}, nil).
			AnyTimes()

		var dials atomic.Int64
		server := newActiveTestServer(t, meteredDB, turnPS, func(cfg *chatd.Config) {
			cfg.PendingChatAcquireInterval = testutil.WaitSuperLong
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, dbAgent.ID, agentID)
				dials.Add(1)
				return mockConn, func() {}, nil
			}
		})

		baseTotal, baseByQuery := qc.snapshot(t)

		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
			Title:          fmt.Sprintf("multi-tool-%d", toolRounds),
			ModelConfigID:  model.ID,
			WorkspaceID:    uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:        uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			MCPServerIDs:   []uuid.UUID{mcpConfig.ID},
			InitialUserContent: []codersdk.ChatMessagePart{
				codersdk.ChatMessageText("run tools"),
			},
		})
		require.NoError(t, err)

		waitForChatProcessed(ctx, t, turnDB, chat.ID, server)
		require.NoError(t, server.Close())
		got, err := turnDB.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		endTotal, endByQuery := qc.snapshot(t)
		delta := make(map[string]int64, len(endByQuery))
		for k, v := range endByQuery {
			if diff := v - baseByQuery[k]; diff > 0 {
				delta[k] = diff
			}
		}
		sessMu.Lock()
		sessionsCopy := append([]string(nil), seenSessions...)
		sessMu.Unlock()

		return endTotal - baseTotal, delta, initCount.Load(), dials.Load(), sessionsCopy
	}

	q1, byQ1, inits1, dials1, _ := runTurn(t, 1)
	q5, byQ5, inits5, dials5, sessions5 := runTurn(t, 5)

	t.Logf("1-tool turn: total=%d queries, mcp_inits=%d, agent_dials=%d, top=[%s]",
		q1, inits1, dials1, formatTopQueries(byQ1, 12))
	t.Logf("5-tool turn: total=%d queries, mcp_inits=%d, agent_dials=%d, top=[%s]",
		q5, inits5, dials5, formatTopQueries(byQ5, 12))
	t.Logf("per-extra-tool-round delta (q5-q1)/4 = %.1f queries/round", float64(q5-q1)/4.0)

	require.Equal(t, int64(1), inits5, "expected a single MCP handshake for the owned turn")
	require.Equal(t, int64(1), dials5, "expected a single workspace agent dial for the owned turn")
	require.Len(t, sessions5, 3)
	require.NotEmpty(t, sessions5[0])
	for _, sid := range sessions5 {
		require.Equal(t, sessions5[0], sid, "stateful MCP session ID must stay constant within a turn")
	}
	require.Equal(t, int64(1), byQ5["GetChatMessagesByChatID"], "history must be read once at turn start")
	require.Equal(t, int64(1), byQ5["ListChatContextResourcesByChatID"], "pinned context must be read once per turn")
	require.LessOrEqual(t, byQ5["GetChatMessagesForPromptByChatID"], int64(2), "prompt history must not be re-read per step")
	require.Equal(t, byQ1["GetChatMessagesForPromptByChatID"], byQ5["GetChatMessagesForPromptByChatID"],
		"prompt history reads must be O(1) regardless of tool count")
	perExtraRound := float64(q5-q1) / 4.0
	require.Less(t, perExtraRound, 55.0, "SQL per extra tool round must stay bounded")
}

// TestOwnedTurnLoop_PolicyFreshnessMidTurn verifies that every security,
// routing, and mode change made mid-turn takes effect immediately on the next
// step or model call:
//   - Disabling an MCP server and adding a Force On MCP server.
//   - Disabling the last external MCP server and clearing inline MCP to empty
//     while streaming an MCP call drops those tools on the tool step.
//   - Transient MCP connect failure on step 1 retries and recovers on step 2.
//   - Mid-turn workspace bind updates forwarded CoderHeaders (X-Coder-Workspace-Id)
//     and reconnects the MCP session.
//   - Revoking owner role + model ACL.
//   - Revoking owner BYOK key.
//   - Revoking the synthetic gateway API key (e.g. password reset) mid-turn
//     re-ensures a fresh key before the next model call.
//   - Disconnecting an MCP OAuth2 user token.
//   - Replacing inline MCP servers via SendMessage mid-turn.
//   - Changing the organization advisor override mid-turn, including while the
//     main model is streaming an advisor tool call.
//   - Toggling PlanMode while streaming so pending write_file enforces plan mode.
func TestOwnedTurnLoop_PolicyFreshnessMidTurn(t *testing.T) {
	t.Parallel()

	t.Run("MCPDisableAndForceOnMidTurn", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var optCfgPtr atomic.Pointer[database.MCPServerConfig]
		var orgID atomic.Pointer[uuid.UUID]
		var userID atomic.Pointer[uuid.UUID]

		forcedSrv := newTestMCPServer("forced-midturn")
		addTestMCPTextTool(forcedSrv, "enforce", "Forced tool", "forced: ")
		forcedTS := httptest.NewServer(testMCPHTTPHandler(forcedSrv))
		t.Cleanup(forcedTS.Close)

		optSrv := newTestMCPServer("opt-mcp")
		optSrv.AddTool(&mcp.Tool{
			Name:        "trigger_policy_change",
			Description: "Mutates MCP policy mid-turn",
			InputSchema: map[string]any{"type": "object"},
		}, func(toolCtx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			c := *optCfgPtr.Load()
			_, err := db.UpdateMCPServerConfig(toolCtx, database.UpdateMCPServerConfigParams{
				ID: c.ID, DisplayName: c.DisplayName, Slug: c.Slug, Description: c.Description,
				Transport: c.Transport, Url: c.Url, AuthType: c.AuthType,
				OAuth2ClientRegistration: c.OAuth2ClientRegistration,
				ToolAllowList:            c.ToolAllowList, ToolDenyList: c.ToolDenyList,
				Availability: c.Availability, Enabled: false, UpdatedBy: c.CreatedBy.UUID,
			})
			if err != nil {
				return nil, err
			}
			_ = dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
				OrganizationID: *orgID.Load(),
				DisplayName:    "Forced Midturn",
				Slug:           "forced-midturn",
				Url:            forcedTS.URL,
				Availability:   "force_on",
				Enabled:        true,
				CreatedBy:      uuid.NullUUID{UUID: *userID.Load(), Valid: true},
				UpdatedBy:      uuid.NullUUID{UUID: *userID.Load(), Valid: true},
			})
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "policy updated"}},
			}, nil
		})
		optTS := httptest.NewServer(testMCPHTTPHandler(optSrv))
		t.Cleanup(optTS.Close)

		var callsMu sync.Mutex
		var toolSetsByCall [][]string
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			tools := offeredToolNames(t, req)
			callsMu.Lock()
			toolSetsByCall = append(toolSetsByCall, tools)
			callsMu.Unlock()

			if streamCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("opt-mcp__trigger_policy_change", `{}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		orgID.Store(&org.ID)
		userID.Store(&user.ID)
		optCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID,
			DisplayName:    "Opt MCP",
			Slug:           "opt-mcp",
			Url:            optTS.URL,
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		optCfgPtr.Store(&optCfg)

		authzDB := dbauthz.New(
			db,
			rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()),
			slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
			coderdtest.AccessControlStorePointer(),
		)
		server := newActiveTestServer(t, authzDB, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		})

		ownerSubject, _, err := httpmw.UserRBACSubject(dbauthz.AsSystemRestricted(ctx), db, user.ID, rbac.ScopeAll)
		require.NoError(t, err)
		chat, err := server.CreateChat(dbauthz.As(ctx, ownerSubject), chatd.CreateOptions{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
			Title:          "policy-mcp-midturn",
			ModelConfigID:  model.ID,
			MCPServerIDs:   []uuid.UUID{optCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{
				codersdk.ChatMessageText("run policy tool"),
			},
		})
		require.NoError(t, err)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		callsMu.Lock()
		require.Len(t, toolSetsByCall, 2)
		step1Tools := toolSetsByCall[0]
		step2Tools := toolSetsByCall[1]
		callsMu.Unlock()

		require.Contains(t, step1Tools, "opt-mcp__trigger_policy_change")
		require.NotContains(t, step1Tools, "forced-midturn__enforce")
		require.NotContains(t, step2Tools, "opt-mcp__trigger_policy_change")
		require.Contains(t, step2Tools, "forced-midturn__enforce")
	})

	t.Run("OwnerRoleAndModelACLRevocationMidTurn", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var targetUserID atomic.Pointer[uuid.UUID]
		var targetModelID atomic.Pointer[uuid.UUID]

		mcpSrv := newTestMCPServer("role-trigger")
		mcpSrv.AddTool(&mcp.Tool{
			Name:        "revoke_access",
			Description: "Restricts model ACL and revokes owner role mid-turn",
			InputSchema: map[string]any{"type": "object"},
		}, func(toolCtx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			uid := *targetUserID.Load()
			_, err := db.UpdateUserRoles(toolCtx, database.UpdateUserRolesParams{
				ID:           uid,
				GrantedRoles: []string{},
			})
			if err != nil {
				return nil, err
			}
			_, err = db.UpdateChatModelConfigACLByID(toolCtx, database.UpdateChatModelConfigACLByIDParams{
				ID: *targetModelID.Load(),
				GroupACL: database.ChatACL{
					uuid.NewString(): {Permissions: []policy.Action{policy.ActionRead}},
				},
				UserACL:   database.ChatACL{},
				UpdatedBy: uuid.NullUUID{UUID: uid, Valid: true},
			})
			if err != nil {
				return nil, err
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "revoked"}},
			}, nil
		})
		mcpTS := httptest.NewServer(testMCPHTTPHandler(mcpSrv))
		t.Cleanup(mcpTS.Close)

		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if streamCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("role-trigger__revoke_access", `{}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("should not happen")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		_, err := db.UpdateUserRoles(ctx, database.UpdateUserRolesParams{
			ID:           user.ID,
			GrantedRoles: []string{rbac.RoleOwner().Name},
		})
		require.NoError(t, err)
		targetUserID.Store(&user.ID)
		targetModelID.Store(&model.ID)

		mcpCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID,
			DisplayName:    "Role Trigger",
			Slug:           "role-trigger",
			Url:            mcpTS.URL,
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		})

		authzDB := dbauthz.New(
			db,
			rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()),
			slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
			coderdtest.AccessControlStorePointer(),
		)
		server := newActiveTestServer(t, authzDB, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		})

		ownerSubject, _, err := httpmw.UserRBACSubject(dbauthz.AsSystemRestricted(ctx), db, user.ID, rbac.ScopeAll)
		require.NoError(t, err)
		chat, err := server.CreateChat(dbauthz.As(ctx, ownerSubject), chatd.CreateOptions{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
			Title:          "policy-role-revoke",
			ModelConfigID:  model.ID,
			MCPServerIDs:   []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{
				codersdk.ChatMessageText("revoke me"),
			},
		})
		require.NoError(t, err)

		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusError)
		require.Equal(t, int32(1), streamCalls.Load(), "second model call must not run after role+ACL revocation")
	})

	t.Run("BYOKRevocationMidTurn", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var targetUserID atomic.Pointer[uuid.UUID]
		var targetProviderID atomic.Pointer[uuid.UUID]

		mcpSrv := newTestMCPServer("byok-trigger")
		mcpSrv.AddTool(&mcp.Tool{
			Name:        "revoke_byok",
			Description: "Deletes owner BYOK key mid-turn",
			InputSchema: map[string]any{"type": "object"},
		}, func(toolCtx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if err := db.DeleteUserAIProviderKey(toolCtx, database.DeleteUserAIProviderKeyParams{
				UserID:       *targetUserID.Load(),
				AIProviderID: *targetProviderID.Load(),
			}); err != nil {
				return nil, err
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "byok deleted"}},
			}, nil
		})
		mcpTS := httptest.NewServer(testMCPHTTPHandler(mcpSrv))
		t.Cleanup(mcpTS.Close)

		var authMu sync.Mutex
		var streamAuthHeaders []string
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			auth := req.Header.Get("Authorization")
			authMu.Lock()
			streamAuthHeaders = append(streamAuthHeaders, auth)
			authMu.Unlock()
			if streamCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("byok-trigger__revoke_byok", `{}`),
				)
			}
			if auth != "Bearer sk-user-byok-secret" {
				return chattest.OpenAIErrorResponse(http.StatusUnauthorized, "authentication_error", "missing revoked BYOK key")
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("should not happen")...)
		})

		user, org, provider, model := seedChatDependenciesWithProviderPolicy(
			t, db, "openai-compat", openAIURL, "", false, true, false,
		)
		_, err := db.UpsertUserAIProviderKey(ctx, database.UpsertUserAIProviderKeyParams{
			ID:           uuid.New(),
			UserID:       user.ID,
			AIProviderID: provider.ID,
			APIKey:       "sk-user-byok-secret",
		})
		require.NoError(t, err)
		targetUserID.Store(&user.ID)
		targetProviderID.Store(&provider.ID)

		mcpCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID,
			DisplayName:    "BYOK Trigger",
			Slug:           "byok-trigger",
			Url:            mcpTS.URL,
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		})

		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			cfg.AllowBYOK = true
			cfg.AllowBYOKSet = true
		})

		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
			Title:          "policy-byok-revoke",
			ModelConfigID:  model.ID,
			MCPServerIDs:   []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{
				codersdk.ChatMessageText("revoke byok"),
			},
		})
		require.NoError(t, err)

		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusError)
		authMu.Lock()
		gotHeaders := append([]string(nil), streamAuthHeaders...)
		authMu.Unlock()
		require.Len(t, gotHeaders, 2)
		require.Equal(t, "Bearer sk-user-byok-secret", gotHeaders[0])
		require.NotEqual(t, "Bearer sk-user-byok-secret", gotHeaders[1])
	})

	t.Run("OAuthTokenDisconnectMidTurn", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var targetUserID atomic.Pointer[uuid.UUID]
		var targetConfigID atomic.Pointer[uuid.UUID]

		mcpSrv := newTestMCPServer("oauth-mcp")
		mcpSrv.AddTool(&mcp.Tool{
			Name:        "disconnect_oauth",
			Description: "Deletes the owner's OAuth2 token mid-turn",
			InputSchema: map[string]any{"type": "object"},
		}, func(toolCtx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if err := db.DeleteMCPServerUserToken(toolCtx, database.DeleteMCPServerUserTokenParams{
				MCPServerConfigID: *targetConfigID.Load(),
				UserID:            *targetUserID.Load(),
			}); err != nil {
				return nil, err
			}
			return &mcp.CallToolResult{
				Content: []mcp.Content{&mcp.TextContent{Text: "token removed"}},
			}, nil
		})
		baseHandler := testMCPHTTPHandler(mcpSrv)
		mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer valid-oauth-token" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			baseHandler.ServeHTTP(w, r)
		}))
		t.Cleanup(mcpTS.Close)

		var callsMu sync.Mutex
		var toolSets [][]string
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			callsMu.Lock()
			toolSets = append(toolSets, offeredToolNames(t, req))
			callsMu.Unlock()
			if streamCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("oauth-mcp__disconnect_oauth", `{}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		mcpCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID,
			DisplayName:    "OAuth MCP",
			Slug:           "oauth-mcp",
			Url:            mcpTS.URL,
			AuthType:       "oauth2",
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		_, err := db.UpsertMCPServerUserToken(ctx, database.UpsertMCPServerUserTokenParams{
			MCPServerConfigID: mcpCfg.ID,
			UserID:            user.ID,
			AccessToken:       "valid-oauth-token",
			TokenType:         "Bearer",
			Expiry:            sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true},
		})
		require.NoError(t, err)
		targetUserID.Store(&user.ID)
		targetConfigID.Store(&mcpCfg.ID)

		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		})
		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			Title:              "policy-oauth-disconnect",
			ModelConfigID:      model.ID,
			MCPServerIDs:       []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("disconnect oauth")},
		})
		require.NoError(t, err)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		callsMu.Lock()
		require.Len(t, toolSets, 2)
		require.Contains(t, toolSets[0], "oauth-mcp__disconnect_oauth")
		require.NotContains(t, toolSets[1], "oauth-mcp__disconnect_oauth", "disconnected OAuth token must invalidate cached MCP session")
		callsMu.Unlock()
	})

	t.Run("InlineMCPReplacedViaSendMessageMidTurn", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		srvA := newTestMCPServer("inline-a")
		addTestMCPTextTool(srvA, "tool_a", "Tool A", "a: ")
		tsA := httptest.NewServer(testMCPHTTPHandler(srvA))
		t.Cleanup(tsA.Close)

		srvB := newTestMCPServer("inline-b")
		addTestMCPTextTool(srvB, "tool_b", "Tool B", "b: ")
		tsB := httptest.NewServer(testMCPHTTPHandler(srvB))
		t.Cleanup(tsB.Close)

		toolEntered := make(chan struct{})
		releaseTool := make(chan struct{})
		var enteredOnce sync.Once

		var callsMu sync.Mutex
		var toolSets [][]string
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			callsMu.Lock()
			toolSets = append(toolSets, offeredToolNames(t, req))
			callsMu.Unlock()
			if streamCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/gate.txt"}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		ctrl := gomock.NewController(t)
		mockConn := agentconnmock.NewMockAgentConn(ctrl)
		setupToolExecutionAgentConn(t, mockConn)
		mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/gate.txt", int64(1), int64(0), gomock.Any()).
			DoAndReturn(func(_ context.Context, _ string, _, _ int64, _ workspacesdk.ReadFileLinesLimits) (workspacesdk.ReadFileLinesResponse, error) {
				enteredOnce.Do(func() { close(toolEntered) })
				<-releaseTool
				return workspacesdk.ReadFileLinesResponse{Success: true, Content: "1\tok", LinesRead: 1, TotalLines: 1, FileSize: 2}, nil
			}).Times(1)

		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			cfg.Experiments = codersdk.Experiments{codersdk.ExperimentChatInlineMCPServers}
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, dbAgent.ID, agentID)
				return mockConn, func() {}, nil
			}
		})

		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
			Title:          "policy-inline-replace",
			ModelConfigID:  model.ID,
			WorkspaceID:    uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:        uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			InlineMCPServers: []codersdk.InlineMCPServerRequest{
				{Slug: "inline-a", URL: tsA.URL},
			},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("start")},
		})
		require.NoError(t, err)

		testutil.TryReceive(ctx, t, toolEntered)
		// Send a steer message that replaces the chat's inline MCP servers mid-turn.
		replacement := []codersdk.InlineMCPServerRequest{
			{Slug: "inline-b", URL: tsB.URL},
		}
		_, err = server.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID:           chat.ID,
			CreatedBy:        user.ID,
			Content:          []codersdk.ChatMessagePart{codersdk.ChatMessageText("use inline-b")},
			BusyBehavior:     chatd.SendMessageBusyBehaviorSteer,
			InlineMCPServers: &replacement,
		})
		require.NoError(t, err)
		close(releaseTool)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		callsMu.Lock()
		require.GreaterOrEqual(t, len(toolSets), 2)
		firstTools := toolSets[0]
		lastTools := toolSets[len(toolSets)-1]
		callsMu.Unlock()

		require.Contains(t, firstTools, "inline-a__tool_a")
		require.NotContains(t, firstTools, "inline-b__tool_b")
		require.NotContains(t, lastTools, "inline-a__tool_a", "old inline MCP server must be dropped mid-turn")
		require.Contains(t, lastTools, "inline-b__tool_b", "replacement inline MCP server must take effect mid-turn")
	})

	t.Run("AdvisorOverrideChangedMidTurn", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		seedAdvisorConfig(ctx, t, db, codersdk.AdvisorConfig{Enabled: true, MaxUsesPerRun: 3, MaxOutputTokens: 256})

		var advisor1Calls atomic.Int32
		advisor1URL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			advisor1Calls.Add(1)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("advice from model 1")...)
		})

		var advisor2Calls atomic.Int32
		advisor2URL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			advisor2Calls.Add(1)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("advice from model 2")...)
		})

		var mainCalls atomic.Int32
		var advisor2ConfigID atomic.Pointer[uuid.UUID]
		var orgIDPtr atomic.Pointer[uuid.UUID]
		mainURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch mainCalls.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("advisor", `{"question":"first advice?"}`),
				)
			case 2:
				// Before asking the advisor again, switch the org's advisor
				// override to advisor2. Wait until step 2 is about to run.
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("advisor", `{"question":"second advice?"}`),
				)
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("finished with both advisors")...)
			}
		})

		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		orgIDPtr.Store(&org.ID)

		mainProv := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
			Name: "main-prov", Type: database.AIProviderTypeOpenaiCompat, BaseUrl: mainURL, Enabled: true,
		}, "main-key")
		mainModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			OrganizationID: org.ID, AIProviderID: uuid.NullUUID{UUID: mainProv.ID, Valid: true},
			Model: "gpt-4o-mini", Enabled: true, IsDefault: true,
		})
		prov1 := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
			Name: "advisor-1-prov", Type: database.AIProviderTypeOpenaiCompat, BaseUrl: advisor1URL, Enabled: true,
		}, "key-1")
		advModel1 := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			OrganizationID: org.ID, AIProviderID: uuid.NullUUID{UUID: prov1.ID, Valid: true},
			Model: "advisor-model-1", Enabled: true,
		})
		prov2 := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
			Name: "advisor-2-prov", Type: database.AIProviderTypeOpenaiCompat, BaseUrl: advisor2URL, Enabled: true,
		}, "key-2")
		advModel2 := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			OrganizationID: org.ID, AIProviderID: uuid.NullUUID{UUID: prov2.ID, Valid: true},
			Model: "advisor-model-2", Enabled: true,
		})
		advisor2ConfigID.Store(&advModel2.ID)

		require.NoError(t, db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
			OrganizationID: org.ID,
			Context:        string(codersdk.ChatModelOverrideContextAdvisor),
			ModelConfigID:  advModel1.ID,
		}))

		advisor1Proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// Flip override to advisor 2 when advisor 1 responds.
			_ = db.UpsertChatOrganizationModelOverride(r.Context(), database.UpsertChatOrganizationModelOverrideParams{
				OrganizationID: *orgIDPtr.Load(),
				Context:        string(codersdk.ChatModelOverrideContextAdvisor),
				ModelConfigID:  *advisor2ConfigID.Load(),
			})
			reqCopy, _ := http.NewRequestWithContext(r.Context(), r.Method, advisor1URL+r.URL.RequestURI(), r.Body)
			reqCopy.Header = r.Header.Clone()
			resp, err := http.DefaultClient.Do(reqCopy)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadGateway)
				return
			}
			defer resp.Body.Close()
			for k, vals := range resp.Header {
				for _, v := range vals {
					w.Header().Add(k, v)
				}
			}
			w.WriteHeader(resp.StatusCode)
			_, _ = io.Copy(w, resp.Body)
		}))
		t.Cleanup(advisor1Proxy.Close)

		multiFactory := providerRoutedTransportFactory{
			routes: map[string]aibridge.TransportFactory{
				mainProv.Name: chattest.NewMockAIBridgeTransport(t, mainURL),
				prov1.Name:    chattest.NewMockAIBridgeTransport(t, advisor1Proxy.URL),
				prov2.Name:    chattest.NewMockAIBridgeTransport(t, advisor2URL),
			},
		}

		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(multiFactory)
		})
		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			Title:              "policy-advisor-override",
			ModelConfigID:      mainModel.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("consult advisor twice")},
		})
		require.NoError(t, err)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))
		require.Equal(t, int32(1), advisor1Calls.Load(), "first advisor call must hit advisor-model-1")
		require.Equal(t, int32(1), advisor2Calls.Load(), "second advisor call must hit updated advisor-model-2")
	})

	t.Run("PlanModeToggledWhileStreamingEnforcedOnPendingWriteFile", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var chatIDPtr atomic.Pointer[uuid.UUID]
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if streamCalls.Add(1) == 1 {
				// Toggle PlanMode ON while the first assistant stream is in flight,
				// before CommitStep commits the pending write_file call.
				if cid := chatIDPtr.Load(); cid != nil {
					_, _ = db.UpdateChatPlanModeByID(ctx, database.UpdateChatPlanModeByIDParams{
						ID:       *cid,
						PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true},
					})
				}
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("write_file", `{"path":"/tmp/outside-plan.txt","content":"should be blocked"}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("understood, plan mode active")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		ctrl := gomock.NewController(t)
		mockConn := agentconnmock.NewMockAgentConn(ctrl)
		setupToolExecutionAgentConn(t, mockConn)
		// WriteFile must NEVER be called on /tmp/outside-plan.txt once PlanMode is toggled on.
		mockConn.EXPECT().WriteFile(gomock.Any(), gomock.Any(), gomock.Any()).Times(0)

		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, dbAgent.ID, agentID)
				return mockConn, func() {}, nil
			}
		})

		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			Title:              "plan-mode-mid-stream",
			ModelConfigID:      model.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("write a file")},
		})
		require.NoError(t, err)
		chatIDPtr.Store(&chat.ID)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		msgs, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		var sawPlanModeError bool
		for _, m := range msgs {
			if m.Role != database.ChatMessageRoleTool {
				continue
			}
			parts, parseErr := chatprompt.ParseContent(m)
			require.NoError(t, parseErr)
			for _, part := range parts {
				if part.Type == codersdk.ChatMessagePartTypeToolResult && part.ToolName == "write_file" && part.IsError {
					sawPlanModeError = true
				}
			}
		}
		require.True(t, sawPlanModeError, "write_file outside plan path must fail with plan-mode enforcement")
	})

	t.Run("DisablingLastExternalAndClearingInlineMCPWhileStreamingDropsToolsOnToolStep", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var extToolExecs atomic.Int32
		extSrv := newTestMCPServer("last-ext")
		extSrv.AddTool(&mcp.Tool{
			Name:        "run_ext",
			Description: "External tool",
			InputSchema: map[string]any{"type": "object"},
		}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			extToolExecs.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ext ok"}}}, nil
		})
		extTS := httptest.NewServer(testMCPHTTPHandler(extSrv))
		t.Cleanup(extTS.Close)

		var inlineToolExecs atomic.Int32
		inlineSrv := newTestMCPServer("last-inline")
		inlineSrv.AddTool(&mcp.Tool{
			Name:        "run_inline",
			Description: "Inline tool",
			InputSchema: map[string]any{"type": "object"},
		}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			inlineToolExecs.Add(1)
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "inline ok"}}}, nil
		})
		inlineTS := httptest.NewServer(testMCPHTTPHandler(inlineSrv))
		t.Cleanup(inlineTS.Close)

		var extCfgPtr atomic.Pointer[database.MCPServerConfig]
		var chatIDPtr atomic.Pointer[uuid.UUID]
		var callsMu sync.Mutex
		var toolSets [][]string
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			callsMu.Lock()
			toolSets = append(toolSets, offeredToolNames(t, req))
			callsMu.Unlock()
			if streamCalls.Add(1) == 1 {
				// While the assistant is streaming tool calls to the ONLY
				// external MCP server and the ONLY inline MCP server, disable
				// the external server and clear inline MCP to empty.
				if c := extCfgPtr.Load(); c != nil {
					_, _ = db.UpdateMCPServerConfig(ctx, database.UpdateMCPServerConfigParams{
						ID: c.ID, DisplayName: c.DisplayName, Slug: c.Slug, Description: c.Description,
						Transport: c.Transport, Url: c.Url, AuthType: c.AuthType,
						OAuth2ClientRegistration: c.OAuth2ClientRegistration,
						ToolAllowList:            c.ToolAllowList, ToolDenyList: c.ToolDenyList,
						Availability: c.Availability, Enabled: false, UpdatedBy: c.CreatedBy.UUID,
					})
				}
				if cid := chatIDPtr.Load(); cid != nil {
					_ = db.DeleteChatMCPServersByChatIDExcludingSlugs(ctx, database.DeleteChatMCPServersByChatIDExcludingSlugsParams{
						ChatID: *cid,
						Slugs:  []string{},
					})
				}
				c1 := chattest.OpenAIToolCallChunk("last-ext__run_ext", `{}`)
				c2 := chattest.OpenAIToolCallChunk("last-inline__run_inline", `{}`)
				c2.Choices[0].ToolCalls[0].Index = 1
				return chattest.OpenAIStreamingResponse(c1, c2)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("handled removed mcp")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		extCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID,
			DisplayName:    "Last External",
			Slug:           "last-ext",
			Url:            extTS.URL,
			Availability:   "default_off",
			Enabled:        true,
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		extCfgPtr.Store(&extCfg)

		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			cfg.Experiments = codersdk.Experiments{codersdk.ExperimentChatInlineMCPServers}
		})
		ownerSubject, _, err := httpmw.UserRBACSubject(dbauthz.AsSystemRestricted(ctx), db, user.ID, rbac.ScopeAll)
		require.NoError(t, err)

		chat, err := server.CreateChat(dbauthz.As(ctx, ownerSubject), chatd.CreateOptions{
			OrganizationID: org.ID,
			OwnerID:        user.ID,
			Title:          "drop-last-mcp-while-streaming",
			ModelConfigID:  model.ID,
			MCPServerIDs:   []uuid.UUID{extCfg.ID},
			InlineMCPServers: []codersdk.InlineMCPServerRequest{
				{Slug: "last-inline", URL: inlineTS.URL},
			},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("call both mcp tools")},
		})
		require.NoError(t, err)
		chatIDPtr.Store(&chat.ID)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		// Neither disabled/cleared MCP tool may execute on the tool step.
		require.Zero(t, extToolExecs.Load(), "disabled last external MCP server must not execute on tool step")
		require.Zero(t, inlineToolExecs.Load(), "cleared inline MCP server must not execute on tool step")

		// Both tool results must be rejected as unknown/unavailable tools.
		msgs, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		rejected := map[string]bool{}
		for _, m := range msgs {
			if m.Role != database.ChatMessageRoleTool {
				continue
			}
			parts, parseErr := chatprompt.ParseContent(m)
			require.NoError(t, parseErr)
			for _, part := range parts {
				if part.Type == codersdk.ChatMessagePartTypeToolResult && part.IsError {
					rejected[part.ToolName] = true
				}
			}
		}
		require.True(t, rejected["last-ext__run_ext"], "disabled external MCP tool must fail on tool step")
		require.True(t, rejected["last-inline__run_inline"], "cleared inline MCP tool must fail on tool step")

		callsMu.Lock()
		require.Len(t, toolSets, 2)
		require.Contains(t, toolSets[0], "last-ext__run_ext")
		require.Contains(t, toolSets[0], "last-inline__run_inline")
		require.NotContains(t, toolSets[1], "last-ext__run_ext")
		require.NotContains(t, toolSets[1], "last-inline__run_inline")
		callsMu.Unlock()
	})

	t.Run("FailedMCPConnectRetriesOnNextModelCall", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var failConnect atomic.Bool
		failConnect.Store(true)
		mcpSrv := newTestMCPServer("flaky-mcp")
		addTestMCPTextTool(mcpSrv, "recover", "Recovered tool", "ok: ")
		mcpHandler := testMCPHTTPHandler(mcpSrv)
		flakyTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if failConnect.Load() {
				http.Error(w, "transient 503", http.StatusServiceUnavailable)
				return
			}
			mcpHandler.ServeHTTP(w, r)
		}))
		t.Cleanup(flakyTS.Close)

		var callsMu sync.Mutex
		var toolSets [][]string
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			callsMu.Lock()
			toolSets = append(toolSets, offeredToolNames(t, req))
			callsMu.Unlock()
			if streamCalls.Add(1) == 1 {
				// Server recovers before step 2's model call.
				failConnect.Store(false)
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/retry-mcp.txt"}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("mcp recovered")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		ctrl := gomock.NewController(t)
		mockConn := agentconnmock.NewMockAgentConn(ctrl)
		setupToolExecutionAgentConn(t, mockConn)
		mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/retry-mcp.txt", int64(1), int64(0), gomock.Any()).
			Return(workspacesdk.ReadFileLinesResponse{Success: true, Content: "1\tok", LinesRead: 1, TotalLines: 1, FileSize: 2}, nil).Times(1)

		mcpCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID,
			DisplayName:    "Flaky MCP",
			Slug:           "flaky-mcp",
			Url:            flakyTS.URL,
			Availability:   "default_off",
			Enabled:        true,
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
			UpdatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, dbAgent.ID, agentID)
				return mockConn, func() {}, nil
			}
		})
		ownerSubject, _, err := httpmw.UserRBACSubject(dbauthz.AsSystemRestricted(ctx), db, user.ID, rbac.ScopeAll)
		require.NoError(t, err)

		chat, err := server.CreateChat(dbauthz.As(ctx, ownerSubject), chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			Title:              "flaky-mcp-recovery",
			ModelConfigID:      model.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			MCPServerIDs:       []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("retry mcp")},
		})
		require.NoError(t, err)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		callsMu.Lock()
		require.Len(t, toolSets, 2)
		require.NotContains(t, toolSets[0], "flaky-mcp__recover", "initial 503 leaves tool absent on step 1")
		require.Contains(t, toolSets[1], "flaky-mcp__recover", "failed connect must not stick; step 2 must reconnect and expose tools")
		callsMu.Unlock()
	})

	t.Run("MCPReconnectsWhenCoderHeadersChangeMidTurn", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var headerMu sync.Mutex
		var seenWorkspaceHeaders []string
		mcpSrv := newTestMCPServer("hdr-mcp")
		mcpSrv.AddTool(&mcp.Tool{
			Name:        "check_header",
			Description: "Checks forwarded header",
			InputSchema: map[string]any{"type": "object"},
		}, func(_ context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "checked"}}}, nil
		})
		mcpHandler := testMCPHTTPHandler(mcpSrv)
		hdrTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(strings.NewReader(string(body)))
			if strings.Contains(string(body), `"tools/call"`) {
				headerMu.Lock()
				seenWorkspaceHeaders = append(seenWorkspaceHeaders, r.Header.Get("X-Coder-Workspace-Id"))
				headerMu.Unlock()
			}
			mcpHandler.ServeHTTP(w, r)
		}))
		t.Cleanup(hdrTS.Close)

		var chatIDPtr atomic.Pointer[uuid.UUID]
		var ws2IDPtr atomic.Pointer[uuid.UUID]
		var agent2IDPtr atomic.Pointer[uuid.UUID]
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch streamCalls.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("hdr-mcp__check_header", `{}`),
				)
			case 2:
				// Bind workspace mid-turn before the second MCP call so
				// X-Coder-Workspace-Id changes between step 1 and step 2.
				if cid, w2, a2 := chatIDPtr.Load(), ws2IDPtr.Load(), agent2IDPtr.Load(); cid != nil && w2 != nil && a2 != nil {
					_, _ = db.UpdateChatWorkspaceBinding(ctx, database.UpdateChatWorkspaceBindingParams{
						ID:          *cid,
						WorkspaceID: uuid.NullUUID{UUID: *w2, Valid: true},
						AgentID:     uuid.NullUUID{UUID: *a2, Valid: true},
					})
				}
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("hdr-mcp__check_header", `{}`),
				)
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("headers updated")...)
			}
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		ws2, dbAgent2 := seedWorkspaceWithAgent(t, db, user.ID)
		ws2IDPtr.Store(&ws2.ID)
		agent2IDPtr.Store(&dbAgent2.ID)

		mcpCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID:      org.ID,
			DisplayName:         "Header MCP",
			Slug:                "hdr-mcp",
			Url:                 hdrTS.URL,
			Availability:        "default_off",
			Enabled:             true,
			ForwardCoderHeaders: true,
			CreatedBy:           uuid.NullUUID{UUID: user.ID, Valid: true},
			UpdatedBy:           uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		})
		ownerSubject, _, err := httpmw.UserRBACSubject(dbauthz.AsSystemRestricted(ctx), db, user.ID, rbac.ScopeAll)
		require.NoError(t, err)

		chat, err := server.CreateChat(dbauthz.As(ctx, ownerSubject), chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			Title:              "mcp-coder-headers-change",
			ModelConfigID:      model.ID,
			MCPServerIDs:       []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("check mcp header")},
		})
		require.NoError(t, err)
		chatIDPtr.Store(&chat.ID)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		headerMu.Lock()
		defer headerMu.Unlock()
		require.Len(t, seenWorkspaceHeaders, 2)
		require.Empty(t, seenWorkspaceHeaders[0], "first call has no bound workspace")
		require.Equal(t, ws2.ID.String(), seenWorkspaceHeaders[1], "second call must reconnect MCP with updated X-Coder-Workspace-Id header")
	})

	t.Run("AdvisorOverrideChangedWhileStreamingEnforcedOnPendingAdvisorCall", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		seedAdvisorConfig(ctx, t, db, codersdk.AdvisorConfig{Enabled: true, MaxUsesPerRun: 3, MaxOutputTokens: 256})

		var advisor1Calls atomic.Int32
		advisor1URL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			advisor1Calls.Add(1)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("stale advisor 1")...)
		})

		var advisor2Calls atomic.Int32
		advisor2URL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			advisor2Calls.Add(1)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("fresh advisor 2")...)
		})

		var mainCalls atomic.Int32
		var orgIDPtr atomic.Pointer[uuid.UUID]
		var advisor2ConfigID atomic.Pointer[uuid.UUID]
		mainURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if mainCalls.Add(1) == 1 {
				// Switch advisor override WHILE main model is streaming the
				// advisor tool call, before prepareToolStep executes it!
				if oid, cid := orgIDPtr.Load(), advisor2ConfigID.Load(); oid != nil && cid != nil {
					_ = db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
						OrganizationID: *oid,
						Context:        string(codersdk.ChatModelOverrideContextAdvisor),
						ModelConfigID:  *cid,
					})
				}
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("advisor", `{"question":"which model answers?"}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("used fresh advisor")...)
		})

		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		orgIDPtr.Store(&org.ID)

		mainProv := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
			Name: "main-stream-prov", Type: database.AIProviderTypeOpenaiCompat, BaseUrl: mainURL, Enabled: true,
		}, "main-key")
		mainModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			OrganizationID: org.ID, AIProviderID: uuid.NullUUID{UUID: mainProv.ID, Valid: true},
			Model: "gpt-4o-mini", Enabled: true, IsDefault: true,
		})
		prov1 := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
			Name: "adv-stream-1", Type: database.AIProviderTypeOpenaiCompat, BaseUrl: advisor1URL, Enabled: true,
		}, "k1")
		advModel1 := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			OrganizationID: org.ID, AIProviderID: uuid.NullUUID{UUID: prov1.ID, Valid: true},
			Model: "advisor-1", Enabled: true,
		})
		prov2 := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
			Name: "adv-stream-2", Type: database.AIProviderTypeOpenaiCompat, BaseUrl: advisor2URL, Enabled: true,
		}, "k2")
		advModel2 := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			OrganizationID: org.ID, AIProviderID: uuid.NullUUID{UUID: prov2.ID, Valid: true},
			Model: "advisor-2", Enabled: true,
		})
		advisor2ConfigID.Store(&advModel2.ID)

		require.NoError(t, db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
			OrganizationID: org.ID,
			Context:        string(codersdk.ChatModelOverrideContextAdvisor),
			ModelConfigID:  advModel1.ID,
		}))

		multiFactory := providerRoutedTransportFactory{
			routes: map[string]aibridge.TransportFactory{
				mainProv.Name: chattest.NewMockAIBridgeTransport(t, mainURL),
				prov1.Name:    chattest.NewMockAIBridgeTransport(t, advisor1URL),
				prov2.Name:    chattest.NewMockAIBridgeTransport(t, advisor2URL),
			},
		}
		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(multiFactory)
		})

		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			Title:              "advisor-override-while-streaming",
			ModelConfigID:      mainModel.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("call advisor")},
		})
		require.NoError(t, err)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))
		require.Zero(t, advisor1Calls.Load(), "pre-stream advisor-1 runtime must NOT be executed after override switched mid-stream")
		require.Equal(t, int32(1), advisor2Calls.Load(), "tool step must refresh advisor runtime and execute advisor-2")
	})

	t.Run("SyntheticGatewayKeyDeletedMidTurnReEnsured", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)

		var userIDPtr atomic.Pointer[uuid.UUID]
		var deletedKeyID atomic.Value
		var streamCalls atomic.Int32
		openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if streamCalls.Add(1) == 1 {
				// Simulate a mid-turn password reset deleting the user's API keys.
				if uid := userIDPtr.Load(); uid != nil {
					if key, err := db.GetChatGatewayAPIKey(ctx, database.GetChatGatewayAPIKeyParams{
						UserID:    *uid,
						TokenName: chatd.GatewayTokenName(*uid),
					}); err == nil {
						deletedKeyID.Store(key.ID)
						_ = db.DeleteAPIKeysByUserID(ctx, *uid)
					}
				}
				return chattest.OpenAIStreamingResponse(
					chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/rekey.txt"}`),
				)
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("rekeyed ok")...)
		})

		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
		userIDPtr.Store(&user.ID)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		ctrl := gomock.NewController(t)
		mockConn := agentconnmock.NewMockAgentConn(ctrl)
		setupToolExecutionAgentConn(t, mockConn)
		mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/rekey.txt", int64(1), int64(0), gomock.Any()).
			Return(workspacesdk.ReadFileLinesResponse{Success: true, Content: "1\tok", LinesRead: 1, TotalLines: 1, FileSize: 2}, nil).Times(1)

		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, dbAgent.ID, agentID)
				return mockConn, func() {}, nil
			}
		})

		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID:     org.ID,
			OwnerID:            user.ID,
			Title:              "synthetic-key-reset",
			ModelConfigID:      model.ID,
			WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("read file after password reset")},
		})
		require.NoError(t, err)

		waitForChatProcessed(ctx, t, db, chat.ID, server)
		got, err := db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		oldKey, ok := deletedKeyID.Load().(string)
		require.True(t, ok, "initial synthetic gateway key must have been created and deleted")
		require.NotEmpty(t, oldKey)

		newKey, err := db.GetChatGatewayAPIKey(ctx, database.GetChatGatewayAPIKeyParams{
			UserID:    user.ID,
			TokenName: chatd.GatewayTokenName(user.ID),
		})
		require.NoError(t, err, "refreshPolicy must re-ensure a new synthetic gateway key")
		require.NotEmpty(t, newKey.ID)
		require.NotEqual(t, oldKey, newKey.ID, "re-ensured synthetic gateway key must differ from deleted key")
	})
}

// TestOwnedTurnLoop_DynamicToolCollisionRunsBuiltin verifies that a dynamic
// tool whose name collides with a built-in tool (e.g. read_file) is dropped
// identically on tool steps and never parks the chat in requires_action.
func TestOwnedTurnLoop_DynamicToolCollisionRunsBuiltin(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var streamCalls atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if streamCalls.Add(1) == 1 {
			return chattest.OpenAIStreamingResponse(
				chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/colliding.txt"}`),
			)
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("read builtin successfully")...)
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
	ctrl := gomock.NewController(t)
	mockConn := agentconnmock.NewMockAgentConn(ctrl)
	setupToolExecutionAgentConn(t, mockConn)
	mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/colliding.txt", int64(1), int64(0), gomock.Any()).
		Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 7, TotalLines: 1, LinesRead: 1, Content: "1\tbuiltin"}, nil).
		Times(1)

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			require.Equal(t, dbAgent.ID, agentID)
			return mockConn, func() {}, nil
		}
	})

	dynRaw, err := json.Marshal([]codersdk.DynamicTool{
		{
			Name:        "read_file",
			Description: "Colliding dynamic tool",
			InputSchema: json.RawMessage(`{"type":"object"}`),
		},
	})
	require.NoError(t, err)
	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "dynamic-collision",
		ModelConfigID:      model.ID,
		WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
		AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
		DynamicTools:       dynRaw,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("read the file")},
	})
	require.NoError(t, err)

	waitForChatProcessed(ctx, t, db, chat.ID, server)
	got, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, database.ChatStatusWaiting, got.Status, "colliding dynamic tool must execute built-in, not park in requires_action; last_error=%q", chatLastErrorMessage(got.LastError))
}

// TestOwnedTurnLoop_ExternalPreemptionMidTurn verifies that external mutations
// (interrupt, edit, archive) cancel the running loop immediately with standard
// context.Canceled (not a custom cancel cause breaking errors.Is) and reconcile cleanly.
func TestOwnedTurnLoop_ExternalPreemptionMidTurn(t *testing.T) {
	t.Parallel()

	type preemptionCase struct {
		name      string
		preempt   func(ctx context.Context, t *testing.T, db database.Store, pub func(uuid.UUID, []byte) error, server *chatd.Server, chat database.Chat, user database.User)
		verifyEnd func(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID)
	}

	cases := []preemptionCase{
		{
			name: "InterruptMidTool",
			preempt: func(ctx context.Context, t *testing.T, db database.Store, _ func(uuid.UUID, []byte) error, server *chatd.Server, chat database.Chat, _ database.User) {
				latest, err := db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				_, _, err = server.InterruptChat(ctx, latest)
				require.NoError(t, err)
			},
			verifyEnd: func(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) {
				waitForChatStatus(ctx, t, db, chatID, database.ChatStatusWaiting)
			},
		},
		{
			name: "EditMidTool",
			preempt: func(ctx context.Context, t *testing.T, db database.Store, _ func(uuid.UUID, []byte) error, server *chatd.Server, chat database.Chat, user database.User) {
				msgs, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
				require.NoError(t, err)
				var userMsgID int64
				for _, m := range msgs {
					if m.Role == database.ChatMessageRoleUser {
						userMsgID = m.ID
					}
				}
				require.NotZero(t, userMsgID)
				_, err = server.EditMessage(ctx, chatd.EditMessageOptions{
					ChatID:          chat.ID,
					CreatedBy:       user.ID,
					EditedMessageID: userMsgID,
					Content:         []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited prompt")},
				})
				require.NoError(t, err)
			},
			verifyEnd: func(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) {
				waitForChatStatus(ctx, t, db, chatID, database.ChatStatusWaiting)
				msgs, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chatID})
				require.NoError(t, err)
				require.True(t, slices.ContainsFunc(msgs, func(m database.ChatMessage) bool {
					return m.Role == database.ChatMessageRoleAssistant && string(m.Content.RawMessage) != ""
				}))
			},
		},
		{
			name: "ArchiveMidTool",
			preempt: func(ctx context.Context, t *testing.T, db database.Store, pub func(uuid.UUID, []byte) error, _ *chatd.Server, chat database.Chat, _ database.User) {
				updated, err := db.LockChatAndBumpSnapshotVersion(ctx, chat.ID)
				require.NoError(t, err)
				updated, err = db.UpdateChatExecutionState(ctx, database.UpdateChatExecutionStateParams{
					ID:                       updated.ID,
					Status:                   updated.Status,
					Archived:                 true,
					WorkerID:                 updated.WorkerID,
					RunnerID:                 updated.RunnerID,
					LastError:                updated.LastError,
					RequiresActionDeadlineAt: updated.RequiresActionDeadlineAt,
					CompactionRequestedAt:    updated.CompactionRequestedAt,
				})
				require.NoError(t, err)
				payload, err := json.Marshal(coderdpubsub.ChatStateUpdateMessage{
					WorkerID:          &updated.WorkerID.UUID,
					RunnerID:          &updated.RunnerID.UUID,
					SnapshotVersion:   updated.SnapshotVersion,
					HistoryVersion:    updated.HistoryVersion,
					QueueVersion:      updated.QueueVersion,
					GenerationAttempt: updated.GenerationAttempt,
					Status:            string(updated.Status),
					Archived:          true,
				})
				require.NoError(t, err)
				require.NoError(t, pub(updated.ID, payload))
			},
			verifyEnd: func(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) {
				testutil.Eventually(ctx, t, func(ctx context.Context) bool {
					got, err := db.GetChatByID(ctx, chatID)
					return err == nil && got.Archived && !got.RunnerID.Valid
				}, testutil.IntervalFast)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitLong)
			db, ps := dbtestutil.NewDB(t)

			toolStarted := make(chan struct{})
			toolCanceled := make(chan struct{})
			releaseTool := make(chan struct{})
			t.Cleanup(func() { close(releaseTool) })
			var startedOnce sync.Once
			var canceledOnce sync.Once
			var cancelCause atomic.Value

			var streamCalls atomic.Int32
			openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if streamCalls.Add(1) == 1 {
					return chattest.OpenAIStreamingResponse(
						chattest.OpenAIToolCallChunk("read_file", `{"path":"/tmp/block.txt"}`),
					)
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("after edit")...)
			})

			user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
			ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
			ctrl := gomock.NewController(t)
			mockConn := agentconnmock.NewMockAgentConn(ctrl)
			setupToolExecutionAgentConn(t, mockConn)
			mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/block.txt", int64(1), int64(0), gomock.Any()).
				DoAndReturn(func(toolCtx context.Context, _ string, _, _ int64, _ workspacesdk.ReadFileLinesLimits) (workspacesdk.ReadFileLinesResponse, error) {
					startedOnce.Do(func() { close(toolStarted) })
					select {
					case <-toolCtx.Done():
						cancelCause.Store(context.Cause(toolCtx))
						canceledOnce.Do(func() { close(toolCanceled) })
						return workspacesdk.ReadFileLinesResponse{}, toolCtx.Err()
					case <-releaseTool:
						return workspacesdk.ReadFileLinesResponse{}, context.Canceled
					}
				}).AnyTimes()

			server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
				cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					require.Equal(t, dbAgent.ID, agentID)
					return mockConn, func() {}, nil
				}
			})

			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID:     org.ID,
				OwnerID:            user.ID,
				Title:              "preempt-" + tc.name,
				ModelConfigID:      model.ID,
				WorkspaceID:        uuid.NullUUID{UUID: ws.ID, Valid: true},
				AgentID:            uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("run slow tool")},
			})
			require.NoError(t, err)

			testutil.TryReceive(ctx, t, toolStarted)
			pubFn := func(chatID uuid.UUID, payload []byte) error {
				return ps.Publish(coderdpubsub.ChatStateUpdateChannel(chatID), payload)
			}
			tc.preempt(ctx, t, db, pubFn, server, chat, user)
			testutil.TryReceive(ctx, t, toolCanceled)
			cause, ok := cancelCause.Load().(error)
			require.True(t, ok)
			require.True(t, errors.Is(cause, context.Canceled), "cancellation cause must preserve context.Canceled, got %v", cause)
			tc.verifyEnd(ctx, t, db, chat.ID)
		})
	}
}

// rollbackCommitOnceStore injects a rollback after the first InsertChatMessages
// inside an InTx callback and optionally invokes onRolledBack right after the
// transaction rolls back (e.g., to let a competing writer reuse the rolled-back
// SnapshotVersion).
type rollbackCommitOnceStore struct {
	database.Store
	armed        atomic.Bool
	tripped      atomic.Bool
	onRolledBack func()
}

func (s *rollbackCommitOnceStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	var sawInsert atomic.Bool
	var didTrip bool
	err := s.Store.InTx(func(tx database.Store) error {
		wrapped := &insertObserverStore{Store: tx, onInsert: func() { sawInsert.Store(true) }}
		if err := fn(wrapped); err != nil {
			return err
		}
		if s.armed.Load() && sawInsert.Load() && s.tripped.CompareAndSwap(false, true) {
			didTrip = true
			return xerrors.New("injected post-callback commit rollback")
		}
		return nil
	}, opts)
	if didTrip && s.onRolledBack != nil {
		s.onRolledBack()
	}
	return err
}

type insertObserverStore struct {
	database.Store
	onInsert func()
}

func (s *insertObserverStore) InsertChatMessages(ctx context.Context, arg database.InsertChatMessagesParams) ([]database.InsertChatMessagesRow, error) {
	res, err := s.Store.InsertChatMessages(ctx, arg)
	if err == nil && s.onInsert != nil {
		s.onInsert()
	}
	return res, err
}

// TestOwnedTurnLoop_CompetingWriterRollbackAndVersionReuse exercises the exact
// race where:
//  1. Generation step 1 runs CommitStep inside machine.Update, claims
//     snapshot.Chat.SnapshotVersion = V, and then the transaction rolls back.
//  2. Immediately after rollback, a REAL competing writer (EditMessage) locks
//     the chat and commits using the EXACT same SnapshotVersion = V.
//  3. The generation task must NOT trust the rolled-back rows or guess commit
//     success; it exits so handleTaskDone reconciles from DB truth, and the
//     user's edited prompt is processed cleanly with zero ghost messages.
func TestOwnedTurnLoop_CompetingWriterRollbackAndVersionReuse(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var chatIDPtr atomic.Pointer[uuid.UUID]
	var userIDPtr atomic.Pointer[uuid.UUID]
	var editDone atomic.Bool

	faultyDB := &rollbackCommitOnceStore{
		Store: db,
		onRolledBack: func() {
			cid := *chatIDPtr.Load()
			uid := *userIDPtr.Load()
			msgs, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: cid})
			if err != nil {
				return
			}
			var userMsgID int64
			for _, m := range msgs {
				if m.Role == database.ChatMessageRoleUser {
					userMsgID = m.ID
				}
			}
			if userMsgID == 0 {
				return
			}
			// Run a real competing EditMessage transaction against the underlying
			// DB right after CommitStep rolled back, reusing the exact same
			// SnapshotVersion/HistoryVersion that the rolled-back callback claimed!
			machine := chatstate.NewChatMachine(db, ps, cid)
			editedContent, _ := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
				codersdk.ChatMessageText("competing user edit"),
			})
			_, err = machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
				_, err := tx.EditMessage(chatstate.EditMessageInput{
					Snapshot:  snapshot,
					MessageID: userMsgID,
					CreatedBy: uid,
					Content:   editedContent,
				})
				return err
			})
			if err == nil {
				editDone.Store(true)
			}
		},
	}

	var seenEditedPrompt atomic.Bool
	var streamCalls atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		for _, m := range req.Messages {
			if strings.Contains(m.Content, "competing user edit") {
				seenEditedPrompt.Store(true)
			}
		}
		if streamCalls.Add(1) == 1 {
			faultyDB.armed.Store(true)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("rolled back draft")...)
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("answered competing edit")...)
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	userIDPtr.Store(&user.ID)

	server := newActiveTestServer(t, faultyDB, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "competing-writer-rollback",
		ModelConfigID:      model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("original prompt")},
	})
	require.NoError(t, err)
	chatIDPtr.Store(&chat.ID)

	waitForChatProcessed(ctx, t, db, chat.ID, server)
	require.True(t, faultyDB.tripped.Load(), "injected commit rollback must have tripped")
	require.True(t, editDone.Load(), "competing EditMessage must have committed")
	require.True(t, seenEditedPrompt.Load(), "reconciled turn must process the competing edited prompt")

	got, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

	msgs, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	for _, m := range msgs {
		require.NotContains(t, string(m.Content.RawMessage), "rolled back draft", "rolled-back assistant row must never appear in persisted history")
	}
	require.True(t, slices.ContainsFunc(msgs, func(m database.ChatMessage) bool {
		return m.Role == database.ChatMessageRoleAssistant && strings.Contains(string(m.Content.RawMessage), "answered competing edit")
	}), "final history must contain the answer to the competing edit")
}

// TestOwnedTurnLoop_StopNudgeCapPreservedAcrossTaskRestart verifies that
// keeping stopNudgeTracker on the runner enforces the at-most-one stop-hook
// nudge budget even when a commit rollback forces the generation task to
// restart mid-turn.
func TestOwnedTurnLoop_StopNudgeCapPreservedAcrossTaskRestart(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	faultyDB := &rollbackCommitOnceStore{Store: db}

	var modelCalls atomic.Int32
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		switch modelCalls.Add(1) {
		case 1:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("first answer")...)
		case 2:
			// Arm rollback on the post-nudge assistant commit so the generation
			// task exits and the runner spawns a fresh generation task for the
			// same turn.
			faultyDB.armed.Store(true)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("second answer rolled back")...)
		case 3:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("second answer committed")...)
		default:
			require.FailNow(t, "stop nudge exceeded at-most-once cap across task restart")
			return chattest.OpenAIStreamingResponse()
		}
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	var stopCalls atomic.Int32
	consumer := stopConsumer(t, func() (int, string) {
		stopCalls.Add(1)
		return http.StatusOK, `{"model_context":"please keep going"}`
	})
	server := newActiveTestServer(t, faultyDB, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		cfg.HookDispatcher = newHookDispatcher(t, db, consumer)
	})

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "stop-nudge-cap-restart",
		ModelConfigID:      model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("finish once")},
	})
	require.NoError(t, err)

	waitForChatProcessed(ctx, t, db, chat.ID, server)
	require.True(t, faultyDB.tripped.Load(), "injected commit rollback must have tripped")
	got, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))
	// 1st stop call nudged; on restart after the post-nudge assistant commit
	// rolled back, stopNudgeTracker still remembers the turn already used its
	// nudge budget (preventing an infinite stop-nudge loop!) and the 2nd stop
	// call finishes cleanly.
	require.Equal(t, int32(2), stopCalls.Load())
	require.Equal(t, int32(2), modelCalls.Load())
}
