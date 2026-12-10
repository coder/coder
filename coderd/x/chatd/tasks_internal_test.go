package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatretry"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestRetryWrapper(t *testing.T) {
	t.Parallel()

	t.Run("NoRetry", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			cancel bool
			kind   taskKind
			err    error
		}{
			{name: "ExpectedExit", kind: taskKindInterrupt, err: errTaskExpectedExit},
			{name: "ContextCanceled", cancel: true, kind: taskKindGeneration, err: xerrors.New("database unavailable")},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitShort)
				if tc.cancel {
					var cancel context.CancelFunc
					ctx, cancel = context.WithCancel(ctx)
					cancel()
				}
				sink := testutil.NewFakeSink(t)
				calls := 0
				err := runTaskWithRetry(ctx, retryWrapperOptions{
					clock: quartz.NewMock(t), logger: sink.Logger(), initialDelay: time.Second, maxDelay: time.Second,
				}, tc.kind, retryWrapperTaskInfo{}, func(context.Context) error {
					calls++
					return tc.err
				})
				require.NoError(t, err)
				require.Equal(t, 1, calls)
				require.Empty(t, entriesWithMessage(sink, "chatworker task retrying"))
			})
		}
	})

	t.Run("RetriesOnErrorAndPanic", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			kind        taskKind
			trapName    string
			doPanic     bool
			wantErrPart string
		}{
			{name: "UnexpectedError", kind: taskKindRequiresActionTimeout, trapName: "task-retry-requires_action_timeout", wantErrPart: "database unavailable"},
			{name: "Panic", kind: taskKindGeneration, trapName: "task-retry-generation", doPanic: true, wantErrPart: "chatworker task panic: database unavailable"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				clock := quartz.NewMock(t)
				trap := clock.Trap().NewTimer("chatworker", tc.trapName)
				defer trap.Close()
				ctx := testutil.Context(t, testutil.WaitLong)
				sink := testutil.NewFakeSink(t)
				calls := 0
				done := make(chan error, 1)
				go func() {
					done <- runTaskWithRetry(ctx, retryWrapperOptions{
						clock: clock, logger: sink.Logger(), initialDelay: time.Minute, maxDelay: time.Minute,
					}, tc.kind, retryWrapperTaskInfo{}, func(context.Context) error {
						calls++
						if calls == 1 {
							if tc.doPanic {
								panic("database unavailable")
							}
							return xerrors.New("database unavailable")
						}
						return nil
					})
				}()
				trap.MustWait(ctx).MustRelease(ctx)
				clock.Advance(time.Minute).MustWait(ctx)
				require.NoError(t, <-done)
				require.Equal(t, 2, calls)
				entries := entriesWithMessage(sink, "chatworker task retrying")
				require.Len(t, entries, 1)
				require.Equal(t, string(tc.kind), sinkFieldValue(t, entries[0].Fields, "task_kind"))
				require.Equal(t, time.Minute.String(), sinkFieldValue(t, entries[0].Fields, "delay"))
				require.Contains(t, sinkFieldValue(t, entries[0].Fields, "error"), tc.wantErrPart)
			})
		}
	})

	t.Run("TaskTimeoutDBQueryCancellationRetries", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		clock := quartz.NewMock(t)
		timeoutTrap := clock.Trap().AfterFunc("chatworker", "task-timeout-generation")
		retryTrap := clock.Trap().NewTimer("chatworker", "task-retry-generation")
		defer retryTrap.Close()
		ctx := testutil.Context(t, testutil.WaitLong)
		sink := testutil.NewFakeSink(t)
		calls := 0
		firstCallStarted := make(chan struct{})
		var firstQueryErr, firstQueryCause error
		done := make(chan error, 1)
		go func() {
			done <- runTaskWithRetry(ctx, retryWrapperOptions{
				clock: clock, logger: sink.Logger(), initialDelay: time.Minute, maxDelay: time.Minute,
			}, taskKindGeneration, retryWrapperTaskInfo{}, func(ctx context.Context) error {
				calls++
				if calls == 1 {
					close(firstCallStarted)
					<-ctx.Done()
					_, err := f.db.GetDatabaseNow(ctx)
					firstQueryErr = err
					firstQueryCause = context.Cause(ctx)
					return normalizeTaskTransitionError(err, "db query")
				}
				return nil
			})
		}()
		timeoutTrap.MustWait(ctx).MustRelease(ctx)
		timeoutTrap.Close()
		<-firstCallStarted
		clock.Advance(defaultTaskTimeout).MustWait(ctx)
		retryTrap.MustWait(ctx).MustRelease(ctx)
		clock.Advance(time.Minute).MustWait(ctx)
		require.NoError(t, <-done)
		require.Equal(t, 2, calls)
		require.ErrorIs(t, firstQueryErr, context.Canceled)
		require.NotErrorIs(t, firstQueryErr, errTaskTimeout)
		require.ErrorIs(t, firstQueryCause, errTaskTimeout)
		entries := entriesWithMessage(sink, "chatworker task retrying")
		require.Len(t, entries, 1)
		require.Contains(t, sinkFieldValue(t, entries[0].Fields, "error"), errTaskTimeout.Error())
		require.Contains(t, sinkFieldValue(t, entries[0].Fields, "error"), context.Canceled.Error())
	})

	t.Run("NormalizeTaskErrors", func(t *testing.T) {
		t.Parallel()
		for _, err := range []error{
			normalizeTaskInfrastructureError(context.Canceled, "lock chat"),
			normalizeTaskTransitionError(context.Canceled, "commit chat"),
		} {
			require.ErrorIs(t, err, errTaskExpectedExit)
			require.ErrorIs(t, err, context.Canceled)
			require.NotErrorIs(t, err, errTaskRetryable)
			require.NotErrorIs(t, err, errTaskTimeout)
		}
	})
}

