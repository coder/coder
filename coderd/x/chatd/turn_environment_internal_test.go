package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"testing"

	"charm.land/fantasy"
	fantasyanthropic "charm.land/fantasy/providers/anthropic"
	fantasyopenai "charm.land/fantasy/providers/openai"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"
	"google.golang.org/protobuf/encoding/protojson"

	"cdr.dev/slog/v3/sloggers/slogtest"
	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatopenai"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/coderd/x/previewhost"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/safedial"
)

func mustMarshalText(t *testing.T, parts ...string) pqtype.NullRawMessage {
	t.Helper()
	messageParts := make([]codersdk.ChatMessagePart, 0, len(parts))
	for _, p := range parts {
		messageParts = append(messageParts, codersdk.ChatMessageText(p))
	}
	content, err := chatprompt.MarshalParts(messageParts)
	require.NoError(t, err)
	return content
}

func textMessage(t *testing.T, id int64, role database.ChatMessageRole, parts ...string) database.ChatMessage {
	t.Helper()
	return database.ChatMessage{
		ID:             id,
		Role:           role,
		Content:        mustMarshalText(t, parts...),
		ContentVersion: chatprompt.CurrentContentVersion,
	}
}

func seedTurnEnvOrgAndModel(
	t *testing.T,
	db database.Store,
	providerType database.AIProviderType,
	settings sql.NullString,
	model string,
	options json.RawMessage,
) (database.User, database.Organization, database.ChatModelConfig) {
	t.Helper()
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: providerType, Settings: settings}, "test-key")
	cfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model:          model,
		Options:        options,
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: org.ID,
	}, func(p *database.InsertChatModelConfigParams) { p.Enabled = true })
	return user, org, cfg
}

func turnEnvMsg(userID, modelID uuid.UUID, role database.ChatMessageRole, content pqtype.NullRawMessage) chatstate.Message {
	return chatstate.Message{
		Role:           role,
		Content:        content,
		Visibility:     database.ChatMessageVisibilityBoth,
		ModelConfigID:  uuid.NullUUID{UUID: modelID, Valid: true},
		CreatedBy:      uuid.NullUUID{UUID: userID, Valid: true},
		ContentVersion: chatprompt.CurrentContentVersion,
	}
}

func TestLatestAssistantText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		msgs []database.ChatMessage
		want string
	}{
		{
			name: "ReturnsMostRecentAssistantMessage",
			msgs: []database.ChatMessage{
				textMessage(t, 1, database.ChatMessageRoleUser, "hi"),
				textMessage(t, 2, database.ChatMessageRoleAssistant, "first answer"),
				textMessage(t, 3, database.ChatMessageRoleTool, "tool result"),
				textMessage(t, 4, database.ChatMessageRoleAssistant, "  final answer  "),
			},
			want: "final answer",
		},
		{name: "ConcatenatesTextParts", msgs: []database.ChatMessage{textMessage(t, 1, database.ChatMessageRoleAssistant, "foo", "bar")}, want: "foobar"},
		{name: "NoAssistantMessage", msgs: []database.ChatMessage{textMessage(t, 1, database.ChatMessageRoleUser, "hi"), textMessage(t, 2, database.ChatMessageRoleTool, "tool result")}},
		{name: "EmptyAssistantText", msgs: []database.ChatMessage{textMessage(t, 1, database.ChatMessageRoleAssistant, "   ")}},
		{name: "EmptyHistory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, latestAssistantText(tc.msgs))
		})
	}
}

func TestBuildTurnEnvironmentSplitsPendingUserRowsFromCompactionPrompt(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	modelConfigRaw, err := json.Marshal(codersdk.ChatModelCallConfig{
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			OpenAI: &codersdk.ChatModelOpenAIProviderOptions{User: new("turn-options-sentinel")},
		},
		ReasoningEffort: &codersdk.ChatModelReasoningEffortConfig{
			Default: new(codersdk.ChatModelReasoningEffortLow),
			Max:     new(codersdk.ChatModelReasoningEffortMedium),
		},
	})
	require.NoError(t, err)
	user, org, modelConfig := seedTurnEnvOrgAndModel(t, db, database.AIProviderTypeOpenai, sql.NullString{}, "gpt-4o-mini", modelConfigRaw)

	unanswered := turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, mustMarshalText(t, "unanswered"))
	unanswered.ReasoningEffort = database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortHigh, Valid: true}
	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelConfig.ID,
		Title: "pending user rows", ClientType: database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{
			turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, mustMarshalText(t, "first")),
			turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleAssistant, mustMarshalText(t, "answered")),
			unanswered,
		},
	})
	require.NoError(t, err)

	server := newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{}))
	env, err := server.buildTurnEnvironment(ctx, generationPrepareInput{Chat: created.Chat, Messages: created.InitialMessages})
	require.NoError(t, err)
	t.Cleanup(env.Close)

	require.Len(t, env.Compaction.PendingUserRows, 1)
	require.Equal(t, created.InitialMessages[2].ID, env.Compaction.PendingUserRows[0].ID)
	require.Equal(t, fantasy.MessageRoleUser, env.Prompt[len(env.Prompt)-1].Role)
	require.Equal(t, env.Prompt[:len(env.Prompt)-1], env.Compaction.Options.Messages)

	providerOptions, ok := env.CallTemplate.ProviderOptions[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
	require.True(t, ok, "%T", env.CallTemplate.ProviderOptions[fantasyopenai.Name])
	require.Equal(t, new(fantasyopenai.ReasoningEffortMedium), providerOptions.ReasoningEffort)
	require.Equal(t, new("turn-options-sentinel"), providerOptions.User)
	require.Equal(t, new(defaultChatMaxOutputTokens), env.CallTemplate.MaxOutputTokens)
	require.NotNil(t, env.Compaction.Options.ToolDefinitions)
	require.Equal(t, chatloop.BuildToolDefinitions(env.Tools, env.ActiveTools, env.ProviderTools), env.Compaction.Options.ToolDefinitions)
	wantSummaryCall := env.CallTemplate
	wantSummaryCall.ToolChoice = new(fantasy.ToolChoiceNone)
	require.Equal(t, wantSummaryCall, env.Compaction.Options.SummaryCall)
}

