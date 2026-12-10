package chatd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestActiveServer_TracesChatTurn(t *testing.T) {
	t.Parallel()

	type spanIndex map[string][]sdktrace.ReadOnlySpan
	type harness struct {
		db       database.Store
		server   *chatd.Server
		recorder *tracetest.SpanRecorder
		user     database.User
		org      database.Organization
		model    database.ChatModelConfig
	}
	newHarness := func(t *testing.T, respond func(*chattest.OpenAIRequest) chattest.OpenAIResponse, overrides ...func(*chatd.Config)) harness {
		t.Helper()
		db, ps := dbtestutil.NewDB(t)
		provider, recorder := newRecordingTracerProvider(t)
		url := chattest.NewOpenAI(t, respond)
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai", url)
		srv := newActiveTestServer(t, db, ps, append([]func(*chatd.Config){func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.TracerProvider = provider
		}}, overrides...)...)
		return harness{db: db, server: srv, recorder: recorder, user: user, org: org, model: model}
	}
	waitForTurns := func(ctx context.Context, t *testing.T, rec *tracetest.SpanRecorder, n int) spanIndex {
		t.Helper()
		var idx spanIndex
		testutil.Eventually(ctx, t, func(context.Context) bool {
			idx = spanIndex{}
			for _, sp := range rec.Ended() {
				s := spanAttr(t, sp, chatloop.AttrStage)
				idx[s] = append(idx[s], sp)
			}
			return len(idx[string(chatloop.StageChatTurn)]) >= n
		}, testutil.IntervalFast)
		require.Len(t, idx[string(chatloop.StageChatTurn)], n)
		slices.SortFunc(idx[string(chatloop.StageChatTurn)], func(a, b sdktrace.ReadOnlySpan) int { return a.StartTime().Compare(b.StartTime()) })
		return idx
	}
	textResp := func() chattest.OpenAIResponse {
		return chattest.OpenAIStreamingResponse(openAITextChunksWithStop("hello")...)
	}
	run := func(t *testing.T, respond func(*chattest.OpenAIRequest) chattest.OpenAIResponse, want database.ChatStatus) (harness, uuid.UUID, spanIndex) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitLong)
		h := newHarness(t, respond)
		chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
		waitForChatStatus(ctx, t, h.db, chat.ID, want)
		return h, chat.ID, waitForTurns(ctx, t, h.recorder, 1)
	}
	blockFirst := func(started chan<- struct{}, release <-chan struct{}, first chattest.OpenAIResponse) func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
		var calls atomic.Int32
		return func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if calls.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-req.Context().Done():
				}
				return first
			}
			return chattest.OpenAIStreamingResponse(openAITextChunksWithStop("done")...)
		}
	}
	single := func(t *testing.T, idx spanIndex, st chatloop.Stage) sdktrace.ReadOnlySpan {
		t.Helper()
		require.Len(t, idx[string(st)], 1, "expected 1 %s span", st)
		return idx[string(st)][0]
	}
	childrenOf := func(idx spanIndex, st chatloop.Stage, parent sdktrace.ReadOnlySpan) []sdktrace.ReadOnlySpan {
		var out []sdktrace.ReadOnlySpan
		for _, sp := range idx[string(st)] {
			if sp.Parent().SpanID() == parent.SpanContext().SpanID() {
				out = append(out, sp)
			}
		}
		return out
	}
	childOf := func(t *testing.T, idx spanIndex, st chatloop.Stage, parent sdktrace.ReadOnlySpan) sdktrace.ReadOnlySpan {
		t.Helper()
		f := childrenOf(idx, st, parent)
		require.Len(t, f, 1)
		return f[0]
	}
	stepByAction := func(t *testing.T, steps []sdktrace.ReadOnlySpan, action string) sdktrace.ReadOnlySpan {
		t.Helper()
		for _, s := range steps {
			if spanAttr(t, s, chatloop.AttrGenerationAction) == action {
				return s
			}
		}
		t.Fatalf("no generation_step with action %q", action)
		return nil
	}
	requireChild := func(t *testing.T, child, parent sdktrace.ReadOnlySpan) {
		t.Helper()
		require.Equal(t, parent.SpanContext().TraceID(), child.SpanContext().TraceID())
		require.Equal(t, parent.SpanContext().SpanID(), child.Parent().SpanID())
		require.False(t, child.StartTime().Before(parent.StartTime()))
		require.False(t, child.EndTime().After(parent.EndTime()))
	}
	lastUserMsg := func(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) database.ChatMessage {
		t.Helper()
		msgs := chatMessages(ctx, t, db, chatID)
		for i := len(msgs) - 1; i >= 0; i-- {
			if msgs[i].Role == database.ChatMessageRoleUser {
				return msgs[i]
			}
		}
		t.Fatal("no user msg")
		return database.ChatMessage{}
	}
	requireQueueWait := func(t *testing.T, idx spanIndex, queuedAt time.Time) {
		t.Helper()
		qw := single(t, idx, chatloop.StageQueueWait)
		require.False(t, qw.Parent().IsValid())
		require.Equal(t, queuedAt.UTC(), qw.StartTime().UTC())
		require.Equal(t, string(chatloop.ScopeTurn), spanAttr(t, qw, chatloop.AttrScope))
		require.Equal(t, string(chatloop.ChatKindRoot), spanAttr(t, qw, chatloop.AttrChatKind))
	}

	t.Run("Completed", func(t *testing.T) {
		t.Parallel()
		h, chatID, idx := run(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			return textResp()
		}, database.ChatStatusWaiting)
		turn := single(t, idx, chatloop.StageChatTurn)
		require.Equal(t, codes.Unset, turn.Status().Code)
		require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, turn, chatloop.AttrTurnOutcome))
		require.Equal(t, string(chatloop.ChatKindRoot), spanAttr(t, turn, chatloop.AttrChatKind))
		require.Equal(t, chatID.String(), spanAttr(t, turn, chatloop.AttrChatID))
		require.False(t, turn.Parent().IsValid())
		require.Equal(t, "invoke_agent coder", turn.Name())
		require.Equal(t, "invoke_agent", spanAttr(t, turn, "gen_ai.operation.name"))
		require.Equal(t, chatID.String(), spanAttr(t, turn, "gen_ai.conversation.id"))
		require.Equal(t, h.user.ID.String(), spanAttr(t, turn, "user.id"))
		require.Equal(t, h.org.ID.String(), spanAttr(t, turn, chatloop.AttrOrganizationID))
		requireChild(t, single(t, idx, chatloop.StageAcquisition), turn)
		steps := idx[string(chatloop.StageGenerationStep)]
		for _, s := range steps {
			requireChild(t, s, turn)
		}
		gen := stepByAction(t, steps, "generate_assistant")
		fin := stepByAction(t, steps, "finish_turn")
		for _, s := range []sdktrace.ReadOnlySpan{gen, fin} {
			requireChild(t, childOf(t, idx, chatloop.StagePrepare, s), s)
		}
		stream := single(t, idx, chatloop.StageStream)
		requireChild(t, stream, gen)
		requireChild(t, single(t, idx, chatloop.StageTimeToFirstToken), stream)
		requireChild(t, single(t, idx, chatloop.StageCommit), gen)
		require.Equal(t, "chat "+h.model.Model, stream.Name())
		require.Equal(t, spanAttr(t, stream, "gen_ai.provider.name"), spanAttr(t, turn, "gen_ai.provider.name"))
		ctx := testutil.Context(t, testutil.WaitLong)
		var mc sdktrace.ReadOnlySpan
		testutil.Eventually(ctx, t, func(context.Context) bool {
			for _, sp := range h.recorder.Ended() {
				if spanAttr(t, sp, chatloop.AttrStage) == string(chatloop.StageModelCall) {
					mc = sp
					return true
				}
			}
			return false
		}, testutil.IntervalFast)
		require.Equal(t, "chat "+h.model.Model, mc.Name())
		require.Equal(t, h.user.ID.String(), spanAttr(t, mc, "user.id"))
		require.Equal(t, chatID.String(), spanAttr(t, mc, "gen_ai.conversation.id"))
		require.Equal(t, h.model.Model, spanAttr(t, stream, "gen_ai.request.model"))
		require.Empty(t, idx[string(chatloop.StageQueueWait)])
		require.Empty(t, idx[string(chatloop.StageRetryBackoff)])
	})

	t.Run("ProviderError", func(t *testing.T) {
		t.Parallel()
		_, _, idx := run(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			return chattest.OpenAIErrorResponse(http.StatusBadRequest, "invalid_request_error", "synthetic failure")
		}, database.ChatStatusError)
		turn := single(t, idx, chatloop.StageChatTurn)
		require.Equal(t, codes.Error, turn.Status().Code)
		require.Equal(t, string(chatloop.TurnOutcomeError), spanAttr(t, turn, chatloop.AttrTurnOutcome))
		step := single(t, idx, chatloop.StageGenerationStep)
		requireChild(t, step, turn)
		stream := single(t, idx, chatloop.StageStream)
		requireChild(t, stream, step)
		require.Equal(t, codes.Error, stream.Status().Code)
		require.Empty(t, idx[string(chatloop.StageRetryBackoff)])
	})

	t.Run("ToolCall", func(t *testing.T) {
		t.Parallel()
		var calls atomic.Int32
		_, _, idx := run(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if calls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("list_templates", `{}`))
			}
			return textResp()
		}, database.ChatStatusWaiting)
		turn := single(t, idx, chatloop.StageChatTurn)
		exec := stepByAction(t, idx[string(chatloop.StageGenerationStep)], "execute_local_tools")
		requireChild(t, exec, turn)
		tc := single(t, idx, chatloop.StageToolCall)
		requireChild(t, tc, exec)
		require.Equal(t, "list_templates", spanAttr(t, tc, chatloop.AttrToolName))
		require.Equal(t, spanAttr(t, exec, chatloop.AttrProvider), spanAttr(t, tc, chatloop.AttrProvider))
		require.Equal(t, spanAttr(t, exec, chatloop.AttrModel), spanAttr(t, tc, chatloop.AttrModel))
	})

	t.Run("ProviderRetryKeepsTurnOpen", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		retryTrap := clock.Trap().NewTimer("chatworker", "generation-retry")
		defer retryTrap.Close()
		var calls atomic.Int32
		h := newHarness(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if calls.Add(1) == 1 {
				return chattest.OpenAIRateLimitResponse()
			}
			return textResp()
		}, func(cfg *chatd.Config) { cfg.Clock = clock })
		chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
		rt := retryTrap.MustWait(ctx)
		rt.MustRelease(ctx)
		advanceMockClockBy(ctx, t, clock, rt.Duration)
		waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		idx := waitForTurns(ctx, t, h.recorder, 1)
		turn := single(t, idx, chatloop.StageChatTurn)
		require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, turn, chatloop.AttrTurnOutcome))
		backoff := single(t, idx, chatloop.StageRetryBackoff)
		require.True(t, slices.ContainsFunc(idx[string(chatloop.StageGenerationStep)], func(s sdktrace.ReadOnlySpan) bool { return s.SpanContext().SpanID() == backoff.Parent().SpanID() }))
		require.Len(t, idx[string(chatloop.StageStream)], 2)
	})

	t.Run("TaskTimeoutRetryKeepsTurnOpen", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		retryTrap := clock.Trap().NewTimer("chatworker", "generation-retry")
		defer retryTrap.Close()
		taskRetryTrap := clock.Trap().NewTimer("chatworker", "task-retry-generation")
		defer taskRetryTrap.Close()
		var calls atomic.Int32
		h := newHarness(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if calls.Add(1) == 1 {
				return chattest.OpenAIRateLimitResponse()
			}
			return textResp()
		}, func(cfg *chatd.Config) { cfg.Clock = clock })
		chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
		rt := retryTrap.MustWait(ctx)
		advanceMockClockBy(ctx, t, clock, 15*time.Minute)
		rt.MustRelease(ctx)
		tr := taskRetryTrap.MustWait(ctx)
		tr.MustRelease(ctx)
		advanceMockClockBy(ctx, t, clock, tr.Duration)
		waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		var turns []sdktrace.ReadOnlySpan
		testutil.Eventually(ctx, t, func(context.Context) bool {
			turns = nil
			for _, sp := range h.recorder.Ended() {
				if spanAttr(t, sp, chatloop.AttrStage) == string(chatloop.StageChatTurn) {
					turns = append(turns, sp)
				}
			}
			return slices.ContainsFunc(turns, func(tr sdktrace.ReadOnlySpan) bool {
				return spanAttr(t, tr, chatloop.AttrTurnOutcome) == string(chatloop.TurnOutcomeCompleted)
			})
		}, testutil.IntervalFast)
		require.Len(t, turns, 1)
		steps := 0
		for _, sp := range h.recorder.Ended() {
			if sp.Name() == string(chatloop.StageGenerationStep) {
				steps++
				require.Equal(t, turns[0].SpanContext().SpanID(), sp.Parent().SpanID())
			}
		}
		require.GreaterOrEqual(t, steps, 2)
	})

	t.Run("PostToolUseHookFailureFailsTurn", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
			var req agenthooks.Request
			if json.NewDecoder(r.Body).Decode(&req) == nil && req.Type == agenthooks.EventPostToolUse {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte(`{}`))
		})
		var calls atomic.Int32
		h := newHarness(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if calls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("list_templates", `{}`))
			}
			return textResp()
		}, func(cfg *chatd.Config) { cfg.HookDispatcher = newHookDispatcher(t, nil, consumer) })
		chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
		waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusError)
		idx := waitForTurns(ctx, t, h.recorder, 1)
		turn := single(t, idx, chatloop.StageChatTurn)
		require.Equal(t, string(chatloop.TurnOutcomeError), spanAttr(t, turn, chatloop.AttrTurnOutcome))
		require.Equal(t, codes.Error, turn.Status().Code)
		require.Contains(t, turn.Status().Description, "HTTP status 500")
		requireChild(t, stepByAction(t, idx[string(chatloop.StageGenerationStep)], "execute_local_tools"), turn)
	})

	t.Run("MCPConnectFailure", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		mcpTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusInternalServerError) }))
		t.Cleanup(mcpTS.Close)
		h := newHarness(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			return textResp()
		})
		mcpCfg := dbgen.MCPServerConfig(t, h.db, database.MCPServerConfig{
			OrganizationID: h.org.ID, DisplayName: "Broken", Slug: "broken-mcp", Url: mcpTS.URL,
			CreatedBy: uuid.NullUUID{UUID: h.user.ID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: h.user.ID, Valid: true},
		})
		chat, err := h.server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: h.org.ID, OwnerID: h.user.ID, Title: "mcp-fail", ModelConfigID: h.model.ID, MCPServerIDs: []uuid.UUID{mcpCfg.ID},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
		})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		idx := waitForTurns(ctx, t, h.recorder, 1)
		require.NotEmpty(t, idx[string(chatloop.StageMCPConnect)])
		for _, c := range idx[string(chatloop.StageMCPConnect)] {
			require.Equal(t, codes.Error, c.Status().Code)
			require.Contains(t, c.Status().Description, "broken-mcp")
			require.Equal(t, "0", spanAttr(t, c, chatloop.AttrMCPServersConnected))
			require.Equal(t, "1", spanAttr(t, c, chatloop.AttrMCPServersFailed))
			require.True(t, slices.ContainsFunc(idx[string(chatloop.StagePrepare)], func(p sdktrace.ReadOnlySpan) bool { return p.SpanContext().SpanID() == c.Parent().SpanID() }))
		}
		require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, single(t, idx, chatloop.StageChatTurn), chatloop.AttrTurnOutcome))
	})

	for _, stopHook := range []bool{false, true} {
		t.Run(fmt.Sprintf("QueuedPromotedByFinishTurn/StopHook=%t", stopHook), func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			var stopCalls atomic.Int32
			var overrides []func(*chatd.Config)
			if stopHook {
				c := stopConsumer(t, func() (int, string) { stopCalls.Add(1); return http.StatusOK, `{}` })
				overrides = append(overrides, func(cfg *chatd.Config) { cfg.HookDispatcher = newHookDispatcher(t, nil, c) })
			}
			started, release := make(chan struct{}), make(chan struct{})
			h := newHarness(t, blockFirst(started, release, textResp()), overrides...)
			chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
			testutil.TryReceive(ctx, t, started)
			sent, err := h.server.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: h.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("next")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue})
			require.NoError(t, err)
			close(release)
			waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
			idx := waitForTurns(ctx, t, h.recorder, 2)
			if stopHook {
				require.GreaterOrEqual(t, stopCalls.Load(), int32(2))
			}
			turns := idx[string(chatloop.StageChatTurn)]
			requireQueueWait(t, idx, sent.QueuedMessage.CreatedAt)
			require.Equal(t, lastUserMsg(ctx, t, h.db, chat.ID).CreatedAt.UTC(), turns[1].StartTime().UTC())
			require.NotEqual(t, turns[0].SpanContext().TraceID(), turns[1].SpanContext().TraceID())
			for _, tr := range turns {
				require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, tr, chatloop.AttrTurnOutcome))
				requireChild(t, childOf(t, idx, chatloop.StageAcquisition, tr), tr)
			}
		})
	}

	t.Run("QueuedPromotedByInterrupt", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		started, release := make(chan struct{}), make(chan struct{})
		h := newHarness(t, blockFirst(started, release, textResp()))
		chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
		testutil.TryReceive(ctx, t, started)
		sent, err := h.server.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: h.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("steer")}, BusyBehavior: chatd.SendMessageBusyBehaviorSteer})
		require.NoError(t, err)
		_, _, err = h.server.InterruptChat(ctx, chat)
		require.NoError(t, err)
		close(release)
		waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		idx := waitForTurns(ctx, t, h.recorder, 2)
		turns := idx[string(chatloop.StageChatTurn)]
		requireQueueWait(t, idx, sent.QueuedMessage.CreatedAt)
		require.Equal(t, string(chatloop.TurnOutcomeInterrupted), spanAttr(t, turns[0], chatloop.AttrTurnOutcome))
		require.Equal(t, codes.Unset, turns[0].Status().Code)
		require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, turns[1], chatloop.AttrTurnOutcome))
		require.Equal(t, lastUserMsg(ctx, t, h.db, chat.ID).CreatedAt.UTC(), turns[1].StartTime().UTC())
	})

	t.Run("SteerBeforeModelCallAndPromoteWhileRunning", func(t *testing.T) {
		t.Parallel()
		for _, promote := range []bool{false, true} {
			name := "SteerBeforeModelCall"
			if promote {
				name = "PromoteQueuedWhileRunning"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				started, release := make(chan struct{}), make(chan struct{})
				first := chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("list_templates", `{}`))
				behavior := chatd.SendMessageBusyBehaviorSteer
				if promote {
					first, behavior = textResp(), chatd.SendMessageBusyBehaviorQueue
				}
				h := newHarness(t, blockFirst(started, release, first))
				chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
				testutil.TryReceive(ctx, t, started)
				sent, err := h.server.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: h.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("next")}, BusyBehavior: behavior})
				require.NoError(t, err)
				if promote {
					require.NoError(t, h.server.PromoteQueued(ctx, chatd.PromoteQueuedOptions{ChatID: chat.ID, QueuedMessageID: sent.QueuedMessage.ID}))
				}
				close(release)
				waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
				idx := waitForTurns(ctx, t, h.recorder, 2)
				turns := idx[string(chatloop.StageChatTurn)]
				requireQueueWait(t, idx, sent.QueuedMessage.CreatedAt)
				require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, turns[1], chatloop.AttrTurnOutcome))
				if !promote {
					require.Equal(t, lastUserMsg(ctx, t, h.db, chat.ID).CreatedAt.UTC(), turns[1].StartTime().UTC())
				} else {
					require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, turns[0], chatloop.AttrTurnOutcome))
				}
			})
		}
	})

	t.Run("EditAndShutdownAbandonTurn", func(t *testing.T) {
		t.Parallel()
		for _, shutdown := range []bool{false, true} {
			name := "EditAbandonsTurn"
			if shutdown {
				name = "ShutdownAbandonsTurn"
			}
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)
				started, release := make(chan struct{}), make(chan struct{})
				defer close(release)
				h := newHarness(t, blockFirst(started, release, textResp()))
				chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
				testutil.TryReceive(ctx, t, started)
				if shutdown {
					require.NoError(t, h.server.Close())
					idx := waitForTurns(ctx, t, h.recorder, 1)
					tr := single(t, idx, chatloop.StageChatTurn)
					require.Equal(t, string(chatloop.TurnOutcomeAbandoned), spanAttr(t, tr, chatloop.AttrTurnOutcome))
					require.Equal(t, codes.Unset, tr.Status().Code)
					return
				}
				_, err := h.server.EditMessage(ctx, chatd.EditMessageOptions{
					ChatID: chat.ID, CreatedBy: h.user.ID, EditedMessageID: lastUserMsg(ctx, t, h.db, chat.ID).ID,
					Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")},
				})
				require.NoError(t, err)
				waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
				idx := waitForTurns(ctx, t, h.recorder, 2)
				turns := idx[string(chatloop.StageChatTurn)]
				require.Equal(t, string(chatloop.TurnOutcomeAbandoned), spanAttr(t, turns[0], chatloop.AttrTurnOutcome))
				require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, turns[1], chatloop.AttrTurnOutcome))
				require.Equal(t, lastUserMsg(ctx, t, h.db, chat.ID).CreatedAt.UTC(), turns[1].StartTime().UTC())
			})
		}
	})

	t.Run("ErrorQueuePromotions", func(t *testing.T) {
		t.Parallel()
		failWithQueued := func(ctx context.Context, t *testing.T) (harness, database.Chat, database.ChatQueuedMessage) {
			t.Helper()
			started, release := make(chan struct{}), make(chan struct{})
			h := newHarness(t, blockFirst(started, release, chattest.OpenAIErrorResponse(http.StatusBadRequest, "invalid_request_error", "fail")))
			chat := createChatThroughServer(ctx, t, h.db, h.server, h.org.ID, h.user.ID, h.model.ID, "hello")
			testutil.TryReceive(ctx, t, started)
			sent, err := h.server.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: h.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("queued")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue})
			require.NoError(t, err)
			close(release)
			waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusError)
			waitForTurns(ctx, t, h.recorder, 1)
			return h, chat, *sent.QueuedMessage
		}
		t.Run("PromoteFromError", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			h, chat, q := failWithQueued(ctx, t)
			require.NoError(t, h.server.PromoteQueued(ctx, chatd.PromoteQueuedOptions{ChatID: chat.ID, QueuedMessageID: q.ID}))
			waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
			idx := waitForTurns(ctx, t, h.recorder, 2)
			requireQueueWait(t, idx, q.CreatedAt)
			require.Equal(t, lastUserMsg(ctx, t, h.db, chat.ID).CreatedAt.UTC(), idx[string(chatloop.StageChatTurn)][1].StartTime().UTC())
		})
		t.Run("SendFromErrorPromotesHead", func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			h, chat, q := failWithQueued(ctx, t)
			sent, err := h.server.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: h.user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("retry")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue})
			require.NoError(t, err)
			waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
			idx := waitForTurns(ctx, t, h.recorder, 3)
			qws := idx[string(chatloop.StageQueueWait)]
			require.Len(t, qws, 2)
			starts := []time.Time{qws[0].StartTime().UTC(), qws[1].StartTime().UTC()}
			require.Contains(t, starts, q.CreatedAt.UTC())
			require.Contains(t, starts, sent.QueuedMessage.CreatedAt.UTC())
			for _, qw := range qws {
				require.False(t, qw.Parent().IsValid())
			}
		})
	})

	t.Run("RequiresActionEndsTurn", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		var calls atomic.Int32
		h := newHarness(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			if calls.Add(1) == 1 {
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("my_dynamic_tool", `{"query":"test"}`))
			}
			return textResp()
		})
		chat, err := h.server.CreateChat(ctx, chatd.CreateOptions{
			OrganizationID: h.org.ID, OwnerID: h.user.ID, Title: "ra-trace", ModelConfigID: h.model.ID,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("call dynamic")}, DynamicTools: dynamicToolJSON(t, "my_dynamic_tool"),
		})
		require.NoError(t, err)
		waiting, callID := waitForRequiresAction(ctx, t, h.db, chat.ID, "my_dynamic_tool")
		waitForTurns(ctx, t, h.recorder, 1)
		require.NoError(t, h.server.SubmitToolResults(ctx, chatd.SubmitToolResultsOptions{
			ChatID: chat.ID, UserID: h.user.ID, ModelConfigID: waiting.LastModelConfigID,
			Results: []codersdk.ToolResult{{ToolCallID: callID, Output: json.RawMessage(`{"ok":true}`)}},
		}))
		waitForChatStatus(ctx, t, h.db, chat.ID, database.ChatStatusWaiting)
		idx := waitForTurns(ctx, t, h.recorder, 2)
		var subAt time.Time
		for _, m := range chatMessages(ctx, t, h.db, chat.ID) {
			if m.Role == database.ChatMessageRoleTool {
				subAt = m.CreatedAt
			}
		}
		require.False(t, subAt.IsZero())
		turns := idx[string(chatloop.StageChatTurn)]
		require.Equal(t, lastUserMsg(ctx, t, h.db, chat.ID).CreatedAt.UTC(), turns[0].StartTime().UTC())
		require.Equal(t, subAt.UTC(), turns[1].StartTime().UTC())
		stepByAction(t, childrenOf(idx, chatloop.StageGenerationStep, turns[0]), "enter_requires_action")
		for _, tr := range turns {
			require.Equal(t, string(chatloop.TurnOutcomeCompleted), spanAttr(t, tr, chatloop.AttrTurnOutcome))
			require.Equal(t, tr.StartTime(), childOf(t, idx, chatloop.StageAcquisition, tr).StartTime())
		}
	})
}
