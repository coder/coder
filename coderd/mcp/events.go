package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/xerrors"
)

// EventsExtensionID identifies the MCP Events extension (SEP-3415).
const EventsExtensionID = "io.modelcontextprotocol/events"

// Event types that the Coder MCP server produces.
const (
	EventWorkspaceBuildFailed = "workspace.build.failed"
	EventChatStatusChanged    = "chat.status_changed"
)

const (
	// defaultMaxEvents and maxMaxEvents bound one events/poll page.
	defaultMaxEvents = 50
	maxMaxEvents     = 100
	// defaultMaxAge bounds how far back a poll reads when the client
	// sends no maxAgeMs.
	defaultMaxAge = 24 * time.Hour
	// nextPollMs is the interval the server asks clients to wait between
	// polls that found nothing more to read.
	nextPollMs = 10_000
	// resultTypeComplete marks a result that is final, as the extension
	// asks of every events/* result.
	resultTypeComplete = "complete"
	// JSON-RPC error codes.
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
// only IDs, enums and timestamps: names and titles are user-authored text
// that an agent must not read as instructions, so agents fetch details
// through tools under their own authorization.
var EventCatalog = []EventType{
	{
		Name:        EventWorkspaceBuildFailed,
		Description: "A workspace build that you can read failed or was canceled.",
		Delivery:    []string{"poll"},
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"workspace_id":{"type":"string","format":"uuid","description":"Only builds of this workspace."},` +
			`"template_id":{"type":"string","format":"uuid","description":"Only builds of workspaces from this template."}` +
			`},"additionalProperties":false}`),
		PayloadSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"workspace_id":{"type":"string","format":"uuid"},` +
			`"template_id":{"type":"string","format":"uuid"},` +
			`"build_id":{"type":"string","format":"uuid"},` +
			`"build_number":{"type":"integer"},` +
			`"transition":{"type":"string","enum":["start","stop","delete"]},` +
			`"error_code":{"type":"string"}` +
			`}}`),
	},
	{
		Name:        EventChatStatusChanged,
		Description: "A chat that you can read changed status, for example to requires_action.",
		Delivery:    []string{"poll"},
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"chat_id":{"type":"string","format":"uuid","description":"Only this chat."},` +
			`"status":{"type":"string","description":"Only changes to this status, for example requires_action."}` +
			`},"additionalProperties":false}`),
		PayloadSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"chat_id":{"type":"string","format":"uuid"},` +
			`"status":{"type":"string"}` +
			`}}`),
	},
}

func knownEventType(name string) bool {
	for _, et := range EventCatalog {
		if et.Name == name {
			return true
		}
	}
	return false
}

// EventCursor is a position in the event outbox: the writing
// transaction's ID and the row ID.
type EventCursor struct {
	Xid int64
	ID  int64
}

const cursorPrefix = "v1:"

// Encode returns the opaque cursor string sent to clients.
func (c EventCursor) Encode() string {
	return base64.RawURLEncoding.EncodeToString(
		[]byte(cursorPrefix + strconv.FormatInt(c.Xid, 10) + ":" + strconv.FormatInt(c.ID, 10)))
}

// DecodeEventCursor parses a cursor from Encode.
func DecodeEventCursor(s string) (EventCursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return EventCursor{}, xerrors.Errorf("decode cursor: %w", err)
	}
	rest, ok := strings.CutPrefix(string(raw), cursorPrefix)
	if !ok {
		return EventCursor{}, xerrors.New("unknown cursor version")
	}
	xidStr, idStr, ok := strings.Cut(rest, ":")
	if !ok {
		return EventCursor{}, xerrors.New("malformed cursor")
	}
	xid, err := strconv.ParseInt(xidStr, 10, 64)
	if err != nil {
		return EventCursor{}, xerrors.Errorf("parse cursor xid: %w", err)
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return EventCursor{}, xerrors.Errorf("parse cursor id: %w", err)
	}
	return EventCursor{Xid: xid, ID: id}, nil
}

// ProducedEvent is one event as the source hands it to the server.
type ProducedEvent struct {
	ID        int64
	Name      string
	Timestamp time.Time
	Data      json.RawMessage
}

// EventReadParams are the inputs of one EventSource.Read.
type EventReadParams struct {
	Name      string
	After     EventCursor
	Arguments map[string]any
	MaxAge    time.Duration
	MaxEvents int
}

// EventPage is one EventSource.Read result. Next is the cursor after the
// last row the source examined, which can be past the last returned event
// when rows were filtered out.
type EventPage struct {
	Events  []ProducedEvent
	Next    EventCursor
	HasMore bool
}

