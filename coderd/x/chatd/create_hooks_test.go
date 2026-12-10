package chatd_test

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

func TestCreateChatUserPromptSubmitHook(t *testing.T) {
	t.Parallel()

	t.Run("passthrough", func(t *testing.T) {
		t.Parallel()
		env, requests := newCreateHookEnv(t, http.StatusOK, `{}`)

		chat := env.createChat("passthrough", withExplicitCreateTitle)
		request := testutil.RequireReceive(env.ctx, t, requests)
		require.Equal(t, agenthooks.EventUserPromptSubmit, request.Type)
		require.Equal(t, chat.ID, request.Meta.ChatID)
		require.Equal(t, env.user.ID, request.Meta.OwnerID)
		require.NotNil(t, request.Meta.TurnID)
		data := decodeHookData[agenthooks.UserPromptSubmitData](t, request)
		require.Equal(t, "passthrough", data.Prompt)
		var hookParts []codersdk.ChatMessagePart
		require.NoError(t, json.Unmarshal(data.Parts, &hookParts))
		require.Equal(t, []codersdk.ChatMessagePart{codersdk.ChatMessageText("passthrough")}, hookParts)

		messages := env.messages(chat.ID)
		initialUser := messages[len(messages)-1]
		require.Equal(t, database.ChatMessageRoleUser, initialUser.Role)
		require.Equal(t, database.ChatMessageVisibilityBoth, initialUser.Visibility)
		require.Equal(t, "passthrough", hookMessageText(t, initialUser))
	})

	for _, tt := range []struct {
		name            string
		prompt          string
		title           string
		titleSource     database.ChatTitleSource
		wantTitle       string
		wantTitleSource database.ChatTitleSource
		titleMsg        string
		checkTurnAndMsg bool
	}{
		{
			name:            "override",
			prompt:          "secret",
			title:           chatprompt.FallbackTitle("secret"),
			titleSource:     database.ChatTitleSourceFallback,
			wantTitle:       "redacted",
			wantTitleSource: database.ChatTitleSourceFallback,
			titleMsg:        "prompt-derived title must be recomputed from the override",
			checkTurnAndMsg: true,
		},
		{
			name:            "override keeps explicit title",
			prompt:          "secret",
			title:           "create hook test",
			titleSource:     database.ChatTitleSourceUser,
			wantTitle:       "create hook test",
			wantTitleSource: database.ChatTitleSourceUser,
		},
		{
			name:            "override recomputes paste-derived title",
			prompt:          "   ",
			title:           chatprompt.FallbackTitle("secret paste content"),
			titleSource:     database.ChatTitleSourceFallback,
			wantTitle:       "redacted",
			wantTitleSource: database.ChatTitleSourceFallback,
			titleMsg:        "paste-derived title must be recomputed from the override",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env, requests := newCreateHookEnv(t, http.StatusOK, `{"permission":{"decision":"allow","input_override":{"prompt":"redacted"}}}`)

			chat := env.createChat(tt.prompt, func(opts *chatd.CreateOptions) {
				opts.Title = tt.title
				opts.TitleSource = tt.titleSource
			})
			if tt.checkTurnAndMsg {
				request := testutil.RequireReceive(env.ctx, t, requests)
				require.NotNil(t, request.Meta.TurnID)
				messages := env.messages(chat.ID)
				require.Equal(t, "redacted", hookMessageText(t, messages[len(messages)-1]))
			}
			require.Equal(t, tt.wantTitle, chat.Title, tt.titleMsg)
			require.Equal(t, tt.wantTitleSource, chat.TitleSource)
		})
	}

	t.Run("response messages", func(t *testing.T) {
		t.Parallel()
		env, _ := newCreateHookEnv(t, http.StatusOK, `{"model_context":"model only","user_message":"user only"}`)

		chat := env.createChat("prompt", withExplicitCreateTitle)
		promptMessages := env.promptMessages(chat.ID)
		require.NotEmpty(t, promptMessages)
		initialUser := promptMessages[len(promptMessages)-1]
		require.Equal(t, database.ChatMessageRoleUser, initialUser.Role)
		require.Equal(t, database.ChatMessageVisibilityBoth, initialUser.Visibility)
		parts, err := chatprompt.ParseContent(initialUser)
		require.NoError(t, err)
		require.Equal(t, []codersdk.ChatMessagePart{
			codersdk.ChatMessageText("prompt"),
			{Type: codersdk.ChatMessagePartTypeHookContext, Text: "model only"},
			{Type: codersdk.ChatMessagePartTypeHookNotice, Text: "user only"},
		}, parts)
	})

	for _, tt := range []struct {
		name       string
		statusCode int
		response   string
		assertErr  func(*testing.T, error)
	}{
		{
			name:       "deny",
			statusCode: http.StatusOK,
			response:   `{"permission":{"decision":"deny"},"user_message":"blocked"}`,
			assertErr: func(t *testing.T, err error) {
				var denied *chathooks.UserPromptDeniedError
				require.ErrorAs(t, err, &denied)
				require.Equal(t, "blocked", denied.UserMessage)
			},
		},
		{
			name:       "dispatch failure",
			statusCode: http.StatusInternalServerError,
			assertErr: func(t *testing.T, err error) {
				var dispatchErr *dispatch.Error
				require.ErrorAs(t, err, &dispatchErr)
				require.Equal(t, dispatch.ResultHTTPError, dispatchErr.Class)
			},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			env, requests := newCreateHookEnv(t, tt.statusCode, tt.response)

			_, err := env.server.CreateChat(env.ctx, chatd.CreateOptions{
				OrganizationID:     env.org.ID,
				OwnerID:            env.user.ID,
				Title:              "create hook test",
				TitleSource:        database.ChatTitleSourceUser,
				ModelConfigID:      env.model.ID,
				InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("prompt")},
			})
			tt.assertErr(t, err)
			request := testutil.RequireReceive(env.ctx, t, requests)
			_, err = env.db.GetChatByID(env.ctx, request.Meta.ChatID)
			require.ErrorIs(t, err, sql.ErrNoRows)
		})
	}

	t.Run("invalid model config rejected before dispatch", func(t *testing.T) {
		t.Parallel()
		env, requests := newCreateHookEnv(t, http.StatusOK, `{}`)

		_, err := env.server.CreateChat(env.ctx, chatd.CreateOptions{
			OrganizationID:     env.org.ID,
			OwnerID:            env.user.ID,
			Title:              "create hook test",
			TitleSource:        database.ChatTitleSourceUser,
			ModelConfigID:      uuid.New(),
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("prompt")},
		})
		require.ErrorIs(t, err, chatd.ErrInvalidModelConfigID)
		select {
		case request := <-requests:
			t.Fatalf("unexpected hook dispatch %s for rejected create", request.Type)
		default:
		}
	})
}

func TestCreateChatHooksDisabledUnchanged(t *testing.T) {
	t.Parallel()
	env := newChatEnv(t, withPassiveServer())

	chat := env.createChat("unchanged", withExplicitCreateTitle)
	messages := env.messages(chat.ID)
	require.Equal(t, "unchanged", hookMessageText(t, messages[len(messages)-1]))
}

func withExplicitCreateTitle(opts *chatd.CreateOptions) {
	opts.Title = "create hook test"
	opts.TitleSource = database.ChatTitleSourceUser
}

func newCreateHookEnv(
	t *testing.T,
	statusCode int,
	response string,
) (*chatTestEnv, <-chan agenthooks.Request) {
	t.Helper()
	requests := make(chan agenthooks.Request, 2)
	consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
		var request agenthooks.Request
		require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
		requests <- request
		w.WriteHeader(statusCode)
		if response != "" {
			_, err := w.Write([]byte(response))
			require.NoError(t, err)
		}
	})
	return newChatEnv(t, withPassiveServer(), withHookConsumer(consumer)), requests
}
