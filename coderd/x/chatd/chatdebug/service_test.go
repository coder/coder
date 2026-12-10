package chatdebug_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	dbpubsub "github.com/coder/coder/v2/coderd/database/pubsub"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

type testFixture struct {
	ctx      context.Context
	db       database.Store
	sqlDB    *sql.DB
	svc      *chatdebug.Service
	org      database.Organization
	owner    database.User
	chat     database.Chat
	model    database.ChatModelConfig
	provider string
}

func newFixture(t *testing.T, ps dbpubsub.Pubsub) testFixture {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	owner := dbgen.User(t, db, database.User{})
	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: "model-" + uuid.NewString(), IsDefault: true})
	chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: owner.ID, LastModelConfigID: model.ID, Title: "chat-" + uuid.NewString()})
	prov, err := db.GetAIProviderByID(ctx, model.AIProviderID.UUID)
	require.NoError(t, err)
	return testFixture{ctx: ctx, db: db, sqlDB: sqlDB, svc: chatdebug.NewService(db, testutil.Logger(t), ps), org: org, owner: owner, chat: chat, model: model, provider: string(prov.Type)}
}

func (f testFixture) newChat(t *testing.T) database.Chat {
	t.Helper()
	return dbgen.Chat(t, f.db, database.Chat{OrganizationID: f.org.ID, OwnerID: f.owner.ID, LastModelConfigID: f.model.ID, Title: "chat-" + uuid.NewString()})
}

func (f testFixture) newMsg(t *testing.T, chatID uuid.UUID, role database.ChatMessageRole, text string) database.ChatMessage {
	t.Helper()
	parts, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	return dbgen.ChatMessage(t, f.db, database.ChatMessage{
		ChatID: chatID, CreatedBy: uuid.NullUUID{UUID: f.owner.ID, Valid: true}, ModelConfigID: uuid.NullUUID{UUID: f.model.ID, Valid: true},
		Role: role, Content: parts, ContentVersion: chatprompt.CurrentContentVersion,
	})
}

func (f testFixture) newRun(t *testing.T, chatID uuid.UUID) database.ChatDebugRun {
	t.Helper()
	run, err := f.svc.CreateRun(f.ctx, chatdebug.CreateRunParams{
		ChatID: chatID, ModelConfigID: f.model.ID, Kind: chatdebug.KindChatTurn, Status: chatdebug.StatusInProgress,
		Provider: f.provider, Model: f.model.Model,
	})
	require.NoError(t, err)
	return run
}

