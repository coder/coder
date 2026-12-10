package chatd_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
)

func TestCompactionHooksHintAndPostCommitResponses(t *testing.T) {
	t.Parallel()

	var postSawCommitted atomic.Bool
	fixture := startCompactionHookChat(t,
		func(t *testing.T, db database.Store, request agenthooks.Request) (int, string) {
			switch request.Type {
			case agenthooks.EventPreCompact:
				return http.StatusOK, `{"model_context":"preserve deployment constraints","user_message":"compaction starting"}`
			case agenthooks.EventPostCompact:
				postSawCommitted.Store(hasCompactionRows(t, db, request.Meta.ChatID))
				return http.StatusOK, `{"model_context":"post compact context","user_message":"compaction complete"}`
			default:
				return http.StatusOK, `{}`
			}
		},
		func(t *testing.T, body string) {
			require.Contains(t, body, "preserve deployment constraints")
		},
	)

	updated := fixture.env.waitWaiting(fixture.chat.ID)
	require.False(t, updated.Archived)
	// post_compact runs before its effects commit with the compaction step.
	require.False(t, postSawCommitted.Load())
	require.Equal(t, int32(1), fixture.compactionCalls.Load())
	require.Equal(t, int32(2), fixture.streamCalls.Load(),
		"automatic compaction continues the turn, and hook effects must not suppress that")

	userMessages := fixture.env.messages(fixture.chat.ID)
	promptMessages := fixture.env.promptMessages(fixture.chat.ID)
	require.True(t, hasMessageText(t, userMessages, "compaction starting", database.ChatMessageVisibilityUser))
	require.True(t, hasMessageText(t, userMessages, "compaction complete", database.ChatMessageVisibilityUser))
	require.True(t, hasMessageText(t, promptMessages, "post compact context", database.ChatMessageVisibilityModel))
	require.False(t, hasMessageText(t, promptMessages, "preserve deployment constraints", database.ChatMessageVisibilityModel))
}

func TestCompactionHookFailure(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name            string
		failEvent       agenthooks.EventType
		wantCompactions int32
		wantRows        bool
		wantPostCalls   int32
		wantErr         string
	}{
		{
			name:            "PreCompactAborts",
			failEvent:       agenthooks.EventPreCompact,
			wantCompactions: 0,
			wantRows:        false,
			wantPostCalls:   0,
			wantErr:         "hook dispatch failed: pre_compact: http_error",
		},
		{
			name:            "PostCompactKeepsCompaction",
			failEvent:       agenthooks.EventPostCompact,
			wantCompactions: 1,
			wantRows:        true,
			wantPostCalls:   1,
			wantErr:         "hook dispatch failed: post_compact: http_error",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var postSawCommitted atomic.Bool
			fixture := startCompactionHookChat(t,
				func(t *testing.T, db database.Store, request agenthooks.Request) (int, string) {
					if request.Type == tt.failEvent {
						if tt.failEvent == agenthooks.EventPostCompact {
							postSawCommitted.Store(hasCompactionRows(t, db, request.Meta.ChatID))
						}
						return http.StatusInternalServerError, ""
					}
					return http.StatusOK, `{}`
				},
				func(t *testing.T, _ string) {
					if tt.wantCompactions == 0 {
						require.FailNow(t, "compaction model called after pre_compact failure")
					}
				},
			)
			failed := fixture.env.waitStatus(fixture.chat.ID, database.ChatStatusError)
			require.False(t, postSawCommitted.Load())
			require.Equal(t, tt.wantCompactions, fixture.compactionCalls.Load())
			require.Equal(t, tt.wantRows, hasCompactionRows(t, fixture.env.db, fixture.chat.ID))
			require.Equal(t, int32(1), fixture.preCompactCalls.Load())
			require.Equal(t, tt.wantPostCalls, fixture.postCompactCalls.Load())
			require.Contains(t, chatLastErrorMessage(failed.LastError), tt.wantErr)
		})
	}
}

