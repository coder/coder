package provisionerd

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sync"
	"time"

	"github.com/hashicorp/yamux"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/valyala/fasthttp/fasthttputil"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.14.0"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"
	protobuf "google.golang.org/protobuf/proto"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/tracing"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionerd/runner"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/retry"
)

// Dialer represents the function to create a daemon client connection.
type Dialer func(ctx context.Context) (proto.DRPCProvisionerDaemonClient, error)

// ConnectResponse is the response returned asynchronously from Connector.Connect
// containing either the Provisioner Client or an Error.  The Job is also returned
// unaltered to disambiguate responses if the respCh is shared among multiple jobs
type ConnectResponse struct {
	Job    *proto.AcquiredJob
	Client sdkproto.DRPCProvisionerClient
	Error  error
}

// Connector allows the provisioner daemon to Connect to a provisioner
// for the given job.
type Connector interface {
	// Connect to the correct provisioner for the given job. The response is
	// delivered asynchronously over the respCh.  If the provided context expires,
	// the Connector may stop waiting for the provisioner and return an error
	// response.
	Connect(ctx context.Context, job *proto.AcquiredJob, respCh chan<- ConnectResponse)
}

// Options provides customizations to the behavior of a provisioner daemon.
type Options struct {
	Logger         slog.Logger
	TracerProvider trace.TracerProvider
	Metrics        *Metrics

	ExternalProvisioner bool
	ForceCancelInterval time.Duration
	UpdateInterval      time.Duration
	LogBufferInterval   time.Duration
	// KillOnCloseTimeout, ResultDeliveryMinimum and ResultDeliveryTimeout
	// are what a daemon that closes gives an Apply or a Destroy of a
	// foundation: the first for the provisioner's answer to the kill, the
	// third for coderd to take the result, and the second for the part of
	// that time that only coderd's answer ends. The defaults are
	// killOnCloseTimeout, DefaultResultDeliveryMinimum and
	// DefaultResultDeliveryTimeout.
	KillOnCloseTimeout    time.Duration
	ResultDeliveryMinimum time.Duration
	ResultDeliveryTimeout time.Duration
	Connector             Connector
	InitConnectionCh      chan struct{} // only to be used in tests
}

// New creates and starts a provisioner daemon.
func New(clientDialer Dialer, opts *Options) *Server {
	if opts == nil {
		opts = &Options{}
	}
	if opts.UpdateInterval == 0 {
		opts.UpdateInterval = 5 * time.Second
	}
	if opts.ForceCancelInterval == 0 {
		opts.ForceCancelInterval = 10 * time.Minute
	}
	if opts.LogBufferInterval == 0 {
		opts.LogBufferInterval = 250 * time.Millisecond
	}
	if opts.KillOnCloseTimeout == 0 {
		opts.KillOnCloseTimeout = killOnCloseTimeout
	}
	if opts.ResultDeliveryMinimum == 0 {
		opts.ResultDeliveryMinimum = DefaultResultDeliveryMinimum
	}
	if opts.ResultDeliveryTimeout == 0 {
		opts.ResultDeliveryTimeout = DefaultResultDeliveryTimeout
	}
	if opts.TracerProvider == nil {
		opts.TracerProvider = trace.NewNoopTracerProvider()
	}
	if opts.Metrics == nil {
		reg := prometheus.NewRegistry()
		mets := NewMetrics(reg)
		opts.Metrics = &mets
	}
	if opts.InitConnectionCh == nil {
		opts.InitConnectionCh = make(chan struct{})
	}

	ctx, ctxCancel := context.WithCancel(context.Background())
	daemon := &Server{
		opts:   opts,
		tracer: opts.TracerProvider.Tracer(tracing.TracerName),

		clientDialer: clientDialer,
		clientCh:     make(chan proto.DRPCProvisionerDaemonClient),

		closeContext:        ctx,
		closeCancel:         ctxCancel,
		closedCh:            make(chan struct{}),
		shuttingDownCh:      make(chan struct{}),
		acquireDoneCh:       make(chan struct{}),
		initConnectionCh:    opts.InitConnectionCh,
		externalProvisioner: opts.ExternalProvisioner,
	}

	daemon.wg.Add(2)
	go daemon.connect()
	go daemon.acquireLoop()
	return daemon
}

