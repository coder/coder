package chatd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestActiveServer_RetryStatePersistedDuringBackoff(t *testing.T) {
	t.Parallel()

	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	retryTrap := clock.Trap().NewTimer("chatworker", "generation-retry")
	defer retryTrap.Close()
	sink := testutil.NewFakeSink(t)
	var calls atomic.Int32
	env := newChatEnv(t,
		withOpenAIProvider("openai", func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
			if calls.Add(1) == 1 {
				return chattest.OpenAIRateLimitResponse()
			}
			return chattest.OpenAIStreamingResponse(openAITextChunksWithStop("recovered")...)
		}),
		withServerConfig(func(cfg *chatd.Config) {
			cfg.Clock = clock
			cfg.Logger = sink.Logger()
		}),
	)

	chat := env.createChat("hello")
	withRetry := waitForChatRetryState(env.ctx, t, env.db, chat.ID)
	require.Equal(t, database.ChatStatusRunning, withRetry.Status)
	require.True(t, withRetry.RetryState.Valid)
	require.Equal(t, withRetry.SnapshotVersion, withRetry.RetryStateVersion)
	require.Equal(t, int64(1), withRetry.GenerationAttempt)

	var retryPayload codersdk.ChatStreamRetry
	require.NoError(t, json.Unmarshal(withRetry.RetryState.RawMessage, &retryPayload))
	require.Equal(t, 1, retryPayload.Attempt)
	require.Equal(t, int64(1000), retryPayload.DelayMs)
	require.Equal(t, "OpenAI is rate limiting requests.", retryPayload.Error)
	require.Equal(t, codersdk.ChatErrorKindRateLimit, retryPayload.Kind)
	require.Equal(t, "openai", retryPayload.Provider)
	require.Equal(t, 429, retryPayload.StatusCode)
	require.False(t, retryPayload.RetryingAt.IsZero())

	retryTimer := retryTrap.MustWait(env.ctx)
	retryTimer.MustRelease(env.ctx)
	advanceMockClockBy(env.ctx, t, clock, retryTimer.Duration)
	waitUntilProviderCall(env.ctx, t, &calls, 2)
	env.waitStatus(chat.ID, database.ChatStatusWaiting)
	require.Equal(t, int32(2), calls.Load())
	latest := env.getChat(chat.ID)
	require.False(t, latest.RetryState.Valid)
	entries := retryEntriesWithMessage(sink, "chat generation retrying")
	require.Len(t, entries, 1)
	require.Equal(t, "generate_assistant", retrySinkFieldValue(t, entries[0].Fields, "action"))
	require.Equal(t, "openai", retrySinkFieldValue(t, entries[0].Fields, "provider"))
	require.Equal(t, "429", retrySinkFieldValue(t, entries[0].Fields, "status_code"))
	require.Greater(t, latest.RetryStateVersion, withRetry.RetryStateVersion)
	messages := env.messages(chat.ID)
	requireTextPart(t, messages[len(messages)-1], "recovered")
}

