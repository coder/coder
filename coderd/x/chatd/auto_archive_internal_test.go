package chatd

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	promtestutil "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/notifications"
	"github.com/coder/coder/v2/coderd/notifications/notificationstest"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

var archiveTestNow = time.Date(2026, 5, 29, 12, 0, 0, 0, time.UTC)

func (f *workerTestFixture) createArchiveCandidate(t *testing.T, createdAt time.Time) database.Chat {
	t.Helper()
	return f.createArchiveCandidateForOwner(t, f.user.ID, createdAt)
}

func (f *workerTestFixture) createArchiveCandidateForOwner(t *testing.T, ownerID uuid.UUID, createdAt time.Time) database.Chat {
	t.Helper()
	chat := dbgen.Chat(t, f.db, database.Chat{
		OrganizationID: f.org.ID, OwnerID: ownerID, LastModelConfigID: f.model.ID,
		Title: testutil.GetRandomName(t), Status: database.ChatStatusWaiting,
	})
	_, err := f.sqlDB.ExecContext(testutil.Context(t, testutil.WaitShort), "UPDATE chats SET created_at = $1, updated_at = $1 WHERE id = $2", createdAt, chat.ID)
	require.NoError(t, err)
	chat.CreatedAt, chat.UpdatedAt = createdAt, createdAt
	return chat
}

func (f *workerTestFixture) setPinOrder(t *testing.T, chatID uuid.UUID, order int32) {
	t.Helper()
	_, err := f.sqlDB.ExecContext(testutil.Context(t, testutil.WaitShort), "UPDATE chats SET pin_order = $1 WHERE id = $2", order, chatID)
	require.NoError(t, err)
}

func (f *workerTestFixture) softDeleteMessages(t *testing.T, chatID uuid.UUID) {
	t.Helper()
	_, err := f.sqlDB.ExecContext(testutil.Context(t, testutil.WaitShort), "UPDATE chat_messages SET deleted = true WHERE chat_id = $1", chatID)
	require.NoError(t, err)
}

func (f *workerTestFixture) archived(t *testing.T, chatID uuid.UUID) bool {
	t.Helper()
	chat, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chatID)
	require.NoError(t, err)
	return chat.Archived
}

func (f *workerTestFixture) linkChild(t *testing.T, rootID, childID uuid.UUID) {
	t.Helper()
	_, err := f.sqlDB.ExecContext(testutil.Context(t, testutil.WaitShort), "UPDATE chats SET parent_chat_id = $1, root_chat_id = $1 WHERE id = $2", rootID, childID)
	require.NoError(t, err)
}

func insertArchiveMessage(t *testing.T, f *workerTestFixture, chatID uuid.UUID, createdAt time.Time) {
	t.Helper()
	msg := dbgen.ChatMessage(t, f.db, database.ChatMessage{
		ChatID: chatID, CreatedBy: uuid.NullUUID{UUID: f.user.ID, Valid: true},
		ModelConfigID: uuid.NullUUID{UUID: f.model.ID, Valid: true}, Role: database.ChatMessageRoleUser,
	})
	_, err := f.sqlDB.ExecContext(testutil.Context(t, testutil.WaitShort), "UPDATE chat_messages SET created_at = $1 WHERE id = $2", createdAt, msg.ID)
	require.NoError(t, err)
}

func (f *workerTestFixture) archiveWorkerOptions() chatWorkerOptions {
	return chatWorkerOptions{
		WorkerID: uuid.New(), Store: f.db, Logger: slog.Make(), TaskStarter: newRecordingTaskStarter(),
		AcquisitionInterval: time.Hour, AcquisitionBatchSize: 10, ArchiveInterval: time.Hour, ArchiveBatchSize: 10,
		RunnerSyncInterval: time.Hour, HeartbeatInterval: time.Hour, HeartbeatCleanupInterval: time.Hour,
		HeartbeatStaleSeconds: 30, StateChannelSize: 16, RunnerManagerChannelSize: 16, AcquisitionWakeChannelSize: 1,
	}
}

