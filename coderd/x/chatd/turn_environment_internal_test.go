package chatd //nolint:testpackage // Exercises unexported re-derivation helpers.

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

type turnEnvHarness struct {
	*internalTestEnv
}

func newTurnEnvHarness(t *testing.T, opts ...internalTestServerOpt) *turnEnvHarness {
	t.Helper()
	allOpts := append([]internalTestServerOpt{
		withInternalTestServerTransportFactory(&aibridgeTestFactory{}),
	}, opts...)
	return &turnEnvHarness{internalTestEnv: newInternalTestEnv(t, allOpts...)}
}

func (h *turnEnvHarness) addAIProviderModel(
	providerType database.AIProviderType,
	settings codersdk.AIProviderSettings,
	model string,
	options json.RawMessage,
) database.ChatModelConfig {
	h.t.Helper()
	var settingsJSON sql.NullString
	if !settings.IsZero() {
		raw, err := json.Marshal(settings)
		require.NoError(h.t, err)
		settingsJSON = sql.NullString{String: string(raw), Valid: true}
	}
	provider := dbgen.AIProviderWithOptionalKey(h.t, h.db, database.AIProvider{
		Type:     providerType,
		Settings: settingsJSON,
	}, "test-key")
	return dbgen.ChatModelConfig(h.t, h.db, database.ChatModelConfig{
		Model:          model,
		Options:        options,
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: h.org.ID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = true
	})
}

func (h *turnEnvHarness) stateMsg(role database.ChatMessageRole, modelID uuid.UUID, content pqtype.NullRawMessage) chatstate.Message {
	return chatstate.Message{
		Role:           role,
		Content:        content,
		Visibility:     database.ChatMessageVisibilityBoth,
		ModelConfigID:  uuid.NullUUID{UUID: modelID, Valid: true},
		CreatedBy:      uuid.NullUUID{UUID: h.user.ID, Valid: true},
		ContentVersion: chatprompt.CurrentContentVersion,
	}
}

func (h *turnEnvHarness) createStateChat(input chatstate.CreateChatInput) chatstate.CreateChatResult {
	h.t.Helper()
	if input.OrganizationID == uuid.Nil {
		input.OrganizationID = h.org.ID
	}
	if input.OwnerID == uuid.Nil {
		input.OwnerID = h.user.ID
	}
	if input.ClientType == "" {
		input.ClientType = database.ChatClientTypeApi
	}
	if len(input.InitialMessages) == 0 {
		input.InitialMessages = []chatstate.Message{
			h.stateMsg(database.ChatMessageRoleUser, input.LastModelConfigID, mustMarshalText(h.t, "hello")),
		}
	}
	created, err := chatstate.CreateChat(h.ctx, h.db, h.ps, input)
	require.NoError(h.t, err)
	return created
}

func (h *turnEnvHarness) buildTurn(created chatstate.CreateChatResult) turnEnvironment {
	h.t.Helper()
	prepared, err := h.server.buildTurnEnvironment(h.ctx, generationPrepareInput{
		Chat:     created.Chat,
		Messages: created.InitialMessages,
	})
	require.NoError(h.t, err)
	h.t.Cleanup(prepared.Close)
	return prepared
}

func collectSystemPromptText(prompt []fantasy.Message, sep string) string {
	var parts []string
	for _, msg := range prompt {
		if msg.Role != fantasy.MessageRoleSystem {
			continue
		}
		for _, part := range msg.Content {
			if text, ok := part.(fantasy.TextPart); ok {
				parts = append(parts, text.Text)
			}
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, sep) + sep
}

func TestLatestAssistantText(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		messages []database.ChatMessage
		want     string
	}{
		{
			name: "ReturnsMostRecentAssistantMessage",
			messages: []database.ChatMessage{
				textMessage(t, 1, database.ChatMessageRoleUser, "hi"),
				textMessage(t, 2, database.ChatMessageRoleAssistant, "first answer"),
				textMessage(t, 3, database.ChatMessageRoleTool, "tool result"),
				textMessage(t, 4, database.ChatMessageRoleAssistant, "  final answer  "),
			},
			want: "final answer",
		},
		{
			name: "ConcatenatesTextParts",
			messages: []database.ChatMessage{
				textMessage(t, 1, database.ChatMessageRoleAssistant, "foo", "bar"),
			},
			want: "foobar",
		},
		{
			name: "NoAssistantMessage",
			messages: []database.ChatMessage{
				textMessage(t, 1, database.ChatMessageRoleUser, "hi"),
				textMessage(t, 2, database.ChatMessageRoleTool, "tool result"),
			},
		},
		{
			name: "EmptyAssistantText",
			messages: []database.ChatMessage{
				textMessage(t, 1, database.ChatMessageRoleAssistant, "   "),
			},
		},
		{
			name: "EmptyHistory",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tt.want, latestAssistantText(tt.messages))
		})
	}
}

