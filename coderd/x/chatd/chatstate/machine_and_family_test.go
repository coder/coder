package chatstate_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type chatReadCounts struct {
	mu          sync.Mutex
	getChatByID int
	queueHead   int
}

type chatReadCountingStore struct {
	database.Store
	counts *chatReadCounts
	inTx   bool
}

func (s *chatReadCountingStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&chatReadCountingStore{Store: tx, counts: s.counts, inTx: true})
	}, opts)
}

func (s *chatReadCountingStore) GetChatByID(ctx context.Context, id uuid.UUID) (database.Chat, error) {
	if s.inTx {
		s.counts.mu.Lock()
		s.counts.getChatByID++
		s.counts.mu.Unlock()
	}
	return s.Store.GetChatByID(ctx, id)
}

func (s *chatReadCountingStore) GetChatQueuedMessageHead(ctx context.Context, id uuid.UUID) (database.ChatQueuedMessage, error) {
	if s.inTx {
		s.counts.mu.Lock()
		s.counts.queueHead++
		s.counts.mu.Unlock()
	}
	return s.Store.GetChatQueuedMessageHead(ctx, id)
}

type lockAttemptStore struct {
	database.Store
	attempted chan struct{}
	once      *sync.Once
}

func (s *lockAttemptStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&lockAttemptStore{Store: tx, attempted: s.attempted, once: s.once})
	}, opts)
}

func (s *lockAttemptStore) LockChatAndBumpSnapshotVersion(ctx context.Context, id uuid.UUID) (database.Chat, error) {
	s.once.Do(func() { close(s.attempted) })
	return s.Store.LockChatAndBumpSnapshotVersion(ctx, id)
}

func TestChatMachineBasicsAndSnapshotReads(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	// Missing chat rejects Update and ReadSnapshot propagates ErrNoRows.
	missingID := uuid.New()
	_, err := f.machine(missingID).Update(ctx, func(*chatstate.Tx, database.Store, *chatstate.ChatSnapshot) error { return nil })
	require.ErrorIs(t, err, chatstate.ErrChatNotFound)
	err = f.machine(missingID).ReadSnapshot(func(store database.Store) error { _, e := store.GetChatByID(ctx, missingID); return e })
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Empty(t, f.Pub.channels)

	// Snapshot matches DB, Lock & ReadSnapshot do not bump or publish, callback error rolls back.
	created := createTestChat(t, f)
	m := f.machine(created.Chat.ID)
	f.mustUpdate(ctx, t, created.Chat.ID, func(tx *chatstate.Tx, store database.Store, snap *chatstate.ChatSnapshot) error {
		require.Equal(t, store, tx.Store())
		read, err := store.GetChatByID(ctx, created.Chat.ID)
		require.NoError(t, err)
		require.Equal(t, read, snap.Chat)
		require.Equal(t, chatstate.StateR0, snap.State())
		return nil
	})
	before := f.readChat(ctx, t, created.Chat.ID)
	pubsBefore := len(f.Pub.channels)
	require.NoError(t, m.Lock(ctx, func(database.Store) error { return nil }))
	require.NoError(t, m.ReadSnapshot(func(database.Store) error { return nil }))
	require.Equal(t, before.SnapshotVersion, f.readChat(ctx, t, created.Chat.ID).SnapshotVersion)
	require.Equal(t, pubsBefore, len(f.Pub.channels))

	sentinel := xerrors.New("callback failed")
	updated, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.FinishTurn(chatstate.FinishTurnInput{}); err != nil {
			return err
		}
		return sentinel
	})
	require.ErrorIs(t, err, sentinel)
	require.Zero(t, updated)
	require.Equal(t, before.SnapshotVersion, f.readChat(ctx, t, created.Chat.ID).SnapshotVersion)
	require.Equal(t, pubsBefore, len(f.Pub.channels))

	// Lock rolls back callback writes on error.
	err = m.Lock(ctx, func(store database.Store) error {
		_, werr := store.UpdateChatTitleByID(ctx, database.UpdateChatTitleByIDParams{ID: created.Chat.ID, Title: "rollback-me", TitleSource: database.ChatTitleSourceUser})
		require.NoError(t, werr)
		return sentinel
	})
	require.ErrorIs(t, err, sentinel)
	require.Equal(t, before.Title, f.readChat(ctx, t, created.Chat.ID).Title)

	// Snapshot read count validation (with vs without snapshot).
	for _, tc := range []struct {
		name                       string
		passSnap                   bool
		fn                         func(*chatstate.Tx, *chatstate.ChatSnapshot) error
		wantGetChat, wantQueueHead int
	}{
		{"FinishTurn/WithSnap", true, func(tx *chatstate.Tx, s *chatstate.ChatSnapshot) error {
			_, e := tx.FinishTurn(chatstate.FinishTurnInput{Snapshot: s})
			return e
		}, 1, 2},
		{"FinishTurn/NoSnap", false, func(tx *chatstate.Tx, s *chatstate.ChatSnapshot) error {
			_, e := tx.FinishTurn(chatstate.FinishTurnInput{Snapshot: s})
			return e
		}, 2, 3},
		{"SendMessage/WithSnap", true, func(tx *chatstate.Tx, s *chatstate.ChatSnapshot) error {
			_, e := tx.SendMessage(chatstate.SendMessageInput{Snapshot: s, Message: userTextMessage("q", f.User.ID, f.Model.ID), BusyBehavior: chatstate.BusyBehaviorQueue, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat})
			return e
		}, 1, 2},
		{"SendMessage/NoSnap", false, func(tx *chatstate.Tx, s *chatstate.ChatSnapshot) error {
			_, e := tx.SendMessage(chatstate.SendMessageInput{Snapshot: s, Message: userTextMessage("q", f.User.ID, f.Model.ID), BusyBehavior: chatstate.BusyBehaviorQueue, MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat})
			return e
		}, 2, 4},
	} {
		c := createTestChat(t, f)
		counts := &chatReadCounts{}
		cm := chatstate.NewChatMachine(&chatReadCountingStore{Store: f.DB, counts: counts}, f.Pub, c.Chat.ID)
		got, err := cm.Update(ctx, func(tx *chatstate.Tx, _ database.Store, s *chatstate.ChatSnapshot) error {
			if !tc.passSnap {
				s = nil
			}
			return tc.fn(tx, s)
		})
		require.NoError(t, err, tc.name)
		require.Equal(t, f.readChat(ctx, t, c.Chat.ID), got, tc.name)
		require.Equal(t, tc.wantGetChat, counts.getChatByID, tc.name)
		require.Equal(t, tc.wantQueueHead, counts.queueHead, tc.name)
	}
}