func (f *workerTestFixture) newArchiveWorkerWithOptions(t *testing.T, opts chatWorkerOptions) *chatWorker {
	t.Helper()
	if opts.Pubsub == nil {
		opts.Pubsub = newRecordingPubsub(f.pubsub)
	}
	if opts.NotificationsEnqueuer == nil {
		opts.NotificationsEnqueuer = notificationstest.NewFakeEnqueuer()
	}
	serverPS := f.pubsub
	if recording, ok := opts.Pubsub.(*recordingPubsub); ok {
		serverPS = recording
	}
	worker, err := newChatWorker(newUnstartedServer(t, serverPS, f.db), opts)
	require.NoError(t, err)
	return worker
}

func (f *workerTestFixture) newArchiveWorker(t *testing.T, pubsub *recordingPubsub, auditor *atomic.Pointer[audit.Auditor], enqueuer *notificationstest.FakeEnqueuer) *chatWorker {
	t.Helper()
	opts := f.archiveWorkerOptions()
	opts.Auditor = auditor
	if pubsub != nil {
		opts.Pubsub = pubsub
	}
	if enqueuer != nil {
		opts.NotificationsEnqueuer = enqueuer
	}
	return f.newArchiveWorkerWithOptions(t, opts)
}

func mockAuditorPtr(auditor *audit.MockAuditor) *atomic.Pointer[audit.Auditor] {
	var ptr atomic.Pointer[audit.Auditor]
	var asInterface audit.Auditor = auditor
	ptr.Store(&asInterface)
	return &ptr
}

func requireWatchEvent(t *testing.T, pubsub *recordingPubsub, chatID uuid.UUID, kind codersdk.ChatWatchEventKind) {
	t.Helper()
	for _, event := range pubsub.watchEvents(t) {
		if event.Kind == kind && event.Chat.ID == chatID {
			return
		}
	}
	t.Fatalf("missing watch event kind=%s chat_id=%s", kind, chatID)
}

