package tailnet

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3/sloggers/slogtest"
	agpl "github.com/coder/coder/v2/tailnet"
	"github.com/coder/coder/v2/tailnet/proto"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

func TestMapperPanic(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	logger := slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})
	bindings := make(chan binding, 1)
	responses := make(chan *proto.CoordinateResponse, 2)
	c := newConnIO(ctx, ctx, logger, bindings, make(chan tunnel, 1), nil,
		make(chan *proto.CoordinateRequest), responses, uuid.New(), t.Name(), agpl.SingleTailnetCoordinateeAuth{})
	t.Cleanup(func() { require.NoError(t, c.Close()) })
	coordinatorID := uuid.New()
	m := &mapper{
		ctx:        c.peerCtx,
		logger:     logger,
		c:          c,
		mappings:   make(chan []mapping),
		heartbeats: &heartbeats{self: coordinatorID},
		// A nil sent map forces a panic when the queued update is recorded.
		sent: nil,
	}
	go m.run()
	peer := uuid.New()
	require.NoError(t, agpl.SendCtx(ctx, m.mappings, []mapping{{
		peer: peer, coordinator: coordinatorID,
		node: &proto.Node{}, kind: proto.CoordinateResponse_PeerUpdate_NODE,
	}}))
	update := testutil.RequireReceive(ctx, t, responses)
	require.Len(t, update.PeerUpdates, 1)
	require.Equal(t, peer[:], update.PeerUpdates[0].Id)
	response := testutil.RequireReceive(ctx, t, responses)
	require.Equal(t, agpl.CloseErrInternal, response.Error)
	select {
	case _, ok := <-responses:
		require.False(t, ok)
	case <-ctx.Done():
		t.Fatal("response channel did not close")
	}
	select {
	case <-c.Done():
	case <-ctx.Done():
		t.Fatal("connection did not close")
	}
	withdrawn := testutil.RequireReceive(ctx, t, bindings)
	require.Equal(t, bKey(c.id), withdrawn.bKey)
	require.Equal(t, proto.CoordinateResponse_PeerUpdate_LOST, withdrawn.kind)
}

// TestMapperResendsUnqueuedPeerUpdates checks that a peer update the peer's
// full response queue rejects is sent with the next mapping after the queue
// drains, and that an update the queue accepted is not sent again.
func TestMapperResendsUnqueuedPeerUpdates(t *testing.T) {
	t.Parallel()

	const (
		nodeKind         = proto.CoordinateResponse_PeerUpdate_NODE
		lostKind         = proto.CoordinateResponse_PeerUpdate_LOST
		disconnectedKind = proto.CoordinateResponse_PeerUpdate_DISCONNECTED
	)
	coordinatorID := uuid.New()
	peerMapping := func(peer uuid.UUID, kind proto.CoordinateResponse_PeerUpdate_Kind, derp int32) mapping {
		return mapping{
			peer: peer, coordinator: coordinatorID,
			node: &proto.Node{PreferredDerp: derp}, kind: kind,
		}
	}
	type wantUpdate struct {
		kind   proto.CoordinateResponse_PeerUpdate_Kind
		reason string
		derp   int32
	}

	peerA := uuid.New()
	// Enough peers that the update is split into more than one response.
	manyPeers := make([]mapping, 1025)
	manyWant := make(map[uuid.UUID]wantUpdate, len(manyPeers))
	for i := range manyPeers {
		manyPeers[i] = peerMapping(uuid.New(), nodeKind, 1)
		manyWant[manyPeers[i].peer] = wantUpdate{kind: nodeKind, reason: "new", derp: 1}
	}
	require.Greater(t, len((&proto.CoordinateResponse{
		PeerUpdates: make([]*proto.CoordinateResponse_PeerUpdate, len(manyPeers)),
	}).Chunked()), 1, "fixture must span more than one response")

	for _, tc := range []struct {
		name string
		// initial is queued while the queue has room.
		initial []mapping
		// changed arrives while the queue has freeSlots left.
		changed   []mapping
		freeSlots int
		want      map[uuid.UUID]wantUpdate
	}{
		{
			name:    "NewPeer",
			changed: []mapping{peerMapping(peerA, nodeKind, 1)},
			want:    map[uuid.UUID]wantUpdate{peerA: {kind: nodeKind, reason: "new", derp: 1}},
		},
		{
			name:    "ChangedNode",
			initial: []mapping{peerMapping(peerA, nodeKind, 1)},
			changed: []mapping{peerMapping(peerA, nodeKind, 2)},
			want:    map[uuid.UUID]wantUpdate{peerA: {kind: nodeKind, reason: "update", derp: 2}},
		},
		{
			name:    "LostPeer",
			initial: []mapping{peerMapping(peerA, nodeKind, 1)},
			changed: []mapping{peerMapping(peerA, lostKind, 1)},
			want:    map[uuid.UUID]wantUpdate{peerA: {kind: lostKind, reason: "lost"}},
		},
		{
			name:    "RemovedPeer",
			initial: []mapping{peerMapping(peerA, nodeKind, 1)},
			changed: []mapping{},
			want:    map[uuid.UUID]wantUpdate{peerA: {kind: disconnectedKind, reason: "disconnected"}},
		},
		{
			// The first response fits and the second does not.
			name:      "PartiallyQueued",
			changed:   manyPeers,
			freeSlots: 1,
			want:      manyWant,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			logger := slogtest.Make(t, nil)
			const queueSize = 3
			responses := make(chan *proto.CoordinateResponse, queueSize)
			c := newConnIO(ctx, ctx, logger, make(chan binding, 1), make(chan tunnel, 1), nil,
				make(chan *proto.CoordinateRequest), responses, uuid.New(), t.Name(), agpl.SingleTailnetCoordinateeAuth{})
			t.Cleanup(func() { require.NoError(t, c.Close()) })
			m := newMapper(c, logger, &heartbeats{self: coordinatorID, clock: quartz.NewMock(t)})

			if tc.initial != nil {
				require.NoError(t, agpl.SendCtx(ctx, m.mappings, tc.initial))
				initial := testutil.RequireReceive(ctx, t, responses)
				require.Len(t, initial.PeerUpdates, len(tc.initial))
			}
			for range queueSize - tc.freeSlots {
				responses <- &proto.CoordinateResponse{}
			}
			require.NoError(t, agpl.SendCtx(ctx, m.mappings, tc.changed))
			// The mapper takes the next mapping only after it has tried to
			// queue the previous update, so that attempt saw the full queue.
			require.NoError(t, agpl.SendCtx(ctx, m.mappings, tc.changed))

			got := make(map[uuid.UUID][]*proto.CoordinateResponse_PeerUpdate)
			collect := func(resp *proto.CoordinateResponse) {
				for _, u := range resp.PeerUpdates {
					id, err := uuid.FromBytes(u.Id)
					require.NoError(t, err)
					got[id] = append(got[id], u)
				}
			}
			// Drain the full queue so the next update fits.
			for range queueSize {
				collect(testutil.RequireReceive(ctx, t, responses))
			}
			require.NoError(t, agpl.SendCtx(ctx, m.mappings, tc.changed))
			// As above, taking this mapping means the mapper has finished
			// queueing every update for the earlier ones, and this one has
			// nothing left to send.
			require.NoError(t, agpl.SendCtx(ctx, m.mappings, tc.changed))
			for len(responses) > 0 {
				collect(<-responses)
			}

			require.Equal(t, len(tc.want), len(got), "peers with updates")
			for id, want := range tc.want {
				updates := got[id]
				require.Len(t, updates, 1, "peer %s", id)
				require.Equal(t, want.kind, updates[0].Kind, "peer %s", id)
				require.Equal(t, want.reason, updates[0].Reason, "peer %s", id)
				if want.kind == nodeKind {
					require.Equal(t, want.derp, updates[0].GetNode().GetPreferredDerp(), "peer %s", id)
				}
			}
		})
	}
}

