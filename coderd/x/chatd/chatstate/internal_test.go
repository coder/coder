package chatstate

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
)

func TestClassifyExecutionStateAndIsRunnable(t *testing.T) {
	t.Parallel()

	chatWith := func(status database.ChatStatus, archived bool) database.Chat {
		return database.Chat{ID: uuid.New(), Status: status, Archived: archived, OwnerID: uuid.New()}
	}

	// Missing chat -> StateN; paused ignored when HasRows=false.
	require.Equal(t, StateN, ClassifyExecutionState(database.Chat{}, QueueState{}, false))
	require.Equal(t, StateR0, ClassifyExecutionState(chatWith(database.ChatStatusRunning, false), QueueState{Paused: true}, true))

	// Exhaustive enumeration of all (status, archived, hasRows, paused) tuples.
	allStatuses := []database.ChatStatus{
		database.ChatStatusWaiting, database.ChatStatusError, database.ChatStatusRunning,
		database.ChatStatusInterrupting, database.ChatStatusRequiresAction, database.ChatStatusPaused,
		"pending", "completed",
	}
	tuplesByState := map[ExecutionState]int{}
	for _, status := range allStatuses {
		for _, archived := range []bool{false, true} {
			for _, hasRows := range []bool{false, true} {
				for _, paused := range []bool{false, true} {
					tuplesByState[ClassifyExecutionState(chatWith(status, archived), QueueState{HasRows: hasRows, Paused: paused}, true)]++
				}
			}
		}
	}
	require.Zero(t, tuplesByState[StateN])
	require.Greater(t, tuplesByState[StateInvalid], 0)
	for state := range transitionMatrix {
		switch state {
		case StateN, StateInvalid:
		case StateE1, StateE1P, StateR1, StateR1P, StateI1, StateI1P, StateA1, StateA1P, StateP, StateXE1, StateXE1P:
			require.Equal(t, 1, tuplesByState[state], "%s", state)
		default:
			require.Equal(t, 2, tuplesByState[state], "%s", state)
		}
	}

	runnable := map[ExecutionState]bool{
		StateR0: true, StateR1: true, StateR1P: true,
		StateI0: true, StateI1: true, StateI1P: true,
		StateA0: true, StateA1: true, StateA1P: true,
	}
	for s := range transitionMatrix {
		require.Equal(t, runnable[s], s.IsRunnable(), "IsRunnable(%s)", s)
	}
}

type recordingPublisher struct {
	calls []struct {
		Channel string
		Payload []byte
	}
	errOn map[string]error
}

func (r *recordingPublisher) Publish(channel string, payload []byte) error {
	r.calls = append(r.calls, struct {
		Channel string
		Payload []byte
	}{Channel: channel, Payload: append([]byte(nil), payload...)})
	return r.errOn[channel]
}

func TestPublishBuffer(t *testing.T) {
	t.Parallel()

	t.Run("DefersFlushesInOrderAndRejectsAfterFlush", func(t *testing.T) {
		t.Parallel()
		inner := &recordingPublisher{errOn: map[string]error{}}
		buf := NewPublishBuffer(inner)
		require.NoError(t, buf.Publish("a", []byte("1")))
		require.NoError(t, buf.Publish("b", []byte("2")))
		require.Empty(t, inner.calls)

		require.NoError(t, buf.Flush())
		require.Len(t, inner.calls, 2)
		require.Equal(t, "a", inner.calls[0].Channel)
		require.Equal(t, []byte("1"), inner.calls[0].Payload)
		require.Equal(t, "b", inner.calls[1].Channel)
		require.Error(t, buf.Publish("x", []byte("y")))
	})

	t.Run("FlushJoinsErrorsAndContinues", func(t *testing.T) {
		t.Parallel()
		errB, errC := xerrors.New("broken b"), xerrors.New("broken c")
		inner := &recordingPublisher{errOn: map[string]error{"b": errB, "c": errC}}
		buf := NewPublishBuffer(inner)
		for _, ch := range []string{"a", "b", "c", "d"} {
			require.NoError(t, buf.Publish(ch, []byte(ch)))
		}
		err := buf.Flush()
		require.ErrorIs(t, err, errB)
		require.ErrorIs(t, err, errC)
		require.Contains(t, err.Error(), "publish b:")
		require.Contains(t, err.Error(), "publish c:")
		require.Len(t, inner.calls, 4)
	})

	t.Run("DiscardSuppressesPendingAndFuture", func(t *testing.T) {
		t.Parallel()
		inner := &recordingPublisher{errOn: map[string]error{}}
		buf := NewPublishBuffer(inner)
		require.NoError(t, buf.Publish("a", []byte("1")))
		buf.Discard()
		require.NoError(t, buf.Publish("b", []byte("2")))
		require.NoError(t, buf.Flush())
		require.Empty(t, inner.calls)
	})
}
