package chatd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

type hookConsumer struct {
	server *httptest.Server
	url    string
}

func newHookConsumer(t *testing.T, handler http.HandlerFunc) *hookConsumer {
	t.Helper()
	path := "/hooks/" + uuid.NewString()
	mux := http.NewServeMux()
	mux.Handle("POST "+path, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return &hookConsumer{server: server, url: server.URL + path}
}

func newHookDispatcher(t *testing.T, _ database.Store, consumer *hookConsumer) *dispatch.Dispatcher {
	t.Helper()
	return dispatch.New(
		slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		consumer.server.Client(), consumer.url, false, "test-hook-secret-32-bytes-minimum!!",
		time.Second, "test-deployment", "test-version", prometheus.NewRegistry(),
	)
}

func newHookTestServer(t *testing.T, db database.Store, ps dbpubsub.Pubsub, consumer *hookConsumer) *chatd.Server {
	t.Helper()
	return newTestServer(t, db, ps, uuid.New(), func(cfg *chatd.Config) {
		cfg.HookDispatcher = newHookDispatcher(t, db, consumer)
	})
}

func hookMessageText(t *testing.T, message database.ChatMessage) string {
	t.Helper()
	parts, err := chatprompt.ParseContent(message)
	require.NoError(t, err)
	require.Len(t, parts, 1)
	return parts[0].Text
}

func decodeHookData[T any](t *testing.T, request agenthooks.Request) T {
	t.Helper()
	var data T
	require.NoError(t, json.Unmarshal(request.Data, &data))
	return data
}

func queuedMessageParts(t *testing.T, queued database.ChatQueuedMessage) []codersdk.ChatMessagePart {
	t.Helper()
	parts, err := chatprompt.ParseContent(database.ChatMessage{
		Role:           database.ChatMessageRoleUser,
		Content:        pqtype.NullRawMessage{RawMessage: queued.Content, Valid: true},
		ContentVersion: chatprompt.CurrentContentVersion,
	})
	require.NoError(t, err)
	return parts
}

func newStaticHookServer(t *testing.T, db database.Store, ps dbpubsub.Pubsub, statusCode int, response string) (*chatd.Server, <-chan agenthooks.Request) {
	t.Helper()
	requests := make(chan agenthooks.Request, 4)
	consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
		var req agenthooks.Request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		requests <- req
		w.WriteHeader(statusCode)
		if response != "" {
			_, err := w.Write([]byte(response))
			require.NoError(t, err)
		}
	})
	return newHookTestServer(t, db, ps, consumer), requests
}

