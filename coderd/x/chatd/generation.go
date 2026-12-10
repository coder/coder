package chatd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chaterror"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatretry"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
)

// generationPrepareInput contains the committed state used to prepare one
// generation action.
type generationPrepareInput struct {
	Chat     database.Chat
	Messages []database.ChatMessage
	// PromptMessages, when non-nil, supplies the prompt-filtered message
	// history already loaded for the turn so buildTurnEnvironment does not
	// re-read GetChatMessagesForPromptByChatID.
	PromptMessages []database.ChatMessage
	// RecordMCPConnectSummaries receives the preparation's per-server
	// MCP connect outcomes as soon as the connect phase completes,
	// with the debug context needed to create the run when no action
	// ever reaches Ensure. Preparation invokes it directly (rather
	// than returning the outcomes) so attempts that fail after
	// connecting still record before their error discards the
	// prepared state.
	RecordMCPConnectSummaries func(
		ctx context.Context,
		chat database.Chat,
		debug *generationDebug,
		summaries []mcpclient.ConnectSummary,
	)
	// RecordStageModel receives the turn model as soon as it resolves,
	// so a preparation that fails later still attributes its turn span.
	RecordStageModel func(chatloop.StageModel)
	// Resources, when non-nil, carries turn-scoped resources owned by
	// StartGeneration's turnLoop (workspace connection, MCP sessions, and
	// per-turn content snapshots) so buildTurnEnvironment reuses them across
	// steps instead of re-opening and closing them every step.
	Resources *turnResources
}

// generationCompaction contains compaction inputs prepared for generation.
type generationCompaction struct {
	// Override, when non-nil, is the compaction model override resolved at
	// prepare time. Its model client is built in the compact action path,
	// so construction failures cannot fail turns that never compact.
	Override *resolvedModelOverride
	// ChatModelConfig is the chat model's config, used to detect provider
	// changes when sanitizing the compaction prompt.
	ChatModelConfig database.ChatModelConfig

	// TriggerSource names the trigger whose threshold and limit Options
	// carry.
	TriggerSource compactionTriggerSource
	// OtherTrigger is the trigger that does not bind while the override
	// trigger is enabled, and zero otherwise.
	OtherTrigger    compactionTrigger
	Required        bool
	Options         chatloop.GenerateCompactionOptions
	PendingUserRows []database.ChatMessage
}

type generationDebug struct {
	Enabled             bool
	Service             *chatdebug.Service
	Provider            string
	Model               string
	TriggerMessageID    int64
	HistoryTipMessageID int64
	TriggerLabel        string
	ModelConfig         database.ChatModelConfig
}

// generationOutcome describes a completed generation outcome.
type generationOutcome struct {
	Chat           database.Chat
	Kind           runnerActionKind
	LastError      string
	PromptMessages []database.ChatMessage
}

type generationActionKind string

const (
	generationActionExecuteLocalTools   generationActionKind = "execute_local_tools"
	generationActionEnterRequiresAction generationActionKind = "enter_requires_action"
	generationActionFinishTurn          generationActionKind = "finish_turn"
	generationActionCompact             generationActionKind = "compact"
	generationActionGenerateAssistant   generationActionKind = "generate_assistant"
)

type generationFinishReason string

const (
	generationFinishReasonStopAfterTool generationFinishReason = "stop_after_tool"
	generationFinishReasonComplete      generationFinishReason = "complete"
	generationFinishReasonMaxSteps      generationFinishReason = "max_steps"
)

var errCompactionStillOverLimit = xerrors.New("compaction left the chat above the compaction limit")

// compactionStillOverLimitError wraps errCompactionStillOverLimit with a
// message naming the settings that can clear the binding trigger.
// otherOverLimit reports whether the history also reaches the other
// enabled trigger's point, so neither setting clears the error alone.
func compactionStillOverLimitError(source compactionTriggerSource, otherOverLimit bool, thresholdPercent int32, contextLimit int64) error {
	message := "Conversation compaction could not reduce the history below your compaction threshold. Raise the compaction threshold in settings, or start a new conversation."
	switch {
	case otherOverLimit:
		message = fmt.Sprintf("Conversation compaction could not reduce the history below your compaction threshold or %d%% of the organization override's context window. Start a new conversation, or raise your compaction threshold in settings and ask an administrator to choose an override model with a larger context window.", compactionOverrideWindowPercent)
	case source == compactionTriggerSourceOrganization:
		message = fmt.Sprintf("Conversation compaction could not reduce the history below %d%% of the organization override's context window. Start a new conversation, or ask an administrator to choose an override model with a larger context window.", compactionOverrideWindowPercent)
	}
	return chaterror.WithClassification(
		xerrors.Errorf("%s trigger at %d%% of %d tokens: %w", source, thresholdPercent, contextLimit, errCompactionStillOverLimit),
		chaterror.ClassifiedError{
			Message: message,
			Kind:    codersdk.ChatErrorKindConfig,
		},
	)
}

type generationDecision struct {
	kind           generationActionKind
	localToolCalls []fantasy.ToolCallContent
	// observedToolCalls is the step's batch for chatloop step observers
	// and halting tools: localToolCalls plus the calls answered before
	// execution, in call order.
	observedToolCalls []fantasy.ToolCallContent
	finishReason      generationFinishReason
	// forced marks a compact action triggered by a manual
	// compaction request rather than the usage threshold.
	forced            bool
	toolCallMessageID int64 // ID of the assistant message holding localToolCalls
}

type generationRetryDecision struct {
	retry             bool
	generationAttempt int64
	delay             time.Duration
}

var errRetryStateDecisionOnly = xerrors.New("retry state decision only")

type generationDecisionInput struct {
	chat                       database.Chat
	messages                   []database.ChatMessage
	dynamicToolNames           map[string]bool
	exclusiveToolNames         map[string]bool
	stopAfterTools             map[string]struct{}
	maxSteps                   int
	compactionEnabled          bool
	compactionNeeded           bool
	compactionThresholdPercent int32
	compactionContextLimit     int64
	compactionTriggerSource    compactionTriggerSource
	compactionOtherTrigger     compactionTrigger
}

// decideEarlyFinishTurn checks whether the step can finish without building
// the turn environment. The omitted environment-dependent inputs only affect
// non-finish branches in decideGenerationAction.
func decideEarlyFinishTurn(
	chat database.Chat,
	messages []database.ChatMessage,
	stopAfterTools map[string]struct{},
	maxSteps int,
) (bool, error) {
	decision, err := decideGenerationAction(generationDecisionInput{
		chat:           chat,
		messages:       messages,
		stopAfterTools: stopAfterTools,
		maxSteps:       maxSteps,
	})
	if err != nil {
		return false, err
	}
	return decision.kind == generationActionFinishTurn, nil
}

func decideGenerationAction(input generationDecisionInput) (generationDecision, error) {
	if input.maxSteps < 1 {
		return generationDecision{}, xerrors.Errorf("max steps must be positive, got %d", input.maxSteps)
	}
	stepCalls, answered, messageID, err := lastStepToolCalls(input.messages)
	if err != nil {
		return generationDecision{}, err
	}
	localCalls, dynamicCalls := unansweredToolCalls(stepCalls, answered, input.dynamicToolNames)
	if len(localCalls) > 0 {
		runsDynamic := len(dynamicCalls) > 0 && hasExclusiveToolCall(localCalls, input.exclusiveToolNames)
		if runsDynamic {
			for _, dynamicCall := range dynamicCalls {
				localCalls = append(localCalls, fantasy.ToolCallContent{
					ToolCallID: dynamicCall.ToolCallID,
					ToolName:   dynamicCall.ToolName,
					Input:      dynamicCall.Args,
				})
			}
		}
		// The results of executed calls commit together, so a call
		// answered before its batch runs was rejected without running,
		// for example by a pre_tool_use hook or for malformed input.
		// Pending dynamic calls stay out unless they run here, because
		// the client runs them.
		observedCalls := make([]fantasy.ToolCallContent, 0, len(stepCalls))
		for _, call := range stepCalls {
			if !answered[call.ToolCallID] && input.dynamicToolNames[call.ToolName] && !runsDynamic {
				continue
			}
			observedCalls = append(observedCalls, call)
		}
		return generationDecision{
			kind:              generationActionExecuteLocalTools,
			localToolCalls:    localCalls,
			observedToolCalls: observedCalls,
			toolCallMessageID: messageID,
		}, nil
	}
	if len(dynamicCalls) > 0 {
		return generationDecision{kind: generationActionEnterRequiresAction}, nil
	}

	// A manual compaction request wins over every non-tool decision:
	// idle chats would otherwise finish the turn via the
	// history-complete check before ever compacting. The request is
	// ignored when nothing after the latest boundary is compactable
	// (for example the history was edited between request and
	// execution); the stale marker is then cleared by the terminal
	// transition of this turn.
	if input.chat.CompactionRequestedAt.Valid {
		boundary := latestContextBoundaryIndex(input.messages)
		if _, ok := firstUncompressedAssistantAfter(input.messages, boundary); ok {
			return generationDecision{kind: generationActionCompact, forced: true}, nil
		}
	}

	stopAfter, err := historyHasStopAfterToolResult(input.messages, input.stopAfterTools)
	if err != nil {
		return generationDecision{}, err
	}
	if stopAfter {
		return generationDecision{kind: generationActionFinishTurn, finishReason: generationFinishReasonStopAfterTool}, nil
	}
	complete, err := currentHistoryComplete(input.messages)
	if err != nil {
		return generationDecision{}, err
	}
	if complete {
		return generationDecision{kind: generationActionFinishTurn, finishReason: generationFinishReasonComplete}, nil
	}
	if currentTurnStepCount(input.messages) >= input.maxSteps {
		return generationDecision{kind: generationActionFinishTurn, finishReason: generationFinishReasonMaxSteps}, nil
	}
	compactionRequirement := compactionRequirementNotNeeded
	if input.compactionEnabled && input.compactionNeeded {
		compactionRequirement = compactionRequirementNeeded
	}
	switch compactionStatusFromHistory(input.messages, compactionRequirement, input.compactionThresholdPercent, input.compactionContextLimit) {
	case compactionStatusNeeded:
		return generationDecision{kind: generationActionCompact}, nil
	case compactionStatusAfterCompaction:
		return generationDecision{kind: generationActionGenerateAssistant}, nil
	case compactionStatusStillOverLimit:
		return generationDecision{}, compactionStillOverLimitError(
			input.compactionTriggerSource,
			postCompactionOverLimit(input.messages, input.compactionOtherTrigger),
			input.compactionThresholdPercent,
			input.compactionContextLimit,
		)
	case compactionStatusNotNeeded:
		return generationDecision{kind: generationActionGenerateAssistant}, nil
	default:
		return generationDecision{}, xerrors.New("unknown compaction status")
	}
}

func generationCompactionThreshold(compaction *generationCompaction) int32 {
	if compaction == nil {
		return 0
	}
	return compaction.Options.ThresholdPercent
}

// generationCompactionContextLimit returns the binding trigger's context
// limit. The still-over-limit check must use it, or a binding override
// trigger compacts repeatedly instead of returning errCompactionStillOverLimit.
func generationCompactionContextLimit(compaction *generationCompaction) int64 {
	if compaction == nil {
		return 0
	}
	return compaction.Options.ContextLimit
}

