package mcp

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/xerrors"
)

// EventsExtensionID identifies the MCP Events extension (SEP-3415).
const EventsExtensionID = "io.modelcontextprotocol/events"

// Event types that the Coder MCP server produces.
const (
	EventWorkspaceBuildCompleted = "workspace.build.completed"
)

// WorkspaceBuildStatus is the outcome of a completed workspace build.
type WorkspaceBuildStatus string

const (
	WorkspaceBuildStatusSucceeded WorkspaceBuildStatus = "succeeded"
	WorkspaceBuildStatusFailed    WorkspaceBuildStatus = "failed"
	WorkspaceBuildStatusCanceled  WorkspaceBuildStatus = "canceled"
)

// WorkspaceBuildCompletedData is the payload of EventWorkspaceBuildCompleted.
// It holds IDs and enums only: the job's error text can hold template
// output that an agent must not read as instructions.
type WorkspaceBuildCompletedData struct {
	WorkspaceID uuid.UUID            `json:"workspace_id"`
	TemplateID  uuid.UUID            `json:"template_id"`
	BuildID     uuid.UUID            `json:"build_id"`
	BuildNumber int32                `json:"build_number"`
	Transition  string               `json:"transition"`
	Status      WorkspaceBuildStatus `json:"status"`
	ErrorCode   string               `json:"error_code,omitempty"`
}

const (
	// resultTypeComplete marks a result that is final, as the extension
	// asks of every events/* result.
	resultTypeComplete = "complete"
	// codeInvalidParams is the JSON-RPC error code for bad params.
	codeInvalidParams = -32602
)

// EventType is one entry of the events/list result.
type EventType struct {
	Name          string          `json:"name"`
	Description   string          `json:"description,omitempty"`
	Delivery      []string        `json:"delivery"`
	InputSchema   json.RawMessage `json:"inputSchema,omitempty"`
	PayloadSchema json.RawMessage `json:"payloadSchema,omitempty"`
}

// EventCatalog lists the event types the server produces. Payloads hold
// only IDs, enums and numbers: names, titles and error text are written by
// users or templates, and an agent must not read them as instructions.
// Agents fetch details through tools under their own authorization.
var EventCatalog = []EventType{
	{
		Name:        EventWorkspaceBuildCompleted,
		Description: "A build of a workspace that you can read succeeded, failed or was canceled.",
		// No delivery mode is served yet, so no client tries to
		// subscribe to the type.
		Delivery: []string{},
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"workspace_id":{"type":"string","format":"uuid","description":"Only builds of this workspace."},` +
			`"template_id":{"type":"string","format":"uuid","description":"Only builds of workspaces from this template."},` +
			`"status":{"type":"string","enum":["succeeded","failed","canceled"],"description":"Only builds with this outcome."}` +
			`},"additionalProperties":false}`),
		PayloadSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"workspace_id":{"type":"string","format":"uuid"},` +
			`"template_id":{"type":"string","format":"uuid"},` +
			`"build_id":{"type":"string","format":"uuid"},` +
			`"build_number":{"type":"integer"},` +
			`"transition":{"type":"string","enum":["start","stop","delete"]},` +
			`"status":{"type":"string","enum":["succeeded","failed","canceled"]},` +
			`"error_code":{"type":"string","description":"A provisioner job error code, only when the build failed."}` +
			`},"required":["workspace_id","template_id","build_id","build_number","transition","status"]}`),
	},
}

type eventsListParams struct {
	mcp.ParamsBase
	Cursor string `json:"cursor,omitempty"`
}

type eventsListResult struct {
	mcp.ResultBase
	ResultType string      `json:"resultType"`
	Events     []EventType `json:"events"`
	NextCursor string      `json:"nextCursor,omitempty"`
}

func invalidParams(message string) error {
	return &jsonrpc.Error{Code: codeInvalidParams, Message: "invalid params: " + message}
}

// RegisterEvents adds the events/list method. The server must have been
// created with WithEvents so that it advertises the extension.
func (s *Server) RegisterEvents() error {
	if !s.eventsEnabled {
		return xerrors.New("server was not created with WithEvents")
	}
	return mcp.AddReceivingCustomMethod(s.mcpServer, "events/list",
		func(_ context.Context, _ *mcp.ServerSession, p *eventsListParams) (*eventsListResult, error) {
			if p != nil && p.Cursor != "" {
				return nil, invalidParams("events/list has a single page")
			}
			return &eventsListResult{ResultType: resultTypeComplete, Events: EventCatalog}, nil
		})
}
