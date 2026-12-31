package codersdk

import (
	"context"
	"fmt"
	"net/http"
	"net/url"

	"github.com/google/uuid"
)

// OrganizationMCPEventType is one MCP event type of the Coder MCP server and
// whether an organization records it.
type OrganizationMCPEventType struct {
	Name        string `json:"name"`
	Group       string `json:"group"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
}

// OrganizationMCPEventSettings lists the MCP event types of the Coder MCP
// server and whether an organization records each. An event is recorded only
// when its organization records the type and its owner turned the type on.
// Types start off, including types added later.
type OrganizationMCPEventSettings struct {
	EventTypes []OrganizationMCPEventType `json:"event_types"`
}

// UpdateOrganizationMCPEventSettingsRequest replaces the MCP event types
// that an organization records.
type UpdateOrganizationMCPEventSettingsRequest struct {
	EnabledEventTypes []string `json:"enabled_event_types"`
}

// OrganizationMCPEventPreference is one MCP event type and whether an
// organization member turned it on for their own resources.
type OrganizationMCPEventPreference struct {
	Name        string `json:"name"`
	Group       string `json:"group"`
	Description string `json:"description"`
	// EnabledByOrganization reports whether the organization records the
	// type. The member's choice applies only while it is true.
	EnabledByOrganization bool `json:"enabled_by_organization"`
	// Enabled reports whether the member turned the type on.
	Enabled bool `json:"enabled"`
}

// OrganizationMCPEventPreferences lists an organization member's choices
// about the MCP events recorded for their own resources.
type OrganizationMCPEventPreferences struct {
	EventTypes []OrganizationMCPEventPreference `json:"event_types"`
}

// UpdateOrganizationMCPEventPreferencesRequest is a sparse update of an
// organization member's MCP event choices. It maps an event type to whether
// the member turns it on, and changes only the listed types.
type UpdateOrganizationMCPEventPreferencesRequest struct {
	EventTypes map[string]bool `json:"event_types"`
}

func organizationMCPEventSettingsPath(organizationID uuid.UUID) string {
	return fmt.Sprintf("/api/experimental/organizations/%s/mcp-event-settings", organizationID)
}

func organizationMCPEventPreferencesPath(organizationID uuid.UUID, user string) string {
	return fmt.Sprintf("/api/experimental/organizations/%s/members/%s/mcp-event-preferences", organizationID, url.PathEscape(user))
}

// OrganizationMCPEventSettings returns the MCP event types that an
// organization records.
func (c *ExperimentalClient) OrganizationMCPEventSettings(ctx context.Context, organizationID uuid.UUID) (OrganizationMCPEventSettings, error) {
	res, err := c.Request(ctx, http.MethodGet, organizationMCPEventSettingsPath(organizationID), nil)
	if err != nil {
		return OrganizationMCPEventSettings{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return OrganizationMCPEventSettings{}, ReadBodyAsError(res)
	}
	var settings OrganizationMCPEventSettings
	return settings, ReadBodyAsJSON(res, &settings)
}

// UpdateOrganizationMCPEventSettings replaces the MCP event types that an
// organization records.
func (c *ExperimentalClient) UpdateOrganizationMCPEventSettings(ctx context.Context, organizationID uuid.UUID, req UpdateOrganizationMCPEventSettingsRequest) (OrganizationMCPEventSettings, error) {
	res, err := c.Request(ctx, http.MethodPut, organizationMCPEventSettingsPath(organizationID), req)
	if err != nil {
		return OrganizationMCPEventSettings{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return OrganizationMCPEventSettings{}, ReadBodyAsError(res)
	}
	var settings OrganizationMCPEventSettings
	return settings, ReadBodyAsJSON(res, &settings)
}

// OrganizationMCPEventPreferences returns an organization member's MCP event
// choices.
func (c *ExperimentalClient) OrganizationMCPEventPreferences(ctx context.Context, organizationID uuid.UUID, user string) (OrganizationMCPEventPreferences, error) {
	res, err := c.Request(ctx, http.MethodGet, organizationMCPEventPreferencesPath(organizationID, user), nil)
	if err != nil {
		return OrganizationMCPEventPreferences{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return OrganizationMCPEventPreferences{}, ReadBodyAsError(res)
	}
	var prefs OrganizationMCPEventPreferences
	return prefs, ReadBodyAsJSON(res, &prefs)
}

// UpdateOrganizationMCPEventPreferences applies a sparse update to an
// organization member's MCP event choices.
func (c *ExperimentalClient) UpdateOrganizationMCPEventPreferences(ctx context.Context, organizationID uuid.UUID, user string, req UpdateOrganizationMCPEventPreferencesRequest) (OrganizationMCPEventPreferences, error) {
	res, err := c.Request(ctx, http.MethodPatch, organizationMCPEventPreferencesPath(organizationID, user), req)
	if err != nil {
		return OrganizationMCPEventPreferences{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return OrganizationMCPEventPreferences{}, ReadBodyAsError(res)
	}
	var prefs OrganizationMCPEventPreferences
	return prefs, ReadBodyAsJSON(res, &prefs)
}
