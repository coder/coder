package agentapi_test

import (
	"context"
	"database/sql"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"tailscale.com/tailcfg"

	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/agentapi"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
)

// newFailoverManifestAPI builds a real workspace with an agent that has
// durable metadata definitions. It mirrors the state produced by
// provisionerdserver when a template declares coder_agent metadata blocks.
func newFailoverManifestAPI(t *testing.T) (*agentapi.ManifestAPI, database.Store, *sql.DB, database.WorkspaceAgent) {
	t.Helper()

	db, _, sqlDB := dbtestutil.NewDBWithSQLDB(t)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	template := dbgen.Template(t, db, database.Template{
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	templateVersion := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		TemplateID:     uuid.NullUUID{Valid: true, UUID: template.ID},
		OrganizationID: org.ID,
		CreatedBy:      user.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		OrganizationID: org.ID,
		TemplateID:     template.ID,
		OwnerID:        user.ID,
	})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		Type:           database.ProvisionerJobTypeWorkspaceBuild,
		OrganizationID: org.ID,
	})
	build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		JobID:             job.ID,
		WorkspaceID:       workspace.ID,
		TemplateVersionID: templateVersion.ID,
	})
	resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		JobID: build.JobID,
	})
	agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{
		ResourceID: resource.ID,
	})

	accessURL, err := url.Parse("http://localhost:3000")
	require.NoError(t, err)

	api := &agentapi.ManifestAPI{
		AccessURL: accessURL,
		AgentFn: func(ctx context.Context) (database.WorkspaceAgent, error) {
			return db.GetWorkspaceAgentByID(ctx, agent.ID)
		},
		Database:         db,
		DerpMapFn:        func() *tailcfg.DERPMap { return &tailcfg.DERPMap{} },
		WorkspaceID:      workspace.ID,
		WorkspaceBuildID: build.ID,
	}
	return api, db, sqlDB, agent
}

func setMetadataDefinitions(t *testing.T, sqlDB *sql.DB, agentID uuid.UUID, definitions []database.WorkspaceAgentMetadataDefinition) {
	t.Helper()

	raw, err := database.EncodeWorkspaceAgentMetadataDefinitions(definitions)
	require.NoError(t, err)
	_, err = sqlDB.ExecContext(context.Background(),
		`UPDATE workspace_agents SET metadata_definitions = $1::jsonb WHERE id = $2`, string(raw), agentID)
	require.NoError(t, err)
}

func insertMetadataRow(t *testing.T, db database.Store, agentID uuid.UUID, definition database.WorkspaceAgentMetadataDefinition) {
	t.Helper()

	err := db.InsertWorkspaceAgentMetadata(context.Background(), database.InsertWorkspaceAgentMetadataParams{
		WorkspaceAgentID: agentID,
		DisplayName:      definition.DisplayName,
		Key:              definition.Key,
		Script:           definition.Script,
		Timeout:          definition.Timeout,
		Interval:         definition.Interval,
		DisplayOrder:     definition.DisplayOrder,
	})
	require.NoError(t, err)
}

func failoverDefinitions() []database.WorkspaceAgentMetadataDefinition {
	return []database.WorkspaceAgentMetadataDefinition{
		{
			Key:          "first",
			DisplayName:  "First metric",
			Script:       "echo first",
			Timeout:      int64(5 * time.Second),
			Interval:     int64(time.Second),
			DisplayOrder: 2,
		},
		{
			Key:          "second",
			DisplayName:  "Second metric",
			Script:       "echo second",
			Timeout:      int64(10 * time.Second),
			Interval:     int64(2 * time.Second),
			DisplayOrder: 1,
		},
	}
}

func requireManifestMetadata(t *testing.T, manifest *agentproto.Manifest, definitions []database.WorkspaceAgentMetadataDefinition) {
	t.Helper()

	require.Len(t, manifest.Metadata, len(definitions))
	byKey := make(map[string]*agentproto.WorkspaceAgentMetadata_Description, len(manifest.Metadata))
	for _, md := range manifest.Metadata {
		byKey[md.Key] = md
	}
	for _, definition := range definitions {
		md, ok := byKey[definition.Key]
		require.True(t, ok, "metadata %q missing from manifest", definition.Key)
		require.Equal(t, definition.DisplayName, md.DisplayName)
		require.Equal(t, definition.Script, md.Script)
		require.Equal(t, time.Duration(definition.Timeout), md.Timeout.AsDuration())
		require.Equal(t, time.Duration(definition.Interval), md.Interval.AsDuration())
	}
}

