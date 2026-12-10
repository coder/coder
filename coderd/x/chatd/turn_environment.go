package chatd

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/fantasy"
	"charm.land/fantasy/providers/anthropic"
	"github.com/google/uuid"
	"github.com/sqlc-dev/pqtype"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/x/chatd/agentselect"
	"github.com/coder/coder/v2/coderd/x/chatd/chatloop"
	"github.com/coder/coder/v2/coderd/x/chatd/chatopenai"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/coderd/x/chatd/mcpclient"
	skillspkg "github.com/coder/coder/v2/coderd/x/skills"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

// turnEnvironment is everything one generation step needs: the chat
// snapshot, model call, prompt, toolset, and compaction inputs.
type turnEnvironment struct {
	Chat     database.Chat
	Messages []database.ChatMessage

	Model              chatprovider.Model
	Prompt             []fantasy.Message
	Tools              []fantasy.AgentTool
	ActiveTools        []string
	AllowInactiveTools map[string]bool
	ProviderTools      []chatloop.ProviderTool
	ModelBuildOptions  modelBuildOptions

	// ResolvedProvider is the configured provider identity used to label
	// user-facing errors. See chatloop.GenerateAssistantOptions.ErrorProvider.
	ResolvedProvider    string
	ReasoningProvenance reasoningProvenance
	// ReasoningRejected reports whether the provider rejected the
	// encrypted reasoning replayed into this step's model call.
	ReasoningRejected *atomic.Bool

	StageModel chatloop.StageModel

	ModelConfigID        uuid.UUID
	CallTemplate         fantasy.Call
	ContextLimitFallback int64

	DynamicToolNames   map[string]bool
	StopAfterTools     map[string]struct{}
	ExclusiveToolNames map[string]bool
	BuiltinToolNames   map[string]bool
	ToolNameToConfigID map[string]uuid.UUID

	MaxSteps   int
	Compaction *generationCompaction

	Debug *generationDebug

	cleanup func()
}

// Close releases the MCP connections and workspace state the step opened.
func (p turnEnvironment) Close() {
	if p.cleanup != nil {
		p.cleanup()
	}
}

// stepReasoningProvenance returns the provenance to stamp on the step's
// reasoning. A rejection starts the provider's next epoch, so later steps
// leave out the reasoning the rejected call replayed.
func (p turnEnvironment) stepReasoningProvenance() reasoningProvenance {
	provenance := p.ReasoningProvenance
	if p.ReasoningRejected != nil && p.ReasoningRejected.Load() {
		provenance.Epoch++
	}
	return provenance
}

// effectiveMCPServerConfigs loads the chat's stored selection plus
// owner-readable Force On configs at generation time, so stored lists
// predating enforcement cannot dodge the policy (Cure53 CDM-02-010).
// Explore chats keep their immutable spawn-time snapshot instead.
func (p *Server) effectiveMCPServerConfigs(
	ctx context.Context,
	chat database.Chat,
) ([]database.MCPServerConfig, error) {
	var configs []database.MCPServerConfig
	if len(chat.MCPServerIDs) > 0 {
		var err error
		configs, err = enabledMCPServerConfigsForChatOrg(ctx, p.db, chat.OrganizationID, chat.MCPServerIDs)
		if err != nil {
			return nil, err
		}
	}
	if isExploreSubagentMode(chat.Mode) {
		return configs, nil
	}
	forced, err := forcedMCPServerConfigsForOwner(ctx, p.db, chat.OrganizationID, chat.OwnerID)
	if err != nil {
		// Fail closed: running the turn without the forced set would
		// silently bypass a security policy.
		return nil, err
	}
	seen := make(map[uuid.UUID]struct{}, len(configs))
	for _, cfg := range configs {
		seen[cfg.ID] = struct{}{}
	}
	for _, cfg := range forced {
		if _, ok := seen[cfg.ID]; !ok {
			configs = append(configs, cfg)
		}
	}
	return configs, nil
}

func (p *Server) buildTurnEnvironment(
	ctx context.Context,
	input generationPrepareInput,
) (env turnEnvironment, err error) {
	promptRows, err := p.db.GetChatMessagesForPromptByChatID(ctx, input.Chat.ID)
	if err != nil {
		return turnEnvironment{}, xerrors.Errorf("get chat messages for prompt: %w", err)
	}
	sess := newTurnSession(p, input.Chat)
	defer func() {
		if err != nil {
			sess.Close()
		}
	}()
	env, err = sess.prepareModelStep(
		ctx,
		input.Chat,
		input.Messages,
		promptRows,
		input.RecordMCPConnectSummaries,
		input.RecordStageModel,
	)
	if err != nil {
		return turnEnvironment{}, err
	}
	env.cleanup = sess.Close
	return env, nil
}

// mcpConnectOutcome returns an error only when no server connected.
func mcpConnectOutcome(summaries []mcpclient.ConnectSummary) (connected, failed int, err error) {
	var failures []string
	for _, summary := range summaries {
		switch summary.Outcome {
		case mcpclient.ConnectOutcomeConnected, mcpclient.ConnectOutcomeNoTools:
			connected++
		default:
			failed++
			reason := cmp.Or(summary.Error, string(summary.Outcome))
			failures = append(failures, summary.Slug+": "+reason)
		}
	}
	if failed > 0 && connected == 0 {
		return connected, failed, xerrors.Errorf("no MCP server connected: %s", strings.Join(failures, "; "))
	}
	return connected, failed, nil
}

func latestPromptUsage(messages []database.ChatMessage) fantasy.Usage {
	for i := len(messages) - 1; i >= 0; i-- {
		usage := usageFromMessage(messages[i])
		if usage != (fantasy.Usage{}) {
			return usage
		}
	}
	return fantasy.Usage{}
}

// compactionOverrideWindowPercent leaves the rest of the override's window as
// headroom for the summary prompt and summary. It is a target margin, not a
// guarantee: the trigger reads the previous step's prompt usage.
const compactionOverrideWindowPercent = int32(80)

type compactionTrigger struct {
	thresholdPercent int32
	contextLimit     int64
}

func (t compactionTrigger) enabled() bool {
	return t.thresholdPercent >= 0 && t.thresholdPercent < chatloop.CompactionDisabledThresholdPercent && t.contextLimit > 0
}

func (t compactionTrigger) point() float64 {
	return float64(t.contextLimit) * float64(t.thresholdPercent) / 100
}

type compactionTriggerSource string

const (
	compactionTriggerSourceChat         compactionTriggerSource = "chat"
	compactionTriggerSourceOrganization compactionTriggerSource = "organization"
)

// bindingCompactionTriggerSource returns the trigger that fires first on the
// same prompt usage. A disabled override yields chat, a disabled chat trigger
// yields organization, and otherwise the lower token point binds, with ties to
// chat.
func bindingCompactionTriggerSource(chat, override compactionTrigger) compactionTriggerSource {
	switch {
	case !override.enabled():
		return compactionTriggerSourceChat
	case !chat.enabled():
		return compactionTriggerSourceOrganization
	case override.point() < chat.point():
		return compactionTriggerSourceOrganization
	default:
		return compactionTriggerSourceChat
	}
}

func shouldCompactPromptUsage(usage fantasy.Usage, contextLimit int64, thresholdPercent int32) bool {
	if !(compactionTrigger{thresholdPercent: thresholdPercent, contextLimit: contextLimit}).enabled() {
		return false
	}
	contextTokens := contextTokensFromUsage(usage)
	if contextTokens <= 0 {
		return false
	}
	usagePercent := (float64(contextTokens) / float64(contextLimit)) * 100
	return usagePercent >= float64(thresholdPercent)
}

func contextTokensFromUsage(usage fantasy.Usage) int64 {
	total := int64(0)
	hasContextTokens := false
	if usage.InputTokens > 0 {
		total += usage.InputTokens
		hasContextTokens = true
	}
	if usage.CacheReadTokens > 0 {
		total += usage.CacheReadTokens
		hasContextTokens = true
	}
	if usage.CacheCreationTokens > 0 {
		total += usage.CacheCreationTokens
		hasContextTokens = true
	}
	if !hasContextTokens && usage.TotalTokens > 0 {
		total = usage.TotalTokens
	}
	return total
}

func (p *Server) afterInterruptionOutcome(
	ctx context.Context,
	outcome interruptionOutcome,
) error {
	chat := outcome.Chat
	logger := p.logger.With(slog.F("chat_id", chat.ID), slog.F("owner_id", chat.OwnerID))

	if outcome.Kind == runnerActionKindFinishInterruption && !chat.ParentChatID.Valid {
		p.clearLastTurnSummaryAsync(context.WithoutCancel(ctx), chat, logger)
	}
	return nil
}