func TestCreateChatUserPromptSubmitHook(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)

	createOpts := func(userID, orgID, modelID uuid.UUID, prompt string) chatd.CreateOptions {
		return chatd.CreateOptions{
			OrganizationID: orgID, OwnerID: userID, Title: "create hook test",
			TitleSource: database.ChatTitleSourceUser, ModelConfigID: modelID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText(prompt)},
		}
	}

	t.Run("passthrough", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		user, org, model := seedChatDependencies(t, db)
		server, requests := newStaticHookServer(t, db, ps, http.StatusOK, `{}`)

		chat, err := server.CreateChat(ctx, createOpts(user.ID, org.ID, model.ID, "passthrough"))
		require.NoError(t, err)
		req := testutil.RequireReceive(ctx, t, requests)
		require.Equal(t, agenthooks.EventUserPromptSubmit, req.Type)
		require.Equal(t, chat.ID, req.Meta.ChatID)
		require.Equal(t, user.ID, req.Meta.OwnerID)
		require.NotNil(t, req.Meta.TurnID)
		data := decodeHookData[agenthooks.UserPromptSubmitData](t, req)
		require.Equal(t, "passthrough", data.Prompt)
		var hookParts []codersdk.ChatMessagePart
		require.NoError(t, json.Unmarshal(data.Parts, &hookParts))
		require.Equal(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("passthrough")}, hookParts)

		msgs := chatMessages(ctx, t, db, chat.ID)
		last := msgs[len(msgs)-1]
		require.Equal(t, database.ChatMessageRoleUser, last.Role)
		require.Equal(t, database.ChatMessageVisibilityBoth, last.Visibility)
		require.Equal(t, "passthrough", hookMessageText(t, last))
	})

	t.Run("overrideTitleBehavior", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			prompt      string
			title       string
			titleSource database.ChatTitleSource
			wantTitle   string
		}{
			{name: "fallbackRecomputed", prompt: "secret", title: chatprompt.FallbackTitle("secret"), titleSource: database.ChatTitleSourceFallback, wantTitle: "redacted"},
			{name: "pasteFallbackRecomputed", prompt: "   ", title: chatprompt.FallbackTitle("secret paste content"), titleSource: database.ChatTitleSourceFallback, wantTitle: "redacted"},
			{name: "explicitKept", prompt: "secret", title: "create hook test", titleSource: database.ChatTitleSourceUser, wantTitle: "create hook test"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				user, org, model := seedChatDependencies(t, db)
				server, requests := newStaticHookServer(t, db, ps, http.StatusOK, `{"permission":{"decision":"allow","input_override":{"prompt":"redacted"}}}`)
				opts := createOpts(user.ID, org.ID, model.ID, tc.prompt)
				opts.Title, opts.TitleSource = tc.title, tc.titleSource
				chat, err := server.CreateChat(ctx, opts)
				require.NoError(t, err)
				require.NotNil(t, testutil.RequireReceive(ctx, t, requests).Meta.TurnID)
				msgs := chatMessages(ctx, t, db, chat.ID)
				require.Equal(t, "redacted", hookMessageText(t, msgs[len(msgs)-1]))
				require.Equal(t, tc.wantTitle, chat.Title)
				require.Equal(t, tc.titleSource, chat.TitleSource)
			})
		}
	})

	t.Run("responseMessages", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		user, org, model := seedChatDependencies(t, db)
		server, _ := newStaticHookServer(t, db, ps, http.StatusOK, `{"model_context":"model only","user_message":"user only"}`)
		chat, err := server.CreateChat(ctx, createOpts(user.ID, org.ID, model.ID, "prompt"))
		require.NoError(t, err)
		promptMsgs, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		parts, err := chatprompt.ParseContent(promptMsgs[len(promptMsgs)-1])
		require.NoError(t, err)
		require.Equal(t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("prompt"),
			{Type: codersdk.ChatMessagePartTypeHookContext, Text: "model only"},
			{Type: codersdk.ChatMessagePartTypeHookNotice, Text: "user only"},
		}, parts)
	})

	t.Run("rejections", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		user, org, model := seedChatDependencies(t, db)

		// Invalid model config rejected before dispatch.
		srvOK, reqs := newStaticHookServer(t, db, ps, http.StatusOK, `{}`)
		opts := createOpts(user.ID, org.ID, uuid.New(), "prompt")
		_, err := srvOK.CreateChat(ctx, opts)
		require.ErrorIs(t, err, chatd.ErrInvalidModelConfigID)
		select {
		case req := <-reqs:
			t.Fatalf("unexpected hook dispatch %s", req.Type)
		default:
		}

		// Deny removes nothing / never creates chat.
		srvDeny, denyReqs := newStaticHookServer(t, db, ps, http.StatusOK, `{"permission":{"decision":"deny"},"user_message":"blocked"}`)
		_, err = srvDeny.CreateChat(ctx, createOpts(user.ID, org.ID, model.ID, "prompt"))
		var denied *chathooks.UserPromptDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, "blocked", denied.UserMessage)
		_, err = db.GetChatByID(ctx, testutil.RequireReceive(ctx, t, denyReqs).Meta.ChatID)
		require.ErrorIs(t, err, sql.ErrNoRows)

		// Dispatch failure.
		srvFail, failReqs := newStaticHookServer(t, db, ps, http.StatusInternalServerError, "")
		_, err = srvFail.CreateChat(ctx, createOpts(user.ID, org.ID, model.ID, "prompt"))
		var dispatchErr *dispatch.Error
		require.ErrorAs(t, err, &dispatchErr)
		require.Equal(t, dispatch.ResultHTTPError, dispatchErr.Class)
		_, err = db.GetChatByID(ctx, testutil.RequireReceive(ctx, t, failReqs).Meta.ChatID)
		require.ErrorIs(t, err, sql.ErrNoRows)

		// Hooks disabled leaves prompt unchanged.
		chat, err := newTestServer(t, db, ps, uuid.New()).CreateChat(ctx, createOpts(user.ID, org.ID, model.ID, "unchanged"))
		require.NoError(t, err)
		msgs := chatMessages(ctx, t, db, chat.ID)
		require.Equal(t, "unchanged", hookMessageText(t, msgs[len(msgs)-1]))
	})
}