func TestBuildTurnEnvironmentSplitsPendingUserRowsFromCompactionPrompt(t *testing.T) {
	t.Parallel()

	h := newTurnEnvHarness(t)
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
	modelConfig := h.addAIProviderModel(database.AIProviderTypeOpenai, codersdk.AIProviderSettings{}, "gpt-4o-mini", modelConfigRaw)

	unanswered := h.stateMsg(database.ChatMessageRoleUser, modelConfig.ID, mustMarshalText(t, "unanswered"))
	unanswered.ReasoningEffort = database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortHigh, Valid: true}
	created := h.createStateChat(chatstate.CreateChatInput{
		LastModelConfigID: modelConfig.ID,
		Title:             "pending user rows",
		InitialMessages: []chatstate.Message{
			h.stateMsg(database.ChatMessageRoleUser, modelConfig.ID, mustMarshalText(t, "first")),
			h.stateMsg(database.ChatMessageRoleAssistant, modelConfig.ID, mustMarshalText(t, "answered")),
			unanswered,
		},
	})

	env := h.buildTurn(created)

	require.Len(t, env.Compaction.PendingUserRows, 1)
	require.Equal(t, created.InitialMessages[2].ID, env.Compaction.PendingUserRows[0].ID)
	// The unanswered tail is replayed verbatim after the compaction
	// boundary, so the summarizer input must stop before it.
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

	for _, tc := range []struct {
		name      string
		provider  database.AIProviderType
		model     string
		mediaType string
	}{
		// Anthropic is a native transport. Google shares the OpenAI-compatible
		// transport, which accepts GIF, so only the configured provider
		// rejects it.
		{name: "AnthropicAudio", provider: database.AIProviderTypeAnthropic, model: "claude-sonnet-4-5", mediaType: "audio/mpeg"},
		{name: "GoogleGIF", provider: database.AIProviderTypeGoogle, model: "gemini-2.5-flash", mediaType: "image/gif"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newTurnEnvHarness(t)
			modelConfig := h.addAIProviderModel(tc.provider, codersdk.AIProviderSettings{}, tc.model, nil)

			const toolCallID = "call-media-1"
			mediaResult, err := json.Marshal(map[string]string{
				"data":      "AAAA",
				"mime_type": tc.mediaType,
				"text":      "Tool output",
			})
			require.NoError(t, err)
			assistantContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
				codersdk.ChatMessageToolCall(toolCallID, "media__render", json.RawMessage(`{}`)),
			})
			require.NoError(t, err)
			toolContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
				codersdk.ChatMessageToolResult(toolCallID, "media__render", mediaResult, false, true),
			})
			require.NoError(t, err)
			file, err := h.db.InsertChatFile(h.ctx, database.InsertChatFileParams{
				OwnerID:        h.user.ID,
				OrganizationID: h.org.ID,
				Name:           "attachment",
				Mimetype:       tc.mediaType,
				Data:           []byte("data"),
			})
			require.NoError(t, err)
			// The last user message is the pending tail of the prompt.
			pendingContent, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
				codersdk.ChatMessageText("what did it show?"),
				codersdk.ChatMessageFile(file.ID, tc.mediaType, file.Name),
			})
			require.NoError(t, err)
			created := h.createStateChat(chatstate.CreateChatInput{
				LastModelConfigID: modelConfig.ID,
				Title:             "tool media after provider switch",
				InitialMessages: []chatstate.Message{
					h.stateMsg(database.ChatMessageRoleUser, modelConfig.ID, mustMarshalText(t, "render media")),
					h.stateMsg(database.ChatMessageRoleAssistant, modelConfig.ID, assistantContent),
					h.stateMsg(database.ChatMessageRoleTool, modelConfig.ID, toolContent),
					h.stateMsg(database.ChatMessageRoleUser, modelConfig.ID, pendingContent),
				},
			})

			prepared := h.buildTurn(created)

			var sawToolResult, sawAttachmentNote bool
			for _, msg := range prepared.Prompt {
				for _, part := range msg.Content {
					switch typed := part.(type) {
					case fantasy.ToolResultPart:
						if typed.ToolCallID != toolCallID {
							continue
						}
						sawToolResult = true
						text, ok := typed.Output.(fantasy.ToolResultOutputContentText)
						require.True(t, ok, "expected text output, got %T", typed.Output)
						require.Equal(t, "The tool returned "+tc.mediaType+" content, which cannot be displayed.\n\nTool output", text.Text)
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

// Computer use chats run on their own model config; the tool flavor follows
// that model's AI provider type and model ID, and the Anthropic tool version
// follows the model on every platform.
func TestBuildTurnEnvironmentComputerUseRunsOnChatModel(t *testing.T) {
	t.Parallel()

	bedrockSettings := codersdk.AIProviderSettings{Bedrock: &codersdk.AIProviderBedrockSettings{Region: "us-east-1"}}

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
		{
			name:            "Anthropic",
			providerType:    database.AIProviderTypeAnthropic,
			model:           "claude-opus-5",
			wantProvider:    codersdk.ChatComputerUseProviderAnthropic,
			wantToolVersion: fantasyanthropic.ComputerUseToolset20260801,
		},
		{
			// The chat's model picks the Anthropic tool version.
			name:            "AnthropicComputer20251124",
			providerType:    database.AIProviderTypeAnthropic,
			model:           "claude-opus-4-6",
			wantProvider:    codersdk.ChatComputerUseProviderAnthropic,
			wantToolVersion: fantasyanthropic.ComputerUse20251124,
		},
		{
			name:            "AnthropicUnknownModel",
			providerType:    database.AIProviderTypeAnthropic,
			model:           "company-default-model",
			wantProvider:    codersdk.ChatComputerUseProviderAnthropic,
			wantToolVersion: fantasyanthropic.ComputerUse20251124,
		},
		{
			// The platform does not change the version.
			name:         "ClaudePlatformAWS",
			providerType: database.AIProviderTypeAnthropic,
			settings: codersdk.AIProviderSettings{ClaudePlatformAWS: &codersdk.AIProviderClaudePlatformAWSSettings{
				Region:      "us-east-2",
				WorkspaceID: "wrkspc_test",
			}},
			model:           "claude-opus-5-5",
			wantProvider:    codersdk.ChatComputerUseProviderAnthropic,
			wantToolVersion: fantasyanthropic.ComputerUseToolset20260801,
		},
		{
			name:            "AnthropicBedrock",
			providerType:    database.AIProviderTypeAnthropic,
			settings:        bedrockSettings,
			model:           "us.anthropic.claude-opus-5-5",
			wantProvider:    codersdk.ChatComputerUseProviderAnthropic,
			wantToolVersion: fantasyanthropic.ComputerUseToolset20260801,
		},
		{
			name:            "BedrockClaude",
			providerType:    database.AIProviderTypeBedrock,
			settings:        bedrockSettings,
			model:           "us.anthropic.claude-opus-5-5",
			wantProvider:    codersdk.ChatComputerUseProviderAnthropic,
			wantToolVersion: fantasyanthropic.ComputerUseToolset20260801,
		},
		{
			name:            "BedrockClaudeComputer20250124",
			providerType:    database.AIProviderTypeBedrock,
			settings:        bedrockSettings,
			model:           "anthropic.claude-haiku-4-5-20251001-v1:0",
			wantProvider:    codersdk.ChatComputerUseProviderAnthropic,
			wantToolVersion: fantasyanthropic.ComputerUse20250124,
		},
		{
			name:         "BedrockNonClaude",
			providerType: database.AIProviderTypeBedrock,
			settings:     bedrockSettings,
			model:        "openai.gpt-5.4",
			wantErr:      "computer use requires " + chatprovider.ComputerUseModelRequirement,
		},
		{
			// The model is absent from the SDK's known Responses models, so
			// the turn must force the Responses API for the computer tool.
			name:         "OpenAI",
			providerType: database.AIProviderTypeOpenai,
			model:        "custom-openai-model",
			wantProvider: codersdk.ChatComputerUseProviderOpenAI,
		},
		{
			// An OpenAI-compatible server drops the hosted computer tool, so the
			// turn declares the function tool and the model keeps the chat
			// completions transport.
			name:         "OpenAICompat",
			providerType: database.AIProviderTypeOpenaiCompat,
			model:        "custom-openai-compat-model",
			wantProvider: codersdk.ChatComputerUseProviderOpenAICompat,
		},
		{
			name:            "OpenAIResponsesDisabled",
			providerType:    database.AIProviderTypeOpenai,
			model:           "gpt-4o-mini",
			useResponsesAPI: ptr.Ref(false),
			wantErr:         "disables the OpenAI Responses API, which computer use requires",
		},
		{
			name:         "UnsupportedProvider",
			providerType: database.AIProviderTypeOpenrouter,
			model:        "openai/gpt-4o-mini",
			wantErr:      "computer use requires " + chatprovider.ComputerUseModelRequirement,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newTurnEnvHarness(t)
			var callConfig codersdk.ChatModelCallConfig
			if tt.useResponsesAPI != nil {
				callConfig.OpenAIConfig = &codersdk.ChatModelOpenAIConfig{UseResponsesAPI: tt.useResponsesAPI}
			}
			modelConfigRaw, err := json.Marshal(callConfig)
			require.NoError(t, err)
			modelConfig := h.addAIProviderModel(tt.providerType, tt.settings, tt.model, modelConfigRaw)

			const attachmentText = "text attachment body"
			file, err := h.db.InsertChatFile(h.ctx, database.InsertChatFileParams{
				OwnerID:        h.user.ID,
				OrganizationID: h.org.ID,
				Name:           "notes.txt",
				Mimetype:       "text/plain",
				Data:           []byte(attachmentText),
			})
			require.NoError(t, err)
			content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
				codersdk.ChatMessageText("hello"),
				codersdk.ChatMessageFile(file.ID, "text/plain", "notes.txt"),
			})
			require.NoError(t, err)

			created := h.createStateChat(chatstate.CreateChatInput{
				LastModelConfigID: modelConfig.ID,
				Title:             "computer use model",
				Mode:              database.NullChatMode{ChatMode: database.ChatModeComputerUse, Valid: true},
				InitialMessages: []chatstate.Message{
					h.stateMsg(database.ChatMessageRoleUser, modelConfig.ID, content),
				},
			})

			prepared, err := h.server.buildTurnEnvironment(h.ctx, generationPrepareInput{
				Chat:     created.Chat,
				Messages: created.InitialMessages,
			})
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
			// The Responses transport drops native text file parts, so the
			// attachment must be inlined as text rather than kept as a FilePart.
			var sawInlinedText bool
			for _, message := range prepared.Prompt {
				for _, part := range message.Content {
					if filePart, isFile := part.(fantasy.FilePart); isFile {
						t.Fatalf("text attachment survived as FilePart %q", filePart.Filename)
					}
					if textPart, isText := part.(fantasy.TextPart); isText &&
						strings.Contains(textPart.Text, attachmentText) {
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

	tests := []struct {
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
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newTurnEnvHarness(t)
			modelConfig := h.addAIProviderModel(database.AIProviderTypeOpenai, codersdk.AIProviderSettings{}, "gpt-4o-mini", nil)

			var projectID uuid.NullUUID
			if tt.project {
				project := dbgen.ChatProject(t, h.db, database.ChatProject{
					OrganizationID: h.org.ID,
					OwnerID:        h.user.ID,
					Name:           "platform",
				})
				projectID = uuid.NullUUID{UUID: project.ID, Valid: true}
				dbgen.ChatProjectMemory(t, h.db, database.ChatProjectMemory{
					ProjectID:      project.ID,
					OrganizationID: h.org.ID,
					CreatedBy:      h.user.ID,
					Name:           "release_notes",
					Description:    "Durable release process",
					Body:           "Run the release checklist.",
				})
				_, err := h.db.UpsertChatProjectInstructions(h.ctx, database.UpsertChatProjectInstructionsParams{
					ProjectID:    project.ID,
					UpdatedBy:    h.user.ID,
					Instructions: "Ship on Tuesdays.",
				})
				require.NoError(t, err)
			}

			var parentChatID, rootChatID uuid.NullUUID
			if tt.subagent {
				parent := dbgen.Chat(t, h.db, database.Chat{
					OrganizationID:    h.org.ID,
					OwnerID:           h.user.ID,
					LastModelConfigID: modelConfig.ID,
				})
				parentChatID = uuid.NullUUID{UUID: parent.ID, Valid: true}
				rootChatID = parentChatID
			}
			created := h.createStateChat(chatstate.CreateChatInput{
				ProjectID:         projectID,
				ParentChatID:      parentChatID,
				RootChatID:        rootChatID,
				LastModelConfigID: modelConfig.ID,
				Title:             "memory preparation",
				InitialMessages: []chatstate.Message{
					h.stateMsg(database.ChatMessageRoleUser, modelConfig.ID, mustMarshalText(t, "inspect the release process")),
				},
			})

			prepared := h.buildTurn(created)

			gotSystemPrompt := collectSystemPromptText(prepared.Prompt, "\n")
			require.Equal(t, tt.wantMemoryBlock, strings.Contains(gotSystemPrompt, "<memory>"))
			require.Equal(t, tt.project, strings.Contains(gotSystemPrompt, "Ship on Tuesdays."))
			// The index travels as conversation messages, never in the
			// system prompt or tools, so the cached prefix survives writes.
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

	tests := []struct {
		name      string
		lookupErr error
		wantErr   bool
	}{
		{name: "DatabaseErrorFailsTurn", lookupErr: sql.ErrConnDone, wantErr: true},
		{name: "MissingWorkspaceKeepsTurn", lookupErr: sql.ErrNoRows},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newTurnEnvHarness(t)
			modelConfig := h.addAIProviderModel(database.AIProviderTypeOpenai, codersdk.AIProviderSettings{}, "gpt-4o-mini", nil)
			tv := dbgen.TemplateVersion(t, h.db, database.TemplateVersion{OrganizationID: h.org.ID, CreatedBy: h.user.ID})
			tmpl := dbgen.Template(t, h.db, database.Template{OrganizationID: h.org.ID, ActiveVersionID: tv.ID, CreatedBy: h.user.ID})
			ws := dbgen.Workspace(t, h.db, database.WorkspaceTable{OwnerID: h.user.ID, OrganizationID: h.org.ID, TemplateID: tmpl.ID})

			created := h.createStateChat(chatstate.CreateChatInput{
				WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
				LastModelConfigID: modelConfig.ID,
				Title:             "workspace agent lookup",
			})

			store := &workspaceLookupErrorStore{Store: h.db, workspaceID: ws.ID, err: tt.lookupErr}
			server := newInternalTestServer(t, store, h.ps, withInternalTestServerTransportFactory(&aibridgeTestFactory{}))
			prepared, err := server.buildTurnEnvironment(h.ctx, generationPrepareInput{Chat: created.Chat, Messages: created.InitialMessages})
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

	h := newTurnEnvHarness(t)
	modelConfig := h.addAIProviderModel(database.AIProviderTypeOpenai, codersdk.AIProviderSettings{}, "gpt-4o-mini", nil)
	parent := dbgen.Chat(t, h.db, database.Chat{
		OrganizationID:    h.org.ID,
		OwnerID:           h.user.ID,
		LastModelConfigID: modelConfig.ID,
	})
	created := h.createStateChat(chatstate.CreateChatInput{
		ParentChatID:      uuid.NullUUID{UUID: parent.ID, Valid: true},
		RootChatID:        uuid.NullUUID{UUID: parent.ID, Valid: true},
		LastModelConfigID: modelConfig.ID,
		Title:             "subagent attribution",
		InitialMessages: []chatstate.Message{
			h.stateMsg(database.ChatMessageRoleUser, modelConfig.ID, mustMarshalText(t, "inspect the workspace")),
		},
	})

	prepared := h.buildTurn(created)

	gatewayKey, err := h.db.GetChatGatewayAPIKey(h.ctx, database.GetChatGatewayAPIKeyParams{
		UserID:    h.user.ID,
		TokenName: GatewayTokenName(h.user.ID),
	})
	require.NoError(t, err)
	require.Equal(t, gatewayKey.ID, prepared.ModelBuildOptions.ActiveAPIKeyID)
}

// TestBuildTurnEnvironmentToolPolicy checks the tools and system overlays each
// chat shape sends to the model. Every chat selects the same MCP servers and
// binds the same workspace, so only the turn policy differs between cases.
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
		ts := httptest.NewServer(mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
			return srv
		}, &mcp.StreamableHTTPOptions{Stateless: true}))
		t.Cleanup(ts.Close)
		return ts.URL
	}
	echoURL := newMCPServerURL("echo", "echo")
	filteredURL := newMCPServerURL("filtered", "visible", "hidden")

	h := newTurnEnvHarness(t)
	// Short owner and workspace names keep the preview address within a DNS label.
	h.user = dbgen.User(t, h.db, database.User{Username: "owner"})
	dbgen.OrganizationMember(t, h.db, database.OrganizationMember{UserID: h.user.ID, OrganizationID: h.org.ID})
	modelOptions, err := json.Marshal(codersdk.ChatModelCallConfig{
		ProviderOptions: &codersdk.ChatModelProviderOptions{
			OpenAI: &codersdk.ChatModelOpenAIProviderOptions{WebSearchEnabled: new(true)},
		},
	})
	require.NoError(t, err)
	modelConfig := h.addAIProviderModel(database.AIProviderTypeOpenai, codersdk.AIProviderSettings{}, "gpt-4o-mini", modelOptions)

	mcpConfig := func(seed database.MCPServerConfig) uuid.UUID {
		seed.OrganizationID = h.org.ID
		seed.CreatedBy = uuid.NullUUID{UUID: h.user.ID, Valid: true}
		return dbgen.MCPServerConfig(t, h.db, seed).ID
	}
	selectedMCP := []uuid.UUID{
		mcpConfig(database.MCPServerConfig{Slug: "approved", Url: echoURL, AllowInPlanMode: true}),
		mcpConfig(database.MCPServerConfig{Slug: "blocked", Url: echoURL}),
		mcpConfig(database.MCPServerConfig{Slug: "filtered", Url: filteredURL, AllowInPlanMode: true, ToolAllowList: []string{"visible"}}),
	}
	mcpConfig(database.MCPServerConfig{Slug: "forced", Url: echoURL, Availability: "force_on"})
	unselectedMCP := mcpConfig(database.MCPServerConfig{Slug: "unselected", Url: echoURL})

	workspace, _, agent := seedWorkspaceBinding(t, h.db, h.user.ID)
	_, err = h.db.UpdateWorkspace(h.ctx, database.UpdateWorkspaceParams{ID: workspace.ID, Name: "ws"})
	require.NoError(t, err)
	workspaceMCPBody, err := protojson.Marshal(&agentproto.MCPServerBody{
		ServerName: "workspace",
		Tools:      []*agentproto.MCPTool{{Name: "echo"}},
	})
	require.NoError(t, err)
	seedAgentContext(h.ctx, t, h.db, agent.ID, "workspace", []byte("workspace"),
		database.WorkspaceAgentContextBodyKindMcpServer, workspaceMCPBody)
	acpBody, err := protojson.Marshal(&agentproto.ACPHarnessBody{Slug: "test", DisplayName: "Test"})
	require.NoError(t, err)
	seedAgentContext(h.ctx, t, h.db, agent.ID, "test", []byte("acp"),
		database.WorkspaceAgentContextBodyKindAcpHarness, acpBody)
	parent := dbgen.Chat(t, h.db, database.Chat{
		OrganizationID:    h.org.ID,
		OwnerID:           h.user.ID,
		LastModelConfigID: modelConfig.ID,
	})
	// Children load inline MCP servers from the root chat; this one does not allow sub-agents.
	dbgen.ChatMCPServer(t, h.db, database.ChatMCPServer{ChatID: parent.ID, Slug: "inline", Url: echoURL})
	// A stored enabled=false must not remove the advisor from root chats.
	advisorConfig, err := json.Marshal(codersdk.AdvisorConfig{Enabled: false, MaxUsesPerRun: 3, MaxOutputTokens: 1024})
	require.NoError(t, err)
	require.NoError(t, h.db.UpsertChatAdvisorConfig(h.ctx, string(advisorConfig)))

	newServer := func(experiments ...codersdk.Experiment) *Server {
		server := newInternalTestServer(t, h.db, h.ps,
			withInternalTestServerTransportFactory(&aibridgeTestFactory{}),
			withInternalTestServerExperiments(append(codersdk.Experiments{codersdk.ExperimentChatInlineMCPServers, codersdk.ExperimentChatACPSubagents}, experiments...)),
		)
		server.mcpHTTPClient = mcpclient.NewHTTPClient(nil, safedial.WithAllowedPrefixes(netip.MustParsePrefix("127.0.0.0/8")))
		return server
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
		name     string
		mode     database.NullChatMode
		planMode database.NullChatPlanMode
		child    bool
		// spawn delegates to a general sub-agent, which must keep the
		// parent's plan mode.
		spawn bool
		// replaceMCP sends a follow-up message that asks to replace the
		// MCP selection before the next turn is prepared.
		replaceMCP bool
		server     *Server
		// preview is part of open_preview's answer for a directory.
		preview string
		// prompt lists the instructions the system prompt must contain;
		// the others in the set must be absent.
		prompt   []string
		want     []string
		dontWant []string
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
		{
			name:     "RootWithoutExperiment",
			server:   noExperimentServer,
			prompt:   []string{advisorGuidance, acpSubagentPromptBlock},
			want:     []string{"create_workspace", chatadvisor.ToolName},
			dontWant: []string{"open_preview"},
		},
		{
			name:    "RootPreview",
			server:  previewServer,
			preview: `"preview_slug":"preview--0123abcd"`,
			prompt:  []string{advisorGuidance, acpSubagentPromptBlock},
			want:    []string{chatadvisor.ToolName},
		},
		{
			name:    "RootWithoutPreviews",
			server:  unavailableServer,
			preview: "previews need a wildcard app hostname",
			prompt:  []string{advisorGuidance, acpSubagentPromptBlock},
			want:    []string{chatadvisor.ToolName},
		},
		{
			name:     "GeneralChild",
			child:    true,
			want:     []string{"read_file", "write_file", "edit_files", "execute"},
			dontWant: append([]string{"ask_user_question", "open_preview", chatadvisor.ToolName}, rootOnlyTools...),
		},
		{
			name:     "PlanRoot",
			planMode: plan,
			spawn:    true,
			prompt:   []string{planRootOverlay, proposePlan},
			want: []string{
				"write_file", "edit_files", "execute", "process_output", "ask_user_question", "propose_plan",
				"spawn_agent", "approved__echo", "filtered__visible", "inline__echo",
			},
			dontWant: []string{
				"open_preview", "blocked__echo", "filtered__hidden", "forced__echo", "workspace__echo", "web_search", chatadvisor.ToolName,
			},
		},
		{
			name:     "PlanChild",
			planMode: plan,
			child:    true,
			prompt:   []string{planChildOverlay},
			want:     []string{"read_file", "execute", "process_output"},
			dontWant: []string{
				"write_file", "edit_files", "ask_user_question", "approved__echo", "inline__echo",
				"workspace__echo", "web_search", chatadvisor.ToolName,
			},
		},
		{
			name:   "ExploreRoot",
			mode:   explore,
			prompt: []string{exploreOverlay},
			want:   []string{"read_file", "execute", "process_output"},
			dontWant: []string{
				"write_file", "edit_files", "open_preview", "approved__echo", "blocked__echo", "forced__echo", "inline__echo",
				"workspace__echo", "web_search", chatadvisor.ToolName,
			},
		},
		{
			name:   "ExploreChild",
			mode:   explore,
			child:  true,
			prompt: []string{exploreOverlay},
			want: []string{
				"read_file", "execute", "process_output", "approved__echo", "blocked__echo", "filtered__visible",
				"web_search",
			},
			dontWant: []string{
				"write_file", "edit_files", "spawn_agent", "wait_agent", "unselected__echo", "forced__echo",
				"inline__echo", "workspace__echo", chatadvisor.ToolName,
			},
		},
		{
			name:       "ExploreChildAfterMCPReplacement",
			mode:       explore,
			child:      true,
			replaceMCP: true,
			prompt:     []string{exploreOverlay},
			want:       []string{"approved__echo", "blocked__echo", "filtered__visible"},
			dontWant:   []string{"unselected__echo"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			ctx := chatdTestContext(t)
			input := chatstate.CreateChatInput{
				OrganizationID:    h.org.ID,
				OwnerID:           h.user.ID,
				WorkspaceID:       uuid.NullUUID{UUID: workspace.ID, Valid: true},
				AgentID:           uuid.NullUUID{UUID: agent.ID, Valid: true},
				LastModelConfigID: modelConfig.ID,
				Title:             tt.name,
				Mode:              tt.mode,
				PlanMode:          tt.planMode,
				MCPServerIDs:      selectedMCP,
				ClientType:        database.ChatClientTypeApi,
				InitialMessages: []chatstate.Message{
					h.stateMsg(database.ChatMessageRoleUser, modelConfig.ID, mustMarshalText(t, "list your tools")),
				},
			}
			if tt.child {
				input.ParentChatID = uuid.NullUUID{UUID: parent.ID, Valid: true}
				input.RootChatID = input.ParentChatID
			}
			if tt.replaceMCP {
				// A waiting chat appends the follow-up message to the
				// history instead of queueing it.
				input.InitialStatus = database.ChatStatusWaiting
			}
			created, err := chatstate.CreateChat(ctx, h.db, h.ps, input)
			require.NoError(t, err)
			if !tt.child {
				dbgen.ChatMCPServer(t, h.db, database.ChatMCPServer{ChatID: created.Chat.ID, Slug: "inline", Url: echoURL})
			}

			chat, messages := created.Chat, created.InitialMessages
			if tt.planMode.Valid {
				_, err = server.SendMessage(ctx, SendMessageOptions{
					ChatID:       chat.ID,
					Content:      []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")},
					BusyBehavior: SendMessageBusyBehaviorQueue,
				})
				require.NoError(t, err)
				chat, err = h.db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.Equal(t, tt.planMode, chat.PlanMode)
			}
			if tt.replaceMCP {
				_, err = server.SendMessage(ctx, SendMessageOptions{
					ChatID:       chat.ID,
					CreatedBy:    h.user.ID,
					Content:      []codersdk.ChatMessagePart{codersdk.ChatMessageText("use the other server")},
					MCPServerIDs: &[]uuid.UUID{unselectedMCP},
				})
				require.NoError(t, err)
				chat, err = h.db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				require.ElementsMatch(t, selectedMCP, chat.MCPServerIDs)
				messages, err = h.db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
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
				previewServer.agentConnFn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					return conn, func() {}, nil
				}
			}
			env, err := turnServer.buildTurnEnvironment(ctx, generationPrepareInput{
				Chat:     chat,
				Messages: messages,
			})
			require.NoError(t, err)
			t.Cleanup(env.Close)

			var offered []string
			for _, definition := range chatloop.BuildToolDefinitions(env.Tools, env.ActiveTools, env.ProviderTools) {
				offered = append(offered, definition.GetName())
			}
			// Deferred MCP tools reach the model through the find_tools catalog.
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
				// Excluded MCP tools must be absent from the toolset, not only from the offered definitions.
				if strings.Contains(name, "__") {
					require.False(t, loaded[name], name)
				}
			}
			// chatloop offers every registered tool when the active list is
			// empty, so an Explore child must not register a tool it hides.
			if tt.child && tt.mode == explore {
				var hidden []string
				for _, tool := range env.Tools {
					if name := tool.Info().Name; !slices.Contains(offered, name) {
						hidden = append(hidden, name)
					}
				}
				require.Empty(t, hidden)
			}
			if slices.Contains(tt.want, chatadvisor.ToolName) {
				require.Equal(t, map[string]bool{chatadvisor.ToolName: true}, env.ExclusiveToolNames)
			} else {
				require.Empty(t, env.ExclusiveToolNames)
			}

			systemText := collectSystemPromptText(env.Prompt, "")
			for _, instruction := range []string{exploreOverlay, planRootOverlay, planChildOverlay, proposePlan, advisorGuidance, acpSubagentPromptBlock} {
				require.Equal(t, slices.Contains(tt.prompt, instruction), strings.Contains(systemText, instruction), instruction)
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
					ID:    uuid.NewString(),
					Name:  spawnAgentToolName,
					Input: `{"type":"general","prompt":"inspect the codebase","title":"sub"}`,
				})
				require.NoError(t, err)
				childID := requireSpawnAgentChildChatID(t, response)
				child, err := h.db.GetChatByID(ctx, childID)
				require.NoError(t, err)
				require.Equal(t, chat.PlanMode, child.PlanMode)
			}
		})
	}
}

