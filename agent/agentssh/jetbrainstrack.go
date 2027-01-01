package agentssh

import (
	"context"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"

	"github.com/gliderlabs/ssh"
	"github.com/google/uuid"
	"go.uber.org/atomic"
	gossh "golang.org/x/crypto/ssh"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/codersdk"
)

// localForwardChannelData is copied from the ssh package.
type localForwardChannelData struct {
	DestAddr string
	DestPort uint32

	OriginAddr string
	OriginPort uint32
}

// JetbrainsChannelWatcher is used to track JetBrains port forwarded (Gateway)
// channels. If the port forward is something other than JetBrains, this struct
// is a noop.
//
// Sessions are counted here, not in sessionHandler: JetBrains opens hundreds
// of ssh sessions but only one persistent forwarded channel.
type JetbrainsChannelWatcher struct {
	gossh.NewChannel
	startSession       startSessionFunc
	logger             slog.Logger
	originAddr         string
	clientSessionID    string
	connectionReporter proto.ConnectionReporter
	isClosing          func() bool
	trackChannel       func(add bool) bool
}

func NewJetbrainsChannelWatcher(ctx ssh.Context, logger slog.Logger,
	connectionReporter proto.ConnectionReporter,
	newChannel gossh.NewChannel, startSession startSessionFunc,
	isClosing func() bool, trackChannel func(add bool) bool,
	clientSessionID string,
) gossh.NewChannel {
	logger = logger.With(slog.F("client_session_id", clientSessionID))

	d := localForwardChannelData{}
	if err := gossh.Unmarshal(newChannel.ExtraData(), &d); err != nil {
		// If the data fails to unmarshal, do nothing.
		logger.Warn(ctx, "failed to unmarshal port forward data", slog.Error(err))
		return newChannel
	}

	// If we do get a port, we should be able to get the matching PID and from
	// there look up the invocation.
	cmdline, err := getListeningPortProcessCmdline(d.DestPort)
	if err != nil {
		logger.Warn(ctx, "failed to inspect port",
			slog.F("destination_port", d.DestPort),
			slog.Error(err))
		return newChannel
	}

	// If this is not JetBrains, then we do not need to do anything special.  We
	// attempt to match on something that appears unique to JetBrains software.
	if !isJetbrainsProcess(cmdline) {
		return newChannel
	}

	logger.Debug(ctx, "discovered forwarded JetBrains process",
		slog.F("destination_port", d.DestPort))

	return &JetbrainsChannelWatcher{
		NewChannel:         newChannel,
		startSession:       startSession,
		logger:             logger.With(slog.F("destination_port", d.DestPort)),
		originAddr:         net.JoinHostPort(d.OriginAddr, strconv.FormatUint(uint64(d.OriginPort), 10)),
		connectionReporter: connectionReporter,
		clientSessionID:    clientSessionID,
		isClosing:          isClosing,
		trackChannel:       trackChannel,
	}
}

func (w *JetbrainsChannelWatcher) Accept() (gossh.Channel, <-chan *gossh.Request, error) {
	connReporter := w.connectionReporter.Connect(proto.ConnectEvent{
		ID:              uuid.New(),
		Method:          proto.Connection_METHOD_SSH,
		AppName:         string(codersdk.AppFamilyJetBrains),
		IP:              w.originAddr,
		ClientSessionID: w.clientSessionID,
	})

	c, r, err := w.NewChannel.Accept()
	if err != nil {
		connReporter.Disconnect(proto.DisconnectEvent{
			Code:    1,
			Reason:  err.Error(),
			RxBytes: 0,
			TxBytes: 0,
		})
		return c, r, err
	}
	endSession := w.startSession(string(codersdk.AppFamilyJetBrains))
	// The channel handler outlives its connection's tracking, so register the
	// channel until its close is reported with the server's shutdown state.
	tracked := w.trackChannel(true)
	// nolint: gocritic // JetBrains is a proper noun and should be capitalized
	w.logger.Debug(context.Background(), "JetBrains watcher accepted channel")

	return &ChannelTracker{
		Channel: c,
		done: func(rxbytes, txbytes int64) {
			if tracked {
				defer w.trackChannel(false)
			}
			endSession()
			reason := codersdk.DisconnectReasonGraceful
			fields := []slog.Field{codersdk.ConnectionDirectionAgentToClient.SlogField()}
			if w.isClosing() {
				reason = codersdk.DisconnectReasonServerShutdown
				fields = append(fields, serverShutdownFields()...)
			} else {
				fields = append(fields, reason.SlogField(), reason.SlogExpectedField())
			}
			if !reason.Expected() {
				w.logger.Flush(context.Background())
			}
			//nolint: gocritic // JetBrains is a proper noun and should be capitalized
			w.logger.Info(context.Background(), "JetBrains channel closed",
				fields...,
			)
			connReporter.Disconnect(proto.DisconnectEvent{
				Code:    0,
				Reason:  string(reason),
				RxBytes: rxbytes,
				TxBytes: txbytes,
			})
		},
	}, r, err
}

