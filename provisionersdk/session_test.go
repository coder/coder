package provisionersdk_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// serveSession serves the server and opens a session with the config.
func serveSession(ctx context.Context, t *testing.T, server provisionersdk.Server, config *proto.Config) proto.DRPCProvisioner_SessionClient {
	t.Helper()

	client, listener := drpcsdk.ProvisionerMemTransportPipe()
	serveCtx, cancel := context.WithCancel(ctx)
	served := make(chan error, 1)
	go func() {
		served <- provisionersdk.Serve(serveCtx, server, &provisionersdk.ServeOptions{
			Listener:      listener,
			WorkDirectory: t.TempDir(),
		})
	}()
	t.Cleanup(func() {
		_ = client.Close()
		_ = listener.Close()
		cancel()
		<-served
	})

	sess, err := proto.NewDRPCProvisionerClient(client).Session(ctx)
	require.NoError(t, err)
	err = sess.Send(&proto.Request{Type: &proto.Request_Config{Config: config}})
	require.NoError(t, err)
	return sess
}

func sendInit(t *testing.T, sess proto.DRPCProvisioner_SessionClient) {
	t.Helper()

	err := sess.Send(&proto.Request{Type: &proto.Request_Init{Init: &proto.InitRequest{}}})
	require.NoError(t, err)
	msg, err := sess.Recv()
	require.NoError(t, err)
	require.NotNil(t, msg.GetInit(), "got %T", msg.Type)
}

// An Apply needs a Plan before it. In a foundation build it needs an Init,
// because its plan arrives with the request.
func TestSession_ApplyOrder(t *testing.T) {
	t.Parallel()

	apply := &proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{}}}

	t.Run("FoundationBuild", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		sess := serveSession(ctx, t, unimplementedServer{}, &proto.Config{FoundationBuild: true})
		sendInit(t, sess)

		require.NoError(t, sess.Send(apply))
		msg, err := sess.Recv()
		require.NoError(t, err)
		require.Equal(t, "unimplemented", msg.GetApply().GetError())
	})

	t.Run("FoundationBuildNoInit", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		sess := serveSession(ctx, t, unimplementedServer{}, &proto.Config{FoundationBuild: true})

		require.NoError(t, sess.Send(apply))
		_, err := sess.Recv()
		require.ErrorContains(t, err, "cannot apply before successful init")
	})

	t.Run("NoPlan", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		sess := serveSession(ctx, t, unimplementedServer{}, &proto.Config{})
		sendInit(t, sess)

		require.NoError(t, sess.Send(apply))
		_, err := sess.Recv()
		require.ErrorContains(t, err, "cannot apply before successful plan")
	})
}

// killServer's Apply logs once it is canceled, with whether a kill came with
// the cancel, and then answers "killed" or, once it is released, "released".
type killServer struct {
	unimplementedServer
	released chan struct{}
}

func (s killServer) Apply(sess *provisionersdk.Session, _ *proto.ApplyRequest, canceledOrComplete <-chan struct{}) *proto.ApplyComplete {
	killed := sess.Killed()
	<-canceledOrComplete
	select {
	case <-killed:
		sess.ProvisionLog(proto.LogLevel_INFO, "canceled with a kill")
	default:
		sess.ProvisionLog(proto.LogLevel_INFO, "canceled")
	}
	select {
	case <-killed:
		return &proto.ApplyComplete{Error: "killed"}
	case <-s.released:
		return &proto.ApplyComplete{Error: "released"}
	case <-sess.Context().Done():
		return &proto.ApplyComplete{Error: "session ended"}
	}
}

// In a foundation build the daemon kills a request with a cancel that says
// so, which may be its second cancel of that request.
func TestSession_Kill(t *testing.T) {
	t.Parallel()

	apply := &proto.Request{Type: &proto.Request_Apply{Apply: &proto.ApplyRequest{}}}
	cancel := &proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{}}}
	kill := &proto.Request{Type: &proto.Request_Cancel{Cancel: &proto.CancelRequest{Kill: true}}}
	requireLog := func(t *testing.T, sess proto.DRPCProvisioner_SessionClient, output string) {
		t.Helper()
		msg, err := sess.Recv()
		require.NoError(t, err)
		require.Equal(t, output, msg.GetLog().GetOutput())
	}
	requireCanceled := func(t *testing.T, sess proto.DRPCProvisioner_SessionClient) {
		t.Helper()
		requireLog(t, sess, "canceled")
	}

	t.Run("SecondCancel", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		sess := serveSession(ctx, t, killServer{released: make(chan struct{})}, &proto.Config{FoundationBuild: true})
		sendInit(t, sess)

		require.NoError(t, sess.Send(apply))
		require.NoError(t, sess.Send(cancel))
		requireCanceled(t, sess)
		// A cancel that does not ask for a kill changes nothing.
		require.NoError(t, sess.Send(cancel))
		require.NoError(t, sess.Send(kill))
		msg, err := sess.Recv()
		require.NoError(t, err)
		require.Equal(t, "killed", msg.GetApply().GetError())
	})

	// The server sees the kill no later than the cancel.
	t.Run("FirstCancel", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		sess := serveSession(ctx, t, killServer{released: make(chan struct{})}, &proto.Config{FoundationBuild: true})
		sendInit(t, sess)

		require.NoError(t, sess.Send(apply))
		require.NoError(t, sess.Send(kill))
		requireLog(t, sess, "canceled with a kill")
		msg, err := sess.Recv()
		require.NoError(t, err)
		require.Equal(t, "killed", msg.GetApply().GetError())
	})

	// A canceled request that ends by itself is answered as it ended.
	t.Run("EndsBeforeTheKill", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		server := killServer{released: make(chan struct{})}
		sess := serveSession(ctx, t, server, &proto.Config{FoundationBuild: true})
		sendInit(t, sess)

		require.NoError(t, sess.Send(apply))
		require.NoError(t, sess.Send(cancel))
		requireCanceled(t, sess)
		close(server.released)
		msg, err := sess.Recv()
		require.NoError(t, err)
		require.Equal(t, "released", msg.GetApply().GetError())

		// The kill arrives after the answer, and the session goes on.
		require.NoError(t, sess.Send(kill))
		require.NoError(t, sess.Send(&proto.Request{Type: &proto.Request_Plan{Plan: &proto.PlanRequest{}}}))
		msg, err = sess.Recv()
		require.NoError(t, err)
		require.NotNil(t, msg.GetPlan(), "got %T", msg.Type)
	})

	// Outside a foundation build a cancel is a cancel.
	t.Run("NotAFoundationBuild", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		server := killServer{released: make(chan struct{})}
		sess := serveSession(ctx, t, server, &proto.Config{})
		sendInit(t, sess)
		require.NoError(t, sess.Send(&proto.Request{Type: &proto.Request_Plan{Plan: &proto.PlanRequest{}}}))
		msg, err := sess.Recv()
		require.NoError(t, err)
		require.Empty(t, msg.GetPlan().GetError())

		require.NoError(t, sess.Send(apply))
		require.NoError(t, sess.Send(kill))
		requireCanceled(t, sess)
		close(server.released)
		msg, err = sess.Recv()
		require.NoError(t, err)
		require.Equal(t, "released", msg.GetApply().GetError())
	})
}
