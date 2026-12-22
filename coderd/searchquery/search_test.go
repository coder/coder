package searchquery_test

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/searchquery"
	"github.com/coder/coder/v2/codersdk"
)

func TestSearchWorkspace(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		Name                  string
		Query                 string
		Expected              database.GetWorkspacesParams
		ExpectedErrorContains string
		Setup                 func(t *testing.T, db database.Store)
		ActorID               uuid.UUID
	}{
		{
			Name:     "Empty",
			Query:    "",
			Expected: database.GetWorkspacesParams{},
		},
		{
			Name:  "Owner/Name",
			Query: "Foo/Bar",
			Expected: database.GetWorkspacesParams{
				OwnerUsernames: []string{"foo"},
				Name:           "bar",
			},
		},
		{
			Name:  "Owner/NameWithSpaces",
			Query: "     Foo/Bar     ",
			Expected: database.GetWorkspacesParams{
				OwnerUsernames: []string{"foo"},
				Name:           "bar",
			},
		},
		{
			Name:  "Name",
			Query: "workspace-name",
			Expected: database.GetWorkspacesParams{
				Name: "workspace-name",
			},
		},
		{
			Name:  "Name+Param",
			Query: "workspace-name TEMPLATE:docker",
			Expected: database.GetWorkspacesParams{
				Name:          "workspace-name",
				TemplateNames: []string{"docker"},
			},
		},
		{
			Name:  "OnlyParams",
			Query: "name:workspace-name template:docker OWNER:Alice",
			Expected: database.GetWorkspacesParams{
				Name:           "workspace-name",
				TemplateNames:  []string{"docker"},
				OwnerUsernames: []string{"alice"},
			},
		},
		{
			Name:  "QuotedParam",
			Query: `name:workspace-name template:"docker template" owner:alice`,
			Expected: database.GetWorkspacesParams{
				Name:           "workspace-name",
				TemplateNames:  []string{"docker template"},
				OwnerUsernames: []string{"alice"},
			},
		},
		{
			Name:  "QuotedKey",
			Query: `"name":baz "template":foo "owner":bar`,
			Expected: database.GetWorkspacesParams{
				Name:           "baz",
				TemplateNames:  []string{"foo"},
				OwnerUsernames: []string{"bar"},
			},
		},
		{
			Name:  "MultipleTemplates",
			Query: "template:docker template:K8s",
			Expected: database.GetWorkspacesParams{
				TemplateNames: []string{"docker", "k8s"},
			},
		},
		{
			Name:  "MultipleValuesCSV",
			Query: "template:docker,k8s status:running,stopped owner:alice,me",
			Expected: database.GetWorkspacesParams{
				TemplateNames:  []string{"docker", "k8s"},
				Statuses:       []string{"running", "stopped"},
				OwnerUsernames: []string{"alice", "me"},
			},
		},
		{
			Name:  "MultipleOwners",
			Query: "owner:alice owner:Bob",
			Expected: database.GetWorkspacesParams{
				OwnerUsernames: []string{"alice", "bob"},
			},
		},
		{
			Name:  "OwnerShorthandWithOwner",
			Query: "owner:bob alice/ws",
			Expected: database.GetWorkspacesParams{
				Name:           "ws",
				OwnerUsernames: []string{"bob", "alice"},
			},
		},
		{
			Name:  "MultipleStatuses",
			Query: "status:Running status:stopped",
			Expected: database.GetWorkspacesParams{
				Statuses: []string{"running", "stopped"},
			},
		},
		{
			// Quotes keep elements together
			Name:  "QuotedSpecial",
			Query: `name:"workspace:name"`,
			Expected: database.GetWorkspacesParams{
				Name: "workspace:name",
			},
		},
		{
			Name:  "QuotedMadness",
			Query: `"name":"foo:bar:baz/baz/zoo:zonk"`,
			Expected: database.GetWorkspacesParams{
				Name: "foo:bar:baz/baz/zoo:zonk",
			},
		},
		{
			Name:  "QuotedName",
			Query: `"foo/bar"`,
			Expected: database.GetWorkspacesParams{
				Name: "foo/bar",
			},
		},
		{
			Name:  "QuotedOwner/Name",
			Query: `"foo"/"bar"`,
			Expected: database.GetWorkspacesParams{
				Name:           "bar",
				OwnerUsernames: []string{"foo"},
			},
		},
		{
			Name:  "Outdated",
			Query: `outdated:true`,
			Expected: database.GetWorkspacesParams{
				UsingActive: sql.NullBool{
					Bool:  false,
					Valid: true,
				},
			},
		},
		{
			Name:  "Updated",
			Query: `outdated:false`,
			Expected: database.GetWorkspacesParams{
				UsingActive: sql.NullBool{
					Bool:  true,
					Valid: true,
				},
			},
		},
		{
			Name:  "ParamName",
			Query: "param:foo",
			Expected: database.GetWorkspacesParams{
				HasParam: []string{"foo"},
			},
		},
		{
			Name:  "MultipleParamNames",
			Query: "param:foo param:bar param:baz",
			Expected: database.GetWorkspacesParams{
				HasParam: []string{"foo", "bar", "baz"},
			},
		},
		{
			Name:  "ParamValue",
			Query: "param:foo=bar",
			Expected: database.GetWorkspacesParams{
				ParamNames:  []string{"foo"},
				ParamValues: []string{"bar"},
			},
		},
		{
			Name:  "QuotedParamValue",
			Query: `param:"image=ghcr.io/coder/coder-preview:main"`,
			Expected: database.GetWorkspacesParams{
				ParamNames:  []string{"image"},
				ParamValues: []string{"ghcr.io/coder/coder-preview:main"},
			},
		},
		{
			Name:  "MultipleParamValues",
			Query: "param:foo=bar param:fuzz=buzz",
			Expected: database.GetWorkspacesParams{
				ParamNames:  []string{"foo", "fuzz"},
				ParamValues: []string{"bar", "buzz"},
			},
		},
		{
			Name:  "MixedParams",
			Query: "param:dot    param:foo=bar param:fuzz=buzz param:tot",
			Expected: database.GetWorkspacesParams{
				HasParam:    []string{"dot", "tot"},
				ParamNames:  []string{"foo", "fuzz"},
				ParamValues: []string{"bar", "buzz"},
			},
		},
		{
			Name:  "ParamSpaces",
			Query: `param:"   dot "     param:"   foo=bar   "`,
			Expected: database.GetWorkspacesParams{
				HasParam:    []string{"dot"},
				ParamNames:  []string{"foo"},
				ParamValues: []string{"bar"},
			},
		},
		{
			Name:  "Organization",
			Query: `organization:4fe722f0-49bc-4a90-a3eb-4ac439bfce20`,
			Setup: func(t *testing.T, db database.Store) {
				dbgen.Organization(t, db, database.Organization{
					ID: uuid.MustParse("4fe722f0-49bc-4a90-a3eb-4ac439bfce20"),
				})
			},
			Expected: database.GetWorkspacesParams{
				OrganizationID: uuid.MustParse("4fe722f0-49bc-4a90-a3eb-4ac439bfce20"),
			},
		},
		{
			Name:  "OrganizationByName",
			Query: `organization:foobar`,
			Setup: func(t *testing.T, db database.Store) {
				dbgen.Organization(t, db, database.Organization{
					ID:   uuid.MustParse("08eb6715-02f8-45c5-b86d-03786fcfbb4e"),
					Name: "foobar",
				})
			},
			Expected: database.GetWorkspacesParams{
				OrganizationID: uuid.MustParse("08eb6715-02f8-45c5-b86d-03786fcfbb4e"),
			},
		},
		{
			Name:  "HasExternalAgentTrue",
			Query: "has_external_agent:true",
			Expected: database.GetWorkspacesParams{
				HasExternalAgent: sql.NullBool{
					Bool:  true,
					Valid: true,
				},
			},
		},
		{
			Name:  "HasExternalAgentFalse",
			Query: "has_external_agent:false",
			Expected: database.GetWorkspacesParams{
				HasExternalAgent: sql.NullBool{
					Bool:  false,
					Valid: true,
				},
			},
		},
		{
			Name:  "HasExternalAgentMissing",
			Query: "",
			Expected: database.GetWorkspacesParams{
				HasExternalAgent: sql.NullBool{
					Bool:  false,
					Valid: false,
				},
			},
		},
		{
			Name:  "SharedTrue",
			Query: "shared:true",
			Expected: database.GetWorkspacesParams{
				Shared: sql.NullBool{
					Bool:  true,
					Valid: true,
				},
			},
		},
		{
			Name:  "SharedFalse",
			Query: "shared:false",
			Expected: database.GetWorkspacesParams{
				Shared: sql.NullBool{
					Bool:  false,
					Valid: true,
				},
			},
		},
		{
			Name:  "SharedMissing",
			Query: "",
			Expected: database.GetWorkspacesParams{
				Shared: sql.NullBool{
					Bool:  false,
					Valid: false,
				},
			},
		},
		{
			Name:  "HealthyTrue",
			Query: "healthy:true",
			Expected: database.GetWorkspacesParams{
				HasAgentStatuses: []string{"connected"},
			},
		},
		{
			Name:  "HealthyFalse",
			Query: "healthy:false",
			Expected: database.GetWorkspacesParams{
				HasAgentStatuses: []string{"disconnected", "timeout"},
			},
		},
		{
			Name:  "HealthyMissing",
			Query: "",
			Expected: database.GetWorkspacesParams{
				HasAgentStatuses: []string{},
			},
		},
		{
			Name:  "HealthyAndHasAgent",
			Query: "has-agent:connecting healthy:true",
			Expected: database.GetWorkspacesParams{
				HasAgentStatuses: []string{"connecting", "connected"},
			},
		},
		{
			Name:  "IncludeAgentMetadata",
			Query: `include_agent_metadata:"task_status" include_agent_metadata:"cpu"`,
			Expected: database.GetWorkspacesParams{
				IncludeAgentMetadata: []string{"task_status", "cpu"},
			},
		},
		{
			Name:  "SharedWithMe",
			Query: `shared_with_user:me`,
			Setup: func(t *testing.T, db database.Store) {
				dbgen.User(t, db, database.User{
					ID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
				})
			},
			Expected: database.GetWorkspacesParams{
				SharedWithUserID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
			},
			ActorID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
		},
		{
			Name:  "SharedWithUser",
			Query: `shared_with_user:3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf`,
			Setup: func(t *testing.T, db database.Store) {
				dbgen.User(t, db, database.User{
					ID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
				})
			},
			Expected: database.GetWorkspacesParams{
				SharedWithUserID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
			},
		},
		{
			Name:  "SharedWithUserByName",
			Query: `shared_with_user:wibble`,
			Setup: func(t *testing.T, db database.Store) {
				dbgen.User(t, db, database.User{
					ID:       uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
					Username: "wibble",
				})
			},
			Expected: database.GetWorkspacesParams{
				SharedWithUserID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
			},
		},
		{
			Name:  "UserMe",
			Query: `user:me`,
			Setup: func(t *testing.T, db database.Store) {
				dbgen.User(t, db, database.User{
					ID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
				})
			},
			ActorID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
			Expected: database.GetWorkspacesParams{
				UserID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
			},
		},
		{
			Name:  "UserByName",
			Query: `user:wibble`,
			Setup: func(t *testing.T, db database.Store) {
				dbgen.User(t, db, database.User{
					ID:       uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
					Username: "wibble",
				})
			},
			Expected: database.GetWorkspacesParams{
				UserID: uuid.MustParse("3dd8b1b8-dff5-4b22-8ae9-c243ca136ecf"),
			},
		},
		{
			Name:  "SharedWithGroupDefaultOrg",
			Query: "shared_with_group:wibble",
			Setup: func(t *testing.T, db database.Store) {
				org, err := db.GetOrganizationByName(t.Context(), database.GetOrganizationByNameParams{
					Name: "coder",
				})
				require.NoError(t, err)

				dbgen.Group(t, db, database.Group{
					ID:             uuid.MustParse("590f1006-15e6-4b21-a6e1-92e33af8a5c3"),
					Name:           "wibble",
					OrganizationID: org.ID,
				})
			},
			Expected: database.GetWorkspacesParams{
				SharedWithGroupID: uuid.MustParse("590f1006-15e6-4b21-a6e1-92e33af8a5c3"),
			},
		},
		{
			Name:  "SharedWithGroupInOrg",
			Query: "shared_with_group:wibble/wobble",
			Setup: func(t *testing.T, db database.Store) {
				org := dbgen.Organization(t, db, database.Organization{
					ID:   uuid.MustParse("dbeb1bd5-dce6-459c-ab7b-b7f8b9b10467"),
					Name: "wibble",
				})
				dbgen.Group(t, db, database.Group{
					ID:             uuid.MustParse("3c831688-0a5a-45a2-a796-f7648874df34"),
					Name:           "wobble",
					OrganizationID: org.ID,
				})
			},
			Expected: database.GetWorkspacesParams{
				SharedWithGroupID: uuid.MustParse("3c831688-0a5a-45a2-a796-f7648874df34"),
			},
		},
		{
			Name: "SharedWithGroupInOrgMixedCase",
			// The parser lowercases the whole query, so a group whose stored
			// name contains uppercase letters must still resolve. See
			// GetGroupByOrgAndName, which matches the name case-insensitively.
			Query: "shared_with_group:wibble/SupportShare",
			Setup: func(t *testing.T, db database.Store) {
				org := dbgen.Organization(t, db, database.Organization{
					ID:   uuid.MustParse("b5f9d1f4-6d0e-4f6a-9a4a-7b2c3d4e5f60"),
					Name: "wibble",
				})
				dbgen.Group(t, db, database.Group{
					ID:             uuid.MustParse("1a2b3c4d-5e6f-4a1b-8c2d-3e4f5a6b7c8d"),
					Name:           "SupportShare",
					OrganizationID: org.ID,
				})
			},
			Expected: database.GetWorkspacesParams{
				SharedWithGroupID: uuid.MustParse("1a2b3c4d-5e6f-4a1b-8c2d-3e4f5a6b7c8d"),
			},
		},
		{
			Name:  "SharedWithGroupID",
			Query: "shared_with_group:a7d1ba00-53c7-4aa6-92ea-83157dd57480",
			Setup: func(t *testing.T, db database.Store) {
				org := dbgen.Organization(t, db, database.Organization{
					ID: uuid.MustParse("8606620f-fee4-4c4e-83ba-f42db804139a"),
				})
				dbgen.Group(t, db, database.Group{
					ID:             uuid.MustParse("a7d1ba00-53c7-4aa6-92ea-83157dd57480"),
					OrganizationID: org.ID,
				})
			},
			Expected: database.GetWorkspacesParams{
				SharedWithGroupID: uuid.MustParse("a7d1ba00-53c7-4aa6-92ea-83157dd57480"),
			},
		},

		// Failures
		{
			Name:                  "ParamExcessValue",
			Query:                 "param:foo=bar=baz",
			ExpectedErrorContains: "can only contain 1 '='",
		},
		{
			Name:                  "ParamNoValue",
			Query:                 "param:foo=",
			ExpectedErrorContains: "omit the '=' to match",
		},
		{
			Name:                  "NoPrefix",
			Query:                 `:foo`,
			ExpectedErrorContains: "cannot start or end",
		},
		{
			Name:                  "Double",
			Query:                 `name:foo name:bar`,
			ExpectedErrorContains: "provided more than once",
		},
		{
			Name:                  "InvalidStatusInList",
			Query:                 `status:running,bogus`,
			ExpectedErrorContains: `"bogus" is not a valid value`,
		},
		{
			Name:                  "ExtraSlashes",
			Query:                 `foo/bar/baz`,
			ExpectedErrorContains: "can only contain 1 '/'",
		},
		{
			Name:                  "ExtraColon",
			Query:                 `owner:name:extra`,
			ExpectedErrorContains: "can only contain 1 ':'",
		},
		{
			Name:                  "ExtraKeys",
			Query:                 `foo:bar`,
			ExpectedErrorContains: `"foo" is not a valid query param`,
		},
		{
			Name:                  "ParamExtraColons",
			Query:                 "param:foo:value",
			ExpectedErrorContains: "can only contain 1 ':'",
		},
		{
			Name:                  "SharedWithGroupTooManySegments",
			Query:                 `shared_with_group:acme/devs/extra`,
			ExpectedErrorContains: "the filter must be in the pattern of <organization name>/<group name>",
		},
		{
			Name:                  "SharedWithGroupEmptyOrg",
			Query:                 `shared_with_group:/devs`,
			ExpectedErrorContains: "invalid organization name",
		},
		{
			Name:                  "SharedWithGroupEmptyGroup",
			Query:                 `shared_with_group:acme/`,
			ExpectedErrorContains: "organization \"acme\" either does not exist",
		},
	}

	// Each case runs in its own rolled-back transaction, so rows created by
	// Setup stay invisible to other cases.
	sharedDB, _ := dbtestutil.NewDB(t)
	for _, c := range testCases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			db := dbtestutil.StartRolledBackTx(t, sharedDB)
			if c.Setup != nil {
				c.Setup(t, db)
			}
			values, errs := searchquery.Workspaces(context.Background(), db, c.Query, codersdk.Pagination{}, 0, c.ActorID)
			if c.ExpectedErrorContains != "" {
				assert.True(t, len(errs) > 0, "expect some errors")
				var s strings.Builder
				for _, err := range errs {
					_, _ = s.WriteString(fmt.Sprintf("%s: %s\n", err.Field, err.Detail))
				}
				assert.Contains(t, s.String(), c.ExpectedErrorContains)
			} else {
				assert.Len(t, errs, 0, "expected no error")
				// nil slice vs 0 len slice is equivalent for our purposes.
				assert.Empty(t, cmp.Diff(c.Expected, values, cmpopts.EquateEmpty()), "expected values")
			}
		})
	}
	t.Run("AgentInactiveDisconnectTimeout", func(t *testing.T) {
		t.Parallel()

		query := ``
		timeout := 1337 * time.Second
		values, errs := searchquery.Workspaces(context.Background(), sharedDB, query, codersdk.Pagination{}, timeout, uuid.Nil)
		require.Empty(t, errs)
		require.Equal(t, int64(timeout.Seconds()), values.AgentInactiveDisconnectTimeoutSeconds)
	})
}

