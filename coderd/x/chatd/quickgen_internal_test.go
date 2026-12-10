package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"charm.land/fantasy/object"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"
	fantasyopenaicompat "charm.land/fantasy/providers/openaicompat"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/database/pubsub/psmock"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestManualTitleHelpers(t *testing.T) {
	t.Parallel()

	pasteID := uuid.New()
	pasteMsg := mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageFile(pasteID, "text/plain", "pasted-text-2026-01-02-03-04-05.txt"))
	textMsg := mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("summarize build logs"))

	t.Run("extractManualTitleTurns", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name  string
			msgs  []database.ChatMessage
			paste map[uuid.UUID]string
			want  []manualTitleTurn
		}{
			{"PasteOnly", []database.ChatMessage{pasteMsg}, map[uuid.UUID]string{pasteID: "pasted panic output"}, []manualTitleTurn{{role: "user", text: "pasted panic output"}}},
			{"VisibleUserAssistantOnly", []database.ChatMessage{
				mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("  review quickgen helpers  ")),
				mustChatMessage(t, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("  drafted a plan  ")),
				mustChatMessage(t, database.ChatMessageRoleSystem, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("sys")),
				mustChatMessage(t, database.ChatMessageRoleTool, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("tool")),
				mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, codersdk.ChatMessageText("hidden")),
				mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("   ")),
				mustChatMessage(t, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeReasoning, Text: "r"}),
				mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeFile, MediaType: "text/plain"}),
			}, nil, []manualTitleTurn{{role: "user", text: "review quickgen helpers"}, {role: "assistant", text: "drafted a plan"}}},
			{"MultiPart", []database.ChatMessage{mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth,
				codersdk.ChatMessageText("first chunk"), codersdk.ChatMessagePart{Type: codersdk.ChatMessagePartTypeReasoning, Text: "skip"}, codersdk.ChatMessageText(" second chunk "),
			)}, nil, []manualTitleTurn{{role: "user", text: "first chunk second chunk"}}},
		} {
			require.Equal(t, tc.want, extractManualTitleTurns(tc.msgs, tc.paste), tc.name)
		}
	})

	t.Run("selectManualTitleTurnIndexes", func(t *testing.T) {
		t.Parallel()
		u, a := manualTitleTurn{role: "user", text: "u"}, manualTitleTurn{role: "assistant", text: "a"}
		for _, tc := range []struct {
			name  string
			turns []manualTitleTurn
			want  []int
		}{
			{"Single", []manualTitleTurn{u}, []int{0}},
			{"Two", []manualTitleTurn{u, a}, []int{0, 1}},
			{"FirstPlusTrailing", []manualTitleTurn{u, a, u, a, u}, []int{0, 2, 3, 4}},
			{"PrependFirstUser", []manualTitleTurn{a, a, u, a, a, a}, []int{2, 3, 4, 5}},
			{"TwelveTurns", []manualTitleTurn{a, a, u, a, a, a, a, a, a, u, a, u}, []int{2, 9, 10, 11}},
			{"NoUser", []manualTitleTurn{a, a}, nil},
		} {
			require.Equal(t, tc.want, selectManualTitleTurnIndexes(tc.turns), tc.name)
		}
	})

	t.Run("buildAndRenderManualTitleContext", func(t *testing.T) {
		t.Parallel()
		conv, latest := buildManualTitleContext([]manualTitleTurn{{role: "user", text: "a"}, {role: "assistant", text: "b"}, {role: "user", text: "c"}, {role: "assistant", text: "d"}, {role: "user", text: "e"}}, []int{0, 3, 4})
		require.Contains(t, conv, "[... 2 earlier turns omitted ...]")
		require.Equal(t, "e", latest)

		conv, latest = buildManualTitleContext([]manualTitleTurn{{role: "user", text: "open"}, {role: "assistant", text: "ci"}, {role: "user", text: "title"}}, []int{0, 1, 2})
		require.Equal(t, "[user]: open\n[assistant]: ci\n[user]: title", conv)
		require.Equal(t, "title", latest)

		conv, latest = buildManualTitleContext([]manualTitleTurn{{role: "user", text: "rename"}}, []int{0})
		require.Empty(t, conv)
		require.Equal(t, "rename", latest)

		conv, latest = buildManualTitleContext([]manualTitleTurn{{role: "user", text: strings.Repeat("a", 3500)}, {role: "assistant", text: strings.Repeat("a", 3500)}, {role: "user", text: strings.Repeat("z", 1200)}}, []int{0, 1, 2})
		require.Len(t, []rune(conv), 6000)
		require.Equal(t, strings.Repeat("z", 1000), latest)

		pWith := renderManualTitlePrompt("[user]: a", "inspect", "update")
		for _, s := range []string{"Primary user objective:", "Requirements:", "- Keep the title to 2-8 words.", "Conversation sample:", "The user's most recent message:", "Weight the overall conversation arc more heavily"} {
			require.Contains(t, pWith, s)
		}
		longFirst := strings.Repeat("b", 1501)
		for _, pair := range [][2]string{{"inspect", "inspect"}, {"inspect", " inspect "}, {longFirst, truncateRunes(longFirst, 1000)}} {
			p := renderManualTitlePrompt("", pair[0], pair[1])
			require.NotContains(t, p, "Conversation sample:")
			require.NotContains(t, p, "The user's most recent message:")
		}
	})

	t.Run("titleInputAndPasteText", func(t *testing.T) {
		t.Parallel()
		pasteText := "pasted stack trace"
		for _, tc := range []struct {
			name   string
			chat   database.Chat
			msgs   []database.ChatMessage
			paste  map[uuid.UUID]string
			want   string
			wantOK bool
		}{
			{"TextFallback", database.Chat{Title: chatprompt.FallbackTitle("summarize build logs"), TitleSource: database.ChatTitleSourceFallback}, []database.ChatMessage{textMsg}, nil, "summarize build logs", true},
			{"DefaultPlaceholder", database.Chat{Title: chatprompt.DefaultChatTitle, TitleSource: database.ChatTitleSourceFallback}, []database.ChatMessage{textMsg}, nil, "summarize build logs", true},
			{"PasteResolved", database.Chat{Title: chatprompt.FallbackTitle(pasteText), TitleSource: database.ChatTitleSourceFallback}, []database.ChatMessage{pasteMsg}, map[uuid.UUID]string{pasteID: pasteText}, pasteText, true},
			{"PasteUnresolved", database.Chat{Title: chatprompt.DefaultChatTitle, TitleSource: database.ChatTitleSourceFallback}, []database.ChatMessage{pasteMsg}, nil, "", false},
			{"UserTitle", database.Chat{Title: chatprompt.FallbackTitle(pasteText), TitleSource: database.ChatTitleSourceUser}, []database.ChatMessage{pasteMsg}, map[uuid.UUID]string{pasteID: pasteText}, "", false},
			{"GeneratedTitle", database.Chat{Title: "Build", TitleSource: database.ChatTitleSourceGenerated}, []database.ChatMessage{textMsg}, nil, "", false},
			{"HasAssistantReply", database.Chat{Title: chatprompt.FallbackTitle(pasteText), TitleSource: database.ChatTitleSourceFallback}, []database.ChatMessage{pasteMsg, mustChatMessage(t, database.ChatMessageRoleAssistant, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("done"))}, map[uuid.UUID]string{pasteID: pasteText}, "", false},
		} {
			got, ok := titleInput(tc.chat, tc.msgs, tc.paste)
			require.Equal(t, tc.wantOK, ok, tc.name)
			require.Equal(t, tc.want, got, tc.name)
		}

		// titlePasteText: skips fetch when text present or non-synthetic file, resolves synthetic paste, propagates error.
		dbNoFetch := dbmock.NewMockStore(gomock.NewController(t))
		got, err := titlePasteText(context.Background(), dbNoFetch, []database.ChatMessage{mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("typed"), codersdk.ChatMessageFile(pasteID, "text/plain", "pasted-text-2026-01-02-03-04-05.txt"))})
		require.NoError(t, err)
		require.Nil(t, got)
		got, err = titlePasteText(context.Background(), dbNoFetch, []database.ChatMessage{mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageFile(uuid.New(), "image/png", "photo.png"))})
		require.NoError(t, err)
		require.Nil(t, got)

		dbFetch := dbmock.NewMockStore(gomock.NewController(t))
		dbFetch.EXPECT().GetChatFileDataPrefixesByIDs(gomock.Any(), database.GetChatFileDataPrefixesByIDsParams{IDs: []uuid.UUID{pasteID}, PrefixBytes: chatprompt.TitlePasteBytePrefix}).Return([]database.GetChatFileDataPrefixesByIDsRow{{ID: pasteID, DataPrefix: []byte("pasted content")}}, nil)
		got, err = titlePasteText(context.Background(), dbFetch, []database.ChatMessage{pasteMsg})
		require.NoError(t, err)
		require.Equal(t, map[uuid.UUID]string{pasteID: "pasted content"}, got)

		dbErr := dbmock.NewMockStore(gomock.NewController(t))
		dbErr.EXPECT().GetChatFileDataPrefixesByIDs(gomock.Any(), gomock.Any()).Return(nil, sql.ErrConnDone)
		_, err = titlePasteText(context.Background(), dbErr, []database.ChatMessage{pasteMsg})
		require.ErrorIs(t, err, sql.ErrConnDone)
	})

	t.Run("generateManualTitle", func(t *testing.T) {
		t.Parallel()
		// Deadline check.
		msg := mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("refresh chat title"))
		title, err := generateManualTitle(context.Background(), []database.ChatMessage{msg}, nil, &chattest.FakeModel{
			GenerateObjectFn: func(ctx context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				dl, ok := ctx.Deadline()
				require.True(t, ok)
				require.WithinDuration(t, time.Now().Add(30*time.Second), dl, 2*time.Second)
				require.Len(t, call.Prompt, 2)
				require.Equal(t, "propose_title", call.SchemaName)
				return &fantasy.ObjectResponse{Object: map[string]any{"title": "Refresh title"}}, nil
			},
		}, titleObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries)
		require.NoError(t, err)
		require.Equal(t, "Refresh title", title)

		// Truncates first user input.
		longText := strings.Repeat("a", 1500)
		longMsg := mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText(longText))
		_, err = generateManualTitle(context.Background(), []database.ChatMessage{longMsg}, nil, &chattest.FakeModel{
			GenerateObjectFn: func(_ context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				require.Contains(t, call.Prompt[0].Content[0].(fantasy.TextPart).Text, truncateRunes(longText, 1000))
				require.Equal(t, truncateRunes(longText, 1000), call.Prompt[1].Content[0].(fantasy.TextPart).Text)
				return &fantasy.ObjectResponse{Object: map[string]any{"title": "Refresh title"}}, nil
			},
		}, titleObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries)
		require.NoError(t, err)

		// Empty normalized title errors.
		_, err = generateManualTitle(context.Background(), []database.ChatMessage{msg}, nil, &chattest.FakeModel{
			GenerateObjectFn: func(_ context.Context, _ fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				return &fantasy.ObjectResponse{Object: map[string]any{"title": `""`}, Usage: fantasy.Usage{InputTokens: 11, OutputTokens: 7, TotalTokens: 18}}, nil
			},
		}, titleObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries)
		require.ErrorContains(t, err, "generated title was empty")
	})
}