func TestBuildTurnEnvironmentReplacesUnsupportedMedia(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)

	for _, tc := range []struct {
		name      string
		provider  database.AIProviderType
		model     string
		mediaType string
	}{
		// Anthropic is native; Google shares OpenAI-compat (accepts GIF) so only the configured provider rejects it.
		{name: "AnthropicAudio", provider: database.AIProviderTypeAnthropic, model: "claude-sonnet-4-5", mediaType: "audio/mpeg"},
		{name: "GoogleGIF", provider: database.AIProviderTypeGoogle, model: "gemini-2.5-flash", mediaType: "image/gif"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := chatdTestContext(t)
			user, org, modelConfig := seedTurnEnvOrgAndModel(t, db, tc.provider, sql.NullString{}, tc.model, nil)

			const toolCallID = "call-media-1"
			mediaResult, err := json.Marshal(map[string]string{"data": "AAAA", "mime_type": tc.mediaType, "text": "Tool output"})
			require.NoError(t, err)
			assistantContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageToolCall(toolCallID, "media__render", json.RawMessage(`{}`))})
			require.NoError(t, err)
			toolContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageToolResult(toolCallID, "media__render", mediaResult, false, true)})
			require.NoError(t, err)
			file, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
				OwnerID: user.ID, OrganizationID: org.ID, Name: "attachment", Mimetype: tc.mediaType, Data: []byte("data"),
			})
			require.NoError(t, err)
			pendingContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
				codersdk.ChatMessageText("what did it show?"),
				codersdk.ChatMessageFile(file.ID, tc.mediaType, file.Name),
			})
			require.NoError(t, err)
			created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
				OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelConfig.ID,
				Title: "tool media after provider switch", ClientType: database.ChatClientTypeApi,
				InitialMessages: []chatstate.Message{
					turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, mustMarshalText(t, "render media")),
					turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleAssistant, assistantContent),
					turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleTool, toolContent),
					turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, pendingContent),
				},
			})
			require.NoError(t, err)

			server := newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{}))
			prepared, err := server.buildTurnEnvironment(ctx, generationPrepareInput{Chat: created.Chat, Messages: created.InitialMessages})
			require.NoError(t, err)
			t.Cleanup(prepared.Close)

			var sawToolResult, sawAttachmentNote bool
			for _, msg := range prepared.Prompt {
				for _, part := range msg.Content {
					switch typed := part.(type) {
					case fantasy.ToolResultPart:
						if typed.ToolCallID == toolCallID {
							sawToolResult = true
							text, ok := typed.Output.(fantasy.ToolResultOutputContentText)
							require.True(t, ok, "expected text output, got %T", typed.Output)
							require.Equal(t, "The tool returned "+tc.mediaType+" content, which cannot be displayed.\n\nTool output", text.Text)
						}
					case fantasy.FilePart:
						t.Fatalf("unsupported %s attachment reached the prompt", typed.MediaType)
					case fantasy.TextPart:
						if typed.Text == `[Attachment "attachment" (`+tc.mediaType+`) omitted: not supported by this model]` {
							sawAttachmentNote = true
						}
					}
				}
			}
			require.True(t, sawToolResult, "tool result missing from prompt")
			require.True(t, sawAttachmentNote, "attachment note missing from prompt")
		})
	}
}

func TestBuildTurnEnvironmentComputerUseRunsOnChatModel(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	bedrockUS := codersdk.AIProviderSettings{Bedrock: &codersdk.AIProviderBedrockSettings{Region: "us-east-1"}}

	tests := []struct {
		name            string
		providerType    database.AIProviderType
		settings        codersdk.AIProviderSettings
		model           string
		useResponsesAPI *bool
		wantProvider    codersdk.ChatComputerUseProvider
		wantToolVersion fantasyanthropic.ComputerUseToolVersion
		wantErr         string
	}{
		{name: "Anthropic", providerType: database.AIProviderTypeAnthropic, model: "claude-opus-5", wantProvider: codersdk.ChatComputerUseProviderAnthropic, wantToolVersion: fantasyanthropic.ComputerUseToolset20260801},
		{name: "AnthropicComputer20251124", providerType: database.AIProviderTypeAnthropic, model: "claude-opus-4-6", wantProvider: codersdk.ChatComputerUseProviderAnthropic, wantToolVersion: fantasyanthropic.ComputerUse20251124},
		{name: "AnthropicUnknownModel", providerType: database.AIProviderTypeAnthropic, model: "company-default-model", wantProvider: codersdk.ChatComputerUseProviderAnthropic, wantToolVersion: fantasyanthropic.ComputerUse20251124},
		{
			name: "ClaudePlatformAWS", providerType: database.AIProviderTypeAnthropic,
			settings: codersdk.AIProviderSettings{ClaudePlatformAWS: &codersdk.AIProviderClaudePlatformAWSSettings{Region: "us-east-2", WorkspaceID: "wrkspc_test"}},
			model:    "claude-opus-5-5", wantProvider: codersdk.ChatComputerUseProviderAnthropic, wantToolVersion: fantasyanthropic.ComputerUseToolset20260801,
		},
		{name: "AnthropicBedrock", providerType: database.AIProviderTypeAnthropic, settings: bedrockUS, model: "us.anthropic.claude-opus-5-5", wantProvider: codersdk.ChatComputerUseProviderAnthropic, wantToolVersion: fantasyanthropic.ComputerUseToolset20260801},
		{name: "BedrockClaude", providerType: database.AIProviderTypeBedrock, settings: bedrockUS, model: "us.anthropic.claude-opus-5-5", wantProvider: codersdk.ChatComputerUseProviderAnthropic, wantToolVersion: fantasyanthropic.ComputerUseToolset20260801},
		{name: "BedrockClaudeComputer20250124", providerType: database.AIProviderTypeBedrock, settings: bedrockUS, model: "anthropic.claude-haiku-4-5-20251001-v1:0", wantProvider: codersdk.ChatComputerUseProviderAnthropic, wantToolVersion: fantasyanthropic.ComputerUse20250124},
		{name: "BedrockNonClaude", providerType: database.AIProviderTypeBedrock, settings: bedrockUS, model: "openai.gpt-5.4", wantErr: "computer use requires " + chatprovider.ComputerUseModelRequirement},
		{name: "OpenAI", providerType: database.AIProviderTypeOpenai, model: "custom-openai-model", wantProvider: codersdk.ChatComputerUseProviderOpenAI},
		{name: "OpenAICompat", providerType: database.AIProviderTypeOpenaiCompat, model: "custom-openai-compat-model", wantProvider: codersdk.ChatComputerUseProviderOpenAICompat},
		{name: "OpenAIResponsesDisabled", providerType: database.AIProviderTypeOpenai, model: "gpt-4o-mini", useResponsesAPI: ptr.Ref(false), wantErr: "disables the OpenAI Responses API, which computer use requires"},
		{name: "UnsupportedProvider", providerType: database.AIProviderTypeOpenrouter, model: "openai/gpt-4o-mini", wantErr: "computer use requires " + chatprovider.ComputerUseModelRequirement},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := chatdTestContext(t)
			var settings sql.NullString
			if !tt.settings.IsZero() {
				raw, err := json.Marshal(tt.settings)
				require.NoError(t, err)
				settings = sql.NullString{String: string(raw), Valid: true}
			}
			var callConfig codersdk.ChatModelCallConfig
			if tt.useResponsesAPI != nil {
				callConfig.OpenAIConfig = &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: tt.useResponsesAPI}
			}
			modelConfigRaw, err := json.Marshal(callConfig)
			require.NoError(t, err)
			user, org, modelConfig := seedTurnEnvOrgAndModel(t, db, tt.providerType, settings, tt.model, modelConfigRaw)

			const attachmentText = "text attachment body"
			file, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
				OwnerID: user.ID, OrganizationID: org.ID, Name: "notes.txt", Mimetype: "text/plain", Data: []byte(attachmentText),
			})
			require.NoError(t, err)
			content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
				codersdk.ChatMessageText("hello"),
				codersdk.ChatMessageFile(file.ID, "text/plain", "notes.txt"),
			})
			require.NoError(t, err)

			created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
				OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelConfig.ID,
				Title: "computer use model", ClientType: database.ChatClientTypeApi,
				Mode:            database.NullChatMode{ChatMode: database.ChatModeComputerUse, Valid: true},
				InitialMessages: []chatstate.Message{turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, content)},
			})
			require.NoError(t, err)

			server := newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{}))
			prepared, err := server.buildTurnEnvironment(ctx, generationPrepareInput{Chat: created.Chat, Messages: created.InitialMessages})
			if tt.wantErr != "" {
				require.ErrorContains(t, err, tt.wantErr)
				return
			}
			require.NoError(t, err)
			t.Cleanup(prepared.Close)

			require.Equal(t, modelConfig.ID, prepared.ModelConfigID)
			require.Equal(t, tt.model, prepared.Model.ModelID())
			geometry := chattool.DefaultComputerUseDesktopGeometry(tt.wantProvider)
			wantTool, err := chattool.ComputerUseProviderTool(tt.wantProvider, tt.wantToolVersion, geometry.DeclaredWidth, geometry.DeclaredHeight)
			require.NoError(t, err)
			require.Len(t, prepared.ProviderTools, 1)
			require.Equal(t, wantTool, prepared.ProviderTools[0].Definition)

			if tt.wantProvider != codersdk.ChatComputerUseProviderOpenAI {
				return
			}
			require.Equal(t, chatopenai.TransportResponses, prepared.Model.Transport())
			_, ok := prepared.CallTemplate.ProviderOptions[fantasyopenai.Name].(*fantasyopenai.ResponsesProviderOptions)
			require.True(t, ok, "%T", prepared.CallTemplate.ProviderOptions[fantasyopenai.Name])
			var sawInlinedText bool
			for _, message := range prepared.Prompt {
				for _, part := range message.Content {
					if filePart, isFile := part.(fantasy.FilePart); isFile {
						t.Fatalf("text attachment survived as FilePart %q", filePart.Filename)
					}
					if textPart, isText := part.(fantasy.TextPart); isText && strings.Contains(textPart.Text, attachmentText) {
						sawInlinedText = true
					}
				}
			}
			require.True(t, sawInlinedText, "attachment was not inlined as text")
		})
	}
}

