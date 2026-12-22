// Package producerevents records the MCP Events that the Coder MCP server
// produces. Callers record events only when the mcp-server-producer-events
// experiment is enabled, in the transaction of the change that the event
// describes, so an event is written if and only if the change commits.
package producerevents

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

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

// numberBatchSize bounds the events that one transaction of Number numbers.
const numberBatchSize = 1000

// errAlreadyNumbered makes InTx roll back a numbering transaction that found
// nothing to do. The lock gave the transaction an ID, so a commit would cost a
// WAL flush. The InTx metrics count such a transaction as not successful.
var errAlreadyNumbered = xerrors.New("events already numbered")

// Number gives every committed event that has none its number, which is its
// position in the delivery order, and returns the last number given. Every
// event that committed before the call has a number at or below it.
//
// Readers call it before they read. It writes only when an event waits for a
// number. An event of a transaction that is still open gets a later number
// once it commits, so readers neither wait for the transaction nor skip its
// event.
//
// Under constant writes, polls queue on the counter lock. A poll that gets the
// lock after another poll numbered its events returns without numbering: it
// only checks the events up to the highest unnumbered id it saw before the
// lock, because a newer event has nearly always arrived. An older transaction
// that commits an event with a lower id later only causes an unneeded
// numbering, never a missed event.
func Number(ctx context.Context, db database.Store) (int64, error) {
	//nolint:gocritic // The outbox is a system table, and the numbers reveal
	// no event.
	ctx = dbauthz.AsSystemRestricted(ctx)
	head, err := db.GetMCPServerProducerEventsHead(ctx)
	if err != nil {
		return 0, xerrors.Errorf("get events head: %w", err)
	}
	if head.MaxUnnumberedID == 0 {
		return head.LastSeq, nil
	}
	// The statements after the lock must see what the previous holder of the
	// lock committed, which needs READ COMMITTED.
	opts := &database.TxOptions{Isolation: sql.LevelReadCommitted, TxIdentifier: "mcp_number_producer_events"}
	for {
		var batch database.NumberMCPServerProducerEventsRow
		err := db.InTx(func(tx database.Store) error {
			lockedSeq, err := tx.LockMCPServerProducerEventCounter(ctx)
			if err != nil {
				return xerrors.Errorf("lock event counter: %w", err)
			}
			unnumbered, err := tx.HasUnnumberedMCPServerProducerEvents(ctx, head.MaxUnnumberedID)
			if err != nil {
				return xerrors.Errorf("check unnumbered events: %w", err)
			}
			if !unnumbered {
				// Every event that committed before the call has a number,
				// given by a previous holder of the lock.
				batch.LastSeq = lockedSeq
				return errAlreadyNumbered
			}
			batch, err = tx.NumberMCPServerProducerEvents(ctx, numberBatchSize)
			if err != nil {
				return xerrors.Errorf("number events: %w", err)
			}
			return nil
		}, opts)
		if errors.Is(err, errAlreadyNumbered) {
			return batch.LastSeq, nil
		}
		if err != nil {
			return 0, err
		}
		if batch.Numbered < numberBatchSize {
			return batch.LastSeq, nil
		}
	}
}

// chatStatusStore records chat.status_changed for every query that
// writes chats.status, in the transaction of the write.
//
// Readers get events in the order that Number gives them. The events of one
// chat are in status order: the write locks the chat row until its
// transaction ends, so the event of the next status has a higher ID and
// commits later.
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
