package chatd

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"maps"
	"slices"
	"sync"
	"sync/atomic"

	"charm.land/fantasy"
	"github.com/google/uuid"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	skillspkg "github.com/coder/coder/v2/coderd/x/skills"
)

// turnResources holds turn-scoped state owned by one StartGeneration turnLoop
// and reused across steps of the turn. It is closed once when StartGeneration
// returns.
type turnResources struct {
	workspaceCtx      *turnWorkspaceContext
	workspaceMu       sync.Mutex
	syncedWorkspaceID uuid.NullUUID
	syncedAgentID     uuid.NullUUID
	planPathBlock     string

	externalMCP mcpSessionSlot
	inlineMCP   mcpSessionSlot

	content turnContentCache
}

// turnContentCache holds non-ACL or already-owner-authorized content metadata
// loaded once per turn. Access-controlled resources (project usability, project
// memory, organization skill bodies) are still authorized fresh on every step.
type turnContentCache struct {
	personalSkillsLoaded bool
	personalSkills       []skillspkg.Skill

	orgSkillsLoaded bool
	orgSkills       []skillspkg.Skill

	planInstructionsLoaded bool
	planInstructionsMode   database.NullChatPlanMode
	planInstructions       string
}

func newTurnResources(server *Server, chat database.Chat) *turnResources {
	currentChat := chat
	var chatStateMu sync.Mutex
	return &turnResources{
		workspaceCtx: &turnWorkspaceContext{
			server:      server,
			chatStateMu: &chatStateMu,
			currentChat: &currentChat,
			loadChatSnapshot: func(loadCtx context.Context, chatID uuid.UUID) (database.Chat, error) {
				return server.db.GetChatByID(loadCtx, chatID)
			},
		},
		syncedWorkspaceID: chat.WorkspaceID,
		syncedAgentID:     chat.AgentID,
	}
}

// Close releases the workspace connection and all reused MCP sessions.
func (r *turnResources) Close() {
	if r == nil {
		return
	}
	r.inlineMCP.close()
	r.externalMCP.close()
	if r.workspaceCtx != nil {
		r.workspaceCtx.close()
	}
}

// syncWorkspace reconciles the cached workspace context and plan path against
// the latest chat snapshot at the start of a step.
func (r *turnResources) syncWorkspace(chat database.Chat) {
	r.workspaceCtx.setCurrentChat(chat)

	// Clear cached workspace state when the workspace or bound agent changes
	// (for example after stop_workspace clears AgentID or a rebuild rebinds
	// the chat to a new agent).
	if !nullUUIDEqual(r.syncedWorkspaceID, chat.WorkspaceID) ||
		!nullUUIDEqual(r.syncedAgentID, chat.AgentID) {
		r.workspaceCtx.clearCachedWorkspaceState()
		r.planPathBlock = ""
	}

	r.syncedWorkspaceID = chat.WorkspaceID
	r.syncedAgentID = chat.AgentID
}

// recordWorkspaceChat updates the synced workspace/agent metadata after lazy
// agent binding mutates the chat row during a step.
func (r *turnResources) recordWorkspaceChat(chat database.Chat) {
	r.syncedWorkspaceID = chat.WorkspaceID
	r.syncedAgentID = chat.AgentID
}

// mcpSessionSlot caches one set of connected MCP client sessions keyed by the
// SHA-256 digest of its effective server configs, credentials, and forwarded
// headers. Sessions are reused only while every server connected cleanly and
// none has reported disconnection; any failure or expired session triggers a
// fresh connect on the next step. Calls to getOrConnect and close are
// serialized by the owning turnLoop (getOrConnect runs inside g2 before
// g2.Wait; close runs after g2.Wait or on StartGeneration exit).
type mcpSessionSlot struct {
	mu           sync.Mutex
	digest       [sha256.Size]byte
	allConnected bool
	dead         *atomic.Bool
	tools        []fantasy.AgentTool
	cleanup      func()
}

func (s *mcpSessionSlot) close() {
	s.mu.Lock()
	cleanup := s.cleanup
	s.digest = [sha256.Size]byte{}
	s.allConnected = false
	s.dead = nil
	s.tools = nil
	s.cleanup = nil
	s.mu.Unlock()
	if cleanup != nil {
		cleanup()
	}
}

func (s *mcpSessionSlot) getOrConnect(
	digest [sha256.Size]byte,
	connect func(onSessionClosed func()) (tools []fantasy.AgentTool, summaries []mcpclient.ConnectSummary, cleanup func()),
) (tools []fantasy.AgentTool, summaries []mcpclient.ConnectSummary) {
	s.mu.Lock()
	if s.allConnected && s.digest == digest && !s.dead.Load() {
		cached := slices.Clone(s.tools)
		s.mu.Unlock()
		return cached, nil
	}
	oldCleanup := s.cleanup
	s.digest = [sha256.Size]byte{}
	s.allConnected = false
	s.dead = nil
	s.tools = nil
	s.cleanup = nil
	s.mu.Unlock()

	if oldCleanup != nil {
		oldCleanup()
	}

	dead := &atomic.Bool{}
	tools, summaries, cleanup := connect(func() { dead.Store(true) })
	_, failed, connectErr := mcpConnectOutcome(summaries)

	s.mu.Lock()
	s.digest = digest
	s.allConnected = failed == 0 && connectErr == nil
	s.dead = dead
	s.tools = slices.Clone(tools)
	s.cleanup = cleanup
	s.mu.Unlock()

	return tools, summaries
}

