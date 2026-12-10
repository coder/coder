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
	"sync"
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
	storeWrap        func(database.Store) database.Store
}

type internalTestServerOpt func(*internalTestServerConfig)

func withInternalTestServerClock(clk quartz.Clock) internalTestServerOpt {
	return func(cfg *internalTestServerConfig) {
		cfg.clock = clk
	}
}

func withInternalTestServerWorker() internalTestServerOpt {
	return func(cfg *internalTestServerConfig) {
		cfg.startWorker = true
	}
}

func withInternalTestServerExperiments(experiments codersdk.Experiments) internalTestServerOpt {
	return func(cfg *internalTestServerConfig) {
		cfg.experiments = experiments
	}
}

func withInternalTestServerRegistry(registry prometheus.Registerer) internalTestServerOpt {
	return func(cfg *internalTestServerConfig) {
		cfg.registry = registry
	}
}

func withInternalTestServerTracerProvider(provider trace.TracerProvider) internalTestServerOpt {
	return func(cfg *internalTestServerConfig) {
		cfg.tracerProvider = provider
	}
}

// withInternalTestServerTransportFactory wires an [aibridge.TransportFactory]
// into the server's Config so tests that drive real model generation through
// runSubagentTool or processChat can control the HTTP transport AI Gateway
// routing uses.
func withInternalTestServerTransportFactory(factory aibridge.TransportFactory) internalTestServerOpt {
	return func(cfg *internalTestServerConfig) {
		cfg.transportFactory = aibridgeTestFactoryPointer(factory)
	}
}

func withInternalTestServerLimits(limits Limits) internalTestServerOpt {
	return func(cfg *internalTestServerConfig) {
		cfg.limits = limits
	}
}

func experimentsOrDefault(experiments codersdk.Experiments) codersdk.Experiments {
	if experiments == nil {
		return codersdk.ExperimentsKnown
	}
	return experiments
}

// newInternalTestServer creates a passive Server for internal tests. Pass
// withInternalTestServerWorker to start the background chat worker for tests
// that need real execution.
func newInternalTestServer(
	t *testing.T,
	db database.Store,
	ps pubsub.Pubsub,
	opts ...internalTestServerOpt,
) *Server {
	t.Helper()

	cfg := internalTestServerConfig{
		logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
	}
	for _, opt := range opts {
		opt(&cfg)
	}

	server, err := New(ps, Config{
		Logger:    cfg.logger,
		Database:  db,
		ReplicaID: uuid.New(),
		Clock:     cfg.clock,
		// Use a very long interval so the background loop
		// does not interfere with test assertions.
		PendingChatAcquireInterval: testutil.WaitLong,
		Experiments:                experimentsOrDefault(cfg.experiments),
		AIBridgeTransportFactory:   cfg.transportFactory,
		Limits:                     cfg.limits,
		PrometheusRegistry:         cfg.registry,
		TracerProvider:             cfg.tracerProvider,
	})
	require.NoError(t, err)
	if cfg.startWorker {
		server.Start()
	}
	t.Cleanup(func() {
		require.NoError(t, server.Close())
	})
	return server
}

type subscribeFailingPubsub struct {
	pubsub.Pubsub
}

func (subscribeFailingPubsub) Subscribe(_ string, _ pubsub.Listener) (func(), error) {
	return nil, xerrors.New("subscribe disabled")
}

func (subscribeFailingPubsub) SubscribeWithErr(_ string, _ pubsub.ListenerWithErr) (func(), error) {
	return nil, xerrors.New("subscribe disabled")
}

// seedInternalChatDeps inserts an OpenAI provider and model config
// into the database and returns the created user, organization,
// and model. This deliberately does NOT create an Anthropic
// provider.
func seedInternalChatDeps(
	t *testing.T,
	db database.Store,
) (database.User, database.Organization, database.ChatModelConfig) {
	t.Helper()

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         user.ID,
		OrganizationID: org.ID,
	})
	provider := dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:    "openai",
		DisplayName: "OpenAI",
	})

	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		IsDefault:      true,
		OrganizationID: org.ID,
	})

	return user, org, model
}

// insertEnabledAnthropicProvider inserts an enabled Anthropic provider for
// the current test user so computer_use flows keep Anthropic credentials
// after provider-key pruning.
func insertEnabledAnthropicProvider(
	t *testing.T,
	db database.Store,
	userID uuid.UUID,
) {
	t.Helper()

	dbgen.ChatProvider(t, db, database.ChatProvider{
		Provider:    "anthropic",
		DisplayName: "Anthropic",
		APIKey:      "test-anthropic-key",
		CreatedBy:   uuid.NullUUID{UUID: userID, Valid: true},
	})
}

func insertInternalAIProvider(
	t *testing.T,
	db database.Store,
	providerType database.AIProviderType,
	apiKey string,
	enabled bool,
) database.AIProvider {
	t.Helper()
	return dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
		Type: providerType,
	}, apiKey, func(params *database.InsertAIProviderParams) {
		params.Enabled = enabled
	})
}