func staleAutoArchiveCandidate(t *testing.T, f *workerTestFixture, now time.Time) (database.GetAutoArchiveInactiveChatCandidatesRow, time.Time) {
	t.Helper()
	cutoff := dbtime.StartOfDay(now).Add(-90 * 24 * time.Hour)
	rows, err := f.db.GetAutoArchiveInactiveChatCandidates(testutil.Context(t, testutil.WaitShort), database.GetAutoArchiveInactiveChatCandidatesParams{
		ArchiveCutoff: cutoff, LimitCount: 10,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	return rows[0], cutoff
}

func TestWorker_AutoArchive(t *testing.T) {
	t.Parallel()
	old := archiveTestNow.Add(-120 * 24 * time.Hour)

	t.Run("DisabledAndNoEligible", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		oldChat := f.createArchiveCandidate(t, old)
		recentChat := f.createArchiveCandidate(t, archiveTestNow.Add(-24*time.Hour))
		require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, codersdk.DefaultChatAutoArchiveDays))

		ps := newRecordingPubsub(f.pubsub)
		auditor, enq := audit.NewMock(), notificationstest.NewFakeEnqueuer()
		w := f.newArchiveWorker(t, ps, mockAuditorPtr(auditor), enq)
		w.archiveOnce(ctx, archiveTestNow)
		require.False(t, f.archived(t, oldChat.ID))
		require.Empty(t, ps.watchEvents(t))
		require.Empty(t, ps.stateUpdateMessages(t, oldChat.ID))

		// Enable with only recentChat eligible (archive oldChat first via cutoff far back).
		require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 365))
		w.archiveOnce(ctx, archiveTestNow)
		require.False(t, f.archived(t, recentChat.ID))
		require.Empty(t, auditor.AuditLogs())
		require.Empty(t, enq.Sent())
	})

	t.Run("InactiveRootAuditDigestCounterIdempotentAndRearchive", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		chat := f.createArchiveCandidate(t, old)
		insertArchiveMessage(t, f, chat.ID, archiveTestNow.Add(-100*24*time.Hour))
		require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))
		require.NoError(t, f.db.UpsertChatRetentionDays(ctx, 30))

		ps := newRecordingPubsub(f.pubsub)
		auditor, enq := audit.NewMock(), notificationstest.NewFakeEnqueuer()
		counter := prometheus.NewCounter(prometheus.CounterOpts{Name: "test_chat_auto_archive_records_total"})
		opts := f.archiveWorkerOptions()
		opts.Pubsub, opts.Auditor, opts.NotificationsEnqueuer, opts.AutoArchiveRecords = ps, mockAuditorPtr(auditor), enq, counter
		w := f.newArchiveWorkerWithOptions(t, opts)
		w.archiveOnce(ctx, archiveTestNow)

		refreshed, err := f.db.GetChatByID(ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, refreshed.Archived)
		require.Greater(t, refreshed.SnapshotVersion, chat.SnapshotVersion)
		updates := ps.stateUpdateMessages(t, chat.ID)
		require.NotEmpty(t, updates)
		require.True(t, updates[len(updates)-1].Archived)
		requireWatchEvent(t, ps, chat.ID, codersdk.ChatWatchEventKindDeleted)
		require.InDelta(t, 1.0, promtestutil.ToFloat64(counter), 0.0001)

		logs := auditor.AuditLogs()
		require.Len(t, logs, 1)
		require.Equal(t, chat.ID, logs[0].ResourceID)
		require.Equal(t, database.ResourceTypeChat, logs[0].ResourceType)
		require.Equal(t, database.AuditActionWrite, logs[0].Action)
		require.Contains(t, string(logs[0].AdditionalFields), string(audit.BackgroundSubsystemChatAutoArchive))

		sent := enq.Sent()
		require.Len(t, sent, 1)
		require.Equal(t, notifications.TemplateChatAutoArchiveDigest, sent[0].TemplateID)
		require.Equal(t, f.user.ID, sent[0].UserID)
		require.Equal(t, "90", sent[0].Data["auto_archive_days"])
		require.Equal(t, "30", sent[0].Data["retention_days"])

		// Second tick is idempotent.
		w.archiveOnce(ctx, archiveTestNow)
		require.Len(t, auditor.AuditLogs(), 1)
		require.Len(t, enq.Sent(), 1)

		// Unarchiving without new messages does not count as activity.
		_, err = chatstate.SetFamilyArchived(ctx, f.db, f.pubsub, chatstate.SetFamilyArchivedInput{RootID: chat.ID, Archived: false})
		require.NoError(t, err)
		require.False(t, f.archived(t, chat.ID))
		w.archiveOnce(ctx, archiveTestNow)
		require.True(t, f.archived(t, chat.ID))
	})

	t.Run("FamilyActiveChildAndTransitionFailureDoesNotAbortTick", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		blockedRoot := f.createArchiveCandidate(t, archiveTestNow.Add(-130*24*time.Hour))
		blockedChild := f.createArchiveCandidate(t, archiveTestNow.Add(-130*24*time.Hour))
		f.linkChild(t, blockedRoot.ID, blockedChild.ID)
		forceExecutionState(t, f, blockedChild.ID, database.ChatStatusRunning, false)

		idleRoot := f.createArchiveCandidate(t, old)
		idleChild := f.createArchiveCandidate(t, old)
		f.linkChild(t, idleRoot.ID, idleChild.ID)
		require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))

		ps := newRecordingPubsub(f.pubsub)
		auditor, enq := audit.NewMock(), notificationstest.NewFakeEnqueuer()
		w := f.newArchiveWorker(t, ps, mockAuditorPtr(auditor), enq)
		w.archiveOnce(ctx, archiveTestNow)

		require.False(t, f.archived(t, blockedRoot.ID))
		require.False(t, f.archived(t, blockedChild.ID))
		require.True(t, f.archived(t, idleRoot.ID))
		require.True(t, f.archived(t, idleChild.ID))
		require.NotEmpty(t, ps.stateUpdateMessages(t, idleRoot.ID))
		require.NotEmpty(t, ps.stateUpdateMessages(t, idleChild.ID))
		requireWatchEvent(t, ps, idleRoot.ID, codersdk.ChatWatchEventKindDeleted)
		requireWatchEvent(t, ps, idleChild.ID, codersdk.ChatWatchEventKindDeleted)
		require.Len(t, auditor.AuditLogs(), 1)
		require.Equal(t, idleRoot.ID, auditor.AuditLogs()[0].ResourceID)
		require.Len(t, enq.Sent(), 1)
	})

	t.Run("DateBoundaryAndSameDayStability", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		onCutoff := f.createArchiveCandidate(t, old)
		insertArchiveMessage(t, f, onCutoff.ID, time.Date(2026, 2, 28, 23, 59, 59, 0, time.UTC))
		beforeCutoff := f.createArchiveCandidate(t, old)
		insertArchiveMessage(t, f, beforeCutoff.ID, time.Date(2026, 2, 27, 23, 59, 59, 0, time.UTC))
		require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))

		w := f.newArchiveWorker(t, newRecordingPubsub(f.pubsub), nil, nil)
		w.archiveOnce(ctx, time.Date(2026, 5, 29, 23, 49, 0, 0, time.UTC))
		require.False(t, f.archived(t, onCutoff.ID))
		require.True(t, f.archived(t, beforeCutoff.ID))
		w.archiveOnce(ctx, time.Date(2026, 5, 29, 23, 59, 0, 0, time.UTC))
		require.False(t, f.archived(t, onCutoff.ID))
		w.archiveOnce(ctx, time.Date(2026, 5, 30, 0, 9, 0, 0, time.UTC))
		require.True(t, f.archived(t, onCutoff.ID))
	})

	t.Run("SelectionFiltersAndBatchPagination", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		pinned := f.createArchiveCandidate(t, old)
		f.setPinOrder(t, pinned.ID, 1)
		running := f.createArchiveCandidate(t, old)
		forceExecutionState(t, f, running.ID, database.ChatStatusRunning, false)
		childActiveRoot := f.createArchiveCandidate(t, old)
		childActive := f.createArchiveCandidate(t, old)
		f.linkChild(t, childActiveRoot.ID, childActive.ID)
		insertArchiveMessage(t, f, childActive.ID, archiveTestNow.Add(-5*24*time.Hour))
		softDel := f.createArchiveCandidate(t, old)
		insertArchiveMessage(t, f, softDel.ID, archiveTestNow.Add(-10*24*time.Hour))
		oldest := f.createArchiveCandidate(t, archiveTestNow.Add(-122*24*time.Hour))
		middle := f.createArchiveCandidate(t, archiveTestNow.Add(-121*24*time.Hour))
		newest := f.createArchiveCandidate(t, old)
		require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))

		opts := f.archiveWorkerOptions()
		opts.Pubsub = newRecordingPubsub(f.pubsub)
		opts.ArchiveBatchSize = 2
		w := f.newArchiveWorkerWithOptions(t, opts)

		w.archiveOnce(ctx, archiveTestNow)
		require.False(t, f.archived(t, pinned.ID))
		require.False(t, f.archived(t, running.ID))
		require.False(t, f.archived(t, childActiveRoot.ID))
		require.False(t, f.archived(t, softDel.ID))
		require.True(t, f.archived(t, oldest.ID))
		require.True(t, f.archived(t, middle.ID))
		require.False(t, f.archived(t, newest.ID))

		// Soft-deleting the only recent message makes softDel eligible; next tick drains newest+softDel.
		f.softDeleteMessages(t, softDel.ID)
		w.archiveOnce(ctx, archiveTestNow)
		require.True(t, f.archived(t, newest.ID))
		require.True(t, f.archived(t, softDel.ID))
	})

	t.Run("MultipleOwnersGetSeparateDigests", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitShort)
		user2 := dbgen.User(t, f.db, database.User{})
		c1 := f.createArchiveCandidate(t, old)
		c2 := f.createArchiveCandidateForOwner(t, user2.ID, old)
		require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))

		auditor, enq := audit.NewMock(), notificationstest.NewFakeEnqueuer()
		f.newArchiveWorker(t, newRecordingPubsub(f.pubsub), mockAuditorPtr(auditor), enq).archiveOnce(ctx, archiveTestNow)
		require.True(t, f.archived(t, c1.ID))
		require.True(t, f.archived(t, c2.ID))
		require.Len(t, enq.Sent(), 2)
		require.ElementsMatch(t, []uuid.UUID{f.user.ID, user2.ID}, []uuid.UUID{enq.Sent()[0].UserID, enq.Sent()[1].UserID})
		require.Len(t, auditor.AuditLogs(), 2)
	})
}

