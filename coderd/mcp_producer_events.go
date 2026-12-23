package coderd

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/mcp"
)

// mcpProducerEventSource reads the MCP Events outbox for the caller whose
// authorization the context carries. The page query joins each event to the
// resource it names and applies the caller's read filter in SQL, so the
// result follows the same rules as listing that resource through the REST
// API, including ACLs and lost roles.
type mcpProducerEventSource struct {
	db  database.Store
	now func() time.Time
}

var _ mcp.EventSource = (*mcpProducerEventSource)(nil)

func (s *mcpProducerEventSource) Head(ctx context.Context) (mcp.EventHead, error) {
	//nolint:gocritic // The head is a snapshot of the cluster; it reveals no event.
	row, err := s.db.GetMCPServerProducerEventsHead(dbauthz.AsSystemRestricted(ctx))
	if err != nil {
		return mcp.EventHead{}, err
	}
	return mcp.EventHead{Cursor: mcp.EventCursor{Xid: row.Xmin, At: s.now()}, NextXid: row.Xmax}, nil
}

var _ mcp.EventLagSource = (*mcpProducerEventSource)(nil)

func (s *mcpProducerEventSource) PendingAge(ctx context.Context, eventType string) (time.Duration, error) {
	//nolint:gocritic // The stall monitor reads one row time of the cluster; it reveals no event.
	secs, err := s.db.GetMCPServerProducerEventsPendingAge(dbauthz.AsSystemRestricted(ctx), eventType)
	if err != nil {
		return 0, err
	}
	return time.Duration(secs * float64(time.Second)), nil
}

// eventFilter holds the optional arguments of one event type, in the form
// the page query takes: the resource ID, and the fields that the payload
// must contain.
type eventFilter struct {
	resourceID uuid.UUID
	dataMatch  json.RawMessage
}

func parseEventFilter(name string, args map[string]any) (eventFilter, error) {
	var allowed map[string]bool
	switch name {
	case mcp.EventWorkspaceBuildCompleted:
		allowed = map[string]bool{"workspace_id": true, "template_id": true, "status": true}
	case mcp.EventChatStatusChanged:
		allowed = map[string]bool{"chat_id": true, "status": true}
	case mcp.EventChatAutomationRunCompleted:
		allowed = map[string]bool{"automation_id": true, "trigger": true, "outcome": true}
	}
	var f eventFilter
	match := map[string]string{}
	for key, value := range args {
		if !allowed[key] {
			return f, mcp.InvalidEventArguments("unknown argument %q", key)
		}
		str, ok := value.(string)
		if !ok {
			return f, mcp.InvalidEventArguments("argument %q must be a string", key)
		}
		switch key {
		case "status", "trigger", "outcome":
			if !validEnum(name, key, str) {
				return f, mcp.InvalidEventArguments("argument %q has an unknown value", key)
			}
			match[key] = str
			continue
		}
		id, err := uuid.Parse(str)
		if err != nil {
			return f, mcp.InvalidEventArguments("argument %q must be a UUID", key)
		}
		switch key {
		case "workspace_id", "chat_id", "automation_id":
			// The resource of an event is the workspace, chat or automation
			// it names.
			f.resourceID = id
			continue
		}
		match[key] = id.String()
	}
	data, err := json.Marshal(match)
	if err != nil {
		return f, xerrors.Errorf("marshal event filter: %w", err)
	}
	f.dataMatch = data
	return f, nil
}

// validEnum reports whether value is one of the values of the enum argument
// key of the event type name.
func validEnum(name, key, value string) bool {
	switch {
	case name == mcp.EventWorkspaceBuildCompleted && key == "status":
		switch mcp.WorkspaceBuildStatus(value) {
		case mcp.WorkspaceBuildStatusSucceeded, mcp.WorkspaceBuildStatusFailed, mcp.WorkspaceBuildStatusCanceled:
			return true
		}
	case name == mcp.EventChatStatusChanged && key == "status":
		return database.ChatStatus(value).Valid()
	case name == mcp.EventChatAutomationRunCompleted && key == "trigger":
		switch mcp.ChatAutomationRunTrigger(value) {
		case mcp.ChatAutomationRunTriggerSchedule, mcp.ChatAutomationRunTriggerRunNow, mcp.ChatAutomationRunTriggerMCPEvent:
			return true
		}
	case name == mcp.EventChatAutomationRunCompleted && key == "outcome":
		return database.ChatAutomationRunOutcome(value).Valid()
	}
	return false
}