func TestBuildTurnEnvironmentMemory(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)

	for _, tt := range []struct {
		name            string
		project         bool
		subagent        bool
		wantMemoryBlock bool
		wantMemoryTools bool
		intro           string
	}{
		{name: "Project", project: true, wantMemoryBlock: true, wantMemoryTools: true, intro: `project "platform"`},
		{name: "NoProject"},
		{name: "Subagent", subagent: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := chatdTestContext(t)
			user, org, modelConfig := seedTurnEnvOrgAndModel(t, db, database.AIProviderTypeOpenai, sql.NullString{}, "gpt-4o-mini", nil)

			var projectID, parentChatID, rootChatID uuid.NullUUID
			if tt.project {
				project := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: user.ID, Name: "platform"})
				projectID = uuid.NullUUID{UUID: project.ID, Valid: true}
				dbgen.ChatProjectMemory(t, db, database.ChatProjectMemory{ProjectID: project.ID, OrganizationID: org.ID, CreatedBy: user.ID, Name: "release_notes", Description: "Durable release process", Body: "Run the release checklist."})
				_, err := db.UpsertChatProjectInstructions(ctx, database.UpsertChatProjectInstructionsParams{ProjectID: project.ID, UpdatedBy: user.ID, Instructions: "Ship on Tuesdays."})
				require.NoError(t, err)
			}
			if tt.subagent {
				parent := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelConfig.ID})
				parentChatID = uuid.NullUUID{UUID: parent.ID, Valid: true}
				rootChatID = parentChatID
			}
			created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
				OrganizationID: org.ID, OwnerID: user.ID, ProjectID: projectID, ParentChatID: parentChatID, RootChatID: rootChatID,
				LastModelConfigID: modelConfig.ID, Title: "memory preparation", ClientType: database.ChatClientTypeApi,
				InitialMessages: []chatstate.Message{turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, mustMarshalText(t, "inspect the release process"))},
			})
			require.NoError(t, err)

			server := newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{}))
			prepared, err := server.buildTurnEnvironment(ctx, generationPrepareInput{Chat: created.Chat, Messages: created.InitialMessages})
			require.NoError(t, err)
			t.Cleanup(prepared.Close)

			gotSystemPrompt := systemPromptText(t, prepared.Prompt)
			require.Equal(t, tt.wantMemoryBlock, strings.Contains(gotSystemPrompt, "<memory>"))
			require.Equal(t, tt.project, strings.Contains(gotSystemPrompt, "Ship on Tuesdays."))
			require.NotContains(t, gotSystemPrompt, "- release_notes: Durable release process")
			if tt.wantMemoryBlock {
				require.Contains(t, gotSystemPrompt, tt.intro)
			}

			toolDescriptions := make(map[string]string, len(prepared.Tools))
			for _, tool := range prepared.Tools {
				toolDescriptions[tool.Info().Name] = tool.Info().Description
			}
			for _, name := range []string{chattool.ReadMemoryToolName, chattool.SaveMemoryToolName, chattool.DeleteMemoryToolName, chattool.ConsolidateMemoryToolName} {
				description, ok := toolDescriptions[name]
				require.Equal(t, tt.wantMemoryTools, ok, name)
				require.NotContains(t, description, "release_notes", name)
			}
		})
	}
}

type workspaceLookupErrorStore struct {
	database.Store
	workspaceID uuid.UUID
	err         error
}