// ChannelTracker is a wrapper around gossh.Channel that tracks the number of
// bytes transferred and calls done() once with the byte counts after the
// channel is closed.
//
// A Read or Write can still be in flight when Close is called, for example a
// Write whose bytes are already on the wire but not yet counted. done() runs
// when Close has been called and no Read or Write is in flight, so the
// reported counts include those calls. Close does not wait for them: an SSH
// channel's Read and Write only return once the peer closes the channel or
// the connection closes, so waiting could block the caller indefinitely.
type ChannelTracker struct {
	gossh.Channel
	done    func(int64, int64)
	rxBytes atomic.Int64
	txBytes atomic.Int64

	mu       sync.Mutex
	inFlight int
	closed   bool
	reported bool
}

func (c *ChannelTracker) Close() error {
	err := c.Channel.Close()
	c.mu.Lock()
	c.closed = true
	c.mu.Unlock()
	c.reportIfDone()
	return err
}

func (c *ChannelTracker) Read(p []byte) (int, error) {
	return c.track(c.Channel.Read, p, &c.rxBytes)
}

func (c *ChannelTracker) Write(p []byte) (int, error) {
	return c.track(c.Channel.Write, p, &c.txBytes)
}

func (c *ChannelTracker) Stderr() io.ReadWriter {
	return &channelTrackerStream{
		ReadWriter: c.Channel.Stderr(),
		tracker:    c,
	}
}

// track runs fn as an in-flight call and adds the bytes it transferred to
// counter before the call stops counting as in flight.
func (c *ChannelTracker) track(fn func([]byte) (int, error), p []byte, counter *atomic.Int64) (int, error) {
	c.mu.Lock()
	c.inFlight++
	c.mu.Unlock()

	n, err := fn(p)
	if n > 0 {
		counter.Add(int64(n))
	}

	c.mu.Lock()
	c.inFlight--
	c.mu.Unlock()
	c.reportIfDone()
	return n, err
}

// reportIfDone calls done() once the channel is closed and no Read or Write
// is in flight. It calls done() at most once.
func (c *ChannelTracker) reportIfDone() {
	c.mu.Lock()
	if !c.closed || c.inFlight > 0 || c.reported {
		c.mu.Unlock()
		return
	}
	c.reported = true
	c.mu.Unlock()
	c.done(c.rxBytes.Load(), c.txBytes.Load())
}

// channelTrackerStream counts the bytes of a channel's extended stream, such
// as stderr, toward its ChannelTracker.
type channelTrackerStream struct {
	io.ReadWriter
	tracker *ChannelTracker
}

func (s *channelTrackerStream) Read(p []byte) (int, error) {
	return s.tracker.track(s.ReadWriter.Read, p, &s.tracker.rxBytes)
}

func (s *channelTrackerStream) Write(p []byte) (int, error) {
	return s.tracker.track(s.ReadWriter.Write, p, &s.tracker.txBytes)
}

func isJetbrainsProcess(cmdline string) bool {
	opts := []string{
		MagicProcessCmdlineJetBrains,
		MagicProcessCmdlineToolbox,
		MagicProcessCmdlineGateway,
	}

	for _, opt := range opts {
		if strings.Contains(strings.ToLower(cmdline), strings.ToLower(opt)) {
			return true
		}
	}
	return false
}
