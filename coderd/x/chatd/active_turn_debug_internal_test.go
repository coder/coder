package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	"github.com/coder/coder/v2/testutil"
)

func TestRunnerDebugTurnLifecycle(t *testing.T) {
	t.Parallel()

	t.Run("EnsureCreatesOnceFailureDisablesAndDisabledStaysDisabled", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db := dbmock.NewMockStore(gomock.NewController(t))
		chatID, rootID, parentID, runID, modelID := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
		svc := chatdebug.NewService(db, testutil.Logger(t), nil)
		turn := newRunnerDebugTurn(testutil.Logger(t))

		db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(ic context.Context, p database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
			require.NoError(t, ic.Err())
			_, bounded := ic.Deadline()
			require.True(t, bounded)
			p.StartedAt, p.UpdatedAt = sql.NullTime{}, sql.NullTime{}
			require.Equal(t, database.InsertChatDebugRunParams{
				ChatID: chatID, RootChatID: uuid.NullUUID{UUID: rootID, Valid: true}, ParentChatID: uuid.NullUUID{UUID: parentID, Valid: true},
				ModelConfigID: uuid.NullUUID{UUID: modelID, Valid: true}, TriggerMessageID: sql.NullInt64{Int64: 123, Valid: true},
				HistoryTipMessageID: sql.NullInt64{Int64: 456, Valid: true}, Kind: string(chatdebug.KindChatTurn), Status: string(chatdebug.StatusInProgress),
				Provider: sql.NullString{String: "anthropic", Valid: true}, Model: sql.NullString{String: "claude", Valid: true},
				Summary: pqtype.NullRawMessage{RawMessage: json.RawMessage(`{"first_message":"hello"}`), Valid: true},
			}, p)
			return database.ChatDebugRun{
				ID: runID, ChatID: chatID, RootChatID: p.RootChatID, ParentChatID: p.ParentChatID, ModelConfigID: p.ModelConfigID,
				TriggerMessageID: p.TriggerMessageID, HistoryTipMessageID: p.HistoryTipMessageID, Kind: p.Kind, Status: p.Status, Provider: p.Provider, Model: p.Model,
			}, nil
		}).Times(1)

		debug := &generationDebug{Enabled: true, Service: svc, Provider: "anthropic", Model: "claude", TriggerMessageID: 123, HistoryTipMessageID: 456, TriggerLabel: "hello", ModelConfig: database.ChatModelConfig{ID: modelID}}
		chat := database.Chat{ID: chatID, RootChatID: uuid.NullUUID{UUID: rootID, Valid: true}, ParentChatID: uuid.NullUUID{UUID: parentID, Valid: true}}
		want := chatdebug.RunContext{RunID: runID, ChatID: chatID, RootChatID: rootID, ParentChatID: parentID, ModelConfigID: modelID, TriggerMessageID: 123, HistoryTipMessageID: 456, Provider: "anthropic", Model: "claude"}

		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		r1, ok := chatdebug.RunFromContext(turn.Ensure(canceled, chat, debug))
		require.True(t, ok)
		require.Equal(t, want, *r1)
		r2, ok := chatdebug.RunFromContext(turn.Ensure(ctx, chat, debug))
		require.True(t, ok)
		require.Equal(t, want, *r2)

		// Create failure disables turn.
		dbFail := dbmock.NewMockStore(gomock.NewController(t))
		dbFail.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).Return(database.ChatDebugRun{}, xerrors.New("fail")).Times(1)
		tFail := newRunnerDebugTurn(testutil.Logger(t))
		dFail := &generationDebug{Enabled: true, Service: chatdebug.NewService(dbFail, testutil.Logger(t), nil), TriggerMessageID: 1, ModelConfig: database.ChatModelConfig{ID: uuid.New()}}
		for range 2 {
			_, ok := chatdebug.RunFromContext(tFail.Ensure(ctx, database.Chat{ID: uuid.New()}, dFail))
			require.False(t, ok)
		}
		tFail.Finalize(ctx)

		// Disabled first attempt stays disabled.
		tDis := newRunnerDebugTurn(testutil.Logger(t))
		_, ok = chatdebug.RunFromContext(tDis.Ensure(ctx, database.Chat{ID: uuid.New()}, nil))
		require.False(t, ok)
		_, ok = chatdebug.RunFromContext(tDis.Ensure(ctx, database.Chat{ID: uuid.New()}, dFail))
		require.False(t, ok)
	})

	t.Run("OutcomePrecedenceAndFinalizeOnce", func(t *testing.T) {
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

		ctx := testutil.Context(t, testutil.WaitLong)
		db := dbmock.NewMockStore(gomock.NewController(t))
		chatID, runID := uuid.New(), uuid.New()
		db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).Return(database.ChatDebugRun{ID: runID, ChatID: chatID, Kind: string(chatdebug.KindChatTurn), Status: string(chatdebug.StatusInProgress)}, nil).Times(1)
		db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return(nil, nil).Times(1)
		db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
			require.Equal(t, sql.NullString{String: string(chatdebug.StatusError), Valid: true}, p.Status)
			return database.ChatDebugRun{ID: runID, ChatID: chatID}, nil
		}).Times(1)

		turn.Ensure(ctx, database.Chat{ID: chatID}, &generationDebug{Enabled: true, Service: chatdebug.NewService(db, testutil.Logger(t), nil), TriggerMessageID: 1, ModelConfig: database.ChatModelConfig{ID: uuid.New()}})
		turn.Finalize(ctx)
		turn.Finalize(ctx)
	})

	t.Run("MCPConnectSummariesAndBounds", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		type summaryDoc struct {
			MCPConnect        []mcpclient.ConnectSummary `json:"mcp_connect"`
			MCPConnectDropped int                        `json:"mcp_connect_dropped"`
		}
		runCase := func(record func(*runnerDebugTurn, database.Chat, *generationDebug)) (seeded, final summaryDoc) {
			db := dbmock.NewMockStore(gomock.NewController(t))
			chatID, runID := uuid.New(), uuid.New()
			var seedRaw, finalRaw []byte
			db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
				seedRaw = p.Summary.RawMessage
				return database.ChatDebugRun{ID: runID, ChatID: chatID, Kind: string(chatdebug.KindChatTurn), Status: string(chatdebug.StatusInProgress)}, nil
			}).Times(1)
			db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), runID).Return(nil, nil).Times(1)
			db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, p database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
				finalRaw = p.Summary.RawMessage
				return database.ChatDebugRun{ID: runID, ChatID: chatID}, nil
			}).Times(1)
			turn := newRunnerDebugTurn(testutil.Logger(t))
			dbg := generationDebug{Enabled: true, Service: chatdebug.NewService(db, testutil.Logger(t), nil), TriggerMessageID: 1, ModelConfig: database.ChatModelConfig{ID: uuid.New()}}
			record(turn, database.Chat{ID: chatID}, &dbg)
			turn.RecordOutcome(chatdebug.StatusCompleted)
			turn.Finalize(ctx)
			require.NoError(t, json.Unmarshal(seedRaw, &seeded))
			require.NoError(t, json.Unmarshal(finalRaw, &final))
			return seeded, final
		}

		// Two attempts across one turn survive into final summary.
		cfgID := uuid.New()
		s1, f1 := runCase(func(turn *runnerDebugTurn, chat database.Chat, dbg *generationDebug) {
			turn.RecordMCPConnectSummaries(ctx, chat, dbg, []mcpclient.ConnectSummary{{ConfigID: cfgID, Slug: "registry", Outcome: mcpclient.ConnectOutcomeConnected, DurationMS: 17, ToolCount: 1}})
			turn.Ensure(ctx, chat, dbg)
			turn.RecordMCPConnectSummaries(ctx, chat, dbg, []mcpclient.ConnectSummary{{ConfigID: cfgID, Slug: "registry", Outcome: mcpclient.ConnectOutcomeTimeout, DurationMS: 10000, Error: "timeout"}})
		})
		require.Len(t, s1.MCPConnect, 1)
		require.Len(t, f1.MCPConnect, 2)
		require.Equal(t, mcpclient.ConnectOutcomeTimeout, f1.MCPConnect[1].Outcome)

		// Overflow bounds entries and counts dropped.
		s2, f2 := runCase(func(turn *runnerDebugTurn, chat database.Chat, dbg *generationDebug) {
			for prep := range 25 {
				batch := make([]mcpclient.ConnectSummary, 5)
				for i := range batch {
					batch[i] = mcpclient.ConnectSummary{ConfigID: uuid.New(), Slug: fmt.Sprintf("server-%d", i), Outcome: mcpclient.ConnectOutcomeConnected, DurationMS: int64(prep)}
				}
				turn.RecordMCPConnectSummaries(ctx, chat, dbg, batch)
			}
			turn.RecordMCPConnectSummaries(ctx, chat, dbg, []mcpclient.ConnectSummary{{ConfigID: uuid.New(), Slug: "server-0", Outcome: mcpclient.ConnectOutcomeTimeout, DurationMS: 10000}})
		})
		require.Len(t, s2.MCPConnect, 5)
		require.Zero(t, s2.MCPConnectDropped)
		require.Len(t, f2.MCPConnect, maxMCPConnectSummaryEntries)
		require.Equal(t, 26, f2.MCPConnectDropped)
		require.EqualValues(t, 5, f2.MCPConnect[0].DurationMS)
		require.Equal(t, mcpclient.ConnectOutcomeTimeout, f2.MCPConnect[maxMCPConnectSummaryEntries-1].Outcome)
	})
}