// mcpServersDigest hashes the effective MCP server definitions, user tokens,
// optional OIDC token, and forwarded Coder headers so mcpSessionSlot can detect
// any configuration, credential, or workspace-header change without keeping raw
// secrets in memory.
func mcpServersDigest(
	servers []mcpclient.Server,
	tokens []database.MCPServerUserToken,
	oidcToken string,
	coderHeaders map[string]string,
) [sha256.Size]byte {
	h := sha256.New()
	writeInt64 := func(n int64) {
		var buf [8]byte
		binary.BigEndian.PutUint64(buf[:], uint64(n)) //nolint:gosec // Intentional bit-preserving encoding for SHA-256 framing.
		_, _ = h.Write(buf[:])
	}
	writeLen := func(n int) {
		writeInt64(int64(n))
	}
	writeStr := func(v string) {
		writeLen(len(v))
		_, _ = h.Write([]byte(v))
	}
	writeBool := func(v bool) {
		if v {
			_, _ = h.Write([]byte{1})
			return
		}
		_, _ = h.Write([]byte{0})
	}
	writeMap := func(m map[string]string) {
		keys := slices.Sorted(maps.Keys(m))
		writeLen(len(keys))
		for _, k := range keys {
			writeStr(k)
			writeStr(m[k])
		}
	}
	writeStrings := func(ss []string) {
		writeLen(len(ss))
		for _, v := range ss {
			writeStr(v)
		}
	}

	sortedServers := slices.Clone(servers)
	slices.SortFunc(sortedServers, func(a, b mcpclient.Server) int {
		return cmp.Or(
			cmp.Compare(a.ID.String(), b.ID.String()),
			cmp.Compare(a.Slug, b.Slug),
		)
	})

	tokensByID := make(map[uuid.UUID]database.MCPServerUserToken, len(tokens))
	for _, tok := range tokens {
		tokensByID[tok.MCPServerConfigID] = tok
	}

	writeLen(len(sortedServers))
	for _, srv := range sortedServers {
		_, _ = h.Write(srv.ID[:])
		writeStr(srv.Slug)
		writeStr(srv.URL)
		writeStr(string(srv.Transport))
		writeMap(srv.Headers)
		_, _ = h.Write([]byte{byte(srv.UserAuth)})
		writeBool(srv.ForwardCoderHeaders)
		writeStr(srv.SigningSecret)
		writeStrings(srv.ToolAllowList)
		writeStrings(srv.ToolDenyList)
		writeBool(srv.ModelIntent)
		if srv.UserAuth == mcpclient.UserAuthOAuth2 {
			tok, ok := tokensByID[srv.ID]
			writeBool(ok)
			if ok {
				writeStr(tok.TokenType)
				writeStr(tok.AccessToken)
				writeStr(tok.OauthRefreshFailureReason)
				writeBool(tok.Expiry.Valid)
				if tok.Expiry.Valid {
					writeInt64(tok.Expiry.Time.UnixNano())
				}
			}
		}
		if srv.UserAuth == mcpclient.UserAuthOIDC {
			writeStr(oidcToken)
		}
		if srv.ForwardCoderHeaders {
			writeMap(coderHeaders)
		}
	}

	return [sha256.Size]byte(h.Sum(nil))
}

type staticOIDCTokenSource struct {
	token string
	err   error
}

func (s staticOIDCTokenSource) OIDCAccessToken(_ context.Context, _ uuid.UUID) (string, error) {
	return s.token, s.err
}

// resolveOIDCTokenForServers resolves the owner's OIDC access token once when
// any server uses UserAuthOIDC, returning the token for digesting and a token
// source that avoids calling the upstream OIDC source a second time inside
// ConnectAll.
func resolveOIDCTokenForServers(
	ctx context.Context,
	logger slog.Logger,
	servers []mcpclient.Server,
	ownerID uuid.UUID,
	src mcpclient.UserOIDCTokenSource,
) (token string, resolvedSrc mcpclient.UserOIDCTokenSource) {
	hasOIDC := false
	for _, srv := range servers {
		if srv.UserAuth == mcpclient.UserAuthOIDC {
			hasOIDC = true
			break
		}
	}
	if !hasOIDC || src == nil || ownerID == uuid.Nil {
		return "", src
	}
	tok, err := src.OIDCAccessToken(ctx, ownerID)
	if err != nil {
		logger.Debug(ctx, "failed to resolve OIDC token for MCP digest", slog.Error(err))
		return "", staticOIDCTokenSource{err: err}
	}
	return tok, staticOIDCTokenSource{token: tok}
}