func (p *Server) afterGenerationOutcome(
	ctx context.Context,
	outcome generationOutcome,
) error {
	chat := outcome.Chat
	logger := p.logger.With(slog.F("chat_id", chat.ID), slog.F("owner_id", chat.OwnerID))

	switch outcome.Kind {
	case runnerActionKindFinishTurn:
		finalizeCtx := context.WithoutCancel(ctx)
		runResult := p.deriveFinalTurnRunResultFromOutcome(finalizeCtx, outcome, logger)
		p.maybeFinalizeTurnStatusLabelAndPush(finalizeCtx, chat, chat.Status, "", runResult, logger)
	case runnerActionKindFinishError:
		p.maybeFinalizeTurnStatusLabelAndPush(context.WithoutCancel(ctx), chat, chat.Status, outcome.LastError, runChatResult{}, logger)
	case runnerActionKindEnterRequiresAction:
		p.maybeFinalizeTurnStatusLabelAndPush(context.WithoutCancel(ctx), chat, chat.Status, "", runChatResult{}, logger)
	}
	return nil
}

// deriveFinalTurnRunResult rebuilds the inputs needed to generate the
// end-of-turn status label directly from persisted state.
func (p *Server) deriveFinalTurnRunResult(
	ctx context.Context,
	chat database.Chat,
	logger slog.Logger,
) runChatResult {
	return p.deriveFinalTurnRunResultFromOutcome(ctx, generationOutcome{Chat: chat}, logger)
}

func (p *Server) deriveFinalTurnRunResultFromOutcome(
	ctx context.Context,
	outcome generationOutcome,
	logger slog.Logger,
) runChatResult {
	chat := outcome.Chat
	// generateFinalTurnStatusLabel only produces a model-generated label
	// for a finished root chat turn, so skip the model resolution and history
	// read otherwise.
	if !turnFinished(chat.Status) || chat.ParentChatID.Valid {
		return runChatResult{}
	}

	promptRows := outcome.PromptRows
	if !outcome.HasPromptRows {
		var err error
		promptRows, err = p.db.GetChatMessagesForPromptByChatID(ctx, chat.ID)
		if err != nil {
			logger.Warn(ctx, "derive final turn status label: load prompt rows", slog.Error(err))
			return runChatResult{}
		}
	}
	triggerMessageID, historyTipMessageID, _ := deriveChatDebugSeed(promptRows)
	finalAssistantText := latestAssistantText(promptRows)
	if finalAssistantText == "" {
		return runChatResult{}
	}

	apiKeyID := outcome.APIKeyID
	if apiKeyID == "" {
		var err error
		apiKeyID, err = p.ensureSyntheticAPIKeyID(ctx, chat.OwnerID)
		if err != nil {
			logger.Warn(ctx, "derive final turn status label: ensure synthetic API key", slog.Error(err))
			return runChatResult{FinalAssistantText: finalAssistantText, TriggerMessageID: triggerMessageID, HistoryTipMessageID: historyTipMessageID}
		}
	}
	modelOpts := modelBuildOptions{ActiveAPIKeyID: apiKeyID}
	resolved, err := p.resolveQuickgenModel(ctx, "turn_status_label", chat, modelOpts)
	if err != nil {
		// Preserve the text and IDs for the generic-label fallback.
		logger.Warn(ctx, "derive final turn status label: resolve model", slog.Error(err))
		return runChatResult{
			FinalAssistantText:  finalAssistantText,
			TriggerMessageID:    triggerMessageID,
			HistoryTipMessageID: historyTipMessageID,
		}
	}

	return runChatResult{
		FinalAssistantText:  finalAssistantText,
		StatusLabelCall:     &resolved,
		TriggerMessageID:    triggerMessageID,
		HistoryTipMessageID: historyTipMessageID,
	}
}

// latestAssistantText returns the trimmed text of the most recent assistant
// message. It mirrors the FinalAssistantText that buildCommitStepMessages
// produced from the freshly generated step, making persisted history the
// single source of truth for the turn status label input.
func latestAssistantText(messages []database.ChatMessage) string {
	for i := len(messages) - 1; i >= 0; i-- {
		if messages[i].Role != database.ChatMessageRoleAssistant {
			continue
		}
		parts, err := chatprompt.ParseContent(messages[i])
		if err != nil {
			return ""
		}
		return strings.TrimSpace(textFromParts(parts))
	}
	return ""
}

// ACLs are deliberately not re-checked: revocation blocks new selection but
// leaves already-selected servers usable, like template ACLs for running
// workspaces. Disabling or deleting the config cuts off existing chats.
func enabledMCPServerConfigsForChatOrg(
	ctx context.Context,
	db database.Store,
	organizationID uuid.UUID,
	ids []uuid.UUID,
) ([]database.MCPServerConfig, error) {
	configs, err := db.GetEnabledMCPServerConfigsByOrganizationAndIDs(ctx, database.GetEnabledMCPServerConfigsByOrganizationAndIDsParams{
		OrganizationID: organizationID,
		IDs:            ids,
	})
	if err != nil {
		return nil, xerrors.Errorf("get enabled MCP server configs for organization: %w", err)
	}
	return configs, nil
}

type turnWorkspaceContext struct {
	server           *Server
	chatStateMu      *sync.Mutex
	currentChat      *database.Chat
	loadChatSnapshot func(context.Context, uuid.UUID) (database.Chat, error)

	mu                sync.Mutex
	agent             database.WorkspaceAgent
	agentLoaded       bool
	conn              workspacesdk.AgentConn
	releaseConn       func()
	cachedWorkspaceID uuid.NullUUID
}

func (c *turnWorkspaceContext) close() {
	c.clearCachedWorkspaceState()
}

func (c *turnWorkspaceContext) clearCachedWorkspaceState() {
	c.mu.Lock()
	releaseConn := c.releaseConn
	c.agent = database.WorkspaceAgent{}
	c.agentLoaded = false
	c.conn = nil
	c.releaseConn = nil
	c.cachedWorkspaceID = uuid.NullUUID{}
	c.mu.Unlock()

	if releaseConn != nil {
		releaseConn()
	}
}

func (c *turnWorkspaceContext) setCurrentChat(chat database.Chat) {
	c.chatStateMu.Lock()
	*c.currentChat = chat
	c.chatStateMu.Unlock()
}

func (c *turnWorkspaceContext) currentChatSnapshot() database.Chat {
	c.chatStateMu.Lock()
	chatSnapshot := *c.currentChat
	c.chatStateMu.Unlock()
	return chatSnapshot
}

func (c *turnWorkspaceContext) selectWorkspace(chat database.Chat) {
	c.setCurrentChat(chat)
	c.clearCachedWorkspaceState()
}

func (c *turnWorkspaceContext) currentWorkspaceMatches(expected uuid.NullUUID) (database.Chat, bool) {
	chatSnapshot := c.currentChatSnapshot()
	return chatSnapshot, nullUUIDEqual(chatSnapshot.WorkspaceID, expected)
}

func (c *turnWorkspaceContext) trackWorkspaceUsage(ctx context.Context, chatSnapshot database.Chat) {
	if c.server == nil || !chatSnapshot.WorkspaceID.Valid {
		return
	}
	logger := c.server.logger.With(
		slog.F("chat_id", chatSnapshot.ID),
		slog.F("owner_id", chatSnapshot.OwnerID),
	)
	c.server.trackWorkspaceUsage(ctx, chatSnapshot.ID, chatSnapshot.WorkspaceID, logger)
}

func nullUUIDEqual(left, right uuid.NullUUID) bool {
	if left.Valid != right.Valid {
		return false
	}
	if !left.Valid {
		return true
	}
	return left.UUID == right.UUID
}

