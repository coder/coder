package chatd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"cdr.dev/slog/v3"
	"cdr.dev/slog/v3/sloggers/slogtest"
	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

func mustMarshalContextBody(t *testing.T, msg proto.Message) json.RawMessage {
	t.Helper()
	raw, err := protojson.Marshal(msg)
	require.NoError(t, err)
	return raw
}

func instructionResource(t *testing.T, source, content string, status database.WorkspaceAgentContextResourceStatus) database.ChatContextResource {
	t.Helper()
	return database.ChatContextResource{
		Source:   source,
		BodyKind: database.WorkspaceAgentContextBodyKindInstructionFile,
		Body:     mustMarshalContextBody(t, &agentproto.InstructionFileBody{Content: []byte(content)}),
		Status:   status,
	}
}

func skillResource(t *testing.T, source, name, description string, status database.WorkspaceAgentContextResourceStatus) database.ChatContextResource {
	t.Helper()
	return database.ChatContextResource{
		Source:   source,
		BodyKind: database.WorkspaceAgentContextBodyKindSkill,
		Body: mustMarshalContextBody(t, &agentproto.SkillMetaBody{
			Meta:        []byte("# " + name),
			Name:        name,
			Description: description,
		}),
		Status: status,
	}
}

func mcpServerResource(t *testing.T, source string, body *agentproto.MCPServerBody, status database.WorkspaceAgentContextResourceStatus) database.ChatContextResource {
	t.Helper()
	return database.ChatContextResource{
		Source:   source,
		BodyKind: database.WorkspaceAgentContextBodyKindMcpServer,
		Body:     mustMarshalContextBody(t, body),
		Status:   status,
	}
}

func mustStruct(t *testing.T, m map[string]any) *structpb.Struct {
	t.Helper()
	s, err := structpb.NewStruct(m)
	require.NoError(t, err)
	return s
}

func newPinServer(t *testing.T, db database.Store) *Server {
	t.Helper()
	return &Server{
		db:     db,
		logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug),
	}
}

func newMockPinServer(t *testing.T, chatID uuid.UUID, resources []database.ChatContextResource, listErr error) *Server {
	t.Helper()
	db := dbmock.NewMockStore(gomock.NewController(t))
	db.EXPECT().ListChatContextResourcesByChatID(gomock.Any(), chatID).Return(resources, listErr)
	return newPinServer(t, db)
}