func TestInterruptTask_PartialAndState(t *testing.T) {
	t.Parallel()

	f := newWorkerTestFixture(t)
	newInterruptInput := func(chatID, workerID, runnerID uuid.UUID, interrupting database.Chat) chatWorkerTaskStartInput {
		return chatWorkerTaskStartInput{
			ChatID: chatID, WorkerID: workerID, RunnerID: runnerID,
			HistoryVersion: interrupting.HistoryVersion, GenerationAttempt: interrupting.GenerationAttempt,
			Status: database.ChatStatusInterrupting,
		}
	}

	t.Run("FinishInterruptionOnly", func(t *testing.T) {
		t.Parallel()
		chat := f.createRunningChat(t)
		wID, rID := uuid.New(), uuid.New()
		acquired := acquireChat(t, f, chat.ID, wID, rID)
		rec := newTaskSideEffectRecorder()
		starter := newTestTaskStarter(t, f, rec)
		key := messagepartbuffer.Key{ChatID: chat.ID, HistoryVersion: acquired.HistoryVersion, GenerationAttempt: acquired.GenerationAttempt}
		require.NoError(t, starter.opts.MessagePartBuffer.CreateEpisode(key))
		require.NoError(t, starter.opts.MessagePartBuffer.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("partial answer")))
		interrupting := interruptChat(t, f, chat.ID)
		require.Equal(t, database.ChatStatusInterrupting, interrupting.Status)

		require.NoError(t, starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), newInterruptInput(chat.ID, wID, rID, interrupting)))
		latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusRunning, latest.Status)
		rec.requireStateHint(t, chat.ID, latest.SnapshotVersion, database.ChatStatusRunning)
		rec.requireInterruptionOutcome(t, chat.ID, database.ChatStatusRunning)
		rec.requireCleanupCount(t, 0)
		f.requireWatchEvent(t, chat.ID, codersdk.ChatWatchEventKindStatusChange)

		msgs, err := f.db.GetChatMessagesByChatID(testutil.Context(t, testutil.WaitShort), database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(msgs), 3)
		parts, err := chatprompt.ParseContent(msgs[len(msgs)-2])
		require.NoError(t, err)
		require.Equal(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("partial answer")}, parts)
		require.Equal(t, database.ChatMessageRoleUser, msgs[len(msgs)-1].Role)
	})

	t.Run("StaleFenceExits", func(t *testing.T) {
		t.Parallel()
		fLocal := newWorkerTestFixture(t)
		chat := fLocal.createRunningChat(t)
		wID, rID, otherW, otherR := uuid.New(), uuid.New(), uuid.New(), uuid.New()
		acquireChat(t, fLocal, chat.ID, wID, rID)
		interrupting := interruptChat(t, fLocal, chat.ID)
		acquireChat(t, fLocal, chat.ID, otherW, otherR)
		rec := newTaskSideEffectRecorder()
		starter := newTestTaskStarter(t, fLocal, rec)

		err := starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), newInterruptInput(chat.ID, wID, rID, interrupting))
		require.ErrorIs(t, err, errTaskExpectedExit)
		latest, err := fLocal.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusInterrupting, latest.Status)
		require.Equal(t, otherW, latest.WorkerID.UUID)
		require.Equal(t, otherR, latest.RunnerID.UUID)
		rec.requireStateHintCount(t, 0)
		fLocal.requireNoWatchEvents(t)
	})

	t.Run("MissingEpisodeAndPublishFailure", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			failPublish bool
		}{
			{name: "MissingEpisodePersistsNilPartials"},
			{name: "PublishFailureAfterCommitSucceeds", failPublish: true},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				chat := f.createRunningChat(t)
				wID, rID := uuid.New(), uuid.New()
				acquireChat(t, f, chat.ID, wID, rID)
				interrupting := forceExecutionState(t, f, chat.ID, database.ChatStatusInterrupting, false)
				rec := newTaskSideEffectRecorder()
				starter := newTestTaskStarter(t, f, rec)
				var pub *failingChatStatePubsub
				if tc.failPublish {
					pub = failFirstChatStatePublish(starter, chat.ID)
				}
				require.NoError(t, starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), newInterruptInput(chat.ID, wID, rID, interrupting)))
				if tc.failPublish {
					require.True(t, pub.failed.Load())
				}
				latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
				require.NoError(t, err)
				require.Equal(t, database.ChatStatusWaiting, latest.Status)
				rec.requireStateHint(t, chat.ID, latest.SnapshotVersion, database.ChatStatusWaiting)
				if !tc.failPublish {
					rec.requireInterruptionOutcome(t, chat.ID, database.ChatStatusWaiting)
					msgs, err := f.db.GetChatMessagesByChatID(testutil.Context(t, testutil.WaitShort), database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
					require.NoError(t, err)
					require.Len(t, msgs, 1)
				}
			})
		}
	})

	t.Run("BufferedToolCallBecomesSyntheticError", func(t *testing.T) {
		t.Parallel()
		chat := f.createRunningChat(t)
		wID, rID := uuid.New(), uuid.New()
		acquired := acquireChat(t, f, chat.ID, wID, rID)
		starter := newTestTaskStarter(t, f, newTaskSideEffectRecorder())
		key := messagepartbuffer.Key{ChatID: chat.ID, HistoryVersion: acquired.HistoryVersion, GenerationAttempt: acquired.GenerationAttempt}
		require.NoError(t, starter.opts.MessagePartBuffer.CreateEpisode(key))
		callID := "call_" + uuid.NewString()
		require.NoError(t, starter.opts.MessagePartBuffer.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessagePart{
			Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: callID, ToolName: "local_tool", Args: json.RawMessage(`{"value":1}`),
		}))
		interrupting := interruptChat(t, f, chat.ID)
		require.NoError(t, starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), newInterruptInput(chat.ID, wID, rID, interrupting)))

		msgs, err := f.db.GetChatMessagesByChatID(testutil.Context(t, testutil.WaitShort), database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		require.GreaterOrEqual(t, len(msgs), 4)
		require.Equal(t, database.ChatMessageRoleAssistant, msgs[len(msgs)-3].Role)
		require.Equal(t, database.ChatMessageRoleTool, msgs[len(msgs)-2].Role)
		toolParts, err := chatprompt.ParseContent(msgs[len(msgs)-2])
		require.NoError(t, err)
		require.Len(t, toolParts, 1)
		require.Equal(t, codersdk.ChatMessagePartTypeToolResult, toolParts[0].Type)
		require.Equal(t, callID, toolParts[0].ToolCallID)
		require.True(t, toolParts[0].IsError)
	})

	t.Run("PartialAssistantRuntime", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name            string
			startInvocation bool
			wantRuntime     sql.NullInt64
		}{
			{name: "WithModelInvocation", startInvocation: true, wantRuntime: sql.NullInt64{Int64: 1500, Valid: true}},
			{name: "WithoutModelInvocation", startInvocation: false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				chat := f.createRunningChat(t)
				wID, rID := uuid.New(), uuid.New()
				acquired := acquireChat(t, f, chat.ID, wID, rID)
				clock := quartz.NewMock(t)
				starter := newTestTaskStarterWithClock(t, f, newTaskSideEffectRecorder(), clock)
				buf := starter.opts.MessagePartBuffer
				key := messagepartbuffer.Key{ChatID: chat.ID, HistoryVersion: acquired.HistoryVersion, GenerationAttempt: acquired.GenerationAttempt}
				require.NoError(t, buf.CreateEpisode(key))
				if tc.startInvocation {
					clock.Advance(3 * time.Second)
					require.NoError(t, buf.StartModelInvocation(key))
				}
				require.NoError(t, buf.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("partial answer")))
				clock.Advance(1500 * time.Millisecond)
				interrupting := interruptChat(t, f, chat.ID)
				require.NoError(t, starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), newInterruptInput(chat.ID, wID, rID, interrupting)))
				msgs, err := f.db.GetChatMessagesByChatID(testutil.Context(t, testutil.WaitShort), database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
				require.NoError(t, err)
				require.GreaterOrEqual(t, len(msgs), 3)
				assistant := msgs[len(msgs)-2]
				require.Equal(t, database.ChatMessageRoleAssistant, assistant.Role)
				require.Equal(t, tc.wantRuntime, assistant.RuntimeMs)
			})
		}
	})
}

