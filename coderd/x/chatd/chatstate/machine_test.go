package chatstate_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

// testFixture bundles the resources every integration test needs:
// a database, a publisher recorder, a user/org/model triple, and
// helper accessors. It is intentionally NOT a generic chatd test
// fixture; tests outside this package should not depend on it.
type testFixture struct {
	DB    database.Store
	Pub   *recordingPubsub
	User  database.User
	Org   database.Organization
	Model database.ChatModelConfig
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	db, _ := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         user.ID,
		OrganizationID: org.ID,
	})
	dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:    "openai",
		DisplayName: "openai",
		BaseUrl:     "http://example.invalid",
	})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		OrganizationID: org.ID,
		IsDefault:      true,
	})
	pub := newRecordingPubsub()
	return &testFixture{
		DB:    db,
		Pub:   pub,
		User:  user,
		Org:   org,
		Model: model,
	}
}

// readChat re-reads the chat from the database. Tests use this to
// verify post-transition state because transition results no longer
// carry the chat snapshot.
func (f *testFixture) readChat(ctx context.Context, t *testing.T, chatID uuid.UUID) database.Chat {
	t.Helper()
	chat, err := f.DB.GetChatByID(ctx, chatID)
	require.NoError(t, err)
	return chat
}

// classify reads the chat plus queue state and returns the execution
// state.
func (f *testFixture) classify(ctx context.Context, t *testing.T, chatID uuid.UUID) chatstate.ExecutionState {
	t.Helper()
	chat := f.readChat(ctx, t, chatID)
	queue, err := chatstate.LoadQueueState(ctx, f.DB, chatID)
	require.NoError(t, err)
	return chatstate.ClassifyExecutionState(chat, queue, true)
}

// recordingPubsub captures every Publish call so tests can assert on
// the chatstate notifications without needing a live subscriber. The
// mutex makes it safe to use from concurrent tests that race multiple
// goroutines through the same publisher (see TestConcurrentUpdatesSerializeOnChatRow).
type recordingPubsub struct {
	mu       sync.Mutex
	channels []string
	payloads [][]byte
}

func newRecordingPubsub() *recordingPubsub { return &recordingPubsub{} }

func (r *recordingPubsub) Publish(channel string, payload []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.channels = append(r.channels, channel)
	r.payloads = append(r.payloads, slices.Clone(payload))
	return nil
}

// expectChatUpdate finds the most recent chat:update message on the
// per-chat channel and asserts that it has snapshot_version == want.
func (r *recordingPubsub) expectChatUpdate(t *testing.T, chatID uuid.UUID, wantSnapshot int64) {
	t.Helper()
	channel := coderdpubsub.ChatStateUpdateChannel(chatID)
	for i := len(r.channels) - 1; i >= 0; i-- {
		if r.channels[i] != channel {
			continue
		}
		var msg coderdpubsub.ChatStateUpdateMessage
		require.NoError(t, json.Unmarshal(r.payloads[i], &msg))
		require.Equal(t, wantSnapshot, msg.SnapshotVersion)
		return
	}
	t.Fatalf("no chat:update on %s", channel)
}

func (r *recordingPubsub) hasOwnership() bool {
	for _, c := range r.channels {
		if c == coderdpubsub.ChatStateOwnershipChannel {
			return true
		}
	}
	return false
}

func userTextMessage(text string, createdBy uuid.UUID, modelConfigID uuid.UUID) chatstate.Message {
	parts := []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}
	raw, err := chatprompt.MarshalParts(parts)
	if err != nil {
		panic(err)
	}
	return chatstate.Message{
		Role:           database.ChatMessageRoleUser,
		Content:        raw,
		Visibility:     database.ChatMessageVisibilityBoth,
		ContentVersion: chatprompt.CurrentContentVersion,
		CreatedBy:      uuid.NullUUID{UUID: createdBy, Valid: true},
		ModelConfigID:  uuid.NullUUID{UUID: modelConfigID, Valid: true},
	}
}

