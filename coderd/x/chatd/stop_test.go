package chatd_test

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

func TestStopHookNoOpFinishesTurn(t *testing.T) {
	t.Parallel()

	var stopCalls atomic.Int32
	env := newChatEnv(t,
		withOpenAI(openAIResponses()),
		withHookConsumer(stopConsumer(t, func() (int, string) {
			stopCalls.Add(1)
			return http.StatusOK, `{}`
		})),
	)
	chat := env.createChat("finish normally")
	testutil.Eventually(env.ctx, t, func(context.Context) bool {
		return stopCalls.Load() == 1
	}, testutil.IntervalFast)
	env.waitStatus(chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(1), stopCalls.Load())
}

func TestStopHookNudgeContinuesOnce(t *testing.T) {
	t.Parallel()

	var modelCalls atomic.Int32
	var stopCalls atomic.Int32
	env := newChatEnv(t,
		withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			switch modelCalls.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("first answer")...)
			case 2:
				var found bool
				for _, message := range req.Messages {
					found = found || strings.Contains(message.Content, "continue please")
				}
				require.True(t, found)
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("second answer")...)
			default:
				require.FailNow(t, "stop nudge exceeded continuation cap")
				return chattest.OpenAIStreamingResponse()
			}
		}),
		withHookConsumer(stopConsumer(t, func() (int, string) {
			stopCalls.Add(1)
			return http.StatusOK, `{"model_context":"continue please"}`
		})),
	)
	chat := env.createChat("continue once")
	testutil.Eventually(env.ctx, t, func(context.Context) bool {
		return stopCalls.Load() == 2
	}, testutil.IntervalFast)
	env.waitStatus(chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(2), modelCalls.Load())
	require.Equal(t, int32(2), stopCalls.Load())

	var contextRows int
	for _, message := range env.promptMessages(chat.ID) {
		parts, err := chatprompt.ParseContent(message)
		require.NoError(t, err)
		if len(parts) == 1 && parts[0].Text == "continue please" {
			contextRows++
			require.Equal(t, database.ChatMessageVisibilityModel, message.Visibility)
		}
	}
	require.Equal(t, 2, contextRows)
}

func TestStopHookDispatchFailureErrorsChat(t *testing.T) {
	t.Parallel()

	env := newChatEnv(t,
		withOpenAI(openAIResponses()),
		withHookConsumer(stopConsumer(t, func() (int, string) {
			return http.StatusInternalServerError, ""
		})),
	)
	chat := env.createChat("fail on stop")
	failed := env.waitStatus(chat.ID, database.ChatStatusError)
	require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: stop: http_error")
}

func stopConsumer(t *testing.T, response func() (int, string)) *hookConsumer {
	t.Helper()
	return hookEventConsumer(t, agenthooks.EventStop, func(w http.ResponseWriter, _ agenthooks.Request, _ agenthooks.StopData) {
		status, body := response()
		w.WriteHeader(status)
		if body != "" {
			_, err := w.Write([]byte(body))
			require.NoError(t, err)
		}
	})
}