type Server struct {
	opts   *Options
	tracer trace.Tracer

	clientDialer Dialer
	clientCh     chan proto.DRPCProvisionerDaemonClient

	wg sync.WaitGroup

	// initConnectionCh will receive when the daemon connects to coderd for the
	// first time.
	initConnectionCh   chan struct{}
	initConnectionOnce sync.Once

	// mutex protects all subsequent fields
	mutex sync.Mutex
	// closeContext is canceled when we start closing.
	closeContext context.Context
	closeCancel  context.CancelFunc
	// closeError stores the error when closing to return to subsequent callers
	closeError error
	// closingB is set to true when we start closing
	closingB bool
	// closedCh will receive when we complete closing
	closedCh chan struct{}
	// shuttingDownB is set to true when we start graceful shutdown
	shuttingDownB bool
	// shuttingDownCh will receive when we start graceful shutdown
	shuttingDownCh chan struct{}
	// acquireDoneCh will receive when the acquireLoop exits
	acquireDoneCh       chan struct{}
	activeJob           *runner.Runner
	externalProvisioner bool
}

type Metrics struct {
	Runner runner.Metrics
}

func NewMetrics(reg prometheus.Registerer) Metrics {
	auto := promauto.With(reg)

	return Metrics{
		Runner: runner.Metrics{
			ConcurrentJobs: auto.NewGaugeVec(prometheus.GaugeOpts{
				Namespace: "coderd",
				Subsystem: "provisionerd",
				Name:      "jobs_current",
				Help:      "The number of currently running provisioner jobs.",
			}, []string{"provisioner"}),
			NumDaemons: auto.NewGauge(prometheus.GaugeOpts{
				Namespace: "coderd",
				Subsystem: "provisionerd",
				Name:      "num_daemons",
				Help:      "The number of provisioner daemons.",
			}),
			JobTimings: auto.NewHistogramVec(prometheus.HistogramOpts{
				Namespace: "coderd",
				Subsystem: "provisionerd",
				Name:      "job_timings_seconds",
				Help:      "The provisioner job time duration in seconds.",
				Buckets: []float64{
					1, // 1s
					10,
					30,
					60, // 1min
					60 * 5,
					60 * 10,
					60 * 30, // 30min
					60 * 60, // 1hr
				},
			}, []string{"provisioner", "status"}),
			WorkspaceBuilds: auto.NewCounterVec(prometheus.CounterOpts{
				Namespace: "coderd",
				Subsystem: "", // Explicitly empty to make this a top-level metric.
				Name:      "workspace_builds_total",
				Help:      "The number of workspaces started, updated, or deleted.",
			}, []string{"workspace_owner", "workspace_name", "template_name", "template_version", "workspace_transition", "status"}),
			WorkspaceBuildTimings: auto.NewHistogramVec(prometheus.HistogramOpts{
				Namespace: "coderd",
				Subsystem: "provisionerd",
				Name:      "workspace_build_timings_seconds",
				Help:      "The time taken for a workspace to build.",
				Buckets: []float64{
					1, // 1s
					10,
					30,
					60, // 1min
					60 * 5,
					60 * 10,
					60 * 30, // 30min
					60 * 60, // 1hr
				},
			}, []string{"template_name", "template_version", "workspace_transition", "status"}),
		},
	}
}

