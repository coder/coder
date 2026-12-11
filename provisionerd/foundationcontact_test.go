package provisionerd_test

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"
	"google.golang.org/grpc/codes"
	protobuf "google.golang.org/protobuf/proto"
	"storj.io/drpc"
	"storj.io/drpc/drpcerr"
	"storj.io/drpc/drpcmux"
	"storj.io/drpc/drpcserver"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// contactCoderd is a coderd that hands out one job, records what the daemon
// sends for it, and answers as the test tells it.
type contactCoderd struct {
	t       *testing.T
	done    <-chan struct{}
	acquire *acquireOne
	// taken receives the result that coderd took.
	taken chan protobuf.Message
	// refused is closed when coderd has refused a result.
	refused     chan struct{}
	refusedOnce sync.Once
	// resultArrived is closed when a result has reached coderd, which may
	// not have answered it yet.
	resultArrived     chan struct{}
	resultArrivedOnce sync.Once
	// forbiddenDials receives one value for each dial answered 403.
	forbiddenDials chan struct{}

	mu sync.Mutex // Protects following.
	// refuseUpdates answers every update with an error.
	refuseUpdates bool
	// refuseLines answers every update that carries log lines with an
	// error.
	refuseLines bool
	// answer is the answer to an update that is not refused.
	answer *proto.UpdateJobResponse
	// refuseResults is the number of results still to refuse, and
	// resultRefusal is the answer to each of them.
	refuseResults int
	resultRefusal error
	// forbidDials is the number of dials still to answer 403.
	forbidDials int
	// logs are the log lines of the updates that were not refused.
	logs []*proto.Log
	// results are the results the daemon sent, refused ones included.
	results []protobuf.Message
	waiters []*updateWaiter
	// resultsHeld is not nil while coderd answers no result.
	resultsHeld chan struct{}
	// held is not nil while coderd takes its time: an update that
	// heldMatch matches is answered once held is closed, with an error
	// when heldRefused is set.
	held        chan struct{}
	heldMatch   func(update *proto.UpdateJobRequest, refused bool) bool
	heldRefused bool
	// up is closed while coderd can be dialed.
	up   chan struct{}
	conn drpc.Conn
}

// updateWaiter waits for a number of updates that match.
type updateWaiter struct {
	match   func(update *proto.UpdateJobRequest, refused bool) bool
	missing int
	arrived chan struct{}
}

func newContactCoderd(t *testing.T, done <-chan struct{}, job *proto.AcquiredJob) *contactCoderd {
	up := make(chan struct{})
	close(up)
	return &contactCoderd{
		t:              t,
		done:           done,
		acquire:        newAcquireOne(t, job),
		taken:          make(chan protobuf.Message, 1),
		refused:        make(chan struct{}),
		resultArrived:  make(chan struct{}),
		forbiddenDials: make(chan struct{}, 8),
		answer:         &proto.UpdateJobResponse{},
		resultRefusal:  xerrors.New("coderd refuses the result"),
		up:             up,
	}
}

func (c *contactCoderd) dial(ctx context.Context) (proto.DRPCProvisionerDaemonClient, error) {
	c.mu.Lock()
	up := c.up
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-up:
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.forbidDials > 0 {
		c.forbidDials--
		c.forbiddenDials <- struct{}{}
		return nil, codersdk.NewError(http.StatusForbidden, codersdk.Response{Message: "Forbidden."})
	}
	client := createProvisionerDaemonClient(c.t, c.done, provisionerDaemonTestServer{
		acquireJobWithCancel: c.acquire.acquireWithCancel,
		updateJob:            c.updateJob,
		completeJob: func(ctx context.Context, completed *proto.CompletedJob) (*proto.Empty, error) {
			return c.result(ctx, completed)
		},
		failJob: func(ctx context.Context, failed *proto.FailedJob) (*proto.Empty, error) {
			return c.result(ctx, failed)
		},
	})
	c.conn = client.DRPCConn()
	return client, nil
}

func (c *contactCoderd) updateJob(ctx context.Context, update *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	refused := c.refuseUpdates || (c.refuseLines && len(update.GetLogs()) > 0)
	for _, waiter := range c.waiters {
		if waiter.missing == 0 || !waiter.match(update, refused) {
			continue
		}
		waiter.missing--
		if waiter.missing == 0 {
			close(waiter.arrived)
		}
	}
	if held := c.held; held != nil && c.heldMatch(update, refused) {
		c.mu.Unlock()
		select {
		case <-held:
		case <-ctx.Done():
		}
		c.mu.Lock()
		refused = refused || c.heldRefused
	}
	if refused {
		return nil, xerrors.New("coderd refuses the update")
	}
	c.logs = append(c.logs, update.GetLogs()...)
	return c.answer, nil
}