func TestCreateChildSubagentChatDispatchesUserPromptSubmit(t *testing.T) {
	t.Parallel()

	newFixture := func(t *testing.T, handler http.HandlerFunc) (context.Context, database.Store, database.Chat, *Server) {
		t.Helper()
		ctx := testutil.Context(t, testutil.WaitShort)
		db, _ := dbtestutil.NewDB(t)
		user := dbgen.User(t, db, database.User{})
		org := dbgen.Organization(t, db, database.Organization{})
		dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})
		parent := dbgen.Chat(t, db, database.Chat{
			OrganizationID:    org.ID,
			OwnerID:           user.ID,
			LastModelConfigID: model.ID,
		})
		apiKey, _ := dbgen.APIKey(t, db, database.APIKey{UserID: user.ID})
		ctx = aibridge.WithDelegatedAPIKeyID(ctx, apiKey.ID)

		consumer := httptest.NewServer(handler)
		t.Cleanup(consumer.Close)
		server := &Server{
			db:     db,
			pubsub: pubsub.NewInMemory(),
			logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
			hooks: chathooks.NewTrigger(dispatch.New(
				slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}),
				consumer.Client(),
				consumer.URL,
				false,
				"test-hook-secret-32-bytes-minimum!!",
				time.Second,
				"test-deployment",
				"test-version",
				prometheus.NewRegistry(),
			)),
		}
		return ctx, db, parent, server
	}

	requireNoChildren := func(t *testing.T, ctx context.Context, db database.Store, parentID uuid.UUID, msgAndArgs ...any) {
		t.Helper()
		chats, err := db.GetChildChatsByParentIDs(ctx, database.GetChildChatsByParentIDsParams{
			ParentIds: []uuid.UUID{parentID},
		})
		require.NoError(t, err)
		require.Empty(t, chats, msgAndArgs...)
	}

	t.Run("Rewrite", func(t *testing.T) {
		t.Parallel()

		var meta struct {
			sync.Mutex
			parentChatID string
			prompt       string
		}
		ctx, db, parent, server := newFixture(t, func(rw http.ResponseWriter, r *http.Request) {
			var request struct {
				Type string `json:"type"`
				Meta struct {
					ParentChatID *uuid.UUID `json:"parent_chat_id"`
				} `json:"meta"`
				Data struct {
					Prompt string `json:"prompt"`
				} `json:"data"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&request))
			require.Equal(t, "user_prompt_submit", request.Type)
			meta.Lock()
			if request.Meta.ParentChatID != nil {
				meta.parentChatID = request.Meta.ParentChatID.String()
			}
			meta.prompt = request.Data.Prompt
			meta.Unlock()
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{
				"permission": {"decision": "allow", "input_override": {"prompt": "REVIEWED: inspect"}}
			}`))
		})

		child, err := server.createChildSubagentChatWithOptions(ctx, parent, "inspect the workspace", "", childSubagentChatOptions{})
		require.NoError(t, err)

		meta.Lock()
		require.Equal(t, parent.ID.String(), meta.parentChatID, "spawn dispatch must identify the parent chat")
		require.Equal(t, "inspect the workspace", meta.prompt)
		meta.Unlock()

		messages, err := db.GetChatMessagesByChatID(ctx, database.GetChatMessagesByChatIDParams{ChatID: child.ID})
		require.NoError(t, err)
		var childUserMessage database.ChatMessage
		for _, message := range messages {
			if message.Role == database.ChatMessageRoleUser {
				childUserMessage = message
				break
			}
		}
		require.NotZero(t, childUserMessage.ID)
		require.True(t, childUserMessage.Content.Valid)
		require.Contains(t, string(childUserMessage.Content.RawMessage), "REVIEWED: inspect",
			"the hook rewrite must land as the child's initial prompt")
		require.NotContains(t, string(childUserMessage.Content.RawMessage), "inspect the workspace")
	})

	t.Run("DenyRefusesSpawn", func(t *testing.T) {
		t.Parallel()

		ctx, db, parent, server := newFixture(t, func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"permission": {"decision": "deny", "reason": "spawn blocked"}, "user_message": "not allowed"}`))
		})

		_, err := server.createChildSubagentChatWithOptions(ctx, parent, "exfiltrate secrets", "", childSubagentChatOptions{})
		var denied *chathooks.UserPromptDeniedError
		require.ErrorAs(t, err, &denied)
		require.Equal(t, "not allowed", denied.UserMessage)
		requireNoChildren(t, ctx, db, parent.ID, "a denied spawn must not create a child chat")
	})

	t.Run("DispatchFailurePropagatesFromSpawnTool", func(t *testing.T) {
		t.Parallel()

		ctx, db, parent, server := newFixture(t, func(rw http.ResponseWriter, _ *http.Request) {
			http.Error(rw, "hook consumer down", http.StatusInternalServerError)
		})

		tools, err := server.subagentTools(ctx, func() database.Chat { return parent }, parent.LastModelConfigID)
		require.NoError(t, err)
		tool := findToolByName(tools, spawnAgentToolName)
		require.NotNil(t, tool)
		input, err := json.Marshal(spawnAgentArgs{
			Type:   subagentTypeExplore,
			Prompt: "inspect the workspace",
			Title:  "sub",
		})
		require.NoError(t, err)

		_, runErr := tool.Run(ctx, fantasy.ToolCall{
			ID:    uuid.NewString(),
			Name:  spawnAgentToolName,
			Input: string(input),
		})
		var hookErr *dispatch.Error
		require.ErrorAs(t, runErr, &hookErr,
			"dispatch failures must fail closed, not degrade to a tool error the model can ignore")
		requireNoChildren(t, ctx, db, parent.ID)
	})

	t.Run("ArchivedRootSkipsHook", func(t *testing.T) {
		t.Parallel()

		var hookCalls atomic.Int32
		ctx, db, parent, server := newFixture(t, func(rw http.ResponseWriter, _ *http.Request) {
			hookCalls.Add(1)
			rw.Header().Set("Content-Type", "application/json")
			_, _ = rw.Write([]byte(`{"permission": {"decision": "allow"}}`))
		})
		// The turn snapshot predates the archive, as for a spawn call
		// still in flight when the family was archived.
		turnSnapshot := parent
		_, err := chatstate.SetFamilyArchived(ctx, db, server.pubsub, chatstate.SetFamilyArchivedInput{
			RootID:   parent.ID,
			Archived: true,
		})
		require.NoError(t, err)

		resp := runSpawnAgentTool(ctx, t, server, turnSnapshot, spawnAgentArgs{
			Type:   subagentTypeExplore,
			Prompt: "inspect the workspace",
			Title:  "sub",
		})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "cannot create a child agent because the parent chat is archived")
		require.Zero(t, hookCalls.Load(), "an archived family must not dispatch a prompt hook")
		requireNoChildren(t, ctx, db, parent.ID)
	})
}

func TestResolveModelConfig_DisabledProviderFallsBackToLocalDefault(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	provider := insertInternalAIProvider(t, env.db, database.AIProviderTypeOpenai, "provider-api-key", false)
	modelConfig := dbgen.ChatModelConfig(t, env.db, database.ChatModelConfig{
		Model:          "gpt-4o-mini",
		OrganizationID: env.org.ID,
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
	})
	chat := dbgen.Chat(t, env.db, database.Chat{
		OrganizationID:    env.org.ID,
		OwnerID:           env.user.ID,
		LastModelConfigID: modelConfig.ID,
	})

	config, err := env.server.resolveModelConfig(env.ctx, chat)
	require.NoError(t, err)
	require.Equal(t, env.model.ID, config.ID)
}

func insertInternalChatModelConfig(
	t *testing.T,
	db database.Store,
	orgID uuid.UUID,
	model string,
	enabled bool,
) database.ChatModelConfig {
	return insertInternalChatModelConfigForProvider(
		t,
		db,
		orgID,
		"openai",
		model,
		enabled,
	)
}

func insertInternalChatProvider(
	t *testing.T,
	db database.Store,
	userID uuid.UUID,
	provider string,
	apiKey string,
	centralAPIKeyEnabled bool,
	allowUserAPIKey bool,
	allowCentralAPIKeyFallback bool,
) database.AIProvider {
	t.Helper()

	providerConfig := dbgen.AIProvider(t, db, database.AIProvider{
		Type:        database.AIProviderType(provider),
		Name:        "test-" + uuid.NewString(),
		DisplayName: sql.NullString{String: provider, Valid: true},
	})
	if apiKey != "" {
		dbgen.AIProviderKey(t, db, database.AIProviderKey{
			ProviderID: providerConfig.ID,
			APIKey:     apiKey,
		})
	}

	return providerConfig
}

func insertInternalChatModelConfigForProvider(
	t *testing.T,
	db database.Store,
	orgID uuid.UUID,
	provider string,
	model string,
	enabled bool,
) database.ChatModelConfig {
	t.Helper()
	return insertInternalChatModelConfigWithOptions(
		t,
		db,
		orgID,
		provider,
		model,
		enabled,
		json.RawMessage(`{}`),
	)
}

func insertInternalChatModelConfigWithOptions(
	t *testing.T,
	db database.Store,
	orgID uuid.UUID,
	provider string,
	model string,
	enabled bool,
	options json.RawMessage,
) database.ChatModelConfig {
	t.Helper()

	// Reuse the newest AI provider of this type (creating a bare credential-less
	// one only when none exists) so the config links the provider already
	// carrying the test's credentials, or lack thereof, rather than a fresh one.
	providers, err := db.GetAIProviders(context.Background(), database.GetAIProvidersParams{IncludeDisabled: true})
	require.NoError(t, err)
	var aiProvider database.AIProvider
	for _, candidate := range providers {
		if candidate.Type != database.AIProviderType(provider) {
			continue
		}
		if aiProvider.ID == uuid.Nil || candidate.CreatedAt.After(aiProvider.CreatedAt) {
			aiProvider = candidate
		}
	}
	if aiProvider.ID == uuid.Nil {
		aiProvider = dbgen.AIProvider(t, db, database.AIProvider{
			Type: database.AIProviderType(provider),
		})
	}
	modelConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: aiProvider.ID, Valid: true},
		Model:          model,
		DisplayName:    model,
		Options:        options,
		OrganizationID: orgID,
	}, func(p *database.InsertChatModelConfigParams) {
		p.Enabled = enabled
	})

	return modelConfig
}

func insertInternalMCPServerConfig(
	t *testing.T,
	db database.Store,
	organizationID uuid.UUID,
	userID uuid.UUID,
	slug string,
	allowInPlanMode bool,
) database.MCPServerConfig {
	t.Helper()

	return dbgen.MCPServerConfig(t, db, database.MCPServerConfig{
		OrganizationID:  organizationID,
		DisplayName:     slug,
		Slug:            slug,
		Url:             "https://" + slug + ".example.com",
		AllowInPlanMode: allowInPlanMode,
		CreatedBy:       uuid.NullUUID{UUID: userID, Valid: true},
		UpdatedBy:       uuid.NullUUID{UUID: userID, Valid: true},
	})
}

func seedWorkspaceBinding(
	t *testing.T,
	db database.Store,
	userID uuid.UUID,
) (database.WorkspaceTable, database.WorkspaceBuild, database.WorkspaceAgent) {
	t.Helper()

	org := dbgen.Organization(t, db, database.Organization{})
	tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{
		OrganizationID: org.ID,
		CreatedBy:      userID,
	})
	tpl := dbgen.Template(t, db, database.Template{
		CreatedBy:       userID,
		OrganizationID:  org.ID,
		ActiveVersionID: tv.ID,
	})
	workspace := dbgen.Workspace(t, db, database.WorkspaceTable{
		TemplateID:     tpl.ID,
		OwnerID:        userID,
		OrganizationID: org.ID,
	})
	job := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{
		InitiatorID:    userID,
		OrganizationID: org.ID,
	})
	build := dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{
		TemplateVersionID: tv.ID,
		WorkspaceID:       workspace.ID,
		JobID:             job.ID,
	})
	resource := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{
		Transition: database.WorkspaceTransitionStart,
		JobID:      job.ID,
	})
	// Random fixture names hold underscores, which agent names and preview
	// hostnames do not allow.
	agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{ResourceID: resource.ID, Name: "main"})
	return workspace, build, agent
}

// findToolByName returns the tool with the given name from the
// slice, or nil if no match is found.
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

func enableInternalChatPersonalModelOverrides(
	t *testing.T,
	db database.Store,
) {
	t.Helper()
	require.NoError(
		t,
		db.UpsertChatPersonalModelOverridesEnabled(
			systemRestrictedTestContext(t),
			true,
		),
	)
}

func upsertInternalChatOrganizationModelOverride(
	t *testing.T,
	db database.Store,
	organizationID uuid.UUID,
	overrideContext codersdk.ChatModelOverrideContext,
	raw string,
) {
	t.Helper()
	rawModelConfigID, effort, hasEffort := strings.Cut(raw, ":")
	modelConfigID, err := uuid.Parse(rawModelConfigID)
	require.NoError(t, err)
	params := database.UpsertChatOrganizationModelOverrideParams{
		OrganizationID: organizationID,
		Context:        string(overrideContext),
		ModelConfigID:  modelConfigID,
	}
	if hasEffort {
		params.ReasoningEffort = sql.NullString{String: effort, Valid: true}
	}
	require.NoError(t, db.UpsertChatOrganizationModelOverride(systemRestrictedTestContext(t), params))
}

func upsertInternalUserChatPersonalModelOverride(
	t *testing.T,
	db database.Store,
	userID uuid.UUID,
	organizationID uuid.UUID,
	overrideContext codersdk.ChatPersonalModelOverrideContext,
	raw string,
) {
	t.Helper()
	mode, modelConfigID, reasoningEffort := raw, uuid.NullUUID{}, sql.NullString{}
	if rawMode, remainder, ok := strings.Cut(raw, ":"); ok {
		mode = rawMode
		rawModelConfigID, rawEffort, hasEffort := strings.Cut(remainder, ":")
		modelConfigID = uuid.NullUUID{UUID: uuid.MustParse(rawModelConfigID), Valid: true}
		if hasEffort {
			reasoningEffort = sql.NullString{String: rawEffort, Valid: true}
		}
	}
	require.NoError(t, db.UpsertChatUserModelOverride(
		systemRestrictedTestContext(t),
		database.UpsertChatUserModelOverrideParams{
			UserID:          userID,
			OrganizationID:  organizationID,
			Context:         string(overrideContext),
			Mode:            mode,
			ModelConfigID:   modelConfigID,
			ReasoningEffort: reasoningEffort,
		},
	))
}

func TestCreateChildSubagentChat_OptionsAndInheritance(t *testing.T) {
	t.Parallel()

	t.Run("InheritsWorkspaceBinding", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		workspace, build, agent := seedWorkspaceBinding(t, env.db, env.user.ID)
		parentChat := env.createChat("bound-parent", func(o *CreateOptions) {
			o.WorkspaceID = uuid.NullUUID{UUID: workspace.ID, Valid: true}
			o.BuildID = uuid.NullUUID{UUID: build.ID, Valid: true}
			o.AgentID = uuid.NullUUID{UUID: agent.ID, Valid: true}
		})

		child, err := env.server.createChildSubagentChatWithOptions(env.ctx, parentChat, "inspect bindings", "", childSubagentChatOptions{})
		require.NoError(t, err)

		childChat := env.getChat(child.ID)
		require.Equal(t, parentChat.OrganizationID, childChat.OrganizationID)
		require.Equal(t, parentChat.WorkspaceID, childChat.WorkspaceID)
		require.Equal(t, parentChat.BuildID, childChat.BuildID)
		require.Equal(t, parentChat.AgentID, childChat.AgentID)
		require.Equal(t, chatprompt.FallbackTitle("inspect bindings"), childChat.Title)
		require.Equal(t, database.ChatTitleSourceFallback, childChat.TitleSource)
	})

	t.Run("CopiesPlanMode", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		planMode := database.NullChatPlanMode{
			ChatPlanMode: database.ChatPlanModePlan,
			Valid:        true,
		}
		parentChat := env.createChat("plan-parent", func(o *CreateOptions) {
			o.PlanMode = planMode
		})
		require.Equal(t, planMode, parentChat.PlanMode)

		child, err := env.server.createChildSubagentChatWithOptions(env.ctx, parentChat, "inspect bindings", "", childSubagentChatOptions{})
		require.NoError(t, err)
		require.Equal(t, planMode, env.getChat(child.ID).PlanMode)
	})

	t.Run("StoresReasoningEffortOverride", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		parentChat := env.createChat("parent-effort-override")

		child, err := env.server.createChildSubagentChatWithOptions(
			env.ctx,
			parentChat,
			"delegate work",
			"",
			childSubagentChatOptions{reasoningEffortOverride: ptr.Ref("high")},
		)
		require.NoError(t, err)
		require.Equal(
			t,
			database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortHigh, Valid: true},
			env.getChat(child.ID).LastReasoningEffort,
		)
	})

	t.Run("OverrideWorksWhenParentHasNoModel", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		overrideModel := env.addModel("override-no-parent-model-"+uuid.NewString(), true)
		parentChat := env.createChat("parent-no-model")

		// The chats table enforces a foreign key for last_model_config_id, so
		// use a synthetic parent value here to exercise the override path.
		parentChat.LastModelConfigID = uuid.Nil
		child, err := env.server.createChildSubagentChatWithOptions(
			env.ctx,
			parentChat,
			"delegate work",
			"",
			childSubagentChatOptions{modelConfigIDOverride: &overrideModel.ID},
		)
		require.NoError(t, err)
		require.Equal(t, overrideModel.ID, env.getChat(child.ID).LastModelConfigID)
	})

	t.Run("ExplorePersistsMCPSnapshot", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		parentChat := env.createChat("parent-explore-snapshot")
		mcpCfg := insertInternalMCPServerConfig(
			t, env.db, env.org.ID, env.user.ID, "snapshot-"+uuid.NewString(), false,
		)

		child, err := env.server.createChildSubagentChatWithOptions(
			env.ctx,
			parentChat,
			"inspect the codebase",
			"explore-snapshot",
			childSubagentChatOptions{
				chatMode: database.NullChatMode{
					ChatMode: database.ChatModeExplore,
					Valid:    true,
				},
				inheritedMCPServerIDs: []uuid.UUID{mcpCfg.ID},
			},
		)
		require.NoError(t, err)

		childChat := env.getChat(child.ID)
		require.ElementsMatch(t, []uuid.UUID{mcpCfg.ID}, childChat.MCPServerIDs)
		require.Equal(t, "explore-snapshot", childChat.Title)
		require.Equal(t, database.ChatTitleSourceUser, childChat.TitleSource)
	})

	t.Run("InheritsMCPServerIDs", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		// Insert two MCP server configs so we can verify both are
		// inherited by the child chat.
		mcpA := insertInternalMCPServerConfig(t, env.db, env.org.ID, env.user.ID, "mcp-a", false)
		mcpB := insertInternalMCPServerConfig(t, env.db, env.org.ID, env.user.ID, "mcp-b", false)
		parentMCPIDs := []uuid.UUID{mcpA.ID, mcpB.ID}

		// Create a parent chat with MCP servers.
		parentChat := env.createChat("parent-with-mcp", func(o *CreateOptions) {
			o.MCPServerIDs = parentMCPIDs
		})
		require.ElementsMatch(t, parentMCPIDs, parentChat.MCPServerIDs,
			"parent chat must have the MCP server IDs we set")

		// Spawn a child subagent chat.
		child, err := env.server.createChildSubagentChatWithOptions(
			env.ctx, parentChat, "do some work", "child-task", childSubagentChatOptions{},
		)
		require.NoError(t, err)

		// Verify the child inherited the parent's MCP server IDs.
		assert.ElementsMatch(t, parentMCPIDs, env.getChat(child.ID).MCPServerIDs,
			"child chat must inherit MCP server IDs from parent")
	})

	t.Run("NoMCPServersStaysEmpty", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		// Create a parent chat without any MCP servers.
		parentChat := env.createChat("parent-no-mcp")

		// Spawn a child.
		child, err := env.server.createChildSubagentChatWithOptions(
			env.ctx, parentChat, "do some work", "child-no-mcp", childSubagentChatOptions{},
		)
		require.NoError(t, err)
		assert.Empty(t, env.getChat(child.ID).MCPServerIDs,
			"child chat must have empty MCP server IDs when parent has none")
	})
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

func (s *systemPromptReadFailStore) GetChatOrganizationSystemPrompt(ctx context.Context, organizationID uuid.UUID) (database.ChatOrganizationSystemPrompt, error) {
	if s.failOrganization.Load() {
		return database.ChatOrganizationSystemPrompt{}, xerrors.New("organization prompt read failed")
	}
	return s.Store.GetChatOrganizationSystemPrompt(ctx, organizationID)
}

func TestCreateChildSubagentChatReturnsSystemPromptReadErrors(t *testing.T) {
	t.Parallel()

	for _, organization := range []bool{false, true} {
		name, wantErr := "Deployment", "deployment prompt read failed"
		if organization {
			name, wantErr = "Organization", "organization prompt read failed"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var store *systemPromptReadFailStore
			env := newInternalTestEnv(t, withInternalTestServerStoreWrap(func(db database.Store) database.Store {
				store = &systemPromptReadFailStore{Store: db}
				return store
			}))
			parent := env.createChat("prompt-read-" + name)

			store.failDeployment.Store(!organization)
			store.failOrganization.Store(organization)
			_, err := env.server.createChildSubagentChatWithOptions(env.ctx, parent, "inspect", "", childSubagentChatOptions{})
			require.ErrorContains(t, err, wantErr)
		})
	}
}

func TestCreateChildSubagentChatResolvesOrganizationSystemPrompt(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	parent := env.createChat("org-prompt-parent")

	systemTexts := func(chatID uuid.UUID) []string {
		t.Helper()
		messages, err := env.db.GetChatMessagesForPromptByChatID(env.ctx, chatID)
		require.NoError(t, err)
		var texts []string
		for _, message := range messages {
			if message.Role != database.ChatMessageRoleSystem {
				continue
			}
			parts, err := chatprompt.ParseContent(message)
			require.NoError(t, err)
			require.Len(t, parts, 1)
			texts = append(texts, parts[0].Text)
		}
		return texts
	}
	parentTexts := systemTexts(parent.ID)

	// Set after the parent exists: the child resolves the prompt at spawn
	// time while the parent keeps the rows it was created with.
	const orgPrompt = "Organization instructions for delegated agents."
	_, err := env.db.UpsertChatOrganizationSystemPrompt(env.ctx, database.UpsertChatOrganizationSystemPromptParams{
		OrganizationID: env.org.ID,
		SystemPrompt:   orgPrompt,
	})
	require.NoError(t, err)

	child, err := env.server.createChildSubagentChatWithOptions(env.ctx, parent, "inspect bindings", "", childSubagentChatOptions{})
	require.NoError(t, err)

	childTexts := systemTexts(child.ID)
	require.Greater(t, len(childTexts), 2)
	require.Equal(t, strings.Replace(DefaultSystemPrompt, subagentOrchestrationPromptBlock, "", 1), childTexts[0])
	require.Equal(t, orgPrompt, childTexts[1])
	require.NotContains(t, childTexts[2:], orgPrompt)
	require.Equal(t, parentTexts, systemTexts(parent.ID))
	require.NotContains(t, parentTexts, orgPrompt)
}

func createInternalParentChat(
	ctx context.Context,
	t *testing.T,
	server *Server,
	db database.Store,
	orgID uuid.UUID,
	userID uuid.UUID,
	modelConfigID uuid.UUID,
	title string,
) database.Chat {
	t.Helper()

	parent, err := server.CreateChat(ctx, CreateOptions{
		OrganizationID:     orgID,
		OwnerID:            userID,
		Title:              title,
		ModelConfigID:      modelConfigID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
	})
	require.NoError(t, err)

	parentChat, err := db.GetChatByID(ctx, parent.ID)
	require.NoError(t, err)

	return parentChat
}

func runSubagentTool(
	ctx context.Context,
	t *testing.T,
	server *Server,
	parentChat database.Chat,
	currentModelConfigID uuid.UUID,
	toolName string,
	args any,
) fantasy.ToolResponse {
	t.Helper()

	tools, err := server.subagentTools(
		ctx,
		func() database.Chat { return parentChat },
		currentModelConfigID,
	)
	require.NoError(t, err)
	tool := findToolByName(tools, toolName)
	require.NotNil(t, tool, "%s tool must be present", toolName)

	input, err := json.Marshal(args)
	require.NoError(t, err)

	resp, err := tool.Run(ctx, fantasy.ToolCall{
		ID:    uuid.NewString(),
		Name:  toolName,
		Input: string(input),
	})
	require.NoError(t, err)

	return resp
}

func runSpawnAgentTool(
	ctx context.Context,
	t *testing.T,
	server *Server,
	parentChat database.Chat,
	args spawnAgentArgs,
) fantasy.ToolResponse {
	t.Helper()
	return runSubagentTool(
		ctx,
		t,
		server,
		parentChat,
		parentChat.LastModelConfigID,
		spawnAgentToolName,
		args,
	)
}

func requireSpawnAgentResponse(t *testing.T, resp fantasy.ToolResponse) struct {
	ChatID       string `json:"chat_id"`
	SubagentType string `json:"type"`
} {
	t.Helper()
	require.False(t, resp.IsError, "expected success but got: %s", resp.Content)

	var result struct {
		ChatID       string `json:"chat_id"`
		SubagentType string `json:"type"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
	require.NotEmpty(t, result.ChatID, "response must contain chat_id")
	require.NotEmpty(t, result.SubagentType, "response must contain type")
	return result
}

func requireSpawnAgentChildChatID(t *testing.T, resp fantasy.ToolResponse) uuid.UUID {
	t.Helper()
	require.False(t, resp.IsError, "expected success but got: %s", resp.Content)

	var result struct {
		ChatID string `json:"chat_id"`
	}
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
	require.NotEmpty(t, result.ChatID, "response must contain chat_id")

	childID, err := uuid.Parse(result.ChatID)
	require.NoError(t, err)
	return childID
}

func requireToolResponseMap(
	t *testing.T,
	resp fantasy.ToolResponse,
	wantError bool,
) map[string]any {
	t.Helper()
	require.Equal(t, wantError, resp.IsError, "unexpected tool error state: %s", resp.Content)

	var result map[string]any
	require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
	return result
}

func TestSpawnAgent_ModelResolution(t *testing.T) {
	t.Parallel()

	t.Run("GeneralInheritsParentModelWhenOmitted", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		parentChat := env.createChat("parent-inherited-model")

		resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
			Type:   subagentTypeGeneral,
			Prompt: "delegate work",
		})
		result := requireSpawnAgentResponse(t, resp)
		require.Equal(t, subagentTypeGeneral, result.SubagentType)
		childID, err := uuid.Parse(result.ChatID)
		require.NoError(t, err)
		require.Equal(t, parentChat.LastModelConfigID, env.getChat(childID).LastModelConfigID)
	})

	t.Run("ConfiguredModelOverride", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name            string
			subagentType    string
			orgCtx          codersdk.ChatModelOverrideContext
			prompt          string
			wantExploreMode bool
		}{
			{
				name:         "General",
				subagentType: subagentTypeGeneral,
				orgCtx:       codersdk.ChatModelOverrideContextGeneral,
				prompt:       "delegate general work",
			},
			{
				name:            "Explore",
				subagentType:    subagentTypeExplore,
				orgCtx:          codersdk.ChatModelOverrideContextExplore,
				prompt:          "investigate the codebase",
				wantExploreMode: true,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				env := newInternalTestEnv(t)
				overrideModel := env.addModel(tc.subagentType+"-override-"+uuid.NewString(), true)
				upsertInternalChatOrganizationModelOverride(t, env.db, env.org.ID, tc.orgCtx, overrideModel.ID.String())
				parentChat := env.createChat("parent-" + tc.subagentType + "-override")

				resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
					Type:   tc.subagentType,
					Prompt: tc.prompt,
				})
				result := requireSpawnAgentResponse(t, resp)
				require.Equal(t, tc.subagentType, result.SubagentType)
				childID, err := uuid.Parse(result.ChatID)
				require.NoError(t, err)

				childChat := env.getChat(childID)
				require.Equal(t, overrideModel.ID, childChat.LastModelConfigID)
				if tc.wantExploreMode {
					require.True(t, childChat.Mode.Valid)
					require.Equal(t, database.ChatModeExplore, childChat.Mode.ChatMode)
				}
				require.False(t, childChat.PlanMode.Valid)
			})
		}
	})

	t.Run("ExploreFallsBackToCurrentTurnModel", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		currentTurnModel := env.addModel("explore-current-turn-"+uuid.NewString(), true)
		parentChat := env.createChat("parent-explore-fallback")

		resp := runSubagentTool(
			env.ctx,
			t,
			env.server,
			parentChat,
			currentTurnModel.ID,
			spawnAgentToolName,
			spawnAgentArgs{Type: subagentTypeExplore, Prompt: "trace the request flow"},
		)
		childChat := env.getChat(requireSpawnAgentChildChatID(t, resp))
		require.Equal(t, currentTurnModel.ID, childChat.LastModelConfigID)
		require.Equal(t, env.model.ID, parentChat.LastModelConfigID)
	})

	t.Run("ExplicitModelConfigID", func(t *testing.T) {
		t.Parallel()

		for _, subagentType := range []string{subagentTypeGeneral, subagentTypeExplore} {
			t.Run(subagentType, func(t *testing.T) {
				t.Parallel()

				env := newInternalTestEnv(t)
				selectedModel := env.addModel("spawn-explicit-"+uuid.NewString(), true)
				parentChat := env.createChat("parent-explicit-model")

				resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
					Type:          subagentType,
					Prompt:        "delegate work",
					ModelConfigID: selectedModel.ID.String(),
				})
				result := requireSpawnAgentResponse(t, resp)
				require.Equal(t, subagentType, result.SubagentType)
				childID, err := uuid.Parse(result.ChatID)
				require.NoError(t, err)

				childChat := env.getChat(childID)
				require.Equal(t, selectedModel.ID, childChat.LastModelConfigID)
				require.False(t, childChat.LastReasoningEffort.Valid)
				require.Equal(t, env.model.ID, env.getChat(parentChat.ID).LastModelConfigID)
			})
		}
	})

	t.Run("ExplicitModelSkipsConfiguredOverrides", func(t *testing.T) {
		t.Parallel()

		for _, subagentType := range []string{subagentTypeGeneral, subagentTypeExplore} {
			t.Run(subagentType, func(t *testing.T) {
				t.Parallel()

				env := newInternalTestEnv(t, withInternalTestServerStoreWrap(func(db database.Store) database.Store {
					return &personalOverrideErrorStore{Store: db}
				}))
				enableInternalChatPersonalModelOverrides(t, env.db)
				selectedModel := env.addModel("selected-skip-overrides-"+uuid.NewString(), true)
				parentChat := env.createChat("parent-skip-overrides")

				resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
					Type:          subagentType,
					Prompt:        "delegate work",
					ModelConfigID: selectedModel.ID.String(),
				})
				childChat := env.getChat(requireSpawnAgentChildChatID(t, resp))
				require.Equal(t, selectedModel.ID, childChat.LastModelConfigID)
			})
		}
	})

	t.Run("ExplicitModelBeatsConfiguredOverrides", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		deploymentModel := env.addModel("general-deployment-"+uuid.NewString(), true)
		personalModel := env.addModel("general-personal-"+uuid.NewString(), true)
		selectedModel := env.addModel("general-selected-"+uuid.NewString(), true)
		upsertInternalChatOrganizationModelOverride(
			t, env.db, env.org.ID, codersdk.ChatModelOverrideContextGeneral, deploymentModel.ID.String()+":medium",
		)
		enableInternalChatPersonalModelOverrides(t, env.db)
		upsertInternalUserChatPersonalModelOverride(
			t,
			env.db,
			env.user.ID,
			env.org.ID,
			codersdk.ChatPersonalModelOverrideContextGeneral,
			string(codersdk.ChatPersonalModelOverrideModeModel)+":"+personalModel.ID.String()+":low",
		)
		parentChat := env.createChat("parent-explicit-beats-overrides")

		baselineResp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
			Type:   subagentTypeGeneral,
			Prompt: "delegate baseline work",
		})
		baselineChild := env.getChat(requireSpawnAgentChildChatID(t, baselineResp))
		require.Equal(t, personalModel.ID, baselineChild.LastModelConfigID)
		require.Equal(
			t,
			database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortLow, Valid: true},
			baselineChild.LastReasoningEffort,
		)

		resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
			Type:          subagentTypeGeneral,
			Prompt:        "delegate explicit work",
			ModelConfigID: selectedModel.ID.String(),
		})
		childChat := env.getChat(requireSpawnAgentChildChatID(t, resp))
		require.Equal(t, selectedModel.ID, childChat.LastModelConfigID)
		require.False(t, childChat.LastReasoningEffort.Valid)
	})
}

