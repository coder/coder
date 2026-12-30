package chatd

import (
	"maps"
	"slices"
	"time"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
)

const (
	// trimKeepSteps is the number of steps before a pause that stay complete.
	trimKeepSteps = 10
	// trimmedResultBytes is what stays of a trimmed result.
	trimmedResultBytes = 1 << 10
	// minTrimSavings avoids changing a prompt for a small gain.
	minTrimSavings = 32 << 10

	contextManagementBeta = "context-management-2025-06-27"
)

// promptCacheLifetime returns how long after a request the model's prompt cache
// is surely gone, or zero when that is unknown. Trimming a live cache costs
// more than it saves, so the defaults are longer than the documented lifetimes.
func promptCacheLifetime(model chatprovider.Model, config codersdk.ChatModelCallConfig) time.Duration {
	if minutes := config.PromptCacheMinutes; minutes != nil {
		return time.Duration(*minutes) * time.Minute
	}
	switch chatprovider.NormalizeProvider(model.Provider()) {
	case fantasyanthropic.Name:
		// Documented as 5 minutes, but tools that wait for 5 minutes return
		// just after that, when the cache can still hit.
		return 6 * time.Minute
	case fantasyopenai.Name:
		// Documented as at least 30 minutes.
		return 35 * time.Minute
	default:
		return 0
	}
}

// trimOldToolResults applies the chat-trim-old-results experiment. After a
// pause that outlives the prompt cache, the next request pays full price for
// the whole history, so it is the one moment when changing old messages costs
// nothing extra. It removes large results from before the pause.
//
// The pauses come from the timestamps of rows, so every later request gets the
// same trimmed history, which stays cacheable. The stored chat is not changed.
//
// Claude drops its thinking after a message that changed, so Anthropic removes
// the results itself: call then carries the edit and the returned prompt is
// complete. For other providers the returned prompt has the results cut. The
// returned IDs are those of the removed results, for cutting copies of the
// prompt that go to other models.
func trimOldToolResults(
	prompt []fantasy.Message,
	rows []database.ChatMessage,
	call *resolvedModelCall,
	experiments turnExperiments,
) ([]fantasy.Message, map[string]struct{}) {
	cacheLifetime := promptCacheLifetime(call.model, call.callConfig)
	if cacheLifetime <= 0 {
		return prompt, nil
	}
	old := findOldResults(rows, cacheLifetime)
	trimmed, saved := cutResults(prompt, old.large)
	if saved < minTrimSavings || !experiments.apply(codersdk.ExperimentChatTrimOldResults, chatloop.ExperimentArmOn) {
		return prompt, nil
	}
	if supportsContextEditing(call.stageModel()) {
		call.clearOldResults(prompt, old)
		return prompt, old.large
	}
	return trimmed, old.large
}

// oldResults are the tool results from more than trimKeepSteps steps before
// the last pause.
type oldResults struct {
	// tools maps the call ID of every old result to the tool name.
	tools map[string]string
	// large holds the call IDs of the results worth removing: large ones that
	// the model can get again.
	large map[string]struct{}
}

func findOldResults(rows []database.ChatMessage, cacheLifetime time.Duration) oldResults {
	var steps []int // Row index of each assistant message before the last pause.
	var all []int
	for i := range len(rows) + 1 {
		if i < len(rows) && rows[i].Role != database.ChatMessageRoleAssistant {
			continue
		}
		// The request for this step started when the row before it was written.
		if n := len(all); n > 0 && rows[i-1].CreatedAt.Sub(rows[all[n-1]].CreatedAt) > cacheLifetime {
			steps = all
		}
		all = append(all, i)
	}
	if len(steps) <= trimKeepSteps {
		return oldResults{}
	}

	old := oldResults{tools: map[string]string{}, large: map[string]struct{}{}}
	for _, row := range rows[:steps[len(steps)-trimKeepSteps]] {
		if row.Role != database.ChatMessageRoleTool {
			continue
		}
		parts, err := chatprompt.ParseContent(row)
		if err != nil {
			continue
		}
		for _, part := range parts {
			if part.Type != codersdk.ChatMessagePartTypeToolResult {
				continue
			}
			old.tools[part.ToolCallID] = part.ToolName
			if len(row.Content.RawMessage) > trimmedResultBytes && canRepeatResult(part) {
				old.large[part.ToolCallID] = struct{}{}
			}
		}
	}
	return old
}

