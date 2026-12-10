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
	slices.SortFunc(spans, func(a, b sdktrace.ReadOnlySpan) int { return a.StartTime().Compare(b.StartTime()) })
	return spans
}

func spanTurnOutcome(t *testing.T, span sdktrace.ReadOnlySpan) chatloop.TurnOutcome {
	t.Helper()
	v, ok := spanAttribute(t, span, chatloop.AttrTurnOutcome)
	require.True(t, ok)
	return chatloop.TurnOutcome(v.AsString())
}

func turnOutcomeCount(t *testing.T, registry *prometheus.Registry, kind chatloop.ChatKind, outcome chatloop.TurnOutcome) float64 {
	t.Helper()
	return promhelp.MetricValue(t, registry, "coderd_chatd_turn_outcomes_total", prometheus.Labels{
		"chat_kind": string(kind), "outcome": string(outcome),
	}).GetCounter().GetValue()
}

func stageObservationCount(t *testing.T, registry *prometheus.Registry, stage chatloop.Stage) uint64 {
	t.Helper()
	families, err := registry.Gather()
	require.NoError(t, err)
	var count uint64
	for _, f := range families {
		if f.GetName() != "coderd_chatd_stage_duration_seconds" {
			continue
		}
		for _, m := range f.GetMetric() {
			for _, l := range m.GetLabel() {
				if l.GetName() == "stage" && l.GetValue() == string(stage) {
					count += m.GetHistogram().GetSampleCount()
				}
			}
		}
	}
	return count
}