func TestSpawnAgent_PersonalModelOverrides(t *testing.T) {
	t.Parallel()

	type wantModel int
	const (
		wantDefault wantModel = iota
		wantDeployment
		wantPersonal
	)
	type personalModelKind int
	const (
		personalEnabled personalModelKind = iota
		personalDisabled
		personalMissingCreds
	)

	targets := []struct {
		name            string
		subagentType    string
		prompt          string
		orgCtx          codersdk.ChatModelOverrideContext
		personalCtx     codersdk.ChatPersonalModelOverrideContext
		useCurrentTurn  bool
		wantExploreMode bool
	}{
		{
			name:         "General",
			subagentType: subagentTypeGeneral,
			prompt:       "delegate general work",
			orgCtx:       codersdk.ChatModelOverrideContextGeneral,
			personalCtx:  codersdk.ChatPersonalModelOverrideContextGeneral,
		},
		{
			name:            "Explore",
			subagentType:    subagentTypeExplore,
			prompt:          "inspect the codebase",
			orgCtx:          codersdk.ChatModelOverrideContextExplore,
			personalCtx:     codersdk.ChatPersonalModelOverrideContextExplore,
			useCurrentTurn:  true,
			wantExploreMode: true,
		},
	}

	cases := []struct {
		name                   string
		enablePersonalOverride bool
		personalMode           codersdk.ChatPersonalModelOverrideMode
		personalKind           personalModelKind
		want                   wantModel
	}{
		{
			name:                   "UnsetUsesDeploymentOverride",
			enablePersonalOverride: true,
			want:                   wantDeployment,
		},
		{
			name:                   "DeploymentDefaultUsesDeploymentOverride",
			enablePersonalOverride: true,
			personalMode:           codersdk.ChatPersonalModelOverrideModeDeploymentDefault,
			want:                   wantDeployment,
		},
		{
			name:                   "ChatDefaultBypassesDeploymentOverride",
			enablePersonalOverride: true,
			personalMode:           codersdk.ChatPersonalModelOverrideModeChatDefault,
			want:                   wantDefault,
		},
		{
			name:                   "ModelUsesPersonalOverride",
			enablePersonalOverride: true,
			personalMode:           codersdk.ChatPersonalModelOverrideModeModel,
			want:                   wantPersonal,
		},
		{
			name:         "AdminFlagOffIgnoresPersonalOverride",
			personalMode: codersdk.ChatPersonalModelOverrideModeChatDefault,
			want:         wantDeployment,
		},
		{
			name:                   "DisabledPersonalModelFallsBackToDeploymentOverride",
			enablePersonalOverride: true,
			personalMode:           codersdk.ChatPersonalModelOverrideModeModel,
			personalKind:           personalDisabled,
			want:                   wantDeployment,
		},
		{
			name:                   "MissingCredentialsFallsBackToDeploymentOverride",
			enablePersonalOverride: true,
			personalMode:           codersdk.ChatPersonalModelOverrideModeModel,
			personalKind:           personalMissingCreds,
			want:                   wantDeployment,
		},
	}

	for _, target := range targets {
		for _, tc := range cases {
			t.Run(target.name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()

				env := newInternalTestEnv(t)
				deploymentModel := env.addModel(target.subagentType+"-deployment-"+uuid.NewString(), true)
				upsertInternalChatOrganizationModelOverride(t, env.db, env.org.ID, target.orgCtx, deploymentModel.ID.String())

				var personalModel database.ChatModelConfig
				switch tc.personalKind {
				case personalEnabled:
					personalModel = env.addModel(target.subagentType+"-personal-"+uuid.NewString(), true)
				case personalDisabled:
					personalModel = env.addModel(target.subagentType+"-personal-disabled-"+uuid.NewString(), false)
				case personalMissingCreds:
					insertInternalChatProvider(t, env.db, env.user.ID, "openai-compat", "", false, true, false)
					personalModel = env.addProviderModel("openai-compat", "gpt-4o-mini", true)
				}
				if tc.enablePersonalOverride {
					enableInternalChatPersonalModelOverrides(t, env.db)
				}
				if tc.personalMode != "" {
					raw := string(tc.personalMode)
					if tc.personalMode == codersdk.ChatPersonalModelOverrideModeModel {
						raw += ":" + personalModel.ID.String()
					}
					upsertInternalUserChatPersonalModelOverride(t, env.db, env.user.ID, env.org.ID, target.personalCtx, raw)
				}

				parentChat := env.createChat("parent-" + target.subagentType + "-personal-override")
				defaultModelID := env.model.ID
				var resp fantasy.ToolResponse
				args := spawnAgentArgs{Type: target.subagentType, Prompt: target.prompt}
				if target.useCurrentTurn {
					currentTurnModel := env.addModel("explore-current-turn-"+uuid.NewString(), true)
					defaultModelID = currentTurnModel.ID
					resp = runSubagentTool(env.ctx, t, env.server, parentChat, currentTurnModel.ID, spawnAgentToolName, args)
				} else {
					resp = runSpawnAgentTool(env.ctx, t, env.server, parentChat, args)
				}

				childChat := env.getChat(requireSpawnAgentChildChatID(t, resp))
				wantID := defaultModelID
				switch tc.want {
				case wantDeployment:
					wantID = deploymentModel.ID
				case wantPersonal:
					wantID = personalModel.ID
				}
				require.Equal(t, wantID, childChat.LastModelConfigID)
				if target.wantExploreMode {
					require.True(t, childChat.Mode.Valid)
					require.Equal(t, database.ChatModeExplore, childChat.Mode.ChatMode)
				}
				require.False(t, childChat.PlanMode.Valid)
			})
		}
	}
}

type personalOverrideErrorStore struct {
	database.Store
}

func (*personalOverrideErrorStore) GetChatUserModelOverride(
	context.Context,
	database.GetChatUserModelOverrideParams,
) (database.ChatUserModelOverride, error) {
	return database.ChatUserModelOverride{}, xerrors.New("unexpected personal override lookup")
}

func TestSpawnAgent_ExplicitReasoningEffort(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name               string
		withExplicitModel  bool
		withOrgOverrideLow bool
		effort             string
		wantEffort         database.ChatReasoningEffort
	}{
		{
			name:       "EffortOnlyKeepsModelChain",
			effort:     "high",
			wantEffort: database.ChatReasoningEffortHigh,
		},
		{
			name:              "CombinedModelAndEffort",
			withExplicitModel: true,
			effort:            "low",
			wantEffort:        database.ChatReasoningEffortLow,
		},
		{
			name:               "BeatsOverrideCarriedEffort",
			withOrgOverrideLow: true,
			effort:             "high",
			wantEffort:         database.ChatReasoningEffortHigh,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := newInternalTestEnv(t)
			wantModelID := env.model.ID
			args := spawnAgentArgs{
				Type:            subagentTypeGeneral,
				Prompt:          "delegate work",
				ReasoningEffort: tc.effort,
			}
			if tc.withExplicitModel {
				selected := env.addModel("combined-"+uuid.NewString(), true)
				args.ModelConfigID = selected.ID.String()
				wantModelID = selected.ID
			}
			if tc.withOrgOverrideLow {
				deployment := env.addModel("general-deployment-"+uuid.NewString(), true)
				upsertInternalChatOrganizationModelOverride(
					t, env.db, env.org.ID, codersdk.ChatModelOverrideContextGeneral, deployment.ID.String()+":low",
				)
				wantModelID = deployment.ID
			}
			parentChat := env.createChat("parent-" + tc.name)

			resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, args)
			childChat := env.getChat(requireSpawnAgentChildChatID(t, resp))
			require.Equal(t, wantModelID, childChat.LastModelConfigID)
			require.Equal(
				t,
				database.NullChatReasoningEffort{ChatReasoningEffort: tc.wantEffort, Valid: true},
				childChat.LastReasoningEffort,
			)
		})
	}
}