func generationCompactionOtherTrigger(compaction *generationCompaction) compactionTrigger {
	if compaction == nil {
		return compactionTrigger{}
	}
	return compaction.OtherTrigger
}

func generationCompactionTriggerSource(compaction *generationCompaction) compactionTriggerSource {
	if compaction == nil {
		return compactionTriggerSourceChat
	}
	return compaction.TriggerSource
}

func unresolvedToolCallsFromHistory(
	messages []database.ChatMessage,
	dynamicToolNames map[string]bool,
) ([]fantasy.ToolCallContent, []pendingDynamicToolCall, int64, error) {
	stepCalls, answered, messageID, err := lastStepToolCalls(messages)
	if err != nil {
		return nil, nil, 0, err
	}
	localCalls, dynamicCalls := unansweredToolCalls(stepCalls, answered, dynamicToolNames)
	return localCalls, dynamicCalls, messageID, nil
}

// lastStepToolCalls returns the tool calls of the last assistant message that
// are not provider-executed, in call order, with the IDs of the calls already
// answered and the message ID.
func lastStepToolCalls(messages []database.ChatMessage) ([]fantasy.ToolCallContent, map[string]bool, int64, error) {
	assistantIndex := lastMessageIndex(messages, func(msg database.ChatMessage) bool {
		return msg.Role == database.ChatMessageRoleAssistant
	})
	if assistantIndex == -1 {
		return nil, nil, 0, nil
	}
	assistantParts, err := chatprompt.ParseContent(messages[assistantIndex])
	if err != nil {
		return nil, nil, 0, xerrors.Errorf("parse assistant message: %w", err)
	}
	answered, err := handledToolCallIDs(messages[assistantIndex+1:])
	if err != nil {
		return nil, nil, 0, err
	}
	calls := make([]fantasy.ToolCallContent, 0, len(assistantParts))
	for _, part := range assistantParts {
		if part.Type != codersdk.ChatMessagePartTypeToolCall || part.ProviderExecuted {
			continue
		}
		calls = append(calls, fantasy.ToolCallContent{
			ToolCallID: part.ToolCallID,
			ToolName:   part.ToolName,
			Input:      string(part.Args),
		})
	}
	return calls, answered, messages[assistantIndex].ID, nil
}

// unansweredToolCalls splits the calls not yet answered into local calls and
// dynamic calls, which the client runs.
func unansweredToolCalls(
	calls []fantasy.ToolCallContent,
	answered map[string]bool,
	dynamicToolNames map[string]bool,
) ([]fantasy.ToolCallContent, []pendingDynamicToolCall) {
	localCalls := make([]fantasy.ToolCallContent, 0)
	dynamicCalls := make([]pendingDynamicToolCall, 0)
	for _, call := range calls {
		if answered[call.ToolCallID] {
			continue
		}
		if dynamicToolNames[call.ToolName] {
			dynamicCalls = append(dynamicCalls, pendingDynamicToolCall{
				ToolCallID: call.ToolCallID,
				ToolName:   call.ToolName,
				Args:       call.Input,
			})
			continue
		}
		localCalls = append(localCalls, call)
	}
	return localCalls, dynamicCalls
}

// exclusiveBatchRejected reports whether the exclusive-tool policy will
// reject the whole batch, which mirrors the condition chatloop applies
// when it decides that nothing in the batch may execute. Callers must ask
// before filtering the batch, because dropping calls from it can leave the
// exclusive call alone and admissible.
func exclusiveBatchRejected(toolCalls []fantasy.ToolCallContent, exclusiveToolNames map[string]bool) bool {
	return len(toolCalls) > 1 && hasExclusiveToolCall(toolCalls, exclusiveToolNames)
}

func hasExclusiveToolCall(toolCalls []fantasy.ToolCallContent, exclusiveToolNames map[string]bool) bool {
	if len(exclusiveToolNames) == 0 {
		return false
	}
	for _, toolCall := range toolCalls {
		if exclusiveToolNames[toolCall.ToolName] {
			return true
		}
	}
	return false
}

// turnHistory maintains the user-visible and prompt-filtered message views
// loaded once at turn start and updated in memory after each committed step.
// Its append rules mirror GetChatMessagesByChatID and
// GetChatMessagesForPromptByChatID in coderd/database/queries/chats.sql.
type turnHistory struct {
	userMsgs   []database.ChatMessage
	promptMsgs []database.ChatMessage
}

func (h *turnHistory) appendMessages(inserted []database.ChatMessage) {
	if len(inserted) == 0 {
		return
	}
	for _, msg := range inserted {
		if msg.Deleted {
			continue
		}
		if msg.Visibility == database.ChatMessageVisibilityUser || msg.Visibility == database.ChatMessageVisibilityBoth {
			h.userMsgs = append(h.userMsgs, msg)
		}
		if msg.Visibility != database.ChatMessageVisibilityModel && msg.Visibility != database.ChatMessageVisibilityBoth {
			continue
		}
		if isPromptCompactionBoundary(msg) {
			// A new compressed model-only summary replaces every non-system
			// prompt row before it while keeping uncompressed system rows.
			kept := make([]database.ChatMessage, 0, len(h.promptMsgs)+1)
			for _, prev := range h.promptMsgs {
				if prev.Role == database.ChatMessageRoleSystem && !prev.Compressed {
					kept = append(kept, prev)
				}
			}
			kept = append(kept, msg)
			h.promptMsgs = kept
			continue
		}
		if !msg.Compressed {
			h.promptMsgs = append(h.promptMsgs, msg)
		}
	}
}

func isPromptCompactionBoundary(msg database.ChatMessage) bool {
	return msg.Compressed && !msg.Deleted && msg.Visibility == database.ChatMessageVisibilityModel
}

// fusedAttempt holds an attempt already recorded atomically inside the
// previous step's CommitStep transaction. The next step consumes it instead of
// running a second ChatMachine.Update to increment generation_attempt.
type fusedAttempt struct {
	historyVersion int64
	attempt        int64
}

// turnLoop holds the owned state of one StartGeneration invocation across all
// steps of a turn.
type turnLoop struct {
	machine         *chatstate.ChatMachine
	input           chatWorkerTaskStartInput
	chat            database.Chat
	history         turnHistory
	resources       *turnResources
	prefusedAttempt *fusedAttempt
}

// advance updates the owned loop state after a committed in-turn mutation
// (session_start, memory index, steer delivery, assistant/tool/compaction
// step, or stop-hook continuation) so the next step runs without reloading
// history from Postgres.
func (l *turnLoop) advance(committed database.Chat, inserted []database.ChatMessage) {
	l.chat = committed
	l.input.HistoryVersion = committed.HistoryVersion
	l.input.GenerationAttempt = committed.GenerationAttempt
	l.history.appendMessages(inserted)
	l.input.recordCommittedChat(committed)
	l.prefusedAttempt = nil
}

// takePrefusedAttempt consumes and returns a matching prefused attempt number
// if one was recorded for the loop's current history version, or 0 otherwise.
func (l *turnLoop) takePrefusedAttempt() int64 {
	pf := l.prefusedAttempt
	l.prefusedAttempt = nil
	if pf == nil || pf.historyVersion != l.chat.HistoryVersion || pf.attempt != l.chat.GenerationAttempt || pf.attempt <= 0 {
		return 0
	}
	return pf.attempt
}

type sessionStartResult struct {
	Chat     database.Chat
	Inserted []database.ChatMessage
}

func applySessionStartResponse(
	ctx context.Context,
	machine *chatstate.ChatMachine,
	input chatWorkerTaskStartInput,
	chat database.Chat,
	result *chathooks.Result,
) (sessionStartResult, error) {
	if result.GetModelContext() == "" && result.GetUserMessage() == "" {
		return sessionStartResult{Chat: chat}, nil
	}

	eventMessages, err := chathooks.EventMessages(result, chat.LastModelConfigID)
	if err != nil {
		return sessionStartResult{}, err
	}

	var inserted []database.ChatMessage
	updated, err := machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedGenerationFence(snapshot, input, generationAttemptNotRequired); err != nil {
			return xerrors.Errorf("verify generation fence for session_start response: %w", err)
		}
		if len(eventMessages) > 0 {
			res, err := tx.CommitStep(chatstate.CommitStepInput{Snapshot: snapshot, Messages: eventMessages})
			if err != nil {
				return xerrors.Errorf("insert session_start response messages: %w", err)
			}
			inserted = res.InsertedMessages
			input.claimHistoryVersion(snapshot.Chat.SnapshotVersion)
		}
		return nil
	})
	if err != nil {
		return sessionStartResult{}, normalizeTaskTransitionError(err, "apply session_start response")
	}
	return sessionStartResult{Chat: updated, Inserted: inserted}, nil
}

// syncMemoryIndex commits the model-only memory index message the chat
// needs, if any, and returns the reloaded chat when it committed one. See
// memoryIndexMessage for when a message is due.
func (s *taskStarter) syncMemoryIndex(
	ctx context.Context,
	loop *turnLoop,
) (sessionStartResult, error) {
	message, ok, err := s.server.memoryIndexMessage(ctx, loop.chat, loop.history.userMsgs, loop.history.promptMsgs)
	if err != nil {
		// Memory is optional context; a lookup failure must not fail the turn.
		s.server.logger.Warn(ctx, "failed to sync project memory index", slog.F("chat_id", loop.chat.ID), slog.Error(err))
		return sessionStartResult{}, nil
	}
	if !ok {
		return sessionStartResult{}, nil
	}
	var inserted []database.ChatMessage
	updated, err := loop.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedGenerationFence(snapshot, loop.input, generationAttemptNotRequired); err != nil {
			return xerrors.Errorf("verify generation fence for memory index: %w", err)
		}
		res, err := tx.CommitStep(chatstate.CommitStepInput{Snapshot: snapshot, Messages: []chatstate.Message{message}})
		if err != nil {
			return xerrors.Errorf("insert memory index message: %w", err)
		}
		inserted = res.InsertedMessages
		loop.input.claimHistoryVersion(snapshot.Chat.SnapshotVersion)
		return nil
	})
	if err != nil {
		return sessionStartResult{}, normalizeTaskTransitionError(err, "apply memory index")
	}
	return sessionStartResult{Chat: updated, Inserted: inserted}, nil
}

func (s *taskStarter) startGenerationSession(
	ctx context.Context,
	loop *turnLoop,
) (result sessionStartResult, dispatched bool, err error) {
	dispatched, complete, err := loop.input.SessionStart.claim(ctx)
	if err != nil {
		return sessionStartResult{}, false, errors.Join(errTaskExpectedExit, xerrors.Errorf("claim session_start: %w", err))
	}
	if !dispatched {
		return sessionStartResult{Chat: loop.chat}, false, nil
	}

	completed := false
	// Re-arm the claim until its response is applied so a replacement task
	// can replay session_start effects.
	defer func() { complete(completed) }()
	response, err := s.server.hooks.Trigger(ctx, chathooks.ChatFor(loop.chat, loop.input.hookTurnID()), chathooks.Message{Source: chathooks.SessionStartSource(loop.history.userMsgs)}, agenthooks.EventSessionStart, dispatch.CapacityClassGeneration)
	if err != nil {
		return sessionStartResult{}, true, chathooks.GenerationDispatchError(agenthooks.EventSessionStart, err)
	}
	result, err = applySessionStartResponse(ctx, loop.machine, loop.input, loop.chat, response)
	if err != nil {
		return sessionStartResult{}, true, err
	}
	completed = true
	return result, true, nil
}