// Connect establishes a connection to coderd.
func (p *Server) connect() {
	defer p.opts.Logger.Debug(p.closeContext, "connect loop exited")
	defer p.wg.Done()
	logConnect := p.opts.Logger.Debug
	if p.externalProvisioner {
		logConnect = p.opts.Logger.Info
	}
	// An exponential back-off occurs when the connection is failing to dial.
	// This is to prevent server spam in case of a coderd outage.
connectLoop:
	for retrier := retry.New(50*time.Millisecond, 10*time.Second); retrier.Wait(p.closeContext); {
		// It's possible for the provisioner daemon to be shut down
		// before the wait is complete!
		if p.isClosed() {
			return
		}
		p.opts.Logger.Debug(p.closeContext, "dialing coderd")
		client, err := p.clientDialer(p.closeContext)
		if err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			var sdkErr *codersdk.Error
			// If something is wrong with our auth, stop trying to connect,
			// unless a foundation build or its result is held.
			if errors.As(err, &sdkErr) && sdkErr.StatusCode() == http.StatusForbidden && !p.holdsFoundationBuild() {
				p.opts.Logger.Error(p.closeContext, "not authorized to dial coderd", slog.Error(err))
				return
			}
			if p.isClosed() {
				return
			}
			p.opts.Logger.Warn(p.closeContext, "coderd client failed to dial", slog.Error(err))
			continue
		}
		// This log is useful to verify that an external provisioner daemon is
		// successfully connecting to coderd. It doesn't add much value if the
		// daemon is built-in, so we only log it on the info level if p.externalProvisioner
		// is true. This log message is mentioned in the docs:
		// https://github.com/coder/coder/blob/5bd86cb1c06561d1d3e90ce689da220467e525c0/docs/admin/provisioners.md#L346
		logConnect(p.closeContext, "successfully connected to coderd")
		retrier.Reset()
		p.initConnectionOnce.Do(func() {
			close(p.initConnectionCh)
		})

		// serve the client until we are closed or it disconnects
		for {
			select {
			case <-p.closeContext.Done():
				client.DRPCConn().Close()
				return
			case <-client.DRPCConn().Closed():
				logConnect(p.closeContext, "connection to coderd closed")
				continue connectLoop
			case p.clientCh <- client:
				continue
			}
		}
	}
}

// holdsFoundationBuild reports whether the daemon runs a foundation build, or
// holds the result of one that coderd does not have yet.
func (p *Server) holdsFoundationBuild() bool {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	return p.activeJob != nil && p.activeJob.IsFoundationBuild()
}

// client returns the client of the connection to coderd, once there is one.
// A daemon that shuts down has none, but for the calls of a job that the
// shutdown waits for: those get the client whenever one is offered.
func (p *Server) client() (proto.DRPCProvisionerDaemonClient, bool) {
	if p.ShutdownWaitsForJob() {
		select {
		case <-p.closeContext.Done():
			return nil, false
		case client := <-p.clientCh:
			return client, true
		}
	}
	select {
	case <-p.closeContext.Done():
		return nil, false
	case <-p.shuttingDownCh:
		// Shutting down should return a nil client and unblock
		return nil, false
	case client := <-p.clientCh:
		return client, true
	}
}

func (p *Server) acquireLoop() {
	defer p.opts.Logger.Debug(p.closeContext, "acquire loop exited")
	defer p.wg.Done()
	defer func() { close(p.acquireDoneCh) }()
	ctx := p.closeContext
	for retrier := retry.New(10*time.Millisecond, 1*time.Second); retrier.Wait(ctx); {
		if p.acquireExit() {
			return
		}
		client, ok := p.client()
		if !ok {
			p.opts.Logger.Debug(ctx, "shut down before client (re) connected")
			return
		}
		err := p.acquireAndRunOne(client)
		if err != nil && ctx.Err() == nil { // Only log if context is not done.
			// Short-circuit: don't wait for the retry delay to exit, if required.
			if p.acquireExit() {
				return
			}
			p.opts.Logger.Warn(ctx, "failed to acquire job, retrying", slog.F("delay", fmt.Sprintf("%vms", retrier.Delay.Milliseconds())), slog.Error(err))
		} else {
			// Reset the retrier after each successful acquisition.
			retrier.Reset()
		}
	}
}

// acquireExit returns true if the acquire loop should exit
func (p *Server) acquireExit() bool {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if p.closingB {
		p.opts.Logger.Debug(p.closeContext, "exiting acquire; provisionerd is closing")
		return true
	}
	if p.shuttingDownB {
		p.opts.Logger.Debug(p.closeContext, "exiting acquire; provisionerd is shutting down")
		return true
	}
	return false
}