// TestGetManifestRestoresMetadataAfterFailover simulates the UNLOGGED
// workspace_agent_metadata table being wiped during a Postgres switchover and
// proves the agent recovers its metadata definitions on reconnect without a
// workspace rebuild.
func TestGetManifestRestoresMetadataAfterFailover(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	definitions := failoverDefinitions()

	t.Run("AllRowsLost", func(t *testing.T) {
		t.Parallel()

		api, db, sqlDB, agent := newFailoverManifestAPI(t)
		setMetadataDefinitions(t, sqlDB, agent.ID, definitions)
		for _, definition := range definitions {
			insertMetadataRow(t, db, agent.ID, definition)
		}

		// The agent had reported values before the switchover.
		collectedAt := time.Now()
		err := db.UpdateWorkspaceAgentMetadata(ctx, database.UpdateWorkspaceAgentMetadataParams{
			WorkspaceAgentID: agent.ID,
			Key:              []string{"first", "second"},
			Value:            []string{"before", "before"},
			Error:            []string{"", ""},
			CollectedAt:      []time.Time{collectedAt, collectedAt},
		})
		require.NoError(t, err)

		// Postgres truncates UNLOGGED tables on failover.
		_, err = sqlDB.ExecContext(ctx, `DELETE FROM workspace_agent_metadata`)
		require.NoError(t, err)
		rows, err := db.GetWorkspaceAgentMetadata(ctx, database.GetWorkspaceAgentMetadataParams{WorkspaceAgentID: agent.ID})
		require.NoError(t, err)
		require.Empty(t, rows)

		// The agent reconnects and fetches its manifest.
		manifest, err := api.GetManifest(ctx, &agentproto.GetManifestRequest{})
		require.NoError(t, err)
		requireManifestMetadata(t, manifest, definitions)

		// Definitions are back, and the agent can finally update values.
		rows, err = db.GetWorkspaceAgentMetadata(ctx, database.GetWorkspaceAgentMetadataParams{WorkspaceAgentID: agent.ID})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		byKey := make(map[string]database.WorkspaceAgentMetadatum, len(rows))
		for _, row := range rows {
			byKey[row.Key] = row
		}
		for _, definition := range definitions {
			require.Equal(t, definition.DisplayName, byKey[definition.Key].DisplayName)
			require.Equal(t, definition.Script, byKey[definition.Key].Script)
			require.Empty(t, byKey[definition.Key].Value)
		}

		collectedAt = time.Now()
		err = db.UpdateWorkspaceAgentMetadata(ctx, database.UpdateWorkspaceAgentMetadataParams{
			WorkspaceAgentID: agent.ID,
			Key:              []string{"first", "second"},
			Value:            []string{"after", "after"},
			Error:            []string{"", ""},
			CollectedAt:      []time.Time{collectedAt, collectedAt},
		})
		require.NoError(t, err)
		rows, err = db.GetWorkspaceAgentMetadata(ctx, database.GetWorkspaceAgentMetadataParams{WorkspaceAgentID: agent.ID})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		for _, row := range rows {
			require.Equal(t, "after", row.Value)
		}

		// Reconnecting again must be idempotent.
		manifest, err = api.GetManifest(ctx, &agentproto.GetManifestRequest{})
		require.NoError(t, err)
		requireManifestMetadata(t, manifest, definitions)
		rows, err = db.GetWorkspaceAgentMetadata(ctx, database.GetWorkspaceAgentMetadataParams{WorkspaceAgentID: agent.ID})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		for _, row := range rows {
			require.Equal(t, "after", row.Value)
		}
	})

	t.Run("PartiallyLost", func(t *testing.T) {
		t.Parallel()

		api, db, sqlDB, agent := newFailoverManifestAPI(t)
		setMetadataDefinitions(t, sqlDB, agent.ID, definitions)
		for _, definition := range definitions {
			insertMetadataRow(t, db, agent.ID, definition)
		}

		collectedAt := time.Now()
		err := db.UpdateWorkspaceAgentMetadata(ctx, database.UpdateWorkspaceAgentMetadataParams{
			WorkspaceAgentID: agent.ID,
			Key:              []string{"first"},
			Value:            []string{"survived"},
			Error:            []string{""},
			CollectedAt:      []time.Time{collectedAt},
		})
		require.NoError(t, err)

		// Only one row was lost, as can happen if the table was truncated
		// between reports rather than at the primary change itself.
		_, err = sqlDB.ExecContext(ctx, `DELETE FROM workspace_agent_metadata WHERE key = 'second'`)
		require.NoError(t, err)

		manifest, err := api.GetManifest(ctx, &agentproto.GetManifestRequest{})
		require.NoError(t, err)
		requireManifestMetadata(t, manifest, definitions)

		rows, err := db.GetWorkspaceAgentMetadata(ctx, database.GetWorkspaceAgentMetadataParams{WorkspaceAgentID: agent.ID})
		require.NoError(t, err)
		require.Len(t, rows, 2)
		for _, row := range rows {
			if row.Key == "first" {
				require.Equal(t, "survived", row.Value)
			} else {
				require.Empty(t, row.Value)
			}
		}
	})

	t.Run("NoDurableDefinitions", func(t *testing.T) {
		t.Parallel()

		// Agents created before the durable column existed have no definitions
		// to restore. Fetching the manifest must still succeed.
		api, _, _, _ := newFailoverManifestAPI(t)
		manifest, err := api.GetManifest(ctx, &agentproto.GetManifestRequest{})
		require.NoError(t, err)
		require.Empty(t, manifest.Metadata)
	})
}