func TestContextResourcesToPrompt(t *testing.T) {
	t.Parallel()
	const okStatus = database.WorkspaceAgentContextResourceStatusOk

	t.Run("InstructionFilesBuildWorkspaceContext", func(t *testing.T) {
		t.Parallel()
		instruction, skills, _ := contextResourcesToPrompt([]database.ChatContextResource{
			instructionResource(t, "/home/coder/AGENTS.md", "be helpful", okStatus),
		}, "linux", "/home/coder")
		require.Empty(t, skills)
		requireContainsAll(t, instruction,
			"<workspace-context>",
			"Operating System: linux",
			"Working Directory: /home/coder",
			"Source: /home/coder/AGENTS.md",
			"be helpful",
			"</workspace-context>",
		)
	})

	t.Run("SkillsBuildMeta", func(t *testing.T) {
		t.Parallel()
		instruction, skills, _ := contextResourcesToPrompt([]database.ChatContextResource{
			skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy the app", okStatus),
		}, "linux", "/home/coder")
		// Skill-only pins emit no instruction header.
		require.Empty(t, instruction)
		require.Len(t, skills, 1)
		require.Equal(t, "deploy", skills[0].Name)
		require.Equal(t, "Deploy the app", skills[0].Description)
		require.Equal(t, "/home/coder/.coder/skills/deploy", skills[0].Dir)
		// Meta carries the pushed SKILL.md so read_skill serves the body
		// from the pin without dialing the workspace.
		require.Equal(t, []byte("# deploy"), skills[0].Meta)
	})

	// Empty-output edge cases: non-OK statuses, non-prompt body kinds, empty
	// skill name (defensive boundary on agent marshaling), whitespace-only
	// instruction content (sanitizes to empty), and empty input all contribute
	// nothing and are not counted as malformed.
	emptyCases := []struct {
		name      string
		resources []database.ChatContextResource
	}{
		{
			name: "SkipsNonOKStatus",
			resources: []database.ChatContextResource{
				instructionResource(t, "/home/coder/AGENTS.md", "be helpful", database.WorkspaceAgentContextResourceStatusInvalid),
				skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy the app", database.WorkspaceAgentContextResourceStatusOversize),
			},
		},
		{
			name: "SkipsUnknownBodyKinds",
			resources: []database.ChatContextResource{
				{
					Source:   ".mcp.json",
					BodyKind: database.WorkspaceAgentContextBodyKindMcpConfig,
					Body:     mustMarshalContextBody(t, &agentproto.MCPConfigBody{}),
					Status:   okStatus,
				},
				mcpServerResource(t, "playwright", &agentproto.MCPServerBody{ServerName: "playwright"}, okStatus),
			},
		},
		{
			name: "SkipsEmptyNameSkill",
			resources: []database.ChatContextResource{
				skillResource(t, "/home/coder/.coder/skills/nameless", "", "no name", okStatus),
			},
		},
		{
			name: "SkipsEmptyInstructionContent",
			resources: []database.ChatContextResource{
				instructionResource(t, "/home/coder/AGENTS.md", "  \n\t  ", okStatus),
			},
		},
		{
			name: "EmptyInput",
		},
	}
	for _, tc := range emptyCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			instruction, skills, malformed := contextResourcesToPrompt(tc.resources, "linux", "/home/coder")
			require.Empty(t, instruction)
			require.Empty(t, skills)
			require.Zero(t, malformed)
		})
	}

	t.Run("SkipsMalformedBody", func(t *testing.T) {
		t.Parallel()
		instruction, skills, malformed := contextResourcesToPrompt([]database.ChatContextResource{
			{
				Source:   "/home/coder/AGENTS.md",
				BodyKind: database.WorkspaceAgentContextBodyKindInstructionFile,
				Body:     json.RawMessage(`{not valid json`),
				Status:   okStatus,
			},
			instructionResource(t, "/home/coder/CLAUDE.md", "good content", okStatus),
		}, "linux", "/home/coder")
		require.Empty(t, skills)
		require.Equal(t, 1, malformed)
		require.NotContains(t, instruction, "/home/coder/AGENTS.md")
		requireContainsAll(t, instruction, "Source: /home/coder/CLAUDE.md", "good content")
	})

	t.Run("SkipsMalformedSkillBody", func(t *testing.T) {
		t.Parallel()
		instruction, skills, malformed := contextResourcesToPrompt([]database.ChatContextResource{
			{
				Source:   "/home/coder/.coder/skills/broken",
				BodyKind: database.WorkspaceAgentContextBodyKindSkill,
				Body:     json.RawMessage(`{not valid json`),
				Status:   okStatus,
			},
			skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy the app", okStatus),
		}, "linux", "/home/coder")
		require.Empty(t, instruction)
		require.Equal(t, 1, malformed)
		require.Len(t, skills, 1)
		require.Equal(t, "deploy", skills[0].Name)
	})

	t.Run("OmitsOSDirWhenAgentUnresolved", func(t *testing.T) {
		t.Parallel()
		instruction, _, _ := contextResourcesToPrompt([]database.ChatContextResource{
			instructionResource(t, "/home/coder/AGENTS.md", "be helpful", okStatus),
		}, "", "")
		requireContainsAll(t, instruction, "<workspace-context>", "Source: /home/coder/AGENTS.md", "be helpful")
		requireNotContainsAny(t, instruction, "Operating System:", "Working Directory:")
	})
}

