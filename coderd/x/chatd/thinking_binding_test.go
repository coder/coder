package chatd_test

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
)

func TestThinkingBinding_RetriesWithDropBlock(t *testing.T) {
	t.Parallel()

	type dropBlockSent struct {
		beta  bool
		field bool
	}

	var (
		mu   sync.Mutex
		sent []dropBlockSent
	)
	env := newChatEnv(t, withAnthropic(func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
		mu.Lock()
		sent = append(sent, dropBlockSent{
			beta:  strings.Contains(req.Header.Get("Anthropic-Beta"), "thinking-binding-controls-2026-08-01"),
			field: strings.Contains(string(req.Thinking), `"prefix_mismatch_behavior":"drop_block"`),
		})
		n, dropBlock := len(sent), sent[len(sent)-1].field
		mu.Unlock()
		if n == 4 || n == 6 {
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("ok")...)
		}
		if dropBlock {
			return chattest.AnthropicResponse{Error: &chattest.ErrorResponse{
				StatusCode: http.StatusBadRequest,
				Type:       "invalid_request_error",
				Message:    "thinking.block_binding: Extra inputs are not permitted",
			}}
		}
		return chattest.AnthropicResponse{Error: &chattest.ErrorResponse{
			StatusCode: http.StatusBadRequest,
			Type:       "invalid_request_error",
			Message:    "messages.1.content.0: Invalid `signature` in `thinking` block. The block is bound to a different conversation.",
		}}
	}))

	// Chat 1's drop_block retry fails, so chat 2 still starts without
	// drop_block. Chat 2's retry succeeds, so chat 3 sends drop_block
	// first. That is rejected, and the retry without it succeeds and
	// clears the hint, so chat 4 starts without drop_block again.
	for _, want := range []database.ChatStatus{database.ChatStatusError, database.ChatStatusWaiting, database.ChatStatusWaiting, database.ChatStatusError} {
		chat := env.createChat("hello")
		env.waitStatus(chat.ID, want)
	}

	mu.Lock()
	defer mu.Unlock()
	withDropBlock := dropBlockSent{beta: true, field: true}
	require.Equal(t, []dropBlockSent{{}, withDropBlock, {}, withDropBlock, withDropBlock, {}, {}, withDropBlock}, sent)
}