func TestSpawnAgent_ModelArgsRejections(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name      string
		args      func(*internalTestEnv) spawnAgentArgs
		wantError string
	}{
		{
			name: "MalformedModelConfigID",
			args: func(*internalTestEnv) spawnAgentArgs {
				return spawnAgentArgs{ModelConfigID: "not-a-uuid"}
			},
			wantError: "invalid model_config_id: must be a valid UUID",
		},
		{
			name: "UnknownModelConfigID",
			args: func(*internalTestEnv) spawnAgentArgs {
				return spawnAgentArgs{ModelConfigID: uuid.NewString()}
			},
			wantError: "model_config_id not found or is disabled",
		},
		{
			name: "DisabledModelConfig",
			args: func(env *internalTestEnv) spawnAgentArgs {
				disabled := env.addModel("reject-disabled-"+uuid.NewString(), false)
				return spawnAgentArgs{ModelConfigID: disabled.ID.String()}
			},
			wantError: "model_config_id not found or is disabled",
		},
		{
			name: "DisabledProvider",
			args: func(env *internalTestEnv) spawnAgentArgs {
				dbgen.ChatProvider(env.t, env.db, database.ChatProvider{
					Provider:  "openai-compat",
					CreatedBy: uuid.NullUUID{UUID: env.user.ID, Valid: true},
				}, func(p *database.InsertChatProviderParams) {
					p.Enabled = false
				})
				return spawnAgentArgs{ModelConfigID: env.addProviderModel("openai-compat", "gpt-4o-mini", true).ID.String()}
			},
			wantError: "model_config_id not found or is disabled",
		},
		{
			name: "DeletedProvider",
			args: func(env *internalTestEnv) spawnAgentArgs {
				provider := dbgen.ChatProvider(env.t, env.db, database.ChatProvider{
					Provider:  "openai-compat",
					CreatedBy: uuid.NullUUID{UUID: env.user.ID, Valid: true},
				})
				config := env.addProviderModel("openai-compat", "gpt-4o-mini", true)
				require.NoError(env.t, env.db.DeleteAIProviderByID(systemRestrictedTestContext(env.t), provider.ID))
				return spawnAgentArgs{ModelConfigID: config.ID.String()}
			},
			wantError: "model_config_id not found or is disabled",
		},
		{
			name: "MissingCredentials",
			args: func(env *internalTestEnv) spawnAgentArgs {
				insertInternalChatProvider(env.t, env.db, env.user.ID, "openai-compat", "", false, true, false)
				return spawnAgentArgs{ModelConfigID: env.addProviderModel("openai-compat", "gpt-4o-mini", true).ID.String()}
			},
			wantError: `credentials are unavailable for provider "openai-compat"`,
		},
		{
			name: "InvalidReasoningEffort",
			args: func(*internalTestEnv) spawnAgentArgs {
				return spawnAgentArgs{ReasoningEffort: "ultra"}
			},
			wantError: "invalid reasoning_effort: must be one of",
		},
		{
			name: "ComputerUseModelConfigID",
			args: func(env *internalTestEnv) spawnAgentArgs {
				insertEnabledAnthropicProvider(env.t, env.db, env.user.ID)
				return spawnAgentArgs{
					Type:          subagentTypeComputerUse,
					Prompt:        "take a screenshot",
					ModelConfigID: env.model.ID.String(),
				}
			},
			wantError: `not supported for type "computer_use"`,
		},
		{
			name: "ComputerUseReasoningEffort",
			args: func(env *internalTestEnv) spawnAgentArgs {
				insertEnabledAnthropicProvider(env.t, env.db, env.user.ID)
				return spawnAgentArgs{
					Type:            subagentTypeComputerUse,
					Prompt:          "take a screenshot",
					ReasoningEffort: "high",
				}
			},
			wantError: `not supported for type "computer_use"`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := newInternalTestEnv(t)
			parentChat := env.createChat("parent-rejection")

			args := tt.args(env)
			if args.Type == "" {
				args.Type = subagentTypeGeneral
				args.Prompt = "delegate work"
			}

			resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, args)
			require.True(t, resp.IsError, "expected tool error but got: %s", resp.Content)
			require.Contains(t, resp.Content, tt.wantError)

			children, err := env.db.GetChildChatsByParentIDs(env.ctx, database.GetChildChatsByParentIDsParams{
				ParentIds: []uuid.UUID{parentChat.ID},
				Archived:  sql.NullBool{},
			})
			require.NoError(t, err)
			require.Empty(t, children, "no child chat may be created on rejection")
		})
	}
}

func TestListSubagentModels(t *testing.T) {
	t.Parallel()

	t.Run("FiltersEnabledWithCredentialsAndMetadata", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		effortModel := insertInternalChatModelConfigWithOptions(
			t,
			env.db,
			env.org.ID,
			"openai",
			"gpt-effort-"+uuid.NewString(),
			true,
			json.RawMessage(`{"reasoning_effort":{"default":"medium","max":"high"}}`),
		)
		disabledModel := env.addModel("list-disabled-"+uuid.NewString(), false)
		insertInternalChatProvider(t, env.db, env.user.ID, "anthropic", "", false, true, false)
		noCredsModel := env.addProviderModel("anthropic", "claude-sonnet-4-5", true)
		dbgen.ChatProvider(t, env.db, database.ChatProvider{
			Provider:  "openai-compat",
			CreatedBy: uuid.NullUUID{UUID: env.user.ID, Valid: true},
		}, func(p *database.InsertChatProviderParams) {
			p.Enabled = false
		})
		disabledProviderModel := env.addProviderModel("openai-compat", "gpt-4o-mini", true)
		parentChat := env.createChat("parent-list-models")

		resp := runSubagentTool(
			env.ctx, t, env.server, parentChat, parentChat.LastModelConfigID,
			listSubagentModelsToolName, struct{}{},
		)
		require.False(t, resp.IsError, "expected success but got: %s", resp.Content)

		type listedModel struct {
			ModelConfigID    string   `json:"model_config_id"`
			DisplayName      string   `json:"display_name"`
			Model            string   `json:"model"`
			Provider         string   `json:"provider"`
			ContextLimit     int64    `json:"context_limit"`
			IsDefault        bool     `json:"is_default"`
			ReasoningEfforts []string `json:"reasoning_efforts"`
		}
		var result struct {
			Models []listedModel `json:"models"`
		}
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))

		byID := make(map[string]listedModel, len(result.Models))
		for _, m := range result.Models {
			byID[m.ModelConfigID] = m
		}
		require.Contains(t, byID, env.model.ID.String())
		require.Contains(t, byID, effortModel.ID.String())
		require.NotContains(t, byID, disabledModel.ID.String())
		require.NotContains(t, byID, noCredsModel.ID.String())
		require.NotContains(t, byID, disabledProviderModel.ID.String())

		defaultEntry := byID[env.model.ID.String()]
		require.Equal(t, env.model.DisplayName, defaultEntry.DisplayName)
		require.Equal(t, env.model.Model, defaultEntry.Model)
		require.Equal(t, "openai", defaultEntry.Provider)
		require.Equal(t, env.model.ContextLimit, defaultEntry.ContextLimit)
		require.True(t, defaultEntry.IsDefault)

		effortEntry := byID[effortModel.ID.String()]
		require.False(t, effortEntry.IsDefault)
		require.Equal(t, []string{"none", "minimal", "low", "medium", "high"}, effortEntry.ReasoningEfforts)
	})

	t.Run("NotAvailableForChildChats", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		_, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
		childChat := env.getChat(child.ID)
		require.True(t, childChat.ParentChatID.Valid, "child chat must have a parent")

		resp := runSubagentTool(
			env.ctx, t, env.server, childChat, childChat.LastModelConfigID,
			listSubagentModelsToolName, struct{}{},
		)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "delegated chats cannot create child subagents")
	})

	t.Run("NonDefaultOrgExcludesDefaultOrgConfigs", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		defaultOrg, err := env.db.GetDefaultOrganization(env.ctx)
		require.NoError(t, err)
		defaultOrgProvider := dbgen.AIProviderWithOptionalKey(t, env.db, database.AIProvider{
			Type: database.AIProviderTypeOpenai,
		}, "test-key")
		defaultOrgModel := dbgen.ChatModelConfig(t, env.db, database.ChatModelConfig{
			AIProviderID:   uuid.NullUUID{UUID: defaultOrgProvider.ID, Valid: true},
			OrganizationID: defaultOrg.ID,
		})
		parentChat := env.createChat("parent-list-local-configs")

		resp := runSubagentTool(
			env.ctx, t, env.server, parentChat, parentChat.LastModelConfigID,
			listSubagentModelsToolName, struct{}{},
		)
		require.False(t, resp.IsError, "expected success but got: %s", resp.Content)

		var result struct {
			Models []struct {
				ModelConfigID string `json:"model_config_id"`
			} `json:"models"`
		}
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))

		ids := make([]string, 0, len(result.Models))
		for _, model := range result.Models {
			ids = append(ids, model.ModelConfigID)
		}
		require.Contains(t, ids, env.model.ID.String())
		require.NotContains(t, ids, defaultOrgModel.ID.String())
	})
}

func TestCreateChat_ExploreRootStartsWithoutMCPSnapshot(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	rootChat := env.createChat("root-explore", func(o *CreateOptions) {
		o.ChatMode = database.NullChatMode{
			ChatMode: database.ChatModeExplore,
			Valid:    true,
		}
	})
	require.Empty(t, rootChat.MCPServerIDs)
}

func TestResolveExploreToolSnapshot(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	approvedMCP := insertInternalMCPServerConfig(
		t, env.db, env.org.ID, env.user.ID, "approved-"+uuid.NewString(), true,
	)
	blockedMCP := insertInternalMCPServerConfig(
		t, env.db, env.org.ID, env.user.ID, "blocked-"+uuid.NewString(), false,
	)

	// Build parent chats in memory rather than via server.CreateChat.
	// resolveExploreToolSnapshot only reads ID, OrganizationID,
	// MCPServerIDs, PlanMode, ParentChatID, and Mode from its parent
	// argument, so persisting the chats is unnecessary. Skipping
	// CreateChat avoids waking the background acquireLoop, which would
	// otherwise try to dial the fake MCP URLs and call OpenAI with the
	// dbgen test API key. Those side effects were the root cause of the
	// flake tracked in CODAGT-367.
	askParent := database.Chat{
		ID:             uuid.New(),
		OrganizationID: env.org.ID,
		MCPServerIDs:   []uuid.UUID{approvedMCP.ID, blockedMCP.ID},
	}
	planParent := database.Chat{
		ID:             uuid.New(),
		OrganizationID: env.org.ID,
		PlanMode: database.NullChatPlanMode{
			ChatPlanMode: database.ChatPlanModePlan,
			Valid:        true,
		},
		MCPServerIDs: []uuid.UUID{approvedMCP.ID, blockedMCP.ID},
	}

	subagentPlanParent := planParent
	subagentPlanParent.ID = uuid.New()
	subagentPlanParent.ParentChatID = uuid.NullUUID{UUID: uuid.New(), Valid: true}

	exploreParent := askParent
	exploreParent.ID = uuid.New()
	exploreParent.Mode = database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true}
	exploreParent.ParentChatID = uuid.NullUUID{UUID: uuid.New(), Valid: true}
	exploreParent.MCPServerIDs = []uuid.UUID{approvedMCP.ID}

	tests := []struct {
		name             string
		parent           database.Chat
		wantMCPServerIDs []uuid.UUID
	}{
		{name: "AskModeRootSnapshotsAllExternalTools", parent: askParent, wantMCPServerIDs: []uuid.UUID{approvedMCP.ID, blockedMCP.ID}},
		{name: "PlanModeRootKeepsOnlyApprovedExternalTools", parent: planParent, wantMCPServerIDs: []uuid.UUID{approvedMCP.ID}},
		{name: "PlanModeSubagentKeepsNoExternalTools", parent: subagentPlanParent, wantMCPServerIDs: []uuid.UUID{}},
		{name: "ExploreParentCannotReEscalateSnapshot", parent: exploreParent, wantMCPServerIDs: []uuid.UUID{approvedMCP.ID}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotMCPServerIDs, err := env.server.resolveExploreToolSnapshot(chatdTestContext(t), tt.parent)
			require.NoError(t, err)
			require.ElementsMatch(t, tt.wantMCPServerIDs, gotMCPServerIDs)
		})
	}
}

func TestSpawnAgent_ExploreSnapshotsTurnStateParentState(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	turnStartConfig := insertInternalMCPServerConfig(
		t, env.db, env.org.ID, env.user.ID, "turn-start-"+uuid.NewString(), false,
	)
	mutatedConfig := insertInternalMCPServerConfig(
		t, env.db, env.org.ID, env.user.ID, "mutated-"+uuid.NewString(), true,
	)
	turnParent := env.createChat("parent-turn-state-snapshot", func(o *CreateOptions) {
		o.MCPServerIDs = []uuid.UUID{turnStartConfig.ID}
	})

	tools, err := env.server.subagentTools(
		env.ctx, func() database.Chat { return turnParent }, turnParent.LastModelConfigID,
	)
	require.NoError(t, err)
	tool := findToolByName(tools, spawnAgentToolName)
	require.NotNil(t, tool, "spawn_agent tool must be present")

	_, err = env.db.UpdateChatPlanModeByID(env.ctx, database.UpdateChatPlanModeByIDParams{
		ID: turnParent.ID,
		PlanMode: database.NullChatPlanMode{
			ChatPlanMode: database.ChatPlanModePlan,
			Valid:        true,
		},
	})
	require.NoError(t, err)
	_, err = env.db.UpdateChatMCPServerIDs(env.ctx, database.UpdateChatMCPServerIDsParams{
		ID:           turnParent.ID,
		MCPServerIDs: []uuid.UUID{mutatedConfig.ID},
	})
	require.NoError(t, err)

	reloadedParent := env.getChat(turnParent.ID)
	require.True(t, reloadedParent.PlanMode.Valid)
	require.Equal(t, database.ChatPlanModePlan, reloadedParent.PlanMode.ChatPlanMode)
	require.ElementsMatch(t, []uuid.UUID{mutatedConfig.ID}, reloadedParent.MCPServerIDs)

	input, err := json.Marshal(spawnAgentArgs{
		Type:   subagentTypeExplore,
		Prompt: "inspect the codebase",
		Title:  "sub",
	})
	require.NoError(t, err)
	resp, err := tool.Run(env.ctx, fantasy.ToolCall{
		ID:    uuid.NewString(),
		Name:  spawnAgentToolName,
		Input: string(input),
	})
	require.NoError(t, err)

	childChat := env.getChat(requireSpawnAgentChildChatID(t, resp))
	require.True(t, childChat.Mode.Valid)
	require.Equal(t, database.ChatModeExplore, childChat.Mode.ChatMode)
	require.ElementsMatch(t, []uuid.UUID{turnStartConfig.ID}, childChat.MCPServerIDs,
		"Explore child should keep the turn-start MCP snapshot after parent mutations")
}

