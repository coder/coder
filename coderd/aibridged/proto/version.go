package proto

import "github.com/coder/coder/v2/apiversion"

// Version history:
//
// API v1.0:
//   - Initial version. Serves the Recorder, MCPConfigurator, and Authorizer
//     services to embedded and standalone AI Gateway daemons.
//
// API v1.1:
//   - Adds the ProviderConfigurator service with the GetAIProviders unary RPC,
//     letting embedded and standalone gateways fetch provider configuration
//     over DRPC instead of reading the database directly.
//
// API v1.2:
//   - Adds the ProviderConfigurator.WatchAIProviders streaming RPC, pushing a
//     change signal to gateways so a running standalone gateway refetches its
//     provider set when the provider configuration changes.
//
// API v1.3:
//   - Adds workspace_id to RecordInterceptionRequest and IsAuthorizedResponse.
//   - Adds provider_model to RecordTokenUsageRequest.
//   - Adds the authenticated user's email to IsAuthorizedResponse.
//
// API v1.4:
//   - Adds organization_id to IsAuthorizedResponse.
//
// API v1.5:
//   - Adds organization_id and organization_source to RecordInterceptionRequest.
//
// API v1.6:
//   - Adds organization_source to IsAuthorizedResponse.
//   - Adds organization_id to IsBudgetExceededRequest.
//   - Adds delegated_organization_id to IsAuthorizedRequest.
//
// API v1.7:
//   - Adds the ProviderConfigurator.WatchAIProviderTests streaming RPC and the
//     ReportAIProviderTestResult unary RPC, letting coderd ask a gateway to
//     test a provider connection.
const (
	CurrentMajor = 1
	CurrentMinor = 7
)

// VersionQueryParam is the URL query parameter the standalone AI Gateway
// uses to advertise its aibridged API version when dialing coderd's serve
// endpoint, and that coderd reads to negotiate compatibility.
const VersionQueryParam = "version"

// CurrentVersion is the current aibridged API version.
// Breaking changes to the aibridged API **MUST** increment CurrentMajor above.
// Non-breaking changes to the aibridged API **MUST** increment CurrentMinor
// above.
var CurrentVersion = apiversion.New(CurrentMajor, CurrentMinor)