func TestSearchAudit(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		Name                  string
		Query                 string
		Expected              database.GetAuditLogsOffsetParams
		ExpectedCountParams   database.CountAuditLogsParams
		ExpectedErrorContains string
	}{
		{
			Name:     "Empty",
			Query:    "",
			Expected: database.GetAuditLogsOffsetParams{},
		},
		// Failures
		{
			Name:                  "ExtraColon",
			Query:                 `search:name:extra`,
			ExpectedErrorContains: "can only contain 1 ':'",
		},
		{
			Name:                  "ExtraKeys",
			Query:                 `foo:bar`,
			ExpectedErrorContains: `"foo" is not a valid query param`,
		},
		{
			Name:                  "Dates",
			Query:                 "date_from:2006",
			ExpectedErrorContains: "valid date format",
		},
		{
			Name:  "ResourceTarget",
			Query: "resource_target:foo",
			Expected: database.GetAuditLogsOffsetParams{
				ResourceTarget: "foo",
			},
			ExpectedCountParams: database.CountAuditLogsParams{
				ResourceTarget: "foo",
			},
		},
		{
			Name:                  "RequestID",
			Query:                 "request_id:foo",
			ExpectedErrorContains: "valid uuid",
		},
	}

	for _, c := range testCases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			// Do not use a real database, this is only used for an
			// organization lookup.
			db, _ := dbtestutil.NewDB(t)
			values, countValues, errs := searchquery.AuditLogs(context.Background(), db, c.Query)
			if c.ExpectedErrorContains != "" {
				require.True(t, len(errs) > 0, "expect some errors")
				var s strings.Builder
				for _, err := range errs {
					_, _ = s.WriteString(fmt.Sprintf("%s: %s\n", err.Field, err.Detail))
				}
				require.Contains(t, s.String(), c.ExpectedErrorContains)
			} else {
				require.Len(t, errs, 0, "expected no error")
				require.Equal(t, c.Expected, values, "expected values")
				require.Equal(t, c.ExpectedCountParams, countValues, "expected count values")
			}
		})
	}
}

