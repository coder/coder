package scenario

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/drpcsdk"
	"github.com/coder/coder/v2/provisionerd"
	provisionerdproto "github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

const recordProvisioner = "provisioner"

// ImportJob is one template import the fake provisioner received.
type ImportJob struct {
	TemplateID string
	VersionID  string
	Archive    []byte
}

// TarFiles returns the regular files of a job's archive, by path.
func TarFiles(t testing.TB, archive []byte) map[string]string {
	t.Helper()
	files := map[string]string{}
	reader := tar.NewReader(bytes.NewReader(archive))
	for {
		header, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return files
		}
		require.NoError(t, err)
		if header.Typeflag != tar.TypeReg {
			continue
		}
		content, err := io.ReadAll(reader)
		require.NoError(t, err)
		files[header.Name] = string(content)
	}
}

// ImportOutcome says how the fake provisioner ends one import job.
type ImportOutcome struct {
	errText string
	// errLogs are written to the job's log at the error level before the
	// job fails, as Terraform does with its diagnostics.
	errLogs []string
	held    *HeldImport
}

// ImportPasses makes the next import job succeed.
func ImportPasses() ImportOutcome {
	return ImportOutcome{}
}

// ImportFails makes the next import job fail with the given provisioner
// error text.
func ImportFails(text string) ImportOutcome {
	return ImportOutcome{errText: text}
}

// ImportFailsWithLogs makes the next import job fail the way Terraform
// does: the job's error says only that it failed, and the log lines say
// what is wrong with the files.
func ImportFailsWithLogs(text string, logLines ...string) ImportOutcome {
	return ImportOutcome{errText: text, errLogs: logLines}
}

// HeldImport is an import job the fake provisioner takes and does not finish
// until the test releases it.
type HeldImport struct {
	taken       chan struct{}
	release     chan struct{}
	releaseOnce sync.Once
}

// Taken is closed when the provisioner has received the job.
func (h *HeldImport) Taken() <-chan struct{} {
	return h.taken
}

// Release lets the held job finish successfully.
func (h *HeldImport) Release() {
	h.releaseOnce.Do(func() { close(h.release) })
}

// Provisioner is a fake Terraform provisioner. It does not read the template
// files. The test decides the outcome of each import job ahead of time, which
// the echo provisioner cannot do for an archive that the server builds.
type Provisioner struct {
	rec *Recorder

	mu    sync.Mutex
	queue []ImportOutcome
	jobs  []ImportJob
}

// Next queues outcomes for the next import jobs, in order.
func (p *Provisioner) Next(outcomes ...ImportOutcome) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = append(p.queue, outcomes...)
}

// HoldNext queues an import job that stays running until it is released.
func (p *Provisioner) HoldNext() *HeldImport {
	held := &HeldImport{
		taken:   make(chan struct{}),
		release: make(chan struct{}),
	}
	p.Next(ImportOutcome{held: held})
	return held
}

// Reset forgets the recorded jobs and any outcomes left in the queue.
func (p *Provisioner) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.queue = nil
	p.jobs = nil
}

// Jobs returns every import job received so far.
func (p *Provisioner) Jobs() []ImportJob {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ImportJob(nil), p.jobs...)
}

func (p *Provisioner) take(job ImportJob) ImportOutcome {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.jobs = append(p.jobs, job)
	return p.nextOutcomeLocked()
}

// nextOutcomeLocked decides what an import job gets when the test queued
// nothing for it. Today it passes, so set-up imports need no script.
func (p *Provisioner) nextOutcomeLocked() ImportOutcome {
	if len(p.queue) == 0 {
		return ImportPasses()
	}
	out := p.queue[0]
	p.queue = p.queue[1:]
	return out
}

