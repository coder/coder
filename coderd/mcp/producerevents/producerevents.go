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
	"math"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/quartz"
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

const (
	// numberBatchSize bounds the events that one numbering transaction
	// numbers.
	numberBatchSize = 1000
	// numberBudget bounds the time that one Number call spends numbering, so
	// that a backlog does not hold one poll for long. A batch takes
	// milliseconds, and rounds number every numberInterval, so a backlog
	// builds up only from a burst of writes.
	numberBudget = 500 * time.Millisecond
	// numberInterval is the time between two rounds that the Numberer runs
	// on its own, so that events do not pile up while no reader polls: a
	// reader that starts after a quiet period finds few events to number.
	numberInterval = 10 * time.Second
	// numberCommittedTimeout bounds the time that NumberCommitted waits for
	// a round.
	numberCommittedTimeout = 10 * time.Second
	// numberRetryWait and numberRetryJitter set the wait of a round between
	// two tries of the counter lock: numberRetryWait plus up to
	// numberRetryJitter. The jitter keeps the rounds of several coderds out
	// of step.
	numberRetryWait   = 10 * time.Millisecond
	numberRetryJitter = 40 * time.Millisecond
	// numberErrorWait is the wait between a round that failed and the next,
	// while a NumberCommitted call waits.
	numberErrorWait = time.Second
)

// Tags of the clock calls of the numbering, which tests trap.
const (
	clockTag         = "producerevents"
	clockTagBudget   = "budget"
	clockTagError    = "error"
	clockTagInterval = "interval"
	clockTagRetry    = "retry"
	clockTagWait     = "wait"
)

// ErrNumberTimeout is returned by NumberCommitted when no round numbered the
// events that committed before the call within its time bound, because
// other readers held the counter lock, the backlog was large, or the rounds
// failed.
var ErrNumberTimeout = xerrors.New("timed out numbering events")

// errRoundUnwanted ends a round that found the counter lock held while no
// NumberCommitted call waits. The holder numbers, and the next round goes on
// from there.
var errRoundUnwanted = xerrors.New("no reader waits for the round")

// Numberer numbers the events for the readers of one coderd. Readers that
// hold a cursor number with Number. Rounds, which number every event that
// committed before the round started, run one at a time on a goroutine of
// their own: for readers that start from now and call NumberCommitted, and
// every numberInterval.
type Numberer struct {
	logger slog.Logger
	db     database.Store
	clock  quartz.Clock
	cancel context.CancelFunc
	closed chan struct{}
	// kick wakes the goroutine when a NumberCommitted call waits for a
	// round.
	kick chan struct{}

	mu sync.Mutex
	// started counts the rounds that have started, and wanted is the latest
	// round that a NumberCommitted call waits for.
	started, wanted uint64
	// waiting counts the NumberCommitted calls that wait for a round.
	waiting int
	// succeeded is the latest round that succeeded, and lastSeq its result.
	succeeded uint64
	lastSeq   int64
	// ended is closed, and replaced, when a round ends.
	ended chan struct{}
}

// NewNumberer starts the rounds for the readers of one coderd. The caller
// must call Close.
func NewNumberer(logger slog.Logger, db database.Store, clock quartz.Clock) *Numberer {
	ctx, cancel := context.WithCancel(context.Background())
	//nolint:gocritic // The outbox is a system table, and the numbers reveal
	// no event.
	ctx = dbauthz.AsSystemRestricted(ctx)
	n := &Numberer{
		logger: logger,
		db:     db,
		clock:  clock,
		cancel: cancel,
		closed: make(chan struct{}),
		kick:   make(chan struct{}, 1),
		ended:  make(chan struct{}),
	}
	ticker := clock.NewTicker(numberInterval, clockTag, clockTagInterval)
	go n.run(ctx, ticker)
	return n
}

// Close stops the rounds and waits for the current one to end.
func (n *Numberer) Close() {
	n.cancel()
	<-n.closed
}

