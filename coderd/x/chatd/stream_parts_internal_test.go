package chatd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/x/chatd/messagepartbuffer"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

type streamPartsEndpointHarness struct {
	t        *testing.T
	ctx      context.Context
	chatID   uuid.UUID
	buffer   *messagepartbuffer.Buffer
	endpoint streamPartsEndpoint
}

func newStreamPartsEndpointHarness(t *testing.T) *streamPartsEndpointHarness {
	t.Helper()
	chatID := uuid.New()
	buffer := messagepartbuffer.New(messagepartbuffer.Options{})
	t.Cleanup(func() { buffer.Close() })
	return &streamPartsEndpointHarness{
		t:      t,
		ctx:    testutil.Context(t, testutil.WaitShort),
		chatID: chatID,
		buffer: buffer,
		endpoint: streamPartsEndpoint{
			chatID: chatID,
			buffer: buffer,
			logger: slogtest.Make(t, nil),
		},
	}
}

func (h *streamPartsEndpointHarness) startChannel(
	wrap func(streamPartsServerTransport) streamPartsServerTransport,
) (streamPartsClientTransport, *streamPartsChannelPipe, <-chan struct{}) {
	h.t.Helper()
	serverTransport, clientTransport := newStreamPartsChannelTransportPair()
	channelTransport, ok := serverTransport.(streamPartsChannelServerTransport)
	require.True(h.t, ok, "unexpected transport type %T", serverTransport)
	if wrap != nil {
		serverTransport = wrap(serverTransport)
	}
	serveDone := serveStreamPartsEndpoint(h.ctx, h.t, h.endpoint, serverTransport)
	h.t.Cleanup(func() {
		require.NoError(h.t, clientTransport.Close())
		<-serveDone
	})
	return clientTransport, channelTransport.pipe, serveDone
}

func (h *streamPartsEndpointHarness) dialWebSocket() *websocket.Conn {
	h.t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		_ = h.endpoint.serveWebSocket(rw, r)
	}))
	h.t.Cleanup(server.Close)
	conn, resp, err := websocket.Dial(h.ctx, server.URL, nil)
	require.NoError(h.t, err)
	if resp != nil && resp.Body != nil {
		require.NoError(h.t, resp.Body.Close())
	}
	return conn
}

func (h *streamPartsEndpointHarness) key(historyVersion, generationAttempt int64) messagepartbuffer.Key {
	return messagepartbuffer.Key{
		ChatID:            h.chatID,
		HistoryVersion:    historyVersion,
		GenerationAttempt: generationAttempt,
	}
}

func (h *streamPartsEndpointHarness) createEpisode(historyVersion, generationAttempt int64, texts ...string) messagepartbuffer.Key {
	h.t.Helper()
	key := h.key(historyVersion, generationAttempt)
	require.NoError(h.t, h.buffer.CreateEpisode(key))
	for _, text := range texts {
		h.addTextPart(key, text)
	}
	return key
}

func (h *streamPartsEndpointHarness) addTextPart(key messagepartbuffer.Key, text string) {
	h.t.Helper()
	require.NoError(h.t, h.buffer.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText(text)))
}

func (h *streamPartsEndpointHarness) selectEpisode(transport streamPartsClientTransport, key messagepartbuffer.Key) {
	h.t.Helper()
	require.NoError(h.t, transport.WriteControl(h.ctx, streamPartsControl{
		HistoryVersion:    key.HistoryVersion,
		GenerationAttempt: key.GenerationAttempt,
	}))
}

func TestStreamPartsEndpointReplayLiveAndReselect(t *testing.T) {
	t.Parallel()

	h := newStreamPartsEndpointHarness(t)
	clientTransport, _, _ := h.startChannel(nil)

	firstKey := h.createEpisode(1, 1, "replayed")
	secondKey := h.createEpisode(2, 1, "second")

	h.selectEpisode(clientTransport, firstKey)
	got := readStreamPartsTransportBatch(h.ctx, t, clientTransport)
	require.Len(t, got, 1)
	require.Equal(t, "replayed", got[0].MessagePart.Part.Text)
	require.Equal(t, int64(1), got[0].MessagePart.Seq)
	require.Equal(t, int64(1), got[0].MessagePart.HistoryVersion)
	require.Equal(t, int64(1), got[0].MessagePart.GenerationAttempt)

	h.addTextPart(firstKey, "live")
	got = readStreamPartsTransportBatch(h.ctx, t, clientTransport)
	require.Len(t, got, 1)
	require.Equal(t, "live", got[0].MessagePart.Part.Text)
	require.Equal(t, int64(2), got[0].MessagePart.Seq)

	h.selectEpisode(clientTransport, secondKey)
	got = readStreamPartsTransportBatch(h.ctx, t, clientTransport)
	require.Len(t, got, 1)
	require.Equal(t, "second", got[0].MessagePart.Part.Text)
	require.Equal(t, int64(2), got[0].MessagePart.HistoryVersion)

	h.addTextPart(firstKey, "ignored")
	select {
	case <-h.ctx.Done():
		t.Fatal("timed out waiting to verify previous episode was canceled")
	default:
	}
	h.addTextPart(secondKey, "second-live")
	got = readStreamPartsTransportBatch(h.ctx, t, clientTransport)
	require.Equal(t, "second-live", got[0].MessagePart.Part.Text)
}

