package chatd

import (
	"context"
	"fmt"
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
)

type fakeDialError struct {
	unrecoverable bool
}

func (fakeDialError) Error() string           { return "fake dial error" }
func (e fakeDialError) IsUnrecoverable() bool { return e.unrecoverable }

func TestStreamPartsDialUnrecoverable(t *testing.T) {
	t.Parallel()

	require.False(t, streamPartsDialUnrecoverable(nil))
	require.False(t, streamPartsDialUnrecoverable(xerrors.New("plain error")))
	require.False(t, streamPartsDialUnrecoverable(fakeDialError{unrecoverable: false}))
	require.True(t, streamPartsDialUnrecoverable(fakeDialError{unrecoverable: true}))
	require.True(t, streamPartsDialUnrecoverable(xerrors.Errorf("wrapped: %w", fakeDialError{unrecoverable: true})))
}

type streamRelayHarness struct {
	t        *testing.T
	ctx      context.Context
	clock    *quartz.Mock
	buffer   *messagepartbuffer.Buffer
	chatID   uuid.UUID
	workerID uuid.NullUUID
	relay    *streamRelayForwarder
}

func newStreamRelayHarness(
	t *testing.T,
	sendTimeout time.Duration,
	ignoreLogErrors bool,
	wrapDialer func(StreamPartsDialer) StreamPartsDialer,
) *streamRelayHarness {
	t.Helper()
	clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
	buffer := messagepartbuffer.New(messagepartbuffer.Options{
		Clock:                 clock,
		SubscriberSendTimeout: sendTimeout,
	})
	t.Cleanup(func() { buffer.Close() })
	var logOpts *slogtest.Options
	if ignoreLogErrors {
		logOpts = &slogtest.Options{IgnoreErrors: true}
	}
	logger := slogtest.Make(t, logOpts)
	dialer := NewLocalStreamPartsDialer(LocalStreamPartsDialerConfig{
		Buffer: buffer,
		Logger: logger,
	})
	if wrapDialer != nil {
		dialer = wrapDialer(dialer)
	}
	chatID := uuid.New()
	relay := newStreamRelayForwarder(chatID, nil, dialer, clock, logger)
	t.Cleanup(func() { relay.Close() })
	return &streamRelayHarness{
		t:        t,
		ctx:      testutil.Context(t, testutil.WaitLong),
		clock:    clock,
		buffer:   buffer,
		chatID:   chatID,
		workerID: uuid.NullUUID{UUID: uuid.New(), Valid: true},
		relay:    relay,
	}
}

func (h *streamRelayHarness) seedEpisode(historyVersion int64, parts int) (messagepartbuffer.Key, streamRelayTarget) {
	h.t.Helper()
	key := messagepartbuffer.Key{
		ChatID:            h.chatID,
		HistoryVersion:    historyVersion,
		GenerationAttempt: 1,
	}
	require.NoError(h.t, h.buffer.CreateEpisode(key))
	for i := range parts {
		require.NoError(h.t, h.buffer.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText(fmt.Sprintf("part %d", i+1))))
	}
	return key, streamRelayTarget{
		workerID:          h.workerID,
		historyVersion:    historyVersion,
		generationAttempt: 1,
	}
}

// drainParts reads relay.Parts() until every goroutine blocks, invoking onPart
// for each received part.
func (h *streamRelayHarness) drainParts(onPart func(StreamPart)) int {
	n := 0
	for {
		synctest.Wait()
		select {
		case part := <-h.relay.Parts():
			if onPart != nil {
				onPart(part)
			}
			n++
		default:
			return n
		}
	}
}