func TestInterruptTask_ToolBatchBilling(t *testing.T) {
	t.Parallel()

	f := newWorkerTestFixture(t)
	type step struct {
		advance  time.Duration
		start    []int
		complete []int
	}
	for _, tc := range []struct {
		name      string
		tools     []string
		dupCallID bool
		steps     []step
		wantMs    int64
		wantCalls int
	}{
		{
			name:  "PartialWindowOnUsageRecord",
			tools: []string{"execute", "wait_agent"},
			steps: []step{
				{advance: 2 * time.Second, start: []int{0, 1}},
				{advance: 3 * time.Second, complete: []int{0}},
				{advance: 5 * time.Second},
			},
			wantMs: 3_000, wantCalls: 1,
		},
		{
			name:   "RunningBilledToolBillsUpToInterrupt",
			tools:  []string{"execute"},
			steps:  []step{{advance: 2 * time.Second, start: []int{0}}, {advance: 7 * time.Second}},
			wantMs: 7_000, wantCalls: 1,
		},
		{
			name:  "UnbilledOnlyBatchBillsNothing",
			tools: []string{"wait_agent"},
			steps: []step{{advance: 2 * time.Second, start: []int{0}}, {advance: 10 * time.Second}},
		},
		{
			name:  "UnstartedSerialCallBillsNothing",
			tools: []string{"wait_agent", "execute"},
			steps: []step{{advance: 2 * time.Second, start: []int{0}}, {advance: 10 * time.Second}},
		},
		{
			name:  "StartedSerialCallBillsFromOwnStart",
			tools: []string{"execute", "wait_agent", "execute"},
			steps: []step{
				{advance: 2 * time.Second, start: []int{0, 1}},
				{advance: 3 * time.Second, complete: []int{0}},
				{advance: 3 * time.Second, complete: []int{1}, start: []int{2}},
				{advance: 2 * time.Second},
			},
			wantMs: 5_000, wantCalls: 2,
		},
		{
			name:      "DuplicateCallIDsKeepOccurrenceStates",
			tools:     []string{"execute", "execute"},
			dupCallID: true,
			steps: []step{
				{advance: 2 * time.Second, start: []int{0, 1}},
				{advance: 3 * time.Second, complete: []int{0}},
				{advance: 3 * time.Second},
			},
			wantMs: 6_000, wantCalls: 2,
		},
		{
			name:      "DuplicateCallIDCompletionStampsOwnOccurrence",
			tools:     []string{"execute", "wait_agent"},
			dupCallID: true,
			steps: []step{
				{advance: 2 * time.Second, start: []int{0, 1}},
				{advance: 3 * time.Second, complete: []int{1}},
				{advance: 3 * time.Second},
			},
			wantMs: 6_000, wantCalls: 1,
		},
		{
			name:      "RejectedDuplicateIDDoesNotStealDispatched",
			tools:     []string{"execute", "wait_agent"},
			dupCallID: true,
			steps:     []step{{advance: 2 * time.Second, start: []int{1}}, {advance: 10 * time.Second}},
		},
		{
			name:  "RejectedCallBillsNothing",
			tools: []string{"execute", "wait_agent"},
			steps: []step{{advance: 2 * time.Second, start: []int{1}}, {advance: 10 * time.Second}},
		},
		{
			name:  "NoLiveBatchHasNoRuntime",
			tools: []string{"execute"},
			steps: []step{{advance: 10 * time.Second}},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sharedID := "call_" + uuid.NewString()
			calls := make([]codersdk.ChatMessagePart, len(tc.tools))
			for i, name := range tc.tools {
				id := "call_" + uuid.NewString()
				if tc.dupCallID {
					id = sharedID
				}
				calls[i] = codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: id, ToolName: name, Args: json.RawMessage(`{}`)}
			}
			batch := interruptedBatchFixture(t, f, calls)
			buf := batch.starter.opts.MessagePartBuffer
			for _, st := range tc.steps {
				batch.clock.Advance(st.advance)
				for _, idx := range st.complete {
					require.NoError(t, buf.RecordToolCompletion(batch.key, idx, batch.clock.Now()))
				}
				for _, idx := range st.start {
					require.NoError(t, buf.RecordToolStart(batch.key, idx, batch.clock.Now()))
				}
			}
			msgs := batch.interrupt(t, f)
			for _, msg := range msgs {
				if msg.Role == database.ChatMessageRoleTool {
					require.False(t, msg.RuntimeMs.Valid)
				}
			}
			if tc.wantCalls > 0 {
				requireSingleBatchUsageRecord(t, f, batch.chat.ID, tc.wantMs, tc.wantCalls)
			} else {
				require.Empty(t, batchUsageRecords(t, f, batch.chat.ID))
			}
		})
	}
}