func TestCreateExploreChatPreservesMCPSelection(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	config := dbgen.MCPServerConfig(t, env.db, database.MCPServerConfig{
		OrganizationID: env.org.ID,
		CreatedBy:      uuid.NullUUID{UUID: env.user.ID, Valid: true},
	})

	storedChat := env.createChat("root-explore", func(o *CreateOptions) {
		o.ChatMode = database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}
		o.MCPServerIDs = []uuid.UUID{config.ID}
		o.InitialUserContent = []codersdk.ChatMessagePart{codersdk.ChatMessageText("inspect the codebase")}
	})
	require.ElementsMatch(t, []uuid.UUID{config.ID}, storedChat.MCPServerIDs)
}

// TestDeriveFinalTurnRunResult exercises the re-derivation path that replaces
// the old in-memory generationSideEffects stash. The server here never ran
// buildTurnEnvironment, so a passing test proves the finish-turn inputs are
// rebuilt purely from persisted state.
func TestDeriveFinalTurnRunResult(t *testing.T) {
	t.Parallel()

	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})

	// setup seeds an OpenAI provider with one enabled config per model. The
	// first model is the chat's default model; the rest are extra enabled
	// configs, returned by model name.
	setup := func(t *testing.T, chatModel string, extraModels ...string) (*turnEnvHarness, database.Chat, map[string]database.ChatModelConfig) {
		t.Helper()
		h := newTurnEnvHarness(t)
		// Remove the seeded default model so this test's chatModel is the
		// only default config in the organization.
		_, err := h.db.DeleteChatModelConfigByID(h.ctx, h.model.ID)
		require.NoError(t, err)
		dbgen.ChatProvider(t, h.db, database.ChatProvider{
			Provider:    "openai",
			DisplayName: "OpenAI",
			APIKey:      "test-key",
			Enabled:     true,
			CreatedBy:   uuid.NullUUID{UUID: h.user.ID, Valid: true},
		})
		insertModel := func(model string, isDefault bool) database.ChatModelConfig {
			return dbgen.ChatModelConfig(t, h.db, database.ChatModelConfig{
				Model:          model,
				DisplayName:    model,
				Options:        json.RawMessage(`{"openai_config":{"use_responses_api":false}}`),
				OrganizationID: h.org.ID,
			}, func(p *database.InsertChatModelConfigParams) {
				p.Enabled = true
				p.IsDefault = isDefault
			})
		}
		modelCfg := insertModel(chatModel, true)
		extra := make(map[string]database.ChatModelConfig, len(extraModels))
		for _, model := range extraModels {
			extra[model] = insertModel(model, false)
		}

		created := h.createStateChat(chatstate.CreateChatInput{
			LastModelConfigID: modelCfg.ID,
			Title:             "derive-chat",
			ClientType:        database.ChatClientTypeUi,
			InitialStatus:     database.ChatStatusRunning,
			InitialMessages: []chatstate.Message{
				h.stateMsg(database.ChatMessageRoleUser, modelCfg.ID, mustMarshalText(t, "what is the answer?")),
			},
		})
		return h, created.Chat, extra
	}

	commitAssistant := func(t *testing.T, h *turnEnvHarness, chat database.Chat, text string) {
		t.Helper()
		machine := chatstate.NewChatMachine(h.db, h.ps, chat.ID)
		_, err := machine.Update(h.ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.CommitStep(chatstate.CommitStepInput{
				Messages: []chatstate.Message{assistantTextMessage(t, text, chat.LastModelConfigID)},
			})
			return err
		})
		require.NoError(t, err)
	}

	t.Run("WaitingDerivesFromHistory", func(t *testing.T) {
		t.Parallel()
		h, chat, _ := setup(t, "gpt-4o-mini")
		commitAssistant(t, h, chat, "the answer is 42")

		rows, err := h.db.GetChatMessagesForPromptByChatID(h.ctx, chat.ID)
		require.NoError(t, err)
		require.NotEmpty(t, rows)
		var lastUserID int64
		for _, row := range rows {
			if row.Role == database.ChatMessageRoleUser {
				lastUserID = row.ID
			}
		}
		tipID := rows[len(rows)-1].ID

		chat.Status = database.ChatStatusWaiting
		result := h.server.deriveFinalTurnRunResult(h.ctx, chat, logger)

		require.Equal(t, "the answer is 42", result.FinalAssistantText)
		require.Equal(t, lastUserID, result.TriggerMessageID)
		require.Equal(t, tipID, result.HistoryTipMessageID)
		require.NotNil(t, result.StatusLabelCall)
		require.True(t, result.StatusLabelCall.model.Valid())
		require.Equal(t, "openai", result.StatusLabelCall.resolvedProvider)
		require.Equal(t, "gpt-4o-mini", result.StatusLabelCall.resolvedModel)
		require.JSONEq(t, `{"openai_config":{"use_responses_api":false}}`, string(result.StatusLabelCall.dbConfig.Options))
	})

	// A paused chat also finished its turn, so it gets the same
	// status label call as a waiting one.
	t.Run("PausedDerivesFromHistory", func(t *testing.T) {
		t.Parallel()
		h, chat, _ := setup(t, "gpt-4o-mini")
		commitAssistant(t, h, chat, "the answer is 42")

		chat.Status = database.ChatStatusPaused
		result := h.server.deriveFinalTurnRunResult(h.ctx, chat, logger)

		require.Equal(t, "the answer is 42", result.FinalAssistantText)
		require.NotNil(t, result.StatusLabelCall)
		require.Equal(t, "gpt-4o-mini", result.StatusLabelCall.resolvedModel)
	})

	// The status label is a structured side call, so it must prefer the
	// title generation model over a chat model that may reject forced tools.
	t.Run("WaitingPrefersSmallModelOverChatModel", func(t *testing.T) {
		t.Parallel()
		h, chat, extra := setup(t, "gpt-4.1", "gpt-4o-mini")
		commitAssistant(t, h, chat, "the answer is 42")

		chat.Status = database.ChatStatusWaiting
		result := h.server.deriveFinalTurnRunResult(h.ctx, chat, logger)

		require.NotNil(t, result.StatusLabelCall)
		require.Equal(t, extra["gpt-4o-mini"].ID, result.StatusLabelCall.dbConfig.ID)
		require.Equal(t, "gpt-4o-mini", result.StatusLabelCall.resolvedModel)
	})

	t.Run("WaitingPrefersTitleGenerationOverride", func(t *testing.T) {
		t.Parallel()
		h, chat, extra := setup(t, "gpt-4.1", "gpt-4o-mini", "gpt-4.1-nano")
		commitAssistant(t, h, chat, "the answer is 42")
		upsertInternalChatOrganizationModelOverride(
			t, h.db, chat.OrganizationID,
			codersdk.ChatModelOverrideContextTitleGeneration,
			extra["gpt-4.1-nano"].ID.String(),
		)

		chat.Status = database.ChatStatusWaiting
		result := h.server.deriveFinalTurnRunResult(h.ctx, chat, logger)

		require.NotNil(t, result.StatusLabelCall)
		require.Equal(t, extra["gpt-4.1-nano"].ID, result.StatusLabelCall.dbConfig.ID)
		require.Equal(t, "gpt-4.1-nano", result.StatusLabelCall.resolvedModel)
	})

	emptyCases := []struct {
		name            string
		commitAssistant bool
		status          database.ChatStatus
	}{
		{name: "NonWaitingReturnsEmpty", commitAssistant: true, status: database.ChatStatusError},
		// No assistant message was committed, so there is nothing to label.
		{name: "WaitingWithoutAssistantReturnsEmpty", status: database.ChatStatusWaiting},
	}
	for _, tc := range emptyCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h, chat, _ := setup(t, "gpt-4o-mini")
			if tc.commitAssistant {
				commitAssistant(t, h, chat, "the answer is 42")
			}
			chat.Status = tc.status
			require.Equal(t, runChatResult{}, h.server.deriveFinalTurnRunResult(h.ctx, chat, logger))
		})
	}

	t.Run("ModelResolveErrorKeepsTextAndIDs", func(t *testing.T) {
		t.Parallel()
		h := &turnEnvHarness{internalTestEnv: newInternalTestEnv(t)}
		provider := insertInternalAIProvider(t, h.db, database.AIProviderTypeOpenai, "provider-api-key", false)
		modelCfg := dbgen.ChatModelConfig(t, h.db, database.ChatModelConfig{
			Model:          "gpt-4o-mini",
			DisplayName:    "gpt-4o-mini",
			AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
			OrganizationID: h.org.ID,
		})

		created := h.createStateChat(chatstate.CreateChatInput{
			LastModelConfigID: modelCfg.ID,
			Title:             "derive-chat-error",
			ClientType:        database.ChatClientTypeUi,
			InitialStatus:     database.ChatStatusRunning,
			InitialMessages: []chatstate.Message{
				h.stateMsg(database.ChatMessageRoleUser, modelCfg.ID, mustMarshalText(t, "what is the answer?")),
			},
		})
		chat := created.Chat
		commitAssistant(t, h, chat, "the answer is 42")

		chat.Status = database.ChatStatusWaiting
		result := h.server.deriveFinalTurnRunResult(h.ctx, chat, logger)

		require.Equal(t, "the answer is 42", result.FinalAssistantText)
		require.NotZero(t, result.TriggerMessageID)
		require.NotZero(t, result.HistoryTipMessageID)
		require.Nil(t, result.StatusLabelCall)
	})
}

