package messagepartbuffer_test

import (
	"context"
	"encoding/json"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func epKey() messagepartbuffer.Key {
	return messagepartbuffer.Key{ChatID: uuid.New(), HistoryVersion: 1, GenerationAttempt: 1}
}

func addText(t *testing.T, b *messagepartbuffer.Buffer, k messagepartbuffer.Key, s string) {
	t.Helper()
	require.NoError(t, b.AddPart(k, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText(s)))
}

func recvPart(t *testing.T, ch <-chan messagepartbuffer.Part) messagepartbuffer.Part {
	t.Helper()
	select {
	case p, ok := <-ch:
		require.True(t, ok)
		return p
	case <-time.After(testutil.WaitLong):
		t.Fatal("timed out waiting for buffered part")
		return messagepartbuffer.Part{}
	}
}

func assertClosed[T any](t *testing.T, ch <-chan T) {
	t.Helper()
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-time.After(testutil.WaitLong):
			t.Fatal("timed out waiting for channel close")
		}
	}
}

func TestBuffer_EpisodeLifecycleAndLimits(t *testing.T) {
	t.Parallel()

	t.Run("CRUDAndContiguousSeq", func(t *testing.T) {
		t.Parallel()
		b := messagepartbuffer.New(messagepartbuffer.Options{})
		defer b.Close()

		missing := epKey()
		require.ErrorIs(t, b.AddPart(missing, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("x")), messagepartbuffer.ErrEpisodeNotFound)
		_, err := b.GetParts(missing)
		require.ErrorIs(t, err, messagepartbuffer.ErrEpisodeNotFound)

		k := epKey()
		require.NoError(t, b.CreateEpisode(k))
		require.ErrorIs(t, b.CreateEpisode(k), messagepartbuffer.ErrEpisodeExists)
		for _, s := range []string{"a", "b", "c"} {
			addText(t, b, k, s)
		}
		parts, err := b.GetParts(k)
		require.NoError(t, err)
		require.Len(t, parts, 3)
		require.Equal(t, []int64{1, 2, 3}, []int64{parts[0].Seq, parts[1].Seq, parts[2].Seq})
		require.Equal(t, codersdk.ChatMessageRoleAssistant, parts[0].Role)
		require.Equal(t, codersdk.ChatMessageText("a"), parts[0].MessagePart)

		require.NoError(t, b.CloseEpisode(k))
		require.NoError(t, b.CloseEpisode(k)) // idempotent

		// Closing missing episode creates an empty closed episode.
		implicit := epKey()
		require.NoError(t, b.CloseEpisode(implicit))
		parts, err = b.GetParts(implicit)
		require.NoError(t, err)
		require.Empty(t, parts)
		require.ErrorIs(t, b.AddPart(implicit, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("tail")), messagepartbuffer.ErrEpisodeClosed)
	})

	t.Run("ByteLimitJSONAccounting", func(t *testing.T) {
		t.Parallel()
		part := codersdk.ChatMessageText("hello")
		data, err := json.Marshal(struct {
			Seq  int64                    `json:"seq"`
			Role codersdk.ChatMessageRole `json:"role"`
			Part codersdk.ChatMessagePart `json:"part"`
		}{1, codersdk.ChatMessageRoleAssistant, part})
		require.NoError(t, err)

		b := messagepartbuffer.New(messagepartbuffer.Options{MaxEpisodeBytes: int64(len(data))})
		defer b.Close()
		k := epKey()
		require.NoError(t, b.CreateEpisode(k))
		addText(t, b, k, "hello")
		require.ErrorIs(t, b.AddPart(k, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("too much")), messagepartbuffer.ErrEpisodeFull)

		bTiny := messagepartbuffer.New(messagepartbuffer.Options{MaxEpisodeBytes: 1})
		defer bTiny.Close()
		k2 := epKey()
		require.NoError(t, bTiny.CreateEpisode(k2))
		require.ErrorIs(t, bTiny.AddPart(k2, codersdk.ChatMessageRoleAssistant, part), messagepartbuffer.ErrEpisodeFull)
		got, err := bTiny.GetParts(k2)
		require.NoError(t, err)
		require.Empty(t, got)
	})
}