func TestInterruptTask_CancelsUnresolvedToolCallsOnAgent(t *testing.T) {
	t.Parallel()

	saved := func(status int, body string) workspacesdk.CancelToolCallResponse {
		return workspacesdk.CancelToolCallResponse{Received: true, Status: status, ContentType: "application/json", Body: []byte(body)}
	}
	exitCode := 0
	tests := []struct {
		name          string
		toolName      string
		notCancelable bool
		cancel        workspacesdk.CancelToolCallResponse
		cancelErr     error
		cancelPanics  bool
		output        *workspacesdk.ProcessOutputResponse
		outputErr     error
		wantError     bool
		want          string
	}{
		{name: "ExecuteNotReceived", toolName: "execute", outputErr: codersdk.NewError(http.StatusNotFound, codersdk.Response{}), wantError: true, want: `{"error":"tool call was canceled before it ran; no changes were made"}`},
		{name: "ExecuteNoRecordProcessCanceled", toolName: "execute", output: &workspacesdk.ProcessOutputResponse{Output: "partial", Canceled: true}, want: `{"canceled":true,"error":"tool call was canceled while running","exit_code":-1,"output":"partial","success":false}`},
		{name: "ExecuteNoRecordOutputError", toolName: "execute", outputErr: xerrors.New("connection reset"), wantError: true, want: interruptedToolResultErrorMessage},
		{name: "EditNotReceived", toolName: "edit_files", wantError: true, want: "tool call was canceled before it ran; no changes were made"},
		{name: "ExecuteStartError", toolName: "execute", cancel: saved(http.StatusInternalServerError, `{"message":"no shell"}`), want: `"error":"start process: unexpected status code 500: no shell"`},
		{name: "EditError", toolName: "edit_files", cancel: saved(http.StatusBadRequest, `{"message":"old_text not found"}`), wantError: true, want: "old_text not found"},
		{name: "ExecuteExited", toolName: "execute", cancel: saved(http.StatusOK, `{}`), output: &workspacesdk.ProcessOutputResponse{Output: "done", ExitCode: &exitCode}, want: `{"exit_code":0,"output":"done","success":true}`},
		{name: "EditApplied", toolName: "edit_files", cancel: saved(http.StatusOK, `{"files":[{"path":"/a","diff":"d"}]}`), want: `{"files":[{"diff":"d","path":"/a"}],"ok":true}`},
		{name: "EditAppliedTruncated", toolName: "edit_files", cancel: saved(http.StatusOK, `{"files":[{"path":"/a","diff":"`+strings.Repeat("d", 64<<10)+`"}]}`), want: "Coder truncated"},
		{name: "CancelError", toolName: "write_file", cancelErr: xerrors.New("unexpected status code 404"), wantError: true, want: interruptedToolResultErrorMessage},
		{name: "CancelPanic", toolName: "execute", cancelPanics: true, wantError: true, want: interruptedToolResultErrorMessage},
		{name: "OtherTool", toolName: "read_file", notCancelable: true, wantError: true, want: interruptedToolResultErrorMessage},
	}

	f := newWorkerTestFixture(t)
	calls := make([]codersdk.ChatMessagePart, 0, len(tests))
	for _, tc := range tests {
		calls = append(calls, codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "call_" + tc.name, ToolName: tc.toolName, Args: json.RawMessage(`{}`)})
	}
	batch := interruptedBatchFixture(t, f, calls)
	ctx := testutil.Context(t, testutil.WaitLong)
	ws := dbfake.WorkspaceBuild(t, f.db, database.WorkspaceTable{OrganizationID: f.org.ID, OwnerID: f.user.ID}).WithAgent().Do()
	_, err := f.db.UpdateChatWorkspaceBinding(ctx, database.UpdateChatWorkspaceBindingParams{
		ID: batch.chat.ID, WorkspaceID: uuid.NullUUID{UUID: ws.Workspace.ID, Valid: true},
		BuildID: uuid.NullUUID{UUID: ws.Build.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: ws.Agents[0].ID, Valid: true},
	})
	require.NoError(t, err)
	msgs, err := f.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: batch.chat.ID})
	require.NoError(t, err)
	assistantID := msgs[len(msgs)-1].ID

	var pending atomic.Int64
	for _, tc := range tests {
		if !tc.notCancelable {
			pending.Add(1)
		}
	}
	allReceived := make(chan struct{})
	conn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
	conn.EXPECT().SetExtraHeaders(gomock.Any())
	for _, tc := range tests {
		if tc.notCancelable {
			continue
		}
		id := chattool.ToolCallID(batch.chat.ID, assistantID, "call_"+tc.name)
		conn.EXPECT().CancelToolCall(gomock.Any(), id).DoAndReturn(func(ctx context.Context, _ uuid.UUID) (workspacesdk.CancelToolCallResponse, error) {
			if pending.Add(-1) == 0 {
				close(allReceived)
			}
			select {
			case <-allReceived:
				if tc.cancelPanics {
					panic("cancel panicked")
				}
				return tc.cancel, tc.cancelErr
			case <-ctx.Done():
				return workspacesdk.CancelToolCallResponse{}, ctx.Err()
			}
		})
		if tc.output != nil || tc.outputErr != nil {
			var out workspacesdk.ProcessOutputResponse
			if tc.output != nil {
				out = *tc.output
			}
			conn.EXPECT().ProcessOutput(gomock.Any(), id.String(), &workspacesdk.ProcessOutputOptions{Wait: true}).Return(out, tc.outputErr)
		}
	}
	batch.starter.server.agentConnFn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
		return conn, func() {}, nil
	}

	msgs = batch.interrupt(t, f)
	for _, tc := range tests {
		parts, err := chatprompt.ParseContent(findToolResultMessage(t, msgs, "call_"+tc.name))
		require.NoError(t, err)
		require.Len(t, parts, 1)
		assert.Equal(t, tc.wantError, parts[0].IsError, tc.name)
		var result any
		require.NoError(t, json.Unmarshal(parts[0].Result, &result))
		got, err := json.Marshal(result)
		require.NoError(t, err)
		assert.Contains(t, string(got), tc.want, tc.name)
	}
}

func TestStartGeneration_CancelsDeletedToolCallsOnAgent(t *testing.T) {
	t.Parallel()

	call := func(toolName string) codersdk.ChatMessagePart {
		return codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "call_" + toolName, ToolName: toolName, Args: json.RawMessage(`{}`)}
	}
	result := func(toolName string) codersdk.ChatMessagePart {
		return codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: "call_" + toolName, ToolName: toolName, Result: json.RawMessage(`{}`)}
	}
	f := newWorkerTestFixture(t)
	for _, tc := range []struct {
		name      string
		build     func(t *testing.T, h *deletedToolCallsHistory)
		cancelErr error
		want      []string
	}{
		{name: "DeletedUnresolvedCalls", build: func(t *testing.T, h *deletedToolCallsHistory) {
			h.assistant(t, call("execute"), call("edit_files"), call("write_file"), call("read_file"))
			h.editPrompt(t)
		}, want: []string{"execute", "edit_files", "write_file"}},
		{name: "DeletedResolvedCalls", build: func(t *testing.T, h *deletedToolCallsHistory) {
			h.assistant(t, call("execute"), call("write_file"))
			h.commit(t, database.ChatMessageRoleTool, database.ChatMessageVisibilityBoth, result("execute"))
			h.commit(t, database.ChatMessageRoleTool, database.ChatMessageVisibilityModel, result("write_file"))
			h.editPrompt(t)
		}},
		{name: "SecondEditBeforeFirstStep", build: func(t *testing.T, h *deletedToolCallsHistory) {
			h.assistant(t, call("execute"))
			h.editPrompt(t)
			h.editPrompt(t)
		}, want: []string{"execute"}},
		{name: "TurnWithoutEdit", build: func(t *testing.T, h *deletedToolCallsHistory) {
			h.assistant(t, call("execute"))
			h.commit(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("next"))
		}},
		{name: "UnresolvedCallBeforeEditedMessage", build: func(t *testing.T, h *deletedToolCallsHistory) {
			h.assistant(t, call("read_file"))
			h.commit(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("next"))
			h.assistant(t, call("execute"))
			h.editPrompt(t)
		}, want: []string{"execute"}},
		{name: "SecondStep", build: func(t *testing.T, h *deletedToolCallsHistory) {
			h.assistant(t, call("execute"))
			h.editPrompt(t)
			h.assistant(t, codersdk.ChatMessageText("done"))
		}},
		{name: "CancelError", build: func(t *testing.T, h *deletedToolCallsHistory) {
			h.assistant(t, call("execute"), call("edit_files"))
			h.editPrompt(t)
		}, cancelErr: xerrors.New("unexpected status code 404"), want: []string{"execute", "edit_files"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			chat := f.createRunningChat(t)
			ws := dbfake.WorkspaceBuild(t, f.db, database.WorkspaceTable{OrganizationID: f.org.ID, OwnerID: f.user.ID}).WithAgent().Do()
			_, err := f.db.UpdateChatWorkspaceBinding(ctx, database.UpdateChatWorkspaceBindingParams{
				ID: chat.ID, WorkspaceID: uuid.NullUUID{UUID: ws.Workspace.ID, Valid: true},
				BuildID: uuid.NullUUID{UUID: ws.Build.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: ws.Agents[0].ID, Valid: true},
			})
			require.NoError(t, err)
			wID, rID := uuid.New(), uuid.New()
			acquireChat(t, f, chat.ID, wID, rID)
			h := &deletedToolCallsHistory{f: f, machine: chatstate.NewChatMachine(f.db, f.pubsub, chat.ID), chatID: chat.ID}
			tc.build(t, h)

			conn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
			if len(tc.want) > 0 {
				conn.EXPECT().SetExtraHeaders(gomock.Any())
			}
			for _, toolName := range tc.want {
				id := chattool.ToolCallID(chat.ID, h.toolCallMessageID, "call_"+toolName)
				conn.EXPECT().CancelToolCall(gomock.Any(), id).DoAndReturn(func(ctx context.Context, _ uuid.UUID) (workspacesdk.CancelToolCallResponse, error) {
					cur, err := f.db.GetChatByID(ctx, chat.ID)
					if assert.NoError(t, err) {
						assert.Equal(t, database.ChatStatusRunning, cur.Status)
						assert.False(t, cur.LastError.Valid)
					}
					return workspacesdk.CancelToolCallResponse{}, tc.cancelErr
				})
				if toolName == "execute" && tc.cancelErr == nil {
					conn.EXPECT().ProcessOutput(gomock.Any(), id.String(), gomock.Any()).Return(workspacesdk.ProcessOutputResponse{}, codersdk.NewError(http.StatusNotFound, codersdk.Response{}))
				}
			}
			var dials atomic.Int64
			sink := testutil.NewFakeSink(t)
			starter := newTestTaskStarter(t, f, newTaskSideEffectRecorder())
			starter.opts.Logger = sink.Logger(slog.LevelWarn)
			starter.server.agentConnFn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				dials.Add(1)
				return conn, func() {}, nil
			}
			debugTurn := newRunnerDebugTurn(starter.opts.Logger)
			defer debugTurn.Finalize(ctx)
			cur, err := f.db.GetChatByID(ctx, chat.ID)
			require.NoError(t, err)
			require.NoError(t, starter.StartGeneration(ctx, chatWorkerTaskStartInput{
				ChatID: chat.ID, WorkerID: wID, RunnerID: rID,
				HistoryVersion: cur.HistoryVersion, GenerationAttempt: cur.GenerationAttempt,
				Status: database.ChatStatusRunning, DebugTurn: debugTurn,
			}))
			if len(tc.want) == 0 {
				require.Zero(t, dials.Load())
			}
			cancelWarnings := sink.Entries(func(e slog.SinkEntry) bool { return e.Message == "cancel tool call on agent" })
			if tc.cancelErr != nil {
				require.Len(t, cancelWarnings, len(tc.want))
			} else {
				require.Empty(t, cancelWarnings)
			}
			final, err := f.db.GetChatByID(ctx, chat.ID)
			require.NoError(t, err)
			require.Contains(t, string(final.LastError.RawMessage), "create model")
		})
	}
}

