package drpcsdk

import (
	"context"
	"net"
	"sync"

	"github.com/hashicorp/yamux"
	"github.com/valyala/fasthttp/fasthttputil"
	"storj.io/drpc"
	"storj.io/drpc/drpcconn"
	"storj.io/drpc/drpcmanager"
	"storj.io/drpc/drpcwire"

	"github.com/coder/coder/v2/coderd/tracing"
)

const (
	// MaxMessageSize is the maximum payload size that can be
	// transported without error.
	MaxMessageSize = 4 << 20

	// MaxProvisionerMessageSize is the maximum payload size that can be
	// transported without error between coderd and a provisioner daemon, and
	// between a provisioner daemon and its provisioner.
	MaxProvisionerMessageSize = 32 << 20

	// YamuxDefaultStreamWindowSize matches hashicorp/yamux's unexported
	// initialStreamWindow, which DefaultConfig uses as MaxStreamWindowSize.
	YamuxDefaultStreamWindowSize = 256 * 1024
)

func DefaultDRPCOptions(options *drpcmanager.Options) drpcmanager.Options {
	if options == nil {
		options = &drpcmanager.Options{}
	}

	if options.Reader.MaximumBufferSize == 0 {
		options.Reader.MaximumBufferSize = MaxMessageSize
	}
	return *options
}

// ProvisionerDRPCOptions returns the options of a dRPC connection between
// coderd and a provisioner daemon, or between a provisioner daemon and its
// provisioner. Such a connection reads messages of up to
// MaxProvisionerMessageSize.
func ProvisionerDRPCOptions() drpcmanager.Options {
	return DefaultDRPCOptions(&drpcmanager.Options{
		Reader: drpcwire.ReaderOptions{
			MaximumBufferSize: MaxProvisionerMessageSize,
		},
	})
}

// MultiplexedConn returns a multiplexed dRPC connection from a yamux Session.
func MultiplexedConn(session *yamux.Session) drpc.Conn {
	return &multiplexedDRPC{session: session, options: DefaultDRPCOptions(nil)}
}

// ProvisionerMultiplexedConn is MultiplexedConn with ProvisionerDRPCOptions.
func ProvisionerMultiplexedConn(session *yamux.Session) drpc.Conn {
	return &multiplexedDRPC{session: session, options: ProvisionerDRPCOptions()}
}

// Allows concurrent requests on a single dRPC connection.
// Required for calling functions concurrently.
type multiplexedDRPC struct {
	session *yamux.Session
	options drpcmanager.Options
}

func (m *multiplexedDRPC) Close() error {
	return m.session.Close()
}

func (m *multiplexedDRPC) Closed() <-chan struct{} {
	return m.session.CloseChan()
}

func (m *multiplexedDRPC) Invoke(ctx context.Context, rpc string, enc drpc.Encoding, inMessage, outMessage drpc.Message) error {
	conn, err := m.session.Open()
	if err != nil {
		return err
	}
	dConn := drpcconn.NewWithOptions(conn, drpcconn.Options{
		Manager: m.options,
	})
	defer func() {
		_ = dConn.Close()
	}()
	return dConn.Invoke(ctx, rpc, enc, inMessage, outMessage)
}

func (m *multiplexedDRPC) NewStream(ctx context.Context, rpc string, enc drpc.Encoding) (drpc.Stream, error) {
	conn, err := m.session.Open()
	if err != nil {
		return nil, err
	}
	dConn := drpcconn.NewWithOptions(conn, drpcconn.Options{
		Manager: m.options,
	})
	stream, err := dConn.NewStream(ctx, rpc, enc)
	if err == nil {
		go func() {
			<-stream.Context().Done()
			_ = dConn.Close()
		}()
	}
	return stream, err
}

func MemTransportPipe() (drpc.Conn, net.Listener) {
	return memPipe(DefaultDRPCOptions(nil))
}

// ProvisionerMemTransportPipe is MemTransportPipe with
// ProvisionerDRPCOptions on the connection it returns. The server of the
// listener sets its own options.
func ProvisionerMemTransportPipe() (drpc.Conn, net.Listener) {
	return memPipe(ProvisionerDRPCOptions())
}

func memPipe(options drpcmanager.Options) (drpc.Conn, net.Listener) {
	m := &memDRPC{
		closed:  make(chan struct{}),
		l:       fasthttputil.NewInmemoryListener(),
		options: options,
	}

	return m, m.l
}

type memDRPC struct {
	closeOnce sync.Once
	closed    chan struct{}
	l         *fasthttputil.InmemoryListener
	options   drpcmanager.Options
}

func (m *memDRPC) Close() error {
	err := m.l.Close()
	m.closeOnce.Do(func() { close(m.closed) })
	return err
}

func (m *memDRPC) Closed() <-chan struct{} {
	return m.closed
}

func (m *memDRPC) Invoke(ctx context.Context, rpc string, enc drpc.Encoding, inMessage, outMessage drpc.Message) error {
	conn, err := m.l.Dial()
	if err != nil {
		return err
	}

	dConn := &tracing.DRPCConn{Conn: drpcconn.NewWithOptions(conn, drpcconn.Options{
		Manager: m.options,
	})}
	defer func() {
		_ = dConn.Close()
		_ = conn.Close()
	}()
	return dConn.Invoke(ctx, rpc, enc, inMessage, outMessage)
}

func (m *memDRPC) NewStream(ctx context.Context, rpc string, enc drpc.Encoding) (drpc.Stream, error) {
	conn, err := m.l.Dial()
	if err != nil {
		return nil, err
	}
	dConn := &tracing.DRPCConn{Conn: drpcconn.NewWithOptions(conn, drpcconn.Options{
		Manager: m.options,
	})}
	stream, err := dConn.NewStream(ctx, rpc, enc)
	if err != nil {
		_ = dConn.Close()
		_ = conn.Close()
		return nil, err
	}
	go func() {
		select {
		case <-stream.Context().Done():
		case <-m.closed:
		}
		_ = dConn.Close()
		_ = conn.Close()
	}()
	return stream, nil
}
