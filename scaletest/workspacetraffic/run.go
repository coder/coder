package workspacetraffic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/sloghuman"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/scaletest/harness"
	"github.com/coder/coder/v2/scaletest/loadtestutil"
	"github.com/coder/websocket"
)

type Runner struct {
	client    *codersdk.Client
	webClient *codersdk.Client
	cfg       Config

	// phase is the last stage Run reached: connect, stream or close. It is
	// written only by Run and must be read only after Run returns.
	phase string
	// reconnect is the reconnecting PTY session ID, set only for web
	// terminal traffic. Like phase, read it only after Run returns.
	reconnect uuid.UUID
}

var (
	_ harness.Runnable    = &Runner{}
	_ harness.Cleanable   = &Runner{}
	_ harness.Collectable = &Runner{}
)

// func NewRunner(client *codersdk.Client, cfg Config, metrics *Metrics) *Runner {
func NewRunner(client *codersdk.Client, cfg Config) *Runner {
	webClient := client
	if cfg.WebClient != nil {
		webClient = cfg.WebClient
	}

	return &Runner{
		client:    client,
		webClient: webClient,
		cfg:       cfg,
	}
}

func (r *Runner) Run(ctx context.Context, _ string, logs io.Writer) (err error) {
	ctx, span := tracing.StartSpan(ctx)
	defer span.End()

	logs = loadtestutil.NewSyncWriter(logs)
	logger := slog.Make(sloghuman.Sink(logs)).Leveled(slog.LevelDebug)
	r.client.SetLogger(logger)
	r.client.SetLogBodies(true)

	// Initialize our metrics eagerly. This is mainly so that we can test for the
	// presence of a zero-valued metric as opposed to the absence of a metric.
	r.cfg.ReadMetrics.AddError(0)
	r.cfg.ReadMetrics.AddTotal(0)
	r.cfg.ReadMetrics.ObserveLatency(0)
	r.cfg.WriteMetrics.AddError(0)
	r.cfg.WriteMetrics.AddTotal(0)
	r.cfg.WriteMetrics.ObserveLatency(0)

	var (
		agentID             = r.cfg.AgentID
		reconnect           = uuid.New()
		height       uint16 = 25
		width        uint16 = 80
		tickInterval        = r.cfg.TickInterval
		bytesPerTick        = r.cfg.BytesPerTick
		echo                = r.cfg.Echo
	)

	logger = logger.With(
		slog.F("agent_id", agentID),
		slog.F("workspace_id", r.cfg.WorkspaceID),
		slog.F("workspace_name", r.cfg.WorkspaceName),
		slog.F("agent_name", r.cfg.AgentName),
	)

	logger.Debug(ctx, "config",
		slog.F("reconnecting_pty_id", reconnect),
		slog.F("height", height),
		slog.F("width", width),
		slog.F("tick_interval", tickInterval),
		slog.F("bytes_per_tick", bytesPerTick),
	)

	// Set a deadline for stopping the test.
	start := time.Now()
	deadlineCtx, cancel := context.WithDeadline(ctx, start.Add(r.cfg.Duration))
	defer cancel()
	logger.Debug(ctx, "connect to workspace agent")

	output := "/dev/stdout"
	if !echo {
		output = "/dev/null"
	}
	command := fmt.Sprintf("dd if=/dev/stdin of=%s bs=%d status=none", output, bytesPerTick)

	method := r.cfg.method()
	connectionMetrics := r.cfg.ConnectionMetrics
	connectionMetrics.initConnection(method)
	connectionMetrics.connectionAttempted(method)
	connectStart := time.Now()
	r.phase = "connect"

	var conn *countReadWriteCloser
	switch method {
	case connectionMethodApp:
		logger.Info(ctx, "sending traffic to workspace app", slog.F("app", r.cfg.App.Name))
		conn, err = appClientConn(ctx, r.webClient, r.cfg.App.URL, r.client.URL)
		if err != nil {
			connectionMetrics.connectionFailed(method, err)
			logger.Error(ctx, "connect to workspace app", slog.Error(err))
			return xerrors.Errorf("connect to workspace app: %w", err)
		}

	case connectionMethodSSH:
		logger.Info(ctx, "connecting to workspace agent", slog.F("method", "ssh"))
		// If echo is enabled, disable PTY to avoid double echo and
		// reduce CPU usage.
		requestPTY := !r.cfg.Echo
		conn, err = connectSSH(ctx, r.client, agentID, command, requestPTY, r.cfg.DisableDirect)
		if err != nil {
			connectionMetrics.connectionFailed(method, err)
			logger.Error(ctx, "connect to workspace agent via ssh", slog.Error(err))
			return xerrors.Errorf("connect to workspace via ssh: %w", err)
		}

	default:
		logger.Info(ctx, "connecting to workspace agent", slog.F("method", "reconnectingpty"))
		r.reconnect = reconnect
		conn, err = connectRPTY(ctx, r.webClient, agentID, reconnect, command)
		if err != nil {
			connectionMetrics.connectionFailed(method, err)
			logger.Error(ctx, "connect to workspace agent via reconnectingpty", slog.Error(err))
			return xerrors.Errorf("connect to workspace via reconnectingpty: %w", err)
		}
	}
	connectionMetrics.connectionEstablished(method, time.Since(connectStart).Seconds())
	r.phase = "stream"

	defer connectionMetrics.connectionClosed(method)

	conn.readMetrics = r.cfg.ReadMetrics
	conn.writeMetrics = r.cfg.WriteMetrics

	logTrafficSummary := func() {
		//nolint:gocritic
		logger.Info(ctx, "traffic summary",
			slog.F("actual_bytes_read", r.cfg.ReadMetrics.GetTotalBytes()),
			slog.F("actual_bytes_written", r.cfg.WriteMetrics.GetTotalBytes()),
		)
	}

	// Create a ticker for sending data to the conn.
	tick := time.NewTicker(tickInterval)
	defer tick.Stop()

	// Now we begin writing random data to the conn.
	rch := make(chan error, 1)
	wch := make(chan error, 1)

	// Read until connection is closed.
	go func() {
		logger.Debug(ctx, "reading from agent")
		readErr := drain(conn)
		logger.Debug(ctx, "done reading from agent")
		rch <- readErr
		close(rch)
	}()

	// Write random data to the conn every tick.
	go func() {
		logger.Debug(ctx, "writing to agent")
		writeErr := writeRandomData(deadlineCtx, conn, bytesPerTick, tick.C)
		logger.Debug(ctx, "done writing to agent")
		wch <- writeErr
		close(wch)
	}()

	// Preserve the first failure. A remote EOF must not be hidden by the
	// next write or by a later, locally initiated shutdown.
	defer logTrafficSummary()
	select {
	case <-deadlineCtx.Done():
		r.phase = "close"
	case readErr := <-rch:
		if readErr == nil {
			readErr = closedEarlyError(start, r.cfg.Duration)
		}
		err = xerrors.Errorf("read from agent: %w", readErr)
	case writeErr := <-wch:
		if writeErr == nil && deadlineCtx.Err() == nil {
			writeErr = closedEarlyError(start, r.cfg.Duration)
		}
		if writeErr != nil {
			err = xerrors.Errorf("write to agent: %w", writeErr)
		} else {
			r.phase = "close"
		}
	}
	cancel()

	// Bound the entire shutdown, including Close itself. The buffered
	// channels let a late completion return even if the timer has fired.
	closed := make(chan error, 1)
	go func() { closed <- conn.Close() }()
	timer := time.NewTimer(waitCloseTimeout)
	defer timer.Stop()
	readDone, writeDone, closeDone := rch, wch, closed
	for readDone != nil || writeDone != nil || closeDone != nil {
		select {
		case <-timer.C:
			return errors.Join(err, xerrors.Errorf("timed out waiting for traffic shutdown: %w", context.DeadlineExceeded))
		case readErr := <-readDone:
			readDone = nil
			if err == nil && readErr != nil {
				err = xerrors.Errorf("read from agent: %w", readErr)
			}
		case writeErr := <-writeDone:
			writeDone = nil
			if err == nil && writeErr != nil {
				err = xerrors.Errorf("write to agent: %w", writeErr)
			}
		case closeErr := <-closeDone:
			closeDone = nil
			switch {
			case errors.Is(closeErr, errRPTYGracefulCloseTimeout):
				logger.Warn(ctx, "close agent connection", slog.Error(closeErr))
			case err == nil && closeErr != nil && !errors.Is(closeErr, io.EOF):
				err = xerrors.Errorf("close agent connection: %w", closeErr)
			}
		}
	}
	if err == nil && r.cfg.ReadMetrics.GetTotalBytes() == 0 {
		return errNoData
	}
	return err
}

