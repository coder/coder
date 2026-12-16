package codersdk

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// MCPEndpoint is the remote MCP HTTP endpoint path.
const MCPEndpoint = "/api/experimental/mcp/http"

// MCPServerOAuth2ConnectURL returns the URL the user should visit to
// start the OAuth2 flow for an MCP server.
//
// Deprecated: Use UserMCPServerOAuth2Connect.
func (c *Client) MCPServerOAuth2ConnectURL(organizationID, id uuid.UUID) string {
	return fmt.Sprintf("%s/api/v2/organizations/%s/mcp-servers/%s/oauth2/connect", c.URL.String(), organizationID, id)
}

type MCPServerOAuth2ConnectResponse struct {
	// URL is the provider's authorization URL. The browser that visits it
	// must hold the cookie set by this response.
	URL string `json:"url"`
}

// UserMCPServerOAuth2Connect starts the OAuth2 flow that connects an MCP
// server for user, who must be the caller or a service account. The callback
// needs the cookie that the response sets, so the flow completes only in the
// HTTP client that sent this request. A browser that is handed the returned
// URL fails at the callback.
func (c *Client) UserMCPServerOAuth2Connect(ctx context.Context, organizationID uuid.UUID, user string, id uuid.UUID) (MCPServerOAuth2ConnectResponse, error) {
	res, err := c.Request(ctx, http.MethodPost, fmt.Sprintf("/api/v2/organizations/%s/members/%s/mcp-servers/%s/oauth2/connect", organizationID, user, id), nil)
	if err != nil {
		return MCPServerOAuth2ConnectResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return MCPServerOAuth2ConnectResponse{}, ReadBodyAsError(res)
	}
	var resp MCPServerOAuth2ConnectResponse
	return resp, ReadBodyAsJSON(res, &resp)
}

// MCPServerOAuth2DisconnectResponse reports whether the removed token
// was also revoked at the OAuth provider.
type MCPServerOAuth2DisconnectResponse struct {
	TokenRevoked         bool   `json:"token_revoked"`
	TokenRevocationError string `json:"token_revocation_error,omitempty"`
}

// MCPServerOAuth2Disconnect removes the user's OAuth2 token for an
// MCP server. Use MCPServerOAuth2DisconnectWithResponse for the
// provider revocation outcome.
func (c *Client) MCPServerOAuth2Disconnect(ctx context.Context, id uuid.UUID) error {
	_, err := c.MCPServerOAuth2DisconnectWithResponse(ctx, id)
	return err
}

// MCPServerOAuth2DisconnectWithResponse removes the user's OAuth2
// token for an MCP server and reports the provider revocation outcome.
func (c *Client) MCPServerOAuth2DisconnectWithResponse(ctx context.Context, id uuid.UUID) (MCPServerOAuth2DisconnectResponse, error) {
	res, err := c.Request(ctx, http.MethodDelete, fmt.Sprintf("/api/v2/mcp/servers/%s/oauth2/disconnect", id), nil)
	if err != nil {
		return MCPServerOAuth2DisconnectResponse{}, err
	}
	defer res.Body.Close()
	// Servers from before provider revocation respond 204 without a body.
	if res.StatusCode == http.StatusNoContent {
		return MCPServerOAuth2DisconnectResponse{}, nil
	}
	if res.StatusCode != http.StatusOK {
		return MCPServerOAuth2DisconnectResponse{}, ReadBodyAsError(res)
	}
	var resp MCPServerOAuth2DisconnectResponse
	return resp, ReadBodyAsJSON(res, &resp)
}

