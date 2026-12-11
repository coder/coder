package drpcsdk_test

import (
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"

	"github.com/hashicorp/yamux"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	"storj.io/drpc"
	"storj.io/drpc/drpcmanager"
	"storj.io/drpc/drpcserver"

	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/testutil"
)

// A connection carries a message of its limit in both directions, and no
// larger one.
func TestMessageLimit(t *testing.T) {
	t.Parallel()

	const (
		// sizeRPC answers with the size of the request.
		sizeRPC = "/test.Service/Size"
		// fillRPC answers with a message of the size that the request names.
		fillRPC = "/test.Service/Fill"
	)
	handler := testHandlerFunc(func(stream drpc.Stream, rpc string) error {
		var request string
		if err := stream.MsgRecv(&request, stringEncoding{}); err != nil {
			return err
		}
		var response string
		switch rpc {
		case sizeRPC:
			response = strconv.Itoa(len(request))
		case fillRPC:
			size, err := strconv.Atoi(request)
			if err != nil {
				return xerrors.Errorf("parse size: %w", err)
			}
			response = strings.Repeat("a", size)
		default:
			return xerrors.Errorf("unexpected RPC %q", rpc)
		}
		return stream.MsgSend(&response, stringEncoding{})
	})

	// memPipe and multiplexed each serve the handler and return a connection
	// to it.
	type dialFunc func(ctx context.Context, t *testing.T, server *drpcserver.Server) drpc.Conn
	memPipe := func(pipe func() (drpc.Conn, net.Listener)) dialFunc {
		return func(ctx context.Context, t *testing.T, server *drpcserver.Server) drpc.Conn {
			conn, listener := pipe()
			t.Cleanup(func() {
				_ = conn.Close()
				_ = listener.Close()
			})
			serve(ctx, t, server, listener)
			return conn
		}
	}
	multiplexed := func(newConn func(*yamux.Session) drpc.Conn) dialFunc {
		return func(ctx context.Context, t *testing.T, server *drpcserver.Server) drpc.Conn {
			clientPipe, serverPipe := net.Pipe()
			config := yamux.DefaultConfig()
			config.LogOutput = io.Discard
			serverSession, err := yamux.Server(serverPipe, config)
			require.NoError(t, err)
			clientSession, err := yamux.Client(clientPipe, config)
			require.NoError(t, err)
			conn := newConn(clientSession)
			t.Cleanup(func() {
				_ = conn.Close()
				_ = serverSession.Close()
			})
			serve(ctx, t, server, serverSession)
			return conn
		}
	}
	// invoke and stream are the two ways a generated client makes a call.
	type callFunc func(ctx context.Context, conn drpc.Conn, rpc, request string) (string, error)
	invoke := func(ctx context.Context, conn drpc.Conn, rpc, request string) (string, error) {
		var response string
		err := conn.Invoke(ctx, rpc, stringEncoding{}, &request, &response)
		return response, err
	}
	stream := func(ctx context.Context, conn drpc.Conn, rpc, request string) (string, error) {
		stream, err := conn.NewStream(ctx, rpc, stringEncoding{})
		if err != nil {
			return "", err
		}
		defer stream.Close()
		if err := stream.MsgSend(&request, stringEncoding{}); err != nil {
			return "", err
		}
		var response string
		err = stream.MsgRecv(&response, stringEncoding{})
		return response, err
	}

	for _, tc := range []struct {
		name          string
		dial          dialFunc
		serverOptions drpcmanager.Options
		limit         int
	}{
		{
			name:          "MemTransportPipe",
			dial:          memPipe(drpcsdk.MemTransportPipe),
			serverOptions: drpcsdk.DefaultDRPCOptions(nil),
			limit:         drpcsdk.MaxMessageSize,
		},
		{
			name:          "MultiplexedConn",
			dial:          multiplexed(drpcsdk.MultiplexedConn),
			serverOptions: drpcsdk.DefaultDRPCOptions(nil),
			limit:         drpcsdk.MaxMessageSize,
		},
		{
			name:          "ProvisionerMemTransportPipe",
			dial:          memPipe(drpcsdk.ProvisionerMemTransportPipe),
			serverOptions: drpcsdk.ProvisionerDRPCOptions(),
			limit:         drpcsdk.MaxProvisionerMessageSize,
		},
		{
			name:          "ProvisionerMultiplexedConn",
			dial:          multiplexed(drpcsdk.ProvisionerMultiplexedConn),
			serverOptions: drpcsdk.ProvisionerDRPCOptions(),
			limit:         drpcsdk.MaxProvisionerMessageSize,
		},
	} {
		for callName, call := range map[string]callFunc{"Invoke": invoke, "NewStream": stream} {
			t.Run(tc.name+"/"+callName, func(t *testing.T) {
				t.Parallel()
				ctx := testutil.Context(t, testutil.WaitLong)

				server := drpcsdk.NewServer(testutil.NewFakeSink(t).Logger(), handler, drpcserver.Options{
					Manager: tc.serverOptions,
				})
				conn := tc.dial(ctx, t, server)

				// The server reads a request of the limit.
				response, err := call(ctx, conn, sizeRPC, strings.Repeat("a", tc.limit))
				require.NoError(t, err)
				require.Equal(t, strconv.Itoa(tc.limit), response)

				// The client reads a response of the limit.
				response, err = call(ctx, conn, fillRPC, strconv.Itoa(tc.limit))
				require.NoError(t, err)
				require.Len(t, response, tc.limit)

				// One byte more is refused on either side.
				_, err = call(ctx, conn, sizeRPC, strings.Repeat("a", tc.limit+1))
				require.Error(t, err)
				_, err = call(ctx, conn, fillRPC, strconv.Itoa(tc.limit+1))
				require.Error(t, err)
			})
		}
	}
}

// serve serves the listener until the test ends.
func serve(ctx context.Context, t *testing.T, server *drpcserver.Server, listener net.Listener) {
	t.Helper()

	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(ctx, listener)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}
