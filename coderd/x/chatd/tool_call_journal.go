package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	openaicomputeruse "github.com/coder/coder/v2/coderd/x/chatd/chatopenai/computeruse"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk/toolsdk/workspacetools"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/quartz"
)

const (
	recoveryClassWait         = "wait"
	recoveryClassAgentDeduped = "agent_deduped"
	recoveryClassReplayable   = "replayable"
	recoveryClassAtMostOnce   = chatprompt.ToolCallRecoveryClassAtMostOnce

	defaultToolBudget  = 15 * time.Minute
	toolBudgetHeadroom = 2 * time.Minute
	// Covers workspace build (10m) + agent connect (2m) + startup scripts (10m)
	// plus 3m headroom.
	workspaceCreateStartBudget = 25 * time.Minute
	// Covers waiting on an in-progress build (10m) + stop build (10m) plus
	// toolBudgetHeadroom.
	workspaceStopBudget = 22 * time.Minute
	// Minimum budget for any computer call.
	computerMinBudget = 5 * time.Minute
	// Added to stream silence timeout for advisor model calls.
	advisorHeadroom = 5 * time.Minute
	// Bounds detached DB/agent writes during completion, expiry, and cancel.
	journalPersistTimeout = 5 * time.Second
	// Caps duration arithmetic so large user-supplied timeouts cannot overflow
	// int64 nanoseconds or Postgres interval bounds.
	maxBudgetDuration = 24 * time.Hour * 365
)

type readOnlyMCPTool interface {
	IsReadOnlyMCPTool() bool
}

type mcpServerConfigTool interface {
	MCPServerConfigID() uuid.UUID
}

// clampSecondsToDuration converts seconds to a Duration in [0, maxBudgetDuration].
func clampSecondsToDuration(seconds int) time.Duration {
	if seconds <= 0 {
		return 0
	}
	maxSeconds := int64(maxBudgetDuration / time.Second)
	if int64(seconds) >= maxSeconds {
		return maxBudgetDuration
	}
	return time.Duration(seconds) * time.Second
}

// cappedAddDuration returns min(a+b, maxBudgetDuration) without int64 overflow.
func cappedAddDuration(a, b time.Duration) time.Duration {
	a = max(0, min(a, maxBudgetDuration))
	b = max(0, min(b, maxBudgetDuration))
	if a > maxBudgetDuration-b {
		return maxBudgetDuration
	}
	return a + b
}

func classifyToolRecovery(toolName string, tool fantasy.AgentTool) string {
	switch toolName {
	case "wait_agent", "acp_wait_agent", "process_output":
		return recoveryClassWait
	case chattool.ExecuteToolName,
		chattool.WriteFileToolName,
		chattool.EditFilesToolName,
		"process_signal",
		"acp_spawn_agent",
		"acp_message_agent",
		"acp_interrupt_agent":
		return recoveryClassAgentDeduped
	case "read_file",
		"process_list",
		"list_templates",
		"read_template",
		"read_skill",
		"read_skill_file",
		"read_memory",
		"list_agents",
		listSubagentModelsToolName,
		"ask_user_question",
		"open_preview",
		chatadvisor.ToolName,
		"create_workspace",
		"start_workspace",
		"stop_workspace":
		return recoveryClassReplayable
	case spawnAgentToolName,
		"message_agent",
		"interrupt_agent",
		"attach_file",
		"propose_plan",
		"save_memory",
		"delete_memory",
		"consolidate_memory",
		"computer":
		return recoveryClassAtMostOnce
	}
	if _, ok := tool.(*chattool.WorkspaceMCPTool); ok {
		return recoveryClassAgentDeduped
	}
	if ro, ok := tool.(readOnlyMCPTool); ok {
		if ro.IsReadOnlyMCPTool() {
			return recoveryClassReplayable
		}
		return recoveryClassAtMostOnce
	}
	return recoveryClassAtMostOnce
}