func TestContextTypesLabelsAndClassifyError(t *testing.T) {
	t.Parallel()

	// ContextWithRun round-trip, absent, panic on nil.
	rc := &chatdebug.RunContext{RunID: uuid.New(), ChatID: uuid.New(), RootChatID: uuid.New(), ParentChatID: uuid.New(), ModelConfigID: uuid.New(), TriggerMessageID: 11, HistoryTipMessageID: 22, Provider: "anthropic", Model: "claude"}
	gotRC, ok := chatdebug.RunFromContext(chatdebug.ContextWithRun(context.Background(), rc))
	require.True(t, ok)
	require.Same(t, rc, gotRC)
	gotRC, ok = chatdebug.RunFromContext(context.Background())
	require.False(t, ok)
	require.Nil(t, gotRC)
	require.Panics(t, func() { _ = chatdebug.ContextWithRun(context.Background(), nil) })

	// SDK parity.
	toStrs := func(vals []string) []string { return vals }
	_ = toStrs
	require.ElementsMatch(t, []string{string(chatdebug.KindChatTurn), string(chatdebug.KindTitleGeneration), string(chatdebug.KindQuickgen), string(chatdebug.KindCompaction)}, mapStrings(codersdk.AllChatDebugRunKinds))
	require.ElementsMatch(t, []string{string(chatdebug.StatusInProgress), string(chatdebug.StatusCompleted), string(chatdebug.StatusError), string(chatdebug.StatusInterrupted)}, mapStrings(codersdk.AllChatDebugStatuses))
	require.ElementsMatch(t, []string{string(chatdebug.OperationStream), string(chatdebug.OperationGenerate)}, mapStrings(codersdk.AllChatDebugStepOperations))

	// TruncateLabel & SeedSummary.
	for _, tc := range []struct {
		in   string
		max  int
		want string
	}{
		{"", 10, ""}, {"   \t\n ", 10, ""}, {"hello world", 20, "hello world"}, {"abcde", 5, "abcde"},
		{"abcdefghij", 5, "abcd…"}, {"hello", -1, ""}, {"hello", 0, ""}, {"hello", 1, "…"},
		{"  hello   world  \t again  ", 100, "hello world again"}, {"こんにちは世界", 3, "こん…"},
	} {
		g := chatdebug.TruncateLabel(tc.in, tc.max)
		require.Equal(t, tc.want, g)
		require.LessOrEqual(t, utf8.RuneCountInString(g), max(tc.max, 0))
	}
	require.Equal(t, map[string]any{"first_message": "hi"}, chatdebug.SeedSummary("hi"))
	require.Nil(t, chatdebug.SeedSummary(""))

	// ClassifyError.
	require.Equal(t, chatdebug.StatusCompleted, chatdebug.ClassifyError(nil))
	require.Equal(t, chatdebug.StatusInterrupted, chatdebug.ClassifyError(context.Canceled))
	require.Equal(t, chatdebug.StatusInterrupted, chatdebug.ClassifyError(xerrors.Errorf("wrap: %w", context.Canceled)))
	require.Equal(t, chatdebug.StatusError, chatdebug.ClassifyError(xerrors.New("boom")))
	require.Equal(t, chatdebug.StatusError, chatdebug.ClassifyError(context.DeadlineExceeded))
}

func mapStrings[T ~string](vals []T) []string {
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = string(v)
	}
	return out
}

func TestService_IsEnabled(t *testing.T) {
	t.Parallel()

	var nilSvc *chatdebug.Service
	require.False(t, nilSvc.IsEnabled(context.Background(), uuid.Nil, uuid.Nil))
	require.False(t, (&chatdebug.Service{}).IsEnabled(context.Background(), uuid.Nil, uuid.Nil))

	f := newFixture(t, nil)
	require.False(t, f.svc.IsEnabled(f.ctx, f.chat.ID, f.owner.ID))
	require.NoError(t, f.db.UpsertChatDebugLoggingAllowUsers(f.ctx, true))
	require.False(t, f.svc.IsEnabled(f.ctx, f.chat.ID, f.owner.ID))
	require.False(t, f.svc.IsEnabled(f.ctx, f.chat.ID, uuid.Nil))
	require.NoError(t, f.db.UpsertUserChatDebugLoggingEnabled(f.ctx, database.UpsertUserChatDebugLoggingEnabledParams{UserID: f.owner.ID, DebugLoggingEnabled: true}))
	require.True(t, f.svc.IsEnabled(f.ctx, f.chat.ID, f.owner.ID))
	require.NoError(t, f.db.UpsertUserChatDebugLoggingEnabled(f.ctx, database.UpsertUserChatDebugLoggingEnabledParams{UserID: f.owner.ID, DebugLoggingEnabled: false}))
	require.False(t, f.svc.IsEnabled(f.ctx, f.chat.ID, f.owner.ID))

	always := chatdebug.NewService(f.db, testutil.Logger(t), nil, chatdebug.WithAlwaysEnable(true))
	require.True(t, always.IsEnabled(f.ctx, f.chat.ID, f.owner.ID))
	require.True(t, always.IsEnabled(f.ctx, f.chat.ID, uuid.Nil))
}