func (s *workspaceLookupErrorStore) GetWorkspaceByID(ctx context.Context, id uuid.UUID) (database.Workspace, error) {
	if id == s.workspaceID {
		return database.Workspace{}, s.err
	}
	return s.Store.GetWorkspaceByID(ctx, id)
}

func TestBuildTurnEnvironmentWorkspaceAgentLookup(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)

	for _, tt := range []struct {
		name      string
		lookupErr error
		wantErr   bool
	}{
		{name: "DatabaseErrorFailsTurn", lookupErr: sql.ErrConnDone, wantErr: true},
		{name: "MissingWorkspaceKeepsTurn", lookupErr: sql.ErrNoRows},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := chatdTestContext(t)
			user, org, modelConfig := seedTurnEnvOrgAndModel(t, db, database.AIProviderTypeOpenai, sql.NullString{}, "gpt-4o-mini", nil)
			tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, CreatedBy: user.ID})
			tmpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, ActiveVersionID: tv.ID, CreatedBy: user.ID})
			ws := dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: user.ID, OrganizationID: org.ID, TemplateID: tmpl.ID})

			created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
				OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true},
				LastModelConfigID: modelConfig.ID, Title: "workspace agent lookup", ClientType: database.ChatClientTypeApi,
				InitialMessages: []chatstate.Message{turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, mustMarshalText(t, "hello"))},
			})
			require.NoError(t, err)

			store := &workspaceLookupErrorStore{Store: db, workspaceID: ws.ID, err: tt.lookupErr}
			server := newInternalTestServer(t, store, ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{}))
			prepared, err := server.buildTurnEnvironment(ctx, generationPrepareInput{Chat: created.Chat, Messages: created.InitialMessages})
			if tt.wantErr {
				require.ErrorIs(t, err, tt.lookupErr)
				require.ErrorContains(t, err, "get workspace agent")
				return
			}
			require.NoError(t, err)
			t.Cleanup(prepared.Close)
		})
	}
}

func TestBuildTurnEnvironmentSubagentUsesOwnerSyntheticAPIKey(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	user, org, modelConfig := seedTurnEnvOrgAndModel(t, db, database.AIProviderTypeOpenai, sql.NullString{}, "gpt-4o-mini", nil)
	parent := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelConfig.ID})
	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID: org.ID, OwnerID: user.ID,
		ParentChatID: uuid.NullUUID{UUID: parent.ID, Valid: true}, RootChatID: uuid.NullUUID{UUID: parent.ID, Valid: true},
		LastModelConfigID: modelConfig.ID, Title: "subagent attribution", ClientType: database.ChatClientTypeApi,
		InitialMessages: []chatstate.Message{turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, mustMarshalText(t, "inspect the workspace"))},
	})
	require.NoError(t, err)

	server := newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{}))
	prepared, err := server.buildTurnEnvironment(ctx, generationPrepareInput{Chat: created.Chat, Messages: created.InitialMessages})
	require.NoError(t, err)
	t.Cleanup(prepared.Close)

	gatewayKey, err := db.GetChatGatewayAPIKey(ctx, database.GetChatGatewayAPIKeyParams{UserID: user.ID, TokenName: GatewayTokenName(user.ID)})
	require.NoError(t, err)
	require.Equal(t, gatewayKey.ID, prepared.ModelBuildOptions.ActiveAPIKeyID)
}

