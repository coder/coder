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

func TestDialWithLazyValidation(t *testing.T) {
	t.Parallel()

	t.Run("FastDialAndSlowSameAgentAndValidationErr", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name          string
			delay         time.Duration
			valErr        error
			wantValidates int32
		}{
			{"FastDial", time.Minute, nil, 0},
			{"SlowSameAgent", 0, nil, 1},
			{"ValidationErrorFallsBack", 0, xerrors.New("db reset"), 1},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
				agentID, wsID := uuid.New(), uuid.New()
				conn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
				unblock := make(chan struct{})
				if tc.delay > 0 {
					close(unblock)
				}
				var releases, validates atomic.Int32

				res, err := dialWithLazyValidation(context.Background(), clock, agentID, wsID,
					func(ctx context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
						require.Equal(t, agentID, id)
						select {
						case <-unblock:
							return conn, func() { releases.Add(1) }, nil
						case <-ctx.Done():
							return nil, nil, ctx.Err()
						}
					},
					func(_ context.Context, id uuid.UUID) (uuid.UUID, error) {
						require.Equal(t, wsID, id)
						validates.Add(1)
						if tc.delay == 0 {
							close(unblock)
						}
						if tc.valErr != nil {
							return uuid.Nil, tc.valErr
						}
						return agentID, nil
					}, tc.delay)
				require.NoError(t, err)
				require.Same(t, conn, res.Conn)
				require.Equal(t, agentID, res.AgentID)
				require.False(t, res.WasSwitched)
				require.Equal(t, tc.wantValidates, validates.Load())
				res.Release()
				require.EqualValues(t, 1, releases.Load())
			})
		}
	})

	t.Run("SlowDialNoCurrentAgent", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		staleID, wsID := uuid.New(), uuid.New()
		started, errCh, causeCh := make(chan struct{}), make(chan error, 1), make(chan error, 1)
		var dials, validates atomic.Int32

		go func() {
			_, err := dialWithLazyValidation(context.Background(), clock, staleID, wsID,
				func(ctx context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					dials.Add(1)
					close(started)
					<-ctx.Done()
					causeCh <- context.Cause(ctx)
					return nil, nil, ctx.Err()
				},
				func(_ context.Context, _ uuid.UUID) (uuid.UUID, error) {
					<-started
					validates.Add(1)
					return uuid.Nil, errChatHasNoWorkspaceAgent
				}, 0)
			errCh <- err
		}()
		ctx := testutil.Context(t, testutil.WaitShort)
		require.ErrorIs(t, testutil.RequireReceive(ctx, t, errCh), errChatHasNoWorkspaceAgent)
		require.ErrorIs(t, testutil.RequireReceive(ctx, t, causeCh), workspacesdk.ErrDialAbandoned)
		require.EqualValues(t, 1, dials.Load())
		require.EqualValues(t, 1, validates.Load())
	})

	for _, tc := range []struct {
		name              string
		staleReturnsErr   bool
		blockStaleReturn  bool
		wantStaleReleases int32
	}{
		{"StaleSwitch/LateSuccessReleasesStaleConn", false, false, 1},
		{"StaleSwitch/CanceledFailureDoesNotRelease", true, false, 0},
		{"StaleSwitch/SwitchDoesNotBlockOnStaleCleanup", false, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
			ctrl := gomock.NewController(t)
			staleID, curID, wsID := uuid.New(), uuid.New(), uuid.New()
			staleConn, curConn := agentconnmock.NewMockAgentConn(ctrl), agentconnmock.NewMockAgentConn(ctrl)
			staleStarted, allowStale := make(chan struct{}), make(chan struct{})
			staleCause := make(chan error, 1)
			var dials, validates, staleRel, curRel atomic.Int32
			var released atomic.Bool
			releaseStale := func() {
				if released.CompareAndSwap(false, true) {
					close(allowStale)
				}
			}
			defer releaseStale()

			type dialOut struct {
				res DialResult
				err error
			}
			outCh := make(chan dialOut, 1)
			go func() {
				res, err := dialWithLazyValidation(context.Background(), clock, staleID, wsID,
					func(ctx context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
						dials.Add(1)
						if id == curID {
							return curConn, func() { curRel.Add(1) }, nil
						}
						if tc.blockStaleReturn {
							close(staleStarted)
							<-allowStale
						} else {
							<-ctx.Done()
							staleCause <- context.Cause(ctx)
						}
						if tc.staleReturnsErr {
							return nil, func() { staleRel.Add(1) }, ctx.Err()
						}
						return staleConn, func() { staleRel.Add(1) }, nil
					},
					func(_ context.Context, _ uuid.UUID) (uuid.UUID, error) {
						if tc.blockStaleReturn {
							<-staleStarted
						}
						validates.Add(1)
						return curID, nil
					}, 0)
				outCh <- dialOut{res, err}
			}()

			ctx := testutil.Context(t, testutil.WaitShort)
			out := testutil.RequireReceive(ctx, t, outCh)
			require.NoError(t, out.err)
			require.Same(t, curConn, out.res.Conn)
			require.Equal(t, curID, out.res.AgentID)
			require.True(t, out.res.WasSwitched)
			releaseStale()
			require.Eventually(t, func() bool { return dials.Load() == 2 && staleRel.Load() == tc.wantStaleReleases }, testutil.WaitShort, testutil.IntervalFast)
			if !tc.blockStaleReturn && !tc.staleReturnsErr {
				require.ErrorIs(t, <-staleCause, workspacesdk.ErrDialAbandoned)
			}
			require.EqualValues(t, 1, validates.Load())
			out.res.Release()
			require.EqualValues(t, 1, curRel.Load())
		})
	}

	for _, tc := range []struct {
		name         string
		switchAgent  bool
		retryErr     error
		wantSwitched bool
	}{
		{"FastFailure/SwitchesToCurrentAgent", true, nil, true},
		{"FastFailure/SameAgentRetrySucceeds", false, nil, false},
		{"FastFailure/SameAgentRetryFails", false, xerrors.New("retry failed"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
			staleID, curID, wsID := uuid.New(), uuid.New(), uuid.New()
			if !tc.switchAgent {
				curID = staleID
			}
			curConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
			var dials, validates, releases atomic.Int32

			res, err := dialWithLazyValidation(context.Background(), clock, staleID, wsID,
				func(_ context.Context, id uuid.UUID) (workspacesdk.AgentConn, func(), error) {
					switch dials.Add(1) {
					case 1:
						require.Equal(t, staleID, id)
						return nil, nil, xerrors.New("dial failed")
					case 2:
						require.Equal(t, curID, id)
						if tc.retryErr != nil {
							return nil, nil, tc.retryErr
						}
						return curConn, func() { releases.Add(1) }, nil
					default:
						return nil, nil, xerrors.New("unexpected")
					}
				},
				func(_ context.Context, _ uuid.UUID) (uuid.UUID, error) {
					validates.Add(1)
					return curID, nil
				}, time.Minute)
			require.EqualValues(t, 2, dials.Load())
			require.EqualValues(t, 1, validates.Load())
			if tc.retryErr != nil {
				require.EqualError(t, err, "dial with lazy validation: retry failed")
				return
			}
			require.NoError(t, err)
			require.Same(t, curConn, res.Conn)
			require.Equal(t, curID, res.AgentID)
			require.Equal(t, tc.wantSwitched, res.WasSwitched)
			res.Release()
			require.EqualValues(t, 1, releases.Load())
		})
	}

	t.Run("ContextCanceled", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t).WithLogger(quartz.NoOpLogger)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		agentID, wsID := uuid.New(), uuid.New()
		var validates atomic.Int32
		_, err := dialWithLazyValidation(ctx, clock, agentID, wsID,
			func(ctx context.Context, _ uuid.UUID) (workspacesdk.AgentConn, func(), error) {
				<-ctx.Done()
				return nil, nil, ctx.Err()
			},
			func(_ context.Context, _ uuid.UUID) (uuid.UUID, error) {
				validates.Add(1)
				cancel()
				return agentID, nil
			}, 0)
		require.ErrorIs(t, err, context.Canceled)
		require.EqualValues(t, 1, validates.Load())
	})
}