func TestStreamPartsEndpointMissingEpisode(t *testing.T) {
	t.Parallel()

	t.Run("WaitsForMissingEpisode", func(t *testing.T) {
		t.Parallel()

		h := newStreamPartsEndpointHarness(t)
		clientTransport, _, _ := h.startChannel(nil)

		key := h.key(9, 2)
		h.selectEpisode(clientTransport, key)
		h.createEpisode(9, 2, "eventual")

		got := readStreamPartsTransportBatch(h.ctx, t, clientTransport)
		require.Len(t, got, 1)
		require.Equal(t, "eventual", got[0].MessagePart.Part.Text)
		require.Equal(t, int64(9), got[0].MessagePart.HistoryVersion)
		require.Equal(t, int64(2), got[0].MessagePart.GenerationAttempt)
	})

	t.Run("ReselectsWhileEpisodeMissing", func(t *testing.T) {
		t.Parallel()

		h := newStreamPartsEndpointHarness(t)
		clientTransport, _, _ := h.startChannel(nil)

		h.selectEpisode(clientTransport, h.key(10, 1))
		selectedKey := h.key(11, 1)
		h.selectEpisode(clientTransport, selectedKey)
		h.createEpisode(11, 1, "selected")

		got := readStreamPartsTransportBatch(h.ctx, t, clientTransport)
		require.Len(t, got, 1)
		require.Equal(t, "selected", got[0].MessagePart.Part.Text)
		require.Equal(t, selectedKey.HistoryVersion, got[0].MessagePart.HistoryVersion)
	})
}

type writeCountingServerTransport struct {
	streamPartsServerTransport
	writes atomic.Int64
}

func (c *writeCountingServerTransport) WriteEvents(ctx context.Context, events []codersdk.ChatStreamEvent) error {
	c.writes.Add(1)
	return c.streamPartsServerTransport.WriteEvents(ctx, events)
}

func TestStreamPartsEndpointLatestSelectionWinsWhileBlocked(t *testing.T) {
	t.Parallel()

	h := newStreamPartsEndpointHarness(t)
	var counting *writeCountingServerTransport
	clientTransport, pipe, _ := h.startChannel(func(st streamPartsServerTransport) streamPartsServerTransport {
		counting = &writeCountingServerTransport{streamPartsServerTransport: st}
		return counting
	})

	blockingKey := h.createEpisode(1, 1)
	for range cap(pipe.eventsCh) + 1 {
		h.addTextPart(blockingKey, "blocking")
	}
	// A reader that queued selections in a buffer of fewer than 16 would never
	// take latestKey from the pipe.
	var staleKeys []messagepartbuffer.Key
	for i := range int64(16) {
		staleKeys = append(staleKeys, h.createEpisode(i+2, 1, "stale"))
	}
	latestKey := h.createEpisode(staleKeys[len(staleKeys)-1].HistoryVersion+1, 1, "latest")

	h.selectEpisode(clientTransport, blockingKey)
	// A full eventsCh alone does not show that the serve loop stopped
	// selecting; a started write that cannot finish does.
	require.True(t, testutil.Eventually(h.ctx, t, func(context.Context) bool {
		return counting.writes.Load() == int64(cap(pipe.eventsCh))+1
	}, testutil.IntervalFast))
	// The serve loop is now blocked sending parts. A reader that waited for
	// it would hold the second of these selections and leave the third in
	// the pipe.
	for _, key := range append(staleKeys, latestKey) {
		h.selectEpisode(clientTransport, key)
		require.True(t, testutil.Eventually(h.ctx, t, func(context.Context) bool {
			return len(pipe.controlCh) == 0
		}, testutil.IntervalFast), "selection for history version %d was not read", key.HistoryVersion)
	}

	for {
		got := readStreamPartsTransportBatch(h.ctx, t, clientTransport)
		if got[0].MessagePart.HistoryVersion == latestKey.HistoryVersion {
			require.Equal(t, "latest", got[0].MessagePart.Part.Text)
			return
		}
	}
}

func TestStreamPartsEndpointClientDisconnectCancels(t *testing.T) {
	t.Parallel()

	h := newStreamPartsEndpointHarness(t)
	serverTransport, clientTransport := newStreamPartsChannelTransportPair()
	serveDone := serveStreamPartsEndpoint(h.ctx, t, h.endpoint, serverTransport)
	require.NoError(t, clientTransport.Close())

	select {
	case <-serveDone:
	case <-h.ctx.Done():
		t.Fatal("stream parts endpoint did not exit after client disconnect")
	}
}

