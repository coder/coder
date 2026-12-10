package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/coderdtest/promhelp"
	"github.com/coder/coder/v2/coderd/database"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func turnSpansByStart(t *testing.T, recorder *tracetest.SpanRecorder) []sdktrace.ReadOnlySpan {
	t.Helper()
	return stageSpansByStart(t, recorder, chatloop.StageChatTurn)
}

func spanStage(span sdktrace.ReadOnlySpan) chatloop.Stage {
	return chatloop.Stage(chattest.SpanStage(span))
}

func stageSpansByStart(t *testing.T, recorder *tracetest.SpanRecorder, stage chatloop.Stage) []sdktrace.ReadOnlySpan {
	t.Helper()
	var spans []sdktrace.ReadOnlySpan
	for _, span := range recorder.Ended() {
		if spanStage(span) == stage {
			spans = append(spans, span)
		}
	}
	slices.SortFunc(spans, func(a, b sdktrace.ReadOnlySpan) int {
		return a.StartTime().Compare(b.StartTime())
	})
	return spans
}

func requireTurnOutcome(t *testing.T, span sdktrace.ReadOnlySpan, want chatloop.TurnOutcome) {
	t.Helper()
	value, ok := spanAttribute(t, span, chatloop.AttrTurnOutcome)
	require.True(t, ok)
	require.Equal(t, want, chatloop.TurnOutcome(value.AsString()))
}

func requireSingleTurn(t *testing.T, recorder *tracetest.SpanRecorder, wantOutcome chatloop.TurnOutcome, wantStatus codes.Code) sdktrace.ReadOnlySpan {
	t.Helper()
	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 1)
	require.Equal(t, wantStatus, turns[0].Status().Code)
	requireTurnOutcome(t, turns[0], wantOutcome)
	return turns[0]
}

func newTurnSpanFixture(t *testing.T) (*chatloop.StageTracer, *tracetest.SpanRecorder, *runnerTurnSpan, database.Chat) {
	t.Helper()
	tracer, recorder := newStageTestTracer(t)
	return tracer, recorder, newRunnerTurnSpan(tracer, false), database.Chat{ID: uuid.New()}
}

func TestRunnerTurnSpanStartsAtTriggerMessage(t *testing.T) {
	t.Parallel()
	_, recorder, turn, chat := newTurnSpanFixture(t)
	triggerAt := time.Now().Add(-2 * time.Second)

	turnCtx, _ := turn.Ensure(t.Context(), uuid.Nil, chat, triggerAt)
	turn.End(nil)

	ended := recorder.Ended()
	require.Len(t, ended, 2)
	acquisition, chatTurn := ended[0], ended[1]
	require.Equal(t, string(chatloop.StageAcquisition), acquisition.Name())
	require.Equal(t, "invoke_agent coder", chatTurn.Name())
	require.Equal(t, triggerAt.UTC(), chatTurn.StartTime().UTC())
	require.Equal(t, triggerAt.UTC(), acquisition.StartTime().UTC())
	require.False(t, acquisition.StartTime().Before(chatTurn.StartTime()))
	require.False(t, acquisition.EndTime().After(chatTurn.EndTime()))
	require.Equal(t, chatTurn.SpanContext().SpanID(), acquisition.Parent().SpanID())
	require.Equal(t, chatTurn.SpanContext().TraceID(), trace.SpanContextFromContext(turnCtx).TraceID())
}

func TestRunnerTurnSpanCarriesChatIdentity(t *testing.T) {
	t.Parallel()
	tracer, recorder, turn, chat := newTurnSpanFixture(t)
	chat.ParentChatID = uuid.NullUUID{UUID: uuid.New(), Valid: true}

	turnCtx, _ := turn.Ensure(t.Context(), uuid.Nil, chat, time.Now().Add(-time.Second))
	_, step := tracer.Start(turnCtx, chatloop.StageGenerationStep)
	step.End(nil)
	start := time.Now().Add(-500 * time.Millisecond)
	tracer.Record(turnCtx, chatloop.StageCommit, chatloop.StageModel{}, start, time.Now(), nil)
	turn.End(nil)

	ended := recorder.Ended()
	require.Len(t, ended, 4)
	for _, span := range ended {
		require.Contains(t, span.Attributes(),
			attribute.String(chatloop.AttrChatKind, string(chatloop.ChatKindSubagent)), span.Name())
	}
}

func TestRunnerTurnSpanRecordsProvider(t *testing.T) {
	t.Parallel()
	_, recorder, turn, chat := newTurnSpanFixture(t)

	_, token := turn.Ensure(t.Context(), uuid.Nil, chat, time.Time{})
	turn.SetProvider(token, chatloop.StageModel{ProviderType: "bedrock"})
	turn.End(nil)

	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 1)
	require.Contains(t, turns[0].Attributes(), attribute.String("gen_ai.provider.name", "aws.bedrock"))
}