func (c *turnWorkspaceContext) persistBuildAgentBinding(
	ctx context.Context,
	chatSnapshot database.Chat,
	buildID uuid.UUID,
	agentID uuid.UUID,
) (database.Chat, error) {
	// If the chat was rebound to a different agent (e.g. a workspace rebuild
	// produced a new agent), re-pin its context to the new agent so it stops
	// injecting the previous agent's resources. Workspace lifecycle tools clear
	// the agent binding while preserving the pin, so a missing prior agent also
	// requires a re-pin when pinned context exists. The binding and the re-pin
	// commit together: a committed binding without its re-pin would never be
	// retried, because the next turn sees no agent change. The pinned context
	// fields on updatedChat are background state, reloaded on the next
	// snapshot fetch.
	hasStaleUnboundContext := !chatSnapshot.AgentID.Valid && chatSnapshot.ContextAggregateHash != nil
	needsRepin := hasStaleUnboundContext || (chatSnapshot.AgentID.Valid && chatSnapshot.AgentID.UUID != agentID)
	var updatedChat database.Chat
	err := database.ReadModifyUpdate(c.server.db, func(tx database.Store) error {
		var err error
		updatedChat, err = tx.UpdateChatBuildAgentBinding(
			ctx,
			database.UpdateChatBuildAgentBindingParams{
				ID: chatSnapshot.ID,
				BuildID: uuid.NullUUID{
					UUID:  buildID,
					Valid: true,
				},
				AgentID: uuid.NullUUID{
					UUID:  agentID,
					Valid: true,
				},
			},
		)
		if err != nil {
			return xerrors.Errorf("update chat build/agent binding: %w", err)
		}
		if !needsRepin {
			return nil
		}
		//nolint:gocritic // Chatd re-pins chats it does not own as the daemon subject.
		if err := repinChatContext(dbauthz.AsChatd(ctx), tx, chatSnapshot.ID, uuid.NullUUID{UUID: agentID, Valid: true}); err != nil {
			return xerrors.Errorf("re-pin chat context after agent rebind: %w", err)
		}
		return nil
	})
	if err != nil {
		return chatSnapshot, err
	}

	c.setCurrentChat(updatedChat)
	return updatedChat, nil
}

func (c *turnWorkspaceContext) getWorkspaceAgent(ctx context.Context) (database.WorkspaceAgent, error) {
	_, agent, err := c.ensureWorkspaceAgent(ctx)
	return agent, err
}

func (c *turnWorkspaceContext) ensureWorkspaceAgent(
	ctx context.Context,
) (database.Chat, database.WorkspaceAgent, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.agentLoaded {
		chatSnapshot := c.currentChatSnapshot()
		if nullUUIDEqual(c.cachedWorkspaceID, chatSnapshot.WorkspaceID) {
			return chatSnapshot, c.agent, nil
		}
		c.agent = database.WorkspaceAgent{}
		c.agentLoaded = false
	}

	return c.loadWorkspaceAgentLocked(ctx)
}

func (c *turnWorkspaceContext) loadWorkspaceAgentLocked(
	ctx context.Context,
) (database.Chat, database.WorkspaceAgent, error) {
	chatSnapshot := c.currentChatSnapshot()

	for attempt := 0; attempt < 2; attempt++ {
		if !chatSnapshot.WorkspaceID.Valid {
			refreshedChat, refreshErr := refreshChatWorkspaceSnapshot(
				ctx,
				chatSnapshot,
				c.loadChatSnapshot,
			)
			if refreshErr != nil {
				return chatSnapshot, database.WorkspaceAgent{}, refreshErr
			}
			if refreshedChat.WorkspaceID.Valid {
				c.setCurrentChat(refreshedChat)
				chatSnapshot = refreshedChat
			}
		}

		if !chatSnapshot.WorkspaceID.Valid {
			return chatSnapshot, database.WorkspaceAgent{}, errChatHasNoWorkspace
		}

		// A soft-deleted workspace keeps its agent rows, so the bound agent
		// would otherwise be dialed and fail as merely unreachable.
		ws, err := c.server.db.GetWorkspaceByID(ctx, chatSnapshot.WorkspaceID.UUID)
		if xerrors.Is(err, sql.ErrNoRows) {
			return chatSnapshot, database.WorkspaceAgent{}, xerrors.Errorf("load workspace: %w", errChatWorkspaceDeleted)
		}
		if err != nil {
			return chatSnapshot, database.WorkspaceAgent{}, xerrors.Errorf(
				"load workspace: %w. %s", err, chattool.WorkspaceUnavailableHint,
			)
		}
		if ws.Deleted {
			// A concurrent create_workspace may have rebound the chat
			// while the row was read; resolve the replacement instead.
			latestChat, workspaceMatches := c.currentWorkspaceMatches(chatSnapshot.WorkspaceID)
			if !workspaceMatches {
				chatSnapshot = latestChat
				continue
			}
			return chatSnapshot, database.WorkspaceAgent{}, errChatWorkspaceDeleted
		}

		if chatSnapshot.AgentID.Valid {
			agent, err := c.server.db.GetWorkspaceAgentByID(ctx, chatSnapshot.AgentID.UUID)
			if err == nil {
				latestChat, workspaceMatches := c.currentWorkspaceMatches(chatSnapshot.WorkspaceID)
				if !workspaceMatches {
					chatSnapshot = latestChat
					continue
				}
				c.agent = agent
				c.agentLoaded = true
				c.cachedWorkspaceID = chatSnapshot.WorkspaceID
				return chatSnapshot, c.agent, nil
			}
			if !xerrors.Is(err, sql.ErrNoRows) {
				return chatSnapshot, database.WorkspaceAgent{}, xerrors.Errorf("get bound workspace agent: %w", err)
			}
		}

		agents, err := c.server.db.GetWorkspaceAgentsInLatestBuildByWorkspaceID(
			ctx,
			chatSnapshot.WorkspaceID.UUID,
		)
		if err != nil {
			return chatSnapshot, database.WorkspaceAgent{}, xerrors.Errorf(
				"get workspace agents in latest build: %w",
				err,
			)
		}
		if len(agents) == 0 {
			return chatSnapshot, database.WorkspaceAgent{}, errChatHasNoWorkspaceAgent
		}
		selected, err := agentselect.FindChatAgent(agents)
		if err != nil {
			return chatSnapshot, database.WorkspaceAgent{}, xerrors.Errorf(
				"find chat agent: %w",
				err,
			)
		}

		build, err := c.server.db.GetLatestWorkspaceBuildByWorkspaceID(ctx, chatSnapshot.WorkspaceID.UUID)
		if err != nil {
			return chatSnapshot, database.WorkspaceAgent{}, xerrors.Errorf("get latest workspace build: %w", err)
		}

		updatedChat, err := c.persistBuildAgentBinding(
			ctx,
			chatSnapshot,
			build.ID,
			selected.ID,
		)
		if err != nil {
			return chatSnapshot, database.WorkspaceAgent{}, err
		}

		chatSnapshot = updatedChat
		latestChat, workspaceMatches := c.currentWorkspaceMatches(chatSnapshot.WorkspaceID)
		if !workspaceMatches {
			chatSnapshot = latestChat
			continue
		}
		c.agent = selected
		c.agentLoaded = true
		c.cachedWorkspaceID = chatSnapshot.WorkspaceID
		return chatSnapshot, c.agent, nil
	}

	return chatSnapshot, database.WorkspaceAgent{}, xerrors.New(
		"chat workspace changed while resolving agent",
	)
}

// isNoUsableWorkspaceAgent reports whether err from ensureWorkspaceAgent means
// the chat has no agent to use, as opposed to a failed lookup.
func isNoUsableWorkspaceAgent(err error) bool {
	return xerrors.Is(err, errChatHasNoWorkspace) ||
		xerrors.Is(err, errChatWorkspaceDeleted) ||
		xerrors.Is(err, errChatHasNoWorkspaceAgent) ||
		xerrors.Is(err, agentselect.ErrNoEligibleAgents) ||
		xerrors.Is(err, agentselect.ErrMultipleChatAgents)
}

func (c *turnWorkspaceContext) latestWorkspaceAgentID(
	ctx context.Context,
	workspaceID uuid.UUID,
) (uuid.UUID, error) {
	agents, err := c.server.db.GetWorkspaceAgentsInLatestBuildByWorkspaceID(
		ctx,
		workspaceID,
	)
	if err != nil {
		return uuid.Nil, xerrors.Errorf(
			"get workspace agents in latest build: %w",
			err,
		)
	}
	if len(agents) == 0 {
		return uuid.Nil, errChatHasNoWorkspaceAgent
	}
	selected, err := agentselect.FindChatAgent(agents)
	if err != nil {
		return uuid.Nil, xerrors.Errorf(
			"find chat agent: %w",
			err,
		)
	}
	return selected.ID, nil
}

func (c *turnWorkspaceContext) workspaceAgentIDForConn(
	ctx context.Context,
) (database.Chat, uuid.UUID, error) {
	for attempt := 0; attempt < 2; attempt++ {
		chatSnapshot := c.currentChatSnapshot()
		if !chatSnapshot.WorkspaceID.Valid || !chatSnapshot.AgentID.Valid {
			updatedChat, agent, err := c.ensureWorkspaceAgent(ctx)
			if err != nil {
				return updatedChat, uuid.Nil, err
			}
			return updatedChat, agent.ID, nil
		}

		currentAgentID, err := c.latestWorkspaceAgentID(
			ctx,
			chatSnapshot.WorkspaceID.UUID,
		)
		if err != nil {
			if xerrors.Is(err, errChatHasNoWorkspaceAgent) {
				c.clearCachedWorkspaceState()
			}
			return chatSnapshot, uuid.Nil, err
		}

		latestChat, workspaceMatches := c.currentWorkspaceMatches(
			chatSnapshot.WorkspaceID,
		)
		if !workspaceMatches {
			continue
		}
		return latestChat, currentAgentID, nil
	}

	chatSnapshot := c.currentChatSnapshot()
	return chatSnapshot, uuid.Nil, xerrors.New(
		"chat workspace changed while resolving agent",
	)
}