func TestChatMachineConcurrency(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)

	t.Run("LockBlocksUpdateAndAllowsReadSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		created := createTestChat(t, f)
		m := f.machine(created.Chat.ID)
		attempted := make(chan struct{})
		updateMachine := chatstate.NewChatMachine(&lockAttemptStore{Store: f.DB, attempted: attempted, once: new(sync.Once)}, f.Pub, created.Chat.ID)

		lockEntered, releaseLock, updateEntered := make(chan struct{}), make(chan struct{}), make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-releaseLock:
			default:
				close(releaseLock)
			}
		})
		var lockErr, updateErr error
		var lockWG, updateWG sync.WaitGroup
		lockWG.Go(func() {
			lockErr = m.Lock(ctx, func(database.Store) error {
				close(lockEntered)
				<-releaseLock
				return nil
			})
		})
		<-lockEntered

		// ReadSnapshot completes while row lock is held.
		var read database.Chat
		require.NoError(t, m.ReadSnapshot(func(store database.Store) error {
			var err error
			read, err = store.GetChatByID(ctx, created.Chat.ID)
			return err
		}))
		require.Equal(t, created.Chat.ID, read.ID)

		// Concurrent Update blocks until Lock releases.
		updateWG.Go(func() {
			_, updateErr = updateMachine.Update(ctx, func(*chatstate.Tx, database.Store, *chatstate.ChatSnapshot) error {
				close(updateEntered)
				return nil
			})
		})
		<-attempted
		time.Sleep(50 * time.Millisecond)
		select {
		case <-updateEntered:
			t.Fatal("Update entered while Lock was held")
		default:
		}
		close(releaseLock)
		<-updateEntered
		updateWG.Wait()
		lockWG.Wait()
		require.NoError(t, lockErr)
		require.NoError(t, updateErr)
	})

	t.Run("ConcurrentUpdatesSerialize", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitMedium)
		created := createTestChat(t, f)
		before := f.readChat(ctx, t, created.Chat.ID)
		const n = 8
		var wg sync.WaitGroup
		errs := make([]error, n)
		for i := range n {
			wg.Go(func() {
				_, errs[i] = f.machine(created.Chat.ID).Update(ctx, func(*chatstate.Tx, database.Store, *chatstate.ChatSnapshot) error { return nil })
			})
		}
		wg.Wait()
		for _, err := range errs {
			require.NoError(t, err)
		}
		require.Equal(t, before.SnapshotVersion+n, f.readChat(ctx, t, created.Chat.ID).SnapshotVersion)
	})
}