func TestMaybeGenerateChatTitle(t *testing.T) {
	t.Parallel()

	const userPrompt = "summarize failed workspace build logs"
	fallbackTitle := chatprompt.FallbackTitle(userPrompt)
	newFakeModel := func(before func(), title string, err error) *chattest.FakeModel {
		return &chattest.FakeModel{GenerateObjectFn: func(_ context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
			assert.Equal(t, "propose_title", call.SchemaName)
			if before != nil {
				before()
			}
			if err != nil {
				return nil, err
			}
			return &fantasy.ObjectResponse{Object: map[string]any{"title": title}}, nil
		}}
	}
	run := func(t *testing.T, db database.Store, ps dbpubsub.Pubsub, chat database.Chat, model *chattest.FakeModel) {
		t.Helper()
		msg := mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText(userPrompt))
		msg.ID = 1
		s := &Server{db: db, pubsub: ps, logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), chatLimits: Limits{}.withDefaults()}
		s.maybeGenerateChatTitle(testutil.Context(t, testutil.WaitMedium), chat, []database.ChatMessage{msg}, nil, resolvedModelCall{model: chatprovider.NewModel(model, nil), dbConfig: database.ChatModelConfig{Model: "test-model"}}, s.logger, nil)
	}

	db, _ := dbtestutil.NewDB(t)
	t.Run("WritesGeneratedTitle", func(t *testing.T) {
		t.Parallel()
		for _, title := range []string{"Failed workspace logs", fallbackTitle} {
			t.Run(title, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitMedium)
				owner, chat := seedTitleChat(t, db, fallbackTitle, database.ChatTitleSourceFallback)
				ps := dbpubsub.NewInMemory()
				events := subscribeChatWatchEvents(t, ps, owner.ID)
				run(t, db, ps, chat, newFakeModel(nil, title, nil))
				fetched, err := db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.Equal(t, title, fetched.Title)
				require.Equal(t, database.ChatTitleSourceGenerated, fetched.TitleSource)
				require.True(t, fetched.UpdatedAt.Equal(chat.UpdatedAt))
				ev := testutil.RequireReceive(ctx, t, events)
				require.Equal(t, codersdk.ChatWatchEventKindTitleChange, ev.Kind)
				require.Equal(t, title, ev.Chat.Title)
				require.True(t, ev.Chat.TitleUpdatedAt.After(chat.TitleUpdatedAt))
			})
		}
	})

	t.Run("KeepsCurrentTitleWhenUnwritten", func(t *testing.T) {
		t.Parallel()
		const renamed = "My build investigation"
		for _, tc := range []struct {
			name   string
			rename bool
			err    error
			want   string
			source database.ChatTitleSource
		}{
			{"RenamedDuringCall", true, nil, renamed, database.ChatTitleSourceUser},
			{"ModelFailed", false, xerrors.New("status 400: invalid request"), fallbackTitle, database.ChatTitleSourceFallback},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitMedium)
				_, chat := seedTitleChat(t, db, fallbackTitle, database.ChatTitleSourceFallback)
				var before func()
				if tc.rename {
					before = func() {
						_, err := db.UpdateChatTitleByID(ctx, database.UpdateChatTitleByIDParams{ID: chat.ID, Title: renamed, TitleSource: database.ChatTitleSourceUser})
						assert.NoError(t, err)
					}
				}
				run(t, db, psmock.NewMockPubsub(gomock.NewController(t)), chat, newFakeModel(before, "Generated", tc.err))
				fetched, err := db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.Equal(t, tc.want, fetched.Title)
				require.Equal(t, tc.source, fetched.TitleSource)
			})
		}
	})

	t.Run("AppliesModelConfigReasoningEffort", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		chat, msgs := titleOverrideTestChatAndMessages(t)
		raw, err := json.Marshal(codersdk.ChatModelCallConfig{ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{Default: new("high"), Max: new("max")}})
		require.NoError(t, err)
		model := &chattest.FakeModel{
			ProviderName: fantasyopenai.Name, ModelName: "gpt-4o-mini",
			GenerateObjectFn: func(_ context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				require.Equal(t, titleMaxOutputTokens, *call.MaxOutputTokens)
				opts := call.ProviderOptions[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
				require.Equal(t, fantasyopenai.ReasoningEffortHigh, *opts.ReasoningEffort)
				return &fantasy.ObjectResponse{Object: map[string]any{"title": "Reasoning title"}}, nil
			},
		}
		mockDB := dbmock.NewMockStore(gomock.NewController(t))
		mockDB.EXPECT().UpdateChatTitleByID(gomock.Any(), database.UpdateChatTitleByIDParams{ID: chat.ID, Title: "Reasoning title", TitleSource: database.ChatTitleSourceGenerated}).Return(chatWithGeneratedTitle(chat, "Reasoning title"), nil)
		logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
		s := titleOverrideTestServer(mockDB, logger)
		fm := chatprovider.NewModel(model, nil)
		cfg := database.ChatModelConfig{Model: "gpt-4o-mini", Options: raw}
		cc, err := parseModelConfigOptions(cfg.Options)
		require.NoError(t, err)
		s.maybeGenerateChatTitle(ctx, chat, msgs, nil, resolvedModelCall{model: fm, dbConfig: cfg, providerOptions: chatprovider.ProviderOptionsForCall(fm, cc, nil)}, logger, nil)
	})
}