func (s *taskStarter) StartGeneration(ctx context.Context, input chatWorkerTaskStartInput) error {
	if input.StopNudges == nil {
		input.StopNudges = &stopNudgeTracker{}
	}
	if input.TurnID == uuid.Nil {
		input.TurnID = uuid.New()
	}
	machine := chatstate.NewChatMachine(s.opts.Store, s.opts.Pubsub, input.ChatID)
	chat, history, err := loadTurnState(ctx, machine, input)
	if err != nil {
		return xerrors.Errorf("load generation state: %w", err)
	}
	if currentTurnStepCount(history.userMsgs) == 0 {
		if err := s.cancelDeletedToolCalls(ctx, machine, input, chat, history.userMsgs); err != nil {
			return err
		}
	}
	resources := newTurnResources(s.server, chat)
	defer resources.Close()
	loop := &turnLoop{
		machine:   machine,
		input:     input,
		chat:      chat,
		history:   history,
		resources: resources,
	}
	for {
		var turnCtx context.Context
		turnCtx, loop.input.TurnToken = loop.input.TurnSpan.Ensure(ctx, loop.input.TaskID, loop.chat, turnTriggerTime(loop.chat, loop.history.userMsgs))
		again, err := s.runGenerationStep(turnCtx, loop)
		if again {
			continue
		}
		// After the step's stage ends so the turn includes it.
		loop.input.TurnSpan.Settle(loop.input.TurnToken)
		return err
	}
}

// cancelDeletedToolCalls sends the chat's agent a cancel request for each
// unresolved call in the last deleted assistant message between the turn's
// user message and the previous user message, if chattool.CanCancelToolCall
// accepts the call. Their results can no longer be committed. Agent request
// failures are logged and do not affect the turn.
func (s *taskStarter) cancelDeletedToolCalls(
	ctx context.Context,
	machine *chatstate.ChatMachine,
	input chatWorkerTaskStartInput,
	chat database.Chat,
	messages []database.ChatMessage,
) error {
	if s.server.agentConnFn == nil || !chat.AgentID.Valid {
		return nil
	}
	userMessageIndex := lastUserPromptIndex(messages)
	if userMessageIndex == -1 {
		return nil
	}
	// EditMessage marks the edited user message and every later message as
	// deleted, so they lie between the previous user message and this one.
	params := database.GetDeletedChatMessagesFromLastAssistantParams{
		ChatID:        chat.ID,
		UserMessageID: messages[userMessageIndex].ID,
	}
	if previous := lastUserPromptIndex(messages[:userMessageIndex]); previous != -1 {
		params.PreviousUserMessageID = messages[previous].ID
	}
	var deleted []database.ChatMessage
	err := machine.ReadSnapshot(func(store database.Store) error {
		if _, err := loadChatForTask(ctx, store, input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true}); err != nil {
			return xerrors.Errorf("load chat for task: %w", err)
		}
		var err error
		deleted, err = store.GetDeletedChatMessagesFromLastAssistant(ctx, params)
		return err
	})
	if err != nil {
		return normalizeTaskInfrastructureError(err, "load deleted messages to cancel tool calls on agent")
	}
	// The shared filter skips deleted rows, and all of these are deleted.
	for i := range deleted {
		deleted[i].Deleted = false
	}
	calls, ids := s.cancelableToolCallsFromHistory(ctx, chat, deleted)
	s.cancelUnresolvedToolCalls(ctx, chat, calls, ids)
	return nil
}

// runGenerationStep runs one step of a turn. again means continue the owned
// turn loop without returning to the runner.
func (s *taskStarter) runGenerationStep(
	ctx context.Context,
	loop *turnLoop,
) (again bool, err error) {
	// Reset the task timeout watchdog at the start of every step so multi-step
	// turns spanning slow tool calls do not hit the single-step ceiling.
	chatloop.KickTaskWatchdog(ctx)
	ctx, stepSpan := s.server.stages.Start(ctx, chatloop.StageGenerationStep,
		attribute.String(chatloop.AttrChatID, loop.input.ChatID.String()),
	)
	defer func() { stepSpan.End(err) }()

	if s.server.hooks.Enabled() {
		result, dispatched, err := s.startGenerationSession(ctx, loop)
		if err != nil {
			if errors.Is(err, errTaskExpectedExit) {
				return false, err
			}
			return false, s.finishGenerationError(ctx, loop, err, generationAttemptNotRequired)
		}
		if dispatched {
			loop.advance(result.Chat, result.Inserted)
			return true, nil
		}
	}
	if synced, err := s.syncMemoryIndex(ctx, loop); err != nil {
		return false, err
	} else if synced.Chat.ID != uuid.Nil {
		loop.advance(synced.Chat, synced.Inserted)
		return true, nil
	}
	// Consume any prefused attempt once at step entry so its lifetime is
	// scoped to this single step (errors, retries, or finish paths never leak it).
	prefusedAttempt := loop.takePrefusedAttempt()
	if !loop.input.StopNudges.isPending(stopNudgeKey(loop.history.userMsgs)) {
		finish, err := decideEarlyFinishTurn(
			loop.chat,
			loop.history.userMsgs,
			stopAfterBehaviorTools(loop.chat.PlanMode, loop.chat.Mode, loop.chat.ParentChatID),
			s.server.chatLimits.MaxStepsPerTurn,
		)
		if err != nil {
			return false, s.finishGenerationError(ctx, loop, err, generationAttemptNotRequired)
		}
		if finish {
			stepSpan.SetAttributes(attribute.String(chatloop.AttrGenerationAction, string(generationActionFinishTurn)))
			return s.finishGenerationTurn(ctx, loop, generationAttemptNotRequired)
		}
	}
	prepareInput := generationPrepareInput{
		Chat:                      loop.chat,
		Messages:                  loop.history.userMsgs,
		PromptMessages:            loop.history.promptMsgs,
		RecordMCPConnectSummaries: loop.input.DebugTurn.RecordMCPConnectSummaries,
		RecordStageModel: func(model chatloop.StageModel) {
			loop.input.TurnSpan.SetProvider(loop.input.TurnToken, model)
		},
		Resources: loop.resources,
	}
	prepareCtx, prepareSpan := s.server.stages.Start(ctx, chatloop.StagePrepare)
	prepared, err := retryGenerationPhase(prepareCtx, s, "prepare", func() (turnEnvironment, error) {
		return s.server.buildTurnEnvironment(prepareCtx, prepareInput)
	})
	if err == nil {
		prepareSpan.SetModel(prepared.StageModel)
		stepSpan.SetModel(prepared.StageModel)
	}
	prepareSpan.End(err)
	if err != nil {
		if errors.Is(err, errTaskExpectedExit) || errors.Is(err, errTaskRetryable) {
			return false, xerrors.Errorf("prepare generation: %w", err)
		}
		return false, s.finishGenerationError(ctx, loop, err, generationAttemptNotRequired)
	}
	cleanup := prepared.Close
	var decision generationDecision
	if loop.input.StopNudges.consume(stopNudgeKey(prepared.Messages)) {
		decision = generationDecision{kind: generationActionGenerateAssistant}
	} else {
		decision, err = decideGenerationAction(generationDecisionInput{
			chat:                       prepared.Chat,
			messages:                   prepared.Messages,
			dynamicToolNames:           prepared.DynamicToolNames,
			exclusiveToolNames:         prepared.ExclusiveToolNames,
			stopAfterTools:             prepared.StopAfterTools,
			maxSteps:                   prepared.MaxSteps,
			compactionEnabled:          prepared.Compaction != nil,
			compactionNeeded:           prepared.Compaction != nil && prepared.Compaction.Required,
			compactionThresholdPercent: generationCompactionThreshold(prepared.Compaction),
			compactionContextLimit:     generationCompactionContextLimit(prepared.Compaction),
			compactionTriggerSource:    generationCompactionTriggerSource(prepared.Compaction),
			compactionOtherTrigger:     generationCompactionOtherTrigger(prepared.Compaction),
		})
	}
	if err != nil {
		cleanup()
		if errors.Is(err, errCompactionStillOverLimit) && prepared.Compaction != nil {
			metricProvider, metricModel := compactionMetricIdentity(prepared.Compaction)
			s.server.metrics.RecordCompaction(
				metricProvider,
				metricModel,
				false,
				errCompactionStillOverLimit,
			)
		}
		return false, s.finishGenerationError(ctx, loop, err, generationAttemptNotRequired)
	}

	stepSpan.SetAttributes(attribute.String(chatloop.AttrGenerationAction, string(decision.kind)))
	var (
		actionAgain bool
		actionErr   error
	)
	switch decision.kind {
	case generationActionEnterRequiresAction:
		cleanup()
		return false, s.enterRequiresAction(ctx, loop)
	case generationActionFinishTurn:
		cleanup()
		return s.finishGenerationTurn(ctx, loop, generationAttemptNotRequired)
	case generationActionGenerateAssistant:
		actionAgain, actionErr = s.generateAssistant(ctx, loop, prepared, prefusedAttempt)
	case generationActionExecuteLocalTools:
		actionAgain, actionErr = s.executeLocalTools(ctx, loop, prepared, decision, prefusedAttempt)
	case generationActionCompact:
		actionAgain, actionErr = s.generateCompaction(ctx, loop, prepared, compactionSourceForDecision(decision), prefusedAttempt)
	default:
		cleanup()
		return false, s.finishGenerationError(ctx, loop, xerrors.Errorf("unknown generation action %q", decision.kind), generationAttemptNotRequired)
	}
	cleanup()
	if actionErr == nil {
		return actionAgain, nil
	}
	// Task cancellation is handled by the runner, not here.
	if ctx.Err() != nil && errors.Is(actionErr, context.Canceled) {
		return false, errors.Join(errTaskExpectedExit, xerrors.Errorf("generation action: %w", actionErr), ctx.Err())
	}
	if errors.Is(actionErr, errTaskExpectedExit) {
		return false, xerrors.Errorf("generation action: %w", actionErr)
	}
	classified := chaterror.Classify(actionErr)
	if classified.Retryable {
		action := decision.kind
		retryDecision, err := s.recordGenerationRetry(ctx, loop, classified)
		if err != nil {
			return false, xerrors.Errorf("record generation retry: %w", err)
		}
		if retryDecision.retry {
			s.opts.Logger.Warn(ctx, "chat generation retrying",
				slog.F("chat_id", loop.input.ChatID),
				slog.F("worker_id", loop.input.WorkerID),
				slog.F("action", action),
				slog.F("generation_attempt", retryDecision.generationAttempt),
				slog.F("delay", retryDecision.delay),
				slog.F("error_kind", classified.Kind),
				slog.F("provider", classified.Provider),
				slog.F("status_code", classified.StatusCode),
				slogError(actionErr),
			)
			if err := s.waitGenerationRetry(ctx, retryDecision.delay); err != nil {
				return false, xerrors.Errorf("wait generation retry: %w", err)
			}
			// Refresh the chat row under the task fence so out-of-band PATCH
			// updates (plan mode, MCP servers, workspace) during retry backoff
			// take effect on the retried attempt.
			refreshed, err := loadChatForTask(ctx, s.opts.Store, loop.input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true})
			if err != nil {
				return false, normalizeTaskInfrastructureError(err, "refresh chat after generation retry")
			}
			loop.chat = refreshed
			loop.input.GenerationAttempt = refreshed.GenerationAttempt
			return true, nil
		}
		return false, s.finishGenerationError(ctx, loop, actionErr, requireGenerationAttempt(retryDecision.generationAttempt))
	}
	return false, s.finishGenerationError(ctx, loop, actionErr, generationAttemptNotRequired)
}

