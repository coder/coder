package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/toolsdk/workspacetools"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type journalTestMCPTool struct {
	name     string
	readOnly bool
	configID uuid.UUID
	run      func(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error)
}

func (t *journalTestMCPTool) Info() fantasy.ToolInfo {
	return fantasy.ToolInfo{Name: t.name}
}

func (t *journalTestMCPTool) Run(ctx context.Context, call fantasy.ToolCall) (fantasy.ToolResponse, error) {
	return t.run(ctx, call)
}

func (*journalTestMCPTool) ProviderOptions() fantasy.ProviderOptions     { return nil }
func (*journalTestMCPTool) SetProviderOptions(_ fantasy.ProviderOptions) {}
func (t *journalTestMCPTool) IsReadOnlyMCPTool() bool                    { return t.readOnly }
func (t *journalTestMCPTool) MCPServerConfigID() uuid.UUID               { return t.configID }

type journalTestChatEnv struct {
	db             database.Store
	ps             pubsub.Pubsub
	rawDB          *sql.DB
	chat           database.Chat
	runnerID       uuid.UUID
	workerID       uuid.UUID
	assistantMsgID int64
	modelConfigID  uuid.UUID
	machine        *chatstate.ChatMachine
}

func newJournalTestChatEnv(ctx context.Context, t *testing.T, calls []codersdk.ChatMessagePart) journalTestChatEnv {
	t.Helper()
	db, ps, rawDB := dbtestutil.NewDBWithSQLDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	modelConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          "test-model",
		ContextLimit:   16384,
		OrganizationID: org.ID,
	})
	userRaw, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("hi")})
	require.NoError(t, err)
	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID:    org.ID,
		OwnerID:           user.ID,
		LastModelConfigID: modelConfig.ID,
		Title:             "journal-test",
		ClientType:        database.ChatClientTypeUi,
		InitialMessages: []chatstate.Message{{
			Role:           database.ChatMessageRoleUser,
			Content:        userRaw,
			Visibility:     database.ChatMessageVisibilityBoth,
			ContentVersion: chatprompt.CurrentContentVersion,
			ModelConfigID:  uuid.NullUUID{UUID: modelConfig.ID, Valid: true},
			CreatedBy:      uuid.NullUUID{UUID: user.ID, Valid: true},
		}},
	})
	require.NoError(t, err)

	workerID := uuid.New()
	runnerID := uuid.New()
	machine := chatstate.NewChatMachine(db, ps, created.Chat.ID)
	rawParts, err := chatprompt.MarshalParts(calls)
	require.NoError(t, err)
	var assistantMsgID int64
	chat, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.Acquire(chatstate.AcquireInput{
			WorkerID: workerID,
			RunnerID: runnerID,
		}); err != nil {
			return err
		}
		res, err := tx.CommitStep(chatstate.CommitStepInput{
			Messages: []chatstate.Message{{
				Role:           database.ChatMessageRoleAssistant,
				Content:        rawParts,
				Visibility:     database.ChatMessageVisibilityBoth,
				ContentVersion: chatprompt.CurrentContentVersion,
				ModelConfigID:  uuid.NullUUID{UUID: modelConfig.ID, Valid: true},
			}},
		})
		if err != nil {
			return err
		}
		assistantMsgID = res.InsertedMessages[0].ID
		return nil
	})
	require.NoError(t, err)
	return journalTestChatEnv{
		db:             db,
		ps:             ps,
		rawDB:          rawDB,
		chat:           chat,
		runnerID:       runnerID,
		workerID:       workerID,
		assistantMsgID: assistantMsgID,
		modelConfigID:  modelConfig.ID,
		machine:        machine.WithLogger(slogtest.Make(t, nil)),
	}
}

func (e journalTestChatEnv) getRow(ctx context.Context, t *testing.T, id uuid.UUID) (database.ChatToolCall, bool) {
	t.Helper()
	rows, err := e.db.GetChatToolCallsByMessage(ctx, database.GetChatToolCallsByMessageParams{
		ChatID:    e.chat.ID,
		MessageID: e.assistantMsgID,
	})
	require.NoError(t, err)
	for _, r := range rows {
		if r.ID == id {
			return r, true
		}
	}
	return database.ChatToolCall{}, false
}

func (e journalTestChatEnv) mustGetRow(ctx context.Context, t *testing.T, id uuid.UUID) database.ChatToolCall {
	t.Helper()
	row, ok := e.getRow(ctx, t, id)
	require.True(t, ok, "chat_tool_calls row %s not found", id)
	return row
}

func (e journalTestChatEnv) newJournal(
	t *testing.T,
	calls []fantasy.ToolCallContent,
	clk quartz.Clock,
	agentConnFn func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error),
	toolConfigIDs map[string]uuid.UUID,
) *dbToolCallJournal {
	t.Helper()
	ids := chattool.ToolCallIDs(e.chat.ID, e.assistantMsgID, calls)
	return newDBToolCallJournal(
		e.db, clk, slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		e.chat, e.runnerID, e.chat.HistoryVersion, e.assistantMsgID,
		ids, toolConfigIDs, 0, agentConnFn,
	)
}

func TestToolCallJournalClassifyRecoveryAndBudgets(t *testing.T) {
	t.Parallel()

	require.Equal(t, recoveryClassAtMostOnce, classifyToolRecovery("computer", nil))
	require.Equal(t, recoveryClassWait, classifyToolRecovery("wait_agent", nil))
	require.Equal(t, recoveryClassWait, classifyToolRecovery("acp_wait_agent", nil))
	require.Equal(t, recoveryClassWait, classifyToolRecovery("process_output", nil))
	require.Equal(t, recoveryClassAgentDeduped, classifyToolRecovery("execute", nil))
	require.Equal(t, recoveryClassAgentDeduped, classifyToolRecovery("write_file", nil))
	require.Equal(t, recoveryClassAgentDeduped, classifyToolRecovery("edit_files", nil))
	require.Equal(t, recoveryClassAgentDeduped, classifyToolRecovery("acp_spawn_agent", nil))
	require.Equal(t, recoveryClassAgentDeduped, classifyToolRecovery("ws_mcp", &chattool.WorkspaceMCPTool{}))
	require.Equal(t, recoveryClassReplayable, classifyToolRecovery("read_file", nil))
	require.Equal(t, recoveryClassReplayable, classifyToolRecovery("ro_mcp", &journalTestMCPTool{name: "ro_mcp", readOnly: true}))
	require.Equal(t, recoveryClassAtMostOnce, classifyToolRecovery("rw_mcp", &journalTestMCPTool{name: "rw_mcp", readOnly: false}))
	require.Equal(t, recoveryClassAtMostOnce, classifyToolRecovery("unknown_tool", nil))

	execBudget, hasWait := deriveToolCallBudget("execute", `{"command":"echo hi","timeout":"30s"}`, 0)
	require.False(t, hasWait)
	require.Equal(t, 30*time.Second+toolBudgetHeadroom, execBudget)

	bgBudget, hasWait := deriveToolCallBudget("execute", `{"command":"sleep 5 &"}`, 0)
	require.False(t, hasWait)
	require.Equal(t, defaultToolBudget, bgBudget)

	waitBudget, hasWait := deriveToolCallBudget("wait_agent", `{"chat_id":"abc","timeout_seconds":60}`, 0)
	require.True(t, hasWait)
	require.Equal(t, 60*time.Second+toolBudgetHeadroom, waitBudget)

	compBudget, hasWait := deriveToolCallBudget("computer", `{"action":"wait","duration":240}`, 0)
	require.False(t, hasWait)
	require.Equal(t, 240*time.Second+toolBudgetHeadroom, compBudget)

	hugeWait, _ := deriveToolCallBudget("wait_agent", `{"chat_id":"abc","timeout_seconds":999999999999}`, 0)
	require.Equal(t, maxBudgetDuration, hugeWait)
}

