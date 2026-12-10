package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func TestStreamLoopSyncHintAndParts(t *testing.T) {
	t.Parallel()

	workerA, workerB := uuid.New(), uuid.New()
	loop := &streamLoop{state: streamLocalState{
		snapshotVersion: 5, historyVersion: 2, queueVersion: 3, retryVersion: 4,
		status: database.ChatStatusRunning, workerID: uuid.NullUUID{UUID: workerA, Valid: true}, generationAttempt: 1,
	}}
	for _, tc := range []struct {
		name string
		hint streamSyncHint
		want bool
	}{
		{"StaleSnapshot", streamSyncHint{snapshotVersion: 5, historyVersion: 3}, false},
		{"DuplicateSnapshot", streamSyncHint{snapshotVersion: 5}, false},
		{"NoChangedFields", streamSyncHint{snapshotVersion: 6, historyVersion: 2, queueVersion: 3, retryVersion: 4, status: database.ChatStatusRunning, workerID: uuid.NullUUID{UUID: workerA, Valid: true}, generationAttempt: 1}, false},
		{"NewHistory", streamSyncHint{snapshotVersion: 6, historyVersion: 3}, true},
		{"NewQueue", streamSyncHint{snapshotVersion: 6, historyVersion: 2, queueVersion: 4}, true},
		{"NewRetry", streamSyncHint{snapshotVersion: 6, historyVersion: 2, queueVersion: 3, retryVersion: 5}, true},
		{"NewStatus", streamSyncHint{snapshotVersion: 6, historyVersion: 2, queueVersion: 3, retryVersion: 4, status: database.ChatStatusWaiting, workerID: uuid.NullUUID{UUID: workerA, Valid: true}, generationAttempt: 1}, true},
		{"NewWorker", streamSyncHint{snapshotVersion: 6, historyVersion: 2, queueVersion: 3, retryVersion: 4, status: database.ChatStatusRunning, workerID: uuid.NullUUID{UUID: workerB, Valid: true}, generationAttempt: 1}, true},
		{"NewAttempt", streamSyncHint{snapshotVersion: 6, historyVersion: 2, queueVersion: 3, retryVersion: 4, status: database.ChatStatusRunning, workerID: uuid.NullUUID{UUID: workerA, Valid: true}, generationAttempt: 2}, true},
	} {
		require.Equal(t, tc.want, loop.shouldFetch(tc.hint), tc.name)
	}

	// Part validation: accepts in-order, drops stale/duplicate, errors on gap.
	chatID := uuid.New()
	pLoop := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), 0, 0)
	pLoop.state.historyVersion, pLoop.state.generationAttempt = 7, 3
	ev, ok, err := pLoop.part(StreamPart{HistoryVersion: 7, GenerationAttempt: 3, Seq: 1, Role: codersdk.ChatMessageRoleAssistant, Part: codersdk.ChatMessageText("a")})
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, codersdk.ChatStreamEventTypeMessagePart, ev.Type)
	require.Equal(t, int64(1), ev.MessagePart.Seq)
	for _, p := range []StreamPart{
		{HistoryVersion: 6, GenerationAttempt: 3, Seq: 2},
		{HistoryVersion: 7, GenerationAttempt: 2, Seq: 2},
		{HistoryVersion: 7, GenerationAttempt: 3, Seq: 1},
	} {
		_, ok, err = pLoop.part(p)
		require.NoError(t, err)
		require.False(t, ok)
	}
	_, ok, err = pLoop.part(StreamPart{HistoryVersion: 7, GenerationAttempt: 3, Seq: 3})
	require.Error(t, err)
	require.False(t, ok)
}