// TestMapperRetriesUnqueuedPeerUpdates checks that a peer update the peer's
// full response queue rejects is resent once the queue drains, even when no
// further mapping arrives, and that the retry stops once the update is queued.
func TestMapperRetriesUnqueuedPeerUpdates(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitShort)
	logger := slogtest.Make(t, nil)
	mClock := quartz.NewMock(t)
	retryTrap := mClock.Trap().NewTimer("mapper", "retry")
	defer retryTrap.Close()

	const queueSize = 2
	responses := make(chan *proto.CoordinateResponse, queueSize)
	c := newConnIO(ctx, ctx, logger, make(chan binding, 1), make(chan tunnel, 1), nil,
		make(chan *proto.CoordinateRequest), responses, uuid.New(), t.Name(), agpl.SingleTailnetCoordinateeAuth{})
	t.Cleanup(func() { require.NoError(t, c.Close()) })
	coordinatorID := uuid.New()
	m := newMapper(c, logger, &heartbeats{self: coordinatorID, clock: mClock})

	for range queueSize {
		responses <- &proto.CoordinateResponse{}
	}
	peer := uuid.New()
	require.NoError(t, agpl.SendCtx(ctx, m.mappings, []mapping{{
		peer: peer, coordinator: coordinatorID,
		node: &proto.Node{PreferredDerp: 1}, kind: proto.CoordinateResponse_PeerUpdate_NODE,
	}}))

	// The queue is still full when the first retry fires, so the mapper
	// schedules another one that waits at least as long.
	call := retryTrap.MustWait(ctx)
	call.MustRelease(ctx)
	first := call.Duration
	require.Positive(t, first)
	mClock.Advance(first).MustWait(ctx)
	call = retryTrap.MustWait(ctx)
	call.MustRelease(ctx)
	require.GreaterOrEqual(t, call.Duration, first)

	for range queueSize {
		testutil.RequireReceive(ctx, t, responses)
	}
	mClock.Advance(call.Duration).MustWait(ctx)
	update := testutil.RequireReceive(ctx, t, responses)
	require.Len(t, update.PeerUpdates, 1)
	require.Equal(t, peer[:], update.PeerUpdates[0].Id)
	require.Equal(t, "new", update.PeerUpdates[0].Reason)

	// Taking the next mapping means the mapper finished the retry. The
	// mapping changes nothing, so no response or retry follows.
	require.NoError(t, agpl.SendCtx(ctx, m.mappings, m.c.getLatestMapping()))
	_, pending := mClock.Peek()
	require.False(t, pending, "no retry pending after the update is queued")
	require.Empty(t, responses)
}