// deriveToolCallBudget returns the durable call budget and whether the budget
// equals a wait tool's declared wait duration plus toolBudgetHeadroom
// (hasWaitBudget, used to compute ToolCallBudget.RemainingWait on retry).
func deriveToolCallBudget(toolName, rawInput string, streamSilenceTimeout time.Duration) (budget time.Duration, hasWaitBudget bool) {
	switch toolName {
	case chattool.ExecuteToolName:
		var args chattool.ExecuteArgs
		if err := json.Unmarshal([]byte(rawInput), &args); err != nil {
			return defaultToolBudget, false
		}
		if args.RunInBackground != nil && *args.RunInBackground {
			return defaultToolBudget, false
		}
		if bg, _ := workspacetools.StripBackgroundSuffix(args.Command); bg {
			return defaultToolBudget, false
		}
		declared, err := workspacetools.ResolveExecuteTimeout(args.Timeout, 0)
		if err != nil {
			declared = workspacetools.DefaultExecuteTimeout
		}
		return cappedAddDuration(declared, toolBudgetHeadroom), false

	case "process_output":
		var args chattool.ProcessOutputArgs
		if err := json.Unmarshal([]byte(rawInput), &args); err != nil {
			return cappedAddDuration(workspacetools.DefaultProcessOutputWait, toolBudgetHeadroom), true
		}
		declared, err := workspacetools.ResolveProcessOutputWait(args.WaitTimeout)
		if err != nil {
			declared = workspacetools.DefaultProcessOutputWait
		}
		return cappedAddDuration(declared, toolBudgetHeadroom), true

	case "wait_agent":
		var args waitAgentArgs
		if err := json.Unmarshal([]byte(rawInput), &args); err != nil {
			args = waitAgentArgs{}
		}
		return cappedAddDuration(args.timeout(), toolBudgetHeadroom), true

	case "acp_wait_agent":
		var args acpWaitArgs
		if err := json.Unmarshal([]byte(rawInput), &args); err != nil {
			args = acpWaitArgs{}
		}
		return cappedAddDuration(args.timeout(), toolBudgetHeadroom), true

	case "create_workspace", "start_workspace":
		return workspaceCreateStartBudget, false

	case "stop_workspace":
		return workspaceStopBudget, false

	case "computer":
		waitTotal := computerWaitDuration(rawInput)
		return max(computerMinBudget, cappedAddDuration(waitTotal, toolBudgetHeadroom)), false

	case chatadvisor.ToolName:
		silence := streamSilenceTimeout
		if silence <= 0 {
			silence = chatloop.DefaultStreamSilenceTimeout
		}
		return max(defaultToolBudget, cappedAddDuration(silence, advisorHeadroom)), false

	default:
		return defaultToolBudget, false
	}
}

func computerWaitDuration(rawInput string) time.Duration {
	var single struct {
		Action   string `json:"action"`
		Duration int64  `json:"duration"`
	}
	if err := json.Unmarshal([]byte(rawInput), &single); err == nil && single.Duration > 0 {
		switch single.Action {
		case "wait", "hold_key":
			secs := min(single.Duration, int64(chattool.ComputerUseMaxDurationSeconds))
			return time.Duration(secs) * time.Second
		}
	}
	if parsed, err := openaicomputeruse.ParseInput(rawInput); err == nil && parsed != nil {
		// Sum wait actions directly instead of calling DesktopActions, which
		// requires desktop dimensions we do not have here.
		var total time.Duration
		for _, a := range parsed.Actions {
			if a.Type == "wait" {
				total = cappedAddDuration(total, openaicomputeruse.OpenAIWaitDuration)
			}
		}
		return total
	}
	return 0
}

type journalCallState struct {
	id            uuid.UUID
	recoveryClass string
	budget        time.Duration
	mcpConfigID   uuid.UUID
	startedAt     time.Time
}

type dbToolCallJournal struct {
	store                database.Store
	clock                quartz.Clock
	logger               slog.Logger
	chat                 database.Chat
	runnerID             uuid.UUID
	historyVersion       int64
	messageID            int64
	toolCallIDs          map[string]uuid.UUID
	toolNameToConfigID   map[string]uuid.UUID
	streamSilenceTimeout time.Duration
	agentConnFn          func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error)

	mu    sync.Mutex
	calls map[string]journalCallState
}