func TestQuickgenFollowsConfiguredRetries(t *testing.T) {
	t.Parallel()
	limits := Limits{MaxGenerationRetries: 1}
	db, ps := dbtestutil.NewDB(t)

	t.Run("Title", func(t *testing.T) {
		t.Parallel()
		_, chat := seedTitleChat(t, db, chatprompt.FallbackTitle("logs"), database.ChatTitleSourceFallback)
		msg := mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText("logs"))
		msg.ID = 1
		var calls atomic.Int32
		model := &chattest.FakeModel{GenerateObjectFn: func(context.Context, fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
			calls.Add(1)
			return nil, &fantasy.ProviderError{StatusCode: http.StatusTooManyRequests, Message: "rate limited"}
		}}
		s := newInternalTestServer(t, db, ps, withInternalTestServerLimits(limits))
		s.maybeGenerateChatTitle(testutil.Context(t, testutil.WaitMedium), chat, []database.ChatMessage{msg}, nil, resolvedModelCall{model: chatprovider.NewModel(model, nil), dbConfig: database.ChatModelConfig{Model: "test-model"}}, slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), nil)
		require.EqualValues(t, 2, calls.Load())
	})

	t.Run("Summary", func(t *testing.T) {
		t.Parallel()
		user, org := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		prov := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeOpenai}, "test-key")
		cfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: "gpt-4o-mini", AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, OrganizationID: org.ID}, func(p *database.InsertChatModelConfigParams) { p.Enabled = true })
		var reqs atomic.Int32
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(*http.Request) (*http.Response, error) {
			reqs.Add(1)
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`))}, nil
		})}
		s := newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(factory), withInternalTestServerLimits(limits))
		ctx := chatdTestContext(t)
		created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
			OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: cfg.ID, Title: "summary retries", ClientType: database.ChatClientTypeApi,
			InitialMessages: []chatstate.Message{{Role: database.ChatMessageRoleUser, Content: mustMarshalText(t, strings.Repeat("Investigate the failing workspace build. ", 10)), Visibility: database.ChatMessageVisibilityBoth, ModelConfigID: uuid.NullUUID{UUID: cfg.ID, Valid: true}, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, ContentVersion: chatprompt.CurrentContentVersion}},
		})
		require.NoError(t, err)
		s.generateAndStoreChatSummary(ctx, slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), created.Chat)
		require.EqualValues(t, 2, reqs.Load())
		fetched, err := db.GetChatByID(ctx, created.Chat.ID)
		require.NoError(t, err)
		require.False(t, fetched.Summary.Valid)
	})
}

func TestQuickgenNormalizationAndSelection(t *testing.T) {
	t.Parallel()

	require.Contains(t, titleGenerationPrompt, "Keep the title to 2-8 words")
	require.NotContains(t, titleGenerationPrompt, "I am a title generator")

	// selectPreferredConfiguredShortTextModelConfig
	got, ok := selectPreferredConfiguredShortTextModelConfig([]database.GetEnabledChatModelConfigsByOrganizationRow{
		{ChatModelConfig: database.ChatModelConfig{Model: preferredTitleModels[2].model}, Provider: preferredTitleModels[2].provider},
		{ChatModelConfig: database.ChatModelConfig{Model: preferredTitleModels[1].model}, Provider: preferredTitleModels[1].provider},
		{ChatModelConfig: database.ChatModelConfig{Model: "gpt-4.1"}, Provider: "openai"},
	})
	require.True(t, ok)
	require.Equal(t, preferredTitleModels[1].model, got.Model)
	for _, m := range []string{"claude-haiku-4-5-20251001", "Claude-Haiku-4-5-2025-10-01"} {
		got, ok = selectPreferredConfiguredShortTextModelConfig([]database.GetEnabledChatModelConfigsByOrganizationRow{
			{ChatModelConfig: database.ChatModelConfig{Model: "claude-haiku-4-5-preview"}, Provider: "anthropic"},
			{ChatModelConfig: database.ChatModelConfig{Model: m}, Provider: "anthropic"},
		})
		require.True(t, ok)
		require.Equal(t, m, got.Model)
	}
	_, ok = selectPreferredConfiguredShortTextModelConfig([]database.GetEnabledChatModelConfigsByOrganizationRow{{ChatModelConfig: database.ChatModelConfig{Model: "gpt-4.1"}, Provider: "openai"}})
	require.False(t, ok)

	// normalizeTurnStatusLabel
	for _, tc := range []struct {
		in, want string
		ok       bool
	}{
		{"Finished unit tests", "Finished unit tests", true},
		{"Submitted PR", "Submitted PR", true},
		{`"Submitted PR."`, "Submitted PR", true},
		{"Updated v2.1 config", "Updated v2.1 config", true},
		{"Updated workspace proxy routing rules", "Updated workspace proxy routing rules", true},
		{"Agent identified failing tests", "", false},
		{"Agent's findings reviewed", "", false},
		{"I've fixed tests", "", false},
		{"It's still running", "", false},
		{"We're almost done", "", false},
		{"Found agent identified bugs", "", false},
		{"The chat is waiting now", "", false},
		{"Fixed bug\nAdded tests", "", false},
		{"Fixed bug. Added tests", "", false},
		{"Fixed", "", false},
		{"Fixed the bug and added tests", "", false},
	} {
		v, ok := normalizeTurnStatusLabel(tc.in)
		require.Equal(t, tc.ok, ok, tc.in)
		require.Equal(t, tc.want, v, tc.in)
	}

	// normalizeTitleOutput
	for _, tc := range []struct{ in, want string }{
		{` "" `, ""},
		{"\"Fix   pq  duplicate\tkey\"", "Fix pq duplicate key"},
		{"Review risky changes in acme/webapp PR #123", "Review risky changes in acme/webapp PR #123"},
		{"Re-capture Tasks-enabled evidence for the Coder pull request feature flag", "Re-capture Tasks-enabled evidence for the Coder pull request"},
		{strings.Repeat("a", 100), strings.Repeat("a", 80)},
	} {
		require.Equal(t, tc.want, normalizeTitleOutput(tc.in))
	}

	// fallbackTurnStatusLabel
	for status, want := range map[database.ChatStatus]string{
		database.ChatStatusWaiting:        "Finished latest turn",
		database.ChatStatusPaused:         "Finished latest turn",
		database.ChatStatusRequiresAction: "Waiting for user input",
		database.ChatStatusError:          "Hit an error",
		database.ChatStatus("unknown"):    "Updated chat status",
	} {
		require.Equal(t, want, fallbackTurnStatusLabel(status))
	}

	// isTemperatureRejectedError
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{xerrors.New("temperature is deprecated"), false},
		{newTemperatureRejectedError(), true},
		{xerrors.Errorf("wrap: %w", newTemperatureRejectedError()), true},
		{&fantasy.ProviderError{Title: "bad request", Message: "failed", StatusCode: http.StatusBadRequest, ResponseBody: []byte(`{"error":{"message":"Unsupported parameter: 'temperature'"}}`)}, true},
		{&fantasy.ProviderError{Title: "bad request", Message: "JSON schema is invalid", StatusCode: http.StatusBadRequest}, false},
		{&fantasy.ProviderError{Title: "internal", Message: "temperature processing failed", StatusCode: http.StatusInternalServerError}, false},
	} {
		require.Equal(t, tc.want, isTemperatureRejectedError(tc.err))
	}
}

func TestGenerateStructuredQuickgen(t *testing.T) {
	t.Parallel()

	t.Run("OpenAICompatRequiredToolChoice", func(t *testing.T) {
		t.Parallel()
		srv, reqs := newOpenAICompatStructuredOutputServer(t, "propose_title", `{"title":"Failed workspace logs"}`)
		title, _, err := generateStructuredTitleWithUsage(t.Context(), openAICompatTestModel(t, srv.URL).LanguageModel(), titleObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries, titleGenerationPrompt, "logs")
		require.NoError(t, err)
		require.Equal(t, "Failed workspace logs", title)
		body := testutil.TryReceive(t.Context(), t, reqs)
		require.Equal(t, "required", body["tool_choice"])
		require.Equal(t, quickgenTemperature, body["temperature"])

		srvL, reqsL := newOpenAICompatStructuredOutputServer(t, "propose_turn_status_label", `{"label":"Submitted PR"}`)
		label, err := generateStructuredTurnStatusLabel(t.Context(), openAICompatTestModel(t, srvL.URL).LanguageModel(), turnStatusLabelObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries, turnStatusLabelPrompt, "done")
		require.NoError(t, err)
		require.Equal(t, "Submitted PR", label)
		bodyL := testutil.TryReceive(t.Context(), t, reqsL)
		require.Equal(t, "required", bodyL["tool_choice"])
		require.Equal(t, quickgenTemperature, bodyL["temperature"])
	})

	t.Run("ParamRejectionFallbackAndCache", func(t *testing.T) {
		t.Parallel()
		type reqRec struct{ toolMode, temp bool }
		var recs []reqRec
		lm := &chattest.FakeModel{
			GenerateObjectFn: func(_ context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				recs = append(recs, reqRec{true, call.Temperature != nil})
				return nil, &fantasy.ProviderError{Title: "bad request", Message: `tool_choice: type "tool" and "any" are not supported for this model.`, StatusCode: http.StatusBadRequest}
			},
			GenerateFn: func(_ context.Context, call fantasy.Call) (*fantasy.Response, error) {
				recs = append(recs, reqRec{false, call.Temperature != nil})
				if call.Temperature != nil {
					return nil, newTemperatureRejectedError()
				}
				return &fantasy.Response{Content: fantasy.ResponseContent{fantasy.TextContent{Text: `{"title":"Failed workspace logs"}`}}}, nil
			},
		}
		clock := quartz.NewMock(t)
		srv := &Server{clock: clock}
		provID := uuid.New()
		runJob := func(pid uuid.UUID) []reqRec {
			recs = nil
			title, _, err := generateStructuredTitleWithUsage(t.Context(), newQuickgenParamTestModel(srv, pid, lm), titleObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries, titleGenerationPrompt, "logs")
			require.NoError(t, err)
			require.Equal(t, "Failed workspace logs", title)
			return recs
		}
		learning := []reqRec{{true, true}, {false, true}, {false, false}}
		require.Equal(t, learning, runJob(provID))
		require.Equal(t, []reqRec{{}}, runJob(provID))
		require.Equal(t, learning, runJob(uuid.New()))
		clock.Advance(quickgenParamRejectionTTL).MustWait(t.Context())
		require.Equal(t, learning, runJob(provID))

		// Drops rejected temperature on status label too.
		var sawTemp []bool
		mLabel := newQuickgenParamTestModel(&Server{clock: quartz.NewMock(t)}, uuid.New(), &chattest.FakeModel{
			GenerateObjectFn: func(_ context.Context, call fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				sawTemp = append(sawTemp, call.Temperature != nil)
				if call.Temperature != nil {
					return nil, newTemperatureRejectedError()
				}
				return &fantasy.ObjectResponse{Object: map[string]any{"label": "Submitted PR"}}, nil
			},
		})
		label, err := generateStructuredTurnStatusLabel(t.Context(), mLabel, turnStatusLabelObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries, turnStatusLabelPrompt, "done")
		require.NoError(t, err)
		require.Equal(t, "Submitted PR", label)
		require.Equal(t, []bool{true, false}, sawTemp)
	})

	t.Run("TruncationAndLabelErrors", func(t *testing.T) {
		t.Parallel()
		title, _, err := generateStructuredTitleWithUsage(t.Context(), &chattest.FakeModel{
			GenerateObjectFn: func(_ context.Context, _ fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				return &fantasy.ObjectResponse{Object: map[string]any{"title": "Re-capture Tasks-enabled evidence for the Coder pull request feature flag"}}, nil
			},
		}, titleObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries, titleGenerationPrompt, "re-capture")
		require.NoError(t, err)
		require.Equal(t, "Re-capture Tasks-enabled evidence for the Coder pull request", title)

		var calls int
		_, err = generateStructuredTurnStatusLabel(t.Context(), &chattest.FakeModel{
			GenerateObjectFn: func(_ context.Context, _ fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				calls++
				return nil, &fantasy.ProviderError{Title: "bad request", Message: "JSON schema is invalid", StatusCode: http.StatusBadRequest}
			},
		}, turnStatusLabelObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries, turnStatusLabelPrompt, "done")
		require.ErrorContains(t, err, "JSON schema is invalid")
		require.Equal(t, 1, calls)

		_, err = generateStructuredTurnStatusLabel(t.Context(), &chattest.FakeModel{
			GenerateObjectFn: func(_ context.Context, _ fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
				return &fantasy.ObjectResponse{Object: map[string]any{"label": "Agent identified failing tests"}}, nil
			},
		}, turnStatusLabelObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries, turnStatusLabelPrompt, "done")
		require.ErrorContains(t, err, "generated turn status label was invalid")

		_, err = generateStructuredTurnStatusLabel(t.Context(), &chattest.FakeModel{}, turnStatusLabelObjectCall(resolvedModelCall{}), codersdk.DefaultChatMaxGenerationRetries, turnStatusLabelPrompt, "  ")
		require.ErrorContains(t, err, "turn status label input was empty")
	})

	t.Run("KeepBudgetThinkingOff", func(t *testing.T) {
		t.Parallel()
		reqs := make(chan *chattest.AnthropicRequest, 32)
		srvURL := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			reqs <- req
			return chattest.AnthropicResponse{Error: &chattest.ErrorResponse{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "captured"}}
		})
		client, err := fantasyanthropic.New(fantasyanthropic.WithAPIKey("test-key"), fantasyanthropic.WithBaseURL(srvURL))
		require.NoError(t, err)
		model, err := client.LanguageModel(t.Context(), "claude-haiku-4-5")
		require.NoError(t, err)
		for _, newCall := range []func(resolvedModelCall) fantasy.ObjectCall{titleObjectCall, summaryObjectCall, turnStatusLabelObjectCall} {
			for _, effort := range []fantasyanthropic.Effort{fantasyanthropic.EffortMinimal, fantasyanthropic.EffortLow, fantasyanthropic.EffortMedium, fantasyanthropic.EffortHigh, fantasyanthropic.EffortXHigh, fantasyanthropic.EffortMax} {
				call := newCall(resolvedModelCall{providerOptions: fantasy.ProviderOptions{fantasyanthropic.Name: &fantasyanthropic.ProviderOptions{Effort: &effort}}})
				call.Prompt = fantasy.Prompt{fantasy.NewUserMessage("fix bug")}
				_, err = object.Generate[generatedTitle](t.Context(), model, call)
				require.Error(t, err)
				require.Empty(t, testutil.RequireReceive(t.Context(), t, reqs).Thinking)
			}
		}
	})
}

func TestQuickgenDebugRun(t *testing.T) {
	t.Parallel()

	const prompt = "fix the flaky heartbeat test"
	chat := database.Chat{ID: uuid.New(), OwnerID: uuid.New(), Title: "Fix the flaky heartbeat test", TitleSource: database.ChatTitleSourceFallback}
	hidden := mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityModel, codersdk.ChatMessageText("model context"))
	hidden.ID = 3
	user := mustChatMessage(t, database.ChatMessageRoleUser, database.ChatMessageVisibilityBoth, codersdk.ChatMessageText(prompt))
	user.ID = 5
	tip := hidden
	tip.ID = 8
	msgs := []database.ChatMessage{hidden, user, tip}

	for _, gen := range []struct {
		name, provider, model, label string
		kind                         chatdebug.RunKind
		trigger, tip                 int64
		obj                          map[string]any
		run                          func(context.Context, *testing.T, *dbmock.MockStore, *chatdebug.Service, resolvedModelCall) bool
	}{
		{"TitleGeneration", string(database.AIProviderTypeOpenaiCompat), "configured-model", prompt, chatdebug.KindTitleGeneration, user.ID, tip.ID, map[string]any{"title": "Flaky heartbeat test"},
			func(ctx context.Context, t *testing.T, db *dbmock.MockStore, svc *chatdebug.Service, r resolvedModelCall) bool {
				db.EXPECT().UpdateChatTitleByID(gomock.Any(), gomock.Any()).Return(chatWithGeneratedTitle(chat, "Flaky heartbeat test"), nil).AnyTimes()
				logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
				s := titleOverrideTestServer(db, logger)
				ev := subscribeChatWatchEvents(t, s.pubsub, chat.OwnerID)
				s.maybeGenerateChatTitle(ctx, chat, msgs, nil, r, logger, svc)
				return len(ev) == 1
			}},
		{"TurnStatusLabel", "resolved-provider", "resolved-model", "Turn status label", chatdebug.KindQuickgen, 21, 34, map[string]any{"label": "Fixed flaky test"},
			func(ctx context.Context, t *testing.T, _ *dbmock.MockStore, svc *chatdebug.Service, r resolvedModelCall) bool {
				return generateTurnStatusLabel(ctx, chat, database.ChatStatusWaiting, "All tests pass.", r, codersdk.DefaultChatMaxGenerationRetries, slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), svc, 21, 34) != ""
			}},
	} {
		for _, out := range []struct {
			name            string
			createErr, mErr error
			wantStatus      chatdebug.Status
		}{
			{"Completed", nil, nil, chatdebug.StatusCompleted},
			{"ModelFails", nil, xerrors.New("model failed"), chatdebug.StatusError},
			{"CreateFails", xerrors.New("insert failed"), nil, ""},
		} {
			t.Run(gen.name+"/"+out.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				db := dbmock.NewMockStore(gomock.NewController(t))
				svc := chatdebug.NewService(db, testutil.Logger(t), nil, chatdebug.WithAlwaysEnable(true))
				runID := uuid.New()
				db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
					p.StartedAt, p.UpdatedAt = sql.NullTime{}, sql.NullTime{}
					require.Equal(t, database.InsertChatDebugRunParams{
						ChatID: chat.ID, TriggerMessageID: sql.NullInt64{Int64: gen.trigger, Valid: true}, HistoryTipMessageID: sql.NullInt64{Int64: gen.tip, Valid: true},
						Kind: string(gen.kind), Status: string(chatdebug.StatusInProgress), Provider: sql.NullString{String: gen.provider, Valid: true}, Model: sql.NullString{String: gen.model, Valid: true},
						Summary: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"first_message":"` + gen.label + `"}`), Valid: true},
					}, p)
					if out.createErr != nil {
						return database.ChatDebugRun{}, out.createErr
					}
					return database.ChatDebugRun{ID: runID, ChatID: p.ChatID, TriggerMessageID: p.TriggerMessageID, HistoryTipMessageID: p.HistoryTipMessageID, Kind: p.Kind, Status: p.Status, Provider: p.Provider, Model: p.Model}, nil
				}).Times(1)
				if out.createErr == nil {
					db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return(nil, nil).Times(1)
					db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
						require.Equal(t, sql.NullString{String: string(out.wantStatus), Valid: true}, p.Status)
						return database.ChatDebugRun{ID: runID, ChatID: chat.ID}, nil
					}).Times(1)
				}
				var runs []*chatdebug.RunContext
				m := &chattest.FakeModel{GenerateObjectFn: func(ctx context.Context, _ fantasy.ObjectCall) (*fantasy.ObjectResponse, error) {
					if r, ok := chatdebug.RunFromContext(ctx); ok {
						runs = append(runs, r)
					}
					if out.mErr != nil {
						return nil, out.mErr
					}
					return &fantasy.ObjectResponse{Object: gen.obj}, nil
				}}
				resolved := resolvedModelCall{
					model: chatprovider.NewModel(m, nil), dbConfig: database.ChatModelConfig{ID: uuid.New(), Model: "configured-model"},
					resolvedProvider: "resolved-provider", resolvedModel: "resolved-model",
					route: aiGatewayModelRoute{Provider: database.AIProviderSummary{Type: database.AIProviderTypeOpenaiCompat}},
				}
				require.Equal(t, out.mErr == nil, gen.run(ctx, t, db, svc, resolved))
				if out.createErr != nil {
					require.Empty(t, runs)
					return
				}
				require.NotEmpty(t, runs)
				require.Equal(t, chatdebug.RunContext{RunID: runID, ChatID: chat.ID, TriggerMessageID: gen.trigger, HistoryTipMessageID: gen.tip, Provider: gen.provider, Model: gen.model}, *runs[0])
			})
		}
	}

	t.Run("PrepareManualTitleDebugRunCreateFailure", func(t *testing.T) {
		t.Parallel()
		db := dbmock.NewMockStore(gomock.NewController(t))
		db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).Return(database.ChatDebugRun{}, xerrors.New("insert failed")).Times(1)
		ctx, finish := prepareManualTitleDebugRun(testutil.Context(t, testutil.WaitLong), chatdebug.NewService(db, testutil.Logger(t), nil), database.Chat{ID: uuid.New()}, resolvedModelCall{}, nil)
		_, ok := chatdebug.RunFromContext(ctx)
		require.False(t, ok)
		finish(nil)
	})
}

