package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/testutil"
)

func TestRunnerDebugTurnEnsureCreatesOnce(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	chatID := uuid.New()
	rootChatID := uuid.New()
	parentChatID := uuid.New()
	runID := uuid.New()
	modelConfigID := uuid.New()
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	turn := newRunnerDebugTurn(testutil.Logger(t))

	db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(insertCtx context.Context, params database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
			require.NoError(t, insertCtx.Err())
			_, bounded := insertCtx.Deadline()
			require.True(t, bounded)
			params.StartedAt, params.UpdatedAt = sql.NullTime{}, sql.NullTime{}
			require.Equal(t, database.InsertChatDebugRunParams{
				ChatID:              chatID,
				RootChatID:          uuid.NullUUID{UUID: rootChatID, Valid: true},
				ParentChatID:        uuid.NullUUID{UUID: parentChatID, Valid: true},
				ModelConfigID:       uuid.NullUUID{UUID: modelConfigID, Valid: true},
				TriggerMessageID:    sql.NullInt64{Int64: 123, Valid: true},
				HistoryTipMessageID: sql.NullInt64{Int64: 456, Valid: true},
				Kind:                string(chatdebug.KindChatTurn),
				Status:              string(chatdebug.StatusInProgress),
				Provider:            sql.NullString{String: "anthropic", Valid: true},
				Model:               sql.NullString{String: "claude", Valid: true},
				Summary:             pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"first_message":"hello"}`), Valid: true},
			}, params)
			return database.ChatDebugRun{
				ID:                  runID,
				ChatID:              chatID,
				RootChatID:          params.RootChatID,
				ParentChatID:        params.ParentChatID,
				ModelConfigID:       params.ModelConfigID,
				TriggerMessageID:    params.TriggerMessageID,
				HistoryTipMessageID: params.HistoryTipMessageID,
				Kind:                params.Kind,
				Status:              params.Status,
				Provider:            params.Provider,
				Model:               params.Model,
			}, nil
		}).Times(1)

	debug := &generationDebug{
		FullRecording:       true,
		Service:             svc,
		Provider:            "anthropic",
		Model:               "claude",
		TriggerMessageID:    123,
		HistoryTipMessageID: 456,
		TriggerLabel:        "hello",
		ModelConfig:         database.ChatModelConfig{ID: modelConfigID},
	}
	chat := database.Chat{
		ID:           chatID,
		RootChatID:   uuid.NullUUID{UUID: rootChatID, Valid: true},
		ParentChatID: uuid.NullUUID{UUID: parentChatID, Valid: true},
	}
	wantRun := chatdebug.RunContext{
		RunID:               runID,
		ChatID:              chatID,
		RootChatID:          rootChatID,
		ParentChatID:        parentChatID,
		ModelConfigID:       modelConfigID,
		TriggerMessageID:    123,
		HistoryTipMessageID: 456,
		Provider:            "anthropic",
		Model:               "claude",
	}

	canceledCtx, cancelCaller := context.WithCancel(context.Background())
	cancelCaller()
	firstCtx := turn.Ensure(canceledCtx, chat, debug)
	firstRun, ok := chatdebug.RunFromContext(firstCtx)
	require.True(t, ok)
	require.Equal(t, wantRun, *firstRun)

	secondCtx := turn.Ensure(ctx, chat, debug)
	secondRun, ok := chatdebug.RunFromContext(secondCtx)
	require.True(t, ok)
	require.Equal(t, wantRun, *secondRun)
}

func TestRunnerDebugTurnEnsureCreateFailureDisablesTurn(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	turn := newRunnerDebugTurn(testutil.Logger(t))
	chat := database.Chat{ID: uuid.New()}
	debug := &generationDebug{
		FullRecording:    true,
		Service:          svc,
		TriggerMessageID: 1,
		ModelConfig:      database.ChatModelConfig{ID: uuid.New()},
	}

	db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
		Return(database.ChatDebugRun{}, xerrors.New("insert failed")).
		Times(1)

	for range 2 {
		_, ok := chatdebug.RunFromContext(turn.Ensure(ctx, chat, debug))
		require.False(t, ok)
	}
	turn.Finalize(ctx)
}

func TestRunnerDebugTurnEnsureDisabledFirstAttemptStaysDisabled(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	turn := newRunnerDebugTurn(testutil.Logger(t))
	chat := database.Chat{ID: uuid.New()}

	firstCtx := turn.Ensure(ctx, chat, nil)
	_, ok := chatdebug.RunFromContext(firstCtx)
	require.False(t, ok)

	secondCtx := turn.Ensure(ctx, chat, &generationDebug{
		FullRecording:    true,
		Service:          svc,
		TriggerMessageID: 1,
		ModelConfig:      database.ChatModelConfig{ID: uuid.New()},
	})
	_, ok = chatdebug.RunFromContext(secondCtx)
	require.False(t, ok)
}

func TestRunnerDebugTurnRecordOutcomePrecedence(t *testing.T) {
	t.Parallel()

	turn := newRunnerDebugTurn(testutil.Logger(t))
	turn.RecordOutcome(chatdebug.StatusCompleted)
	require.True(t, turn.statusSet)
	require.Equal(t, chatdebug.StatusCompleted, turn.status)

	turn.RecordOutcome(chatdebug.StatusInterrupted)
	require.Equal(t, chatdebug.StatusInterrupted, turn.status)

	turn.RecordOutcome(chatdebug.StatusCompleted)
	require.Equal(t, chatdebug.StatusInterrupted, turn.status)

	turn.RecordOutcome(chatdebug.StatusError)
	require.Equal(t, chatdebug.StatusError, turn.status)
}

func TestRunnerDebugTurnFinalizeOnce(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	chatID := uuid.New()
	runID := uuid.New()
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	turn := newRunnerDebugTurn(testutil.Logger(t))

	db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
		Return(database.ChatDebugRun{
			ID:     runID,
			ChatID: chatID,
			Kind:   string(chatdebug.KindChatTurn),
			Status: string(chatdebug.StatusInProgress),
		}, nil).
		Times(1)
	db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return(nil, nil).Times(1)
	db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
			require.Equal(t, runID, params.ID)
			require.Equal(t, chatID, params.ChatID)
			require.Equal(t, sql.NullString{String: string(chatdebug.StatusError), Valid: true}, params.Status)
			return database.ChatDebugRun{ID: runID, ChatID: chatID}, nil
		}).Times(1)

	turn.Ensure(ctx, database.Chat{ID: chatID}, &generationDebug{
		FullRecording:    true,
		Service:          svc,
		TriggerMessageID: 1,
		ModelConfig:      database.ChatModelConfig{ID: uuid.New()},
	})
	turn.RecordOutcome(chatdebug.StatusError)
	turn.Finalize(ctx)
	turn.Finalize(ctx)
}

func TestRunnerDebugTurnErrorsOnlyCreatesRunOnFirstError(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	chatID := uuid.New()
	runID := uuid.New()
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	turn := newRunnerDebugTurn(testutil.Logger(t))

	runCtx := turn.Ensure(ctx, database.Chat{ID: chatID}, &generationDebug{
		Service:          svc,
		TriggerMessageID: 1,
		ModelConfig:      database.ChatModelConfig{ID: uuid.New()},
	})
	_, ok := chatdebug.RunFromContext(runCtx)
	require.False(t, ok, "error-only turns defer the run until a model call fails")

	// Two failed calls share one run.
	db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
		Return(database.ChatDebugRun{ID: runID, ChatID: chatID}, nil).
		Times(1)
	db.EXPECT().InTx(gomock.Any(), gomock.Any()).DoAndReturn(
		func(f func(database.Store) error, _ *database.TxOptions) error { return f(db) }).Times(2)
	db.EXPECT().AcquireLock(gomock.Any(), database.LockIDChatDebugRunSteps(runID)).Return(nil).Times(2)
	db.EXPECT().InsertChatDebugStep(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params database.InsertChatDebugStepParams) (database.ChatDebugStep, error) {
			require.Equal(t, runID, params.RunID)
			return database.ChatDebugStep{ID: uuid.New(), RunID: runID, ChatID: chatID}, nil
		}).Times(2)
	db.EXPECT().UpdateChatDebugStep(gomock.Any(), gomock.Any()).
		Return(database.ChatDebugStep{}, nil).Times(2)

	model := chatdebug.WrapModel(&chattest.FakeModel{
		GenerateFn: func(context.Context, fantasy.Call) (*fantasy.Response, error) {
			return nil, xerrors.New("unexpected failure")
		},
	}, svc, chatdebug.RecorderOptions{ChatID: chatID, ErrorsOnly: true})
	for range 2 {
		_, err := model.Generate(runCtx, fantasy.Call{})
		require.Error(t, err)
	}

	// Later error-only contexts reuse the run without exposing it, so
	// compaction does not start a full child run.
	laterCtx := turn.Ensure(ctx, database.Chat{ID: chatID}, &generationDebug{
		Service:          svc,
		TriggerMessageID: 1,
	})
	_, ok = chatdebug.RunFromContext(laterCtx)
	require.False(t, ok)
}

func TestRunnerDebugTurnRecordMCPConnectSummaries(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	chatID := uuid.New()
	runID := uuid.New()
	configID := uuid.New()
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	turn := newRunnerDebugTurn(testutil.Logger(t))

	var seededSummary []byte
	db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
			require.True(t, params.Summary.Valid)
			seededSummary = params.Summary.RawMessage
			return database.ChatDebugRun{
				ID:     runID,
				ChatID: chatID,
				Kind:   string(chatdebug.KindChatTurn),
				Status: string(chatdebug.StatusInProgress),
			}, nil
		}).
		Times(1)
	db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return(nil, nil).Times(1)
	var finalSummary []byte
	db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
			require.True(t, params.Summary.Valid)
			finalSummary = params.Summary.RawMessage
			return database.ChatDebugRun{ID: runID, ChatID: chatID}, nil
		}).Times(1)

	debug := generationDebug{
		FullRecording:    true,
		Service:          svc,
		TriggerMessageID: 1,
		ModelConfig:      database.ChatModelConfig{ID: uuid.New()},
	}
	first := []mcpclient.ConnectSummary{{
		ConfigID:   configID,
		Slug:       "registry",
		Outcome:    mcpclient.ConnectOutcomeConnected,
		DurationMS: 17,
		ToolCount:  1,
	}}
	second := []mcpclient.ConnectSummary{{
		ConfigID:   configID,
		Slug:       "registry",
		Outcome:    mcpclient.ConnectOutcomeTimeout,
		DurationMS: 10000,
		Error:      "connect: context deadline exceeded",
	}}

	// Preparation records each attempt as soon as its connect phase
	// completes; the first record creates the run with the outcome
	// already seeded, and a later Ensure must not create a second
	// run.
	turn.RecordMCPConnectSummaries(ctx, database.Chat{ID: chatID}, &debug, first)
	turn.Ensure(ctx, database.Chat{ID: chatID}, &debug)
	// A later generation step reconnects and reports a degraded
	// outcome for the same server; its action may never reach
	// Ensure, and the outcome must still survive to the finalized
	// summary.
	turn.RecordMCPConnectSummaries(ctx, database.Chat{ID: chatID}, &debug, second)
	turn.RecordOutcome(chatdebug.StatusCompleted)
	turn.Finalize(ctx)

	var seeded struct {
		MCPConnect []mcpclient.ConnectSummary `json:"mcp_connect"`
	}
	require.NoError(t, json.Unmarshal(seededSummary, &seeded))
	require.Len(t, seeded.MCPConnect, 1)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, seeded.MCPConnect[0].Outcome)

	var summary struct {
		MCPConnect []mcpclient.ConnectSummary `json:"mcp_connect"`
	}
	require.NoError(t, json.Unmarshal(finalSummary, &summary))
	require.Len(t, summary.MCPConnect, 2)
	require.Equal(t, mcpclient.ConnectOutcomeConnected, summary.MCPConnect[0].Outcome)
	require.Equal(t, mcpclient.ConnectOutcomeTimeout, summary.MCPConnect[1].Outcome)
}

func TestRunnerDebugTurnBoundsMCPConnectSummaries(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	ctrl := gomock.NewController(t)
	db := dbmock.NewMockStore(ctrl)
	chatID := uuid.New()
	runID := uuid.New()
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	turn := newRunnerDebugTurn(testutil.Logger(t))

	var seededSummary []byte
	db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
			require.True(t, params.Summary.Valid)
			seededSummary = params.Summary.RawMessage
			return database.ChatDebugRun{
				ID:     runID,
				ChatID: chatID,
				Kind:   string(chatdebug.KindChatTurn),
				Status: string(chatdebug.StatusInProgress),
			}, nil
		}).
		Times(1)
	db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return(nil, nil).Times(1)
	var finalSummary []byte
	db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
			require.True(t, params.Summary.Valid)
			finalSummary = params.Summary.RawMessage
			return database.ChatDebugRun{ID: runID, ChatID: chatID}, nil
		}).Times(1)

	debug := generationDebug{
		FullRecording:    true,
		Service:          svc,
		TriggerMessageID: 1,
		ModelConfig:      database.ChatModelConfig{ID: uuid.New()},
	}
	// 25 preparations against 5 servers produce 125 outcomes,
	// overflowing the cap. The first record creates the run.
	for prep := 0; prep < 25; prep++ {
		batch := make([]mcpclient.ConnectSummary, 5)
		for server := range batch {
			batch[server] = mcpclient.ConnectSummary{
				ConfigID:   uuid.New(),
				Slug:       fmt.Sprintf("server-%d", server),
				Outcome:    mcpclient.ConnectOutcomeConnected,
				DurationMS: int64(prep),
			}
		}
		turn.RecordMCPConnectSummaries(ctx, database.Chat{ID: chatID}, &debug, batch)
	}

	type boundedSummary struct {
		MCPConnect        []mcpclient.ConnectSummary `json:"mcp_connect"`
		MCPConnectDropped int                        `json:"mcp_connect_dropped"`
	}
	// The run was created by the first record, so the seed carries
	// only that preparation's outcomes.
	var seeded boundedSummary
	require.NoError(t, json.Unmarshal(seededSummary, &seeded))
	require.Len(t, seeded.MCPConnect, 5)
	require.Zero(t, seeded.MCPConnectDropped)

	// One more preparation still respects the cap and grows the
	// dropped count.
	turn.RecordMCPConnectSummaries(ctx, database.Chat{ID: chatID}, &debug, []mcpclient.ConnectSummary{{
		ConfigID:   uuid.New(),
		Slug:       "server-0",
		Outcome:    mcpclient.ConnectOutcomeTimeout,
		DurationMS: 10000,
	}})
	turn.RecordOutcome(chatdebug.StatusCompleted)
	turn.Finalize(ctx)

	var final boundedSummary
	require.NoError(t, json.Unmarshal(finalSummary, &final))
	require.Len(t, final.MCPConnect, maxMCPConnectSummaryEntries)
	require.Equal(t, 26, final.MCPConnectDropped)
	// The newest outcomes win: the oldest five preparations were
	// dropped, so the retained history starts at preparation 5 and
	// ends with the timeout recorded above.
	require.Equal(t, int64(5), final.MCPConnect[0].DurationMS)
	require.Equal(t, mcpclient.ConnectOutcomeTimeout, final.MCPConnect[maxMCPConnectSummaryEntries-1].Outcome)
}