// EventSource reads produced events visible to the caller of the request
// whose context it receives.
type EventSource interface {
	// Head returns the cursor for "now".
	Head(ctx context.Context) (EventCursor, error)
	// Read returns events after p.After that the caller may read.
	Read(ctx context.Context, p EventReadParams) (EventPage, error)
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

type eventsPollParams struct {
	mcp.ParamsBase
	Name      string         `json:"name"`
	Arguments map[string]any `json:"arguments"`
	Cursor    *string        `json:"cursor"`
	MaxAgeMs  *int64         `json:"maxAgeMs,omitempty"`
	MaxEvents *int64         `json:"maxEvents,omitempty"`
}

type eventOccurrence struct {
	EventID   string          `json:"eventId"`
	Name      string          `json:"name"`
	Timestamp time.Time       `json:"timestamp"`
	Data      json.RawMessage `json:"data"`
}

type eventsPollResult struct {
	mcp.ResultBase
	ResultType string            `json:"resultType"`
	Events     []eventOccurrence `json:"events"`
	Cursor     *string           `json:"cursor"`
	Truncated  bool              `json:"truncated"`
	HasMore    bool              `json:"hasMore"`
	NextPollMs int64             `json:"nextPollMs"`
}

func invalidParams(format string, args ...any) error {
	return &jsonrpc.Error{Code: codeInvalidParams, Message: "invalid params: " + fmt.Sprintf(format, args...)}
}

// RegisterEvents adds the events/list and events/poll methods. The server
// must have been created with WithEvents so that it advertises the
// extension. reqCtx is the HTTP request context, which carries the
// caller's authorization; the SDK does not pass it to custom methods.
func (s *Server) RegisterEvents(reqCtx context.Context, src EventSource) error {
	if !s.eventsEnabled {
		return xerrors.New("server was not created with WithEvents")
	}
	return errors.Join(
		mcp.AddReceivingCustomMethod(s.mcpServer, "events/list",
			func(_ context.Context, _ *mcp.ServerSession, p *eventsListParams) (*eventsListResult, error) {
				if p != nil && p.Cursor != "" {
					return nil, invalidParams("events/list has a single page")
				}
				return &eventsListResult{ResultType: resultTypeComplete, Events: EventCatalog}, nil
			}),
		mcp.AddReceivingCustomMethod(s.mcpServer, "events/poll",
			func(_ context.Context, _ *mcp.ServerSession, p *eventsPollParams) (*eventsPollResult, error) {
				return pollEvents(reqCtx, src, p)
			}),
	)
}

func pollEvents(ctx context.Context, src EventSource, p *eventsPollParams) (*eventsPollResult, error) {
	if p == nil || !knownEventType(p.Name) {
		return nil, invalidParams("unknown event type")
	}
	maxEvents := defaultMaxEvents
	if p.MaxEvents != nil {
		if *p.MaxEvents < 1 {
			return nil, invalidParams("maxEvents must be positive")
		}
		maxEvents = int(min(*p.MaxEvents, maxMaxEvents))
	}
	maxAge := defaultMaxAge
	if p.MaxAgeMs != nil {
		if *p.MaxAgeMs < 0 {
			return nil, invalidParams("maxAgeMs must not be negative")
		}
		maxAge = min(time.Duration(*p.MaxAgeMs)*time.Millisecond, defaultMaxAge)
	}

	if p.Cursor == nil {
		// A null cursor starts from now: return no events, only the
		// cursor to poll from.
		head, err := src.Head(ctx)
		if err != nil {
			return nil, xerrors.Errorf("read event head: %w", err)
		}
		cursor := head.Encode()
		return &eventsPollResult{
			ResultType: resultTypeComplete,
			Events:     []eventOccurrence{},
			Cursor:     &cursor,
			NextPollMs: nextPollMs,
		}, nil
	}
	after, err := DecodeEventCursor(*p.Cursor)
	if err != nil {
		return nil, invalidParams("bad cursor")
	}

	page, err := src.Read(ctx, EventReadParams{
		Name:      p.Name,
		After:     after,
		Arguments: p.Arguments,
		MaxAge:    maxAge,
		MaxEvents: maxEvents,
	})
	if err != nil {
		var rpcErr *jsonrpc.Error
		if errors.As(err, &rpcErr) {
			return nil, rpcErr
		}
		return nil, xerrors.Errorf("read events: %w", err)
	}
	events := make([]eventOccurrence, 0, len(page.Events))
	for _, e := range page.Events {
		events = append(events, eventOccurrence{
			EventID:   strconv.FormatInt(e.ID, 10),
			Name:      e.Name,
			Timestamp: e.Timestamp,
			Data:      e.Data,
		})
	}
	next := page.Next.Encode()
	res := &eventsPollResult{
		ResultType: resultTypeComplete,
		Events:     events,
		Cursor:     &next,
		HasMore:    page.HasMore,
	}
	if !page.HasMore {
		res.NextPollMs = nextPollMs
	}
	return res, nil
}

// InvalidEventArguments returns the error an EventSource sends for
// arguments it cannot use.
func InvalidEventArguments(format string, args ...any) error {
	return invalidParams(format, args...)
}