func TestStreamLoopMessageSyncQueuedLinksAndTurnEvents(t *testing.T) {
	t.Parallel()

	t.Run("AfterIDEditsAndHistoryReset", func(t *testing.T) {
		t.Parallel()
		chatID := uuid.New()
		loop := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 1, 0)
		events := loop.applyDBSnapshot(streamDBSnapshot{
			chat:            database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 1, HistoryVersion: 1},
			changedMessages: []database.ChatMessage{streamMessage(t, chatID, 1, 1, database.ChatMessageRoleUser, "seen", false), streamMessage(t, chatID, 2, 1, database.ChatMessageRoleAssistant, "new", false)},
		})
		requireEventTypes(t, events, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset)
		require.Equal(t, int64(2), events[0].Message.ID)

		events = loop.applyDBSnapshot(streamDBSnapshot{
			chat:            database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 2, HistoryVersion: 2},
			changedMessages: []database.ChatMessage{streamMessage(t, chatID, 1, 2, database.ChatMessageRoleUser, "edited", false)},
		})
		requireEventTypes(t, events, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypePreviewReset)
		require.Equal(t, int64(1), events[0].Message.ID)

		// History reset clears knownMessages and replays fullHistory.
		events = loop.applyDBSnapshot(streamDBSnapshot{
			chat:            database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 3, HistoryVersion: 3},
			changedMessages: []database.ChatMessage{streamMessage(t, chatID, 1, 3, database.ChatMessageRoleUser, "del", true)},
			historyReset:    true,
			fullHistory:     []database.ChatMessage{streamMessage(t, chatID, 3, 3, database.ChatMessageRoleUser, "rep", false)},
		})
		requireEventTypes(t, events, codersdk.ChatStreamEventTypeHistoryReset, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypePreviewReset)
		require.Equal(t, map[int64]int64{3: 3}, loop.state.knownMessages)
	})

	t.Run("QueuedMessageLink", func(t *testing.T) {
		t.Parallel()
		chatID := uuid.New()
		promoted := func(id, qid int64) database.ChatMessage {
			m := streamMessage(t, chatID, id, 1, database.ChatMessageRoleUser, "twin", false)
			m.QueuedMessageID = sql.NullInt64{Int64: qid, Valid: true}
			return m
		}
		seen := streamMessage(t, chatID, 1, 1, database.ChatMessageRoleUser, "direct", false)
		twins := []database.ChatMessage{promoted(2, 11), promoted(3, 12)}
		checkTwins := func(events []codersdk.ChatStreamEvent) {
			var msgs []codersdk.ChatMessage
			for _, ev := range events {
				if ev.Type == codersdk.ChatStreamEventTypeMessage {
					msgs = append(msgs, *ev.Message)
				}
			}
			require.Len(t, msgs, 2)
			require.Equal(t, ptr.Ref(int64(11)), msgs[0].QueuedMessageID)
			require.Equal(t, ptr.Ref(int64(12)), msgs[1].QueuedMessageID)
		}
		// Live sync
		l1 := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0)
		ev := l1.applyDBSnapshot(streamDBSnapshot{chat: database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 1, HistoryVersion: 1}, changedMessages: []database.ChatMessage{seen}})
		require.Nil(t, ev[0].Message.QueuedMessageID)
		checkTwins(l1.applyDBSnapshot(streamDBSnapshot{chat: database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 2, HistoryVersion: 2}, changedMessages: twins}))
		// after_id replay
		l2 := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), seen.ID, 0)
		checkTwins(l2.applyDBSnapshot(streamDBSnapshot{chat: database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 2, HistoryVersion: 2}, changedMessages: append([]database.ChatMessage{seen}, twins...)}))
		// history_reset replay
		l3 := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0)
		l3.state.snapshotVersion, l3.state.historyVersion, l3.state.status, l3.state.initialMessageSyncDone = 1, 1, database.ChatStatusRunning, true
		l3.state.knownMessages[1] = 1
		ev3 := l3.applyDBSnapshot(streamDBSnapshot{chat: database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 2, HistoryVersion: 2}, changedMessages: []database.ChatMessage{streamMessage(t, chatID, 1, 2, database.ChatMessageRoleUser, "d", true)}, historyReset: true, fullHistory: twins})
		require.Equal(t, codersdk.ChatStreamEventTypeHistoryReset, ev3[0].Type)
		checkTwins(ev3)
	})

	t.Run("QueueStatusRetryErrorAndActionRequired", func(t *testing.T) {
		t.Parallel()
		chatID := uuid.New()
		retryRaw, _ := json.Marshal(codersdk.ChatStreamRetry{Attempt: 2, DelayMs: 100, Error: "retrying", RetryingAt: time.Now()})
		errorRaw, _ := json.Marshal(codersdk.ChatError{Message: "provider failed", Kind: codersdk.ChatErrorKindConfig})
		action := &codersdk.ChatStreamActionRequired{ToolCalls: []codersdk.ChatStreamToolCall{{ToolCallID: "call-1", ToolName: "browser"}}}

		// Stale retry_state on errored chat is suppressed.
		l := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0)
		l.state.snapshotVersion, l.state.historyVersion, l.state.queueVersion, l.state.retryVersion, l.state.generationAttempt = 1, 1, 1, 1, 1
		l.state.status = database.ChatStatusRunning
		ev := l.applyDBSnapshot(streamDBSnapshot{
			chat:  database.Chat{ID: chatID, Status: database.ChatStatusError, SnapshotVersion: 2, HistoryVersion: 2, QueueVersion: 2, RetryStateVersion: 2, GenerationAttempt: 2, LastError: pqtype.NullRawMessage{RawMessage: errorRaw, Valid: true}, RetryState: pqtype.NullRawMessage{RawMessage: retryRaw, Valid: true}},
			queue: []database.ChatQueuedMessage{},
		})
		requireEventTypes(t, ev, codersdk.ChatStreamEventTypeQueueUpdate, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypeError, codersdk.ChatStreamEventTypePreviewReset)
		require.Equal(t, "provider failed", ev[2].Error.Message)

		// Plain and versioned loops produce identical turn events.
		for _, tc := range []struct {
			name string
			snap streamDBSnapshot
			want []codersdk.ChatStreamEventType
		}{
			{"error", streamDBSnapshot{chat: database.Chat{Status: database.ChatStatusError, LastError: pqtype.NullRawMessage{RawMessage: errorRaw, Valid: true}}}, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypeError}},
			{"retry", streamDBSnapshot{chat: database.Chat{Status: database.ChatStatusRunning, GenerationAttempt: 2, RetryStateVersion: 3, RetryState: pqtype.NullRawMessage{RawMessage: retryRaw, Valid: true}}}, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypeRetry, codersdk.ChatStreamEventTypePreviewReset}},
			{"requires_action", streamDBSnapshot{chat: database.Chat{Status: database.ChatStatusRequiresAction}, actionRequired: action}, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypeActionRequired}},
		} {
			tc.snap.chat.ID, tc.snap.chat.SnapshotVersion, tc.snap.chat.HistoryVersion = chatID, 4, 2
			plain := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0)
			plain.state.historyVersion = 2
			want := plain.applyDBSnapshot(tc.snap)
			requireEventTypes(t, want, tc.want...)
			versioned := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 3)
			require.Equal(t, want, versioned.applyDBSnapshot(tc.snap), tc.name)
		}

		// actionRequiredFromHistory extracts dynamic tool calls.
		defs, _ := json.Marshal([]codersdk.DynamicTool{{Name: "browser"}})
		aMsg := streamMessageParts(t, chatID, 1, 1, database.ChatMessageRoleAssistant, []codersdk.ChatMessagePart{{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "call-1", ToolName: "browser", Args: json.RawMessage(`{"url":"https://example.com"}`)}}, false)
		act, err := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0).actionRequiredFromHistory(database.Chat{ID: chatID, DynamicTools: pqtype.NullRawMessage{RawMessage: defs, Valid: true}}, []database.ChatMessage{aMsg})
		require.NoError(t, err)
		require.Len(t, act.ToolCalls, 1)
		require.Equal(t, "call-1", act.ToolCalls[0].ToolCallID)
	})
}