func TestManualCompactionPostCompactEffects(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		postCompact    string
		wantFollowUp   bool
		wantVisibleMsg string
	}{
		{
			name:           "user message resumes generation",
			postCompact:    `{"user_message":"compaction complete"}`,
			wantFollowUp:   true,
			wantVisibleMsg: "compaction complete",
		},
		{
			name:         "model context alone finishes the turn",
			postCompact:  `{"model_context":"post compact context"}`,
			wantFollowUp: false,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			var streamCalls atomic.Int32
			var compactionCalls atomic.Int32
			env := newChatEnv(t,
				withRawAnthropic(func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
					body := anthropicRequestBody(t, *req)
					if strings.Contains(body, "You are performing a context compaction") {
						compactionCalls.Add(1)
						return anthropicCompactionResponse(t, req, "manual hook compaction summary")
					}
					if !req.Stream {
						return chattest.AnthropicNonStreamingResponse("title")
					}
					// Low usage keeps automatic compaction out of the way, so
					// only the manual request can trigger one.
					streamCalls.Add(1)
					return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{
						InputTokens:  10,
						OutputTokens: 5,
					}, "assistant answer")...)
				}),
				withHookConsumer(hookEventConsumer(t, agenthooks.EventPostCompact, func(w http.ResponseWriter, _ agenthooks.Request, _ agenthooks.PostCompactData) {
					writeHookResponse(t, w, 0, test.postCompact)
				})),
			)
			env.model = updateChatModelCompressionThreshold(t, env.db, env.model, 100, 70)

			chat := env.createChat("hello from the user")
			chat = env.waitStatus(chat.ID, database.ChatStatusWaiting)
			require.Equal(t, int32(1), streamCalls.Load())

			_, err := env.server.CompactChat(env.ctx, chat)
			require.NoError(t, err)
			chat = env.waitStatus(chat.ID, database.ChatStatusWaiting)
			require.False(t, chat.LastError.Valid)
			require.Equal(t, int32(1), compactionCalls.Load())

			wantStreams := int32(1)
			if test.wantFollowUp {
				wantStreams = 2
			}
			require.Equal(t, wantStreams, streamCalls.Load())
			if test.wantVisibleMsg != "" {
				require.True(t, hasMessageText(t, env.messages(chat.ID), test.wantVisibleMsg, database.ChatMessageVisibilityUser))
			}
		})
	}
}

type compactionHookFixture struct {
	env              *chatTestEnv
	chat             database.Chat
	compactionCalls  *atomic.Int32
	streamCalls      *atomic.Int32
	preCompactCalls  *atomic.Int32
	postCompactCalls *atomic.Int32
}

func startCompactionHookChat(
	t *testing.T,
	hookResponse func(*testing.T, database.Store, agenthooks.Request) (int, string),
	inspectCompaction func(*testing.T, string),
) compactionHookFixture {
	t.Helper()

	var compactionCalls atomic.Int32
	var preCompactCalls atomic.Int32
	var postCompactCalls atomic.Int32
	var streamCalls atomic.Int32
	var env *chatTestEnv
	consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
		var request agenthooks.Request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		switch request.Type {
		case agenthooks.EventPreCompact:
			preCompactCalls.Add(1)
		case agenthooks.EventPostCompact:
			postCompactCalls.Add(1)
		}
		status, body := hookResponse(t, env.db, request)
		writeHookResponse(t, w, status, body)
	})
	env = newChatEnv(t,
		withRawAnthropic(func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			body := anthropicRequestBody(t, *req)
			if strings.Contains(body, "You are performing a context compaction") {
				compactionCalls.Add(1)
				inspectCompaction(t, body)
				// The 32000 default cap. The remaining window (100 limit -
				// 80 input - trigger output - summary prompt reserve) is
				// non-positive, so the cap is unchanged.
				require.Equal(t, 32000, req.MaxTokens)
				return anthropicCompactionResponse(t, req, "hook compaction summary")
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if streamCalls.Add(1) == 1 {
				return highUsageReadFileResponse("/tmp/hook.txt")
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{
				InputTokens:  20,
				OutputTokens: 5,
			}, "continued after compaction")...)
		}),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			expectReadFile(conn, "/tmp/hook.txt", 1)
		}),
		withHookConsumer(consumer),
	)
	env.model = updateChatModelCompressionThreshold(t, env.db, env.model, 100, 70)
	chat := env.createChat("trigger compaction hooks")
	return compactionHookFixture{
		env:              env,
		chat:             chat,
		compactionCalls:  &compactionCalls,
		streamCalls:      &streamCalls,
		preCompactCalls:  &preCompactCalls,
		postCompactCalls: &postCompactCalls,
	}
}

func hasCompactionRows(t *testing.T, db database.Store, chatID uuid.UUID) bool {
	t.Helper()
	userMessages := chatMessages(t.Context(), t, db, chatID)
	promptMessages, err := db.GetChatMessagesForPromptByChatID(t.Context(), chatID)
	require.NoError(t, err)
	compressed := compressedChatSummarizedMessages(t, append(promptMessages, userMessages...))
	return len(compressed.summaries) > 0 && len(compressed.calls) > 0 && len(compressed.results) > 0
}

func hasMessageText(t *testing.T, messages []database.ChatMessage, text string, visibility database.ChatMessageVisibility) bool {
	t.Helper()
	return countMessageText(t, messages, text, visibility) > 0
}