func TestNotificationsAndBundles(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	created := createTestChat(t, f)
	ch := coderdpubsub.ChatStateUpdateChannel(created.Chat.ID)
	idx := f.Pub.indices(ch)
	require.Len(t, idx, 1)

	// Unowned create payload has explicit nulls; ownership hint payload has chat_id + snapshot_version.
	var createRaw map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(f.Pub.payloads[idx[0]], &createRaw))
	require.JSONEq(t, `null`, string(createRaw["worker_id"]))
	require.JSONEq(t, `null`, string(createRaw["runner_id"]))
	ownIdx := f.Pub.indices(coderdpubsub.ChatStateOwnershipChannel)
	require.NotEmpty(t, ownIdx)
	var ownMsg coderdpubsub.ChatStateOwnershipMessage
	require.NoError(t, json.Unmarshal(f.Pub.payloads[ownIdx[len(ownIdx)-1]], &ownMsg))
	require.Equal(t, created.Chat.ID, ownMsg.ChatID)

	// Buffered publish flushes only after commit, and Acquire fills worker/runner fields.
	worker, runner := uuid.New(), uuid.New()
	baseUpdates := len(f.Pub.indices(ch))
	f.mustUpdate(ctx, t, created.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		require.Equal(t, baseUpdates, len(f.Pub.indices(ch)), "nothing published before commit")
		_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: worker, RunnerID: runner})
		return err
	})
	idx = f.Pub.indices(ch)
	require.Len(t, idx, baseUpdates+1)
	var typed coderdpubsub.ChatStateUpdateMessage
	require.NoError(t, json.Unmarshal(f.Pub.payloads[idx[len(idx)-1]], &typed))
	require.Equal(t, worker, *typed.WorkerID)
	require.Equal(t, runner, *typed.RunnerID)

	// Stale DB heartbeat triggers ownership hint on next runnable update.
	ownBefore := f.Pub.ownershipPublishCount()
	_, err := f.SQLDB.ExecContext(ctx, `UPDATE chat_heartbeats SET heartbeat_at = NOW() - INTERVAL '1 hour' WHERE chat_id = $1 AND runner_id = $2`, created.Chat.ID, runner)
	require.NoError(t, err)
	f.mustUpdate(ctx, t, created.Chat.ID, func(*chatstate.Tx, database.Store, *chatstate.ChatSnapshot) error { return nil })
	require.Equal(t, ownBefore+1, f.Pub.ownershipPublishCount())

	// Transition bundle publishes once, applies sequentially, and rolls back on failure.
	baseUpdates = len(f.Pub.indices(ch))
	f.mustUpdate(ctx, t, created.Chat.ID, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.FinishTurn(chatstate.FinishTurnInput{}); err != nil {
			return err
		}
		if _, err := tx.SetArchived(chatstate.SetArchivedInput{Archived: true}); err != nil {
			return err
		}
		_, err := tx.SetArchived(chatstate.SetArchivedInput{Archived: false})
		return err
	})
	require.Len(t, f.Pub.indices(ch), baseUpdates+1)
	require.Equal(t, chatstate.StateW, f.classify(ctx, t, created.Chat.ID))

	// Sequential validation rejects second FinishTurn and rolls back.
	c2 := createTestChat(t, f)
	_, err = f.machine(c2.Chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		if _, err := tx.FinishTurn(chatstate.FinishTurnInput{}); err != nil {
			return err
		}
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
	require.Equal(t, chatstate.StateR0, f.classify(ctx, t, c2.Chat.ID))

	// Canceled caller context publishes nothing.
	cCtx, cancel := context.WithCancel(context.Background())
	cancel()
	pubsBefore := len(f.Pub.channels)
	_, err = f.machine(c2.Chat.ID).Update(cCtx, func(*chatstate.Tx, database.Store, *chatstate.ChatSnapshot) error { return nil })
	require.Error(t, err)
	require.Equal(t, pubsBefore, len(f.Pub.channels))
}

