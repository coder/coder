package chatd

import (
	"bytes"
	"slices"
	"sync"

	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
)

// turnSetupCache holds at most one parked turnSetup for a runner so sequential
// generation steps within a turn reuse MCP sessions, workspace connections,
// and resolved turn configuration without rebuilding them on every step.
//
// Take pops ownership so at most one goroutine uses a setup at a time. Clear
// increments gen and closes any parked setup; Put closes its setup if the
// cache was cleared or closed while the caller held it.
type turnSetupCache struct {
	mu     sync.Mutex
	gen    uint64
	closed bool
	setup  *turnSetup
}

// Take pops the parked setup (if any) and advances the cache generation so each
// checkout owns a unique token. A canceled task holding an older generation can
// never park its setup back after a newer task has called Take.
func (c *turnSetupCache) Take() (*turnSetup, uint64) {
	if c == nil {
		return nil, 0
	}
	c.mu.Lock()
	c.gen++
	s, gen := c.setup, c.gen
	c.setup = nil
	c.mu.Unlock()
	return s, gen
}

// Put parks s for the next step if the cache is still open and on gen.
// Otherwise s is closed immediately outside the mutex.
func (c *turnSetupCache) Put(gen uint64, s *turnSetup) {
	if s == nil {
		return
	}
	if c == nil {
		s.Close()
		return
	}
	c.mu.Lock()
	if c.closed || c.gen != gen {
		c.mu.Unlock()
		s.Close()
		return
	}
	old := c.setup
	c.setup = s
	c.mu.Unlock()
	old.Close()
}

// ClearIfGen drops and closes the parked setup only when the cache is still on
// gen (the generation that parked it). Used when CommitStep fails after
// BeforeCommit parked a setup, so a newer task that already called Take is not
// disrupted.
func (c *turnSetupCache) ClearIfGen(gen uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.gen != gen {
		c.mu.Unlock()
		return
	}
	c.gen++
	old := c.setup
	c.setup = nil
	c.mu.Unlock()
	old.Close()
}

// Clear drops and closes any parked setup and advances the generation so any
// in-flight step that checked out an earlier generation closes its setup
// instead of parking it back.
func (c *turnSetupCache) Clear() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	old := c.setup
	c.setup = nil
	c.mu.Unlock()
	old.Close()
}

// Close clears the cache and rejects all future Put calls.
func (c *turnSetupCache) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.gen++
	c.closed = true
	old := c.setup
	c.setup = nil
	c.mu.Unlock()
	old.Close()
}

// turnSetupConfigKey captures the immutable chat fields that turnSetup depends
// on, frozen at build time when workspace instructions and skills are read.
type turnSetupConfigKey struct {
	ownerID              uuid.UUID
	organizationID       uuid.UUID
	parentChatID         uuid.NullUUID
	lastModelConfigID    uuid.UUID
	lastReasoningEffort  database.NullChatReasoningEffort
	mode                 database.NullChatMode
	planMode             database.NullChatPlanMode
	projectID            uuid.NullUUID
	automationID         uuid.NullUUID
	workspaceID          uuid.NullUUID
	buildID              uuid.NullUUID
	agentID              uuid.NullUUID
	mcpServerIDs         []uuid.UUID
	dynamicTools         pqtype.NullRawMessage
	contextAggregateHash []byte
}

func turnSetupConfigKeyOf(chat database.Chat) turnSetupConfigKey {
	var hash []byte
	if chat.ContextAggregateHash != nil {
		hash = slices.Clone(chat.ContextAggregateHash)
	}
	var dyn pqtype.NullRawMessage
	if chat.DynamicTools.Valid {
		dyn = pqtype.NullRawMessage{
			RawMessage: slices.Clone(chat.DynamicTools.RawMessage),
			Valid:      true,
		}
	}
	return turnSetupConfigKey{
		ownerID:              chat.OwnerID,
		organizationID:       chat.OrganizationID,
		parentChatID:         chat.ParentChatID,
		lastModelConfigID:    chat.LastModelConfigID,
		lastReasoningEffort:  chat.LastReasoningEffort,
		mode:                 chat.Mode,
		planMode:             chat.PlanMode,
		projectID:            chat.ProjectID,
		automationID:         chat.AutomationID,
		workspaceID:          chat.WorkspaceID,
		buildID:              chat.BuildID,
		agentID:              chat.AgentID,
		mcpServerIDs:         slices.Clone(chat.MCPServerIDs),
		dynamicTools:         dyn,
		contextAggregateHash: hash,
	}
}

