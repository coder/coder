package chatd_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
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
		writeHookResponse(t, w, 0, body)
	})
	env = newChatEnv(t,
		withOpenAI(func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if modelCalls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(openAIToolCallsChunk(
					openAIToolCallSpec{id: "call_first", name: "read_file", args: `{"path":"/tmp/first.txt"}`},
					openAIToolCallSpec{id: "call_second", name: "read_file", args: `{"path":"/tmp/second.txt"}`},
				))
			}
			requireToolBeforeContext(t, req.Messages, "package main", "lint feedback")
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

	userMessages := env.messages(chat.ID)
	var toolResults int
	for _, message := range userMessages {
		if message.Role == database.ChatMessageRoleTool {
			toolResults++
		}
	}
	require.Equal(t, 2, toolResults)
	require.Equal(t, 1, countMessageText(t, env.promptMessages(chat.ID), "lint feedback", database.ChatMessageVisibilityModel))
	require.Equal(t, 1, countMessageText(t, userMessages, "tool notice", database.ChatMessageVisibilityUser))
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
			requireToolBeforeContext(t, req.Messages, "answer", "dynamic feedback")
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		}),
		withHookConsumer(hookEventConsumer(t, agenthooks.EventPostToolUse, func(w http.ResponseWriter, _ agenthooks.Request, data agenthooks.PostToolUseData) {
			postCalls.Add(1)
			require.Equal(t, "call_dynamic_result", data.ToolUseID)
			require.Equal(t, "my_dynamic_tool", data.ToolName)
			require.JSONEq(t, `{"answer":42}`, string(data.ToolResponse))
			writeHookResponse(t, w, 0, `{"model_context":"dynamic feedback","user_message":"dynamic notice"}`)
		})),
	)
	chat := env.createChat("call the dynamic tool", func(opts *chatd.CreateOptions) {
		opts.DynamicTools = dynamicToolJSON(t, "my_dynamic_tool")
	})
	env.waitRequiresAction(chat.ID)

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
	require.Equal(t, 1, countMessageText(t, env.messages(chat.ID), "dynamic notice", database.ChatMessageVisibilityUser))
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
			writeHookResponse(t, w, 0, `{}`)
		})),
	)
	chat := env.createChat("call the dynamic tool", func(opts *chatd.CreateOptions) {
		opts.DynamicTools = dynamicToolJSON(t, "my_dynamic_tool")
	})
	env.waitRequiresAction(chat.ID)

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
	require.Empty(t, filterToolResultParts(env.toolParts(chat.ID)), "rejected submission must not commit tool results")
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
			writeHookResponse(t, w, 0, `{}`)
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
			writeHookResponse(t, w, 0, `{}`)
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