func TestRequiresActionTimeout(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		deadline    sql.NullTime
		forceRun    bool
		failPublish bool
		wantErr     error
		wantWatch   bool
	}{
		{name: "ExpiredCancelsOnly", deadline: sql.NullTime{Time: time.Now().Add(-time.Minute), Valid: true}, wantWatch: true},
		{name: "NullDeadlineCancelsImmediately"},
		{name: "PublishFailureAfterCommitSucceeds", failPublish: true},
		{name: "StaleFenceExitsAfterToolResult", deadline: sql.NullTime{Time: time.Now().Add(-time.Minute), Valid: true}, forceRun: true, wantErr: errTaskExpectedExit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)
			chat := f.createRequiresActionChat(t)
			wID, rID := uuid.New(), uuid.New()
			acquired := acquireChat(t, f, chat.ID, wID, rID)
			updated := f.setRequiresActionDeadline(t, chat.ID, tc.deadline)
			if tc.forceRun {
				forceExecutionStateWithDeadline(t, f, chat.ID, database.ChatStatusRunning, false, &sql.NullTime{})
			}
			rec := newTaskSideEffectRecorder()
			starter := newTestTaskStarter(t, f, rec)
			var pub *failingChatStatePubsub
			if tc.failPublish {
				pub = failFirstChatStatePublish(starter, chat.ID)
			}
			err := starter.StartRequiresActionTimeout(testutil.Context(t, testutil.WaitLong), chatWorkerTaskStartInput{
				ChatID: chat.ID, WorkerID: wID, RunnerID: rID,
				HistoryVersion: acquired.HistoryVersion, Status: database.ChatStatusRequiresAction,
				RequiresActionDeadlineAt: updated.RequiresActionDeadlineAt,
			})
			if tc.failPublish {
				require.True(t, pub.failed.Load())
			}
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				rec.requireStateHintCount(t, 0)
				f.requireNoWatchEvents(t)
				return
			}
			require.NoError(t, err)
			latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
			require.NoError(t, err)
			require.Equal(t, database.ChatStatusRunning, latest.Status)
			require.False(t, latest.RequiresActionDeadlineAt.Valid)
			rec.requireStateHint(t, chat.ID, latest.SnapshotVersion, database.ChatStatusRunning)
			if tc.wantWatch {
				f.requireWatchEvent(t, chat.ID, codersdk.ChatWatchEventKindStatusChange)
			}
		})
	}
}

func TestAbandonTask(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name        string
		reacquire   bool
		forceStatus database.ChatStatus
		inputStatus database.ChatStatus
		wantErr     error
	}{
		{name: "AbandonOnly", inputStatus: database.ChatStatusRunning},
		{name: "OwnershipMismatchRequestsCleanup", reacquire: true, inputStatus: database.ChatStatusRunning},
		{name: "StaleStatusFenceExits", forceStatus: database.ChatStatusInterrupting, inputStatus: database.ChatStatusWaiting, wantErr: errTaskExpectedExit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)
			chat := f.createRunningChat(t)
			wID, rID := uuid.New(), uuid.New()
			acquired := acquireChat(t, f, chat.ID, wID, rID)
			hv := acquired.HistoryVersion
			otherW, otherR := uuid.New(), uuid.New()
			if tc.reacquire {
				hv = acquireChat(t, f, chat.ID, otherW, otherR).HistoryVersion
			}
			if tc.forceStatus != "" {
				forceExecutionState(t, f, chat.ID, tc.forceStatus, false)
			}
			rec := newTaskSideEffectRecorder()
			starter := newTestTaskStarter(t, f, rec)
			err := starter.StartAbandon(testutil.Context(t, testutil.WaitLong), chatWorkerTaskStartInput{
				ChatID: chat.ID, WorkerID: wID, RunnerID: rID, HistoryVersion: hv, Status: tc.inputStatus,
			})
			latest, getErr := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
			require.NoError(t, getErr)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.True(t, latest.WorkerID.Valid && latest.RunnerID.Valid)
				require.Equal(t, tc.forceStatus, latest.Status)
				rec.requireCleanupCount(t, 0)
				return
			}
			require.NoError(t, err)
			rec.requireCleanup(t, chat.ID, rID)
			if tc.reacquire {
				require.Equal(t, otherW, latest.WorkerID.UUID)
				require.Equal(t, otherR, latest.RunnerID.UUID)
			} else {
				require.False(t, latest.WorkerID.Valid || latest.RunnerID.Valid)
				rec.requireStateHintCount(t, 0)
				f.requireNoWatchEvents(t)
			}
		})
	}
}