func newDBToolCallJournal(
	store database.Store,
	clock quartz.Clock,
	logger slog.Logger,
	chat database.Chat,
	runnerID uuid.UUID,
	historyVersion int64,
	messageID int64,
	toolCallIDs map[string]uuid.UUID,
	toolNameToConfigID map[string]uuid.UUID,
	streamSilenceTimeout time.Duration,
	agentConnFn func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error),
) *dbToolCallJournal {
	if clock == nil {
		clock = quartz.NewReal()
	}
	return &dbToolCallJournal{
		store:                store,
		clock:                clock,
		logger:               logger,
		chat:                 chat,
		runnerID:             runnerID,
		historyVersion:       historyVersion,
		messageID:            messageID,
		toolCallIDs:          toolCallIDs,
		toolNameToConfigID:   toolNameToConfigID,
		streamSilenceTimeout: streamSilenceTimeout,
		agentConnFn:          agentConnFn,
		calls:                make(map[string]journalCallState, len(toolCallIDs)),
	}
}

func journalFenceLostErr(reason error) error {
	return errors.Join(chatloop.ErrJournalFenceLost, errTaskExpectedExit, reason)
}

func dispatchedExpiryReason(recoveryClass string, active bool, deadlineAt, dbNow time.Time) (toolExpiryReason, bool) {
	switch {
	case recoveryClass == recoveryClassAtMostOnce:
		return expiryReasonAtMostOnceResume, true
	case !deadlineAt.After(dbNow):
		return expiryReasonBudgetExceeded, true
	case !active && recoveryClass == recoveryClassAgentDeduped:
		return expiryReasonAtMostOnceResume, true
	default:
		return 0, false
	}
}