// UserMCPServerOAuth2Disconnect removes user's OAuth2 token for an MCP
// server and reports the provider revocation outcome.
func (c *Client) UserMCPServerOAuth2Disconnect(ctx context.Context, organizationID uuid.UUID, user string, id uuid.UUID) (MCPServerOAuth2DisconnectResponse, error) {
	res, err := c.Request(ctx, http.MethodDelete, fmt.Sprintf("/api/v2/organizations/%s/members/%s/mcp-servers/%s/oauth2/disconnect", organizationID, user, id), nil)
	if err != nil {
		return MCPServerOAuth2DisconnectResponse{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return MCPServerOAuth2DisconnectResponse{}, ReadBodyAsError(res)
	}
	var resp MCPServerOAuth2DisconnectResponse
	return resp, ReadBodyAsJSON(res, &resp)
}

// MCPServerOAuth2ClientRegistration is how Coder gets the OAuth2 client of
// an MCP server config.
type MCPServerOAuth2ClientRegistration string

const (
	// MCPServerOAuth2ClientRegistrationManual means an admin registered the
	// client and entered its credentials and endpoints.
	MCPServerOAuth2ClientRegistrationManual MCPServerOAuth2ClientRegistration = "manual"
	// MCPServerOAuth2ClientRegistrationDynamic means Coder discovers the
	// endpoints and registers a client with RFC 7591 Dynamic Client
	// Registration, or uses an OAuth Client ID Metadata Document when the
	// authorization server offers no registration endpoint.
	MCPServerOAuth2ClientRegistrationDynamic MCPServerOAuth2ClientRegistration = "dynamic"
	// MCPServerOAuth2ClientRegistrationMetadataDocument means Coder
	// discovers the endpoints and identifies itself with an OAuth Client
	// ID Metadata Document that it serves at the client ID URL, also when
	// the authorization server offers registration. It needs a public
	// https access URL and an authorization server that advertises
	// client_id_metadata_document_supported.
	MCPServerOAuth2ClientRegistrationMetadataDocument MCPServerOAuth2ClientRegistration = "metadata_document"
)

// MCPServerConfig represents an admin-configured MCP server.
type MCPServerConfig struct {
	ID             uuid.UUID `json:"id" format:"uuid"`
	OrganizationID uuid.UUID `json:"organization_id" format:"uuid"`
	DisplayName    string    `json:"display_name"`
	Slug           string    `json:"slug"`
	Description    string    `json:"description"`
	IconURL        string    `json:"icon_url"`

	Transport string `json:"transport"` // "streamable_http" or "sse"
	URL       string `json:"url"`

	AuthType string `json:"auth_type"` // "none", "oauth2", "api_key", "custom_headers", "user_oidc"

	// OAuth2 fields (only populated for admins).
	OAuth2ClientID      string `json:"oauth2_client_id,omitempty"`
	HasOAuth2Secret     bool   `json:"has_oauth2_secret"`
	OAuth2AuthURL       string `json:"oauth2_auth_url,omitempty"`
	OAuth2TokenURL      string `json:"oauth2_token_url,omitempty"`
	OAuth2RevocationURL string `json:"oauth2_revocation_url,omitempty"`
	OAuth2Resource      string `json:"oauth2_resource,omitempty"`
	OAuth2Scopes        string `json:"oauth2_scopes,omitempty"`

	OAuth2ClientRegistration MCPServerOAuth2ClientRegistration `json:"oauth2_client_registration,omitempty"`

	// API key fields (only populated for admins).
	APIKeyHeader string `json:"api_key_header,omitempty"`
	HasAPIKey    bool   `json:"has_api_key"`

	HasCustomHeaders bool `json:"has_custom_headers"`

	// Tool governance.
	ToolAllowList []string `json:"tool_allow_list"`
	ToolDenyList  []string `json:"tool_deny_list"`

	// The availability policy set by admin.
	Availability string `json:"availability"` // "force_on", "default_on", "default_off"

	Enabled         bool `json:"enabled"`
	ModelIntent     bool `json:"model_intent"`
	AllowInPlanMode bool `json:"allow_in_plan_mode"`

	// Forwards the same Coder identity headers we send to LLM providers
	// (X-Coder-Owner-Id, X-Coder-Chat-Id, and the optional X-Coder-Subchat-Id and
	// X-Coder-Workspace-Id) to this MCP server on every request. Off by default to
	// avoid leaking chat identity to third-party servers.
	ForwardCoderHeaders bool      `json:"forward_coder_headers"`
	HasSigningSecret    bool      `json:"has_signing_secret"`
	CreatedAt           time.Time `json:"created_at" format:"date-time"`
	UpdatedAt           time.Time `json:"updated_at" format:"date-time"`

	// Per-user state (populated for non-admin requests).
	AuthConnected bool `json:"auth_connected"`
}

// MCPServerConfigRole is a role a user or group holds in an MCP server
// config's access control list.
type MCPServerConfigRole string

const (
	MCPServerConfigRoleRead MCPServerConfigRole = "read"
	// MCPServerConfigRoleDeleted removes the principal's ACL entry when
	// used in an update request.
	MCPServerConfigRoleDeleted MCPServerConfigRole = ""
)

// MCPServerConfigACL is the resolved access control list of an MCP server
// config.
type MCPServerConfigACL struct {
	Users  []MCPServerConfigUser  `json:"users"`
	Groups []MCPServerConfigGroup `json:"groups"`
}

// MCPServerConfigUser is a user entry in an MCP server config ACL.
type MCPServerConfigUser struct {
	MinimalUser
	Role MCPServerConfigRole `json:"role" enums:"read"`
}

// MCPServerConfigGroup is a group entry in an MCP server config ACL.
type MCPServerConfigGroup struct {
	Group
	Role MCPServerConfigRole `json:"role" enums:"read"`
}

// UpdateMCPServerConfigACLRequest is a sparse update of an MCP server
// config ACL: only the listed principals change, and
// MCPServerConfigRoleDeleted removes an entry.
type UpdateMCPServerConfigACLRequest struct {
	UserRoles  map[string]MCPServerConfigRole `json:"user_roles,omitempty"`
	GroupRoles map[string]MCPServerConfigRole `json:"group_roles,omitempty"`
}

// CreateMCPServerConfigRequest is the request to create a new MCP server config.
type CreateMCPServerConfigRequest struct {
	DisplayName string `json:"display_name" validate:"required"`
	Slug        string `json:"slug" validate:"required"`
	Description string `json:"description"`
	IconURL     string `json:"icon_url"`

	Transport string `json:"transport" validate:"required,oneof=streamable_http sse"`
	URL       string `json:"url" validate:"required,url"`

	AuthType           string `json:"auth_type" validate:"required,oneof=none oauth2 api_key custom_headers user_oidc"`
	OAuth2ClientID     string `json:"oauth2_client_id,omitempty"`
	OAuth2ClientSecret string `json:"oauth2_client_secret,omitempty"`
	OAuth2AuthURL      string `json:"oauth2_auth_url,omitempty" validate:"omitempty,url"`
	OAuth2TokenURL     string `json:"oauth2_token_url,omitempty" validate:"omitempty,url"`
	// The provider's RFC 7009 revocation endpoint. Auto-populated by OAuth2
	// discovery when omitted.
	OAuth2RevocationURL string `json:"oauth2_revocation_url,omitempty" validate:"omitempty,url"`
	// The RFC 8707 resource indicator sent on OAuth2 requests when set.
	// Auto-discovery fills it if empty.
	OAuth2Resource string            `json:"oauth2_resource,omitempty"`
	OAuth2Scopes   string            `json:"oauth2_scopes,omitempty"`
	APIKeyHeader   string            `json:"api_key_header,omitempty"`
	APIKeyValue    string            `json:"api_key_value,omitempty"`
	CustomHeaders  map[string]string `json:"custom_headers,omitempty"`
	// OAuth2ClientRegistration selects how Coder gets the OAuth2 client.
	// "manual" requires the client ID, auth URL, and token URL; the other
	// methods require all client fields empty. When empty, Coder uses
	// "dynamic" if those three fields are empty, and "manual" otherwise.
	OAuth2ClientRegistration MCPServerOAuth2ClientRegistration `json:"oauth2_client_registration,omitempty" validate:"omitempty,oneof=manual dynamic metadata_document"`

	ToolAllowList []string `json:"tool_allow_list,omitempty"`
	ToolDenyList  []string `json:"tool_deny_list,omitempty"`

	Availability    string `json:"availability" validate:"required,oneof=force_on default_on default_off"`
	Enabled         bool   `json:"enabled"`
	ModelIntent     bool   `json:"model_intent"`
	AllowInPlanMode bool   `json:"allow_in_plan_mode"`

	// When true, forwards Coder identity headers on every outgoing MCP request.
	// See MCPServerConfig.
	ForwardCoderHeaders bool `json:"forward_coder_headers"`
	// Signs forwarded identity headers and request bodies. Configure the same
	// secret on the MCP server. It is never returned.
	SigningSecret string `json:"signing_secret,omitempty"`
}

// UpdateMCPServerConfigRequest is the request to update an MCP server config.
type UpdateMCPServerConfigRequest struct {
	DisplayName *string `json:"display_name,omitempty"`
	Slug        *string `json:"slug,omitempty"`
	Description *string `json:"description,omitempty"`
	IconURL     *string `json:"icon_url,omitempty"`

	Transport *string `json:"transport,omitempty" validate:"omitempty,oneof=streamable_http sse"`
	URL       *string `json:"url,omitempty" validate:"omitempty,url"`

	AuthType           *string `json:"auth_type,omitempty" validate:"omitempty,oneof=none oauth2 api_key custom_headers user_oidc"`
	OAuth2ClientID     *string `json:"oauth2_client_id,omitempty"`
	OAuth2ClientSecret *string `json:"oauth2_client_secret,omitempty"`
	OAuth2AuthURL      *string `json:"oauth2_auth_url,omitempty" validate:"omitempty,url"`
	OAuth2TokenURL     *string `json:"oauth2_token_url,omitempty" validate:"omitempty,url"`
	// Validated in the handler because a validate tag would reject the pointer to
	// "" that clears it.
	OAuth2RevocationURL *string `json:"oauth2_revocation_url,omitempty"`
	// The RFC 8707 resource indicator. Omit it to keep the stored value. Send ""
	// to clear it.
	OAuth2Resource *string            `json:"oauth2_resource,omitempty"`
	OAuth2Scopes   *string            `json:"oauth2_scopes,omitempty"`
	APIKeyHeader   *string            `json:"api_key_header,omitempty"`
	APIKeyValue    *string            `json:"api_key_value,omitempty"`
	CustomHeaders  *map[string]string `json:"custom_headers,omitempty"`
	// OAuth2ClientRegistration changes how Coder gets the OAuth2 client.
	// When omitted, the stored value stays, except that "manual" with no
	// client ID, auth URL, and token URL becomes "dynamic". A change to
	// "dynamic" or "metadata_document", or a new URL for such a config,
	// gets a new client and deletes the stored user tokens, unless the
	// new client ID is the same as the old one. Such a config
	// ignores empty and unchanged client fields and rejects other values
	// unless the request also sets "manual".
	OAuth2ClientRegistration *MCPServerOAuth2ClientRegistration `json:"oauth2_client_registration,omitempty" validate:"omitempty,oneof=manual dynamic metadata_document"`

	ToolAllowList *[]string `json:"tool_allow_list,omitempty"`
	ToolDenyList  *[]string `json:"tool_deny_list,omitempty"`

	Availability    *string `json:"availability,omitempty" validate:"omitempty,oneof=force_on default_on default_off"`
	Enabled         *bool   `json:"enabled,omitempty"`
	ModelIntent     *bool   `json:"model_intent,omitempty"`
	AllowInPlanMode *bool   `json:"allow_in_plan_mode,omitempty"`

	// When set, updates whether Coder identity headers are forwarded on every
	// outgoing MCP request.
	ForwardCoderHeaders *bool `json:"forward_coder_headers,omitempty"`
	// Replaces the shared signing key. Omit to preserve it. An empty string clears
	// it. It is never returned.
	SigningSecret *string `json:"signing_secret,omitempty"`
}

func (c *Client) MCPServerConfigs(ctx context.Context, organizationID uuid.UUID) ([]MCPServerConfig, error) {
	res, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/organizations/%s/mcp-servers", organizationID), nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, ReadBodyAsError(res)
	}
	var configs []MCPServerConfig
	return configs, ReadBodyAsJSON(res, &configs)
}