// createTestChat is the standard "fresh R0 chat" helper used by other
// tests. It exercises CreateChat itself.
func createTestChat(t *testing.T, f *testFixture) chatstate.CreateChatResult {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitShort)
	res, err := chatstate.CreateChat(ctx, f.DB, f.Pub, chatstate.CreateChatInput{
		OrganizationID:    f.Org.ID,
		OwnerID:           f.User.ID,
		LastModelConfigID: f.Model.ID,
		Title:             "test",
		ClientType:        database.ChatClientTypeApi,
		InitialStatus:     database.ChatStatusRunning,
		InitialMessages: []chatstate.Message{
			userTextMessage("hello", f.User.ID, f.Model.ID),
		},
	})
	require.NoError(t, err)
	return res
}

func TestChatMachine_Update_RejectsMissingChat(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	m := chatstate.NewChatMachine(f.DB, f.Pub, uuid.New())
	_, err := m.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error { return nil })
	require.ErrorIs(t, err, chatstate.ErrChatNotFound)
	require.Empty(t, f.Pub.channels)
}

// chatReadCounts counts chat reads issued on transactional handles.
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

// Reads under the transition lock directly lengthen lock hold time, so
// a transition given the snapshot must validate against it.
func TestChatMachine_Update_ValidatesFromSnapshot(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name            string
		transition      func(*chatstate.Tx, *chatstate.ChatSnapshot, *testFixture) error
		passSnapshot    bool
		wantGetChatByID int
		wantQueueHead   int
	}{
		// The publication read, plus queue head reads after the lock
		// and for publication.
		{name: "FinishTurn/WithSnapshot", transition: finishTurnFromSnapshot, passSnapshot: true, wantGetChatByID: 1, wantQueueHead: 2},
		// Without a snapshot the transition reads the chat itself.
		{name: "FinishTurn/WithoutSnapshot", transition: finishTurnFromSnapshot, passSnapshot: false, wantGetChatByID: 2, wantQueueHead: 3},
		// SendMessage also checks queue capacity against the snapshot's
		// queue state.
		{name: "SendMessage/WithSnapshot", transition: sendMessageFromSnapshot, passSnapshot: true, wantGetChatByID: 1, wantQueueHead: 2},
		{name: "SendMessage/WithoutSnapshot", transition: sendMessageFromSnapshot, passSnapshot: false, wantGetChatByID: 2, wantQueueHead: 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newTestFixture(t)
			ctx := testutil.Context(t, testutil.WaitShort)
			created := createTestChat(t, f)

			counts := &chatReadCounts{}
			m := chatstate.NewChatMachine(&chatReadCountingStore{Store: f.DB, counts: counts}, f.Pub, created.Chat.ID)
			_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
				if !tc.passSnapshot {
					snapshot = nil
				}
				return tc.transition(tx, snapshot, f)
			})
			require.NoError(t, err)

			require.Equal(t, tc.wantGetChatByID, counts.getChatByID)
			require.Equal(t, tc.wantQueueHead, counts.queueHead)
		})
	}
}

func finishTurnFromSnapshot(tx *chatstate.Tx, snapshot *chatstate.ChatSnapshot, _ *testFixture) error {
	_, err := tx.FinishTurn(chatstate.FinishTurnInput{Snapshot: snapshot})
	return err
}

func sendMessageFromSnapshot(tx *chatstate.Tx, snapshot *chatstate.ChatSnapshot, f *testFixture) error {
	_, err := tx.SendMessage(chatstate.SendMessageInput{
		Snapshot:     snapshot,
		Message:      userTextMessage("queued", f.User.ID, f.Model.ID),
		BusyBehavior: chatstate.BusyBehaviorQueue,
		MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
	})
	return err
}

func TestChatMachine_Update_SnapshotMatchesDatabase(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)

	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)
	_, err := m.Update(ctx, func(_ *chatstate.Tx, store database.Store, snapshot *chatstate.ChatSnapshot) error {
		read, err := store.GetChatByID(ctx, created.Chat.ID)
		require.NoError(t, err)
		require.Equal(t, read, snapshot.Chat, "the snapshot must match an in-transaction read")
		require.Equal(t, created.Chat.SnapshotVersion+1, snapshot.Chat.SnapshotVersion)
		require.Equal(t, chatstate.QueueState{}, snapshot.Queue)
		require.Equal(t, chatstate.StateR0, snapshot.State())
		return nil
	})
	require.NoError(t, err)
}