func TestToolCallJournalFastSiblingReplayAndSlowRetry(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	calls := []fantasy.ToolCallContent{
		{ToolCallID: "fast", ToolName: "read_file", Input: `{}`},
		{ToolCallID: "slow", ToolName: "execute", Input: `{"command":"echo ok","timeout":"30s"}`},
	}
	env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
		codersdk.ChatMessageToolCall("fast", "read_file", json.RawMessage(`{}`)),
		codersdk.ChatMessageToolCall("slow", "execute", json.RawMessage(`{"command":"echo ok","timeout":"30s"}`)),
	})

	var fastRuns, slowRuns atomic.Int32
	fastDone := make(chan struct{})
	slowStarted := make(chan struct{})
	cancelCtx, cancelAttempt1 := context.WithCancel(ctx)
	defer cancelAttempt1()

	fastTool := &journalTestMCPTool{
		name: "read_file",
		run: func(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			fastRuns.Add(1)
			return fantasy.NewTextResponse("fast-result"), nil
		},
	}
	var seenBudget chattool.ToolCallBudget
	var hasBudget bool
	slowTool := &journalTestMCPTool{
		name: "execute",
		run: func(runCtx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			n := slowRuns.Add(1)
			if n == 1 {
				close(slowStarted)
				<-runCtx.Done()
				return fantasy.ToolResponse{}, runCtx.Err()
			}
			seenBudget, hasBudget = chattool.ToolCallBudgetFromContext(runCtx)
			return fantasy.NewTextResponse("slow-result"), nil
		},
	}

	// Attempt 1: fast completes and journals while slow is running; cancel once
	// slow has entered Run and fast is persisted.
	fastID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "fast")
	var fastPersistedErr error
	go func() {
		defer close(fastDone)
		timer := time.NewTimer(testutil.WaitShort)
		defer timer.Stop()
		select {
		case <-slowStarted:
		case <-ctx.Done():
			fastPersistedErr = ctx.Err()
			cancelAttempt1()
			return
		case <-timer.C:
			fastPersistedErr = xerrors.New("timed out waiting for slow sibling to start")
			cancelAttempt1()
			return
		}
		ticker := time.NewTicker(testutil.IntervalFast)
		defer ticker.Stop()
		for {
			rows, err := env.db.GetChatToolCallsByMessage(ctx, database.GetChatToolCallsByMessageParams{
				ChatID:    env.chat.ID,
				MessageID: env.assistantMsgID,
			})
			if err == nil {
				for _, r := range rows {
					if r.ID == fastID && r.Status == database.ChatToolCallStatusCompleted {
						cancelAttempt1()
						return
					}
				}
			}
			select {
			case <-ctx.Done():
				fastPersistedErr = ctx.Err()
				cancelAttempt1()
				return
			case <-timer.C:
				fastPersistedErr = xerrors.New("timed out waiting for fast sibling to persist")
				cancelAttempt1()
				return
			case <-ticker.C:
			}
		}
	}()

	_, err := chatloop.ExecuteLocalTools(cancelCtx, chatloop.ExecuteLocalToolsOptions{
		Tools:       []fantasy.AgentTool{fastTool, slowTool},
		ActiveTools: []string{"read_file", "execute"},
		ToolCalls:   calls,
		Journal:     env.newJournal(t, calls, quartz.NewReal(), nil, nil),
		Clock:       quartz.NewReal(),
		Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
	})
	require.ErrorIs(t, err, context.Canceled)
	<-fastDone
	require.NoError(t, fastPersistedErr)
	require.Equal(t, int32(1), fastRuns.Load())
	require.Equal(t, int32(1), slowRuns.Load())

	// Attempt 2: fast replays without running; slow retries with remaining budget.
	step, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
		Tools:       []fantasy.AgentTool{fastTool, slowTool},
		ActiveTools: []string{"read_file", "execute"},
		ToolCalls:   calls,
		Journal:     env.newJournal(t, calls, quartz.NewReal(), nil, nil),
		Clock:       quartz.NewReal(),
		Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
	})
	require.NoError(t, err)
	require.Equal(t, int32(1), fastRuns.Load(), "completed fast sibling must replay without re-executing")
	require.Equal(t, int32(2), slowRuns.Load(), "dispatched execute must retry on attempt 2")
	require.True(t, hasBudget)
	require.False(t, seenBudget.HasWaitBudget)
	require.False(t, seenBudget.DispatchedAt.IsZero())
	require.WithinDuration(t, time.Now(), seenBudget.DispatchedAt, 5*time.Second)
	require.Len(t, step.Content, 2)
	byID := make(map[string]fantasy.ToolResultContent, 2)
	for _, c := range step.Content {
		tr, ok := c.(fantasy.ToolResultContent)
		require.True(t, ok)
		byID[tr.ToolCallID] = tr
	}
	require.Equal(t, fantasy.ToolResultOutputContentText{Text: "fast-result"}, byID["fast"].Result)
	require.Equal(t, fantasy.ToolResultOutputContentText{Text: "slow-result"}, byID["slow"].Result)
}