func TestStreamPartsEndpointWebSocket(t *testing.T) {
	t.Parallel()

	t.Run("RawConn", func(t *testing.T) {
		t.Parallel()

		h := newStreamPartsEndpointHarness(t)
		h.createEpisode(1, 1, "websocket")
		conn := h.dialWebSocket()
		defer conn.Close(websocket.StatusNormalClosure, "")

		require.NoError(t, wsjson.Write(h.ctx, conn, streamPartsControl{HistoryVersion: 1, GenerationAttempt: 1}))
		var got []codersdk.ChatStreamEvent
		require.NoError(t, wsjson.Read(h.ctx, conn, &got))
		assertStreamPartsBatch(t, got)
		require.Len(t, got, 1)
		require.Equal(t, "websocket", got[0].MessagePart.Part.Text)
	})

	t.Run("JSONSession", func(t *testing.T) {
		t.Parallel()

		h := newStreamPartsEndpointHarness(t)
		key := h.createEpisode(4, 2, "session")
		conn := h.dialWebSocket()
		session := NewStreamPartsJSONSession(h.ctx, conn)
		defer session.Close()

		require.NoError(t, session.SelectEpisode(h.ctx, key.HistoryVersion, key.GenerationAttempt))
		part := readStreamPart(h.ctx, t, session.Parts())
		require.Equal(t, key.HistoryVersion, part.HistoryVersion)
		require.Equal(t, key.GenerationAttempt, part.GenerationAttempt)
		require.Equal(t, int64(1), part.Seq)
		require.Equal(t, "session", part.Part.Text)
	})
}

func TestLocalStreamPartsDialerReplayLiveAndClose(t *testing.T) {
	t.Parallel()

	h := newStreamPartsEndpointHarness(t)
	dialer := NewLocalStreamPartsDialer(LocalStreamPartsDialerConfig{
		Buffer: h.buffer,
		Logger: slogtest.Make(t, nil),
	})
	key := h.createEpisode(3, 1, "replayed")

	session, err := dialer(h.ctx, StreamPartsDialInput{ChatID: h.chatID, WorkerID: uuid.New()})
	require.NoError(t, err)
	require.NoError(t, session.SelectEpisode(h.ctx, key.HistoryVersion, key.GenerationAttempt))

	part := readStreamPart(h.ctx, t, session.Parts())
	require.Equal(t, int64(1), part.Seq)
	require.Equal(t, "replayed", part.Part.Text)

	h.addTextPart(key, "live")
	part = readStreamPart(h.ctx, t, session.Parts())
	require.Equal(t, int64(2), part.Seq)
	require.Equal(t, "live", part.Part.Text)

	require.NoError(t, session.Close())
	select {
	case _, ok := <-session.Parts():
		require.False(t, ok)
	case <-h.ctx.Done():
		t.Fatal("stream parts session did not close")
	}
}

func TestStreamPartsDialerForServer(t *testing.T) {
	t.Parallel()

	serverWorkerID := uuid.New()
	remoteWorkerID := uuid.New()

	cases := []struct {
		name     string
		remote   bool
		workerID uuid.UUID
		want     string
	}{
		{name: "no remote uses local", workerID: remoteWorkerID, want: "local"},
		{name: "same worker uses local", remote: true, workerID: serverWorkerID, want: "local"},
		{name: "different worker uses remote", remote: true, workerID: remoteWorkerID, want: "remote"},
		{name: "nil worker uses local", remote: true, workerID: uuid.Nil, want: "local"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := testutil.Context(t, testutil.WaitShort)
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
			dialer := streamPartsDialerForServer(serverWorkerID, local, remote)
			_, _ = dialer(ctx, StreamPartsDialInput{WorkerID: tc.workerID})
			require.Equal(t, tc.want, <-called)
		})
	}
}

func serveStreamPartsEndpoint(ctx context.Context, t *testing.T, endpoint streamPartsEndpoint, transport streamPartsServerTransport) <-chan struct{} {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := endpoint.serve(ctx, transport)
		if err != nil && !streamPartsExpectedTransportClose(err) {
			require.NoError(t, err)
		}
	}()
	return done
}

func readStreamPartsTransportBatch(ctx context.Context, t *testing.T, transport streamPartsClientTransport) []codersdk.ChatStreamEvent {
	t.Helper()
	got, err := transport.ReadEvents(ctx)
	require.NoError(t, err)
	assertStreamPartsBatch(t, got)
	return got
}

func assertStreamPartsBatch(t *testing.T, got []codersdk.ChatStreamEvent) {
	t.Helper()
	for _, event := range got {
		require.Equal(t, codersdk.ChatStreamEventTypeMessagePart, event.Type)
		require.NotNil(t, event.MessagePart)
	}
}

func readStreamPart(ctx context.Context, t *testing.T, parts <-chan StreamPart) StreamPart {
	t.Helper()
	select {
	case part, ok := <-parts:
		require.True(t, ok)
		return part
	case <-ctx.Done():
		t.Fatal("timed out waiting for stream part")
		return StreamPart{}
	}
}
