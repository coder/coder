package chatd_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestTrimOldToolResults(t *testing.T) {
	t.Parallel()

	on := codersdk.Experiments{codersdk.ExperimentChatTrimOldResults}
	// The history has 17 steps: a text reply, these 15 tool calls and another
	// text reply. The last 10 are recent, so only calls 0 to 5 are old enough.
	const calls = 15
	const skillCall, mcpCall, smallCall = 1, 2, 3
	const largeSize = 20 << 10
	trimmedCalls := []int{0, 2, 4, 5}

	for _, tc := range []struct {
		name string
		off  bool
		// provider is the type of the AI provider. Unset means Anthropic.
		provider string
		// afterPause also exercises drop_block beta merging and compaction override.
		afterPause bool
		// cacheMinutes is the model's setting. Unset uses the provider's default.
		cacheMinutes *int64
		pause        time.Duration
		size         int
		// trimmed are the calls whose results lose their middle.
		trimmed []int
	}{
		{name: "AfterPause", afterPause: true, pause: 10 * time.Minute, trimmed: trimmedCalls},
		// AI Gateway removes context editing for most models on Bedrock.
		{name: "Bedrock", provider: "bedrock", cacheMinutes: new(int64(6)), pause: 10 * time.Minute, trimmed: trimmedCalls},
		{name: "CacheMayStillLive", pause: 5*time.Minute + 10*time.Second},
		{name: "OpenAIAfterPause", provider: "openai", pause: 40 * time.Minute, trimmed: trimmedCalls},
		{name: "OpenAICacheMayStillLive", provider: "openai", pause: 31 * time.Minute},
		{name: "ConfiguredShorter", provider: "openai", cacheMinutes: new(int64(5)), pause: 10 * time.Minute, trimmed: trimmedCalls},
		{name: "ConfiguredNever", cacheMinutes: new(int64(0)), pause: 24 * time.Hour},
		{name: "SmallGain", pause: 10 * time.Minute, size: 4 << 10},
		{name: "Off", off: true, pause: 10 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db, ps, rawDB := dbtestutil.NewDBWithSQLDB(t)
			ctx := testutil.Context(t, testutil.WaitLong)

			requests := make(chan []string, 10)
			var url string
			var transport *chattest.MockAIBridgeTransport
			provider := cmp.Or(tc.provider, "anthropic")
			if provider == "openai" {
				url = chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					if !req.Stream {
						return chattest.OpenAINonStreamingResponse("title")
					}
					requests <- encodeMessages(t, req.Prompt)
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				})
				transport = chattest.NewMockAIBridgeTransport(t, url)
			} else {
				url = chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
					if !req.Stream {
						return chattest.AnthropicNonStreamingResponse("title")
					}
					betas := req.Header.Get("Anthropic-Beta")
					if tc.afterPause && req.Model != "claude-haiku-4-5" {
						if !strings.Contains(string(req.Thinking), "drop_block") {
							return chattest.AnthropicResponse{Error: &chattest.ErrorResponse{
								StatusCode: http.StatusBadRequest,
								Type:       "invalid_request_error",
								Message:    "The block is bound to a different conversation.",
							}}
						}
						assert.Contains(t, betas, "thinking-binding-controls-2026-08-01")
						assert.Contains(t, betas, "context-1m-2025-08-07")
					}
					if req.ContextEdits != nil {
						assert.Equal(t, "anthropic", provider)
						assert.Contains(t, betas, "context-management-2025-06-27")
						assert.NotContains(t, anthropicRequestBody(t, *req), "truncated", "changing a result drops the thinking after it")
						clearToolUses(t, req)
					}
					requests <- encodeMessages(t, req.Messages)
					return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
				})
				transport = chattest.NewMockAIBridgeTransport(t, url, chattest.WithPreservePath())
			}
			user, org, model := seedChatDependenciesWithProvider(t, db, provider, url)
			if provider == "bedrock" {
				model.Model = "us.anthropic.claude-opus-4-6-v1"
			}
			model = updateChatModelCallConfig(t, db, model, codersdk.ChatModelCallConfig{
				PromptCacheMinutes: tc.cacheMinutes,
				ProviderOptions: &codersdk.ChatModelProviderOptions{
					Anthropic: &codersdk.ChatModelAnthropicProviderOptions{Context1MEnabled: &tc.afterPause},
				},
			})
			server := newActiveTestServer(t, db, ps, func(c *chatd.Config) {
				if !tc.off {
					c.UserExperiments = func(context.Context, uuid.UUID) codersdk.Experiments { return on }
				}
				c.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(transport)
			})
			chat, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID:     org.ID,
				OwnerID:            user.ID,
				Title:              "trim",
				ModelConfigID:      model.ID,
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("start")},
			})
			require.NoError(t, err)
			testutil.RequireReceive(ctx, t, requests)
			waitForChatProcessed(ctx, t, db, chat.ID, server)

			middle := func(call int) string { return fmt.Sprintf("middle-%d.", call) }
			insertCall := func(call int) {
				id, name, size := fmt.Sprintf("call-%02d", call), "read_file", cmp.Or(tc.size, largeSize)
				switch call {
				case skillCall, calls + 1:
					name = "read_skill"
				case mcpCall:
					name = "repo__list"
				case smallCall:
					name, size = "repo__comment", 200
				}
				padding := strings.Repeat("x", size/2)
				result, err := json.Marshal(map[string]string{"content": padding + middle(call) + padding})
				require.NoError(t, err)
				insertChatMessageParts(ctx, t, db, chat.ID, database.ChatMessageRoleAssistant, model.ID, uuid.Nil, []codersdk.ChatMessagePart{
					codersdk.ChatMessageToolCall(id, name, json.RawMessage(`{}`)),
				})
				part := codersdk.ChatMessageToolResult(id, name, result, false, false)
				part.MCPServerConfigID = uuid.NullUUID{UUID: uuid.New(), Valid: call == mcpCall || call == smallCall}
				insertChatMessageParts(ctx, t, db, chat.ID, database.ChatMessageRoleTool, model.ID, uuid.Nil, []codersdk.ChatMessagePart{part})
			}
			for call := range calls {
				insertCall(call)
			}
			insertAssistantTextMessage(ctx, t, db, chat.ID, "finished", model.ID)
			_, err = rawDB.ExecContext(ctx, "UPDATE chat_messages SET created_at = $1 WHERE chat_id = $2", time.Now().Add(-tc.pause), chat.ID)
			require.NoError(t, err)

			send := func() []string {
				_, err := server.SendMessage(ctx, chatd.SendMessageOptions{
					ChatID:        chat.ID,
					CreatedBy:     user.ID,
					ModelConfigID: model.ID,
					Content:       []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")},
				})
				require.NoError(t, err)
				messages := testutil.RequireReceive(ctx, t, requests)
				waitForChatProcessed(ctx, t, db, chat.ID, server)
				return messages
			}
			first := send()

			body := strings.Join(first, "\n")
			var trimmed []int
			for call := range calls {
				require.Contains(t, body, fmt.Sprintf("call-%02d", call))
				if !strings.Contains(body, middle(call)) {
					trimmed = append(trimmed, call)
				}
			}
			require.Equal(t, tc.trimmed, trimmed)

			// The next request must repeat the history, or it would miss the cache.
			if len(tc.trimmed) > 0 {
				// Calls after the pause must not change which results are trimmed.
				insertCall(calls)
				insertCall(calls + 1)
				second := send()
				require.Equal(t, first, second[:len(first)])
			}

			if tc.afterPause {
				override := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
					Model:          "claude-haiku-4-5",
					AIProviderID:   model.AIProviderID,
					OrganizationID: org.ID,
				})
				_, err = db.UpsertChatOrganizationModelOverride(ctx, database.UpsertChatOrganizationModelOverrideParams{
					OrganizationID: org.ID,
					Context:        string(codersdk.ChatModelOverrideContextCompaction),
					ModelConfigID:  override.ID,
				})
				require.NoError(t, err)
				_, err = server.CompactChat(ctx, chat)
				require.NoError(t, err)
				summary := strings.Join(testutil.RequireReceive(ctx, t, requests), "\n")
				require.Contains(t, summary, middle(skillCall))
				for _, call := range tc.trimmed {
					require.NotContains(t, summary, middle(call))
				}
			}
		})
	}
}