func TestStreamLoopTombstonesAndSnapshots(t *testing.T) {
	t.Parallel()

	t.Run("InitialSyncRecoversWithoutHint", func(t *testing.T) {
		t.Parallel()
		chatID := uuid.New()
		loop := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0)
		loop.state.snapshotVersion, loop.state.status = 1, database.ChatStatusRunning
		ev := syncAgainst(t, loop, streamDBContents{chat: database.Chat{ID: chatID, Status: database.ChatStatusWaiting, SnapshotVersion: 2}})
		requireEventTypes(t, ev, codersdk.ChatStreamEventTypeStatus)
		require.Equal(t, codersdk.ChatStatusWaiting, ev[0].Status.Status)
	})

	t.Run("InitialSyncTombstones", func(t *testing.T) {
		t.Parallel()
		const afterID int64 = 3
		m := func(chatID uuid.UUID, id, rev int64, role database.ChatMessageRole, del bool) database.ChatMessage {
			return streamMessage(t, chatID, id, rev, role, "m", del)
		}
		for _, tc := range []struct {
			name        string
			msgs        func(uuid.UUID) []database.ChatMessage
			wantRev     int64
			fullHistory bool
			wantEvents  []codersdk.ChatStreamEventType
			wantIDs     []int64
		}{
			{"TombstoneBelowAfterID", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 2, database.ChatMessageRoleUser, true), m(c, 2, 2, database.ChatMessageRoleUser, false), m(c, 3, 3, database.ChatMessageRoleAssistant, false)}
			}, 2, false, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, nil},
			{"TombstoneBelowWithMsgAbove", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 2, database.ChatMessageRoleUser, true), m(c, 2, 2, database.ChatMessageRoleUser, false), m(c, 3, 3, database.ChatMessageRoleAssistant, false), m(c, 4, 4, database.ChatMessageRoleUser, false)}
			}, 2, false, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{4}},
			{"TombstonesAboveWithMsgAbove", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 1, database.ChatMessageRoleUser, false), m(c, 2, 2, database.ChatMessageRoleAssistant, false), m(c, 3, 3, database.ChatMessageRoleUser, false), m(c, 4, 5, database.ChatMessageRoleUser, true), m(c, 5, 5, database.ChatMessageRoleAssistant, true), m(c, 6, 5, database.ChatMessageRoleUser, false)}
			}, 2, false, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{6}},
			{"AfterIDDeleted", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 1, database.ChatMessageRoleUser, false), m(c, 3, 4, database.ChatMessageRoleAssistant, true), m(c, 4, 4, database.ChatMessageRoleUser, false)}
			}, 3, true, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeHistoryReset, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{1, 4}},
			{"AfterIDMissingWithTombstone", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 1, database.ChatMessageRoleUser, false), m(c, 2, 2, database.ChatMessageRoleUser, true)}
			}, 0, true, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeHistoryReset, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{1}},
			{"AfterIDMissingNoTombstones", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 1, database.ChatMessageRoleUser, false), m(c, 2, 2, database.ChatMessageRoleAssistant, false), m(c, 4, 4, database.ChatMessageRoleUser, false)}
			}, 0, false, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{4}},
			{"SameCommitAsAfterID", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 1, database.ChatMessageRoleUser, false), m(c, 2, 2, database.ChatMessageRoleAssistant, false), m(c, 3, 3, database.ChatMessageRoleUser, false), m(c, 4, 3, database.ChatMessageRoleAssistant, false)}
			}, 2, false, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{4}},
			{"TombstoneSameCommitAsAfterID", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 1, database.ChatMessageRoleUser, false), m(c, 2, 3, database.ChatMessageRoleUser, true), m(c, 3, 3, database.ChatMessageRoleUser, false), m(c, 4, 4, database.ChatMessageRoleAssistant, false)}
			}, 2, false, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{4}},
			{"AfterIDInOtherChat", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 1, database.ChatMessageRoleUser, false), m(c, 2, 2, database.ChatMessageRoleAssistant, false), m(uuid.New(), 3, 9, database.ChatMessageRoleUser, false)}
			}, 0, false, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{1, 2}},
			{"DeletedAfterIDInOtherChat", func(c uuid.UUID) []database.ChatMessage {
				return []database.ChatMessage{m(c, 1, 1, database.ChatMessageRoleUser, false), m(c, 2, 2, database.ChatMessageRoleAssistant, false), m(uuid.New(), 3, 9, database.ChatMessageRoleUser, true)}
			}, 0, false, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, []int64{1, 2}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitShort)
				db, tx := dbmock.NewMockStore(gomock.NewController(t)), dbmock.NewMockStore(gomock.NewController(t))
				chatID := uuid.New()
				chat := database.Chat{ID: chatID, Status: database.ChatStatusWaiting, SnapshotVersion: 5, HistoryVersion: 5}
				msgs := tc.msgs(chatID)
				loop := newStreamLoop(chat, db, slogtest.Make(t, nil), afterID, 0)
				db.EXPECT().InTx(gomock.Any(), gomock.Any()).DoAndReturn(func(fn func(database.Store) error, _ *database.TxOptions) error { return fn(tx) })
				tx.EXPECT().GetChatByID(gomock.Any(), chatID).Return(chat, nil)
				if idx := slices.IndexFunc(msgs, func(x database.ChatMessage) bool { return x.ID == afterID }); idx < 0 {
					tx.EXPECT().GetChatMessageByIDForStream(gomock.Any(), afterID).Return(database.ChatMessage{}, sql.ErrNoRows)
				} else {
					tx.EXPECT().GetChatMessageByIDForStream(gomock.Any(), afterID).Return(msgs[idx], nil)
				}
				tx.EXPECT().GetChatMessagesByRevisionForStream(gomock.Any(), database.GetChatMessagesByRevisionForStreamParams{ChatID: chatID, AfterRevision: tc.wantRev}).Return(
					slices.DeleteFunc(slices.Clone(msgs), func(x database.ChatMessage) bool { return x.ChatID != chatID || x.Revision <= tc.wantRev }), nil)
				if tc.fullHistory {
					tx.EXPECT().GetChatMessagesByChatID(gomock.Any(), database.GetChatMessagesByChatIDParams{ChatID: chatID, AfterID: 0}).Return(
						slices.DeleteFunc(slices.Clone(msgs), func(x database.ChatMessage) bool { return x.ChatID != chatID || x.Deleted }), nil)
				}
				events, _, changed, err := loop.syncDB(ctx)
				require.NoError(t, err)
				require.True(t, changed)
				requireEventTypes(t, events, tc.wantEvents...)
				var gotIDs []int64
				for _, ev := range events {
					if ev.Type == codersdk.ChatStreamEventTypeMessage {
						gotIDs = append(gotIDs, ev.Message.ID)
					}
				}
				require.Equal(t, tc.wantIDs, gotIDs)
			})
		}
	})

	t.Run("TombstoneResetsAndPostInitialDelete", func(t *testing.T) {
		t.Parallel()
		chatID := uuid.New()
		// Initial sync without after_id resets when tombstones exist.
		l0 := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0)
		ev0 := syncAgainst(t, l0, streamDBContents{
			chat: database.Chat{ID: chatID, Status: database.ChatStatusWaiting, SnapshotVersion: 2, HistoryVersion: 2},
			rows: []database.ChatMessage{streamMessage(t, chatID, 1, 2, database.ChatMessageRoleUser, "old", true), streamMessage(t, chatID, 2, 2, database.ChatMessageRoleUser, "new", false)},
		})
		requireEventTypes(t, ev0, codersdk.ChatStreamEventTypeHistoryReset, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset)
		require.Equal(t, int64(2), ev0[1].Message.ID)

		// Deletion of a streamed message after initial sync with after_id=3.
		store := streamDBContents{
			chat: database.Chat{ID: chatID, Status: database.ChatStatusWaiting, SnapshotVersion: 3, HistoryVersion: 3},
			rows: []database.ChatMessage{
				streamMessage(t, chatID, 1, 1, database.ChatMessageRoleUser, "1", false),
				streamMessage(t, chatID, 2, 2, database.ChatMessageRoleAssistant, "2", false),
				streamMessage(t, chatID, 3, 3, database.ChatMessageRoleUser, "3", false),
			},
		}
		l1 := newStreamLoop(store.chat, nil, slogtest.Make(t, nil), 3, 0)
		requireEventTypes(t, syncAgainst(t, l1, store), codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset)
		store.chat.SnapshotVersion, store.chat.HistoryVersion = 4, 4
		store.rows = append(store.rows, streamMessage(t, chatID, 4, 4, database.ChatMessageRoleUser, "4", false))
		requireEventTypes(t, syncAgainst(t, l1, store), codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypePreviewReset)
		store.chat.SnapshotVersion, store.chat.HistoryVersion = 5, 5
		store.rows[3] = streamMessage(t, chatID, 4, 5, database.ChatMessageRoleUser, "4", true)
		store.rows = append(store.rows, streamMessage(t, chatID, 5, 5, database.ChatMessageRoleUser, "5", false))
		ev2 := syncAgainst(t, l1, store)
		requireEventTypes(t, ev2, codersdk.ChatStreamEventTypeHistoryReset, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypeMessage, codersdk.ChatStreamEventTypePreviewReset)
		require.Equal(t, int64(5), ev2[4].Message.ID)
	})

	t.Run("SnapshotVersionResumeAndOrder", func(t *testing.T) {
		t.Parallel()
		chatID := uuid.New()
		msg := func(id, rev int64, del bool) database.ChatMessage {
			role := database.ChatMessageRoleUser
			if id%2 == 0 {
				role = database.ChatMessageRoleAssistant
			}
			return streamMessage(t, chatID, id, rev, role, "t", del)
		}
		store := streamDBContents{
			chat:  database.Chat{ID: chatID, Status: database.ChatStatusWaiting, SnapshotVersion: 10, HistoryVersion: 9, QueueVersion: 8},
			rows:  []database.ChatMessage{msg(1, 1, false), msg(2, 2, false), msg(3, 5, true), msg(4, 5, true), msg(5, 8, true), msg(6, 8, true), msg(7, 8, false), msg(8, 9, false)},
			queue: []database.ChatQueuedMessage{},
		}
		live := []int64{1, 2, 7, 8}
		st, pr := streamEvent{typ: codersdk.ChatStreamEventTypeStatus}, streamEvent{typ: codersdk.ChatStreamEventTypePreviewReset}
		for _, tc := range []struct {
			name         string
			afterID, ver int64
			held         []int64
			want         []streamEvent
		}{
			{"AcrossTwoEdits", 7, 4, []int64{1, 2, 3, 4}, []streamEvent{{codersdk.ChatStreamEventTypeHistoryReset, 3, 5}, {codersdk.ChatStreamEventTypeHistoryReset, 5, 8}, {codersdk.ChatStreamEventTypeMessage, 7, 8}, {codersdk.ChatStreamEventTypeQueueUpdate, 0, 8}, {codersdk.ChatStreamEventTypeMessage, 8, 9}, st, pr}},
			{"AtEditResends", 0, 8, []int64{1, 2}, []streamEvent{{codersdk.ChatStreamEventTypeHistoryReset, 5, 8}, {codersdk.ChatStreamEventTypeMessage, 7, 8}, {codersdk.ChatStreamEventTypeQueueUpdate, 0, 8}, {codersdk.ChatStreamEventTypeMessage, 8, 9}, st, pr}},
			{"AtMessageResends", 0, 9, []int64{1, 2, 7}, []streamEvent{{codersdk.ChatStreamEventTypeMessage, 8, 9}, st, pr}},
			{"AtUnversionedCommit", 0, 10, live, []streamEvent{st}},
			{"WithoutSnapshotVersion", 4, 0, []int64{1, 2, 3, 4}, []streamEvent{{typ: codersdk.ChatStreamEventTypeHistoryReset}, {codersdk.ChatStreamEventTypeMessage, 1, 0}, {codersdk.ChatStreamEventTypeMessage, 2, 0}, {codersdk.ChatStreamEventTypeMessage, 7, 0}, {codersdk.ChatStreamEventTypeMessage, 8, 0}, {typ: codersdk.ChatStreamEventTypeQueueUpdate}, st, pr}},
		} {
			loop := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), tc.afterID, tc.ver)
			events := syncAgainst(t, loop, store)
			require.Equal(t, tc.want, summarizeStreamEvents(events), tc.name)
			require.Equal(t, live, applyStreamEvents(tc.held, events), tc.name)
		}

		// Queue change (v2) precedes message (v3) in snapshot version order.
		ordStore := streamDBContents{chat: database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 1, HistoryVersion: 1}, rows: []database.ChatMessage{streamMessage(t, chatID, 1, 1, database.ChatMessageRoleUser, "p", false)}}
		vLoop := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 1)
		require.Equal(t, []streamEvent{{codersdk.ChatStreamEventTypeMessage, 1, 1}, st, pr}, summarizeStreamEvents(syncAgainst(t, vLoop, ordStore)))
		ordStore.chat.SnapshotVersion, ordStore.chat.QueueVersion, ordStore.chat.HistoryVersion = 3, 2, 3
		ordStore.rows = append(ordStore.rows, streamMessage(t, chatID, 2, 3, database.ChatMessageRoleAssistant, "s", false))
		ordStore.queue = []database.ChatQueuedMessage{{ID: 10, ChatID: chatID}}
		require.Equal(t, []streamEvent{{codersdk.ChatStreamEventTypeQueueUpdate, 0, 2}, {codersdk.ChatStreamEventTypeMessage, 2, 3}, pr}, summarizeStreamEvents(syncAgainst(t, vLoop, ordStore)))
		plain := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0)
		plain.state.snapshotVersion, plain.state.historyVersion, plain.state.queueVersion, plain.state.status = 1, 1, 1, database.ChatStatusRunning
		require.Equal(t, []streamEvent{{codersdk.ChatStreamEventTypeMessage, 2, 0}, {typ: codersdk.ChatStreamEventTypeQueueUpdate}, pr}, summarizeStreamEvents(syncAgainst(t, plain, ordStore)))
	})
}