func TestWorker_AutoArchiveDispatchErrorsAndHelpers(t *testing.T) {
	t.Parallel()

	t.Run("DigestDispatchResilienceAndCancel", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		o1, o2 := uuid.New(), uuid.New()
		enq := &recordingEnqueuer{failOwner: o1}
		opts := f.archiveWorkerOptions()
		opts.NotificationsEnqueuer = enq
		w := f.newArchiveWorkerWithOptions(t, opts)
		roots := []autoArchivedChat{
			{Chat: database.Chat{OwnerID: o1, OrganizationID: f.org.ID, Title: "a"}, LastActivityAt: time.Now()},
			{Chat: database.Chat{OwnerID: o2, OrganizationID: f.org.ID, Title: "b"}, LastActivityAt: time.Now()},
		}
		w.enqueueAutoArchiveDigests(context.Background(), time.Now(), 90, 30, roots)
		require.ElementsMatch(t, []uuid.UUID{o1, o2}, enq.enqueuedOwners())

		enq2 := &recordingEnqueuer{}
		opts.NotificationsEnqueuer = enq2
		w2 := f.newArchiveWorkerWithOptions(t, opts)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		w2.enqueueAutoArchiveDigests(ctx, time.Now(), 90, 30, roots)
		require.Empty(t, enq2.enqueuedOwners())
	})

	for _, tc := range []struct {
		name string
		wrap func(database.Store) database.Store
	}{
		{"AutoArchiveDaysErr", func(s database.Store) database.Store {
			return &archiveErrStore{Store: s, autoArchiveDaysErr: xerrors.New("boom")}
		}},
		{"RetentionDaysErr", func(s database.Store) database.Store {
			return &archiveErrStore{Store: s, retentionDaysErr: xerrors.New("boom")}
		}},
		{"CandidatesErr", func(s database.Store) database.Store {
			return &archiveErrStore{Store: s, candidatesErr: xerrors.New("boom")}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)
			ctx := testutil.Context(t, testutil.WaitShort)
			chat := f.createArchiveCandidate(t, archiveTestNow.Add(-120*24*time.Hour))
			require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))
			enq := notificationstest.NewFakeEnqueuer()
			opts := f.archiveWorkerOptions()
			opts.Store, opts.NotificationsEnqueuer = tc.wrap(f.db), enq
			f.newArchiveWorkerWithOptions(t, opts).archiveOnce(ctx, archiveTestNow)
			require.False(t, f.archived(t, chat.ID))
			require.Empty(t, enq.Sent())
		})
	}

	t.Run("BuildDigestDataAndExpectedErrors", func(t *testing.T) {
		t.Parallel()
		makeRows := func(n int) []autoArchivedChat {
			rows := make([]autoArchivedChat, n)
			for i := range n {
				rows[i] = autoArchivedChat{Chat: database.Chat{Title: fmt.Sprintf("chat-%d", i)}, LastActivityAt: archiveTestNow.Add(-time.Duration(i+1) * 24 * time.Hour)}
			}
			return rows
		}
		under := buildAutoArchiveDigestData(makeRows(3), 90, 30, archiveTestNow)
		require.Equal(t, "90", under["auto_archive_days"])
		require.Equal(t, "30", under["retention_days"])
		chats := under["archived_chats"].([]map[string]any)
		require.Len(t, chats, 3)
		require.Equal(t, "chat-0", chats[0]["title"])
		require.Contains(t, chats[0]["last_activity_humanized"].(string), "ago")
		require.NotContains(t, under, "additional_archived_count")

		over := buildAutoArchiveDigestData(makeRows(chatAutoArchiveDigestMaxChats+5), 90, 0, archiveTestNow)
		require.Len(t, over["archived_chats"].([]map[string]any), chatAutoArchiveDigestMaxChats)
		require.Equal(t, "5", over["additional_archived_count"])
		require.Equal(t, "0", over["retention_days"])

		for _, err := range []error{sql.ErrNoRows, chatstate.ErrChatNotFound, chatstate.ErrChatNotRoot, chatstate.ErrInvalidState, chatstate.ErrTransitionNotAllowed, errAutoArchiveCandidateIneligible} {
			require.True(t, isExpectedAutoArchiveError(err))
			require.True(t, isExpectedAutoArchiveError(xerrors.Errorf("wrapped: %w", err)))
		}
		require.False(t, isExpectedAutoArchiveError(xerrors.New("unexpected")))
	})
}

