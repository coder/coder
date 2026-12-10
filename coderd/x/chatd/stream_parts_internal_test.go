package chatd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type writeCountingServerTransport struct {
	streamPartsServerTransport
	writes atomic.Int64
}

func (c *writeCountingServerTransport) WriteEvents(ctx context.Context, events []codersdk.ChatStreamEvent) error {
	c.writes.Add(1)
	return c.streamPartsServerTransport.WriteEvents(ctx, events)
}

func TestStreamPartsEndpointAndDialers(t *testing.T) {
	t.Parallel()

	newEndpoint := func(t *testing.T) (uuid.UUID, *messagepartbuffer.Buffer, streamPartsEndpoint) {
		t.Helper()
		chatID := uuid.New()
		buf := messagepartbuffer.New(messagepartbuffer.Options{})
		t.Cleanup(buf.Close)
		return chatID, buf, streamPartsEndpoint{chatID: chatID, buffer: buf, logger: slogtest.Make(t, nil)}
	}

	t.Run("ReplayLiveReselectAndMissingEpisodes", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		chatID, buf, ep := newEndpoint(t)
		srvT, cliT := newStreamPartsChannelTransportPair()
		done := serveStreamPartsEndpoint(ctx, t, ep, srvT)
		defer func() { require.NoError(t, cliT.Close()); <-done }()

		k1 := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 1, GenerationAttempt: 1}
		k2 := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 2, GenerationAttempt: 1}
		require.NoError(t, buf.CreateEpisode(k1))
		require.NoError(t, buf.AddPart(k1, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("replayed")))
		require.NoError(t, buf.CreateEpisode(k2))
		require.NoError(t, buf.AddPart(k2, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("second")))

		require.NoError(t, cliT.WriteControl(ctx, streamPartsControl{HistoryVersion: 1, GenerationAttempt: 1}))
		got := readStreamPartsTransportBatch(ctx, t, cliT)
		require.Equal(t, "replayed", got[0].MessagePart.Part.Text)
		require.Equal(t, int64(1), got[0].MessagePart.Seq)

		require.NoError(t, buf.AddPart(k1, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("live")))
		got = readStreamPartsTransportBatch(ctx, t, cliT)
		require.Equal(t, "live", got[0].MessagePart.Part.Text)
		require.Equal(t, int64(2), got[0].MessagePart.Seq)

		// Reselect cancels k1 and streams k2.
		require.NoError(t, cliT.WriteControl(ctx, streamPartsControl{HistoryVersion: 2, GenerationAttempt: 1}))
		require.Equal(t, "second", readStreamPartsTransportBatch(ctx, t, cliT)[0].MessagePart.Part.Text)
		require.NoError(t, buf.AddPart(k1, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("ignored")))
		require.NoError(t, buf.AddPart(k2, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("second-live")))
		require.Equal(t, "second-live", readStreamPartsTransportBatch(ctx, t, cliT)[0].MessagePart.Part.Text)

		// Waits for missing episode, then reselects while missing.
		k3 := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 9, GenerationAttempt: 2}
		require.NoError(t, cliT.WriteControl(ctx, streamPartsControl{HistoryVersion: 9, GenerationAttempt: 2}))
		require.NoError(t, buf.CreateEpisode(k3))
		require.NoError(t, buf.AddPart(k3, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("eventual")))
		require.Equal(t, "eventual", readStreamPartsTransportBatch(ctx, t, cliT)[0].MessagePart.Part.Text)

		k4 := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 11, GenerationAttempt: 1}
		require.NoError(t, cliT.WriteControl(ctx, streamPartsControl{HistoryVersion: 10, GenerationAttempt: 1}))
		require.NoError(t, cliT.WriteControl(ctx, streamPartsControl{HistoryVersion: 11, GenerationAttempt: 1}))
		require.NoError(t, buf.CreateEpisode(k4))
		require.NoError(t, buf.AddPart(k4, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("selected")))
		require.Equal(t, "selected", readStreamPartsTransportBatch(ctx, t, cliT)[0].MessagePart.Part.Text)
	})

	t.Run("LatestSelectionWinsWhileBlocked", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		chatID, buf, ep := newEndpoint(t)
		srvT, cliT := newStreamPartsChannelTransportPair()
		pipe := srvT.(streamPartsChannelServerTransport).pipe
		counting := &writeCountingServerTransport{streamPartsServerTransport: srvT}
		done := serveStreamPartsEndpoint(ctx, t, ep, counting)
		defer func() { require.NoError(t, cliT.Close()); <-done }()

		blocking := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 1, GenerationAttempt: 1}
		require.NoError(t, buf.CreateEpisode(blocking))
		for range cap(pipe.eventsCh) + 1 {
			require.NoError(t, buf.AddPart(blocking, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("blocking")))
		}
		var keys []messagepartbuffer.Key
		for i := range int64(16) {
			k := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: i + 2, GenerationAttempt: 1}
			keys = append(keys, k)
			require.NoError(t, buf.CreateEpisode(k))
			require.NoError(t, buf.AddPart(k, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("stale")))
		}
		latest := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 18, GenerationAttempt: 1}
		require.NoError(t, buf.CreateEpisode(latest))
		require.NoError(t, buf.AddPart(latest, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("latest")))

		require.NoError(t, cliT.WriteControl(ctx, streamPartsControl{HistoryVersion: 1, GenerationAttempt: 1}))
		require.True(t, testutil.Eventually(ctx, t, func(context.Context) bool { return counting.writes.Load() == int64(cap(pipe.eventsCh))+1 }, testutil.IntervalFast))
		for _, k := range append(keys, latest) {
			require.NoError(t, cliT.WriteControl(ctx, streamPartsControl{HistoryVersion: k.HistoryVersion, GenerationAttempt: k.GenerationAttempt}))
			require.True(t, testutil.Eventually(ctx, t, func(context.Context) bool { return len(pipe.controlCh) == 0 }, testutil.IntervalFast))
		}
		for {
			if got := readStreamPartsTransportBatch(ctx, t, cliT); got[0].MessagePart.HistoryVersion == latest.HistoryVersion {
				require.Equal(t, "latest", got[0].MessagePart.Part.Text)
				return
			}
		}
	})

	t.Run("ClientDisconnectWebSocketAndLocalDialer", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		chatID, buf, ep := newEndpoint(t)
		srvT, cliT := newStreamPartsChannelTransportPair()
		done := serveStreamPartsEndpoint(ctx, t, ep, srvT)
		require.NoError(t, cliT.Close())
		select {
		case <-done:
		case <-ctx.Done():
			t.Fatal("endpoint did not exit")
		}

		// WebSocket raw + JSON session.
		srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { _ = ep.serveWebSocket(rw, r) }))
		defer srv.Close()
		k1 := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 1, GenerationAttempt: 1}
		require.NoError(t, buf.CreateEpisode(k1))
		require.NoError(t, buf.AddPart(k1, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("ws")))

		conn1, resp1, err := websocket.Dial(ctx, srv.URL, nil)
		require.NoError(t, err)
		if resp1 != nil && resp1.Body != nil {
			require.NoError(t, resp1.Body.Close())
		}
		defer conn1.Close(websocket.StatusNormalClosure, "")
		require.NoError(t, wsjson.Write(ctx, conn1, streamPartsControl{HistoryVersion: 1, GenerationAttempt: 1}))
		var wsGot []codersdk.ChatStreamEvent
		require.NoError(t, wsjson.Read(ctx, conn1, &wsGot))
		require.Equal(t, "ws", wsGot[0].MessagePart.Part.Text)

		conn2, resp2, err := websocket.Dial(ctx, srv.URL, nil)
		require.NoError(t, err)
		if resp2 != nil && resp2.Body != nil {
			require.NoError(t, resp2.Body.Close())
		}
		wsSess := NewStreamPartsJSONSession(ctx, conn2)
		defer wsSess.Close()
		require.NoError(t, wsSess.SelectEpisode(ctx, 1, 1))
		require.Equal(t, "ws", readStreamPart(ctx, t, wsSess.Parts()).Part.Text)

		// Local dialer replay, live, close.
		dialer := NewLocalStreamPartsDialer(LocalStreamPartsDialerConfig{Buffer: buf, Logger: slogtest.Make(t, nil)})
		sess, err := dialer(ctx, StreamPartsDialInput{ChatID: chatID, WorkerID: uuid.New()})
		require.NoError(t, err)
		require.NoError(t, sess.SelectEpisode(ctx, 1, 1))
		require.Equal(t, "ws", readStreamPart(ctx, t, sess.Parts()).Part.Text)
		require.NoError(t, buf.AddPart(k1, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("live")))
		require.Equal(t, "live", readStreamPart(ctx, t, sess.Parts()).Part.Text)
		require.NoError(t, sess.Close())
		_, ok := <-sess.Parts()
		require.False(t, ok)

		// streamPartsDialerForServer routing.
		srvW, remW := uuid.New(), uuid.New()
		for _, tc := range []struct {
			remote bool
			wid    uuid.UUID
			want   string
		}{
			{false, remW, "local"}, {true, srvW, "local"}, {true, remW, "remote"}, {true, uuid.Nil, "local"},
		} {
			called := make(chan string, 1)
			local := func(context.Context, StreamPartsDialInput) (StreamPartsSession, error) {
				called <- "local"
				return nil, xerrors.New("local")
			}
			var remote StreamPartsDialer
			if tc.remote {
				remote = func(context.Context, StreamPartsDialInput) (StreamPartsSession, error) {
					called <- "remote"
					return nil, xerrors.New("remote")
				}
			}
			_, _ = streamPartsDialerForServer(srvW, local, remote)(ctx, StreamPartsDialInput{WorkerID: tc.wid})
			require.Equal(t, tc.want, <-called)
		}
	})
}

