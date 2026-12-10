package chatd_test

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

func TestPostToolUseHookResponsesCommitWithResults(t *testing.T) {
	t.Parallel()

	var modelCalls atomic.Int32
	var mu sync.Mutex
	var received []agenthooks.PostToolUseData
	var env *chatTestEnv
	consumer := hookEventConsumer(t, agenthooks.EventPostToolUse, func(w http.ResponseWriter, req agenthooks.Request, data agenthooks.PostToolUseData) {
		mu.Lock()
		received = append(received, data)
		index := len(received)
		mu.Unlock()

		for _, message := range env.messages(req.Meta.ChatID) {
			require.NotEqual(t, database.ChatMessageRoleTool, message.Role)
		}
		body := `{}`
		if index == 1 {
			body = `{"model_context":"lint feedback","user_message":"tool notice"}`
		}
		_, err := w.Write([]byte(body))
		require.NoError(t, err)
	})
	env = newChatEnv(t,
		withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if modelCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
					openAIToolCallSpec{id: "call_first", name: "read_file", args: `{"path":"/tmp/first.txt"}`},
					openAIToolCallSpec{id: "call_second", name: "read_file", args: `{"path":"/tmp/second.txt"}`},
				))
			}
			toolResultIndex := -1
			contextIndex := -1
			for i, message := range req.Messages {
				if message.Role == "tool" && strings.Contains(message.Content, "package main") {
					toolResultIndex = i
				}
				if strings.Contains(message.Content, "lint feedback") {
					contextIndex = i
				}
			}
			require.NotEqual(t, -1, toolResultIndex)
			require.NotEqual(t, -1, contextIndex)
			require.Less(t, toolResultIndex, contextIndex)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		}),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			expectReadFile(conn, gomock.Any(), 2)
		}),
		withHookConsumer(consumer),
	)
	chat := env.createChat("read both files")
	env.waitStatus(chat.ID, database.ChatStatusWaiting)

	mu.Lock()
	receivedSnapshot := slices.Clone(received)
	mu.Unlock()
	require.Len(t, receivedSnapshot, 2)
	require.Equal(t, "call_first", receivedSnapshot[0].ToolUseID)
	require.Equal(t, "call_second", receivedSnapshot[1].ToolUseID)
	require.Equal(t, "read_file", receivedSnapshot[0].ToolName)
	require.Empty(t, receivedSnapshot[0].ToolError)
	require.Contains(t, string(receivedSnapshot[0].ToolResponse), "package main")

	var toolResults, userMessages int
	for _, message := range env.messages(chat.ID) {
		parts, err := chatprompt.ParseContent(message)
		require.NoError(t, err)
		if message.Role == database.ChatMessageRoleTool {
			toolResults++
		}
		if len(parts) == 1 && parts[0].Text == "tool notice" {
			userMessages++
			require.Equal(t, database.ChatMessageVisibilityUser, message.Visibility)
		}
	}
	var modelContexts int
	for _, message := range env.promptMessages(chat.ID) {
		parts, err := chatprompt.ParseContent(message)
		require.NoError(t, err)
		if len(parts) == 1 && parts[0].Text == "lint feedback" {
			modelContexts++
			require.Equal(t, database.ChatMessageVisibilityModel, message.Visibility)
		}
	}
	require.Equal(t, 2, toolResults)
	require.Equal(t, 1, modelContexts)
	require.Equal(t, 1, userMessages)
}