func TestGenerationTask_RecordRetryState(t *testing.T) {
	t.Parallel()

	f := newWorkerTestFixture(t)
	newSetup := func(t *testing.T, opts ...internalTestServerOpt) (database.Chat, *chatstate.ChatMachine, *taskStarter, *taskSideEffectRecorder, chatWorkerTaskStartInput) {
		t.Helper()
		chat := f.createRunningChat(t)
		wID, rID := uuid.New(), uuid.New()
		acquired := acquireChat(t, f, chat.ID, wID, rID)
		rec := newTaskSideEffectRecorder()
		starter := newTestTaskStarter(t, f, rec, opts...)
		return chat, chatstate.NewChatMachine(f.db, f.pubsub, chat.ID), starter, rec, chatWorkerTaskStartInput{
			ChatID: chat.ID, WorkerID: wID, RunnerID: rID,
			HistoryVersion: acquired.HistoryVersion, Status: database.ChatStatusRunning,
		}
	}
	timeoutErr := chaterror.ClassifiedError{
		Message: "OpenAI is temporarily unavailable.", Kind: codersdk.ChatErrorKindTimeout, Provider: "openai", Retryable: true,
	}

	t.Run("FirstAndDurableAttempt", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			attempts int
			err      chaterror.ClassifiedError
		}{
			{name: "FirstAttempt", attempts: 1, err: chaterror.ClassifiedError{
				Message: "OpenAI is rate limiting requests.", Kind: codersdk.ChatErrorKindRateLimit, Provider: "openai", Retryable: true, StatusCode: 429,
			}},
			{name: "ThirdAttempt", attempts: 3, err: timeoutErr},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				chat, machine, starter, rec, input := newSetup(t)
				for range tc.attempts {
					attempt, err := starter.beginGenerationAttempt(ctx, machine, input)
					require.NoError(t, err)
					attempt.closeEpisode()
					require.Positive(t, attempt.number)
				}
				before, err := f.db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.False(t, before.RetryState.Valid)

				decision, err := starter.recordGenerationRetry(ctx, machine, input, tc.err)
				require.NoError(t, err)
				require.True(t, decision.retry)
				require.EqualValues(t, tc.attempts, decision.generationAttempt)
				require.Equal(t, chatretry.Delay(tc.attempts-1), decision.delay)

				latest, err := f.db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.True(t, latest.RetryState.Valid)
				require.Equal(t, latest.SnapshotVersion, latest.RetryStateVersion)
				require.Greater(t, latest.RetryStateVersion, before.RetryStateVersion)
				require.Equal(t, before.GenerationAttempt, latest.GenerationAttempt)
				rec.requireStateHintCount(t, 0)

				var payload codersdk.ChatStreamRetry
				require.NoError(t, json.Unmarshal(latest.RetryState.RawMessage, &payload))
				require.Equal(t, tc.attempts, payload.Attempt)
				require.Equal(t, chatretry.Delay(tc.attempts-1).Milliseconds(), payload.DelayMs)
				require.Equal(t, tc.err.Message, payload.Error)
				require.Equal(t, tc.err.Kind, payload.Kind)
				require.Equal(t, tc.err.Provider, payload.Provider)
				require.Equal(t, tc.err.StatusCode, payload.StatusCode)
				require.False(t, payload.RetryingAt.IsZero())
			})
		}
	})

	t.Run("HonorsConfiguredRetries", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name       string
			limits     Limits
			maxRetries int
		}{
			{name: "Default", maxRetries: codersdk.DefaultChatMaxGenerationRetries},
			{name: "ConfiguredOne", limits: Limits{MaxGenerationRetries: 1}, maxRetries: 1},
			{name: "ConfiguredThree", limits: Limits{MaxGenerationRetries: 3}, maxRetries: 3},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				_, machine, starter, _, input := newSetup(t, withInternalTestServerLimits(tc.limits))
				for failure := 1; failure <= tc.maxRetries+1; failure++ {
					attempt, err := starter.beginGenerationAttempt(ctx, machine, input)
					require.NoError(t, err)
					attempt.closeEpisode()
					decision, err := starter.recordGenerationRetry(ctx, machine, input, timeoutErr)
					require.NoError(t, err)
					require.Equal(t, failure <= tc.maxRetries, decision.retry, "failure %d", failure)
					require.EqualValues(t, failure, decision.generationAttempt)
				}
			})
		}
	})

	t.Run("ClearedByNextAttempt", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		chat, machine, starter, _, input := newSetup(t)
		attempt, err := starter.beginGenerationAttempt(ctx, machine, input)
		require.NoError(t, err)
		attempt.closeEpisode()
		_, err = starter.recordGenerationRetry(ctx, machine, input, timeoutErr)
		require.NoError(t, err)
		withRetry, err := f.db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, withRetry.RetryState.Valid)

		attempt, err = starter.beginGenerationAttempt(ctx, machine, input)
		require.NoError(t, err)
		attempt.closeEpisode()
		require.Equal(t, int64(2), attempt.number)
		after, err := f.db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, after.RetryState.Valid)
		require.Equal(t, after.SnapshotVersion, after.RetryStateVersion)
		require.Greater(t, after.RetryStateVersion, withRetry.RetryStateVersion)
	})

	t.Run("StaleFenceExits", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		chat, machine, starter, _, input := newSetup(t)
		attempt, err := starter.beginGenerationAttempt(ctx, machine, input)
		require.NoError(t, err)
		attempt.closeEpisode()
		otherW, otherR := uuid.New(), uuid.New()
		acquireChat(t, f, chat.ID, otherW, otherR)
		_, err = starter.recordGenerationRetry(ctx, machine, input, timeoutErr)
		require.ErrorIs(t, err, errTaskExpectedExit)
		latest, err := f.db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, latest.RetryState.Valid)
		require.Equal(t, otherW, latest.WorkerID.UUID)
		require.Equal(t, otherR, latest.RunnerID.UUID)
	})
}

func TestRunner_StartsRealTasks(t *testing.T) {
	t.Parallel()

	t.Run("Interrupt", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		worker := startRealTaskWorker(t, f)
		waitOwnedChat(t, f, chat.ID, worker.opts.WorkerID)
		interruptChat(t, f, chat.ID)
		testutil.Eventually(testutil.Context(t, testutil.WaitLong), t, func(ctx context.Context) bool {
			latest, err := f.db.GetChatByID(ctx, chat.ID)
			return err == nil && latest.Status == database.ChatStatusRunning
		}, testutil.IntervalFast)
		latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
		require.NoError(t, err)
		require.Equal(t, worker.opts.WorkerID, latest.WorkerID.UUID)
		f.requireWatchEvent(t, chat.ID, codersdk.ChatWatchEventKindStatusChange)
	})

	t.Run("RequiresActionTimeout", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRequiresActionChat(t)
		f.setRequiresActionDeadline(t, chat.ID, sql.NullTime{Time: time.Now().Add(-time.Minute), Valid: true})
		worker := startRealTaskWorker(t, f)
		testutil.Eventually(testutil.Context(t, testutil.WaitLong), t, func(ctx context.Context) bool {
			latest, err := f.db.GetChatByID(ctx, chat.ID)
			return err == nil && latest.Status == database.ChatStatusRunning && latest.WorkerID.Valid && latest.WorkerID.UUID == worker.opts.WorkerID
		}, testutil.IntervalFast)
		latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
		require.NoError(t, err)
		require.True(t, latest.RunnerID.Valid)
		f.requireWatchEvent(t, chat.ID, codersdk.ChatWatchEventKindStatusChange)
	})

	t.Run("Abandon", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		worker := startRealTaskWorker(t, f)
		waitOwnedChat(t, f, chat.ID, worker.opts.WorkerID)
		updated := forceExecutionState(t, f, chat.ID, database.ChatStatusError, false)
		publishChatUpdate(t, f, updated)
		testutil.Eventually(testutil.Context(t, testutil.WaitLong), t, func(ctx context.Context) bool {
			latest, err := f.db.GetChatByID(ctx, chat.ID)
			return err == nil && !latest.WorkerID.Valid && !latest.RunnerID.Valid
		}, testutil.IntervalFast)
	})
}