// Begin performs a single fenced lookup-or-dispatch in Postgres.
// When input.Active is false (tool missing or inactive), no new row is
// inserted and resumable dispatched rows are left untouched, while completed
// rows replay, terminal rows report fence loss, and non-resumable dispatched
// rows (at_most_once, past deadline_at, or inactive/missing agent_deduped) are
// completed with an indeterminate or expired error receipt.
func (j *dbToolCallJournal) Begin(
	ctx context.Context,
	input chatloop.JournalBeginInput,
) (chatloop.JournalBeginResult, error) {
	tc := input.Call
	callID, ok := j.toolCallIDs[tc.ToolCallID]
	if !ok || callID == uuid.Nil {
		j.logger.Warn(ctx, "skipping tool call journal for call without unique ID",
			slog.F("chat_id", j.chat.ID),
			slog.F("tool_name", tc.ToolName),
			slog.F("tool_call_id", tc.ToolCallID),
		)
		return chatloop.JournalBeginResult{Action: chatloop.JournalActionSkip}, nil
	}

	recoveryClass := classifyToolRecovery(tc.ToolName, input.Tool)
	budget, hasWaitBudget := deriveToolCallBudget(tc.ToolName, tc.Input, j.streamSilenceTimeout)
	mcpConfigID := j.mcpConfigIDFor(tc.ToolName, input.Tool)

	startedAt := input.StartedAt
	if startedAt.IsZero() {
		startedAt = j.clock.Now().UTC()
	}

	budgetMs := max(int64(1), budget.Milliseconds())
	row, err := j.store.DispatchChatToolCall(ctx, database.DispatchChatToolCallParams{
		ChatID:         j.chat.ID,
		RunnerID:       j.runnerID,
		HistoryVersion: j.historyVersion,
		ID:             callID,
		MessageID:      j.messageID,
		ToolName:       tc.ToolName,
		RecoveryClass:  recoveryClass,
		BudgetMs:       budgetMs,
		StartedAt:      startedAt,
		AllowInsert:    input.Active,
	})
	if errors.Is(err, sql.ErrNoRows) {
		return chatloop.JournalBeginResult{}, journalFenceLostErr(xerrors.New("tool call dispatch fence lost"))
	}
	if err != nil {
		return chatloop.JournalBeginResult{}, taskRetryableError{err: xerrors.Errorf("dispatch chat tool call: %w", err)}
	}
	if !row.Found {
		if input.Active {
			return chatloop.JournalBeginResult{}, taskRetryableError{err: xerrors.Errorf("dispatch chat tool call %s raced without visible row", callID)}
		}
		// Fence held, tool is inactive/missing, and no prior row exists: let
		// chatloop return its standard inactive/not-found error.
		return chatloop.JournalBeginResult{Action: chatloop.JournalActionSkip}, nil
	}
	if row.ToolName.String != tc.ToolName {
		return chatloop.JournalBeginResult{}, xerrors.Errorf(
			"chat tool call %s name mismatch: persisted %q, requested %q",
			callID, row.ToolName.String, tc.ToolName,
		)
	}

	rowDispatchedAt := row.DispatchedAt.Time
	rowDeadlineAt := row.DeadlineAt.Time
	rowStartedAt := row.StartedAt.Time
	rowStatus := row.Status.ChatToolCallStatus
	rowRecoveryClass := row.RecoveryClass.String
	persistedBudget := rowDeadlineAt.Sub(rowDispatchedAt)

	switch rowStatus {
	case database.ChatToolCallStatusCompleted:
		return replayResultFromRow(row.Result, rowStartedAt, row.CompletedAt), nil

	case database.ChatToolCallStatusCanceled, database.ChatToolCallStatusCommitted:
		return chatloop.JournalBeginResult{}, journalFenceLostErr(xerrors.Errorf("tool call already %s", rowStatus))

	case database.ChatToolCallStatusDispatched:
		if !row.Inserted {
			if reason, mustExpire := dispatchedExpiryReason(rowRecoveryClass, input.Active, rowDeadlineAt, row.DbNow); mustExpire {
				return j.expireOnResume(ctx, tc, callID, rowRecoveryClass, persistedBudget, mcpConfigID, reason)
			}
			if !input.Active {
				return chatloop.JournalBeginResult{Action: chatloop.JournalActionSkip}, nil
			}
		}
		j.recordCallState(tc.ToolCallID, journalCallState{
			id:            callID,
			recoveryClass: rowRecoveryClass,
			budget:        persistedBudget,
			mcpConfigID:   mcpConfigID,
			startedAt:     rowStartedAt,
		})
		// DispatchChatToolCall wrote started_at under the fence so completion
		// bills only this attempt's active runtime. DispatchedAt remains the
		// original dispatch (mapped onto the runner's local clock) for
		// execute's WallDurationMs.
		now := j.clock.Now()
		localDeadline := now.Add(rowDeadlineAt.Sub(row.DbNow))
		budgetVal := chattool.ToolCallBudget{
			DispatchedAt: now.Add(rowDispatchedAt.Sub(row.DbNow)),
		}
		if hasWaitBudget {
			budgetVal.RemainingWait = max(0, rowDeadlineAt.Add(-toolBudgetHeadroom).Sub(row.DbNow))
			budgetVal.HasWaitBudget = true
		}
		return chatloop.JournalBeginResult{
			Action:        chatloop.JournalActionRun,
			CallContext:   chattool.WithToolCallBudget(ctx, budgetVal),
			LocalDeadline: localDeadline,
			StartedAt:     rowStartedAt,
		}, nil

	default:
		return chatloop.JournalBeginResult{}, xerrors.Errorf("unexpected chat tool call status: %s", rowStatus)
	}
}

