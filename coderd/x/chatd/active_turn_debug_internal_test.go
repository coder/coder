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

type debugTurnHarness struct {
	ctx    context.Context
	db     *dbmock.MockStore
	svc    *chatdebug.Service
	turn   *runnerDebugTurn
	chatID uuid.UUID
	runID  uuid.UUID
	debug  *generationDebug
}

func newDebugTurnHarness(t *testing.T) *debugTurnHarness {
	t.Helper()
	db := dbmock.NewMockStore(gomock.NewController(t))
	svc := chatdebug.NewService(db, testutil.Logger(t), nil)
	return &debugTurnHarness{
		ctx:    testutil.Context(t, testutil.WaitLong),
		db:     db,
		svc:    svc,
		turn:   newRunnerDebugTurn(testutil.Logger(t)),
		chatID: uuid.New(),
		runID:  uuid.New(),
		debug: &generationDebug{
			Enabled:          true,
			Service:          svc,
			TriggerMessageID: 1,
			ModelConfig:      database.ChatModelConfig{ID: uuid.New()},
		},
	}
}

func (h *debugTurnHarness) expectRunLifecycle(t *testing.T, wantStatus chatdebug.Status, requireSummary bool) (seededSummary, finalSummary *[]byte) {
	t.Helper()
	var seeded, final []byte
	h.db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
			if requireSummary {
				require.True(t, params.Summary.Valid)
			}
			seeded = params.Summary.RawMessage
			return database.ChatDebugRun{
				ID:     h.runID,
				ChatID: h.chatID,
				Kind:   string(chatdebug.KindChatTurn),
				Status: string(chatdebug.StatusInProgress),
			}, nil
		}).Times(1)
	h.db.EXPECT().GetChatDebugStepsByRunID(gomock.Any(), h.runID).Return(nil, nil).Times(1)
	h.db.EXPECT().UpdateChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, params database.UpdateChatDebugRunParams) (database.ChatDebugRun, error) {
			require.Equal(t, h.runID, params.ID)
			require.Equal(t, h.chatID, params.ChatID)
			require.Equal(t, sql.NullString{String: string(wantStatus), Valid: true}, params.Status)
			if requireSummary {
				require.True(t, params.Summary.Valid)
			}
			final = params.Summary.RawMessage
			return database.ChatDebugRun{ID: h.runID, ChatID: h.chatID}, nil
		}).Times(1)
	return &seeded, &final
}