func TestChatMachine_UpdateReturnsChat(t *testing.T) {
	t.Parallel()

	t.Run("ReturnsCommittedRow", func(t *testing.T) {
		t.Parallel()
		f := newTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		created := createTestChat(t, f)

		counts := &chatReadCounts{}
		m := chatstate.NewChatMachine(&chatReadCountingStore{Store: f.DB, counts: counts}, f.Pub, created.Chat.ID)
		updated, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
			_, err := tx.FinishTurn(chatstate.FinishTurnInput{Snapshot: snapshot})
			return err
		})
		require.NoError(t, err)
		require.Equal(t, 1, counts.getChatByID, "the returned row is the publication read")

		committed := f.readChat(ctx, t, created.Chat.ID)
		require.Equal(t, committed, updated)
		require.Equal(t, database.ChatStatusWaiting, updated.Status)
		require.Equal(t, created.Chat.SnapshotVersion+1, updated.SnapshotVersion)
	})

	t.Run("CallbackErrorReturnsNoRow", func(t *testing.T) {
		t.Parallel()
		f := newTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		created := createTestChat(t, f)

		m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)
		wantErr := xerrors.New("callback failed")
		updated, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			if _, err := tx.FinishTurn(chatstate.FinishTurnInput{}); err != nil {
				return err
			}
			return wantErr
		})
		require.ErrorIs(t, err, wantErr)
		require.Zero(t, updated)
		require.Equal(t, created.Chat.SnapshotVersion, f.readChat(ctx, t, created.Chat.ID).SnapshotVersion)
	})
}

func TestChatMachine_Lock_DoesNotBumpSnapshot(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)
	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

	before := f.readChat(ctx, t, created.Chat.ID)
	publishedBefore := len(f.Pub.channels)

	require.NoError(t, m.Lock(ctx, func(_ database.Store) error {
		return nil
	}))
	after := f.readChat(ctx, t, created.Chat.ID)
	require.Equal(t, before.SnapshotVersion, after.SnapshotVersion)
	require.Equal(t, publishedBefore, len(f.Pub.channels), "Lock must not publish")
}

func TestChatMachine_ReadSnapshot_DoesNotBumpSnapshot(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)
	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

	before := f.readChat(ctx, t, created.Chat.ID)
	publishedBefore := len(f.Pub.channels)

	var called bool
	require.NoError(t, m.ReadSnapshot(func(_ database.Store) error {
		called = true
		return nil
	}))
	require.True(t, called, "ReadSnapshot must invoke the callback")
	after := f.readChat(ctx, t, created.Chat.ID)
	require.Equal(t, before.SnapshotVersion, after.SnapshotVersion)
	require.Equal(t, publishedBefore, len(f.Pub.channels), "ReadSnapshot must not publish")
}

func TestChatMachine_ReadSnapshot_PropagatesMissingChat(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	chatID := uuid.New()
	m := chatstate.NewChatMachine(f.DB, f.Pub, chatID)
	err := m.ReadSnapshot(func(store database.Store) error {
		_, err := store.GetChatByID(ctx, chatID)
		return err
	})
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Empty(t, f.Pub.channels)
}

func TestMessageRevisionTrigger_AssignsRevisionFromSnapshot(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f) // snapshot 1, history_version 1 via trigger

	// CommitStep an assistant message; it should land with revision = chat.snapshot_version after the bump.
	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)
	var step chatstate.CommitStepResult
	_, err := m.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		assistant := userTextMessage("assistant", f.User.ID, f.Model.ID)
		assistant.Role = database.ChatMessageRoleAssistant
		var err error
		step, err = tx.CommitStep(chatstate.CommitStepInput{
			Messages: []chatstate.Message{assistant},
		})
		return err
	})
	require.NoError(t, err)
	require.Len(t, step.InsertedMessages, 1)
	after := f.readChat(ctx, t, created.Chat.ID)
	// The Update call bumps snapshot_version once before the trigger
	// runs, so the new revision should equal the bumped snapshot.
	require.Equal(t, after.SnapshotVersion, step.InsertedMessages[0].Revision)
	require.Equal(t, after.SnapshotVersion, after.HistoryVersion)
	require.Equal(t, int64(0), after.GenerationAttempt, "trigger resets generation_attempt to 0")
}