func seedTitleChat(t *testing.T, db database.Store, title string, source database.ChatTitleSource) (database.User, database.Chat) {
	t.Helper()
	owner, org := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: owner.ID, OrganizationID: org.ID})
	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI", APIKey: "test-key", Enabled: true, CentralApiKeyEnabled: true})
	cfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: "test-model"})
	return owner, dbgen.Chat(t, db, database.Chat{
		OrganizationID: org.ID, OwnerID: owner.ID, LastModelConfigID: cfg.ID,
		Title: title, TitleSource: source, Status: database.ChatStatusWaiting, ClientType: database.ChatClientTypeUi,
	})
}

func subscribeChatWatchEvents(t *testing.T, ps dbpubsub.Pubsub, ownerID uuid.UUID) <-chan codersdk.ChatWatchEvent {
	t.Helper()
	events := make(chan codersdk.ChatWatchEvent, 8)
	cancel, err := ps.SubscribeWithErr(coderdpubsub.ChatWatchEventChannel(ownerID), coderdpubsub.HandleChatWatchEvent(func(_ context.Context, ev codersdk.ChatWatchEvent, err error) {
		assert.NoError(t, err)
		events <- ev
	}))
	require.NoError(t, err)
	t.Cleanup(cancel)
	return events
}

func newTemperatureRejectedError() *fantasy.ProviderError {
	return &fantasy.ProviderError{
		Title: "bad request", StatusCode: http.StatusBadRequest,
		Message: `POST "http://coder-aibridge/v1/messages": 400 Bad Request {"error":{"message":"` + "`temperature`" + ` is deprecated for this model.","type":"invalid_request_error"},"request_id":"","type":"error"}`,
	}
}