func (k turnSetupConfigKey) equal(other turnSetupConfigKey) bool {
	if k.ownerID != other.ownerID ||
		k.organizationID != other.organizationID ||
		k.parentChatID != other.parentChatID ||
		k.lastModelConfigID != other.lastModelConfigID ||
		k.lastReasoningEffort != other.lastReasoningEffort ||
		k.mode != other.mode ||
		k.planMode != other.planMode ||
		k.projectID != other.projectID ||
		k.automationID != other.automationID ||
		k.workspaceID != other.workspaceID ||
		k.buildID != other.buildID ||
		k.agentID != other.agentID {
		return false
	}
	if !slices.Equal(k.mcpServerIDs, other.mcpServerIDs) {
		return false
	}
	if k.dynamicTools.Valid != other.dynamicTools.Valid ||
		!bytes.Equal(k.dynamicTools.RawMessage, other.dynamicTools.RawMessage) {
		return false
	}
	if (k.contextAggregateHash == nil) != (other.contextAggregateHash == nil) ||
		!bytes.Equal(k.contextAggregateHash, other.contextAggregateHash) {
		return false
	}
	return true
}

// reusableFor reports whether s can be reused for the given step state without
// rebuilding connections or reloading turn configuration.
func (s *turnSetup) reusableFor(chat database.Chat, messages []database.ChatMessage) bool {
	if s == nil {
		return false
	}
	if s.stale != nil && s.stale.Load() {
		return false
	}
	if s.turnKey != turnPromptKey(messages) {
		return false
	}
	if !s.configKey.equal(turnSetupConfigKeyOf(chat)) {
		return false
	}
	for _, tok := range s.oauthTokens {
		if mcpclient.UserTokenExpired(tok) {
			return false
		}
	}
	return true
}

// turnPromptKey identifies the current turn by its latest visible user prompt
// row. New turns, delivered steers, and edited user messages each insert a new
// user row and therefore produce a new key.
func turnPromptKey(messages []database.ChatMessage) int64 {
	return stopNudgeKey(messages)
}

// trackableOAuthTokens returns metadata for refreshable OAuth2 tokens attached
// to connected servers that have an expiry and no recorded refresh failure.
// Excluding tokens without a refresh token, with a failed refresh
// (OauthRefreshFailureReason != ""), or missing AccessToken/Expiry prevents
// unrefreshable grants from forcing a rebuild on every step, while keeping
// refreshable tokens that cross into the refresh margin during setup tracked
// so the next step refreshes them.
//
// Note: UserAuthOIDC tokens do not expose an expiry on UserOIDCTokenSource;
// mid-turn OIDC expiry recovers reactively via mcpclient HTTP 401 invalidation.
func trackableOAuthTokens(
	servers []mcpclient.Server,
	summaries []mcpclient.ConnectSummary,
	tokens []database.MCPServerUserToken,
) []database.MCPServerUserToken {
	if len(servers) == 0 || len(tokens) == 0 {
		return nil
	}
	connected := make(map[uuid.UUID]bool, len(summaries))
	for _, summary := range summaries {
		if summary.Outcome == mcpclient.ConnectOutcomeConnected {
			connected[summary.ConfigID] = true
		}
	}
	byID := make(map[uuid.UUID]database.MCPServerUserToken, len(tokens))
	for _, tok := range tokens {
		byID[tok.MCPServerConfigID] = tok
	}
	var tracked []database.MCPServerUserToken
	for _, srv := range servers {
		if srv.UserAuth != mcpclient.UserAuthOAuth2 || !connected[srv.ID] {
			continue
		}
		tok, ok := byID[srv.ID]
		if !ok || tok.OauthRefreshFailureReason != "" || tok.AccessToken == "" || tok.RefreshToken == "" || !tok.Expiry.Valid {
			continue
		}
		// Keep only the metadata needed by UserTokenExpired so credentials are
		// not retained on turnSetup longer than necessary.
		tracked = append(tracked, database.MCPServerUserToken{
			MCPServerConfigID: tok.MCPServerConfigID,
			AccessToken:       "present",
			Expiry:            tok.Expiry,
		})
	}
	return tracked
}