func TestRunnerTurnSpanBasicsAndAnchors(t *testing.T) {
	t.Parallel()

	t.Run("TriggerIdentityProviderAndReuse", func(t *testing.T) {
		t.Parallel()
		tracer, rec := newStageTestTracer(t)
		turn := newRunnerTurnSpan(tracer, false)
		chat := database.Chat{ID: uuid.New(), ParentChatID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}
		triggerAt := time.Now().Add(-2 * time.Second)

		turnCtx, tok := turn.Ensure(t.Context(), uuid.Nil, chat, triggerAt)
		_, same := turn.Ensure(t.Context(), uuid.Nil, chat, triggerAt)
		require.Equal(t, tok, same)
		require.Empty(t, turnSpansByStart(t, rec))
		turn.SetProvider(tok, chatloop.StageModel{ProviderType: "bedrock"})
		_, step := tracer.Start(turnCtx, chatloop.StageGenerationStep)
		step.End(nil)
		tracer.Record(turnCtx, chatloop.StageCommit, chatloop.StageModel{}, time.Now().Add(-500*time.Millisecond), time.Now(), nil)
		turn.End(nil)

		ended := rec.Ended()
		require.Len(t, ended, 4)
		for _, sp := range ended {
			require.Contains(t, sp.Attributes(), attribute.String(chatloop.AttrChatKind, string(chatloop.ChatKindSubagent)))
		}
		acq, ct := stageSpansByStart(t, rec, chatloop.StageAcquisition)[0], turnSpansByStart(t, rec)[0]
		require.Equal(t, "invoke_agent coder", ct.Name())
		require.Equal(t, triggerAt.UTC(), ct.StartTime().UTC())
		require.Equal(t, triggerAt.UTC(), acq.StartTime().UTC())
		require.Equal(t, ct.SpanContext().SpanID(), acq.Parent().SpanID())
		require.Equal(t, ct.SpanContext().TraceID(), trace.SpanContextFromContext(turnCtx).TraceID())
		require.Contains(t, ct.Attributes(), attribute.String("gen_ai.provider.name", "aws.bedrock"))
	})

	t.Run("RotatesOnNewerTriggerAndClampsStaleAnchor", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		clock := quartz.NewMock(t)
		tracer, rec, reg := newStageMetricsTracer(t, chatloop.WithClock(clock))
		turn := newRunnerTurnSpan(tracer, false)
		chat := database.Chat{ID: uuid.New()}
		stale := func() float64 { return anomalyCount(t, reg, chatloop.StageAnomalyStaleAnchor) }

		t1 := clock.Now().Add(-time.Minute)
		_, first := turn.Ensure(ctx, uuid.Nil, chat, t1)
		t2 := clock.Now().Add(-10 * time.Second)
		_, second := turn.Ensure(ctx, uuid.Nil, chat, t2)
		require.NotEqual(t, first, second)
		turn.Invalidate(first, chatloop.TurnOutcomeInterrupted, xerrors.New("canceled"))
		_, reused := turn.Ensure(ctx, uuid.Nil, chat, t1)
		require.Equal(t, second, reused)
		turn.Invalidate(second, chatloop.TurnOutcomeError, xerrors.New("refused"))
		turn.Settle(second)
		require.Zero(t, stale())

		clock.Advance(time.Second).MustWait(ctx)
		reopenedAt := clock.Now()
		_, reopened := turn.Ensure(ctx, uuid.Nil, chat, t2)
		require.Equal(t, 1.0, stale())
		turn.Complete(reopened)
		turn.Settle(reopened)

		clock.Advance(time.Second).MustWait(ctx)
		olderAt := clock.Now()
		_, older := turn.Ensure(ctx, uuid.Nil, chat, t1.Add(-30*time.Second))
		require.Equal(t, 2.0, stale())
		turn.Complete(older)
		turn.Settle(older)

		t3 := olderAt.Add(time.Millisecond)
		clock.Advance(time.Second).MustWait(ctx)
		turn.Ensure(ctx, uuid.Nil, chat, t3)
		require.Equal(t, 2.0, stale())
		turn.End(nil)

		turns := turnSpansByStart(t, rec)
		require.Len(t, turns, 5)
		require.Equal(t, chatloop.TurnOutcomeAbandoned, spanTurnOutcome(t, turns[0]))
		require.Equal(t, t2.UTC(), turns[1].StartTime().UTC())
		require.Equal(t, reopenedAt.UTC(), turns[2].StartTime().UTC())
		require.Equal(t, olderAt.UTC(), turns[3].StartTime().UTC())
		require.Equal(t, t3.UTC(), turns[4].StartTime().UTC())
		require.Len(t, stageSpansByStart(t, rec, chatloop.StageAcquisition), 3)
	})

	t.Run("AnchorBeforePreviousCloseTakenOverAndZeroTrigger", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		clock := quartz.NewMock(t)
		tracer, rec, reg := newStageMetricsTracer(t, chatloop.WithClock(clock))
		chat := database.Chat{ID: uuid.New()}

		// Anchor before previous close.
		turn := newRunnerTurnSpan(tracer, false)
		_, f1 := turn.Ensure(ctx, uuid.Nil, chat, clock.Now().Add(-time.Minute))
		t2 := clock.Now().Add(-10 * time.Second)
		turn.Complete(f1)
		turn.Settle(f1)
		turn.Ensure(ctx, uuid.Nil, chat, t2)
		turn.End(nil)
		require.Zero(t, anomalyCount(t, reg, chatloop.StageAnomalyStaleAnchor))
		require.Equal(t, t2.UTC(), turnSpansByStart(t, rec)[1].StartTime().UTC())

		// Taken-over anchors at now.
		tracer2, rec2, reg2 := newStageMetricsTracer(t, chatloop.WithClock(clock))
		turn2 := newRunnerTurnSpan(tracer2, true)
		takenAt := clock.Now()
		_, tk1 := turn2.Ensure(ctx, uuid.Nil, chat, takenAt.Add(-time.Minute))
		_, tkAgain := turn2.Ensure(ctx, uuid.Nil, chat, takenAt.Add(-time.Minute))
		require.Equal(t, tk1, tkAgain)
		turn2.Complete(tk1)
		turn2.Settle(tk1)
		nextT := takenAt.Add(time.Millisecond)
		clock.Advance(time.Second).MustWait(ctx)
		turn2.Ensure(ctx, uuid.Nil, chat, nextT)
		turn2.End(nil)
		require.Zero(t, anomalyCount(t, reg2, chatloop.StageAnomalyStaleAnchor))
		turns2 := turnSpansByStart(t, rec2)
		require.Equal(t, takenAt.UTC(), turns2[0].StartTime().UTC())
		require.Equal(t, nextT.UTC(), turns2[1].StartTime().UTC())
		require.Len(t, stageSpansByStart(t, rec2, chatloop.StageAcquisition), 1)

		// Zero trigger records no acquisition.
		tracer3, rec3, reg3 := newStageMetricsTracer(t)
		turn3 := newRunnerTurnSpan(tracer3, false)
		_, z := turn3.Ensure(ctx, uuid.Nil, chat, time.Time{})
		turn3.Complete(z)
		turn3.Settle(z)
		require.Len(t, turnSpansByStart(t, rec3), 1)
		require.Empty(t, stageSpansByStart(t, rec3, chatloop.StageAcquisition))
		require.Zero(t, anomalyCount(t, reg3, chatloop.StageAnomalyInvertedWindow))
	})

	t.Run("UnsettledCanceledAndMetrics", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name   string
			mark   func(*runnerTurnSpan, turnToken)
			want   chatloop.TurnOutcome
			status codes.Code
		}{
			{"UnsettledCompleted", func(ts *runnerTurnSpan, tk turnToken) { ts.Complete(tk) }, chatloop.TurnOutcomeCompleted, codes.Unset},
			{"UnsettledInvalidated", func(ts *runnerTurnSpan, tk turnToken) {
				ts.Invalidate(tk, chatloop.TurnOutcomeError, xerrors.New("refused"))
			}, chatloop.TurnOutcomeError, codes.Error},
		} {
			tracer, rec := newStageTestTracer(t)
			turn := newRunnerTurnSpan(tracer, false)
			chat := database.Chat{ID: uuid.New()}
			tr := time.Now().Add(-time.Minute)
			_, first := turn.Ensure(t.Context(), uuid.Nil, chat, tr)
			tc.mark(turn, first)
			_, second := turn.Ensure(t.Context(), uuid.Nil, chat, tr)
			require.NotEqual(t, first, second)
			turn.Complete(second)
			turn.Settle(second)
			turns := turnSpansByStart(t, rec)
			require.Len(t, turns, 2)
			require.Equal(t, tc.status, turns[0].Status().Code)
			require.Equal(t, tc.want, spanTurnOutcome(t, turns[0]))
			require.Equal(t, chatloop.TurnOutcomeCompleted, spanTurnOutcome(t, turns[1]))
		}

		// Canceled Ensure & OpenToken do not corrupt active turn.
		tracer, rec := newStageTestTracer(t)
		turn := newRunnerTurnSpan(tracer, false)
		chat := database.Chat{ID: uuid.New()}
		t1, t2 := time.Now().Add(-time.Minute), time.Now().Add(-10*time.Second)
		turn.Ensure(t.Context(), uuid.Nil, chat, t1)
		_, second := turn.Ensure(t.Context(), uuid.Nil, chat, t2)
		canceled, cancel := context.WithCancel(t.Context())
		cancel()
		cCtx, stale := turn.Ensure(canceled, uuid.Nil, chat, t1)
		require.Zero(t, stale)
		require.False(t, trace.SpanContextFromContext(cCtx).IsValid())
		require.Zero(t, turn.OpenToken(canceled))
		turn.Invalidate(stale, chatloop.TurnOutcomeError, xerrors.New("canceled"))
		turn.Settle(stale)
		require.Equal(t, second, turn.OpenToken(t.Context()))
		turn.Complete(second)
		turn.Settle(second)
		turns := turnSpansByStart(t, rec)
		require.Len(t, turns, 2)
		require.Equal(t, chatloop.TurnOutcomeAbandoned, spanTurnOutcome(t, turns[0]))
		require.Equal(t, chatloop.TurnOutcomeCompleted, spanTurnOutcome(t, turns[1]))

		// Observes only completed turns + root/subagent outcome counts.
		mTracer, mRec, reg := newStageMetricsTracer(t)
		mTurn := newRunnerTurnSpan(mTracer, false)
		base := time.Now().Add(-time.Hour)
		_, tok := mTurn.Ensure(t.Context(), uuid.Nil, chat, base)
		mTurn.Complete(tok)
		mTurn.Settle(tok)
		for i, out := range []chatloop.TurnOutcome{chatloop.TurnOutcomeInterrupted, chatloop.TurnOutcomeError} {
			_, tok = mTurn.Ensure(t.Context(), uuid.Nil, chat, base.Add(time.Duration(i+1)*time.Minute))
			mTurn.Invalidate(tok, out, xerrors.New(string(out)))
			mTurn.Settle(tok)
		}
		mTurn.Ensure(t.Context(), uuid.Nil, chat, base.Add(10*time.Minute))
		mTurn.End(nil)
		require.Len(t, turnSpansByStart(t, mRec), 4)
		require.Equal(t, uint64(1), stageObservationCount(t, reg, chatloop.StageChatTurn))
		for _, out := range []chatloop.TurnOutcome{chatloop.TurnOutcomeCompleted, chatloop.TurnOutcomeInterrupted, chatloop.TurnOutcomeError, chatloop.TurnOutcomeAbandoned} {
			require.Equal(t, 1.0, turnOutcomeCount(t, reg, chatloop.ChatKindRoot, out))
		}
		subTurn := newRunnerTurnSpan(mTracer, false)
		_, stok := subTurn.Ensure(t.Context(), uuid.Nil, database.Chat{ID: uuid.New(), ParentChatID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}, time.Now())
		subTurn.Complete(stok)
		subTurn.Settle(stok)
		require.Equal(t, 1.0, turnOutcomeCount(t, reg, chatloop.ChatKindSubagent, chatloop.TurnOutcomeCompleted))
	})
}