func TestService_RunStepLifecycleAndDeletion(t *testing.T) {
	t.Parallel()

	ps := dbpubsub.NewInMemory()
	t.Cleanup(func() { _ = ps.Close() })
	f := newFixture(t, ps)

	// Pubsub event on CreateRun + full field round-trip + typed nil summary default {}.
	events := make(chan chatdebug.DebugEvent, 8)
	unsub, err := ps.Subscribe(chatdebug.PubsubChannel(f.chat.ID), func(_ context.Context, msg []byte) {
		var ev chatdebug.DebugEvent
		if json.Unmarshal(msg, &ev) == nil {
			events <- ev
		}
	})
	require.NoError(t, err)
	defer unsub()

	rootChat, parentChat := f.newChat(t), f.newChat(t)
	trig := f.newMsg(t, f.chat.ID, database.ChatMessageRoleUser, "trigger")
	tip := f.newMsg(t, f.chat.ID, database.ChatMessageRoleAssistant, "tip")
	run, err := f.svc.CreateRun(f.ctx, chatdebug.CreateRunParams{
		ChatID: f.chat.ID, RootChatID: rootChat.ID, ParentChatID: parentChat.ID, ModelConfigID: f.model.ID,
		TriggerMessageID: trig.ID, HistoryTipMessageID: tip.ID, Kind: chatdebug.KindChatTurn, Status: chatdebug.StatusInProgress,
		Provider: f.provider, Model: f.model.Model, Summary: map[string]any{"phase": "create", "count": 1},
	})
	require.NoError(t, err)
	require.Equal(t, rootChat.ID, run.RootChatID.UUID)
	require.Equal(t, parentChat.ID, run.ParentChatID.UUID)
	require.JSONEq(t, `{"count":1,"phase":"create"}`, string(run.Summary))
	ev := testutil.RequireReceive(f.ctx, t, events)
	require.Equal(t, chatdebug.EventKindRunUpdate, ev.Kind)
	require.Equal(t, run.ID, ev.RunID)

	var nilSummary map[string]any
	rNil, err := f.svc.CreateRun(f.ctx, chatdebug.CreateRunParams{ChatID: f.chat.ID, Kind: chatdebug.KindChatTurn, Status: chatdebug.StatusInProgress, Summary: nilSummary})
	require.NoError(t, err)
	require.JSONEq(t, `{}`, string(rNil.Summary))

	// UpdateRun: auto-fills FinishedAt on terminal status, and FinishedAt is write-once.
	before := time.Now().Truncate(time.Microsecond)
	uAuto, err := f.svc.UpdateRun(f.ctx, chatdebug.UpdateRunParams{ID: rNil.ID, ChatID: f.chat.ID, Status: chatdebug.StatusCompleted})
	require.NoError(t, err)
	require.True(t, uAuto.FinishedAt.Valid && !uAuto.FinishedAt.Time.Before(before))

	origFin := time.Now().UTC().Truncate(time.Microsecond).Add(-time.Hour)
	u1, err := f.svc.UpdateRun(f.ctx, chatdebug.UpdateRunParams{ID: run.ID, ChatID: f.chat.ID, Status: chatdebug.StatusCompleted, Summary: map[string]any{"after": "done"}, FinishedAt: origFin})
	require.NoError(t, err)
	require.True(t, u1.FinishedAt.Time.Equal(origFin))
	u2, err := f.svc.UpdateRun(f.ctx, chatdebug.UpdateRunParams{ID: run.ID, ChatID: f.chat.ID, Status: chatdebug.StatusCompleted, Summary: map[string]any{"refreshed": true}, FinishedAt: origFin.Add(time.Hour)})
	require.NoError(t, err)
	require.True(t, u2.FinishedAt.Time.Equal(origFin))

	// CreateStep: rejects finalized run, missing run, and chat_id mismatch.
	_, err = f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: run.ID, ChatID: f.chat.ID, Operation: chatdebug.OperationStream, Status: chatdebug.StatusInProgress})
	require.ErrorContains(t, err, "already finalized")
	_, err = f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: uuid.New(), ChatID: f.chat.ID, Operation: chatdebug.OperationStream, Status: chatdebug.StatusInProgress})
	require.ErrorContains(t, err, "not found")
	require.NotContains(t, err.Error(), "already finalized")

	// Per-run numbering, UpdateStep (fields, auto-fill FinishedAt, typed nil attempts preserved), chat_id mismatch, AggregateRunSummary ordering.
	c2 := f.newChat(t)
	rA, rB := f.newRun(t, c2.ID), f.newRun(t, c2.ID)
	_, err = f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: rA.ID, ChatID: f.chat.ID, Operation: chatdebug.OperationStream, Status: chatdebug.StatusInProgress})
	require.ErrorContains(t, err, "not found")

	s1, err := f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: rA.ID, ChatID: c2.ID, Operation: chatdebug.OperationStream, Status: chatdebug.StatusInProgress, HistoryTipMessageID: tip.ID, NormalizedRequest: map[string]any{"m": []string{"hi"}}})
	require.NoError(t, err)
	require.EqualValues(t, 1, s1.StepNumber)
	sB1, err := f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: rB.ID, ChatID: c2.ID, Operation: chatdebug.OperationStream, Status: chatdebug.StatusInProgress})
	require.NoError(t, err)
	require.EqualValues(t, 1, sB1.StepNumber)
	s2, err := f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: rA.ID, ChatID: c2.ID, Operation: chatdebug.OperationStream, Status: chatdebug.StatusInProgress})
	require.NoError(t, err)
	require.EqualValues(t, 2, s2.StepNumber)

	asstMsg := f.newMsg(t, c2.ID, database.ChatMessageRoleAssistant, "done")
	uStep, err := f.svc.UpdateStep(f.ctx, chatdebug.UpdateStepParams{
		ID: s1.ID, ChatID: c2.ID, Status: chatdebug.StatusCompleted, AssistantMessageID: asstMsg.ID,
		NormalizedResponse: map[string]any{"text": "done"}, Usage: map[string]any{"input_tokens": 10, "output_tokens": 5},
		Attempts: []chatdebug.Attempt{{Number: 1, Status: "completed", Method: "POST", Path: "/v1/messages", ResponseStatus: 200}},
		Metadata: map[string]any{"provider": f.provider},
	})
	require.NoError(t, err)
	require.True(t, uStep.FinishedAt.Valid)
	var nilAttempts []chatdebug.Attempt
	uStep2, err := f.svc.UpdateStep(f.ctx, chatdebug.UpdateStepParams{ID: s1.ID, ChatID: c2.ID, Attempts: nilAttempts})
	require.NoError(t, err)
	require.Contains(t, string(uStep2.Attempts), `"/v1/messages"`)

	_, err = f.svc.UpdateStep(f.ctx, chatdebug.UpdateStepParams{ID: s2.ID, ChatID: c2.ID, Status: chatdebug.StatusError, Usage: map[string]any{"input_tokens": 15, "output_tokens": 7}, Attempts: []chatdebug.Attempt{{Number: 1, Status: "completed", Method: "POST", Path: "/second"}}})
	require.NoError(t, err)

	agg, err := f.svc.AggregateRunSummary(f.ctx, rA.ID, map[string]any{"first_message": "hello"})
	require.NoError(t, err)
	require.Equal(t, map[string]any{"first_message": "hello", "step_count": 2, "total_input_tokens": int64(25), "total_output_tokens": int64(12), "has_error": true, "endpoint_label": "POST /v1/messages"}, agg)

	// DeleteByChatID & DeleteAfterMessageID.
	cDel := f.newChat(t)
	rDel := f.newRun(t, cDel.ID)
	_, err = f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: rDel.ID, ChatID: cDel.ID, Operation: chatdebug.OperationGenerate, Status: chatdebug.StatusInProgress})
	require.NoError(t, err)
	nDel, err := f.svc.DeleteByChatID(f.ctx, cDel.ID, time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.EqualValues(t, 1, nDel)

	cCut := f.newChat(t)
	mLow, mMid, mHigh := f.newMsg(t, cCut.ID, database.ChatMessageRoleAssistant, "l"), f.newMsg(t, cCut.ID, database.ChatMessageRoleAssistant, "m"), f.newMsg(t, cCut.ID, database.ChatMessageRoleAssistant, "h")
	rKeep, rDrop := f.newRun(t, cCut.ID), f.newRun(t, cCut.ID)
	sKeep, err := f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: rKeep.ID, ChatID: cCut.ID, Operation: chatdebug.OperationGenerate, Status: chatdebug.StatusInProgress})
	require.NoError(t, err)
	_, err = f.svc.UpdateStep(f.ctx, chatdebug.UpdateStepParams{ID: sKeep.ID, ChatID: cCut.ID, AssistantMessageID: mLow.ID})
	require.NoError(t, err)
	sDrop, err := f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: rDrop.ID, ChatID: cCut.ID, Operation: chatdebug.OperationGenerate, Status: chatdebug.StatusInProgress})
	require.NoError(t, err)
	_, err = f.svc.UpdateStep(f.ctx, chatdebug.UpdateStepParams{ID: sDrop.ID, ChatID: cCut.ID, AssistantMessageID: mHigh.ID})
	require.NoError(t, err)
	nCut, err := f.svc.DeleteAfterMessageID(f.ctx, cCut.ID, mMid.ID, time.Now().Add(time.Minute))
	require.NoError(t, err)
	require.EqualValues(t, 1, nCut)
	rem, err := f.db.GetChatDebugRunsByChatID(f.ctx, database.GetChatDebugRunsByChatIDParams{ChatID: cCut.ID, LimitVal: 10})
	require.NoError(t, err)
	require.Len(t, rem, 1)
	require.Equal(t, rKeep.ID, rem[0].ID)

	// Concurrent step numbering under lock.
	cConc := f.newChat(t)
	rConc := f.newRun(t, cConc.ID)
	tx, err := f.sqlDB.BeginTx(f.ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(f.ctx, "SELECT 1 FROM chat_debug_runs WHERE id = $1 FOR UPDATE", rConc.ID)
	require.NoError(t, err)
	const creates = 10
	errs := make(chan error, creates)
	for range creates {
		go func() {
			_, err := f.svc.CreateStep(f.ctx, chatdebug.CreateStepParams{RunID: rConc.ID, ChatID: cConc.ID, Operation: chatdebug.OperationStream, Status: chatdebug.StatusInProgress})
			errs <- err
		}()
	}
	require.Eventually(t, func() bool {
		if len(errs) > 0 {
			return true
		}
		var waiting int
		return f.sqlDB.QueryRowContext(f.ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting) == nil && waiting == creates
	}, testutil.WaitShort, testutil.IntervalFast)
	require.NoError(t, tx.Commit())
	for range creates {
		require.NoError(t, testutil.RequireReceive(f.ctx, t, errs))
	}
	concSteps, err := f.db.GetChatDebugStepsByRunID(f.ctx, rConc.ID)
	require.NoError(t, err)
	require.Len(t, concSteps, creates)
	for i, s := range concSteps {
		require.EqualValues(t, i+1, s.StepNumber)
	}
}

