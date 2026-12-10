package chatd

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"sync"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"golang.org/x/sync/errgroup"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/coderd/x/chatd/chatdebug"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chatsanitize"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	skillspkg "github.com/coder/coder/v2/coderd/x/skills"
	"github.com/coder/coder/v2/codersdk"
)

// turnHistory maintains the user-visible and prompt-visible projections of a
// chat's non-deleted messages for one owned turn, avoiding per-step reloads.
type turnHistory struct {
	userMsgs   []database.ChatMessage
	promptMsgs []database.ChatMessage
}

// appendMessages updates both projections in place with newly committed rows,
// matching the SQL filters of GetChatMessagesByChatID and
// GetChatMessagesForPromptByChatID.
func (h *turnHistory) appendMessages(inserted []database.ChatMessage) {
	if len(inserted) == 0 {
		return
	}
	var boundaryID int64
	for _, msg := range inserted {
		if msg.Deleted {
			continue
		}
		if msg.Visibility == database.ChatMessageVisibilityUser || msg.Visibility == database.ChatMessageVisibilityBoth {
			h.userMsgs = append(h.userMsgs, msg)
		}
		if msg.Compressed && msg.Visibility == database.ChatMessageVisibilityModel {
			boundaryID = msg.ID
		}
	}
	isPromptVis := func(m database.ChatMessage) bool {
		return !m.Deleted && (m.Visibility == database.ChatMessageVisibilityModel || m.Visibility == database.ChatMessageVisibilityBoth)
	}
	if boundaryID == 0 {
		for _, msg := range inserted {
			if isPromptVis(msg) && !msg.Compressed {
				h.promptMsgs = append(h.promptMsgs, msg)
			}
		}
		return
	}
	nextPrompt := make([]database.ChatMessage, 0, len(inserted)+4)
	for _, msg := range h.promptMsgs {
		if isPromptVis(msg) && msg.Role == database.ChatMessageRoleSystem && !msg.Compressed {
			nextPrompt = append(nextPrompt, msg)
		}
	}
	for _, msg := range inserted {
		if !isPromptVis(msg) {
			continue
		}
		if (msg.Role == database.ChatMessageRoleSystem && !msg.Compressed) || msg.ID == boundaryID || (!msg.Compressed && msg.ID > boundaryID) {
			nextPrompt = append(nextPrompt, msg)
		}
	}
	h.promptMsgs = nextPrompt
}

// mcpSessionCache holds one open MCP connection set keyed by a SHA-256 digest
// of its effective policy, credentials, and forwarded headers. An unchanged
// digest reuses the open session only when every configured server connected
// cleanly; any failed connect forces a fresh sync on the next check.
type mcpSessionCache struct {
	open         bool
	allConnected bool
	key          [sha256.Size]byte
	tools        []fantasy.AgentTool
	cleanup      func()
}

func (c *mcpSessionCache) sync(
	key [sha256.Size]byte,
	connect func() (tools []fantasy.AgentTool, summaries []mcpclient.ConnectSummary, cleanup func()),
) ([]fantasy.AgentTool, []mcpclient.ConnectSummary) {
	if c.open && c.allConnected && c.key == key {
		return c.tools, nil
	}
	c.close()
	tools, summaries, cleanup := connect()
	_, failed, connectErr := mcpConnectOutcome(summaries)
	c.open, c.allConnected, c.key, c.tools, c.cleanup = true, failed == 0 && connectErr == nil, key, tools, cleanup
	return tools, summaries
}

func (c *mcpSessionCache) close() {
	if c.cleanup != nil {
		c.cleanup()
		c.cleanup = nil
	}
	c.tools, c.key, c.open, c.allConnected = nil, [sha256.Size]byte{}, false, false
}

// turnSnapshot holds per-turn metadata loaded once at turn start (and workspace
// pinned context reloaded only when WorkspaceID/AgentID/ContextAggregateHash changes).
type turnSnapshot struct {
	loaded              bool
	personalSkills      []skillspkg.Skill
	orgSkills           []skillspkg.Skill
	projectSkills       []skillspkg.Skill
	usableProjectID     uuid.NullUUID
	projectInstructions string
	resolvedUserPrompt  string
	memoryStore         chattool.MemoryStore
	memoryProjectName   string
	hasMemory           bool

	workspaceLoaded        bool
	workspaceID            uuid.NullUUID
	agentID                uuid.NullUUID
	contextAggregateHash   []byte
	pinnedResources        []database.ChatContextResource
	workspaceInstruction   string
	workspaceSkills        []chattool.SkillMeta
	workspaceMCPTools      []fantasy.AgentTool
	planPathBlock          string
	planModeLoaded         bool
	planModeInstructions   string
	automationsChecked     bool
	automationsAvailable   bool
	spawnAgentDescLoaded   bool
	spawnAgentDescPlanMode bool
	spawnAgentDescription  string
}

// stepPolicy holds fresh per-model-call authorization, model routing, advisor,
// and MCP policy state. Never reused across model calls.
type stepPolicy struct {
	ownerSubject           rbac.Subject
	resolved               resolvedModelCall
	modelOpts              modelBuildOptions
	computerUseProvider    codersdk.ChatComputerUseProvider
	computerUseToolVersion anthropic.ComputerUseToolVersion
	advisorRuntime         *chatadvisor.Runtime
	mcpConnectConfigs      []database.MCPServerConfig
	mcpSummaries           []mcpclient.ConnectSummary
}

// turnSession owns per-turn resources for one generation turn loop:
//   - workspaceCtx, externalMCP, inlineMCP, internalMCP: live across steps, closed on exit
//   - snapshot: loaded once per turn (workspace section reloads on binding/context change)
//   - latestPolicy: refreshed before every model call (and MCP/advisor policy before tool calls)
type turnSession struct {
	server *Server
	logger slog.Logger

	chatStateMu  sync.Mutex
	workspaceMu  sync.Mutex
	currentChat  database.Chat
	workspaceCtx turnWorkspaceContext

	snapshot    turnSnapshot
	externalMCP mcpSessionCache
	inlineMCP   mcpSessionCache
	internalMCP mcpSessionCache

	hasPolicy    bool
	latestPolicy stepPolicy
}

func newTurnSession(server *Server, chat database.Chat) *turnSession {
	s := &turnSession{
		server:      server,
		logger:      server.logger.With(slog.F("chat_id", chat.ID), slog.F("owner_id", chat.OwnerID)),
		currentChat: chat,
	}
	s.workspaceCtx = turnWorkspaceContext{
		server:      server,
		chatStateMu: &s.chatStateMu,
		currentChat: &s.currentChat,
		loadChatSnapshot: func(loadCtx context.Context, chatID uuid.UUID) (database.Chat, error) {
			return server.db.GetChatByID(loadCtx, chatID)
		},
	}
	return s
}

func (s *turnSession) Close() {
	s.inlineMCP.close()
	s.internalMCP.close()
	s.externalMCP.close()
	s.workspaceCtx.close()
}

func (s *turnSession) updateChat(chat database.Chat) { s.workspaceCtx.setCurrentChat(chat) }
func (s *turnSession) apiKeyID() string              { return s.latestPolicy.modelOpts.ActiveAPIKeyID }