func loadTurnState(
	ctx context.Context,
	machine *chatstate.ChatMachine,
	input chatWorkerTaskStartInput,
) (database.Chat, turnHistory, error) {
	var chat database.Chat
	var history turnHistory
	err := machine.ReadSnapshot(func(store database.Store) error {
		loadedChat, err := loadChatForTask(ctx, store, input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true})
		if err != nil {
			return xerrors.Errorf("load chat for task: %w", err)
		}
		userMsgs, err := store.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{
			ChatID:  input.ChatID,
			AfterID: 0,
		})
		if err != nil {
			return xerrors.Errorf("load chat messages: %w", err)
		}
		promptMsgs, err := store.GetChatMessagesForPromptByChatID(ctx, input.ChatID)
		if err != nil {
			return xerrors.Errorf("load prompt messages: %w", err)
		}
		// Keep promptMsgs non-nil even when empty so buildTurnEnvironment and
		// memoryIndexMessage know history was already loaded for this turn.
		if promptMsgs == nil {
			promptMsgs = []database.ChatMessage{}
		}
		chat = loadedChat
		history = turnHistory{
			userMsgs:   userMsgs,
			promptMsgs: promptMsgs,
		}
		return nil
	})
	if err != nil {
		return database.Chat{}, turnHistory{}, normalizeTaskInfrastructureError(err, "lock chat for generation")
	}
	return chat, history, nil
}

func (s *taskStarter) recordGenerationRetry(
	ctx context.Context,
	loop *turnLoop,
	classified chaterror.ClassifiedError,
) (generationRetryDecision, error) {
	var decision generationRetryDecision
	var payload *codersdk.ChatStreamRetry
	committed, err := loop.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		chat, err := verifyLockedTaskFence(snapshot, loop.input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true})
		if err != nil {
			return xerrors.Errorf("verify task fence: %w", err)
		}
		decision.generationAttempt = chat.GenerationAttempt
		if chat.GenerationAttempt <= 0 || chat.GenerationAttempt > int64(s.server.chatLimits.MaxGenerationRetries) {
			decision.retry = false
			return errRetryStateDecisionOnly
		}

		attempt := int(chat.GenerationAttempt)
		delay := chatretry.Delay(attempt - 1)
		if classified.RetryAfter > delay {
			delay = classified.RetryAfter
		}
		decision.retry = true
		decision.delay = delay

		payload = chaterror.StreamRetryPayload(attempt, delay, classified)
		if payload == nil {
			return errRetryStateDecisionOnly
		}
		encoded, err := json.Marshal(payload)
		if err != nil {
			return xerrors.Errorf("marshal retry state: %w", err)
		}
		_, err = tx.RecordRetryState(chatstate.RecordRetryStateInput{
			Snapshot:   snapshot,
			RetryState: pqtype.NullRawMessage{RawMessage: encoded, Valid: true},
		})
		if err != nil {
			return xerrors.Errorf("record retry state: %w", err)
		}
		return nil
	})
	if errors.Is(err, errRetryStateDecisionOnly) {
		return decision, nil
	}
	if err != nil {
		return generationRetryDecision{}, normalizeTaskTransitionError(err, "record retry state")
	}
	loop.chat = committed
	loop.input.GenerationAttempt = committed.GenerationAttempt
	return decision, nil
}

func (s *taskStarter) waitGenerationRetry(ctx context.Context, delay time.Duration) error {
	_, span := s.server.stages.Start(ctx, chatloop.StageRetryBackoff)
	timer := s.opts.Clock.NewTimer(delay, "chatworker", "generation-retry")
	defer timer.Stop()
	select {
	case <-timer.C:
		span.End(nil)
		return nil
	case <-ctx.Done():
		err := errors.Join(errTaskExpectedExit, xerrors.Errorf("wait generation retry: %w", ctx.Err()))
		span.End(err)
		return err
	}
}

const (
	// generationPhaseMaxAttempts bounds how many times buildTurnEnvironment
	// and decideGenerationAction run before the turn finishes with an
	// error. Both phases are retried because buildTurnEnvironment performs
	// I/O (DB reads, MCP connects, workspace dials) that can fail
	// transiently.
	generationPhaseMaxAttempts = 3
	// generationPhaseBaseBackoff is the delay before the first retry. It
	// doubles on each subsequent attempt.
	generationPhaseBaseBackoff = 200 * time.Millisecond
)

func generationPhaseBackoff(attempt int) time.Duration {
	d := generationPhaseBaseBackoff
	for range attempt {
		d *= 2
	}
	return d
}

// retryGenerationPhase runs fn up to generationPhaseMaxAttempts times,
// retrying errors with exponential backoff. Context cancellation returns
// errTaskExpectedExit so shutdown does not write an error state. When every
// attempt fails, the last error is returned.
func retryGenerationPhase[T any](ctx context.Context, starter *taskStarter, phase string, fn func() (T, error)) (T, error) {
	var zero T
	var lastErr error
	for attempt := 0; attempt < generationPhaseMaxAttempts; attempt++ {
		result, err := fn()
		if err == nil {
			return result, nil
		}
		if ctx.Err() != nil {
			return zero, errors.Join(errTaskExpectedExit, xerrors.Errorf("retryGenerationPhase %s: %w", phase, ctx.Err()))
		}
		lastErr = err
		if attempt < generationPhaseMaxAttempts-1 {
			delay := generationPhaseBackoff(attempt)
			starter.opts.Logger.Warn(ctx, "chat generation phase retrying",
				slog.F("phase", phase),
				slog.F("attempt", attempt+1),
				slog.F("max_attempts", generationPhaseMaxAttempts),
				slog.F("delay", delay),
				slogError(err),
			)
			if waitErr := starter.waitGenerationPhaseBackoff(ctx, delay); waitErr != nil {
				return zero, waitErr
			}
		}
	}
	return zero, lastErr
}

func (s *taskStarter) waitGenerationPhaseBackoff(ctx context.Context, delay time.Duration) error {
	timer := s.opts.Clock.NewTimer(delay, "chatworker", "generation-phase-retry")
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return errors.Join(errTaskExpectedExit, xerrors.Errorf("wait generation phase backoff: %w", ctx.Err()))
	}
}

func (s *taskStarter) generateAssistant(
	ctx context.Context,
	loop *turnLoop,
	prepared turnEnvironment,
	prefusedAttempt int64,
) (bool, error) {
	attempt, delivered, err := s.beginAssistantGenerationAttempt(ctx, loop, prefusedAttempt)
	if err != nil {
		return false, xerrors.Errorf("begin assistant generation attempt: %w", err)
	}
	if delivered {
		return true, nil
	}
	defer attempt.closeEpisode()
	runCtx := loop.input.DebugTurn.Ensure(ctx, prepared.Chat, prepared.Debug)
	outcome, err := chatloop.GenerateAssistant(runCtx, chatloop.GenerateAssistantOptions{
		Model:                prepared.Model.LanguageModel(),
		ErrorProvider:        prepared.ResolvedProvider,
		Messages:             prepared.Prompt,
		Tools:                prepared.Tools,
		ActiveTools:          prepared.ActiveTools,
		ProviderTools:        prepared.ProviderTools,
		ContextLimitFallback: prepared.ContextLimitFallback,
		CallTemplate:         prepared.CallTemplate,
		PublishMessagePart:   attempt.publish,
		OnModelStreamStart:   attempt.startModelInvocation,
		StreamSilenceTimeout: s.server.streamSilenceTimeout,
		Logger:               s.opts.Logger,
		Clock:                s.opts.Clock,
		Metrics:              s.server.metrics,
		Stages:               s.server.stages,
		StageModel:           prepared.StageModel,
	})
	if err != nil {
		return false, xerrors.Errorf("generate assistant: %w", err)
	}
	s.recordThinkingStages(runCtx, prepared, outcome.Step)
	if len(outcome.Step.Content) == 0 {
		return s.finishGenerationTurn(ctx, loop, requireGenerationAttempt(attempt.number))
	}
	preflight, err := s.admitStepToolCalls(ctx, loop.input, prepared, outcome.Step.Content)
	if err != nil {
		return false, err
	}
	outcome.Step.Content = chathooks.ApplyAdmittedToolCalls(outcome.Step.Content, preflight)
	messages, err := buildCommitStepMessages(buildCommitStepMessagesInput{
		modelConfigID:          prepared.ModelConfigID,
		step:                   stepDataFromPersisted(outcome.Step),
		toolNameToConfigID:     prepared.ToolNameToConfigID,
		logger:                 s.opts.Logger,
		contentVersion:         chatprompt.CurrentContentVersion,
		hookRewrittenToolCalls: preflight.Overrides,
		reasoningProvenance:    prepared.stepReasoningProvenance(),
	})
	if err != nil {
		return false, s.finishGenerationError(ctx, loop, err, requireGenerationAttempt(attempt.number))
	}
	messages, err = appendHookResultMessages(messages, preflight.Results, prepared.ModelConfigID)
	if err != nil {
		return false, s.finishGenerationError(ctx, loop, err, requireGenerationAttempt(attempt.number))
	}
	pending := chathooks.PendingToolCalls(outcome.Step.Content)
	unresolved := withoutResolvedToolCalls(outcome.Step.Content, pending)
	return s.commitGenerationStep(ctx, loop, attempt.number, generationActionGenerateAssistant, messages, generationCommitHooks{
		FuseNextAttempt: len(unresolved) > 0,
	})
}

// recordThinkingStages pairs reasoning start and completion timestamps
// by index.
func (s *taskStarter) recordThinkingStages(
	ctx context.Context,
	prepared turnEnvironment,
	step chatloop.PersistedStep,
) {
	for index, startedAt := range step.ReasoningStartedAt {
		if index >= len(step.ReasoningCompletedAt) {
			return
		}
		s.server.stages.Record(
			ctx,
			chatloop.StageThinking,
			prepared.StageModel,
			startedAt,
			step.ReasoningCompletedAt[index],
			nil,
		)
	}
}

