// Package producerevents records the MCP Events that the Coder MCP server
// produces. Recording runs only when the mcp-server-producer-events
// experiment is enabled; callers check the experiment.
package producerevents

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/codersdk"
)

// insertTimeout bounds one outbox insert made from Publish.
const insertTimeout = 5 * time.Second

// Event type names, as the Coder MCP server lists them.
const (
	WorkspaceBuildFailed = mcp.EventWorkspaceBuildFailed
	ChatStatusChanged    = mcp.EventChatStatusChanged
)

// WorkspaceBuildFailedData is the payload of WorkspaceBuildFailed.
type WorkspaceBuildFailedData struct {
	WorkspaceID uuid.UUID `json:"workspace_id"`
	TemplateID  uuid.UUID `json:"template_id"`
	BuildID     uuid.UUID `json:"build_id"`
	BuildNumber int32     `json:"build_number"`
	Transition  string    `json:"transition"`
	ErrorCode   string    `json:"error_code,omitempty"`
}

// ChatStatusChangedData is the payload of ChatStatusChanged.
type ChatStatusChangedData struct {
	ChatID uuid.UUID `json:"chat_id"`
	Status string    `json:"status"`
}

func insert(ctx context.Context, db database.Store, eventType string, orgID, ownerID, resourceID uuid.UUID, data any) error {
	raw, err := json.Marshal(data)
	if err != nil {
		return xerrors.Errorf("marshal event data: %w", err)
	}
	//nolint:gocritic // The outbox is a system table. Readers authorize each
	// event against the resource it names.
	err = db.InsertMCPServerProducerEvent(dbauthz.AsSystemRestricted(ctx), database.InsertMCPServerProducerEventParams{
		EventType:      eventType,
		OrganizationID: orgID,
		OwnerID:        ownerID,
		ResourceID:     resourceID,
		Data:           raw,
	})
	if err != nil {
		return xerrors.Errorf("insert %s event: %w", eventType, err)
	}
	return nil
}

// RecordWorkspaceBuildFailed records a failed or canceled workspace build.
// The job's error text is left out: it can hold template output.
func RecordWorkspaceBuildFailed(ctx context.Context, db database.Store, ws database.WorkspaceTable, build database.WorkspaceBuild, errorCode string) error {
	return insert(ctx, db, WorkspaceBuildFailed, ws.OrganizationID, ws.OwnerID, ws.ID, WorkspaceBuildFailedData{
		WorkspaceID: ws.ID,
		TemplateID:  ws.TemplateID,
		BuildID:     build.ID,
		BuildNumber: build.BuildNumber,
		Transition:  string(build.Transition),
		ErrorCode:   errorCode,
	})
}

// RecordChatStatusChanged records the status of a chat after a change.
func RecordChatStatusChanged(ctx context.Context, db database.Store, chat codersdk.Chat) error {
	return insert(ctx, db, ChatStatusChanged, chat.OrganizationID, chat.OwnerID, chat.ID, ChatStatusChangedData{
		ChatID: chat.ID,
		Status: string(chat.Status),
	})
}

// chatStatusRecorder records ChatStatusChanged for every chat watch event
// of kind status_change that passes through Publish. Chat status changes
// have many writers in chatd but all of them publish here.
type chatStatusRecorder struct {
	pubsub.Pubsub
	db     database.Store
	logger slog.Logger
}

// RecordChatStatusChanges wraps ps so that each chat status_change watch
// event it publishes is also recorded as a ChatStatusChanged event.
func RecordChatStatusChanges(ps pubsub.Pubsub, db database.Store, logger slog.Logger) pubsub.Pubsub {
	return &chatStatusRecorder{Pubsub: ps, db: db, logger: logger}
}

func (r *chatStatusRecorder) Publish(event string, message []byte) error {
	if strings.HasPrefix(event, "chat:owner:") {
		r.record(message)
	}
	return r.Pubsub.Publish(event, message)
}

func (r *chatStatusRecorder) record(message []byte) {
	var ev codersdk.ChatWatchEvent
	if err := json.Unmarshal(message, &ev); err != nil || ev.Kind != codersdk.ChatWatchEventKindStatusChange || ev.Chat.ID == uuid.Nil {
		return
	}
	// Publish has no context. A short-lived background context bounds the
	// insert so a slow database does not hold the publisher for long.
	ctx, cancel := context.WithTimeout(context.Background(), insertTimeout)
	defer cancel()
	if err := RecordChatStatusChanged(ctx, r.db, ev.Chat); err != nil {
		r.logger.Warn(ctx, "record chat status changed event", slog.F("chat_id", ev.Chat.ID), slog.Error(err))
	}
}