func TestBuffer_ModelInvocationAndToolCompletions(t *testing.T) {
	t.Parallel()

	t.Run("ModelInvokedAt", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t)
		b := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock})
		defer b.Close()

		k := epKey()
		require.Zero(t, b.ModelInvokedAt(k))
		require.ErrorIs(t, b.StartModelInvocation(k), messagepartbuffer.ErrEpisodeNotFound)

		require.NoError(t, b.CreateEpisode(k))
		require.Zero(t, b.ModelInvokedAt(k))
		clock.Advance(time.Second)
		require.NoError(t, b.StartModelInvocation(k))
		require.Equal(t, clock.Now(), b.ModelInvokedAt(k))
		clock.Advance(time.Second)
		require.NoError(t, b.StartModelInvocation(k))
		invokedAt := clock.Now()
		require.Equal(t, invokedAt, b.ModelInvokedAt(k))

		clock.Advance(1500 * time.Millisecond)
		require.NoError(t, b.CloseEpisode(k))
		require.ErrorIs(t, b.StartModelInvocation(k), messagepartbuffer.ErrEpisodeClosed)
		require.Equal(t, invokedAt, b.ModelInvokedAt(k))

		noStream := epKey()
		require.NoError(t, b.CreateEpisode(noStream))
		require.NoError(t, b.CloseEpisode(noStream))
		require.Zero(t, b.ModelInvokedAt(noStream))

		implicit := epKey()
		require.NoError(t, b.CloseEpisode(implicit))
		require.Zero(t, b.ModelInvokedAt(implicit))
	})

	t.Run("ToolCompletions", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t)
		b := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock})
		defer b.Close()

		k := epKey()
		require.Nil(t, b.ToolCompletions(k))
		require.ErrorIs(t, b.RecordToolStart(k, 0, clock.Now()), messagepartbuffer.ErrEpisodeNotFound)
		require.ErrorIs(t, b.RecordToolCompletion(k, 0, clock.Now()), messagepartbuffer.ErrEpisodeNotFound)

		require.NoError(t, b.CreateEpisode(k))
		require.Empty(t, b.ToolCompletions(k))
		require.NoError(t, b.RecordToolCompletion(k, 2, clock.Now()))
		require.Empty(t, b.ToolCompletions(k))

		clock.Advance(time.Second)
		s2 := clock.Now()
		require.NoError(t, b.RecordToolStart(k, 2, s2))
		clock.Advance(time.Second)
		s1 := clock.Now()
		require.NoError(t, b.RecordToolStart(k, 1, s1))
		clock.Advance(time.Second)
		require.NoError(t, b.RecordToolStart(k, 2, clock.Now()))  // dup ignored
		require.NoError(t, b.RecordToolStart(k, -1, clock.Now())) // invalid ignored
		require.Equal(t, map[int]messagepartbuffer.ToolCompletion{1: {StartedAt: s1}, 2: {StartedAt: s2}}, b.ToolCompletions(k))

		clock.Advance(time.Second)
		c2 := clock.Now()
		require.NoError(t, b.RecordToolCompletion(k, 2, c2))
		clock.Advance(2 * time.Second)
		c1 := clock.Now()
		require.NoError(t, b.RecordToolCompletion(k, 1, c1))
		require.NoError(t, b.RecordToolCompletion(k, 5, clock.Now())) // unstarted ignored

		got := b.ToolCompletions(k)
		require.Equal(t, map[int]messagepartbuffer.ToolCompletion{
			1: {StartedAt: s1, CompletedAt: c1},
			2: {StartedAt: s2, CompletedAt: c2},
		}, got)
		// Returned map is a defensive copy.
		cp := got[2]
		cp.CompletedAt = clock.Now()
		got[2] = cp
		require.Equal(t, c2, b.ToolCompletions(k)[2].CompletedAt)

		require.NoError(t, b.CloseEpisode(k))
		require.ErrorIs(t, b.RecordToolStart(k, 0, clock.Now()), messagepartbuffer.ErrEpisodeClosed)
		require.ErrorIs(t, b.RecordToolCompletion(k, 0, clock.Now()), messagepartbuffer.ErrEpisodeClosed)
	})
}