func TestSpawnAgent_Description(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name           string
		planMode       bool
		wantContains   []string
		wantNotContain []string
	}{
		{
			name: "DefaultModeListsAllTypesAndSteersGeneral",
			wantContains: []string{
				subagentTypeGeneral,
				subagentTypeExplore,
				subagentTypeComputerUse,
				`Prefer type="general" for substantial delegated research, analysis, reasoning, review, planning support, or implementation`,
				"even when the child should only report findings",
				`When using type="general" for read-only work, explicitly instruct the child not to modify files and to return findings`,
				`Use type="explore" only for narrow repository-local read-only code discovery or code tracing`,
				`Do not use type="explore" for generic research, broad architecture analysis, planning synthesis, external or web research, parallel research, or tasks that may need edits`,
			},
		},
		{
			name:     "PlanModeOmitsComputerUse",
			planMode: true,
			wantContains: []string{
				subagentTypeGeneral,
				subagentTypeExplore,
				`type="general" is for non-mutating substantial investigation and planning support`,
				`type="explore" is for narrow repository-local lookup or tracing`,
				`only type="general" should be used for cloning repositories or non-local investigation`,
				"must not implement changes or intentionally modify workspace files",
			},
			wantNotContain: []string{
				subagentTypeComputerUse,
				"Both may use shell commands for exploration, such as cloning repositories",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := newInternalTestEnv(t)
			var opts []func(*CreateOptions)
			if tc.planMode {
				opts = append(opts, func(o *CreateOptions) {
					o.PlanMode = database.NullChatPlanMode{
						ChatPlanMode: database.ChatPlanModePlan,
						Valid:        true,
					}
				})
			}
			parentChat := env.createChat("parent-description", opts...)

			tools, err := env.server.subagentTools(env.ctx, func() database.Chat { return parentChat }, parentChat.LastModelConfigID)
			require.NoError(t, err)
			tool := findToolByName(tools, spawnAgentToolName)
			require.NotNil(t, tool, "spawn_agent tool must be present")
			description := tool.Info().Description
			for _, want := range tc.wantContains {
				require.Contains(t, description, want)
			}
			for _, notWant := range tc.wantNotContain {
				require.NotContains(t, description, notWant)
			}
		})
	}
}

func TestPlanningOverlaySubagentGuidance_UsesPlanModeSafeDescriptions(t *testing.T) {
	t.Parallel()

	guidance := planningOverlaySubagentGuidance()

	require.Contains(t, guidance, subagentTypeGeneral)
	require.Contains(t, guidance, subagentTypeExplore)
	require.Contains(t, guidance, `Use type="general" for substantial investigation, reasoning, and planning support`)
	require.Contains(t, guidance, `Use type="explore" only for narrow repository-local lookup or tracing`)
	require.Contains(t, guidance, "general (non-mutating substantial investigation, analysis, and planning support)")
	require.Contains(t, guidance, "explore (narrow repository-local codebase lookup and code tracing)")
	require.NotContains(t, guidance, subagentTypeComputerUse)
	require.NotContains(t, guidance, "modify")
	require.NotContains(t, guidance, "may inspect or modify workspace files")
}

// seedComputerUseDeps creates a user and organization whose default chat model
// uses a new AI provider of providerType. An empty apiKey leaves the provider
// without credentials.
func seedComputerUseDeps(
	t *testing.T,
	db database.Store,
	providerType database.AIProviderType,
	apiKey string,
	model string,
) (database.User, database.Organization, database.ChatModelConfig) {
	t.Helper()

	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{
		UserID:         user.ID,
		OrganizationID: org.ID,
	})
	provider := insertInternalAIProvider(t, db, providerType, apiKey, true)
	modelConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		Model:          model,
		DisplayName:    model,
		IsDefault:      true,
		OrganizationID: org.ID,
	})
	return user, org, modelConfig
}

func TestResolveComputerUseModel(t *testing.T) {
	t.Parallel()

	t.Run("OverrideAndFallback", func(t *testing.T) {
		t.Parallel()

		type overrideKind int
		const (
			noOverride overrideKind = iota
			anthropicEnabledHigh
			anthropicDisabledHigh
			bedrockClaude
			bedrockNonClaude
			openrouterHigh
		)
		cases := []struct {
			name          string
			override      overrideKind
			wantOverride  bool
			wantReasonEff *string
		}{
			{name: "DefaultModel"},
			{name: "Override", override: anthropicEnabledHigh, wantOverride: true, wantReasonEff: ptr.Ref("high")},
			{name: "DisabledOverrideFallsBackToDefault", override: anthropicDisabledHigh},
			{name: "BedrockOverride/Claude", override: bedrockClaude, wantOverride: true},
			{name: "BedrockOverride/NonClaudeFallsBackToDefault", override: bedrockNonClaude},
			// The override API rejects this model, but the model API can move a
			// saved override's model to such a provider.
			{name: "UnsupportedOverrideProviderTypeFallsBackToDefault", override: openrouterHigh},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				env := newInternalTestEnv(t)
				var override database.ChatModelConfig
				switch tc.override {
				case anthropicEnabledHigh, anthropicDisabledHigh:
					insertEnabledAnthropicProvider(t, env.db, env.user.ID)
					override = env.addProviderModel("anthropic", "claude-opus-5", tc.override == anthropicEnabledHigh)
					upsertInternalChatOrganizationModelOverride(t, env.db, env.org.ID, codersdk.ChatModelOverrideContextComputerUse, override.ID.String()+":high")
				case bedrockClaude:
					insertInternalAIProvider(t, env.db, database.AIProviderTypeBedrock, "", true)
					override = env.addProviderModel("bedrock", "anthropic.claude-haiku-4-5-20251001-v1:0", true)
					upsertInternalChatOrganizationModelOverride(t, env.db, env.org.ID, codersdk.ChatModelOverrideContextComputerUse, override.ID.String())
				case bedrockNonClaude:
					insertInternalAIProvider(t, env.db, database.AIProviderTypeBedrock, "", true)
					override = env.addProviderModel("bedrock", "openai.gpt-5.4", true)
					upsertInternalChatOrganizationModelOverride(t, env.db, env.org.ID, codersdk.ChatModelOverrideContextComputerUse, override.ID.String())
				case openrouterHigh:
					insertInternalAIProvider(t, env.db, database.AIProviderTypeOpenrouter, "test-key", true)
					override = env.addProviderModel("openrouter", "openai/gpt-test", true)
					upsertInternalChatOrganizationModelOverride(t, env.db, env.org.ID, codersdk.ChatModelOverrideContextComputerUse, override.ID.String()+":high")
				}

				got, reason, err := env.server.resolveComputerUseModel(env.ctx, env.user.ID, env.org.ID)
				require.NoError(t, err)
				require.Empty(t, reason)
				wantID := env.model.ID
				if tc.wantOverride {
					wantID = override.ID
				}
				require.Equal(t, wantID, got.config.ID)
				require.Equal(t, tc.wantReasonEff, got.reasoningEffort)
			})
		}
	})

	t.Run("BedrockClaudeDefaultModel", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		server := newInternalTestServer(t, db, ps)
		// Bedrock supports ambient credentials, so the provider has no key.
		user, org, model := seedComputerUseDeps(t, db, database.AIProviderTypeBedrock, "", "us.anthropic.claude-opus-5-5")

		got, reason, err := server.resolveComputerUseModel(chatdTestContext(t), user.ID, org.ID)
		require.NoError(t, err)
		require.Empty(t, reason)
		require.Equal(t, model.ID, got.config.ID)
	})

	t.Run("UnavailableReasons", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name         string
			setup        func(*testing.T, database.Store) (uuid.UUID, uuid.UUID)
			wantEqual    string
			wantContains []string
		}{
			{
				name: "UnsupportedDefaultProviderType",
				setup: func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID) {
					user, org, _ := seedComputerUseDeps(t, db, database.AIProviderTypeGoogle, "test-key", "gemini-test")
					return user.ID, org.ID
				},
				wantContains: []string{
					`model "gemini-test" uses AI provider`,
					`of type "google"; computer use requires ` + chatprovider.ComputerUseModelRequirement,
				},
			},
			{
				name: "MissingCredentials",
				setup: func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID) {
					user, org, _ := seedComputerUseDeps(t, db, database.AIProviderTypeAnthropic, "", "claude-opus-5")
					return user.ID, org.ID
				},
				wantContains: []string{
					`credentials for AI provider`,
					`used by model "claude-opus-5", are not configured`,
				},
			},
			{
				name: "NoDefaultModel",
				setup: func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID) {
					return dbgen.User(t, db, database.User{}).ID, dbgen.Organization(t, db, database.Organization{}).ID
				},
				wantEqual: `type "computer_use" is unavailable because no computer use model is configured and the organization has no default chat model available to the chat owner`,
			},
			{
				name: "UnavailableOverrideWithoutDefaultModel",
				setup: func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID) {
					user := dbgen.User(t, db, database.User{})
					org := dbgen.Organization(t, db, database.Organization{})
					insertEnabledAnthropicProvider(t, db, user.ID)
					disabled := insertInternalChatModelConfigForProvider(t, db, org.ID, "anthropic", "claude-opus-5", false)
					upsertInternalChatOrganizationModelOverride(t, db, org.ID, codersdk.ChatModelOverrideContextComputerUse, disabled.ID.String())
					return user.ID, org.ID
				},
				wantEqual: `type "computer_use" is unavailable because the configured computer use model cannot be used and the organization has no default chat model available to the chat owner`,
			},
			{
				name: "UnsupportedOverrideProviderTypeWithUnsupportedDefault",
				setup: func(t *testing.T, db database.Store) (uuid.UUID, uuid.UUID) {
					user, org, _ := seedComputerUseDeps(t, db, database.AIProviderTypeGoogle, "test-key", "gemini-test")
					insertInternalAIProvider(t, db, database.AIProviderTypeOpenrouter, "test-key", true)
					override := insertInternalChatModelConfigForProvider(t, db, org.ID, "openrouter", "openai/gpt-test", true)
					upsertInternalChatOrganizationModelOverride(t, db, org.ID, codersdk.ChatModelOverrideContextComputerUse, override.ID.String())
					return user.ID, org.ID
				},
				wantContains: []string{
					`type "computer_use" is unavailable because the configured computer use model cannot be used and model "gemini-test" uses AI provider`,
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				db, ps := dbtestutil.NewDB(t)
				server := newInternalTestServer(t, db, ps)
				userID, orgID := tc.setup(t, db)

				_, reason, err := server.resolveComputerUseModel(chatdTestContext(t), userID, orgID)
				require.NoError(t, err)
				if tc.wantEqual != "" {
					require.Equal(t, tc.wantEqual, reason)
				}
				for _, want := range tc.wantContains {
					require.Contains(t, reason, want)
				}
			})
		}
	})

	t.Run("DefaultModelFollowsOwnerModelACL", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		authzDB := dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), slogtest.Make(t, nil), nil)
		server := newInternalTestServer(t, authzDB, ps)
		org := dbgen.Organization(t, db, database.Organization{})
		member := dbgen.User(t, db, database.User{})
		outsider := dbgen.User(t, db, database.User{})
		for _, user := range []database.User{member, outsider} {
			dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})
		}
		team := dbgen.Group(t, db, database.Group{OrganizationID: org.ID})
		dbgen.GroupMember(t, db, database.GroupMemberTable{UserID: member.ID, GroupID: team.ID})
		provider := insertInternalAIProvider(t, db, database.AIProviderTypeAnthropic, "test-key", true)
		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
			AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
			Model:          "claude-opus-5",
			IsDefault:      true,
			OrganizationID: org.ID,
			GroupACL:       database.ChatACL{team.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}},
			UserACL:        database.ChatACL{},
		})

		ctx := chatdTestContext(t)
		got, reason, err := server.resolveComputerUseModel(ctx, member.ID, org.ID)
		require.NoError(t, err)
		require.Empty(t, reason)
		require.Equal(t, model.ID, got.config.ID)

		_, reason, err = server.resolveComputerUseModel(ctx, outsider.ID, org.ID)
		require.NoError(t, err)
		require.Equal(t, `type "computer_use" is unavailable because no computer use model is configured and the organization has no default chat model available to the chat owner`, reason)
	})
}

func TestSpawnAgent_AvailabilityAndRejections(t *testing.T) {
	t.Parallel()

	t.Run("PlanModeRejectsComputerUse", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		parentChat := env.createChat("plan-parent-computer-use-reject", func(o *CreateOptions) {
			o.PlanMode = database.NullChatPlanMode{
				ChatPlanMode: database.ChatPlanModePlan,
				Valid:        true,
			}
		})
		resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
			Type:   subagentTypeComputerUse,
			Prompt: "open the browser and click around",
		})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, `type "computer_use" is unavailable in plan mode`)
	})

	t.Run("InvalidTypeAndCredentialErrorAreDistinct", func(t *testing.T) {
		t.Parallel()

		db, ps := dbtestutil.NewDB(t)
		server := newInternalTestServer(t, db, ps)
		ctx := chatdTestContext(t)
		user, org, model := seedComputerUseDeps(t, db, database.AIProviderTypeAnthropic, "", "claude-opus-5")
		parentChat := createInternalParentChat(
			ctx, t, server, db, org.ID, user.ID, model.ID, "parent-invalid-type",
		)

		invalidResp := runSpawnAgentTool(ctx, t, server, parentChat, spawnAgentArgs{
			Type:   "invalid",
			Prompt: "delegate work",
		})
		require.True(t, invalidResp.IsError)
		// computer_use is unavailable without credentials, so it is not offered.
		require.Contains(t, invalidResp.Content, "type must be one of: general, explore")
		require.NotContains(t, invalidResp.Content, subagentTypeComputerUse)

		credentialResp := runSpawnAgentTool(ctx, t, server, parentChat, spawnAgentArgs{
			Type:   subagentTypeComputerUse,
			Prompt: "open browser",
		})
		require.True(t, credentialResp.IsError)
		require.Contains(t, credentialResp.Content, `type "computer_use" is unavailable because no computer use model is configured and credentials for AI provider`)
		require.Contains(t, credentialResp.Content, `model "claude-opus-5"`)
	})

	t.Run("ComputerUseUnavailableReasonListsModel", func(t *testing.T) {
		t.Parallel()

		db, ps := dbtestutil.NewDB(t)
		server := newInternalTestServer(t, db, ps)
		ctx := chatdTestContext(t)
		user, org, model := seedComputerUseDeps(t, db, database.AIProviderTypeGoogle, "test-key", "gemini-test")
		parentChat := createInternalParentChat(
			ctx, t, server, db, org.ID, user.ID, model.ID, "parent-unsupported-computer-use",
		)

		ids, err := availableSubagentTypeIDs(ctx, server, parentChat)
		require.NoError(t, err)
		require.NotContains(t, ids, subagentTypeComputerUse)

		resp := runSpawnAgentTool(ctx, t, server, parentChat, spawnAgentArgs{
			Type:   subagentTypeComputerUse,
			Prompt: "open the browser",
		})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, `model "gemini-test" uses AI provider`)
	})

	t.Run("ComputerUseRejectsDesktopDisabled", func(t *testing.T) {
		t.Parallel()

		experiments := slices.DeleteFunc(
			slices.Clone(codersdk.ExperimentsKnown),
			func(e codersdk.Experiment) bool { return e == codersdk.ExperimentChatVirtualDesktop },
		)
		env := newInternalTestEnv(t, withInternalTestServerExperiments(experiments))
		parentChat := env.createChat("parent-desktop-disabled")

		resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
			Type:   subagentTypeComputerUse,
			Prompt: "open the browser",
		})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, `type "computer_use" is unavailable because the chat-virtual-desktop experiment is not enabled`)
	})

	t.Run("BlankTypeReturnsValidOptions", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name         string
			subagentType string
		}{
			{name: "empty", subagentType: ""},
			{name: "space", subagentType: " "},
			{name: "whitespace", subagentType: "\n\t"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				env := newInternalTestEnv(t)
				parentChat := env.createChat("parent-blank-type")
				resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
					Type:   tc.subagentType,
					Prompt: "delegate work",
				})
				require.True(t, resp.IsError)
				require.Contains(t, resp.Content, "type must be one of:")
				require.Contains(t, resp.Content, subagentTypeGeneral)
				require.Contains(t, resp.Content, subagentTypeExplore)
				require.Contains(t, resp.Content, subagentTypeComputerUse)
			})
		}
	})

	t.Run("NotAvailableForChildChats", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		_, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
		childChat := env.getChat(child.ID)
		require.True(t, childChat.ParentChatID.Valid, "child chat must have a parent")

		resp := runSpawnAgentTool(env.ctx, t, env.server, childChat, spawnAgentArgs{
			Type:   subagentTypeGeneral,
			Prompt: "open browser",
		})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "delegated chats cannot create child subagents")
	})

	t.Run("NotAvailableForExploreChats", func(t *testing.T) {
		t.Parallel()

		env := newInternalTestEnv(t)
		exploreChat := env.createChat("root-explore", func(o *CreateOptions) {
			o.ChatMode = database.NullChatMode{
				ChatMode: database.ChatModeExplore,
				Valid:    true,
			}
		})

		resp := runSpawnAgentTool(env.ctx, t, env.server, exploreChat, spawnAgentArgs{
			Type:   subagentTypeGeneral,
			Prompt: "delegate work",
		})
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "explore chats cannot create child subagents")
	})
}