func (s *turnSession) ensureTurnSnapshot(ctx, ownerCtx context.Context, ownerSubject rbac.Subject, chat database.Chat) error {
	p := s.server
	isPlanModeTurn := chat.PlanMode.Valid && chat.PlanMode.ChatPlanMode == database.ChatPlanModePlan
	if !s.snapshot.loaded {
		var g errgroup.Group
		g.Go(func() error {
			var err error
			s.snapshot.personalSkills, err = p.fetchPersonalSkillMetadata(ctx, chat.OwnerID)
			return err
		})
		g.Go(func() error {
			reader := ownerSubject
			if reader.ID == "" {
				var err error
				if reader, err = p.chatOwnerSubject(ownerCtx, chat.OwnerID); err != nil {
					return err
				}
			}
			var err error
			s.snapshot.orgSkills, err = p.fetchOrganizationSkillMetadata(ctx, reader, chat.OwnerID, chat.OrganizationID)
			return err
		})
		g.Go(func() error {
			var err error
			s.snapshot.resolvedUserPrompt, err = p.resolveUserPrompt(ctx, chat.OwnerID)
			return err
		})
		// Project instructions and skills share one access check, so the chat
		// owner gets both or neither. Both fail open: the turn continues without them.
		g.Go(func() error {
			s.snapshot.usableProjectID = p.resolveUsableChatProjectID(ctx, s.logger, chat)
			if !s.snapshot.usableProjectID.Valid {
				return nil
			}
			s.snapshot.projectInstructions = p.loadProjectInstructions(ctx, s.logger, s.snapshot.usableProjectID.UUID)
			var err error
			if s.snapshot.projectSkills, err = p.fetchProjectSkillMetadata(ctx, s.snapshot.usableProjectID.UUID); err != nil {
				s.logger.Warn(ctx, "failed to load chat project skills", slog.F("project_id", s.snapshot.usableProjectID.UUID), slog.Error(err))
			}
			return nil
		})
		if err := g.Wait(); err != nil {
			return err
		}
		s.snapshot.memoryStore, s.snapshot.memoryProjectName, s.snapshot.hasMemory = p.resolveProjectMemory(ctx, chat)
		s.snapshot.loaded = true
	}
	if isPlanModeTurn && !s.snapshot.planModeLoaded {
		instructions, err := p.loadPlanModeInstructions(ctx, chat.PlanMode)
		if err != nil {
			return err
		}
		s.snapshot.planModeInstructions, s.snapshot.planModeLoaded = instructions, true
	}
	if !chat.ParentChatID.Valid && !s.snapshot.automationsChecked {
		s.snapshot.automationsAvailable = p.manageAutomationsAvailable(ctx, chat)
		s.snapshot.automationsChecked = true
	}
	return s.ensureWorkspaceSnapshot(ctx, chat)
}

func (s *turnSession) ensureWorkspaceSnapshot(ctx context.Context, chat database.Chat) error {
	p := s.server
	if !chat.WorkspaceID.Valid {
		s.snapshot.workspaceLoaded = true
		s.snapshot.workspaceID, s.snapshot.agentID, s.snapshot.contextAggregateHash = uuid.NullUUID{}, uuid.NullUUID{}, nil
		s.snapshot.pinnedResources, s.snapshot.workspaceSkills, s.snapshot.workspaceMCPTools = nil, nil, nil
		s.snapshot.workspaceInstruction, s.snapshot.planPathBlock = "", ""
		return nil
	}
	bindingChanged := !s.snapshot.workspaceLoaded ||
		!nullUUIDEqual(s.snapshot.workspaceID, chat.WorkspaceID) ||
		!nullUUIDEqual(s.snapshot.agentID, chat.AgentID) ||
		!bytes.Equal(s.snapshot.contextAggregateHash, chat.ContextAggregateHash)
	if bindingChanged {
		// Resolve the workspace agent so the chat row's AgentID and
		// BuildID bindings are up to date before the chatworker
		// decision helper inspects them. ensureWorkspaceAgent does a
		// DB lookup and lazily calls persistBuildAgentBinding when
		// the bound agent has changed, so this is a cheap metadata
		// refresh, not a workspace dial. It must not insert chat
		// history; only metadata is mutated here.
		agent, agentErr := s.workspaceCtx.getWorkspaceAgent(ctx)
		if agentErr != nil {
			if !isNoUsableWorkspaceAgent(agentErr) {
				return xerrors.Errorf("get workspace agent: %w", agentErr)
			}
			s.logger.Debug(ctx, "workspace agent lookup failed, instruction header stays undecorated", slog.Error(agentErr))
		}
		// API-created chats bind their agent lazily here, after
		// hydrateChatContextOnCreate ran with no agent. Pin the chat to the
		// bound agent's pushed snapshot now if it is still unpinned, so the
		// first turn reads workspace context instead of waiting for the
		// agent's next push. Idempotent and snapshot-gated; runs before the
		// pinned context is read below.
		p.ensureChatContextPinnedOnFirstTurn(ctx, s.workspaceCtx.currentChatSnapshot())
		resources, err := p.db.ListChatContextResourcesByChatID(ctx, chat.ID)
		if err != nil {
			return xerrors.Errorf("list chat context resources: %w", err)
		}
		// workspaceCtx.currentChatSnapshot may carry a freshly persisted
		// AgentID/BuildID binding from the getWorkspaceAgent call above.
		refreshed := s.refreshedChat(chat)
		s.snapshot.workspaceLoaded = true
		s.snapshot.workspaceID, s.snapshot.agentID = refreshed.WorkspaceID, refreshed.AgentID
		s.snapshot.contextAggregateHash = slices.Clone(refreshed.ContextAggregateHash)
		s.snapshot.pinnedResources = resources
		s.snapshot.workspaceInstruction, s.snapshot.workspaceSkills = p.pinnedWorkspaceContextFromResources(ctx, refreshed, agent, resources)
		s.snapshot.workspaceMCPTools = pinnedWorkspaceMCPToolsFromResources(resources, s.workspaceCtx.getWorkspaceConn)
		s.snapshot.planPathBlock = ""
	}
	if !chat.ParentChatID.Valid && s.snapshot.planPathBlock == "" {
		// Best-effort: resolvePlanPathBlock logs and returns an empty block on failure.
		s.snapshot.planPathBlock = s.resolvePlanPathBlock(ctx, chat.ID)
	}
	return nil
}

func (s *turnSession) refreshedChat(fallback database.Chat) database.Chat {
	if c := s.workspaceCtx.currentChatSnapshot(); c.ID != uuid.Nil {
		return c
	}
	return fallback
}

func (s *turnSession) resolvePlanPath(ctx context.Context, chatID uuid.UUID) (planPath, home string, err error) {
	conn, err := s.workspaceCtx.getWorkspaceConn(ctx)
	if err != nil {
		return "", "", err
	}
	home, err = chattool.ResolveWorkspaceHome(ctx, conn)
	if err != nil {
		return "", "", err
	}
	return chattool.PlanPathForChat(home, chatID), home, nil
}

func (s *turnSession) resolvePlanPathBlock(resolveCtx context.Context, chatID uuid.UUID) string {
	planCtx, cancel := context.WithTimeout(resolveCtx, planPathLookupTimeout)
	defer cancel()
	if _, _, err := s.workspaceCtx.workspaceAgentIDForConn(planCtx); err != nil {
		s.logger.Debug(resolveCtx, "plan path instruction: agent not reachable", slog.Error(err), slog.F("chat_id", chatID))
		return ""
	}
	planPath, home, err := s.resolvePlanPath(planCtx, chatID)
	if err != nil {
		s.logger.Debug(resolveCtx, "plan path instruction: failed to resolve plan path", slog.Error(err), slog.F("chat_id", chatID))
		return ""
	}
	return formatPlanPathBlock(planPath, home)
}