func TestRunnerTurnSpanEnsureReusesTurnForSameTrigger(t *testing.T) {
	t.Parallel()
	_, recorder, turn, chat := newTurnSpanFixture(t)

	trigger := time.Now().Add(-time.Minute)
	_, first := turn.Ensure(t.Context(), uuid.Nil, chat, trigger)
	_, again := turn.Ensure(t.Context(), uuid.Nil, chat, trigger)
	require.Equal(t, first, again)
	require.Empty(t, turnSpansByStart(t, recorder))
	turn.End(nil)
	require.Len(t, turnSpansByStart(t, recorder), 1)
	require.Len(t, stageSpansByStart(t, recorder, chatloop.StageAcquisition), 1)
}

func TestRunnerTurnSpanRotatesOnNewerTrigger(t *testing.T) {
	t.Parallel()
	_, recorder, turn, chat := newTurnSpanFixture(t)

	firstTrigger := time.Now().Add(-time.Minute)
	_, first := turn.Ensure(t.Context(), uuid.Nil, chat, firstTrigger)
	// The newer prompt's Ensure runs before the stale task invalidates.
	secondTrigger := time.Now().Add(-10 * time.Second)
	_, second := turn.Ensure(t.Context(), uuid.Nil, chat, secondTrigger)
	require.NotEqual(t, first, second)
	turn.Invalidate(first, chatloop.TurnOutcomeInterrupted, xerrors.New("canceled"))
	_, again := turn.Ensure(t.Context(), uuid.Nil, chat, firstTrigger)
	require.Equal(t, second, again)
	turn.Complete(second)
	turn.Settle(second)

	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 2)
	requireTurnOutcome(t, turns[0], chatloop.TurnOutcomeAbandoned)
	require.Equal(t, codes.Unset, turns[0].Status().Code)
	require.Equal(t, secondTrigger.UTC(), turns[1].StartTime().UTC())
	requireTurnOutcome(t, turns[1], chatloop.TurnOutcomeCompleted)

	acquisitions := stageSpansByStart(t, recorder, chatloop.StageAcquisition)
	require.Len(t, acquisitions, 2)
	require.Equal(t, secondTrigger.UTC(), acquisitions[1].StartTime().UTC())
	require.Equal(t, turns[1].SpanContext().SpanID(), acquisitions[1].Parent().SpanID())
}

func TestRunnerTurnSpanClampsStaleAnchor(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	clock := quartz.NewMock(t)
	tracer, recorder, registry := newStageMetricsTracer(t, chatloop.WithClock(clock))
	turn := newRunnerTurnSpan(tracer, false)
	chat := database.Chat{ID: uuid.New()}
	staleAnchors := func() float64 {
		return anomalyCount(t, registry, chatloop.StageAnomalyStaleAnchor)
	}

	firstTrigger := clock.Now().Add(-time.Minute)
	_, first := turn.Ensure(ctx, uuid.Nil, chat, firstTrigger)
	turn.Invalidate(first, chatloop.TurnOutcomeError, xerrors.New("provider refused"))
	turn.Settle(first)
	require.Zero(t, staleAnchors())

	// Reopening for the same trigger counts as a stale anchor.
	clock.Advance(time.Second).MustWait(ctx)
	reopenedAt := clock.Now()
	_, reopened := turn.Ensure(ctx, uuid.Nil, chat, firstTrigger)
	require.NotEqual(t, first, reopened)
	require.Equal(t, float64(1), staleAnchors())
	turn.Complete(reopened)
	turn.Settle(reopened)

	clock.Advance(time.Second).MustWait(ctx)
	olderAt := clock.Now()
	_, older := turn.Ensure(ctx, uuid.Nil, chat, firstTrigger.Add(-30*time.Second))
	require.NotEqual(t, reopened, older)
	require.Equal(t, float64(2), staleAnchors())
	turn.Complete(older)
	turn.Settle(older)

	thirdTrigger := olderAt.Add(time.Millisecond)
	clock.Advance(time.Second).MustWait(ctx)
	_, third := turn.Ensure(ctx, uuid.Nil, chat, thirdTrigger)
	require.NotEqual(t, older, third)
	require.Equal(t, float64(2), staleAnchors())
	turn.End(nil)

	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 4)
	require.Equal(t, firstTrigger.UTC(), turns[0].StartTime().UTC())
	require.Equal(t, reopenedAt.UTC(), turns[1].StartTime().UTC())
	require.Equal(t, olderAt.UTC(), turns[2].StartTime().UTC())
	require.Equal(t, thirdTrigger.UTC(), turns[3].StartTime().UTC())

	acquisitions := stageSpansByStart(t, recorder, chatloop.StageAcquisition)
	require.Len(t, acquisitions, 2)
	require.Equal(t, turns[0].SpanContext().SpanID(), acquisitions[0].Parent().SpanID())
	require.Equal(t, turns[3].SpanContext().SpanID(), acquisitions[1].Parent().SpanID())
}