func TestSearchConnectionLogs(t *testing.T) {
	t.Parallel()
	t.Run("All", func(t *testing.T) {
		t.Parallel()

		orgID := uuid.New()
		workspaceOwnerID := uuid.New()
		workspaceID := uuid.New()
		connectionID := uuid.New()

		db, _ := dbtestutil.NewDB(t)
		dbgen.Organization(t, db, database.Organization{
			ID:   orgID,
			Name: "testorg",
		})
		dbgen.User(t, db, database.User{
			ID:       workspaceOwnerID,
			Username: "testowner",
			Email:    "owner@example.com",
		})

		query := fmt.Sprintf(`organization:testorg workspace_owner:testowner `+
			`workspace_owner_email:owner@example.com type:port_forwarding username:testuser `+
			`user_email:test@example.com connected_after:"2023-01-01T00:00:00Z" `+
			`connected_before:"2023-01-16T12:00:00+12:00" workspace_id:%s connection_id:%s status:ongoing`,
			workspaceID.String(), connectionID.String())

		values, _, errs := searchquery.ConnectionLogs(context.Background(), db, query, database.APIKey{})
		require.Len(t, errs, 0)

		expected := database.GetConnectionLogsOffsetParams{
			OrganizationID:      orgID,
			WorkspaceOwner:      "testowner",
			WorkspaceOwnerEmail: "owner@example.com",
			ConnectionMethod:    string(database.ConnectionLogMethodPortForwarding),
			Username:            "testuser",
			UserEmail:           "test@example.com",
			ConnectedAfter:      time.Date(2023, 1, 1, 0, 0, 0, 0, time.UTC),
			ConnectedBefore:     time.Date(2023, 1, 16, 0, 0, 0, 0, time.UTC),
			WorkspaceID:         workspaceID,
			ConnectionID:        connectionID,
			Status:              string(codersdk.ConnectionLogStatusOngoing),
		}

		require.Equal(t, expected, values)
	})

	t.Run("ClientSessionID", func(t *testing.T) {
		t.Parallel()
		const sessionID = "0123456789abcdef0123456789abcdef"
		values, count, errs := searchquery.ConnectionLogs(t.Context(), nil, "client_session_id:"+strings.ToUpper(sessionID), database.APIKey{})
		require.Empty(t, errs)
		require.Equal(t, sessionID, values.ClientSessionID)
		require.Equal(t, sessionID, count.ClientSessionID)
		for _, query := range []string{
			"client_session_id:invalid",
			"client_session_id:",
		} {
			_, _, errs := searchquery.ConnectionLogs(t.Context(), nil, query, database.APIKey{})
			require.NotEmpty(t, errs, query)
		}
	})

	// type: is the legacy filter. No query has an organization term, so no
	// database is needed.
	t.Run("Type", func(t *testing.T) {
		t.Parallel()

		parse := func(q string) database.GetConnectionLogsOffsetParams {
			values, count, errs := searchquery.ConnectionLogs(context.Background(), nil, q, database.APIKey{})
			require.Len(t, errs, 0, q)
			require.Equal(t, values.ConnectionMethod, count.ConnectionMethod, q)
			require.Equal(t, values.AppNames, count.AppNames, q)
			require.Equal(t, values.ExcludedAppNames, count.ExcludedAppNames, q)
			return values
		}

		// The families grow, so check membership rather than the list.
		vscode := parse("type:vscode")
		require.Equal(t, string(database.ConnectionLogMethodSSH), vscode.ConnectionMethod)
		require.Contains(t, vscode.AppNames, "cursor")
		require.NotContains(t, vscode.AppNames, "goland")
		require.Empty(t, vscode.ExcludedAppNames)

		jetbrains := parse("type:jetbrains")
		require.Contains(t, jetbrains.AppNames, "goland")
		require.NotContains(t, jetbrains.AppNames, "cursor")

		// Plain SSH also matches absent and unregistered apps.
		ssh := parse("type:ssh")
		require.Equal(t, string(database.ConnectionLogMethodSSH), ssh.ConnectionMethod)
		require.Empty(t, ssh.AppNames)
		require.ElementsMatch(t, slices.Concat(vscode.AppNames, jetbrains.AppNames), ssh.ExcludedAppNames)

		pty := parse("type:reconnecting_pty")
		require.Equal(t, string(database.ConnectionLogMethodReconnectingPTY), pty.ConnectionMethod)
		require.Empty(t, pty.AppNames)
		require.Empty(t, pty.ExcludedAppNames)

		// An app is not a type, and type cannot be combined with its replacements.
		for _, q := range []string{"type:cursor", "type:unknown", "type:ssh method:ssh", "type:vscode app:cursor"} {
			_, _, errs := searchquery.ConnectionLogs(context.Background(), nil, q, database.APIKey{})
			require.Len(t, errs, 1, q)
		}
	})

	t.Run("Method", func(t *testing.T) {
		t.Parallel()

		values, count, errs := searchquery.ConnectionLogs(context.Background(), nil, "method:reconnecting_pty", database.APIKey{})
		require.Len(t, errs, 0)
		require.Equal(t, string(database.ConnectionLogMethodReconnectingPTY), values.ConnectionMethod)
		require.Equal(t, values.ConnectionMethod, count.ConnectionMethod)

		// A legacy type is not a method.
		for _, q := range []string{"method:vscode", "method:unknown"} {
			_, _, errs = searchquery.ConnectionLogs(context.Background(), nil, q, database.APIKey{})
			require.Len(t, errs, 1, q)
		}
	})

	// app: matches the normalized name of the connecting application.
	t.Run("App", func(t *testing.T) {
		t.Parallel()

		values, count, errs := searchquery.ConnectionLogs(context.Background(), nil, "app:Code-Server", database.APIKey{})
		require.Len(t, errs, 0)
		require.Equal(t, []string{"code_server"}, values.AppNames)
		require.Equal(t, values.AppNames, count.AppNames)

		// Repeated app terms match any of them.
		values, count, errs = searchquery.ConnectionLogs(context.Background(), nil, "app:vscode app:Cursor app:cursor method:ssh", database.APIKey{})
		require.Len(t, errs, 0)
		require.Equal(t, []string{"cursor", "vscode"}, values.AppNames)
		require.Equal(t, values.AppNames, count.AppNames)
		require.Equal(t, string(database.ConnectionLogMethodSSH), values.ConnectionMethod)
	})

	t.Run("Me", func(t *testing.T) {
		t.Parallel()

		userID := uuid.New()
		db, _ := dbtestutil.NewDB(t)

		query := `username:me workspace_owner:me`
		values, _, errs := searchquery.ConnectionLogs(context.Background(), db, query, database.APIKey{UserID: userID})
		require.Len(t, errs, 0)

		expected := database.GetConnectionLogsOffsetParams{
			UserID:           userID,
			WorkspaceOwnerID: userID,
		}

		require.Equal(t, expected, values)
	})
}