// readPage reads one page of rows that the caller can read, with the query
// that joins the resource of the event type.
func (s *mcpProducerEventSource) readPage(ctx context.Context, p database.GetMCPServerProducerWorkspaceEventsAfterParams) ([]database.GetMCPServerProducerWorkspaceEventsAfterRow, error) {
	switch p.EventType {
	case mcp.EventWorkspaceBuildCompleted:
		return s.db.GetMCPServerProducerWorkspaceEventsAfter(ctx, p)
	case mcp.EventChatStatusChanged:
		rows, err := s.db.GetMCPServerProducerChatEventsAfter(ctx, database.GetMCPServerProducerChatEventsAfterParams(p))
		if err != nil {
			return nil, err
		}
		out := make([]database.GetMCPServerProducerWorkspaceEventsAfterRow, len(rows))
		for i, row := range rows {
			out[i] = database.GetMCPServerProducerWorkspaceEventsAfterRow(row)
		}
		return out, nil
	case mcp.EventChatAutomationRunCompleted:
		rows, err := s.db.GetMCPServerProducerChatAutomationEventsAfter(ctx, database.GetMCPServerProducerChatAutomationEventsAfterParams(p))
		if err != nil {
			return nil, err
		}
		out := make([]database.GetMCPServerProducerWorkspaceEventsAfterRow, len(rows))
		for i, row := range rows {
			out[i] = database.GetMCPServerProducerWorkspaceEventsAfterRow(row)
		}
		return out, nil
	default:
		return nil, xerrors.Errorf("no page query for event type %q", p.EventType)
	}
}

func (s *mcpProducerEventSource) Read(ctx context.Context, p mcp.EventReadParams) (mcp.EventPage, error) {
	filter, err := parseEventFilter(p.Name, p.Arguments)
	if err != nil {
		return mcp.EventPage{}, err
	}
	createdAfter := s.now().Add(-p.MaxAge)
	params := database.GetMCPServerProducerWorkspaceEventsAfterParams{
		EventType:  p.Name,
		AfterXid:   p.After.Xid,
		AfterID:    p.After.ID,
		ResourceID: filter.resourceID,
		DataMatch:  filter.dataMatch,
	}
	// The first row after the cursor that the caller could get, without the
	// age bound, shows whether the page skips rows older than MaxAge. It goes
	// through the same read filter, argument filters and watermark as the
	// page, so hidden or invisible rows never set truncated. Rows are close
	// to creation order in (xid, id) order, so one row is enough.
	next := params
	next.CreatedAfter = time.Time{}
	next.LimitCount = 1
	first, err := s.readPage(ctx, next)
	if err != nil {
		return mcp.EventPage{}, xerrors.Errorf("check outbox truncation: %w", err)
	}
	truncated := len(first) > 0 && first[0].CreatedAt.Before(createdAfter)

	params.CreatedAfter = createdAfter
	params.LimitCount = int32(p.MaxEvents) //nolint:gosec // MaxEvents is at most 100.
	rows, err := s.readPage(ctx, params)
	if err != nil {
		return mcp.EventPage{}, xerrors.Errorf("read outbox: %w", err)
	}
	// The first row after the cursor shows skipped rows while they are
	// kept. A cursor older than the retention can have had its rows
	// purged, so it is truncated whatever rows are left.
	truncated = truncated || p.After.At.Before(s.now().Add(-database.MCPServerProducerEventsRetention))
	// Hidden and filtered rows never leave the database. A short page means
	// no matching row is left below the head, so the server moves the
	// cursor to the head.
	page := mcp.EventPage{Next: p.After, HasMore: len(rows) == p.MaxEvents, Truncated: truncated}
	for _, row := range rows {
		page.Next = mcp.EventCursor{Xid: row.Xid, ID: row.ID, At: row.CreatedAt}
		page.Events = append(page.Events, mcp.ProducedEvent{
			ID:        row.ID,
			Name:      row.EventType,
			Timestamp: row.CreatedAt,
			Data:      row.Data,
		})
	}
	return page, nil
}