func TestRunnerTurnSpanKeepsAnchorBeforePreviousClose(t *testing.T) {
	t.Parallel()
	tracer, recorder, registry := newStageMetricsTracer(t)
	turn := newRunnerTurnSpan(tracer, false)
	chat := database.Chat{ID: uuid.New()}

	firstTrigger := time.Now().Add(-time.Minute)
	_, first := turn.Ensure(t.Context(), uuid.Nil, chat, firstTrigger)
	secondTrigger := time.Now().Add(-10 * time.Second)
	turn.Complete(first)
	turn.Settle(first)

	_, second := turn.Ensure(t.Context(), uuid.Nil, chat, secondTrigger)
	require.NotEqual(t, first, second)
	turn.End(nil)

	require.Zero(t, anomalyCount(t, registry, chatloop.StageAnomalyStaleAnchor))
	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 2)
	require.Equal(t, secondTrigger.UTC(), turns[1].StartTime().UTC())

	acquisitions := stageSpansByStart(t, recorder, chatloop.StageAcquisition)
	require.Len(t, acquisitions, 2)
	require.Equal(t, secondTrigger.UTC(), acquisitions[1].StartTime().UTC())
	require.Equal(t, turns[1].SpanContext().SpanID(), acquisitions[1].Parent().SpanID())
}

func TestRunnerTurnSpanTakenOverAnchorsAtNow(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	clock := quartz.NewMock(t)
	tracer, recorder, registry := newStageMetricsTracer(t, chatloop.WithClock(clock))
	turn := newRunnerTurnSpan(tracer, true)
	chat := database.Chat{ID: uuid.New()}

	// The previous owner already ran part of this turn.
	staleTrigger := clock.Now().Add(-time.Minute)
	takenOverAt := clock.Now()
	_, first := turn.Ensure(ctx, uuid.Nil, chat, staleTrigger)
	_, again := turn.Ensure(ctx, uuid.Nil, chat, staleTrigger)
	require.Equal(t, first, again)
	turn.Complete(first)
	turn.Settle(first)

	nextTrigger := takenOverAt.Add(time.Millisecond)
	clock.Advance(time.Second).MustWait(ctx)
	_, second := turn.Ensure(ctx, uuid.Nil, chat, nextTrigger)
	require.NotEqual(t, first, second)
	turn.End(nil)

	require.Zero(t, anomalyCount(t, registry, chatloop.StageAnomalyStaleAnchor))
	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 2)
	require.Equal(t, takenOverAt.UTC(), turns[0].StartTime().UTC())
	require.Equal(t, nextTrigger.UTC(), turns[1].StartTime().UTC())
	acquisitions := stageSpansByStart(t, recorder, chatloop.StageAcquisition)
	require.Len(t, acquisitions, 1)
	require.Equal(t, turns[1].SpanContext().SpanID(), acquisitions[0].Parent().SpanID())
}

func TestRunnerTurnSpanZeroTriggerRecordsNoAcquisition(t *testing.T) {
	t.Parallel()
	tracer, recorder, registry := newStageMetricsTracer(t)
	turn := newRunnerTurnSpan(tracer, false)

	_, token := turn.Ensure(t.Context(), uuid.Nil, database.Chat{ID: uuid.New()}, time.Time{})
	turn.Complete(token)
	turn.Settle(token)

	require.Len(t, turnSpansByStart(t, recorder), 1)
	require.Empty(t, stageSpansByStart(t, recorder, chatloop.StageAcquisition))
	require.Zero(t, anomalyCount(t, registry, chatloop.StageAnomalyInvertedWindow))
}

func TestRunnerTurnSpanEnsureClosesUnsettledTurn(t *testing.T) {
	t.Parallel()

	failure := xerrors.New("provider refused")
	for _, tt := range []struct {
		name        string
		close       func(*runnerTurnSpan, turnToken)
		wantOutcome chatloop.TurnOutcome
		wantStatus  codes.Code
	}{
		{
			name:        "Completed",
			close:       func(turn *runnerTurnSpan, token turnToken) { turn.Complete(token) },
			wantOutcome: chatloop.TurnOutcomeCompleted,
			wantStatus:  codes.Unset,
		},
		{
			name: "Invalidated",
			close: func(turn *runnerTurnSpan, token turnToken) {
				turn.Invalidate(token, chatloop.TurnOutcomeError, failure)
			},
			wantOutcome: chatloop.TurnOutcomeError,
			wantStatus:  codes.Error,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, recorder, turn, chat := newTurnSpanFixture(t)

			trigger := time.Now().Add(-time.Minute)
			_, first := turn.Ensure(t.Context(), uuid.Nil, chat, trigger)
			tt.close(turn, first)
			_, second := turn.Ensure(t.Context(), uuid.Nil, chat, trigger)
			require.NotEqual(t, first, second)
			turn.Complete(second)
			turn.Settle(second)

			turns := turnSpansByStart(t, recorder)
			require.Len(t, turns, 2)
			require.Equal(t, tt.wantStatus, turns[0].Status().Code)
			requireTurnOutcome(t, turns[0], tt.wantOutcome)
			requireTurnOutcome(t, turns[1], chatloop.TurnOutcomeCompleted)
		})
	}
}