// TestPinnedWorkspaceContextFromHydratedPin exercises the resolver end to end
// against a real Postgres pin: an agent's pushed context is hydrated into a
// chat's chat_context_resources, then pinnedWorkspaceContext reads that copy.
func TestPinnedWorkspaceContextFromHydratedPin(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	ws, _, agent := seedWorkspaceBinding(t, env.db, env.user.ID)
	agent.OperatingSystem = "linux"
	agent.Directory = "/home/coder/ws"

	hash := []byte{0x01, 0x02, 0x03}
	seedAgentContext(env.ctx, t, env.db, agent.ID, "/home/coder/ws/AGENTS.md", hash,
		database.WorkspaceAgentContextBodyKindInstructionFile,
		mustMarshalContextBody(t, &agentproto.InstructionFileBody{Content: []byte("follow the rules")}))
	seedAgentContext(env.ctx, t, env.db, agent.ID, "/home/coder/ws/.coder/skills/deploy", hash,
		database.WorkspaceAgentContextBodyKindSkill,
		mustMarshalContextBody(t, &agentproto.SkillMetaBody{
			Meta:        []byte("# deploy"),
			Name:        "deploy",
			Description: "Deploy the app",
		}))

	newBoundChat := func() database.Chat {
		return dbgen.Chat(t, env.db, database.Chat{
			OwnerID:           env.user.ID,
			OrganizationID:    env.org.ID,
			LastModelConfigID: env.model.ID,
			WorkspaceID:       uuid.NullUUID{UUID: ws.ID, Valid: true},
			AgentID:           uuid.NullUUID{UUID: agent.ID, Valid: true},
			Status:            database.ChatStatusWaiting,
		})
	}

	chat := newBoundChat()
	_, err := env.db.HydrateAgentChatsContext(env.ctx, database.HydrateAgentChatsContextParams{
		AgentID:       agent.ID,
		AggregateHash: hash,
	})
	require.NoError(t, err)
	rows, err := env.db.ListChatContextResourcesByChatID(env.ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, rows, 2, "the pin holds the agent's instruction file and skill")

	server := newPinServer(t, env.db)
	instruction, skills, err := server.pinnedWorkspaceContext(env.ctx, chat, agent)
	require.NoError(t, err)
	requireContainsAll(t, instruction,
		"Operating System: linux",
		"Working Directory: /home/coder/ws",
		"Source: /home/coder/ws/AGENTS.md",
		"follow the rules",
	)
	require.Len(t, skills, 1)
	require.Equal(t, "deploy", skills[0].Name)
	require.Equal(t, "Deploy the app", skills[0].Description)
	require.Equal(t, "/home/coder/ws/.coder/skills/deploy", skills[0].Dir)

	// A chat created after hydration keeps a NULL pinned hash and no pinned
	// rows, so the pin yields no instruction or skills.
	emptyInstruction, emptySkills, err := server.pinnedWorkspaceContext(env.ctx, newBoundChat(), agent)
	require.NoError(t, err)
	require.Empty(t, emptyInstruction)
	require.Empty(t, emptySkills)
}