func TestBuffer_Subscriptions(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)

	t.Run("ReplayLiveClosedAndBursty", func(t *testing.T) {
		t.Parallel()
		b := messagepartbuffer.New(messagepartbuffer.Options{})
		defer b.Close()

		// Replay + live + bursty order.
		k := epKey()
		require.NoError(t, b.CreateEpisode(k))
		addText(t, b, k, "before")
		ch, cancel, err := b.SubscribeToEpisode(ctx, k)
		require.NoError(t, err)
		defer cancel()
		require.Equal(t, "before", recvPart(t, ch).MessagePart.Text)
		for i := range 8 {
			addText(t, b, k, string(rune('a'+i)))
		}
		for i := range 8 {
			require.Equal(t, string(rune('a'+i)), recvPart(t, ch).MessagePart.Text)
		}

		// Closed episode replays then closes.
		require.NoError(t, b.CloseEpisode(k))
		ch2, cancel2, err := b.SubscribeToEpisode(ctx, k)
		require.NoError(t, err)
		defer cancel2()
		require.Equal(t, "before", recvPart(t, ch2).MessagePart.Text)
		assertClosed(t, ch2)
	})

	t.Run("SubscribeBeforeCreateAndReclaim", func(t *testing.T) {
		t.Parallel()
		b := messagepartbuffer.New(messagepartbuffer.Options{})
		defer b.Close()

		// Subscribe before create waits, then receives.
		k := epKey()
		ch, cancel, err := b.SubscribeToEpisode(ctx, k)
		require.NoError(t, err)
		defer cancel()
		select {
		case p := <-ch:
			t.Fatalf("unexpected part before create: %+v", p)
		default:
		}
		require.NoError(t, b.CreateEpisode(k))
		addText(t, b, k, "live")
		require.Equal(t, "live", recvPart(t, ch).MessagePart.Text)

		// Canceled before create reclaims episode and still allows future CreateEpisode.
		k2 := epKey()
		cctx, ccancel := context.WithCancel(context.Background())
		ch2, cancelSub2, err := b.SubscribeToEpisode(cctx, k2)
		require.NoError(t, err)
		ccancel()
		assertClosed(t, ch2)
		cancelSub2()
		_, err = b.GetParts(k2)
		require.ErrorIs(t, err, messagepartbuffer.ErrEpisodeNotFound)
		require.NoError(t, b.CreateEpisode(k2))

		// CancelSub without create reclaims episode.
		k3 := epKey()
		ch3, cancelSub3, err := b.SubscribeToEpisode(ctx, k3)
		require.NoError(t, err)
		cancelSub3()
		assertClosed(t, ch3)
		_, err = b.GetParts(k3)
		require.ErrorIs(t, err, messagepartbuffer.ErrEpisodeNotFound)

		// Buffer close closes pending subscription and rejects further operations.
		k4 := epKey()
		ch4, cancel4, err := b.SubscribeToEpisode(ctx, k4)
		require.NoError(t, err)
		defer cancel4()
		b.Close()
		assertClosed(t, ch4)
		require.ErrorIs(t, b.CreateEpisode(k4), messagepartbuffer.ErrMessagePartBufferClosed)
	})
}