func TestTurnTriggerTime(t *testing.T) {
	t.Parallel()
	promptAt := time.Now().Add(-time.Minute)
	prompt := database.ChatMessage{Role: database.ChatMessageRoleUser, CreatedAt: promptAt}
	toolResult := func(t *testing.T, toolName string, createdAt time.Time) database.ChatMessage {
		t.Helper()
		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{
			codersdk.ChatMessageToolResult("call-"+toolName, toolName, json.RawMessage(`"ok"`), false, false),
		})
		require.NoError(t, err)
		return database.ChatMessage{
			Role:           database.ChatMessageRoleTool,
			Content:        content,
			ContentVersion: chatprompt.CurrentContentVersion,
			CreatedAt:      createdAt,
		}
	}
	dynamicChat := database.Chat{DynamicTools: pqtype.NullRawMessage{
		RawMessage: json.RawMessage(`[{"name":"approve"}]`),
		Valid:      true,
	}}
	compactionLater := promptAt.Add(30 * time.Second)
	compactionOnly := time.Now()
	toolAfter := promptAt.Add(time.Minute)

	for _, tc := range []struct {
		name     string
		chat     database.Chat
		messages []database.ChatMessage
		want     time.Time
	}{
		{name: "PromptOnly", messages: []database.ChatMessage{prompt}, want: promptAt},
		{
			name:     "CompactionLater",
			chat:     database.Chat{CompactionRequestedAt: sql.NullTime{Time: compactionLater, Valid: true}},
			messages: []database.ChatMessage{prompt},
			want:     compactionLater,
		},
		{
			name:     "CompactionEarlier",
			chat:     database.Chat{CompactionRequestedAt: sql.NullTime{Time: promptAt.Add(-30 * time.Second), Valid: true}},
			messages: []database.ChatMessage{prompt},
			want:     promptAt,
		},
		{
			name: "CompactionWithoutPrompt",
			chat: database.Chat{CompactionRequestedAt: sql.NullTime{Time: compactionOnly, Valid: true}},
			want: compactionOnly,
		},
		{name: "Neither"},
		{
			name:     "DynamicToolResultAfterPrompt",
			chat:     dynamicChat,
			messages: []database.ChatMessage{prompt, toolResult(t, "approve", toolAfter)},
			want:     toolAfter,
		},
		{
			name:     "LocalToolResultAfterPrompt",
			chat:     dynamicChat,
			messages: []database.ChatMessage{prompt, toolResult(t, "read_file", toolAfter)},
			want:     promptAt,
		},
		{
			name:     "DynamicToolResultBeforePrompt",
			chat:     dynamicChat,
			messages: []database.ChatMessage{toolResult(t, "approve", promptAt.Add(-time.Minute)), prompt},
			want:     promptAt,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, turnTriggerTime(tc.chat, tc.messages))
		})
	}
}