// holdResults has coderd answer no result until releaseResults.
func (c *contactCoderd) holdResults() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resultsHeld = make(chan struct{})
}

func (c *contactCoderd) releaseResults() {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.resultsHeld)
	c.resultsHeld = nil
}

func (c *contactCoderd) result(ctx context.Context, result protobuf.Message) (*proto.Empty, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resultArrivedOnce.Do(func() { close(c.resultArrived) })
	if held := c.resultsHeld; held != nil {
		c.mu.Unlock()
		select {
		case <-held:
			c.mu.Lock()
		case <-ctx.Done():
			// The daemon gave the call up, and coderd has no result.
			c.mu.Lock()
			return nil, ctx.Err()
		}
	}
	c.results = append(c.results, result)
	if c.refuseResults > 0 {
		c.refuseResults--
		c.refusedOnce.Do(func() { close(c.refused) })
		return nil, c.resultRefusal
	}
	select {
	case c.taken <- result:
	default:
		assert.Fail(c.t, "coderd took a second result")
	}
	return &proto.Empty{}, nil
}

// expectUpdates returns a waiter whose arrived is closed when the daemon has
// sent n more updates that match, counted from this call.
func (c *contactCoderd) expectUpdates(n int, match func(update *proto.UpdateJobRequest, refused bool) bool) *updateWaiter {
	waiter := &updateWaiter{match: match, missing: n, arrived: make(chan struct{})}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.waiters = append(c.waiters, waiter)
	return waiter
}

// awaitUpdates waits until the daemon has sent n more updates that match.
func (c *contactCoderd) awaitUpdates(ctx context.Context, n int, match func(update *proto.UpdateJobRequest, refused bool) bool) {
	c.t.Helper()
	testutil.TryReceive(ctx, c.t, c.expectUpdates(n, match).arrived)
}

func anyUpdate(*proto.UpdateJobRequest, bool) bool {
	return true
}

// carries matches an update that holds a log line with the output, and that
// coderd refused or did not.
func carries(output string, wantRefused bool) func(*proto.UpdateJobRequest, bool) bool {
	return func(update *proto.UpdateJobRequest, refused bool) bool {
		return refused == wantRefused && slices.ContainsFunc(update.GetLogs(), func(log *proto.Log) bool {
			return log.GetOutput() == output
		})
	}
}

func (c *contactCoderd) setRefuseLines(refuse bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refuseLines = refuse
}

func (c *contactCoderd) setRefuseUpdates(refuse bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refuseUpdates = refuse
}

// hold has coderd answer no update that matches until release. The other
// updates are answered at once.
func (c *contactCoderd) hold(match func(update *proto.UpdateJobRequest, refused bool) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.held = make(chan struct{})
	c.heldMatch = match
	c.heldRefused = false
}

// refuseHeld answers the updates that hold holds with an error.
func (c *contactCoderd) refuseHeld() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.heldRefused = true
	close(c.held)
	c.held = nil
}

func (c *contactCoderd) release() {
	c.mu.Lock()
	defer c.mu.Unlock()
	close(c.held)
	c.held = nil
}

func (c *contactCoderd) setAnswer(answer *proto.UpdateJobResponse) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.answer = answer
}

func (c *contactCoderd) setRefuseResults(n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.refuseResults = n
}

func (c *contactCoderd) setResultRefusal(refusal error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.resultRefusal = refusal
}

// cut closes the connection to coderd. A dial waits until restore.
func (c *contactCoderd) cut() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.up = make(chan struct{})
	_ = c.conn.Close()
}

// restore lets coderd be dialed again. The first forbidden dials are
// answered 403.
func (c *contactCoderd) restore(forbidden int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.forbidDials = forbidden
	close(c.up)
}

func (c *contactCoderd) sentResults() []protobuf.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.results)
}

// provisionerOutputs returns the lines of the provisioner that coderd has.
func (c *contactCoderd) provisionerOutputs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var outputs []string
	for _, log := range c.logs {
		if log.GetSource() == proto.LogSource_PROVISIONER {
			outputs = append(outputs, log.GetOutput())
		}
	}
	return outputs
}