func (s *taskStarter) admitStepToolCalls(
	ctx context.Context,
	input chatWorkerTaskStartInput,
	prepared turnEnvironment,
	content []fantasy.Content,
) (chathooks.PreToolUseExecutionResult, error) {
	// Validate even without hooks: JSONB persistence discards duplicate keys,
	// so execution cannot detect them after the assistant step is committed.
	pending := chathooks.PendingToolCalls(content)
	toolCalls := withoutResolvedToolCalls(content, pending)
	if len(pending) == 0 || exclusiveBatchRejected(toolCalls, prepared.ExclusiveToolNames) {
		return chathooks.PreToolUseExecutionResult{}, nil
	}
	// An admission error discards the whole batch before it can be
	// committed, so its find_tools calls would otherwise never reach
	// the executeLocalTools counter; count them at each error exit.
	countBatch := func() {
		if !prepared.BuiltinToolNames[chattool.FindToolsName] {
			return
		}
		for _, toolCall := range toolCalls {
			if toolCall.ToolName == chattool.FindToolsName {
				s.server.metrics.FindToolsCallsTotal.Inc()
			}
		}
	}
	// Check the full batch first: a call removed below or already resolved
	// still occupies its ID in the step, so filtering before this would hide
	// the collision.
	if err := chathooks.RejectDuplicateToolUseIDs(pending); err != nil {
		countBatch()
		return chathooks.PreToolUseExecutionResult{}, chathooks.GenerationDispatchError(agenthooks.EventPreToolUse, err)
	}
	valid, _, invalid := partitionInvalidToolCalls(prepared, toolCalls)
	preflight, err := s.server.hooks.PreflightPendingToolCalls(ctx, chathooks.ChatFor(prepared.Chat, input.hookTurnID()), valid)
	if err != nil {
		countBatch()
		return chathooks.PreToolUseExecutionResult{}, chathooks.GenerationDispatchError(agenthooks.EventPreToolUse, err)
	}
	if err := validateOverriddenToolInputs(prepared, preflight); err != nil {
		countBatch()
		return chathooks.PreToolUseExecutionResult{}, chathooks.GenerationDispatchError(agenthooks.EventPreToolUse, err)
	}
	preflight.Denied = append(preflight.Denied, invalid...)
	// Calls denied at admission persist synthetic results with the
	// assistant step, so they never surface as unresolved calls where
	// executeLocalTools counts find_tools invocations; count them here.
	if prepared.BuiltinToolNames[chattool.FindToolsName] {
		for _, result := range preflight.Denied {
			if result.ToolName == chattool.FindToolsName {
				s.server.metrics.FindToolsCallsTotal.Inc()
			}
		}
	}
	return preflight, nil
}

// withoutResolvedToolCalls drops calls the step already answered with a result,
// such as calls cut off by the output token limit. Execution skips them the
// same way, so admission must not dispatch or deny them again.
func withoutResolvedToolCalls(content []fantasy.Content, toolCalls []fantasy.ToolCallContent) []fantasy.ToolCallContent {
	resolved := make(map[string]bool)
	for _, block := range content {
		if toolResult, ok := asToolResultContent(block); ok {
			resolved[toolResult.ToolCallID] = true
		}
	}
	if len(resolved) == 0 {
		return toolCalls
	}
	unresolved := make([]fantasy.ToolCallContent, 0, len(toolCalls))
	for _, toolCall := range toolCalls {
		if !resolved[toolCall.ToolCallID] {
			unresolved = append(unresolved, toolCall)
		}
	}
	return unresolved
}

// bufferToolBillingRecorder translates a dispatch index in the filtered batch
// back to the unresolved-call position the buffer episode keys timings by.
type bufferToolBillingRecorder struct {
	allowedIndexes []int
	recordStart    func(callIndex int, startedAt time.Time)
	recordComplete func(callIndex int, completedAt time.Time)
}

func (r *bufferToolBillingRecorder) RecordStart(dispatchIndex int, startedAt time.Time) {
	if dispatchIndex < 0 || dispatchIndex >= len(r.allowedIndexes) {
		return
	}
	r.recordStart(r.allowedIndexes[dispatchIndex], startedAt)
}

func (r *bufferToolBillingRecorder) RecordComplete(dispatchIndex int, completedAt time.Time) {
	if dispatchIndex < 0 || dispatchIndex >= len(r.allowedIndexes) {
		return
	}
	r.recordComplete(r.allowedIndexes[dispatchIndex], completedAt)
}

func (s *taskStarter) executeLocalTools(
	ctx context.Context,
	loop *turnLoop,
	prepared turnEnvironment,
	decision generationDecision,
	prefusedAttempt int64,
) (bool, error) {
	exclusiveRejected := exclusiveBatchRejected(decision.localToolCalls, prepared.ExclusiveToolNames)
	allowed := decision.localToolCalls
	var allowedIndexes []int
	var denied []fantasy.ToolResultContent
	if !exclusiveRejected {
		allowed, allowedIndexes, denied = partitionInvalidToolCalls(prepared, decision.localToolCalls)
	}
	// find_tools calls are counted here, at the single point every
	// model-emitted call passes through, because rejections upstream of
	// the tool (partition denials, hook denials, exclusive-policy
	// batches) never reach its handler or OnCall.
	if prepared.BuiltinToolNames[chattool.FindToolsName] {
		for _, toolCall := range decision.localToolCalls {
			if toolCall.ToolName == chattool.FindToolsName {
				s.server.metrics.FindToolsCallsTotal.Inc()
			}
		}
	}
	attempt, err := s.acquireGenerationAttempt(ctx, loop, prefusedAttempt)
	if err != nil {
		return false, xerrors.Errorf("beginGenerationAttempt: %w", err)
	}
	defer attempt.closeEpisode()
	provider := ""
	modelName := ""
	if prepared.Model.Valid() {
		provider = prepared.Model.Provider()
		modelName = prepared.Model.ModelID()
	}
	var outcome chatloop.PersistedStep
	var spawnDispatchErr error
	if len(allowed) > 0 {
		var billingRecorder chatloop.ToolBillingRecorder
		if !exclusiveRejected {
			billingRecorder = &bufferToolBillingRecorder{
				allowedIndexes: allowedIndexes,
				recordStart:    attempt.recordToolStart,
				recordComplete: attempt.recordToolCompletion,
			}
		}
		toolCallIDs := chattool.ToolCallIDs(loop.input.ChatID, decision.toolCallMessageID, decision.localToolCalls)
		outcome, err = chatloop.ExecuteLocalTools(ctx, chatloop.ExecuteLocalToolsOptions{
			Tools:              prepared.Tools,
			ActiveTools:        prepared.ActiveTools,
			AllowInactiveTools: prepared.AllowInactiveTools,
			ProviderTools:      prepared.ProviderTools,
			ToolCalls:          allowed,
			ObservedToolCalls:  decision.observedToolCalls,
			ExclusiveToolNames: prepared.ExclusiveToolNames,
			BuiltinToolNames:   prepared.BuiltinToolNames,
			ModelProvider:      provider,
			ModelName:          modelName,
			ContextLimit:       prepared.ContextLimitFallback,
			UnbilledToolNames:  unbilledSubagentToolNames,
			BillingRecorder:    billingRecorder,
			ToolCallContext: func(ctx context.Context, tc fantasy.ToolCallContent) context.Context {
				if id, ok := toolCallIDs[tc.ToolCallID]; ok {
					return workspacesdk.WithToolCallID(ctx, id)
				}
				return ctx
			},
			Stages:             s.server.stages,
			StageModel:         prepared.StageModel,
			PublishMessagePart: attempt.publish,
			Logger:             s.opts.Logger,
			Metrics:            s.server.metrics,
			Clock:              s.opts.Clock,
		})
		if err != nil {
			return false, xerrors.Errorf("execute local tools: %w", err)
		}
		// Subagent spawn admission dispatches user_prompt_submit inside
		// the tool run; its failure surfaces as a tool result error. The
		// step still commits so a sibling tool that already ran keeps its
		// result and is not re-executed, and the turn fails afterwards.
		if hookErr := chathooks.DispatchFailureFromResults(outcome.Content); hookErr != nil {
			spawnDispatchErr = chathooks.GenerationDispatchError(agenthooks.EventUserPromptSubmit, hookErr)
		}
	}
	postResults, postDispatchErr := s.server.hooks.PostToolUseResults(ctx, chathooks.ChatFor(prepared.Chat, loop.input.hookTurnID()), outcome.Content)
	for _, result := range denied {
		outcome.Content = append(outcome.Content, result)
	}
	chathooks.RestoreToolCallOrder(outcome.Content, decision.localToolCalls)
	step := stepDataFromPersisted(outcome)
	messages, err := buildCommitStepMessages(buildCommitStepMessagesInput{
		modelConfigID:       prepared.ModelConfigID,
		step:                step,
		toolNameToConfigID:  prepared.ToolNameToConfigID,
		logger:              s.opts.Logger,
		contentVersion:      chatprompt.CurrentContentVersion,
		reasoningProvenance: prepared.stepReasoningProvenance(),
	})
	if err != nil {
		return false, s.finishGenerationError(ctx, loop, err, requireGenerationAttempt(attempt.number))
	}
	messages, err = appendHookResultMessages(messages, postResults, prepared.ModelConfigID)
	if err != nil {
		return false, s.finishGenerationError(ctx, loop, err, requireGenerationAttempt(attempt.number))
	}
	var postCommitErr error
	switch {
	case spawnDispatchErr != nil:
		// Spawn admission is the causal root: post_tool_use only ran
		// because the batch reached execution at all.
		postCommitErr = spawnDispatchErr
		if postDispatchErr != nil {
			s.opts.Logger.Warn(ctx, "post_tool_use hook dispatch failed alongside spawn admission",
				slog.F("chat_id", loop.input.ChatID),
				slog.F("worker_id", loop.input.WorkerID),
				slog.Error(postDispatchErr),
			)
		}
	case postDispatchErr != nil:
		postCommitErr = chathooks.GenerationDispatchError(agenthooks.EventPostToolUse, postDispatchErr)
	}
	return s.commitGenerationStep(ctx, loop, attempt.number, generationActionExecuteLocalTools, messages, generationCommitHooks{
		PostCommitError: postCommitErr,
		FuseNextAttempt: true,
	})
}

// compactionSourceForDecision maps a compact decision to the
// compaction source recorded in the summary messages. Manual
// requests also force the compaction past the usage-threshold gates.
func compactionSourceForDecision(decision generationDecision) chatloop.CompactionSource {
	if decision.forced {
		return chatloop.CompactionSourceManual
	}
	return chatloop.CompactionSourceAutomatic
}