// TestLatestPromptUsage verifies the compaction path reads the last
// persisted assistant usage, not a cumulative sum across steps.
// This is the chatd side of AIGOV-585: the issue blamed chatd for
// summing usage across steps, but latestPromptUsage returns the
// single most-recent non-zero usage. The real bug was in the
// aibridge streaming interceptor (fixed in ad100452d4).
func TestLatestPromptUsage(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		messages []database.ChatMessage
		want     fantasy.Usage
		msg      string
	}{
		{
			// Three-step agentic turn: each step re-sends the whole
			// conversation, so InputTokens are 5000, 5200, 5400.
			// A sum would be 15600; the correct answer is 5400.
			name: "returns last assistant step not a sum",
			messages: []database.ChatMessage{
				dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hi")),
				withUsage(dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("step1")), 5000, 0),
				dbMessage(t, 3, database.ChatMessageRoleTool, false, codersdk.ChatMessageText("result")),
				withUsage(dbMessage(t, 4, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("step2")), 5200, 0),
				dbMessage(t, 5, database.ChatMessageRoleTool, false, codersdk.ChatMessageText("result")),
				withUsage(dbMessage(t, 6, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("step3")), 5400, 0),
			},
			want: fantasy.Usage{InputTokens: 5400},
			msg:  "must return the last step's usage, not the sum across steps",
		},
		{
			name: "returns zero when no messages have usage",
			messages: []database.ChatMessage{
				dbMessage(t, 1, database.ChatMessageRoleUser, false, codersdk.ChatMessageText("hi")),
				dbMessage(t, 2, database.ChatMessageRoleAssistant, false, codersdk.ChatMessageText("hi")),
			},
		},
		{
			name: "returns zero for empty message list",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			usage := latestPromptUsage(tt.messages)
			if tt.msg != "" {
				assert.Equal(t, tt.want.InputTokens, usage.InputTokens, tt.msg)
				return
			}
			assert.Equal(t, tt.want, usage)
		})
	}
}