func TestRunnerTurnSpanOutcome(t *testing.T) {
	t.Parallel()

	providerErr := xerrors.New("provider refused")
	for _, tc := range []struct {
		name        string
		run         func(t *testing.T, turn *runnerTurnSpan, recorder *tracetest.SpanRecorder, token turnToken)
		wantOutcome chatloop.TurnOutcome
		wantStatus  codes.Code
		wantDesc    string
	}{
		{
			name: "InvalidateAfterCompleteIgnored",
			run: func(_ *testing.T, turn *runnerTurnSpan, _ *tracetest.SpanRecorder, token turnToken) {
				turn.Complete(token)
				turn.Invalidate(token, chatloop.TurnOutcomeError, xerrors.New("publish watch"))
				turn.Settle(token)
			},
			wantOutcome: chatloop.TurnOutcomeCompleted,
			wantStatus:  codes.Unset,
		},
		{
			name: "Error",
			run: func(_ *testing.T, turn *runnerTurnSpan, _ *tracetest.SpanRecorder, token turnToken) {
				turn.Invalidate(token, chatloop.TurnOutcomeError, providerErr)
				turn.Invalidate(token, chatloop.TurnOutcomeInterrupted, xerrors.New("later"))
				turn.End(nil)
			},
			wantOutcome: chatloop.TurnOutcomeError,
			wantStatus:  codes.Error,
			wantDesc:    providerErr.Error(),
		},
		{
			name: "SettleClosesInvalidatedTurn",
			run: func(t *testing.T, turn *runnerTurnSpan, recorder *tracetest.SpanRecorder, token turnToken) {
				turn.Invalidate(token, chatloop.TurnOutcomeError, providerErr)
				turn.Settle(token)
				require.Len(t, turnSpansByStart(t, recorder), 1)
				turn.End(nil)
			},
			wantOutcome: chatloop.TurnOutcomeError,
			wantStatus:  codes.Error,
		},
		{
			name: "SettleLeavesRunningTurnOpen",
			run: func(t *testing.T, turn *runnerTurnSpan, recorder *tracetest.SpanRecorder, token turnToken) {
				turn.Settle(token)
				require.Empty(t, turnSpansByStart(t, recorder))
				turn.End(nil)
			},
			wantOutcome: chatloop.TurnOutcomeAbandoned,
			wantStatus:  codes.Unset,
		},
		{
			name: "ErrorThenSettled",
			run: func(_ *testing.T, turn *runnerTurnSpan, _ *tracetest.SpanRecorder, token turnToken) {
				turn.Invalidate(token, chatloop.TurnOutcomeError, providerErr)
				turn.Complete(token)
				turn.Settle(token)
			},
			wantOutcome: chatloop.TurnOutcomeError,
			wantStatus:  codes.Error,
		},
		{
			name: "StaleTokenIgnored",
			run: func(_ *testing.T, turn *runnerTurnSpan, _ *tracetest.SpanRecorder, token turnToken) {
				turn.Invalidate(token+1, chatloop.TurnOutcomeError, xerrors.New("not this turn"))
				turn.Complete(token)
				turn.End(nil)
			},
			wantOutcome: chatloop.TurnOutcomeCompleted,
			wantStatus:  codes.Unset,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, recorder, turn, chat := newTurnSpanFixture(t)
			_, token := turn.Ensure(t.Context(), uuid.Nil, chat, time.Now())
			tc.run(t, turn, recorder, token)

			span := requireSingleTurn(t, recorder, tc.wantOutcome, tc.wantStatus)
			if tc.wantDesc != "" {
				require.Equal(t, tc.wantDesc, span.Status().Description)
			}
		})
	}

	t.Run("StaleTokenCannotCloseReplacement", func(t *testing.T) {
		t.Parallel()
		_, recorder, turn, chat := newTurnSpanFixture(t)
		_, first := turn.Ensure(t.Context(), uuid.Nil, chat, time.Now().Add(-time.Minute))
		_, second := turn.Ensure(t.Context(), uuid.Nil, chat, time.Now().Add(-time.Second))
		require.NotEqual(t, first, second)
		turn.Complete(first)
		turn.Settle(first)
		require.Len(t, turnSpansByStart(t, recorder), 1)
		require.Equal(t, second, turn.OpenToken(t.Context()))

		turn.End(nil)
		turns := turnSpansByStart(t, recorder)
		require.Len(t, turns, 2)
		requireTurnOutcome(t, turns[1], chatloop.TurnOutcomeAbandoned)
	})
}

func TestRunnerTurnSpanCanceledEnsure(t *testing.T) {
	t.Parallel()
	_, recorder, turn, chat := newTurnSpanFixture(t)
	firstTrigger := time.Now().Add(-time.Minute)
	secondTrigger := time.Now().Add(-10 * time.Second)

	_, first := turn.Ensure(t.Context(), uuid.Nil, chat, firstTrigger)
	_, second := turn.Ensure(t.Context(), uuid.Nil, chat, secondTrigger)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	canceledCtx, stale := turn.Ensure(canceled, uuid.Nil, chat, firstTrigger)
	require.Zero(t, stale)
	require.False(t, trace.SpanContextFromContext(canceledCtx).IsValid())
	turn.Invalidate(stale, chatloop.TurnOutcomeError, xerrors.New("canceled"))
	turn.Settle(stale)
	require.Equal(t, second, turn.OpenToken(t.Context()))

	_, again := turn.Ensure(t.Context(), uuid.Nil, chat, secondTrigger)
	require.Equal(t, second, again)
	turn.Complete(again)
	turn.Settle(again)

	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 2)
	require.NotEqual(t, first, second)
	for i, want := range []chatloop.TurnOutcome{chatloop.TurnOutcomeAbandoned, chatloop.TurnOutcomeCompleted} {
		requireTurnOutcome(t, turns[i], want)
		require.Equal(t, codes.Unset, turns[i].Status().Code)
	}
}

