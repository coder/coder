package chattool

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/toolsdk/workspacetools"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

const canceledBeforeRunMessage = "tool call was canceled before it ran; no changes were made"

// toolCallIDNamespace is the UUIDv5 namespace for tool call IDs. Changing
// it changes every ID, so the agent would rerun in-flight tool calls.
var toolCallIDNamespace = uuid.MustParse("0af4d6d3-691c-45dd-ac54-55ea97970ebc")

// ToolCallID returns the ID the agent uses to deduplicate a tool call. It
// is derived from the chat, the assistant message, and the provider tool
// call ID, so every replica and retry computes the same ID.
func ToolCallID(chatID uuid.UUID, messageID int64, providerToolCallID string) uuid.UUID {
	return uuid.NewSHA1(toolCallIDNamespace, fmt.Appendf(nil, "%s/%d/%s", chatID, messageID, providerToolCallID))
}

// ToolCallIDs returns the ToolCallID of each call, keyed by provider tool
// call ID. Calls with an empty or repeated provider ID get none, since
// calls sharing an ID would get each other's saved responses.
func ToolCallIDs(chatID uuid.UUID, messageID int64, calls []fantasy.ToolCallContent) map[string]uuid.UUID {
	count := make(map[string]int, len(calls))
	for _, call := range calls {
		count[call.ToolCallID]++
	}
	ids := make(map[string]uuid.UUID, len(count))
	for providerID, n := range count {
		if providerID != "" && n == 1 {
			ids[providerID] = ToolCallID(chatID, messageID, providerID)
		}
	}
	return ids
}

// CancelToolCall sends the agent a cancel request for tool call id and
// returns the call's result. It returns an error if there is no result,
// such as when an old agent responds with 404.
func CancelToolCall(ctx context.Context, conn workspacesdk.AgentConn, id uuid.UUID, toolName string) (fantasy.ToolResponse, error) {
	resp, _, err := CancelToolCallWithStatus(ctx, conn, id, toolName)
	return resp, err
}

// CancelToolCallWithStatus sends the agent a cancel request for tool call id
// and returns the resolved tool response plus whether that response is
// authoritative. Authoritative is true when the response describes the call's
// real outcome on the agent (including an execute process found via
// ProcessOutput after record eviction), and false when it is the "canceled
// before it ran" fallback because the agent had no record of the call.
func CancelToolCallWithStatus(ctx context.Context, conn workspacesdk.AgentConn, id uuid.UUID, toolName string) (fantasy.ToolResponse, bool, error) {
	if !CanCancelToolCall(toolName) {
		return fantasy.ToolResponse{}, false, xerrors.Errorf("tool %q cannot be canceled on the agent", toolName)
	}
	canceled, err := conn.CancelToolCall(ctx, id)
	if err != nil {
		return fantasy.ToolResponse{}, false, xerrors.Errorf("cancel tool call: %w", err)
	}
	switch toolName {
	case EditFilesToolName:
		if !canceled.Received {
			return fantasy.NewTextErrorResponse(canceledBeforeRunMessage), false, nil
		}
		return editFilesResponse(canceled.EditFilesResult()), true, nil
	case WriteFileToolName:
		if !canceled.Received {
			return fantasy.NewTextErrorResponse(canceledBeforeRunMessage), false, nil
		}
		return writeFileResponse(canceled.WriteFileResult()), true, nil
	case ExecuteToolName:
		if canceled.Received {
			if _, err := canceled.StartProcessResult(); err != nil {
				return marshalExecuteResult(workspacetools.StartErrorResult("start process", err)), true, nil
			}
		}
		// The process can outlive the record, so read its output either way.
		// The cancel can return before the process exits, so wait for the
		// exit.
		output, err := conn.ProcessOutput(ctx, id.String(), &workspacesdk.ProcessOutputOptions{Wait: true})
		var sdkErr *codersdk.Error
		if !canceled.Received && errors.As(err, &sdkErr) && sdkErr.StatusCode() == http.StatusNotFound {
			return fantasy.NewTextErrorResponse(canceledBeforeRunMessage), false, nil
		}
		if err != nil {
			return fantasy.ToolResponse{}, canceled.Received, xerrors.Errorf("read process output: %w", err)
		}
		exited := exitedResult(output)
		if output.Canceled {
			exited.Success, exited.ExitCode, exited.Error, exited.Canceled = false, -1, "tool call was canceled while running", true
		}
		return marshalToolResponse(exited), true, nil
	default:
		return fantasy.ToolResponse{}, false, xerrors.Errorf("tool %q cannot be canceled on the agent", toolName)
	}
}

// CanCancelToolCall reports whether CancelToolCall supports tool toolName.
func CanCancelToolCall(toolName string) bool {
	switch toolName {
	case EditFilesToolName, WriteFileToolName, ExecuteToolName:
		return true
	default:
		return false
	}
}