func TestTurnTriggerTime(t *testing.T) {
	t.Parallel()
	promptAt := time.Now().Add(-time.Minute)
	prompt := database.ChatMessage{Role: database.ChatMessageRoleUser, CreatedAt: promptAt}
	toolMsg := func(name string, at time.Time) database.ChatMessage {
		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageToolResult("call-"+name, name, json.RawMessage(`"ok"`), false, false)})
		require.NoError(t, err)
		return database.ChatMessage{Role: database.ChatMessageRoleTool, Content: content, ContentVersion: chatprompt.CurrentContentVersion, CreatedAt: at}
	}
	dyn := database.Chat{DynamicTools: pqtype.NullRawMessage{RawMessage: json.RawMessage(`[{"name":"approve"}]`), Valid: true}}
	compLater := promptAt.Add(30 * time.Second)
	subAt := promptAt.Add(time.Minute)

	for _, tc := range []struct {
		name string
		chat database.Chat
		msgs []database.ChatMessage
		want time.Time
	}{
		{"PromptOnly", database.Chat{}, []database.ChatMessage{prompt}, promptAt},
		{"CompactionLater", database.Chat{CompactionRequestedAt: sql.NullTime{Time: compLater, Valid: true}}, []database.ChatMessage{prompt}, compLater},
		{"CompactionEarlier", database.Chat{CompactionRequestedAt: sql.NullTime{Time: promptAt.Add(-30 * time.Second), Valid: true}}, []database.ChatMessage{prompt}, promptAt},
		{"CompactionOnly", database.Chat{CompactionRequestedAt: sql.NullTime{Time: compLater, Valid: true}}, nil, compLater},
		{"Neither", database.Chat{}, nil, time.Time{}},
		{"DynamicToolAfter", dyn, []database.ChatMessage{prompt, toolMsg("approve", subAt)}, subAt},
		{"LocalToolAfter", dyn, []database.ChatMessage{prompt, toolMsg("read_file", subAt)}, promptAt},
		{"DynamicToolBefore", dyn, []database.ChatMessage{toolMsg("approve", promptAt.Add(-time.Minute)), prompt}, promptAt},
	} {
		require.Equal(t, tc.want, turnTriggerTime(tc.chat, tc.msgs), tc.name)
	}
}