func TestWorker_AutoArchiveLoopRunsImmediatelyAndOnTick(t *testing.T) {
	t.Parallel()
	f := newWorkerTestFixture(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))

	mClock := quartz.NewMock(t)
	now := mClock.Now().UTC()
	first := f.createArchiveCandidate(t, now.Add(-120*24*time.Hour))
	opts := f.archiveWorkerOptions()
	opts.Pubsub, opts.Clock, opts.ArchiveInterval = newRecordingPubsub(f.pubsub), mClock, time.Minute
	w := f.newArchiveWorkerWithOptions(t, opts)

	nowTrap := mClock.Trap().Now("chatworker", "auto-archive")
	defer nowTrap.Close()
	tickerTrap := mClock.Trap().NewTicker("chatworker", "auto-archive")
	defer tickerTrap.Close()
	stopTrap := mClock.Trap().TickerStop("chatworker", "auto-archive")
	defer stopTrap.Close()
	resetTrap := mClock.Trap().TickerReset("chatworker", "auto-archive")
	defer resetTrap.Close()

	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); w.archiveLoop(loopCtx) }()

	nowTrap.MustWait(ctx).MustRelease(ctx)
	testutil.Eventually(ctx, t, func(context.Context) bool { return f.archived(t, first.ID) }, testutil.IntervalFast, "startup tick")
	tickerTrap.MustWait(ctx).MustRelease(ctx)

	second := f.createArchiveCandidate(t, now.Add(-120*24*time.Hour))
	adv := mClock.Advance(time.Minute)
	stopTrap.MustWait(ctx).MustRelease(ctx)
	testutil.Eventually(ctx, t, func(context.Context) bool { return f.archived(t, second.ID) }, testutil.IntervalFast, "interval tick")
	rc := resetTrap.MustWait(ctx)
	require.Equal(t, time.Minute, rc.Duration)
	rc.MustRelease(ctx)
	adv.MustWait(ctx)

	cancel()
	stopTrap.MustWait(ctx).MustRelease(ctx)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("archiveLoop did not exit")
	}
}