// getWorkspaceConnLocked returns the cached connection when it still matches
// the current workspace. When the workspace changed, it clears the stale
// cached state and returns the release func for the caller to run after
// unlocking.
func (c *turnWorkspaceContext) getWorkspaceConnLocked() (workspacesdk.AgentConn, func()) {
	if c.conn == nil {
		return nil, nil
	}

	chatSnapshot := c.currentChatSnapshot()
	if nullUUIDEqual(c.cachedWorkspaceID, chatSnapshot.WorkspaceID) {
		return c.conn, nil
	}

	agentRelease := c.releaseConn
	c.agent = database.WorkspaceAgent{}
	c.agentLoaded = false
	c.conn = nil
	c.releaseConn = nil
	c.cachedWorkspaceID = uuid.NullUUID{}
	return nil, agentRelease
}

// isAgentUnreachable reports whether the given agent row's
// status is disconnected or timed out. It uses timestamp
// arithmetic on the row. The "connecting" state is allowed
// through because it is normal after a fresh workspace build.
func isAgentUnreachable(now time.Time, agent database.WorkspaceAgent, inactiveTimeout time.Duration) bool {
	status := agent.Status(now, inactiveTimeout)
	return status.Status == database.WorkspaceAgentStatusDisconnected ||
		status.Status == database.WorkspaceAgentStatusTimeout
}

func agentDisconnectedFor(now time.Time, agent database.WorkspaceAgent, inactiveTimeout time.Duration) (time.Duration, bool) {
	status := agent.Status(now, inactiveTimeout)
	if status.Status != database.WorkspaceAgentStatusDisconnected || status.DisconnectedAt == nil {
		return 0, false
	}

	disconnectedFor := now.Sub(*status.DisconnectedAt)
	if disconnectedFor < 0 {
		disconnectedFor = 0
	}
	return disconnectedFor, true
}

func (c *turnWorkspaceContext) latestWorkspaceAgentRecoveryError(
	ctx context.Context,
	workspaceID uuid.UUID,
) error {
	agentID, err := c.latestWorkspaceAgentID(ctx, workspaceID)
	if err != nil {
		if xerrors.Is(err, errChatHasNoWorkspaceAgent) {
			return err
		}
		c.server.logger.Warn(ctx, "failed to resolve latest agent for timeout classification", slog.Error(err))
		return errChatDialTimeout
	}

	agent, err := c.server.db.GetWorkspaceAgentByID(ctx, agentID)
	if err != nil {
		c.server.logger.Warn(ctx, "failed to load latest agent for timeout classification",
			slog.F("agent_id", agentID),
			slog.Error(err),
		)
		return errChatDialTimeout
	}

	now := c.server.clock.Now()
	status := agent.Status(now, c.server.agentInactiveDisconnectTimeout)
	recoveryErr := errChatDialTimeout
	if status.Status == database.WorkspaceAgentStatusTimeout {
		recoveryErr = errChatAgentNeverConnected
	} else if status.Status == database.WorkspaceAgentStatusDisconnected && status.DisconnectedAt != nil {
		disconnectedFor := now.Sub(*status.DisconnectedAt)
		if disconnectedFor < 0 {
			disconnectedFor = 0
		}
		if disconnectedFor >= agentDisconnectedRecoveryThreshold {
			recoveryErr = errChatAgentDisconnected
		}
	}
	return c.externalAgentError(ctx, agent, recoveryErr)
}

func (c *turnWorkspaceContext) externalAgentError(
	ctx context.Context,
	agent database.WorkspaceAgent,
	fallback error,
) error {
	isExternal, err := chattool.IsExternalWorkspaceAgent(ctx, c.server.db, agent)
	if err != nil || !isExternal {
		return fallback
	}
	return newChatExternalAgentUnavailableError(agent)
}

func (c *turnWorkspaceContext) externalAgentPreflightError(
	ctx context.Context,
	chatSnapshot database.Chat,
	agent database.WorkspaceAgent,
) error {
	// Mirror the cache-hit gate: only short-circuit on clearly offline
	// states (Disconnected/Timeout). Connecting is allowed through so
	// an external agent the user just started can still connect inside
	// the normal dial window.
	if !isAgentUnreachable(c.server.clock.Now(), agent, c.server.agentInactiveDisconnectTimeout) {
		return nil
	}

	isExternal, err := chattool.IsExternalWorkspaceAgent(ctx, c.server.db, agent)
	if err != nil || !isExternal || !chatSnapshot.WorkspaceID.Valid {
		return nil
	}

	// Stale agent bindings rely on dialWithLazyValidation to discover
	// replacement agents, so only skip the dial when this agent is still
	// the latest selected chat agent for the workspace.
	latestAgentID, err := c.latestWorkspaceAgentID(ctx, chatSnapshot.WorkspaceID.UUID)
	if err != nil || latestAgentID != agent.ID {
		return nil
	}
	return newChatExternalAgentUnavailableError(agent)
}

type workspaceBinding struct {
	conn        workspacesdk.AgentConn
	agent       database.WorkspaceAgent
	workspaceID uuid.UUID
}

func (c *turnWorkspaceContext) getWorkspaceConn(ctx context.Context) (workspacesdk.AgentConn, error) {
	binding, err := c.getWorkspaceBinding(ctx)
	return binding.conn, err
}

