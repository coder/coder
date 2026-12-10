package chatd_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/db2sdk"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type recordedResponsesRequest struct {
	Prompt  []interface{}
	Store   *bool
	Include []string
}

type responsesRequestRecorder struct {
	mu       sync.Mutex
	requests []recordedResponsesRequest
}

func (r *responsesRequestRecorder) record(req *chattest.OpenAIRequest) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	var store *bool
	if req.Store != nil {
		v := *req.Store
		store = &v
	}
	var body struct {
		Include []string `json:"include"`
	}
	_ = json.Unmarshal(req.RawBody, &body)
	r.requests = append(r.requests, recordedResponsesRequest{
		Prompt: append([]interface{}(nil), req.Prompt...), Store: store, Include: body.Include,
	})
	return len(r.requests)
}

func (r *responsesRequestRecorder) all() []recordedResponsesRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recordedResponsesRequest(nil), r.requests...)
}

type responsesEnv struct {
	t         *testing.T
	ctx       context.Context
	db        database.Store
	ps        dbpubsub.Pubsub
	user      database.User
	org       database.Organization
	model     database.ChatModelConfig
	openAIURL string
	factory   *chattest.MockAIBridgeTransport
	server    *chatd.Server
}

func newResponsesEnv(t *testing.T, handler func(*chattest.OpenAIRequest) chattest.OpenAIResponse, callCfg codersdk.ChatModelCallConfig) *responsesEnv {
	t.Helper()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	openAIURL := chattest.NewOpenAI(t, handler)
	user, org, _ := seedChatDependenciesWithProvider(t, db, "openai", openAIURL)
	model := insertChatModelConfigWithCallConfig(t, db, user.ID, "openai", "gpt-4o", callCfg)
	factory := chattest.NewMockAIBridgeTransport(t, openAIURL)
	env := &responsesEnv{t: t, ctx: ctx, db: db, ps: ps, user: user, org: org, model: model, openAIURL: openAIURL, factory: factory}
	env.server = env.newServer()
	return env
}

func (e *responsesEnv) newServer() *chatd.Server {
	e.t.Helper()
	return newActiveTestServer(e.t, e.db, e.ps, func(cfg *chatd.Config) {
		cfg.PendingChatAcquireInterval = testutil.WaitLong
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(e.factory)
	})
}

func (e *responsesEnv) createChat(prefix, text string) database.Chat {
	e.t.Helper()
	chat, err := e.server.CreateChat(e.ctx, chatd.CreateOptions{
		OrganizationID:     e.org.ID,
		OwnerID:            e.user.ID,
		Title:              fmt.Sprintf("%s-%s-%d", prefix, e.t.Name(), time.Now().UnixNano()),
		ModelConfigID:      e.model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)},
	})
	require.NoError(e.t, err)
	waitForChatProcessed(e.ctx, e.t, e.db, chat.ID, e.server)
	e.requireWaiting(chat.ID)
	return chat
}

func (e *responsesEnv) send(srv *chatd.Server, chatID, modelID uuid.UUID, text string) {
	e.t.Helper()
	if srv == nil {
		srv = e.server
	}
	if modelID == uuid.Nil {
		modelID = e.model.ID
	}
	_, err := srv.SendMessage(e.ctx, chatd.SendMessageOptions{
		ChatID: chatID, CreatedBy: e.user.ID, ModelConfigID: modelID,
		Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)},
	})
	require.NoError(e.t, err)
	waitForChatProcessed(e.ctx, e.t, e.db, chatID, srv)
	e.requireWaiting(chatID)
}

func (e *responsesEnv) requireWaiting(chatID uuid.UUID) {
	e.t.Helper()
	chat, err := e.db.GetChatByID(e.ctx, chatID)
	require.NoError(e.t, err)
	if chat.Status == database.ChatStatusError {
		require.FailNowf(e.t, "chat failed", "last_error=%q", chatLastErrorMessage(chat.LastError))
	}
	require.Equal(e.t, database.ChatStatusWaiting, chat.Status)
}

