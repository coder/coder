package chatd

import (
	"context"
	"time"

	"charm.land/fantasy"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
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

func generationHistoryFromMessages(ctx context.Context, logger slog.Logger, chat database.Chat, messages []database.ChatMessage) generationHistory {
	h := generationHistory{
		steps:         currentTurnStepCount(messages),
		triggerAt:     turnTriggerTime(chat, messages),
		sessionSource: chathooks.SessionStartSource(messages),
		compaction:    compactionFromMessages(messages),
	}
	if i := lastUserPromptIndex(messages); i >= 0 {
		h.promptID = messages[i].ID
		h.previousPromptID = stopNudgeKey(messages[:i])
	}
	h.calls, h.answered, h.assistantID, h.toolErr = lastStepToolCalls(messages)
	last := lastMessageIndex(messages, func(database.ChatMessage) bool { return true })
	h.complete = last >= 0 && messages[last].Role == database.ChatMessageRoleAssistant && len(h.calls) == 0
	h.stopAfter, h.stopErr = historyHasStopAfterToolResult(messages, stopAfterBehaviorTools(chat.PlanMode, chat.Mode, chat.ParentChatID))
	if usesAdvisor(chat) {
		h.advisorUses, h.advisorErr = currentTurnAdvisorUses(ctx, logger, messages)
	}
	return h
}

func usesAdvisor(chat database.Chat) bool {
	return !chat.ParentChatID.Valid && !isExploreSubagentMode(chat.Mode) && (!chat.PlanMode.Valid || chat.PlanMode.ChatPlanMode != database.ChatPlanModePlan)
}

// Compaction uses the first assistant usage after the latest visible
// summary or clear, not the latest usage or the current user prompt.
type compactionHistory struct {
	boundary       *database.ChatMessage
	firstAssistant *fantasy.Usage
	hasNewer       bool
}

func compactionFromMessages(messages []database.ChatMessage) compactionHistory {
	index := latestContextBoundaryIndex(messages)
	var h compactionHistory
	if index >= 0 {
		boundary := messages[index]
		h.boundary = &boundary
		h.hasNewer = hasUncompressedMessageAfter(messages, index)
	}
	if first, ok := firstUncompressedAssistantAfter(messages, index); ok {
		usage := usageFromMessage(first)
		h.firstAssistant = &usage
	}
	return h
}