// refreshMCPPolicies evaluates external, inline, and internal MCP policies
// fresh and synchronizes the turn's persistent MCP session pools.
func (s *turnSession) refreshMCPPolicies(ctx, ownerCtx context.Context, chat database.Chat, policy *stepPolicy) error {
	p := s.server
	usesMCP := turnUsesMCPServers(chat)
	coderHeaders := chatprovider.CoderHeaders(chat)

	var (
		mcpConfigs         []database.MCPServerConfig
		inlineMCPServers   []mcpclient.Server
		mcpLoadFailures    []mcpclient.ConnectSummary
		internalMCPServers []mcpclient.InProcessServer
	)
	var g errgroup.Group
	g.Go(func() error {
		var err error
		mcpConfigs, err = p.effectiveMCPServerConfigs(ownerCtx, chat)
		return err
	})
	if p.inlineMCPServersEnabled() {
		g.Go(func() error {
			var err error
			inlineMCPServers, mcpLoadFailures, err = p.loadInlineMCPServers(ctx, chat)
			return err
		})
	}
	if usesMCP && len(p.internalMCPServers) > 0 {
		g.Go(func() error {
			var err error
			internalMCPServers, err = p.internalMCPServersForChat(ctx, chat)
			return err
		})
	}
	if err := g.Wait(); err != nil {
		return err
	}

	extConnect, _ := filterExternalMCPConfigsForTurn(mcpConfigs, chat.PlanMode, chat.ParentChatID)
	inlineConnect, _ := filterMCPServersForTurn(inlineMCPServers, chat.PlanMode, chat.ParentChatID, func(srv mcpclient.Server) (uuid.UUID, bool) { return srv.ID, true })
	internalConnect, _ := filterMCPServersForTurn(internalMCPServers, chat.PlanMode, chat.ParentChatID, func(srv mcpclient.InProcessServer) (uuid.UUID, bool) { return srv.ID, true })
	if !usesMCP {
		extConnect, inlineConnect, internalConnect = nil, nil, nil
	}
	policy.mcpConnectConfigs = extConnect

	var extSummaries, inlineSummaries, internalSummaries []mcpclient.ConnectSummary
	var g2 errgroup.Group
	g2.Go(func() error {
		if len(extConnect) == 0 {
			s.externalMCP.close()
			return nil
		}
		tokens, err := p.db.GetMCPServerUserTokensByUserID(ctx, chat.OwnerID)
		if err != nil {
			return xerrors.Errorf("get MCP server user tokens: %w", err)
		}
		if tokens, err = p.refreshExpiredMCPTokens(ctx, s.logger, extConnect, tokens); err != nil {
			return err
		}
		var oidcToken string
		if p.oidcTokenSource != nil && chat.OwnerID != uuid.Nil && slices.ContainsFunc(extConnect, func(c database.MCPServerConfig) bool { return c.AuthType == "user_oidc" }) {
			if tok, tokErr := p.oidcTokenSource.OIDCAccessToken(ctx, chat.OwnerID); tokErr == nil {
				oidcToken = tok
			}
		}
		_, extSummaries = s.externalMCP.sync(externalMCPDigest(extConnect, tokens, oidcToken, coderHeaders), func() ([]fantasy.AgentTool, []mcpclient.ConnectSummary, func()) {
			servers := make([]mcpclient.Server, 0, len(extConnect))
			var invalid []mcpclient.ConnectSummary
			for _, cfg := range extConnect {
				if !cfg.Enabled {
					continue
				}
				srv, err := mcpclient.ServerFromConfig(cfg)
				if err != nil {
					s.logger.Warn(ctx, "skipping MCP server with invalid config", slog.F("server_slug", cfg.Slug), slog.Error(err))
					invalid = append(invalid, mcpclient.ConnectSummary{ConfigID: cfg.ID, Slug: cfg.Slug, Outcome: mcpclient.ConnectOutcomeError, Error: "invalid server config"})
					continue
				}
				servers = append(servers, srv)
			}
			connectCtx, connectSpan := p.stages.Start(ctx, chatloop.StageMCPConnect)
			tools, summaries, cleanup := mcpclient.ConnectAll(connectCtx, s.logger, servers, tokens, chat.OwnerID, p.oidcTokenSource, coderHeaders, p.mcpHTTPClient)
			summaries = append(summaries, invalid...)
			connected, failed, connectErr := mcpConnectOutcome(summaries)
			connectSpan.SetAttributes(attribute.Int(chatloop.AttrMCPServersConnected, connected), attribute.Int(chatloop.AttrMCPServersFailed, failed))
			connectSpan.End(connectErr)
			return tools, summaries, cleanup
		})
		return nil
	})
	g2.Go(func() error {
		if len(inlineConnect) == 0 {
			s.inlineMCP.close()
			return nil
		}
		_, inlineSummaries = s.inlineMCP.sync(inlineMCPDigest(inlineConnect, coderHeaders), func() ([]fantasy.AgentTool, []mcpclient.ConnectSummary, func()) {
			return mcpclient.ConnectInline(ctx, s.logger, inlineConnect, coderHeaders, p.mcpHTTPClient)
		})
		return nil
	})
	g2.Go(func() error {
		// In-process servers are returned freshly by ServerForChat(ctx, chat)
		// and may bind per-call state or a new *mcp.Server instance without
		// changing ID/Slug. Reconnecting in-memory has zero SQL or network cost.
		s.internalMCP.close()
		if len(internalConnect) == 0 {
			return nil
		}
		tools, summaries, cleanup := mcpclient.ConnectInProcess(ctx, s.logger, internalConnect)
		s.internalMCP.open, s.internalMCP.tools, s.internalMCP.cleanup = true, tools, cleanup
		internalSummaries = summaries
		return nil
	})
	if err := g2.Wait(); err != nil {
		return err
	}
	// mcpLoadFailures are servers that never reached the connect step. They
	// join the connect summaries so the debug panel shows them next to
	// connection failures.
	policy.mcpSummaries = slices.Concat(extSummaries, inlineSummaries, internalSummaries, mcpLoadFailures)
	return nil
}

// refreshAdvisorRuntime resolves the fresh advisor config and runtime for the
// current chat state and owner subject.
func (s *turnSession) refreshAdvisorRuntime(
	ctx, ownerCtx context.Context,
	chat database.Chat,
	userMsgs []database.ChatMessage,
	policy *stepPolicy,
) error {
	isPlanMode := chat.PlanMode.Valid && chat.PlanMode.ChatPlanMode == database.ChatPlanModePlan
	if chat.ParentChatID.Valid || isPlanMode || isExploreSubagentMode(chat.Mode) {
		policy.advisorRuntime = nil
		return nil
	}
	advisorCfg, cfgErr := s.server.configCache.AdvisorConfig(ctx)
	if cfgErr != nil {
		return xerrors.Errorf("load advisor config: %w", cfgErr)
	}
	advisorUses, advisorErr := currentTurnAdvisorUses(ctx, s.logger, userMsgs)
	if advisorErr != nil {
		return xerrors.Errorf("count advisor uses: %w", advisorErr)
	}
	fallback := policy.resolved
	rt, advisorErr := s.server.newAdvisorRuntime(ownerCtx, chat, advisorCfg, advisorUses, policy.modelOpts, s.logger, &fallback)
	if advisorErr != nil {
		return advisorErr
	}
	policy.advisorRuntime = rt
	return nil
}