func TestStreamLoopLateParts(t *testing.T) {
	t.Parallel()

	startAttempt := func(t *testing.T) (*streamLoop, database.Chat) {
		t.Helper()
		chatID := uuid.New()
		loop := newStreamLoop(database.Chat{ID: chatID}, nil, slogtest.Make(t, nil), 0, 0)
		chat := database.Chat{ID: chatID, Status: database.ChatStatusRunning, SnapshotVersion: 3, HistoryVersion: 1, GenerationAttempt: 1, WorkerID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}
		require.Contains(t, eventTypes(loop.applyDBSnapshot(streamDBSnapshot{chat: chat})), codersdk.ChatStreamEventTypePreviewReset)
		_, ok, err := loop.part(StreamPart{HistoryVersion: 1, GenerationAttempt: 1, Seq: 1, Part: codersdk.ChatMessageText("Hel")})
		require.NoError(t, err)
		require.True(t, ok)
		return loop, chat
	}
	assertPart := func(t *testing.T, loop *streamLoop, attempt, seq int64, want bool) {
		t.Helper()
		_, ok, err := loop.part(StreamPart{HistoryVersion: 1, GenerationAttempt: attempt, Seq: seq, Part: codersdk.ChatMessageText("x")})
		require.NoError(t, err)
		require.Equal(t, want, ok)
	}

	t.Run("AfterRetry", func(t *testing.T) {
		t.Parallel()
		retryRaw, _ := json.Marshal(codersdk.ChatStreamRetry{Attempt: 1, DelayMs: 1000, Error: "rate limited", RetryingAt: time.Now()})
		for _, nextAttempt := range []bool{true, false} {
			loop, chat := startAttempt(t)
			chat.SnapshotVersion, chat.RetryStateVersion = 4, 4
			chat.RetryState = pqtype.NullRawMessage{RawMessage: retryRaw, Valid: true}
			require.Equal(t, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeRetry}, eventTypes(loop.applyDBSnapshot(streamDBSnapshot{chat: chat})))
			assertPart(t, loop, 1, 2, false)

			chat.SnapshotVersion, chat.RetryStateVersion, chat.RetryState = 5, 5, pqtype.NullRawMessage{}
			if nextAttempt {
				chat.GenerationAttempt = 2
				require.Equal(t, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypePreviewReset}, eventTypes(loop.applyDBSnapshot(streamDBSnapshot{chat: chat})))
				assertPart(t, loop, 1, 3, false)
				assertPart(t, loop, 2, 1, true)
			} else {
				chat.Status = database.ChatStatusInterrupting
				require.Equal(t, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus}, eventTypes(loop.applyDBSnapshot(streamDBSnapshot{chat: chat})))
				assertPart(t, loop, 1, 2, false)
			}
		}
		// Retry recorded and cleared before loop syncs still retires attempt 1.
		loop, chat := startAttempt(t)
		chat.SnapshotVersion, chat.Status, chat.RetryStateVersion = 5, database.ChatStatusInterrupting, 5
		require.Equal(t, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus}, eventTypes(loop.applyDBSnapshot(streamDBSnapshot{chat: chat})))
		assertPart(t, loop, 1, 2, false)
	})

	t.Run("AfterErrorAndInterrupting", func(t *testing.T) {
		t.Parallel()
		errRaw, _ := json.Marshal(codersdk.ChatError{Message: "bad request", Kind: codersdk.ChatErrorKindGeneric})
		loop, chat := startAttempt(t)
		chat.SnapshotVersion++
		chat.Status, chat.LastError = database.ChatStatusError, pqtype.NullRawMessage{RawMessage: errRaw, Valid: true}
		require.Equal(t, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypeError}, eventTypes(loop.applyDBSnapshot(streamDBSnapshot{chat: chat})))
		assertPart(t, loop, 1, 2, false)

		chat.SnapshotVersion++
		chat.Status, chat.LastError, chat.GenerationAttempt = database.ChatStatusRunning, pqtype.NullRawMessage{}, 2
		require.Equal(t, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus, codersdk.ChatStreamEventTypePreviewReset}, eventTypes(loop.applyDBSnapshot(streamDBSnapshot{chat: chat})))
		assertPart(t, loop, 2, 1, true)

		// Interrupting without failure keeps streaming current attempt.
		lInt, cInt := startAttempt(t)
		cInt.SnapshotVersion++
		cInt.Status = database.ChatStatusInterrupting
		require.Equal(t, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus}, eventTypes(lInt.applyDBSnapshot(streamDBSnapshot{chat: cInt})))
		assertPart(t, lInt, 1, 2, true)
	})
}