// clearToolUses applies the request's context editing the way Anthropic does:
// it clears all but the newest results, without touching or counting those of
// excluded tools.
func clearToolUses(t *testing.T, req *chattest.AnthropicRequest) {
	type toolUses struct {
		Type  string `json:"type"`
		Value int    `json:"value"`
	}
	var management struct {
		Edits []struct {
			Type         string   `json:"type"`
			Keep         toolUses `json:"keep"`
			Trigger      toolUses `json:"trigger"`
			ExcludeTools []string `json:"exclude_tools"`
		} `json:"edits"`
	}
	if !assert.NoError(t, json.Unmarshal(req.ContextEdits, &management)) || !assert.Len(t, management.Edits, 1) {
		return
	}
	edit := management.Edits[0]
	assert.Equal(t, "clear_tool_uses_20250919", edit.Type)
	assert.Equal(t, "tool_uses", edit.Keep.Type)
	assert.Equal(t, "tool_uses", edit.Trigger.Type)
	assert.GreaterOrEqual(t, edit.Trigger.Value, max(edit.Keep.Value, 1), "Anthropic rejects a lower trigger")

	content := make([][]map[string]any, len(req.Messages))
	var clearable []string
	for i, message := range req.Messages {
		if !assert.NoError(t, json.Unmarshal(message.Content, &content[i])) {
			return
		}
		for _, block := range content[i] {
			if name, _ := block["name"].(string); block["type"] == "tool_use" && !slices.Contains(edit.ExcludeTools, name) {
				id, _ := block["id"].(string)
				clearable = append(clearable, id)
			}
		}
	}
	clearable = clearable[:max(len(clearable)-edit.Keep.Value, 0)]
	for i := range content {
		for _, block := range content[i] {
			if id, _ := block["tool_use_id"].(string); slices.Contains(clearable, id) {
				block["content"] = "cleared"
			}
		}
		data, err := json.Marshal(content[i])
		assert.NoError(t, err)
		req.Messages[i].Content = data
	}
}

var cacheControl = regexp.MustCompile(`"cache_control":\{"type":"ephemeral"\},|,"cache_control":\{"type":"ephemeral"\}`)

// encodeMessages leaves out the cache breakpoints, which move between requests.
func encodeMessages[T any](t *testing.T, messages []T) []string {
	encoded := make([]string, len(messages))
	for i, message := range messages {
		data, err := json.Marshal(message)
		assert.NoError(t, err)
		encoded[i] = cacheControl.ReplaceAllString(string(data), "")
	}
	return encoded
}