func TestSendMessageUserPromptSubmitHook(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)

	newChat := func(t *testing.T, status database.ChatStatus) (database.User, database.Organization, database.ChatModelConfig, database.Chat) {
		t.Helper()
		user, org, model := seedChatDependencies(t, db)
		return user, org, model, dbgen.Chat(t, db, database.Chat{
			OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Status: status,
		})
	}

	t.Run("overrideWithSkillAndParts", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		user, _, _, chat := newChat(t, database.ChatStatusWaiting)
		_, err := db.InsertUserSkill(ctx, database.InsertUserSkillParams{
			ID: uuid.New(), UserID: user.ID, Name: "notes", Content: "---\nname: notes\ndescription: Notes\n---\n\nTake notes.\n",
		})
		require.NoError(t, err)
		skill := codersdk.ChatMessageSkillInvocation(codersdk.ChatSkillSourcePersonal, "notes")
		submitted := []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("before"),
			codersdk.ChatMessageFileReference("main.go", 1, 3, "package main"),
			skill,
		}
		consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			data := decodeHookData[agenthooks.UserPromptSubmitData](t, req)
			require.Equal(t, "before /personal/notes", data.Prompt)
			var hookParts []codersdk.ChatMessagePart
			require.NoError(t, json.Unmarshal(data.Parts, &hookParts))
			require.Equal(t, submitted, hookParts)
			require.NotNil(t, req.Meta.TurnID)
			_, err := w.Write([]byte(`{"permission":{"decision":"allow","input_override":{"prompt":"after"}},"model_context":"model only","user_message":"user only"}`))
			require.NoError(t, err)
		})

		result, err := newHookTestServer(t, db, ps, consumer).SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, Content: submitted})
		require.NoError(t, err)
		parts, err := chatprompt.ParseContent(result.Message)
		require.NoError(t, err)
		storedSkill := skill
		storedSkill.SkillBody = "Take notes."
		require.Equal(t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("after"),
			codersdk.ChatMessageFileReference("main.go", 1, 3, "package main"),
			storedSkill,
			{Type: codersdk.ChatMessagePartTypeHookContext, Text: "model only"},
			{Type: codersdk.ChatMessagePartTypeHookNotice, Text: "user only"},
		}, parts)
		require.Len(t, result.InsertedMessages, 1)
		require.Equal(t, result.Message.ID, result.InsertedMessages[0].ID)
	})

	t.Run("passthroughDenyFailureAndDisabled", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// Passthrough
		_, _, _, chatPT := newChat(t, database.ChatStatusWaiting)
		srvPT, reqsPT := newStaticHookServer(t, db, ps, http.StatusOK, `{}`)
		res, err := srvPT.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chatPT.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("passthrough")}})
		require.NoError(t, err)
		require.Equal(t, "passthrough", hookMessageText(t, res.Message))
		rec := testutil.RequireReceive(ctx, t, reqsPT)
		require.Equal(t, agenthooks.EventUserPromptSubmit, rec.Type)
		pd := decodeHookData[agenthooks.UserPromptSubmitData](t, rec)
		require.Equal(t, "passthrough", pd.Prompt)
		require.JSONEq(t, string(res.Message.Content.RawMessage), string(pd.Parts))

		// Deny leaves no messages
		user, _, _, chatDeny := newChat(t, database.ChatStatusWaiting)
		srvDeny, _ := newStaticHookServer(t, db, ps, http.StatusOK, `{"permission":{"decision":"deny"},"user_message":"blocked"}`)
		_, err = srvDeny.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chatDeny.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("blocked prompt")}})
		var denied *chathooks.UserPromptDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, "blocked", denied.UserMessage)
		require.Empty(t, chatMessages(ctx, t, db, chatDeny.ID))

		// Dispatch failure marks chat errored with dispatch ID and inserts nothing
		_, _, _, chatFail := newChat(t, database.ChatStatusWaiting)
		srvFail, reqsFail := newStaticHookServer(t, db, ps, http.StatusInternalServerError, "")
		_, err = srvFail.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chatFail.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("fails")}})
		var dispatchErr *dispatch.Error
		require.ErrorAs(t, err, &dispatchErr)
		require.Equal(t, dispatch.ResultHTTPError, dispatchErr.Class)
		updated, err := db.GetChatByID(ctx, chatFail.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusError, updated.Status)
		require.Equal(t, "hook dispatch failed: user_prompt_submit: http_error (dispatch "+dispatchErr.DispatchID.String()+")", requireChatLastErrorPayload(t, updated.LastError).Message)
		require.Equal(t, "fails", decodeHookData[agenthooks.UserPromptSubmitData](t, testutil.RequireReceive(ctx, t, reqsFail)).Prompt)
		require.Empty(t, chatMessages(ctx, t, db, chatFail.ID))
		queued, err := db.GetChatQueuedMessages(ctx, chatFail.ID)
		require.NoError(t, err)
		require.Empty(t, queued)

		// Disabled server (no dispatcher) & missing experiment both skip hooks
		_, _, _, chatDis := newChat(t, database.ChatStatusWaiting)
		res, err = newTestServer(t, db, ps, uuid.New()).SendMessage(ctx, chatd.SendMessageOptions{ChatID: chatDis.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("unchanged")}})
		require.NoError(t, err)
		require.Equal(t, "unchanged", hookMessageText(t, res.Message))

		var expCalls atomic.Int32
		expConsumer := newHookConsumer(t, func(w http.ResponseWriter, _ *http.Request) { expCalls.Add(1); w.WriteHeader(http.StatusOK) })
		expServer := newTestServer(t, db, ps, uuid.New(), func(cfg *chatd.Config) {
			cfg.HookDispatcher = newHookDispatcher(t, db, expConsumer)
			cfg.Experiments = slices.DeleteFunc(slices.Clone(codersdk.ExperimentsKnown), func(e codersdk.Experiment) bool { return e == codersdk.ExperimentAgentLifecycleHooks })
		})
		user2, _, _, chatNoExp := newChat(t, database.ChatStatusWaiting)
		res, err = expServer.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chatNoExp.ID, CreatedBy: user2.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")}})
		require.NoError(t, err)
		require.Equal(t, "hello", hookMessageText(t, res.Message))
		require.Zero(t, expCalls.Load())
	})

	t.Run("queueOverrideAndRejections", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		newRunning := func() database.Chat {
			user, org, model := seedChatDependencies(t, db)
			chat, err := newTestServer(t, db, ps, uuid.New()).CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: org.ID, OwnerID: user.ID, Title: "queued hook", ModelConfigID: model.ID,
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("running")},
			})
			require.NoError(t, err)
			return chat
		}

		// Override on queued message
		chat := newRunning()
		srv, reqs := newStaticHookServer(t, db, ps, http.StatusOK, `{"permission":{"decision":"allow","input_override":{"prompt":"queued override"}},"model_context":"queued context","user_message":"queued notice"}`)
		result, err := srv.SendMessage(ctx, chatd.SendMessageOptions{
			ChatID: chat.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("queued original")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
		})
		require.NoError(t, err)
		require.True(t, result.Queued)
		wantParts := []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("queued override"),
			{Type: codersdk.ChatMessagePartTypeHookContext, Text: "queued context"},
			{Type: codersdk.ChatMessagePartTypeHookNotice, Text: "queued notice"},
		}
		require.Equal(t, wantParts, queuedMessageParts(t, *result.QueuedMessage))
		queued, err := db.GetChatQueuedMessages(ctx, chat.ID)
		require.NoError(t, err)
		require.Len(t, queued, 1)
		require.Equal(t, wantParts, queuedMessageParts(t, queued[0]))
		require.Equal(t, "queued original", decodeHookData[agenthooks.UserPromptSubmitData](t, testutil.RequireReceive(ctx, t, reqs)).Prompt)

		// Queued deny and dispatch failure both leave queue empty & chat running without error
		for _, tc := range []struct {
			name   string
			status int
			body   string
			isDeny bool
		}{
			{name: "deny", status: http.StatusOK, body: `{"permission":{"decision":"deny"},"user_message":"blocked"}`, isDeny: true},
			{name: "dispatchFailure", status: http.StatusInternalServerError},
		} {
			c := newRunning()
			s, _ := newStaticHookServer(t, db, ps, tc.status, tc.body)
			_, err := s.SendMessage(ctx, chatd.SendMessageOptions{
				ChatID: c.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("queued")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue,
			})
			if tc.isDeny {
				var denied *chathooks.UserPromptDeniedError
				require.ErrorAs(t, err, &denied)
			} else {
				var dErr *dispatch.Error
				require.ErrorAs(t, err, &dErr)
			}
			q, err := db.GetChatQueuedMessages(ctx, c.ID)
			require.NoError(t, err)
			require.Empty(t, q)
			u, err := db.GetChatByID(ctx, c.ID)
			require.NoError(t, err)
			require.Equal(t, database.ChatStatusRunning, u.Status)
			require.False(t, u.LastError.Valid)
		}
	})
}