// contactProvisioner is a provisioner that answers Init at once and Apply
// when the test tells it. It records the cancels it is sent.
type contactProvisioner struct {
	// applying is closed when the Apply has arrived.
	applying chan struct{}
	// canceled is closed at the first cancel, and killed at the first one
	// with kill.
	canceled chan struct{}
	killed   chan struct{}
	// ended is closed when the session is over.
	ended chan struct{}
	// responses are sent to the daemon in their order.
	responses chan *sdkproto.Response

	mu      sync.Mutex // Protects following.
	cancels []*sdkproto.CancelRequest
}

func newContactProvisioner() *contactProvisioner {
	return &contactProvisioner{
		applying:  make(chan struct{}),
		canceled:  make(chan struct{}),
		killed:    make(chan struct{}),
		ended:     make(chan struct{}),
		responses: make(chan *sdkproto.Response),
	}
}

func (p *contactProvisioner) Session(stream sdkproto.DRPCProvisioner_SessionStream) error {
	defer close(p.ended)
	requests := make(chan *sdkproto.Request)
	go func() {
		defer close(requests)
		for {
			request, err := stream.Recv()
			if err != nil {
				return
			}
			select {
			case requests <- request:
			case <-stream.Context().Done():
				return
			}
		}
	}()

	for {
		select {
		case request, ok := <-requests:
			if !ok {
				return nil
			}
			switch request.Type.(type) {
			case *sdkproto.Request_Init:
				err := stream.Send(&sdkproto.Response{Type: &sdkproto.Response_Init{Init: &sdkproto.InitComplete{}}})
				if err != nil {
					return err
				}
			case *sdkproto.Request_Apply:
				close(p.applying)
			case *sdkproto.Request_Cancel:
				p.cancel(request.GetCancel())
			}
		case response := <-p.responses:
			err := stream.Send(response)
			if err != nil {
				return err
			}
		}
	}
}

func (p *contactProvisioner) cancel(cancel *sdkproto.CancelRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.cancels) == 0 {
		close(p.canceled)
	}
	if cancel.GetKill() && !slices.ContainsFunc(p.cancels, (*sdkproto.CancelRequest).GetKill) {
		close(p.killed)
	}
	p.cancels = append(p.cancels, cancel)
}

// kills returns, for each cancel the provisioner was sent, whether it asked
// for a kill.
func (p *contactProvisioner) kills() []bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	kills := []bool{}
	for _, cancel := range p.cancels {
		kills = append(kills, cancel.GetKill())
	}
	return kills
}

func (p *contactProvisioner) log(ctx context.Context, t *testing.T, output string) {
	t.Helper()
	testutil.RequireSend(ctx, t, p.responses, &sdkproto.Response{Type: &sdkproto.Response_Log{
		Log: &sdkproto.Log{Level: sdkproto.LogLevel_INFO, Output: output},
	}})
}

func (p *contactProvisioner) complete(ctx context.Context, t *testing.T, complete *sdkproto.ApplyComplete) {
	t.Helper()
	testutil.RequireSend(ctx, t, p.responses, &sdkproto.Response{Type: &sdkproto.Response_Apply{Apply: complete}})
}

func (p *contactProvisioner) client(t *testing.T) sdkproto.DRPCProvisionerClient {
	t.Helper()
	clientPipe, serverPipe := drpcsdk.ProvisionerMemTransportPipe()
	t.Cleanup(func() {
		_ = clientPipe.Close()
		_ = serverPipe.Close()
	})
	mux := drpcmux.New()
	require.NoError(t, sdkproto.DRPCRegisterProvisioner(mux, p))
	server := drpcserver.NewWithOptions(mux, drpcserver.Options{
		Manager: drpcsdk.ProvisionerDRPCOptions(),
	})
	ctx, cancel := context.WithCancel(context.Background())
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = server.Serve(ctx, serverPipe)
	}()
	t.Cleanup(func() {
		cancel()
		<-closed
	})
	return sdkproto.NewDRPCProvisionerClient(clientPipe)
}

// logRecorder is a log sink that keeps the entries with one message.
type logRecorder struct {
	message string
	// logged is closed at the first of them.
	logged chan struct{}

	mu      sync.Mutex // Protects following.
	entries []slog.SinkEntry
}