func (c *Client) MCPServerConfigByID(ctx context.Context, organizationID, id uuid.UUID) (MCPServerConfig, error) {
	res, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/organizations/%s/mcp-servers/%s", organizationID, id), nil)
	if err != nil {
		return MCPServerConfig{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return MCPServerConfig{}, ReadBodyAsError(res)
	}
	var config MCPServerConfig
	return config, ReadBodyAsJSON(res, &config)
}

// MCPServerConfigACL returns the resolved ACL of an MCP server config.
func (c *Client) MCPServerConfigACL(ctx context.Context, organizationID, id uuid.UUID) (MCPServerConfigACL, error) {
	res, err := c.Request(ctx, http.MethodGet, fmt.Sprintf("/api/v2/organizations/%s/mcp-servers/%s/acl", organizationID, id), nil)
	if err != nil {
		return MCPServerConfigACL{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return MCPServerConfigACL{}, ReadBodyAsError(res)
	}
	var acl MCPServerConfigACL
	return acl, ReadBodyAsJSON(res, &acl)
}

// MCPServerConfigACLAvailable returns available users and groups that can be
// assigned to an MCP server config ACL.
func (c *Client) MCPServerConfigACLAvailable(ctx context.Context, organizationID, id uuid.UUID, req UsersRequest) (ACLAvailable, error) {
	res, err := c.Request(ctx, http.MethodGet,
		fmt.Sprintf("/api/v2/organizations/%s/mcp-servers/%s/acl/available", organizationID, id),
		nil,
		req.Pagination.asRequestOption(),
		req.asRequestOption(),
	)
	if err != nil {
		return ACLAvailable{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return ACLAvailable{}, ReadBodyAsError(res)
	}
	var available ACLAvailable
	return available, ReadBodyAsJSON(res, &available)
}

// UpdateMCPServerConfigACL applies a sparse ACL update to an MCP server
// config.
func (c *Client) UpdateMCPServerConfigACL(ctx context.Context, organizationID, id uuid.UUID, req UpdateMCPServerConfigACLRequest) error {
	res, err := c.Request(ctx, http.MethodPatch, fmt.Sprintf("/api/v2/organizations/%s/mcp-servers/%s/acl", organizationID, id), req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return ReadBodyAsError(res)
	}
	return nil
}

func (c *Client) CreateMCPServerConfig(ctx context.Context, organizationID uuid.UUID, req CreateMCPServerConfigRequest) (MCPServerConfig, error) {
	res, err := c.Request(ctx, http.MethodPost, fmt.Sprintf("/api/v2/organizations/%s/mcp-servers", organizationID), req)
	if err != nil {
		return MCPServerConfig{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusCreated {
		return MCPServerConfig{}, ReadBodyAsError(res)
	}
	var config MCPServerConfig
	return config, ReadBodyAsJSON(res, &config)
}

func (c *Client) UpdateMCPServerConfig(ctx context.Context, organizationID, id uuid.UUID, req UpdateMCPServerConfigRequest) (MCPServerConfig, error) {
	res, err := c.Request(ctx, http.MethodPatch, fmt.Sprintf("/api/v2/organizations/%s/mcp-servers/%s", organizationID, id), req)
	if err != nil {
		return MCPServerConfig{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return MCPServerConfig{}, ReadBodyAsError(res)
	}
	var config MCPServerConfig
	return config, ReadBodyAsJSON(res, &config)
}

func (c *Client) DeleteMCPServerConfig(ctx context.Context, organizationID, id uuid.UUID) error {
	res, err := c.Request(ctx, http.MethodDelete, fmt.Sprintf("/api/v2/organizations/%s/mcp-servers/%s", organizationID, id), nil)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return ReadBodyAsError(res)
	}
	return nil
}
