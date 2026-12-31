package coderd_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/audit"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/mcp"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
)

func mcpEventsDeploymentValues(t *testing.T) *codersdk.DeploymentValues {
	return coderdtest.DeploymentValues(t, func(dv *codersdk.DeploymentValues) {
		dv.Experiments = []string{string(codersdk.ExperimentMCPServerProducerEvents)}
	})
}

func TestOrganizationMCPEventSettings(t *testing.T) {
	t.Parallel()

	auditor := audit.NewMockWithDiffFn(func(old, newVal any) audit.Map {
		oldOrg, oldOK := old.(database.Organization)
		newOrg, newOK := newVal.(database.Organization)
		if !oldOK || !newOK {
			return audit.Map{}
		}
		return audit.Map{"mcp_event_types": {Old: oldOrg.MCPEventTypes, New: newOrg.MCPEventTypes}}
	})
	ownerClient := coderdtest.New(t, &coderdtest.Options{Auditor: auditor, DeploymentValues: mcpEventsDeploymentValues(t)})
	firstUser := coderdtest.CreateFirstUser(t, ownerClient)
	orgID := firstUser.OrganizationID
	memberRawClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, orgID)
	member := codersdk.NewExperimentalClient(memberRawClient)
	adminRawClient, _ := coderdtest.CreateAnotherUser(t, ownerClient, orgID, rbac.ScopedRoleOrgAdmin(orgID))
	admin := codersdk.NewExperimentalClient(adminRawClient)
	ctx := testutil.Context(t, testutil.WaitMedium)

	// Every type starts off, and members can read the settings.
	settings, err := member.OrganizationMCPEventSettings(ctx, orgID)
	require.NoError(t, err)
	require.Equal(t, []codersdk.OrganizationMCPEventType{
		{Name: mcp.EventWorkspaceBuildCompleted, Group: mcp.EventGroupWorkspaces, Description: mcp.EventCatalog[0].Description},
		{Name: mcp.EventChatStatusChanged, Group: mcp.EventGroupChats, Description: mcp.EventCatalog[1].Description},
	}, settings.EventTypes)

	_, err = member.UpdateOrganizationMCPEventSettings(ctx, orgID, codersdk.UpdateOrganizationMCPEventSettingsRequest{
		EnabledEventTypes: []string{mcp.EventChatStatusChanged},
	})
	requireSDKErrorStatus(t, err, http.StatusForbidden)

	_, err = admin.UpdateOrganizationMCPEventSettings(ctx, orgID, codersdk.UpdateOrganizationMCPEventSettingsRequest{
		EnabledEventTypes: []string{mcp.EventChatStatusChanged, "workspace.deleted"},
	})
	sdkErr := requireSDKErrorStatus(t, err, http.StatusBadRequest)
	require.Len(t, sdkErr.Validations, 1)
	require.Equal(t, "enabled_event_types", sdkErr.Validations[0].Field)

	auditor.ResetLogs()
	settings, err = admin.UpdateOrganizationMCPEventSettings(ctx, orgID, codersdk.UpdateOrganizationMCPEventSettingsRequest{
		EnabledEventTypes: []string{mcp.EventChatStatusChanged, mcp.EventChatStatusChanged},
	})
	require.NoError(t, err)
	require.False(t, settings.EventTypes[0].Enabled)
	require.True(t, settings.EventTypes[1].Enabled)
	settings, err = member.OrganizationMCPEventSettings(ctx, orgID)
	require.NoError(t, err)
	require.True(t, settings.EventTypes[1].Enabled)

	logs := auditor.AuditLogs()
	require.Len(t, logs, 1)
	assert.Equal(t, database.AuditActionWrite, logs[0].Action)
	assert.Equal(t, database.ResourceTypeOrganization, logs[0].ResourceType)
	assert.Equal(t, orgID, logs[0].ResourceID)
	var diff map[string]codersdk.AuditDiffField
	require.NoError(t, json.Unmarshal(logs[0].Diff, &diff))
	assert.Equal(t, []any{}, diff["mcp_event_types"].Old)
	assert.Equal(t, []any{mcp.EventChatStatusChanged}, diff["mcp_event_types"].New)
}