func (c *turnWorkspaceContext) getWorkspaceBinding(ctx context.Context) (workspaceBinding, error) {
	if c.server.agentConnFn == nil {
		return workspaceBinding{}, xerrors.New("workspace agent connector is not configured")
	}

	for attempt := 0; attempt < 2; attempt++ {
		c.mu.Lock()
		currentConn, staleRelease := c.getWorkspaceConnLocked()
		// Capture the binding in the same lock section as
		// currentConn to prevent a TOCTOU race with
		// concurrent clearCachedWorkspaceState calls.
		binding := workspaceBinding{conn: currentConn, agent: c.agent, workspaceID: c.cachedWorkspaceID.UUID}
		c.mu.Unlock()
		agentID := binding.agent.ID

		// Status check on cache hit: re-fetch the agent
		// row so we see the latest heartbeat rather than
		// a potentially stale cached copy.
		if currentConn != nil {
			chatSnapshot := c.currentChatSnapshot()
			if agentID != uuid.Nil {
				freshAgent, err := c.server.db.GetWorkspaceAgentByID(ctx, agentID)
				if err != nil {
					c.server.logger.Warn(ctx, "failed to re-fetch agent for status check",
						slog.F("agent_id", agentID),
						slog.Error(err),
					)
					// On DB error the check re-runs on the
					// next tool call.
				} else if _, disconnected := agentDisconnectedFor(
					c.server.clock.Now(),
					freshAgent,
					c.server.agentInactiveDisconnectTimeout,
				); disconnected {
					c.clearCachedWorkspaceState()
					continue
				}
			}
			c.trackWorkspaceUsage(ctx, chatSnapshot)
			return binding, nil
		}
		if staleRelease != nil {
			staleRelease()
		}

		chatSnapshot, agent, err := c.ensureWorkspaceAgent(ctx)
		if err != nil {
			return workspaceBinding{}, err
		}
		if err := c.externalAgentPreflightError(ctx, chatSnapshot, agent); err != nil {
			return workspaceBinding{}, err
		}

		// Wrap the dial in a timeout to bound the time spent
		// waiting for an unreachable agent. The timeout scopes
		// only dialWithLazyValidation, not ensureWorkspaceAgent
		// or the post-dial binding steps.
		dialCtx, dialCancelCause := context.WithCancelCause(ctx)
		dialTimer := c.server.clock.AfterFunc(
			c.server.dialTimeout,
			func() { dialCancelCause(errChatDialTimeout) },
			"chatd",
			dialTimeoutTimerTag,
		)
		dialCancel := func() {
			dialTimer.Stop()
			dialCancelCause(nil)
		}
		dialResult, err := dialWithLazyValidation(
			dialCtx,
			c.server.clock,
			agent.ID,
			chatSnapshot.WorkspaceID.UUID,
			DialFunc(c.server.agentConnFn),
			func(ctx context.Context, workspaceID uuid.UUID) (uuid.UUID, error) {
				return c.latestWorkspaceAgentID(ctx, workspaceID)
			},
			workspaceDialValidationDelay,
		)
		dialCancel()
		if err != nil {
			if xerrors.Is(err, errChatHasNoWorkspaceAgent) {
				c.clearCachedWorkspaceState()
				return workspaceBinding{}, err
			}
			// Surface the dial timeout sentinel only when the
			// parent context is still alive. If the parent was
			// canceled, its error must propagate unchanged so
			// the runner can recognize cancellation.
			if ctx.Err() == nil && errors.Is(context.Cause(dialCtx), errChatDialTimeout) {
				c.clearCachedWorkspaceState()
				return workspaceBinding{}, c.latestWorkspaceAgentRecoveryError(ctx, chatSnapshot.WorkspaceID.UUID)
			}
			return workspaceBinding{}, err
		}
		agentConn := dialResult.Conn
		agentRelease := dialResult.Release
		if dialResult.WasSwitched {
			build, err := c.server.db.GetLatestWorkspaceBuildByWorkspaceID(ctx, chatSnapshot.WorkspaceID.UUID)
			if err != nil {
				if agentRelease != nil {
					agentRelease()
				}
				return workspaceBinding{}, xerrors.Errorf("get latest workspace build: %w", err)
			}

			switchedAgent, err := c.server.db.GetWorkspaceAgentByID(ctx, dialResult.AgentID)
			if err != nil {
				if agentRelease != nil {
					agentRelease()
				}
				return workspaceBinding{}, xerrors.Errorf("get workspace agent by id: %w", err)
			}

			updatedChat, err := c.persistBuildAgentBinding(
				ctx,
				chatSnapshot,
				build.ID,
				switchedAgent.ID,
			)
			if err != nil {
				if agentRelease != nil {
					agentRelease()
				}
				return workspaceBinding{}, err
			}
			chatSnapshot = updatedChat
			agent = switchedAgent
		}

		c.mu.Lock()
		if _, workspaceMatches := c.currentWorkspaceMatches(chatSnapshot.WorkspaceID); !workspaceMatches {
			c.mu.Unlock()
			if agentRelease != nil {
				agentRelease()
			}
			c.clearCachedWorkspaceState()
			continue
		}
		if c.conn == nil {
			c.conn = agentConn
			c.releaseConn = agentRelease
			c.agent = agent
			c.agentLoaded = true
			c.cachedWorkspaceID = chatSnapshot.WorkspaceID

			var ancestorIDs []string
			if chatSnapshot.ParentChatID.Valid {
				ancestorIDs = append(ancestorIDs, chatSnapshot.ParentChatID.UUID.String())
			}
			ancestorJSON, marshalErr := json.Marshal(ancestorIDs)
			if marshalErr != nil {
				ancestorJSON = []byte("[]")
			}
			agentConn.SetExtraHeaders(http.Header{
				workspacesdk.CoderChatIDHeader:          {chatSnapshot.ID.String()},
				workspacesdk.CoderAncestorChatIDsHeader: {string(ancestorJSON)},
			})

			c.mu.Unlock()
			c.server.logger.Debug(ctx, "set chat headers on agent conn",
				slog.F("chat_id", chatSnapshot.ID),
				slog.F("ancestor_chat_ids", ancestorIDs),
				slog.F("workspace_id", chatSnapshot.WorkspaceID.UUID),
				slog.F("agent_id", dialResult.AgentID),
			)
			c.trackWorkspaceUsage(ctx, chatSnapshot)
			return workspaceBinding{conn: agentConn, agent: agent, workspaceID: chatSnapshot.WorkspaceID.UUID}, nil
		}
		binding = workspaceBinding{conn: c.conn, agent: c.agent, workspaceID: c.cachedWorkspaceID.UUID}
		c.mu.Unlock()

		if agentRelease != nil {
			agentRelease()
		}
		c.trackWorkspaceUsage(ctx, chatSnapshot)
		return binding, nil
	}

	return workspaceBinding{}, xerrors.New("chat workspace changed while connecting")
}

func (c *turnWorkspaceContext) getPreviewWorkspace(ctx context.Context) (chattool.PreviewWorkspace, error) {
	binding, err := c.getWorkspaceBinding(ctx)
	if err != nil {
		return chattool.PreviewWorkspace{}, err
	}
	workspace, err := c.server.db.GetWorkspaceByID(ctx, binding.workspaceID)
	if err != nil {
		return chattool.PreviewWorkspace{}, xerrors.Errorf("load workspace: %w", err)
	}
	return chattool.PreviewWorkspace{
		Conn:          binding.conn,
		WorkspaceID:   binding.workspaceID,
		WorkspaceName: workspace.Name,
		OwnerID:       workspace.OwnerID,
		OwnerUsername: workspace.OwnerUsername,
		Agent:         binding.agent,
	}, nil
}

func isExploreSubagentMode(mode database.NullChatMode) bool {
	return mode.Valid && mode.ChatMode == database.ChatModeExplore
}

func isPlanModeSubagentTurn(mode database.NullChatPlanMode, parentChatID uuid.NullUUID) bool {
	return mode.Valid && mode.ChatPlanMode == database.ChatPlanModePlan && parentChatID.Valid
}

func turnUsesMCPServers(chat database.Chat) bool {
	isExploreRootChat := isExploreSubagentMode(chat.Mode) && !chat.ParentChatID.Valid
	return !isPlanModeSubagentTurn(chat.PlanMode, chat.ParentChatID) && !isExploreRootChat
}

// Plan-mode subagents have a narrower trust boundary and cannot use MCP
// servers. Root plan-mode chats require policy approval. Outside plan mode,
// all servers are visible and the approved-ID set is nil.
func filterMCPServersForTurn[T any](
	servers []T,
	mode database.NullChatPlanMode,
	parentChatID uuid.NullUUID,
	policy func(T) (id uuid.UUID, allowInPlanMode bool),
) ([]T, map[uuid.UUID]struct{}) {
	if isPlanModeSubagentTurn(mode, parentChatID) {
		return nil, map[uuid.UUID]struct{}{}
	}
	if !mode.Valid || mode.ChatPlanMode != database.ChatPlanModePlan {
		return servers, nil
	}
	approved := map[uuid.UUID]struct{}{}
	filtered := make([]T, 0, len(servers))
	for _, srv := range servers {
		id, allowInPlanMode := policy(srv)
		if !allowInPlanMode {
			continue
		}
		filtered = append(filtered, srv)
		approved[id] = struct{}{}
	}
	return filtered, approved
}

// filterExternalMCPConfigsForTurn returns the external MCP server configs
// visible on the current turn. Explore children snapshot this filtered set at
// spawn time so later model overrides cannot widen the external-tool boundary.
func filterExternalMCPConfigsForTurn(
	configs []database.MCPServerConfig,
	mode database.NullChatPlanMode,
	parentChatID uuid.NullUUID,
) ([]database.MCPServerConfig, map[uuid.UUID]struct{}) {
	return filterMCPServersForTurn(configs, mode, parentChatID, func(cfg database.MCPServerConfig) (uuid.UUID, bool) {
		return cfg.ID, cfg.AllowInPlanMode
	})
}

func builtinPlanToolAllowed(name string, isRootChat bool) bool {
	switch name {
	case "read_file", "execute", "process_output", "read_skill", "read_skill_file":
		return true
	case "write_file", "edit_files", "list_templates", "read_template",
		"create_workspace", "start_workspace", "stop_workspace", "propose_plan", "spawn_agent",
		"spawn_explore_agent", "wait_agent", "list_agents", "list_subagent_models",
		"ask_user_question", "attach_file",
		chattool.ReadMemoryToolName, chattool.SaveMemoryToolName, chattool.DeleteMemoryToolName, chattool.ConsolidateMemoryToolName:
		return isRootChat
	case "process_list", "process_signal", "message_agent", "interrupt_agent",
		"spawn_computer_use_agent":
		return false
	default:
		return false
	}
}

func toolAllowedForTurn(
	tool fantasy.AgentTool,
	mode database.NullChatPlanMode,
	parentChatID uuid.NullUUID,
	approvedMCPConfigIDs map[uuid.UUID]struct{},
) bool {
	if !mode.Valid || mode.ChatPlanMode != database.ChatPlanModePlan {
		return true
	}
	if builtinPlanToolAllowed(tool.Info().Name, !parentChatID.Valid) {
		return true
	}
	mcpTool, ok := tool.(mcpclient.MCPToolIdentifier)
	if !ok {
		return false
	}
	_, approved := approvedMCPConfigIDs[mcpTool.MCPServerConfigID()]
	return approved
}

