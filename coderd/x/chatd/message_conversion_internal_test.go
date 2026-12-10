package chatd

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestBuildAssistantParts_PromotesToolAttachments(t *testing.T) {
	t.Parallel()

	fileID1 := uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
	fileID2 := uuid.MustParse("bbbbbbbb-cccc-dddd-eeee-ffffffffffff")
	toolCallAt := time.Date(2026, time.April, 10, 0, 0, 0, 0, time.UTC)

	attachmentResult := func(callID, toolName, body string, fileID uuid.UUID, mediaType, name string) fantasy.ToolResultContent {
		resp := chattool.WithAttachments(fantasy.NewTextResponse(body), chattool.AttachmentMetadata{
			FileID:    fileID,
			MediaType: mediaType,
			Name:      name,
		})
		return fantasy.ToolResultContent{ToolCallID: callID, ToolName: toolName, ClientMetadata: resp.Metadata}
	}

	tests := []struct {
		name      string
		text      string
		results   []fantasy.ToolResultContent
		step      stepData
		wantFile  uuid.UUID
		wantMedia string
		wantName  string
	}{
		{
			name:      "ToolAttachment",
			text:      "Here is the screenshot.",
			results:   []fantasy.ToolResultContent{attachmentResult("call-1", "computer", `{"ok":true}`, fileID1, "image/png", "screenshot.png")},
			step:      stepData{ToolCallCreatedAt: map[string]time.Time{"call-1": toolCallAt}},
			wantFile:  fileID1,
			wantMedia: "image/png",
			wantName:  "screenshot.png",
		},
		{
			name:      "ProposePlanAttachment",
			text:      "Here is the proposed plan.",
			results:   []fantasy.ToolResultContent{attachmentResult("call-plan", "propose_plan", `{"ok":true,"kind":"plan"}`, fileID2, "text/markdown", "PLAN.md")},
			wantFile:  fileID2,
			wantMedia: "text/markdown",
			wantName:  "PLAN.md",
		},
		{
			name: "InvalidAttachmentMetadataSkipsOnlyBrokenResult",
			text: "Here are the results.",
			results: []fantasy.ToolResultContent{
				attachmentResult("call-good", "computer", `{"ok":true}`, fileID1, "image/png", "good.png"),
				{
					ToolCallID:     "call-bad",
					ToolName:       "attach_file",
					ClientMetadata: `{"attachments":[{"file_id":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"}]}`,
				},
			},
			wantFile:  fileID1,
			wantMedia: "image/png",
			wantName:  "good.png",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parts := buildAssistantParts(testutil.Logger(t), []fantasy.Content{fantasy.TextContent{Text: tc.text}}, tc.results, tc.step, nil, nil)
			require.Len(t, parts, 2)
			require.Equal(t, codersdk.ChatMessagePartTypeText, parts[0].Type)
			require.Equal(t, tc.text, parts[0].Text)
			require.Equal(t, codersdk.ChatMessagePartTypeFile, parts[1].Type)
			require.Equal(t, uuid.NullUUID{UUID: tc.wantFile, Valid: true}, parts[1].FileID)
			require.Equal(t, tc.wantMedia, parts[1].MediaType)
			require.Equal(t, tc.wantName, parts[1].Name)
		})
	}
}