func (p *Server) acquireAndRunOne(client proto.DRPCProvisionerDaemonClient) error {
	ctx := p.closeContext
	p.opts.Logger.Debug(ctx, "start of acquireAndRunOne")
	job, err := p.acquireGraceful(client)
	p.opts.Logger.Debug(ctx, "graceful acquire done", slog.F("job_id", job.GetJobId()), slog.Error(err))
	if err != nil {
		if errors.Is(err, context.Canceled) ||
			errors.Is(err, yamux.ErrSessionShutdown) ||
			errors.Is(err, fasthttputil.ErrInmemoryListenerClosed) {
			return err
		}

		p.opts.Logger.Warn(ctx, "provisionerd was unable to acquire job", slog.Error(err))
		return xerrors.Errorf("failed to acquire job: %w", err)
	}
	if job.JobId == "" {
		p.opts.Logger.Debug(ctx, "acquire job successfully canceled")
		return nil
	}

	if len(job.TraceMetadata) > 0 {
		ctx = tracing.MetadataToContext(ctx, job.TraceMetadata)
	}
	ctx, span := p.tracer.Start(ctx, tracing.FuncName(), trace.WithAttributes(
		semconv.ServiceNameKey.String("coderd.provisionerd"),
		attribute.String("job_id", job.JobId),
		attribute.String("job_type", reflect.TypeOf(job.GetType()).Elem().Name()),
		attribute.Int64("job_created_at", job.CreatedAt),
		attribute.String("initiator_username", job.UserName),
		attribute.String("provisioner", job.Provisioner),
		attribute.Int("template_size_bytes", len(job.TemplateSourceArchive)),
	))
	defer span.End()

	fields := []slog.Field{
		slog.F("initiator_username", job.UserName),
		slog.F("provisioner", job.Provisioner),
		slog.F("job_id", job.JobId),
	}

	if build := job.GetWorkspaceBuild(); build != nil {
		fields = append(fields,
			slog.F("workspace_transition", build.Metadata.WorkspaceTransition.String()),
			slog.F("workspace_owner", build.Metadata.WorkspaceOwner),
			slog.F("template_name", build.Metadata.TemplateName),
			slog.F("template_version", build.Metadata.TemplateVersion),
			slog.F("workspace_build_id", build.WorkspaceBuildId),
			slog.F("workspace_id", build.Metadata.WorkspaceId),
			slog.F("workspace_name", build.WorkspaceName),
			slog.F("prebuilt_workspace_build_stage", build.Metadata.GetPrebuiltWorkspaceBuildStage().String()),
		)

		span.SetAttributes(
			attribute.String("workspace_build_id", build.WorkspaceBuildId),
			attribute.String("workspace_id", build.Metadata.WorkspaceId),
			attribute.String("workspace_name", build.WorkspaceName),
			attribute.String("workspace_owner_id", build.Metadata.WorkspaceOwnerId),
			attribute.String("workspace_owner", build.Metadata.WorkspaceOwner),
			attribute.String("workspace_transition", build.Metadata.WorkspaceTransition.String()),
			attribute.String("prebuilt_workspace_build_stage", build.Metadata.GetPrebuiltWorkspaceBuildStage().String()),
		)
	}

	p.opts.Logger.Debug(ctx, "acquired job", fields...)

	respCh := make(chan ConnectResponse)
	p.opts.Connector.Connect(ctx, job, respCh)
	resp := <-respCh
	if resp.Error != nil {
		failedJob := &proto.FailedJob{
			JobId: job.JobId,
			Error: fmt.Sprintf("failed to connect to provisioner: %s", resp.Error),
		}
		if job.GetFoundationBuild() != nil {
			failedJob.Type = &proto.FailedJob_FoundationBuild_{
				FoundationBuild: &proto.FailedJob_FoundationBuild{},
			}
		}
		err := p.FailJob(ctx, failedJob)
		if err != nil {
			p.opts.Logger.Error(ctx, "failed to report provisioner job failed", slog.F("job_id", job.JobId), slog.Error(err))
		}
		return xerrors.Errorf("failed to report provisioner job failed: %w", err)
	}

	p.mutex.Lock()
	p.activeJob = runner.New(
		ctx,
		job,
		runner.Options{
			Updater:             p,
			QuotaCommitter:      p,
			FileDownloader:      p,
			Logger:              p.opts.Logger.Named("runner"),
			Provisioner:         resp.Client,
			UpdateInterval:      p.opts.UpdateInterval,
			ForceCancelInterval: p.opts.ForceCancelInterval,
			LogDebounceInterval: p.opts.LogBufferInterval,
			Tracer:              p.tracer,
			Metrics:             p.opts.Metrics.Runner,
		},
	)
	p.mutex.Unlock()
	p.activeJob.Run()
	p.mutex.Lock()
	p.activeJob = nil
	p.mutex.Unlock()
	return nil
}