// TestResolveTurnWorkspaceContext covers the dispatch that buildTurnEnvironment
// wires up (and its delegate pinnedWorkspaceContext): the pinned copy when the
// chat has pinned rows (with or without a resolved agent), nothing for a
// non-workspace chat or a chat without pinned rows, and error propagation.
func TestResolveTurnWorkspaceContext(t *testing.T) {
	t.Parallel()
	const okStatus = database.WorkspaceAgentContextResourceStatusOk

	workspaceChat := func() database.Chat {
		return database.Chat{ID: uuid.New(), WorkspaceID: uuid.NullUUID{UUID: uuid.New(), Valid: true}}
	}

	t.Run("NonWorkspaceChatYieldsNothing", func(t *testing.T) {
		t.Parallel()
		server := newPinServer(t, dbmock.NewMockStore(gomock.NewController(t)))
		instruction, skills, err := server.resolveTurnWorkspaceContext(context.Background(), database.Chat{ID: uuid.New()}, database.WorkspaceAgent{})
		require.NoError(t, err)
		require.Empty(t, instruction)
		require.Empty(t, skills)
	})

	t.Run("PinnedPathWins", func(t *testing.T) {
		t.Parallel()
		chat := workspaceChat()
		server := newMockPinServer(t, chat.ID, []database.ChatContextResource{
			instructionResource(t, "/home/coder/AGENTS.md", "pinned content", okStatus),
			skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy the app", okStatus),
		}, nil)
		agent := database.WorkspaceAgent{OperatingSystem: "linux", ExpandedDirectory: "/home/coder"}
		instruction, skills, err := server.resolveTurnWorkspaceContext(context.Background(), chat, agent)
		require.NoError(t, err)
		requireContainsAll(t, instruction,
			"Operating System: linux",
			"Working Directory: /home/coder",
			"Source: /home/coder/AGENTS.md",
			"pinned content",
		)
		require.Len(t, skills, 1)
		require.Equal(t, "deploy", skills[0].Name)
	})

	t.Run("RowsPresentUnresolvedAgent", func(t *testing.T) {
		t.Parallel()
		chat := workspaceChat()
		server := newMockPinServer(t, chat.ID, []database.ChatContextResource{
			instructionResource(t, "/home/coder/AGENTS.md", "be helpful", okStatus),
		}, nil)
		// Zero-value agent: the pin still resolves, just without the
		// OS/directory header.
		instruction, _, err := server.resolveTurnWorkspaceContext(context.Background(), chat, database.WorkspaceAgent{})
		require.NoError(t, err)
		require.Contains(t, instruction, "Source: /home/coder/AGENTS.md")
		require.NotContains(t, instruction, "Operating System:")
	})

	t.Run("NoPinYieldsNothing", func(t *testing.T) {
		t.Parallel()
		chat := workspaceChat()
		// No pinned rows: the turn carries no context.
		server := newMockPinServer(t, chat.ID, []database.ChatContextResource{}, nil)
		instruction, skills, err := server.resolveTurnWorkspaceContext(context.Background(), chat, database.WorkspaceAgent{})
		require.NoError(t, err)
		require.Empty(t, instruction)
		require.Empty(t, skills)
	})

	t.Run("PropagatesPinReadError", func(t *testing.T) {
		t.Parallel()
		chat := workspaceChat()
		server := newMockPinServer(t, chat.ID, nil, xerrors.New("boom"))
		_, _, err := server.resolveTurnWorkspaceContext(context.Background(), chat, database.WorkspaceAgent{})
		require.Error(t, err)
	})
}