func newLogRecorder(message string) *logRecorder {
	return &logRecorder{message: message, logged: make(chan struct{})}
}

func (r *logRecorder) LogEntry(_ context.Context, entry slog.SinkEntry) {
	if entry.Message != r.message {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.entries) == 0 {
		close(r.logged)
	}
	r.entries = append(r.entries, entry)
}

func (*logRecorder) Sync() {}

func (r *logRecorder) recorded() []slog.SinkEntry {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.entries)
}

// logFields returns the fields of the log entry by name, as text.
func logFields(entry slog.SinkEntry) map[string]string {
	fields := map[string]string{}
	for _, field := range entry.Fields {
		fields[field.Name] = fmt.Sprint(field.Value)
	}
	return fields
}

// forceCancelInterval is far shorter than any of the tests waits for. A
// foundation build does not use it.
const forceCancelInterval = time.Millisecond

// startApply has a daemon run the Apply of a foundation, and returns once
// the provisioner has the Apply. The daemon logs to the sinks too.
func startApply(ctx context.Context, t *testing.T, sinks ...slog.Sink) (*contactCoderd, *contactProvisioner, *provisionerd.Server) {
	t.Helper()
	// The daemon's default for the buffer of log lines is far longer than
	// the beat, so a beat sends the lines.
	return startApplyIntervals(ctx, t, 50*time.Millisecond, 0, sinks...)
}

// startApplyIntervals is startApply with the time between two beats and the
// time that the daemon buffers log lines.
func startApplyIntervals(ctx context.Context, t *testing.T, updateInterval, logBufferInterval time.Duration, sinks ...slog.Sink) (*contactCoderd, *contactProvisioner, *provisionerd.Server) {
	t.Helper()
	return startApplyOptions(ctx, t, func(options *provisionerd.Options) {
		options.UpdateInterval = updateInterval
		options.LogBufferInterval = logBufferInterval
	}, sinks...)
}

// startApplyOptions is startApply with options of the daemon that configure
// sets.
func startApplyOptions(ctx context.Context, t *testing.T, configure func(*provisionerd.Options), sinks ...slog.Sink) (*contactCoderd, *contactProvisioner, *provisionerd.Server) {
	t.Helper()

	done := make(chan struct{})
	t.Cleanup(func() { close(done) })
	job := foundationJob(proto.FoundationBuildAction_FOUNDATION_APPLY)
	job.GetFoundationBuild().PlanFile = []byte("plan file")
	coderd := newContactCoderd(t, done, job)
	provisioner := newContactProvisioner()

	options := &provisionerd.Options{
		Logger:              slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(sinks...).Named("provisionerd").Leveled(slog.LevelDebug),
		UpdateInterval:      50 * time.Millisecond,
		ForceCancelInterval: forceCancelInterval,
		Connector:           provisionerd.LocalProvisioners{"someprovisioner": provisioner.client(t)},
	}
	configure(options)
	daemon := provisionerd.New(coderd.dial, options)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), testutil.WaitShort)
		defer cancel()
		_ = daemon.Shutdown(ctx, true)
		_ = daemon.Close()
	})

	testutil.TryReceive(ctx, t, provisioner.applying)
	return coderd, provisioner, daemon
}

func completedApply(state string) *proto.CompletedJob {
	return &proto.CompletedJob{
		JobId: "job",
		Type: &proto.CompletedJob_FoundationBuild_{FoundationBuild: &proto.CompletedJob_FoundationBuild{
			State: []byte(state),
		}},
	}
}

func failedApply(message, state string, terraformKilled bool) *proto.FailedJob {
	return &proto.FailedJob{
		JobId: "job",
		Error: message,
		Type: &proto.FailedJob_FoundationBuild_{FoundationBuild: &proto.FailedJob_FoundationBuild{
			State:           []byte(state),
			TerraformKilled: terraformKilled,
		}},
	}
}

