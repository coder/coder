package chathooks

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

const testHookSecret = "test-hook-secret-32-bytes-minimum!!"

func newTestTrigger(t *testing.T, handler http.Handler) *Trigger {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewTrigger(dispatch.New(
		slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
		srv.Client(), srv.URL, false, testHookSecret, time.Second,
		"test-deployment", "test-version", prometheus.NewRegistry(),
	))
}

func TestTriggerDispatch(t *testing.T) {
	t.Parallel()

	t.Run("Disabled", func(t *testing.T) {
		t.Parallel()
		for _, tr := range []*Trigger{nil, NewTrigger(nil)} {
			require.False(t, tr.Enabled())
			res, err := tr.Trigger(t.Context(), Chat{ID: uuid.New()}, Message{}, agenthooks.EventStop, dispatch.CapacityClassGeneration)
			require.NoError(t, err)
			require.Empty(t, res.GetModelContext())
			require.Empty(t, res.GetUserMessage())
			require.Empty(t, res.InputOverride)
		}
	})

	t.Run("Deny", func(t *testing.T) {
		t.Parallel()
		tr := newTestTrigger(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, err := w.Write([]byte(`{"permission":{"decision":"deny","reason":"policy"},"model_context":"try another tool","user_message":"blocked by policy"}`))
			assert.NoError(t, err)
		}))
		res, err := tr.Trigger(testutil.Context(t, testutil.WaitShort), Chat{ID: uuid.New(), OwnerID: uuid.New()},
			Message{ToolUseID: "call_1", ToolName: "execute", ToolInput: json.RawMessage(`{}`)},
			agenthooks.EventPreToolUse, dispatch.CapacityClassGeneration)
		require.Nil(t, res)
		var denied *deniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, deniedError{Event: agenthooks.EventPreToolUse, Reason: "policy", ModelContext: "try another tool", UserMessage: "blocked by policy"}, *denied)
	})

	t.Run("SessionStartSourcesAndPayloads", func(t *testing.T) {
		t.Parallel()
		type gotReq struct {
			req    agenthooks.Request
			claims agenthooks.Claims
		}
		reqs := make(chan gotReq, 4)
		tr := newTestTrigger(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			claims, err := agenthooks.Verify(r.Header.Get("Authorization"), []byte(testHookSecret))
			assert.NoError(t, err)
			reqs <- gotReq{req: req, claims: claims}
			_, err = w.Write([]byte(`{}`))
			assert.NoError(t, err)
		}))
		ctx := testutil.Context(t, testutil.WaitLong)
		db, _ := dbtestutil.NewDB(t)
		chatRow := dbgen.Chat(t, db, database.Chat{
			OwnerID:           dbgen.User(t, db, database.User{}).ID,
			OrganizationID:    dbgen.Organization(t, db, database.Organization{}).ID,
			LastModelConfigID: dbgen.ChatModelConfig(t, db, database.ChatModelConfig{}).ID,
		})
		turnID := uuid.New()
		_, err := tr.Trigger(ctx, ChatFor(chatRow, &turnID), Message{Source: SessionStartSource(nil)}, agenthooks.EventSessionStart, dispatch.CapacityClassGeneration)
		require.NoError(t, err)
		_, err = tr.Trigger(ctx, ChatFor(chatRow, &turnID), Message{Source: SessionStartSource([]database.ChatMessage{{Role: database.ChatMessageRoleAssistant}})}, agenthooks.EventSessionStart, dispatch.CapacityClassGeneration)
		require.NoError(t, err)
		s1, s2 := <-reqs, <-reqs
		var d1, d2 agenthooks.SessionStartData
		require.NoError(t, json.Unmarshal(s1.req.Data, &d1))
		require.NoError(t, json.Unmarshal(s2.req.Data, &d2))
		require.Equal(t, SessionStartSourceStartup, d1.Source)
		require.Equal(t, SessionStartSourceResume, d2.Source)
		require.Equal(t, s1.req.Meta.DispatchID, s1.claims.JTI)
		require.NotEqual(t, s1.claims.JTI, s2.claims.JTI)

		chat := Chat{ID: uuid.New(), OwnerID: uuid.New(), WorkspaceID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}
		send := func(msg Message, ev agenthooks.EventType) agenthooks.Request {
			_, err := tr.Trigger(ctx, chat, msg, ev, dispatch.CapacityClassGeneration)
			require.NoError(t, err)
			g := <-reqs
			require.Equal(t, ev, g.req.Type)
			require.Equal(t, chat.WorkspaceID.UUID, *g.req.Meta.WorkspaceID)
			return g.req
		}
		var sd agenthooks.SessionStartData
		require.NoError(t, json.Unmarshal(send(Message{Source: SessionStartSourceClear}, agenthooks.EventSessionStart).Data, &sd))
		require.Equal(t, SessionStartSourceClear, sd.Source)

		var pd agenthooks.UserPromptSubmitData
		require.NoError(t, json.Unmarshal(send(Message{Prompt: "hello", Parts: json.RawMessage(`[{"type":"text","text":"hello"}]`)}, agenthooks.EventUserPromptSubmit).Data, &pd))
		require.Equal(t, "hello", pd.Prompt)

		var pre agenthooks.PreToolUseData
		require.NoError(t, json.Unmarshal(send(Message{ToolUseID: "c1", ToolName: "execute", ToolInput: json.RawMessage(`{"cmd":"ls"}`)}, agenthooks.EventPreToolUse).Data, &pre))
		require.Equal(t, "c1", pre.ToolUseID)

		var post agenthooks.PostToolUseData
		require.NoError(t, json.Unmarshal(send(Message{ToolUseID: "c1", ToolName: "execute", ToolResponse: json.RawMessage(`{"ok":true}`), ToolError: "boom"}, agenthooks.EventPostToolUse).Data, &post))
		require.Equal(t, "boom", post.ToolError)

		for _, ev := range []agenthooks.EventType{agenthooks.EventPreCompact, agenthooks.EventPostCompact, agenthooks.EventStop} {
			send(Message{}, ev)
		}
		_, err = tr.Trigger(ctx, chat, Message{}, agenthooks.EventType("bogus"), dispatch.CapacityClassGeneration)
		require.ErrorContains(t, err, "unsupported hook event")
	})
}