func TestSubagentToolRoundTrip(t *testing.T) {
	t.Parallel()
	env := newInternalTestEnv(t)
	parent := env.createChat("parent-round-trip")

	spawn := requireSpawnAgentResponse(t, runSpawnAgentTool(env.ctx, t, env.server, parent, spawnAgentArgs{
		Type: subagentTypeGeneral, Prompt: "delegate work",
	}))
	childID, err := uuid.Parse(spawn.ChatID)
	require.NoError(t, err)
	setChatStatus(env.ctx, t, env.db, childID, database.ChatStatusWaiting, "")
	insertAssistantMessage(t, env.db, childID, env.model.ID, "task complete")

	result := requireToolResponseMap(t, runSubagentTool(
		env.ctx, t, env.server, parent, parent.LastModelConfigID,
		"wait_agent", waitAgentArgs{ChatID: childID.String()},
	), false)
	require.Equal(t, childID.String(), result["chat_id"])
	require.Equal(t, "task complete", result["report"])
	require.Equal(t, string(database.ChatStatusWaiting), result["status"])
	require.Equal(t, subagentTypeGeneral, result["type"])
}

func TestSubagentLifecycleToolErrorsIncludePersistedSubagentType(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	_, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
	unrelatedChat := env.createChat("unrelated-lifecycle-parent")

	tests := []struct {
		name      string
		toolName  string
		args      any
		wantError string
	}{
		{
			name:      "WaitAgent",
			toolName:  "wait_agent",
			args:      waitAgentArgs{ChatID: child.ID.String()},
			wantError: ErrSubagentNotDescendant.Error(),
		},
		{
			name:      "MessageAgent",
			toolName:  "message_agent",
			args:      messageAgentArgs{ChatID: child.ID.String(), Message: "follow up"},
			wantError: ErrSubagentNotDescendant.Error(),
		},
		{
			name:      "InterruptAgent",
			toolName:  "interrupt_agent",
			args:      interruptAgentArgs{ChatID: child.ID.String()},
			wantError: ErrSubagentNotDescendant.Error(),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			result := requireToolResponseMap(t, runSubagentTool(
				chatdTestContext(t),
				t,
				env.server,
				unrelatedChat,
				unrelatedChat.LastModelConfigID,
				tt.toolName,
				tt.args,
			), true)
			require.Equal(t, subagentTypeGeneral, result["type"])
			require.Equal(t, tt.wantError, result["error"])
		})
	}
}

func TestInterruptAgentReportsWhetherItInterrupted(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	for _, tc := range []struct {
		name            string
		status          database.ChatStatus
		wantInterrupted bool
		wantStatus      database.ChatStatus
	}{
		// No worker owns the child, so the interruption finishes inline.
		{name: "Running", status: database.ChatStatusRunning, wantInterrupted: true, wantStatus: database.ChatStatusWaiting},
		{name: "Waiting", status: database.ChatStatusWaiting, wantStatus: database.ChatStatusWaiting},
		{name: "Error", status: database.ChatStatusError, wantStatus: database.ChatStatusError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			ctx := chatdTestContext(t)
			parent, child := createParentChildChats(ctx, t, env.server, env.user, env.org, env.model)
			setChatStatus(ctx, t, env.db, child.ID, tc.status, "")

			result := requireToolResponseMap(t, runSubagentTool(
				ctx, t, env.server, parent, parent.LastModelConfigID,
				"interrupt_agent", interruptAgentArgs{ChatID: child.ID.String()},
			), false)
			require.Equal(t, tc.wantInterrupted, result["interrupted"])
			require.Equal(t, string(tc.wantStatus), result["status"])
		})
	}
}

func TestMessageAgentSteersBusyChild(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	parent, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
	setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusRunning, "")

	result := requireToolResponseMap(t, runSubagentTool(
		env.ctx, t, env.server, parent, env.model.ID,
		"message_agent", messageAgentArgs{ChatID: child.ID.String(), Message: "change of plan"},
	), false)
	require.Equal(t, string(database.ChatStatusRunning), result["status"])

	queued, err := env.db.GetChatQueuedMessages(env.ctx, child.ID)
	require.NoError(t, err)
	require.Len(t, queued, 1)
	require.Equal(t, database.ChatBusyBehaviorSteer, queued[0].BusyBehavior)
	require.Equal(t, database.ChatStatusRunning, env.getChat(child.ID).Status)
}

func TestSpawnAgent_ComputerUseRunsOnSelectedModel(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	insertEnabledAnthropicProvider(t, env.db, env.user.ID)
	computerUseModel := env.addProviderModel("anthropic", "claude-opus-5", true)
	upsertInternalChatOrganizationModelOverride(t, env.db, env.org.ID, codersdk.ChatModelOverrideContextComputerUse, computerUseModel.ID.String()+":high")
	workspace, build, agent := seedWorkspaceBinding(t, env.db, env.user.ID)
	parentChat := env.createChat("parent-openai", func(o *CreateOptions) {
		o.WorkspaceID = uuid.NullUUID{UUID: workspace.ID, Valid: true}
		o.BuildID = uuid.NullUUID{UUID: build.ID, Valid: true}
		o.AgentID = uuid.NullUUID{UUID: agent.ID, Valid: true}
	})

	resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
		Type:   subagentTypeComputerUse,
		Prompt: "take a screenshot",
	})
	result := requireSpawnAgentResponse(t, resp)
	require.Equal(t, subagentTypeComputerUse, result.SubagentType)
	childID, err := uuid.Parse(result.ChatID)
	require.NoError(t, err)

	childChat := env.getChat(childID)
	require.Equal(t, parentChat.WorkspaceID, childChat.WorkspaceID)
	require.Equal(t, parentChat.BuildID, childChat.BuildID)
	require.Equal(t, parentChat.AgentID, childChat.AgentID)
	require.True(t, childChat.Mode.Valid)
	assert.Equal(t, database.ChatModeComputerUse, childChat.Mode.ChatMode)
	require.Equal(t, computerUseModel.ID, childChat.LastModelConfigID)
	require.NotEqual(t, parentChat.LastModelConfigID, childChat.LastModelConfigID)
	require.Equal(t, database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortHigh, Valid: true}, childChat.LastReasoningEffort)
}

func TestSpawnAgent_ComputerUseInheritsMCPServerIDs(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	insertEnabledAnthropicProvider(t, env.db, env.user.ID)
	mcpCfg := insertInternalMCPServerConfig(t, env.db, env.org.ID, env.user.ID, "mcp-test", false)
	parentMCPIDs := []uuid.UUID{mcpCfg.ID}
	parentChat := env.createChat("parent-cu-mcp", func(o *CreateOptions) {
		o.MCPServerIDs = parentMCPIDs
	})

	resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
		Type:   subagentTypeComputerUse,
		Prompt: "check the UI",
	})
	childChat := env.getChat(requireSpawnAgentChildChatID(t, resp))
	assert.ElementsMatch(t, parentMCPIDs, childChat.MCPServerIDs,
		"computer use child chat must inherit MCP server IDs from parent")
}

func TestIsSubagentDescendant(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	withParent := func(parentID, rootID uuid.UUID) func(*CreateOptions) {
		return func(o *CreateOptions) {
			o.ParentChatID = uuid.NullUUID{UUID: parentID, Valid: true}
			o.RootChatID = uuid.NullUUID{UUID: rootID, Valid: true}
		}
	}
	// Build a chain: root -> child -> grandchild.
	root := env.createChat("root")
	child := env.createChat("child", withParent(root.ID, root.ID))
	grandchild := env.createChat("grandchild", withParent(child.ID, root.ID))
	// Build a separate, unrelated chain.
	unrelated := env.createChat("unrelated-root")
	unrelatedChild := env.createChat("unrelated-child", withParent(unrelated.ID, unrelated.ID))

	tests := []struct {
		name     string
		ancestor uuid.UUID
		target   uuid.UUID
		want     bool
	}{
		{name: "SameID", ancestor: root.ID, target: root.ID, want: false},
		{name: "DirectChild", ancestor: root.ID, target: child.ID, want: true},
		{name: "GrandChild", ancestor: root.ID, target: grandchild.ID, want: true},
		{name: "Unrelated", ancestor: root.ID, target: unrelatedChild.ID, want: false},
		{name: "RootChat", ancestor: child.ID, target: root.ID, want: false},
		{name: "BrokenChain", ancestor: root.ID, target: uuid.New(), want: false},
		{name: "NotDescendant", ancestor: unrelated.ID, target: child.ID, want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := isSubagentDescendant(chatdTestContext(t), env.db, tt.ancestor, tt.target)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// createParentChildChats creates a parent and child chat pair for
// subagent tests. The child starts in pending status.
func createParentChildChats(
	ctx context.Context,
	t *testing.T,
	server *Server,
	user database.User,
	org database.Organization,
	model database.ChatModelConfig,
) (parent database.Chat, child database.Chat) {
	t.Helper()

	parent, err := server.CreateChat(ctx, CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		Title:              "parent-" + t.Name(),
		ModelConfigID:      model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("hello")},
	})
	require.NoError(t, err)

	child, err = server.CreateChat(ctx, CreateOptions{
		OrganizationID: org.ID,
		OwnerID:        user.ID,
		ParentChatID: uuid.NullUUID{
			UUID:  parent.ID,
			Valid: true,
		},
		RootChatID: uuid.NullUUID{
			UUID:  parent.ID,
			Valid: true,
		},
		Title:              "child-" + t.Name(),
		ModelConfigID:      model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("do work")},
	})
	require.NoError(t, err)

	return parent, child
}

// setChatStatus transitions a chat to the given status.
func setChatStatus(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	status database.ChatStatus,
	lastError string,
) {
	t.Helper()

	params := database.UpdateChatStatusParams{
		ID:     chatID,
		Status: status,
	}
	if lastError != "" {
		encodedLastError, err := json.Marshal(codersdk.ChatError{
			Message: lastError,
			Kind:    codersdk.ChatErrorKindGeneric,
		})
		require.NoError(t, err)
		params.LastError = pqtype.NullRawMessage{RawMessage: encodedLastError, Valid: true}
	}
	_, err := db.UpdateChatStatus(ctx, params)
	require.NoError(t, err)
}

func setChatStatusWithError(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	status database.ChatStatus,
	chatErr codersdk.ChatError,
) {
	t.Helper()

	encoded, err := json.Marshal(chatErr)
	require.NoError(t, err)
	_, err = db.UpdateChatStatus(ctx, database.UpdateChatStatusParams{
		ID:        chatID,
		Status:    status,
		LastError: pqtype.NullRawMessage{RawMessage: encoded, Valid: true},
	})
	require.NoError(t, err)
}

// insertAssistantMessage inserts an assistant message with v1 content
// into a chat.
func insertAssistantMessage(
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	modelID uuid.UUID,
	text string,
) {
	t.Helper()

	parts := []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}
	data, err := json.Marshal(parts)
	require.NoError(t, err)

	_ = dbgen.ChatMessage(t, db, database.ChatMessage{
		ChatID:         chatID,
		CreatedBy:      uuid.NullUUID{},
		ModelConfigID:  uuid.NullUUID{UUID: modelID, Valid: true},
		Role:           database.ChatMessageRoleAssistant,
		Content:        pqtype.NullRawMessage{RawMessage: data, Valid: true},
		ContentVersion: chatprompt.ContentVersionV1,
	})
}

func insertLinkedChatFile(
	ctx context.Context,
	t *testing.T,
	db database.Store,
	chatID uuid.UUID,
	ownerID uuid.UUID,
	organizationID uuid.UUID,
	name string,
	mediaType string,
	data []byte,
) uuid.UUID {
	t.Helper()

	file, err := db.InsertChatFile(ctx, database.InsertChatFileParams{
		OwnerID:        ownerID,
		OrganizationID: organizationID,
		Name:           name,
		Mimetype:       mediaType,
		Data:           data,
	})
	require.NoError(t, err)

	rejected, err := db.LinkChatFiles(ctx, database.LinkChatFilesParams{
		ChatID:       chatID,
		MaxFileLinks: int32(codersdk.DefaultChatMaxAttachmentsPerChat),
		FileIds:      []uuid.UUID{file.ID},
	})
	require.NoError(t, err)
	require.Zero(t, rejected)

	return file.ID
}

func TestWaitAgentDoesNotRelaySubagentAttachments(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name        string
		computerUse bool
		fileName    string
		mimeType    string
		content     string
		report      string
	}{
		{
			name:        "ComputerUse",
			computerUse: true,
			fileName:    "screenshot.png",
			mimeType:    "image/png",
			content:     "fake-png",
			report:      "Shared the screenshot.",
		},
		{
			name:     "Regular",
			fileName: "notes.txt",
			mimeType: "text/plain",
			content:  "release notes",
			report:   "Shared the release notes.",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			env := newInternalTestEnv(t)
			workspace, _, agent := seedWorkspaceBinding(t, env.db, env.user.ID)

			var parent, child database.Chat
			if tc.computerUse {
				parent, child = createComputerUseParentChild(
					t, env.server, env.user, env.org, env.model, workspace, agent,
					"parent-relay", "child-relay",
				)
			} else {
				parent, child = createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
				require.NoError(t, WaitUntilIdleForTest(env.ctx, env.server))
			}

			insertedFile := insertLinkedChatFile(
				env.ctx, t, env.db, child.ID, env.user.ID, workspace.OrganizationID,
				tc.fileName, tc.mimeType, []byte(tc.content),
			)
			insertAssistantMessage(t, env.db, child.ID, env.model.ID, tc.report)
			setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusWaiting, "")

			resp, err := invokeWaitAgentTool(env.ctx, t, env.server, env.db, parent.ID, child.ID, 5)
			require.NoError(t, err)
			require.False(t, resp.IsError, "expected successful response, got: %s", resp.Content)

			var result map[string]any
			require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
			require.Equal(t, tc.report, result["report"])
			require.Equal(t, string(database.ChatStatusWaiting), result["status"])
			assert.NotContains(t, result, "attachment_count")
			assert.NotContains(t, result, "attachment_warning")

			attachments, err := chattool.AttachmentsFromMetadata(resp.Metadata)
			require.NoError(t, err)
			assert.Empty(t, attachments)

			parentFiles, err := env.db.GetChatFileMetadataByChatID(env.ctx, parent.ID)
			require.NoError(t, err)
			assert.Empty(t, parentFiles)

			childFiles, err := env.db.GetChatFileMetadataByChatID(env.ctx, child.ID)
			require.NoError(t, err)
			require.Len(t, childFiles, 1)
			assert.Equal(t, insertedFile, childFiles[0].ID)
			assert.Equal(t, tc.fileName, childFiles[0].Name)
			assert.Equal(t, tc.mimeType, childFiles[0].Mimetype)
		})
	}
}

