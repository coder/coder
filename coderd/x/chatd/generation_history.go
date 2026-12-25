package chatd

import (
	"context"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
)

// generationHistory describes one revision of the visible transcript. The
// provider prompt has a different visibility filter and compaction cutoff.
// Keep decoding errors with the decision that consumes them: a pending tool
// call takes precedence over a stop condition, for example.
type generationHistory struct {
	promptID, previousPromptID int64
	steps                      int
	triggerAt                  time.Time
	sessionSource              string
	latestID                   int64

	assistantID int64
	calls       []fantasy.ToolCallContent
	answered    map[string]bool
	toolErr     error
	complete    bool

	stopAfter   bool
	stopErr     error
	advisorUses int
	advisorErr  error
	compaction  compactionHistory
}

func usesAdvisor(chat database.Chat) bool {
	return !chat.ParentChatID.Valid && !isExploreSubagentMode(chat.Mode) && (!chat.PlanMode.Valid || chat.PlanMode.ChatPlanMode != database.ChatPlanModePlan)
}

// readGenerationHistory runs inside the same repeatable-read snapshot as the
// task fence. No page of message bodies survives this read.
func readGenerationHistory(ctx context.Context, store database.Store, logger slog.Logger, chat database.Chat) (generationHistory, error) {
	state, err := store.GetChatGenerationState(ctx, chat.ID)
	if err != nil {
		return generationHistory{}, xerrors.Errorf("load generation state: %w", err)
	}
	h := generationHistory{
		promptID:         state.LatestUserID,
		previousPromptID: state.PriorUserID,
		steps:            int(state.StepCount),
		latestID:         state.LatestVisibleID,
		sessionSource:    chathooks.SessionStartSourceStartup,
	}
	if state.AnyAssistantExists {
		h.sessionSource = chathooks.SessionStartSourceResume
	}
	if h.promptID != 0 {
		h.triggerAt = state.LatestPromptTime
	}
	if state.LatestAssistantID != 0 {
		assistant := database.ChatMessage{
			ID: state.LatestAssistantID, Role: database.ChatMessageRoleAssistant,
			ContentVersion: state.LatestAssistantContentVersion,
			Content:        pqtype.NullRawMessage{RawMessage: state.LatestAssistantContent, Valid: true},
		}
		h.calls, h.answered, h.assistantID, h.toolErr = lastStepToolCalls([]database.ChatMessage{assistant})
		h.complete = h.latestID == h.assistantID && len(h.calls) == 0
	}
	if err := h.readToolResults(ctx, store, logger, chat); err != nil {
		return generationHistory{}, err
	}
	h.triggerAt = turnTriggerTime(chat, h.triggerAt)
	return h, nil
}

// A result can answer the last assistant even if a new prompt followed
// it. Turn-wide guards instead start at the last real user prompt, which
// can predate the latest compaction. Page from the earlier required ID.
func (h *generationHistory) readToolResults(ctx context.Context, store database.Store, logger slog.Logger, chat database.Chat) error {
	stopTools := stopAfterBehaviorTools(chat.PlanMode, chat.Mode, chat.ParentChatID)
	dynamic := dynamicToolNamesFromChat(chat)
	advisor := usesAdvisor(chat)
	after := h.latestID
	if h.assistantID != 0 {
		after = h.assistantID
	}
	if advisor || len(stopTools) > 0 || len(dynamic) > 0 {
		after = min(after, h.promptID)
	}
	// Start small for short turns. Grow only for compact projections, not
	// pages containing large advisor payloads. Skipping older rows by tool
	// name would suppress decoding errors in the turn-wide guards.
	const (
		initialPageSize int32 = 64
		maxPageSize     int32 = 512
	)
	pageSize := initialPageSize
	for after < h.latestID {
		rows, err := store.GetChatGenerationToolResults(ctx, database.GetChatGenerationToolResultsParams{
			ChatID: chat.ID, AfterID: after, PageSize: pageSize,
		})
		if err != nil {
			return xerrors.Errorf("load generation tool results: %w", err)
		}
		page := make([]database.ChatMessage, len(rows))
		var stepStart, turnStart, pageBytes int
		for i, row := range rows {
			pageBytes += len(row.Content)
			page[i] = database.ChatMessage{
				ID: row.ID, Role: database.ChatMessageRoleTool, CreatedAt: row.CreatedAt,
				ContentVersion: row.ContentVersion,
				Content:        pqtype.NullRawMessage{RawMessage: row.Content, Valid: true},
			}
			if row.ID <= h.assistantID {
				stepStart = i + 1
			}
			if row.ID <= h.promptID {
				turnStart = i + 1
			}
		}
		if h.assistantID != 0 && h.toolErr == nil {
			answered, err := handledToolCallIDs(page[stepStart:])
			h.toolErr = err
			// Retain only IDs from this assistant's batch, not arbitrary
			// result IDs accumulated across pages.
			for _, call := range h.calls {
				if answered[call.ToolCallID] {
					h.answered[call.ToolCallID] = true
				}
			}
		}
		turn := page[turnStart:]
		if !h.stopAfter && h.stopErr == nil {
			h.stopAfter, h.stopErr = historyHasStopAfterToolResult(turn, stopTools)
		}
		if advisor && h.advisorErr == nil {
			count, err := currentTurnAdvisorUses(ctx, logger, turn)
			if err != nil {
				h.advisorUses, h.advisorErr = 0, err
			} else {
				h.advisorUses += count
			}
		}
		if at := triggerMessageTime(turn, dynamic); at.After(h.triggerAt) {
			h.triggerAt = at
		}
		if len(rows) < int(pageSize) {
			break
		}
		after = rows[len(rows)-1].ID
		if pageBytes <= int(pageSize)*1024 {
			pageSize = min(maxPageSize, pageSize*4)
		} else {
			pageSize = initialPageSize
		}
	}
	return nil
}