func (s *taskStarter) generateCompaction(
	ctx context.Context,
	loop *turnLoop,
	prepared turnEnvironment,
	source chatloop.CompactionSource,
	prefusedAttempt int64,
) (bool, error) {
	attempt, err := s.acquireGenerationAttempt(ctx, loop, prefusedAttempt)
	if err != nil {
		return false, xerrors.Errorf("beginGenerationAttempt: %w", err)
	}
	defer attempt.closeEpisode()
	if prepared.Compaction == nil {
		return false, s.finishGenerationError(ctx, loop, xerrors.New("compaction action missing options"), requireGenerationAttempt(attempt.number))
	}
	compactionOpts := prepared.Compaction.Options
	metricProvider, metricModel := compactionMetricIdentity(prepared.Compaction)
	compactionModel := prepared.StageModel
	logger := s.server.logger.With(
		slog.F("chat_id", prepared.Chat.ID),
		slog.F("owner_id", prepared.Chat.OwnerID),
	)
	if override := prepared.Compaction.Override; override != nil {
		// A usable override that fails to build is a hard generation failure.
		overrideModel, err := s.server.resolveModelCall(ctx, modelCallSpec{
			purpose:          "compaction",
			chat:             prepared.Chat,
			explicitConfig:   &override.Config,
			requestedEffort:  override.ReasoningEffort,
			chatdScopedRoute: true,
			buildOptions:     prepared.ModelBuildOptions,
		})
		if err != nil {
			return false, xerrors.Errorf("build compaction model override: %w", err)
		}
		compactionModel = overrideModel.stageModel()
		compactionOpts.Model = overrideModel.model.LanguageModel()
		compactionOpts.ResolvedProvider = overrideModel.resolvedProvider
		compactionOpts.ResolvedModel = overrideModel.resolvedModel
		compactionOpts.ModelConfigID = overrideModel.dbConfig.ID
		compactionOpts.SummaryContextLimit = override.Config.ContextLimit
		compactionOpts.SummaryCall = compactionSummaryCall(overrideModel)
		// Prompt caches are model-scoped and provider-native tools are
		// model-specific, so unless the override resolves to the chat model
		// itself its definitions buy the request nothing and can get it
		// rejected.
		if !sameCompactionProviderIdentity(prepared.Compaction.ChatModelConfig, overrideModel.dbConfig) ||
			overrideModel.resolvedModel != prepared.Compaction.Options.ResolvedModel {
			compactionOpts.ToolDefinitions = nil
		}
		compactionOpts.Messages = sanitizeCompactionPrompt(
			ctx,
			logger,
			compactionOpts.Messages,
			overrideModel.model,
			prepared.Compaction.ChatModelConfig,
			overrideModel.dbConfig,
			prepared.ReasoningProvenance.Model,
		)
	}
	preResult, err := s.server.hooks.Trigger(ctx, chathooks.ChatFor(prepared.Chat, loop.input.hookTurnID()), chathooks.Message{}, agenthooks.EventPreCompact, dispatch.CapacityClassGeneration)
	if err != nil {
		return false, chathooks.GenerationDispatchError(agenthooks.EventPreCompact, err)
	}
	compactionOpts.SummaryHint = preResult.GetModelContext()
	compactionOpts.PublishMessagePart = attempt.publish
	compactionOpts.OnModelStreamStart = attempt.startModelInvocation
	compactionOpts.Source = source
	compactionOpts.Force = source == chatloop.CompactionSourceManual
	compactionOpts.Clock = s.opts.Clock
	compactionOpts.Logger = logger
	// Attach the turn debug run so the compaction call records a child
	// debug run; without it startCompactionDebugRun finds no parent and
	// skips debug instrumentation entirely.
	runCtx := loop.input.DebugTurn.Ensure(ctx, prepared.Chat, prepared.Debug)
	compactionCtx, compactionSpan := s.server.stages.Start(runCtx, chatloop.StageCompaction,
		attribute.String(chatloop.AttrCompactionSource, string(source)),
	)
	compactionSpan.SetModel(compactionModel)
	compactionOpts.Stages = s.server.stages
	compactionOpts.StageModel = compactionModel
	outcome, err := chatloop.GenerateCompaction(compactionCtx, compactionOpts)
	compactionSpan.End(err)
	if err != nil {
		s.server.metrics.RecordCompaction(metricProvider, metricModel, false, err)
		return false, xerrors.Errorf("generate compaction: %w", err)
	}
	if strings.TrimSpace(outcome.SystemSummary) == "" || strings.TrimSpace(outcome.SummaryReport) == "" {
		err := xerrors.New("compaction produced no summary")
		s.server.metrics.RecordCompaction(metricProvider, metricModel, false, err)
		return false, s.finishGenerationError(ctx, loop, err, requireGenerationAttempt(attempt.number))
	}
	messages, err := buildCompactionMessages(buildCompactionMessagesInput{
		modelConfigID:       prepared.ModelConfigID,
		toolCallID:          compactionOpts.ToolCallID,
		toolName:            compactionOpts.ToolName,
		compaction:          outcome,
		contentVersion:      chatprompt.CurrentContentVersion,
		pendingUserMessages: prepared.Compaction.PendingUserRows,
	})
	if err != nil {
		s.server.metrics.RecordCompaction(metricProvider, metricModel, false, err)
		return false, s.finishGenerationError(ctx, loop, err, requireGenerationAttempt(attempt.number))
	}
	// The summary hint already consumed the pre_compact model context.
	persistedPreResult := &chathooks.Result{UserMessage: preResult.GetUserMessage()}
	commitMessages, err := applyHookResultMessages(stepMessagesForCommit{
		Messages:                 messages.Messages,
		ConsumeCompactionRequest: true,
	}, []*chathooks.Result{persistedPreResult}, prepared.ModelConfigID)
	if err != nil {
		s.server.metrics.RecordCompaction(metricProvider, metricModel, false, err)
		return false, s.finishGenerationError(ctx, loop, err, requireGenerationAttempt(attempt.number))
	}
	// Hook effects and fail-closed errors must commit atomically with
	// compaction; a separate commit races the runner and can be dropped
	// on crash.
	postResult, postDispatchErr := s.server.hooks.Trigger(ctx, chathooks.ChatFor(prepared.Chat, loop.input.hookTurnID()), chathooks.Message{}, agenthooks.EventPostCompact, dispatch.CapacityClassGeneration)
	var postCommitErr error
	if postDispatchErr != nil {
		postCommitErr = chathooks.GenerationDispatchError(agenthooks.EventPostCompact, postDispatchErr)
	} else {
		commitMessages, err = appendHookResultMessages(commitMessages, []*chathooks.Result{postResult}, prepared.ModelConfigID)
		if err != nil {
			s.server.metrics.RecordCompaction(metricProvider, metricModel, false, err)
			return false, s.finishGenerationError(ctx, loop, err, requireGenerationAttempt(attempt.number))
		}
	}
	again, err := s.commitGenerationStep(ctx, loop, attempt.number, generationActionCompact, commitMessages, generationCommitHooks{
		PostCommitError: postCommitErr,
		FuseNextAttempt: true,
	})
	s.server.metrics.RecordCompaction(metricProvider, metricModel, err == nil, err)
	if err != nil {
		return false, xerrors.Errorf("commit compaction step: %w", err)
	}
	return again, nil
}

// compactionMetricIdentity returns the provider/model labels for compaction
// metrics. Override labels come from prepare-time resolution so events
// recorded before the override client is built (still-over-limit) match
// the compact action's own events.
func compactionMetricIdentity(compaction *generationCompaction) (provider, model string) {
	if compaction.Override != nil {
		return compaction.Override.ResolvedProvider, compaction.Override.ResolvedModel
	}
	return compactionProvider(compaction.Options), compactionModel(compaction.Options)
}

func compactionProvider(opts chatloop.GenerateCompactionOptions) string {
	if opts.Model == nil {
		return ""
	}
	return opts.Model.Provider()
}

func compactionModel(opts chatloop.GenerateCompactionOptions) string {
	if opts.Model == nil {
		return ""
	}
	return opts.Model.Model()
}

// generationAttempt groups the state a generation action needs after
// recording a new attempt.
type generationAttempt struct {
	number int64
	// publish streams a message part into the attempt's buffer episode.
	publish func(codersdk.ChatMessageRole, codersdk.ChatMessagePart)
	// startModelInvocation marks the start of the attempt's billable
	// model invocation window on the buffer episode, so an interrupt
	// can bill the window the step would have reported. It is always
	// non-nil when beginGenerationAttempt succeeds.
	startModelInvocation func()
	// recordToolStart stamps an occurrence's actual start; serial calls may
	// start after dispatch. It is always non-nil after beginGenerationAttempt.
	recordToolStart func(callIndex int, startedAt time.Time)
	// recordToolCompletion stamps an occurrence's completion. It is always
	// non-nil after beginGenerationAttempt.
	recordToolCompletion func(callIndex int, completedAt time.Time)
	// closeEpisode closes the attempt's buffer episode. It is always
	// non-nil when beginGenerationAttempt succeeds.
	closeEpisode func()
}

func (s *taskStarter) beginGenerationAttempt(
	ctx context.Context,
	loop *turnLoop,
) (generationAttempt, error) {
	var attempt int64
	committed, err := loop.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedTaskFence(snapshot, loop.input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true}); err != nil {
			return xerrors.Errorf("verify task fence: %w", err)
		}
		result, err := tx.RecordGenerationAttempt(chatstate.RecordGenerationAttemptInput{Snapshot: snapshot})
		if err != nil {
			return xerrors.Errorf("tx.RecordGenerationAttempt: %w", err)
		}
		attempt = result.GenerationAttempt
		return nil
	})
	if err != nil {
		return generationAttempt{}, normalizeTaskTransitionError(err, "record generation attempt")
	}
	// Sync loop.chat from the committed row so out-of-band PATCH updates
	// (plan mode, workspace, MCP servers, etc.) take effect immediately.
	loop.chat = committed
	loop.input.GenerationAttempt = committed.GenerationAttempt
	return s.openGenerationAttempt(ctx, loop.input, committed, attempt)
}

// verifyPrefusedAttempt checks the current DB state without taking a row lock
// or bumping snapshot_version. It enforces the same pre-side-effect fence as
// beginGenerationAttempt (catching Stop, Edit, or Archive even if pubsub was
// delayed) and refreshes loop.chat with any out-of-band PATCH metadata.
func verifyPrefusedAttempt(
	ctx context.Context,
	loop *turnLoop,
	prefusedAttempt int64,
) (database.Chat, error) {
	var chat database.Chat
	err := loop.machine.ReadSnapshot(func(store database.Store) error {
		loaded, loadErr := loadChatForGeneration(ctx, store, loop.input, requireGenerationAttempt(prefusedAttempt))
		if loadErr != nil {
			return loadErr
		}
		chat = loaded
		return nil
	})
	if err != nil {
		return database.Chat{}, normalizeTaskInfrastructureError(err, "verify prefused generation attempt")
	}
	loop.chat = chat
	loop.input.GenerationAttempt = chat.GenerationAttempt
	return chat, nil
}

// verifyPrefusedAssistantAttempt runs the same lock-free pre-side-effect fence
// check as verifyPrefusedAttempt and also inspects the queue head so assistant
// generation can fall back to DeliverSteerMessages whenever a steer message is
// queued.
func verifyPrefusedAssistantAttempt(
	ctx context.Context,
	loop *turnLoop,
	prefusedAttempt int64,
) (chat database.Chat, hasSteer bool, err error) {
	err = loop.machine.ReadSnapshot(func(store database.Store) error {
		loaded, loadErr := loadChatForGeneration(ctx, store, loop.input, requireGenerationAttempt(prefusedAttempt))
		if loadErr != nil {
			return loadErr
		}
		queue, queueErr := chatstate.LoadQueueState(ctx, store, loop.input.ChatID)
		if queueErr != nil {
			return xerrors.Errorf("load queue state: %w", queueErr)
		}
		chat = loaded
		hasSteer = queue.HasRows && queue.HeadSteer
		return nil
	})
	if err != nil {
		return database.Chat{}, false, normalizeTaskInfrastructureError(err, "verify prefused assistant attempt")
	}
	loop.chat = chat
	loop.input.GenerationAttempt = chat.GenerationAttempt
	return chat, hasSteer, nil
}