// Finish persists the outcome of a tool call started via Begin.
func (j *dbToolCallJournal) Finish(ctx context.Context, input chatloop.JournalFinishInput) (chatloop.JournalFinishResult, error) {
	state, ok := j.callState(input.Call.ToolCallID)
	if !ok {
		return chatloop.JournalFinishResult{}, xerrors.Errorf("missing journal call state for %s", input.Call.ToolCallID)
	}

	completedAt := input.CompletedAt
	if completedAt.IsZero() {
		completedAt = j.clock.Now().UTC()
	}

	// Outer task or batch context canceled: leave the row 'dispatched' so its
	// original deadline_at is preserved on retry and degraded responses from
	// tools that swallow ctx.Err() are not cached. For at_most_once calls that
	// already returned a non-error result, persist that receipt before aborting.
	if input.TaskCtxErr != nil {
		if state.recoveryClass == recoveryClassAtMostOnce && input.RunErr == nil && !input.Response.IsError {
			resp, providerMeta := normalizeForJournal(input)
			if _, err := j.completeCAS(ctx, state, resp, providerMeta, sql.NullTime{Time: completedAt, Valid: true}); err != nil {
				j.logger.Warn(context.WithoutCancel(ctx), "failed to persist completed at_most_once tool call during cancel",
					slog.F("tool_name", input.Call.ToolName),
					slog.F("tool_call_id", input.Call.ToolCallID),
					slog.Error(err),
				)
			}
		}
		return chatloop.JournalFinishResult{}, input.TaskCtxErr
	}

	// Per-call budget expired while outer context is alive. If an at_most_once
	// or wait tool returned a real non-error response as the timer fired
	// (e.g., during post-wait recording cleanup), persist that real response
	// instead of synthesizing an expiry result.
	keepRealResponse := (state.recoveryClass == recoveryClassAtMostOnce || state.recoveryClass == recoveryClassWait) &&
		input.RunErr == nil && !input.Response.IsError
	if input.BudgetExpired && !keepRealResponse {
		resp := j.synthesizeExpiredResponse(ctx, input.Call, state.id, state.recoveryClass, state.budget, expiryReasonBudgetExceeded)
		return j.completeCAS(ctx, state, resp, nil, sql.NullTime{Time: completedAt, Valid: true})
	}

	// Direct Go error while contexts are alive (e.g., hook dispatch errors):
	// leave the row dispatched so chatloop preserves typed error handling.
	if input.RunErr != nil {
		return chatloop.JournalFinishResult{SkipResult: true}, nil
	}

	resp, providerMeta := normalizeForJournal(input)
	return j.completeCAS(ctx, state, resp, providerMeta, sql.NullTime{Time: completedAt, Valid: true})
}

func normalizeForJournal(input chatloop.JournalFinishInput) (fantasy.ToolResponse, json.RawMessage) {
	if input.Normalize != nil {
		return input.Normalize(input.Response)
	}
	return input.Response, nil
}

func (j *dbToolCallJournal) completeCAS(
	ctx context.Context,
	state journalCallState,
	resp fantasy.ToolResponse,
	providerMeta json.RawMessage,
	completedAt sql.NullTime,
) (chatloop.JournalFinishResult, error) {
	record := chatprompt.ToolCallRecord{
		Version:           chatprompt.ToolCallRecordVersion,
		Response:          resp,
		ProviderMetadata:  providerMeta,
		MCPServerConfigID: state.mcpConfigID,
	}
	encoded, err := chatprompt.MarshalToolCallRecord(record)
	if err != nil {
		return chatloop.JournalFinishResult{}, xerrors.Errorf("marshal tool call record: %w", err)
	}

	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), journalPersistTimeout)
	defer cancel()

	row, err := j.store.CompleteChatToolCall(persistCtx, database.CompleteChatToolCallParams{
		Result:      json.RawMessage(encoded),
		CompletedAt: completedAt,
		ID:          state.id,
	})
	if err != nil {
		return chatloop.JournalFinishResult{}, taskRetryableError{err: xerrors.Errorf("complete chat tool call: %w", err)}
	}
	if row.Applied {
		var start, done time.Time
		if completedAt.Valid {
			start = state.startedAt
			done = completedAt.Time
		}
		return chatloop.JournalFinishResult{
			Record:      record,
			StartedAt:   start,
			CompletedAt: done,
			Unbilled:    !completedAt.Valid,
		}, nil
	}

	// CAS missed: CompleteChatToolCall returned the existing row so we can
	// replay a concurrent winner or report fence loss in one round trip.
	switch row.Status {
	case database.ChatToolCallStatusCompleted:
		winRec, decErr := decodeRecordFromNullJSON(row.Result)
		var winStartedAt, winCompletedAt time.Time
		if row.CompletedAt.Valid {
			winStartedAt = row.StartedAt
			winCompletedAt = row.CompletedAt.Time
		}
		return chatloop.JournalFinishResult{
			Record:      winRec,
			DecodeError: decErr,
			StartedAt:   winStartedAt,
			CompletedAt: winCompletedAt,
			Unbilled:    !row.CompletedAt.Valid,
		}, nil
	case database.ChatToolCallStatusCanceled, database.ChatToolCallStatusCommitted:
		return chatloop.JournalFinishResult{}, journalFenceLostErr(xerrors.Errorf("tool call already %s", row.Status))
	default:
		return chatloop.JournalFinishResult{}, xerrors.Errorf("unexpected status %s after complete CAS miss", row.Status)
	}
}

