package chatprompt

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
)

const (
	// ToolCallRecordVersion is the current schema version for serialized
	// chat_tool_calls.result payloads.
	ToolCallRecordVersion = 1

	// ToolCallDecodeErrorMessage is returned when a persisted journal record
	// cannot be decoded or carries an unknown future version, preventing
	// unsafe re-execution of side effects.
	ToolCallDecodeErrorMessage = "tool call outcome could not be decoded; inspect current state before retrying"

	// InterruptedAtMostOnceToolMessage is the error message returned when a
	// dispatched at_most_once tool call is interrupted before completing.
	InterruptedAtMostOnceToolMessage = "tool call was interrupted while in progress; the operation may have completed. Verify current state before retrying."

	// ToolCallRecoveryClassAtMostOnce identifies tool calls whose side effects
	// cannot be safely re-executed once dispatched.
	ToolCallRecoveryClassAtMostOnce = "at_most_once"

	// ToolBatchUsagePartType marks the dedicated billing record for a local
	// tool batch. Internal to chatd: the row is persisted with model
	// visibility so it never reaches the API or SSE, and prompt replay drops
	// it because the part converts to no provider content.
	ToolBatchUsagePartType codersdk.ChatMessagePartType = "tool-batch-usage"
)

// UnbilledSubagentToolNames excludes parent-side orchestration tools from
// local tool-batch billing because child chats bill their own runtime.
var UnbilledSubagentToolNames = map[string]bool{
	"spawn_agent":          true,
	"wait_agent":           true,
	"message_agent":        true,
	"interrupt_agent":      true,
	"list_agents":          true,
	"list_subagent_models": true,
}

// BilledInterval is one billed tool call's execution window.
type BilledInterval struct {
	Start time.Time
	End   time.Time
}

// BilledIntervalsDuration returns the union duration of valid intervals.
// Overlaps count once, gaps do not, and inverted intervals are ignored.
func BilledIntervalsDuration(intervals []BilledInterval) time.Duration {
	valid := slices.DeleteFunc(slices.Clone(intervals), func(iv BilledInterval) bool {
		return iv.End.Before(iv.Start)
	})
	if len(valid) == 0 {
		return 0
	}
	slices.SortFunc(valid, func(a, b BilledInterval) int {
		return a.Start.Compare(b.Start)
	})
	curStart, curEnd := valid[0].Start, valid[0].End
	var total time.Duration
	for _, iv := range valid[1:] {
		if iv.Start.After(curEnd) {
			total += curEnd.Sub(curStart)
			curStart, curEnd = iv.Start, iv.End
			continue
		}
		if iv.End.After(curEnd) {
			curEnd = iv.End
		}
	}
	return total + curEnd.Sub(curStart)
}

// BilledIntervalForJournalRow returns the billed interval for a completed
// chat_tool_calls row read before close-out clears result. Unbilled subagent
// tools, rows without a start timestamp, and completed rows with NULL
// completedAt (expired on resume without executing) return (zero, false).
func BilledIntervalForJournalRow(
	toolName string,
	startedAt time.Time,
	completedAt sql.NullTime,
) (BilledInterval, bool) {
	if UnbilledSubagentToolNames[toolName] || startedAt.IsZero() || !completedAt.Valid || completedAt.Time.IsZero() || completedAt.Time.Before(startedAt) {
		return BilledInterval{}, false
	}
	return BilledInterval{Start: startedAt, End: completedAt.Time}, true
}