func filterToolsForTurn(
	allTools []fantasy.AgentTool,
	mode database.NullChatPlanMode,
	parentChatID uuid.NullUUID,
	approvedMCPConfigIDs map[uuid.UUID]struct{},
) []fantasy.AgentTool {
	if !mode.Valid || mode.ChatPlanMode != database.ChatPlanModePlan {
		return allTools
	}

	filtered := make([]fantasy.AgentTool, 0, len(allTools))
	for _, tool := range allTools {
		if toolAllowedForTurn(tool, mode, parentChatID, approvedMCPConfigIDs) {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

func activeToolNamesForTurn(
	allTools []fantasy.AgentTool,
	mode database.NullChatPlanMode,
	parentChatID uuid.NullUUID,
	approvedMCPConfigIDs map[uuid.UUID]struct{},
) []string {
	toolNames := make([]string, 0, len(allTools))
	for _, tool := range allTools {
		if toolAllowedForTurn(tool, mode, parentChatID, approvedMCPConfigIDs) {
			toolNames = append(toolNames, tool.Info().Name)
		}
	}
	return toolNames
}

func exploreToolAllowed(tool fantasy.AgentTool) bool {
	switch tool.Info().Name {
	case "read_file", "execute", "process_output", "read_skill", "read_skill_file":
		return true
	}
	// Org tools use the spawn-time snapshot; inline tools require
	// allow_in_subagents. Internal servers decide access in ServerForChat.
	// WorkspaceMCPTool lacks MCPToolIdentifier and remains excluded.
	_, ok := tool.(mcpclient.MCPToolIdentifier)
	return ok
}

func allowedExploreToolNames(allTools []fantasy.AgentTool) []string {
	toolNames := make([]string, 0, len(allTools))
	for _, tool := range allTools {
		if exploreToolAllowed(tool) {
			toolNames = append(toolNames, tool.Info().Name)
		}
	}
	return toolNames
}

func stopAfterPlanTools(
	planMode database.NullChatPlanMode,
	parentChatID uuid.NullUUID,
) map[string]struct{} {
	if !planMode.Valid || planMode.ChatPlanMode != database.ChatPlanModePlan {
		return nil
	}
	stopTools := map[string]struct{}{
		"propose_plan": {},
	}
	if !parentChatID.Valid {
		stopTools["ask_user_question"] = struct{}{}
	}
	return stopTools
}

func stopAfterBehaviorTools(
	planMode database.NullChatPlanMode,
	chatMode database.NullChatMode,
	parentChatID uuid.NullUUID,
) map[string]struct{} {
	if isExploreSubagentMode(chatMode) {
		return nil
	}
	return stopAfterPlanTools(planMode, parentChatID)
}

type systemPromptBehaviorContext struct {
	acpSubagentsAvailable bool
	planMode              database.NullChatPlanMode
	chatMode              database.NullChatMode
	planModeInstructions  string
	isRootChat            bool
}

// workspaceSkillsForResolution returns the workspace skills the model may
// list and load. Skills hidden from the model are left out before merging,
// like stored skills that are not model-invocable, so they neither appear
// in the index nor change the aliases of listed skills.
func workspaceSkillsForResolution(workspaceSkills []chattool.SkillMeta) []skillspkg.Skill {
	if len(workspaceSkills) == 0 {
		return nil
	}
	resolved := make([]skillspkg.Skill, 0, len(workspaceSkills))
	for _, skill := range workspaceSkills {
		if !skill.ModelInvocable() {
			continue
		}
		resolved = append(resolved, skillspkg.Skill{
			Name:        skill.Name,
			Description: skill.Description,
			Source:      skillspkg.SourceWorkspace,
		})
	}
	return resolved
}

func mergeTurnSkills(
	personalSkills []skillspkg.Skill,
	organizationSkills []skillspkg.Skill,
	projectSkills []skillspkg.Skill,
	workspaceSkills []chattool.SkillMeta,
) []skillspkg.ResolvedSkill {
	return skillspkg.MergeSkills(
		skillspkg.SourceSkills{Source: skillspkg.SourcePersonal, Skills: personalSkills},
		skillspkg.SourceSkills{Source: skillspkg.SourceOrganization, Skills: organizationSkills},
		skillspkg.SourceSkills{Source: skillspkg.SourceProject, Skills: projectSkills},
		skillspkg.SourceSkills{Source: skillspkg.SourceWorkspace, Skills: workspaceSkillsForResolution(workspaceSkills)},
	)
}

// buildSystemPrompt applies system-level prompt injections in a fixed
// order: subagent instruction, chat instruction, skill index, memory index,
// ACP guidance, project instructions, user prompt, then mode overlays. Project
// instructions precede the user prompt so personal instructions keep the
// last word.
func buildSystemPrompt(
	prompt []fantasy.Message,
	subagentInstruction string,
	instruction string,
	resolvedSkills []skillspkg.ResolvedSkill,
	memoryIndex string,
	projectInstructions string,
	userPrompt string,
	behaviorContext systemPromptBehaviorContext,
) []fantasy.Message {
	if subagentInstruction != "" {
		prompt = chatprompt.InsertSystem(prompt, subagentInstruction)
	}
	if instruction != "" {
		prompt = chatprompt.InsertSystem(prompt, instruction)
	}
	if skillIndex := chattool.FormatResolvedSkillIndex(resolvedSkills); skillIndex != "" {
		prompt = chatprompt.InsertSystem(prompt, skillIndex)
	}
	if memoryIndex != "" {
		prompt = chatprompt.InsertSystem(prompt, memoryIndex)
	}
	if behaviorContext.acpSubagentsAvailable {
		prompt = chatprompt.InsertSystem(prompt, acpSubagentPromptBlock)
	}
	if projectInstructions != "" {
		prompt = chatprompt.InsertSystem(prompt, projectInstructions)
	}
	if userPrompt != "" {
		prompt = chatprompt.InsertSystem(prompt, userPrompt)
	}
	if isExploreSubagentMode(behaviorContext.chatMode) {
		prompt = chatprompt.InsertSystem(prompt, ExploreSubagentOverlayPrompt)
		return prompt
	}
	isPlanModeTurn := behaviorContext.planMode.Valid && behaviorContext.planMode.ChatPlanMode == database.ChatPlanModePlan
	if isPlanModeTurn {
		if behaviorContext.isRootChat {
			prompt = chatprompt.InsertSystem(prompt, PlanningOverlayPrompt())
			if behaviorContext.planModeInstructions != "" {
				prompt = chatprompt.InsertSystem(prompt, behaviorContext.planModeInstructions)
			}
		} else {
			prompt = chatprompt.InsertSystem(prompt, PlanningSubagentOverlayPrompt)
		}
	}
	return prompt
}

type rootChatToolsOptions struct {
	chat                         database.Chat
	modelConfigID                uuid.UUID
	workspaceCtx                 *turnWorkspaceContext
	workspaceMu                  *sync.Mutex
	resolvePlanPath              func(context.Context) (string, string, error)
	storeFile                    chattool.StoreFileFunc
	isPlanModeTurn               bool
	pinnedContextResources       []database.ChatContextResource
	pinnedContextResourcesLoaded bool
	automationsChecked           bool
	automationsAvailable         bool
	spawnAgentDescription        string
}

func (p *Server) loadPlanModeInstructions(
	ctx context.Context,
	mode database.NullChatPlanMode,
) (string, error) {
	if !mode.Valid || mode.ChatPlanMode != database.ChatPlanModePlan {
		return "", nil
	}

	fetched, err := p.db.GetChatPlanModeInstructions(ctx)
	if err != nil {
		return "", xerrors.Errorf("get plan mode instructions: %w", err)
	}
	return fetched, nil
}

func userSkillContext(ctx context.Context, userID uuid.UUID) context.Context {
	actor := rbac.Subject{
		Type:  rbac.SubjectTypeUser,
		ID:    userID.String(),
		Roles: rbac.RoleIdentifiers{rbac.RoleMember()},
		Scope: rbac.ScopeAll,
	}.WithCachedASTValue()
	// Chat turns run asynchronously after admission, so the original request
	// actor may no longer be available when a worker loads personal skills.
	// We synthesize the chat owner as a member instead of reusing that actor.
	// Hardcoding RoleMember is safe because dbauthz enforces
	// ResourceUserSkill.WithOwner(userID), so this actor cannot read any other
	// user's skills regardless of role. Org scoping is not needed because
	// personal skills are user-scoped, not org-scoped.
	//nolint:gocritic // The synthetic actor is intentional for the reasons above.
	return dbauthz.As(ctx, actor)
}

// skillLoader says who asked for a stored skill body. Skills that are not
// model-invocable stay hidden from the agent but load for users who invoke
// them explicitly.
type skillLoader int

const (
	// skillLoaderModel loads a skill the agent asked for with read_skill.
	skillLoaderModel skillLoader = iota
	// skillLoaderUser loads a skill the user invoked in a message.
	skillLoaderUser
)

// hides reports whether the loader must treat a skill as missing.
func (l skillLoader) hides(enabled, modelInvocable bool) bool {
	return !enabled || (l == skillLoaderModel && !modelInvocable)
}

func (p *Server) fetchPersonalSkillMetadata(
	ctx context.Context,
	userID uuid.UUID,
) ([]skillspkg.Skill, error) {
	rows, err := p.db.ListUserSkillMetadataByUserID(userSkillContext(ctx, userID), userID)
	if err != nil {
		return nil, xerrors.Errorf("list personal skill metadata: %w", err)
	}

	personalSkills := make([]skillspkg.Skill, 0, len(rows))
	for _, row := range rows {
		if skillLoaderModel.hides(row.Enabled, row.ModelInvocable) {
			continue
		}
		personalSkills = append(personalSkills, skillspkg.Skill{
			Name:        row.Name,
			Description: row.Description,
			Source:      skillspkg.SourcePersonal,
		})
	}
	return personalSkills, nil
}

func (p *Server) loadPersonalSkillBody(
	ctx context.Context,
	userID uuid.UUID,
	name string,
	loader skillLoader,
) (skillspkg.ParsedSkill, error) {
	row, err := p.db.GetUserSkillByUserIDAndName(
		userSkillContext(ctx, userID),
		database.GetUserSkillByUserIDAndNameParams{
			UserID: userID,
			Name:   name,
		},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return skillspkg.ParsedSkill{}, skillspkg.ErrSkillNotFound
		}
		p.logger.Error(ctx, "load personal skill body failed",
			slog.F("user_id", userID),
			slog.F("name", name),
			slog.Error(err),
		)
		return skillspkg.ParsedSkill{}, xerrors.Errorf("load personal skill body: %w", err)
	}
	if loader.hides(row.Enabled, row.ModelInvocable) {
		return skillspkg.ParsedSkill{}, skillspkg.ErrSkillNotFound
	}

	parsed, err := skillspkg.ParsePersonalSkillMarkdown([]byte(row.Content))
	if err != nil {
		p.logger.Error(ctx, "parse personal skill body failed",
			slog.F("user_id", userID),
			slog.F("name", name),
			slog.Error(err),
		)
		return skillspkg.ParsedSkill{}, xerrors.Errorf("parse personal skill body: %w", err)
	}
	return parsed, nil
}

// chatOwnerSubject returns the chat owner's real RBAC subject, with their
// roles and groups, so organization skill reads honor per-skill ACLs.
// userSkillContext has no organization membership, so no grant matches it.
func (p *Server) chatOwnerSubject(ctx context.Context, ownerID uuid.UUID) (rbac.Subject, error) {
	ownerCtx, err := p.callerModelConfigContext(ctx, ownerID)
	if err != nil {
		return rbac.Subject{}, xerrors.Errorf("load chat owner subject: %w", err)
	}
	actor, ok := dbauthz.ActorFromContext(ownerCtx)
	if !ok || actor.Type != rbac.SubjectTypeUser || actor.ID != ownerID.String() {
		return rbac.Subject{}, xerrors.New("chat owner subject is unavailable")
	}
	return actor, nil
}

func (p *Server) fetchOrganizationSkillMetadata(
	ctx context.Context,
	owner rbac.Subject,
	ownerID uuid.UUID,
	organizationID uuid.UUID,
) ([]skillspkg.Skill, error) {
	//nolint:gocritic // Org skill ACLs are evaluated against the chat owner.
	ownerCtx := dbauthz.As(ctx, owner)
	rows, err := p.db.ListOrganizationSkillMetadataByOrganizationID(ownerCtx, organizationID)
	if err != nil {
		return nil, xerrors.Errorf("list organization skill metadata: %w", err)
	}
	prefs, err := p.db.GetOrganizationSkillMemberPreferences(ownerCtx, database.GetOrganizationSkillMemberPreferencesParams{
		OrganizationID: organizationID,
		UserID:         ownerID,
	})
	if err != nil {
		return nil, xerrors.Errorf("get organization skill member preferences: %w", err)
	}

	organizationSkills := make([]skillspkg.Skill, 0, len(rows))
	for _, row := range rows {
		if skillLoaderModel.hides(row.Enabled, row.ModelInvocable) || prefs.Excludes(row.ID) {
			continue
		}
		organizationSkills = append(organizationSkills, skillspkg.Skill{
			Name:        row.Name,
			Description: row.Description,
			Source:      skillspkg.SourceOrganization,
		})
	}
	return organizationSkills, nil
}

func (p *Server) loadOrganizationSkillBody(
	ctx context.Context,
	owner rbac.Subject,
	ownerID uuid.UUID,
	organizationID uuid.UUID,
	name string,
	loader skillLoader,
) (skillspkg.ParsedSkill, error) {
	//nolint:gocritic // Org skill ACLs are evaluated against the chat owner.
	ownerCtx := dbauthz.As(ctx, owner)
	row, err := p.db.GetOrganizationSkillByOrganizationIDAndName(
		ownerCtx,
		database.GetOrganizationSkillByOrganizationIDAndNameParams{
			OrganizationID: organizationID,
			Name:           name,
		},
	)
	if err != nil {
		// A skill that is no longer shared with the owner is not authorized.
		if errors.Is(err, sql.ErrNoRows) || dbauthz.IsNotAuthorizedError(err) {
			return skillspkg.ParsedSkill{}, skillspkg.ErrSkillNotFound
		}
		p.logger.Error(ctx, "load organization skill body failed",
			slog.F("organization_id", organizationID),
			slog.F("name", name),
			slog.Error(err),
		)
		return skillspkg.ParsedSkill{}, xerrors.Errorf("load organization skill body: %w", err)
	}
	if loader.hides(row.Enabled, row.ModelInvocable) {
		return skillspkg.ParsedSkill{}, skillspkg.ErrSkillNotFound
	}
	// Re-check at load time so an opt-out made mid-chat applies to the
	// next load.
	prefs, err := p.db.GetOrganizationSkillMemberPreferences(ownerCtx, database.GetOrganizationSkillMemberPreferencesParams{
		OrganizationID: organizationID,
		UserID:         ownerID,
	})
	if err != nil {
		return skillspkg.ParsedSkill{}, xerrors.Errorf("get organization skill member preferences: %w", err)
	}
	if prefs.Excludes(row.ID) {
		return skillspkg.ParsedSkill{}, skillspkg.ErrSkillNotFound
	}

	parsed, err := skillspkg.ParsePersonalSkillMarkdown([]byte(row.Content))
	if err != nil {
		p.logger.Error(ctx, "parse organization skill body failed",
			slog.F("organization_id", organizationID),
			slog.F("name", name),
			slog.Error(err),
		)
		return skillspkg.ParsedSkill{}, xerrors.Errorf("parse organization skill body: %w", err)
	}
	parsed.Source = skillspkg.SourceOrganization
	return parsed, nil
}

// fetchProjectSkillMetadata lists the enabled, model-invocable skills of a
// chat project. It reads as chatd, so callers must first check that the chat
// owner can use the project with usableChatProject, as for project
// instructions and memory.
func (p *Server) fetchProjectSkillMetadata(
	ctx context.Context,
	projectID uuid.UUID,
) ([]skillspkg.Skill, error) {
	rows, err := p.db.ListProjectSkillMetadataByProjectID(ctx, projectID)
	if err != nil {
		return nil, xerrors.Errorf("list project skill metadata: %w", err)
	}

	projectSkills := make([]skillspkg.Skill, 0, len(rows))
	for _, row := range rows {
		if skillLoaderModel.hides(row.Enabled, row.ModelInvocable) {
			continue
		}
		projectSkills = append(projectSkills, skillspkg.Skill{
			Name:        row.Name,
			Description: row.Description,
			Source:      skillspkg.SourceProject,
		})
	}
	return projectSkills, nil
}

// loadProjectSkillBody loads the current body of a chat project skill. Like
// fetchProjectSkillMetadata, it reads as chatd and relies on the caller's
// project access check. It returns skillspkg.ErrSkillNotFound when the skill
// or project is gone, or the skill is disabled or hidden from loader.
func (p *Server) loadProjectSkillBody(
	ctx context.Context,
	projectID uuid.UUID,
	name string,
	loader skillLoader,
) (skillspkg.ParsedSkill, error) {
	row, err := p.db.GetProjectSkillByProjectIDAndName(ctx, database.GetProjectSkillByProjectIDAndNameParams{
		ProjectID: projectID,
		Name:      name,
	})
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return skillspkg.ParsedSkill{}, skillspkg.ErrSkillNotFound
		}
		p.logger.Error(ctx, "load project skill body failed",
			slog.F("project_id", projectID),
			slog.F("name", name),
			slog.Error(err),
		)
		return skillspkg.ParsedSkill{}, xerrors.Errorf("load project skill body: %w", err)
	}
	if loader.hides(row.Enabled, row.ModelInvocable) {
		return skillspkg.ParsedSkill{}, skillspkg.ErrSkillNotFound
	}

	parsed, err := skillspkg.ParsePersonalSkillMarkdown([]byte(row.Content))
	if err != nil {
		p.logger.Error(ctx, "parse project skill body failed",
			slog.F("project_id", projectID),
			slog.F("name", name),
			slog.Error(err),
		)
		return skillspkg.ParsedSkill{}, xerrors.Errorf("parse project skill body: %w", err)
	}
	parsed.Source = skillspkg.SourceProject
	return parsed, nil
}

