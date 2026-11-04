package provisionerdserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/provisionersdk"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// jobFoundation is the foundation snapshot supplied to a workspace build,
// template version import, or dry run, in the shape of the foundation fields
// of sdkproto.Metadata. The zero value supplies no foundation.
type jobFoundation struct {
	id          string
	name        string
	templateIDs []string
	snapshotID  string
	outputs     []*sdkproto.FoundationOutput
}

// loadFoundationSnapshot loads the snapshot a job was supplied, including its
// sensitive outputs, for the provisioner to split into public and sensitive
// outputs. It returns the zero value when snapshotID is not valid. The
// foundation may since have been deleted, since stop and delete builds still
// need the outputs their state was built with. Output values are never
// logged, and errors never include them.
//
// When database encryption cannot decrypt the sensitive outputs, for example
// because their key was lost, the job still runs with the public outputs and
// every sensitive output null, the same as after dbcrypt deletes them, so
// that stop and delete builds can clean up. The job's log says so.
func (s *server) loadFoundationSnapshot(ctx context.Context, jobID uuid.UUID, snapshotID uuid.NullUUID) (jobFoundation, error) {
	if !snapshotID.Valid {
		return jobFoundation{}, nil
	}
	snapshot, err := s.Database.GetFoundationOutputSnapshotByID(ctx, snapshotID.UUID)
	if errors.Is(err, database.ErrDecryptFailed) {
		snapshot, err = s.loadFoundationSnapshotWithoutSensitive(ctx, jobID, snapshotID.UUID)
	}
	if err != nil {
		return jobFoundation{}, xerrors.Errorf("get foundation output snapshot %s: %w", snapshotID.UUID, err)
	}
	current, err := s.Database.GetFoundationByID(ctx, snapshot.FoundationID)
	if err != nil {
		return jobFoundation{}, xerrors.Errorf("get foundation %s: %w", snapshot.FoundationID, err)
	}
	outputs, err := foundation.DecodeSnapshot(foundation.Snapshot{
		PublicValues:    snapshot.PublicValues,
		SensitiveValues: snapshot.SensitiveValues,
		OutputMetadata:  snapshot.OutputMetadata,
	})
	if err != nil {
		return jobFoundation{}, xerrors.Errorf("decode foundation output snapshot %s: %w", snapshotID.UUID, err)
	}
	templateIDs := make([]string, 0, len(snapshot.TemplateIDs))
	for _, id := range snapshot.TemplateIDs {
		templateIDs = append(templateIDs, id.String())
	}
	return jobFoundation{
		id:          current.ID.String(),
		name:        current.Name,
		templateIDs: templateIDs,
		snapshotID:  snapshot.ID.String(),
		outputs:     outputs,
	}, nil
}

// undecryptableFoundationOutputsLog is the job log line for a job supplied a
// snapshot whose sensitive outputs could not be decrypted.
const undecryptableFoundationOutputsLog = "Sensitive foundation outputs were unavailable: the database encryption key that protects foundation output snapshot %s is no longer configured, so this job receives its public outputs and every sensitive output as null."

// loadFoundationSnapshotWithoutSensitive loads a snapshot whose sensitive
// values cannot be decrypted, with an empty JSON object in their place, and
// records the substitution in the server log and the job log.
func (s *server) loadFoundationSnapshotWithoutSensitive(ctx context.Context, jobID uuid.UUID, snapshotID uuid.UUID) (database.FoundationOutputSnapshot, error) {
	public, err := s.Database.GetFoundationOutputSnapshotPublicByID(ctx, snapshotID)
	if err != nil {
		return database.FoundationOutputSnapshot{}, err
	}
	s.Logger.Warn(ctx, "sensitive foundation outputs could not be decrypted, supplying the job public outputs only",
		slog.F("job_id", jobID),
		slog.F("foundation_snapshot_id", snapshotID),
	)
	s.insertAcquisitionJobLog(ctx, jobID, database.LogLevelWarn, fmt.Sprintf(undecryptableFoundationOutputsLog, snapshotID))
	return database.FoundationOutputSnapshot{
		ID:              public.ID,
		FoundationID:    public.FoundationID,
		BuildID:         public.BuildID,
		PublicValues:    public.PublicValues,
		SensitiveValues: []byte("{}"),
		OutputMetadata:  public.OutputMetadata,
		TemplateIDs:     public.TemplateIDs,
		CreatedAt:       public.CreatedAt,
	}, nil
}

// insertAcquisitionJobLog adds a line from coderd to the log of a job being
// acquired, ahead of the provisioner's own logs. A failure is logged rather
// than returned: the line is informational and must not fail the job.
func (s *server) insertAcquisitionJobLog(ctx context.Context, jobID uuid.UUID, level database.LogLevel, output string) {
	logger := s.Logger.With(slog.F("job_id", jobID))
	err := s.Database.UpdateProvisionerJobLogsLength(ctx, database.UpdateProvisionerJobLogsLengthParams{
		ID:         jobID,
		LogsLength: int32(len(output)), // #nosec G115 - The output is a short fixed message.
	})
	if err != nil {
		logger.Error(ctx, "failed to update job logs length", slog.Error(err))
		return
	}
	logs, err := s.Database.InsertProvisionerJobLogs(ctx, database.InsertProvisionerJobLogsParams{
		JobID:     jobID,
		CreatedAt: []time.Time{s.timeNow()},
		Source:    []database.LogSource{database.LogSourceProvisionerDaemon},
		Level:     []database.LogLevel{level},
		// The provisioner's first stage, so the line groups with it.
		Stage:  []string{"Setting up"},
		Output: []string{output},
	})
	if err != nil {
		logger.Error(ctx, "failed to insert job log", slog.Error(err))
		return
	}
	data, err := json.Marshal(provisionersdk.ProvisionerJobLogsNotifyMessage{
		CreatedAfter: logs[0].ID - 1,
	})
	if err != nil {
		logger.Error(ctx, "failed to marshal job logs notification", slog.Error(err))
		return
	}
	if err := s.Pubsub.Publish(provisionersdk.ProvisionerJobLogsNotifyChannel(jobID), data); err != nil {
		logger.Error(ctx, "failed to publish job logs", slog.Error(err))
	}
}

// pairWorkspaceBuildState records that a build's provisioner state was
// produced with the snapshot the build was supplied. Call it only when the
// build returned authoritative state; otherwise the pairing inherited from the
// previous build at insert stays correct.
func pairWorkspaceBuildState(ctx context.Context, db database.Store, build database.WorkspaceBuild, now time.Time) error {
	if build.StateFoundationSnapshotID == build.FoundationSnapshotID {
		return nil
	}
	err := db.UpdateWorkspaceBuildStateFoundationSnapshotByID(ctx, database.UpdateWorkspaceBuildStateFoundationSnapshotByIDParams{
		ID:                        build.ID,
		StateFoundationSnapshotID: build.FoundationSnapshotID,
		UpdatedAt:                 now,
	})
	if err != nil {
		return xerrors.Errorf("pair workspace build state with foundation snapshot: %w", err)
	}
	return nil
}