func TestBuildTurnEnvironmentToolPolicy(t *testing.T) {
	t.Parallel()

	newMCPServerURL := func(name string, tools ...string) string {
		srv := mcp.NewServer(&mcp.Implementation{Name: name, Version: "1.0.0"}, nil)
		for _, tool := range tools {
			srv.AddTool(&mcp.Tool{Name: tool, InputSchema: map[string]any{"type": "object"}},
				func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
					return &mcp.CallToolResult{}, nil
				})
		}
		ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{Stateless: true}))
		t.Cleanup(ts.Close)
		return ts.URL
	}
	echoURL := newMCPServerURL("echo", "echo")
	filteredURL := newMCPServerURL("filtered", "visible", "hidden")

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	modelOptions, err := json.Marshal(codersdk.ChatModelCallConfig{
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			OpenAI: &codersdk.ChatModelOpenAIProviderOptions{WebSearchEnabled: new(true)},
		},
	})
	require.NoError(t, err)
	user := dbgen.User(t, db, database.User{Username: "owner"})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	provider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: database.AIProviderTypeOpenai}, "test-key")
	modelConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		Model: "gpt-4o-mini", Options: modelOptions, AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true}, OrganizationID: org.ID,
	}, func(p *database.InsertChatModelConfigParams) { p.Enabled = true })

	mcpConfig := func(seed database.MCPServerConfig) uuid.UUID {
		seed.OrganizationID = org.ID
		seed.CreatedBy = uuid.NullUUID{UUID: user.ID, Valid: true}
		return dbgen.MCPServerConfig(t, db, seed).ID
	}
	selectedMCP := []uuid.UUID{
		mcpConfig(database.MCPServerConfig{Slug: "approved", Url: echoURL, AllowInPlanMode: true}),
		mcpConfig(database.MCPServerConfig{Slug: "blocked", Url: echoURL}),
		mcpConfig(database.MCPServerConfig{Slug: "filtered", Url: filteredURL, AllowInPlanMode: true, ToolAllowList: []string{"visible"}}),
	}
	mcpConfig(database.MCPServerConfig{Slug: "forced", Url: echoURL, Availability: "force_on"})
	unselectedMCP := mcpConfig(database.MCPServerConfig{Slug: "unselected", Url: echoURL})

	workspace, _, agent := seedWorkspaceBinding(t, db, user.ID)
	_, err = db.UpdateWorkspace(ctx, database.UpdateWorkspaceParams{ID: workspace.ID, Name: "ws"})
	require.NoError(t, err)
	workspaceMCPBody, err := protojson.Marshal(&agentproto.MCPServerBody{ServerName: "workspace", Tools: []*agentproto.MCPTool{{Name: "echo"}}})
	require.NoError(t, err)
	seedAgentContext(ctx, t, db, agent.ID, "workspace", []byte("workspace"), database.WorkspaceAgentContextBodyKindMcpServer, workspaceMCPBody)
	acpBody, err := protojson.Marshal(&agentproto.ACPHarnessBody{Slug: "test", DisplayName: "Test"})
	require.NoError(t, err)
	seedAgentContext(ctx, t, db, agent.ID, "test", []byte("acp"), database.WorkspaceAgentContextBodyKindAcpHarness, acpBody)
	parent := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelConfig.ID})
	dbgen.ChatMCPServer(t, db, database.ChatMCPServer{ChatID: parent.ID, Slug: "inline", Url: echoURL})
	advisorConfig, err := json.Marshal(codersdk.AdvisorConfig{Enabled: false, MaxUsesPerRun: 3, MaxOutputTokens: 1024})
	require.NoError(t, err)
	require.NoError(t, db.UpsertChatAdvisorConfig(ctx, string(advisorConfig)))

	newServer := func(experiments ...codersdk.Experiment) *Server {
		srv := newInternalTestServer(t, db, ps,
			withInternalTestServerTransportFactory(&aibridgeTestFactory{}),
			withInternalTestServerExperiments(append(codersdk.Experiments{codersdk.ExperimentChatInlineMCPServers, codersdk.ExperimentChatACPSubagents}, experiments...)),
		)
		srv.mcpHTTPClient = mcpclient.NewHTTPClient(nil, safedial.WithAllowedPrefixes(netip.MustParsePrefix("127.0.0.0/8")))
		return srv
	}
	server := newServer(codersdk.ExperimentOpenPreview)
	noExperimentServer := newServer()
	unavailableServer := newServer(codersdk.ExperimentOpenPreview)
	unavailableServer.previewsUnavailable = xerrors.New("no wildcard app hostname")
	previewServer := newServer(codersdk.ExperimentOpenPreview)
	previewAccessURL, err := url.Parse("https://coder.example.com")
	require.NoError(t, err)
	previewServer.previewHosts, err = previewhost.Strict("*.apps.example.com", previewAccessURL, previewAccessURL)
	require.NoError(t, err)

	explore := database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}
	plan := database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}
	const (
		exploreOverlay   = "You are in Explore Mode as a delegated sub-agent."
		planRootOverlay  = "You are in Plan Mode."
		planChildOverlay = "You are in Plan Mode as a delegated sub-agent."
		proposePlan      = "When the plan is ready, call propose_plan"
		advisorGuidance  = chatadvisor.ParentGuidanceBlock
	)
	rootOnlyTools := []string{
		"list_templates", "read_template", "create_workspace", "start_workspace", "stop_workspace",
		"spawn_agent", "wait_agent", "message_agent", "interrupt_agent", "list_agents",
	}
	tests := []struct {
		name       string
		mode       database.NullChatMode
		planMode   database.NullChatPlanMode
		child      bool
		spawn      bool
		replaceMCP bool
		server     *Server
		preview    string
		prompt     []string
		want       []string
		dontWant   []string
	}{
		{
			name:   "Root",
			prompt: []string{advisorGuidance, acpSubagentPromptBlock},
			want: append([]string{
				"write_file", "edit_files", "open_preview", "approved__echo", "blocked__echo", "filtered__visible",
				"forced__echo", "inline__echo", "workspace__echo", "web_search", chatadvisor.ToolName,
				"acp_spawn_agent", "acp_wait_agent", "acp_message_agent", "acp_interrupt_agent",
			}, rootOnlyTools...),
			dontWant: []string{"filtered__hidden", "unselected__echo", "ask_user_question", "propose_plan"},
		},
		{name: "RootWithoutExperiment", server: noExperimentServer, prompt: []string{advisorGuidance, acpSubagentPromptBlock}, want: []string{"create_workspace", chatadvisor.ToolName}, dontWant: []string{"open_preview"}},
		{name: "RootPreview", server: previewServer, preview: `"preview_slug":"preview--0123abcd"`, prompt: []string{advisorGuidance, acpSubagentPromptBlock}, want: []string{chatadvisor.ToolName}},
		{name: "RootWithoutPreviews", server: unavailableServer, preview: "previews need a wildcard app hostname", prompt: []string{advisorGuidance, acpSubagentPromptBlock}, want: []string{chatadvisor.ToolName}},
		{name: "GeneralChild", child: true, want: []string{"read_file", "write_file", "edit_files", "execute"}, dontWant: append([]string{"ask_user_question", "open_preview", chatadvisor.ToolName}, rootOnlyTools...)},
		{
			name: "PlanRoot", planMode: plan, spawn: true, prompt: []string{planRootOverlay, proposePlan},
			want:     []string{"write_file", "edit_files", "execute", "process_output", "ask_user_question", "propose_plan", "spawn_agent", "approved__echo", "filtered__visible", "inline__echo"},
			dontWant: []string{"open_preview", "blocked__echo", "filtered__hidden", "forced__echo", "workspace__echo", "web_search", chatadvisor.ToolName},
		},
		{
			name: "PlanChild", planMode: plan, child: true, prompt: []string{planChildOverlay},
			want:     []string{"read_file", "execute", "process_output"},
			dontWant: []string{"write_file", "edit_files", "ask_user_question", "approved__echo", "inline__echo", "workspace__echo", "web_search", chatadvisor.ToolName},
		},
		{
			name: "ExploreRoot", mode: explore, prompt: []string{exploreOverlay},
			want:     []string{"read_file", "execute", "process_output"},
			dontWant: []string{"write_file", "edit_files", "open_preview", "approved__echo", "blocked__echo", "forced__echo", "inline__echo", "workspace__echo", "web_search", chatadvisor.ToolName},
		},
		{
			name: "ExploreChild", mode: explore, child: true, prompt: []string{exploreOverlay},
			want:     []string{"read_file", "execute", "process_output", "approved__echo", "blocked__echo", "filtered__visible", "web_search"},
			dontWant: []string{"write_file", "edit_files", "spawn_agent", "wait_agent", "unselected__echo", "forced__echo", "inline__echo", "workspace__echo", chatadvisor.ToolName},
		},
		{name: "ExploreChildAfterMCPReplacement", mode: explore, child: true, replaceMCP: true, prompt: []string{exploreOverlay}, want: []string{"approved__echo", "blocked__echo", "filtered__visible"}, dontWant: []string{"unselected__echo"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := chatdTestContext(t)
			input := chatstate.CreateChatInput{
				OrganizationID: org.ID, OwnerID: user.ID,
				WorkspaceID: uuid.NullUUID{UUID: workspace.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: agent.ID, Valid: true},
				LastModelConfigID: modelConfig.ID, Title: tt.name, Mode: tt.mode, PlanMode: tt.planMode,
				MCPServerIDs: selectedMCP, ClientType: database.ChatClientTypeApi,
				InitialMessages: []chatstate.Message{turnEnvMsg(user.ID, modelConfig.ID, database.ChatMessageRoleUser, mustMarshalText(t, "list your tools"))},
			}
			if tt.child {
				input.ParentChatID = uuid.NullUUID{UUID: parent.ID, Valid: true}
				input.RootChatID = input.ParentChatID
			}
			if tt.replaceMCP {
				input.InitialStatus = database.ChatStatusWaiting
			}
			created, err := chatstate.CreateChat(ctx, db, ps, input)
			require.NoError(t, err)
			if !tt.child {
				dbgen.ChatMCPServer(t, db, database.ChatMCPServer{ChatID: created.Chat.ID, Slug: "inline", Url: echoURL})
			}

			chat, messages := created.Chat, created.InitialMessages
			if tt.planMode.Valid {
				_, err = server.SendMessage(ctx, SendMessageOptions{
					ChatID: chat.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")}, BusyBehavior: SendMessageBusyBehaviorQueue,
				})
				require.NoError(t, err)
				chat, err = db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.Equal(t, tt.planMode, chat.PlanMode)
			}
			if tt.replaceMCP {
				_, err = server.SendMessage(ctx, SendMessageOptions{
					ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("use the other server")},
					MCPServerIDs: &[]uuid.UUID{unselectedMCP},
				})
				require.NoError(t, err)
				chat, err = db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.ElementsMatch(t, selectedMCP, chat.MCPServerIDs)
				messages, err = db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
				require.NoError(t, err)
				require.Len(t, messages, len(created.InitialMessages)+1)
			}

			turnServer := server
			if tt.server != nil {
				turnServer = tt.server
			}
			if turnServer == previewServer {
				conn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
				conn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()
				conn.EXPECT().LS(gomock.Any(), gomock.Any(), gomock.Any()).Return(workspacesdk.LSResponse{AbsolutePathString: "/home/coder"}, nil).AnyTimes()
				conn.EXPECT().OpenPreview(gomock.Any(), gomock.Any()).Return(workspacesdk.OpenPreviewResponse{ID: "0123abcd", Path: "/home/coder/site"}, nil)
				previewServer.agentConnFn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) { return conn, func() {}, nil }
			}
			env, err := turnServer.buildTurnEnvironment(ctx, generationPrepareInput{Chat: chat, Messages: messages})
			require.NoError(t, err)
			t.Cleanup(env.Close)

			var offered []string
			for _, definition := range chatloop.BuildToolDefinitions(env.Tools, env.ActiveTools, env.ProviderTools) {
				offered = append(offered, definition.GetName())
			}
			for name := range env.AllowInactiveTools {
				offered = append(offered, name)
			}
			loaded := make(map[string]bool, len(env.Tools))
			for _, tool := range env.Tools {
				loaded[tool.Info().Name] = true
			}
			require.Equal(t, slices.Contains(tt.prompt, acpSubagentPromptBlock), slices.Contains(offered, "acp_spawn_agent"))
			require.Subset(t, offered, tt.want)
			for _, name := range tt.dontWant {
				require.NotContains(t, offered, name)
				if strings.Contains(name, "__") {
					require.False(t, loaded[name], name)
				}
			}
			if tt.child && tt.mode == explore {
				for _, tool := range env.Tools {
					require.Contains(t, offered, tool.Info().Name)
				}
			}
			if slices.Contains(tt.want, chatadvisor.ToolName) {
				require.Equal(t, map[string]bool{chatadvisor.ToolName: true}, env.ExclusiveToolNames)
			} else {
				require.Empty(t, env.ExclusiveToolNames)
			}

			sys := systemPromptText(t, env.Prompt)
			for _, instruction := range []string{exploreOverlay, planRootOverlay, planChildOverlay, proposePlan, advisorGuidance, acpSubagentPromptBlock} {
				require.Equal(t, slices.Contains(tt.prompt, instruction), strings.Contains(sys, instruction), instruction)
			}

			if tt.preview != "" {
				tool := findToolByName(env.Tools, chattool.OpenPreviewToolName)
				require.NotNil(t, tool)
				response, err := tool.Run(ctx, fantasy.ToolCall{ID: uuid.NewString(), Name: chattool.OpenPreviewToolName, Input: `{"title":"App","path":"/site"}`})
				require.NoError(t, err)
				require.Contains(t, response.Content, tt.preview)
			}
			if tt.spawn {
				tool := findToolByName(env.Tools, spawnAgentToolName)
				require.NotNil(t, tool)
				response, err := tool.Run(ctx, fantasy.ToolCall{
					ID: uuid.NewString(), Name: spawnAgentToolName,
					Input: `{"type":"general","prompt":"inspect the codebase","title":"sub"}`,
				})
				require.NoError(t, err)
				child, err := db.GetChatByID(ctx, requireSpawnAgentChildChatID(t, response))
				require.NoError(t, err)
				require.Equal(t, chat.PlanMode, child.PlanMode)
			}
		})
	}
}