// ToolBatchUsageMessage builds the content and runtime_ms for the dedicated
// model-visibility tool-batch-usage row. Returns ok == false when runtime has
// no whole millisecond.
func ToolBatchUsageMessage(runtime time.Duration, billedCalls int) (content pqtype.NullRawMessage, runtimeMs int64, ok bool, err error) {
	runtimeMs = runtime.Milliseconds()
	if runtimeMs <= 0 {
		return pqtype.NullRawMessage{}, 0, false, nil
	}
	payload, err := json.Marshal(struct {
		BilledMs    int64 `json:"billed_ms"`
		BilledCalls int   `json:"billed_calls"`
	}{
		BilledMs:    runtimeMs,
		BilledCalls: billedCalls,
	})
	if err != nil {
		return pqtype.NullRawMessage{}, 0, false, xerrors.Errorf("marshal tool batch usage payload: %w", err)
	}
	content, err = MarshalParts([]codersdk.ChatMessagePart{{
		Type:   ToolBatchUsagePartType,
		Result: payload,
	}})
	if err != nil {
		return pqtype.NullRawMessage{}, 0, false, xerrors.Errorf("marshal tool batch usage part: %w", err)
	}
	return content, runtimeMs, true, nil
}

// ToolCallRecord is the versioned JSONB payload persisted in
// chat_tool_calls.result for a completed tool call.
type ToolCallRecord struct {
	Version           int                  `json:"v"`
	Response          fantasy.ToolResponse `json:"response"`
	ProviderMetadata  json.RawMessage      `json:"provider_metadata,omitempty"`
	MCPServerConfigID uuid.UUID            `json:"mcp_server_config_id,omitempty"`
}

// MarshalToolCallRecord encodes record for Postgres jsonb storage.
// NUL bytes in response text/metadata are sanitized using the chatprompt PUA
// encoding so Postgres jsonb accepts any valid tool output.
func MarshalToolCallRecord(record ToolCallRecord) ([]byte, error) {
	if record.Version == 0 {
		record.Version = ToolCallRecordVersion
	}
	sanitized := record
	sanitized.Response.Content = encodeNulInString(record.Response.Content)
	sanitized.Response.Metadata = encodeNulInString(record.Response.Metadata)
	sanitized.Response.Filename = encodeNulInString(record.Response.Filename)
	if len(record.ProviderMetadata) > 0 {
		sanitized.ProviderMetadata = encodeNulInJSON(record.ProviderMetadata)
	}
	return json.Marshal(sanitized)
}