func TestRunnerTurnSpanCanceledOpenToken(t *testing.T) {
	t.Parallel()
	_, recorder, turn, chat := newTurnSpanFixture(t)

	turn.Ensure(t.Context(), uuid.Nil, chat, time.Now().Add(-time.Minute))
	interruptCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, edited := turn.Ensure(t.Context(), uuid.Nil, chat, time.Now().Add(-time.Second))
	stopped := turn.OpenToken(interruptCtx)
	require.Zero(t, stopped)
	turn.Invalidate(stopped, chatloop.TurnOutcomeInterrupted, nil)
	turn.Complete(edited)
	turn.Settle(edited)

	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 2)
	for i, want := range []chatloop.TurnOutcome{chatloop.TurnOutcomeAbandoned, chatloop.TurnOutcomeCompleted} {
		requireTurnOutcome(t, turns[i], want)
	}
}

func TestRunnerTurnSpanObservesOnlyCompletedTurns(t *testing.T) {
	t.Parallel()
	tracer, recorder, registry := newStageMetricsTracer(t)
	turn := newRunnerTurnSpan(tracer, false)
	chat := database.Chat{ID: uuid.New()}
	base := time.Now().Add(-time.Hour)

	_, token := turn.Ensure(t.Context(), uuid.Nil, chat, base)
	turn.Complete(token)
	turn.Settle(token)
	for i, outcome := range []chatloop.TurnOutcome{chatloop.TurnOutcomeInterrupted, chatloop.TurnOutcomeError} {
		_, token = turn.Ensure(t.Context(), uuid.Nil, chat, base.Add(time.Duration(i+1)*time.Minute))
		turn.Invalidate(token, outcome, xerrors.New(string(outcome)))
		turn.Settle(token)
	}
	turn.Ensure(t.Context(), uuid.Nil, chat, base.Add(10*time.Minute))
	turn.End(nil)

	require.Len(t, turnSpansByStart(t, recorder), 4)
	require.Equal(t, uint64(1), stageObservationCount(t, registry, chatloop.StageChatTurn))
	for _, outcome := range []chatloop.TurnOutcome{
		chatloop.TurnOutcomeCompleted,
		chatloop.TurnOutcomeInterrupted,
		chatloop.TurnOutcomeError,
		chatloop.TurnOutcomeAbandoned,
	} {
		require.Equal(t, 1.0, turnOutcomeCount(t, registry, chatloop.ChatKindRoot, outcome), outcome)
	}
}

func TestRunnerTurnSpanCountsSubagentOutcomes(t *testing.T) {
	t.Parallel()
	tracer, _, registry := newStageMetricsTracer(t)
	turn := newRunnerTurnSpan(tracer, false)
	chat := database.Chat{ID: uuid.New(), ParentChatID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}

	_, token := turn.Ensure(t.Context(), uuid.Nil, chat, time.Now())
	turn.Complete(token)
	turn.Settle(token)

	require.Equal(t, 1.0, turnOutcomeCount(t, registry, chatloop.ChatKindSubagent, chatloop.TurnOutcomeCompleted))
	require.Zero(t, turnOutcomeCount(t, registry, chatloop.ChatKindRoot, chatloop.TurnOutcomeCompleted))
}

func turnOutcomeCount(t *testing.T, registry *prometheus.Registry, chatKind chatloop.ChatKind, outcome chatloop.TurnOutcome) float64 {
	t.Helper()
	return promhelp.MetricValue(t, registry, "coderd_chatd_turn_outcomes_total", prometheus.Labels{
		"chat_kind": string(chatKind),
		"outcome":   string(outcome),
	}).GetCounter().GetValue()
}

func TestRunnerTurnSpanSupersededTurnWaitsForHolder(t *testing.T) {
	t.Parallel()

	failure := xerrors.New("provider refused")
	for _, tt := range []struct {
		name        string
		mark        func(*runnerTurnSpan, turnToken)
		wantOutcome chatloop.TurnOutcome
		wantStatus  codes.Code
	}{
		{
			name:        "Completed",
			mark:        func(turn *runnerTurnSpan, token turnToken) { turn.Complete(token) },
			wantOutcome: chatloop.TurnOutcomeCompleted,
			wantStatus:  codes.Unset,
		},
		{
			name: "Error",
			mark: func(turn *runnerTurnSpan, token turnToken) {
				turn.Invalidate(token, chatloop.TurnOutcomeError, failure)
			},
			wantOutcome: chatloop.TurnOutcomeError,
			wantStatus:  codes.Error,
		},
		{
			name:        "Unmarked",
			mark:        func(*runnerTurnSpan, turnToken) {},
			wantOutcome: chatloop.TurnOutcomeAbandoned,
			wantStatus:  codes.Unset,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			clock := quartz.NewMock(t)
			tracer, recorder, _ := newStageMetricsTracer(t, chatloop.WithClock(clock))
			turn := newRunnerTurnSpan(tracer, false)
			chat := database.Chat{ID: uuid.New()}
			finishing, promoted := uuid.New(), uuid.New()

			_, first := turn.Ensure(ctx, finishing, chat, clock.Now().Add(-time.Minute))
			clock.Advance(time.Second).MustWait(ctx)
			supersededAt := clock.Now()
			_, second := turn.Ensure(ctx, promoted, chat, clock.Now().Add(-time.Millisecond))
			require.NotEqual(t, first, second)
			require.Equal(t, second, turn.OpenToken(ctx))
			require.Empty(t, turnSpansByStart(t, recorder))

			tt.mark(turn, first)
			clock.Advance(time.Second).MustWait(ctx)
			turn.Release(finishing)

			span := requireSingleTurn(t, recorder, tt.wantOutcome, tt.wantStatus)
			require.Equal(t, supersededAt.UTC(), span.EndTime().UTC())

			turn.Invalidate(first, chatloop.TurnOutcomeError, failure)
			turn.Settle(first)
			require.Len(t, turnSpansByStart(t, recorder), 1)
		})
	}
}