func TestCreateExploreChatPreservesMCPSelection(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	user, org, model := seedInternalChatDeps(t, db)
	config := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: org.ID, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}})
	server := newInternalTestServer(t, db, ps)

	chat, err := server.CreateChat(ctx, CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "root-explore", ModelConfigID: model.ID,
		ChatMode:           database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true},
		MCPServerIDs:       []uuid.UUID{config.ID},
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("inspect the codebase")},
	})
	require.NoError(t, err)
	storedChat, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.ElementsMatch(t, []uuid.UUID{config.ID}, storedChat.MCPServerIDs)
}

func TestDeriveFinalTurnRunResult(t *testing.T) {
	t.Parallel()
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	setup := func(t *testing.T, chatModel string, extraModels ...string) (*Server, database.Chat, map[string]database.ChatModelConfig) {
		t.Helper()
		db, ps := dbtestutil.NewDB(t)
		ctx := chatdTestContext(t)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		dbgen.ChatProvider(t, db, database.ChatProvider{
			Provider: "openai", DisplayName: "OpenAI", APIKey: "test-key", Enabled: true, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true},
		})
		insertModel := func(model string, isDefault bool) database.ChatModelConfig {
			return dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
				Model: model, DisplayName: model, Options: json.RawMessage(`{"openai_config":{"use_responses_api":false}}`), OrganizationID: org.ID,
			}, func(p *database.InsertChatModelConfigParams) { p.Enabled = true; p.IsDefault = isDefault })
		}
		modelCfg := insertModel(chatModel, true)
		extra := make(map[string]database.ChatModelConfig, len(extraModels))
		for _, m := range extraModels {
			extra[m] = insertModel(m, false)
		}
		created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
			OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelCfg.ID,
			Title: "derive-chat", ClientType: database.ChatClientTypeUi, InitialStatus: database.ChatStatusRunning,
			InitialMessages: []chatstate.Message{turnEnvMsg(user.ID, modelCfg.ID, database.ChatMessageRoleUser, mustMarshalText(t, "what is the answer?"))},
		})
		require.NoError(t, err)
		return newInternalTestServer(t, db, ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{})), created.Chat, extra
	}

	commitAssistant := func(t *testing.T, server *Server, chat database.Chat, text string) {
		t.Helper()
		machine := chatstate.NewChatMachine(server.db, server.pubsub, chat.ID)
		_, err := machine.Update(chatdTestContext(t), func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.CommitStep(chatstate.CommitStepInput{
				Messages: []chatstate.Message{{
					Role: database.ChatMessageRoleAssistant, Content: mustMarshalText(t, text),
					Visibility: database.ChatMessageVisibilityBoth, ContentVersion: chatprompt.CurrentContentVersion,
					ModelConfigID: uuid.NullUUID{UUID: chat.LastModelConfigID, Valid: true},
				}},
			})
			return err
		})
		require.NoError(t, err)
	}

	for _, tc := range []struct {
		name           string
		chatModel      string
		extraModels    []string
		overrideModel  string
		commitText     string
		status         database.ChatStatus
		wantEmpty      bool
		wantModel      string
		wantCheckExtra bool
		wantCheckIDs   bool
	}{
		{name: "WaitingDerivesFromHistory", chatModel: "gpt-4o-mini", commitText: "the answer is 42", status: database.ChatStatusWaiting, wantModel: "gpt-4o-mini", wantCheckIDs: true},
		{name: "PausedDerivesFromHistory", chatModel: "gpt-4o-mini", commitText: "the answer is 42", status: database.ChatStatusPaused, wantModel: "gpt-4o-mini"},
		{name: "WaitingPrefersSmallModelOverChatModel", chatModel: "gpt-4.1", extraModels: []string{"gpt-4o-mini"}, commitText: "the answer is 42", status: database.ChatStatusWaiting, wantModel: "gpt-4o-mini", wantCheckExtra: true},
		{name: "WaitingPrefersTitleGenerationOverride", chatModel: "gpt-4.1", extraModels: []string{"gpt-4o-mini", "gpt-4.1-nano"}, overrideModel: "gpt-4.1-nano", commitText: "the answer is 42", status: database.ChatStatusWaiting, wantModel: "gpt-4.1-nano", wantCheckExtra: true},
		{name: "NonWaitingReturnsEmpty", chatModel: "gpt-4o-mini", commitText: "the answer is 42", status: database.ChatStatusError, wantEmpty: true},
		{name: "WaitingWithoutAssistantReturnsEmpty", chatModel: "gpt-4o-mini", status: database.ChatStatusWaiting, wantEmpty: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := chatdTestContext(t)
			server, chat, extra := setup(t, tc.chatModel, tc.extraModels...)
			if tc.commitText != "" {
				commitAssistant(t, server, chat, tc.commitText)
			}
			if tc.overrideModel != "" {
				upsertInternalChatOrganizationModelOverride(t, server.db, chat.OrganizationID, codersdk.ChatModelOverrideContextTitleGeneration, extra[tc.overrideModel].ID.String())
			}
			chat.Status = tc.status
			result := server.deriveFinalTurnRunResult(ctx, chat, logger)
			if tc.wantEmpty {
				require.Equal(t, runChatResult{}, result)
				return
			}
			require.Equal(t, tc.commitText, result.FinalAssistantText)
			require.NotNil(t, result.StatusLabelCall)
			require.Equal(t, tc.wantModel, result.StatusLabelCall.resolvedModel)
			if tc.wantCheckExtra {
				require.Equal(t, extra[tc.wantModel].ID, result.StatusLabelCall.dbConfig.ID)
			}
			if tc.wantCheckIDs {
				rows, err := server.db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
				require.NoError(t, err)
				var lastUserID int64
				for _, row := range rows {
					if row.Role == database.ChatMessageRoleUser {
						lastUserID = row.ID
					}
				}
				require.Equal(t, lastUserID, result.TriggerMessageID)
				require.Equal(t, rows[len(rows)-1].ID, result.HistoryTipMessageID)
				require.True(t, result.StatusLabelCall.model.Valid())
				require.Equal(t, "openai", result.StatusLabelCall.resolvedProvider)
				require.JSONEq(t, `{"openai_config":{"use_responses_api":false}}`, string(result.StatusLabelCall.dbConfig.Options))
			}
		})
	}

	t.Run("ModelResolveErrorKeepsTextAndIDs", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := chatdTestContext(t)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		provider := insertInternalAIProvider(t, db, database.AIProviderTypeOpenai, "provider-api-key", false)
		modelCfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			Model: "gpt-4o-mini", DisplayName: "gpt-4o-mini", AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true}, OrganizationID: org.ID,
		})
		created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
			OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: modelCfg.ID,
			Title: "derive-chat-error", ClientType: database.ChatClientTypeUi, InitialStatus: database.ChatStatusRunning,
			InitialMessages: []chatstate.Message{turnEnvMsg(user.ID, modelCfg.ID, database.ChatMessageRoleUser, mustMarshalText(t, "what is the answer?"))},
		})
		require.NoError(t, err)
		server := newInternalTestServer(t, db, ps)
		commitAssistant(t, server, created.Chat, "the answer is 42")

		created.Chat.Status = database.ChatStatusWaiting
		result := server.deriveFinalTurnRunResult(ctx, created.Chat, logger)
		require.Equal(t, "the answer is 42", result.FinalAssistantText)
		require.NotZero(t, result.TriggerMessageID)
		require.NotZero(t, result.HistoryTipMessageID)
		require.Nil(t, result.StatusLabelCall)
	})
}