func openAIResponsesCallConfig(store, webSearch bool) codersdk.ChatModelCallConfig {
	return codersdk.ChatModelCallConfig{
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			OpenAI: &codersdk.ChatModelOpenAIProviderOptions{Store: &store, WebSearchEnabled: &webSearch},
		},
	}
}

func promptItemTypes(prompt []interface{}) []string {
	types := make([]string, 0, len(prompt))
	for _, item := range prompt {
		m, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if typ := chattest.StringResponseField(m, "type"); typ != "" {
			types = append(types, typ)
		} else if chattest.ResponsesItemReferenceID(m) != "" {
			types = append(types, "item_reference")
		}
	}
	return types
}

func requireNoResponsesProviderItemReplay(t *testing.T, prompt []interface{}, staleIDs ...string) {
	t.Helper()
	stale := make(map[string]struct{}, len(staleIDs))
	for _, id := range staleIDs {
		stale[id] = struct{}{}
	}
	var walk func(any)
	walk = func(v any) {
		switch typed := v.(type) {
		case map[string]interface{}:
			if id := chattest.ResponsesItemReferenceID(typed); id != "" {
				require.FailNowf(t, "prompt replayed item_reference", "id %q", id)
			}
			for k, raw := range typed {
				if s, ok := raw.(string); ok && (k == "id" || k == "call_id" || k == "item_id") {
					if _, bad := stale[s]; bad || strings.HasPrefix(s, "ws_") {
						require.FailNowf(t, "prompt replayed provider ID", "field %q=%q", k, s)
					}
				}
				walk(raw)
			}
		case []interface{}:
			for _, item := range typed {
				walk(item)
			}
		}
	}
	walk(prompt)
}

func requireInlineReasoningItem(t *testing.T, prompt []interface{}, id, encryptedContent, summary string) int {
	t.Helper()
	for i, item := range prompt {
		m, ok := item.(map[string]interface{})
		if !ok || chattest.StringResponseField(m, "type") != "reasoning" || chattest.StringResponseField(m, "id") != id {
			continue
		}
		require.Equal(t, encryptedContent, chattest.StringResponseField(m, "encrypted_content"))
		items, ok := m["summary"].([]interface{})
		require.True(t, ok, "summary must be array, got %T", m["summary"])
		var texts []string
		for _, si := range items {
			sm, ok := si.(map[string]interface{})
			require.True(t, ok)
			texts = append(texts, chattest.StringResponseField(sm, "text"))
		}
		require.Equal(t, summary, strings.Join(texts, ""))
		return i
	}
	require.FailNowf(t, "missing inline reasoning item", "id=%q types=%v", id, promptItemTypes(prompt))
	return -1
}