func TestRunnerTurnSpanOutcomesAndHolders(t *testing.T) {
	t.Parallel()
	failure := xerrors.New("provider refused")

	for _, tc := range []struct {
		name     string
		run      func(*runnerTurnSpan, turnToken)
		want     chatloop.TurnOutcome
		wantCode codes.Code
		wantDesc string
	}{
		{"InvalidateAfterCompleteIgnored", func(ts *runnerTurnSpan, tk turnToken) {
			ts.Complete(tk)
			ts.Invalidate(tk, chatloop.TurnOutcomeError, failure)
			ts.Settle(tk)
		}, chatloop.TurnOutcomeCompleted, codes.Unset, ""},
		{"ErrorLocksFirst", func(ts *runnerTurnSpan, tk turnToken) {
			ts.Invalidate(tk, chatloop.TurnOutcomeError, failure)
			ts.Invalidate(tk, chatloop.TurnOutcomeInterrupted, xerrors.New("later"))
			ts.End(nil)
		}, chatloop.TurnOutcomeError, codes.Error, failure.Error()},
		{"SettleClosesInvalidated", func(ts *runnerTurnSpan, tk turnToken) {
			ts.Invalidate(tk, chatloop.TurnOutcomeError, failure)
			ts.Settle(tk)
			ts.End(nil)
		}, chatloop.TurnOutcomeError, codes.Error, failure.Error()},
		{"SettleLeavesRunningOpen", func(ts *runnerTurnSpan, tk turnToken) { ts.Settle(tk); ts.End(nil) }, chatloop.TurnOutcomeAbandoned, codes.Unset, ""},
		{"ErrorThenComplete", func(ts *runnerTurnSpan, tk turnToken) {
			ts.Invalidate(tk, chatloop.TurnOutcomeError, failure)
			ts.Complete(tk)
			ts.Settle(tk)
		}, chatloop.TurnOutcomeError, codes.Error, failure.Error()},
		{"StaleTokenIgnored", func(ts *runnerTurnSpan, tk turnToken) {
			ts.Invalidate(tk+1, chatloop.TurnOutcomeError, failure)
			ts.Complete(tk)
			ts.End(nil)
		}, chatloop.TurnOutcomeCompleted, codes.Unset, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tracer, rec := newStageTestTracer(t)
			turn := newRunnerTurnSpan(tracer, false)
			_, tok := turn.Ensure(t.Context(), uuid.Nil, database.Chat{ID: uuid.New()}, time.Now())
			tc.run(turn, tok)
			turns := turnSpansByStart(t, rec)
			require.Len(t, turns, 1)
			require.Equal(t, tc.want, spanTurnOutcome(t, turns[0]))
			require.Equal(t, tc.wantCode, turns[0].Status().Code)
			if tc.wantDesc != "" {
				require.Equal(t, tc.wantDesc, turns[0].Status().Description)
			}
		})
	}

	t.Run("StaleTokenCannotCloseReplacementAndReleasedAndEndEmitsHeld", func(t *testing.T) {
		t.Parallel()
		tracer, rec := newStageTestTracer(t)
		turn := newRunnerTurnSpan(tracer, false)
		chat := database.Chat{ID: uuid.New()}
		_, first := turn.Ensure(t.Context(), uuid.Nil, chat, time.Now().Add(-time.Minute))
		_, second := turn.Ensure(t.Context(), uuid.Nil, chat, time.Now().Add(-time.Second))
		turn.Complete(first)
		turn.Settle(first)
		require.Equal(t, second, turn.OpenToken(t.Context()))
		turn.End(nil)
		require.Len(t, turnSpansByStart(t, rec), 2)

		// Release before close + unknown holder release.
		tracer2, rec2 := newStageTestTracer(t)
		turn2 := newRunnerTurnSpan(tracer2, false)
		task := uuid.New()
		_, tok := turn2.Ensure(t.Context(), task, chat, time.Now())
		turn2.Release(task)
		turn2.Release(uuid.New())
		require.Empty(t, turnSpansByStart(t, rec2))
		turn2.Complete(tok)
		turn2.Settle(tok)
		require.Len(t, turnSpansByStart(t, rec2), 1)

		// End emits held turns and ignores subsequent Ensure.
		tracer3, rec3 := newStageTestTracer(t)
		turn3 := newRunnerTurnSpan(tracer3, false)
		stale, cur := uuid.New(), uuid.New()
		_, f1 := turn3.Ensure(t.Context(), stale, chat, time.Now().Add(-time.Minute))
		turn3.Ensure(t.Context(), cur, chat, time.Now().Add(-time.Second))
		turn3.Complete(f1)
		turn3.End(nil)
		turns3 := turnSpansByStart(t, rec3)
		require.Len(t, turns3, 2)
		require.Equal(t, chatloop.TurnOutcomeCompleted, spanTurnOutcome(t, turns3[0]))
		require.Equal(t, chatloop.TurnOutcomeAbandoned, spanTurnOutcome(t, turns3[1]))
		turn3.Release(stale)
		turn3.Release(cur)
		_, afterEnd := turn3.Ensure(t.Context(), uuid.New(), chat, time.Now())
		require.Zero(t, afterEnd)
	})

	for _, tc := range []struct {
		name   string
		mark   func(*runnerTurnSpan, turnToken)
		want   chatloop.TurnOutcome
		status codes.Code
	}{
		{"Superseded/Completed", func(ts *runnerTurnSpan, tk turnToken) { ts.Complete(tk) }, chatloop.TurnOutcomeCompleted, codes.Unset},
		{"Superseded/Error", func(ts *runnerTurnSpan, tk turnToken) { ts.Invalidate(tk, chatloop.TurnOutcomeError, failure) }, chatloop.TurnOutcomeError, codes.Error},
		{"Superseded/Unmarked", func(*runnerTurnSpan, turnToken) {}, chatloop.TurnOutcomeAbandoned, codes.Unset},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitShort)
			clock := quartz.NewMock(t)
			tracer, rec, _ := newStageMetricsTracer(t, chatloop.WithClock(clock))
			turn := newRunnerTurnSpan(tracer, false)
			chat := database.Chat{ID: uuid.New()}
			finishing, promoted := uuid.New(), uuid.New()
			_, first := turn.Ensure(ctx, finishing, chat, clock.Now().Add(-time.Minute))
			clock.Advance(time.Second).MustWait(ctx)
			supersededAt := clock.Now()
			_, second := turn.Ensure(ctx, promoted, chat, clock.Now().Add(-time.Millisecond))
			require.Equal(t, second, turn.OpenToken(ctx))
			require.Empty(t, turnSpansByStart(t, rec))
			tc.mark(turn, first)
			clock.Advance(time.Second).MustWait(ctx)
			turn.Release(finishing)
			turns := turnSpansByStart(t, rec)
			require.Len(t, turns, 1)
			require.Equal(t, supersededAt.UTC(), turns[0].EndTime().UTC())
			require.Equal(t, tc.status, turns[0].Status().Code)
			require.Equal(t, tc.want, spanTurnOutcome(t, turns[0]))
			turn.Invalidate(first, chatloop.TurnOutcomeError, failure)
			turn.Settle(first)
			require.Len(t, turnSpansByStart(t, rec), 1)
		})
	}

	t.Run("SettleWaitsForHolders", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		clock := quartz.NewMock(t)
		tracer, rec, _ := newStageMetricsTracer(t, chatloop.WithClock(clock))
		turn := newRunnerTurnSpan(tracer, false)
		chat := database.Chat{ID: uuid.New()}
		s1, s2 := uuid.New(), uuid.New()
		tr := clock.Now().Add(-time.Minute)
		_, tok := turn.Ensure(ctx, s1, chat, tr)
		_, joined := turn.Ensure(ctx, s2, chat, tr)
		require.Equal(t, tok, joined)
		turn.Invalidate(tok, chatloop.TurnOutcomeInterrupted, nil)
		clock.Advance(time.Second).MustWait(ctx)
		settledAt := clock.Now()
		turn.Settle(tok)
		require.Zero(t, turn.OpenToken(ctx))
		clock.Advance(time.Second).MustWait(ctx)
		turn.Release(s2)
		require.Empty(t, turnSpansByStart(t, rec))
		turn.Release(s1)
		turns := turnSpansByStart(t, rec)
		require.Len(t, turns, 1)
		require.Equal(t, settledAt.UTC(), turns[0].EndTime().UTC())
		require.Equal(t, chatloop.TurnOutcomeInterrupted, spanTurnOutcome(t, turns[0]))
	})
}