func TestService_StartFinalizeAndAggregateEdgeCases(t *testing.T) {
	t.Parallel()

	// AggregateRunSummary: nil runID returns base; query runs as chatd and propagates error.
	db := dbmock.NewMockStore(gomock.NewController(t))
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	base := map[string]any{"first_message": "hi"}
	got, err := svc.AggregateRunSummary(context.Background(), uuid.Nil, base)
	require.NoError(t, err)
	require.Equal(t, base, got)

	runID, chatID := uuid.New(), uuid.New()
	db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).DoAndReturn(func(ctx context.Context, _ uuid.UUID) ([]database.ChatDebugStep, error) {
		actor, ok := dbauthz.ActorFromContext(ctx)
		require.True(t, ok)
		require.Equal(t, rbac.SubjectTypeChatd, actor.Type)
		return nil, xerrors.New("boom")
	})
	_, err = svc.AggregateRunSummary(context.Background(), runID, nil)
	require.ErrorContains(t, err, "boom")

	// FinalizeRun: seed fallback on aggregate error, custom timeout, detached from parent cancel, wrapped update error.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).DoAndReturn(func(ctx context.Context, _ uuid.UUID) ([]database.ChatDebugStep, error) {
		require.NoError(t, ctx.Err())
		dl, ok := ctx.Deadline()
		require.True(t, ok)
		require.LessOrEqual(t, time.Until(dl), 200*time.Millisecond)
		return nil, xerrors.New("agg boom")
	})
	db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, arg database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
		require.NoError(t, ctx.Err())
		require.JSONEq(t, `{"first_message":"hi"}`, string(arg.Summary.RawMessage))
		return database.ChatDebugRun{ID: runID, ChatID: chatID}, nil
	})
	require.NoError(t, svc.FinalizeRun(canceled, chatdebug.FinalizeRunParams{RunID: runID, ChatID: chatID, Status: chatdebug.StatusCompleted, SeedSummary: base, Timeout: 123 * time.Millisecond}))

	db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return(nil, nil)
	db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).Return(database.ChatDebugRun{}, xerrors.New("update failed"))
	err = svc.FinalizeRun(context.Background(), chatdebug.FinalizeRunParams{RunID: runID, ChatID: chatID, Status: chatdebug.StatusCompleted})
	require.ErrorContains(t, err, "update debug run")

	// StartRun: finalizes, create fails, finalize fails.
	params := chatdebug.CreateRunParams{ChatID: uuid.New(), RootChatID: uuid.New(), ParentChatID: uuid.New(), ModelConfigID: uuid.New(), TriggerMessageID: 3, HistoryTipMessageID: 5, Kind: chatdebug.KindQuickgen, Status: chatdebug.StatusInProgress, Provider: "openai", Model: "gpt-test"}
	for _, tc := range []struct {
		name, wantWarn         string
		createErr, finalizeErr error
	}{
		{"Finalizes", "", nil, nil},
		{"CreateFails", "failed to create debug run", xerrors.New("ins"), nil},
		{"FinalizeFails", "failed to finalize debug run", nil, xerrors.New("upd")},
	} {
		t.Run("StartRun/"+tc.name, func(t *testing.T) {
			t.Parallel()
			mdb := dbmock.NewMockStore(gomock.NewController(t))
			sink := testutil.NewFakeSink(t)
			s := chatdebug.NewService(mdb, sink.Logger(slog.LevelWarn), nil)
			callerCtx, cCancel := context.WithCancel(testutil.Context(t, testutil.WaitShort))
			rid := uuid.New()
			mdb.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(ctx context.Context, g database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
				cCancel()
				require.NoError(t, ctx.Err())
				return database.ChatDebugRun{ID: rid, ChatID: g.ChatID}, tc.createErr
			})
			if tc.createErr == nil {
				mdb.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), rid).Return(nil, nil)
				mdb.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).Return(database.ChatDebugRun{}, tc.finalizeErr)
			}
			ctx, finish := s.StartRun(callerCtx, params, map[string]any{"first_message": "hi"}, time.Second)
			_, ok := chatdebug.RunFromContext(ctx)
			require.Equal(t, tc.createErr == nil, ok)
			finish(xerrors.New("model failed"))
			var warns []string
			for _, e := range sink.Entries() {
				warns = append(warns, e.Message)
			}
			if tc.wantWarn == "" {
				require.Empty(t, warns)
			} else {
				require.Equal(t, []string{tc.wantWarn}, warns)
			}
		})
	}
}