func TestBuildAssistantParts_ReasoningTimestamps(t *testing.T) {
	t.Parallel()

	startedAt1 := time.Date(2026, time.April, 10, 12, 0, 0, 0, time.UTC)
	completedAt1 := startedAt1.Add(500 * time.Millisecond)
	startedAt2 := completedAt1.Add(time.Second)
	completedAt2 := startedAt2.Add(750 * time.Millisecond)

	type wantPart struct {
		typ         codersdk.ChatMessagePartType
		text        string
		createdAt   *time.Time
		completedAt *time.Time
	}

	tests := []struct {
		name    string
		content []fantasy.Content
		step    stepData
		want    []wantPart
	}{
		{
			// Interleave reasoning blocks with a text block to confirm the
			// index walks reasoning content in occurrence order without
			// being thrown off by non-reasoning entries.
			name: "InterleavedReasoningAndText",
			content: []fantasy.Content{
				fantasy.ReasoningContent{Text: "first thought"},
				fantasy.TextContent{Text: "intermission"},
				fantasy.ReasoningContent{Text: "second thought"},
			},
			step: stepData{
				ReasoningStartedAt:   []time.Time{startedAt1, startedAt2},
				ReasoningCompletedAt: []time.Time{completedAt1, completedAt2},
			},
			want: []wantPart{
				{typ: codersdk.ChatMessagePartTypeReasoning, text: "first thought", createdAt: &startedAt1, completedAt: &completedAt1},
				{typ: codersdk.ChatMessagePartTypeText, text: "intermission"},
				{typ: codersdk.ChatMessagePartTypeReasoning, text: "second thought", createdAt: &startedAt2, completedAt: &completedAt2},
			},
		},
		{
			// Missing completion timestamps must remain nil rather than being
			// serialized as the Go zero time.
			name:    "PartialTimestamps",
			content: []fantasy.Content{fantasy.ReasoningContent{Text: "incomplete thought"}},
			step: stepData{
				ReasoningStartedAt:   []time.Time{startedAt1},
				ReasoningCompletedAt: []time.Time{{}},
			},
			want: []wantPart{
				{typ: codersdk.ChatMessagePartTypeReasoning, text: "incomplete thought", createdAt: &startedAt1},
			},
		},
		{
			// Legacy persisted steps and steps that never observed a
			// reasoning block carry empty timestamp slices. The helper must
			// leave CreatedAt and CompletedAt nil instead of panicking on
			// the out-of-range index.
			name:    "MissingTimestamps",
			content: []fantasy.Content{fantasy.ReasoningContent{Text: "no timestamps recorded"}},
			want: []wantPart{
				{typ: codersdk.ChatMessagePartTypeReasoning, text: "no timestamps recorded"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parts := buildAssistantParts(testutil.Logger(t), tc.content, nil, tc.step, nil, nil)
			require.Len(t, parts, len(tc.want))
			for i, want := range tc.want {
				require.Equal(t, want.typ, parts[i].Type)
				require.Equal(t, want.text, parts[i].Text)
				require.Equal(t, want.createdAt, parts[i].CreatedAt)
				require.Equal(t, want.completedAt, parts[i].CompletedAt)
			}
		})
	}
}

func convertToPromptJSON(t *testing.T, ctx context.Context, logger slog.Logger, messages []chatstate.Message) string {
	t.Helper()
	rows := make([]database.ChatMessage, 0, len(messages))
	for _, message := range messages {
		rows = append(rows, database.ChatMessage{
			Role:           message.Role,
			Content:        message.Content,
			Visibility:     message.Visibility,
			ContentVersion: message.ContentVersion,
		})
	}
	prompt, err := chatprompt.ConvertMessagesWithFiles(ctx, rows, nil, logger, nil, uuid.NullUUID{})
	require.NoError(t, err)
	encoded, err := json.Marshal(prompt)
	require.NoError(t, err)
	return string(encoded)
}

func TestACPResultProjectionsCommit(t *testing.T) {
	t.Parallel()

	model := json.RawMessage(`{"response":"answer"}`)
	user := json.RawMessage(`{"messages":[{"role":"assistant","content":[{"type":"reasoning","text":"private reasoning"}]}]}`)
	response := chattool.WithUserResult(fantasy.NewTextResponse(string(model)), user)
	result := fantasy.ToolResultContent{
		ToolCallID:     "wait",
		ToolName:       "acp_wait_agent",
		Result:         fantasy.ToolResultOutputContentText{Text: string(model)},
		ClientMetadata: response.Metadata,
	}
	call := fantasy.ToolCallContent{
		ToolCallID: "wait",
		ToolName:   "acp_wait_agent",
		Input:      `{"harness_id":"test","session_id":"x","working_directory":"/work"}`,
	}
	commit := commitStep(t, buildCommitStepMessagesInput{
		step: stepData{Content: []fantasy.Content{call, result}},
	})
	require.Len(t, commit.Messages, 3)
	require.Equal(t, database.ChatMessageVisibilityUser, commit.Messages[1].Visibility)
	require.Equal(t, database.ChatMessageVisibilityModel, commit.Messages[2].Visibility)
	require.Contains(t, string(commit.Messages[1].Content.RawMessage), "private reasoning")
	require.NotContains(t, string(commit.Messages[2].Content.RawMessage), "private reasoning")
	require.JSONEq(t, string(model), string(parseMessageParts(t, commit.Messages[2].Role, commit.Messages[2].Content)[0].Result))

	// Generation and compaction both consume this conversion of prompt rows.
	encoded := convertToPromptJSON(t, context.Background(), slog.Make(), commit.Messages)
	require.NotContains(t, encoded, "private reasoning")
	require.Contains(t, encoded, "answer")
}

func TestACPResultProjectionsInterrupt(t *testing.T) {
	t.Parallel()

	model := json.RawMessage(`{"response":"answer"}`)
	user := json.RawMessage(`{"messages":[{"role":"assistant","content":[{"type":"reasoning","text":"private reasoning"}]}]}`)
	tool := fantasy.NewAgentTool("acp_wait_agent", "test tool", func(context.Context, struct{}, fantasy.ToolCall) (fantasy.ToolResponse, error) {
		return chattool.WithUserResult(fantasy.NewTextResponse(string(model)), user), nil
	})
	clock := quartz.NewMock(t)
	buffer := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock})
	t.Cleanup(buffer.Close)
	key := messagepartbuffer.Key{
		ChatID:            uuid.New(),
		HistoryVersion:    1,
		GenerationAttempt: 1,
	}
	require.NoError(t, buffer.CreateEpisode(key))
	args := json.RawMessage(`{"harness_id":"test","session_id":"x","working_directory":"/work"}`)
	require.NoError(t, buffer.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageToolCall("wait", "acp_wait_agent", args)))
	_, err := chatloop.ExecuteLocalTools(t.Context(), chatloop.ExecuteLocalToolsOptions{
		Clock:       clock,
		Tools:       []fantasy.AgentTool{tool},
		ActiveTools: []string{"acp_wait_agent"},
		ToolCalls:   []fantasy.ToolCallContent{{ToolCallID: "wait", ToolName: "acp_wait_agent", Input: string(args)}},
		PublishMessagePart: func(role codersdk.ChatMessageRole, part codersdk.ChatMessagePart) {
			require.NoError(t, buffer.AddPart(key, role, part))
		},
		Logger: testutil.Logger(t),
	})
	require.NoError(t, err)

	// Interrupt after the result is published but before the step commits.
	require.NoError(t, buffer.CloseEpisode(key))
	parts, err := buffer.GetParts(key)
	require.NoError(t, err)
	require.Len(t, parts, 2)
	require.JSONEq(t, string(user), string(parts[1].MessagePart.Result))
	partial := partialMessages(t, bufferedPartsToPartialMessagesInput{
		parts:         parts,
		logger:        testutil.Logger(t),
		interruptedAt: clock.Now(),
	})
	require.Len(t, partial, 3)
	require.Equal(t, database.ChatMessageVisibilityUser, partial[1].Visibility)
	userPart := parseMessageParts(t, partial[1].Role, partial[1].Content)[0]
	require.JSONEq(t, string(user), string(userPart.Result))
	require.False(t, userPart.IsError)
	require.Equal(t, database.ChatMessageVisibilityModel, partial[2].Visibility)
	modelPart := parseMessageParts(t, partial[2].Role, partial[2].Content)[0]
	require.Equal(t, "wait", modelPart.ToolCallID)
	require.Equal(t, "acp_wait_agent", modelPart.ToolName)
	require.True(t, modelPart.IsError)
	require.JSONEq(t, `{"error":"tool call was interrupted"}`, string(modelPart.Result))
	require.Equal(t, userPart.CreatedAt, modelPart.CreatedAt)

	encoded := convertToPromptJSON(t, t.Context(), testutil.Logger(t), partial)
	require.NotContains(t, encoded, "private reasoning")
	require.Contains(t, encoded, "tool call was interrupted")
}