func entriesWithMessage(sink *testutil.FakeSink, message string) []slog.SinkEntry {
	return sink.Entries(func(e slog.SinkEntry) bool { return e.Message == message })
}

func sinkFieldValue(t *testing.T, fields slog.Map, name string) string {
	t.Helper()
	for _, f := range fields {
		if f.Name == name {
			return fmt.Sprint(f.Value)
		}
	}
	t.Fatalf("missing log field %q", name)
	return ""
}

type interruptedBatch struct {
	chat     database.Chat
	starter  *taskStarter
	clock    *quartz.Mock
	key      messagepartbuffer.Key
	workerID uuid.UUID
	runnerID uuid.UUID
}

func interruptedBatchFixture(t *testing.T, f *workerTestFixture, calls []codersdk.ChatMessagePart) interruptedBatch {
	t.Helper()
	chat := f.createRunningChat(t)
	raw, err := chatprompt.MarshalParts(calls)
	require.NoError(t, err)
	machine := chatstate.NewChatMachine(f.db, f.pubsub, chat.ID)
	_, err = machine.Update(testutil.Context(t, testutil.WaitShort), func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{{
			Role: database.ChatMessageRoleAssistant, Content: raw, Visibility: database.ChatMessageVisibilityBoth,
			ContentVersion: chatprompt.CurrentContentVersion, ModelConfigID: uuid.NullUUID{UUID: f.model.ID, Valid: true},
		}}})
		return err
	})
	require.NoError(t, err)
	wID, rID := uuid.New(), uuid.New()
	acquired := acquireChat(t, f, chat.ID, wID, rID)
	clock := quartz.NewMock(t)
	starter := newTestTaskStarterWithClock(t, f, newTaskSideEffectRecorder(), clock)
	key := messagepartbuffer.Key{ChatID: chat.ID, HistoryVersion: acquired.HistoryVersion, GenerationAttempt: acquired.GenerationAttempt}
	require.NoError(t, starter.opts.MessagePartBuffer.CreateEpisode(key))
	return interruptedBatch{chat: chat, starter: starter, clock: clock, key: key, workerID: wID, runnerID: rID}
}

func (b interruptedBatch) interrupt(t *testing.T, f *workerTestFixture) []database.ChatMessage {
	t.Helper()
	interrupting := interruptChat(t, f, b.chat.ID)
	require.NoError(t, b.starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), chatWorkerTaskStartInput{
		ChatID: b.chat.ID, WorkerID: b.workerID, RunnerID: b.runnerID,
		HistoryVersion: interrupting.HistoryVersion, GenerationAttempt: interrupting.GenerationAttempt,
		Status: database.ChatStatusInterrupting,
	}))
	msgs, err := f.db.GetChatMessagesByChatID(testutil.Context(t, testutil.WaitShort), database.GetChatMessagesByChatIDParams{ChatID: b.chat.ID})
	require.NoError(t, err)
	return msgs
}

func findToolResultMessage(t *testing.T, messages []database.ChatMessage, toolCallID string) database.ChatMessage {
	t.Helper()
	for _, msg := range messages {
		if msg.Role != database.ChatMessageRoleTool {
			continue
		}
		parts, err := chatprompt.ParseContent(msg)
		require.NoError(t, err)
		for _, part := range parts {
			if part.Type == codersdk.ChatMessagePartTypeToolResult && part.ToolCallID == toolCallID {
				return msg
			}
		}
	}
	t.Fatalf("no tool result message for call %s", toolCallID)
	return database.ChatMessage{}
}

func batchUsageRecords(t *testing.T, f *workerTestFixture, chatID uuid.UUID) []database.ChatMessage {
	t.Helper()
	rows, err := f.db.GetChatMessagesForPromptByChatID(testutil.Context(t, testutil.WaitShort), chatID)
	require.NoError(t, err)
	var records []database.ChatMessage
	for _, msg := range rows {
		if msg.Role == database.ChatMessageRoleTool && msg.Visibility == database.ChatMessageVisibilityModel {
			records = append(records, msg)
		}
	}
	return records
}

func requireSingleBatchUsageRecord(t *testing.T, f *workerTestFixture, chatID uuid.UUID, billedMs int64, billedCalls int) {
	t.Helper()
	records := batchUsageRecords(t, f, chatID)
	require.Len(t, records, 1)
	require.Equal(t, sql.NullInt64{Int64: billedMs, Valid: true}, records[0].RuntimeMs)
	parts, err := chatprompt.ParseContent(records[0])
	require.NoError(t, err)
	require.Len(t, parts, 1)
	require.Equal(t, toolBatchUsagePartType, parts[0].Type)
	require.JSONEq(t, fmt.Sprintf(`{"billed_ms":%d,"billed_calls":%d}`, billedMs, billedCalls), string(parts[0].Result))
}

type deletedToolCallsHistory struct {
	f                 *workerTestFixture
	machine           *chatstate.ChatMachine
	chatID            uuid.UUID
	toolCallMessageID int64
}

func (h *deletedToolCallsHistory) commit(t *testing.T, role database.ChatMessageRole, visibility database.ChatMessageVisibility, parts ...codersdk.ChatMessagePart) database.ChatMessage {
	t.Helper()
	raw, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	var inserted []database.ChatMessage
	_, err = h.machine.Update(testutil.Context(t, testutil.WaitShort), func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		res, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{{
			Role: role, Content: raw, Visibility: visibility,
			ContentVersion: chatprompt.CurrentContentVersion, ModelConfigID: uuid.NullUUID{UUID: h.f.model.ID, Valid: true},
		}}})
		inserted = res.InsertedMessages
		return err
	})
	require.NoError(t, err)
	require.Len(t, inserted, 1)
	return inserted[0]
}

func (h *deletedToolCallsHistory) assistant(t *testing.T, parts ...codersdk.ChatMessagePart) {
	t.Helper()
	msg := h.commit(t, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, parts...)
	if slices.ContainsFunc(parts, func(p codersdk.ChatMessagePart) bool { return p.Type == codersdk.ChatMessagePartTypeToolCall }) {
		h.toolCallMessageID = msg.ID
	}
}