// TestStreamRelayForwarderDeliversPartsAfterStall stops reading relay.Parts()
// for longer than the send timeout on an open episode, then expects every part
// in order over the first connection.
func TestStreamRelayForwarderDeliversPartsAfterStall(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		// The pipe, session and relay part channels hold 128 parts each, fewer
		// than episodeParts, so the buffer's send blocks.
		const (
			episodeParts = 1000
			sendTimeout  = 10 * time.Second
		)
		var dials atomic.Int32
		h := newStreamRelayHarness(t, sendTimeout, false, func(local StreamPartsDialer) StreamPartsDialer {
			return func(ctx context.Context, input StreamPartsDialInput) (StreamPartsSession, error) {
				dials.Add(1)
				return local(ctx, input)
			}
		})
		key, target := h.seedEpisode(1, episodeParts)
		h.relay.Configure(h.ctx, target)

		// drain reads until every goroutine blocks. A replay from seq 1 fails
		// its order check.
		var lastSeq int64
		checkOrder := func(part StreamPart) {
			require.Equal(t, lastSeq+1, part.Seq, "message part out of order")
			lastSeq = part.Seq
		}

		synctest.Wait()
		require.Equal(t, cap(h.relay.parts), len(h.relay.parts), "relay.parts did not fill")
		h.clock.Advance(sendTimeout).MustWait(h.ctx)
		h.drainParts(checkOrder)
		require.NoError(t, h.buffer.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("live")))
		h.drainParts(checkOrder)
		require.Equal(t, int64(episodeParts+1), lastSeq, "the live part did not reach relay.Parts()")
		require.Equal(t, int32(1), dials.Load(), "the relay forwarder reconnected")
	})
}

type selectCountingSession struct {
	StreamPartsSession
	selects *atomic.Int32
}

func (s selectCountingSession) SelectEpisode(ctx context.Context, historyVersion, generationAttempt int64) error {
	s.selects.Add(1)
	return s.StreamPartsSession.SelectEpisode(ctx, historyVersion, generationAttempt)
}

// TestStreamRelayForwarderSelectsOnlyChangedTargets configures the same
// target repeatedly and expects one selection and one copy of the episode,
// then one more selection when the target changes.
func TestStreamRelayForwarderSelectsOnlyChangedTargets(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		const (
			episodeParts = 200
			reconfigures = 10
		)
		var selects atomic.Int32
		h := newStreamRelayHarness(t, 0, false, func(local StreamPartsDialer) StreamPartsDialer {
			return func(ctx context.Context, input StreamPartsDialInput) (StreamPartsSession, error) {
				session, err := local(ctx, input)
				if err != nil {
					return nil, err
				}
				return selectCountingSession{StreamPartsSession: session, selects: &selects}, nil
			}
		})

		_, target := h.seedEpisode(1, episodeParts)
		parts := 0
		for range reconfigures {
			h.relay.Configure(h.ctx, target)
			parts += h.drainParts(nil)
		}
		require.Equal(t, int32(1), selects.Load())
		require.Equal(t, episodeParts, parts)

		_, nextTarget := h.seedEpisode(2, episodeParts)
		h.relay.Configure(h.ctx, nextTarget)
		require.Equal(t, episodeParts, h.drainParts(nil))
		require.Equal(t, int32(2), selects.Load())
	})
}

// TestStreamRelayForwarderDeliversLivePartsAfterSameEpisodeReconfigures
// stalls the stream loop until the buffers between the parts endpoint and
// relay.Parts() are full, configures the same episode many times while it
// reads at most one part each time, then resumes reading and expects a new
// part of the episode to arrive.
func TestStreamRelayForwarderDeliversLivePartsAfterSameEpisodeReconfigures(t *testing.T) {
	t.Parallel()

	synctest.Test(t, func(t *testing.T) {
		const (
			// The pipe, session and relay part channels hold 128 parts
			// each, fewer than episodeParts.
			episodeParts = 1000
			reconfigures = 1000
		)
		h := newStreamRelayHarness(t, 0, true, nil)
		key, target := h.seedEpisode(1, episodeParts)
		h.relay.Configure(h.ctx, target)
		synctest.Wait()
		require.Equal(t, cap(h.relay.parts), len(h.relay.parts), "relay.parts did not fill")

		// Read at most one part each time so the forwarder can take the
		// pending configuration.
		for range reconfigures {
			h.relay.Configure(h.ctx, target)
			select {
			case <-h.relay.Parts():
			default:
			}
			synctest.Wait()
		}

		// Read until every goroutine blocks, then add a live part and read
		// again.
		var lastSeq int64
		recordSeq := func(part StreamPart) { lastSeq = part.Seq }
		h.drainParts(recordSeq)
		require.NoError(t, h.buffer.AddPart(key, codersdk.ChatMessageRoleAssistant, codersdk.ChatMessageText("live")))
		h.drainParts(recordSeq)
		require.Equal(t, int64(episodeParts+1), lastSeq, "the live part did not reach relay.Parts()")
	})
}