func TestStreamSnapshotRetryAfterTurnEnded(t *testing.T) {
	t.Parallel()

	const toolName = "browser"
	db, ps := dbtestutil.NewDB(t)
	user, org := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: "gpt-4.1", DisplayName: "gpt-4.1", OrganizationID: org.ID}, func(p *database.InsertChatModelConfigParams) { p.Enabled, p.IsDefault = true, true })
	dynTools, _ := json.Marshal([]codersdk.DynamicTool{{Name: toolName, Description: "t", InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)}})

	for _, tc := range []struct {
		name          string
		beforeAttempt func(*chatstate.Tx) error
		end           func(*chatstate.Tx) error
		wantStat      database.ChatStatus
	}{
		{"InterruptedDuringRetryBackoff", nil, func(tx *chatstate.Tx) error {
			if _, err := tx.Interrupt(chatstate.InterruptInput{}); err != nil {
				return err
			}
			_, err := tx.FinishInterruption(chatstate.FinishInterruptionInput{})
			return err
		}, database.ChatStatusWaiting},
		{"ErrorAfterRetry", nil, func(tx *chatstate.Tx) error {
			raw, _ := json.Marshal(codersdk.ChatError{Message: "failed", Kind: codersdk.ChatErrorKindGeneric})
			_, err := tx.FinishError(chatstate.FinishErrorInput{LastError: pqtype.NullRawMessage{RawMessage: raw, Valid: true}})
			return err
		}, database.ChatStatusError},
		{"RequiresActionAfterRetry", func(tx *chatstate.Tx) error {
			c, _ := chatprompt.MarshalParts([]codersdk.ChatMessagePart{{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: "call-1", ToolName: toolName, Args: json.RawMessage(`{}`)}})
			_, err := tx.CommitStep(chatstate.CommitStepInput{Messages: []chatstate.Message{{Role: database.ChatMessageRoleAssistant, Content: c, Visibility: database.ChatMessageVisibilityBoth, ContentVersion: chatprompt.CurrentContentVersion, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true}}}})
			return err
		}, func(tx *chatstate.Tx) error {
			_, err := tx.EnterRequiresAction(chatstate.EnterRequiresActionInput{})
			return err
		}, database.ChatStatusRequiresAction},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := chatdTestContext(t)
			created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
				OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Title: "retry", ClientType: database.ChatClientTypeUi,
				DynamicTools:    pqtype.NullRawMessage{RawMessage: dynTools, Valid: true},
				InitialMessages: []chatstate.Message{{Role: database.ChatMessageRoleUser, Content: mustMarshalText(t, "hello"), Visibility: database.ChatMessageVisibilityBoth, ContentVersion: chatprompt.CurrentContentVersion, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true}}},
			})
			require.NoError(t, err)
			m := chatstate.NewChatMachine(db, ps, created.Chat.ID)
			upd := func(fn func(*chatstate.Tx) error) {
				_, err := m.Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error { return fn(tx) })
				require.NoError(t, err)
			}
			upd(func(tx *chatstate.Tx) error {
				_, err := tx.Acquire(chatstate.AcquireInput{WorkerID: uuid.New(), RunnerID: uuid.New()})
				return err
			})
			if tc.beforeAttempt != nil {
				upd(tc.beforeAttempt)
			}
			upd(func(tx *chatstate.Tx) error {
				_, err := tx.RecordGenerationAttempt(chatstate.RecordGenerationAttemptInput{})
				return err
			})
			retryRaw, _ := json.Marshal(codersdk.ChatStreamRetry{Attempt: 1, DelayMs: 1000, Error: "rate limited", RetryingAt: time.Now()})
			var rv int64
			upd(func(tx *chatstate.Tx) error {
				r, err := tx.RecordRetryState(chatstate.RecordRetryStateInput{RetryState: pqtype.NullRawMessage{RawMessage: retryRaw, Valid: true}})
				rv = r.Chat.RetryStateVersion
				return err
			})
			upd(tc.end)
			chat, err := db.GetChatByID(ctx, created.Chat.ID)
			require.NoError(t, err)
			require.Equal(t, tc.wantStat, chat.Status)
			require.False(t, chat.RetryState.Valid)
			require.Greater(t, chat.RetryStateVersion, rv)

			events, _, changed, err := newStreamLoop(chat, db, slogtest.Make(t, nil), 0, 0).syncDB(ctx)
			require.NoError(t, err)
			require.True(t, changed)
			require.NotContains(t, eventTypes(events), codersdk.ChatStreamEventTypeRetry)
		})
	}
}

