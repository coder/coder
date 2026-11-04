package provisionerdserver_test

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/foundation"
	"github.com/coder/coder/v2/coderd/provisionerdserver"
	sdkproto "github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// templateJobFoundation is a template version whose template is attached to a
// foundation, and a published snapshot of that foundation.
type templateJobFoundation struct {
	workspaceFoundationEnv
	published database.FoundationOutputSnapshot
}

func setupTemplateJobFoundation(t *testing.T) templateJobFoundation {
	t.Helper()
	env := templateJobFoundation{workspaceFoundationEnv: setupWorkspaceFoundation(t)}
	env.published = env.snapshot(t, database.FoundationOutputSnapshot{
		PublicValues:    json.RawMessage(`{"namespace":"shared"}`),
		SensitiveValues: []byte(`{"token":"secret"}`),
		OutputMetadata: json.RawMessage(`{
			"namespace": {"type": "string", "sensitive": false},
			"token": {"type": "string", "sensitive": true}
		}`),
		TemplateIDs: []uuid.UUID{env.template.ID},
	})
	return env
}

// queueJob inserts a pending job for the template's version, the way the
// template version API does.
func (e templateJobFoundation) queueJob(t *testing.T, jobType database.ProvisionerJobType, jobID uuid.UUID, input any) {
	t.Helper()
	dbgen.ProvisionerJob(t, e.db, nil, database.ProvisionerJob{
		ID:               jobID,
		OrganizationID:   e.foundation.OrganizationID,
		InitiatorID:      e.user.ID,
		Provisioner:      database.ProvisionerTypeEcho,
		StorageMethod:    database.ProvisionerStorageMethodFile,
		FileID:           e.file.ID,
		Type:             jobType,
		Input:            must(json.Marshal(input)),
		Tags:             e.pd.Tags,
		RequiredAPIMinor: foundation.RequiredAPIMinor,
	})
}

// requireFoundationMetadata asserts that the metadata carries the snapshot
// and all of its outputs.
func (e templateJobFoundation) requireFoundationMetadata(t *testing.T, metadata *sdkproto.Metadata) {
	t.Helper()
	require.Equal(t, e.foundation.ID.String(), metadata.GetFoundationId())
	require.Equal(t, e.foundation.Name, metadata.GetFoundationName())
	require.Equal(t, e.published.ID.String(), metadata.GetFoundationSnapshotId())
	require.Equal(t, []string{e.template.ID.String()}, metadata.GetFoundationTemplateIds())

	outputs := metadata.GetFoundationOutputs()
	require.Len(t, outputs, 2)
	require.Equal(t, "namespace", outputs[0].GetName())
	require.JSONEq(t, `"shared"`, string(outputs[0].GetValue()))
	require.False(t, outputs[0].GetSensitive())
	require.Equal(t, "token", outputs[1].GetName())
	require.JSONEq(t, `"secret"`, string(outputs[1].GetValue()))
	require.True(t, outputs[1].GetSensitive())
}

func requireNoFoundationMetadata(t *testing.T, metadata *sdkproto.Metadata) {
	t.Helper()
	require.Empty(t, metadata.GetFoundationId())
	require.Empty(t, metadata.GetFoundationName())
	require.Empty(t, metadata.GetFoundationSnapshotId())
	require.Empty(t, metadata.GetFoundationTemplateIds())
	require.Empty(t, metadata.GetFoundationOutputs())
}

func TestAcquireJob_TemplateVersionFoundation(t *testing.T) {
	t.Parallel()

	t.Run("Import", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupTemplateJobFoundation(t)
		version := dbgen.TemplateVersion(t, env.db, database.TemplateVersion{
			OrganizationID:             env.foundation.OrganizationID,
			CreatedBy:                  env.user.ID,
			TemplateID:                 someID(env.template.ID),
			JobID:                      uuid.New(),
			ImportFoundationSnapshotID: someID(env.published.ID),
		})
		env.queueJob(t, database.ProvisionerJobTypeTemplateVersionImport, version.JobID, provisionerdserver.TemplateVersionImportJob{
			TemplateID:        someID(env.template.ID),
			TemplateVersionID: version.ID,
		})

		acquired, err := env.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, version.JobID.String(), acquired.JobId)
		payload := acquired.GetTemplateImport()
		require.NotNil(t, payload)
		env.requireFoundationMetadata(t, payload.GetMetadata())
	})

	t.Run("ImportWithoutSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupTemplateJobFoundation(t)
		version := dbgen.TemplateVersion(t, env.db, database.TemplateVersion{
			OrganizationID: env.foundation.OrganizationID,
			CreatedBy:      env.user.ID,
			TemplateID:     someID(env.template.ID),
			JobID:          uuid.New(),
		})
		env.queueJob(t, database.ProvisionerJobTypeTemplateVersionImport, version.JobID, provisionerdserver.TemplateVersionImportJob{
			TemplateID:        someID(env.template.ID),
			TemplateVersionID: version.ID,
		})

		acquired, err := env.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, version.JobID.String(), acquired.JobId)
		requireNoFoundationMetadata(t, acquired.GetTemplateImport().GetMetadata())
	})

	t.Run("DryRun", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupTemplateJobFoundation(t)
		jobID := uuid.New()
		env.queueJob(t, database.ProvisionerJobTypeTemplateVersionDryRun, jobID, provisionerdserver.TemplateVersionDryRunJob{
			TemplateVersionID:    env.templateVersion.ID,
			WorkspaceName:        "preview",
			FoundationSnapshotID: someID(env.published.ID),
		})

		acquired, err := env.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, jobID.String(), acquired.JobId)
		payload := acquired.GetTemplateDryRun()
		require.NotNil(t, payload)
		require.Equal(t, "preview", payload.GetMetadata().GetWorkspaceName())
		env.requireFoundationMetadata(t, payload.GetMetadata())
	})

	t.Run("DryRunWithoutSnapshot", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupTemplateJobFoundation(t)
		jobID := uuid.New()
		env.queueJob(t, database.ProvisionerJobTypeTemplateVersionDryRun, jobID, provisionerdserver.TemplateVersionDryRunJob{
			TemplateVersionID: env.templateVersion.ID,
			WorkspaceName:     "preview",
		})

		acquired, err := env.srv.AcquireJob(ctx, nil)
		require.NoError(t, err)
		require.Equal(t, jobID.String(), acquired.JobId)
		requireNoFoundationMetadata(t, acquired.GetTemplateDryRun().GetMetadata())
	})

	t.Run("MissingSnapshotFailsJob", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		env := setupTemplateJobFoundation(t)
		jobID := uuid.New()
		env.queueJob(t, database.ProvisionerJobTypeTemplateVersionDryRun, jobID, provisionerdserver.TemplateVersionDryRunJob{
			TemplateVersionID:    env.templateVersion.ID,
			FoundationSnapshotID: someID(uuid.New()),
		})

		_, err := env.srv.AcquireJob(ctx, nil)
		require.ErrorContains(t, err, "load foundation outputs")
		job, err := env.db.GetProvisionerJobByID(ctx, jobID)
		require.NoError(t, err)
		require.True(t, job.CompletedAt.Valid)
		require.Contains(t, job.Error.String, "load foundation outputs")
	})
}