type toolExpiryReason uint8

const (
	expiryReasonBudgetExceeded toolExpiryReason = iota
	expiryReasonAtMostOnceResume
)

// expireOnResume transitions a non-resumable dispatched row to 'completed' with
// completed_at = NULL, indicating the call never ran on this attempt (0ms
// billed).
func (j *dbToolCallJournal) expireOnResume(
	ctx context.Context,
	tc fantasy.ToolCallContent,
	callID uuid.UUID,
	recoveryClass string,
	budget time.Duration,
	mcpConfigID uuid.UUID,
	reason toolExpiryReason,
) (chatloop.JournalBeginResult, error) {
	resp := j.synthesizeExpiredResponse(ctx, tc, callID, recoveryClass, budget, reason)
	res, err := j.completeCAS(ctx, journalCallState{
		id:            callID,
		recoveryClass: recoveryClass,
		budget:        budget,
		mcpConfigID:   mcpConfigID,
	}, resp, nil, sql.NullTime{})
	if err != nil {
		return chatloop.JournalBeginResult{}, err
	}
	return chatloop.JournalBeginResult{
		Action:      chatloop.JournalActionReplay,
		Record:      res.Record,
		DecodeError: res.DecodeError,
		StartedAt:   res.StartedAt,
		CompletedAt: res.CompletedAt,
		Unbilled:    res.Unbilled,
	}, nil
}

func (j *dbToolCallJournal) synthesizeExpiredResponse(
	ctx context.Context,
	tc fantasy.ToolCallContent,
	callID uuid.UUID,
	recoveryClass string,
	budget time.Duration,
	reason toolExpiryReason,
) fantasy.ToolResponse {
	if reason == expiryReasonAtMostOnceResume {
		return fantasy.NewTextErrorResponse(fmt.Sprintf(
			"tool call %s started earlier and its result was not recorded; the operation may still be running or may have completed. Verify current state before retrying.",
			tc.ToolName,
		))
	}

	if recoveryClass == recoveryClassWait {
		return synthesizeWaitExpiredResponse(tc)
	}

	// Do not SIGKILL execute on budget expiry: live execute timeouts leave the
	// process running so the model can inspect or wait on it with process_output.
	if tc.ToolName == chattool.ExecuteToolName {
		msg := fmt.Sprintf(
			"tool call %s exceeded its time budget (%s); operation may have completed or partially applied side effects. Check process %s with process_output or verify workspace state before retrying.",
			tc.ToolName, budget.Round(time.Second), callID.String(),
		)
		payload := workspacetools.ExecuteResult{
			Success:             false,
			ExitCode:            -1,
			Error:               msg,
			BackgroundProcessID: callID.String(),
		}
		// Match workspacetools.Execute / chattool.CancelToolCall: return a
		// top-level ExecuteResult JSON object (not double-wrapped inside
		// {"error": "..."}) so UI renderers can associate background_process_id.
		data, err := json.Marshal(payload)
		if err == nil {
			return fantasy.NewTextResponse(string(data))
		}
		return fantasy.NewTextErrorResponse(msg)
	}

	// For write_file and edit_files, attempt an agent cancel and keep the
	// agent's response only when it is authoritative (authoritative == true).
	// Otherwise (e.g., agent restarted or evicted the record), fall back to
	// the indeterminate budget-exceeded message instead of claiming no changes
	// were made.
	if chattool.CanCancelToolCall(tc.ToolName) {
		if resp, ok := j.bestEffortCancelOnAgent(ctx, callID, tc.ToolName); ok {
			return resp
		}
	}

	return fantasy.NewTextErrorResponse(fmt.Sprintf(
		"tool call %s exceeded its time budget (%s); operation may have completed or partially applied side effects. Verify current state before retrying.",
		tc.ToolName, budget.Round(time.Second),
	))
}