// refreshPolicy loads fresh per-model-call owner roles, synthetic gateway key,
// model config/route/BYOK, advisor runtime, and MCP policies.
func (s *turnSession) refreshPolicy(ctx context.Context, chat database.Chat, userMsgs []database.ChatMessage, recordStageModel func(chatloop.StageModel)) (context.Context, stepPolicy, error) {
	p := s.server
	ownerCtx, ownerSubject, err := p.loadChatOwner(ctx, chat.OwnerID)
	if err != nil {
		return ctx, stepPolicy{}, err
	}
	// Refresh the synthetic gateway API key before every model call so a
	// mid-turn password reset (which revokes all user API keys) transparently
	// re-ensures a valid key instead of failing the rest of the turn.
	apiKeyID, err := p.ensureSyntheticAPIKeyID(ctx, chat.OwnerID)
	if err != nil {
		return ctx, stepPolicy{}, xerrors.Errorf("ensure synthetic API key: %w", err)
	}
	policy := stepPolicy{ownerSubject: ownerSubject, modelOpts: modelBuildOptions{ActiveAPIKeyID: apiKeyID}}
	isComputerUse := chat.Mode.Valid && chat.Mode.ChatMode == database.ChatModeComputerUse

	var g errgroup.Group
	g.Go(func() error {
		resolved, err := p.resolveModelCall(ownerCtx, modelCallSpec{
			purpose:         "standard_turn",
			chat:            chat,
			requestedEffort: chatRequestedEffort(chat),
			buildOptions:    policy.modelOpts,
			// The OpenAI computer tool exists only on the Responses API.
			requireOpenAIResponses: isComputerUse,
		})
		if err != nil {
			return err
		}
		if recordStageModel != nil {
			recordStageModel(resolved.stageModel())
		}
		if isComputerUse {
			provider, ok := chatprovider.ComputerUseProvider(resolved.route.Provider.Type, resolved.dbConfig.Model)
			if !ok {
				return xerrors.Errorf("computer use requires %s, but model %q uses AI provider %q of type %q",
					chatprovider.ComputerUseModelRequirement, resolved.dbConfig.Model, resolved.route.Provider.Name, resolved.route.Provider.Type)
			}
			policy.computerUseProvider = provider
			if provider == codersdk.ChatComputerUseProviderAnthropic {
				policy.computerUseToolVersion = anthropic.ComputerUseToolVersionForModel(resolved.dbConfig.Model)
			}
		}
		policy.resolved = resolved
		return nil
	})
	g.Go(func() error { return s.refreshMCPPolicies(ctx, ownerCtx, chat, &policy) })
	if err := g.Wait(); err != nil {
		return ctx, stepPolicy{}, err
	}
	if err := s.refreshAdvisorRuntime(ctx, ownerCtx, chat, userMsgs, &policy); err != nil {
		return ctx, stepPolicy{}, err
	}
	s.latestPolicy, s.hasPolicy = policy, true
	return ownerCtx, policy, nil
}

type assembledTools struct {
	tools                 []fantasy.AgentTool
	activeTools           []string
	allowInactiveTools    map[string]bool
	providerTools         []chatloop.ProviderTool
	dynamicToolNames      map[string]bool
	stopAfterTools        map[string]struct{}
	exclusiveToolNames    map[string]bool
	builtinToolNames      map[string]bool
	toolNameToConfigID    map[string]uuid.UUID
	acpSubagentsAvailable bool
}