func TestPostToolUseHookDynamicResult(t *testing.T) {
	t.Parallel()

	var modelCalls atomic.Int32
	var postCalls atomic.Int32
	env := newChatEnv(t,
		withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if modelCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
					openAIToolCallSpec{id: "call_dynamic_result", name: "my_dynamic_tool", args: `{"query":"value"}`},
				))
			}
			resultIndex := -1
			contextIndex := -1
			for i, message := range req.Messages {
				if message.Role == "tool" && strings.Contains(message.Content, "answer") {
					resultIndex = i
				}
				if strings.Contains(message.Content, "dynamic feedback") {
					contextIndex = i
				}
			}
			require.NotEqual(t, -1, resultIndex)
			require.NotEqual(t, -1, contextIndex)
			require.Less(t, resultIndex, contextIndex)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		}),
		withHookConsumer(hookEventConsumer(t, agenthooks.EventPostToolUse, func(w http.ResponseWriter, _ agenthooks.Request, data agenthooks.PostToolUseData) {
			postCalls.Add(1)
			require.Equal(t, "call_dynamic_result", data.ToolUseID)
			require.Equal(t, "my_dynamic_tool", data.ToolName)
			require.JSONEq(t, `{"answer":42}`, string(data.ToolResponse))
			_, err := w.Write([]byte(`{"model_context":"dynamic feedback","user_message":"dynamic notice"}`))
			require.NoError(t, err)
		})),
	)
	chat := env.createChat("call the dynamic tool", func(opts *chatd.CreateOptions) {
		opts.DynamicTools = dynamicToolJSON(t, "my_dynamic_tool")
	})
	testutil.Eventually(env.ctx, t, func(ctx context.Context) bool {
		updated, err := env.db.GetChatByID(ctx, chat.ID)
		return err == nil && updated.Status == database.ChatStatusRequiresAction
	}, testutil.IntervalFast)

	submitOpts := chatd.SubmitToolResultsOptions{
		ChatID:        chat.ID,
		UserID:        env.user.ID,
		ModelConfigID: env.model.ID,
		Results: []codersdk.ToolResult{{
			ToolCallID: "call_dynamic_result",
			Output:     json.RawMessage(`{"answer":42}`),
		}},
	}
	require.NoError(t, env.server.SubmitToolResults(env.ctx, submitOpts))
	env.waitStatus(chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(1), postCalls.Load())

	require.Error(t, env.server.SubmitToolResults(env.ctx, submitOpts))
	require.Equal(t, int32(1), postCalls.Load())
	var notices int
	for _, message := range env.messages(chat.ID) {
		if hookMessageText(t, message) == "dynamic notice" {
			notices++
		}
	}
	require.Equal(t, 1, notices)
}

func TestPostToolUseHookDynamicFailureRejectsSubmission(t *testing.T) {
	t.Parallel()

	var postCalls atomic.Int32
	var failPostToolUse atomic.Bool
	failPostToolUse.Store(true)
	env := newChatEnv(t,
		withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
				openAIToolCallSpec{id: "call_dynamic_failure", name: "my_dynamic_tool", args: `{}`},
			))
		}),
		withHookConsumer(hookEventConsumer(t, agenthooks.EventPostToolUse, func(w http.ResponseWriter, _ agenthooks.Request, _ agenthooks.PostToolUseData) {
			postCalls.Add(1)
			if failPostToolUse.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, err := w.Write([]byte(`{}`))
			require.NoError(t, err)
		})),
	)
	chat := env.createChat("call the dynamic tool", func(opts *chatd.CreateOptions) {
		opts.DynamicTools = dynamicToolJSON(t, "my_dynamic_tool")
	})
	testutil.Eventually(env.ctx, t, func(ctx context.Context) bool {
		updated, err := env.db.GetChatByID(ctx, chat.ID)
		return err == nil && updated.Status == database.ChatStatusRequiresAction
	}, testutil.IntervalFast)

	submitOpts := chatd.SubmitToolResultsOptions{
		ChatID:        chat.ID,
		UserID:        env.user.ID,
		ModelConfigID: env.model.ID,
		Results: []codersdk.ToolResult{{
			ToolCallID: "call_dynamic_failure",
			Output:     json.RawMessage(`{"answer":42}`),
		}},
	}
	err := env.server.SubmitToolResults(env.ctx, submitOpts)
	var dispatchErr *dispatch.Error
	require.ErrorAs(t, err, &dispatchErr)

	unchanged := env.getChat(chat.ID)
	require.Equal(t, database.ChatStatusRequiresAction, unchanged.Status)
	require.False(t, unchanged.LastError.Valid)
	for _, part := range env.toolParts(chat.ID) {
		require.NotEqual(t, codersdk.ChatMessagePartTypeToolResult, part.Type,
			"rejected submission must not commit tool results")
	}
	require.Equal(t, int32(1), postCalls.Load())

	failPostToolUse.Store(false)
	require.NoError(t, env.server.SubmitToolResults(env.ctx, submitOpts))
	result := requireToolResultPart(t, env.toolParts(chat.ID), "my_dynamic_tool")
	require.JSONEq(t, `{"answer":42}`, string(result.Result))
	require.Equal(t, int32(2), postCalls.Load())
}