func TestWorker_AutoArchiveRecheckAndQueryAgreement(t *testing.T) {
	t.Parallel()
	old := archiveTestNow.Add(-120 * 24 * time.Hour)

	for _, tc := range []struct {
		name   string
		mutate func(t *testing.T, f *workerTestFixture, chatID uuid.UUID)
	}{
		{"FreshMessage", func(t *testing.T, f *workerTestFixture, id uuid.UUID) { insertArchiveMessage(t, f, id, archiveTestNow) }},
		{"Pinned", func(t *testing.T, f *workerTestFixture, id uuid.UUID) { f.setPinOrder(t, id, 1) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)
			ctx := testutil.Context(t, testutil.WaitShort)
			chat := f.createArchiveCandidate(t, old)
			insertArchiveMessage(t, f, chat.ID, archiveTestNow.Add(-100*24*time.Hour))
			require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))
			w := f.newArchiveWorker(t, nil, nil, nil)

			row, cutoff := staleAutoArchiveCandidate(t, f, archiveTestNow)
			tc.mutate(t, f, chat.ID)
			family, err := w.archiveCandidate(ctx, row, cutoff)
			require.ErrorIs(t, err, errAutoArchiveCandidateIneligible)
			require.Empty(t, family)
			require.False(t, f.archived(t, chat.ID))
		})
	}

	t.Run("ChildActivityUnderLock", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		root := f.createArchiveCandidate(t, old)
		child := f.createArchiveCandidate(t, old)
		f.linkChild(t, root.ID, child.ID)
		insertArchiveMessage(t, f, child.ID, archiveTestNow.Add(-100*24*time.Hour))
		insertArchiveMessage(t, f, child.ID, archiveTestNow)
		_, err := f.sqlDB.ExecContext(ctx, "UPDATE chat_messages SET deleted = true WHERE chat_id = $1 AND created_at >= $2", child.ID, archiveTestNow)
		require.NoError(t, err)
		require.NoError(t, f.db.UpsertChatAutoArchiveDays(ctx, 90))
		w := f.newArchiveWorker(t, nil, nil, nil)
		row, cutoff := staleAutoArchiveCandidate(t, f, archiveTestNow)

		conn, err := f.sqlDB.Conn(ctx)
		require.NoError(t, err)
		defer conn.Close()
		lockTx, err := conn.BeginTx(ctx, nil)
		require.NoError(t, err)
		defer func() { _ = lockTx.Rollback() }()
		var lockPID int
		require.NoError(t, lockTx.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&lockPID))
		_, err = lockTx.ExecContext(ctx, "SELECT id FROM chats WHERE id = $1 FOR UPDATE", child.ID)
		require.NoError(t, err)

		type res struct {
			family []autoArchivedChat
			err    error
		}
		done := make(chan res, 1)
		go func() { fam, err := w.archiveCandidate(ctx, row, cutoff); done <- res{fam, err} }()

		testutil.Eventually(ctx, t, func(ctx context.Context) bool {
			var blocked bool
			return f.sqlDB.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1::int = ANY(pg_blocking_pids(pid)))", lockPID).Scan(&blocked) == nil && blocked
		}, testutil.IntervalFast, "archive tx never blocked on child lock")

		_, err = lockTx.ExecContext(ctx, "UPDATE chat_messages SET deleted = false WHERE chat_id = $1", child.ID)
		require.NoError(t, err)
		require.NoError(t, lockTx.Commit())

		r := testutil.RequireReceive(ctx, t, done)
		require.ErrorIs(t, r.err, errAutoArchiveCandidateIneligible)
		require.Empty(t, r.family)
		require.False(t, f.archived(t, root.ID))
		require.False(t, f.archived(t, child.ID))
	})

	t.Run("CandidateQueriesAgree", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		cutoff := dbtime.StartOfDay(archiveTestNow).Add(-90 * 24 * time.Hour)
		type fx struct {
			name     string
			chatID   uuid.UUID
			eligible bool
		}
		var fixtures []fx
		add := func(name string, c database.Chat, eligible bool) {
			fixtures = append(fixtures, fx{name, c.ID, eligible})
		}

		add("eligible no msgs", f.createArchiveCandidate(t, old), true)
		oldMsg := f.createArchiveCandidate(t, old)
		insertArchiveMessage(t, f, oldMsg.ID, archiveTestNow.Add(-100*24*time.Hour))
		add("eligible old msg", oldMsg, true)
		errored := f.createArchiveCandidate(t, old)
		forceExecutionState(t, f, errored.ID, database.ChatStatusError, false)
		add("eligible error", errored, true)
		arch := f.createArchiveCandidate(t, old)
		forceExecutionState(t, f, arch.ID, database.ChatStatusWaiting, true)
		add("archived", arch, false)
		pin := f.createArchiveCandidate(t, old)
		f.setPinOrder(t, pin.ID, 1)
		add("pinned", pin, false)
		parent, child := f.createArchiveCandidate(t, old), f.createArchiveCandidate(t, old)
		f.linkChild(t, parent.ID, child.ID)
		add("root of idle child", parent, true)
		add("non-root child", child, false)
		add("created after cutoff", f.createArchiveCandidate(t, archiveTestNow.Add(-10*24*time.Hour)), false)

		for _, status := range []database.ChatStatus{database.ChatStatusRunning, database.ChatStatusInterrupting, database.ChatStatusRequiresAction, database.ChatStatusPaused} {
			c := f.createArchiveCandidate(t, old)
			forceExecutionState(t, f, c.ID, status, false)
			add("status "+string(status), c, false)
			fam, mem := f.createArchiveCandidate(t, old), f.createArchiveCandidate(t, old)
			f.linkChild(t, fam.ID, mem.ID)
			forceExecutionState(t, f, mem.ID, status, false)
			add("root of child "+string(status), fam, false)
		}
		rec := f.createArchiveCandidate(t, old)
		insertArchiveMessage(t, f, rec.ID, archiveTestNow.Add(-5*24*time.Hour))
		add("recent msg", rec, false)
		actFam, actChild := f.createArchiveCandidate(t, old), f.createArchiveCandidate(t, old)
		f.linkChild(t, actFam.ID, actChild.ID)
		insertArchiveMessage(t, f, actChild.ID, archiveTestNow.Add(-5*24*time.Hour))
		add("recent child msg", actFam, false)
		sd := f.createArchiveCandidate(t, old)
		insertArchiveMessage(t, f, sd.ID, archiveTestNow.Add(-5*24*time.Hour))
		f.softDeleteMessages(t, sd.ID)
		add("soft-deleted recent msg", sd, true)

		rows, err := f.db.GetAutoArchiveInactiveChatCandidates(ctx, database.GetAutoArchiveInactiveChatCandidatesParams{ArchiveCutoff: cutoff, LimitCount: 1000})
		require.NoError(t, err)
		require.Less(t, len(rows), 1000)
		inBatch := make(map[uuid.UUID]bool, len(rows))
		for _, r := range rows {
			inBatch[r.ID] = true
		}
		for _, item := range fixtures {
			_, err := f.db.GetAutoArchiveInactiveChatCandidateByID(ctx, database.GetAutoArchiveInactiveChatCandidateByIDParams{ID: item.chatID, ArchiveCutoff: cutoff})
			byID := err == nil
			if !byID {
				require.ErrorIs(t, err, sql.ErrNoRows, item.name)
			}
			require.Equal(t, inBatch[item.chatID], byID, "%s: batch/byID mismatch", item.name)
			require.Equal(t, item.eligible, byID, "%s: unexpected eligibility", item.name)
		}
	})
}