func (p *Server) appendRootChatTools(
	ctx context.Context,
	tools []fantasy.AgentTool,
	opts rootChatToolsOptions,
) ([]fantasy.AgentTool, error) {
	onChatUpdated := func(updatedChat database.Chat) {
		opts.workspaceCtx.selectWorkspace(updatedChat)
		// Notify the frontend immediately so it can start streaming
		// build logs before the tool completes.
		p.publishChatPubsubEvent(updatedChat, codersdk.ChatWatchEventKindStatusChange, nil)
	}

	if p.experiments.Enabled(codersdk.ExperimentOpenPreview) {
		tools = append(tools, chattool.OpenPreview(chattool.OpenPreviewOptions{
			PreviewsUnavailable: p.previewsUnavailable,
			PreviewHosts:        p.previewHosts,
			ChatOwnerID:         opts.chat.OwnerID,
			GetPreviewWorkspace: opts.workspaceCtx.getPreviewWorkspace,
		}))
	}

	tools = append(tools,
		chattool.ListTemplates(p.db, opts.chat.OrganizationID, chattool.ListTemplatesOptions{
			OwnerID: opts.chat.OwnerID,
			Logger:  p.logger,
			Clock:   p.clock,
		}),
		chattool.ReadTemplate(p.db, opts.chat.OrganizationID, chattool.ReadTemplateOptions{
			OwnerID:          opts.chat.OwnerID,
			RenderParameters: p.renderTemplateParametersFn,
			Logger:           p.logger,
		}),
		chattool.CreateWorkspace(p.db, opts.chat.OrganizationID, opts.chat.ID, chattool.CreateWorkspaceOptions{
			OwnerID:                        opts.chat.OwnerID,
			CreateFn:                       p.createWorkspaceFn,
			AgentConnFn:                    chattool.AgentConnFunc(p.agentConnFn),
			AgentInactiveDisconnectTimeout: p.agentInactiveDisconnectTimeout,
			WorkspaceMu:                    opts.workspaceMu,
			OnChatUpdated:                  onChatUpdated,
			Logger:                         p.logger,
		}),
		chattool.StartWorkspace(p.db, opts.chat.ID, chattool.StartWorkspaceOptions{
			OwnerID:       opts.chat.OwnerID,
			BuildFn:       p.buildWorkspaceFn,
			AgentConnFn:   chattool.AgentConnFunc(p.agentConnFn),
			WorkspaceMu:   opts.workspaceMu,
			OnChatUpdated: onChatUpdated,
			Logger:        p.logger,
		}),
		chattool.StopWorkspace(p.db, opts.chat.ID, chattool.StopWorkspaceOptions{
			OwnerID:       opts.chat.OwnerID,
			BuildFn:       p.buildWorkspaceFn,
			WorkspaceMu:   opts.workspaceMu,
			OnChatUpdated: onChatUpdated,
			Logger:        p.logger,
		}),
	)
	automationsOK := opts.automationsAvailable
	if !opts.automationsChecked {
		automationsOK = p.manageAutomationsAvailable(ctx, opts.chat)
	}
	if automationsOK {
		tools = append(tools, p.manageAutomationsTool(opts.chat))
	}
	if opts.isPlanModeTurn {
		tools = append(tools, chattool.ProposePlan(chattool.ProposePlanOptions{
			GetWorkspaceConn: opts.workspaceCtx.getWorkspaceConn,
			ResolvePlanPath:  opts.resolvePlanPath,
			IsPlanTurn:       opts.isPlanModeTurn,
			StoreFile:        opts.storeFile,
		}))
	}

	subagentTools, err := p.subagentTools(ctx, func() database.Chat {
		return opts.chat
	}, opts.modelConfigID, opts.spawnAgentDescription)
	if err != nil {
		return nil, err
	}
	tools = append(tools, p.acpTools(ctx, opts)...)
	return append(tools, subagentTools...), nil
}