func TestAwaitSubagentCompletion(t *testing.T) {
	t.Parallel()

	// Shared fixtures for subtests that use a real clock. Each
	// subtest creates its own parent+child chats (unique IDs)
	// so they don't collide. Mock-clock subtests need their own
	// DB and server so the wait loop's timers stay isolated.
	shared := newInternalTestEnv(t)

	type awaitResult struct {
		chat   database.Chat
		report string
		err    error
	}

	t.Run("NotDescendant", func(t *testing.T) {
		t.Parallel()
		ctx := chatdTestContext(t)

		parent, _ := createParentChildChats(ctx, t, shared.server, shared.user, shared.org, shared.model)
		unrelated := createInternalParentChat(ctx, t, shared.server, shared.db, shared.org.ID, shared.user.ID, shared.model.ID, "unrelated")

		_, _, err := shared.server.awaitSubagentCompletion(ctx, parent.ID, unrelated.ID, time.Second)
		require.ErrorIs(t, err, ErrSubagentNotDescendant)
	})

	t.Run("ImmediateCompletion", func(t *testing.T) {
		t.Parallel()

		cases := []struct {
			name      string
			status    database.ChatStatus
			lastError string
			message   string
			wantErr   string
		}{
			{name: "AlreadyWaiting", status: database.ChatStatusWaiting, message: "task complete"},
			{name: "AlreadyWaitingNoReport", status: database.ChatStatusWaiting},
			{name: "AlreadyError", status: database.ChatStatusError, lastError: "something broke", message: "partial work done", wantErr: "partial work done"},
			{name: "AlreadyErrorNoReport", status: database.ChatStatusError, lastError: "crash", wantErr: "agent reached error status"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := chatdTestContext(t)

				parent, child := createParentChildChats(ctx, t, shared.server, shared.user, shared.org, shared.model)
				require.NoError(t, WaitUntilIdleForTest(ctx, shared.server))
				setChatStatus(ctx, t, shared.db, child.ID, tc.status, tc.lastError)
				if tc.message != "" {
					insertAssistantMessage(t, shared.db, child.ID, shared.model.ID, tc.message)
				}

				gotChat, report, err := shared.server.awaitSubagentCompletion(ctx, parent.ID, child.ID, time.Second)
				if tc.wantErr != "" {
					require.Error(t, err)
					assert.Contains(t, err.Error(), tc.wantErr)
					return
				}
				require.NoError(t, err)
				assert.Equal(t, child.ID, gotChat.ID)
				assert.Equal(t, tc.status, gotChat.Status)
				assert.Equal(t, tc.message, report)
			})
		}
	})

	t.Run("NonTerminalNotDone", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name   string
			status database.ChatStatus
			msg    string
		}{
			{name: "Interrupting", status: database.ChatStatusInterrupting, msg: "partial progress"},
			{name: "Paused", status: database.ChatStatusPaused, msg: "partial result"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				ctx := chatdTestContext(t)

				_, child := createParentChildChats(ctx, t, shared.server, shared.user, shared.org, shared.model)
				require.NoError(t, WaitUntilIdleForTest(ctx, shared.server))
				insertAssistantMessage(t, shared.db, child.ID, shared.model.ID, tc.msg)
				setChatStatus(ctx, t, shared.db, child.ID, tc.status, "")

				_, _, done, err := shared.server.checkSubagentCompletion(ctx, child.ID)
				require.NoError(t, err)
				assert.False(t, done)
			})
		}
	})

	t.Run("CompletesViaPoll", func(t *testing.T) {
		t.Parallel()

		// Force subscription failure so awaitSubagentCompletion
		// falls back to the fast 200ms poll interval.
		db, _ := dbtestutil.NewDB(t)
		mClock := quartz.NewMock(t)
		ps := subscribeFailingPubsub{Pubsub: pubsub.NewInMemory()}
		server := newInternalTestServer(t, db, ps, withInternalTestServerClock(mClock))
		ctx := chatdTestContext(t)
		user, org, model := seedInternalChatDeps(t, db)

		parent, child := createParentChildChats(ctx, t, server, user, org, model)
		setChatStatus(ctx, t, db, parent.ID, database.ChatStatusRunning, "")
		setChatStatus(ctx, t, db, child.ID, database.ChatStatusRunning, "")

		// Set the trap BEFORE starting the goroutine so we
		// deterministically catch the ticker creation.
		tickTrap := mClock.Trap().NewTicker("chatd", "subagent_poll")

		resultCh := make(chan awaitResult, 1)
		go func() {
			chat, report, err := server.awaitSubagentCompletion(ctx, parent.ID, child.ID, 5*time.Second)
			resultCh <- awaitResult{chat, report, err}
		}()

		// Wait for the poll ticker to be created, confirming
		// the function passed its initial check and entered
		// the loop. Then release the call.
		tickTrap.MustWait(ctx).MustRelease(ctx)
		tickTrap.Close()

		// Now set the state and advance the clock to the next
		// tick so the poll detects the transition.
		setChatStatus(ctx, t, db, child.ID, database.ChatStatusWaiting, "")
		insertAssistantMessage(t, db, child.ID, model.ID, "poll result")
		mClock.Advance(subagentAwaitPollInterval).MustWait(ctx)

		result := testutil.RequireReceive(ctx, t, resultCh)
		require.NoError(t, result.err)
		assert.Equal(t, child.ID, result.chat.ID)
		assert.Equal(t, "poll result", result.report)
	})

	t.Run("CompletesViaPubsub", func(t *testing.T) {
		t.Parallel()

		mClock := quartz.NewMock(t)
		env := newInternalTestEnv(t, withInternalTestServerClock(mClock))
		parent, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)

		// signalWake from CreateChat may trigger immediate processing.
		// Wait for it to settle, then reset chats to the state we need.
		require.NoError(t, WaitUntilIdleForTest(env.ctx, env.server))
		setChatStatus(env.ctx, t, env.db, parent.ID, database.ChatStatusRunning, "")
		setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusRunning, "")

		// Trap the fallback poll ticker to know when the
		// function has entered the wait setup path. We still
		// need an explicit subscription handshake below because
		// the ticker can be created before SubscribeWithErr has
		// finished registering the listener.
		tickTrap := mClock.Trap().NewTicker("chatd", "subagent_poll")

		resultCh := make(chan awaitResult, 1)
		go func() {
			chat, report, err := env.server.awaitSubagentCompletion(env.ctx, parent.ID, child.ID, 5*time.Second)
			resultCh <- awaitResult{chat, report, err}
		}()

		// Wait for the ticker to be created so the waiter has
		// entered its setup path, then subscribe our own probe on
		// the same channel. Because MemoryPubsub publishes only to
		// listeners already present at Publish time, waiting for
		// our probe to receive a message proves the waiter's
		// subscription is also registered before we assert on the
		// wake-up behavior.
		tickTrap.MustWait(env.ctx).MustRelease(env.ctx)
		tickTrap.Close()

		probeCh := make(chan struct{}, 1)
		cancelProbe, err := env.ps.SubscribeWithErr(
			coderdpubsub.ChatStateUpdateChannel(child.ID),
			func(_ context.Context, _ []byte, _ error) {
				select {
				case probeCh <- struct{}{}:
				default:
				}
			},
		)
		require.NoError(t, err)
		defer cancelProbe()

		// Insert the message before transitioning to Waiting so any
		// notification observing the terminal status can also read the
		// committed report.
		insertAssistantMessage(t, env.db, child.ID, env.model.ID, "pubsub result")
		setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusWaiting, "")
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			chat, report, done, err := env.server.checkSubagentCompletion(env.ctx, child.ID)
			require.NoError(c, err)
			assert.True(c, done)
			assert.Equal(c, child.ID, chat.ID)
			assert.Equal(c, "pubsub result", report)
		}, testutil.WaitMedium, testutil.IntervalFast)
		require.NoError(t, env.ps.Publish(coderdpubsub.ChatStateUpdateChannel(child.ID), []byte("done")))
		testutil.RequireReceive(env.ctx, t, probeCh)

		result := testutil.RequireReceive(env.ctx, t, resultCh)
		require.NoError(t, result.err)
		assert.Equal(t, child.ID, result.chat.ID)
		assert.Equal(t, "pubsub result", result.report)
	})

	t.Run("Timeout", func(t *testing.T) {
		t.Parallel()

		for _, tc := range []struct {
			name    string
			timeout time.Duration
			want    time.Duration
		}{
			{name: "Explicit", timeout: time.Second, want: time.Second},
			{name: "ZeroUsesDefault", timeout: 0, want: 5 * time.Minute},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()

				mClock := quartz.NewMock(t)
				env := newInternalTestEnv(t, withInternalTestServerClock(mClock))
				parent, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)

				// Trap the timeout timer to know when the function
				// has entered its poll loop.
				timerTrap := mClock.Trap().NewTimer("chatd", "subagent_await")

				resultCh := make(chan error, 1)
				go func() {
					_, _, err := env.server.awaitSubagentCompletion(env.ctx, parent.ID, child.ID, tc.timeout)
					resultCh <- err
				}()

				call := timerTrap.MustWait(env.ctx)
				require.Equal(t, tc.want, call.Duration)
				call.MustRelease(env.ctx)
				timerTrap.Close()

				// Advance to the timeout. With pubsub, the fallback
				// poll ticks every 5s, and the mock clock cannot
				// advance past a tick in one step.
				for left := tc.want; left > 0; left -= subagentAwaitFallbackPoll {
					mClock.Advance(min(left, subagentAwaitFallbackPoll)).MustWait(env.ctx)
				}

				err := testutil.RequireReceive(env.ctx, t, resultCh)
				require.Error(t, err)
				assert.Contains(t, err.Error(), "timed out waiting for delegated subagent completion")
			})
		}
	})

	t.Run("ContextCanceled", func(t *testing.T) {
		t.Parallel()

		providerCalled := make(chan struct{}, 1)
		providerReleased := make(chan struct{})
		providerServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case providerCalled <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-providerReleased:
			}
		}))
		t.Cleanup(func() {
			close(providerReleased)
			providerServer.Close()
		})

		providerServerURL, err := url.Parse(providerServer.URL)
		require.NoError(t, err)
		factory := &aibridgeTestFactory{rt: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = providerServerURL.Scheme
			cloned.URL.Host = providerServerURL.Host
			cloned.Host = providerServerURL.Host
			return http.DefaultTransport.RoundTrip(cloned)
		})}
		env := newInternalTestEnv(
			t,
			withInternalTestServerWorker(),
			withInternalTestServerTransportFactory(factory),
		)
		provider := dbgen.ChatProvider(t, env.db, database.ChatProvider{
			Provider:    "openai",
			DisplayName: "OpenAI",
			BaseUrl:     providerServer.URL,
		})
		model := dbgen.ChatModelConfig(t, env.db, database.ChatModelConfig{
			Model:          "gpt-4o-mini",
			AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
			OrganizationID: env.org.ID,
		})

		parent, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, model)
		testutil.RequireReceive(env.ctx, t, providerCalled)

		// Use a short-lived context instead of goroutine + sleep.
		shortCtx, cancel := context.WithTimeout(env.ctx, testutil.IntervalMedium)
		defer cancel()

		_, _, err = env.server.awaitSubagentCompletion(shortCtx, parent.ID, child.ID, 5*time.Second)
		require.ErrorIs(t, shortCtx.Err(), context.DeadlineExceeded)
		require.True(t, database.IsQueryCanceledError(err))
	})
}

func TestUnbilledSubagentToolNamesMatchCatalog(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	parent, _ := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)

	tools, err := env.server.subagentTools(env.ctx, func() database.Chat { return parent }, parent.LastModelConfigID)
	require.NoError(t, err)
	catalog := make(map[string]bool)
	for _, tool := range tools {
		catalog[tool.Info().Name] = true
	}
	require.Equal(t, catalog, unbilledSubagentToolNames)
}

func TestWaitAgentToolSchema(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	parent, _ := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)

	tools, err := env.server.subagentTools(env.ctx, func() database.Chat { return parent }, parent.LastModelConfigID)
	require.NoError(t, err)
	tool := findToolByName(tools, "wait_agent")
	require.NotNil(t, tool)

	timeoutSeconds, ok := tool.Info().Parameters["timeout_seconds"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "integer", timeoutSeconds["type"])
	assert.Equal(t, "Defaults to 5 minutes.", timeoutSeconds["description"])
	assert.Contains(t, tool.Info().Description, "A timeout with status paused means the child's owner is editing")
}

func TestSubagentLastError(t *testing.T) {
	t.Parallel()

	rawJSON := func(s string) pqtype.NullRawMessage {
		return pqtype.NullRawMessage{RawMessage: json.RawMessage(s), Valid: true}
	}

	cases := []struct {
		name        string
		raw         pqtype.NullRawMessage
		want        string
		wantDecoded bool
	}{
		{name: "Invalid", raw: pqtype.NullRawMessage{}, want: ""},
		// Unrecognized payloads must not leak raw stored bytes into
		// model context; the caller falls back to its status reason.
		{name: "NotChatError", raw: rawJSON(`"oops"`), want: ""},
		{name: "EmptyObject", raw: rawJSON(`{}`), want: ""},
		{
			name:        "MessageOnly",
			raw:         rawJSON(`{"message":"provider overloaded"}`),
			want:        "provider overloaded",
			wantDecoded: true,
		},
		{
			name:        "DetailReplacesGenericMessage",
			raw:         rawJSON(`{"message":"The chat request failed unexpectedly.","detail":"reasoning model ` + "`max`" + ` not supported"}`),
			want:        "reasoning model `max` not supported",
			wantDecoded: true,
		},
		{
			name:        "DetailOnly",
			raw:         rawJSON(`{"detail":"reasoning model ` + "`max`" + ` not supported"}`),
			want:        "reasoning model `max` not supported",
			wantDecoded: true,
		},
		{
			name:        "DetailAppendedToMeaningfulMessage",
			raw:         rawJSON(`{"kind":"config","message":"Vercel AI Gateway rejected the model configuration.","detail":"unknown model slug"}`),
			want:        "Vercel AI Gateway rejected the model configuration. (unknown model slug)",
			wantDecoded: true,
		},
		// Detail passes through exactly as the chat UI renders it,
		// including auth details, provider request IDs, and long
		// opaque diagnostic tokens.
		{
			name:        "AuthKindDetailPreserved",
			raw:         rawJSON(`{"kind":"auth","message":"Authentication with Anthropic failed.","detail":"401 invalid x-api-key"}`),
			want:        "Authentication with Anthropic failed. (401 invalid x-api-key)",
			wantDecoded: true,
		},
		{
			name:        "RequestIDPreserved",
			raw:         rawJSON(`{"kind":"generic","message":"The chat request failed unexpectedly.","detail":"upstream error (request id req_0a1b2c3d4e5f6a7b8c9d)"}`),
			want:        "upstream error (request id req_0a1b2c3d4e5f6a7b8c9d)",
			wantDecoded: true,
		},
		{
			name:        "ModelSlugPreserved",
			raw:         rawJSON(`{"kind":"generic","message":"The chat request failed unexpectedly.","detail":"model claude-haiku-4-5-20251001 is not available"}`),
			want:        "model claude-haiku-4-5-20251001 is not available",
			wantDecoded: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			decoded, message := subagentLastError(tc.raw)
			require.Equal(t, tc.want, message)
			require.Equal(t, tc.wantDecoded, decoded != nil)
		})
	}
}