func TestFamilyArchiveAndProject(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)

	mkPair := func(rootStatus, childStatus database.ChatStatus, childArchived bool) (database.Chat, database.Chat) {
		root := dbgen.Chat(t, f.DB, database.Chat{OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID, Title: "root", Status: rootStatus})
		child := dbgen.Chat(t, f.DB, database.Chat{OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID, Title: "child", Status: childStatus, Archived: childArchived, ParentChatID: uuid.NullUUID{UUID: root.ID, Valid: true}, RootChatID: uuid.NullUUID{UUID: root.ID, Valid: true}})
		return root, child
	}

	// Rejects child target.
	r1, c1 := mkPair(database.ChatStatusWaiting, database.ChatStatusWaiting, false)
	_, err := chatstate.SetFamilyArchived(ctx, f.DB, newRecordingPubsub(), chatstate.SetFamilyArchivedInput{RootID: c1.ID, Archived: true})
	require.ErrorIs(t, err, chatstate.ErrChatNotRoot)
	require.False(t, f.readChat(ctx, t, r1.ID).Archived)

	// Rolls back when child cannot archive (R0).
	r2, c2 := mkPair(database.ChatStatusWaiting, database.ChatStatusRunning, false)
	pub := newRecordingPubsub()
	_, err = chatstate.SetFamilyArchived(ctx, f.DB, pub, chatstate.SetFamilyArchivedInput{RootID: r2.ID, Archived: true})
	require.ErrorIs(t, err, chatstate.ErrTransitionNotAllowed)
	require.False(t, f.readChat(ctx, t, r2.ID).Archived)
	require.False(t, f.readChat(ctx, t, c2.ID).Archived)
	require.Empty(t, pub.channels)

	// Rejects Invalid child even when Archived already matches.
	r3, c3 := mkPair(database.ChatStatusWaiting, database.ChatStatusWaiting, true)
	_, err = f.DB.InsertChatQueuedMessageWithCreator(ctx, database.InsertChatQueuedMessageWithCreatorParams{
		ChatID: c3.ID, Content: userMessageContent(t, "q"), CreatedBy: f.User.ID, BusyBehavior: database.ChatBusyBehaviorQueue,
	})
	require.NoError(t, err)
	pub = newRecordingPubsub()
	_, err = chatstate.SetFamilyArchived(ctx, f.DB, pub, chatstate.SetFamilyArchivedInput{RootID: r3.ID, Archived: true})
	require.ErrorIs(t, err, chatstate.ErrInvalidState)
	require.False(t, f.readChat(ctx, t, r3.ID).Archived)
	require.Empty(t, pub.channels)

	// Accepts already-archived member.
	r4, c4 := mkPair(database.ChatStatusWaiting, database.ChatStatusWaiting, true)
	family, err := chatstate.SetFamilyArchived(ctx, f.DB, newRecordingPubsub(), chatstate.SetFamilyArchivedInput{RootID: r4.ID, Archived: true})
	require.NoError(t, err)
	require.Len(t, family, 2)
	require.True(t, f.readChat(ctx, t, r4.ID).Archived)
	require.True(t, f.readChat(ctx, t, c4.ID).Archived)

	// CreateChildChat waits on root lock held by SetFamilyArchived, then rejects archived family.
	r5 := dbgen.Chat(t, f.DB, database.Chat{OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID, Title: "root", Status: database.ChatStatusWaiting})
	archived, release := make(chan struct{}), make(chan struct{})
	archiveErr, createErr := make(chan error, 1), make(chan error, 1)
	go func() {
		archiveErr <- f.DB.InTx(func(tx database.Store) error {
			if _, err := chatstate.SetFamilyArchived(ctx, tx, newRecordingPubsub(), chatstate.SetFamilyArchivedInput{RootID: r5.ID, Archived: true}); err != nil {
				return err
			}
			close(archived)
			<-release
			return nil
		}, nil)
	}()
	<-archived
	go func() {
		_, err := chatstate.CreateChat(ctx, f.DB, newRecordingPubsub(), chatstate.CreateChatInput{
			OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID, Title: "child",
			ClientType: database.ChatClientTypeApi, ParentChatID: uuid.NullUUID{UUID: r5.ID, Valid: true},
			RootChatID: uuid.NullUUID{UUID: r5.ID, Valid: true}, InitialStatus: database.ChatStatusRunning,
			InitialMessages: []chatstate.Message{userTextMessage("hello", f.User.ID, f.Model.ID)},
		})
		createErr <- err
	}()
	waitForLockWaiter(ctx, t, f.SQLDB, "GetChatByIDForShare")
	close(release)
	require.NoError(t, testutil.RequireReceive(ctx, t, archiveErr))
	require.ErrorIs(t, testutil.RequireReceive(ctx, t, createErr), chatstate.ErrChatFamilyArchived)

	// SetFamilyProject locks root first and no-ops when keeping the current project.
	r6, c6 := mkPair(database.ChatStatusRunning, database.ChatStatusWaiting, false)
	proj := dbgen.ChatProject(t, f.DB, database.ChatProject{OrganizationID: f.Org.ID, OwnerID: f.User.ID})
	finishTx, err := f.SQLDB.BeginTx(ctx, nil)
	require.NoError(t, err)
	t.Cleanup(func() {
		if err := finishTx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
			t.Errorf("rollback: %v", err)
		}
	})
	_, err = finishTx.ExecContext(ctx, `UPDATE chats SET status = 'waiting' WHERE id = $1`, r6.ID)
	require.NoError(t, err)
	moveErr := make(chan error, 1)
	go func() {
		_, err := chatstate.SetFamilyProject(ctx, f.DB, newRecordingPubsub(), chatstate.SetFamilyProjectInput{RootID: r6.ID, ProjectID: uuid.NullUUID{UUID: proj.ID, Valid: true}})
		moveErr <- err
	}()
	waitForLockWaiter(ctx, t, f.SQLDB, "GetChatByIDForUpdate")
	_, err = finishTx.ExecContext(ctx, `SELECT id FROM chats WHERE id = $1 FOR UPDATE NOWAIT`, c6.ID)
	require.NoError(t, err)
	require.NoError(t, finishTx.Commit())
	require.NoError(t, testutil.RequireReceive(ctx, t, moveErr))
	require.Equal(t, uuid.NullUUID{UUID: proj.ID, Valid: true}, f.readChat(ctx, t, r6.ID).ProjectID)
	require.False(t, f.readChat(ctx, t, c6.ID).ProjectID.Valid)

	// Keeping current project changes and publishes nothing.
	r7 := dbgen.Chat(t, f.DB, database.Chat{OrganizationID: f.Org.ID, OwnerID: f.User.ID, LastModelConfigID: f.Model.ID, Status: database.ChatStatusRunning, ProjectID: uuid.NullUUID{UUID: proj.ID, Valid: true}})
	before := f.readChat(ctx, t, r7.ID)
	pub = newRecordingPubsub()
	chats, err := chatstate.SetFamilyProject(ctx, f.DB, pub, chatstate.SetFamilyProjectInput{RootID: r7.ID, ProjectID: r7.ProjectID})
	require.NoError(t, err)
	require.Empty(t, chats)
	require.Empty(t, pub.channels)
	require.Equal(t, before, f.readChat(ctx, t, r7.ID))
}

func waitForLockWaiter(ctx context.Context, t *testing.T, sqlDB *sql.DB, queryName string) {
	t.Helper()
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		var waiting int
		err := sqlDB.QueryRowContext(ctx, `
SELECT COUNT(*) FROM pg_stat_activity
WHERE datname = current_database() AND pid <> pg_backend_pid()
  AND wait_event_type = 'Lock' AND query LIKE '%-- name: ' || $1 || '%'`, queryName).Scan(&waiting)
		return err == nil && waiting == 1
	}, testutil.IntervalFast, "wait for %s", queryName)
}