// acquireGraceful attempts to acquire a job from the server, handling canceling the acquisition if we gracefully shut
// down.
func (p *Server) acquireGraceful(client proto.DRPCProvisionerDaemonClient) (*proto.AcquiredJob, error) {
	stream, err := client.AcquireJobWithCancel(p.closeContext)
	if err != nil {
		return nil, err
	}
	acquireDone := make(chan struct{})
	go func() {
		select {
		case <-p.closeContext.Done():
			return
		case <-p.shuttingDownCh:
			p.opts.Logger.Debug(p.closeContext, "sending acquire job cancel")
			err := stream.Send(&proto.CancelAcquire{})
			if err != nil {
				p.opts.Logger.Warn(p.closeContext, "failed to gracefully cancel acquire job")
			}
			return
		case <-acquireDone:
			return
		}
	}()
	job, err := stream.Recv()
	close(acquireDone)
	return job, err
}

func retryable(err error) bool {
	return xerrors.Is(err, yamux.ErrSessionShutdown) || xerrors.Is(err, io.EOF) || xerrors.Is(err, fasthttputil.ErrInmemoryListenerClosed) ||
		// annoyingly, dRPC sometimes returns context.Canceled if the transport was closed, even if the context for
		// the RPC *is not canceled*.  Retrying is fine if the RPC context is not canceled.
		xerrors.Is(err, context.Canceled)
}

// clientDoWithRetries runs the function f with a client, and retries with
// backoff until either the error returned is not retryable() or the context
// expires.
func clientDoWithRetries[T any](ctx context.Context,
	getClient func() (proto.DRPCProvisionerDaemonClient, bool),
	f func(context.Context, proto.DRPCProvisionerDaemonClient) (T, error),
) (ret T, _ error) {
	for retrier := retry.New(25*time.Millisecond, 5*time.Second); retrier.Wait(ctx); {
		client, ok := getClient()
		if !ok {
			continue
		}
		resp, err := f(ctx, client)
		if retryable(err) {
			continue
		}
		return resp, err
	}
	return ret, ctx.Err()
}