func TestOpenAIResponses(t *testing.T) {
	t.Parallel()

	t.Run("NoStaleWebSearchReplay", func(t *testing.T) {
		t.Parallel()
		const wantSearchReplay = `{"type":"web_search_call","status":"completed","action":{"type":"search","query":"coder changelog"}}`
		for _, tc := range []struct {
			name             string
			sourceStore      bool
			destinationStore bool
			summary          string
		}{
			{name: "stateless", summary: "checked provider-side search state"},
			{name: "switch to stored", destinationStore: true},
			{name: "stored", sourceStore: true, destinationStore: true, summary: "checked provider-side search state"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				const reasoningID, webSearchID = "rs_no_stale_reasoning", "ws_no_stale_search"
				var rec responsesRequestRecorder
				env := newResponsesEnv(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
					if !req.Stream {
						return chattest.OpenAINonStreamingResponse("title")
					}
					if rec.record(req) == 1 {
						resp := chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("search result summary")...)
						resp.ResponseID = "resp_no_stale_first"
						resp.Reasoning = &chattest.OpenAIReasoningItem{ID: reasoningID, Summary: tc.summary, EncryptedContent: "encrypted-no-stale"}
						resp.WebSearch = &chattest.OpenAIWebSearchCall{ID: webSearchID, Query: "coder changelog"}
						return resp
					}
					resp := chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("follow-up answer")...)
					resp.ResponseID = "resp_no_stale_second"
					return resp
				}, openAIResponsesCallConfig(tc.sourceStore, true))

				followupModel := env.model
				if tc.destinationStore {
					followupModel = insertChatModelConfigWithCallConfig(t, env.db, env.user.ID, "openai", "gpt-4o", openAIResponsesCallConfig(true, false))
				}
				chat := env.createChat("no-stale", "search for the latest Coder docs")
				require.Len(t, rec.all(), 1)
				env.send(nil, chat.ID, followupModel.ID, "summarize without searching again")

				reqs := rec.all()
				require.Len(t, reqs, 2)
				f := reqs[1]
				require.NotNil(t, f.Store)
				require.Equal(t, tc.destinationStore, *f.Store)
				requireNoResponsesProviderItemReplay(t, f.Prompt, webSearchID)
				idx := requireInlineReasoningItem(t, f.Prompt, reasoningID, "encrypted-no-stale", tc.summary)
				require.Greater(t, len(f.Prompt), idx+1)
				replayed, err := json.Marshal(f.Prompt[idx+1])
				require.NoError(t, err)
				require.JSONEq(t, wantSearchReplay, string(replayed))
			})
		}
	})

	t.Run("StatelessReasoningReplay", func(t *testing.T) {
		t.Parallel()
		const reasoningID, blob = "rs_stateless_reasoning", "encrypted-stateless"
		var rec responsesRequestRecorder
		env := newResponsesEnv(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if rec.record(req) == 1 {
				resp := chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("list_templates", `{}`))
				resp.Reasoning = &chattest.OpenAIReasoningItem{ID: reasoningID, EncryptedContent: blob}
				return resp
			}
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		}, codersdk.ChatModelCallConfig{})

		chat := env.createChat("stateless-reasoning", "list the templates")
		require.Len(t, rec.all(), 2)
		env.send(nil, chat.ID, uuid.Nil, "thanks")

		reqs := rec.all()
		require.Len(t, reqs, 3)
		for _, r := range reqs {
			require.NotNil(t, r.Store)
			require.False(t, *r.Store)
			require.Contains(t, r.Include, "reasoning.encrypted_content")
		}
		for _, r := range reqs[1:] {
			idx := requireInlineReasoningItem(t, r.Prompt, reasoningID, blob, "")
			require.NotContains(t, promptItemTypes(r.Prompt), "item_reference")
			fcIdx := slices.IndexFunc(r.Prompt, func(item any) bool {
				m, ok := item.(map[string]interface{})
				return ok && chattest.StringResponseField(m, "type") == "function_call"
			})
			require.NotEqual(t, -1, fcIdx)
			require.Less(t, idx, fcIdx)
		}
	})

	for _, tc := range []struct {
		name   string
		change func(cfg *database.UpdateChatModelConfigParams, otherProvider uuid.UUID)
	}{
		{"ReasoningNotReplayedAfterProviderMoved", func(cfg *database.UpdateChatModelConfigParams, other uuid.UUID) {
			cfg.AIProviderID = uuid.NullUUID{UUID: other, Valid: true}
		}},
		{"ReasoningNotReplayedAfterModelChanged", func(cfg *database.UpdateChatModelConfigParams, _ uuid.UUID) { cfg.Model = "gpt-4.1" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const reasoningID, blob = "rs_changed_config", "encrypted-changed-config"
			var rec responsesRequestRecorder
			env := newResponsesEnv(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				resp := chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("answer")...)
				if rec.record(req) == 1 {
					resp.Reasoning = &chattest.OpenAIReasoningItem{ID: reasoningID, EncryptedContent: blob}
				}
				return resp
			}, codersdk.ChatModelCallConfig{})

			otherProvider := dbgen.ChatProvider(t, env.db, database.ChatProvider{Provider: "openai", BaseUrl: env.openAIURL})
			chat := env.createChat("changed-config", "hello")
			upd := database.UpdateChatModelConfigParams{
				ID: env.model.ID, Model: env.model.Model, DisplayName: env.model.DisplayName,
				Enabled: env.model.Enabled, IsDefault: env.model.IsDefault, ContextLimit: env.model.ContextLimit,
				CompressionThreshold: env.model.CompressionThreshold, Options: env.model.Options, AIProviderID: env.model.AIProviderID,
			}
			tc.change(&upd, otherProvider.ID)
			_, err := env.db.UpdateChatModelConfig(env.ctx, upd)
			require.NoError(t, err)

			env.send(nil, chat.ID, uuid.Nil, "thanks")
			reqs := rec.all()
			require.Len(t, reqs, 2)
			require.NotContains(t, promptItemTypes(reqs[1].Prompt), "reasoning")
			requireNoResponsesProviderItemReplay(t, reqs[1].Prompt, reasoningID)
			enc, err := json.Marshal(reqs[1].Prompt)
			require.NoError(t, err)
			require.NotContains(t, string(enc), blob)
		})
	}

	for _, tc := range []struct {
		name             string
		freshReasoningAt int
	}{
		{"RetriesWithoutRejectedReasoning/ReturnsReasoning", 3},
		{"RetriesWithoutRejectedReasoning/ReturnsNoReasoning", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const staleID, staleBlob, freshID, freshBlob = "rs_rejected_reasoning", "enc-other-org", "rs_fresh_reasoning", "enc-curr-org"
			var rec responsesRequestRecorder
			env := newResponsesEnv(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				n := rec.record(req)
				if n > 1 && slices.ContainsFunc(req.Prompt, func(item any) bool {
					m, ok := item.(map[string]interface{})
					return ok && chattest.StringResponseField(m, "id") == staleID
				}) {
					resp := chattest.OpenAIErrorResponse(http.StatusBadRequest, "invalid_request_error", "The encrypted content could not be verified.")
					resp.Error.Code = "invalid_encrypted_content"
					return resp
				}
				resp := chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
				if n == 3 {
					resp = chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("list_templates", `{}`))
				}
				switch n {
				case 1:
					resp.Reasoning = &chattest.OpenAIReasoningItem{ID: staleID, EncryptedContent: staleBlob}
				case tc.freshReasoningAt:
					resp.Reasoning = &chattest.OpenAIReasoningItem{ID: freshID, EncryptedContent: freshBlob}
				}
				return resp
			}, codersdk.ChatModelCallConfig{})

			chat := env.createChat("rejected-reasoning", "hello")
			env.send(nil, chat.ID, uuid.Nil, "list the templates")
			require.NoError(t, env.server.Close())
			env.send(env.newServer(), chat.ID, uuid.Nil, "thanks")

			reqs := rec.all()
			require.Len(t, reqs, 5)
			requireInlineReasoningItem(t, reqs[1].Prompt, staleID, staleBlob, "")
			require.NotContains(t, promptItemTypes(reqs[2].Prompt), "reasoning")
			for i, r := range reqs[3:] {
				requireNoResponsesProviderItemReplay(t, r.Prompt, staleID)
				if i+3 < tc.freshReasoningAt {
					require.NotContains(t, promptItemTypes(r.Prompt), "reasoning")
				} else {
					requireInlineReasoningItem(t, r.Prompt, freshID, freshBlob, "")
				}
			}
		})
	}

	t.Run("ReasoningNotReplayedAfterCredentialChange", func(t *testing.T) {
		t.Parallel()
		const userKey, depID, depBlob, persID, persBlob = "sk-user-reasoning", "rs_dep", "enc-dep", "rs_pers", "enc-pers"
		var rec responsesRequestRecorder
		var authMu sync.Mutex
		authByCall := map[int]string{}
		env := newResponsesEnv(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			n := rec.record(req)
			authMu.Lock()
			authByCall[n] = req.Header.Get("Authorization")
			authMu.Unlock()
			resp := chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("answer")...)
			switch n {
			case 1:
				resp.Reasoning = &chattest.OpenAIReasoningItem{ID: depID, EncryptedContent: depBlob}
			case 2:
				resp.Reasoning = &chattest.OpenAIReasoningItem{ID: persID, EncryptedContent: persBlob}
			}
			return resp
		}, codersdk.ChatModelCallConfig{})

		chat := env.createChat("credential-change", "hello")
		_, err := env.db.UpsertUserAIProviderKey(env.ctx, database.UpsertUserAIProviderKeyParams{
			ID: uuid.New(), UserID: env.user.ID, AIProviderID: env.model.AIProviderID.UUID, APIKey: userKey,
		})
		require.NoError(t, err)
		env.send(nil, chat.ID, uuid.Nil, "switched keys")
		env.send(nil, chat.ID, uuid.Nil, "thanks")

		reqs := rec.all()
		require.Len(t, reqs, 3)
		authMu.Lock()
		require.NotEqual(t, "Bearer "+userKey, authByCall[1])
		require.Equal(t, "Bearer "+userKey, authByCall[2])
		authMu.Unlock()
		require.NotContains(t, promptItemTypes(reqs[1].Prompt), "reasoning")
		requireNoResponsesProviderItemReplay(t, reqs[1].Prompt, depID)
		requireInlineReasoningItem(t, reqs[2].Prompt, persID, persBlob, "")
		requireNoResponsesProviderItemReplay(t, reqs[2].Prompt, depID)
	})

	t.Run("AdvisorPromptOmitsReasoning", func(t *testing.T) {
		t.Parallel()
		const reasoningID, blob = "rs_parent_reasoning", "encrypted-parent-reasoning"
		var rec responsesRequestRecorder
		env := newResponsesEnv(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch rec.record(req) {
			case 1:
				resp := chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("answer")...)
				resp.Reasoning = &chattest.OpenAIReasoningItem{ID: reasoningID, EncryptedContent: blob}
				return resp
			case 2:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("advisor", `{"question":"what next?"}`))
			case 3:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("advice")...)
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			}
		}, codersdk.ChatModelCallConfig{})
		seedAdvisorConfig(env.ctx, t, env.db, codersdk.AdvisorConfig{Enabled: true, MaxUsesPerRun: 1, MaxOutputTokens: 1024})

		chat := env.createChat("advisor-reasoning", "hello")
		env.send(nil, chat.ID, uuid.Nil, "ask the advisor")

		reqs := rec.all()
		require.Len(t, reqs, 4)
		requireInlineReasoningItem(t, reqs[1].Prompt, reasoningID, blob, "")
		require.NotContains(t, promptItemTypes(reqs[2].Prompt), "reasoning")
		enc, err := json.Marshal(reqs[2].Prompt)
		require.NoError(t, err)
		require.Contains(t, string(enc), "what next?")
		require.NotContains(t, string(enc), blob)
		requireInlineReasoningItem(t, reqs[3].Prompt, reasoningID, blob, "")
	})

	t.Run("PersistsProviderResponseIDAndNarrationPhase", func(t *testing.T) {
		t.Parallel()
		var rec responsesRequestRecorder
		env := newResponsesEnv(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if rec.record(req) > 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("follow-up answer")...)
			}
			resp := chattest.OpenAIStreamingResponse(
				chattest.OpenAIChunk{Choices: []chattest.OpenAIChunkChoice{{Index: 0, Delta: "Checking the docs.", Phase: "commentary"}}},
				chattest.OpenAIChunk{Choices: []chattest.OpenAIChunkChoice{{Index: 1, Delta: "The docs cover it.", Phase: "final_answer"}}},
			)
			resp.ResponseID = "resp_persisted"
			return resp
		}, openAIResponsesCallConfig(true, false))

		chat := env.createChat("narration-resp-id", "do the docs cover this?")
		msgs, err := env.db.GetChatMessagesByChatID(env.ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		respIDs := map[database.ChatMessageRole]sql.NullString{}
		var assistant []codersdk.ChatMessagePart
		for _, m := range msgs {
			respIDs[m.Role] = m.ProviderResponseID
			if m.Role == database.ChatMessageRoleAssistant {
				assistant = append(assistant, db2sdk.ChatMessage(m).Content...)
			}
		}
		require.Equal(t, sql.NullString{String: "resp_persisted", Valid: true}, respIDs[database.ChatMessageRoleAssistant])
		require.False(t, respIDs[database.ChatMessageRoleUser].Valid)
		narration := codersdk.ChatMessageText("Checking the docs.")
		narration.Narration = true
		require.Equal(t, []codersdk.ChatMessagePart{narration, codersdk.ChatMessageText("The docs cover it.")}, assistant)

		env.send(nil, chat.ID, uuid.Nil, "thanks")
		reqs := rec.all()
		require.Len(t, reqs, 2)
		var replayed [][2]any
		for _, item := range reqs[1].Prompt {
			m, ok := item.(map[string]interface{})
			if ok && chattest.StringResponseField(m, "role") == "assistant" {
				replayed = append(replayed, [2]any{m["content"], m["phase"]})
			}
		}
		require.Equal(t, [][2]any{{"Checking the docs.", "commentary"}, {"The docs cover it.", "final_answer"}}, replayed)
	})
}