// assembleTools builds the active toolset, dynamic-tool collision set, and
// provider tools purely from fresh chat state, turnSnapshot, and policy.
func (s *turnSession) assembleTools(
	ctx context.Context,
	chat database.Chat,
	promptRows []database.ChatMessage,
	policy stepPolicy,
	advisorSnapshotFn func() []fantasy.Message,
) (assembledTools, error) {
	p := s.server
	isPlanMode := chat.PlanMode.Valid && chat.PlanMode.ChatPlanMode == database.ChatPlanModePlan
	isExplore := isExploreSubagentMode(chat.Mode)
	isRoot := !chat.ParentChatID.Valid
	isComputerUse := chat.Mode.Valid && chat.Mode.ChatMode == database.ChatModeComputerUse

	resolvePlanPath := func(callCtx context.Context) (string, string, error) {
		planCtx, cancel := context.WithTimeout(callCtx, planPathLookupTimeout)
		defer cancel()
		return s.resolvePlanPath(planCtx, chat.ID)
	}
	storeAttachment := p.newStoreChatAttachmentFunc(&s.workspaceCtx)

	tools := []fantasy.AgentTool{
		chattool.ReadFile(chattool.ReadFileOptions{GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn}),
		chattool.WriteFile(chattool.WriteFileOptions{GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn, ResolvePlanPath: resolvePlanPath, IsPlanTurn: isPlanMode}),
		chattool.EditFiles(chattool.EditFilesOptions{GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn, ResolvePlanPath: resolvePlanPath, IsPlanTurn: isPlanMode}),
		chattool.AttachFile(chattool.AttachFileOptions{GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn, StoreFile: storeAttachment}),
		chattool.Execute(chattool.ExecuteOptions{GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn, AgentBrowserSession: chat.ID.String()}),
		chattool.ProcessOutput(chattool.ProcessToolOptions{GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn}),
		chattool.ProcessList(chattool.ProcessToolOptions{GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn}),
		chattool.ProcessSignal(chattool.ProcessToolOptions{GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn}),
	}
	if isPlanMode && isRoot {
		tools = append(tools, chattool.NewAskUserQuestionTool())
	}
	if isRoot {
		if !s.snapshot.spawnAgentDescLoaded || s.snapshot.spawnAgentDescPlanMode != isPlanMode {
			desc, err := buildSpawnAgentDescription(ctx, p, chat)
			if err != nil {
				return assembledTools{}, xerrors.Errorf("build spawn agent description: %w", err)
			}
			s.snapshot.spawnAgentDescription, s.snapshot.spawnAgentDescPlanMode, s.snapshot.spawnAgentDescLoaded = desc, isPlanMode, true
		}
		var err error
		tools, err = p.appendRootChatTools(ctx, tools, rootChatToolsOptions{
			chat: chat, modelConfigID: policy.resolved.dbConfig.ID, workspaceCtx: &s.workspaceCtx, workspaceMu: &s.workspaceMu,
			resolvePlanPath: resolvePlanPath, storeFile: storeAttachment, isPlanModeTurn: isPlanMode,
			pinnedContextResources: s.snapshot.pinnedResources, pinnedContextResourcesLoaded: s.snapshot.workspaceLoaded,
			automationsAvailable: s.snapshot.automationsAvailable, automationsChecked: s.snapshot.automationsChecked,
			spawnAgentDescription: s.snapshot.spawnAgentDescription,
		})
		if err != nil {
			return assembledTools{}, err
		}
	}

	acpSubagentsAvailable := !isExplore && slices.ContainsFunc(tools, func(tool fantasy.AgentTool) bool {
		_, ok := tool.(acpSpawnTool)
		return ok
	})

	snap := s.snapshot
	skillOpts := chattool.ReadSkillOptions{
		GetWorkspaceConn: s.workspaceCtx.getWorkspaceConn,
		GetSkills:        func() []chattool.SkillMeta { return snap.workspaceSkills },
		ResolveAlias: func(alias string) (skillspkg.ResolvedSkill, error) {
			return skillspkg.Lookup(mergeTurnSkills(snap.personalSkills, snap.orgSkills, snap.projectSkills, snap.workspaceSkills), alias)
		},
		LoadStoredSkillBody: func(callCtx context.Context, skill skillspkg.Skill) (skillspkg.ParsedSkill, error) {
			switch skill.Source {
			case skillspkg.SourceOrganization:
				// Always authorize org skill body execution with a fresh owner subject.
				_, reader, err := p.loadChatOwner(callCtx, chat.OwnerID)
				if err != nil {
					return skillspkg.ParsedSkill{}, err
				}
				if reader.ID == "" {
					if reader, err = p.chatOwnerSubject(callCtx, chat.OwnerID); err != nil {
						return skillspkg.ParsedSkill{}, err
					}
				}
				return p.loadOrganizationSkillBody(callCtx, reader, chat.OwnerID, chat.OrganizationID, skill.Name, skillLoaderModel)
			case skillspkg.SourceProject:
				return p.loadProjectSkillBody(callCtx, snap.usableProjectID.UUID, skill.Name, skillLoaderModel)
			default:
				return p.loadPersonalSkillBody(callCtx, chat.OwnerID, skill.Name, skillLoaderModel)
			}
		},
	}
	if len(snap.personalSkills)+len(snap.orgSkills)+len(snap.projectSkills)+len(snap.workspaceSkills) > 0 {
		tools = append(tools, chattool.ReadSkill(skillOpts))
		if len(snap.workspaceSkills) > 0 {
			tools = append(tools, chattool.ReadSkillFile(skillOpts))
		}
	}
	if snap.hasMemory {
		tools = append(tools,
			chattool.ReadMemory(snap.memoryStore),
			chattool.SaveMemory(snap.memoryStore, snap.memoryProjectName),
			chattool.DeleteMemory(snap.memoryStore, snap.memoryProjectName),
			chattool.ConsolidateMemory(snap.memoryStore, snap.memoryProjectName),
		)
	}
	var exclusiveToolNames map[string]bool
	if policy.advisorRuntime != nil && isRoot && !isPlanMode && !isExplore {
		tools = append(tools, chatadvisor.Tool(chatadvisor.ToolOptions{Runtime: policy.advisorRuntime, GetConversationSnapshot: advisorSnapshotFn}))
		exclusiveToolNames = map[string]bool{chatadvisor.ToolName: true}
	}
	builtinToolNames := make(map[string]bool, len(tools))
	for _, t := range tools {
		builtinToolNames[t.Info().Name] = true
	}

	// Re-apply plan-mode / explore MCP filtering against fresh chat state so a
	// mid-turn PlanMode toggle on a tool step enforces the new boundary immediately.
	// Root plan-mode chats allow inline servers selected by the caller and
	// internal servers selected by coderd. All sets are nil outside plan mode,
	// so this never writes to a nil map. Every tool source below is filtered
	// against the union.
	mcpConnectConfigs, approvedPlanIDs := filterExternalMCPConfigsForTurn(policy.mcpConnectConfigs, chat.PlanMode, chat.ParentChatID)
	if isPlanMode && isRoot {
		for _, t := range slices.Concat(s.inlineMCP.tools, s.internalMCP.tools) {
			if id, ok := t.(mcpclient.MCPToolIdentifier); ok {
				approvedPlanIDs[id.MCPServerConfigID()] = struct{}{}
			}
		}
	}
	if !turnUsesMCPServers(chat) {
		mcpConnectConfigs, approvedPlanIDs = nil, map[uuid.UUID]struct{}{}
	}

	// Append sources in trust order so less trusted tools cannot replace
	// trusted tools: built-in, internal, admin, workspace, then inline.
	// Apply the plan-mode filter after all sources join.
	//
	// Exclude rejected tools from deferral so a name collision cannot hide the
	// winning tool through the rejected tool's deferral policy.
	tools = mcpclient.AppendTools(ctx, s.logger, tools, s.internalMCP.tools)
	extStart := len(tools)
	tools = mcpclient.AppendTools(ctx, s.logger, tools, s.externalMCP.tools)
	extTools := tools[extStart:]
	var wsMCPTools []fantasy.AgentTool
	if chat.WorkspaceID.Valid && !isPlanMode && !isExplore {
		wsStart := len(tools)
		tools = mcpclient.AppendTools(ctx, s.logger, tools, snap.workspaceMCPTools)
		wsMCPTools = tools[wsStart:]
	}
	mcpConfigByID := make(map[uuid.UUID]database.MCPServerConfig, len(mcpConnectConfigs))
	for _, cfg := range mcpConnectConfigs {
		mcpConfigByID[cfg.ID] = cfg
	}
	deferredCandidates := collectDeferredMCPCandidates(deferredMCPCandidateInput{
		mcpTools: extTools, workspaceMCPTools: wsMCPTools, mcpConfigByID: mcpConfigByID,
		planMode: chat.PlanMode, parentChatID: chat.ParentChatID, approvedMCPConfigIDs: approvedPlanIDs,
		includeWorkspaceTools: !isExplore,
	})
	tools = mcpclient.AppendTools(ctx, s.logger, tools, s.inlineMCP.tools)
	tools = filterToolsForTurn(tools, chat.PlanMode, chat.ParentChatID, approvedPlanIDs)
	// chatloop reads an empty active tool list as every tool, so Explore
	// children also drop the tools their allowlist blocks.
	if isExplore && !isRoot {
		tools = slices.DeleteFunc(tools, func(tool fantasy.AgentTool) bool { return !exploreToolAllowed(tool) })
	}

	var dynamicToolNames map[string]bool
	var err error
	if p.disableCallerSuppliedTools {
		if chat.DynamicTools.Valid {
			s.logger.Debug(ctx, "skipping dynamic tools: caller-supplied tools are disabled on this deployment")
		}
	} else if tools, dynamicToolNames, err = appendDynamicTools(ctx, s.logger, tools, chat.DynamicTools, chat.PlanMode, chat.Mode, p.reservedDynamicToolNames()); err != nil {
		return assembledTools{}, err
	}

	var providerTools []chatloop.ProviderTool
	if !isPlanMode && policy.resolved.callConfig.ProviderOptions != nil {
		providerTools = buildProviderTools(policy.resolved.callConfig.ProviderOptions)
		if isExplore {
			if isRoot {
				providerTools = nil
			} else {
				providerTools = slices.DeleteFunc(providerTools, func(tool chatloop.ProviderTool) bool { return tool.Definition.GetName() != "web_search" })
			}
		}
	}
	cuOpts := computerUseProviderToolOptions{isPlanModeTurn: isPlanMode, isComputerUse: isComputerUse}
	if isComputerUse {
		cuOpts.provider, cuOpts.toolVersion = policy.computerUseProvider, policy.computerUseToolVersion
		cuOpts.getWorkspaceConn, cuOpts.storeFile, cuOpts.clock, cuOpts.logger = s.workspaceCtx.getWorkspaceConn, storeAttachment, p.clock, p.logger.Named("computer_use")
	}
	if providerTools, err = appendComputerUseProviderTool(providerTools, cuOpts); err != nil {
		if isComputerUse {
			return assembledTools{}, xerrors.Errorf("register computer use provider tool for provider %q: %w", policy.computerUseProvider, err)
		}
		return assembledTools{}, err
	}

	activeToolNames := activeToolNamesForTurn(tools, chat.PlanMode, chat.ParentChatID, approvedPlanIDs)
	if isExplore {
		activeToolNames = allowedExploreToolNames(tools)
	}
	var allowInactiveTools map[string]bool
	if decideMCPToolSearch(mcpToolSearchInput{candidates: deferredCandidates, dynamicToolNames: dynamicToolNames}) {
		budget := float64(policy.resolved.dbConfig.ContextLimit) / mcpToolSearchBudgetDivisor
		findTools := chattool.FindTools(chattool.FindToolsOptions{
			Entries: deferredMCPToolEntries(deferredCandidates), SchemaTokenBudget: budget, CatalogTokenBudget: budget,
			// Calls total is counted in executeLocalTools, which also sees
			// calls rejected before the tool runs; OnCall covers only calls
			// that reach the handler or its decode.
			OnCall: func(callCtx context.Context, call chattool.FindToolsCall) {
				if call.Rejection == "" {
					p.metrics.FindToolsMatchCount.Observe(float64(call.MatchCount))
					p.metrics.FindToolsActivationsTotal.Add(float64(len(call.Activated)))
					if call.MatchCount == 0 {
						p.metrics.FindToolsEmptyTotal.Inc()
					}
				}
				// Queries and names are model output that can echo prompt
				// content, so standard logs carry only aggregate fields; raw
				// values are visible through the opt-in chat debug logging path.
				s.logger.Info(callCtx, "deferred MCP tool search",
					slog.F("query_count", len(call.Queries)), slog.F("name_count", len(call.Names)),
					slog.F("match_count", call.MatchCount), slog.F("activated_count", len(call.Activated)),
					slog.F("total_deferred", call.TotalDeferred), slog.F("rejection", call.Rejection))
			},
		})
		tools, activeToolNames, allowInactiveTools = configureDeferredMCPToolSearch(
			tools, activeToolNames, deferredCandidates, findTools,
			deriveDeferredMCPActivations(promptRows, deferredCandidates, budget),
		)
		builtinToolNames[chattool.FindToolsName] = true
	}

	toolNameToConfigID := make(map[string]uuid.UUID)
	for _, t := range tools {
		if mcpTool, ok := t.(mcpclient.MCPToolIdentifier); ok {
			toolNameToConfigID[t.Info().Name] = mcpTool.MCPServerConfigID()
		}
	}
	return assembledTools{
		tools: tools, activeTools: activeToolNames, allowInactiveTools: allowInactiveTools, providerTools: providerTools,
		dynamicToolNames: dynamicToolNames, stopAfterTools: stopAfterBehaviorTools(chat.PlanMode, chat.Mode, chat.ParentChatID),
		exclusiveToolNames: exclusiveToolNames, builtinToolNames: builtinToolNames,
		toolNameToConfigID: toolNameToConfigID, acpSubagentsAvailable: acpSubagentsAvailable,
	}, nil
}

