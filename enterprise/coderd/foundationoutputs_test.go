package coderd_test

import (
	"encoding/hex"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/enterprise/coderd/coderdenttest"
	"github.com/coder/coder/v2/enterprise/coderd/license"
	"github.com/coder/coder/v2/enterprise/dbcrypt"
	"github.com/coder/coder/v2/provisionerd/proto"
	"github.com/coder/coder/v2/provisionersdk"
	"github.com/coder/coder/v2/testutil"
)

// TestAcquireJob_UndecryptableFoundationOutputs checks that a replica whose
// database encryption keys cannot decrypt a snapshot's sensitive outputs
// still hands a workspace's delete build to a provisioner, with the public
// outputs and every sensitive output null, so that cleanup can run.
func TestAcquireJob_UndecryptableFoundationOutputs(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)

	db, ps := dbtestutil.NewDB(t)
	ciphersA, err := dbcrypt.NewCiphers([]byte(testutil.MustRandString(t, 32)))
	require.NoError(t, err)
	client, owner := coderdenttest.New(t, &coderdenttest.Options{
		ExternalTokenEncryption: ciphersA,
		LicenseOptions: &coderdenttest.LicenseOptions{
			Features: license.Features{
				codersdk.FeatureExternalProvisionerDaemons: 1,
				codersdk.FeatureExternalTokenEncryption:    1,
			},
		},
		Options: &coderdtest.Options{
			Database: db,
			Pubsub:   ps,
		},
	})

	// Another replica, started with a newer key B, publishes a snapshot
	// encrypted with B. This replica only has key A.
	ciphersB, err := dbcrypt.NewCiphers([]byte(testutil.MustRandString(t, 32)))
	require.NoError(t, err)
	otherReplica, err := dbcrypt.New(ctx, db, ciphersB[0], ciphersA[0])
	require.NoError(t, err)
	f := dbgen.Foundation(t, db, database.Foundation{
		OrganizationID: owner.OrganizationID,
		CreatedBy:      owner.UserID,
		Provisioner:    database.ProvisionerTypeEcho,
	})
	snapshot := dbgen.FoundationOutputSnapshot(t, otherReplica, database.FoundationOutputSnapshot{
		FoundationID:    f.ID,
		PublicValues:    json.RawMessage(`{"namespace":"shared"}`),
		SensitiveValues: []byte(`{"token":"secret"}`),
		OutputMetadata: json.RawMessage(`{
			"namespace": {"type": "string", "sensitive": false},
			"token": {"type": "string", "sensitive": true}
		}`),
	})
	require.Equal(t, ciphersB[0].HexDigest(), snapshot.SensitiveValuesKeyID.String, "sanity check: snapshot must be encrypted with key B")

	// A workspace whose state was built with the snapshot is being deleted.
	template := dbgen.Template(t, db, database.Template{
		OrganizationID: owner.OrganizationID,
		CreatedBy:      owner.UserID,
	})
	version := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: owner.OrganizationID,
		CreatedBy:      owner.UserID,
		TemplateID:     uuid.NullUUID{UUID: template.ID, Valid: true},
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: owner.OrganizationID,
		OwnerID:        owner.UserID,
		TemplateID:     template.ID,
	})
	hash := uuid.New()
	file := dbgen.File(t, db, database.File{
		Hash:      hex.EncodeToString(hash[:]),
		CreatedBy: owner.UserID,
	})
	daemonTags := map[string]string{"foundation-outputs-test": uuid.NewString()}
	buildID := uuid.New()
	input, err := json.Marshal(provisionerdserver.WorkspaceProvisionJob{WorkspaceBuildID: buildID})
	require.NoError(t, err)
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		OrganizationID:   owner.OrganizationID,
		InitiatorID:      owner.UserID,
		Provisioner:      database.ProvisionerTypeEcho,
		StorageMethod:    database.ProvisionerStorageMethodFile,
		FileID:           file.ID,
		Type:             database.ProvisionerJobTypeWorkspaceBuild,
		Input:            input,
		Tags:             provisionersdk.MutateTags(owner.UserID, daemonTags),
		RequiredAPIMinor: foundation.RequiredAPIMinor,
	})
	dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		ID:                        buildID,
		WorkspaceID:               workspace.ID,
		TemplateVersionID:         version.ID,
		BuildNumber:               1,
		Transition:                database.WorkspaceTransitionDelete,
		InitiatorID:               owner.UserID,
		JobID:                     job.ID,
		FoundationSnapshotID:      uuid.NullUUID{UUID: snapshot.ID, Valid: true},
		StateFoundationSnapshotID: uuid.NullUUID{UUID: snapshot.ID, Valid: true},
	})

	templateAdminClient, _ := coderdtest.CreateAnotherUser(t, client, owner.OrganizationID, rbac.RoleTemplateAdmin())
	srv, err := templateAdminClient.ServeProvisionerDaemon(ctx, codersdk.ServeProvisionerDaemonRequest{
		Name:         testutil.MustRandString(t, 32),
		Organization: owner.OrganizationID,
		Provisioners: []codersdk.ProvisionerType{codersdk.ProvisionerTypeEcho},
		Tags:         daemonTags,
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.DRPCConn().Close() })

	acquired, err := srv.AcquireJob(ctx, &proto.Empty{})
	require.NoError(t, err)
	require.Equal(t, job.ID.String(), acquired.GetJobId())
	metadata := acquired.GetWorkspaceBuild().GetMetadata()
	require.Equal(t, f.ID.String(), metadata.GetFoundationId())
	require.Equal(t, snapshot.ID.String(), metadata.GetFoundationSnapshotId())
	outputs := metadata.GetFoundationOutputs()
	require.Len(t, outputs, 2)
	require.Equal(t, "namespace", outputs[0].GetName())
	require.JSONEq(t, `"shared"`, string(outputs[0].GetValue()))
	require.Equal(t, "token", outputs[1].GetName())
	require.True(t, outputs[1].GetSensitive())
	require.JSONEq(t, `null`, string(outputs[1].GetValue()))

	logs, err := db.GetProvisionerLogsAfterID(ctx, database.GetProvisionerLogsAfterIDParams{JobID: job.ID})
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Equal(t, database.LogLevelWarn, logs[0].Level)
	require.Contains(t, logs[0].Output, "Sensitive foundation outputs were unavailable")
	require.Contains(t, logs[0].Output, snapshot.ID.String())

	acquiredJob, err := db.GetProvisionerJobByID(ctx, job.ID)
	require.NoError(t, err)
	require.False(t, acquiredJob.CompletedAt.Valid, "the job must not fail")
}