type holdFirstChatReadStore struct {
	database.Store
	inTx             bool
	entered, release chan struct{}
	once             *sync.Once
}

func (s *holdFirstChatReadStore) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(&holdFirstChatReadStore{Store: tx, inTx: true, entered: s.entered, release: s.release, once: s.once})
	}, opts)
}

func (s *holdFirstChatReadStore) GetChatByID(ctx context.Context, id uuid.UUID) (database.Chat, error) {
	chat, err := s.Store.GetChatByID(ctx, id)
	if err != nil || !s.inTx {
		return chat, err
	}
	s.once.Do(func() { close(s.entered); <-s.release })
	return chat, nil
}

func TestStreamSyncObservesTransitionCommittedDuringRead(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	ctx := chatdTestContext(t)
	user, org := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: "gpt-4.1", DisplayName: "gpt-4.1", OrganizationID: org.ID}, func(p *database.InsertChatModelConfigParams) { p.Enabled, p.IsDefault = true, true })
	created, err := chatstate.CreateChat(ctx, db, ps, chatstate.CreateChatInput{
		OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID, Title: "snapshot", ClientType: database.ChatClientTypeUi,
		InitialMessages: []chatstate.Message{{Role: database.ChatMessageRoleUser, Content: mustMarshalText(t, "hello"), Visibility: database.ChatMessageVisibilityBoth, ContentVersion: chatprompt.CurrentContentVersion, CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: model.ID, Valid: true}}},
	})
	require.NoError(t, err)
	chat := created.Chat

	hints := make(chan streamSyncHint, 8)
	cancel, err := ps.SubscribeWithErr(coderdpubsub.ChatStateUpdateChannel(chat.ID), coderdpubsub.HandleChatStateUpdate(func(_ context.Context, p coderdpubsub.ChatStateUpdateMessage, err error) {
		if err == nil {
			hints <- streamSyncHintFromUpdate(p)
		}
	}))
	require.NoError(t, err)
	defer cancel()

	store := &holdFirstChatReadStore{Store: db, entered: make(chan struct{}), release: make(chan struct{}), once: new(sync.Once)}
	loop := newStreamLoop(chat, store, slogtest.Make(t, nil), 0, 0)
	first := make(chan error, 1)
	go func() { _, _, _, err := loop.syncDB(ctx); first <- err }()
	testutil.TryReceive(ctx, t, store.entered)

	_, err = chatstate.NewChatMachine(db, ps, chat.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
		_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
		return err
	})
	require.NoError(t, err)
	hint := testutil.RequireReceive(ctx, t, hints)
	require.Equal(t, chat.SnapshotVersion+1, hint.snapshotVersion)

	close(store.release)
	require.NoError(t, testutil.RequireReceive(ctx, t, first))
	require.Equal(t, chat.SnapshotVersion, loop.state.snapshotVersion)
	require.Equal(t, database.ChatStatusRunning, loop.state.status)

	rows, err := db.GetChatStreamSyncRows(ctx, []uuid.UUID{chat.ID})
	require.NoError(t, err)
	require.True(t, loop.shouldFetch(streamSyncHintFromPollRow(rows[0])))
	events, _, changed, err := loop.sync(ctx, hint)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, chat.SnapshotVersion+1, loop.state.snapshotVersion)
	require.Equal(t, []codersdk.ChatStreamEventType{codersdk.ChatStreamEventTypeStatus}, eventTypes(events))
	require.Equal(t, codersdk.ChatStatusWaiting, events[0].Status.Status)
}