func TestRunnerTurnSpanSettleWaitsForHolders(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	clock := quartz.NewMock(t)
	tracer, recorder, _ := newStageMetricsTracer(t, chatloop.WithClock(clock))
	turn := newRunnerTurnSpan(tracer, false)
	chat := database.Chat{ID: uuid.New()}
	firstStep, secondStep := uuid.New(), uuid.New()
	trigger := clock.Now().Add(-time.Minute)

	_, token := turn.Ensure(ctx, firstStep, chat, trigger)
	_, joined := turn.Ensure(ctx, secondStep, chat, trigger)
	require.Equal(t, token, joined)
	turn.Invalidate(token, chatloop.TurnOutcomeInterrupted, nil)
	clock.Advance(time.Second).MustWait(ctx)
	settledAt := clock.Now()
	turn.Settle(token)
	require.Zero(t, turn.OpenToken(ctx))

	clock.Advance(time.Second).MustWait(ctx)
	turn.Release(secondStep)
	require.Empty(t, turnSpansByStart(t, recorder))
	turn.Release(firstStep)

	span := requireSingleTurn(t, recorder, chatloop.TurnOutcomeInterrupted, codes.Unset)
	require.Equal(t, settledAt.UTC(), span.EndTime().UTC())
}

func TestRunnerTurnSpanReleasedTurnEmitsOnClose(t *testing.T) {
	t.Parallel()
	_, recorder, turn, chat := newTurnSpanFixture(t)
	task := uuid.New()

	_, token := turn.Ensure(t.Context(), task, chat, time.Now())
	turn.Release(task)
	turn.Release(uuid.New())
	require.Empty(t, turnSpansByStart(t, recorder))
	turn.Complete(token)
	turn.Settle(token)
	require.Len(t, turnSpansByStart(t, recorder), 1)
}

func TestRunnerTurnSpanEndEmitsHeldTurns(t *testing.T) {
	t.Parallel()
	_, recorder, turn, chat := newTurnSpanFixture(t)
	stale, current := uuid.New(), uuid.New()

	_, first := turn.Ensure(t.Context(), stale, chat, time.Now().Add(-time.Minute))
	turn.Ensure(t.Context(), current, chat, time.Now().Add(-time.Second))
	turn.Complete(first)
	turn.End(nil)

	turns := turnSpansByStart(t, recorder)
	require.Len(t, turns, 2)
	for i, want := range []chatloop.TurnOutcome{chatloop.TurnOutcomeCompleted, chatloop.TurnOutcomeAbandoned} {
		requireTurnOutcome(t, turns[i], want)
	}

	turn.Release(stale)
	turn.Release(current)
	_, token := turn.Ensure(t.Context(), uuid.New(), chat, time.Now())
	require.Zero(t, token)
	require.Len(t, turnSpansByStart(t, recorder), 2)
}

func stageObservationCount(t *testing.T, registry *prometheus.Registry, stage chatloop.Stage) uint64 {
	t.Helper()
	families, err := registry.Gather()
	require.NoError(t, err)
	var count uint64
	for _, family := range families {
		if family.GetName() != "coderd_chatd_stage_duration_seconds" {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "stage" && label.GetValue() == string(stage) {
					count += metric.GetHistogram().GetSampleCount()
				}
			}
		}
	}
	return count
}

type taskTurnHarness struct {
	f        *workerTestFixture
	chat     database.Chat
	acquired database.Chat
	workerID uuid.UUID
	runnerID uuid.UUID
	starter  *taskStarter
	recorder *tracetest.SpanRecorder
	turn     *runnerTurnSpan
}