func TestRunnerDebugTurnEnsureCreatesOnce(t *testing.T) {
	t.Parallel()

	h := newDebugTurnHarness(t)
	rootChatID := uuid.New()
	parentChatID := uuid.New()
	modelConfigID := h.debug.ModelConfig.ID

	h.db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
		DoAndReturn(func(insertCtx context.Context, params database.InsertChatDebugRunParams) (database.ChatDebugRun, error) {
			require.NoError(t, insertCtx.Err())
			_, bounded := insertCtx.Deadline()
			require.True(t, bounded)
			params.StartedAt, params.UpdatedAt = sql.NullTime{}, sql.NullTime{}
			require.Equal(t, database.InsertChatDebugRunParams{
				ChatID:              h.chatID,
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
				ID:                  h.runID,
				ChatID:              h.chatID,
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

	h.debug.Provider = "anthropic"
	h.debug.Model = "claude"
	h.debug.TriggerMessageID = 123
	h.debug.HistoryTipMessageID = 456
	h.debug.TriggerLabel = "hello"
	chat := database.Chat{
		ID:           h.chatID,
		RootChatID:   uuid.NullUUID{UUID: rootChatID, Valid: true},
		ParentChatID: uuid.NullUUID{UUID: parentChatID, Valid: true},
	}
	wantRun := chatdebug.RunContext{
		RunID:               h.runID,
		ChatID:              h.chatID,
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
	for _, callCtx := range []context.Context{canceledCtx, h.ctx} {
		got, ok := chatdebug.RunFromContext(h.turn.Ensure(callCtx, chat, h.debug))
		require.True(t, ok)
		require.Equal(t, wantRun, *got)
	}
}

func TestRunnerDebugTurnEnsureDisabled(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		firstEnabled bool
	}{
		{name: "CreateFailure", firstEnabled: true},
		{name: "DisabledFirstAttempt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDebugTurnHarness(t)
			chat := database.Chat{ID: h.chatID}
			var firstDebug *generationDebug
			if tc.firstEnabled {
				h.db.EXPECT().InsertChatDebugRun(gomock.Any(), gomock.Any()).
					Return(database.ChatDebugRun{}, xerrors.New("insert failed")).
					Times(1)
				firstDebug = h.debug
			}

			for _, dbg := range []*generationDebug{firstDebug, h.debug} {
				_, ok := chatdebug.RunFromContext(h.turn.Ensure(h.ctx, chat, dbg))
				require.False(t, ok)
			}
			h.turn.Finalize(h.ctx)
		})
	}
}

func TestRunnerDebugTurnRecordOutcomePrecedence(t *testing.T) {
	t.Parallel()

	turn := newRunnerDebugTurn(testutil.Logger(t))
	for _, step := range []struct {
		record chatdebug.Status
		want   chatdebug.Status
	}{
		{chatdebug.StatusCompleted, chatdebug.StatusCompleted},
		{chatdebug.StatusInterrupted, chatdebug.StatusInterrupted},
		{chatdebug.StatusCompleted, chatdebug.StatusInterrupted},
		{chatdebug.StatusError, chatdebug.StatusError},
	} {
		turn.RecordOutcome(step.record)
		require.True(t, turn.statusSet)
		require.Equal(t, step.want, turn.status)
	}
}

func TestRunnerDebugTurnFinalizeOnce(t *testing.T) {
	t.Parallel()

	h := newDebugTurnHarness(t)
	h.expectRunLifecycle(t, chatdebug.StatusError, false)

	h.turn.Ensure(h.ctx, database.Chat{ID: h.chatID}, h.debug)
	h.turn.RecordOutcome(chatdebug.StatusError)
	h.turn.Finalize(h.ctx)
	h.turn.Finalize(h.ctx)
}

func TestRunnerDebugTurnMCPConnectSummaries(t *testing.T) {
	t.Parallel()

	type connectSummaryPayload struct {
		MCPConnect        []mcpclient.ConnectSummary `json:"mcp_connect"`
		MCPConnectDropped int                        `json:"mcp_connect_dropped"`
	}
	unmarshal := func(t *testing.T, raw []byte) connectSummaryPayload {
		t.Helper()
		var out connectSummaryPayload
		require.NoError(t, json.Unmarshal(raw, &out))
		return out
	}

	t.Run("RecordsAcrossAttempts", func(t *testing.T) {
		t.Parallel()
		h := newDebugTurnHarness(t)
		seededSummary, finalSummary := h.expectRunLifecycle(t, chatdebug.StatusCompleted, true)
		configID := uuid.New()
		chat := database.Chat{ID: h.chatID}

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
		h.turn.RecordMCPConnectSummaries(h.ctx, chat, h.debug, first)
		h.turn.Ensure(h.ctx, chat, h.debug)
		// A later generation step reconnects and reports a degraded
		// outcome for the same server; its action may never reach
		// Ensure, and the outcome must still survive to the finalized
		// summary.
		h.turn.RecordMCPConnectSummaries(h.ctx, chat, h.debug, second)
		h.turn.RecordOutcome(chatdebug.StatusCompleted)
		h.turn.Finalize(h.ctx)

		seeded := unmarshal(t, *seededSummary)
		require.Len(t, seeded.MCPConnect, 1)
		require.Equal(t, mcpclient.ConnectOutcomeConnected, seeded.MCPConnect[0].Outcome)

		summary := unmarshal(t, *finalSummary)
		require.Len(t, summary.MCPConnect, 2)
		require.Equal(t, mcpclient.ConnectOutcomeConnected, summary.MCPConnect[0].Outcome)
		require.Equal(t, mcpclient.ConnectOutcomeTimeout, summary.MCPConnect[1].Outcome)
	})

	t.Run("BoundsEntries", func(t *testing.T) {
		t.Parallel()
		h := newDebugTurnHarness(t)
		seededSummary, finalSummary := h.expectRunLifecycle(t, chatdebug.StatusCompleted, true)
		chat := database.Chat{ID: h.chatID}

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
			h.turn.RecordMCPConnectSummaries(h.ctx, chat, h.debug, batch)
		}

		// The run was created by the first record, so the seed carries
		// only that preparation's outcomes.
		seeded := unmarshal(t, *seededSummary)
		require.Len(t, seeded.MCPConnect, 5)
		require.Zero(t, seeded.MCPConnectDropped)

		// One more preparation still respects the cap and grows the
		// dropped count.
		h.turn.RecordMCPConnectSummaries(h.ctx, chat, h.debug, []mcpclient.ConnectSummary{{
			ConfigID:   uuid.New(),
			Slug:       "server-0",
			Outcome:    mcpclient.ConnectOutcomeTimeout,
			DurationMS: 10000,
		}})
		h.turn.RecordOutcome(chatdebug.StatusCompleted)
		h.turn.Finalize(h.ctx)

		final := unmarshal(t, *finalSummary)
		require.Len(t, final.MCPConnect, maxMCPConnectSummaryEntries)
		require.Equal(t, 26, final.MCPConnectDropped)
		// The newest outcomes win: the oldest five preparations were
		// dropped, so the retained history starts at preparation 5 and
		// ends with the timeout recorded above.
		require.Equal(t, int64(5), final.MCPConnect[0].DurationMS)
		require.Equal(t, mcpclient.ConnectOutcomeTimeout, final.MCPConnect[maxMCPConnectSummaryEntries-1].Outcome)
	})
}
