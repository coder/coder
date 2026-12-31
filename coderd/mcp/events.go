package mcp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
)

// EventsExtensionID identifies the MCP Events extension (SEP-3415).
const EventsExtensionID = "io.modelcontextprotocol/events"

// Event types that the Coder MCP server produces.
const (
	EventWorkspaceBuildCompleted = "workspace.build.completed"
	EventChatStatusChanged       = "chat.status_changed"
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

// ChatStatusChangedData is the payload of EventChatStatusChanged. Status
// is a chat status such as running or requires_action.
type ChatStatusChangedData struct {
	ChatID uuid.UUID `json:"chat_id"`
	Status string    `json:"status"`
}

const (
	// defaultMaxEvents and maxMaxEvents bound one events/poll page.
	defaultMaxEvents = 50
	maxMaxEvents     = 100
	// maxMaxAge bounds how far back a poll reads. It is also the value
	// when the client sends no maxAgeMs.
	maxMaxAge = 24 * time.Hour
	// nextPollMs is the interval the server asks clients to wait between
	// polls that found nothing more to read.
	nextPollMs = 10_000
	// resultTypeComplete marks a result that is final, as the extension
	// asks of every events/* result.
	resultTypeComplete = "complete"
	// codeInvalidParams is the JSON-RPC error code for bad params.
	codeInvalidParams = -32602
	// codeHeaderMismatch is the MCP error code for routing headers that
	// do not match the request body.
	codeHeaderMismatch = -32020
	// codeEventNotFound is the extension's error code for an event type
	// that the server does not offer to the caller.
	codeEventNotFound = -32023
	// codeEventForbidden is the extension's error code for an event type
	// that the caller may not poll.
	codeEventForbidden = -32024
	// minVersionForStandardHeaders is the first protocol revision that
	// requires the Mcp-Method and Mcp-Name headers.
	minVersionForStandardHeaders = "2026-07-28"
)

// EventType is one entry of the events/list result.
type EventType struct {
	Name          string          `json:"name"`
	Description   string          `json:"description,omitempty"`
	Delivery      []string        `json:"delivery"`
	InputSchema   json.RawMessage `json:"inputSchema,omitempty"`
	PayloadSchema json.RawMessage `json:"payloadSchema,omitempty"`
	// Group is the heading that settings pages list the type under. It is
	// not part of the events/list result.
	Group string `json:"-"`
}

// Event type groups.
const (
	EventGroupWorkspaces = "Workspaces"
	EventGroupChats      = "Chats"
)

// EventCatalog lists the event types the server produces. Payloads hold
// only IDs, enums and numbers: names, titles and error text are written by
// users or templates, and an agent must not read them as instructions.
// Agents fetch details through tools under their own authorization.
var EventCatalog = []EventType{
	{
		Name:        EventWorkspaceBuildCompleted,
		Description: "A build of a workspace that you can read succeeded, failed or was canceled.",
		Delivery:    []string{"poll"},
		Group:       EventGroupWorkspaces,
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
	{
		Name:        EventChatStatusChanged,
		Description: "A chat that you can read changed status, for example to requires_action.",
		Delivery:    []string{"poll"},
		Group:       EventGroupChats,
		InputSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"chat_id":{"type":"string","format":"uuid","description":"Only this chat."},` +
			`"status":{"type":"string","enum":` + chatStatusEnum + `,"description":"Only changes to this status."}` +
			`},"additionalProperties":false}`),
		PayloadSchema: json.RawMessage(`{"type":"object","properties":{` +
			`"chat_id":{"type":"string","format":"uuid"},` +
			`"status":{"type":"string","enum":` + chatStatusEnum + `}` +
			`},"required":["chat_id","status"]}`),
	},
}

// chatStatusEnum lists the chat statuses as a JSON array.
const chatStatusEnum = `["waiting","running","error","requires_action","interrupting","paused"]`

func knownEventType(name string) bool {
	_, ok := LookupEventType(name)
	return ok
}

// LookupEventType returns the catalog entry of the event type name.
func LookupEventType(name string) (EventType, bool) {
	for _, et := range EventCatalog {
		if et.Name == name {
			return et, true
		}
	}
	return EventType{}, false
}

// EventAccess is what the caller of a request may do with one event type.
// An event is recorded only when its organization records the type and its
// owner turned the type on in that organization.
type EventAccess int

const (
	// EventAccessOff means that no organization of the caller records the
	// type.
	EventAccessOff EventAccess = iota
	// EventAccessNotOptedIn means that an organization of the caller
	// records the type, but the caller turned it on in none of them.
	EventAccessNotOptedIn
	// EventAccessOn means that the caller turned the type on in an
	// organization that records it.
	EventAccessOn
)

// EventCursor is a position in the event outbox: the writing
// transaction's ID and the row ID. Rows are read in (Xid, ID) order. At is
// the time up to which a reader at this position has seen every event.
type EventCursor struct {
	Xid int64
	ID  int64
	At  time.Time
}

// After reports whether c is a later position than o.
func (c EventCursor) After(o EventCursor) bool {
	return c.Xid > o.Xid || (c.Xid == o.Xid && c.ID > o.ID)
}

const cursorPrefix = "v1:"

// Encode returns the opaque cursor string sent to clients.
func (c EventCursor) Encode() string {
	return base64.RawURLEncoding.EncodeToString(
		[]byte(cursorPrefix + strconv.FormatInt(c.Xid, 10) + ":" + strconv.FormatInt(c.ID, 10) +
			":" + strconv.FormatInt(c.At.UnixMilli(), 10)))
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
	parts := strings.Split(rest, ":")
	if len(parts) != 3 {
		return EventCursor{}, xerrors.New("malformed cursor")
	}
	xidStr, idStr, atStr := parts[0], parts[1], parts[2]
	xid, err := strconv.ParseInt(xidStr, 10, 64)
	if err != nil {
		return EventCursor{}, xerrors.Errorf("parse cursor xid: %w", err)
	}
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return EventCursor{}, xerrors.Errorf("parse cursor id: %w", err)
	}
	at, err := strconv.ParseInt(atStr, 10, 64)
	if err != nil {
		return EventCursor{}, xerrors.Errorf("parse cursor time: %w", err)
	}
	return EventCursor{Xid: xid, ID: id, At: time.UnixMilli(at)}, nil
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
// when rows were filtered out. Truncated reports that the reader can
// have missed events: rows after the cursor were older than MaxAge, or
// were purged.
type EventPage struct {
	Events    []ProducedEvent
	Next      EventCursor
	HasMore   bool
	Truncated bool
}

// EventHead is the reader's view of the outbox at the start of a poll.
type EventHead struct {
	// Cursor is a position before which every row is visible or will
	// never exist.
	Cursor EventCursor
	// NextXid is the next transaction ID of the cluster. No cursor that
	// this cluster issued is past it.
	NextXid int64
}

// EventSource reads produced events visible to the caller of the request
// whose context it receives.
type EventSource interface {
	// Access returns the caller's access to each event type. A type that
	// is missing is EventAccessOff.
	Access(ctx context.Context) (map[string]EventAccess, error)
	// Head returns the current EventHead. Its cursor's At is the current
	// time.
	Head(ctx context.Context) (EventHead, error)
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

// InvalidEventArguments returns the error an EventSource sends for
// arguments it cannot use.
func InvalidEventArguments(format string, args ...any) error {
	return invalidParams(format, args...)
}

// RegisterEvents adds the events/list and events/poll methods. The server
// must have been created with WithEvents so that it advertises the
// extension. reqCtx is the HTTP request context, which carries the
// caller's authorization; the SDK does not pass it to custom methods.
// metrics may be nil.
func (s *Server) RegisterEvents(reqCtx context.Context, src EventSource, metrics *EventMetrics) error {
	if !s.eventsEnabled {
		return xerrors.New("server was not created with WithEvents")
	}
	return errors.Join(
		mcp.AddReceivingCustomMethod(s.mcpServer, "events/list",
			func(_ context.Context, _ *mcp.ServerSession, p *eventsListParams) (*eventsListResult, error) {
				if p != nil && p.Cursor != "" {
					return nil, invalidParams("events/list has a single page")
				}
				events, err := listEvents(reqCtx, src)
				if err != nil {
					return nil, s.wireError(reqCtx, err)
				}
				return &eventsListResult{ResultType: resultTypeComplete, Events: events}, nil
			}),
		mcp.AddReceivingCustomMethod(s.mcpServer, "events/poll",
			func(_ context.Context, _ *mcp.ServerSession, p *eventsPollParams) (*eventsPollResult, error) {
				start := time.Now()
				res, err := pollEvents(reqCtx, src, p)
				err = s.wireError(reqCtx, err)
				if p != nil && knownEventType(p.Name) {
					metrics.observePoll(p.Name, time.Since(start), err)
					if res != nil {
						for _, e := range res.Events {
							metrics.observeDelivery(e.Name, start.Sub(e.Timestamp))
						}
					}
				}
				return res, err
			}),
	)
}

// wireError keeps a JSON-RPC error and logs any other error, which is sent
// as a generic internal error so that database details stay on the server.
func (s *Server) wireError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	var rpcErr *jsonrpc.Error
	if errors.As(err, &rpcErr) {
		return rpcErr
	}
	s.Logger.Error(ctx, "serve MCP events request", slog.Error(err))
	return &jsonrpc.Error{Code: jsonrpc.CodeInternalError, Message: "internal error"}
}

// listEvents returns the catalog entries of the event types that an
// organization of the caller records. A type the caller has not turned on
// is listed, so that a client learns from its poll how to turn it on.
func listEvents(ctx context.Context, src EventSource) ([]EventType, error) {
	access, err := src.Access(ctx)
	if err != nil {
		return nil, xerrors.Errorf("read event access: %w", err)
	}
	events := []EventType{}
	for _, et := range EventCatalog {
		if access[et.Name] != EventAccessOff {
			events = append(events, et)
		}
	}
	return events, nil
}

func pollEvents(ctx context.Context, src EventSource, p *eventsPollParams) (*eventsPollResult, error) {
	if p == nil || !knownEventType(p.Name) {
		return nil, invalidParams("unknown event type")
	}
	access, err := src.Access(ctx)
	if err != nil {
		return nil, xerrors.Errorf("read event access: %w", err)
	}
	switch access[p.Name] {
	case EventAccessOff:
		return nil, &jsonrpc.Error{
			Code:    codeEventNotFound,
			Message: fmt.Sprintf("no organization of yours records %s events: an organization admin must record the event type on the MCP events page in AI settings (/ai/settings/mcp-events)", p.Name),
		}
	case EventAccessNotOptedIn:
		return nil, &jsonrpc.Error{
			Code:    codeEventForbidden,
			Message: fmt.Sprintf("you have not turned on %s events: turn them on for an organization that records them, on the MCP events page in Coder Agents settings (/agents/settings/mcp-events)", p.Name),
		}
	}
	maxEvents := defaultMaxEvents
	if p.MaxEvents != nil {
		if *p.MaxEvents < 1 {
			return nil, invalidParams("maxEvents must be positive")
		}
		maxEvents = int(min(*p.MaxEvents, maxMaxEvents))
	}
	maxAge := maxMaxAge
	if p.MaxAgeMs != nil {
		if *p.MaxAgeMs < 1 {
			return nil, invalidParams("maxAgeMs must be positive")
		}
		maxAge = time.Duration(min(*p.MaxAgeMs, maxMaxAge.Milliseconds())) * time.Millisecond
	}

	// Read the head before the page. Every row before the head is visible
	// to the page's read, so when the page holds every remaining row the
	// cursor can move to the head without skipping a row.
	h, err := src.Head(ctx)
	if err != nil {
		return nil, xerrors.Errorf("read event head: %w", err)
	}
	head := h.Cursor
	if p.Cursor == nil {
		// A null cursor starts from now: return no events, only the
		// cursor to poll from.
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
	if after.Xid > h.NextXid {
		// The cursor comes from another cluster, for example from before
		// a restore from a dump. Start again from now.
		cursor := head.Encode()
		return &eventsPollResult{
			ResultType: resultTypeComplete,
			Events:     []eventOccurrence{},
			Cursor:     &cursor,
			Truncated:  true,
			NextPollMs: nextPollMs,
		}, nil
	}

	page, err := src.Read(ctx, EventReadParams{
		Name:      p.Name,
		After:     after,
		Arguments: p.Arguments,
		MaxAge:    maxAge,
		MaxEvents: maxEvents,
	})
	if err != nil {
		return nil, xerrors.Errorf("read events: %w", err)
	}
	if !page.HasMore && !page.Next.After(head) {
		page.Next = head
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
		Truncated:  page.Truncated,
		HasMore:    page.HasMore,
	}
	if !page.HasMore {
		res.NextPollMs = nextPollMs
	}
	return res, nil
}

// maxRoutedBodyBytes bounds the body that requireEventName reads. An
// events/poll request is a few hundred bytes.
const maxRoutedBodyBytes = 1 << 20

// requireEventName rejects an events/poll request whose Mcp-Name header
// is missing or does not match params.name, as the extension requires
// from protocol revision 2026-07-28. The SDK checks Mcp-Method for every
// request but Mcp-Name only for tools, prompts and resources.
func requireEventName(logger slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		version := r.Header.Get("Mcp-Protocol-Version")
		if r.Method != http.MethodPost || version < minVersionForStandardHeaders ||
			r.Header.Get("Mcp-Method") != "events/poll" {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, maxRoutedBodyBytes+1))
		_ = r.Body.Close()
		if err != nil {
			http.Error(w, "read request body", http.StatusBadRequest)
			return
		}
		if len(body) > maxRoutedBodyBytes {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))

		msg, ok := parseEventRequest(body)
		if !ok || msg.method != "events/poll" {
			// The SDK rejects a body that is not JSON-RPC or does not
			// match Mcp-Method.
			next.ServeHTTP(w, r)
			return
		}
		header, ok := decodeHeaderValue(r.Header.Get("Mcp-Name"))
		var problem string
		switch {
		case r.Header.Get("Mcp-Name") == "":
			problem = "missing required Mcp-Name header for method \"events/poll\""
		case !ok:
			problem = "Mcp-Name header has a bad base64 value"
		case header != msg.name:
			problem = "header mismatch: Mcp-Name header value does not match params.name"
		default:
			next.ServeHTTP(w, r)
			return
		}
		writeHeaderMismatch(r.Context(), logger, w, msg.id, problem)
	})
}

type eventRequest struct {
	id     json.RawMessage
	method string
	name   string
}

// parseEventRequest reads the id, method and params.name of a JSON-RPC
// request. Keys match exactly, as in the SDK's decoder: encoding/json
// would also match "NAME", so a body could carry a name for this check
// and another for the SDK.
func parseEventRequest(body []byte) (eventRequest, bool) {
	var msg map[string]json.RawMessage
	if json.Unmarshal(body, &msg) != nil {
		return eventRequest{}, false
	}
	var req eventRequest
	req.id = msg["id"]
	if json.Unmarshal(msg["method"], &req.method) != nil {
		return eventRequest{}, false
	}
	var params map[string]json.RawMessage
	if json.Unmarshal(msg["params"], &params) != nil {
		return eventRequest{}, false
	}
	if raw, ok := params["name"]; ok && json.Unmarshal(raw, &req.name) != nil {
		return eventRequest{}, false
	}
	return req, true
}

// decodeHeaderValue reverses the Streamable HTTP value encoding, in which a
// value that is not printable ASCII is sent as =?base64?...?=.
func decodeHeaderValue(v string) (string, bool) {
	inner, ok := strings.CutPrefix(v, "=?base64?")
	if !ok {
		return v, true
	}
	inner, ok = strings.CutSuffix(inner, "?=")
	if !ok {
		return v, true
	}
	raw, err := base64.StdEncoding.DecodeString(inner)
	if err != nil {
		return "", false
	}
	return string(raw), true
}

func writeHeaderMismatch(ctx context.Context, logger slog.Logger, w http.ResponseWriter, id json.RawMessage, message string) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	resp, err := json.Marshal(struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Error   jsonrpc.Error   `json:"error"`
	}{
		JSONRPC: "2.0",
		ID:      id,
		Error:   jsonrpc.Error{Code: codeHeaderMismatch, Message: message},
	})
	if err != nil {
		logger.Error(ctx, "encode MCP header mismatch response", slog.Error(err))
		http.Error(w, message, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	if _, err := w.Write(resp); err != nil {
		logger.Debug(ctx, "write MCP header mismatch response", slog.Error(err))
	}
}