// UnmarshalToolCallRecord decodes raw jsonb bytes from chat_tool_calls.result.
// Unknown versions, malformed JSON, or a missing response object return an
// error; callers must never fall back to re-executing a tool on decode error.
func UnmarshalToolCallRecord(raw []byte) (ToolCallRecord, error) {
	var envelope struct {
		Version           int                   `json:"v"`
		Response          *fantasy.ToolResponse `json:"response"`
		ProviderMetadata  json.RawMessage       `json:"provider_metadata,omitempty"`
		MCPServerConfigID uuid.UUID             `json:"mcp_server_config_id,omitempty"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return ToolCallRecord{}, xerrors.Errorf("decode tool call record: %w", err)
	}
	if envelope.Version != ToolCallRecordVersion {
		return ToolCallRecord{}, xerrors.Errorf("unsupported tool call record version: %d", envelope.Version)
	}
	if envelope.Response == nil {
		return ToolCallRecord{}, xerrors.New("tool call record missing response")
	}
	record := ToolCallRecord{
		Version:           envelope.Version,
		Response:          *envelope.Response,
		ProviderMetadata:  envelope.ProviderMetadata,
		MCPServerConfigID: envelope.MCPServerConfigID,
	}
	record.Response.Content = decodeNulInString(record.Response.Content)
	record.Response.Metadata = decodeNulInString(record.Response.Metadata)
	record.Response.Filename = decodeNulInString(record.Response.Filename)
	if len(record.ProviderMetadata) > 0 {
		record.ProviderMetadata = decodeNulInJSON(record.ProviderMetadata)
	}
	return record, nil
}

// UnmarshalProviderMetadata reconstructs fantasy.ProviderMetadata from raw
// JSON stored in ToolCallRecord.ProviderMetadata.
func UnmarshalProviderMetadata(logger slog.Logger, raw json.RawMessage) fantasy.ProviderMetadata {
	if len(raw) == 0 {
		return nil
	}
	opts := providerMetadataToOptions(logger, raw)
	if len(opts) == 0 {
		return nil
	}
	out := make(fantasy.ProviderMetadata, len(opts))
	for k, v := range opts {
		out[k] = v
	}
	return out
}

// ToolResultContentFromResponse builds a fantasy.ToolResultContent from an
// already-normalized ToolResponse (truncated text and validated media).
func ToolResultContentFromResponse(
	toolCallID string,
	toolName string,
	resp fantasy.ToolResponse,
	providerMetadata fantasy.ProviderMetadata,
) fantasy.ToolResultContent {
	res := fantasy.ToolResultContent{
		ToolCallID:       toolCallID,
		ToolName:         toolName,
		ClientMetadata:   resp.Metadata,
		ProviderExecuted: false,
		ProviderMetadata: providerMetadata,
	}
	switch {
	case resp.IsError:
		res.Result = fantasy.ToolResultOutputContentError{
			Error: xerrors.New(resp.Content),
		}
	case resp.Type == "image" || resp.Type == "media":
		res.Result = fantasy.ToolResultOutputContentMedia{
			Data:      base64.StdEncoding.EncodeToString(resp.Data),
			MediaType: resp.MediaType,
			Text:      strings.ToValidUTF8(resp.Content, "\uFFFD"),
			Filename:  resp.Filename,
		}
	default:
		res.Result = fantasy.ToolResultOutputContentText{
			Text: strings.ToValidUTF8(resp.Content, "\uFFFD"),
		}
	}
	return res
}

// ProjectedToolResultInput is one resolved local tool result to project into
// persisted chat message rows.
type ProjectedToolResultInput struct {
	Content           fantasy.ToolResultContent
	ProviderMetadata  json.RawMessage
	MCPServerConfigID uuid.UUID
	CreatedAt         time.Time
}

// ProjectedToolMessage is a single persisted chat_messages row produced by
// ProjectToolResultMessages.
type ProjectedToolMessage struct {
	Role       database.ChatMessageRole
	Visibility database.ChatMessageVisibility
	Content    pqtype.NullRawMessage
}

// ProjectToolResultMessagesOptions configures ProjectToolResultMessages.
type ProjectToolResultMessagesOptions struct {
	// PromoteAttachments emits a leading assistant message (visibility='both')
	// containing all promoted file attachments from ClientMetadata in call order.
	PromoteAttachments bool
}

// ProjectToolResultMessages converts ordered local tool results into
// chat_messages rows:
//  1. When opts.PromoteAttachments is true and any result carries promoted
//     file attachments in ClientMetadata, a leading assistant row
//     (visibility='both') containing those files in call order.
//  2. Per-call tool rows in call order: when UserResultFromMetadata is
//     non-empty, a visibility='user' row followed by a visibility='model' row;
//     otherwise a single visibility='both' row.
func ProjectToolResultMessages(
	ctx context.Context,
	logger slog.Logger,
	results []ProjectedToolResultInput,
	opts ProjectToolResultMessagesOptions,
) ([]ProjectedToolMessage, error) {
	if len(results) == 0 {
		return nil, nil
	}
	out := make([]ProjectedToolMessage, 0, len(results)+1)

	if opts.PromoteAttachments {
		var fileParts []codersdk.ChatMessagePart
		for _, item := range results {
			attachments, err := chattool.AttachmentsFromMetadata(item.Content.ClientMetadata)
			if err != nil {
				logger.Warn(ctx, "skipping malformed tool attachment metadata",
					slog.F("tool_name", item.Content.ToolName),
					slog.F("tool_call_id", item.Content.ToolCallID),
					slog.Error(err),
				)
				continue
			}
			for _, attachment := range attachments {
				fileParts = append(fileParts, codersdk.ChatMessageFile(attachment.FileID, attachment.MediaType, attachment.Name))
			}
		}
		if len(fileParts) > 0 {
			raw, err := MarshalParts(fileParts)
			if err != nil {
				return nil, xerrors.Errorf("marshal promoted attachment parts: %w", err)
			}
			out = append(out, ProjectedToolMessage{
				Role:       database.ChatMessageRoleAssistant,
				Visibility: database.ChatMessageVisibilityBoth,
				Content:    raw,
			})
		}
	}

	for _, item := range results {
		part := PartFromContentWithLogger(ctx, logger, item.Content)
		if len(item.ProviderMetadata) > 0 && len(part.ProviderMetadata) == 0 {
			part.ProviderMetadata = item.ProviderMetadata
		}
		if item.MCPServerConfigID != uuid.Nil {
			part.MCPServerConfigID = uuid.NullUUID{UUID: item.MCPServerConfigID, Valid: true}
		}
		if !item.CreatedAt.IsZero() {
			ts := item.CreatedAt
			part.CreatedAt = &ts
		}
		content, err := MarshalParts([]codersdk.ChatMessagePart{part})
		if err != nil {
			return nil, xerrors.Errorf("marshal tool result: %w", err)
		}
		userResult, err := chattool.UserResultFromMetadata(item.Content.ClientMetadata)
		if err != nil {
			return nil, err
		}
		visibility := database.ChatMessageVisibilityBoth
		if len(userResult) > 0 {
			visibility = database.ChatMessageVisibilityModel
			userPart := part
			userPart.Result = userResult
			userContent, err := MarshalParts([]codersdk.ChatMessagePart{userPart})
			if err != nil {
				return nil, xerrors.Errorf("marshal user tool result: %w", err)
			}
			out = append(out, ProjectedToolMessage{
				Role:       database.ChatMessageRoleTool,
				Visibility: database.ChatMessageVisibilityUser,
				Content:    userContent,
			})
		}
		out = append(out, ProjectedToolMessage{
			Role:       database.ChatMessageRoleTool,
			Visibility: visibility,
			Content:    content,
		})
	}
	return out, nil
}

// ProjectedToolResultFromJournalRow builds a ProjectedToolResultInput from a
// completed chat_tool_calls row read before close-out clears result. Missing
// result payloads, malformed JSON, or unknown versions resolve to an explicit
// indeterminate error result instead of failing the transition.
func ProjectedToolResultFromJournalRow(
	ctx context.Context,
	logger slog.Logger,
	providerCallID string,
	toolName string,
	rawResult pqtype.NullRawMessage,
	completedAt time.Time,
) ProjectedToolResultInput {
	if !rawResult.Valid || len(rawResult.RawMessage) == 0 {
		logger.Warn(ctx, "completed tool call row missing persisted result",
			slog.F("tool_name", toolName),
			slog.F("tool_call_id", providerCallID),
		)
		return indeterminateToolResultInput(providerCallID, toolName, completedAt)
	}
	record, err := UnmarshalToolCallRecord(rawResult.RawMessage)
	if err != nil {
		logger.Warn(ctx, "failed to decode persisted tool call record",
			slog.F("tool_name", toolName),
			slog.F("tool_call_id", providerCallID),
			slog.Error(err),
		)
		return indeterminateToolResultInput(providerCallID, toolName, completedAt)
	}
	return ProjectedToolResultInput{
		Content:           ToolResultContentFromResponse(providerCallID, toolName, record.Response, nil),
		ProviderMetadata:  record.ProviderMetadata,
		MCPServerConfigID: record.MCPServerConfigID,
		CreatedAt:         completedAt,
	}
}

func indeterminateToolResultInput(providerCallID, toolName string, createdAt time.Time) ProjectedToolResultInput {
	return ProjectedToolResultInput{
		Content: fantasy.ToolResultContent{
			ToolCallID: providerCallID,
			ToolName:   toolName,
			Result: fantasy.ToolResultOutputContentError{
				Error: xerrors.New(ToolCallDecodeErrorMessage),
			},
		},
		CreatedAt: createdAt,
	}
}