func TestLatestPromptUsage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		msgs []database.ChatMessage
		want fantasy.Usage
	}{
		{
			name: "returns last assistant step not a sum",
			msgs: []database.ChatMessage{
				dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hi")),
				withUsage(dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("step1")), 5000, 0),
				dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageText("result")),
				withUsage(dbMessage(t, 4, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("step2")), 5200, 0),
				dbMessage(t, 5, database.ChatMessageRoleTool, false, codersdk.ChatMessageText("result")),
				withUsage(dbMessage(t, 6, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("step3")), 5400, 0),
			},
			want: fantasy.Usage{InputTokens: 5400, TotalTokens: 5400},
		},
		{
			name: "returns zero when no messages have usage",
			msgs: []database.ChatMessage{
				dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hi")),
				dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("hi")),
			},
		},
		{name: "returns zero for empty message list"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := latestPromptUsage(tc.msgs)
			assert.Equal(t, tc.want.InputTokens, got.InputTokens)
			if tc.want == (fantasy.Usage{}) {
				assert.Equal(t, fantasy.Usage{}, got)
			}
		})
	}
}

func TestShouldCompactPromptUsage(t *testing.T) {
	t.Parallel()
	const limit = int64(262144)
	for _, tc := range []struct {
		name      string
		usage     fantasy.Usage
		limit     int64
		threshold int32
		want      bool
	}{
		{name: "inflated cumulative usage triggers compaction", usage: fantasy.Usage{InputTokens: 417012, TotalTokens: 418846}, limit: limit, threshold: 80, want: true},
		{name: "correct per-step usage does not trigger", usage: fantasy.Usage{InputTokens: 6000, TotalTokens: 6030}, limit: limit, threshold: 80, want: false},
		{name: "threshold 100 disables compaction", usage: fantasy.Usage{InputTokens: 500000}, limit: limit, threshold: 100, want: false},
		{name: "zero context limit disables compaction", usage: fantasy.Usage{InputTokens: 6000}, limit: 0, threshold: 80, want: false},
		{name: "counts cache read and creation tokens", usage: fantasy.Usage{InputTokens: 6000, CacheReadTokens: 200000, CacheCreationTokens: 5000}, limit: limit, threshold: 80, want: true},
		{name: "falls back to TotalTokens when granular fields are missing", usage: fantasy.Usage{TotalTokens: 211000}, limit: limit, threshold: 80, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, shouldCompactPromptUsage(tc.usage, tc.limit, tc.threshold))
		})
	}
}