func TestSubagentSpawnHookDispatchFailureFailsTurn(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		chunk := chattest.OpenAIToolCallChunk("spawn_agent", `{"type":"general","prompt":"child admission prompt"}`)
		chunk.Choices[0].ToolCalls[0].ID = "call_spawn"
		return chattest.OpenAIStreamingResponse(chunk)
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
		var req agenthooks.Request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		if req.Type == agenthooks.EventUserPromptSubmit && decodeHookData[agenthooks.UserPromptSubmitData](t, req).Prompt == "child admission prompt" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, err := w.Write([]byte(`{}`))
		require.NoError(t, err)
	})

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		cfg.HookDispatcher = newHookDispatcher(t, db, consumer)
	})
	chat := createChatThroughServer(ctx, t, db, server, org.ID, user.ID, model.ID, "spawn a child")
	failed := waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusError)
	require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: user_prompt_submit: http_error")
	msgs := chatMessages(ctx, t, db, chat.ID)
	require.Len(t, msgs, 3)
	require.Equal(t, database.ChatMessageRoleTool, msgs[2].Role)
	require.Contains(t, string(msgs[2].Content.RawMessage), "lifecycle hook returned HTTP status 500")
	chats, err := db.GetChats(ctx, database.GetChatsParams{OwnedOnly: true, ViewerID: user.ID, LimitOpt: 100})
	require.NoError(t, err)
	require.Len(t, chats, 1)
}

