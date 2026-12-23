// Package producerevents records the MCP Events that the Coder MCP server
// produces. Callers record events only when the mcp-server-producer-events
// experiment is enabled, in the transaction of the change that the event
// describes, so an event is written if and only if the change commits.
package producerevents

import (
	"context"
	"encoding/json"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/mcp"
)

func insert(ctx context.Context, db database.Store, eventType string, orgID, ownerID, resourceID uuid.UUID, data any, skipRepeat bool) error {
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
		SkipRepeat:     skipRepeat,
	})
	if err != nil {
		return xerrors.Errorf("insert %s event: %w", eventType, err)
	}
	return nil
}

// RecordWorkspaceBuildCompleted records the outcome of a workspace build.
// errorCode is the provisioner job error code; the job's error text is left
// out because it can hold template output. Builds of prebuilt workspaces
// are not recorded: no user waits on them.
func RecordWorkspaceBuildCompleted(ctx context.Context, db database.Store, ws database.Workspace, build database.WorkspaceBuild, status mcp.WorkspaceBuildStatus, errorCode string) error {
	if ws.IsPrebuild() {
		return nil
	}
	return insert(ctx, db, mcp.EventWorkspaceBuildCompleted, ws.OrganizationID, ws.OwnerID, ws.ID, mcp.WorkspaceBuildCompletedData{
		WorkspaceID: ws.ID,
		TemplateID:  ws.TemplateID,
		BuildID:     build.ID,
		BuildNumber: build.BuildNumber,
		Transition:  string(build.Transition),
		Status:      status,
		ErrorCode:   errorCode,
	}, false)
}

// RecordChatStatusChanged records the status of a chat after a write. A
// write that leaves the status as the last event recorded it adds no
// event.
func RecordChatStatusChanged(ctx context.Context, db database.Store, chat database.Chat) error {
	return insert(ctx, db, mcp.EventChatStatusChanged, chat.OrganizationID, chat.OwnerID, chat.ID, mcp.ChatStatusChangedData{
		ChatID: chat.ID,
		Status: string(chat.Status),
	}, true)
}

// RecordChatAutomationRunCompleted records the outcome of a chat automation
// run. reason is empty for an accepted run, and chatID is the chat that the
// run sent to or created.
func RecordChatAutomationRunCompleted(ctx context.Context, db database.Store, automation database.ChatAutomation, trigger mcp.ChatAutomationRunTrigger, outcome database.ChatAutomationRunOutcome, reason string, chatID uuid.NullUUID) error {
	data := mcp.ChatAutomationRunCompletedData{
		AutomationID: automation.ID,
		Trigger:      trigger,
		Outcome:      string(outcome),
		Reason:       reason,
	}
	if chatID.Valid {
		data.ChatID = &chatID.UUID
	}
	return insert(ctx, db, mcp.EventChatAutomationRunCompleted, automation.OrganizationID, automation.OwnerID, automation.ID, data, false)
}

// chatStatusStore records chat.status_changed for every query that
// writes chats.status, in the transaction of the write.
//
// Readers order events by the ID of the writing transaction, which
// Postgres assigns at the transaction's first write. The events of one
// chat are in status order because chatstate locks and bumps the chat
// row before it writes the status. A transaction that writes elsewhere
// first and then changes a chat's status could put that chat's events
// out of order.
type chatStatusStore struct {
	database.Store
	inTx bool
}

// RecordChatStatusChanges wraps db so that each write of a chat status
// also records a chat.status_changed event. Chat status has many writers
// in chatd, and all of them use these queries.
func RecordChatStatusChanges(db database.Store) database.Store {
	return &chatStatusStore{Store: db}
}

func (s *chatStatusStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&chatStatusStore{Store: tx, inTx: true})
	}, opts)
}

// writeChat runs write and records the chat it returns in one
// transaction: the caller's when there is one, else a new one.
func (s *chatStatusStore) writeChat(ctx context.Context, write func(database.Store) (database.Chat, error)) (database.Chat, error) {
	run := func(db database.Store) (database.Chat, error) {
		chat, err := write(db)
		if err != nil {
			return chat, err
		}
		return chat, RecordChatStatusChanged(ctx, db, chat)
	}
	if s.inTx {
		return run(s.Store)
	}
	var chat database.Chat
	err := s.Store.InTx(func(tx database.Store) error {
		var err error
		chat, err = run(tx)
		return err
	}, nil)
	return chat, err
}

func (s *chatStatusStore) InsertChat(ctx context.Context, arg database.InsertChatParams) (database.Chat, error) {
	return s.writeChat(ctx, func(db database.Store) (database.Chat, error) {
		return db.InsertChat(ctx, arg)
	})
}

func (s *chatStatusStore) UpdateChatStatus(ctx context.Context, arg database.UpdateChatStatusParams) (database.Chat, error) {
	return s.writeChat(ctx, func(db database.Store) (database.Chat, error) {
		return db.UpdateChatStatus(ctx, arg)
	})
}

func (s *chatStatusStore) UpdateChatExecutionState(ctx context.Context, arg database.UpdateChatExecutionStateParams) (database.Chat, error) {
	return s.writeChat(ctx, func(db database.Store) (database.Chat, error) {
		return db.UpdateChatExecutionState(ctx, arg)
	})
}