// reservedDynamicToolNames returns the names of built-in tools that a
// dynamic tool may not take. open_preview exists only with its experiment.
func (p *Server) reservedDynamicToolNames() []string {
	if p.experiments.Enabled(codersdk.ExperimentOpenPreview) {
		return []string{chattool.OpenPreviewToolName}
	}
	return nil
}

func appendDynamicTools(
	ctx context.Context,
	logger slog.Logger,
	tools []fantasy.AgentTool,
	raw pqtype.NullRawMessage,
	planMode database.NullChatPlanMode,
	chatMode database.NullChatMode,
	reservedNames []string,
) ([]fantasy.AgentTool, map[string]bool, error) {
	if isExploreSubagentMode(chatMode) || (planMode.Valid && planMode.ChatPlanMode == database.ChatPlanModePlan) {
		return tools, nil, nil
	}

	dynamicToolNames, err := parseDynamicToolNames(raw)
	if err != nil {
		return nil, nil, xerrors.Errorf("parse dynamic tool names: %w", err)
	}
	for _, name := range reservedNames {
		if dynamicToolNames[name] {
			logger.Warn(ctx, "dropping dynamic tool with a reserved name", slog.F("tool_name", name))
			delete(dynamicToolNames, name)
		}
	}
	if len(dynamicToolNames) == 0 {
		return tools, dynamicToolNames, nil
	}

	var dynamicToolDefs []codersdk.DynamicTool
	if raw.Valid {
		if err := json.Unmarshal(raw.RawMessage, &dynamicToolDefs); err != nil {
			return nil, nil, xerrors.Errorf("unmarshal dynamic tools: %w", err)
		}
	}

	for _, t := range tools {
		info := t.Info()
		if dynamicToolNames[info.Name] {
			logger.Warn(ctx, "dynamic tool name collides with built-in tool, built-in takes precedence",
				slog.F("tool_name", info.Name))
			delete(dynamicToolNames, info.Name)
		}
	}

	var filteredDefs []codersdk.DynamicTool
	for _, dt := range dynamicToolDefs {
		if dynamicToolNames[dt.Name] {
			filteredDefs = append(filteredDefs, dt)
		}
	}

	return append(tools, dynamicToolsFromSDK(logger, filteredDefs)...), dynamicToolNames, nil
}

// buildProviderTools creates provider-native tool definitions
// (like web search) based on the model configuration. These
// tools are executed server-side by the LLM provider.
func buildProviderTools(options *codersdk.ChatModelProviderOptions) []chatloop.ProviderTool {
	var tools []chatloop.ProviderTool

	if options == nil {
		return nil
	}

	if options.Anthropic != nil && options.Anthropic.WebSearchEnabled != nil && *options.Anthropic.WebSearchEnabled {
		tools = append(tools, chatloop.ProviderTool{
			Definition: anthropic.WebSearchTool(&anthropic.WebSearchToolOptions{
				AllowedDomains: options.Anthropic.AllowedDomains,
				BlockedDomains: options.Anthropic.BlockedDomains,
			}),
		})
	}

	if tool, ok := chatopenai.WebSearchTool(options.OpenAI); ok {
		tools = append(tools, chatloop.ProviderTool{
			Definition: tool,
		})
	}

	if options.Google != nil && options.Google.WebSearchEnabled != nil && *options.Google.WebSearchEnabled {
		tools = append(tools, chatloop.ProviderTool{
			Definition: fantasy.ProviderDefinedTool{
				ID:   "web_search",
				Name: "web_search",
			},
		})
	}

	return tools
}