// buildPrompt renders sanitized prompt messages, compaction prompt slice,
// pending user rows, and reasoning provenance for the current model step.
func (s *turnSession) buildPrompt(
	ctx, ownerCtx context.Context,
	chat database.Chat,
	promptRows []database.ChatMessage,
	policy stepPolicy,
	acpSubagentsAvailable bool,
) (prompt, compactionPrompt []fantasy.Message, pendingUserRows []database.ChatMessage, reasoningSource reasoningProvenance, err error) {
	p := s.server
	model, modelConfig := policy.resolved.model, policy.resolved.dbConfig
	reasoningSource = reasoningProvenance{
		ProviderIdentity: modelConfig.AIProviderID.UUID.String(),
		Model:            model.ModelID(),
		Credential:       reasoningCredential(policy.resolved.route.ProviderAuth),
	}

	// Drop provider-executed tool history produced by a different provider,
	// and OpenAI reasoning state produced by a different provider, model, or
	// credential, or before the latest rejection of that source's encrypted
	// reasoning, before building the prompt. A provider that shares another's
	// wire format (e.g. Bedrock and Anthropic) can still reject the other's
	// provider-specific blocks, so a mid-chat provider switch must not replay
	// them.
	//
	// The pending-user segment (trailing user rows the assistant has not
	// answered yet) is handled separately from here through prompt assembly: it
	// is excluded from the compaction summarizer input and replayed verbatim
	// after the compaction boundary. It must be located on the unsanitized rows
	// because sanitization can drop an assistant row that separates an
	// already-answered user message from the pending tail; locating it
	// afterwards would pull that answered message into the tail. Sanitizing
	// only the head is equivalent to sanitizing everything, since the tail is
	// user-only and the sanitizer only rewrites assistant rows.
	pendingRowsStart := pendingUserSegmentStart(promptRows)
	reasoningSource.Epoch = currentReasoningEpoch(promptRows[:pendingRowsStart], reasoningSource)
	knownOrigins := map[uuid.UUID]reasoningProvenance{
		modelConfig.ID: {ProviderIdentity: modelConfig.AIProviderID.UUID.String(), Model: modelConfig.Model},
	}
	sanitizedHead, err := p.sanitizeForeignProviderStateRows(ownerCtx, s.logger, promptRows[:pendingRowsStart], chat.OwnerID, reasoningSource, knownOrigins)
	if err != nil {
		return nil, nil, nil, reasoningProvenance{}, err
	}
	sanitizedRows := slices.Concat(sanitizedHead, promptRows[pendingRowsStart:])
	pendingRowsStart = len(sanitizedHead)

	fileResolver := p.chatFileResolver(model)
	prompt, err = chatprompt.ConvertMessagesWithFiles(ctx, sanitizedRows[:pendingRowsStart], fileResolver, s.logger, model.AcceptsFilePartMediaType, chat.WorkspaceID)
	if err != nil {
		return nil, nil, nil, reasoningProvenance{}, xerrors.Errorf("build chat prompt: %w", err)
	}
	prompt = replaceUnsupportedMedia(ctx, s.logger, prompt, model)

	var pendingPrompt []fantasy.Message
	if pendingRowsStart < len(sanitizedRows) {
		pendingPrompt, err = chatprompt.ConvertMessagesWithFiles(ctx, sanitizedRows[pendingRowsStart:], fileResolver, s.logger, model.AcceptsFilePartMediaType, chat.WorkspaceID)
		if err != nil {
			return nil, nil, nil, reasoningProvenance{}, xerrors.Errorf("build pending chat prompt tail: %w", err)
		}
		pendingPrompt = replaceUnsupportedMedia(ctx, s.logger, pendingPrompt, model)
	}

	prompt, sanitizeStats := chatsanitize.SanitizeAnthropicProviderToolHistory(model.Provider(), prompt)
	chatsanitize.LogAnthropicProviderToolSanitization(ctx, s.logger, "persisted_history_replay", model.Provider(), model.ModelID(), sanitizeStats)

	subagentInstruction := ""
	if chat.ParentChatID.Valid {
		subagentInstruction = defaultSubagentInstruction
	}
	memoryIndex := ""
	if s.snapshot.hasMemory {
		memoryIndex = chattool.FormatMemoryGuidance(s.snapshot.memoryProjectName)
	}
	prompt = buildSystemPrompt(
		prompt, subagentInstruction, s.snapshot.workspaceInstruction,
		mergeTurnSkills(s.snapshot.personalSkills, s.snapshot.orgSkills, s.snapshot.projectSkills, s.snapshot.workspaceSkills),
		memoryIndex, s.snapshot.projectInstructions, s.snapshot.resolvedUserPrompt,
		systemPromptBehaviorContext{
			planMode: chat.PlanMode, chatMode: chat.Mode, planModeInstructions: s.snapshot.planModeInstructions,
			isRootChat: !chat.ParentChatID.Valid, acpSubagentsAvailable: acpSubagentsAvailable,
		},
	)
	if policy.advisorRuntime != nil {
		prompt = chatprompt.InsertSystem(prompt, chatadvisor.ParentGuidanceBlock)
	}
	prompt = renderPlanPathPrompt(prompt, s.snapshot.planPathBlock)

	compactionPrompt = prompt
	pendingUserRows = sanitizedRows[pendingRowsStart:]
	if len(pendingUserRows) == 0 || len(pendingPrompt) == 0 {
		pendingUserRows = nil
	}
	// Full slice expression: appending the tail must not share the head's
	// backing array with the summarizer input.
	prompt = append(prompt[:len(prompt):len(prompt)], pendingPrompt...)
	if pendingUserRows == nil {
		compactionPrompt = prompt
	}
	return prompt, compactionPrompt, pendingUserRows, reasoningSource, nil
}