func TestPinnedContextResources(t *testing.T) {
	t.Parallel()
	const okStatus = database.WorkspaceAgentContextResourceStatusOk

	t.Run("InstructionAndSkillMetadata", func(t *testing.T) {
		t.Parallel()
		resources := []database.ChatContextResource{
			instructionResource(t, "/home/coder/AGENTS.md", "be helpful", okStatus),
			skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy the app", okStatus),
		}
		// instructionResource/skillResource leave SizeBytes zero; set one to
		// confirm it is carried through.
		resources[0].SizeBytes = 10

		require.Equal(t, []codersdk.ChatContextResource{
			{
				Source:    "/home/coder/AGENTS.md",
				Kind:      codersdk.ChatContextResourceKindInstructionFile,
				SizeBytes: 10,
				Status:    codersdk.ChatContextResourceStatusOK,
			},
			{
				Source:           "/home/coder/.coder/skills/deploy",
				Kind:             codersdk.ChatContextResourceKindSkill,
				Status:           codersdk.ChatContextResourceStatusOK,
				SkillName:        "deploy",
				SkillDescription: "Deploy the app",
			},
		}, pinnedContextResources(resources))
	})

	t.Run("SkipsOKButEmpty", func(t *testing.T) {
		t.Parallel()
		resources := []database.ChatContextResource{
			// OK instruction file with empty content.
			instructionResource(t, "/b/AGENTS.md", "", okStatus),
			// OK skill with no name.
			skillResource(t, "/c/skills/x", "", "no name", okStatus),
		}
		require.Empty(t, pinnedContextResources(resources))
	})

	t.Run("IncludesNonOKWithError", func(t *testing.T) {
		t.Parallel()
		oversize := instructionResource(t, "/a/AGENTS.md", "ignored", database.WorkspaceAgentContextResourceStatusOversize)
		oversize.SizeBytes = 999
		oversize.Error = "file size exceeds cap"
		invalidSkill := skillResource(t, "/c/skills/moo", "", "", database.WorkspaceAgentContextResourceStatusInvalid)
		invalidSkill.Error = `front-matter name "x" does not match directory "moo"`

		require.Equal(t, []codersdk.ChatContextResource{
			{
				Source:    "/a/AGENTS.md",
				Kind:      codersdk.ChatContextResourceKindInstructionFile,
				SizeBytes: 999,
				Status:    codersdk.ChatContextResourceStatusOversize,
				Error:     "file size exceeds cap",
			},
			{
				Source: "/c/skills/moo",
				Kind:   codersdk.ChatContextResourceKindSkill,
				Status: codersdk.ChatContextResourceStatusInvalid,
				Error:  `front-matter name "x" does not match directory "moo"`,
			},
		}, pinnedContextResources([]database.ChatContextResource{oversize, invalidSkill}))
	})

	t.Run("IncludesMCPConfigAndServer", func(t *testing.T) {
		t.Parallel()
		srv := mcpServerResource(t, "github", &agentproto.MCPServerBody{
			ServerName: "github",
			// Tool names carry the "<server>__" prefix the agent adds.
			Tools: []*agentproto.MCPTool{
				{Name: "github__create", Description: "Create an issue"},
				{Name: "github__search", Description: "Search code"},
			},
		}, okStatus)
		srv.SizeBytes = 12
		resources := []database.ChatContextResource{
			{
				Source:    "/home/coder/.mcp.json",
				BodyKind:  database.WorkspaceAgentContextBodyKindMcpConfig,
				Status:    okStatus,
				SizeBytes: 670,
			},
			srv,
		}
		require.Equal(t, []codersdk.ChatContextResource{
			{
				Source:    "/home/coder/.mcp.json",
				Kind:      codersdk.ChatContextResourceKindMCPConfig,
				SizeBytes: 670,
				Status:    codersdk.ChatContextResourceStatusOK,
			},
			{
				Source:    "github",
				Kind:      codersdk.ChatContextResourceKindMCPServer,
				SizeBytes: 12,
				Status:    codersdk.ChatContextResourceStatusOK,
				// Tool names are reported with the "github__" prefix stripped.
				Tools: []codersdk.ChatContextTool{
					{Name: "create", Description: "Create an issue"},
					{Name: "search", Description: "Search code"},
				},
			},
		}, pinnedContextResources(resources))
	})

	t.Run("IncludesACPHarnesses", func(t *testing.T) {
		t.Parallel()
		resources := []database.ChatContextResource{
			{
				Source:     "claude-code",
				SourcePath: "/home/coder/.coder/acp",
				BodyKind:   database.WorkspaceAgentContextBodyKindAcpHarness,
				Status:     okStatus,
				SizeBytes:  120,
			},
			{
				Source:   "broken",
				BodyKind: database.WorkspaceAgentContextBodyKindAcpHarness,
				Status:   database.WorkspaceAgentContextResourceStatusInvalid,
				Error:    "cannot start harness",
			},
		}
		require.Equal(t, []codersdk.ChatContextResource{
			{
				Source:     "claude-code",
				SourcePath: "/home/coder/.coder/acp",
				Kind:       codersdk.ChatContextResourceKindACPHarness,
				SizeBytes:  120,
				Status:     codersdk.ChatContextResourceStatusOK,
			},
			{
				Source: "broken",
				Kind:   codersdk.ChatContextResourceKindACPHarness,
				Status: codersdk.ChatContextResourceStatusInvalid,
				Error:  "cannot start harness",
			},
		}, pinnedContextResources(resources))
	})
}