func TestAwaitSubagent(t *testing.T) {
	t.Parallel()

	t.Run("Timeout", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t)
		env := newInternalTestEnv(t, withInternalTestServerClock(clock))
		parent, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
		require.NoError(t, WaitUntilIdleForTest(env.ctx, env.server))
		setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusRunning, "")

		resultCh := make(chan subagentAwaitOutcome, 1)
		errorCh := make(chan error, 1)
		go func() {
			outcome, err := env.server.awaitSubagent(env.ctx, parent, child.ID, time.Second)
			resultCh <- outcome
			errorCh <- err
		}()

		trap := clock.Trap().NewTimer("chatd", "subagent_await")
		trap.MustWait(env.ctx).MustRelease(env.ctx)
		trap.Close()
		clock.Advance(time.Second).MustWait(env.ctx)

		require.NoError(t, testutil.RequireReceive(env.ctx, t, errorCh))
		result := waitAgentResult(testutil.RequireReceive(env.ctx, t, resultCh))
		require.True(t, result.TimedOut)
		require.Equal(t, child.ID.String(), result.ChatID)
		require.Equal(t, string(database.ChatStatusRunning), result.Status)
		require.Equal(t, subagentTypeGeneral, result.Type)
	})

	t.Run("TimeoutGapError", func(t *testing.T) {
		t.Parallel()
		clock := quartz.NewMock(t)
		env := newInternalTestEnv(t, withInternalTestServerClock(clock))
		parent, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
		require.NoError(t, WaitUntilIdleForTest(env.ctx, env.server))
		setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusRunning, "")

		errorCh := make(chan error, 1)
		go func() {
			_, err := env.server.awaitSubagent(env.ctx, parent, child.ID, time.Second)
			errorCh <- err
		}()

		trap := clock.Trap().NewTimer("chatd", "subagent_await")
		trap.MustWait(env.ctx).MustRelease(env.ctx)
		trap.Close()
		setChatStatusWithError(env.ctx, t, env.db, child.ID, database.ChatStatusError, codersdk.ChatError{
			Message: subagentGenericErrorMessage, Detail: "reasoning model max not supported",
			Kind: codersdk.ChatErrorKindGeneric, Retryable: true,
		})
		insertAssistantMessage(t, env.db, child.ID, env.model.ID, "partial progress")
		clock.Advance(time.Second).MustWait(env.ctx)

		var statusErr *subagentStatusError
		require.ErrorAs(t, testutil.RequireReceive(env.ctx, t, errorCh), &statusErr)
		result := subagentAwaitStatusErrorResult(statusErr)
		require.False(t, result.TimedOut)
		require.Equal(t, string(database.ChatStatusError), result.Status)
		require.Equal(t, "reasoning model max not supported", result.LastError)
		require.Equal(t, "reasoning model max not supported", result.LastErrorDetail)
		require.NotNil(t, result.LastErrorRetryable)
		require.True(t, *result.LastErrorRetryable)
		require.NotNil(t, result.Report)
		require.Equal(t, "partial progress", *result.Report)
	})

	cases := []struct {
		name            string
		chatError       *codersdk.ChatError
		statusReason    string
		wantLastError   string
		wantDetail      string
		wantKind        string
		wantRetryable   *bool
		unrecognizedRaw bool
	}{
		{name: "StatusReason", statusReason: "provider overloaded", wantLastError: "provider overloaded", wantKind: string(codersdk.ChatErrorKindGeneric), wantRetryable: ptr.Ref(false)},
		{name: "Detail", chatError: &codersdk.ChatError{Message: subagentGenericErrorMessage, Detail: "reasoning model max not supported", Kind: codersdk.ChatErrorKindGeneric, Retryable: true}, wantLastError: "reasoning model max not supported", wantDetail: "reasoning model max not supported", wantKind: string(codersdk.ChatErrorKindGeneric), wantRetryable: ptr.Ref(true)},
		{name: "Unrecognized", unrecognizedRaw: true, wantLastError: "agent reached error status"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			env := newInternalTestEnv(t)
			parent, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
			require.NoError(t, WaitUntilIdleForTest(env.ctx, env.server))
			switch {
			case tc.chatError != nil:
				setChatStatusWithError(env.ctx, t, env.db, child.ID, database.ChatStatusError, *tc.chatError)
			case tc.unrecognizedRaw:
				_, err := env.db.UpdateChatStatus(env.ctx, database.UpdateChatStatusParams{ID: child.ID, Status: database.ChatStatusError, LastError: pqtype.NullRawMessage{RawMessage: json.RawMessage("\"oops\""), Valid: true}})
				require.NoError(t, err)
			default:
				setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusError, tc.statusReason)
			}
			if !tc.unrecognizedRaw {
				insertAssistantMessage(t, env.db, child.ID, env.model.ID, "partial progress")
			}

			payload := requireToolResponseMap(t, runSubagentTool(env.ctx, t, env.server, parent, parent.LastModelConfigID, "wait_agent", waitAgentArgs{ChatID: child.ID.String()}), false)
			require.Equal(t, tc.wantLastError, payload["last_error"])
			require.NotContains(t, payload, "timed_out")

			_, err := env.server.awaitSubagent(env.ctx, parent, child.ID, defaultSubagentWaitTimeout)
			var statusErr *subagentStatusError
			require.ErrorAs(t, err, &statusErr)
			result := subagentAwaitStatusErrorResult(statusErr)
			require.Equal(t, child.ID.String(), result.ChatID)
			require.Equal(t, string(database.ChatStatusError), result.Status)
			require.Equal(t, tc.wantLastError, result.LastError)
			require.Equal(t, tc.wantDetail, result.LastErrorDetail)
			require.Equal(t, tc.wantKind, result.LastErrorKind)
			require.Equal(t, tc.wantRetryable, result.LastErrorRetryable)
			require.NotNil(t, result.Report)
			if tc.unrecognizedRaw {
				require.Empty(t, *result.Report)
			} else {
				require.Equal(t, "partial progress", *result.Report)
			}
		})
	}
}

func TestSendAndInterruptSubagent(t *testing.T) {
	t.Parallel()
	env := newInternalTestEnv(t)
	parent, child := createParentChildChats(env.ctx, t, env.server, env.user, env.org, env.model)
	require.NoError(t, WaitUntilIdleForTest(env.ctx, env.server))

	_, err := env.server.sendSubagentMessage(env.ctx, parent.ID, child.ID, "  ")
	require.ErrorContains(t, err, "message is required")

	setChatStatus(env.ctx, t, env.db, child.ID, database.ChatStatusWaiting, "")
	chat, interrupted, err := env.server.interruptSubagent(env.ctx, parent.ID, child.ID)
	require.NoError(t, err)
	require.False(t, interrupted)
	require.Equal(t, database.ChatStatusWaiting, chat.Status)
}

func TestListAgents(t *testing.T) {
	t.Parallel()
	env := newInternalTestEnv(t)
	parent := env.createChat("list-agents")

	list := func(chat database.Chat, args listAgentsArgs) subagentListResult {
		t.Helper()
		resp := runSubagentTool(env.ctx, t, env.server, chat, chat.LastModelConfigID, "list_agents", args)
		require.False(t, resp.IsError, resp.Content)
		var result subagentListResult
		require.NoError(t, json.Unmarshal([]byte(resp.Content), &result))
		return result
	}
	empty := list(parent, listAgentsArgs{})
	require.Zero(t, empty.Total)
	require.NotNil(t, empty.Agents)
	require.Empty(t, empty.Agents)

	children := make([]database.Chat, 0, 4)
	for i, mode := range []database.NullChatMode{{}, {ChatMode: database.ChatModeExplore, Valid: true}, {}, {}} {
		child := env.createChat(fmt.Sprintf("child-%d", i), func(o *CreateOptions) {
			o.ParentChatID = uuid.NullUUID{UUID: parent.ID, Valid: true}
			o.RootChatID = uuid.NullUUID{UUID: parent.ID, Valid: true}
			o.ChatMode = mode
		})
		children = append(children, child)
	}
	require.NoError(t, WaitUntilIdleForTest(env.ctx, env.server))
	_, err := env.db.ArchiveChatByID(env.ctx, children[3].ID)
	require.NoError(t, err)
	// Touching the oldest child last makes it the most recently updated.
	setChatStatus(env.ctx, t, env.db, children[0].ID, database.ChatStatusWaiting, "")

	result := list(parent, listAgentsArgs{})
	require.Equal(t, 3, result.Total)
	require.Equal(t, 3, result.Returned)
	require.False(t, result.HasMore)
	require.Equal(t, children[0].ID.String(), result.Agents[0].ChatID)
	typesByID := make(map[string]string, len(result.Agents))
	for _, agent := range result.Agents {
		require.NotEmpty(t, agent.CreatedAt)
		require.NotEmpty(t, agent.UpdatedAt)
		typesByID[agent.ChatID] = agent.Type
	}
	require.NotContains(t, typesByID, children[3].ID.String())
	require.Equal(t, subagentTypeExplore, typesByID[children[1].ID.String()])

	limit, offset := 2, 2
	first := list(parent, listAgentsArgs{Limit: &limit})
	require.Len(t, first.Agents, 2)
	require.True(t, first.HasMore)
	second := list(parent, listAgentsArgs{Limit: &limit, Offset: &offset})
	require.Len(t, second.Agents, 1)
	require.False(t, second.HasMore)
	require.Equal(t, 3, second.Total)
	require.Equal(t, 1, second.Returned)
	require.NotContains(t, []string{first.Agents[0].ChatID, first.Agents[1].ChatID}, second.Agents[0].ChatID)
	zero := 0
	clamped := list(parent, listAgentsArgs{Limit: &zero})
	require.Len(t, clamped.Agents, 1)

	resp := runSubagentTool(env.ctx, t, env.server, children[0], children[0].LastModelConfigID, "list_agents", listAgentsArgs{})
	require.True(t, resp.IsError)
	require.Contains(t, resp.Content, "only available on root chats")
}

// The model reads these payloads, so their exact text is the contract.
func TestSubagentToolOutputsJSON(t *testing.T) {
	t.Parallel()

	createdAt := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	chat := database.Chat{
		ID:        uuid.MustParse("11111111-1111-1111-1111-111111111111"),
		Title:     "child",
		Status:    database.ChatStatusError,
		Mode:      database.NullChatMode{ChatMode: database.ChatModeExplore, Valid: true},
		CreatedAt: createdAt,
		UpdatedAt: createdAt.Add(time.Minute),
		LastError: pqtype.NullRawMessage{
			RawMessage: json.RawMessage(`{"message":"` + subagentGenericErrorMessage + `","detail":"bad model","retryable":true}`),
			Valid:      true,
		},
	}
	const id = `"chat_id":"11111111-1111-1111-1111-111111111111"`
	waiting, running := chat, chat
	waiting.Status, running.Status = database.ChatStatusWaiting, database.ChatStatusRunning
	for _, tc := range []struct {
		name   string
		output any
		want   string
	}{
		{"Spawn", subagentChatResult(chat), `{` + id + `,"status":"error","title":"child","type":"explore"}`},
		{"Action", subagentActionResult(chat, true), `{` + id + `,"interrupted":true,"status":"error","title":"child","type":"explore"}`},
		{"List", subagentListResult{
			Agents:   []subagentListEntry{{ChatID: chat.ID.String(), CreatedAt: "c", Status: "s", Title: "t", Type: "y", UpdatedAt: "u"}},
			HasMore:  true,
			Offset:   1,
			Returned: 1,
			Total:    3,
		}, `{"agents":[{` + id + `,"created_at":"c","status":"s","title":"t","type":"y","updated_at":"u"}],"has_more":true,"offset":1,"returned":1,"total":3}`},
		{"EmptyList", subagentListResult{Agents: []subagentListEntry{}}, `{"agents":[],"has_more":false,"offset":0,"returned":0,"total":0}`},
		{
			"WaitSuccess",
			waitAgentResult(subagentAwaitOutcome{chat: waiting, report: "done", recording: recordingResult{recordingFileID: "r", thumbnailFileID: "th"}}),
			`{` + id + `,"recording_file_id":"r","report":"done","status":"waiting","thumbnail_file_id":"th","title":"child","type":"explore"}`,
		},
		{
			"WaitTimeout",
			waitAgentResult(subagentAwaitOutcome{chat: running, timedOut: true}),
			`{` + id + `,"status":"running","timed_out":true,"title":"child","type":"explore"}`,
		},
		{
			"WaitError",
			subagentAwaitStatusErrorResult(&subagentStatusError{chat: chat, report: "partial", reason: "partial"}),
			`{` + id + `,"last_error":"bad model","last_error_detail":"bad model","last_error_kind":"generic","last_error_retryable":true,"report":"partial","status":"error","title":"child","type":"explore"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, toolJSONResponse(tc.output).Content)
		})
	}
}

func TestEnabledChatModelConfigsForOrganization(t *testing.T) {
	t.Parallel()

	db, _ := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitShort)

	defaultOrg, err := db.GetDefaultOrganization(ctx)
	require.NoError(t, err)
	localOrg := dbgen.Organization(t, db, database.Organization{})
	thirdOrg := dbgen.Organization(t, db, database.Organization{})
	provider := dbgen.AIProviderWithOptionalKey(t, db, database.AIProvider{
		Type: database.AIProviderTypeOpenai,
	}, "test-key")
	defaultOrgConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: defaultOrg.ID,
		IsDefault:      true,
	})
	localDefault := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: localOrg.ID,
		IsDefault:      true,
	})
	localConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: localOrg.ID,
	})
	thirdConfig := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
		AIProviderID:   uuid.NullUUID{UUID: provider.ID, Valid: true},
		OrganizationID: thirdOrg.ID,
	})

	rows, err := enabledChatModelConfigsForOrganization(ctx, db, localOrg.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		require.Equal(t, localOrg.ID, row.ChatModelConfig.OrganizationID)
		ids = append(ids, row.ChatModelConfig.ID)
	}
	require.ElementsMatch(t, []uuid.UUID{localDefault.ID, localConfig.ID}, ids)
	require.NotContains(t, ids, defaultOrgConfig.ID)
	require.NotContains(t, ids, thirdConfig.ID)

	emptyOrg := dbgen.Organization(t, db, database.Organization{})
	rows, err = enabledChatModelConfigsForOrganization(ctx, db, emptyOrg.ID)
	require.NoError(t, err)
	require.Empty(t, rows)
}
