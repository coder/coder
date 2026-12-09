package coderd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/httpapi"
	"github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/coderd/mcp/producerevents"
)

// mcpProducerEventSource reads the MCP Events outbox for the caller whose
// authorization the context carries. The outbox query runs as the system,
// and each event is then kept only when the caller can read the resource
// it names, so the result follows the same rules as the REST API,
// including ACLs, deletions and lost roles.
type mcpProducerEventSource struct {
	db  database.Store
	now func() time.Time
}

var _ mcp.EventSource = (*mcpProducerEventSource)(nil)

func (s *mcpProducerEventSource) Head(ctx context.Context) (mcp.EventCursor, error) {
	//nolint:gocritic // The outbox is a system table; Read authorizes each event.
	xmin, err := s.db.GetMCPServerProducerEventsHead(dbauthz.AsSystemRestricted(ctx))
	if err != nil {
		return mcp.EventCursor{}, err
	}
	return mcp.EventCursor{Xid: xmin}, nil
}

// eventFilter holds the optional arguments of one event type.
type eventFilter struct {
	workspaceID uuid.UUID
	templateID  uuid.UUID
	chatID      uuid.UUID
	status      string
}

func parseEventFilter(name string, args map[string]any) (eventFilter, error) {
	var f eventFilter
	allowed := map[string]bool{}
	switch name {
	case producerevents.WorkspaceBuildFailed:
		allowed["workspace_id"], allowed["template_id"] = true, true
	case producerevents.ChatStatusChanged:
		allowed["chat_id"], allowed["status"] = true, true
	}
	for key, value := range args {
		if !allowed[key] {
			return f, mcp.InvalidEventArguments("unknown argument %q", key)
		}
		str, ok := value.(string)
		if !ok {
			return f, mcp.InvalidEventArguments("argument %q must be a string", key)
		}
		if key == "status" {
			f.status = str
			continue
		}
		id, err := uuid.Parse(str)
		if err != nil {
			return f, mcp.InvalidEventArguments("argument %q must be a UUID", key)
		}
		switch key {
		case "workspace_id":
			f.workspaceID = id
		case "template_id":
			f.templateID = id
		case "chat_id":
			f.chatID = id
		}
	}
	return f, nil
}

func (f eventFilter) matches(name string, data json.RawMessage) bool {
	switch name {
	case producerevents.WorkspaceBuildFailed:
		var d producerevents.WorkspaceBuildFailedData
		if json.Unmarshal(data, &d) != nil {
			return false
		}
		return (f.workspaceID == uuid.Nil || f.workspaceID == d.WorkspaceID) &&
			(f.templateID == uuid.Nil || f.templateID == d.TemplateID)
	case producerevents.ChatStatusChanged:
		var d producerevents.ChatStatusChangedData
		if json.Unmarshal(data, &d) != nil {
			return false
		}
		return (f.chatID == uuid.Nil || f.chatID == d.ChatID) &&
			(f.status == "" || f.status == d.Status)
	}
	return false
}

// canRead reports whether the caller can read the resource an event
// names. A refusal or a deleted resource hides the event.
func (s *mcpProducerEventSource) canRead(ctx context.Context, row database.MCPServerProducerEvent) (bool, error) {
	var err error
	switch row.EventType {
	case producerevents.WorkspaceBuildFailed:
		_, err = s.db.GetWorkspaceByID(ctx, row.ResourceID)
	case producerevents.ChatStatusChanged:
		_, err = s.db.GetChatByID(ctx, row.ResourceID)
	default:
		return false, nil
	}
	switch {
	case err == nil:
		return true, nil
	case httpapi.Is404Error(err):
		return false, nil
	default:
		return false, xerrors.Errorf("authorize %s event %d: %w", row.EventType, row.ID, err)
	}
}

func (s *mcpProducerEventSource) Read(ctx context.Context, p mcp.EventReadParams) (mcp.EventPage, error) {
	filter, err := parseEventFilter(p.Name, p.Arguments)
	if err != nil {
		return mcp.EventPage{}, err
	}
	//nolint:gocritic // The outbox is a system table; each row is authorized below.
	rows, err := s.db.GetMCPServerProducerEventsAfter(dbauthz.AsSystemRestricted(ctx), database.GetMCPServerProducerEventsAfterParams{
		EventType:    p.Name,
		AfterXid:     p.After.Xid,
		AfterID:      p.After.ID,
		CreatedAfter: s.now().Add(-p.MaxAge),
		LimitCount:   int32(p.MaxEvents), //nolint:gosec // MaxEvents is at most 100.
	})
	if err != nil {
		return mcp.EventPage{}, xerrors.Errorf("read outbox: %w", err)
	}
	page := mcp.EventPage{Next: p.After, HasMore: len(rows) == p.MaxEvents}
	for _, row := range rows {
		// The cursor moves past every examined row, also the hidden ones,
		// so a filtered page does not stall the subscriber.
		page.Next = mcp.EventCursor{Xid: row.Xid, ID: row.ID}
		if !filter.matches(row.EventType, row.Data) {
			continue
		}
		ok, err := s.canRead(ctx, row)
		if err != nil {
			return mcp.EventPage{}, err
		}
		if !ok {
			continue
		}
		page.Events = append(page.Events, mcp.ProducedEvent{
			ID:        row.ID,
			Name:      row.EventType,
			Timestamp: row.CreatedAt,
			Data:      row.Data,
		})
	}
	return page, nil
}