type streamDBContents struct {
	chat  database.Chat
	rows  []database.ChatMessage
	queue []database.ChatQueuedMessage
}

func syncAgainst(t *testing.T, loop *streamLoop, s streamDBContents) []codersdk.ChatStreamEvent {
	t.Helper()
	db, tx := dbmock.NewMockStore(gomock.NewController(t)), dbmock.NewMockStore(gomock.NewController(t))
	loop.db = db
	db.EXPECT().InTx(gomock.Any(), gomock.Any()).DoAndReturn(func(fn func(database.Store) error, _ *database.TxOptions) error { return fn(tx) })
	tx.EXPECT().GetChatByID(gomock.Any(), s.chat.ID).Return(s.chat, nil)
	tx.EXPECT().GetChatMessageByIDForStream(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, id int64) (database.ChatMessage, error) {
		for _, r := range s.rows {
			if r.ID == id {
				return r, nil
			}
		}
		return database.ChatMessage{}, sql.ErrNoRows
	}).AnyTimes()
	tx.EXPECT().GetChatMessagesByRevisionForStream(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.GetChatMessagesByRevisionForStreamParams) ([]database.ChatMessage, error) {
		var out []database.ChatMessage
		for _, r := range s.rows {
			if r.Revision > p.AfterRevision {
				out = append(out, r)
			}
		}
		return out, nil
	}).AnyTimes()
	tx.EXPECT().GetChatMessagesByChatID(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.GetChatMessagesByChatIDParams) ([]database.ChatMessage, error) {
		var out []database.ChatMessage
		for _, r := range s.rows {
			if !r.Deleted && r.ID > p.AfterID {
				out = append(out, r)
			}
		}
		return out, nil
	}).AnyTimes()
	tx.EXPECT().GetChatQueuedMessages(gomock.Any(), s.chat.ID).Return(s.queue, nil).AnyTimes()
	events, _, changed, err := loop.syncDB(testutil.Context(t, testutil.WaitShort))
	require.NoError(t, err)
	require.True(t, changed)
	return events
}