type recordingEnqueuer struct {
	mu        sync.Mutex
	owners    []uuid.UUID
	failOwner uuid.UUID
}

func (e *recordingEnqueuer) Enqueue(ctx context.Context, userID, templateID uuid.UUID, labels map[string]string, createdBy string, targets ...uuid.UUID) ([]uuid.UUID, error) {
	return e.EnqueueWithData(ctx, userID, templateID, labels, nil, createdBy, targets...)
}

func (e *recordingEnqueuer) EnqueueWithData(_ context.Context, userID, _ uuid.UUID, _ map[string]string, _ map[string]any, _ string, _ ...uuid.UUID) ([]uuid.UUID, error) {
	e.mu.Lock()
	e.owners = append(e.owners, userID)
	e.mu.Unlock()
	if userID == e.failOwner {
		return nil, xerrors.New("enqueue failed")
	}
	return []uuid.UUID{uuid.New()}, nil
}

func (e *recordingEnqueuer) enqueuedOwners() []uuid.UUID {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]uuid.UUID(nil), e.owners...)
}

type archiveErrStore struct {
	database.Store
	autoArchiveDaysErr, retentionDaysErr, candidatesErr error
}

func (s *archiveErrStore) GetChatAutoArchiveDays(ctx context.Context, d int32) (int32, error) {
	if s.autoArchiveDaysErr != nil {
		return 0, s.autoArchiveDaysErr
	}
	return s.Store.GetChatAutoArchiveDays(ctx, d)
}

func (s *archiveErrStore) GetChatRetentionDays(ctx context.Context) (int32, error) {
	if s.retentionDaysErr != nil {
		return 0, s.retentionDaysErr
	}
	return s.Store.GetChatRetentionDays(ctx)
}

func (s *archiveErrStore) GetAutoArchiveInactiveChatCandidates(ctx context.Context, arg database.GetAutoArchiveInactiveChatCandidatesParams) ([]database.GetAutoArchiveInactiveChatCandidatesRow, error) {
	if s.candidatesErr != nil {
		return nil, s.candidatesErr
	}
	return s.Store.GetAutoArchiveInactiveChatCandidates(ctx, arg)
}