func TestTurnSpanWorkerIntegration(t *testing.T) {
	t.Parallel()

	t.Run("FinishGenerationErrorSurvivesCommitCancel", func(t *testing.T) {
		t.Parallel()
		f := newWorkerTestFixture(t)
		chat := f.createRunningChat(t)
		wID, rID := uuid.New(), uuid.New()
		acq := acquireChat(t, f, chat.ID, wID, rID)
		starter := newTestTaskStarter(t, f, newTaskSideEffectRecorder())
		tracer, rec := newStageTestTracer(t)
		turn := newRunnerTurnSpan(tracer, false)

		taskCtx, cancel := context.WithCancel(testutil.Context(t, testutil.WaitLong))
		defer cancel()
		f.pubsub.mu.Lock()
		f.pubsub.onPublish = func(ch string) {
			if ch == coderdpubsub.ChatStateUpdateChannel(chat.ID) {
				cancel()
			}
		}
		f.pubsub.mu.Unlock()

		_, tok := turn.Ensure(taskCtx, uuid.Nil, acq, acq.CreatedAt)
		input := chatWorkerTaskStartInput{ChatID: chat.ID, WorkerID: wID, RunnerID: rID, HistoryVersion: acq.HistoryVersion, GenerationAttempt: acq.GenerationAttempt, Status: database.ChatStatusRunning, TurnSpan: turn, TurnToken: tok}
		_ = starter.finishGenerationError(taskCtx, chatstate.NewChatMachine(f.db, f.pubsub, chat.ID), input, xerrors.New("provider refused"), generationAttemptNotRequired)
		require.ErrorIs(t, taskCtx.Err(), context.Canceled)
		latest, err := f.db.GetChatByID(testutil.Context(t, testutil.WaitShort), chat.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatStatusError, latest.Status)
		turn.Settle(tok)
		require.Equal(t, chatloop.TurnOutcomeError, spanTurnOutcome(t, turnSpansByStart(t, rec)[0]))
	})

	for _, tc := range []struct {
		name    string
		promote bool
	}{
		{"InterruptOpenTurn", false},
		{"InterruptMarksTurnBeforeCommit", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newWorkerTestFixture(t)
			chat := f.createRunningChat(t)
			wID, rID := uuid.New(), uuid.New()
			acq := acquireChat(t, f, chat.ID, wID, rID)
			starter := newTestTaskStarter(t, f, newTaskSideEffectRecorder())
			tracer, rec := newStageTestTracer(t)
			turn := newRunnerTurnSpan(tracer, false)
			_, tok := turn.Ensure(t.Context(), uuid.Nil, acq, acq.CreatedAt)

			intr := interruptChat(t, f, chat.ID)
			var promoted turnToken
			if tc.promote {
				f.pubsub.mu.Lock()
				f.pubsub.onPublish = func(ch string) {
					if ch == coderdpubsub.ChatStateUpdateChannel(chat.ID) && promoted == 0 {
						_, promoted = turn.Ensure(t.Context(), uuid.Nil, acq, acq.CreatedAt.Add(time.Minute))
					}
				}
				f.pubsub.mu.Unlock()
			}
			require.NoError(t, starter.StartInterrupt(testutil.Context(t, testutil.WaitLong), chatWorkerTaskStartInput{
				ChatID: chat.ID, WorkerID: wID, RunnerID: rID, HistoryVersion: intr.HistoryVersion, GenerationAttempt: intr.GenerationAttempt, Status: database.ChatStatusInterrupting, TurnSpan: turn,
			}))
			turns := turnSpansByStart(t, rec)
			require.Len(t, turns, 1)
			require.Equal(t, chatloop.TurnOutcomeInterrupted, spanTurnOutcome(t, turns[0]))
			require.Equal(t, codes.Unset, turns[0].Status().Code)
			if tc.promote {
				require.NotZero(t, promoted)
				require.NotEqual(t, tok, promoted)
				require.Equal(t, promoted, turn.OpenToken(t.Context()))
			} else {
				require.Zero(t, turn.OpenToken(t.Context()))
			}
		})
	}
}