func (p *Server) CommitQuota(ctx context.Context, in *proto.CommitQuotaRequest) (*proto.CommitQuotaResponse, error) {
	out, err := clientDoWithRetries(ctx, p.client, func(ctx context.Context, client proto.DRPCProvisionerDaemonClient) (*proto.CommitQuotaResponse, error) {
		return client.CommitQuota(ctx, in)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (p *Server) UpdateJob(ctx context.Context, in *proto.UpdateJobRequest) (*proto.UpdateJobResponse, error) {
	out, err := clientDoWithRetries(ctx, p.client, func(ctx context.Context, client proto.DRPCProvisionerDaemonClient) (*proto.UpdateJobResponse, error) {
		return client.UpdateJob(ctx, in)
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (p *Server) FailJob(ctx context.Context, in *proto.FailedJob) error {
	if size := protobuf.Size(in); in.GetFoundationBuild() == nil && size > drpcsdk.MaxMessageSize {
		tooLarge := resultTooLarge(in.GetJobId(), size)
		switch in.Type.(type) {
		case *proto.FailedJob_WorkspaceBuild_:
			tooLarge.Type = &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{}}
		case *proto.FailedJob_TemplateImport_:
			tooLarge.Type = &proto.FailedJob_TemplateImport_{TemplateImport: &proto.FailedJob_TemplateImport{}}
		case *proto.FailedJob_TemplateDryRun_:
			tooLarge.Type = &proto.FailedJob_TemplateDryRun_{TemplateDryRun: &proto.FailedJob_TemplateDryRun{}}
		}
		in = tooLarge
	}
	_, err := clientDoWithRetries(ctx, p.client, func(ctx context.Context, client proto.DRPCProvisionerDaemonClient) (*proto.Empty, error) {
		return client.FailJob(ctx, in)
	})
	return err
}

// resultTooLarge is the failure of a job whose result is larger than
// drpcsdk.MaxMessageSize. That is the limit for the result of every job but
// a foundation build, whose result the runner tests. The caller gives the
// failure the type of the result it replaces.
func resultTooLarge(jobID string, size int) *proto.FailedJob {
	return &proto.FailedJob{
		JobId: jobID,
		Error: fmt.Sprintf("payload was too big: %d > %d", size, drpcsdk.MaxMessageSize),
	}
}

// completedJobSize returns the size of the result as it is sent. The module
// files of a template import that make it too large are uploaded first, and
// are then not part of it.
func completedJobSize(in *proto.CompletedJob) int {
	size := protobuf.Size(in)
	moduleFiles := len(in.GetTemplateImport().GetModuleFiles())
	if size > drpcsdk.MaxMessageSize && size-moduleFiles < drpcsdk.MaxMessageSize {
		return size - moduleFiles
	}
	return size
}

// UploadModuleFiles will insert a file into the database of coderd.
func (p *Server) UploadModuleFiles(ctx context.Context, moduleFiles []byte) error {
	// Send the files separately if the message size is too large.
	_, err := clientDoWithRetries(ctx, p.client, func(ctx context.Context, client proto.DRPCProvisionerDaemonClient) (*proto.Empty, error) {
		// Add some timeout to prevent the stream from hanging indefinitely.
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()

		stream, err := client.UploadFile(ctx)
		if err != nil {
			return nil, xerrors.Errorf("failed to start UploadModuleFiles stream: %w", err)
		}
		defer stream.Close()

		dataUp, chunks, err := sdkproto.BytesToDataUpload(sdkproto.DataUploadType_UPLOAD_TYPE_MODULE_FILES, moduleFiles)
		if err != nil {
			return nil, xerrors.Errorf("prepare module files upload: %w", err)
		}

		err = stream.Send(&sdkproto.FileUpload{Type: &sdkproto.FileUpload_DataUpload{DataUpload: dataUp}})
		if err != nil {
			if retryable(err) { // Do not retry
				return nil, xerrors.Errorf("send data upload: %s", err.Error())
			}
			return nil, xerrors.Errorf("send data upload: %w", err)
		}

		for i, chunk := range chunks {
			err = stream.Send(&sdkproto.FileUpload{Type: &sdkproto.FileUpload_ChunkPiece{ChunkPiece: chunk}})
			if err != nil {
				if retryable(err) { // Do not retry
					return nil, xerrors.Errorf("send chunk piece: %s", err.Error())
				}
				return nil, xerrors.Errorf("send chunk piece %d: %w", i, err)
			}
		}

		resp, err := stream.CloseAndRecv()
		if err != nil {
			if retryable(err) { // Do not retry
				return nil, xerrors.Errorf("close stream: %s", err.Error())
			}
			return nil, xerrors.Errorf("close stream: %w", err)
		}
		return resp, nil
	})
	if err != nil {
		return xerrors.Errorf("upload module files: %w", err)
	}

	return nil
}

// DownloadFile will download a module file from coderd.
func (p *Server) DownloadFile(ctx context.Context, request *proto.FileRequest) ([]byte, error) {
	data, err := clientDoWithRetries(ctx, p.client, func(ctx context.Context, client proto.DRPCProvisionerDaemonClient) ([]byte, error) {
		// Add some timeout to prevent the stream from hanging indefinitely if something goes wrong.
		ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()

		stream, err := client.DownloadFile(ctx, request)
		if err != nil {
			return nil, xerrors.Errorf("failed to start DownloadFile stream: %w", err)
		}
		defer stream.Close()

		file, err := provisionersdk.HandleReceivingDataUpload(stream)
		if err != nil {
			return nil, xerrors.Errorf("failed to handle receiving data upload: %w", err)
		}
		data, err := file.Complete()
		if err != nil {
			return nil, xerrors.Errorf("failed to download file: %w", err)
		}
		return data, nil
	})
	if err != nil {
		return nil, xerrors.Errorf("download file %s: %w", request.FileId, err)
	}

	return data, nil
}

func (p *Server) CompleteJob(ctx context.Context, in *proto.CompletedJob) error {
	if size := completedJobSize(in); in.GetFoundationBuild() == nil && size > drpcsdk.MaxMessageSize {
		tooLarge := resultTooLarge(in.GetJobId(), size)
		switch in.Type.(type) {
		case *proto.CompletedJob_WorkspaceBuild_:
			tooLarge.Type = &proto.FailedJob_WorkspaceBuild_{WorkspaceBuild: &proto.FailedJob_WorkspaceBuild{}}
		case *proto.CompletedJob_TemplateImport_:
			tooLarge.Type = &proto.FailedJob_TemplateImport_{TemplateImport: &proto.FailedJob_TemplateImport{}}
		case *proto.CompletedJob_TemplateDryRun_:
			tooLarge.Type = &proto.FailedJob_TemplateDryRun_{TemplateDryRun: &proto.FailedJob_TemplateDryRun{}}
		}
		return p.FailJob(ctx, tooLarge)
	}
	// If the moduleFiles exceed the max message size, we need to upload them separately.
	if ti, ok := in.Type.(*proto.CompletedJob_TemplateImport_); ok {
		messageSize := protobuf.Size(in)
		if messageSize > drpcsdk.MaxMessageSize &&
			messageSize-len(ti.TemplateImport.ModuleFiles) < drpcsdk.MaxMessageSize {
			// Hashing the module files to reference them in the CompletedJob message.
			moduleFilesHash := sha256.Sum256(ti.TemplateImport.ModuleFiles)

			moduleFiles := ti.TemplateImport.ModuleFiles
			ti.TemplateImport.ModuleFiles = []byte{} // Clear the files in the final message
			ti.TemplateImport.ModuleFilesHash = moduleFilesHash[:]
			err := p.UploadModuleFiles(ctx, moduleFiles)
			if err != nil {
				return err
			}
		}
	}

	// The module archive of a foundation Plan is uploaded first when the
	// result does not fit with it. The runner has checked that it fits
	// without.
	if fb, ok := in.Type.(*proto.CompletedJob_FoundationBuild_); ok {
		build := fb.FoundationBuild
		if len(build.ModuleFiles) > 0 && protobuf.Size(in) > drpcsdk.MaxProvisionerMessageSize {
			moduleFilesHash := sha256.Sum256(build.ModuleFiles)
			err := p.UploadModuleFiles(ctx, build.ModuleFiles)
			if err != nil {
				return err
			}
			build.ModuleFiles = nil
			build.ModuleFilesHash = moduleFilesHash[:]
		}
	}

	_, err := clientDoWithRetries(ctx, p.client, func(ctx context.Context, client proto.DRPCProvisionerDaemonClient) (*proto.Empty, error) {
		return client.CompleteJob(ctx, in)
	})
	return err
}

// isClosed returns whether the API is closed or not.
func (p *Server) isClosed() bool {
	select {
	case <-p.closeContext.Done():
		return true
	default:
		return false
	}
}

// Shutdown gracefully exists with the option to cancel the active job.
// If false, it will wait for the job to complete. A job that outlasts a
// shutdown is waited for in both cases, see ShutdownWaitsForJob.
//
//nolint:revive
func (p *Server) Shutdown(ctx context.Context, cancelActiveJob bool) error {
	p.mutex.Lock()
	p.opts.Logger.Info(ctx, "attempting graceful shutdown")
	if !p.shuttingDownB {
		close(p.shuttingDownCh)
		p.shuttingDownB = true
	}
	if cancelActiveJob && p.activeJob != nil && !p.activeJob.OutlastsShutdown() {
		p.activeJob.Cancel()
	}
	p.mutex.Unlock()
	select {
	case <-ctx.Done():
		p.opts.Logger.Warn(ctx, "graceful shutdown failed", slog.Error(ctx.Err()))
		return ctx.Err()
	case <-p.acquireDoneCh:
		p.opts.Logger.Info(ctx, "gracefully shutdown")
		return nil
	}
}

// ShutdownWaitsForJob reports whether the daemon runs a job that a shutdown
// waits for and does not cancel.
func (p *Server) ShutdownWaitsForJob() bool {
	_, waits := p.ShutdownJob()
	return waits
}

// ResultHeld reports whether the job that ShutdownWaitsForJob reports has
// ended, with a result that is on its way to coderd.
func (p *Server) ResultHeld() bool {
	p.mutex.Lock()
	activeJob := p.activeJob
	p.mutex.Unlock()
	return activeJob != nil && activeJob.OutlastsShutdown() && activeJob.HasResult()
}

// ShutdownJob returns what identifies the job that ShutdownWaitsForJob
// reports, and whether the daemon runs one.
func (p *Server) ShutdownJob() (runner.ShutdownJob, bool) {
	p.mutex.Lock()
	defer p.mutex.Unlock()
	if p.activeJob == nil {
		return runner.ShutdownJob{}, false
	}
	return p.activeJob.ShutdownJob()
}

const (
	// killOnCloseTimeout is how long a daemon that closes waits for the
	// provisioner to return the result of an Apply or a Destroy of a
	// foundation whose Terraform it asked to kill. It has two parts: the
	// time that a provisioner may hold the kill back, and 5 s for the kill
	// and the answer with what Terraform left behind.
	killOnCloseTimeout = provisionersdk.KillWaitTimeout + 5*time.Second
	// DefaultResultDeliveryTimeout is how long a daemon that closes waits
	// for coderd to take the result of an Apply or a Destroy of a
	// foundation.
	DefaultResultDeliveryTimeout = 30 * time.Second
	// DefaultResultDeliveryMinimum is the first part of that time, which
	// only coderd's answer ends: a stop signal during it ends the delivery
	// when it has passed. It is longer than a delivery takes when coderd
	// answers, so that a key that is held or pressed again does not drop a
	// result that coderd is about to take.
	DefaultResultDeliveryMinimum = 5 * time.Second
)

// ResultNotDeliveredError is the error of a daemon that closed with the
// result of an Apply or a Destroy of a foundation that coderd does not have.
// The state that Terraform wrote is dropped with the result.
type ResultNotDeliveredError struct {
	Job runner.ShutdownJob
}

func (e ResultNotDeliveredError) Error() string {
	return fmt.Sprintf("coderd does not have the result of the %s of foundation %q (build %s): the state that Terraform wrote is dropped with it",
		e.Job.Action, e.Job.FoundationName, e.Job.FoundationBuildID)
}

// Close ends the provisioner. It will mark any running jobs as failed. An
// Apply or a Destroy of a foundation is killed, and ends with the result
// that its provisioner returns for it. See CloseWithDeliveryEnd.
func (p *Server) Close() error {
	return p.CloseWithDeliveryEnd(nil)
}

// CloseWithDeliveryEnd is Close with what ends the delivery of the result
// of an Apply or a Destroy of a foundation early, once the delivery has
// begun and has had Options.ResultDeliveryMinimum: an end within that time
// is taken when it has passed. It returns a ResultNotDeliveredError when
// the daemon closed with a result that coderd does not have.
func (p *Server) CloseWithDeliveryEnd(end runner.DeliveryEnd) error {
	p.opts.Logger.Info(p.closeContext, "closing provisionerd")
	return p.closeWithError(end, nil)
}

// closeWithError closes the provisioner; subsequent reads/writes will return the error err.
func (p *Server) closeWithError(end runner.DeliveryEnd, err error) error {
	p.mutex.Lock()
	var activeJob *runner.Runner
	first := false
	if !p.closingB {
		first = true
		p.closingB = true
		// only the first caller to close should attempt to fail the active job
		activeJob = p.activeJob
	}
	// don't hold the mutex while doing I/O.
	p.mutex.Unlock()
	if activeJob != nil {
		errMsg := "provisioner daemon was shutdown gracefully"
		if err != nil {
			errMsg = err.Error()
		}
		job, _ := activeJob.ShutdownJob()
		hasResult, delivered := activeJob.KillAndDeliver(end, p.opts.KillOnCloseTimeout, p.opts.ResultDeliveryMinimum, p.opts.ResultDeliveryTimeout)
		if hasResult && !delivered && err == nil {
			err = ResultNotDeliveredError{Job: job}
		}
		if !hasResult {
			p.opts.Logger.Debug(p.closeContext, "failing active job because of close")
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			failErr := activeJob.Fail(ctx, &proto.FailedJob{Error: errMsg})
			if failErr != nil {
				activeJob.ForceStop()
			}
			if errors.Is(failErr, runner.ErrResultDropped) {
				// The result came after the time for it had ended.
				failErr = ResultNotDeliveredError{Job: job}
			}
			if err == nil {
				err = failErr
			}
		}
	}

	if first {
		p.closeCancel()
		p.opts.Logger.Debug(context.Background(), "waiting for goroutines to exit")
		p.wg.Wait()
		p.opts.Logger.Debug(context.Background(), "closing server with error", slog.Error(err))
		p.closeError = err
		close(p.closedCh)
		return err
	}
	p.opts.Logger.Debug(p.closeContext, "waiting for first closer to complete")
	<-p.closedCh
	p.opts.Logger.Debug(p.closeContext, "first closer completed")
	return p.closeError
}