// errConnectionClosedEarly reports that the read or write loop ended cleanly
// before the test duration elapsed. Reads and writes end cleanly only once
// the connection is closed, and Run closes it only at the deadline, so an
// earlier end means the remote side closed the connection.
var errConnectionClosedEarly = xerrors.New("connection closed before test duration elapsed")

var errNoData = xerrors.New("zero bytes read from agent")

func closedEarlyError(start time.Time, duration time.Duration) error {
	return xerrors.Errorf("after %s of %s: %w",
		time.Since(start).Truncate(time.Millisecond), duration, errConnectionClosedEarly)
}

const (
	BytesReadMetric    = "bytes_read"
	BytesWrittenMetric = "bytes_written"
)

func (r *Runner) GetMetrics() map[string]any {
	return map[string]any{
		BytesReadMetric:    r.cfg.ReadMetrics.GetTotalBytes(),
		BytesWrittenMetric: r.cfg.WriteMetrics.GetTotalBytes(),
	}
}

// Cleanup does nothing, successfully.
func (*Runner) Cleanup(context.Context, string, io.Writer) error {
	return nil
}

// drain drains from src until it returns io.EOF or ctx times out.
func drain(src io.Reader) error {
	if _, err := io.Copy(io.Discard, src); err != nil {
		if xerrors.Is(err, io.EOF) {
			return nil
		}
		if xerrors.Is(err, io.ErrClosedPipe) {
			return nil
		}
		if xerrors.Is(err, context.Canceled) {
			return nil
		}
		if xerrors.Is(err, context.DeadlineExceeded) {
			return nil
		}
		if xerrors.As(err, &websocket.CloseError{}) {
			return nil
		}
		return err
	}
	return nil
}

