package rbac

import (
	"maps"
	"sort"
	"strings"

	"github.com/coder/coder/v2/coderd/util/slice"
)

// externalLowLevel is the curated set of low-level scope names exposed to users.
// Any valid resource:action pair not in this set is considered internal-only
// and must not be user-requestable. Move removed entries to retiredScopes.
var externalLowLevel = map[ScopeName]struct{}{
	// Workspaces
	"workspace:read":                {},
	"workspace:create":              {},
	"workspace:update":              {},
	"workspace:delete":              {},
	"workspace:ssh":                 {},
	"workspace:start":               {},
	"workspace:stop":                {},
	"workspace:application_connect": {},
	"workspace:*":                   {},

	// Templates
	"template:read":   {},
	"template:create": {},
	"template:update": {},
	"template:delete": {},
	"template:use":    {},
	"template:*":      {},

	// API keys (self-management)
	"api_key:read":   {},
	"api_key:create": {},
	"api_key:update": {},
	"api_key:delete": {},
	"api_key:*":      {},

	// Chats
	"chat:read":   {},
	"chat:create": {},
	"chat:update": {},
	"chat:delete": {},
	"chat:share":  {},
	"chat:*":      {},

	// Chat model configs
	"chat_model_config:read":   {},
	"chat_model_config:create": {},
	"chat_model_config:update": {},
	"chat_model_config:delete": {},
	"chat_model_config:share":  {},
	"chat_model_config:*":      {},

	// AI providers
	"ai_provider:read":        {},
	"ai_provider:create":      {},
	"ai_provider:update":      {},
	"ai_provider:delete":      {},
	"ai_provider:read_secret": {},
	"ai_provider:*":           {},

	"ai_model_config:read":   {},
	"ai_model_config:create": {},
	"ai_model_config:update": {},
	"ai_model_config:delete": {},
	"ai_model_config:*":      {},

	// MCP server configs
	"mcp_server_config:read":   {},
	"mcp_server_config:create": {},
	"mcp_server_config:update": {},
	"mcp_server_config:delete": {},
	"mcp_server_config:share":  {},
	"mcp_server_config:*":      {},

	// Deployment config
	"deployment_config:read":   {},
	"deployment_config:update": {},
	"deployment_config:*":      {},

	// Files
	"file:read":   {},
	"file:create": {},
	"file:*":      {},

	// Inbox notifications. No wildcard: it would grant create, which stays internal.
	"inbox_notification:read":   {},
	"inbox_notification:update": {},

	// Users
	"user:read":            {},
	"user:read_personal":   {},
	"user:update_personal": {},
	"user:*":               {},

	// User secrets
	"user_secret:read":   {},
	"user_secret:create": {},
	"user_secret:update": {},
	"user_secret:delete": {},
	"user_secret:*":      {},

	// User skills
	"user_skill:read":   {},
	"user_skill:create": {},
	"user_skill:update": {},
	"user_skill:delete": {},
	"user_skill:*":      {},

	// Organization skills
	"organization_skill:read":   {},
	"organization_skill:create": {},
	"organization_skill:update": {},
	"organization_skill:delete": {},
	"organization_skill:share":  {},
	"organization_skill:*":      {},

	// Organizations
	"organization:read":   {},
	"organization:update": {},
	"organization:delete": {},
	"organization:*":      {},

	// Organization members
	"organization_member:read": {},

	// Groups
	"group:read":   {},
	"group:create": {},
	"group:update": {},
	"group:delete": {},
	"group:*":      {},

	// Group members
	"group_member:read": {},

	// Assignable roles
	"assign_role:read": {},
}

// Public composite coder:* scopes exposed to users.
var externalComposite = map[ScopeName]struct{}{
	"coder:workspaces.create":   {},
	"coder:workspaces.operate":  {},
	"coder:workspaces.delete":   {},
	"coder:workspaces.access":   {},
	"coder:templates.build":     {},
	"coder:templates.author":    {},
	"coder:apikeys.manage_self": {},
}

