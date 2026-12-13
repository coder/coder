package provisionerdserver

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/apiversion"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundations"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// The errors that the job of a workspace build ends with at pick-up: a read
// of its foundation that fails, or a pin of a foundation of another
// organization than the workspace.
const (
	jobErrorReadPins       = "get the foundation builds that the workspace build pins"
	jobErrorReadFoundation = "get the foundation of the workspace build"
	jobErrorReadBuild      = "get the foundation build that the workspace build pins"
	jobErrorReadOutputs    = "get the outputs of the foundation build that the workspace build pins"
	jobErrorOtherOrg       = "the workspace build pins a build of a foundation of another organization"
)

// workspaceBuildLogStage is the daemon's first stage of a workspace build.
const workspaceBuildLogStage = "Setting up"

// The provisionerd API version that added foundations.
const (
	foundationsAPIMajor = 1
	foundationsAPIMinor = 21
)

// jobFoundation is what the job of a workspace build carries of a
// foundation, and the line that its log gets at pick-up.
type jobFoundation struct {
	id      string
	name    string
	outputs []*sdkproto.FoundationOutput
	// logLine is the line for the job's log, or empty for none.
	logLine string
}

// workspaceBuildFoundation reads what the job of the workspace build carries
// of a foundation. A build that pins a foundation build carries that
// foundation, deleted or not, and the outputs that the pinned build stores.
// A build that pins none carries the foundation that the template is
// attached to, and no outputs. For a daemon below provisionerd API version
// 1.21 the job carries the foundation and no outputs. When a read fails,
// jobError is the error that the job ends with, and err is the error behind
// it.
func (s *server) workspaceBuildFoundation(ctx context.Context, workspace database.Workspace, build database.WorkspaceBuild, template database.Template) (result jobFoundation, jobError string, err error) {
	pins, err := s.Database.GetWorkspaceBuildFoundationBuildsByWorkspaceBuildIDs(ctx, []uuid.UUID{build.ID})
	if err != nil {
		return jobFoundation{}, jobErrorReadPins, xerrors.Errorf("get pins of workspace build %s: %w", build.ID, err)
	}
	if len(pins) == 0 {
		if !template.FoundationID.Valid {
			return jobFoundation{}, "", nil
		}
		foundation, err := s.Database.GetFoundationByID(ctx, template.FoundationID.UUID)
		if err != nil {
			return jobFoundation{}, jobErrorReadFoundation, xerrors.Errorf("get foundation %s: %w", template.FoundationID.UUID, err)
		}
		return jobFoundation{
			id:      foundation.ID.String(),
			name:    foundation.Name,
			logLine: fmt.Sprintf("Foundation %q: this build gets no outputs.", foundation.Name),
		}, "", nil
	}
	// A workspace build pins at most one foundation build.
	pin := pins[0]
	foundation, err := s.Database.GetFoundationByID(ctx, pin.FoundationID)
	if err != nil {
		return jobFoundation{}, jobErrorReadFoundation, xerrors.Errorf("get foundation %s: %w", pin.FoundationID, err)
	}
	if foundation.OrganizationID != workspace.OrganizationID {
		return jobFoundation{}, jobErrorOtherOrg, xerrors.Errorf("foundation %s is of organization %s, and workspace %s of organization %s",
			foundation.ID, foundation.OrganizationID, workspace.ID, workspace.OrganizationID)
	}
	result = jobFoundation{id: foundation.ID.String(), name: foundation.Name}
	if !daemonSupportsFoundations(s.apiVersion) {
		result.logLine = fmt.Sprintf("Foundation %q: the provisioner daemon does not support foundations. This build gets no outputs.", foundation.Name)
		return result, "", nil
	}
	foundationBuild, err := s.Database.GetFoundationBuildByID(ctx, pin.FoundationBuildID)
	if err != nil {
		return jobFoundation{}, jobErrorReadBuild, xerrors.Errorf("get foundation build %s: %w", pin.FoundationBuildID, err)
	}
	result.outputs, err = foundations.JobOutputs(ctx, s.Database, s.Authorizer, foundation, pin.FoundationBuildID)
	if err != nil {
		return jobFoundation{}, jobErrorReadOutputs, err
	}
	if len(result.outputs) == 0 {
		result.logLine = fmt.Sprintf("Foundation %q: build %d stores no outputs.", foundation.Name, foundationBuild.BuildNumber)
	} else {
		result.logLine = fmt.Sprintf("Foundation %q: using the outputs of build %d.", foundation.Name, foundationBuild.BuildNumber)
	}
	return result, "", nil
}

// daemonSupportsFoundations reports whether a daemon of the given
// provisionerd API version reads the foundation fields of a job.
func daemonSupportsFoundations(version string) bool {
	major, minor, err := apiversion.Parse(version)
	if err != nil {
		return false
	}
	return major > foundationsAPIMajor || (major == foundationsAPIMajor && minor >= foundationsAPIMinor)
}

// writeWorkspaceBuildFoundationLog writes the line into the job's log at the
// daemon's first stage, and tells the followers of the log. A line that
// cannot be written is logged, and the job goes on.
func (s *server) writeWorkspaceBuildFoundationLog(ctx context.Context, jobID uuid.UUID, line string) {
	inserted, err := s.Database.InsertProvisionerJobLogs(ctx, database.InsertProvisionerJobLogsParams{
		JobID:     jobID,
		CreatedAt: []time.Time{s.timeNow()},
		Source:    []database.LogSource{database.LogSourceProvisionerDaemon},
		Level:     []database.LogLevel{database.LogLevelInfo},
		Stage:     []string{workspaceBuildLogStage},
		Output:    []string{line},
	})
	if err != nil {
		s.Logger.Warn(ctx, "write the foundation line into the log of a workspace build", slog.F("job_id", jobID), slog.Error(err))
		return
	}
	s.publishFoundationRunLogs(ctx, jobID, inserted[0].ID-1)
}

// setBackFoundationPins sets the foundation pins of a start whose job ended
// without success back to the previous build's, in a transaction of its own.
// It does nothing for the job of anything but a workspace build. An error is
// logged, and the caller goes on.
func (s *server) setBackFoundationPins(ctx context.Context, job database.ProvisionerJob) {
	if job.Type != database.ProvisionerJobTypeWorkspaceBuild {
		return
	}
	err := s.Database.InTx(func(tx database.Store) error {
		return foundations.SetBackPins(ctx, tx, job.ID)
	}, nil)
	if err != nil {
		s.Logger.Warn(ctx, "set back the foundation pins of a workspace build", slog.F("job_id", job.ID), slog.Error(err))
	}
}