func synthesizeWaitExpiredResponse(tc fantasy.ToolCallContent) fantasy.ToolResponse {
	// Do not fabricate target state (such as status: "running") without
	// observing the target; report timed_out: true with an explicit note to
	// call the wait tool again.
	switch tc.ToolName {
	case "wait_agent":
		var args waitAgentArgs
		if err := json.Unmarshal([]byte(tc.Input), &args); err != nil {
			args = waitAgentArgs{}
		}
		return toolJSONResponse(map[string]any{
			"chat_id":   strings.TrimSpace(args.ChatID),
			"note":      "wait budget expired before target state was read; call wait_agent or list_agents to check current status",
			"timed_out": true,
		})
	case "acp_wait_agent":
		var args acpWaitArgs
		if err := json.Unmarshal([]byte(tc.Input), &args); err != nil {
			args = acpWaitArgs{}
		}
		session := workspacesdk.ACPSessionID{
			HarnessSlug:      args.HarnessID,
			SessionID:        args.SessionID,
			WorkingDirectory: args.WorkingDirectory,
		}
		return (acpToolset{}).waitResponse(session, workspacesdk.ACPSession{}, newACPTranscript(), true)
	case "process_output":
		return toolJSONResponse(workspacetools.ExecuteResult{
			Success: true,
			Note:    "wait budget expired before process state was read; call process_output to check current status",
		})
	default:
		return toolJSONResponse(map[string]any{"timed_out": true})
	}
}

func (j *dbToolCallJournal) bestEffortCancelOnAgent(ctx context.Context, callID uuid.UUID, toolName string) (fantasy.ToolResponse, bool) {
	if j.agentConnFn == nil || !j.chat.AgentID.Valid {
		return fantasy.ToolResponse{}, false
	}
	cancelCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), journalPersistTimeout)
	defer cancel()
	conn, release, err := j.agentConnFn(cancelCtx, j.chat.AgentID.UUID)
	if err != nil {
		j.logger.Warn(cancelCtx, "dial agent to cancel expired tool call",
			slog.F("chat_id", j.chat.ID),
			slog.F("tool_name", toolName),
			slog.Error(err),
		)
		return fantasy.ToolResponse{}, false
	}
	defer release()
	conn.SetExtraHeaders(http.Header{workspacesdk.CoderChatIDHeader: {j.chat.ID.String()}})
	resp, authoritative, err := chattool.CancelToolCallWithStatus(cancelCtx, conn, callID, toolName)
	if err != nil {
		j.logger.Warn(cancelCtx, "cancel expired tool call on agent",
			slog.F("chat_id", j.chat.ID),
			slog.F("tool_name", toolName),
			slog.Error(err),
		)
		return fantasy.ToolResponse{}, false
	}
	if !authoritative {
		return fantasy.ToolResponse{}, false
	}
	return resp, true
}

func replayResultFromRow(raw pqtype.NullRawMessage, startedAt time.Time, completedAt sql.NullTime) chatloop.JournalBeginResult {
	rec, decErr := decodeRecordFromNullJSON(raw)
	// Rows with NULL completed_at (expired on resume without executing) clear
	// StartedAt so billableBatchIntervals skips them (0ms billed).
	var start, done time.Time
	if completedAt.Valid {
		start = startedAt
		done = completedAt.Time
	}
	return chatloop.JournalBeginResult{
		Action:      chatloop.JournalActionReplay,
		Record:      rec,
		DecodeError: decErr,
		StartedAt:   start,
		CompletedAt: done,
		Unbilled:    !completedAt.Valid,
	}
}

func decodeRecordFromNullJSON(raw pqtype.NullRawMessage) (chatprompt.ToolCallRecord, error) {
	if !raw.Valid || len(raw.RawMessage) == 0 {
		return chatprompt.ToolCallRecord{}, xerrors.New("persisted tool call result is empty")
	}
	return chatprompt.UnmarshalToolCallRecord(raw.RawMessage)
}

func (j *dbToolCallJournal) mcpConfigIDFor(toolName string, tool fantasy.AgentTool) uuid.UUID {
	if t, ok := tool.(mcpServerConfigTool); ok {
		if id := t.MCPServerConfigID(); id != uuid.Nil {
			return id
		}
	}
	if len(j.toolNameToConfigID) > 0 {
		return j.toolNameToConfigID[toolName]
	}
	return uuid.Nil
}

func (j *dbToolCallJournal) recordCallState(providerCallID string, state journalCallState) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.calls[providerCallID] = state
}

func (j *dbToolCallJournal) callState(providerCallID string) (journalCallState, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	state, ok := j.calls[providerCallID]
	return state, ok
}