func TestSearchUsers(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		Name                  string
		Query                 string
		Expected              database.GetUsersParams
		ExpectedErrorContains string
	}{
		{
			Name:  "Empty",
			Query: "",
			Expected: database.GetUsersParams{
				Status:    []database.UserStatus{},
				RbacRole:  []string{},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "Username",
			Query: "user-name",
			Expected: database.GetUsersParams{
				Search:    "user-name",
				Status:    []database.UserStatus{},
				RbacRole:  []string{},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "UsernameWithSpaces",
			Query: "   user-name    ",
			Expected: database.GetUsersParams{
				Search:    "user-name",
				Status:    []database.UserStatus{},
				RbacRole:  []string{},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "Username+Param",
			Query: "usEr-name stAtus:actiVe",
			Expected: database.GetUsersParams{
				Search:    "user-name",
				Status:    []database.UserStatus{database.UserStatusActive},
				RbacRole:  []string{},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "OnlyParams",
			Query: "status:acTIve sEArch:User-Name role:Owner",
			Expected: database.GetUsersParams{
				Search:    "user-name",
				Status:    []database.UserStatus{database.UserStatusActive},
				RbacRole:  []string{codersdk.RoleOwner},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "QuotedParam",
			Query: `status:SuSpenDeD sEArch:"User Name" role:meMber`,
			Expected: database.GetUsersParams{
				Search:    "user name",
				Status:    []database.UserStatus{database.UserStatusSuspended},
				RbacRole:  []string{codersdk.RoleMember},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "QuotedKey",
			Query: `"status":acTIve "sEArch":User-Name "role":Owner`,
			Expected: database.GetUsersParams{
				Search:    "user-name",
				Status:    []database.UserStatus{database.UserStatusActive},
				RbacRole:  []string{codersdk.RoleOwner},
				LoginType: []database.LoginType{},
			},
		},
		{
			// Quotes keep elements together
			Name:  "QuotedSpecial",
			Query: `search:"user:name"`,
			Expected: database.GetUsersParams{
				Search:    "user:name",
				Status:    []database.UserStatus{},
				RbacRole:  []string{},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "LoginType",
			Query: "login_type:github",
			Expected: database.GetUsersParams{
				Search:    "",
				Status:    []database.UserStatus{},
				RbacRole:  []string{},
				LoginType: []database.LoginType{database.LoginTypeGithub},
			},
		},
		{
			Name:  "MultipleLoginTypesWithSpaces",
			Query: "login_type:github login_type:password",
			Expected: database.GetUsersParams{
				Search:   "",
				Status:   []database.UserStatus{},
				RbacRole: []string{},
				LoginType: []database.LoginType{
					database.LoginTypeGithub,
					database.LoginTypePassword,
				},
			},
		},
		{
			Name:  "MultipleLoginTypesWithCommas",
			Query: "login_type:github,password,none,oidc",
			Expected: database.GetUsersParams{
				Search:   "",
				Status:   []database.UserStatus{},
				RbacRole: []string{},
				LoginType: []database.LoginType{
					database.LoginTypeGithub,
					database.LoginTypePassword,
					database.LoginTypeNone,
					database.LoginTypeOIDC,
				},
			},
		},

		// Name filter tests
		{
			Name:  "NameFilter",
			Query: "name:John",
			Expected: database.GetUsersParams{
				Name:      "john",
				Status:    []database.UserStatus{},
				RbacRole:  []string{},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "NameFilterQuoted",
			Query: `name:"John Doe"`,
			Expected: database.GetUsersParams{
				Name:      "john doe",
				Status:    []database.UserStatus{},
				RbacRole:  []string{},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "NameFilterWithSearch",
			Query: "name:John search:johnd",
			Expected: database.GetUsersParams{
				Search:    "johnd",
				Name:      "john",
				Status:    []database.UserStatus{},
				RbacRole:  []string{},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "UsernameFilter",
			Query: "username:Alice",
			Expected: database.GetUsersParams{
				ExactUsername: "alice",
				Status:        []database.UserStatus{},
				RbacRole:      []string{},
				LoginType:     []database.LoginType{},
			},
		},
		{
			Name:  "EmailFilter",
			Query: "email:Alice@Example.com",
			Expected: database.GetUsersParams{
				ExactEmail: "alice@example.com",
				Status:     []database.UserStatus{},
				RbacRole:   []string{},
				LoginType:  []database.LoginType{},
			},
		},
		{
			Name:  "NameFilterWithOtherParams",
			Query: "name:John status:active role:owner",
			Expected: database.GetUsersParams{
				Name:      "john",
				Status:    []database.UserStatus{database.UserStatusActive},
				RbacRole:  []string{codersdk.RoleOwner},
				LoginType: []database.LoginType{},
			},
		},
		{
			Name:  "IncludeSystem",
			Query: "include_system:true",
			Expected: database.GetUsersParams{
				IncludeSystem: true,
				Status:        []database.UserStatus{},
				RbacRole:      []string{},
				LoginType:     []database.LoginType{},
			},
		},

		// Failures
		{
			Name:                  "ExtraColon",
			Query:                 `search:name:extra`,
			ExpectedErrorContains: "can only contain 1 ':'",
		},
		{
			Name:                  "InvalidStatus",
			Query:                 "status:inActive",
			ExpectedErrorContains: "has invalid values",
		},
		{
			Name:                  "ExtraKeys",
			Query:                 `foo:bar`,
			ExpectedErrorContains: `"foo" is not a valid query param`,
		},
	}

	for _, c := range testCases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			values, errs := searchquery.Users(c.Query)
			if c.ExpectedErrorContains != "" {
				require.True(t, len(errs) > 0, "expect some errors")
				var s strings.Builder
				for _, err := range errs {
					_, _ = s.WriteString(fmt.Sprintf("%s: %s\n", err.Field, err.Detail))
				}
				require.Contains(t, s.String(), c.ExpectedErrorContains)
			} else {
				require.Len(t, errs, 0, "expected no error")
				require.Equal(t, c.Expected, values, "expected values")
			}
		})
	}
}

func TestSearchTemplates(t *testing.T) {
	t.Parallel()
	userID := uuid.New()
	testCases := []struct {
		Name                  string
		Query                 string
		Expected              database.GetTemplatesWithFilterParams
		ExpectedErrorContains string
	}{
		{
			Name:     "Empty",
			Query:    "",
			Expected: database.GetTemplatesWithFilterParams{},
		},
		{
			Name:  "OnlyName",
			Query: "foobar",
			Expected: database.GetTemplatesWithFilterParams{
				FuzzyDisplayName: "foobar",
			},
		},
		{
			Name:  "UseClassicParameterFlowTrue",
			Query: "compatibility_mode:true",
			Expected: database.GetTemplatesWithFilterParams{
				UseClassicParameterFlow: sql.NullBool{Bool: true, Valid: true},
			},
		},
		{
			Name:  "UseClassicParameterFlowFalse",
			Query: "compatibility_mode:false",
			Expected: database.GetTemplatesWithFilterParams{
				UseClassicParameterFlow: sql.NullBool{Bool: false, Valid: true},
			},
		},
		{
			Name:  "UseClassicParameterFlowMissing",
			Query: "",
			Expected: database.GetTemplatesWithFilterParams{
				UseClassicParameterFlow: sql.NullBool{Bool: false, Valid: false},
			},
		},
		{
			Name:  "HasExternalAgent",
			Query: "has_external_agent:true",
			Expected: database.GetTemplatesWithFilterParams{
				HasExternalAgent: sql.NullBool{
					Bool:  true,
					Valid: true,
				},
			},
		},
		{
			Name:  "HasExternalAgentFalse",
			Query: "has_external_agent:false",
			Expected: database.GetTemplatesWithFilterParams{
				HasExternalAgent: sql.NullBool{
					Bool:  false,
					Valid: true,
				},
			},
		},
		{
			Name:  "HasExternalAgentMissing",
			Query: "",
			Expected: database.GetTemplatesWithFilterParams{
				HasExternalAgent: sql.NullBool{
					Bool:  false,
					Valid: false,
				},
			},
		},
		{
			Name:  "AgentsAllowedTrue",
			Query: "agents-allowed:true",
			Expected: database.GetTemplatesWithFilterParams{
				AgentsAllowed: sql.NullBool{Bool: true, Valid: true},
			},
		},
		{
			Name:  "AgentsAllowedFalse",
			Query: "agents-allowed:false",
			Expected: database.GetTemplatesWithFilterParams{
				AgentsAllowed: sql.NullBool{Bool: false, Valid: true},
			},
		},
		{
			Name:  "MyTemplates",
			Query: "author:me",
			Expected: database.GetTemplatesWithFilterParams{
				AuthorUsername: "",
				AuthorID:       userID,
			},
		},
		{
			Name:  "SearchOnDisplayName",
			Query: "test name",
			Expected: database.GetTemplatesWithFilterParams{
				FuzzyDisplayName: "test name",
			},
		},
		{
			Name:  "NameField",
			Query: "name:testname",
			Expected: database.GetTemplatesWithFilterParams{
				FuzzyName: "testname",
			},
		},
		{
			Name:  "QuotedValue",
			Query: `name:"test name"`,
			Expected: database.GetTemplatesWithFilterParams{
				FuzzyName: "test name",
			},
		},
		{
			Name:  "MultipleTerms",
			Query: `foo bar exact_name:"test display name"`,
			Expected: database.GetTemplatesWithFilterParams{
				ExactName:        "test display name",
				FuzzyDisplayName: "foo bar",
			},
		},
		{
			Name:  "FieldAndSpaces",
			Query: "deprecated:false test template",
			Expected: database.GetTemplatesWithFilterParams{
				Deprecated:       sql.NullBool{Bool: false, Valid: true},
				FuzzyDisplayName: "test template",
			},
		},
	}

	for _, c := range testCases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			// Do not use a real database, this is only used for an
			// organization lookup.
			db, _ := dbtestutil.NewDB(t)
			values, errs := searchquery.Templates(context.Background(), db, userID, c.Query)
			if c.ExpectedErrorContains != "" {
				require.True(t, len(errs) > 0, "expect some errors")
				var s strings.Builder
				for _, err := range errs {
					_, _ = s.WriteString(fmt.Sprintf("%s: %s\n", err.Field, err.Detail))
				}
				require.Contains(t, s.String(), c.ExpectedErrorContains)
			} else {
				require.Len(t, errs, 0, "expected no error")
				if c.Expected.IDs == nil {
					// Nil and length 0 are the same
					c.Expected.IDs = []uuid.UUID{}
				}
				require.Equal(t, c.Expected, values, "expected values")
			}
		})
	}
}

func TestSearchChatsFrontendEmitted(t *testing.T) {
	t.Parallel()

	// These query shapes must match the emitters in
	// site/src/pages/AgentsPage/components/ChatsSidebar/dialogs/searchQuery.ts
	// and site/src/api/queries/chats.ts.
	testCases := []struct {
		name  string
		query string
	}{
		{name: "SearchSingleWord", query: `search:"fix"`},
		{name: "SearchMultipleWords", query: `search:"fix auth"`},
		{name: "SearchColon", query: `search:"fix:lint"`},
		{name: "SearchURL", query: `search:"http://example.com"`},
		{name: "SearchUnicode", query: `search:"日本語"`},
		{name: "SearchOperators", query: `search:"fix race OR deadlock -timeout"`},
		{name: "SearchPunctuationOnly", query: `search:"!!!"`},
		{name: "SearchOperatorWord", query: `search:"or"`},
		{name: "HasUnread", query: "has_unread:true"},
		{name: "Archived", query: "archived:true"},
		{name: "HasWorkspace", query: "has_workspace:true"},
		{name: "PRStatuses", query: "pr_status:open,merged"},
		{name: "ChatStatuses", query: "status:error,running"},
		{name: "ChatStatusesPaused", query: "status:waiting,paused"},
		{name: "PRStatusNone", query: "pr_status:none"},
		{name: "DiffURL", query: `diff_url:"https://github.com/coder/coder/pull/1"`},
		{name: "FilterAndSearch", query: `has_unread:true search:"fix auth"`},
		{name: "SidebarDefault", query: "archived:false"},
		{name: "SidebarUnread", query: "archived:false has_unread:true"},
		{name: "SidebarStatus", query: "archived:false status:requires_action,running,interrupting"},
		{name: "SidebarUnreadStatus", query: "archived:false has_unread:true status:requires_action,running,interrupting"},
		{
			name:  "SidebarFiltered",
			query: "archived:false pr_status:draft,closed source:created_by_me,shared_with_me",
		},
		{name: "SidebarNoPR", query: "archived:false pr_status:none"},
		{name: "SidebarHasWorkspace", query: "archived:false has_workspace:true"},
		{name: "SidebarUnreadNoWorkspace", query: "archived:false has_unread:true has_workspace:false"},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			t.Parallel()
			_, errs := searchquery.Chats(testCase.query)
			require.Empty(t, errs)
		})
	}

	rejectedQueries := []string{"pr_status:banana", "has_unread:maybe", "status:working"}
	for _, query := range rejectedQueries {
		t.Run("Rejects"+query, func(t *testing.T) {
			t.Parallel()
			_, errs := searchquery.Chats(query)
			require.NotEmpty(t, errs)
		})
	}
}

func TestSearchChats(t *testing.T) {
	t.Parallel()

	testCases := []struct {
		Name                  string
		Query                 string
		Expected              database.GetChatsParams
		ExpectedErrorContains string
		// When non-zero, asserts the exact number of validation errors.
		ExpectedErrorCount int
	}{
		{
			Name:  "Empty",
			Query: "",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
			},
		},
		{
			Name:  "ArchivedTrue",
			Query: "archived:true",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: true, Valid: true},
				OwnedOnly: true,
			},
		},
		{
			// Documents that uppercase boolean values still parse. The Chats
			// parser intentionally does not pre-lowercase the query because
			// diff_url path segments are case-meaningful, so this guards
			// against regressions if the blanket lowercase is ever re-added.
			Name:  "ArchivedTrueUpperCase",
			Query: "archived:TRUE",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: true, Valid: true},
				OwnedOnly: true,
			},
		},
		{
			Name:  "ArchivedFalse",
			Query: "archived:false",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
			},
		},
		{
			Name:  "HasUnreadTrue",
			Query: "has_unread:true",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				HasUnread: sql.NullBool{Bool: true, Valid: true},
			},
		},
		{
			Name:  "HasUnreadFalse",
			Query: "has_unread:false",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				HasUnread: sql.NullBool{Bool: false, Valid: true},
			},
		},
		{
			Name:                  "HasUnreadInvalid",
			Query:                 "has_unread:bogus",
			ExpectedErrorContains: "has_unread",
		},
		{
			Name:  "HasWorkspaceFalse",
			Query: "has_workspace:false",
			Expected: database.GetChatsParams{
				Archived:     sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:    true,
				HasWorkspace: sql.NullBool{Bool: false, Valid: true},
			},
		},
		{
			Name:  "ChatStatusRunning",
			Query: "status:running",
			Expected: database.GetChatsParams{
				Archived:     sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:    true,
				ChatStatuses: []string{"running"},
			},
		},
		{
			Name:  "ChatStatusMultiple",
			Query: "status:waiting,error",
			Expected: database.GetChatsParams{
				Archived:     sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:    true,
				ChatStatuses: []string{"waiting", "error"},
			},
		},
		{
			Name:  "ChatStatusPaused",
			Query: "status:waiting,paused",
			Expected: database.GetChatsParams{
				Archived:     sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:    true,
				ChatStatuses: []string{"waiting", "paused"},
			},
		},
		{
			Name:                  "ChatStatusInvalid",
			Query:                 "status:working",
			ExpectedErrorContains: "status",
		},
		{
			Name:  "PRStatusDraft",
			Query: "pr_status:draft",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"draft"},
			},
		},
		{
			Name:  "PRStatusOpen",
			Query: "pr_status:open",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"open"},
			},
		},
		{
			Name:  "PRStatusMerged",
			Query: "pr_status:merged",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"merged"},
			},
		},
		{
			Name:  "PRStatusClosed",
			Query: "pr_status:closed",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"closed"},
			},
		},
		{
			Name:  "PRStatusNone",
			Query: "pr_status:none",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"none"},
			},
		},
		{
			Name:  "PRStatusNoneAndOpen",
			Query: "pr_status:none,open",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"none", "open"},
			},
		},
		{
			Name:  "PRStatusMultipleRepeated",
			Query: "pr_status:draft pr_status:merged",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"draft", "merged"},
			},
		},
		{
			Name:  "PRStatusMultipleCSV",
			Query: "pr_status:draft,closed",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"draft", "closed"},
			},
		},
		{
			Name:  "PRStatusValueCaseInsensitive",
			Query: "pr_status:DRAFT",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"draft"},
			},
		},
		{
			Name:                  "PRStatusInvalid",
			Query:                 "pr_status:review",
			ExpectedErrorContains: "pr_status",
		},
		{
			Name:  "PRStatusWithArchived",
			Query: "archived:true pr_status:open",
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: true, Valid: true},
				OwnedOnly:           true,
				PullRequestStatuses: []string{"open"},
			},
		},
		{
			Name:  "SourceCreatedByMe",
			Query: "source:created_by_me",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
			},
		},
		{
			Name:  "SourceSharedWithMe",
			Query: "source:shared_with_me",
			Expected: database.GetChatsParams{
				Archived:   sql.NullBool{Bool: false, Valid: true},
				SharedOnly: true,
			},
		},
		{
			Name:                  "SourceAllInvalid",
			Query:                 "source:all",
			ExpectedErrorContains: "source",
		},
		{
			Name:                  "SourceInvalid",
			Query:                 "source:mine",
			ExpectedErrorContains: "source",
		},
		{
			Name:  "SourceCreatedByMeAndSharedWithMe",
			Query: "source:created_by_me,shared_with_me",
			Expected: database.GetChatsParams{
				Archived:   sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:  true,
				SharedOnly: true,
			},
		},
		{
			Name:  "SourceRepeated",
			Query: "source:created_by_me source:shared_with_me",
			Expected: database.GetChatsParams{
				Archived:   sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:  true,
				SharedOnly: true,
			},
		},
		{
			Name:                  "ExtraParam",
			Query:                 "archived:true invalid:param",
			ExpectedErrorContains: "is not a valid query param",
		},
		{
			Name:                  "ExtraColon",
			Query:                 "archived:true:extra",
			ExpectedErrorContains: "can only contain 1 ':'",
		},
		{
			Name:                  "PrefixColon",
			Query:                 ":archived",
			ExpectedErrorContains: "cannot start or end with ':'",
		},
		{
			Name:                  "SuffixColon",
			Query:                 "archived:",
			ExpectedErrorContains: "cannot start or end with ':'",
		},
		{
			Name:  "DiffURL",
			Query: `diff_url:"https://github.com/coder/coder/pull/123"`,
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				DiffURL: sql.NullString{
					String: "https://github.com/coder/coder/pull/123",
					Valid:  true,
				},
			},
		},
		{
			Name:  "DiffURLPreservesValueCase",
			Query: `diff_url:"https://github.com/Coder/Coder/pull/123"`,
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				DiffURL: sql.NullString{
					String: "https://github.com/Coder/Coder/pull/123",
					Valid:  true,
				},
			},
		},
		{
			Name:  "DiffURLKeyCaseInsensitive",
			Query: `Diff_URL:"https://github.com/coder/coder/pull/1"`,
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				DiffURL: sql.NullString{
					String: "https://github.com/coder/coder/pull/1",
					Valid:  true,
				},
			},
		},
		{
			Name:  "DiffURLWithArchived",
			Query: `archived:true diff_url:"https://gitlab.com/foo/bar/-/merge_requests/9"`,
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: true, Valid: true},
				OwnedOnly: true,
				DiffURL: sql.NullString{
					String: "https://gitlab.com/foo/bar/-/merge_requests/9",
					Valid:  true,
				},
			},
		},
		{
			Name:                  "DiffURLInvalidScheme",
			Query:                 `diff_url:"ftp://example.com/x"`,
			ExpectedErrorContains: "http or https scheme",
		},
		{
			Name:                  "DiffURLMissingHost",
			Query:                 `diff_url:"https:///pull/1"`,
			ExpectedErrorContains: "must include a host",
		},
		{
			Name:                  "DiffURLMalformed",
			Query:                 `diff_url:"http://%41:8080/"`,
			ExpectedErrorContains: "not a valid URL",
		},
		{
			Name:  "TitleSearch",
			Query: `title:"hello world"`,
			Expected: database.GetChatsParams{
				Archived:   sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:  true,
				TitleQuery: "hello world",
			},
		},
		{
			Name:  "TitleSearchWithArchived",
			Query: `title:"my chat" archived:true`,
			Expected: database.GetChatsParams{
				Archived:   sql.NullBool{Bool: true, Valid: true},
				OwnedOnly:  true,
				TitleQuery: "my chat",
			},
		},
		{
			Name:  "TitleSearchSingleWord",
			Query: "title:deploy",
			Expected: database.GetChatsParams{
				Archived:   sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:  true,
				TitleQuery: "deploy",
			},
		},
		{
			Name:  "TitleSearchWithDiffURL",
			Query: `title:deploy diff_url:"https://github.com/coder/coder/pull/456"`,
			Expected: database.GetChatsParams{
				Archived:   sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:  true,
				TitleQuery: "deploy",
				DiffURL:    sql.NullString{String: "https://github.com/coder/coder/pull/456", Valid: true},
			},
		},
		{
			Name:  "PrNumber",
			Query: "pr:42",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				PrNumber:  42,
			},
		},
		{
			Name:                  "PrNumberInvalid",
			Query:                 "pr:abc",
			ExpectedErrorContains: "pr",
		},
		{
			Name:                  "PrNumberZero",
			Query:                 "pr:0",
			ExpectedErrorContains: "pr",
		},
		{
			Name:                  "PrNumberNegative",
			Query:                 "pr:-1",
			ExpectedErrorContains: "pr",
		},
		{
			Name:  "RepoQuery",
			Query: "repo:coder/coder",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				RepoQuery: "coder/coder",
			},
		},
		{
			Name:  "PrTitleQuery",
			Query: `pr_title:"fix auth bug"`,
			Expected: database.GetChatsParams{
				Archived:     sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:    true,
				PrTitleQuery: "fix auth bug",
			},
		},
		{
			Name:  "CombinedPRRepoTitle",
			Query: "pr:99 repo:coder/coder pr_title:deploy",
			Expected: database.GetChatsParams{
				Archived:     sql.NullBool{Bool: false, Valid: true},
				OwnedOnly:    true,
				PrNumber:     99,
				RepoQuery:    "coder/coder",
				PrTitleQuery: "deploy",
			},
		},
		{
			Name:                  "BareTermsRejected",
			Query:                 "some random words",
			ExpectedErrorContains: `unsupported search term: "some random words"`,
		},
		{
			Name:  "Search",
			Query: "search:foo",
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				Search:    "foo",
			},
		},
		{
			Name:  "SearchQuoted",
			Query: `search:"foo bar"`,
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: false, Valid: true},
				OwnedOnly: true,
				Search:    "foo bar",
			},
		},
		{
			Name:  "SearchWithStructuralFilters",
			Query: `repo:coder/coder archived:true search:"foo bar"`,
			Expected: database.GetChatsParams{
				Archived:  sql.NullBool{Bool: true, Valid: true},
				OwnedOnly: true,
				RepoQuery: "coder/coder",
				Search:    "foo bar",
			},
		},
		{
			Name:  "SearchWithAllStructuralFilters",
			Query: `search:foo archived:true repo:coder/coder diff_url:"https://github.com/coder/coder/pull/1" has_unread:true pr_status:open source:created_by_me`,
			Expected: database.GetChatsParams{
				Archived:            sql.NullBool{Bool: true, Valid: true},
				OwnedOnly:           true,
				RepoQuery:           "coder/coder",
				DiffURL:             sql.NullString{String: "https://github.com/coder/coder/pull/1", Valid: true},
				HasUnread:           sql.NullBool{Bool: true, Valid: true},
				PullRequestStatuses: []string{"open"},
				Search:              "foo",
			},
		},
		{
			Name:                  "SearchRepeated",
			Query:                 "search:foo search:bar",
			ExpectedErrorContains: `search: Query param "search" provided more than once`,
			ExpectedErrorCount:    1,
		},
		{
			Name:                  "SearchConflictsWithTitle",
			Query:                 "search:foo title:bar",
			ExpectedErrorContains: `search: "search" cannot be combined with "title"`,
		},
		{
			Name:                  "SearchConflictsWithPrTitle",
			Query:                 "search:foo pr_title:bar",
			ExpectedErrorContains: `search: "search" cannot be combined with "pr_title"`,
		},
		{
			Name:                  "SearchConflictsWithPr",
			Query:                 "search:foo pr:12",
			ExpectedErrorContains: `search: "search" cannot be combined with "pr"`,
		},
		{
			Name:                  "SearchConflictsOrderIndependent",
			Query:                 "title:bar search:foo",
			ExpectedErrorContains: `search: "search" cannot be combined with "title"`,
		},
		{
			Name:                  "SearchConflictsWithMultiple",
			Query:                 "search:foo title:bar pr:12",
			ExpectedErrorContains: `search: "search" cannot be combined with "title", "pr"`,
		},
		{
			// The tokenizer rejects trailing colons before search validation runs.
			Name:                  "SearchBareKey",
			Query:                 "search:",
			ExpectedErrorContains: "cannot start or end with ':'",
		},
		{
			Name:                  "SearchEmptyQuoted",
			Query:                 `search:""`,
			ExpectedErrorContains: `search: Query param "search" is required and cannot be empty`,
			ExpectedErrorCount:    1,
		},
	}

	for _, c := range testCases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()

			values, errs := searchquery.Chats(c.Query)
			if c.ExpectedErrorContains != "" {
				require.True(t, len(errs) > 0, "expect some errors")
				if c.ExpectedErrorCount > 0 {
					require.Len(t, errs, c.ExpectedErrorCount, "expected exact error count")
				}
				var s strings.Builder
				for _, err := range errs {
					_, _ = s.WriteString(fmt.Sprintf("%s: %s\n", err.Field, err.Detail))
				}
				require.Contains(t, s.String(), c.ExpectedErrorContains)
			} else {
				require.Len(t, errs, 0, "expected no error")
				require.Equal(t, c.Expected, values, "expected values")
			}
		})
	}
}