// scopeAliases maps the spellings accepted for backward compatibility onto the
// names the api_key_scope enum stores. IsExternalScope accepts every key and
// CanonicalScopeName rewrites it to its value, so the two agree by reading one
// table rather than by keeping two switches in step. Drift between them is
// worse in one direction than the other: a name accepted as public but not
// rewritten is declared requestable and then fails to expand on every request
// naming it.
var scopeAliases = map[ScopeName]ScopeName{
	"all":                 ScopeAll,
	"application_connect": ScopeApplicationConnect,
}

// retiredScopes preserves compatibility with clients that still request removed
// scopes alongside supported scopes.
var retiredScopes = map[ScopeName]struct{}{
	"task:create": {},
	"task:read":   {},
	"task:update": {},
	"task:delete": {},
	"task:*":      {},
}

// IsRetiredScope reports whether name was removed from the external catalog.
func IsRetiredScope(name ScopeName) bool {
	_, ok := retiredScopes[name]
	return ok
}

// IsExternalScope returns true if the scope is public: the `all` and
// `application_connect` aliases, the canonical `coder:all` and
// `coder:application_connect`, a curated low-level resource:action scope, or a
// curated composite `coder:*` scope.
func IsExternalScope(name ScopeName) bool {
	if _, ok := scopeAliases[name]; ok {
		return true
	}
	switch name {
	case ScopeAll, ScopeApplicationConnect:
		return true
	}
	if _, ok := externalLowLevel[name]; ok {
		return true
	}
	if _, ok := externalComposite[name]; ok {
		return true
	}

	return false
}

// ScopeAliases returns the backward-compatibility aliases and their canonical
// scope names. The returned map is a copy and may be modified by the caller.
func ScopeAliases() map[ScopeName]ScopeName {
	return maps.Clone(scopeAliases)
}

// CanonicalScopeName maps the backward-compatibility aliases IsExternalScope
// accepts onto the names the api_key_scope enum stores. Any other name is
// returned unchanged.
//
// IsExternalScope answers whether a name may be requested; it does not answer
// how that name is spelled once persisted. The aliases `all` and
// `application_connect` are accepted but are not enum members, so a caller
// that stores what it validated must canonicalize in between.
func CanonicalScopeName(name ScopeName) ScopeName {
	if canonical, ok := scopeAliases[name]; ok {
		return canonical
	}
	return name
}

// CanonicalScopeList rewrites a space-separated scope list into its canonical
// spelling and drops duplicates, keeping first-seen order. Not every stored
// allowlist is canonical, so readers call this to get one display form.
// Unknown names are kept: this shows what is configured, not what is grantable.
//
// A list with no names is returned as given. An empty allowlist means
// unrestricted, but a whitespace-only one is configured and grants nothing,
// so collapsing it to "" would report the opposite of how it authorizes.
func CanonicalScopeList(raw string) string {
	names := strings.Fields(raw)
	if len(names) == 0 {
		return raw
	}
	canonical := make([]string, 0, len(names))
	for _, name := range names {
		canonical = append(canonical, string(CanonicalScopeName(ScopeName(name))))
	}
	return strings.Join(slice.Unique(canonical), " ")
}

// ExternalScopeNames returns a sorted list of all public scopes: the canonical
// `coder:all` and `coder:application_connect` spellings, the curated low-level
// resource:action names, and the curated composite coder:* scopes.
//
// This is the set IsExternalScope accepts, minus the bare `all` and
// `application_connect` aliases. Every name here is canonical, so match a
// client-supplied name through CanonicalScopeName or an alias reads as unknown.
func ExternalScopeNames() []string {
	names := make([]string, 0, len(externalLowLevel)+len(externalComposite)+2)
	names = append(names, string(ScopeAll))
	names = append(names, string(ScopeApplicationConnect))

	// curated low-level names, unfiltered: IsExternalScope accepts every key
	// here, so filtering would hide an unparsable entry instead of failing on it.
	for name := range externalLowLevel {
		names = append(names, string(name))
	}

	// curated composite names
	for name := range externalComposite {
		names = append(names, string(name))
	}

	sort.Slice(names, func(i, j int) bool { return strings.Compare(names[i], names[j]) < 0 })
	return names
}