// A foundation build outlasts a coderd that does not answer, or that answers
// with errors.
func TestFoundationBuild_Contact(t *testing.T) {
	t.Parallel()

	t.Run("UpdatesRefused", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.setRefuseUpdates(true)
		provisioner.log(ctx, t, "a line during the outage")
		coderd.awaitUpdates(ctx, 1, carries("a line during the outage", true))
		coderd.awaitUpdates(ctx, 3, anyUpdate)
		require.Empty(t, provisioner.kills(), "the build is not canceled")
		require.Empty(t, coderd.sentResults(), "the build is not failed")

		coderd.setRefuseUpdates(false)
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.Equal(t, []string{"a line during the outage"}, coderd.provisionerOutputs())
		require.Empty(t, provisioner.kills())
		require.NoError(t, daemon.Close())
	})

	// coderd answers every update with an error and takes the result. The
	// result does not wait for the lines.
	t.Run("ResultWhileUpdatesRefused", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.setRefuseUpdates(true)
		provisioner.log(ctx, t, "a line that coderd refuses")
		coderd.awaitUpdates(ctx, 1, carries("a line that coderd refuses", true))
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
	})

	// The build goes on while coderd takes its time over an update, and the
	// lines of an update that fails stay ahead of those that came since.
	t.Run("UpdateInFlight", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.setRefuseUpdates(true)
		// coderd holds the update with the line, so no later update
		// carries it: the update is waited for from before the line.
		withFirst := carries("first", true)
		coderd.hold(withFirst)
		first := coderd.expectUpdates(1, withFirst)
		provisioner.log(ctx, t, "first")
		testutil.TryReceive(ctx, t, first.arrived)
		provisioner.log(ctx, t, "second")
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})
		testutil.TryReceive(ctx, t, provisioner.ended)

		coderd.setRefuseUpdates(false)
		coderd.release()

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.Equal(t, []string{"first", "second"}, coderd.provisionerOutputs())
		require.NoError(t, daemon.Close())
	})

	// The lines held for coderd are bounded at 1 MiB of output. Lines that
	// do not fit are dropped, and there is room again once coderd has taken
	// what was held.
	t.Run("HeldLogLines", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		const lineSize = 300 << 10
		line := func(i int) string {
			return strconv.Itoa(i) + strings.Repeat("x", lineSize-1)
		}
		coderd.setRefuseUpdates(true)
		for i := 1; i <= 5; i++ {
			provisioner.log(ctx, t, line(i))
		}
		// The daemon has every line above once it has this one.
		provisioner.log(ctx, t, "short")
		coderd.awaitUpdates(ctx, 1, carries("short", true))

		// coderd takes the lines once, so that update is waited for from
		// before coderd takes updates again.
		taken := coderd.expectUpdates(1, carries("short", false))
		coderd.setRefuseUpdates(false)
		testutil.TryReceive(ctx, t, taken.arrived)
		// The daemon has the answer to that update once it sends another.
		coderd.awaitUpdates(ctx, 1, anyUpdate)
		provisioner.log(ctx, t, line(6))
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		var got []string
		for _, output := range coderd.provisionerOutputs() {
			got = append(got, output[:1]+":"+strconv.Itoa(len(output)))
		}
		size := strconv.Itoa(lineSize)
		require.Equal(t, []string{"1:" + size, "2:" + size, "3:" + size, "s:5", "6:" + size}, got)
		require.NoError(t, daemon.Close())
	})

	// Once the build has its result, the heartbeat writes no line on
	// contact: a beat that was under way when the result came, and that
	// coderd refuses after it, gives no line that the build goes on.
	t.Run("NoContactLineWithResult", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		goingOn := newLogRecorder("coderd does not answer, the foundation build goes on")
		answers := newLogRecorder("coderd answers again")
		coderd, provisioner, daemon := startApply(ctx, t, goingOn, answers)
		// Only a beat sends an update with no log lines.
		beat := func(update *proto.UpdateJobRequest, _ bool) bool {
			return len(update.GetLogs()) == 0
		}

		underWay := coderd.expectUpdates(1, beat)
		coderd.hold(beat)
		testutil.TryReceive(ctx, t, underWay.arrived)
		// coderd does not take the result until the heartbeat has gone on,
		// so the runner keeps the heartbeat.
		coderd.setRefuseResults(math.MaxInt)
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})
		testutil.Eventually(ctx, t, func(context.Context) bool {
			return daemon.ResultHeld()
		}, testutil.IntervalFast)
		// The next beat comes after the heartbeat has read the answer to
		// this one.
		next := coderd.expectUpdates(1, beat)
		coderd.refuseHeld()
		testutil.TryReceive(ctx, t, next.arrived)
		coderd.setRefuseResults(0)

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.Empty(t, goingOn.recorded())
		require.Empty(t, answers.recorded())
	})

	// coderd answers every update that carries log lines with an error. The
	// same beat sends an update without lines, and what coderd answers to
	// that reaches the provisioner. The lines are held and sent again.
	for _, tc := range []struct {
		name   string
		answer *proto.UpdateJobResponse
		// killed is whether the answer ends the build.
		killed bool
	}{
		{name: "LinesRefusedStopped", answer: &proto.UpdateJobResponse{Stop: true}, killed: true},
		{name: "LinesRefusedCanceled", answer: &proto.UpdateJobResponse{Canceled: true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			notAnswered := newLogRecorder("coderd does not answer, the foundation build goes on")
			linesRefused := newLogRecorder("coderd answered the log lines of the foundation build with an error, sending them again")
			coderd, provisioner, daemon := startApply(ctx, t, notAnswered, linesRefused)

			coderd.setRefuseLines(true)
			provisioner.log(ctx, t, "a line")
			coderd.awaitUpdates(ctx, 1, carries("a line", true))
			coderd.setAnswer(tc.answer)
			message := "canceled"
			if tc.killed {
				message = "killed"
				testutil.TryReceive(ctx, t, provisioner.killed)
			} else {
				testutil.TryReceive(ctx, t, provisioner.canceled)
			}

			// The line goes again with every beat, and coderd takes it once
			// it answers lines.
			coderd.awaitUpdates(ctx, 2, carries("a line", true))
			taken := coderd.expectUpdates(1, carries("a line", false))
			coderd.setRefuseLines(false)
			testutil.TryReceive(ctx, t, taken.arrived)
			provisioner.complete(ctx, t, &sdkproto.ApplyComplete{Error: message, State: []byte("partial state")})

			requireProto(t, failedApply(message, "partial state", tc.killed || runtime.GOOS == "windows"), testutil.TryReceive(ctx, t, coderd.taken))
			require.NoError(t, daemon.Close())
			require.Equal(t, []bool{tc.killed}, provisioner.kills())
			require.Equal(t, []string{"a line"}, coderd.provisionerOutputs())
			// coderd answered every beat, and the refused lines are warned
			// of once.
			require.Empty(t, notAnswered.recorded())
			require.Len(t, linesRefused.recorded(), 1)
		})
	}

	// coderd takes the lines between two times that it answers them with an
	// error. Each time is warned of once.
	t.Run("LinesRefusedAgain", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		linesRefused := newLogRecorder("coderd answered the log lines of the foundation build with an error, sending them again")
		coderd, provisioner, daemon := startApply(ctx, t, linesRefused)

		for _, line := range []string{"first", "second"} {
			coderd.setRefuseLines(true)
			provisioner.log(ctx, t, line)
			coderd.awaitUpdates(ctx, 2, carries(line, true))
			taken := coderd.expectUpdates(1, carries(line, false))
			coderd.setRefuseLines(false)
			testutil.TryReceive(ctx, t, taken.arrived)
		}
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
		require.Equal(t, []string{"first", "second"}, coderd.provisionerOutputs())
		require.Len(t, linesRefused.recorded(), 2)
	})

	// The warning comes again when coderd refuses lines again, also when
	// the lines in between did not go with a beat: here the daemon sends a
	// line a few milliseconds after it got it, long before the next beat.
	t.Run("LinesRefusedAgainAfterTheBufferSentThem", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		linesRefused := newLogRecorder("coderd answered the log lines of the foundation build with an error, sending them again")
		coderd, provisioner, daemon := startApplyIntervals(ctx, t, 400*time.Millisecond, 5*time.Millisecond, linesRefused)
		// warned waits for the nth warning. It comes with a beat.
		warned := func(n int) {
			t.Helper()
			testutil.Eventually(ctx, t, func(context.Context) bool {
				return len(linesRefused.recorded()) == n
			}, testutil.IntervalFast)
		}

		coderd.setRefuseLines(true)
		provisioner.log(ctx, t, "first")
		warned(1)

		taken := coderd.expectUpdates(1, carries("second", false))
		coderd.setRefuseLines(false)
		provisioner.log(ctx, t, "second")
		testutil.TryReceive(ctx, t, taken.arrived)

		refused := coderd.expectUpdates(1, carries("third", true))
		coderd.setRefuseLines(true)
		provisioner.log(ctx, t, "third")
		testutil.TryReceive(ctx, t, refused.arrived)
		warned(2)

		coderd.setRefuseLines(false)
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
		require.Equal(t, []string{"first", "second", "third"}, coderd.provisionerOutputs())
		require.Len(t, linesRefused.recorded(), 2)
	})

	// A result that coderd refuses is sent again as it is, whatever code
	// but proto.ErrCodeResultRefused the answer has.
	for _, tc := range []struct {
		name    string
		apply   *sdkproto.ApplyComplete
		refusal error
		want    protobuf.Message
	}{
		{
			name:    "CompletedRefused",
			apply:   &sdkproto.ApplyComplete{State: []byte("new state")},
			refusal: xerrors.New("coderd refuses the result"),
			want:    completedApply("new state"),
		},
		{
			name:    "FailedRefused",
			apply:   &sdkproto.ApplyComplete{Error: "apply failed", State: []byte("partial state")},
			refusal: xerrors.New("coderd refuses the result"),
			want:    failedApply("apply failed", "partial state", false),
		},
		{
			name:    "RefusedWithAnotherCode",
			apply:   &sdkproto.ApplyComplete{State: []byte("new state")},
			refusal: drpcerr.WithCode(xerrors.New("coderd is not ready"), uint64(codes.Unavailable)),
			want:    completedApply("new state"),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			resent := newLogRecorder("coderd did not take the result of the foundation build, sending it again")
			coderd, provisioner, daemon := startApply(ctx, t, resent)

			coderd.setResultRefusal(tc.refusal)
			coderd.setRefuseResults(2)
			provisioner.complete(ctx, t, tc.apply)

			requireProto(t, tc.want, testutil.TryReceive(ctx, t, coderd.taken))
			// The daemon has coderd's answer to that result once it asks for
			// its next job. A close before the answer logs one more try.
			testutil.TryReceive(ctx, t, coderd.acquire.complete)
			require.NoError(t, daemon.Close())
			sent := coderd.sentResults()
			require.Len(t, sent, 3)
			for _, result := range sent {
				requireProto(t, tc.want, result)
			}

			// The first try that fails is logged as a warning, and each one
			// with the answer and the number of tries.
			entries := resent.recorded()
			require.Len(t, entries, 2)
			require.Equal(t, slog.LevelWarn, entries[0].Level)
			require.Equal(t, slog.LevelDebug, entries[1].Level)
			for i, entry := range entries {
				fields := logFields(entry)
				require.Equal(t, strconv.Itoa(i+1), fields["tries"])
				require.Contains(t, fields["error"], tc.refusal.Error())
			}
		})
	}

	// coderd answers a result with proto.ErrCodeResultRefused. The daemon
	// sends the result once, drops it and acquires another job. The code
	// arrives over the in-memory pipe of a built-in daemon.
	for _, tc := range []struct {
		name  string
		apply *sdkproto.ApplyComplete
		want  protobuf.Message
	}{
		{
			name:  "CompletedRefusedForGood",
			apply: &sdkproto.ApplyComplete{State: []byte("new state")},
			want:  completedApply("new state"),
		},
		{
			name:  "FailedRefusedForGood",
			apply: &sdkproto.ApplyComplete{Error: "apply failed", State: []byte("new state")},
			want:  failedApply("apply failed", "new state", false),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			dropped := newLogRecorder("coderd refused the result of the foundation build, dropping it")
			coderd, provisioner, daemon := startApply(ctx, t, dropped)

			coderd.setResultRefusal(drpcerr.WithCode(xerrors.New("no such job"), proto.ErrCodeResultRefused))
			coderd.setRefuseResults(math.MaxInt)
			provisioner.complete(ctx, t, tc.apply)

			testutil.TryReceive(ctx, t, coderd.acquire.complete)
			require.NoError(t, daemon.Close())
			sent := coderd.sentResults()
			require.Len(t, sent, 1)
			requireProto(t, tc.want, sent[0])

			entries := dropped.recorded()
			require.Len(t, entries, 1)
			require.Equal(t, slog.LevelError, entries[0].Level)
			fields := logFields(entries[0])
			require.Equal(t, "job", fields["job_id"])
			require.Equal(t, "1", fields["tries"])
			require.Contains(t, fields["error"], "no such job")
			require.NotContains(t, fmt.Sprint(fields), "new state")
		})
	}

	// A daemon that closes with a result that coderd refuses sends no
	// failure in its place. When the time for the delivery has passed, the
	// close has the error of a result that coderd does not have.
	t.Run("ClosedWithResult", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApplyOptions(ctx, t, func(options *provisionerd.Options) {
			// The test waits for this time.
			options.ResultDeliveryTimeout = testutil.IntervalSlow
		})

		coderd.setRefuseResults(math.MaxInt)
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})
		testutil.TryReceive(ctx, t, coderd.refused)

		var notDelivered provisionerd.ResultNotDeliveredError
		require.ErrorAs(t, daemon.Close(), &notDelivered)
		require.Equal(t, "build", notDelivered.Job.FoundationBuildID)
		for _, result := range coderd.sentResults() {
			requireProto(t, completedApply("new state"), result)
		}
	})

	// A redial that is answered 403 does not end the dialing while the
	// daemon holds a result.
	t.Run("RedialForbidden", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.cut()
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})
		testutil.TryReceive(ctx, t, provisioner.ended)

		coderd.restore(2)
		testutil.TryReceive(ctx, t, coderd.forbiddenDials)
		testutil.TryReceive(ctx, t, coderd.forbiddenDials)
		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
	})

	// A daemon that holds no foundation build ends its dialing at a 403.
	t.Run("DialForbidden", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		notAuthorized := newLogRecorder("not authorized to dial coderd")
		var dials atomic.Int64
		daemon := provisionerd.New(func(context.Context) (proto.DRPCProvisionerDaemonClient, error) {
			dials.Add(1)
			return nil, codersdk.NewError(http.StatusForbidden, codersdk.Response{Message: "Forbidden."})
		}, &provisionerd.Options{
			Logger:    slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).AppendSinks(notAuthorized).Named("provisionerd"),
			Connector: provisionerd.LocalProvisioners{},
		})

		testutil.TryReceive(ctx, t, notAuthorized.logged)
		require.NoError(t, daemon.Close())
		require.EqualValues(t, 1, dials.Load())
	})

	// The provisioner is asked to cancel once, and the daemon waits for it
	// however long it takes.
	t.Run("Canceled", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.setAnswer(&proto.UpdateJobResponse{Canceled: true})
		testutil.TryReceive(ctx, t, provisioner.canceled)
		// Each of these updates is answered canceled, and they take far
		// longer than forceCancelInterval.
		coderd.awaitUpdates(ctx, 5, anyUpdate)
		require.Empty(t, coderd.sentResults(), "the build is not failed")

		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{Error: "canceled", State: []byte("partial state")})

		requireProto(t, failedApply("canceled", "partial state", runtime.GOOS == "windows"), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
		require.Equal(t, []bool{false}, provisioner.kills())
	})

	// coderd ends a build that was canceled before.
	t.Run("StoppedAfterCancel", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.setAnswer(&proto.UpdateJobResponse{Canceled: true})
		testutil.TryReceive(ctx, t, provisioner.canceled)
		coderd.setAnswer(&proto.UpdateJobResponse{Canceled: true, Stop: true})
		testutil.TryReceive(ctx, t, provisioner.killed)

		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{Error: "killed", State: []byte("partial state")})

		requireProto(t, failedApply("killed", "partial state", true), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
		require.Equal(t, []bool{false, true}, provisioner.kills())
	})

	t.Run("Stopped", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.setAnswer(&proto.UpdateJobResponse{Stop: true})
		testutil.TryReceive(ctx, t, provisioner.killed)

		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{Error: "killed", State: []byte("partial state")})

		requireProto(t, failedApply("killed", "partial state", true), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
		require.Equal(t, []bool{true}, provisioner.kills())
	})

	// Terraform had finished when the kill reached the provisioner.
	t.Run("StoppedTooLate", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.setAnswer(&proto.UpdateJobResponse{Stop: true})
		testutil.TryReceive(ctx, t, provisioner.killed)

		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
	})

	// coderd ends a build whose result the daemon holds.
	t.Run("StoppedWithResult", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		coderd, provisioner, daemon := startApply(ctx, t)

		coderd.setRefuseResults(math.MaxInt)
		provisioner.complete(ctx, t, &sdkproto.ApplyComplete{State: []byte("new state")})
		testutil.TryReceive(ctx, t, coderd.refused)
		coderd.setAnswer(&proto.UpdateJobResponse{Stop: true})
		coderd.awaitUpdates(ctx, 2, anyUpdate)
		coderd.setRefuseResults(0)

		requireProto(t, completedApply("new state"), testutil.TryReceive(ctx, t, coderd.taken))
		require.NoError(t, daemon.Close())
		require.Empty(t, provisioner.kills())
	})
}
