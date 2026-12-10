package chatd

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type dialValidationHarness struct {
	t                   *testing.T
	clock               *quartz.Mock
	agentID             uuid.UUID
	currentAgentID      uuid.UUID
	workspaceID         uuid.UUID
	conn                *agentconnmock.MockAgentConn
	currentConn         *agentconnmock.MockAgentConn
	dialCalls           atomic.Int32
	validateCalls       atomic.Int32
	releaseCalls        atomic.Int32
	currentReleaseCalls atomic.Int32
}

func newDialValidationHarness(t *testing.T) *dialValidationHarness {
	t.Helper()
	ctrl := gomock.NewController(t)
	return &dialValidationHarness{
		t:              t,
		clock:          quartz.NewMock(t).WithLogger(quartz.NoOpLogger),
		agentID:        uuid.New(),
		currentAgentID: uuid.New(),
		workspaceID:    uuid.New(),
		conn:           agentconnmock.NewMockAgentConn(ctrl),
		currentConn:    agentconnmock.NewMockAgentConn(ctrl),
	}
}

func (h *dialValidationHarness) dial(
	ctx context.Context,
	dialFn func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error),
	validateFn func() (uuid.UUID, error),
	delay time.Duration,
) (DialResult, error) {
	return dialWithLazyValidation(ctx, h.clock, h.agentID, h.workspaceID, dialFn, func(_ context.Context, id uuid.UUID) (uuid.UUID, error) {
		if id != h.workspaceID {
			return uuid.Nil, xerrors.Errorf("unexpected workspace ID %q", id)
		}
		h.validateCalls.Add(1)
		return validateFn()
	}, delay)
}

func (h *dialValidationHarness) releaseFunc(counter *atomic.Int32) func() {
	return func() {
		counter.Add(1)
	}
}

func (h *dialValidationHarness) assertSuccess(
	result DialResult,
	err error,
	wantConn workspacesdk.AgentConn,
	wantAgentID uuid.UUID,
	wantSwitched bool,
	wantValidate int32,
	releaseCounter *atomic.Int32,
) {
	h.t.Helper()
	require.NoError(h.t, err)
	require.Same(h.t, wantConn, result.Conn)
	require.Equal(h.t, wantAgentID, result.AgentID)
	require.Equal(h.t, wantSwitched, result.WasSwitched)
	require.EqualValues(h.t, wantValidate, h.validateCalls.Load())
	if result.Release != nil {
		result.Release()
	}
	require.EqualValues(h.t, 1, releaseCounter.Load())
}

func TestDialWithLazyValidation_SameAgentOutcomes(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		delay        time.Duration
		waitUnblock  bool
		validateErr  error
		wantValidate int32
	}{
		{
			name:         "FastDial",
			delay:        time.Minute,
			validateErr:  xerrors.New("unexpected validation"),
			wantValidate: 0,
		},
		{
			name:         "SlowDialSameAgent",
			delay:        0,
			waitUnblock:  true,
			wantValidate: 1,
		},
		{
			// Validation fails — code should fall back to waiting
			// for the original dial.
			name:         "ValidationError",
			delay:        0,
			waitUnblock:  true,
			validateErr:  xerrors.New("db connection reset"),
			wantValidate: 1,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDialValidationHarness(t)
			unblockDial := make(chan struct{})

			result, err := h.dial(
				context.Background(),
				func(ctx context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					if id != h.agentID {
						return nil, nil, xerrors.Errorf("unexpected agent ID %q", id)
					}
					if tc.waitUnblock {
						select {
						case <-unblockDial:
						case <-ctx.Done():
							return nil, nil, ctx.Err()
						}
					}
					return h.conn, h.releaseFunc(&h.releaseCalls), nil
				},
				func() (uuid.UUID, error) {
					if tc.waitUnblock {
						close(unblockDial)
					}
					if tc.validateErr != nil {
						return uuid.Nil, tc.validateErr
					}
					return h.agentID, nil
				},
				tc.delay,
			)
			h.assertSuccess(result, err, h.conn, h.agentID, false, tc.wantValidate, &h.releaseCalls)
		})
	}
}

func TestDialWithLazyValidation_SlowDialNoCurrentAgent(t *testing.T) {
	t.Parallel()

	h := newDialValidationHarness(t)
	dialStarted := make(chan struct{})
	resultCh := make(chan error, 1)
	staleCause := make(chan error, 1)

	go func() {
		_, err := h.dial(
			context.Background(),
			func(ctx context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				if id != h.agentID {
					return nil, nil, xerrors.Errorf("unexpected agent ID %q", id)
				}
				h.dialCalls.Add(1)
				close(dialStarted)
				<-ctx.Done()
				staleCause <- context.Cause(ctx)
				return nil, nil, ctx.Err()
			},
			func() (uuid.UUID, error) {
				<-dialStarted
				return uuid.Nil, errChatHasNoWorkspaceAgent
			},
			0,
		)
		resultCh <- err
	}()

	select {
	case err := <-resultCh:
		require.ErrorIs(t, err, errChatHasNoWorkspaceAgent)
	case <-time.After(testutil.WaitShort):
		t.Fatal("dialWithLazyValidation blocked after validation reported no current agent")
	}
	select {
	case cause := <-staleCause:
		require.ErrorIs(t, cause, workspacesdk.ErrDialAbandoned)
	case <-time.After(testutil.WaitShort):
		t.Fatal("stale dial was not canceled")
	}

	require.EqualValues(t, 1, h.dialCalls.Load())
	require.EqualValues(t, 1, h.validateCalls.Load())
}