func TestSearchGroups(t *testing.T) {
	t.Parallel()
	testCases := []struct {
		Name                  string
		Query                 string
		Expected              string
		ExpectedErrorContains string
	}{
		{
			Name:     "Empty",
			Query:    "",
			Expected: "",
		},
		{
			Name:     "SingleWord",
			Query:    "alpha",
			Expected: "alpha",
		},
		{
			// Groups support free-text search, so an unquoted multi-word query
			// is joined into a single search value instead of being rejected as
			// a duplicate param.
			Name:     "MultiWord",
			Query:    "front end",
			Expected: "front end",
		},
		{
			Name:     "CaseInsensitive",
			Query:    "AlPhA",
			Expected: "alpha",
		},
		{
			Name:     "MultiWordCaseInsensitive",
			Query:    "Front End",
			Expected: "front end",
		},
		{
			Name:     "TrimsSurroundingSpaces",
			Query:    "   alpha   ",
			Expected: "alpha",
		},
		{
			// Structured key:value queries are not supported for groups; the
			// unrecognized key surfaces as an invalid query param. Rejecting
			// unknown keys leaves room for real key:value filters later.
			Name:                  "StructuredKeyValueRejected",
			Query:                 "name:alpha",
			ExpectedErrorContains: "is not a valid query param",
		},
		{
			// The explicit search key is supported.
			Name:     "SearchKey",
			Query:    "search:alpha",
			Expected: "alpha",
		},
		{
			// A colon-containing name is searchable when quoted via the search
			// key, since group display names may legally contain colons.
			Name:     "QuotedColonValue",
			Query:    `search:"team: frontend"`,
			Expected: "team: frontend",
		},
		{
			// An unquoted colon is treated as a key:value delimiter, so a bare
			// colon term is rejected. Users must quote it (see QuotedColonValue).
			Name:                  "BareColonRejected",
			Query:                 "team: frontend",
			ExpectedErrorContains: "cannot start or end with ':'",
		},
	}

	for _, c := range testCases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()

			search, errs := searchquery.Groups(c.Query)
			if c.ExpectedErrorContains != "" {
				require.True(t, len(errs) > 0, "expect some errors")
				var s strings.Builder
				for _, err := range errs {
					_, _ = s.WriteString(fmt.Sprintf("%s: %s\n", err.Field, err.Detail))
				}
				require.Contains(t, s.String(), c.ExpectedErrorContains)
			} else {
				require.Len(t, errs, 0, "expected no error")
				require.Equal(t, c.Expected, search, "expected search value")
			}
		})
	}
}

func TestAIBridgeSessions(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	page := codersdk.Pagination{Limit: 25}

	filter, errs := searchquery.AIBridgeSessions(context.Background(), db, `provider_name:acme-openai`, page, uuid.Nil, "")
	require.Empty(t, errs)
	require.Equal(t, "acme-openai", filter.ProviderName)

	// organization accepts a name or an ID, like the workspaces and
	// templates search.
	org := dbgen.Organization(t, db, database.Organization{Name: "acme-org"})

	filter, errs = searchquery.AIBridgeSessions(context.Background(), db, `organization:acme-org`, page, uuid.Nil, "")
	require.Empty(t, errs)
	require.Equal(t, org.ID, filter.OrganizationID)

	filter, errs = searchquery.AIBridgeSessions(context.Background(), db, "organization:"+org.ID.String(), page, uuid.Nil, "")
	require.Empty(t, errs)
	require.Equal(t, org.ID, filter.OrganizationID)
}