func TestOrganizationMCPEventPreferences(t *testing.T) {
	t.Parallel()

	ownerRawClient := coderdtest.New(t, &coderdtest.Options{DeploymentValues: mcpEventsDeploymentValues(t)})
	firstUser := coderdtest.CreateFirstUser(t, ownerRawClient)
	orgID := firstUser.OrganizationID
	owner := codersdk.NewExperimentalClient(ownerRawClient)
	memberRawClient, _ := coderdtest.CreateAnotherUser(t, ownerRawClient, orgID)
	member := codersdk.NewExperimentalClient(memberRawClient)
	_, otherUser := coderdtest.CreateAnotherUser(t, ownerRawClient, orgID)
	ctx := testutil.Context(t, testutil.WaitMedium)
	chatOn := codersdk.UpdateOrganizationMCPEventPreferencesRequest{EventTypes: map[string]bool{mcp.EventChatStatusChanged: true}}
	recordChats := func(on bool) {
		t.Helper()
		types := []string{}
		if on {
			types = append(types, mcp.EventChatStatusChanged)
		}
		_, err := owner.UpdateOrganizationMCPEventSettings(ctx, orgID, codersdk.UpdateOrganizationMCPEventSettingsRequest{EnabledEventTypes: types})
		require.NoError(t, err)
	}
	chatPreference := func(prefs codersdk.OrganizationMCPEventPreferences) codersdk.OrganizationMCPEventPreference {
		t.Helper()
		require.Len(t, prefs.EventTypes, len(mcp.EventCatalog))
		require.Equal(t, mcp.EventChatStatusChanged, prefs.EventTypes[1].Name)
		return prefs.EventTypes[1]
	}

	prefs, err := member.OrganizationMCPEventPreferences(ctx, orgID, codersdk.Me)
	require.NoError(t, err)
	for _, pref := range prefs.EventTypes {
		require.False(t, pref.Enabled, pref.Name)
		require.False(t, pref.EnabledByOrganization, pref.Name)
	}

	// Members cannot see or change another member's choices.
	_, err = member.OrganizationMCPEventPreferences(ctx, orgID, otherUser.ID.String())
	requireSDKErrorStatus(t, err, http.StatusNotFound)
	_, err = member.UpdateOrganizationMCPEventPreferences(ctx, orgID, otherUser.ID.String(), chatOn)
	requireSDKErrorStatus(t, err, http.StatusNotFound)

	_, err = member.UpdateOrganizationMCPEventPreferences(ctx, orgID, codersdk.Me, codersdk.UpdateOrganizationMCPEventPreferencesRequest{})
	requireSDKErrorStatus(t, err, http.StatusBadRequest)
	_, err = member.UpdateOrganizationMCPEventPreferences(ctx, orgID, codersdk.Me, codersdk.UpdateOrganizationMCPEventPreferencesRequest{
		EventTypes: map[string]bool{"workspace.deleted": true, mcp.EventChatStatusChanged: true},
	})
	sdkErr := requireSDKErrorStatus(t, err, http.StatusBadRequest)
	require.Len(t, sdkErr.Validations, 1)
	require.Equal(t, "event_types.workspace.deleted", sdkErr.Validations[0].Field)

	// A type that the organization does not record cannot be turned on.
	_, err = member.UpdateOrganizationMCPEventPreferences(ctx, orgID, codersdk.Me, chatOn)
	requireSDKErrorStatus(t, err, http.StatusForbidden)

	recordChats(true)
	prefs, err = member.UpdateOrganizationMCPEventPreferences(ctx, orgID, codersdk.Me, chatOn)
	require.NoError(t, err)
	require.Equal(t, codersdk.OrganizationMCPEventPreference{
		Name:                  mcp.EventChatStatusChanged,
		Group:                 mcp.EventGroupChats,
		Description:           mcp.EventCatalog[1].Description,
		EnabledByOrganization: true,
		Enabled:               true,
	}, chatPreference(prefs))

	// The choice is kept while the organization has the type off, and it
	// can still be turned off.
	recordChats(false)
	prefs, err = member.OrganizationMCPEventPreferences(ctx, orgID, codersdk.Me)
	require.NoError(t, err)
	pref := chatPreference(prefs)
	require.True(t, pref.Enabled)
	require.False(t, pref.EnabledByOrganization)
	prefs, err = member.UpdateOrganizationMCPEventPreferences(ctx, orgID, codersdk.Me, codersdk.UpdateOrganizationMCPEventPreferencesRequest{
		EventTypes: map[string]bool{mcp.EventChatStatusChanged: false},
	})
	require.NoError(t, err)
	require.False(t, chatPreference(prefs).Enabled)
}

func TestOrganizationMCPEventSettingsExperimentOff(t *testing.T) {
	t.Parallel()

	ownerClient := coderdtest.New(t, nil)
	firstUser := coderdtest.CreateFirstUser(t, ownerClient)
	client := codersdk.NewExperimentalClient(ownerClient)
	ctx := testutil.Context(t, testutil.WaitMedium)

	_, err := client.OrganizationMCPEventSettings(ctx, firstUser.OrganizationID)
	requireSDKErrorStatus(t, err, http.StatusForbidden)
	_, err = client.OrganizationMCPEventPreferences(ctx, firstUser.OrganizationID, codersdk.Me)
	requireSDKErrorStatus(t, err, http.StatusForbidden)
}