func TestToolAndPromptHelpers(t *testing.T) {
	t.Parallel()

	require.NoError(t, RejectDuplicateToolUseIDs([]fantasy.ToolCallContent{{ToolCallID: "a"}, {ToolCallID: "b"}}))
	require.ErrorContains(t, RejectDuplicateToolUseIDs([]fantasy.ToolCallContent{{ToolCallID: "dup"}, {ToolCallID: "dup"}}), "duplicate tool use ID")

	calls := []fantasy.ToolCallContent{{ToolCallID: "a"}, {ToolCallID: "b"}, {ToolCallID: "c"}}
	mixed := []fantasy.Content{
		fantasy.ToolResultContent{ToolCallID: "b"},
		fantasy.TextContent{Text: "note"},
		fantasy.ToolResultContent{ToolCallID: "unknown"},
		fantasy.ToolResultContent{ToolCallID: "a"},
	}
	RestoreToolCallOrder(mixed, calls)
	require.Equal(t, "a", mixed[0].(fantasy.ToolResultContent).ToolCallID)
	require.Equal(t, "note", mixed[1].(fantasy.TextContent).Text)
	require.Equal(t, "unknown", mixed[2].(fantasy.ToolResultContent).ToolCallID)
	require.Equal(t, "b", mixed[3].(fantasy.ToolResultContent).ToolCallID)

	modelID := uuid.New()
	msgs, err := EventMessages(&Result{ModelContext: " \n\t "}, modelID)
	require.NoError(t, err)
	require.Empty(t, msgs)
	msgs, err = EventMessages(&Result{ModelContext: "real"}, modelID)
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.Equal(t, database.ChatMessageVisibilityModel, msgs[0].Visibility)

	pm, err := UserPromptMessage([]codersdk.ChatMessagePart{
		codersdk.ChatMessageText("please run"),
		codersdk.ChatMessageSkillInvocation(codersdk.ChatSkillSourceProject, "triage"),
		codersdk.ChatMessageText("on the issue"),
	})
	require.NoError(t, err)
	require.Equal(t, "please run /project/triage on the issue", pm.Prompt)

	inv := codersdk.ChatMessageSkillInvocation(codersdk.ChatSkillSourceWorkspace, "deploy")
	inv.SkillBody, inv.SkillDir, inv.SkillWorkspaceID = "body", "/dir", uuid.New()
	pm, err = UserPromptMessage([]codersdk.ChatMessagePart{inv})
	require.NoError(t, err)
	require.NotContains(t, string(pm.Parts), "skill_body")
	require.NotContains(t, string(pm.Parts), "skill_dir")
	require.NotContains(t, string(pm.Parts), "skill_workspace_id")
	require.Contains(t, string(pm.Parts), `"skill_name":"deploy"`)

	txt := codersdk.ChatMessageText("original")
	ref := codersdk.ChatMessageFileReference("main.go", 1, 3, "package main")
	up := codersdk.ChatMessageFile(uuid.New(), "image/png", "shot.png")
	rep := codersdk.ChatMessageText("replacement")
	ovr := &Result{InputOverride: json.RawMessage(`{"prompt":"replacement"}`)}
	for _, tc := range []struct {
		name      string
		in        []codersdk.ChatMessagePart
		res       *Result
		wantParts []codersdk.ChatMessagePart
		wantOvr   bool
	}{
		{"ReplacesInPlace", []codersdk.ChatMessagePart{ref, txt, up}, ovr, []codersdk.ChatMessagePart{ref, rep, up}, true},
		{"CollapsesText", []codersdk.ChatMessagePart{txt, up, codersdk.ChatMessageText("tail")}, ovr, []codersdk.ChatMessagePart{rep, up}, true},
		{"AppendsWhenNoText", []codersdk.ChatMessagePart{up}, ovr, []codersdk.ChatMessagePart{up, rep}, true},
		{"NoOverrideAddsNotice", []codersdk.ChatMessagePart{txt, up}, &Result{UserMessage: "notice"}, []codersdk.ChatMessagePart{txt, up, {Type: codersdk.ChatMessagePartTypeHookNotice, Text: "notice"}}, false},
	} {
		got, isOvr, err := ComposeUserPromptContent(tc.in, tc.res)
		require.NoError(t, err, tc.name)
		require.Equal(t, tc.wantOvr, isOvr, tc.name)
		require.Equal(t, tc.wantParts, got, tc.name)
	}
}