// Number gives committed events that have none their number, which is their
// position in the delivery order, and returns the last number given. Every
// event without a number at or below it gets a higher number later, so the
// result is a cursor that skips no event.
//
// Readers that already hold a cursor call it before they read. It writes
// only when an event waits for a number. An event of a transaction that is
// still open gets a later number once it commits, so readers neither wait
// for the transaction nor skip its event.
//
// Number never waits for the counter lock: readers under constant writes do
// not queue on it and hold database connections. When another reader holds
// the lock, or when numbering takes longer than numberBudget, it returns
// before every committed event has its number. Those events get theirs from
// a later call or round, and reach the reader on a later poll; a backlog of
// many batches can take several polls. A reader without a cursor must use
// NumberCommitted instead.
func (n *Numberer) Number(ctx context.Context) (int64, error) {
	//nolint:gocritic // The outbox is a system table, and the numbers reveal
	// no event.
	ctx = dbauthz.AsSystemRestricted(ctx)
	head, err := n.db.GetMCPServerProducerEventsHead(ctx, math.MaxInt64)
	if err != nil {
		return 0, xerrors.Errorf("get events head: %w", err)
	}
	lastSeq := head.LastSeq
	if !head.Pending {
		return lastSeq, nil
	}
	start := n.clock.Now(clockTag, clockTagBudget)
	for {
		locked, batch, err := numberBatch(ctx, n.db)
		if err != nil {
			return 0, err
		}
		if !locked {
			return lastSeq, nil
		}
		lastSeq = batch.LastSeq
		if batch.Numbered < numberBatchSize {
			return lastSeq, nil
		}
		if n.clock.Since(start, clockTag, clockTagBudget) >= numberBudget {
			return lastSeq, nil
		}
	}
}

// NumberCommitted is Number for a reader that starts from now. Every event
// that committed before the call has a number at or below the result, so a
// reader that starts from it gets no event from before it started. An event
// of a transaction that is still open during the call can be on either
// side.
//
// Unless no event waits for a number, it waits, without a database
// connection, for a round that starts after the call; calls that wait at
// the same time share one. After numberCommittedTimeout it returns
// ErrNumberTimeout rather than an earlier number. The rounds go on, and
// every batch commits on its own, so a retry continues where the numbering
// got to.
func (n *Numberer) NumberCommitted(ctx context.Context) (int64, error) {
	//nolint:gocritic // The outbox is a system table, and the numbers reveal
	// no event.
	head, err := n.db.GetMCPServerProducerEventsHead(dbauthz.AsSystemRestricted(ctx), math.MaxInt64)
	if err != nil {
		return 0, xerrors.Errorf("get events head: %w", err)
	}
	if !head.Pending {
		return head.LastSeq, nil
	}
	// A round that starts after this point numbers every event that
	// committed before the call. One that started earlier can miss some.
	n.mu.Lock()
	want := n.started + 1
	n.wanted = max(n.wanted, want)
	n.waiting++
	n.mu.Unlock()
	defer func() {
		n.mu.Lock()
		n.waiting--
		n.mu.Unlock()
	}()
	select {
	case n.kick <- struct{}{}:
	default:
	}
	timer := n.clock.NewTimer(numberCommittedTimeout, clockTag, clockTagWait)
	defer timer.Stop()
	for {
		seq, ok, ended := n.result(want)
		if ok {
			return seq, nil
		}
		select {
		case <-ended:
		case <-timer.C:
			if seq, ok, _ := n.result(want); ok {
				return seq, nil
			}
			return 0, ErrNumberTimeout
		case <-ctx.Done():
			return 0, ctx.Err()
		case <-n.closed:
			return 0, xerrors.New("numberer closed")
		}
	}
}

// result returns the result of the latest round that succeeded when that
// is round want or a later one. Otherwise it returns the channel that the
// end of the current or next round closes.
func (n *Numberer) result(want uint64) (int64, bool, <-chan struct{}) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.succeeded >= want {
		return n.lastSeq, true, nil
	}
	return 0, false, n.ended
}

func (n *Numberer) run(ctx context.Context, ticker *quartz.Ticker) {
	defer close(n.closed)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-n.kick:
			if !n.roundWanted() {
				// The round that the call waited for has run.
				continue
			}
		}
		n.runRounds(ctx)
	}
}

// roundWanted reports whether a NumberCommitted call waits for a round that
// has not succeeded.
func (n *Numberer) roundWanted() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.roundWantedLocked()
}