func TestActiveServer_RetryStreamSilenceTimeoutAndClassification(t *testing.T) {
	t.Parallel()

	t.Run("rate limit retry recovers and records metric", func(t *testing.T) {
		t.Parallel()

		reg := prometheus.NewRegistry()
		var calls atomic.Int32
		env := newChatEnv(t,
			withOpenAIProvider("openai", func(*chattest.OpenAIRequest) chattest.OpenAIResponse {
				if calls.Add(1) == 1 {
					return chattest.OpenAIRateLimitResponse()
				}
				return chattest.OpenAIStreamingResponse(openAITextChunksWithStop("recovered")...)
			}),
			withServerConfig(func(cfg *chatd.Config) {
				cfg.PrometheusRegistry = reg
			}),
		)
		model := dbgen.ChatModelConfig(t, env.db, database.ChatModelConfig{
			Model:          "gpt-4o",
			Enabled:        true,
			CreatedBy:      uuid.NullUUID{UUID: env.user.ID, Valid: true},
			UpdatedBy:      uuid.NullUUID{UUID: env.user.ID, Valid: true},
			OrganizationID: env.org.ID,
		})

		chat := env.createChat("hello", func(o *chatd.CreateOptions) {
			o.ModelConfigID = model.ID
		})
		env.waitStatus(chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(2), calls.Load())
		messages := env.messages(chat.ID)
		requireTextPart(t, messages[len(messages)-1], "recovered")
		requireChatdMetricCounter(t, reg, "coderd_chatd_stream_retries_total", 1, map[string]string{
			"provider": "openai",
			"model":    "gpt-4o",
			"kind":     string(codersdk.ChatErrorKindRateLimit),
		})
	})

	t.Run("silent stream generation retry recovers", func(t *testing.T) {
		t.Parallel()

		// Longer than the 15m task watchdog.
		const streamSilenceTimeout = 20 * time.Minute

		reg := prometheus.NewRegistry()
		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		streamGuardTrap := clock.Trap().AfterFunc("streamSilenceGuard")
		defer streamGuardTrap.Close()
		retryTrap := clock.Trap().NewTimer("chatworker", "generation-retry")
		defer retryTrap.Close()
		sink := testutil.NewFakeSink(t)
		var calls atomic.Int32
		env := newChatEnv(t,
			withOpenAIProvider("openai", func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if calls.Add(1) == 1 {
					<-req.Request.Context().Done()
					return chattest.OpenAIStreamingResponse(openAITextChunksWithStop("timed out")...)
				}
				return chattest.OpenAIStreamingResponse(openAITextChunksWithStop("recovered")...)
			}),
			withServerConfig(func(cfg *chatd.Config) {
				cfg.Clock = clock
				cfg.Logger = sink.Logger()
				cfg.PrometheusRegistry = reg
				cfg.PendingChatAcquireInterval = 30 * time.Minute
				cfg.ChatHeartbeatInterval = 30 * time.Minute
				cfg.StreamSilenceTimeout = streamSilenceTimeout
			}),
		)

		chat := env.createChat("hello")
		firstGuard := streamGuardTrap.MustWait(env.ctx)
		firstGuard.MustRelease(env.ctx)
		require.Equal(t, streamSilenceTimeout, firstGuard.Duration)
		waitUntilProviderCall(env.ctx, t, &calls, 1)
		advanceMockClockBy(env.ctx, t, clock, firstGuard.Duration)
		retryTimer := retryTrap.MustWait(env.ctx)
		retryTimer.MustRelease(env.ctx)
		advanceMockClockBy(env.ctx, t, clock, retryTimer.Duration)
		secondGuard := streamGuardTrap.MustWait(env.ctx)
		secondGuard.MustRelease(env.ctx)
		waitUntilProviderCall(env.ctx, t, &calls, 2)
		env.waitStatus(chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(2), calls.Load())
		messages := env.messages(chat.ID)
		requireTextPart(t, messages[len(messages)-1], "recovered")
		require.Empty(t, retryEntriesWithMessage(sink, "chatworker task retrying"))
		entries := retryEntriesWithMessage(sink, "chat generation retrying")
		require.NotEmpty(t, entries)
		require.Equal(t, "generate_assistant", retrySinkFieldValue(t, entries[0].Fields, "action"))
		require.Equal(t, string(codersdk.ChatErrorKindStreamSilenceTimeout), retrySinkFieldValue(t, entries[0].Fields, "error_kind"))
		require.Equal(t, "openai", retrySinkFieldValue(t, entries[0].Fields, "provider"))
		requireChatdMetricCounter(t, reg, "coderd_chatd_stream_retries_total", 1, map[string]string{
			"provider": "openai",
			"model":    env.model.Model,
			"kind":     string(codersdk.ChatErrorKindStreamSilenceTimeout),
		})
	})

	t.Run("disabled stream silence timeout never cancels a silent stream", func(t *testing.T) {
		t.Parallel()

		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		var calls atomic.Int32
		unblock := make(chan struct{})
		env := newChatEnv(t,
			withOpenAIProvider("openai", func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				calls.Add(1)
				select {
				case <-unblock:
				case <-req.Request.Context().Done():
				}
				return chattest.OpenAIStreamingResponse(openAITextChunksWithStop("done")...)
			}),
			withServerConfig(func(cfg *chatd.Config) {
				cfg.Clock = clock
				cfg.PendingChatAcquireInterval = 30 * time.Minute
				cfg.ChatHeartbeatInterval = 30 * time.Minute
				cfg.StreamSilenceTimeout = chatloop.StreamSilenceTimeoutDisabled
			}),
		)

		chat := env.createChat("hello")
		waitUntilProviderCall(env.ctx, t, &calls, 1)
		// Past the 15m task watchdog.
		advanceMockClockBy(env.ctx, t, clock, 16*time.Minute)
		close(unblock)
		env.waitStatus(chat.ID, database.ChatStatusWaiting)
		require.Equal(t, int32(1), calls.Load())
		messages := env.messages(chat.ID)
		requireTextPart(t, messages[len(messages)-1], "done")
	})
}

func retryEntriesWithMessage(sink *testutil.FakeSink, message string) []slog.SinkEntry {
	return sink.Entries(func(e slog.SinkEntry) bool { return e.Message == message })
}

func retrySinkFieldValue(t *testing.T, fields slog.Map, name string) string {
	t.Helper()
	value, ok := sinkFieldValue(fields, name)
	require.True(t, ok, "missing log field %q", name)
	return fmt.Sprint(value)
}

func waitForChatRetryState(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID) database.Chat {
	t.Helper()
	var chat database.Chat
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		latest, err := db.GetChatByID(ctx, chatID)
		if err != nil {
			return false
		}
		chat = latest
		return latest.RetryState.Valid
	}, testutil.IntervalFast)
	return chat
}

func waitUntilProviderCall(ctx context.Context, t *testing.T, calls *atomic.Int32, want int32) {
	t.Helper()
	testutil.Eventually(ctx, t, func(context.Context) bool {
		return calls.Load() >= want
	}, testutil.IntervalFast)
}

func advanceMockClockBy(ctx context.Context, t *testing.T, clock *quartz.Mock, d time.Duration) {
	t.Helper()
	for remaining := d; remaining > 0; {
		next, ok := clock.Peek()
		require.True(t, ok, "no pending clock event while advancing %s", remaining)
		if next > remaining {
			clock.Advance(remaining).MustWait(ctx)
			return
		}
		_, waiter := clock.AdvanceNext()
		waiter.MustWait(ctx)
		remaining -= next
	}
}

func openAITextChunksWithStop(deltas ...string) []chattest.OpenAIChunk {
	chunks := chattest.OpenAITextChunks(deltas...)
	if len(chunks) == 0 {
		return nil
	}
	chunks[len(chunks)-1].Choices[0].FinishReason = "stop"
	return chunks
}