// TestShouldCompactPromptUsage verifies the compaction threshold decision
// is correct for both the inflated values the aibridge bug produced and
// accurate per-step values.
func TestShouldCompactPromptUsage(t *testing.T) {
	t.Parallel()

	const contextLimit = int64(262144) // 256K, as in the poolside report

	tests := []struct {
		name      string
		usage     fantasy.Usage
		limit     int64
		threshold int32
		want      bool
	}{
		{
			// 417,012 tokens: what the aibridge cross-chunk sum bug
			// produced for a ~6,000-token conversation.
			name:      "inflated cumulative usage triggers compaction",
			usage:     fantasy.Usage{InputTokens: 417012, TotalTokens: 418846},
			limit:     contextLimit,
			threshold: 80,
			want:      true,
		},
		{
			name:      "correct per-step usage does not trigger",
			usage:     fantasy.Usage{InputTokens: 6000, TotalTokens: 6030},
			limit:     contextLimit,
			threshold: 80,
			want:      false,
		},
		{
			name:      "threshold 100 disables compaction",
			usage:     fantasy.Usage{InputTokens: 500000},
			limit:     contextLimit,
			threshold: 100,
			want:      false,
		},
		{
			name:      "zero context limit disables compaction",
			usage:     fantasy.Usage{InputTokens: 6000},
			limit:     0,
			threshold: 80,
			want:      false,
		},
		{
			// 211,000 / 262,144 = ~80.5%
			name: "counts cache read and creation tokens",
			usage: fantasy.Usage{
				InputTokens:         6000,
				CacheReadTokens:     200000,
				CacheCreationTokens: 5000,
			},
			limit:     contextLimit,
			threshold: 80,
			want:      true,
		},
		{
			name:      "falls back to TotalTokens when granular fields are missing",
			usage:     fantasy.Usage{TotalTokens: 211000},
			limit:     contextLimit,
			threshold: 80,
			want:      true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tt.want, shouldCompactPromptUsage(tt.usage, tt.limit, tt.threshold))
		})
	}
}