func TestContextResources(t *testing.T) {
	t.Parallel()

	t.Run("ReturnsPinnedResources", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name        string
			acpEnabled  bool
			wantSources []string
		}{
			{
				name:        "ACPDisabled",
				wantSources: []string{"/home/coder/AGENTS.md"},
			},
			{
				name:        "ACPEnabled",
				acpEnabled:  true,
				wantSources: []string{"/home/coder/AGENTS.md", "claude-code", "broken"},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				chatID := uuid.New()
				server := newMockPinServer(t, chatID, []database.ChatContextResource{
					instructionResource(t, "/home/coder/AGENTS.md", "be helpful", database.WorkspaceAgentContextResourceStatusOk),
					{
						Source:   "claude-code",
						BodyKind: database.WorkspaceAgentContextBodyKindAcpHarness,
						Status:   database.WorkspaceAgentContextResourceStatusOk,
					},
					{
						Source:   "broken",
						BodyKind: database.WorkspaceAgentContextBodyKindAcpHarness,
						Status:   database.WorkspaceAgentContextResourceStatusInvalid,
						Error:    "cannot start harness",
					},
				}, nil)
				if tc.acpEnabled {
					server.experiments = codersdk.Experiments{codersdk.ExperimentChatACPSubagents}
				}

				resources, err := server.ContextResources(context.Background(), database.Chat{ID: chatID})
				require.NoError(t, err)
				var sources []string
				for _, resource := range resources {
					sources = append(sources, resource.Source)
				}
				require.Equal(t, tc.wantSources, sources)
				require.Equal(t, codersdk.ChatContextResourceKindInstructionFile, resources[0].Kind)
			})
		}
	})

	t.Run("PinnedListError", func(t *testing.T) {
		t.Parallel()
		chatID := uuid.New()
		server := newMockPinServer(t, chatID, nil, xerrors.New("boom"))
		_, err := server.ContextResources(context.Background(), database.Chat{ID: chatID})
		require.Error(t, err)
	})
}

func TestWorkspaceMCPToolInfosFromResources(t *testing.T) {
	t.Parallel()
	const okStatus = database.WorkspaceAgentContextResourceStatusOk

	t.Run("BuildsPrefixedToolsFromMCPServers", func(t *testing.T) {
		t.Parallel()
		schema := mustStruct(t, map[string]any{
			"type": "object",
			"properties": map[string]any{
				"title": map[string]any{"type": "string"},
				"body":  map[string]any{"type": "string"},
			},
			"required": []any{"title"},
		})
		resources := []database.ChatContextResource{
			// Skipped: a config resource carries no tools.
			{
				Source:   "/home/coder/.mcp.json",
				BodyKind: database.WorkspaceAgentContextBodyKindMcpConfig,
				Body:     mustMarshalContextBody(t, &agentproto.MCPConfigBody{}),
				Status:   okStatus,
			},
			mcpServerResource(t, "github", &agentproto.MCPServerBody{
				ServerName: "github",
				Tools: []*agentproto.MCPTool{
					{Name: "create_issue", Description: "Create an issue", InputSchema: schema},
					// Skipped: a tool with no name cannot be addressed.
					{Name: "", Description: "nameless"},
				},
			}, okStatus),
			// Skipped: a server that failed to connect is not OK.
			mcpServerResource(t, "broken", &agentproto.MCPServerBody{ServerName: "broken"},
				database.WorkspaceAgentContextResourceStatusUnreadable),
		}

		infos := workspaceMCPToolInfosFromResources(resources)
		require.Len(t, infos, 1)
		require.Equal(t, "github", infos[0].ServerName)
		// Tool names are re-prefixed with the server name so the workspace
		// agent's MCP proxy routes the call to the owning server.
		require.Equal(t, "github__create_issue", infos[0].Name)
		require.Equal(t, "Create an issue", infos[0].Description)
		require.Equal(t, []string{"title"}, infos[0].Required)
		// Schema is the JSON Schema "properties" sub-map, matching the shape the
		// live discovery path produces; "required" travels separately.
		require.Contains(t, infos[0].Schema, "title")
		require.Contains(t, infos[0].Schema, "body")
		require.NotContains(t, infos[0].Schema, "required")
	})

	t.Run("FallsBackToSourceWhenServerNameEmpty", func(t *testing.T) {
		t.Parallel()
		infos := workspaceMCPToolInfosFromResources([]database.ChatContextResource{
			mcpServerResource(t, "playwright", &agentproto.MCPServerBody{
				Tools: []*agentproto.MCPTool{{Name: "navigate"}},
			}, okStatus),
		})
		require.Len(t, infos, 1)
		require.Equal(t, "playwright", infos[0].ServerName)
		require.Equal(t, "playwright__navigate", infos[0].Name)
	})

	t.Run("EmptyPropertiesYieldsEmptySchema", func(t *testing.T) {
		t.Parallel()
		// An MCP tool reporting {"type": "object", "properties": {}} must
		// produce a non-nil empty Schema. A nil Schema serializes to JSON
		// null downstream, which OpenAI rejects.
		schema := mustStruct(t, map[string]any{
			"type":       "object",
			"properties": map[string]any{},
		})
		infos := workspaceMCPToolInfosFromResources([]database.ChatContextResource{
			mcpServerResource(t, "github", &agentproto.MCPServerBody{
				ServerName: "github",
				Tools: []*agentproto.MCPTool{
					{Name: "document_graphql_schema", Description: "Run a GraphQL query", InputSchema: schema},
				},
			}, okStatus),
		})
		require.Len(t, infos, 1)
		require.NotNil(t, infos[0].Schema, "Schema must not be nil for an empty properties object")
		require.Empty(t, infos[0].Schema)
	})

	t.Run("NoMCPServersYieldsNil", func(t *testing.T) {
		t.Parallel()
		require.Empty(t, workspaceMCPToolInfosFromResources([]database.ChatContextResource{
			instructionResource(t, "/home/coder/AGENTS.md", "be helpful", okStatus),
		}))
	})
}