func (p *Provisioner) Init(sess *provisionersdk.Session, req *provisionersdk.InitRequest, canceledOrComplete <-chan struct{}) *sdkproto.InitComplete {
	job := ImportJob{
		TemplateID: sess.Config.GetTemplateId(),
		VersionID:  sess.Config.GetTemplateVersionId(),
		Archive:    req.GetTemplateSourceArchive(),
	}
	out := p.take(job)
	p.rec.Record(recordProvisioner, "import job received: version=%s template=%s archive=%d bytes",
		job.VersionID, job.TemplateID, len(job.Archive))

	if out.held != nil {
		close(out.held.taken)
		p.rec.Record(recordProvisioner, "import job held: version=%s", job.VersionID)
		select {
		case <-out.held.release:
			p.rec.Record(recordProvisioner, "import job released: version=%s", job.VersionID)
		case <-canceledOrComplete:
			p.rec.Record(recordProvisioner, "import job canceled while held: version=%s", job.VersionID)
			return provisionersdk.InitErrorf("canceled")
		}
	}
	if out.errText != "" {
		for _, line := range out.errLogs {
			sess.ProvisionLog(sdkproto.LogLevel_ERROR, line)
		}
		p.rec.Record(recordProvisioner, "import job fails: version=%s error=%q", job.VersionID, out.errText)
		return &sdkproto.InitComplete{Error: out.errText}
	}
	p.rec.Record(recordProvisioner, "import job passes: version=%s", job.VersionID)
	return &sdkproto.InitComplete{ModuleFiles: []byte{}}
}

func (*Provisioner) Parse(*provisionersdk.Session, *sdkproto.ParseRequest, <-chan struct{}) *sdkproto.ParseComplete {
	return &sdkproto.ParseComplete{}
}

func (*Provisioner) Plan(*provisionersdk.Session, *sdkproto.PlanRequest, <-chan struct{}) *sdkproto.PlanComplete {
	return &sdkproto.PlanComplete{Plan: []byte("{}")}
}

func (*Provisioner) Apply(*provisionersdk.Session, *sdkproto.ApplyRequest, <-chan struct{}) *sdkproto.ApplyComplete {
	return &sdkproto.ApplyComplete{}
}

func (*Provisioner) Graph(*provisionersdk.Session, *sdkproto.GraphRequest, <-chan struct{}) *sdkproto.GraphComplete {
	return &sdkproto.GraphComplete{}
}

// startProvisioner connects the fake to coderd as an in-memory provisioner
// daemon that serves Terraform jobs.
func startProvisioner(t testing.TB, api *coderd.API, rec *Recorder) *Provisioner {
	t.Helper()

	p := &Provisioner{rec: rec}
	workDir := t.TempDir()

	client, server := drpcsdk.MemTransportPipe()
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan struct{})
	// Cleanups run last added, first called. This one is added after
	// t.TempDir, so the server has stopped before the directory is removed.
	testutil.Cleanup(t, func() {
		_ = client.Close()
		_ = server.Close()
		cancel()
		<-served
	})
	go func() {
		defer close(served)
		err := provisionersdk.Serve(ctx, p, &provisionersdk.ServeOptions{
			Listener:      server,
			WorkDirectory: workDir,
			Logger:        api.Logger.Named("scenario-provisioner").Leveled(slog.LevelDebug),
		})
		assert.NoError(t, err)
	}()

	connected := make(chan struct{})
	daemon := provisionerd.New(func(dialCtx context.Context) (provisionerdproto.DRPCProvisionerDaemonClient, error) {
		return api.CreateInMemoryTaggedProvisionerDaemon(dialCtx, "scenario",
			[]codersdk.ProvisionerType{codersdk.ProvisionerTypeTerraform}, nil)
	}, &provisionerd.Options{
		Logger:              api.Logger.Named("scenario-provisionerd").Leveled(slog.LevelDebug),
		UpdateInterval:      250 * time.Millisecond,
		ForceCancelInterval: 5 * time.Second,
		Connector: provisionerd.LocalProvisioners{
			string(database.ProvisionerTypeTerraform): sdkproto.NewDRPCProvisionerClient(client),
		},
		InitConnectionCh: connected,
	})
	<-connected
	closer := coderdtest.NewProvisionerDaemonCloser(daemon)
	testutil.Cleanup(t, func() { _ = closer.Close() })
	return p
}