func TestEditAndPreflightHooks(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)

	seedQueued := func(t *testing.T, text string) (database.Chat, database.ChatQueuedMessage) {
		t.Helper()
		user, org, model := seedChatDependencies(t, db)
		chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Status: database.ChatStatusError})
		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
		require.NoError(t, err)
		q, err := db.InsertChatQueuedMessageWithCreator(testutil.Context(t, testutil.WaitShort), database.InsertChatQueuedMessageWithCreatorParams{
			ChatID: chat.ID, Content: content.RawMessage, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true}, CreatedBy: user.ID, BusyBehavior: database.ChatBusyBehaviorQueue,
		})
		require.NoError(t, err)
		return chat, q
	}

	t.Run("EditMessageSessionStartAndPromptSubmit", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		user, org, model := seedChatDependencies(t, db)
		chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID})
		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("original")})
		require.NoError(t, err)
		inserted, err := db.InsertChatMessages(ctx, singleChatMessageInsertParams(chat.ID, database.ChatMessageRoleUser, content, model.ID, user.ID))
		require.NoError(t, err)

		type rec struct {
			req    agenthooks.Request
			claims agenthooks.Claims
		}
		var mu sync.Mutex
		var received []rec
		consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			claims, err := agenthooks.Verify(r.Header.Get("Authorization"), []byte("test-hook-secret-32-bytes-minimum!!"))
			require.NoError(t, err)
			mu.Lock()
			received = append(received, rec{req, claims})
			mu.Unlock()
			resp := `{"model_context":"clear context","user_message":"clear notice"}`
			if req.Type == agenthooks.EventUserPromptSubmit {
				resp = `{"permission":{"decision":"allow","input_override":{"prompt":"edited override"}},"model_context":"edit context","user_message":"edit notice"}`
			}
			_, err = w.Write([]byte(resp))
			require.NoError(t, err)
		})
		chatFile, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
			OwnerID: user.ID, OrganizationID: org.ID, Name: "edited.png", Mimetype: "image/png", Data: []byte("png-bytes"),
		})
		require.NoError(t, err)
		upload := codersdk.ChatMessageFile(chatFile.ID, chatFile.Mimetype, chatFile.Name)
		ref := codersdk.ChatMessageFileReference("main.go", 1, 3, "package main")

		result, err := newHookTestServer(t, db, ps, consumer).EditMessage(ctx, chatd.EditMessageOptions{
			ChatID: chat.ID, CreatedBy: user.ID, EditedMessageID: inserted[0].ID,
			Content: []codersdk.ChatMessagePart{ref, codersdk.ChatMessageText("edited original"), upload},
		})
		require.NoError(t, err)
		linked, err := db.GetChatFileMetadataByChatID(ctx, chat.ID)
		require.NoError(t, err)
		require.Len(t, linked, 1)
		require.Equal(t, chatFile.ID, linked[0].ID)

		parts, err := chatprompt.ParseContent(result.Message)
		require.NoError(t, err)
		require.Equal(t, []codersdk.ChatMessagePart{
			ref, codersdk.ChatMessageText("edited override"), upload,
			{Type: codersdk.ChatMessagePartTypeHookContext, Text: "edit context"},
			{Type: codersdk.ChatMessagePartTypeHookNotice, Text: "edit notice"},
		}, parts)

		mu.Lock()
		recs := slices.Clone(received)
		mu.Unlock()
		require.Len(t, recs, 2)
		require.Equal(t, agenthooks.EventSessionStart, recs[0].req.Type)
		require.Equal(t, agenthooks.SessionStartData{Source: "clear"}, decodeHookData[agenthooks.SessionStartData](t, recs[0].req))
		require.Equal(t, recs[0].req.Meta.DispatchID, recs[0].claims.JTI)
		require.Equal(t, agenthooks.EventUserPromptSubmit, recs[1].req.Type)
		require.Equal(t, "edited original", decodeHookData[agenthooks.UserPromptSubmitData](t, recs[1].req).Prompt)
		require.NotNil(t, recs[0].req.Meta.TurnID)
		require.Equal(t, recs[0].req.Meta.TurnID, recs[1].req.Meta.TurnID)
		require.Equal(t, recs[1].req.Meta.DispatchID, recs[1].claims.JTI)
		require.NotEqual(t, recs[0].claims.JTI, recs[1].claims.JTI)

		require.True(t, hasMessageText(t, chatMessages(ctx, t, db, chat.ID), "clear notice", database.ChatMessageVisibilityUser))
		promptRows, err := db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, hasMessageText(t, promptRows, "clear context", database.ChatMessageVisibilityModel))
	})

	t.Run("EditQueuedMessage", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)

		// Override
		chat1, q1 := seedQueued(t, "original")
		srv1, reqs1 := newStaticHookServer(t, db, ps, http.StatusOK, `{"permission":{"decision":"allow","input_override":{"prompt":"queued edit override"}},"model_context":"edit context","user_message":"edit notice"}`)
		require.NoError(t, srv1.EditQueuedMessage(ctx, chatd.EditQueuedMessageOptions{ChatID: chat1.ID, QueuedMessageID: q1.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")}}))
		require.Equal(t, "edited", decodeHookData[agenthooks.UserPromptSubmitData](t, testutil.RequireReceive(ctx, t, reqs1)).Prompt)
		stored1, err := db.GetChatQueuedMessageByID(ctx, database.GetChatQueuedMessageByIDParams{ID: q1.ID, ChatID: chat1.ID})
		require.NoError(t, err)
		require.Equal(t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("queued edit override"),
			{Type: codersdk.ChatMessagePartTypeHookContext, Text: "edit context"},
			{Type: codersdk.ChatMessagePartTypeHookNotice, Text: "edit notice"},
		}, queuedMessageParts(t, stored1))

		// Deny leaves content unchanged
		chat2, q2 := seedQueued(t, "original")
		srv2, _ := newStaticHookServer(t, db, ps, http.StatusOK, `{"permission":{"decision":"deny"},"user_message":"blocked"}`)
		err = srv2.EditQueuedMessage(ctx, chatd.EditQueuedMessageOptions{ChatID: chat2.ID, QueuedMessageID: q2.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("blocked edit")}})
		var denied *chathooks.UserPromptDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, "blocked", denied.UserMessage)
		stored2, err := db.GetChatQueuedMessageByID(ctx, database.GetChatQueuedMessageByIDParams{ID: q2.ID, ChatID: chat2.ID})
		require.NoError(t, err)
		require.Equal(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("original")}, queuedMessageParts(t, stored2))

		// Dispatch failure after row removed & chat idled must not move waiting chat to error
		chat3, q3 := seedQueued(t, "original")
		consumer3 := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			_, err := db.DeleteChatQueuedMessageReturningCount(r.Context(), database.DeleteChatQueuedMessageReturningCountParams{ID: q3.ID, ChatID: chat3.ID})
			require.NoError(t, err)
			_, err = db.UpdateChatStatus(r.Context(), database.UpdateChatStatusParams{ID: chat3.ID, Status: database.ChatStatusWaiting})
			require.NoError(t, err)
			w.WriteHeader(http.StatusInternalServerError)
		})
		err = newHookTestServer(t, db, ps, consumer3).EditQueuedMessage(ctx, chatd.EditQueuedMessageOptions{ChatID: chat3.ID, QueuedMessageID: q3.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")}})
		var dErr *dispatch.Error
		require.ErrorAs(t, err, &dErr)
		u3, err := db.GetChatByID(ctx, chat3.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusWaiting, u3.Status)
		require.False(t, u3.LastError.Valid)
	})

	t.Run("InvalidTargetsAndAdmissionPreflight", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		newPreflightServer := func(limits chatd.Limits) (*chatd.Server, <-chan agenthooks.Request) {
			reqs := make(chan agenthooks.Request, 8)
			consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
				var req agenthooks.Request
				if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				reqs <- req
				_, err := w.Write([]byte(`{}`))
				assert.NoError(t, err)
			})
			return newTestServer(t, db, ps, uuid.New(), func(cfg *chatd.Config) {
				cfg.HookDispatcher = newHookDispatcher(t, db, consumer)
				cfg.Limits = limits
			}), reqs
		}

		// Invalid edited message, archived chat, and invalid model all skip hooks.
		srv, reqs := newPreflightServer(chatd.Limits{})
		user, org, model := seedChatDependencies(t, db)
		chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID})
		_, err := srv.EditMessage(ctx, chatd.EditMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, EditedMessageID: 999999, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("x")}})
		require.ErrorIs(t, err, chatd.ErrEditedMessageNotFound)

		archived := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID})
		_, err = db.ArchiveChatByID(ctx, archived.ID)
		require.NoError(t, err)
		_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: archived.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("x")}})
		require.ErrorIs(t, err, chatd.ErrChatArchived)
		_, err = srv.EditMessage(ctx, chatd.EditMessageOptions{ChatID: archived.ID, CreatedBy: user.ID, EditedMessageID: 1, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("x")}})
		require.ErrorIs(t, err, chatd.ErrChatArchived)

		_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("bad model")}, ModelConfigID: uuid.New()})
		require.ErrorIs(t, err, chatd.ErrInvalidModelConfigID)
		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("original")})
		require.NoError(t, err)
		ins, err := db.InsertChatMessages(ctx, singleChatMessageInsertParams(chat.ID, database.ChatMessageRoleUser, content, model.ID, user.ID))
		require.NoError(t, err)
		_, err = srv.EditMessage(ctx, chatd.EditMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, EditedMessageID: ins[0].ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("bad")}, ModelConfigID: uuid.New()})
		require.ErrorIs(t, err, chatd.ErrInvalidModelConfigID)
		select {
		case req := <-reqs:
			t.Fatalf("unexpected hook dispatch %s", req.Type)
		default:
		}

		// Queue full preflight (default and configured limit=2).
		for _, tc := range []struct {
			name   string
			limits chatd.Limits
			max    int
		}{
			{name: "Default", max: codersdk.DefaultChatMaxQueuedMessagesPerChat},
			{name: "Configured2", limits: chatd.Limits{MaxQueuedMessagesPerChat: 2}, max: 2},
		} {
			s, r := newPreflightServer(tc.limits)
			u, o, m := seedChatDependencies(t, db)
			busy := dbgen.Chat(t, db, database.Chat{OrganizationID: o.ID, OwnerID: u.ID, LastModelConfigID: m.ID, Status: database.ChatStatusRunning})
			qc, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("queued")})
			require.NoError(t, err)
			for range tc.max - 1 {
				_, err = db.InsertChatQueuedMessageWithCreator(ctx, database.InsertChatQueuedMessageWithCreatorParams{
					ChatID: busy.ID, Content: qc.RawMessage, ModelConfigID: uuid.NullUUID{UUID: m.ID, Valid: true}, CreatedBy: u.ID, BusyBehavior: database.ChatBusyBehaviorQueue,
				})
				require.NoError(t, err)
			}
			res, err := s.SendMessage(ctx, chatd.SendMessageOptions{ChatID: busy.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("last free")}})
			require.NoError(t, err)
			require.True(t, res.Queued)
			require.Equal(t, agenthooks.EventUserPromptSubmit, testutil.RequireReceive(ctx, t, r).Type)
			_, err = s.SendMessage(ctx, chatd.SendMessageOptions{ChatID: busy.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("full")}})
			var qFull *chatstate.MessageQueueFullError
			require.ErrorAs(t, err, &qFull)
			require.EqualValues(t, tc.max, qFull.Max)
			select {
			case req := <-r:
				t.Fatalf("queue-full prompt dispatched %s", req.Type)
			default:
			}
		}
	})
}