func TestPinnedWorkspaceMCPTools(t *testing.T) {
	t.Parallel()
	const okStatus = database.WorkspaceAgentContextResourceStatusOk

	// getConn is never dialed by these tests: pinnedWorkspaceMCPTools builds
	// tool definitions from the snapshot and only wires the connection for
	// later execution.
	getConn := func(context.Context) (workspacesdk.AgentConn, error) {
		return nil, xerrors.New("not dialed in this test")
	}

	tests := []struct {
		name          string
		resources     []database.ChatContextResource
		listErr       error
		wantErr       bool
		wantToolNames []string
	}{
		{
			name:      "NoRowsYieldsNoTools",
			resources: []database.ChatContextResource{},
		},
		{
			name:    "ListError",
			listErr: xerrors.New("boom"),
			wantErr: true,
		},
		{
			name: "BuildsToolsFromMCPServers",
			resources: []database.ChatContextResource{
				instructionResource(t, "/home/coder/AGENTS.md", "be helpful", okStatus),
				mcpServerResource(t, "github", &agentproto.MCPServerBody{
					ServerName: "github",
					Tools: []*agentproto.MCPTool{
						{Name: "create_issue", Description: "Create an issue"},
						{Name: "search", Description: "Search code"},
					},
				}, okStatus),
			},
			wantToolNames: []string{"github__create_issue", "github__search"},
		},
		{
			// The chat is pinned (an instruction file is present) but the agent
			// reported no MCP servers: the pin is authoritative, yielding zero
			// tools without a live pull that could resurrect stale tools.
			name: "PinWithoutMCPServersIsAuthoritative",
			resources: []database.ChatContextResource{
				instructionResource(t, "/home/coder/AGENTS.md", "be helpful", okStatus),
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			chatID := uuid.New()
			server := newMockPinServer(t, chatID, tc.resources, tc.listErr)
			tools, err := server.pinnedWorkspaceMCPTools(context.Background(), database.Chat{ID: chatID}, getConn)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, tools, len(tc.wantToolNames))
			for i, name := range tc.wantToolNames {
				require.Equal(t, name, tools[i].Info().Name)
			}
		})
	}
}