func TestQueueVersionTrigger_AdvancesOnInsert(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f) // queue_version starts at 0

	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)
	_, err := m.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.SendMessage(chatstate.SendMessageInput{
			Message:      userTextMessage("queue", f.User.ID, f.Model.ID),
			BusyBehavior: chatstate.BusyBehaviorQueue,
			MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
		})
		return err
	})
	require.NoError(t, err)
	after := f.readChat(ctx, t, created.Chat.ID)
	require.Equal(t, after.SnapshotVersion, after.QueueVersion)
	require.Greater(t, after.QueueVersion, int64(0))
}

func TestQueueVersionTrigger_StableForNonQueueMutations(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)
	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

	_, err := m.Update(ctx, func(tx *chatstate.Tx, store database.Store, _ *chatstate.ChatSnapshot) error {
		assistant := userTextMessage("assistant", f.User.ID, f.Model.ID)
		assistant.Role = database.ChatMessageRoleAssistant
		_, err := tx.CommitStep(chatstate.CommitStepInput{
			Messages: []chatstate.Message{assistant},
		})
		return err
	})
	require.NoError(t, err)
	// queue_version must remain unchanged from initial 0.
	require.Equal(t, int64(0), f.readChat(ctx, t, created.Chat.ID).QueueVersion)
}

// TestUpdateFlushesBufferedPublicationsAfterCommit verifies that
// ChatMachine.Update owns the PublishBuffer lifecycle: nothing
// reaches the inner publisher until after the transaction commits,
// and at commit the buffered chat:update is forwarded.
func TestUpdateFlushesBufferedPublicationsAfterCommit(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitShort)
	created := createTestChat(t, f)

	channel := coderdpubsub.ChatStateUpdateChannel(created.Chat.ID)
	baseline := countChannel(f.Pub.channels, channel)

	m := chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID)

	// During the callback, no new chat:update for this chat may have
	// reached the inner publisher because the buffer holds it.
	_, err := m.Update(ctx, func(_ *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		require.Equal(t, baseline, countChannel(f.Pub.channels, channel),
			"inner publisher saw chat:update before transaction committed")
		return nil
	})
	require.NoError(t, err)

	require.Equal(t, baseline+1, countChannel(f.Pub.channels, channel),
		"exactly one new chat:update reached the inner publisher after commit")
}

func countChannel(channels []string, channel string) int {
	c := 0
	for _, ch := range channels {
		if ch == channel {
			c++
		}
	}
	return c
}

// authzChatReadCountingStore counts chat row reads that reach the database.
type authzChatReadCountingStore struct {
	database.Store
	reads *atomic.Int32
}

func (s *authzChatReadCountingStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&authzChatReadCountingStore{Store: tx, reads: s.reads})
	}, opts)
}

func (s *authzChatReadCountingStore) GetChatByID(ctx context.Context, id uuid.UUID) (database.Chat, error) {
	s.reads.Add(1)
	return s.Store.GetChatByID(ctx, id)
}