type fakeDialError struct{ unrecoverable bool }

func (fakeDialError) Error() string           { return "fake dial error" }
func (e fakeDialError) IsUnrecoverable() bool { return e.unrecoverable }

type selectCountingSession struct {
	StreamPartsSession
	selects *atomic.Int32
}

func (s selectCountingSession) SelectEpisode(ctx context.Context, hv, ga int64) error {
	s.selects.Add(1)
	return s.StreamPartsSession.SelectEpisode(ctx, hv, ga)
}

func TestStreamRelayForwarder(t *testing.T) {
	t.Parallel()

	require.False(t, streamPartsDialUnrecoverable(nil))
	require.False(t, streamPartsDialUnrecoverable(xerrors.New("plain")))
	require.False(t, streamPartsDialUnrecoverable(fakeDialError{}))
	require.True(t, streamPartsDialUnrecoverable(fakeDialError{unrecoverable: true}))
	require.True(t, streamPartsDialUnrecoverable(xerrors.Errorf("wrap: %w", fakeDialError{unrecoverable: true})))

	drainOrdered := func(t *testing.T, ch <-chan StreamPart, checkOrder bool) (int, int64) {
		var count int
		var lastSeq int64
		for {
			synctest.Wait()
			select {
			case p := <-ch:
				if checkOrder {
					require.Equal(t, lastSeq+1, p.Seq)
				}
				lastSeq = p.Seq
				count++
			default:
				return count, lastSeq
			}
		}
	}

	t.Run("DeliversPartsAfterStall", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			const episodeParts, sendTimeout = 1000, 10 * time.Second
			ctx := testutil.Context(t, testutil.WaitLong)
			clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
			buf := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock, SubscriberSendTimeout: sendTimeout})
			defer buf.Close()
			chatID := uuid.New()
			key := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 1, GenerationAttempt: 1}
			require.NoError(t, buf.CreateEpisode(key))
			for i := range episodeParts {
				require.NoError(t, buf.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText(fmt.Sprintf("p%d", i+1))))
			}
			logger := slogtest.Make(t, nil)
			local := NewLocalStreamPartsDialer(LocalStreamPartsDialerConfig{Buffer: buf, Logger: logger})
			var dials atomic.Int32
			relay := newStreamRelayForwarder(chatID, nil, func(ctx context.Context, in StreamPartsDialInput) (StreamPartsSession, error) {
				dials.Add(1)
				return local(ctx, in)
			}, clock, logger)
			defer relay.Close()
			relay.Configure(ctx, streamRelayTarget{workerID: uuid.NullUUID{UUID: uuid.New(), Valid: true}, historyVersion: 1, generationAttempt: 1})
			synctest.Wait()
			require.Equal(t, cap(relay.parts), len(relay.parts))
			clock.Advance(sendTimeout).MustWait(ctx)
			_, last := drainOrdered(t, relay.Parts(), true)
			require.NoError(t, buf.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("live")))
			var seq int64
			for {
				synctest.Wait()
				select {
				case p := <-relay.Parts():
					require.Equal(t, last+1, p.Seq)
					last, seq = p.Seq, p.Seq
				default:
					goto done
				}
			}
		done:
			require.Equal(t, int64(episodeParts+1), seq)
			require.Equal(t, int32(1), dials.Load())
		})
	})

	t.Run("SelectsOnlyChangedTargets", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			const episodeParts = 200
			ctx := testutil.Context(t, testutil.WaitLong)
			clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
			buf := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock})
			defer buf.Close()
			chatID, wID := uuid.New(), uuid.NullUUID{UUID: uuid.New(), Valid: true}
			createEp := func(hv int64) streamRelayTarget {
				k := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: hv, GenerationAttempt: 1}
				require.NoError(t, buf.CreateEpisode(k))
				for i := range episodeParts {
					require.NoError(t, buf.AddPart(k, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText(fmt.Sprintf("p%d", i+1))))
				}
				return streamRelayTarget{workerID: wID, historyVersion: hv, generationAttempt: 1}
			}
			logger := slogtest.Make(t, nil)
			local := NewLocalStreamPartsDialer(LocalStreamPartsDialerConfig{Buffer: buf, Logger: logger})
			var selects atomic.Int32
			relay := newStreamRelayForwarder(chatID, nil, func(ctx context.Context, in StreamPartsDialInput) (StreamPartsSession, error) {
				s, err := local(ctx, in)
				if err != nil {
					return nil, err
				}
				return selectCountingSession{StreamPartsSession: s, selects: &selects}, nil
			}, clock, logger)
			defer relay.Close()
			target := createEp(1)
			total := 0
			for range 10 {
				relay.Configure(ctx, target)
				n, _ := drainOrdered(t, relay.Parts(), false)
				total += n
			}
			require.Equal(t, int32(1), selects.Load())
			require.Equal(t, episodeParts, total)
			relay.Configure(ctx, createEp(2))
			n, _ := drainOrdered(t, relay.Parts(), false)
			require.Equal(t, episodeParts, n)
			require.Equal(t, int32(2), selects.Load())
		})
	})

	t.Run("DeliversLivePartsAfterSameEpisodeReconfigures", func(t *testing.T) {
		t.Parallel()
		synctest.Test(t, func(t *testing.T) {
			const episodeParts = 1000
			ctx := testutil.Context(t, testutil.WaitLong)
			clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
			buf := messagepartbuffer.New(messagepartbuffer.Options{Clock: clock})
			defer buf.Close()
			chatID := uuid.New()
			key := messagepartbuffer.Key{ChatID: chatID, HistoryVersion: 1, GenerationAttempt: 1}
			require.NoError(t, buf.CreateEpisode(key))
			for i := range episodeParts {
				require.NoError(t, buf.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText(fmt.Sprintf("p%d", i+1))))
			}
			logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
			relay := newStreamRelayForwarder(chatID, nil, NewLocalStreamPartsDialer(LocalStreamPartsDialerConfig{Buffer: buf, Logger: logger}), clock, logger)
			defer relay.Close()
			target := streamRelayTarget{workerID: uuid.NullUUID{UUID: uuid.New(), Valid: true}, historyVersion: 1, generationAttempt: 1}
			relay.Configure(ctx, target)
			synctest.Wait()
			require.Equal(t, cap(relay.parts), len(relay.parts))
			for range 1000 {
				relay.Configure(ctx, target)
				select {
				case <-relay.Parts():
				default:
				}
				synctest.Wait()
			}
			drainOrdered(t, relay.Parts(), false)
			require.NoError(t, buf.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("live")))
			_, last := drainOrdered(t, relay.Parts(), false)
			require.Equal(t, int64(episodeParts+1), last)
		})
	})
}

func serveStreamPartsEndpoint(ctx context.Context, t *testing.T, ep streamPartsEndpoint, tr streamPartsServerTransport) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := ep.serve(ctx, tr); err != nil && !streamPartsExpectedTransportClose(err) {
			require.NoError(t, err)
		}
	}()
	return done
}

func readStreamPartsTransportBatch(ctx context.Context, t *testing.T, tr streamPartsClientTransport) []codersdk.ChatStreamEvent {
	t.Helper()
	got, err := tr.ReadEvents(ctx)
	require.NoError(t, err)
	for _, ev := range got {
		require.Equal(t, codersdk.ChatStreamEventTypeMessagePart, ev.Type)
		require.NotNil(t, ev.MessagePart)
	}
	return got
}

func readStreamPart(ctx context.Context, t *testing.T, parts <-chan StreamPart) StreamPart {
	t.Helper()
	select {
	case p, ok := <-parts:
		require.True(t, ok)
		return p
	case <-ctx.Done():
		t.Fatal("timed out waiting for stream part")
		return StreamPart{}
	}
}