func TestBindingCompactionTriggerSource(t *testing.T) {
	t.Parallel()
	trig := func(threshold int32, limit int64) compactionTrigger {
		return compactionTrigger{thresholdPercent: threshold, contextLimit: limit}
	}
	over := func(limit int64) compactionTrigger { return trig(compactionOverrideWindowPercent, limit) }
	for _, tc := range []struct {
		name     string
		chat     compactionTrigger
		override compactionTrigger
		want     compactionTriggerSource
	}{
		{name: "lower override point wins", chat: trig(70, 200_000), override: over(32_000), want: compactionTriggerSourceOrganization},
		{name: "lower chat point wins over higher override point", chat: trig(70, 80_000), override: over(80_000), want: compactionTriggerSourceChat},
		{name: "tie prefers the chat trigger", chat: trig(80, 100_000), override: over(100_000), want: compactionTriggerSourceChat},
		{name: "chat trigger disabled by threshold 100 yields override", chat: trig(100, 200_000), override: over(32_000), want: compactionTriggerSourceOrganization},
		{name: "chat trigger disabled by zero limit yields override", chat: trig(70, 0), override: over(32_000), want: compactionTriggerSourceOrganization},
		{name: "override disabled by zero limit yields chat", chat: trig(70, 200_000), override: over(0), want: compactionTriggerSourceChat},
		{name: "both disabled yields chat", chat: trig(100, 200_000), override: over(0), want: compactionTriggerSourceChat},
		{name: "chat threshold zero fires immediately and wins", chat: trig(0, 200_000), override: over(32_000), want: compactionTriggerSourceChat},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, bindingCompactionTriggerSource(tc.chat, tc.override))
		})
	}
}

func TestEnabledMCPServerConfigsForChatOrg(t *testing.T) {
	t.Parallel()
	db, _ := dbtestutil.NewDB(t)
	newOrgWithConfig := func(t *testing.T) (database.Organization, database.MCPServerConfig) {
		t.Helper()
		org := dbgen.Organization(t, db, database.Organization{})
		return org, dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: org.ID, Enabled: true})
	}

	t.Run("DefaultOrgConfigExcluded", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		defaultOrg, err := db.GetDefaultOrganization(ctx)
		require.NoError(t, err)
		chatOrg, chatOrgCfg := newOrgWithConfig(t)
		defaultOrgCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: defaultOrg.ID, Enabled: true})
		configs, err := enabledMCPServerConfigsForChatOrg(ctx, db, chatOrg.ID, []uuid.UUID{chatOrgCfg.ID, defaultOrgCfg.ID})
		require.NoError(t, err)
		require.Len(t, configs, 1)
		require.Equal(t, chatOrgCfg.ID, configs[0].ID)
	})

	t.Run("ThirdOrgConfigExcluded", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		chatOrg, chatOrgCfg := newOrgWithConfig(t)
		_, foreignCfg := newOrgWithConfig(t)
		configs, err := enabledMCPServerConfigsForChatOrg(ctx, db, chatOrg.ID, []uuid.UUID{chatOrgCfg.ID, foreignCfg.ID})
		require.NoError(t, err)
		require.Len(t, configs, 1)
		require.Equal(t, chatOrgCfg.ID, configs[0].ID)
	})

	t.Run("DisabledConfigExcluded", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		chatOrg := dbgen.Organization(t, db, database.Organization{})
		user := dbgen.User(t, db, database.User{})
		disabledCfg, err := db.InsertMCPServerConfig(ctx, database.InsertMCPServerConfigParams{
			ID: uuid.New(), OrganizationID: chatOrg.ID, DisplayName: "Disabled MCP Server", Slug: testutil.GetRandomName(t),
			Url: "https://mcp.example.com", Transport: "streamable_http", AuthType: "none", OAuth2ClientRegistration: "manual",
			ToolAllowList: []string{}, ToolDenyList: []string{}, Availability: "default_off", Enabled: false, CreatedBy: user.ID, UpdatedBy: user.ID,
		})
		require.NoError(t, err)
		configs, err := enabledMCPServerConfigsForChatOrg(ctx, db, chatOrg.ID, []uuid.UUID{disabledCfg.ID})
		require.NoError(t, err)
		require.Empty(t, configs)
	})

	t.Run("DuplicateIDsYieldOneConfigPerUniqueID", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		chatOrg, cfgA := newOrgWithConfig(t)
		cfgB := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: chatOrg.ID, Enabled: true})
		configs, err := enabledMCPServerConfigsForChatOrg(ctx, db, chatOrg.ID, []uuid.UUID{cfgB.ID, cfgA.ID, cfgB.ID, cfgA.ID})
		require.NoError(t, err)
		require.Len(t, configs, 2)
		wantOrder := []uuid.UUID{cfgA.ID, cfgB.ID}
		if cfgA.DisplayName > cfgB.DisplayName {
			wantOrder = []uuid.UUID{cfgB.ID, cfgA.ID}
		}
		require.Equal(t, wantOrder, []uuid.UUID{configs[0].ID, configs[1].ID})
	})

	t.Run("ChatOrgWithNoConfigs", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		defaultOrg, err := db.GetDefaultOrganization(ctx)
		require.NoError(t, err)
		chatOrg := dbgen.Organization(t, db, database.Organization{})
		defaultOrgCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{OrganizationID: defaultOrg.ID, Enabled: true})
		configs, err := enabledMCPServerConfigsForChatOrg(ctx, db, chatOrg.ID, []uuid.UUID{defaultOrgCfg.ID})
		require.NoError(t, err)
		require.Empty(t, configs)
	})
}