// TestChatMachine_Update_AuthorizesFromCachedChatRBAC covers that dbauthz
// authorizes a transition's chat reads and writes from the RBAC object
// Update caches from the locked row, and the lock itself from a
// caller-cached object.
func TestChatMachine_Update_AuthorizesFromCachedChatRBAC(t *testing.T) {
	t.Parallel()

	finishTurn := func(tx *chatstate.Tx, snapshot *chatstate.ChatSnapshot, _ *testFixture) error {
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{Snapshot: snapshot})
		return err
	}
	for _, tc := range []struct {
		name        string
		callerCache bool
		// setup runs on the raw store before the measured Update.
		setup      func(t *testing.T, f *testFixture, m *chatstate.ChatMachine)
		transition func(tx *chatstate.Tx, snapshot *chatstate.ChatSnapshot, f *testFixture) error
		wantStatus database.ChatStatus
		// Update's publication read always reads the chat; only the lock's
		// authorization read depends on the caller's cache.
		wantReads int32
	}{
		{name: "NoCallerCache", transition: finishTurn, wantStatus: database.ChatStatusWaiting, wantReads: 2},
		{name: "CallerCache", callerCache: true, transition: finishTurn, wantStatus: database.ChatStatusWaiting, wantReads: 1},
		{
			// Acquire upserts the heartbeat and the publication checks the
			// fresh lease.
			name:        "Acquire",
			callerCache: true,
			transition: func(tx *chatstate.Tx, snapshot *chatstate.ChatSnapshot, _ *testFixture) error {
				_, err := tx.Acquire(chatstate.AcquireInput{Snapshot: snapshot, WorkerID: uuid.New(), RunnerID: uuid.New()})
				return err
			},
			wantStatus: database.ChatStatusRunning,
			wantReads:  1,
		},
		{
			// Sending from waiting cancels the pending tool call, which
			// reads the chat's messages under the lock.
			name:        "SendMessageCancelsToolCall",
			callerCache: true,
			setup: func(t *testing.T, f *testFixture, m *chatstate.ChatMachine) {
				commitAssistantToolCall(t, f, m, nonDynamicAssistantToolCallMessage(t, f.Model.ID, "call_"+uuid.NewString()))
				landInW(t, f, m)
			},
			transition: func(tx *chatstate.Tx, snapshot *chatstate.ChatSnapshot, f *testFixture) error {
				res, err := tx.SendMessage(chatstate.SendMessageInput{
					Snapshot:     snapshot,
					Message:      userTextMessage("after-cancel", f.User.ID, f.Model.ID),
					BusyBehavior: chatstate.BusyBehaviorQueue,
					MaxQueueSize: codersdk.DefaultChatMaxQueuedMessagesPerChat,
				})
				if err == nil && len(res.InsertedMessages) != 2 {
					return xerrors.Errorf("want synthetic cancel and user message, got %d", len(res.InsertedMessages))
				}
				return err
			},
			wantStatus: database.ChatStatusRunning,
			wantReads:  1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newTestFixture(t)
			created := createTestChat(t, f)
			if tc.setup != nil {
				tc.setup(t, f, chatstate.NewChatMachine(f.DB, f.Pub, created.Chat.ID))
			}
			reads := &atomic.Int32{}
			authzDB := dbauthz.New(
				&authzChatReadCountingStore{Store: f.DB, reads: reads},
				rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()),
				slogtest.Make(t, nil),
				nil,
			)
			//nolint:gocritic // Transitions run as chatd.
			ctx := dbauthz.AsChatd(testutil.Context(t, testutil.WaitShort))
			if tc.callerCache {
				var err error
				ctx, err = dbauthz.WithChatRBAC(ctx, dbauthz.CacheableChatRBAC(created.Chat))
				require.NoError(t, err)
			}

			m := chatstate.NewChatMachine(authzDB, f.Pub, created.Chat.ID)
			_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, snapshot *chatstate.ChatSnapshot) error {
				cached, ok := dbauthz.ChatRBACFromContext(tx.Ctx())
				require.True(t, ok)
				require.Equal(t, created.Chat.ID.String(), cached.ID)
				return tc.transition(tx, snapshot, f)
			})
			require.NoError(t, err)
			require.Equal(t, tc.wantReads, reads.Load())
			require.Equal(t, tc.wantStatus, f.readChat(ctx, t, created.Chat.ID).Status)
		})
	}
}

// CreateChat authorizes its chat-scoped writes from the inserted row, so
// only the post-insert reload reads the chat.
func TestCreateChat_AuthorizesFromInsertedChat(t *testing.T) {
	t.Parallel()
	f := newTestFixture(t)
	reads := &atomic.Int32{}
	authzDB := dbauthz.New(
		&authzChatReadCountingStore{Store: f.DB, reads: reads},
		rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()),
		slogtest.Make(t, nil),
		nil,
	)
	//nolint:gocritic // Chat creation runs as chatd here.
	ctx := dbauthz.AsChatd(testutil.Context(t, testutil.WaitShort))
	res, err := chatstate.CreateChat(ctx, authzDB, f.Pub, chatstate.CreateChatInput{
		OrganizationID:    f.Org.ID,
		OwnerID:           f.User.ID,
		LastModelConfigID: f.Model.ID,
		Title:             "test",
		ClientType:        database.ChatClientTypeApi,
		InitialStatus:     database.ChatStatusRunning,
		InitialMessages: []chatstate.Message{
			userTextMessage("hello", f.User.ID, f.Model.ID),
		},
	})
	require.NoError(t, err)
	require.Len(t, res.InitialMessages, 1)
	require.Equal(t, int32(1), reads.Load())
}
