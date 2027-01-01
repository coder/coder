package chatd_test

import (
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// A thought signature must come back with its tool call in every later request
// to the model that issued it, and only to that model.
func TestActiveServer_GeminiThoughtSignatures(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	var mu sync.Mutex
	var signatures []string
	url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		mu.Lock()
		defer mu.Unlock()
		signatures = append(signatures, gjson.GetBytes(req.RawBody,
			"messages.#(tool_calls).tool_calls.0.extra_content.google.thought_signature").String())
		if len(signatures) > 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		}
		chunk := chattest.OpenAIToolCallChunk("list_templates", "{}")
		chunk.Choices[0].ToolCalls[0].ExtraContent = map[string]any{"google": map[string]any{"thought_signature": "sig+/="}}
		return chattest.OpenAIStreamingResponse(chunk)
	})

	user, org, model := seedChatDependenciesWithProvider(t, db, "google", url)
	other := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model: "gemini-other", AIProviderID: model.AIProviderID, OrganizationID: org.ID,
	})
	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
	})
	chat := createChatThroughServer(ctx, t, db, server, org.ID, user.ID, model.ID, "first")
	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	for _, modelID := range []uuid.UUID{model.ID, other.ID} {
		_, err := server.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, CreatedBy: user.ID, ModelConfigID: modelID,
			Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("next")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	}

	mu.Lock()
	defer mu.Unlock()
	require.Equal(t, []string{"", "sig+/=", "sig+/=", ""}, signatures)
}