func newTaskTurnHarness(t *testing.T) *taskTurnHarness {
	t.Helper()
	f := newWorkerTestFixture(t)
	chat := f.createRunningChat(t)
	workerID, runnerID := uuid.New(), uuid.New()
	acquired := acquireChat(t, f, chat.ID, workerID, runnerID)
	tracer, recorder := newStageTestTracer(t)
	return &taskTurnHarness{
		f:        f,
		chat:     chat,
		acquired: acquired,
		workerID: workerID,
		runnerID: runnerID,
		starter:  newTestTaskStarter(t, f, newTaskSideEffectRecorder()),
		recorder: recorder,
		turn:     newRunnerTurnSpan(tracer, false),
	}
}

func (h *taskTurnHarness) taskInput(chat database.Chat, status database.ChatStatus, token turnToken) chatWorkerTaskStartInput {
	return chatWorkerTaskStartInput{
		ChatID:            h.chat.ID,
		WorkerID:          h.workerID,
		RunnerID:          h.runnerID,
		HistoryVersion:    chat.HistoryVersion,
		GenerationAttempt: chat.GenerationAttempt,
		Status:            status,
		TurnSpan:          h.turn,
		TurnToken:         token,
	}
}

// TestFinishGenerationErrorOutcomeSurvivesCommitCancel cancels the task
// context as soon as the finishing commit publishes.
func TestFinishGenerationErrorOutcomeSurvivesCommitCancel(t *testing.T) {
	t.Parallel()
	h := newTaskTurnHarness(t)

	taskCtx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitLong))
	defer cancel()
	h.f.pubsub.mu.Lock()
	h.f.pubsub.onPublish = func(channel string) {
		if channel == coderdpubsub.ChatStateUpdateChannel(h.chat.ID) {
			cancel()
		}
	}
	h.f.pubsub.mu.Unlock()

	_, token := h.turn.Ensure(taskCtx, uuid.Nil, h.acquired, h.acquired.CreatedAt)
	machine := chatstate.NewChatMachine(h.f.db, h.f.pubsub, h.chat.ID)
	// Post-commit side effects fail on the canceled context.
	_ = h.starter.finishGenerationError(taskCtx, machine, h.taskInput(h.acquired, database.ChatStatusRunning, token), xerrors.New("provider refused"), generationAttemptNotRequired)
	require.ErrorIs(t, taskCtx.Err(), context.Canceled)
	latest, err := h.f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), h.chat.ID)
	require.NoError(t, err)
	require.Equal(t, database.ChatStatusError, latest.Status)
	h.turn.Settle(token)

	turns := turnSpansByStart(t, h.recorder)
	require.Len(t, turns, 1)
	requireTurnOutcome(t, turns[0], chatloop.TurnOutcomeError)
}

func TestInterruptTaskTurnSpan(t *testing.T) {
	t.Parallel()

	// InterruptsOpenTurn uses an open but unheld turn, as between two generation steps.
	t.Run("InterruptsOpenTurn", func(t *testing.T) {
		t.Parallel()
		h := newTaskTurnHarness(t)
		_, token := h.turn.Ensure(t.Context(), uuid.Nil, h.acquired, h.acquired.CreatedAt)
		require.NotZero(t, token)

		interrupting := interruptChat(t, h.f, h.chat.ID)
		require.Equal(t, database.ChatStatusInterrupting, interrupting.Status)
		require.NoError(t, h.starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), h.taskInput(interrupting, database.ChatStatusInterrupting, 0)))

		requireSingleTurn(t, h.recorder, chatloop.TurnOutcomeInterrupted, codes.Unset)
		require.Zero(t, h.turn.OpenToken(t.Context()))
	})

	// MarksTurnBeforeCommit opens a promoted prompt's turn while FinishInterruption publishes.
	t.Run("MarksTurnBeforeCommit", func(t *testing.T) {
		t.Parallel()
		h := newTaskTurnHarness(t)
		_, token := h.turn.Ensure(t.Context(), uuid.Nil, h.acquired, h.acquired.CreatedAt)
		require.NotZero(t, token)

		interrupting := interruptChat(t, h.f, h.chat.ID)
		var promoted turnToken
		h.f.pubsub.mu.Lock()
		h.f.pubsub.onPublish = func(channel string) {
			if channel == coderdpubsub.ChatStateUpdateChannel(h.chat.ID) && promoted == 0 {
				_, promoted = h.turn.Ensure(t.Context(), uuid.Nil, h.acquired, h.acquired.CreatedAt.Add(time.Minute))
			}
		}
		h.f.pubsub.mu.Unlock()
		require.NoError(t, h.starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), h.taskInput(interrupting, database.ChatStatusInterrupting, 0)))
		require.NotZero(t, promoted)
		require.NotEqual(t, token, promoted)

		requireSingleTurn(t, h.recorder, chatloop.TurnOutcomeInterrupted, codes.Unset)
		require.Equal(t, promoted, h.turn.OpenToken(t.Context()))
	})
}