func newQuickgenParamTestModel(server *Server, providerID uuid.UUID, lm *chattest.FakeModel) fantasy.LanguageModel {
	lm.ProviderName = fantasyanthropic.Name
	lm.ModelName = "claude-opus-5-5"
	return server.withQuickgenParamFallback(chatprovider.NewModel(lm, nil), providerID).LanguageModel()
}

func newOpenAICompatStructuredOutputServer(t *testing.T, toolName, arguments string) (*httptest.Server, <-chan map[string]any) {
	t.Helper()
	reqs := make(chan map[string]any, 10)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		reqs <- body
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-structured-output", "object": "chat.completion", "created": time.Now().Unix(), "model": "anthropic/claude-4-5-sonnet",
			"choices": []map[string]any{{"index": 0, "finish_reason": "tool_calls", "message": map[string]any{"role": "assistant", "content": "", "tool_calls": []map[string]any{{"id": "call_1", "type": "function", "function": map[string]any{"name": toolName, "arguments": arguments}}}}}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
		})
	}))
	t.Cleanup(srv.Close)
	return srv, reqs
}

func openAICompatTestModel(t *testing.T, baseURL string) chatprovider.Model {
	t.Helper()
	m, err := chatprovider.ModelFromConfig(fantasyopenaicompat.Name, "anthropic/claude-4-5-sonnet", chatprovider.ProviderAPIKeys{
		ByProvider: map[string]string{fantasyopenaicompat.Name: "test-key"}, BaseURLByProvider: map[string]string{fantasyopenaicompat.Name: baseURL},
	}, chatprovider.UserAgent(), nil, nil, nil)
	require.NoError(t, err)
	return m
}

func mustChatMessage(t *testing.T, role database.ChatMessageRole, vis database.ChatMessageVisibility, parts ...codersdk.ChatMessagePart) database.ChatMessage {
	t.Helper()
	content, err := json.Marshal(parts)
	require.NoError(t, err)
	return database.ChatMessage{Role: role, Visibility: vis, Content: pqtype.NullRawMessage{RawMessage: content, Valid: len(content) > 0}, ContentVersion: chatprompt.CurrentContentVersion}
}