func (h *deletedToolCallsHistory) editPrompt(t *testing.T) {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	msgs, err := h.f.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: h.chatID})
	require.NoError(t, err)
	content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")})
	require.NoError(t, err)
	_, err = h.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.EditMessage(chatstate.EditMessageInput{MessageID: msgs[lastUserPromptIndex(msgs)].ID, CreatedBy: h.f.user.ID, Content: content})
		return err
	})
	require.NoError(t, err)
}

type failingChatStatePubsub struct {
	chatWorkerPubsub
	channel string
	failed  atomic.Bool
}

func (p *failingChatStatePubsub) Publish(event string, message []byte) error {
	if event == p.channel && p.failed.CompareAndSwap(false, true) {
		return xerrors.New("injected chat state publish failure")
	}
	return p.chatWorkerPubsub.Publish(event, message)
}

func failFirstChatStatePublish(starter *taskStarter, chatID uuid.UUID) *failingChatStatePubsub {
	p := &failingChatStatePubsub{chatWorkerPubsub: starter.opts.Pubsub, channel: coderdpubsub.ChatStateUpdateChannel(chatID)}
	starter.opts.Pubsub = p
	return p
}

func (f *workerTestFixture) setRequiresActionDeadline(t *testing.T, chatID uuid.UUID, deadline sql.NullTime) database.Chat {
	t.Helper()
	chat, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chatID)
	require.NoError(t, err)
	return forceExecutionStateWithDeadline(t, f, chatID, chat.Status, chat.Archived, &deadline)
}

func (f *workerTestFixture) requireWatchEvent(t *testing.T, chatID uuid.UUID, kind codersdk.ChatWatchEventKind) {
	t.Helper()
	testutil.Eventually(testutil.Context(t, testutil.WaitLong), t, func(_ context.Context) bool {
		for _, event := range f.pubsub.watchEvents(t) {
			if event.Kind == kind && event.Chat.ID == chatID {
				return true
			}
		}
		return false
	}, testutil.IntervalFast)
}

func (f *workerTestFixture) requireNoWatchEvents(t *testing.T) {
	t.Helper()
	require.Empty(t, f.pubsub.watchEvents(t))
}

func startRealTaskWorker(t *testing.T, f *workerTestFixture) *chatWorker {
	t.Helper()
	buffer := messagepartbuffer.New(messagepartbuffer.Options{})
	t.Cleanup(buffer.Close)
	opts := testOptions(t, f, nil)
	opts.TaskStarter = nil
	opts.Logger = slog.Make()
	opts.MessagePartBuffer = buffer
	opts.TaskRetryInitialBackoff = time.Millisecond
	opts.TaskRetryMaxBackoff = time.Millisecond
	worker, err := newChatWorker(newUnstartedServer(t, f.pubsub.Pubsub, f.db), opts)
	require.NoError(t, err)
	require.NoError(t, worker.Start(context.Background()))
	t.Cleanup(func() { require.NoError(t, worker.Close()) })
	return worker
}

func waitOwnedChat(t *testing.T, f *workerTestFixture, chatID, workerID uuid.UUID) database.Chat {
	t.Helper()
	var latest database.Chat
	testutil.Eventually(testutil.Context(t, testutil.WaitLong), t, func(ctx context.Context) bool {
		chat, err := f.db.GetChatByID(ctx, chatID)
		if err != nil {
			return false
		}
		latest = chat
		return chat.WorkerID.Valid && chat.WorkerID.UUID == workerID && chat.RunnerID.Valid
	}, testutil.IntervalFast)
	return latest
}

type taskSideEffectRecorder struct {
	mu         sync.Mutex
	hints      []runnerStateUpdate
	cleanups   []runnerKey
	interrupts []interruptionOutcome
}

func newTaskSideEffectRecorder() *taskSideEffectRecorder { return &taskSideEffectRecorder{} }

func (r *taskSideEffectRecorder) routeStateHint(_ context.Context, state runnerStateUpdate) {
	r.mu.Lock()
	r.hints = append(r.hints, state)
	r.mu.Unlock()
}

func (r *taskSideEffectRecorder) requestCleanup(_ context.Context, key runnerKey) {
	r.mu.Lock()
	r.cleanups = append(r.cleanups, key)
	r.mu.Unlock()
}

func (r *taskSideEffectRecorder) afterInterruptionOutcome(_ context.Context, outcome interruptionOutcome) error {
	r.mu.Lock()
	r.interrupts = append(r.interrupts, outcome)
	r.mu.Unlock()
	return nil
}

func (r *taskSideEffectRecorder) requireStateHint(t *testing.T, chatID uuid.UUID, snapshot int64, status database.ChatStatus) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, hint := range r.hints {
		if hint.ChatID == chatID && hint.SnapshotVersion == snapshot && hint.Status == status {
			return
		}
	}
	t.Fatalf("missing state hint chat_id=%s snapshot=%d status=%s hints=%v", chatID, snapshot, status, r.hints)
}

func (r *taskSideEffectRecorder) requireStateHintCount(t *testing.T, count int) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Len(t, r.hints, count)
}

func (r *taskSideEffectRecorder) requireCleanup(t *testing.T, chatID, runnerID uuid.UUID) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, c := range r.cleanups {
		if c.ChatID == chatID && c.RunnerID == runnerID {
			return
		}
	}
	t.Fatalf("missing cleanup chat_id=%s runner_id=%s cleanups=%v", chatID, runnerID, r.cleanups)
}

func (r *taskSideEffectRecorder) requireCleanupCount(t *testing.T, count int) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	require.Len(t, r.cleanups, count)
}

func (r *taskSideEffectRecorder) requireInterruptionOutcome(t *testing.T, chatID uuid.UUID, status database.ChatStatus) {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range r.interrupts {
		if o.Chat.ID == chatID && o.Chat.Status == status {
			return
		}
	}
	t.Fatalf("missing interruption outcome chat_id=%s status=%s outcomes=%v", chatID, status, r.interrupts)
}

func newTestTaskStarter(t *testing.T, f *workerTestFixture, recorder *taskSideEffectRecorder, serverOpts ...internalTestServerOpt) *taskStarter {
	t.Helper()
	return newTestTaskStarterWithClock(t, f, recorder, quartz.NewReal(), serverOpts...)
}

func newTestTaskStarterWithClock(t *testing.T, f *workerTestFixture, recorder *taskSideEffectRecorder, clock quartz.Clock, serverOpts ...internalTestServerOpt) *taskStarter {
	t.Helper()
	buffer := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock})
	t.Cleanup(buffer.Close)
	starter, err := newTaskStarter(newUnstartedServer(t, f.pubsub.Pubsub, f.db, serverOpts...), chatWorkerOptions{
		Store: f.db, Pubsub: f.pubsub, Logger: slog.Make(), Clock: clock, MessagePartBuffer: buffer,
		TaskRetryInitialBackoff: time.Millisecond, TaskRetryMaxBackoff: time.Millisecond,
	}, recorder.routeStateHint, recorder.requestCleanup)
	require.NoError(t, err)
	starter.afterInterruptionOutcome = recorder.afterInterruptionOutcome
	return starter
}