type streamEvent struct {
	typ                 codersdk.ChatStreamEventType
	id, snapshotVersion int64
}

func summarizeStreamEvents(events []codersdk.ChatStreamEvent) []streamEvent {
	out := make([]streamEvent, len(events))
	for i, ev := range events {
		e := streamEvent{typ: ev.Type, snapshotVersion: ev.SnapshotVersion}
		if ev.Message != nil {
			e.id = ev.Message.ID
		} else if ev.HistoryReset != nil {
			e.id = ev.HistoryReset.FromMessageID
		}
		out[i] = e
	}
	return out
}

func applyStreamEvents(held []int64, events []codersdk.ChatStreamEvent) []int64 {
	ids := slices.Clone(held)
	for _, ev := range events {
		switch ev.Type {
		case codersdk.ChatStreamEventTypeHistoryReset:
			var from int64
			if ev.HistoryReset != nil {
				from = ev.HistoryReset.FromMessageID
			}
			ids = slices.DeleteFunc(ids, func(id int64) bool { return id >= from })
		case codersdk.ChatStreamEventTypeMessage:
			if !slices.Contains(ids, ev.Message.ID) {
				ids = append(ids, ev.Message.ID)
			}
		}
	}
	slices.Sort(ids)
	return ids
}

func eventTypes(events []codersdk.ChatStreamEvent) []codersdk.ChatStreamEventType {
	out := make([]codersdk.ChatStreamEventType, len(events))
	for i, ev := range events {
		out[i] = ev.Type
	}
	return out
}

func requireEventTypes(t *testing.T, events []codersdk.ChatStreamEvent, types ...codersdk.ChatStreamEventType) {
	t.Helper()
	require.Equal(t, types, eventTypes(events))
}

func streamMessage(t *testing.T, chatID uuid.UUID, id, rev int64, role database.ChatMessageRole, text string, del bool) database.ChatMessage {
	t.Helper()
	return streamMessageParts(t, chatID, id, rev, role, []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}, del)
}

func streamMessageParts(t *testing.T, chatID uuid.UUID, id, rev int64, role database.ChatMessageRole, parts []codersdk.ChatMessagePart, del bool) database.ChatMessage {
	t.Helper()
	content, err := chatprompt.MarshalParts(parts)
	require.NoError(t, err)
	return database.ChatMessage{
		ID: id, ChatID: chatID, CreatedAt: time.Unix(id, 0), Role: role, Content: content,
		Visibility: database.ChatMessageVisibilityBoth, ContentVersion: chatprompt.CurrentContentVersion, Deleted: del, Revision: rev,
	}
}
