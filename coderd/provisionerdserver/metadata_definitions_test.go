package provisionerdserver_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/provisionerd/proto"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
)

// TestCompleteJobStoresDurableMetadataDefinitions proves that a build stores a
// durable copy of the metadata definitions on the agent row. That copy is what
// lets coderd restore the UNLOGGED metadata table after a Postgres failover.
func TestCompleteJobStoresDurableMetadataDefinitions(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	srv, db, _, pd := setup(t, false, &overrides{})

	user := dbgen.User(t, db, database.User{})
	template := dbgen.Template(t, db, database.Template{
		CreatedBy:      user.ID,
		OrganizationID: pd.OrganizationID,
	})
	templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		CreatedBy:      user.ID,
		OrganizationID: pd.OrganizationID,
		TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: pd.OrganizationID,
		TemplateID:     template.ID,
		OwnerID:        user.ID,
	})

	buildID := uuid.New()
	jobID := uuid.New()
	job, err := db.InsertProvisionerJob(ctx, database.InsertProvisionerJobParams{
		ID:             jobID,
		OrganizationID: pd.OrganizationID,
		InitiatorID:    user.ID,
		Provisioner:    database.ProvisionerTypeEcho,
		StorageMethod:  database.ProvisionerStorageMethodFile,
		FileID:         uuid.New(),
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		Input: must(json.Marshal(provisionerdserver.WorkspaceProvisionJob{
			WorkspaceBuildID: buildID,
		})),
		Tags: pd.Tags,
	})
	require.NoError(t, err)

	_ = dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		ID:                buildID,
		JobID:             jobID,
		WorkspaceID:       workspace.ID,
		TemplateVersionID: templateVersion.ID,
	})

	_, err = db.AcquireProvisionerJob(ctx, database.AcquireProvisionerJobParams{
		WorkerID:        uuid.NullUUID{UUID: pd.ID, Valid: true},
		OrganizationID:  pd.OrganizationID,
		Types:           []database.ProvisionerType{database.ProvisionerTypeEcho},
		ProvisionerTags: must(json.Marshal(job.Tags)),
		StartedAt:       sql.NullTime{Time: job.CreatedAt, Valid: true},
	})
	require.NoError(t, err)

	_, err = srv.CompleteJob(ctx, &proto.CompletedJob{
		JobId: jobID.String(),
		Type: &proto.CompletedJob_WorkspaceBuild_{
			WorkspaceBuild: &proto.CompletedJob_WorkspaceBuild{
				Resources: []*sdkproto.Resource{{
					Name: "example",
					Type: "aws_instance",
					Agents: []*sdkproto.Agent{{
						Name: "dev",
						Metadata: []*sdkproto.Agent_Metadata{{
							Key:         "cpu",
							DisplayName: "CPU usage",
							Script:      "echo 42",
							Interval:    1_000_000_000,
							Timeout:     5_000_000_000,
							Order:       1,
						}},
					}},
				}},
			},
		},
	})
	require.NoError(t, err)

	resources, err := db.GetWorkspaceResourcesByJobID(ctx, jobID)
	require.NoError(t, err)
	require.Len(t, resources, 1)
	agents, err := db.GetWorkspaceAgentsByResourceIDs(ctx, []uuid.UUID{resources[0].ID})
	require.NoError(t, err)
	require.Len(t, agents, 1)

	definitions, err := database.DecodeWorkspaceAgentMetadataDefinitions(agents[0].MetadataDefinitions.RawMessage)
	require.NoError(t, err)
	require.Equal(t, []database.WorkspaceAgentMetadataDefinition{{
		Key:          "cpu",
		DisplayName:  "CPU usage",
		Script:       "echo 42",
		Interval:     1_000_000_000,
		Timeout:      5_000_000_000,
		DisplayOrder: 1,
	}}, definitions)

	rows, err := db.GetWorkspaceAgentMetadata(ctx, database.GetWorkspaceAgentMetadataParams{
		WorkspaceAgentID: agents[0].ID,
	})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "cpu", rows[0].Key)
}