func (s *turnSession) debugSeed(policy stepPolicy, promptRows []database.ChatMessage) (*generationDebug, *chatdebug.Service, int64, error) {
	triggerMessageID, historyTipMessageID, triggerLabel := deriveChatDebugSeed(promptRows)
	debugSvc := s.server.existingDebugService()
	if !policy.resolved.debugEnabled {
		return nil, debugSvc, historyTipMessageID, nil
	}
	if debugSvc == nil {
		return nil, nil, 0, xerrors.New("chat debug service missing after enablement check")
	}
	return &generationDebug{
		Enabled: true, Service: debugSvc, Provider: policy.resolved.resolvedProvider, Model: policy.resolved.resolvedModel,
		TriggerMessageID: triggerMessageID, HistoryTipMessageID: historyTipMessageID, TriggerLabel: triggerLabel,
		ModelConfig: policy.resolved.dbConfig,
	}, debugSvc, historyTipMessageID, nil
}

func (s *turnSession) makeEnvironment(
	chat database.Chat,
	userMsgs []database.ChatMessage,
	policy stepPolicy,
	assembled assembledTools,
	prompt []fantasy.Message,
	reasoningSource reasoningProvenance,
	compaction *generationCompaction,
	debug *generationDebug,
) turnEnvironment {
	return turnEnvironment{
		Chat: chat, Messages: userMsgs, Model: policy.resolved.model, Prompt: prompt,
		Tools: assembled.tools, ActiveTools: assembled.activeTools, AllowInactiveTools: assembled.allowInactiveTools,
		ProviderTools: assembled.providerTools, ModelBuildOptions: policy.modelOpts,
		ResolvedProvider: policy.resolved.resolvedProvider, ReasoningProvenance: reasoningSource,
		ReasoningRejected: policy.resolved.reasoningRejected, StageModel: policy.resolved.stageModel(),
		ModelConfigID: policy.resolved.dbConfig.ID, CallTemplate: policy.resolved.newCall(),
		ContextLimitFallback: policy.resolved.dbConfig.ContextLimit, DynamicToolNames: assembled.dynamicToolNames,
		StopAfterTools: assembled.stopAfterTools, ExclusiveToolNames: assembled.exclusiveToolNames,
		BuiltinToolNames: assembled.builtinToolNames, ToolNameToConfigID: assembled.toolNameToConfigID,
		MaxSteps: s.server.chatLimits.MaxStepsPerTurn, Compaction: compaction, Debug: debug,
	}
}

func (s *turnSession) prepareModelStep(
	ctx context.Context,
	chat database.Chat,
	userMsgs, promptRows []database.ChatMessage,
	recordMCP func(context.Context, database.Chat, *generationDebug, []mcpclient.ConnectSummary),
	recordStageModel func(chatloop.StageModel),
) (turnEnvironment, error) {
	prepStart := s.server.clock.Now()
	defer func() {
		if d := s.server.clock.Since(prepStart); d >= slowPrepareThreshold {
			s.logger.Warn(ctx, "slow generation preparation", slog.F("duration", d))
		}
	}()

	s.updateChat(chat)
	ownerCtx, policy, err := s.refreshPolicy(ctx, chat, userMsgs, recordStageModel)
	if err != nil {
		return turnEnvironment{}, err
	}
	debug, debugSvc, historyTipID, err := s.debugSeed(policy, promptRows)
	if err != nil {
		return turnEnvironment{}, err
	}
	// Record connect outcomes before acting on any later preparation error so
	// attempts that fail after connecting still record in the debug run.
	if debug != nil && recordMCP != nil && len(policy.mcpSummaries) > 0 {
		recordMCP(ctx, chat, debug, policy.mcpSummaries)
	}
	if err := s.ensureTurnSnapshot(ctx, ownerCtx, policy.ownerSubject, chat); err != nil {
		return turnEnvironment{}, err
	}
	refreshedChat := s.refreshedChat(chat)

	var advisorPrompt []fantasy.Message
	assembled, err := s.assembleTools(ctx, refreshedChat, promptRows, policy, func() []fantasy.Message {
		return stripAdvisorGuidanceBlock(slices.Clone(advisorPrompt))
	})
	if err != nil {
		return turnEnvironment{}, err
	}
	prompt, compactionPrompt, pendingUserRows, reasoningSource, err := s.buildPrompt(
		ctx, ownerCtx, refreshedChat, promptRows, policy, assembled.acpSubagentsAvailable,
	)
	if err != nil {
		return turnEnvironment{}, err
	}
	// The advisor reads the transcript as text. Replayed OpenAI reasoning can
	// be foreign to the advisor model, and textualized tool calls would leave
	// it without its required following item.
	if policy.advisorRuntime != nil {
		advisorPrompt = dropOpenAIReasoningParts(ctx, s.logger, prompt)
	}
	toolDefs := chatloop.BuildToolDefinitions(assembled.tools, assembled.activeTools, assembled.providerTools)
	compaction, err := s.resolveCompaction(ownerCtx, refreshedChat, promptRows, compactionPrompt, pendingUserRows, policy.resolved, toolDefs, debugSvc, historyTipID)
	if err != nil {
		return turnEnvironment{}, err
	}
	return s.makeEnvironment(refreshedChat, userMsgs, policy, assembled, prompt, reasoningSource, compaction, debug), nil
}

func (s *turnSession) prepareToolStep(
	ctx context.Context,
	chat database.Chat,
	userMsgs, promptRows []database.ChatMessage,
	pendingCalls []fantasy.ToolCallContent,
	recordMCP func(context.Context, database.Chat, *generationDebug, []mcpclient.ConnectSummary),
	recordStageModel func(chatloop.StageModel),
) (turnEnvironment, error) {
	if !s.hasPolicy {
		return s.prepareModelStep(ctx, chat, userMsgs, promptRows, recordMCP, recordStageModel)
	}
	s.updateChat(chat)
	policy := s.latestPolicy
	needsMCP := s.batchMayCallMCP(pendingCalls)
	needsAdvisor := batchCallsTool(pendingCalls, chatadvisor.ToolName)

	ownerCtx := ctx
	if needsMCP || needsAdvisor || policy.ownerSubject.ID == "" {
		freshOwnerCtx, ownerSubject, err := s.server.loadChatOwner(ctx, chat.OwnerID)
		if err != nil {
			return turnEnvironment{}, err
		}
		ownerCtx = freshOwnerCtx
		policy.ownerSubject = ownerSubject
	} else {
		ownerCtx = withChatOwner(ctx, chat.OwnerID, policy.ownerSubject)
	}
	if needsMCP {
		if err := s.refreshMCPPolicies(ctx, ownerCtx, chat, &policy); err != nil {
			return turnEnvironment{}, err
		}
		if debug, _, _, dbgErr := s.debugSeed(policy, promptRows); dbgErr == nil && debug != nil && recordMCP != nil && len(policy.mcpSummaries) > 0 {
			recordMCP(ctx, chat, debug, policy.mcpSummaries)
		}
	}
	if needsAdvisor {
		apiKeyID, err := s.server.ensureSyntheticAPIKeyID(ctx, chat.OwnerID)
		if err != nil {
			return turnEnvironment{}, xerrors.Errorf("ensure synthetic API key: %w", err)
		}
		policy.modelOpts.ActiveAPIKeyID = apiKeyID
		if err := s.refreshAdvisorRuntime(ctx, ownerCtx, chat, userMsgs, &policy); err != nil {
			return turnEnvironment{}, err
		}
	}
	s.latestPolicy = policy
	if err := s.ensureTurnSnapshot(ctx, ownerCtx, policy.ownerSubject, chat); err != nil {
		return turnEnvironment{}, err
	}
	refreshedChat := s.refreshedChat(chat)

	var acpAvailable bool
	assembled, err := s.assembleTools(ctx, refreshedChat, promptRows, policy, func() []fantasy.Message {
		prompt, _, _, _, buildErr := s.buildPrompt(ctx, ownerCtx, refreshedChat, promptRows, policy, acpAvailable)
		if buildErr != nil {
			s.logger.Warn(ctx, "failed to build advisor conversation snapshot", slog.Error(buildErr))
			return nil
		}
		// The advisor reads the transcript as text; drop OpenAI reasoning parts
		// that can be foreign to the advisor model or orphaned after textualization.
		return stripAdvisorGuidanceBlock(dropOpenAIReasoningParts(ctx, s.logger, prompt))
	})
	if err != nil {
		return turnEnvironment{}, err
	}
	acpAvailable = assembled.acpSubagentsAvailable
	reasoningSource := reasoningProvenance{
		ProviderIdentity: policy.resolved.dbConfig.AIProviderID.UUID.String(),
		Model:            policy.resolved.model.ModelID(),
		Credential:       reasoningCredential(policy.resolved.route.ProviderAuth),
	}
	return s.makeEnvironment(refreshedChat, userMsgs, policy, assembled, nil, reasoningSource, nil, nil), nil
}