func (n *Numberer) roundWantedLocked() bool {
	return n.waiting > 0 && n.wanted > n.succeeded
}

// runRounds runs a round, and more while a NumberCommitted call waits for
// one.
func (n *Numberer) runRounds(ctx context.Context) {
	for {
		n.mu.Lock()
		n.started++
		round := n.started
		n.mu.Unlock()
		seq, err := n.numberRound(ctx)
		n.mu.Lock()
		if err == nil {
			n.succeeded, n.lastSeq = round, seq
		}
		close(n.ended)
		n.ended = make(chan struct{})
		wanted := n.roundWantedLocked()
		n.mu.Unlock()
		if ctx.Err() != nil {
			return
		}
		failed := err != nil && !errors.Is(err, errRoundUnwanted)
		if failed {
			n.logger.Error(ctx, "number mcp producer events", slog.Error(err))
		}
		if !wanted {
			return
		}
		if failed {
			timer := n.clock.NewTimer(numberErrorWait, clockTag, clockTagError)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

// numberRound numbers every event that committed before the round started,
// and returns the last number given. While another reader holds the counter
// lock, it waits for that reader only if a NumberCommitted call waits.
func (n *Numberer) numberRound(ctx context.Context) (int64, error) {
	head, err := n.db.GetMCPServerProducerEventsHead(ctx, math.MaxInt64)
	if err != nil {
		return 0, xerrors.Errorf("get events head: %w", err)
	}
	if !head.Pending {
		return head.LastSeq, nil
	}
	// Every event that committed before the round has an id at or below
	// target. Events that commit later can have a lower id, but they come
	// from transactions that were open when the round started. Bounding the
	// round by target keeps writes that keep coming from holding it forever.
	target := head.MaxID
	for {
		locked, batch, err := numberBatch(ctx, n.db)
		if err != nil {
			return 0, err
		}
		if locked && batch.Numbered < numberBatchSize {
			// The batch numbered every committed event without a number,
			// except those that the retention purge is deleting, which are
			// older than any reader reads.
			return batch.LastSeq, nil
		}
		if !locked {
			// Another reader numbers. Unless a reader waits for the round,
			// leave the rest to it rather than retry for as long as it
			// holds the lock.
			n.mu.Lock()
			waiting := n.waiting > 0
			n.mu.Unlock()
			if !waiting {
				return 0, errRoundUnwanted
			}
			// Wait, then check whether the holder numbered the events of the
			// round.
			wait := numberRetryWait + rand.N(numberRetryJitter) //nolint:gosec // Jitter does not need cryptographic randomness.
			timer := n.clock.NewTimer(wait, clockTag, clockTagRetry)
			select {
			case <-ctx.Done():
				timer.Stop()
				return 0, ctx.Err()
			case <-timer.C:
			}
		}
		head, err = n.db.GetMCPServerProducerEventsHead(ctx, target)
		if err != nil {
			return 0, xerrors.Errorf("get events head: %w", err)
		}
		if !head.Pending {
			return head.LastSeq, nil
		}
	}
}

// numberBatch numbers up to numberBatchSize events if it gets the counter
// lock without waiting.
func numberBatch(ctx context.Context, db database.Store) (bool, database.NumberMCPServerProducerEventsRow, error) {
	var (
		locked bool
		batch  database.NumberMCPServerProducerEventsRow
	)
	// The statement after the lock must see what the previous holder of the
	// lock committed, which needs READ COMMITTED.
	opts := &database.TxOptions{Isolation: sql.LevelReadCommitted, TxIdentifier: "mcp_number_producer_events"}
	err := db.InTx(func(tx database.Store) error {
		var err error
		locked, err = tx.TryLockMCPServerProducerEventCounter(ctx)
		if err != nil {
			return xerrors.Errorf("lock event counter: %w", err)
		}
		if !locked {
			return nil
		}
		batch, err = tx.NumberMCPServerProducerEvents(ctx, numberBatchSize)
		if err != nil {
			return xerrors.Errorf("number events: %w", err)
		}
		return nil
	}, opts)
	return locked, batch, err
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