func TestToolCallJournalAtMostOnceResumeMissingToolAndCancelRace(t *testing.T) {
	t.Parallel()

	t.Run("NeverReExecutesEvenWhenToolDisappearedAndBillsZero", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		mcpCfgID := uuid.New()
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-mut", ToolName: "external_mutate", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-mut", "external_mutate", json.RawMessage(`{}`)),
		})

		// Seed a dispatched at_most_once row from a crashed runner.
		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-mut")
		t0 := time.Now().UTC().Add(-2 * time.Minute).Truncate(time.Microsecond)
		_, err := env.db.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
			ID:             callID,
			MessageID:      env.assistantMsgID,
			ToolName:       "external_mutate",
			RecoveryClass:  recoveryClassAtMostOnce,
			BudgetMs:       (15 * time.Minute).Milliseconds(),
			StartedAt:      t0,
			ChatID:         env.chat.ID,
			RunnerID:       env.runnerID,
			HistoryVersion: env.chat.HistoryVersion,
			AllowInsert:    true,
		})
		require.NoError(t, err)

		// On retry, the MCP server/tool is gone from Tools and ActiveTools.
		step, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:       nil,
			ActiveTools: nil,
			ToolCalls:   calls,
			Journal:     env.newJournal(t, calls, quartz.NewReal(), nil, map[string]uuid.UUID{"external_mutate": mcpCfgID}),
			Clock:       quartz.NewReal(),
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.NoError(t, err)
		require.Len(t, step.Content, 1)
		tr, ok := step.Content[0].(fantasy.ToolResultContent)
		require.True(t, ok)
		errOut, isErr := tr.Result.(fantasy.ToolResultOutputContentError)
		require.True(t, isErr)
		require.Contains(t, errOut.Error.Error(), "started earlier and its result was not recorded")
		require.Equal(t, mcpCfgID, step.ToolResultMCPServerConfigID["c-mut"])
		require.Equal(t, time.Duration(0), step.BatchRuntime, "expired-on-resume call must bill 0ms")
		require.Equal(t, 0, step.BatchBilledCalls)

		row := env.mustGetRow(ctx, t, callID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
		require.False(t, row.CompletedAt.Valid, "expired-on-resume row must leave completed_at NULL")
	})

	t.Run("NeverReExecutesWhenToolStillActive", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-save", ToolName: "save_memory", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-save", "save_memory", json.RawMessage(`{}`)),
		})
		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-save")
		_, err := env.db.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
			ID:             callID,
			MessageID:      env.assistantMsgID,
			ToolName:       "save_memory",
			RecoveryClass:  recoveryClassAtMostOnce,
			BudgetMs:       (15 * time.Minute).Milliseconds(),
			StartedAt:      time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond),
			ChatID:         env.chat.ID,
			RunnerID:       env.runnerID,
			HistoryVersion: env.chat.HistoryVersion,
			AllowInsert:    true,
		})
		require.NoError(t, err)

		var runs atomic.Int32
		saveTool := &journalTestMCPTool{
			name: "save_memory",
			run: func(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				runs.Add(1)
				return fantasy.NewTextResponse("should-not-run"), nil
			},
		}
		step, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:       []fantasy.AgentTool{saveTool},
			ActiveTools: []string{"save_memory"},
			ToolCalls:   calls,
			Journal:     env.newJournal(t, calls, quartz.NewReal(), nil, nil),
			Clock:       quartz.NewReal(),
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.NoError(t, err)
		require.Zero(t, runs.Load(), "dispatched at_most_once tool must never re-execute when active")
		require.Len(t, step.Content, 1)
		tr, ok := step.Content[0].(fantasy.ToolResultContent)
		require.True(t, ok)
		errOut, isErr := tr.Result.(fantasy.ToolResultOutputContentError)
		require.True(t, isErr)
		require.Contains(t, errOut.Error.Error(), "started earlier and its result was not recorded")
		require.Equal(t, time.Duration(0), step.BatchRuntime)

		row := env.mustGetRow(ctx, t, callID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
		require.False(t, row.CompletedAt.Valid)
	})

	t.Run("ResumedPastDeadlineExpiresUnbilledWithoutRunningTool", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-past", ToolName: "read_file", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-past", "read_file", json.RawMessage(`{}`)),
		})
		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-past")
		_, err := env.db.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
			ID:             callID,
			MessageID:      env.assistantMsgID,
			ToolName:       "read_file",
			RecoveryClass:  recoveryClassReplayable,
			BudgetMs:       1, // expires immediately
			StartedAt:      time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond),
			ChatID:         env.chat.ID,
			RunnerID:       env.runnerID,
			HistoryVersion: env.chat.HistoryVersion,
			AllowInsert:    true,
		})
		require.NoError(t, err)
		_, err = env.rawDB.ExecContext(ctx, `UPDATE chat_tool_calls SET deadline_at = NOW() - INTERVAL '1 minute' WHERE id = $1`, callID)
		require.NoError(t, err)

		var runs atomic.Int32
		readTool := &journalTestMCPTool{
			name: "read_file",
			run: func(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				runs.Add(1)
				return fantasy.NewTextResponse("should-not-run"), nil
			},
		}
		step, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:       []fantasy.AgentTool{readTool},
			ActiveTools: []string{"read_file"},
			ToolCalls:   calls,
			Journal:     env.newJournal(t, calls, quartz.NewReal(), nil, nil),
			Clock:       quartz.NewReal(),
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.NoError(t, err)
		require.Zero(t, runs.Load(), "dispatched row past deadline_at must not re-run")
		require.Len(t, step.Content, 1)
		tr, ok := step.Content[0].(fantasy.ToolResultContent)
		require.True(t, ok)
		errOut, isErr := tr.Result.(fantasy.ToolResultOutputContentError)
		require.True(t, isErr)
		require.Contains(t, errOut.Error.Error(), "exceeded its time budget")
		require.Equal(t, time.Duration(0), step.BatchRuntime)

		row := env.mustGetRow(ctx, t, callID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
		require.False(t, row.CompletedAt.Valid)
	})

	t.Run("AgentDedupedMissingToolExpiresIndeterminateInsteadOfNotFound", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-ws-mcp", ToolName: "ws_mcp__deploy", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-ws-mcp", "ws_mcp__deploy", json.RawMessage(`{}`)),
		})

		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-ws-mcp")
		_, err := env.db.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
			ID:             callID,
			MessageID:      env.assistantMsgID,
			ToolName:       "ws_mcp__deploy",
			RecoveryClass:  recoveryClassAgentDeduped,
			BudgetMs:       (15 * time.Minute).Milliseconds(),
			StartedAt:      time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond),
			ChatID:         env.chat.ID,
			RunnerID:       env.runnerID,
			HistoryVersion: env.chat.HistoryVersion,
			AllowInsert:    true,
		})
		require.NoError(t, err)

		// On retry, the workspace MCP tool is no longer registered/active.
		step, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:       nil,
			ActiveTools: nil,
			ToolCalls:   calls,
			Journal:     env.newJournal(t, calls, quartz.NewReal(), nil, nil),
			Clock:       quartz.NewReal(),
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.NoError(t, err)
		require.Len(t, step.Content, 1)
		tr, ok := step.Content[0].(fantasy.ToolResultContent)
		require.True(t, ok)
		errOut, isErr := tr.Result.(fantasy.ToolResultOutputContentError)
		require.True(t, isErr)
		require.Contains(t, errOut.Error.Error(), "started earlier and its result was not recorded")
		require.NotContains(t, errOut.Error.Error(), "Tool not found")
		require.NotContains(t, errOut.Error.Error(), "Tool not active")
		require.Equal(t, time.Duration(0), step.BatchRuntime)

		row := env.mustGetRow(ctx, t, callID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
		require.False(t, row.CompletedAt.Valid)
	})

	t.Run("PersistsRealSuccessOnCancelAndBudgetRace", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-save", ToolName: "save_memory", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-save", "save_memory", json.RawMessage(`{}`)),
		})

		cancelCtx, cancel := context.WithCancel(ctx)
		tool := &journalTestMCPTool{
			name: "save_memory",
			run: func(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				cancel()
				// Side effect already succeeded just as outer context canceled.
				return fantasy.NewTextResponse("saved-ok"), nil
			},
		}

		_, err := chatloop.ExecuteLocalTools(cancelCtx, chatloop.ExecuteLocalToolsOptions{
			Tools:       []fantasy.AgentTool{tool},
			ActiveTools: []string{"save_memory"},
			ToolCalls:   calls,
			Journal:     env.newJournal(t, calls, quartz.NewReal(), nil, nil),
			Clock:       quartz.NewReal(),
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.ErrorIs(t, err, context.Canceled)

		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-save")
		row := env.mustGetRow(ctx, t, callID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
		rec, err := chatprompt.UnmarshalToolCallRecord(row.Result.RawMessage)
		require.NoError(t, err)
		require.Equal(t, "saved-ok", rec.Response.Content)
	})
}

