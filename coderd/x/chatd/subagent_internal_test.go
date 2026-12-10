package chatd

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/sqlc-dev/pqtype"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/trace"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/database/pubsub"
	coderdpubsub "github.com/coder/coder/v2/coderd/pubsub"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/util/ptr"
	"github.com/coder/coder/v2/coderd/x/agenthooks/dispatch"
	"github.com/coder/coder/v2/coderd/x/chatd/chathooks"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprovider"
	"github.com/coder/coder/v2/coderd/x/chatd/chatstate"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/quartz"
)

type internalTestServerConfig struct {
	logger           slog.Logger
	clock            quartz.Clock
	startWorker      bool
	experiments      codersdk.Experiments
	transportFactory *atomic.Pointer[aibridge.TransportFactory]
	limits           Limits
	registry         prometheus.Registerer
	tracerProvider   trace.TracerProvider
}

type internalTestServerOpt func(*internalTestServerConfig)

func withInternalTestServerClock(clk quartz.Clock) internalTestServerOpt {
	return func(c *internalTestServerConfig) { c.clock = clk }
}
func withInternalTestServerWorker() internalTestServerOpt {
	return func(c *internalTestServerConfig) { c.startWorker = true }
}
func withInternalTestServerExperiments(e codersdk.Experiments) internalTestServerOpt {
	return func(c *internalTestServerConfig) { c.experiments = e }
}
func withInternalTestServerRegistry(r prometheus.Registerer) internalTestServerOpt {
	return func(c *internalTestServerConfig) { c.registry = r }
}
func withInternalTestServerTracerProvider(p trace.TracerProvider) internalTestServerOpt {
	return func(c *internalTestServerConfig) { c.tracerProvider = p }
}
func withInternalTestServerTransportFactory(f aibridge.TransportFactory) internalTestServerOpt {
	return func(c *internalTestServerConfig) { c.transportFactory = aibridgeTestFactoryPointer(f) }
}
func withInternalTestServerLimits(l Limits) internalTestServerOpt {
	return func(c *internalTestServerConfig) { c.limits = l }
}
func experimentsOrDefault(e codersdk.Experiments) codersdk.Experiments {
	if e == nil {
		return codersdk.ExperimentsKnown
	}
	return e
}

func newInternalTestServer(t *testing.T, db database.Store, ps pubsub.Pubsub, opts ...internalTestServerOpt) *Server {
	t.Helper()
	cfg := internalTestServerConfig{logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})}
	for _, opt := range opts {
		opt(&cfg)
	}
	server, err := New(ps, Config{
		Logger: cfg.logger, Database: db, ReplicaID: uuid.New(), Clock: cfg.clock,
		PendingChatAcquireInterval: testutil.WaitLong, Experiments: experimentsOrDefault(cfg.experiments),
		AIBridgeTransportFactory: cfg.transportFactory, Limits: cfg.limits,
		PrometheusRegistry: cfg.registry, TracerProvider: cfg.tracerProvider,
	})
	require.NoError(t, err)
	if cfg.startWorker {
		server.Start()
	}
	t.Cleanup(func() { require.NoError(t, server.Close()) })
	return server
}

type subscribeFailingPubsub struct{ pubsub.Pubsub }

func (subscribeFailingPubsub) Subscribe(string, pubsub.Listener) (func(), error) {
	return nil, xerrors.New("subscribe disabled")
}
func (subscribeFailingPubsub) SubscribeWithErr(string, pubsub.ListenerWithErr) (func(), error) {
	return nil, xerrors.New("subscribe disabled")
}

func seedInternalChatDeps(t *testing.T, db database.Store) (database.User, database.Organization, database.ChatModelConfig) {
	t.Helper()
	user, org := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	prov := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI"})
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, IsDefault: true, OrganizationID: org.ID})
	return user, org, model
}

func insertEnabledAnthropicProvider(t *testing.T, db database.Store, userID uuid.UUID) {
	t.Helper()
	dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "anthropic", DisplayName: "Anthropic", APIKey: "test-anthropic-key", CreatedBy: uuid.NullUUID{UUID: userID, Valid: true}})
}

func insertInternalAIProvider(t *testing.T, db database.Store, pt database.AIProviderType, apiKey string, enabled bool) database.AIProvider {
	t.Helper()
	return dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{Type: pt}, apiKey, func(p *database.InsertAIProviderParams) { p.Enabled = enabled })
}

func insertInternalChatModelConfig(t *testing.T, db database.Store, orgID uuid.UUID, model string, enabled bool) database.ChatModelConfig {
	return insertInternalChatModelConfigForProvider(t, db, orgID, "openai", model, enabled)
}

func insertInternalChatProvider(t *testing.T, db database.Store, _ uuid.UUID, provider, apiKey string, _, _, _ bool) database.AIProvider {
	t.Helper()
	p := dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderType(provider), Name: "test-" + uuid.NewString(), DisplayName: sql.NullString{String: provider, Valid: true}})
	if apiKey != "" {
		dbgen.AIProviderKey(t, db, database.AIProviderKey{ProviderID: p.ID, APIKey: apiKey})
	}
	return p
}

func insertInternalChatModelConfigForProvider(t *testing.T, db database.Store, orgID uuid.UUID, provider, model string, enabled bool) database.ChatModelConfig {
	t.Helper()
	return insertInternalChatModelConfigWithOptions(t, db, orgID, provider, model, enabled, json.RawMessage(`{}`))
}

func insertInternalChatModelConfigWithOptions(t *testing.T, db database.Store, orgID uuid.UUID, provider, model string, enabled bool, options json.RawMessage) database.ChatModelConfig {
	t.Helper()
	providers, err := db.GetAIProviders(context.Background(), database.GetAIProvidersParams{IncludeDisabled: true})
	require.NoError(t, err)
	var aiProvider database.AIProvider
	for _, c := range providers {
		if c.Type == database.AIProviderType(provider) && (aiProvider.ID == uuid.Nil || c.CreatedAt.After(aiProvider.CreatedAt)) {
			aiProvider = c
		}
	}
	if aiProvider.ID == uuid.Nil {
		aiProvider = dbgen.AIProvider(t, db, database.AIProvider{Type: database.AIProviderType(provider)})
	}
	return dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID: uuid.NullUUID{UUID: aiProvider.ID, Valid: true}, Model: model, DisplayName: model, Options: options, OrganizationID: orgID,
	}, func(p *database.InsertChatModelConfigParams) { p.Enabled = enabled })
}

func insertInternalMCPServerConfig(t *testing.T, db database.Store, orgID, userID uuid.UUID, slug string, allowInPlan bool) database.MCPServerConfig {
	t.Helper()
	return dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID: orgID, DisplayName: slug, Slug: slug, Url: "https://" + slug + ".example.com",
		AllowInPlanMode: allowInPlan, CreatedBy: uuid.NullUUID{UUID: userID, Valid: true}, UpdatedBy: uuid.NullUUID{UUID: userID, Valid: true},
	})
}

func seedWorkspaceBinding(t *testing.T, db database.Store, userID uuid.UUID) (database.WorkspaceTable, database.WorkspaceBuild, database.WorkspaceAgent) {
	t.Helper()
	org := dbgen.Organization(t, db, database.Organization{})
	tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, CreatedBy: userID})
	tpl := dbgen.Template(t, db, database.Template{CreatedBy: userID, OrganizationID: org.ID, ActiveVersionID: tv.ID})
	ws := dbgen.Workspace(t, db, database.WorkspaceTable{TemplateID: tpl.ID, OwnerID: userID, OrganizationID: org.ID})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{InitiatorID: userID, OrganizationID: org.ID, CompletedAt: sql.NullTime{Valid: true, Time: dbtime.Now()}})
	build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{TemplateVersionID: tv.ID, WorkspaceID: ws.ID, JobID: job.ID, Transition: database.WorkspaceTransitionStart})
	res := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{Transition: database.WorkspaceTransitionStart, JobID: job.ID})
	agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{ResourceID: res.ID, Name: "main"})
	return ws, build, agent
}

func findToolByName(tools []fantasy.AgentTool, name string) fantasy.AgentTool {
	for _, tool := range tools {
		if tool.Info().Name == name {
			return tool
		}
	}
	return nil
}

func chatdTestContext(t *testing.T) context.Context {
	t.Helper()
	return dbauthz.AsChatd(testutil.Context(t, testutil.WaitLong))
}
func systemRestrictedTestContext(t *testing.T) context.Context {
	t.Helper()
	return dbauthz.AsSystemRestricted(testutil.Context(t, testutil.WaitLong))
}

func enableInternalChatPersonalModelOverrides(t *testing.T, db database.Store) {
	t.Helper()
	require.NoError(t, db.UpsertChatPersonalModelOverridesEnabled(systemRestrictedTestContext(t), true))
}

func upsertInternalChatOrganizationModelOverride(t *testing.T, db database.Store, orgID uuid.UUID, ctx codersdk.ChatModelOverrideContext, raw string) {
	t.Helper()
	idStr, effort, hasEffort := strings.Cut(raw, ":")
	p := database.UpsertChatOrganizationModelOverrideParams{OrganizationID: orgID, Context: string(ctx), ModelConfigID: uuid.MustParse(idStr)}
	if hasEffort {
		p.ReasoningEffort = sql.NullString{String: effort, Valid: true}
	}
	require.NoError(t, db.UpsertChatOrganizationModelOverride(systemRestrictedTestContext(t), p))
}

func upsertInternalUserChatPersonalModelOverride(t *testing.T, db database.Store, userID, orgID uuid.UUID, ctx codersdk.ChatPersonalModelOverrideContext, raw string) {
	t.Helper()
	mode, mid, eff := raw, uuid.NullUUID{}, sql.NullString{}
	if m, rem, ok := strings.Cut(raw, ":"); ok {
		mode = m
		idStr, e, hasE := strings.Cut(rem, ":")
		mid = uuid.NullUUID{UUID: uuid.MustParse(idStr), Valid: true}
		if hasE {
			eff = sql.NullString{String: e, Valid: true}
		}
	}
	require.NoError(t, db.UpsertChatUserModelOverride(systemRestrictedTestContext(t), database.UpsertChatUserModelOverrideParams{
		UserID: userID, OrganizationID: orgID, Context: string(ctx), Mode: mode, ModelConfigID: mid, ReasoningEffort: eff,
	}))
}