func TestBindingCompactionTriggerSource(t *testing.T) {
	t.Parallel()

	// Rows must match the binding tests in
	// site/src/pages/AgentsPage/compactionTriggers.test.ts.

	trigger := func(threshold int32, limit int64) compactionTrigger {
		return compactionTrigger{thresholdPercent: threshold, contextLimit: limit}
	}
	override := func(limit int64) compactionTrigger {
		return trigger(compactionOverrideWindowPercent, limit)
	}

	cases := []struct {
		name     string
		chat     compactionTrigger
		override compactionTrigger
		want     compactionTriggerSource
	}{
		{
			name:     "lower override point wins",
			chat:     trigger(70, 200_000),
			override: override(32_000),
			want:     compactionTriggerSourceOrganization,
		},
		{
			name:     "lower chat point wins over higher override point",
			chat:     trigger(70, 80_000),
			override: override(80_000),
			want:     compactionTriggerSourceChat,
		},
		{
			name:     "tie prefers the chat trigger",
			chat:     trigger(80, 100_000),
			override: override(100_000),
			want:     compactionTriggerSourceChat,
		},
		{
			name:     "chat trigger disabled by threshold 100 yields override",
			chat:     trigger(100, 200_000),
			override: override(32_000),
			want:     compactionTriggerSourceOrganization,
		},
		{
			name:     "chat trigger disabled by zero limit yields override",
			chat:     trigger(70, 0),
			override: override(32_000),
			want:     compactionTriggerSourceOrganization,
		},
		{
			name:     "override disabled by zero limit yields chat",
			chat:     trigger(70, 200_000),
			override: override(0),
			want:     compactionTriggerSourceChat,
		},
		{
			name:     "both disabled yields chat",
			chat:     trigger(100, 200_000),
			override: override(0),
			want:     compactionTriggerSourceChat,
		},
		{
			name:     "chat threshold zero fires immediately and wins",
			chat:     trigger(0, 200_000),
			override: override(32_000),
			want:     compactionTriggerSourceChat,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, bindingCompactionTriggerSource(tc.chat, tc.override))
		})
	}
}