func TestPostToolUseHookFailureCommitsResultThenErrors(t *testing.T) {
	t.Parallel()

	var postCalls atomic.Int32
	env := newChatEnv(t,
		withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
				openAIToolCallSpec{id: "call_failure", name: "read_file", args: `{"path":"/tmp/file.txt"}`},
			))
		}),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			expectReadFile(conn, "/tmp/file.txt", 1)
		}),
		withHookConsumer(hookEventConsumer(t, agenthooks.EventPostToolUse, func(w http.ResponseWriter, _ agenthooks.Request, data agenthooks.PostToolUseData) {
			postCalls.Add(1)
			require.Equal(t, "call_failure", data.ToolUseID)
			w.WriteHeader(http.StatusInternalServerError)
		})),
	)
	chat := env.createChat("read the file")
	failed := env.waitStatus(chat.ID, database.ChatStatusError)

	result := requireToolResultPart(t, env.toolParts(chat.ID), "read_file")
	require.Contains(t, string(result.Result), "package main")
	require.Equal(t, int32(1), postCalls.Load())
	require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: post_tool_use: http_error")
}

func TestSubagentSpawnHookDispatchFailureCommitsSiblingResults(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var postToolUseIDs []string
	env := newChatEnv(t,
		withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
				openAIToolCallSpec{id: "call_sibling", name: "read_file", args: `{"path":"/tmp/sibling.txt"}`},
				openAIToolCallSpec{id: "call_spawn", name: "spawn_agent", args: `{"type":"general","prompt":"child admission prompt"}`},
			))
		}),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			conn.EXPECT().ReadFileLines(gomock.Any(), gomock.Any(), int64(1), int64(0), gomock.Any()).
				Return(workspacesdk.ReadFileLinesResponse{
					Success:    true,
					FileSize:   7,
					TotalLines: 1,
					LinesRead:  1,
					Content:    "sibling",
				}, nil)
		}),
		withHookConsumer(newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var request agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			switch request.Type {
			case agenthooks.EventUserPromptSubmit:
				data := decodeHookData[agenthooks.UserPromptSubmitData](t, request)
				if data.Prompt == "child admission prompt" {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			case agenthooks.EventPostToolUse:
				data := decodeHookData[agenthooks.PostToolUseData](t, request)
				mu.Lock()
				postToolUseIDs = append(postToolUseIDs, data.ToolUseID)
				mu.Unlock()
			}
			_, err := w.Write([]byte(`{}`))
			require.NoError(t, err)
		})),
	)
	chat := env.createChat("read a file and spawn a child")
	failed := env.waitStatus(chat.ID, database.ChatStatusError)
	require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: user_prompt_submit: http_error")

	messages := env.messages(chat.ID)
	require.Len(t, messages, 4)
	require.Equal(t, database.ChatMessageRoleTool, messages[2].Role)
	require.Equal(t, database.ChatMessageRoleTool, messages[3].Role)
	sibling := string(messages[2].Content.RawMessage)
	require.Contains(t, sibling, "call_sibling")
	require.Contains(t, sibling, "sibling")
	spawn := string(messages[3].Content.RawMessage)
	require.Contains(t, spawn, "call_spawn")
	require.Contains(t, spawn, "lifecycle hook returned HTTP status 500")

	mu.Lock()
	dispatched := slices.Clone(postToolUseIDs)
	mu.Unlock()
	require.Equal(t, []string{"call_sibling"}, dispatched,
		"the spawn tool never ran, so it has no use to post-process")
}

func TestPostToolUseHookFailureDispatchesRemainingResults(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	results := map[string]string{}
	env := newChatEnv(t,
		withOpenAI(func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
				openAIToolCallSpec{id: "call_first", name: "read_file", args: `{"path":"/tmp/first.txt"}`},
				openAIToolCallSpec{id: "call_second", name: "read_file", args: `{"path":"/tmp/second.txt"}`},
			))
		}),
		withWorkspace(func(conn *agentconnmock.MockAgentConn) {
			expectReadFile(conn, gomock.Any(), 2)
		}),
		withHookConsumer(hookEventConsumer(t, agenthooks.EventPostToolUse, func(w http.ResponseWriter, _ agenthooks.Request, data agenthooks.PostToolUseData) {
			result := "ok"
			if data.ToolUseID == "call_first" {
				result = "http_error"
			}
			mu.Lock()
			results[data.ToolUseID] = result
			mu.Unlock()
			if result == "http_error" {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, err := w.Write([]byte(`{}`))
			require.NoError(t, err)
		})),
	)
	chat := env.createChat("read both files")
	failed := env.waitStatus(chat.ID, database.ChatStatusError)

	mu.Lock()
	received := make(map[string]string, len(results))
	for toolUseID, result := range results {
		received[toolUseID] = result
	}
	mu.Unlock()
	require.Equal(t, map[string]string{
		"call_first":  "http_error",
		"call_second": "ok",
	}, received)
	require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: post_tool_use: http_error")
}
