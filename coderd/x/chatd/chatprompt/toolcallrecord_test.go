package chatprompt_test

import (
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestToolCallRecordRoundTripAndNUL(t *testing.T) {
	t.Parallel()

	mcpID := uuid.New()
	in := chatprompt.ToolCallRecord{
		Response: fantasy.ToolResponse{
			Type:      "image",
			Content:   "hello\x00world",
			Metadata:  "{\"note\":\"a\x00b\"}",
			Data:      []byte{0x89, 'P', 'N', 'G'},
			MediaType: "image/png",
			Filename:  "shot\x00.png",
		},
		ProviderMetadata:  json.RawMessage(`{"k":"v\u0000x"}`),
		MCPServerConfigID: mcpID,
	}

	raw, err := chatprompt.MarshalToolCallRecord(in)
	require.NoError(t, err)
	require.NotContains(t, string(raw), `\u0000`)

	got, err := chatprompt.UnmarshalToolCallRecord(raw)
	require.NoError(t, err)
	require.Equal(t, chatprompt.ToolCallRecordVersion, got.Version)
	require.Equal(t, in.Response, got.Response)
	require.JSONEq(t, string(in.ProviderMetadata), string(got.ProviderMetadata))
	require.Equal(t, mcpID, got.MCPServerConfigID)
}

func TestUnmarshalToolCallRecordFailClosed(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name string
		raw  string
	}{
		{name: "unknown_version", raw: `{"v":99,"response":{"type":"text","content":"ok"}}`},
		{name: "missing_response", raw: `{"v":1}`},
		{name: "malformed_json", raw: `{not-json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := chatprompt.UnmarshalToolCallRecord([]byte(tc.raw))
			require.Error(t, err)
		})
	}
}

func TestProjectToolResultMessages(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitShort)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	fileID := uuid.New()
	mcpID := uuid.New()
	ts := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	resp1 := chattool.WithAttachments(fantasy.NewTextResponse("attached"), chattool.AttachmentMetadata{
		FileID:    fileID,
		MediaType: "text/plain",
		Name:      "report.txt",
	})
	resp2 := chattool.WithUserResult(fantasy.NewTextResponse("model-only"), map[string]any{"ui": true})

	msgs, err := chatprompt.ProjectToolResultMessages(ctx, logger, []chatprompt.ProjectedToolResultInput{
		{
			Content:           chatprompt.ToolResultContentFromResponse("call_1", "attach_file", resp1, nil),
			MCPServerConfigID: mcpID,
			CreatedAt:         ts,
		},
		{
			Content:   chatprompt.ToolResultContentFromResponse("call_2", "acp_wait_agent", resp2, nil),
			CreatedAt: ts,
		},
	}, chatprompt.ProjectToolResultMessagesOptions{PromoteAttachments: true})
	require.NoError(t, err)
	// Expected order: promoted assistant file row, tool 1 (both), tool 2 (user), tool 2 (model).
	require.Len(t, msgs, 4)

	require.Equal(t, database.ChatMessageRoleAssistant, msgs[0].Role)
	require.Equal(t, database.ChatMessageVisibilityBoth, msgs[0].Visibility)
	parts0, err := chatprompt.ParseContent(database.ChatMessage{Content: msgs[0].Content, ContentVersion: chatprompt.CurrentContentVersion})
	require.NoError(t, err)
	require.Len(t, parts0, 1)
	require.Equal(t, codersdk.ChatMessagePartTypeFile, parts0[0].Type)
	require.True(t, parts0[0].FileID.Valid)
	require.Equal(t, fileID, parts0[0].FileID.UUID)

	require.Equal(t, database.ChatMessageRoleTool, msgs[1].Role)
	require.Equal(t, database.ChatMessageVisibilityBoth, msgs[1].Visibility)
	parts1, err := chatprompt.ParseContent(database.ChatMessage{Content: msgs[1].Content, ContentVersion: chatprompt.CurrentContentVersion})
	require.NoError(t, err)
	require.True(t, parts1[0].MCPServerConfigID.Valid)
	require.Equal(t, mcpID, parts1[0].MCPServerConfigID.UUID)

	require.Equal(t, database.ChatMessageRoleTool, msgs[2].Role)
	require.Equal(t, database.ChatMessageVisibilityUser, msgs[2].Visibility)
	require.Equal(t, database.ChatMessageRoleTool, msgs[3].Role)
	require.Equal(t, database.ChatMessageVisibilityModel, msgs[3].Visibility)

	// Valid journal row round-trips text, provider metadata, and MCP server config ID.
	rawValid, err := chatprompt.MarshalToolCallRecord(chatprompt.ToolCallRecord{
		Response:          fantasy.NewTextResponse("journal-ok"),
		ProviderMetadata:  json.RawMessage(`{"anthropic":{"cache":true}}`),
		MCPServerConfigID: mcpID,
	})
	require.NoError(t, err)
	validProjected := chatprompt.ProjectedToolResultFromJournalRow(ctx, logger, "call_valid", "mcp_tool", pqtype.NullRawMessage{
		RawMessage: rawValid,
		Valid:      true,
	}, ts)
	validMsgs, err := chatprompt.ProjectToolResultMessages(ctx, logger, []chatprompt.ProjectedToolResultInput{validProjected}, chatprompt.ProjectToolResultMessagesOptions{})
	require.NoError(t, err)
	require.Len(t, validMsgs, 1)
	validParts, err := chatprompt.ParseContent(database.ChatMessage{Content: validMsgs[0].Content, ContentVersion: chatprompt.CurrentContentVersion})
	require.NoError(t, err)
	require.Len(t, validParts, 1)
	require.JSONEq(t, `{"output":"journal-ok"}`, string(validParts[0].Result))
	require.JSONEq(t, `{"anthropic":{"cache":true}}`, string(validParts[0].ProviderMetadata))
	require.True(t, validParts[0].MCPServerConfigID.Valid)
	require.Equal(t, mcpID, validParts[0].MCPServerConfigID.UUID)

	// Missing result payload resolves fail-closed to decode error.
	emptyRow := chatprompt.ProjectedToolResultFromJournalRow(ctx, logger, "call_empty", "execute", pqtype.NullRawMessage{}, ts)
	emptyErr, ok := emptyRow.Content.Result.(fantasy.ToolResultOutputContentError)
	require.True(t, ok)
	require.Equal(t, chatprompt.ToolCallDecodeErrorMessage, emptyErr.Error.Error())

	// Malformed journal row resolves fail-closed to decode error.
	bad := chatprompt.ProjectedToolResultFromJournalRow(ctx, logger, "call_bad", "execute", pqtype.NullRawMessage{
		RawMessage: []byte(`{"v":999,"response":{"type":"text","content":"x"}}`),
		Valid:      true,
	}, ts)
	errContent, ok := bad.Content.Result.(fantasy.ToolResultOutputContentError)
	require.True(t, ok)
	require.Equal(t, chatprompt.ToolCallDecodeErrorMessage, errContent.Error.Error())
}

func TestBilledIntervalForJournalRow(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// Live completed row bills [startedAt, completedAt].
	iv, billed := chatprompt.BilledIntervalForJournalRow(
		"execute", t0, sql.NullTime{Time: t0.Add(3 * time.Second), Valid: true},
	)
	require.True(t, billed)
	require.Equal(t, chatprompt.BilledInterval{Start: t0, End: t0.Add(3 * time.Second)}, iv)

	// Completed row with NULL completedAt (expired on resume without executing) bills 0ms.
	_, billed = chatprompt.BilledIntervalForJournalRow("save_memory", t0, sql.NullTime{})
	require.False(t, billed)

	// Inverted timestamps bill 0ms.
	_, billed = chatprompt.BilledIntervalForJournalRow(
		"execute", t0, sql.NullTime{Time: t0.Add(-time.Second), Valid: true},
	)
	require.False(t, billed)

	// Subagent orchestration tool is unbilled.
	_, billed = chatprompt.BilledIntervalForJournalRow(
		"wait_agent", t0, sql.NullTime{Time: t0.Add(5 * time.Second), Valid: true},
	)
	require.False(t, billed)
}
