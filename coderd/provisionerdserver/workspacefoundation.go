package provisionerdserver

import (
	"context"
	"time"

	"github.com/google/uuid"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/foundation"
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
func (s *server) loadFoundationSnapshot(ctx context.Context, snapshotID uuid.NullUUID) (jobFoundation, error) {
	if !snapshotID.Valid {
		return jobFoundation{}, nil
	}
	snapshot, err := s.Database.GetFoundationOutputSnapshotByID(ctx, snapshotID.UUID)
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