// Allowed characters for random strings, exclude most of the 0x00 - 0x1F range.
var allowedChars = []byte("\t !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_`abcdefghijklmnopqrstuvwxyz{|}")

func writeRandomData(ctx context.Context, dst io.Writer, size int64, tick <-chan time.Time) error {
	var b bytes.Buffer
	p := make([]byte, size-1)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick:
		}
		b.Reset()

		p := mustRandom(p)
		for _, c := range p {
			_, _ = b.WriteRune(rune(allowedChars[c%byte(len(allowedChars))]))
		}
		_, _ = b.WriteString("\n")
		if _, err := b.WriteTo(dst); err != nil {
			if xerrors.Is(err, io.EOF) {
				return nil
			}
			if xerrors.Is(err, io.ErrClosedPipe) {
				return nil
			}
			if xerrors.Is(err, context.Canceled) {
				return nil
			}
			if xerrors.Is(err, context.DeadlineExceeded) {
				return nil
			}
			if xerrors.As(err, &websocket.CloseError{}) {
				return nil
			}
			return err
		}
	}
}

// mustRandom writes pseudo random bytes to p and panics if it fails.
func mustRandom(p []byte) []byte {
	n, err := rand.Read(p) //nolint:gosec // We want pseudorandomness here to avoid entropy issues.
	if err != nil {
		panic(err)
	}

	return p[:n]
}