func (s *taskStarter) acquireGenerationAttempt(
	ctx context.Context,
	loop *turnLoop,
	prefusedAttempt int64,
) (generationAttempt, error) {
	if prefusedAttempt > 0 {
		committed, err := verifyPrefusedAttempt(ctx, loop, prefusedAttempt)
		if err != nil {
			return generationAttempt{}, err
		}
		return s.openGenerationAttempt(ctx, loop.input, committed, prefusedAttempt)
	}
	return s.beginGenerationAttempt(ctx, loop)
}

// If delivered is true, steer messages were appended to loop and the caller
// must continue the turn loop without generating from the stale prompt.
func (s *taskStarter) beginAssistantGenerationAttempt(
	ctx context.Context,
	loop *turnLoop,
	prefusedAttempt int64,
) (attempt generationAttempt, delivered bool, err error) {
	if prefusedAttempt > 0 {
		committed, hasSteer, verifyErr := verifyPrefusedAssistantAttempt(ctx, loop, prefusedAttempt)
		if verifyErr != nil {
			return generationAttempt{}, false, verifyErr
		}
		if !hasSteer {
			attempt, err = s.openGenerationAttempt(ctx, loop.input, committed, prefusedAttempt)
			return attempt, false, err
		}
		// A steer message is queued: fall through to the locked Update path so
		// DeliverSteerMessages promotes it before calling the model.
	}
	var (
		number           int64
		promotedQueuedAt time.Time
		deliveredMsgs    []database.ChatMessage
	)
	committed, err := loop.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedTaskFence(snapshot, loop.input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true}); err != nil {
			return xerrors.Errorf("verify task fence: %w", err)
		}
		result, err := tx.DeliverSteerMessages(chatstate.DeliverSteerMessagesInput{Snapshot: snapshot})
		if err != nil {
			return xerrors.Errorf("tx.DeliverSteerMessages: %w", err)
		}
		if len(result.DeliveredMessages) > 0 {
			delivered = true
			deliveredMsgs = result.DeliveredMessages
			promotedQueuedAt = result.PromotedQueuedAt
			loop.input.claimHistoryVersion(snapshot.Chat.SnapshotVersion)
			return nil
		}
		attemptResult, err := tx.RecordGenerationAttempt(chatstate.RecordGenerationAttemptInput{})
		if err != nil {
			return xerrors.Errorf("tx.RecordGenerationAttempt: %w", err)
		}
		number = attemptResult.GenerationAttempt
		return nil
	})
	if err != nil {
		return generationAttempt{}, false, normalizeTaskTransitionError(err, "begin assistant generation attempt")
	}
	if delivered {
		s.server.recordQueueWait(ctx, committed, promotedQueuedAt)
		loop.advance(committed, deliveredMsgs)
		return generationAttempt{}, true, nil
	}
	// Sync loop.chat even when no steer rows were delivered so out-of-band
	// PATCH updates are reflected on the next step.
	loop.chat = committed
	loop.input.GenerationAttempt = committed.GenerationAttempt
	attempt, err = s.openGenerationAttempt(ctx, loop.input, committed, number)
	return attempt, false, err
}

func (s *taskStarter) openGenerationAttempt(
	ctx context.Context,
	input chatWorkerTaskStartInput,
	committed database.Chat,
	attempt int64,
) (generationAttempt, error) {
	key := messagepartbuffer.Key{
		ChatID:            input.ChatID,
		HistoryVersion:    committed.HistoryVersion,
		GenerationAttempt: attempt,
	}
	if err := s.opts.MessagePartBuffer.CreateEpisode(key); err != nil && ctx.Err() == nil {
		return generationAttempt{}, taskRetryableError{err: xerrors.Errorf("create message part episode: %w", err)}
	}
	return generationAttempt{
		number: attempt,
		publish: func(role codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
			_ = s.opts.MessagePartBuffer.AddPart(key, role, part)
		},
		startModelInvocation: func() {
			_ = s.opts.MessagePartBuffer.StartModelInvocation(key)
		},
		recordToolStart: func(callIndex int, startedAt time.Time) {
			_ = s.opts.MessagePartBuffer.RecordToolStart(key, callIndex, startedAt)
		},
		recordToolCompletion: func(callIndex int, completedAt time.Time) {
			_ = s.opts.MessagePartBuffer.RecordToolCompletion(key, callIndex, completedAt)
		},
		closeEpisode: func() {
			_ = s.opts.MessagePartBuffer.CloseEpisode(key)
		},
	}, nil
}

type generationCommitHooks struct {
	PostCommitError error
	// FuseNextAttempt fuses RecordGenerationAttempt into the same
	// ChatMachine.Update as CommitStep when the next step is expected to run an
	// attempt (execute_local_tools, generate_assistant, or compact). An unused
	// prefused attempt is harmless: FinishTurn ignores it and the DB trigger
	// resets generation_attempt on any subsequent history change.
	FuseNextAttempt bool
}

func (s *taskStarter) commitGenerationStep(
	ctx context.Context,
	loop *turnLoop,
	attempt int64,
	kind generationActionKind,
	messages stepMessagesForCommit,
	commitHooks generationCommitHooks,
) (bool, error) {
	if len(messages.Messages) == 0 {
		if commitHooks.PostCommitError != nil {
			return false, s.finishGenerationError(ctx, loop, commitHooks.PostCommitError, requireGenerationAttempt(attempt))
		}
		return s.finishGenerationTurn(ctx, loop, requireGenerationAttempt(attempt))
	}
	failClosed := commitHooks.PostCommitError != nil
	var postCommitLastError pqtype.NullRawMessage
	var postCommitMessage string
	if commitHooks.PostCommitError != nil {
		classified := chaterror.Classify(commitHooks.PostCommitError)
		s.opts.Logger.Warn(ctx, "chat generation failed",
			slog.F("chat_id", loop.input.ChatID),
			slog.F("worker_id", loop.input.WorkerID),
			slog.F("generation_attempt", loop.input.GenerationAttempt),
			slog.F("error_kind", classified.Kind),
			slog.F("provider", classified.Provider),
			slog.F("status_code", classified.StatusCode),
			slog.F("retryable", classified.Retryable),
			slog.Error(commitHooks.PostCommitError),
		)
		postCommitLastError, postCommitMessage = generationLastError(commitHooks.PostCommitError)
	}
	commitCtx, commitSpan := s.server.stages.Start(ctx, chatloop.StageCommit,
		attribute.String(chatloop.AttrGenerationAction, string(kind)),
		attribute.Int64(chatloop.AttrGenerationAttempt, attempt),
	)
	var inserted []database.ChatMessage
	var nextAttempt int64
	committed, err := loop.machine.Update(commitCtx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedGenerationFence(snapshot, loop.input, requireGenerationAttempt(attempt)); err != nil {
			return xerrors.Errorf("verify generation fence: %w", err)
		}
		commitRes, err := tx.CommitStep(chatstate.CommitStepInput{
			Snapshot:                 snapshot,
			Messages:                 messages.Messages,
			ConsumeCompactionRequest: messages.ConsumeCompactionRequest,
		})
		if err != nil {
			return xerrors.Errorf("tx.CommitStep: %w", err)
		}
		inserted = commitRes.InsertedMessages
		// The fail-closed hook error must commit atomically with the
		// step; a separate commit races the runner and can be dropped
		// on crash.
		if failClosed {
			if _, err := tx.FinishError(chatstate.FinishErrorInput{LastError: postCommitLastError}); err != nil {
				return xerrors.Errorf("tx.FinishError: %w", err)
			}
			return nil
		}
		if commitHooks.FuseNextAttempt {
			attemptRes, err := tx.RecordGenerationAttempt(chatstate.RecordGenerationAttemptInput{})
			if err != nil {
				return xerrors.Errorf("tx.RecordGenerationAttempt: %w", err)
			}
			nextAttempt = attemptRes.GenerationAttempt
		}
		loop.input.claimHistoryVersion(snapshot.Chat.SnapshotVersion)
		return nil
	})
	commitSpan.End(err)
	if err != nil {
		return false, normalizeTaskTransitionError(err, "commit generation step")
	}
	if failClosed {
		loop.input.recordCommittedChat(committed)
		loop.input.TurnSpan.Invalidate(loop.input.TurnToken, chatloop.TurnOutcomeError, commitHooks.PostCommitError)
		loop.input.DebugTurn.RecordOutcome(chatdebug.StatusError)
		postCommitCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postCommitWatchPublishTimeout)
		defer cancel()
		if err := s.publishWatchAndRoute(postCommitCtx, committed, codersdk.ChatWatchEventKindStatusChange); err != nil {
			return false, xerrors.Errorf("publish watch and route: %w", err)
		}
		return false, s.afterGenerationOutcome(postCommitCtx, generationOutcome{
			Chat:      committed,
			Kind:      runnerActionKindFinishError,
			LastError: postCommitMessage,
		})
	}
	loop.advance(committed, inserted)
	if nextAttempt > 0 {
		loop.prefusedAttempt = &fusedAttempt{
			historyVersion: committed.HistoryVersion,
			attempt:        nextAttempt,
		}
	}
	if err := s.afterGenerationOutcome(ctx, generationOutcome{
		Chat: committed,
		Kind: runnerActionKind(kind),
	}); err != nil {
		return false, err
	}
	return true, nil
}

func (s *taskStarter) enterRequiresAction(
	ctx context.Context,
	loop *turnLoop,
) error {
	committed, err := loop.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedTaskFence(snapshot, loop.input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true}); err != nil {
			return xerrors.Errorf("verify task fence: %w", err)
		}
		if _, err := tx.EnterRequiresAction(chatstate.EnterRequiresActionInput{Snapshot: snapshot}); err != nil {
			return xerrors.Errorf("tx.EnterRequiresAction: %w", err)
		}
		return nil
	})
	if err != nil {
		return normalizeTaskTransitionError(err, "enter requires action")
	}
	loop.input.recordCommittedChat(committed)
	// Submitted tool results open the next turn.
	loop.input.TurnSpan.Complete(loop.input.TurnToken)
	if err := s.publishWatchAndRoute(ctx, committed, codersdk.ChatWatchEventKindActionRequired); err != nil {
		return xerrors.Errorf("publish watch and route: %w", err)
	}
	return s.afterGenerationOutcome(ctx, generationOutcome{
		Chat: committed,
		Kind: runnerActionKindEnterRequiresAction,
	})
}

// generationAttemptFence controls whether a terminal generation
// transition also verifies that the chat's GenerationAttempt counter
// matches an expected value.
type generationAttemptFence struct {
	required bool
	attempt  int64
}

// generationAttemptNotRequired skips the generation attempt fence; only the
// running-task fence is verified.
var generationAttemptNotRequired = generationAttemptFence{}