// canRepeatResult reports whether the model can get the result again. Results
// that hold instructions, such as skills, or the work of a subagent must stay.
func canRepeatResult(part codersdk.ChatMessagePart) bool {
	switch part.ToolName {
	case "read_file", "process_output", chattool.ExecuteToolName:
		return true
	default:
		return part.MCPServerConfigID.Valid
	}
}

// cutResults returns messages with the text results of ids cut, and the number
// of bytes removed. It copies what it changes.
func cutResults(messages []fantasy.Message, ids map[string]struct{}) ([]fantasy.Message, int) {
	if len(ids) == 0 {
		return messages, 0
	}
	messages = slices.Clone(messages)
	saved := 0
	for i, message := range messages {
		if message.Role != fantasy.MessageRoleTool {
			continue
		}
		content := slices.Clone(message.Content)
		for j, part := range content {
			result, ok := fantasy.AsMessagePart[fantasy.ToolResultPart](part)
			if _, old := ids[result.ToolCallID]; !ok || !old {
				continue
			}
			output, ok := fantasy.AsToolResultOutputType[fantasy.ToolResultOutputContentText](result.Output)
			if !ok {
				continue
			}
			text, _ := chatloop.TruncateToolResultText(output.Text, trimmedResultBytes)
			saved += len(output.Text) - len(text)
			result.Output = fantasy.ToolResultOutputContentText{Text: text}
			content[j] = result
		}
		messages[i].Content = content
	}
	return messages, saved
}

// supportsContextEditing reports whether the model accepts Anthropic's context
// editing. Other provider types that serve Claude, such as Bedrock, accept it
// only for some models, and AI Gateway removes it for the rest.
func supportsContextEditing(model chatloop.StageModel) bool {
	return model.ProviderType == string(database.AIProviderTypeAnthropic) &&
		model.Provider == fantasyanthropic.Name
}

// clearOldResults makes Anthropic replace the results of old.large, and small
// results of the same tools next to them, with a placeholder.
//
// The API can only keep a number of the newest tool calls. Counting the calls
// after the old results makes that number grow with the chat, so every request
// clears the same results and stays cacheable.
func (r *resolvedModelCall) clearOldResults(prompt []fantasy.Message, old oldResults) {
	cleared := map[string]bool{}
	for id := range old.large {
		cleared[old.tools[id]] = true
	}
	excluded := map[string]bool{}
	for _, name := range old.tools {
		if !cleared[name] {
			excluded[name] = true
		}
	}
	// Anthropic does not count excluded tools or tools it runs itself.
	keep := 0
	for _, message := range prompt {
		for _, part := range message.Content {
			call, ok := fantasy.AsMessagePart[fantasy.ToolCallPart](part)
			if _, isOld := old.tools[call.ToolCallID]; ok && !isOld && !call.ProviderExecuted && !excluded[call.ToolName] {
				keep++
			}
		}
	}

	type toolUses struct {
		Type  string `json:"type"`
		Value int    `json:"value"`
	}
	edit := map[string]any{
		"type": "clear_tool_uses_20250919",
		"keep": toolUses{Type: "tool_uses", Value: keep},
		// The trigger cannot be lower than keep or 1.
		"trigger": toolUses{Type: "tool_uses", Value: max(keep, 1)},
	}
	if len(excluded) > 0 {
		edit["exclude_tools"] = slices.Sorted(maps.Keys(excluded))
	}

	r.providerOptions = withAnthropicExtraBody(r.providerOptions, "context_management", map[string]any{"edits": []any{edit}})

	// Call headers replace client headers of the same name, so the value must
	// repeat the betas the client already sends.
	baseBetas := chatprovider.BetaHeadersFromCallConfig(fantasyanthropic.Name, &r.callConfig)[chatprovider.HeaderAnthropicBeta]
	r.headers = appendAnthropicBeta(r.headers, baseBetas, contextManagementBeta)
}