func TestLiveProviderRoundTrip(t *testing.T) {
	t.Parallel()
	reasoningSummary := "auto"
	for _, tc := range []struct {
		name         string
		apiKeyEnv    string
		baseURLEnv   string
		providerType codersdk.AIProviderType
		defaultBase  string
		displayName  string
		model        string
		callCfg      *codersdk.ChatModelCallConfig
		step1Prompt  string
		step2Prompt  string
		wantParts    []codersdk.ChatMessagePartType
		checkPE      bool
	}{
		{
			name: "AnthropicWebSearch", apiKeyEnv: "ANTHROPIC_TEST_API_KEY", baseURLEnv: "ANTHROPIC_BASE_URL",
			providerType: codersdk.AIProviderTypeAnthropic, defaultBase: "https://api.anthropic.com", displayName: "Anthropic",
			model: "claude-sonnet-4-20250514",
			callCfg: &codersdk.ChatModelCallConfig{ProviderOptions: &codersdk.ChatModelProviderOptions{
				Anthropic: &codersdk.ChatModelAnthropicProviderOptions{WebSearchEnabled: new(true)},
			}},
			step1Prompt: "What is the current weather in San Francisco right now? Use web search to find out.",
			step2Prompt: "Thanks! What about New York?",
			wantParts:   []codersdk.ChatMessagePartType{codersdk.ChatMessagePartTypeToolCall, codersdk.ChatMessagePartTypeSource, codersdk.ChatMessagePartTypeToolResult, codersdk.ChatMessagePartTypeText},
			checkPE:     true,
		},
		{
			name: "OpenAIReasoningStoreTrue", apiKeyEnv: "OPENAI_TEST_API_KEY", baseURLEnv: "OPENAI_BASE_URL",
			providerType: codersdk.AIProviderTypeOpenAI, defaultBase: "https://api.openai.com/v1", displayName: "OpenAI",
			model: "o4-mini",
			callCfg: &codersdk.ChatModelCallConfig{ProviderOptions: &codersdk.ChatModelProviderOptions{
				OpenAI: &codersdk.ChatModelOpenAIProviderOptions{Store: new(true), ReasoningSummary: &reasoningSummary},
			}},
			step1Prompt: "What is 2+2? Be brief.", step2Prompt: "And what is 3+3? Be brief.",
			wantParts: []codersdk.ChatMessagePartType{codersdk.ChatMessagePartTypeReasoning, codersdk.ChatMessagePartTypeText},
		},
		{
			name: "OpenAIReasoningStoreFalse", apiKeyEnv: "OPENAI_TEST_API_KEY", baseURLEnv: "OPENAI_BASE_URL",
			providerType: codersdk.AIProviderTypeOpenAI, defaultBase: "https://api.openai.com/v1", displayName: "OpenAI",
			model: "o4-mini",
			callCfg: &codersdk.ChatModelCallConfig{ProviderOptions: &codersdk.ChatModelProviderOptions{
				OpenAI: &codersdk.ChatModelOpenAIProviderOptions{Store: new(false), ReasoningSummary: &reasoningSummary},
			}},
			step1Prompt: "What is 2+2? Be brief.", step2Prompt: "And what is 3+3? Be brief.",
			wantParts: []codersdk.ChatMessagePartType{codersdk.ChatMessagePartTypeReasoning, codersdk.ChatMessagePartTypeText},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			apiKey := os.Getenv(tc.apiKeyEnv)
			if apiKey == "" {
				t.Skipf("%s not set; skipping live integration test", tc.apiKeyEnv)
			}
			baseURL := os.Getenv(tc.baseURLEnv)
			if baseURL == "" {
				baseURL = tc.defaultBase
			}
			ctx := testutil.Context(t, testutil.WaitSuperLong)
			client := coderdtest.New(t, &coderdtest.Options{DeploymentValues: coderdtest.DeploymentValues(t)})
			user := coderdtest.CreateFirstUser(t, client)
			expClient := codersdk.NewExperimentalClient(client)
			provider, err := expClient.CreateAIProvider(ctx, codersdk.CreateAIProviderRequest{
				Type: tc.providerType, Name: string(tc.providerType) + "-" + uuid.NewString(),
				DisplayName: tc.displayName, Enabled: true, BaseURL: baseURL, APIKeys: []string{apiKey},
			})
			require.NoError(t, err)
			contextLimit, isDefault := int64(200000), true
			_, err = expClient.CreateChatModel(ctx, user.OrganizationID, codersdk.CreateChatModelRequest{
				AIProviderID: &provider.ID, Model: tc.model, ContextLimit: &contextLimit, IsDefault: &isDefault, ModelConfig: tc.callCfg,
			})
			require.NoError(t, err)

			waitDone := func(chatID uuid.UUID, label string) {
				events, closer, err := expClient.StreamChat(ctx, chatID, nil)
				require.NoError(t, err)
				defer closer.Close()
				for {
					select {
					case <-ctx.Done():
						require.FailNow(t, "timed out waiting for "+label)
					case ev, ok := <-events:
						if !ok {
							return
						}
						if ev.Type == codersdk.ChatStreamEventTypeStatus && ev.Status != nil {
							switch ev.Status.Status {
							case codersdk.ChatStatusWaiting:
								return
							case codersdk.ChatStatusError:
								require.FailNow(t, label+" ended with error status")
							}
						}
					}
				}
			}

			chat, err := expClient.CreateChat(ctx, codersdk.CreateChatRequest{
				OrganizationID: user.OrganizationID,
				Content:        []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: tc.step1Prompt}},
			})
			require.NoError(t, err)
			waitDone(chat.ID, "step 1")

			chatData, err := expClient.GetChat(ctx, chat.ID)
			require.NoError(t, err)
			require.Equal(t, codersdk.ChatStatusWaiting, chatData.Status)
			msgs1, err := expClient.GetChatMessages(ctx, chat.ID, nil)
			require.NoError(t, err)

			var firstAssistant *codersdk.ChatMessage
			for i := range msgs1.Messages {
				if msgs1.Messages[i].Role == "assistant" {
					for _, p := range msgs1.Messages[i].Content {
						if p.Type == codersdk.ChatMessagePartTypeText && p.Text != "" {
							firstAssistant = &msgs1.Messages[i]
							break
						}
					}
				}
				if firstAssistant != nil {
					break
				}
			}
			require.NotNil(t, firstAssistant)
			types := map[codersdk.ChatMessagePartType]struct{}{}
			for _, p := range firstAssistant.Content {
				types[p.Type] = struct{}{}
			}
			for _, want := range tc.wantParts {
				require.Contains(t, types, want)
			}
			if tc.checkPE {
				for _, p := range firstAssistant.Content {
					if p.Type == codersdk.ChatMessagePartTypeToolCall {
						require.True(t, p.ProviderExecuted)
						break
					}
				}
			}

			_, err = expClient.CreateChatMessage(ctx, chat.ID, codersdk.CreateChatMessageRequest{
				Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: tc.step2Prompt}},
			})
			require.NoError(t, err)
			waitDone(chat.ID, "step 2")

			chatData2, err := expClient.GetChat(ctx, chat.ID)
			require.NoError(t, err)
			require.Equal(t, codersdk.ChatStatusWaiting, chatData2.Status)
			msgs2, err := expClient.GetChatMessages(ctx, chat.ID, nil)
			require.NoError(t, err)
			require.Greater(t, len(msgs2.Messages), len(msgs1.Messages))
		})
	}
}