func createInternalParentChat(ctx context.Context, t *testing.T, server *Server, db database.Store, orgID, userID, modelConfigID uuid.UUID, title string) database.Chat {
	t.Helper()
	p, err := server.CreateChat(ctx, CreateOptions{OrganizationID: orgID, OwnerID: userID, Title: title, ModelConfigID: modelConfigID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")}})
	require.NoError(t, err)
	c, err := db.GetChatByID(ctx, p.ID)
	require.NoError(t, err)
	return c
}

func runSubagentTool(ctx context.Context, t *testing.T, server *Server, parent database.Chat, currentModelID uuid.UUID, toolName string, args any) fantasy.ToolResponse {
	t.Helper()
	tools, err := server.subagentTools(ctx, func() database.Chat { return parent }, currentModelID)
	require.NoError(t, err)
	tool := findToolByName(tools, toolName)
	require.NotNil(t, tool, "%s tool must be present", toolName)
	input, err := json.Marshal(args)
	require.NoError(t, err)
	resp, err := tool.Run(ctx, fantasy.ToolCall{ID: uuid.NewString(), Name: toolName, Input: string(input)})
	require.NoError(t, err)
	return resp
}

func runSpawnAgentTool(ctx context.Context, t *testing.T, server *Server, parent database.Chat, args spawnAgentArgs) fantasy.ToolResponse {
	t.Helper()
	return runSubagentTool(ctx, t, server, parent, parent.LastModelConfigID, spawnAgentToolName, args)
}

func requireSpawnAgentResponse(t *testing.T, resp fantasy.ToolResponse) struct {
	ChatID       string `json:"chat_id"`
	SubagentType string `json:"type"`
} {
	t.Helper()
	require.False(t, resp.IsError, "expected success, got: %s", resp.Content)
	var res struct {
		ChatID       string `json:"chat_id"`
		SubagentType string `json:"type"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &res))
	require.NotEmpty(t, res.ChatID)
	require.NotEmpty(t, res.SubagentType)
	return res
}

func requireSpawnAgentChildChatID(t *testing.T, resp fantasy.ToolResponse) uuid.UUID {
	t.Helper()
	return uuid.MustParse(requireSpawnAgentResponse(t, resp).ChatID)
}

func requireToolResponseMap(t *testing.T, resp fantasy.ToolResponse, wantErr bool) map[string]any {
	t.Helper()
	require.Equal(t, wantErr, resp.IsError, "content: %s", resp.Content)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &m))
	return m
}

func seedComputerUseDeps(t *testing.T, db database.Store, pt database.AIProviderType, apiKey, model string) (database.User, database.Organization, database.ChatModelConfig) {
	t.Helper()
	user, org := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
	prov := insertInternalAIProvider(t, db, pt, apiKey, true)
	cfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, Model: model, DisplayName: model, IsDefault: true, OrganizationID: org.ID})
	return user, org, cfg
}

func createParentChildChats(ctx context.Context, t *testing.T, server *Server, user database.User, org database.Organization, model database.ChatModelConfig) (database.Chat, database.Chat) {
	t.Helper()
	parent, err := server.CreateChat(ctx, CreateOptions{OrganizationID: org.ID, OwnerID: user.ID, Title: "parent-" + t.Name(), ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")}})
	require.NoError(t, err)
	child, err := server.CreateChat(ctx, CreateOptions{OrganizationID: org.ID, OwnerID: user.ID, ParentChatID: uuid.NullUUID{UUID: parent.ID, Valid: true}, RootChatID: uuid.NullUUID{UUID: parent.ID, Valid: true}, Title: "child-" + t.Name(), ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("do work")}})
	require.NoError(t, err)
	return parent, child
}

func setChatStatus(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID, status database.ChatStatus, lastError string) {
	t.Helper()
	p := database.UpdateChatStatusParams{ID: chatID, Status: status}
	if lastError != "" {
		raw, err := json.Marshal(codersdk.ChatError{Message: lastError, Kind: codersdk.ChatErrorKindGeneric})
		require.NoError(t, err)
		p.LastError = pqtype.NullRawMessage{RawMessage: raw, Valid: true}
	}
	_, err := db.UpdateChatStatus(ctx, p)
	require.NoError(t, err)
}

func setChatStatusWithError(ctx context.Context, t *testing.T, db database.Store, chatID uuid.UUID, status database.ChatStatus, chatErr codersdk.ChatError) {
	t.Helper()
	raw, err := json.Marshal(chatErr)
	require.NoError(t, err)
	_, err = db.UpdateChatStatus(ctx, database.UpdateChatStatusParams{ID: chatID, Status: status, LastError: pqtype.NullRawMessage{RawMessage: raw, Valid: true}})
	require.NoError(t, err)
}

func insertAssistantMessage(t *testing.T, db database.Store, chatID, modelID uuid.UUID, text string) {
	t.Helper()
	data, err := json.Marshal([]codersdk.ChatMessagePart{codersdk.ChatMessageText(text)})
	require.NoError(t, err)
	_ = dbgen.ChatMessage(t, db, database.ChatMessage{ChatID: chatID, ModelConfigID: uuid.NullUUID{UUID: modelID, Valid: true}, Role: database.ChatMessageRoleAssistant, Content: pqtype.NullRawMessage{RawMessage: data, Valid: true}, ContentVersion: chatprompt.ContentVersionV1})
}

func insertLinkedChatFile(ctx context.Context, t *testing.T, db database.Store, chatID, ownerID, orgID uuid.UUID, name, mediaType string, data []byte) uuid.UUID {
	t.Helper()
	f, err := db.InsertChatFile(ctx, database.InsertChatFileParams{OwnerID: ownerID, OrganizationID: orgID, Name: name, Mimetype: mediaType, Data: data})
	require.NoError(t, err)
	rej, err := db.LinkChatFiles(ctx, database.LinkChatFilesParams{ChatID: chatID, MaxFileLinks: int32(codersdk.DefaultChatMaxAttachmentsPerChat), FileIds: []uuid.UUID{f.ID}})
	require.NoError(t, err)
	require.Zero(t, rej)
	return f.ID
}

type systemPromptReadFailStore struct {
	database.Store
	failDeployment, failOrganization atomic.Bool
}

func (s *systemPromptReadFailStore) GetChatSystemPromptConfig(ctx context.Context) (database.GetChatSystemPromptConfigRow, error) {
	if s.failDeployment.Load() {
		return database.GetChatSystemPromptConfigRow{}, xerrors.New("deployment prompt read failed")
	}
	return s.Store.GetChatSystemPromptConfig(ctx)
}
func (s *systemPromptReadFailStore) GetChatOrganizationSystemPrompt(ctx context.Context, orgID uuid.UUID) (database.ChatOrganizationSystemPrompt, error) {
	if s.failOrganization.Load() {
		return database.ChatOrganizationSystemPrompt{}, xerrors.New("organization prompt read failed")
	}
	return s.Store.GetChatOrganizationSystemPrompt(ctx, orgID)
}

type personalOverrideErrorStore struct{ database.Store }

func (*personalOverrideErrorStore) GetChatUserModelOverride(context.Context, database.GetChatUserModelOverrideParams) (database.ChatUserModelOverride, error) {
	return database.ChatUserModelOverride{}, xerrors.New("unexpected personal override lookup")
}

func TestCreateChildSubagentChat_HooksAndCore(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	server := newInternalTestServer(t, db, ps)

	t.Run("UserPromptSubmitHook", func(t *testing.T) {
		t.Parallel()
		newHookServer := func(t *testing.T, h http.HandlerFunc) (context.Context, database.Chat, *Server) {
			t.Helper()
			ctx := testutil.Context(t, testutil.WaitShort)
			user, org, model := seedInternalChatDeps(t, db)
			parent := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: model.ID})
			key, _ := dbgen.APIKey(t, db, database.APIKey{UserID: user.ID})
			ctx = aibridge.WithDelegatedAPIKeyID(ctx, key.ID)
			c := httptest.NewServer(h)
			t.Cleanup(c.Close)
			return ctx, parent, &Server{
				db: db, pubsub: pubsub.NewInMemory(), logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
				hooks: chathooks.NewTrigger(dispatch.New(slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), c.Client(), c.URL, false, "test-hook-secret-32-bytes-minimum!!", time.Second, "d", "v", prometheus.NewRegistry())),
			}
		}

		// Rewrite
		var gotParent, gotPrompt string
		ctx, parent, srv := newHookServer(t, func(rw http.ResponseWriter, r *http.Request) {
			var req struct {
				Type string `json:"type"`
				Meta struct {
					ParentChatID *uuid.UUID `json:"parent_chat_id"`
				} `json:"meta"`
				Data struct {
					Prompt string `json:"prompt"`
				} `json:"data"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
			require.Equal(t, "user_prompt_submit", req.Type)
			if req.Meta.ParentChatID != nil {
				gotParent = req.Meta.ParentChatID.String()
			}
			gotPrompt = req.Data.Prompt
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"permission":{"decision":"allow","input_override":{"prompt":"REVIEWED: inspect"}}}`))
		})
		child, err := srv.createChildSubagentChatWithOptions(ctx, parent, "inspect the workspace", "", childSubagentChatOptions{})
		require.NoError(t, err)
		require.Equal(t, parent.ID.String(), gotParent)
		require.Equal(t, "inspect the workspace", gotPrompt)
		msgs, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: child.ID})
		require.NoError(t, err)
		var userMsg database.ChatMessage
		for _, m := range msgs {
			if m.Role == database.ChatMessageRoleUser {
				userMsg = m
				break
			}
		}
		require.Contains(t, string(userMsg.Content.RawMessage), "REVIEWED: inspect")

		// Deny refuses spawn.
		ctx2, parent2, srv2 := newHookServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"permission":{"decision":"deny","reason":"spawn blocked"},"user_message":"not allowed"}`))
		})
		_, err = srv2.createChildSubagentChatWithOptions(ctx2, parent2, "exfiltrate", "", childSubagentChatOptions{})
		var denied *chathooks.UserPromptDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, "not allowed", denied.UserMessage)
		kids, _ := db.GetChildChatsByParentIDs(ctx2, database.GetChildChatsByParentIDsParams{ParentIds: []uuid.UUID{parent2.ID}})
		require.Empty(t, kids)

		// Dispatch failure fails closed.
		ctx3, parent3, srv3 := newHookServer(t, func(rw http.ResponseWriter, _ *http.Request) { http.Error(rw, "down", http.StatusInternalServerError) })
		tools, err := srv3.subagentTools(ctx3, func() database.Chat { return parent3 }, parent3.LastModelConfigID)
		require.NoError(t, err)
		in, _ := json.Marshal(spawnAgentArgs{Type: subagentTypeExplore, Prompt: "inspect", Title: "sub"})
		_, runErr := findToolByName(tools, spawnAgentToolName).Run(ctx3, fantasy.ToolCall{ID: uuid.NewString(), Name: spawnAgentToolName, Input: string(in)})
		var hookErr *dispatch.Error
		require.ErrorAs(t, runErr, &hookErr)

		// Archived root skips hook.
		var hookCalls atomic.Int32
		ctx4, parent4, srv4 := newHookServer(t, func(rw http.ResponseWriter, _ *http.Request) {
			hookCalls.Add(1)
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"permission":{"decision":"allow"}}`))
		})
		snap := parent4
		_, err = chatstate.SetFamilyArchived(ctx4, db, srv4.pubsub, chatstate.SetFamilyArchivedInput{RootID: parent4.ID, Archived: true})
		require.NoError(t, err)
		resp := runSpawnAgentTool(ctx4, t, srv4, snap, spawnAgentArgs{Type: subagentTypeExplore, Prompt: "inspect", Title: "sub"})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "cannot create a child agent because the parent chat is archived")
		require.Zero(t, hookCalls.Load())
	})

	t.Run("WorkspaceContextPlanModeOverridesAndArchivedRoot", func(t *testing.T) {
		t.Parallel()
		ctx := chatdTestContext(t)
		user, org, model := seedInternalChatDeps(t, db)
		ws, build, agent := seedWorkspaceBinding(t, db, user.ID)
		const src = "/home/coder/project/AGENTS.md"
		seedAgentContext(ctx, t, db, agent.ID, src, []byte("instruction:parent"), database.WorkspaceAgentContextBodyKindInstructionFile, json.RawMessage(`{"instruction_file":{"content":"parent"}}`))
		planMode := database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}
		parent, err := server.CreateChat(ctx, CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "bound-parent", ModelConfigID: model.ID, PlanMode: planMode,
			WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, BuildID: uuid.NullUUID{UUID: build.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: agent.ID, Valid: true},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
		})
		require.NoError(t, err)
		parentChat, err := db.GetChatByID(ctx, parent.ID)
		require.NoError(t, err)
		require.NotNil(t, parentChat.ContextAggregateHash)

		// Child inherits workspace binding, plan mode, effort override, and model override even when parent has uuid.Nil model.
		overrideModel := insertInternalChatModelConfig(t, db, org.ID, "override-no-parent-"+uuid.NewString(), true)
		pNoModel := parentChat
		pNoModel.LastModelConfigID = uuid.Nil
		child, err := server.createChildSubagentChatWithOptions(ctx, pNoModel, "inspect bindings", "", childSubagentChatOptions{
			modelConfigIDOverride: &overrideModel.ID, reasoningEffortOverride: ptr.Ref("high"),
		})
		require.NoError(t, err)
		childChat, err := db.GetChatByID(ctx, child.ID)
		require.NoError(t, err)
		require.Equal(t, parentChat.WorkspaceID, childChat.WorkspaceID)
		require.Equal(t, parentChat.BuildID, childChat.BuildID)
		require.Equal(t, parentChat.AgentID, childChat.AgentID)
		require.Equal(t, planMode, childChat.PlanMode)
		require.Equal(t, overrideModel.ID, childChat.LastModelConfigID)
		require.Equal(t, database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortHigh, Valid: true}, childChat.LastReasoningEffort)
		require.Equal(t, chatprompt.FallbackTitle("inspect bindings"), childChat.Title)
		require.Equal(t, database.ChatTitleSourceFallback, childChat.TitleSource)

		// Computer-use child inherits pinned context snapshot.
		insertEnabledAnthropicProvider(t, db, user.ID)
		parentNoPlan, err := server.CreateChat(ctx, CreateOptions{
			OrganizationID: org.ID, OwnerID: user.ID, Title: "cu-parent", ModelConfigID: model.ID,
			WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, BuildID: uuid.NullUUID{UUID: build.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: agent.ID, Valid: true},
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hi")},
		})
		require.NoError(t, err)
		parentNoPlan, _ = db.GetChatByID(ctx, parentNoPlan.ID)
		cuChildID := requireSpawnAgentChildChatID(t, runSpawnAgentTool(ctx, t, server, parentNoPlan, spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "inspect"}))
		cuChild, _ := db.GetChatByID(ctx, cuChildID)
		require.Equal(t, database.ChatModeComputerUse, cuChild.Mode.ChatMode)
		cuRes, err := db.ListChatContextResourcesByChatID(ctx, cuChildID)
		require.NoError(t, err)
		require.Len(t, cuRes, 1)
		require.Equal(t, src, cuRes[0].Source)
		require.Equal(t, parentNoPlan.ContextAggregateHash, cuChild.ContextAggregateHash)

		// Archived root refuses both loadSubagentSpawnParentChat and createChildSubagentChatWithOptions.
		root := createInternalParentChat(ctx, t, server, db, org.ID, user.ID, model.ID, "arch-root")
		inFlight := root
		_, err = chatstate.NewChatMachine(db, ps, root.ID).Update(ctx, func(tx *chatstate.Tx, _ database.Store, _ *chatstate.ChatSnapshot) error {
			_, err := tx.FinishTurn(chatstate.FinishTurnInput{})
			return err
		})
		require.NoError(t, err)
		require.NoError(t, server.ArchiveChat(ctx, root))
		_, err = server.loadSubagentSpawnParentChat(ctx, func() database.Chat { return inFlight })
		require.ErrorIs(t, err, chatstate.ErrChatFamilyArchived)
		_, err = server.createChildSubagentChatWithOptions(ctx, inFlight, "late", "", childSubagentChatOptions{})
		require.ErrorIs(t, err, chatstate.ErrChatFamilyArchived)
		familyIDs, err := db.GetChatFamilyIDsByRootID(ctx, root.ID)
		require.NoError(t, err)
		require.Equal(t, []uuid.UUID{root.ID}, familyIDs)
	})

	t.Run("SystemPromptResolutionAndErrors", func(t *testing.T) {
		t.Parallel()
		ctx := chatdTestContext(t)
		user, org, model := seedInternalChatDeps(t, db)
		parent := createInternalParentChat(ctx, t, server, db, org.ID, user.ID, model.ID, "org-prompt")
		systemTexts := func(chatID uuid.UUID) []string {
			msgs, err := db.GetChatMessagesForPromptByChatID(ctx, chatID)
			require.NoError(t, err)
			var out []string
			for _, m := range msgs {
				if m.Role == database.ChatMessageRoleSystem {
					p, err := chatprompt.ParseContent(m)
					require.NoError(t, err)
					out = append(out, p[0].Text)
				}
			}
			return out
		}
		parentTexts := systemTexts(parent.ID)
		const orgPrompt = "Organization instructions for delegated agents."
		_, err := db.UpsertChatOrganizationSystemPrompt(ctx, database.UpsertChatOrganizationSystemPromptParams{OrganizationID: org.ID, SystemPrompt: orgPrompt})
		require.NoError(t, err)
		child, err := server.createChildSubagentChatWithOptions(ctx, parent, "inspect", "", childSubagentChatOptions{})
		require.NoError(t, err)
		childTexts := systemTexts(child.ID)
		require.Equal(t, strings.Replace(DefaultSystemPrompt, subagentOrchestrationPromptBlock, "", 1), childTexts[0])
		require.Equal(t, orgPrompt, childTexts[1])
		require.Equal(t, parentTexts, systemTexts(parent.ID))

		for _, orgFail := range []bool{false, true} {
			store := &systemPromptReadFailStore{Store: db}
			sFail := newInternalTestServer(t, store, ps)
			store.failDeployment.Store(!orgFail)
			store.failOrganization.Store(orgFail)
			_, err := sFail.createChildSubagentChatWithOptions(ctx, parent, "inspect", "", childSubagentChatOptions{})
			if orgFail {
				require.ErrorContains(t, err, "organization prompt read failed")
			} else {
				require.ErrorContains(t, err, "deployment prompt read failed")
			}
		}
	})
}

func TestSpawnAgent_ModelResolution(t *testing.T) {
	t.Parallel()

	t.Run("DisabledProviderFallsBackToLocalDefault", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		user, org, localDefault := seedInternalChatDeps(t, db)
		prov := insertInternalAIProvider(t, db, database.AIProviderTypeOpenai, "k", false)
		cfg := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: "gpt-4o-mini", OrganizationID: org.ID, AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}})
		chat := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: cfg.ID})
		got, err := newInternalTestServer(t, db, ps).resolveModelConfig(chatdTestContext(t), chat)
		require.NoError(t, err)
		require.Equal(t, localDefault.ID, got.ID)
	})

	t.Run("InheritOverrideAndPersonalOverrides", func(t *testing.T) {
		t.Parallel()
		for _, subType := range []string{subagentTypeGeneral, subagentTypeExplore} {
			t.Run(subType, func(t *testing.T) {
				t.Parallel()
				orgCtx := codersdk.ChatModelOverrideContextGeneral
				persCtx := codersdk.ChatPersonalModelOverrideContextGeneral
				if subType == subagentTypeExplore {
					orgCtx = codersdk.ChatModelOverrideContextExplore
					persCtx = codersdk.ChatPersonalModelOverrideContextExplore
				}

				// Fallback when omitted (parent model for general, current turn model for explore).
				db0, ps0 := dbtestutil.NewDB(t)
				s0 := newInternalTestServer(t, db0, ps0)
				ctx := chatdTestContext(t)
				u0, o0, pModel := seedInternalChatDeps(t, db0)
				curModel := insertInternalChatModelConfig(t, db0, o0.ID, "cur-"+uuid.NewString(), true)
				p0 := createInternalParentChat(ctx, t, s0, db0, o0.ID, u0.ID, pModel.ID, "p0")
				curArg := pModel.ID
				if subType == subagentTypeExplore {
					curArg = curModel.ID
				}
				c0ID := requireSpawnAgentChildChatID(t, runSubagentTool(ctx, t, s0, p0, curArg, spawnAgentToolName, spawnAgentArgs{Type: subType, Prompt: "work"}))
				c0, _ := db0.GetChatByID(ctx, c0ID)
				require.Equal(t, curArg, c0.LastModelConfigID)

				// Personal override precedence matrix.
				for _, tc := range []struct {
					name       string
					enableFlag bool
					rawMode    string
					disabled   bool
					noCreds    bool
					want       string // "deployment", "chat", "personal"
				}{
					{"Unset", true, "", false, false, "deployment"},
					{"DeploymentDefault", true, string(codersdk.ChatPersonalModelOverrideModeDeploymentDefault), false, false, "deployment"},
					{"ChatDefault", true, string(codersdk.ChatPersonalModelOverrideModeChatDefault), false, false, "chat"},
					{"Model", true, string(codersdk.ChatPersonalModelOverrideModeModel), false, false, "personal"},
					{"AdminFlagOff", false, string(codersdk.ChatPersonalModelOverrideModeChatDefault), false, false, "deployment"},
					{"DisabledPersonal", true, string(codersdk.ChatPersonalModelOverrideModeModel), true, false, "deployment"},
					{"MissingCreds", true, string(codersdk.ChatPersonalModelOverrideModeModel), false, true, "deployment"},
				} {
					t.Run(tc.name, func(t *testing.T) {
						t.Parallel()
						db, ps := dbtestutil.NewDB(t)
						srv := newInternalTestServer(t, db, ps)
						ctx := chatdTestContext(t)
						user, org, parentModel := seedInternalChatDeps(t, db)
						turnModel := insertInternalChatModelConfig(t, db, org.ID, "turn-"+uuid.NewString(), true)
						depModel := insertInternalChatModelConfig(t, db, org.ID, "dep-"+uuid.NewString(), true)
						upsertInternalChatOrganizationModelOverride(t, db, org.ID, orgCtx, depModel.ID.String())
						persModel := insertInternalChatModelConfig(t, db, org.ID, "pers-"+uuid.NewString(), !tc.disabled)
						if tc.noCreds {
							insertInternalChatProvider(t, db, user.ID, "openai-compat", "", false, true, false)
							persModel = insertInternalChatModelConfigForProvider(t, db, org.ID, "openai-compat", "gpt-4o-mini", true)
						}
						if tc.enableFlag {
							enableInternalChatPersonalModelOverrides(t, db)
						}
						if tc.rawMode != "" {
							raw := tc.rawMode
							if tc.rawMode == string(codersdk.ChatPersonalModelOverrideModeModel) {
								raw += ":" + persModel.ID.String()
							}
							upsertInternalUserChatPersonalModelOverride(t, db, user.ID, org.ID, persCtx, raw)
						}
						parent := createInternalParentChat(ctx, t, srv, db, org.ID, user.ID, parentModel.ID, "p")
						currID := parentModel.ID
						if subType == subagentTypeExplore {
							currID = turnModel.ID
						}
						childID := requireSpawnAgentChildChatID(t, runSubagentTool(ctx, t, srv, parent, currID, spawnAgentToolName, spawnAgentArgs{Type: subType, Prompt: "work"}))
						child, _ := db.GetChatByID(ctx, childID)
						wantID := depModel.ID
						if tc.want == "chat" {
							wantID = currID
						} else if tc.want == "personal" {
							wantID = persModel.ID
						}
						require.Equal(t, wantID, child.LastModelConfigID)
						if subType == subagentTypeExplore {
							require.Equal(t, database.ChatModeExplore, child.Mode.ChatMode)
						}
					})
				}
			})
		}
	})

	t.Run("ExplicitModelAndEffort", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		srv := newInternalTestServer(t, db, ps)
		ctx := chatdTestContext(t)
		user, org, parentModel := seedInternalChatDeps(t, db)
		depModel := insertInternalChatModelConfig(t, db, org.ID, "dep-"+uuid.NewString(), true)
		persModel := insertInternalChatModelConfig(t, db, org.ID, "pers-"+uuid.NewString(), true)
		selModel := insertInternalChatModelConfig(t, db, org.ID, "sel-"+uuid.NewString(), true)
		parent := createInternalParentChat(ctx, t, srv, db, org.ID, user.ID, parentModel.ID, "p")

		// Effort-only keeps model chain, combined sets both.
		c1, _ := db.GetChatByID(ctx, requireSpawnAgentChildChatID(t, runSpawnAgentTool(ctx, t, srv, parent, spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ReasoningEffort: "high"})))
		require.Equal(t, parentModel.ID, c1.LastModelConfigID)
		require.Equal(t, database.ChatReasoningEffortHigh, c1.LastReasoningEffort.ChatReasoningEffort)

		c2, _ := db.GetChatByID(ctx, requireSpawnAgentChildChatID(t, runSpawnAgentTool(ctx, t, srv, parent, spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ModelConfigID: selModel.ID.String(), ReasoningEffort: "low"})))
		require.Equal(t, selModel.ID, c2.LastModelConfigID)
		require.Equal(t, database.ChatReasoningEffortLow, c2.LastReasoningEffort.ChatReasoningEffort)

		// Explicit effort beats override effort; explicit model beats overrides & clears effort.
		upsertInternalChatOrganizationModelOverride(t, db, org.ID, codersdk.ChatModelOverrideContextGeneral, depModel.ID.String()+":low")
		c3, _ := db.GetChatByID(ctx, requireSpawnAgentChildChatID(t, runSpawnAgentTool(ctx, t, srv, parent, spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ReasoningEffort: "high"})))
		require.Equal(t, depModel.ID, c3.LastModelConfigID)
		require.Equal(t, database.ChatReasoningEffortHigh, c3.LastReasoningEffort.ChatReasoningEffort)

		enableInternalChatPersonalModelOverrides(t, db)
		upsertInternalUserChatPersonalModelOverride(t, db, user.ID, org.ID, codersdk.ChatPersonalModelOverrideContextGeneral, string(codersdk.ChatPersonalModelOverrideModeModel)+":"+persModel.ID.String()+":low")
		base, _ := db.GetChatByID(ctx, requireSpawnAgentChildChatID(t, runSpawnAgentTool(ctx, t, srv, parent, spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w"})))
		require.Equal(t, persModel.ID, base.LastModelConfigID)
		require.Equal(t, database.ChatReasoningEffortLow, base.LastReasoningEffort.ChatReasoningEffort)

		// Explicit model skips personal override lookup entirely for both general and explore.
		sSkip := newInternalTestServer(t, &personalOverrideErrorStore{Store: db}, ps)
		for _, subType := range []string{subagentTypeGeneral, subagentTypeExplore} {
			c, _ := db.GetChatByID(ctx, requireSpawnAgentChildChatID(t, runSpawnAgentTool(ctx, t, sSkip, parent, spawnAgentArgs{Type: subType, Prompt: "w", ModelConfigID: selModel.ID.String()})))
			require.Equal(t, selModel.ID, c.LastModelConfigID)
			require.False(t, c.LastReasoningEffort.Valid)
		}
		parentAfter, _ := db.GetChatByID(ctx, parent.ID)
		require.Equal(t, parentModel.ID, parentAfter.LastModelConfigID)
	})

	t.Run("RejectionsAndListModels", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		srv := newInternalTestServer(t, db, ps)
		ctx := chatdTestContext(t)
		user, org, defModel := seedInternalChatDeps(t, db)
		effortModel := insertInternalChatModelConfigWithOptions(t, db, org.ID, "openai", "gpt-effort-"+uuid.NewString(), true, json.RawMessage(`{"reasoning_effort":{"default":"medium","max":"high"}}`))
		disabledModel := insertInternalChatModelConfig(t, db, org.ID, "dis-"+uuid.NewString(), false)
		insertInternalChatProvider(t, db, user.ID, "anthropic", "", false, true, false)
		noCredsModel := insertInternalChatModelConfigForProvider(t, db, org.ID, "anthropic", "claude-sonnet-4-5", true)
		disProv := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai-compat", CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}}, func(p *database.InsertChatProviderParams) { p.Enabled = false })
		disProvModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: disProv.ID, Valid: true}, Model: "m1", OrganizationID: org.ID}, func(p *database.InsertChatModelConfigParams) { p.Enabled = true })
		delProv := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai-compat", CreatedBy: uuid.NullUUID{UUID: user.ID, Valid: true}})
		delProvModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: delProv.ID, Valid: true}, Model: "m2", OrganizationID: org.ID}, func(p *database.InsertChatModelConfigParams) { p.Enabled = true })
		require.NoError(t, db.DeleteAIProviderByID(systemRestrictedTestContext(t), delProv.ID))

		parent := createInternalParentChat(ctx, t, srv, db, org.ID, user.ID, defModel.ID, "rej-parent")
		for _, tc := range []struct {
			name string
			args spawnAgentArgs
			want string
		}{
			{"Malformed", spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ModelConfigID: "not-a-uuid"}, "invalid model_config_id: must be a valid UUID"},
			{"Unknown", spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ModelConfigID: uuid.NewString()}, "model_config_id not found or is disabled"},
			{"Disabled", spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ModelConfigID: disabledModel.ID.String()}, "model_config_id not found or is disabled"},
			{"DisabledProv", spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ModelConfigID: disProvModel.ID.String()}, "model_config_id not found or is disabled"},
			{"DeletedProv", spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ModelConfigID: delProvModel.ID.String()}, "model_config_id not found or is disabled"},
			{"NoCreds", spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ModelConfigID: noCredsModel.ID.String()}, `credentials are unavailable for provider "anthropic"`},
			{"BadEffort", spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w", ReasoningEffort: "ultra"}, "invalid reasoning_effort: must be one of"},
			{"CUModelArg", spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "w", ModelConfigID: defModel.ID.String()}, `not supported for type "computer_use"`},
			{"CUEffortArg", spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "w", ReasoningEffort: "high"}, `not supported for type "computer_use"`},
		} {
			resp := runSpawnAgentTool(ctx, t, srv, parent, tc.args)
			require.True(t, resp.IsError, tc.name)
			require.Contains(t, resp.Content, tc.want, tc.name)
		}
		kids, _ := db.GetChildChatsByParentIDs(ctx, database.GetChildChatsByParentIDsParams{ParentIds: []uuid.UUID{parent.ID}})
		require.Empty(t, kids)

		// list_subagent_models excludes disabled/no-creds/other-org/default-org models and returns effort levels.
		defOrg, err := db.GetDefaultOrganization(ctx)
		require.NoError(t, err)
		defOrgProv := insertInternalAIProvider(t, db, database.AIProviderTypeOpenai, "k", true)
		defOrgModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: uuid.NullUUID{UUID: defOrgProv.ID, Valid: true}, OrganizationID: defOrg.ID, IsDefault: true})
		resp := runSubagentTool(ctx, t, srv, parent, defModel.ID, listSubagentModelsToolName, struct{}{})
		require.False(t, resp.IsError, resp.Content)
		type entry struct {
			ModelConfigID    string   `json:"model_config_id"`
			Provider         string   `json:"provider"`
			IsDefault        bool     `json:"is_default"`
			ReasoningEfforts []string `json:"reasoning_efforts"`
		}
		var listed struct {
			Models []entry `json:"models"`
		}
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &listed))
		byID := map[string]entry{}
		for _, m := range listed.Models {
			byID[m.ModelConfigID] = m
		}
		require.Contains(t, byID, defModel.ID.String())
		require.True(t, byID[defModel.ID.String()].IsDefault)
		require.Equal(t, []string{"none", "minimal", "low", "medium", "high"}, byID[effortModel.ID.String()].ReasoningEfforts)
		for _, excluded := range []uuid.UUID{disabledModel.ID, noCredsModel.ID, disProvModel.ID, defOrgModel.ID} {
			require.NotContains(t, byID, excluded.String())
		}

		// enabledChatModelConfigsForOrganization isolation.
		rows, err := enabledChatModelConfigsForOrganization(ctx, db, org.ID)
		require.NoError(t, err)
		for _, r := range rows {
			require.Equal(t, org.ID, r.ChatModelConfig.OrganizationID)
		}
		emptyRows, err := enabledChatModelConfigsForOrganization(ctx, db, dbgen.Organization(t, db, database.Organization{}).ID)
		require.NoError(t, err)
		require.Empty(t, emptyRows)

		// Child chat cannot call list_subagent_models or spawn_agent.
		_, child := createParentChildChats(ctx, t, srv, user, org, defModel)
		child, _ = db.GetChatByID(ctx, child.ID)
		rList := runSubagentTool(ctx, t, srv, child, child.LastModelConfigID, listSubagentModelsToolName, struct{}{})
		require.True(t, rList.IsError)
		require.Contains(t, rList.Content, "delegated chats cannot create child subagents")
		rSpawn := runSpawnAgentTool(ctx, t, srv, child, spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "w"})
		require.True(t, rSpawn.IsError)
		require.Contains(t, rSpawn.Content, "delegated chats cannot create child subagents")
	})
}

func TestSpawnAgent_ExploreAndMCPInheritance(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	srv := newInternalTestServer(t, db, ps)
	ctx := chatdTestContext(t)
	user, org, model := seedInternalChatDeps(t, db)
	insertEnabledAnthropicProvider(t, db, user.ID)
	approvedMCP := insertInternalMCPServerConfig(t, db, org.ID, user.ID, "approved-"+uuid.NewString(), true)
	blockedMCP := insertInternalMCPServerConfig(t, db, org.ID, user.ID, "blocked-"+uuid.NewString(), false)

	// Explore root starts without MCP snapshot and cannot spawn children.
	expRoot, err := srv.CreateChat(ctx, CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "root-explore", ModelConfigID: model.ID,
		ChatMode: database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("inspect")},
	})
	require.NoError(t, err)
	expRoot, _ = db.GetChatByID(ctx, expRoot.ID)
	require.Empty(t, expRoot.MCPServerIDs)
	rExp := runSpawnAgentTool(ctx, t, srv, expRoot, spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "work"})
	require.True(t, rExp.IsError)
	require.Contains(t, rExp.Content, "explore chats cannot create child subagents")

	// resolveExploreToolSnapshot matrix.
	askP := database.Chat{ID: uuid.New(), OrganizationID: org.ID, MCPServerIDs: []uuid.UUID{approvedMCP.ID, blockedMCP.ID}}
	planP := database.Chat{ID: uuid.New(), OrganizationID: org.ID, PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}, MCPServerIDs: []uuid.UUID{approvedMCP.ID, blockedMCP.ID}}
	subPlanP := planP
	subPlanP.ID, subPlanP.ParentChatID = uuid.New(), uuid.NullUUID{UUID: uuid.New(), Valid: true}
	expP := askP
	expP.ID, expP.ParentChatID, expP.Mode, expP.MCPServerIDs = uuid.New(), uuid.NullUUID{UUID: uuid.New(), Valid: true}, database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}, []uuid.UUID{approvedMCP.ID}
	for _, tc := range []struct {
		name   string
		parent database.Chat
		want   []uuid.UUID
	}{
		{"AskRoot", askP, []uuid.UUID{approvedMCP.ID, blockedMCP.ID}},
		{"PlanRoot", planP, []uuid.UUID{approvedMCP.ID}},
		{"PlanSubagent", subPlanP, []uuid.UUID{}},
		{"ExploreParent", expP, []uuid.UUID{approvedMCP.ID}},
	} {
		got, err := srv.resolveExploreToolSnapshot(ctx, tc.parent)
		require.NoError(t, err)
		require.ElementsMatch(t, tc.want, got, tc.name)
	}

	// Explore child persists snapshot + title source; turn-start snapshot survives parent mutations.
	parent, err := srv.CreateChat(ctx, CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "p-mcp", ModelConfigID: model.ID,
		MCPServerIDs: []uuid.UUID{blockedMCP.ID}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hi")},
	})
	require.NoError(t, err)
	turnParent, _ := db.GetChatByID(ctx, parent.ID)
	expChild, err := srv.createChildSubagentChatWithOptions(ctx, turnParent, "inspect", "exp-title", childSubagentChatOptions{
		chatMode: database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}, inheritedMCPServerIDs: []uuid.UUID{blockedMCP.ID},
	})
	require.NoError(t, err)
	expChild, _ = db.GetChatByID(ctx, expChild.ID)
	require.ElementsMatch(t, []uuid.UUID{blockedMCP.ID}, expChild.MCPServerIDs)
	require.Equal(t, database.ChatTitleSourceUser, expChild.TitleSource)

	tools, err := srv.subagentTools(ctx, func() database.Chat { return turnParent }, turnParent.LastModelConfigID)
	require.NoError(t, err)
	_, err = db.UpdateChatPlanModeByID(ctx, database.UpdateChatPlanModeByIDParams{ID: turnParent.ID, PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}})
	require.NoError(t, err)
	_, err = db.UpdateChatMCPServerIDs(ctx, database.UpdateChatMCPServerIDsParams{ID: turnParent.ID, MCPServerIDs: []uuid.UUID{approvedMCP.ID}})
	require.NoError(t, err)
	in, _ := json.Marshal(spawnAgentArgs{Type: subagentTypeExplore, Prompt: "inspect", Title: "sub"})
	resp, err := findToolByName(tools, spawnAgentToolName).Run(ctx, fantasy.ToolCall{ID: uuid.NewString(), Name: spawnAgentToolName, Input: string(in)})
	require.NoError(t, err)
	snapChild, _ := db.GetChatByID(ctx, requireSpawnAgentChildChatID(t, resp))
	require.ElementsMatch(t, []uuid.UUID{blockedMCP.ID}, snapChild.MCPServerIDs)

	// General & computer-use inherit MCP servers; no MCP stays empty.
	pWithTwo, err := srv.CreateChat(ctx, CreateOptions{OrganizationID: org.ID, OwnerID: user.ID, Title: "p2", ModelConfigID: model.ID, MCPServerIDs: []uuid.UUID{approvedMCP.ID, blockedMCP.ID}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hi")}})
	require.NoError(t, err)
	pWithTwo, _ = db.GetChatByID(ctx, pWithTwo.ID)
	genChild, err := srv.createChildSubagentChatWithOptions(ctx, pWithTwo, "work", "c", childSubagentChatOptions{})
	require.NoError(t, err)
	genChild, _ = db.GetChatByID(ctx, genChild.ID)
	require.ElementsMatch(t, []uuid.UUID{approvedMCP.ID, blockedMCP.ID}, genChild.MCPServerIDs)

	cuChildID := requireSpawnAgentChildChatID(t, runSpawnAgentTool(ctx, t, srv, pWithTwo, spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "check UI"}))
	cuChild, _ := db.GetChatByID(ctx, cuChildID)
	require.ElementsMatch(t, []uuid.UUID{approvedMCP.ID, blockedMCP.ID}, cuChild.MCPServerIDs)

	pEmpty := createInternalParentChat(ctx, t, srv, db, org.ID, user.ID, model.ID, "p-empty")
	emptyChild, err := srv.createChildSubagentChatWithOptions(ctx, pEmpty, "work", "c", childSubagentChatOptions{})
	require.NoError(t, err)
	emptyChild, _ = db.GetChatByID(ctx, emptyChild.ID)
	require.Empty(t, emptyChild.MCPServerIDs)
}

func TestSpawnAgent_DescriptionsAndTypeGuards(t *testing.T) {
	t.Parallel()

	// Planning overlay guidance check.
	guidance := planningOverlaySubagentGuidance()
	require.Contains(t, guidance, `Use type="general" for substantial investigation, reasoning, and planning support`)
	require.Contains(t, guidance, `Use type="explore" only for narrow repository-local lookup or tracing`)
	require.NotContains(t, guidance, subagentTypeComputerUse)
	require.NotContains(t, guidance, "modify")

	db, ps := dbtestutil.NewDB(t)
	srv := newInternalTestServer(t, db, ps)
	ctx := chatdTestContext(t)
	user, org, model := seedInternalChatDeps(t, db)
	parent := createInternalParentChat(ctx, t, srv, db, org.ID, user.ID, model.ID, "desc-parent")

	// Normal mode description includes all 3 types & steering guidance.
	tools, err := srv.subagentTools(ctx, func() database.Chat { return parent }, model.ID)
	require.NoError(t, err)
	desc := findToolByName(tools, spawnAgentToolName).Info().Description
	for _, s := range []string{
		subagentTypeGeneral, subagentTypeExplore, subagentTypeComputerUse,
		`Prefer type="general" for substantial delegated research, analysis, reasoning, review, planning support, or implementation`,
		`Use type="explore" only for narrow repository-local read-only code discovery or code tracing`,
	} {
		require.Contains(t, desc, s)
	}

	// Blank types return valid options.
	for _, blank := range []string{"", " ", "\n\t"} {
		r := runSpawnAgentTool(ctx, t, srv, parent, spawnAgentArgs{Type: blank, Prompt: "work"})
		require.True(t, r.IsError)
		require.Contains(t, r.Content, "type must be one of:")
		require.Contains(t, r.Content, subagentTypeComputerUse)
	}

	// Plan mode omits and rejects computer_use.
	planParent, err := srv.CreateChat(ctx, CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, Title: "plan", ModelConfigID: model.ID,
		PlanMode: database.NullChatPlanMode{ChatPlanMode: database.ChatPlanModePlan, Valid: true}, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("plan")},
	})
	require.NoError(t, err)
	planParent, _ = db.GetChatByID(ctx, planParent.ID)
	pTools, err := srv.subagentTools(ctx, func() database.Chat { return planParent }, model.ID)
	require.NoError(t, err)
	pDesc := findToolByName(pTools, spawnAgentToolName).Info().Description
	require.NotContains(t, pDesc, subagentTypeComputerUse)
	require.Contains(t, pDesc, `type="general" is for non-mutating substantial investigation and planning support`)
	require.Contains(t, pDesc, "must not implement changes or intentionally modify workspace files")
	rPlan := runSpawnAgentTool(ctx, t, srv, planParent, spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "browse"})
	require.True(t, rPlan.IsError)
	require.Contains(t, rPlan.Content, `type "computer_use" is unavailable in plan mode`)

	// Desktop experiment disabled rejects computer_use.
	noDesk := slices.DeleteFunc(slices.Clone(codersdk.ExperimentsKnown), func(e codersdk.Experiment) bool { return e == codersdk.ExperimentChatVirtualDesktop })
	sNoDesk := newInternalTestServer(t, db, ps, withInternalTestServerExperiments(noDesk))
	rDesk := runSpawnAgentTool(ctx, t, sNoDesk, parent, spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "browse"})
	require.True(t, rDesk.IsError)
	require.Contains(t, rDesk.Content, `chat-virtual-desktop experiment is not enabled`)

	// Distinct invalid-type vs missing-credential error, and unsupported model reason.
	uCred, oCred, mCred := seedComputerUseDeps(t, db, database.AIProviderTypeAnthropic, "", "claude-opus-5")
	pCred := createInternalParentChat(ctx, t, srv, db, oCred.ID, uCred.ID, mCred.ID, "p-cred")
	rInv := runSpawnAgentTool(ctx, t, srv, pCred, spawnAgentArgs{Type: "invalid", Prompt: "w"})
	require.True(t, rInv.IsError)
	require.Contains(t, rInv.Content, "type must be one of: general, explore")
	require.NotContains(t, rInv.Content, subagentTypeComputerUse)
	rNoKey := runSpawnAgentTool(ctx, t, srv, pCred, spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "w"})
	require.True(t, rNoKey.IsError)
	require.Contains(t, rNoKey.Content, `model "claude-opus-5"`)

	uG, oG, mG := seedComputerUseDeps(t, db, database.AIProviderTypeGoogle, "k", "gemini-test")
	pG := createInternalParentChat(ctx, t, srv, db, oG.ID, uG.ID, mG.ID, "p-g")
	ids, err := availableSubagentTypeIDs(ctx, srv, pG)
	require.NoError(t, err)
	require.NotContains(t, ids, subagentTypeComputerUse)
	rG := runSpawnAgentTool(ctx, t, srv, pG, spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "w"})
	require.True(t, rG.IsError)
	require.Contains(t, rG.Content, `model "gemini-test" uses AI provider`)

	// Computer-use runs on configured computer_use override model & inherits workspace binding.
	insertEnabledAnthropicProvider(t, db, user.ID)
	cuModel := insertInternalChatModelConfigForProvider(t, db, org.ID, "anthropic", "claude-opus-5", true)
	upsertInternalChatOrganizationModelOverride(t, db, org.ID, codersdk.ChatModelOverrideContextComputerUse, cuModel.ID.String()+":high")
	ws, build, agent := seedWorkspaceBinding(t, db, user.ID)
	pCU, err := srv.CreateChat(ctx, CreateOptions{
		OrganizationID: org.ID, OwnerID: user.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, BuildID: uuid.NullUUID{UUID: build.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: agent.ID, Valid: true},
		Title: "p-cu", ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hi")},
	})
	require.NoError(t, err)
	pCU, _ = db.GetChatByID(ctx, pCU.ID)
	cuID := requireSpawnAgentChildChatID(t, runSpawnAgentTool(ctx, t, srv, pCU, spawnAgentArgs{Type: subagentTypeComputerUse, Prompt: "screenshot"}))
	cuChat, _ := db.GetChatByID(ctx, cuID)
	require.Equal(t, cuModel.ID, cuChat.LastModelConfigID)
	require.Equal(t, database.ChatModeComputerUse, cuChat.Mode.ChatMode)
	require.Equal(t, database.ChatReasoningEffortHigh, cuChat.LastReasoningEffort.ChatReasoningEffort)
	require.Equal(t, pCU.WorkspaceID, cuChat.WorkspaceID)
}

func TestResolveComputerUseModel(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	srv := newInternalTestServer(t, db, ps)

	for _, tc := range []struct {
		name       string
		setup      func(t *testing.T, db database.Store) (userID, orgID, wantID uuid.UUID, wantEffort *string)
		wantReason string
	}{
		{"DefaultModel", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, m := seedInternalChatDeps(t, db)
			return u.ID, o.ID, m.ID, nil
		}, ""},
		{"Override", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, _ := seedInternalChatDeps(t, db)
			insertEnabledAnthropicProvider(t, db, u.ID)
			ov := insertInternalChatModelConfigForProvider(t, db, o.ID, "anthropic", "claude-opus-5", true)
			upsertInternalChatOrganizationModelOverride(t, db, o.ID, codersdk.ChatModelOverrideContextComputerUse, ov.ID.String()+":high")
			return u.ID, o.ID, ov.ID, ptr.Ref("high")
		}, ""},
		{"DisabledOverrideFallsBack", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, m := seedInternalChatDeps(t, db)
			insertEnabledAnthropicProvider(t, db, u.ID)
			dis := insertInternalChatModelConfigForProvider(t, db, o.ID, "anthropic", "claude-opus-5", false)
			upsertInternalChatOrganizationModelOverride(t, db, o.ID, codersdk.ChatModelOverrideContextComputerUse, dis.ID.String()+":high")
			return u.ID, o.ID, m.ID, nil
		}, ""},
		{"UnsupportedDefaultProvider", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, _ := seedComputerUseDeps(t, db, database.AIProviderTypeGoogle, "k", "gemini-test")
			return u.ID, o.ID, uuid.Nil, nil
		}, `of type "google"; computer use requires ` + chatprovider.ComputerUseModelRequirement},
		{"BedrockClaudeDefault", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, m := seedComputerUseDeps(t, db, database.AIProviderTypeBedrock, "", "us.anthropic.claude-opus-5-5")
			return u.ID, o.ID, m.ID, nil
		}, ""},
		{"BedrockClaudeOverride", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, _ := seedInternalChatDeps(t, db)
			insertInternalAIProvider(t, db, database.AIProviderTypeBedrock, "", true)
			ov := insertInternalChatModelConfigForProvider(t, db, o.ID, "bedrock", "anthropic.claude-haiku-4-5-20251001-v1:0", true)
			upsertInternalChatOrganizationModelOverride(t, db, o.ID, codersdk.ChatModelOverrideContextComputerUse, ov.ID.String())
			return u.ID, o.ID, ov.ID, nil
		}, ""},
		{"BedrockNonClaudeOverrideFallsBack", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, m := seedInternalChatDeps(t, db)
			insertInternalAIProvider(t, db, database.AIProviderTypeBedrock, "", true)
			ov := insertInternalChatModelConfigForProvider(t, db, o.ID, "bedrock", "openai.gpt-5.4", true)
			upsertInternalChatOrganizationModelOverride(t, db, o.ID, codersdk.ChatModelOverrideContextComputerUse, ov.ID.String())
			return u.ID, o.ID, m.ID, nil
		}, ""},
		{"UnsupportedOverrideFallsBack", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, m := seedInternalChatDeps(t, db)
			insertInternalAIProvider(t, db, database.AIProviderTypeOpenrouter, "k", true)
			ov := insertInternalChatModelConfigForProvider(t, db, o.ID, "openrouter", "openai/gpt-test", true)
			upsertInternalChatOrganizationModelOverride(t, db, o.ID, codersdk.ChatModelOverrideContextComputerUse, ov.ID.String()+":high")
			return u.ID, o.ID, m.ID, nil
		}, ""},
		{"MissingCredentials", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, _ := seedComputerUseDeps(t, db, database.AIProviderTypeAnthropic, "", "claude-opus-5")
			return u.ID, o.ID, uuid.Nil, nil
		}, `used by model "claude-opus-5", are not configured`},
		{"NoDefaultModel", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			return dbgen.User(t, db, database.User{}).ID, dbgen.Organization(t, db, database.Organization{}).ID, uuid.Nil, nil
		}, `no computer use model is configured and the organization has no default chat model available to the chat owner`},
		{"UnavailableOverrideNoDefault", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
			insertEnabledAnthropicProvider(t, db, u.ID)
			dis := insertInternalChatModelConfigForProvider(t, db, o.ID, "anthropic", "claude-opus-5", false)
			upsertInternalChatOrganizationModelOverride(t, db, o.ID, codersdk.ChatModelOverrideContextComputerUse, dis.ID.String())
			return u.ID, o.ID, uuid.Nil, nil
		}, `the configured computer use model cannot be used and the organization has no default chat model available to the chat owner`},
		{"UnsupportedOverrideAndDefault", func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID, uuid.UUID, *string) {
			u, o, _ := seedComputerUseDeps(t, db, database.AIProviderTypeGoogle, "k", "gemini-test")
			insertInternalAIProvider(t, db, database.AIProviderTypeOpenrouter, "k", true)
			ov := insertInternalChatModelConfigForProvider(t, db, o.ID, "openrouter", "openai/gpt-test", true)
			upsertInternalChatOrganizationModelOverride(t, db, o.ID, codersdk.ChatModelOverrideContextComputerUse, ov.ID.String())
			return u.ID, o.ID, uuid.Nil, nil
		}, `the configured computer use model cannot be used and model "gemini-test" uses AI provider`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			uID, oID, wantID, wantEff := tc.setup(t, db)
			got, reason, err := srv.resolveComputerUseModel(chatdTestContext(t), uID, oID)
			require.NoError(t, err)
			if tc.wantReason != "" {
				require.Contains(t, reason, tc.wantReason)
				return
			}
			require.Empty(t, reason)
			require.Equal(t, wantID, got.config.ID)
			require.Equal(t, wantEff, got.reasoningEffort)
		})
	}

	t.Run("DefaultModelFollowsOwnerACL", func(t *testing.T) {
		t.Parallel()
		authzDB := dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), slogtest.Make(t, nil), nil)
		sACL := newInternalTestServer(t, authzDB, ps)
		org := dbgen.Organization(t, db, database.Organization{})
		member, outsider := dbgen.User(t, db, database.User{}), dbgen.User(t, db, database.User{})
		for _, u := range []database.User{member, outsider} {
			dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: u.ID, OrganizationID: org.ID})
		}
		team := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{UserID: member.ID, GroupID: team.ID})
		prov := insertInternalAIProvider(t, db, database.AIProviderTypeAnthropic, "k", true)
		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, Model: "claude-opus-5", IsDefault: true, OrganizationID: org.ID,
			GroupACL: database.ChatACL{team.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}, UserACL: database.ChatACL{},
		})
		ctx := chatdTestContext(t)
		got, reason, err := sACL.resolveComputerUseModel(ctx, member.ID, org.ID)
		require.NoError(t, err)
		require.Empty(t, reason)
		require.Equal(t, model.ID, got.config.ID)
		_, reason, err = sACL.resolveComputerUseModel(ctx, outsider.ID, org.ID)
		require.NoError(t, err)
		require.Contains(t, reason, "no default chat model available to the chat owner")
	})
}

func TestSubagentLifecycleAndAwait(t *testing.T) {
	t.Parallel()

	db, ps := dbtestutil.NewDB(t)
	srv := newInternalTestServer(t, db, ps)
	user, org, model := seedInternalChatDeps(t, db)

	t.Run("DescendantAndToolContracts", func(t *testing.T) {
		t.Parallel()
		ctx := chatdTestContext(t)
		root, child := createParentChildChats(ctx, t, srv, user, org, model)
		grandchild, err := srv.CreateChat(ctx, CreateOptions{OrganizationID: org.ID, OwnerID: user.ID, ParentChatID: uuid.NullUUID{UUID: child.ID, Valid: true}, RootChatID: uuid.NullUUID{UUID: root.ID, Valid: true}, Title: "gc", ModelConfigID: model.ID, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("gc")}})
		require.NoError(t, err)
		unrelated, unrelatedChild := createParentChildChats(ctx, t, srv, user, org, model)

		for _, tc := range []struct {
			a, b uuid.UUID
			want bool
		}{
			{root.ID, root.ID, false}, {root.ID, child.ID, true}, {root.ID, grandchild.ID, true},
			{root.ID, unrelatedChild.ID, false}, {child.ID, root.ID, false}, {root.ID, uuid.New(), false}, {unrelated.ID, child.ID, false},
		} {
			got, err := isSubagentDescendant(ctx, db, tc.a, tc.b)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		}

		// Catalog & wait_agent schema check.
		tools, err := srv.subagentTools(ctx, func() database.Chat { return root }, model.ID)
		require.NoError(t, err)
		catalog := map[string]bool{}
		for _, tool := range tools {
			catalog[tool.Info().Name] = true
		}
		require.Equal(t, catalog, unbilledSubagentToolNames)
		waitTool := findToolByName(tools, "wait_agent")
		require.Equal(t, "Defaults to 5 minutes.", waitTool.Info().Parameters["timeout_seconds"].(map[string]any)["description"])
		require.Contains(t, waitTool.Info().Description, "A timeout with status paused means the child's owner is editing")

		// Lifecycle errors include persisted subagent type.
		for _, tc := range []struct {
			tool string
			args any
		}{
			{"wait_agent", waitAgentArgs{ChatID: child.ID.String()}},
			{"message_agent", messageAgentArgs{ChatID: child.ID.String(), Message: "hi"}},
			{"interrupt_agent", interruptAgentArgs{ChatID: child.ID.String()}},
		} {
			m := requireToolResponseMap(t, runSubagentTool(ctx, t, srv, unrelated, model.ID, tc.tool, tc.args), true)
			require.Equal(t, subagentTypeGeneral, m["type"])
			require.Equal(t, ErrSubagentNotDescendant.Error(), m["error"])
		}

		// Round-trip + message_agent steering + interrupt_agent statuses + empty message validation.
		spawn := requireSpawnAgentResponse(t, runSpawnAgentTool(ctx, t, srv, root, spawnAgentArgs{Type: subagentTypeGeneral, Prompt: "work"}))
		spawnID := uuid.MustParse(spawn.ChatID)
		setChatStatus(ctx, t, db, spawnID, database.ChatStatusWaiting, "")
		insertAssistantMessage(t, db, spawnID, model.ID, "task complete")
		wr := requireToolResponseMap(t, runSubagentTool(ctx, t, srv, root, model.ID, "wait_agent", waitAgentArgs{ChatID: spawnID.String()}), false)
		require.Equal(t, "task complete", wr["report"])
		require.Equal(t, subagentTypeGeneral, wr["type"])

		_, err = srv.sendSubagentMessage(ctx, root.ID, spawnID, "  ")
		require.ErrorContains(t, err, "message is required")
		_, intr, err := srv.interruptSubagent(ctx, root.ID, spawnID)
		require.NoError(t, err)
		require.False(t, intr)

		setChatStatus(ctx, t, db, child.ID, database.ChatStatusRunning, "")
		mr := requireToolResponseMap(t, runSubagentTool(ctx, t, srv, root, model.ID, "message_agent", messageAgentArgs{ChatID: child.ID.String(), Message: "steer"}), false)
		require.Equal(t, string(database.ChatStatusRunning), mr["status"])
		q, err := db.GetChatQueuedMessages(ctx, child.ID)
		require.NoError(t, err)
		require.Len(t, q, 1)
		require.Equal(t, database.ChatBusyBehaviorSteer, q[0].BusyBehavior)

		for _, tc := range []struct {
			in, want database.ChatStatus
			wantIntr bool
		}{
			{database.ChatStatusRunning, database.ChatStatusWaiting, true},
			{database.ChatStatusWaiting, database.ChatStatusWaiting, false},
			{database.ChatStatusError, database.ChatStatusError, false},
		} {
			p, c := createParentChildChats(ctx, t, srv, user, org, model)
			setChatStatus(ctx, t, db, c.ID, tc.in, "")
			res := requireToolResponseMap(t, runSubagentTool(ctx, t, srv, p, model.ID, "interrupt_agent", interruptAgentArgs{ChatID: c.ID.String()}), false)
			require.Equal(t, tc.wantIntr, res["interrupted"])
			require.Equal(t, string(tc.want), res["status"])
		}
	})

	t.Run("WaitAgentDoesNotRelayAttachments", func(t *testing.T) {
		t.Parallel()
		ctx := chatdTestContext(t)
		ws, _, agent := seedWorkspaceBinding(t, db, user.ID)
		for _, cu := range []bool{true, false} {
			var parent, child database.Chat
			if cu {
				parent, child = createComputerUseParentChild(t, srv, user, org, model, ws, agent, "p-cu", "c-cu")
			} else {
				parent, child = createParentChildChats(ctx, t, srv, user, org, model)
			}
			fid := insertLinkedChatFile(ctx, t, db, child.ID, user.ID, ws.OrganizationID, "f.png", "image/png", []byte("png"))
			insertAssistantMessage(t, db, child.ID, model.ID, "Shared.")
			setChatStatus(ctx, t, db, child.ID, database.ChatStatusWaiting, "")
			resp, err := invokeWaitAgentTool(ctx, t, srv, db, parent.ID, child.ID, 5)
			require.NoError(t, err)
			m := requireToolResponseMap(t, resp, false)
			require.Equal(t, "Shared.", m["report"])
			assert.NotContains(t, m, "attachment_count")
			atts, err := chattool.AttachmentsFromMetadata(resp.Metadata)
			require.NoError(t, err)
			assert.Empty(t, atts)
			pFiles, _ := db.GetChatFileMetadataByChatID(ctx, parent.ID)
			assert.Empty(t, pFiles)
			cFiles, _ := db.GetChatFileMetadataByChatID(ctx, child.ID)
			require.Len(t, cFiles, 1)
			require.Equal(t, fid, cFiles[0].ID)
		}
	})

	t.Run("ListAgents", func(t *testing.T) {
		t.Parallel()
		ctx := chatdTestContext(t)
		parent := createInternalParentChat(ctx, t, srv, db, org.ID, user.ID, model.ID, "list-agents")
		list := func(c database.Chat, args listAgentsArgs) subagentListResult {
			resp := runSubagentTool(ctx, t, srv, c, model.ID, "list_agents", args)
			require.False(t, resp.IsError, resp.Content)
			var r subagentListResult
			require.NoError(t, json.Unmarshal([]byte(resp.Content), &r))
			return r
		}
		empty := list(parent, listAgentsArgs{})
		require.Zero(t, empty.Total)
		require.NotNil(t, empty.Agents)
		var kids []database.Chat
		for i, mode := range []database.NullChatMode{{}, {ChatMode: database.ChatModeExplore, Valid: true}, {}, {}} {
			c, err := srv.CreateChat(ctx, CreateOptions{OrganizationID: org.ID, OwnerID: user.ID, ParentChatID: uuid.NullUUID{UUID: parent.ID, Valid: true}, RootChatID: uuid.NullUUID{UUID: parent.ID, Valid: true}, Title: fmt.Sprintf("c-%d", i), ModelConfigID: model.ID, ChatMode: mode, InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("w")}})
			require.NoError(t, err)
			kids = append(kids, c)
		}
		_, err := db.ArchiveChatByID(ctx, kids[3].ID)
		require.NoError(t, err)
		setChatStatus(ctx, t, db, kids[0].ID, database.ChatStatusWaiting, "")

		all := list(parent, listAgentsArgs{})
		require.Equal(t, 3, all.Total)
		require.Equal(t, kids[0].ID.String(), all.Agents[0].ChatID)
		limit, offset, zero := 2, 2, 0
		p1 := list(parent, listAgentsArgs{Limit: &limit})
		require.True(t, p1.HasMore && len(p1.Agents) == 2)
		p2 := list(parent, listAgentsArgs{Limit: &limit, Offset: &offset})
		require.True(t, !p2.HasMore && len(p2.Agents) == 1)
		require.Len(t, list(parent, listAgentsArgs{Limit: &zero}).Agents, 1)
		rChild := runSubagentTool(ctx, t, srv, kids[0], model.ID, "list_agents", listAgentsArgs{})
		require.True(t, rChild.IsError && strings.Contains(rChild.Content, "only available on root chats"))
	})

	t.Run("AwaitStatesErrorsAndJSONContracts", func(t *testing.T) {
		t.Parallel()
		ctx := chatdTestContext(t)
		parent, child := createParentChildChats(ctx, t, srv, user, org, model)
		unrelated := createInternalParentChat(ctx, t, srv, db, org.ID, user.ID, model.ID, "unrel")
		_, _, err := srv.awaitSubagentCompletion(ctx, parent.ID, unrelated.ID, time.Second)
		require.ErrorIs(t, err, ErrSubagentNotDescendant)

		for _, st := range []database.ChatStatus{database.ChatStatusInterrupting, database.ChatStatusPaused} {
			setChatStatus(ctx, t, db, child.ID, st, "")
			_, _, done, err := srv.checkSubagentCompletion(ctx, child.ID)
			require.NoError(t, err)
			require.False(t, done)
		}
		setChatStatus(ctx, t, db, child.ID, database.ChatStatusWaiting, "")
		_, rep, err := srv.awaitSubagentCompletion(ctx, parent.ID, child.ID, time.Second)
		require.NoError(t, err)
		require.Empty(t, rep)
		insertAssistantMessage(t, db, child.ID, model.ID, "done")
		_, rep, err = srv.awaitSubagentCompletion(ctx, parent.ID, child.ID, time.Second)
		require.NoError(t, err)
		require.Equal(t, "done", rep)

		// AlreadyError with & without report, plus awaitSubagent error variants.
		for _, tc := range []struct {
			name      string
			chatErr   *codersdk.ChatError
			reason    string
			badRaw    bool
			withMsg   bool
			wantLast  string
			wantDet   string
			wantRetry *bool
		}{
			{"StatusReason", nil, "provider overloaded", false, true, "provider overloaded", "", ptr.Ref(false)},
			{"Detail", &codersdk.ChatError{Message: subagentGenericErrorMessage, Detail: "bad max", Kind: codersdk.ChatErrorKindGeneric, Retryable: true}, "", false, true, "bad max", "bad max", ptr.Ref(true)},
			{"Unrecognized", nil, "", true, false, "agent reached error status", "", nil},
		} {
			p, c := createParentChildChats(ctx, t, srv, user, org, model)
			switch {
			case tc.chatErr != nil:
				setChatStatusWithError(ctx, t, db, c.ID, database.ChatStatusError, *tc.chatErr)
			case tc.badRaw:
				_, err := db.UpdateChatStatus(ctx, database.UpdateChatStatusParams{ID: c.ID, Status: database.ChatStatusError, LastError: pqtype.NullRawMessage{RawMessage: json.RawMessage(`"oops"`), Valid: true}})
				require.NoError(t, err)
			default:
				setChatStatus(ctx, t, db, c.ID, database.ChatStatusError, tc.reason)
			}
			if tc.withMsg {
				insertAssistantMessage(t, db, c.ID, model.ID, "partial")
			}
			_, _, err := srv.awaitSubagentCompletion(ctx, p.ID, c.ID, time.Second)
			require.Error(t, err)
			payload := requireToolResponseMap(t, runSubagentTool(ctx, t, srv, p, model.ID, "wait_agent", waitAgentArgs{ChatID: c.ID.String()}), false)
			require.Equal(t, tc.wantLast, payload["last_error"])
			_, err = srv.awaitSubagent(ctx, p, c.ID, defaultSubagentWaitTimeout)
			var se *subagentStatusError
			require.ErrorAs(t, err, &se)
			res := subagentAwaitStatusErrorResult(se)
			require.Equal(t, tc.wantLast, res.LastError)
			require.Equal(t, tc.wantDet, res.LastErrorDetail)
			require.Equal(t, tc.wantRetry, res.LastErrorRetryable)
		}

		// subagentLastError decoding table.
		raw := func(s string) pqtype.NullRawMessage {
			return pqtype.NullRawMessage{RawMessage: json.RawMessage(s), Valid: true}
		}
		for _, tc := range []struct {
			raw     pqtype.NullRawMessage
			want    string
			decoded bool
		}{
			{pqtype.NullRawMessage{}, "", false},
			{raw(`"oops"`), "", false},
			{raw(`{}`), "", false},
			{raw(`{"message":"overloaded"}`), "overloaded", true},
			{raw(`{"message":"` + subagentGenericErrorMessage + `","detail":"max unsupported"}`), "max unsupported", true},
			{raw(`{"detail":"max unsupported"}`), "max unsupported", true},
			{raw(`{"kind":"config","message":"Rejected.","detail":"unknown slug"}`), "Rejected. (unknown slug)", true},
			{raw(`{"kind":"auth","message":"Auth failed.","detail":"401 bad key"}`), "Auth failed. (401 bad key)", true},
		} {
			dec, msg := subagentLastError(tc.raw)
			require.Equal(t, tc.want, msg)
			require.Equal(t, tc.decoded, dec != nil)
		}

		// JSON wire contract check.
		ts := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		c := database.Chat{
			ID: uuid.MustParse("11111111-1111-1111-1111-111111111111"), Title: "child", Status: database.ChatStatusError,
			Mode: database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}, CreatedAt: ts, UpdatedAt: ts.Add(time.Minute),
			LastError: raw(`{"message":"` + subagentGenericErrorMessage + `","detail":"bad model","retryable":true}`),
		}
		const id = `"chat_id":"11111111-1111-1111-1111-111111111111"`
		wait, run := c, c
		wait.Status, run.Status = database.ChatStatusWaiting, database.ChatStatusRunning
		for _, tc := range []struct {
			out  any
			want string
		}{
			{subagentChatResult(c), `{` + id + `,"status":"error","title":"child","type":"explore"}`},
			{subagentActionResult(c, true), `{` + id + `,"interrupted":true,"status":"error","title":"child","type":"explore"}`},
			{subagentListResult{Agents: []subagentListEntry{{ChatID: c.ID.String(), CreatedAt: "c", Status: "s", Title: "t", Type: "y", UpdatedAt: "u"}}, HasMore: true, Offset: 1, Returned: 1, Total: 3}, `{"agents":[{` + id + `,"created_at":"c","status":"s","title":"t","type":"y","updated_at":"u"}],"has_more":true,"offset":1,"returned":1,"total":3}`},
			{subagentListResult{Agents: []subagentListEntry{}}, `{"agents":[],"has_more":false,"offset":0,"returned":0,"total":0}`},
			{waitAgentResult(subagentAwaitOutcome{chat: wait, report: "done", recording: recordingResult{recordingFileID: "r", thumbnailFileID: "th"}}), `{` + id + `,"recording_file_id":"r","report":"done","status":"waiting","thumbnail_file_id":"th","title":"child","type":"explore"}`},
			{waitAgentResult(subagentAwaitOutcome{chat: run, timedOut: true}), `{` + id + `,"status":"running","timed_out":true,"title":"child","type":"explore"}`},
			{subagentAwaitStatusErrorResult(&subagentStatusError{chat: c, report: "partial", reason: "partial"}), `{` + id + `,"last_error":"bad model","last_error_detail":"bad model","last_error_kind":"generic","last_error_retryable":true,"report":"partial","status":"error","title":"child","type":"explore"}`},
		} {
			require.Equal(t, tc.want, toolJSONResponse(tc.out).Content)
		}
	})

	t.Run("PollPubsubTimeoutAndCancel", func(t *testing.T) {
		t.Parallel()
		t.Run("PollAndPubsub", func(t *testing.T) {
			t.Parallel()
			for _, viaPubsub := range []bool{false, true} {
				t.Run(fmt.Sprintf("pubsub=%t", viaPubsub), func(t *testing.T) {
					t.Parallel()
					dLocal, pLocal := dbtestutil.NewDB(t)
					mClock := quartz.NewMock(t)
					var psUse pubsub.Pubsub = pLocal
					if !viaPubsub {
						psUse = subscribeFailingPubsub{Pubsub: pubsub.NewInMemory()}
					}
					sLocal := newInternalTestServer(t, dLocal, psUse, withInternalTestServerClock(mClock))
					ctx := chatdTestContext(t)
					u, o, m := seedInternalChatDeps(t, dLocal)
					p, c := createParentChildChats(ctx, t, sLocal, u, o, m)
					setChatStatus(ctx, t, dLocal, p.ID, database.ChatStatusRunning, "")
					setChatStatus(ctx, t, dLocal, c.ID, database.ChatStatusRunning, "")

					trap := mClock.Trap().NewTicker("chatd", "subagent_poll")
					type res struct {
						rep string
						err error
					}
					ch := make(chan res, 1)
					go func() { _, r, e := sLocal.awaitSubagentCompletion(ctx, p.ID, c.ID, 5*time.Second); ch <- res{r, e} }()
					trap.MustWait(ctx).MustRelease(ctx)
					trap.Close()

					if !viaPubsub {
						setChatStatus(ctx, t, dLocal, c.ID, database.ChatStatusWaiting, "")
						insertAssistantMessage(t, dLocal, c.ID, m.ID, "poll")
						mClock.Advance(subagentAwaitPollInterval).MustWait(ctx)
						got := testutil.RequireReceive(ctx, t, ch)
						require.NoError(t, got.err)
						require.Equal(t, "poll", got.rep)
						return
					}
					probe := make(chan struct{}, 1)
					cancel, err := pLocal.SubscribeWithErr(coderdpubsub.ChatStateUpdateChannel(c.ID), func(context.Context, []byte, error) {
						select {
						case probe <- struct{}{}:
						default:
						}
					})
					require.NoError(t, err)
					defer cancel()
					insertAssistantMessage(t, dLocal, c.ID, m.ID, "pubsub")
					setChatStatus(ctx, t, dLocal, c.ID, database.ChatStatusWaiting, "")
					require.NoError(t, pLocal.Publish(coderdpubsub.ChatStateUpdateChannel(c.ID), []byte("done")))
					testutil.RequireReceive(ctx, t, probe)
					got := testutil.RequireReceive(ctx, t, ch)
					require.NoError(t, got.err)
					require.Equal(t, "pubsub", got.rep)
				})
			}
		})

		t.Run("Timeouts", func(t *testing.T) {
			t.Parallel()
			for _, tc := range []struct {
				name       string
				timeout    time.Duration
				want       time.Duration
				useAwait   bool
				errorInGap bool
			}{
				{"CompletionExplicit", time.Second, time.Second, false, false},
				{"CompletionDefault", 0, 5 * time.Minute, false, false},
				{"AwaitTimeout", time.Second, time.Second, true, false},
				{"AwaitTimeoutGapError", time.Second, time.Second, true, true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					t.Parallel()
					dLocal, pLocal := dbtestutil.NewDB(t)
					clk := quartz.NewMock(t)
					sLocal := newInternalTestServer(t, dLocal, pLocal, withInternalTestServerClock(clk))
					ctx := chatdTestContext(t)
					u, o, m := seedInternalChatDeps(t, dLocal)
					p, c := createParentChildChats(ctx, t, sLocal, u, o, m)
					setChatStatus(ctx, t, dLocal, c.ID, database.ChatStatusRunning, "")

					trap := clk.Trap().NewTimer("chatd", "subagent_await")
					outCh := make(chan subagentAwaitOutcome, 1)
					errCh := make(chan error, 1)
					go func() {
						if tc.useAwait {
							out, err := sLocal.awaitSubagent(ctx, p, c.ID, tc.timeout)
							outCh <- out
							errCh <- err
						} else {
							_, _, err := sLocal.awaitSubagentCompletion(ctx, p.ID, c.ID, tc.timeout)
							errCh <- err
						}
					}()
					call := trap.MustWait(ctx)
					require.Equal(t, tc.want, call.Duration)
					call.MustRelease(ctx)
					trap.Close()
					if tc.errorInGap {
						setChatStatusWithError(ctx, t, dLocal, c.ID, database.ChatStatusError, codersdk.ChatError{Message: subagentGenericErrorMessage, Detail: "gap err", Kind: codersdk.ChatErrorKindGeneric, Retryable: true})
						insertAssistantMessage(t, dLocal, c.ID, m.ID, "partial")
					}
					for left := tc.want; left > 0; left -= subagentAwaitFallbackPoll {
						clk.Advance(min(left, subagentAwaitFallbackPoll)).MustWait(ctx)
					}
					err := testutil.RequireReceive(ctx, t, errCh)
					switch {
					case !tc.useAwait:
						require.ErrorContains(t, err, "timed out waiting for delegated subagent completion")
					case tc.errorInGap:
						var se *subagentStatusError
						require.ErrorAs(t, err, &se)
						res := subagentAwaitStatusErrorResult(se)
						require.Equal(t, "gap err", res.LastError)
						require.Equal(t, "partial", *res.Report)
					default:
						require.NoError(t, err)
						res := waitAgentResult(testutil.RequireReceive(ctx, t, outCh))
						require.True(t, res.TimedOut)
					}
				})
			}
		})

		t.Run("ContextCanceled", func(t *testing.T) {
			t.Parallel()
			called, rel := make(chan struct{}, 1), make(chan struct{})
			psrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				select {
				case called <- struct{}{}:
				default:
				}
				select {
				case <-r.Context().Done():
				case <-rel:
				}
			}))
			t.Cleanup(func() { close(rel); psrv.Close() })
			dLocal, pLocal := dbtestutil.NewDB(t)
			u, _ := url.Parse(psrv.URL)
			factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				cl := req.Clone(req.Context())
				cl.URL.Scheme, cl.URL.Host, cl.Host = u.Scheme, u.Host, u.Host
				return http.DefaultTransport.RoundTrip(cl)
			})}
			sLocal := newInternalTestServer(t, dLocal, pLocal, withInternalTestServerWorker(), withInternalTestServerTransportFactory(factory))
			ctx := chatdTestContext(t)
			usr, o, _ := seedInternalChatDeps(t, dLocal)
			prov := dbgen.ChatProvider(t, dLocal, database.ChatProvider{Provider: "openai", DisplayName: "OpenAI", BaseUrl: psrv.URL})
			m := dbgen.ChatModelConfig(t, dLocal, database.ChatModelConfig{Model: "gpt-4o-mini", AIProviderID: uuid.NullUUID{UUID: prov.ID, Valid: true}, OrganizationID: o.ID})
			p, c := createParentChildChats(ctx, t, sLocal, usr, o, m)
			testutil.RequireReceive(ctx, t, called)
			shortCtx, cancel := context.WithTimeout(ctx, testutil.IntervalMedium)
			defer cancel()
			_, _, err := sLocal.awaitSubagentCompletion(shortCtx, p.ID, c.ID, 5*time.Second)
			require.ErrorIs(t, shortCtx.Err(), context.DeadlineExceeded)
			require.True(t, database.IsQueryCanceledError(err))
		})
	})
}