func TestDialWithLazyValidation_SlowDialStaleAgent(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name           string
		staleOnCancel  bool
		staleSucceeds  bool
		wantStaleRel   int32
		checkAbandon   bool
		blockStaleExit bool
	}{
		{
			name:          "LateSuccessReleasesStaleConn",
			staleOnCancel: true,
			staleSucceeds: true,
			wantStaleRel:  1,
			checkAbandon:  true,
		},
		{
			name:          "CanceledFailureDoesNotReleaseStaleConn",
			staleOnCancel: true,
			staleSucceeds: false,
			wantStaleRel:  0,
		},
		{
			name:           "SwitchDoesNotBlock",
			staleSucceeds:  true,
			wantStaleRel:   1,
			blockStaleExit: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDialValidationHarness(t)
			staleCause := make(chan error, 1)
			staleDialStarted := make(chan struct{})
			allowStaleReturn := make(chan struct{})
			var staleReturnReleased atomic.Bool
			releaseStaleReturn := func() {
				if staleReturnReleased.CompareAndSwap(false, true) {
					close(allowStaleReturn)
				}
			}
			defer releaseStaleReturn()

			dialFn := func(ctx context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				h.dialCalls.Add(1)
				switch id {
				case h.agentID:
					if tc.blockStaleExit {
						close(staleDialStarted)
						<-allowStaleReturn
					} else {
						<-ctx.Done()
						if tc.checkAbandon {
							staleCause <- context.Cause(ctx)
						}
					}
					if tc.staleSucceeds {
						return h.conn, h.releaseFunc(&h.releaseCalls), nil
					}
					return nil, h.releaseFunc(&h.releaseCalls), ctx.Err()
				case h.currentAgentID:
					return h.currentConn, h.releaseFunc(&h.currentReleaseCalls), nil
				default:
					return nil, nil, xerrors.Errorf("unexpected agent ID %q", id)
				}
			}
			validateFn := func() (uuid.UUID, error) {
				if tc.blockStaleExit {
					<-staleDialStarted
				}
				return h.currentAgentID, nil
			}

			var result DialResult
			var err error
			if tc.blockStaleExit {
				type outcome struct {
					result DialResult
					err    error
				}
				done := make(chan outcome, 1)
				go func() {
					res, callErr := h.dial(context.Background(), dialFn, validateFn, 0)
					done <- outcome{result: res, err: callErr}
				}()
				select {
				case out := <-done:
					result, err = out.result, out.err
					releaseStaleReturn()
				case <-time.After(testutil.WaitShort):
					t.Fatal("dialWithLazyValidation blocked on stale dial cleanup")
				}
			} else {
				result, err = h.dial(context.Background(), dialFn, validateFn, 0)
			}

			h.assertSuccess(result, err, h.currentConn, h.currentAgentID, true, 1, &h.currentReleaseCalls)
			require.Eventually(t, func() bool {
				return h.dialCalls.Load() == 2
			}, testutil.WaitShort, testutil.IntervalFast)
			if tc.wantStaleRel > 0 {
				require.Eventually(t, func() bool {
					return h.releaseCalls.Load() == tc.wantStaleRel
				}, testutil.WaitShort, testutil.IntervalFast)
			} else {
				require.EqualValues(t, 0, h.releaseCalls.Load())
			}
			if tc.checkAbandon {
				require.ErrorIs(t, <-staleCause, workspacesdk.ErrDialAbandoned)
			}
		})
	}
}

func TestDialWithLazyValidation_FastFailure(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		switchAgent  bool
		retryErr     error
		wantErr      string
		wantSwitched bool
	}{
		{
			name:         "SwitchesToCurrentAgent",
			switchAgent:  true,
			wantSwitched: true,
		},
		{
			name:         "SameAgentRetrySucceeds",
			switchAgent:  false,
			wantSwitched: false,
		},
		{
			name:        "SameAgentRetryFails",
			switchAgent: false,
			retryErr:    xerrors.New("retry failed"),
			wantErr:     "dial with lazy validation: retry failed",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newDialValidationHarness(t)
			wantAgent := h.agentID
			wantConn := h.conn
			releaseCounter := &h.releaseCalls
			if tc.switchAgent {
				wantAgent = h.currentAgentID
				wantConn = h.currentConn
				releaseCounter = &h.currentReleaseCalls
			}

			result, err := h.dial(
				context.Background(),
				func(_ context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					switch h.dialCalls.Add(1) {
					case 1:
						if id != h.agentID {
							return nil, nil, xerrors.Errorf("unexpected agent ID %q", id)
						}
						return nil, nil, xerrors.New("dial failed")
					case 2:
						if id != wantAgent {
							return nil, nil, xerrors.Errorf("unexpected agent ID %q", id)
						}
						if tc.retryErr != nil {
							return nil, nil, tc.retryErr
						}
						return wantConn, h.releaseFunc(releaseCounter), nil
					default:
						return nil, nil, xerrors.New("unexpected dial call")
					}
				},
				func() (uuid.UUID, error) {
					return wantAgent, nil
				},
				time.Minute,
			)
			require.EqualValues(t, 2, h.dialCalls.Load())
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				require.EqualValues(t, 1, h.validateCalls.Load())
				return
			}
			h.assertSuccess(result, err, wantConn, wantAgent, tc.wantSwitched, 1, releaseCounter)
		})
	}
}

func TestDialWithLazyValidation_ContextCanceled(t *testing.T) {
	t.Parallel()

	h := newDialValidationHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	_, err := h.dial(
		ctx,
		func(ctx context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			if id != h.agentID {
				return nil, nil, xerrors.Errorf("unexpected agent ID %q", id)
			}
			<-ctx.Done()
			return nil, nil, ctx.Err()
		},
		func() (uuid.UUID, error) {
			cancel()
			return h.agentID, nil
		},
		0,
	)
	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, 1, h.validateCalls.Load())
}