func (s *turnSession) resolveCompaction(
	ownerCtx context.Context,
	chat database.Chat,
	promptRows []database.ChatMessage,
	compactionPrompt []fantasy.Message,
	pendingUserRows []database.ChatMessage,
	resolved resolvedModelCall,
	toolDefinitions []fantasy.Tool,
	debugSvc *chatdebug.Service,
	historyTipMessageID int64,
) (*generationCompaction, error) {
	p := s.server
	modelConfig := resolved.dbConfig
	effectiveThreshold := modelConfig.CompressionThreshold
	if thresholdOverride, ok, err := p.resolveUserCompactionThreshold(ownerCtx, chat.OwnerID, modelConfig.ID); err != nil {
		return nil, err
	} else if ok {
		effectiveThreshold = thresholdOverride
	}
	chatTrigger := compactionTrigger{thresholdPercent: effectiveThreshold, contextLimit: modelConfig.ContextLimit}
	resolvedOverride, err := p.resolveModelOverride(ownerCtx, modelOverrideSpec{
		context: compactionOverrideContext, ownerID: chat.OwnerID, organizationID: chat.OrganizationID,
	})
	if err != nil {
		return nil, err
	}
	binding, bindingSource := chatTrigger, compactionTriggerSourceChat
	var compactionOverride *resolvedModelOverride
	var otherTrigger compactionTrigger
	if resolvedOverride.Set {
		overrideTrigger := compactionTrigger{thresholdPercent: compactionOverrideWindowPercent, contextLimit: resolvedOverride.Config.ContextLimit}
		compactionOverride, otherTrigger = &resolvedOverride, overrideTrigger
		bindingSource = bindingCompactionTriggerSource(chatTrigger, overrideTrigger)
		if bindingSource == compactionTriggerSourceOrganization {
			binding, otherTrigger = overrideTrigger, chatTrigger
		}
	}
	stepUsage := latestPromptUsage(promptRows)
	return &generationCompaction{
		Override: compactionOverride, TriggerSource: bindingSource, OtherTrigger: otherTrigger,
		ChatModelConfig: modelConfig, Required: shouldCompactPromptUsage(stepUsage, binding.contextLimit, binding.thresholdPercent),
		PendingUserRows: pendingUserRows,
		// The options carry the chat model; generateCompaction swaps in the
		// override client when one is configured.
		Options: chatloop.GenerateCompactionOptions{
			Model: resolved.model.LanguageModel(), Messages: compactionPrompt,
			ThresholdPercent: binding.thresholdPercent, ContextLimit: binding.contextLimit,
			ContextLimitFallback: binding.contextLimit, ChatContextLimit: modelConfig.ContextLimit,
			ToolCallID: "chat_summarized_" + uuid.NewString(), ToolName: "chat_summarized",
			DebugSvc: debugSvc, ChatID: chat.ID, HistoryTipMessageID: historyTipMessageID,
			ResolvedProvider: resolved.resolvedProvider, ResolvedModel: resolved.resolvedModel,
			ModelConfigID: modelConfig.ID, StepUsage: stepUsage,
			SummaryCall: compactionSummaryCall(resolved), ToolDefinitions: toolDefinitions,
		},
	}, nil
}

func (s *turnSession) batchMayCallMCP(calls []fantasy.ToolCallContent) bool {
	if len(calls) == 0 {
		return false
	}
	mcpNames := make(map[string]struct{}, len(s.externalMCP.tools)+len(s.inlineMCP.tools)+len(s.internalMCP.tools))
	for _, t := range slices.Concat(s.externalMCP.tools, s.inlineMCP.tools, s.internalMCP.tools) {
		mcpNames[t.Info().Name] = struct{}{}
	}
	return slices.ContainsFunc(calls, func(c fantasy.ToolCallContent) bool {
		_, ok := mcpNames[c.ToolName]
		return ok
	})
}

func batchCallsTool(calls []fantasy.ToolCallContent, toolName string) bool {
	return slices.ContainsFunc(calls, func(c fantasy.ToolCallContent) bool {
		return c.ToolName == toolName
	})
}

func digestJSON(v any) [sha256.Size]byte {
	raw, err := json.Marshal(v)
	if err != nil {
		// All callers pass JSON-serializable database/MCP structs; return a
		// random digest on unexpected error so the cache never reuses a stale session.
		id := uuid.New()
		return sha256.Sum256(id[:])
	}
	return sha256.Sum256(raw)
}

func externalMCPDigest(
	configs []database.MCPServerConfig,
	tokens []database.MCPServerUserToken,
	oidcToken string,
	coderHeaders map[string]string,
) [sha256.Size]byte {
	sortedConfigs := slices.Clone(configs)
	slices.SortFunc(sortedConfigs, func(a, b database.MCPServerConfig) int { return cmp.Compare(a.ID.String(), b.ID.String()) })
	want := make(map[uuid.UUID]struct{}, len(sortedConfigs))
	for _, c := range sortedConfigs {
		want[c.ID] = struct{}{}
	}
	matchingTokens := make([]database.MCPServerUserToken, 0, len(tokens))
	for _, t := range tokens {
		if _, ok := want[t.MCPServerConfigID]; ok {
			matchingTokens = append(matchingTokens, t)
		}
	}
	slices.SortFunc(matchingTokens, func(a, b database.MCPServerUserToken) int {
		return cmp.Compare(a.MCPServerConfigID.String(), b.MCPServerConfigID.String())
	})
	return digestJSON(struct {
		C []database.MCPServerConfig
		T []database.MCPServerUserToken
		O string
		H map[string]string
	}{C: sortedConfigs, T: matchingTokens, O: oidcToken, H: coderHeaders})
}

func inlineMCPDigest(servers []mcpclient.Server, coderHeaders map[string]string) [sha256.Size]byte {
	sorted := slices.Clone(servers)
	slices.SortFunc(sorted, func(a, b mcpclient.Server) int { return cmp.Compare(a.ID.String(), b.ID.String()) })
	return digestJSON(struct {
		S []mcpclient.Server
		H map[string]string
	}{S: sorted, H: coderHeaders})
}