// requireGenerationAttempt returns a fence that also verifies the chat's
// generation attempt matches the given value.
func requireGenerationAttempt(attempt int64) generationAttemptFence {
	return generationAttemptFence{required: true, attempt: attempt}
}

// loadChatForGeneration loads the chat and verifies the running-task fence,
// additionally verifying the generation attempt fence when required.
func loadChatForGeneration(
	ctx context.Context,
	store database.Store,
	input chatWorkerTaskStartInput,
	fence generationAttemptFence,
) (database.Chat, error) {
	chat, err := loadChatForTask(ctx, store, input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true})
	if err != nil {
		return database.Chat{}, err
	}
	return verifyGenerationFence(chat, fence)
}

// verifyLockedGenerationFence is loadChatForGeneration for
// [chatstate.ChatMachine.Update] callbacks; see verifyLockedTaskFence.
func verifyLockedGenerationFence(snapshot *chatstate.ChatSnapshot, input chatWorkerTaskStartInput, fence generationAttemptFence) (database.Chat, error) {
	chat, err := verifyLockedTaskFence(snapshot, input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true})
	if err != nil {
		return database.Chat{}, err
	}
	return verifyGenerationFence(chat, fence)
}

func verifyGenerationFence(chat database.Chat, fence generationAttemptFence) (database.Chat, error) {
	if fence.required && chat.GenerationAttempt != fence.attempt {
		return database.Chat{}, errors.Join(errTaskExpectedExit, xerrors.Errorf("generation fence mismatch: %d != %d", chat.GenerationAttempt, fence.attempt))
	}
	return chat, nil
}

// recordGenerationFinishFailure records an error outcome on the debug turn
// when a terminal generation transition fails, so the debug run is not
// finalized as interrupted when work was actually done. It skips expected
// exits (fence lost, chat deleted) where another task owns the turn, and
// retryable errors where a task retry will record the real outcome.
func recordGenerationFinishFailure(turn *runnerDebugTurn, err error) {
	if errors.Is(err, errTaskExpectedExit) || errors.Is(err, errTaskRetryable) {
		return
	}
	turn.RecordOutcome(chatdebug.StatusError)
}

func (s *taskStarter) completeGenerationTurn(
	ctx context.Context,
	loop *turnLoop,
	committed database.Chat,
) error {
	loop.input.recordCommittedChat(committed)
	loop.input.StopNudges.reset()
	loop.input.DebugTurn.RecordOutcome(chatdebug.StatusCompleted)
	watchCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), postCommitWatchPublishTimeout)
	defer cancel()
	if err := s.publishWatchWithRetry(watchCtx, committed, codersdk.ChatWatchEventKindStatusChange); err != nil {
		return xerrors.Errorf("publish watch and route: %w", err)
	}
	if err := s.afterGenerationOutcome(ctx, generationOutcome{
		Chat:           committed,
		Kind:           runnerActionKindFinishTurn,
		PromptMessages: loop.history.promptMsgs,
	}); err != nil {
		return xerrors.Errorf("after generation outcome: %w", err)
	}
	s.routeStateHint(ctx, stateUpdateFromChat(committed))
	return nil
}

func (s *taskStarter) finishGenerationTurnWithoutHook(
	ctx context.Context,
	loop *turnLoop,
	fence generationAttemptFence,
) error {
	var promotedQueuedAt time.Time
	committed, err := loop.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedGenerationFence(snapshot, loop.input, fence); err != nil {
			return xerrors.Errorf("verify generation fence: %w", err)
		}
		finishResult, err := tx.FinishTurn(chatstate.FinishTurnInput{Snapshot: snapshot})
		if err != nil {
			return xerrors.Errorf("tx.FinishTurn: %w", err)
		}
		promotedQueuedAt = finishResult.PromotedQueuedAt
		return nil
	})
	if err != nil {
		err := normalizeTaskTransitionError(err, "finish generation turn")
		recordGenerationFinishFailure(loop.input.DebugTurn, err)
		return err
	}
	loop.input.TurnSpan.Complete(loop.input.TurnToken)
	s.server.recordQueueWait(ctx, committed, promotedQueuedAt)
	return s.completeGenerationTurn(ctx, loop, committed)
}

func (s *taskStarter) finishGenerationTurn(
	ctx context.Context,
	loop *turnLoop,
	fence generationAttemptFence,
) (bool, error) {
	if !s.server.hooks.Enabled() {
		return false, s.finishGenerationTurnWithoutHook(ctx, loop, fence)
	}
	var chat database.Chat
	err := loop.machine.ReadSnapshot(func(store database.Store) error {
		loadedChat, err := loadChatForGeneration(ctx, store, loop.input, fence)
		if err != nil {
			return xerrors.Errorf("load chat for stop hook: %w", err)
		}
		chat = loadedChat
		return nil
	})
	if err != nil {
		return false, normalizeTaskTransitionError(err, "load stop hook state")
	}
	response, err := s.server.hooks.Trigger(ctx, chathooks.ChatFor(chat, loop.input.hookTurnID()), chathooks.Message{}, agenthooks.EventStop, dispatch.CapacityClassGeneration)
	if err != nil {
		return false, s.finishGenerationError(ctx, loop, chathooks.GenerationDispatchError(agenthooks.EventStop, err), fence)
	}
	stopMessages, err := chathooks.EventMessages(response, chat.LastModelConfigID)
	if err != nil {
		return false, s.finishGenerationError(ctx, loop, err, fence)
	}
	nudgeKey := stopNudgeKey(loop.history.userMsgs)
	// Prompt conversion drops whitespace-only text parts, so a blank
	// model context would buy a continuation that nudges nothing.
	continueTurn := strings.TrimSpace(response.GetModelContext()) != "" && loop.input.StopNudges.claim(nudgeKey)

	var (
		promotedQueuedAt time.Time
		inserted         []database.ChatMessage
	)
	committed, err := loop.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedGenerationFence(snapshot, loop.input, fence); err != nil {
			return xerrors.Errorf("verify generation fence: %w", err)
		}
		if len(stopMessages) > 0 {
			commitRes, err := tx.CommitStep(chatstate.CommitStepInput{Snapshot: snapshot, Messages: stopMessages})
			if err != nil {
				return xerrors.Errorf("commit stop hook messages: %w", err)
			}
			inserted = commitRes.InsertedMessages
			if continueTurn {
				loop.input.claimHistoryVersion(snapshot.Chat.SnapshotVersion)
			}
			// CommitStep wrote the chat, so FinishTurn must read it again.
			snapshot = nil
		}
		if !continueTurn {
			finishResult, err := tx.FinishTurn(chatstate.FinishTurnInput{Snapshot: snapshot})
			if err != nil {
				return xerrors.Errorf("tx.FinishTurn: %w", err)
			}
			promotedQueuedAt = finishResult.PromotedQueuedAt
		}
		return nil
	})
	if err != nil {
		if continueTurn {
			loop.input.StopNudges.cancel(nudgeKey)
		}
		err := normalizeTaskTransitionError(err, "finish generation turn")
		recordGenerationFinishFailure(loop.input.DebugTurn, err)
		return false, err
	}
	if continueTurn {
		loop.advance(committed, inserted)
		if err := s.afterGenerationOutcome(ctx, generationOutcome{
			Chat: committed,
			Kind: runnerActionKind(generationActionGenerateAssistant),
		}); err != nil {
			return false, err
		}
		return true, nil
	}
	if len(inserted) > 0 {
		loop.history.appendMessages(inserted)
	}
	loop.input.TurnSpan.Complete(loop.input.TurnToken)
	s.server.recordQueueWait(ctx, committed, promotedQueuedAt)
	return false, s.completeGenerationTurn(ctx, loop, committed)
}

func (s *taskStarter) finishGenerationError(
	ctx context.Context,
	loop *turnLoop,
	cause error,
	fence generationAttemptFence,
) error {
	classified := chaterror.Classify(cause)
	// Log the unsanitized cause before persisting so administrators can
	// diagnose the failure even when the classified user-facing message
	// omits the underlying reason, and even if the persist below fails.
	s.opts.Logger.Warn(ctx, "chat generation failed",
		slog.F("chat_id", loop.input.ChatID),
		slog.F("worker_id", loop.input.WorkerID),
		slog.F("generation_attempt", loop.input.GenerationAttempt),
		slog.F("error_kind", classified.Kind),
		slog.F("provider", classified.Provider),
		slog.F("status_code", classified.StatusCode),
		slog.F("retryable", classified.Retryable),
		slog.Error(cause),
	)
	lastError, message := generationLastError(cause)
	committed, err := loop.machine.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
		if _, err := verifyLockedGenerationFence(snapshot, loop.input, fence); err != nil {
			return xerrors.Errorf("verify generation fence: %w", err)
		}
		if _, err := tx.FinishError(chatstate.FinishErrorInput{Snapshot: snapshot, LastError: lastError}); err != nil {
			return xerrors.Errorf("tx.FinishError: %w", err)
		}
		return nil
	})
	if err != nil {
		err := normalizeTaskTransitionError(err, "finish generation error")
		recordGenerationFinishFailure(loop.input.DebugTurn, err)
		return err
	}
	loop.input.recordCommittedChat(committed)
	loop.input.TurnSpan.Invalidate(loop.input.TurnToken, chatloop.TurnOutcomeError, cause)
	loop.input.DebugTurn.RecordOutcome(chatdebug.StatusError)
	if err := s.publishWatchAndRoute(ctx, committed, codersdk.ChatWatchEventKindStatusChange); err != nil {
		return xerrors.Errorf("publish watch and route: %w", err)
	}
	return s.afterGenerationOutcome(ctx, generationOutcome{
		Chat:      committed,
		Kind:      runnerActionKindFinishError,
		LastError: message,
	})
}

func generationLastError(err error) (pqtype.NullRawMessage, string) {
	if err == nil {
		return pqtype.NullRawMessage{}, ""
	}
	classified := chaterror.Classify(err)
	payload := chaterror.TerminalErrorPayload(classified)
	if payload == nil {
		payload = &codersdk.ChatError{Message: err.Error()}
	}
	encoded, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return pqtype.NullRawMessage{}, payload.Message
	}
	return pqtype.NullRawMessage{RawMessage: encoded, Valid: true}, payload.Message
}

func (s *taskStarter) afterGenerationOutcome(ctx context.Context, outcome generationOutcome) error {
	if err := s.server.afterGenerationOutcome(ctx, outcome); err != nil {
		return taskRetryableError{err: xerrors.Errorf("generation post-outcome side effects: %w", err)}
	}
	return nil
}

func stepDataFromPersisted(step chatloop.PersistedStep) stepData {
	return stepData{
		Content:              step.Content,
		Usage:                step.Usage,
		ContextLimit:         step.ContextLimit,
		Runtime:              step.Runtime,
		ProviderResponseID:   step.ProviderResponseID,
		BatchRuntime:         step.BatchRuntime,
		BatchBilledCalls:     step.BatchBilledCalls,
		ToolCallCreatedAt:    step.ToolCallCreatedAt,
		ToolResultCreatedAt:  step.ToolResultCreatedAt,
		ReasoningStartedAt:   step.ReasoningStartedAt,
		ReasoningCompletedAt: step.ReasoningCompletedAt,
	}
}