func TestEnabledMCPServerConfigsForChatOrg(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	setupCtx := testutil.Context(t, testutil.WaitShort)
	defaultOrg, err := db.GetDefaultOrganization(setupCtx)
	require.NoError(t, err)
	user := dbgen.User(t, db, database.User{})

	newOrgWithConfig := func(t *testing.T) (database.Organization, database.MCPServerConfig) {
		t.Helper()
		org := dbgen.Organization(t, db, database.Organization{})
		cfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: org.ID,
			Enabled:        true,
		})
		return org, cfg
	}

	t.Run("DefaultOrgConfigExcluded", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		// Configs resolve only within the chat's organization.
		chatOrg, chatOrgCfg := newOrgWithConfig(t)
		defaultOrgCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: defaultOrg.ID,
			Enabled:        true,
		})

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
		// dbgen.MCPServerConfig defaults Enabled to true, so insert the
		// disabled config directly.
		chatOrg := dbgen.Organization(t, db, database.Organization{})
		disabledCfg, err := db.InsertMCPServerConfig(ctx, database.InsertMCPServerConfigParams{
			ID:                       uuid.New(),
			OrganizationID:           chatOrg.ID,
			DisplayName:              "Disabled MCP Server",
			Slug:                     testutil.GetRandomName(t),
			Url:                      "https://mcp.example.com",
			Transport:                "streamable_http",
			AuthType:                 "none",
			OAuth2ClientRegistration: "manual",
			ToolAllowList:            []string{},
			ToolDenyList:             []string{},
			Availability:             "default_off",
			Enabled:                  false,
			CreatedBy:                user.ID,
			UpdatedBy:                user.ID,
		})
		require.NoError(t, err)

		configs, err := enabledMCPServerConfigsForChatOrg(ctx, db, chatOrg.ID, []uuid.UUID{disabledCfg.ID})
		require.NoError(t, err)
		require.Empty(t, configs)
	})

	t.Run("DuplicateIDsYieldOneConfigPerUniqueID", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		// The ID array may contain duplicates, but the query returns one row
		// per unique ID ordered by display_name.
		chatOrg, cfgA := newOrgWithConfig(t)
		cfgB := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: chatOrg.ID,
			Enabled:        true,
		})

		// The requested order is the reverse of display_name order to
		// prove the output ordering comes from the SQL, not the request.
		requested := []uuid.UUID{cfgB.ID, cfgA.ID, cfgB.ID, cfgA.ID}

		configs, err := enabledMCPServerConfigsForChatOrg(ctx, db, chatOrg.ID, requested)
		require.NoError(t, err)
		require.Len(t, configs, 2)
		gotIDs := []uuid.UUID{configs[0].ID, configs[1].ID}
		wantOrder := []uuid.UUID{cfgA.ID, cfgB.ID}
		if cfgA.DisplayName > cfgB.DisplayName {
			wantOrder = []uuid.UUID{cfgB.ID, cfgA.ID}
		}
		require.Equal(t, wantOrder, gotIDs, "output must follow display_name order, not request order")
	})

	t.Run("ChatOrgWithNoConfigs", func(t *testing.T) {
		t.Parallel()

		ctx := testutil.Context(t, testutil.WaitShort)
		chatOrg := dbgen.Organization(t, db, database.Organization{})
		defaultOrgCfg := dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
			OrganizationID: defaultOrg.ID,
			Enabled:        true,
		})

		configs, err := enabledMCPServerConfigsForChatOrg(ctx, db, chatOrg.ID, []uuid.UUID{defaultOrgCfg.ID})
		require.NoError(t, err)
		require.Empty(t, configs)
	})
}