// Compaction uses the first assistant usage after the latest visible
// summary or clear, not the latest usage or the current user prompt.
type compactionHistory struct {
	boundary       *database.ChatMessage
	firstAssistant *fantasy.Usage
	hasNewer       bool
}

func (h generationHistory) finishReason(maxSteps int) generationFinishReason {
	switch {
	case h.stopAfter:
		return generationFinishReasonStopAfterTool
	case h.complete:
		return generationFinishReasonComplete
	case h.steps >= maxSteps:
		return generationFinishReasonMaxSteps
	default:
		return ""
	}
}

func loadCompactionHistory(
	ctx context.Context,
	machine *chatstate.ChatMachine,
	input chatWorkerTaskStartInput,
	history generationHistory,
	prepared *turnEnvironment,
) (compactionHistory, error) {
	// Only a manual request can take precedence over finishing the turn.
	if !prepared.Chat.CompactionRequestedAt.Valid {
		if prepared.Compaction == nil || !prepared.Compaction.Required {
			return compactionHistory{}, nil
		}
		if history.stopErr != nil || history.finishReason(prepared.MaxSteps) != "" {
			return compactionHistory{}, nil
		}
	}
	// Tool errors and pending calls take precedence even over manual
	// compaction. A failed snapshot must not mask either decision.
	if history.toolErr != nil {
		return compactionHistory{}, nil
	}
	for _, call := range history.calls {
		if !history.answered[call.ToolCallID] {
			return compactionHistory{}, nil
		}
	}
	var result compactionHistory
	err := machine.ReadSnapshot(func(store database.Store) error {
		// The prompt is prepared outside the original transaction. Don't
		// combine usage or a marker from a newer revision with this step.
		if _, err := loadChatForTask(ctx, store, input, database.ChatStatusRunning, taskFenceOptions{requireHistory: true}); err != nil {
			return err
		}
		boundary, err := readGenerationBoundary(ctx, store, input.ChatID)
		if err != nil {
			return err
		}
		result = compactionHistory{}
		if boundary.ID != 0 {
			result.boundary = &boundary
			result.hasNewer = history.latestID > boundary.ID
		}
		if history.assistantID <= boundary.ID {
			return nil
		}
		first, err := store.GetChatGenerationFirstAssistant(ctx, database.GetChatGenerationFirstAssistantParams{
			ChatID: input.ChatID, AfterID: boundary.ID,
		})
		if err != nil {
			return xerrors.Errorf("load first assistant usage: %w", err)
		}
		usage := usageFromMessage(database.ChatMessage{
			InputTokens: first.InputTokens, OutputTokens: first.OutputTokens, TotalTokens: first.TotalTokens,
			ReasoningTokens: first.ReasoningTokens, CacheCreationTokens: first.CacheCreationTokens, CacheReadTokens: first.CacheReadTokens,
		})
		result.firstAssistant = &usage
		return nil
	})
	if err != nil {
		return compactionHistory{}, normalizeTaskInfrastructureError(err, "load compaction history")
	}
	return result, nil
}

// A zero message ID means the visible history contains no summary or clear.
func readGenerationBoundary(ctx context.Context, store database.Store, chatID uuid.UUID) (database.ChatMessage, error) {
	// Normally the first row is the marker. Asking for more can walk
	// the entire chat looking for a previous compaction that doesn't exist.
	var pageSize int32 = 1
	var before int64
	for {
		rows, err := store.GetChatGenerationBoundaries(ctx, database.GetChatGenerationBoundariesParams{
			ChatID: chatID, BeforeID: before, PageSize: pageSize,
		})
		if err != nil {
			return database.ChatMessage{}, xerrors.Errorf("load compaction markers: %w", err)
		}
		for _, row := range rows {
			msg := database.ChatMessage{ID: row.ID, Role: row.Role, Content: row.Content, ContentVersion: row.ContentVersion, Compressed: true}
			if isContextBoundaryMessage(msg) {
				return msg, nil
			}
		}
		if len(rows) < int(pageSize) {
			return database.ChatMessage{}, nil
		}
		before = rows[len(rows)-1].ID
		pageSize = 4
	}
}