func TestBuffer_GCAndSendTimeouts(t *testing.T) {
	t.Parallel()

	t.Run("GCRetainedSubscriberDoesNotBlockOtherExpired", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t)
		trap := clock.Trap().NewTimer("message-part-buffer", "subscriber-send")
		defer trap.Close()
		b := messagepartbuffer.New(messagepartbuffer.Options{
			Clock: clock, ClosedEpisodeRetention: time.Minute, SubscriberSendTimeout: 10 * time.Minute,
		})
		defer b.Close()
		retained, collected := epKey(), epKey()
		require.NoError(t, b.CreateEpisode(retained))
		addText(t, b, retained, "held")
		require.NoError(t, b.CreateEpisode(collected))
		addText(t, b, collected, "collect")
		ctx := testutil.Context(t, testutil.WaitLong)
		ch, cancel, err := b.SubscribeToEpisode(ctx, retained)
		require.NoError(t, err)
		require.NoError(t, b.CloseEpisode(retained))
		require.NoError(t, b.CloseEpisode(collected))
		trap.MustWait(ctx).MustRelease(ctx)
		clock.Advance(time.Minute).MustWait(ctx)
		clock.Advance(time.Second).MustWait(ctx)

		_, err = b.GetParts(retained)
		require.NoError(t, err)
		_, err = b.GetParts(collected)
		require.ErrorIs(t, err, messagepartbuffer.ErrEpisodeNotFound)

		cancel()
		assertClosed(t, ch)
		_, err = b.GetParts(retained)
		require.ErrorIs(t, err, messagepartbuffer.ErrEpisodeNotFound)
	})

	t.Run("SendTimeoutsAndOpenCatchUp", func(t *testing.T) {
		t.Parallel()
		const timeout = time.Second

		synctest.Test(t, func(t *testing.T) {
			clock := quartz.NewMock(t)
			b := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock, SubscriberSendTimeout: timeout})
			defer b.Close()
			ctx := testutil.Context(t, testutil.WaitLong)

			// 1. Waiting at close: open wait doesn't count; times out after close, then GC reclaims.
			k1 := epKey()
			require.NoError(t, b.CreateEpisode(k1))
			addText(t, b, k1, "blocked")
			alive, cA, err := b.SubscribeToEpisode(ctx, k1)
			require.NoError(t, err)
			defer cA()
			dropped, cD, err := b.SubscribeToEpisode(ctx, k1)
			require.NoError(t, err)
			defer cD()
			synctest.Wait()
			clock.Advance(timeout).MustWait(ctx)
			require.NoError(t, b.CloseEpisode(k1))
			synctest.Wait()
			clock.Advance(timeout - time.Millisecond).MustWait(ctx)
			synctest.Wait()
			require.Equal(t, "blocked", recvPart(t, alive).MessagePart.Text)
			clock.Advance(time.Millisecond).MustWait(ctx)
			synctest.Wait()
			assertClosed(t, dropped)
			for range 2 {
				_, w := clock.AdvanceNext()
				w.MustWait(ctx)
				synctest.Wait()
			}
			require.Equal(t, 0, b.EpisodeCount())

			// 2. Second part sent after close also times out.
			k2 := epKey()
			require.NoError(t, b.CreateEpisode(k2))
			addText(t, b, k2, "first")
			addText(t, b, k2, "second")
			a2, cA2, err := b.SubscribeToEpisode(ctx, k2)
			require.NoError(t, err)
			defer cA2()
			d2, cD2, err := b.SubscribeToEpisode(ctx, k2)
			require.NoError(t, err)
			defer cD2()
			synctest.Wait()
			require.NoError(t, b.CloseEpisode(k2))
			synctest.Wait()
			require.Equal(t, "first", recvPart(t, a2).MessagePart.Text)
			require.Equal(t, "first", recvPart(t, d2).MessagePart.Text)
			synctest.Wait()
			clock.Advance(timeout - time.Millisecond).MustWait(ctx)
			synctest.Wait()
			require.Equal(t, "second", recvPart(t, a2).MessagePart.Text)
			clock.Advance(time.Millisecond).MustWait(ctx)
			synctest.Wait()
			assertClosed(t, d2)

			// 3. Slow subscriber of open episode catches up without dropping.
			k3 := epKey()
			require.NoError(t, b.CreateEpisode(k3))
			ch3, c3, err := b.SubscribeToEpisode(ctx, k3)
			require.NoError(t, err)
			defer c3()
			for _, s := range []string{"a", "b", "c"} {
				addText(t, b, k3, s)
			}
			synctest.Wait()
			clock.Advance(timeout).MustWait(ctx)
			synctest.Wait()
			addText(t, b, k3, "d")
			for _, want := range []string{"a", "b", "c", "d"} {
				require.Equal(t, want, recvPart(t, ch3).MessagePart.Text)
			}
		})
	})

	t.Run("WaitingSendEndsOnShutdownAndCancel", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name string
			end  func(*messagepartbuffer.Buffer, func(), context.CancelFunc)
		}{
			{"BufferClose", func(b *messagepartbuffer.Buffer, _ func(), _ context.CancelFunc) { b.Close() }},
			{"CancelSubscription", func(_ *messagepartbuffer.Buffer, cs func(), _ context.CancelFunc) { cs() }},
			{"CancelContext", func(_ *messagepartbuffer.Buffer, _ func(), cc context.CancelFunc) { cc() }},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				synctest.Test(t, func(t *testing.T) {
					b := messagepartbuffer.New(messagepartbuffer.Options{Clock: quartz.NewMock(t)})
					defer b.Close()
					k := epKey()
					require.NoError(t, b.CreateEpisode(k))
					addText(t, b, k, "blocked")
					cctx, cc := context.WithCancel(context.Background())
					defer cc()
					ch, cs, err := b.SubscribeToEpisode(cctx, k)
					require.NoError(t, err)
					defer cs()
					synctest.Wait()
					tc.end(b, cs, cc)
					assertClosed(t, ch)
				})
			})
		}
	})
}