func TestToolCallJournalFenceLossAndRetryableDBError(t *testing.T) {
	t.Parallel()

	t.Run("FenceLossCancelsInFlightSiblingAndBlocksStaleMutation", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c1", ToolName: "read_file", Input: `{}`},
			{ToolCallID: "c2", ToolName: "execute", Input: `{"command":"sleep 10"}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c1", "read_file", json.RawMessage(`{}`)),
			codersdk.ChatMessageToolCall("c2", "execute", json.RawMessage(`{"command":"sleep 10"}`)),
		})

		// Runner 1 starts c2, then loses ownership before c1's Begin runs.
		c2Started := make(chan struct{})
		fenceLost := make(chan struct{})
		c2Canceled := make(chan struct{})

		c2Tool := &journalTestMCPTool{
			name: "execute",
			run: func(runCtx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				close(c2Started)
				<-runCtx.Done()
				close(c2Canceled)
				return fantasy.ToolResponse{}, runCtx.Err()
			},
		}
		// Delay c1 by wrapping Journal.Begin so c1 hits DB after runner_id changes.
		baseJournal := env.newJournal(t, calls, quartz.NewReal(), nil, nil)
		wrappedJournal := &hookJournal{
			inner: baseJournal,
			beforeBegin: func(in chatloop.JournalBeginInput) {
				if in.Call.ToolCallID == "c1" {
					<-fenceLost
				}
			},
		}
		c1Tool := &journalTestMCPTool{
			name: "read_file",
			run: func(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				return fantasy.NewTextResponse("should-not-run"), nil
			},
		}

		// Take over ownership once c2 is running and check stale runner cannot overwrite started_at.
		newRunnerID := uuid.New()
		updateErrCh := make(chan error, 1)
		go func() {
			<-c2Started
			_, err := env.rawDB.ExecContext(ctx, `UPDATE chats SET runner_id = $1 WHERE id = $2`, newRunnerID, env.chat.ID)
			updateErrCh <- err
			close(fenceLost)
		}()

		_, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:       []fantasy.AgentTool{c1Tool, c2Tool},
			ActiveTools: []string{"read_file", "execute"},
			ToolCalls:   calls,
			Journal:     wrappedJournal,
			Clock:       quartz.NewReal(),
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.NoError(t, <-updateErrCh)
		require.ErrorIs(t, err, chatloop.ErrJournalFenceLost)
		require.ErrorIs(t, err, errTaskExpectedExit)
		require.NoError(t, ctx.Err(), "outer test context must still be alive")
		<-c2Canceled

		// Also verify a stale runner's DispatchChatToolCall on c2 cannot mutate live owner's started_at.
		c2ID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c2")
		liveStart := time.Now().UTC().Add(time.Minute).Truncate(time.Microsecond)
		_, err = env.db.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
			ID:             c2ID,
			MessageID:      env.assistantMsgID,
			ToolName:       "execute",
			RecoveryClass:  recoveryClassAgentDeduped,
			BudgetMs:       (15 * time.Minute).Milliseconds(),
			StartedAt:      liveStart,
			ChatID:         env.chat.ID,
			RunnerID:       newRunnerID,
			HistoryVersion: env.chat.HistoryVersion,
			AllowInsert:    true,
		})
		require.NoError(t, err)

		// Stale runner attempts resume: must return sql.ErrNoRows and leave liveStart intact.
		_, err = env.db.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
			ID:             c2ID,
			MessageID:      env.assistantMsgID,
			ToolName:       "execute",
			RecoveryClass:  recoveryClassAgentDeduped,
			BudgetMs:       (15 * time.Minute).Milliseconds(),
			StartedAt:      liveStart.Add(5 * time.Minute),
			ChatID:         env.chat.ID,
			RunnerID:       env.runnerID, // stale!
			HistoryVersion: env.chat.HistoryVersion,
			AllowInsert:    true,
		})
		require.ErrorIs(t, err, sql.ErrNoRows)

		row := env.mustGetRow(ctx, t, c2ID)
		require.Equal(t, liveStart, row.StartedAt.UTC())
	})

	t.Run("RetryableDBErrorDoesNotCancelInFlightSibling", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "fail", ToolName: "read_file", Input: `{}`},
			{ToolCallID: "ok", ToolName: "save_memory", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("fail", "read_file", json.RawMessage(`{}`)),
			codersdk.ChatMessageToolCall("ok", "save_memory", json.RawMessage(`{}`)),
		})

		retryErr := taskRetryableError{err: xerrors.New("transient db timeout")}
		siblingStarted := make(chan struct{})
		failReturned := make(chan struct{})
		var siblingSawCancel atomic.Bool

		baseJournal := env.newJournal(t, calls, quartz.NewReal(), nil, nil)
		wrapped := &hookJournal{
			inner: baseJournal,
			overrideBegin: func(in chatloop.JournalBeginInput) (chatloop.JournalBeginResult, error, bool) {
				if in.Call.ToolCallID == "fail" {
					<-siblingStarted
					defer close(failReturned)
					return chatloop.JournalBeginResult{}, retryErr, true
				}
				return chatloop.JournalBeginResult{}, nil, false
			},
		}

		okTool := &journalTestMCPTool{
			name: "save_memory",
			run: func(runCtx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				close(siblingStarted)
				<-failReturned
				siblingSawCancel.Store(runCtx.Err() != nil)
				return fantasy.NewTextResponse("persisted-despite-sibling-db-error"), nil
			},
		}
		failTool := &journalTestMCPTool{name: "read_file", run: func(_ context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
			return fantasy.NewTextResponse("x"), nil
		}}

		_, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:       []fantasy.AgentTool{failTool, okTool},
			ActiveTools: []string{"read_file", "save_memory"},
			ToolCalls:   calls,
			Journal:     wrapped,
			Clock:       quartz.NewReal(),
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.ErrorIs(t, err, errTaskRetryable)
		require.False(t, siblingSawCancel.Load(), "retryable DB error must NOT cancel in-flight sibling")

		okID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "ok")
		row := env.mustGetRow(ctx, t, okID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
	})
}

func TestToolCallJournalCASMissAndClaimSerialization(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	calls := []fantasy.ToolCallContent{
		{ToolCallID: "c-cas", ToolName: "read_file", Input: `{}`},
		{ToolCallID: "c-canceled", ToolName: "read_file", Input: `{}`},
	}
	env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
		codersdk.ChatMessageToolCall("c-cas", "read_file", json.RawMessage(`{}`)),
		codersdk.ChatMessageToolCall("c-canceled", "read_file", json.RawMessage(`{}`)),
	})

	j := env.newJournal(t, calls, quartz.NewReal(), nil, nil)
	tStart := time.Now().UTC().Add(-10 * time.Second).Truncate(time.Microsecond)
	tDone := tStart.Add(3 * time.Second)

	// 1. Begin c-cas, then another worker completes it first; Finish must replay winner + winner's timestamps.
	beginRes, err := j.Begin(ctx, chatloop.JournalBeginInput{
		Call: calls[0], Tool: &journalTestMCPTool{name: "read_file"}, Active: true, StartedAt: tStart,
	})
	require.NoError(t, err)
	require.Equal(t, chatloop.JournalActionRun, beginRes.Action)

	casID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-cas")
	winRaw, err := chatprompt.MarshalToolCallRecord(chatprompt.ToolCallRecord{
		Version:  chatprompt.ToolCallRecordVersion,
		Response: fantasy.NewTextResponse("winner-payload"),
	})
	require.NoError(t, err)
	winRes, err := env.db.CompleteChatToolCall(ctx, database.CompleteChatToolCallParams{
		Result:      json.RawMessage(winRaw),
		CompletedAt: sql.NullTime{Time: tDone, Valid: true},
		ID:          casID,
	})
	require.NoError(t, err)
	require.True(t, winRes.Applied)

	finRes, err := j.Finish(ctx, chatloop.JournalFinishInput{
		Call:        calls[0],
		Response:    fantasy.NewTextResponse("loser-payload"),
		CompletedAt: tDone.Add(5 * time.Second),
	})
	require.NoError(t, err)
	require.Equal(t, "winner-payload", finRes.Record.Response.Content)
	require.Equal(t, tStart, finRes.StartedAt.UTC())
	require.Equal(t, tDone, finRes.CompletedAt.UTC())

	// 2. Begin c-canceled, then interrupt closes open rows under FOR UPDATE lock; Finish sees fence lost.
	_, err = j.Begin(ctx, chatloop.JournalBeginInput{
		Call: calls[1], Tool: &journalTestMCPTool{name: "read_file"}, Active: true, StartedAt: tStart,
	})
	require.NoError(t, err)

	// Hold a transaction lock via CloseChatToolCallsByMessage, verifying a
	// concurrent CompleteChatToolCall blocks until the tx commits and then sees
	// status='canceled' (applied == false).
	txLocked := make(chan struct{})
	releaseTx := make(chan struct{})
	var txErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		txErr = env.db.InTx(func(tx database.Store) error {
			closed, err := tx.CloseChatToolCallsByMessage(ctx, database.CloseChatToolCallsByMessageParams{
				ChatID:    env.chat.ID,
				MessageID: env.assistantMsgID,
			})
			if err != nil {
				return err
			}
			if len(closed) != 2 {
				return xerrors.Errorf("expected 2 closed rows, got %d", len(closed))
			}
			close(txLocked)
			<-releaseTx
			return nil
		}, nil)
	}()

	<-txLocked
	finishDone := make(chan error, 1)
	go func() {
		_, err := j.Finish(ctx, chatloop.JournalFinishInput{
			Call:        calls[1],
			Response:    fantasy.NewTextResponse("too-late"),
			CompletedAt: time.Now().UTC(),
		})
		finishDone <- err
	}()

	// CompleteChatToolCall must block while CloseChatToolCallsByMessage holds FOR UPDATE.
	select {
	case err := <-finishDone:
		t.Fatalf("Finish should have blocked on FOR UPDATE lock, got err=%v", err)
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseTx)
	wg.Wait()
	require.NoError(t, txErr)

	finErr := <-finishDone
	require.ErrorIs(t, finErr, chatloop.ErrJournalFenceLost)
}

func TestToolCallJournalResumedBillingAndBudgetExpiry(t *testing.T) {
	t.Parallel()

	t.Run("ResumedStartedAtRefreshesForCompletionAndOwnedInterrupt", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-res", ToolName: "read_file", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-res", "read_file", json.RawMessage(`{}`)),
		})

		tCrash := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Microsecond)
		tResume := time.Now().UTC().Add(-2 * time.Second).Truncate(time.Microsecond)
		tInterrupt := tResume.Add(1500 * time.Millisecond)

		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-res")
		_, err := env.db.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
			ID:             callID,
			MessageID:      env.assistantMsgID,
			ToolName:       "read_file",
			RecoveryClass:  recoveryClassReplayable,
			BudgetMs:       (15 * time.Minute).Milliseconds(),
			StartedAt:      tCrash,
			ChatID:         env.chat.ID,
			RunnerID:       env.runnerID,
			HistoryVersion: env.chat.HistoryVersion,
			AllowInsert:    true,
		})
		require.NoError(t, err)

		// Resume updates started_at to tResume under the fence.
		j := env.newJournal(t, calls, quartz.NewReal(), nil, nil)
		beginRes, err := j.Begin(ctx, chatloop.JournalBeginInput{
			Call:      calls[0],
			Tool:      &journalTestMCPTool{name: "read_file"},
			Active:    true,
			StartedAt: tResume,
		})
		require.NoError(t, err)
		require.Equal(t, chatloop.JournalActionRun, beginRes.Action)
		require.Equal(t, tResume, beginRes.StartedAt.UTC())

		// Completing the resumed call persists started_at == tResume and bills
		// only [tResume, tInterrupt] = 1500ms (not the 10m crash gap).
		finRes, err := j.Finish(ctx, chatloop.JournalFinishInput{
			Call:        calls[0],
			Response:    fantasy.NewTextResponse("resumed-ok"),
			CompletedAt: tInterrupt,
		})
		require.NoError(t, err)
		require.Equal(t, tResume, finRes.StartedAt.UTC())
		require.Equal(t, tInterrupt, finRes.CompletedAt.UTC())

		row := env.mustGetRow(ctx, t, callID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
		require.Equal(t, tResume, row.StartedAt.UTC())
		require.True(t, row.CompletedAt.Valid)
		require.Equal(t, tInterrupt, row.CompletedAt.Time.UTC())

		// Owned close-out claims the completed receipt and bills 1500ms.
		var msgs []chatstate.Message
		_, err = env.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var closeErr error
			msgs, closeErr = tx.ClosePendingToolCalls(chatstate.ClosePendingToolCallsInput{
				Chat:      env.chat,
				MessageID: env.assistantMsgID,
				Calls:     calls,
				Reason:    "interrupted",
				ClosedAt:  tInterrupt.Add(5 * time.Second),
			})
			return closeErr
		})
		require.NoError(t, err)
		require.Len(t, msgs, 2)
		require.True(t, msgs[1].RuntimeMs.Valid)
		require.Equal(t, int64(1500), msgs[1].RuntimeMs.Int64)
	})

	t.Run("OwnedStopBeforeRunnerStartsDispatchedCallBillsZero", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-stale", ToolName: "execute", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-stale", "execute", json.RawMessage(`{}`)),
		})

		// Dead runner dispatched the call 10 minutes ago and crashed.
		tCrash := time.Now().UTC().Add(-10 * time.Minute).Truncate(time.Microsecond)
		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-stale")
		_, err := env.db.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
			ID:             callID,
			MessageID:      env.assistantMsgID,
			ToolName:       "execute",
			RecoveryClass:  recoveryClassAgentDeduped,
			BudgetMs:       (15 * time.Minute).Milliseconds(),
			StartedAt:      tCrash,
			ChatID:         env.chat.ID,
			RunnerID:       env.runnerID,
			HistoryVersion: env.chat.HistoryVersion,
			AllowInsert:    true,
		})
		require.NoError(t, err)

		// New owner interrupts before starting that call (InFlightIntervals empty):
		// must bill 0ms (no tool-batch-usage row) so dead-runner downtime is never billed.
		var msgs []chatstate.Message
		_, err = env.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var closeErr error
			msgs, closeErr = tx.ClosePendingToolCalls(chatstate.ClosePendingToolCallsInput{
				Chat:      env.chat,
				MessageID: env.assistantMsgID,
				Calls:     calls,
				Reason:    "interrupted",
				ClosedAt:  tCrash.Add(10 * time.Minute),
			})
			return closeErr
		})
		require.NoError(t, err)
		require.Len(t, msgs, 1, "must emit only the cancellation row, with no usage row")
		require.False(t, msgs[0].RuntimeMs.Valid)
	})

	t.Run("MixedDynamicAndLocalToolCompletionsMapByAllCallsIndex", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("call-dyn", "user_dynamic_tool", json.RawMessage(`{}`)),
			codersdk.ChatMessageToolCall("call-unbilled", "wait_agent", json.RawMessage(`{}`)),
			codersdk.ChatMessageToolCall("call-local", "read_file", json.RawMessage(`{}`)),
		})
		dynRaw, err := json.Marshal([]codersdk.DynamicTool{{Name: "user_dynamic_tool"}})
		require.NoError(t, err)
		_, err = env.rawDB.ExecContext(ctx, `UPDATE chats SET dynamic_tools = $1 WHERE id = $2`, dynRaw, env.chat.ID)
		require.NoError(t, err)
		chat, err := env.db.GetChatByID(ctx, env.chat.ID)
		require.NoError(t, err)

		tStart := time.Now().UTC().Add(-5 * time.Second).Truncate(time.Microsecond)
		// toolCompletions is indexed by localCalls [wait_agent, read_file]:
		// index 0 is unbilled wait_agent (5000ms, must NOT be billed via call-dyn!),
		// index 1 is billed read_file (2000ms).
		var msgs []chatstate.Message
		_, err = env.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			var closeErr error
			msgs, closeErr = committedPendingLocalToolCancellationMessages(
				tx, chat, tStart.Add(5*time.Second),
				map[int]messagepartbuffer.ToolCompletion{
					0: {StartedAt: tStart, CompletedAt: tStart.Add(5 * time.Second)},
					1: {StartedAt: tStart, CompletedAt: tStart.Add(2 * time.Second)},
				},
				nil,
			)
			return closeErr
		})
		require.NoError(t, err)
		// 3 tool results + 1 model-only usage row for read_file only (2000ms, NOT 5000ms from mis-indexed dynamic call).
		require.Len(t, msgs, 4)
		require.True(t, msgs[3].RuntimeMs.Valid)
		require.Equal(t, int64(2000), msgs[3].RuntimeMs.Int64)
	})

	t.Run("BudgetExpiryAgentCancelSemantics", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		agentID := uuid.New()
		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-exec", ToolName: chattool.ExecuteToolName, Input: `{"command":"sleep 999","timeout":"1s"}`},
			{ToolCallID: "c-edit", ToolName: chattool.EditFilesToolName, Input: `{}`},
			{ToolCallID: "c-write", ToolName: chattool.WriteFileToolName, Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-exec", chattool.ExecuteToolName, json.RawMessage(`{"command":"sleep 999","timeout":"1s"}`)),
			codersdk.ChatMessageToolCall("c-edit", chattool.EditFilesToolName, json.RawMessage(`{}`)),
			codersdk.ChatMessageToolCall("c-write", chattool.WriteFileToolName, json.RawMessage(`{}`)),
		})
		env.chat.AgentID = uuid.NullUUID{UUID: agentID, Valid: true}

		ctrl := gomock.NewController(t)
		conn := agentconnmock.NewMockAgentConn(ctrl)
		conn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()

		editID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-edit")
		writeID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-write")
		// execute must NOT call CancelToolCall on budget expiry.
		editBody, err := json.Marshal(workspacesdk.FileEditResponse{Files: []workspacesdk.FileEditResult{{Path: "/tmp/a", Diff: "+ok"}}})
		require.NoError(t, err)
		conn.EXPECT().CancelToolCall(gomock.Any(), editID).Return(workspacesdk.CancelToolCallResponse{
			Received: true,
			Status:   http.StatusOK,
			Body:     editBody,
		}, nil)
		// write_file returns Received: false -> must NOT claim "no changes were made".
		conn.EXPECT().CancelToolCall(gomock.Any(), writeID).Return(workspacesdk.CancelToolCallResponse{
			Received: false,
		}, nil)

		agentConnFn := func(_ context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			return conn, func() {}, nil
		}
		j := env.newJournal(t, calls, quartz.NewReal(), agentConnFn, nil)

		// 1. execute budget expiry returns top-level ExecuteResult JSON with background_process_id.
		execID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-exec")
		execResp := j.synthesizeExpiredResponse(ctx, calls[0], execID, recoveryClassAgentDeduped, 2*time.Minute, expiryReasonBudgetExceeded)
		require.False(t, execResp.IsError)
		var execRes workspacetools.ExecuteResult
		require.NoError(t, json.Unmarshal([]byte(execResp.Content), &execRes))
		require.Equal(t, execID.String(), execRes.BackgroundProcessID)

		// 2. edit_files Received: true preserves agent's real response.
		editResp := j.synthesizeExpiredResponse(ctx, calls[1], editID, recoveryClassAgentDeduped, 15*time.Minute, expiryReasonBudgetExceeded)
		require.False(t, editResp.IsError)
		require.Contains(t, editResp.Content, "/tmp/a")

		// 3. write_file Received: false falls back to indeterminate budget-exceeded error.
		writeResp := j.synthesizeExpiredResponse(ctx, calls[2], writeID, recoveryClassAgentDeduped, 15*time.Minute, expiryReasonBudgetExceeded)
		require.True(t, writeResp.IsError)
		require.Contains(t, writeResp.Content, "exceeded its time budget")
		require.NotContains(t, writeResp.Content, "no changes were made")
	})

	t.Run("ExecuteUsesDispatchedAtAndProcessOutputClampsWait", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		ctrl := gomock.NewController(t)
		conn := agentconnmock.NewMockAgentConn(ctrl)

		conn.EXPECT().StartProcess(gomock.Any(), gomock.Any()).Return(workspacesdk.StartProcessResponse{ID: "proc-1"}, nil)
		conn.EXPECT().ProcessOutput(gomock.Any(), "proc-1", &workspacesdk.ProcessOutputOptions{
			Wait:                    true,
			TimeoutFromStartProcess: true,
		}).Return(workspacesdk.ProcessOutputResponse{
			Running:  true,
			TimedOut: true,
			Output:   "still working",
		}, nil)

		res, err := workspacetools.Execute(ctx, conn, workspacetools.ExecuteRequest{
			Command:      "sleep 30",
			DispatchedAt: time.Now().Add(-5 * time.Second),
		})
		require.NoError(t, err)
		require.False(t, res.Success)
		require.Equal(t, "proc-1", res.BackgroundProcessID)
		require.GreaterOrEqual(t, res.WallDurationMs, int64(4500))

		// ProcessOutput handler with zero RemainingWait takes an immediate snapshot (opts == nil).
		zero := time.Duration(0)
		conn.EXPECT().ProcessOutput(gomock.Any(), "proc-1", (*workspacesdk.ProcessOutputOptions)(nil)).Return(workspacesdk.ProcessOutputResponse{
			Running: true,
			Output:  "snap",
		}, nil)
		poTool := chattool.ProcessOutput(chattool.ProcessToolOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
		})
		poCtx := chattool.WithToolCallBudget(ctx, chattool.ToolCallBudget{
			RemainingWait: zero,
			HasWaitBudget: true,
		})
		poResp, err := poTool.Run(poCtx, fantasy.ToolCall{
			ID:    "c-po",
			Name:  "process_output",
			Input: `{"process_id":"proc-1","wait_timeout":"30s"}`,
		})
		require.NoError(t, err)
		require.False(t, poResp.IsError)
		var poRes workspacetools.ExecuteResult
		require.NoError(t, json.Unmarshal([]byte(poResp.Content), &poRes))
		require.True(t, poRes.Running)
		require.Equal(t, "snap", poRes.Output)
	})

	t.Run("WaitAgentZeroRemainingStopsRecordingWhenDoneAndReturnsTimedOutWhenRunning", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		db, ps := dbtestutil.NewDB(t)
		user, org, model := seedInternalChatDeps(t, db)
		ws, _, agent := seedWorkspaceBinding(t, db, user.ID)

		ctrl := gomock.NewController(t)
		conn := agentconnmock.NewMockAgentConn(ctrl)
		// Zero-timeout check on a completed computer_use child must NOT start a new
		// recording, and MUST stop the existing recording.
		conn.EXPECT().StartDesktopRecording(gomock.Any(), gomock.Any()).Times(0)
		conn.EXPECT().StopDesktopRecording(gomock.Any(), gomock.Any()).Return(buildMultipartResponse(partSpec{"video/mp4", validRecordingMP4(16, 0xaa)}), nil)

		server := newInternalTestServer(t, db, ps)
		server.agentConnFn = func(_ context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			return conn, func() {}, nil
		}

		parent, child := createComputerUseParentChild(t, server, user, org, model, ws, agent, "parent", "child")
		setChatStatus(ctx, t, db, child.ID, database.ChatStatusWaiting, "")
		reportContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("child done")})
		require.NoError(t, err)
		dbgen.ChatMessage(t, db, database.ChatMessage{
			ChatID:         child.ID,
			Role:           database.ChatMessageRoleAssistant,
			Content:        reportContent,
			Visibility:     database.ChatMessageVisibilityBoth,
			ContentVersion: chatprompt.CurrentContentVersion,
			ModelConfigID:  uuid.NullUUID{UUID: model.ID, Valid: true},
		})

		tools, err := server.subagentTools(ctx, func() database.Chat { return parent }, model.ID)
		require.NoError(t, err)
		var waitTool fantasy.AgentTool
		for _, tool := range tools {
			if tool.Info().Name == "wait_agent" {
				waitTool = tool
				break
			}
		}
		require.NotNil(t, waitTool)

		zeroCtx := chattool.WithToolCallBudget(ctx, chattool.ToolCallBudget{
			RemainingWait: 0,
			HasWaitBudget: true,
		})
		resp, err := waitTool.Run(zeroCtx, fantasy.ToolCall{
			ID:    "c-wait-done",
			Name:  "wait_agent",
			Input: `{"chat_id":"` + child.ID.String() + `","timeout_seconds":300}`,
		})
		require.NoError(t, err)
		require.False(t, resp.IsError)
		var doneRes subagentAwaitResult
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &doneRes))
		require.False(t, doneRes.TimedOut)
		require.NotNil(t, doneRes.Report)
		require.Equal(t, "child done", *doneRes.Report)

		runningChild := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			LastModelConfigID: model.ID,
			ParentChatID:      uuid.NullUUID{UUID: parent.ID, Valid: true},
			Status:            database.ChatStatusRunning,
		})
		resp2, err := waitTool.Run(zeroCtx, fantasy.ToolCall{
			ID:    "c-wait-run",
			Name:  "wait_agent",
			Input: `{"chat_id":"` + runningChild.ID.String() + `","timeout_seconds":300}`,
		})
		require.NoError(t, err)
		require.False(t, resp2.IsError)
		var runRes subagentAwaitResult
		require.NoError(t, json.Unmarshal([]byte(resp2.Content), &runRes))
		require.True(t, runRes.TimedOut)
		require.Equal(t, string(database.ChatStatusRunning), runRes.Status)
	})

	t.Run("ACPWaitZeroRemainingReadsSnapshotAndReturnsCompletedOrTimedOut", func(t *testing.T) {
		t.Parallel()

		t.Run("CompletedSessionReturnsResponse", func(t *testing.T) {
			t.Parallel()
			ctx := chatloop.WithMessagePartPublisher(testutil.Context(t, testutil.WaitShort), func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {})
			zeroCtx := chattool.WithToolCallBudget(ctx, chattool.ToolCallBudget{
				RemainingWait: 0,
				HasWaitBudget: true,
			})
			opts, _, conn, session := acpTestToolset(t)
			genID := uuid.New()
			events := acpEventStream(
				acpEvent(genID, 1, workspacesdk.ACPEventKindUpdate, `{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"final answer"}}`),
				acpSnapshot(genID, 2, workspacesdk.ACPSessionStatusIdle),
			)
			conn.EXPECT().WatchACPSession(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(events, io.NopCloser(strings.NewReader("")), nil)

			resp, err := opts.wait(zeroCtx, acpWaitArgs{
				HarnessID:        session.ID.HarnessSlug,
				SessionID:        session.ID.SessionID,
				WorkingDirectory: session.ID.WorkingDirectory,
				TimeoutSeconds:   new(300),
			}, fantasy.ToolCall{ID: "c-acp-done"})
			require.NoError(t, err)
			require.False(t, resp.IsError)
			require.Contains(t, resp.Content, `"timed_out":false`)
			require.Contains(t, resp.Content, `"status":"idle"`)
			require.Contains(t, resp.Content, `"response":"final answer"`)
		})

		t.Run("RunningSessionReturnsSnapshotTimedOut", func(t *testing.T) {
			t.Parallel()
			ctx := chatloop.WithMessagePartPublisher(testutil.Context(t, testutil.WaitShort), func(codersdk.ChatMessageRole, codersdk.ChatMessagePart) {})
			zeroCtx := chattool.WithToolCallBudget(ctx, chattool.ToolCallBudget{
				RemainingWait: 0,
				HasWaitBudget: true,
			})
			opts, _, conn, session := acpTestToolset(t)
			genID := uuid.New()
			events := make(chan workspacesdk.ACPEvent, 1)
			events <- acpSnapshot(genID, 1, workspacesdk.ACPSessionStatusRunning)
			conn.EXPECT().WatchACPSession(gomock.Any(), gomock.Any(), gomock.Any(), gomock.Any()).Return(events, io.NopCloser(strings.NewReader("")), nil)

			resp, err := opts.wait(zeroCtx, acpWaitArgs{
				HarnessID:        session.ID.HarnessSlug,
				SessionID:        session.ID.SessionID,
				WorkingDirectory: session.ID.WorkingDirectory,
				TimeoutSeconds:   new(300),
			}, fantasy.ToolCall{ID: "c-acp-run"})
			require.NoError(t, err)
			require.False(t, resp.IsError)
			require.Contains(t, resp.Content, `"timed_out":true`)
			require.Contains(t, resp.Content, `"status":"running"`)
		})
	})
}

func TestToolCallJournal_BudgetExpiryThroughChatloop(t *testing.T) {
	t.Parallel()

	t.Run("ExecuteExpiresAndBillsLiveRuntime", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		clk := quartz.NewMock(t)
		t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		clk.Set(t0).MustWait(ctx)

		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-exec", ToolName: chattool.ExecuteToolName, Input: `{"command":"sleep 999","timeout":"1s"}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-exec", chattool.ExecuteToolName, json.RawMessage(`{"command":"sleep 999","timeout":"1s"}`)),
		})

		budgetTrap := clk.Trap().AfterFunc("chatloop", "tool-budget")
		defer budgetTrap.Close()

		var seenCause error
		execTool := &journalTestMCPTool{
			name: chattool.ExecuteToolName,
			run: func(runCtx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				<-runCtx.Done()
				seenCause = context.Cause(runCtx)
				return fantasy.ToolResponse{}, runCtx.Err()
			},
		}

		go func() {
			call, err := budgetTrap.Wait(ctx)
			if err != nil {
				return
			}
			call.Release(ctx)
			_, w := clk.AdvanceNext()
			w.MustWait(ctx)
		}()

		step, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:       []fantasy.AgentTool{execTool},
			ActiveTools: []string{chattool.ExecuteToolName},
			ToolCalls:   calls,
			Journal:     env.newJournal(t, calls, clk, nil, nil),
			Clock:       clk,
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.NoError(t, err)
		require.ErrorIs(t, seenCause, chatloop.ErrToolBudgetExceeded)
		require.Greater(t, step.BatchRuntime, time.Duration(0))

		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-exec")
		row := env.mustGetRow(ctx, t, callID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
		require.True(t, row.CompletedAt.Valid)
		rec, err := chatprompt.UnmarshalToolCallRecord(row.Result.RawMessage)
		require.NoError(t, err)
		var execRes workspacetools.ExecuteResult
		require.NoError(t, json.Unmarshal([]byte(rec.Response.Content), &execRes))
		require.Equal(t, callID.String(), execRes.BackgroundProcessID)
		require.Contains(t, execRes.Error, "exceeded its time budget")
	})

	t.Run("AtMostOnceNonErrorRaceWithBudgetPersistsRealSuccess", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		clk := quartz.NewMock(t)
		t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
		clk.Set(t0).MustWait(ctx)

		calls := []fantasy.ToolCallContent{
			{ToolCallID: "c-msg", ToolName: "message_agent", Input: `{}`},
		}
		env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageToolCall("c-msg", "message_agent", json.RawMessage(`{}`)),
		})

		budgetTrap := clk.Trap().AfterFunc("chatloop", "tool-budget")
		defer budgetTrap.Close()

		msgTool := &journalTestMCPTool{
			name: "message_agent",
			run: func(runCtx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
				<-runCtx.Done()
				// Side effect completed just as budget timer fired.
				return fantasy.NewTextResponse("delivered-ok"), nil
			},
		}

		go func() {
			call, err := budgetTrap.Wait(ctx)
			if err != nil {
				return
			}
			call.Release(ctx)
			_, w := clk.AdvanceNext()
			w.MustWait(ctx)
		}()

		step, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:       []fantasy.AgentTool{msgTool},
			ActiveTools: []string{"message_agent"},
			ToolCalls:   calls,
			Journal:     env.newJournal(t, calls, clk, nil, nil),
			Clock:       clk,
			Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		})
		require.NoError(t, err)
		require.Len(t, step.Content, 1)

		callID := chattool.ToolCallID(env.chat.ID, env.assistantMsgID, "c-msg")
		row := env.mustGetRow(ctx, t, callID)
		require.Equal(t, database.ChatToolCallStatusCompleted, row.Status)
		rec, err := chatprompt.UnmarshalToolCallRecord(row.Result.RawMessage)
		require.NoError(t, err)
		require.False(t, rec.Response.IsError)
		require.Equal(t, "delivered-ok", rec.Response.Content)
	})

	for _, tc := range []struct {
		name     string
		toolName string
		input    string
		wantSub  string
	}{
		{
			name:     "WaitAgent",
			toolName: "wait_agent",
			input:    `{"chat_id":"child-1","timeout_seconds":1}`,
			wantSub:  `"timed_out":true`,
		},
		{
			name:     "ACPWaitAgent",
			toolName: "acp_wait_agent",
			input:    `{"session_id":"s1","harness_id":"h1","timeout_seconds":1}`,
			wantSub:  `"timed_out":true`,
		},
		{
			name:     "ProcessOutput",
			toolName: "process_output",
			input:    `{"process_id":"p1","wait_timeout":"1s"}`,
			wantSub:  `wait budget expired`,
		},
	} {
		t.Run("WaitClass/"+tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			clk := quartz.NewMock(t)
			t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			clk.Set(t0).MustWait(ctx)

			calls := []fantasy.ToolCallContent{
				{ToolCallID: "c-wait", ToolName: tc.toolName, Input: tc.input},
			}
			env := newJournalTestChatEnv(ctx, t, []codersdk.ChatMessagePart{
				codersdk.ChatMessageToolCall("c-wait", tc.toolName, json.RawMessage(tc.input)),
			})

			budgetTrap := clk.Trap().AfterFunc("chatloop", "tool-budget")
			defer budgetTrap.Close()

			waitTool := &journalTestMCPTool{
				name: tc.toolName,
				run: func(runCtx context.Context, _ fantasy.ToolCall) (fantasy.ToolResponse, error) {
					<-runCtx.Done()
					return fantasy.ToolResponse{}, runCtx.Err()
				},
			}

			var trappedDur time.Duration
			go func() {
				call, err := budgetTrap.Wait(ctx)
				if err != nil {
					return
				}
				trappedDur = call.Duration
				call.Release(ctx)
				_, w := clk.AdvanceNext()
				w.MustWait(ctx)
			}()

			step, err := chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
				Tools:       []fantasy.AgentTool{waitTool},
				ActiveTools: []string{tc.toolName},
				ToolCalls:   calls,
				Journal:     env.newJournal(t, calls, clk, nil, nil),
				Clock:       clk,
				Logger:      slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
			})
			require.NoError(t, err)
			require.Equal(t, time.Second+toolBudgetHeadroom, trappedDur, "Begin must derive budget from tool args plus headroom")
			require.Len(t, step.Content, 1)
			tr, ok := step.Content[0].(fantasy.ToolResultContent)
			require.True(t, ok)
			textOut, ok := tr.Result.(fantasy.ToolResultOutputContentText)
			require.True(t, ok, "wait expiry should produce a structured text result, got %T", tr.Result)
			require.Contains(t, textOut.Text, tc.wantSub)
		})
	}
}

type hookJournal struct {
	inner         chatloop.ToolCallJournal
	beforeBegin   func(chatloop.JournalBeginInput)
	overrideBegin func(chatloop.JournalBeginInput) (chatloop.JournalBeginResult, error, bool)
}

func (h *hookJournal) Begin(ctx context.Context, in chatloop.JournalBeginInput) (chatloop.JournalBeginResult, error) {
	if h.beforeBegin != nil {
		h.beforeBegin(in)
	}
	if h.overrideBegin != nil {
		if res, err, ok := h.overrideBegin(in); ok {
			return res, err
		}
	}
	return h.inner.Begin(ctx, in)
}

func (h *hookJournal) Finish(ctx context.Context, in chatloop.JournalFinishInput) (chatloop.JournalFinishResult, error) {
	return h.inner.Finish(ctx, in)
}

var _ = errors.Is