func TestCompactionHooks(t *testing.T) {
	t.Parallel()

	type compactFixture struct {
		ctx                                               context.Context
		db                                                database.Store
		chat                                              database.Chat
		compactionCalls, streamCalls, preCalls, postCalls *atomic.Int32
	}
	startChat := func(
		t *testing.T,
		hookResp func(*testing.T, database.Store, agenthooks.Request) (int, string),
		inspectCompaction func(*testing.T, string),
	) compactFixture {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		var compactionCalls, preCalls, postCalls, streamCalls atomic.Int32
		anthropicURL := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			body := anthropicRequestBody(t, *req)
			if strings.Contains(body, "You are performing a context compaction") {
				compactionCalls.Add(1)
				inspectCompaction(t, body)
				require.Equal(t, 32000, req.MaxTokens)
				return anthropicCompactionResponse(t, req, "hook compaction summary")
			}
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if streamCalls.Add(1) == 1 {
				return highUsageReadFileResponse("/tmp/hook.txt")
			}
			return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 20, OutputTokens: 5}, "continued after compaction")...)
		})
		user, org, model := seedAnthropicChatDependencies(t, db, anthropicURL)
		model = updateChatModelCompressionThreshold(t, db, model, 100, 70)
		ws, dbAgent := seedWorkspaceWithAgent(t, db, user.ID)
		consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			switch req.Type {
			case agenthooks.EventPreCompact:
				preCalls.Add(1)
			case agenthooks.EventPostCompact:
				postCalls.Add(1)
			}
			status, body := hookResp(t, db, req)
			w.WriteHeader(status)
			if body != "" {
				_, err := w.Write([]byte(body))
				require.NoError(t, err)
			}
		})
		mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
		setupToolExecutionAgentConn(t, mockConn)
		mockConn.EXPECT().ReadFileLines(gomock.Any(), "/tmp/hook.txt", int64(1), int64(0), gomock.Any()).
			Return(workspacesdk.ReadFileLinesResponse{Success: true, FileSize: 12, TotalLines: 1, LinesRead: 1, Content: "1\tpackage main"}, nil).Times(1)

		server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, anthropicURL, chattest.WithPreservePath()))
			cfg.HookDispatcher = newHookDispatcher(t, db, consumer)
			cfg.AgentConn = func(_ context.Context, agentID uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				require.Equal(t, dbAgent.ID, agentID)
				return mockConn, func() {}, nil
			}
		})
		chat, err := server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID,
			WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: dbAgent.ID, Valid: true},
			Title: "compaction-hooks", ModelConfigID: model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("trigger compaction hooks")},
		})
		require.NoError(t, err)
		return compactFixture{ctx: ctx, db: db, chat: chat, compactionCalls: &compactionCalls, streamCalls: &streamCalls, preCalls: &preCalls, postCalls: &postCalls}
	}

	t.Run("HintAndPostCommitResponses", func(t *testing.T) {
		t.Parallel()
		var postSawCommitted atomic.Bool
		f := startChat(t, func(t *testing.T, db database.Store, req agenthooks.Request) (int, string) {
			switch req.Type {
			case agenthooks.EventPreCompact:
				return http.StatusOK, `{"model_context":"preserve deployment constraints","user_message":"compaction starting"}`
			case agenthooks.EventPostCompact:
				postSawCommitted.Store(hasCompactionRows(t, db, req.Meta.ChatID))
				return http.StatusOK, `{"model_context":"post compact context","user_message":"compaction complete"}`
			default:
				return http.StatusOK, `{}`
			}
		}, func(t *testing.T, body string) { require.Contains(t, body, "preserve deployment constraints") })

		waitForChatStatus(f.ctx, t, f.db, f.chat.ID, database.ChatStatusWaiting)
		require.False(t, postSawCommitted.Load())
		require.Equal(t, int32(1), f.compactionCalls.Load())
		require.Equal(t, int32(2), f.streamCalls.Load())
		userMsgs := chatMessages(f.ctx, t, f.db, f.chat.ID)
		promptMsgs, err := f.db.GetChatMessagesForPromptByChatID(f.ctx, f.chat.ID)
		require.NoError(t, err)
		require.True(t, hasMessageText(t, userMsgs, "compaction starting", database.ChatMessageVisibilityUser))
		require.True(t, hasMessageText(t, userMsgs, "compaction complete", database.ChatMessageVisibilityUser))
		require.True(t, hasMessageText(t, promptMsgs, "post compact context", database.ChatMessageVisibilityModel))
		require.False(t, hasMessageText(t, promptMsgs, "preserve deployment constraints", database.ChatMessageVisibilityModel))
	})

	t.Run("PreCompactFailureAborts", func(t *testing.T) {
		t.Parallel()
		f := startChat(t, func(_ *testing.T, _ database.Store, req agenthooks.Request) (int, string) {
			if req.Type == agenthooks.EventPreCompact {
				return http.StatusInternalServerError, ""
			}
			return http.StatusOK, `{}`
		}, func(t *testing.T, _ string) { require.FailNow(t, "compaction model called after pre_compact failure") })

		failed := waitForChatStatus(f.ctx, t, f.db, f.chat.ID, database.ChatStatusError)
		require.Zero(t, f.compactionCalls.Load())
		require.False(t, hasCompactionRows(t, f.db, f.chat.ID))
		require.Equal(t, int32(1), f.preCalls.Load())
		require.Zero(t, f.postCalls.Load())
		require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: pre_compact: http_error")
	})

	t.Run("PostCompactFailureKeepsCompaction", func(t *testing.T) {
		t.Parallel()
		var postSawCommitted atomic.Bool
		f := startChat(t, func(t *testing.T, db database.Store, req agenthooks.Request) (int, string) {
			if req.Type == agenthooks.EventPostCompact {
				postSawCommitted.Store(hasCompactionRows(t, db, req.Meta.ChatID))
				return http.StatusInternalServerError, ""
			}
			return http.StatusOK, `{}`
		}, func(*testing.T, string) {})

		failed := waitForChatStatus(f.ctx, t, f.db, f.chat.ID, database.ChatStatusError)
		require.False(t, postSawCommitted.Load())
		require.Equal(t, int32(1), f.compactionCalls.Load())
		require.True(t, hasCompactionRows(t, f.db, f.chat.ID))
		require.Equal(t, int32(1), f.preCalls.Load())
		require.Equal(t, int32(1), f.postCalls.Load())
		require.Contains(t, chatLastErrorMessage(failed.LastError), "hook dispatch failed: post_compact: http_error")
	})

	t.Run("ManualPostCompactEffects", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, postCompact, wantVisibleMsg string
			wantStreams                       int32
		}{
			{name: "userMessageResumes", postCompact: `{"user_message":"compaction complete"}`, wantVisibleMsg: "compaction complete", wantStreams: 2},
			{name: "modelContextFinishes", postCompact: `{"model_context":"post compact context"}`, wantStreams: 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				db, ps := dbtestutil.NewDB(t)
				var streamCalls, compactionCalls atomic.Int32
				anthropicURL := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
					if strings.Contains(anthropicRequestBody(t, *req), "You are performing a context compaction") {
						compactionCalls.Add(1)
						return anthropicCompactionResponse(t, req, "manual hook compaction summary")
					}
					if !req.Stream {
						return chattest.AnthropicNonStreamingResponse("title")
					}
					streamCalls.Add(1)
					return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunksWithCacheUsage(chattest.AnthropicUsage{InputTokens: 10, OutputTokens: 5}, "assistant answer")...)
				})
				user, org, model := seedAnthropicChatDependencies(t, db, anthropicURL)
				model = updateChatModelCompressionThreshold(t, db, model, 100, 70)
				consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
					var req agenthooks.Request
					require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
					body := `{}`
					if req.Type == agenthooks.EventPostCompact {
						body = tc.postCompact
					}
					_, err := w.Write([]byte(body))
					require.NoError(t, err)
				})
				server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
					cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, anthropicURL, chattest.WithPreservePath()))
					cfg.HookDispatcher = newHookDispatcher(t, db, consumer)
				})
				chat := createChatThroughServer(ctx, t, db, server, org.ID, user.ID, model.ID, "hello from the user")
				chat = waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
				require.Equal(t, int32(1), streamCalls.Load())
				_, err := server.CompactChat(ctx, chat)
				require.NoError(t, err)
				chat = waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
				require.False(t, chat.LastError.Valid)
				require.Equal(t, int32(1), compactionCalls.Load())
				require.Equal(t, tc.wantStreams, streamCalls.Load())
				if tc.wantVisibleMsg != "" {
					require.True(t, hasMessageText(t, chatMessages(ctx, t, db, chat.ID), tc.wantVisibleMsg, database.ChatMessageVisibilityUser))
				}
			})
		}
	})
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
	for _, msg := range messages {
		parts, err := chatprompt.ParseContent(msg)
		require.NoError(t, err)
		if msg.Visibility == visibility && len(parts) == 1 && parts[0].Text == text {
			return true
		}
	}
	return false
}
