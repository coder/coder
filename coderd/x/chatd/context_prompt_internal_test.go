package chatd

import (
	"context"
	"database/sql"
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
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/testutil"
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
		Source: source, BodyKind: database.WorkspaceAgentContextBodyKindInstructionFile,
		Body: mustMarshalContextBody(t, &agentproto.InstructionFileBody{Content: []byte(content)}), Status: status,
	}
}

func skillResource(t *testing.T, source, name, description string, status database.WorkspaceAgentContextResourceStatus) database.ChatContextResource {
	t.Helper()
	return database.ChatContextResource{
		Source: source, BodyKind: database.WorkspaceAgentContextBodyKindSkill,
		Body: mustMarshalContextBody(t, &agentproto.SkillMetaBody{Meta: []byte("# " + name), Name: name, Description: description}), Status: status,
	}
}

func mcpServerResource(t *testing.T, source string, body *agentproto.MCPServerBody, status database.WorkspaceAgentContextResourceStatus) database.ChatContextResource {
	t.Helper()
	return database.ChatContextResource{
		Source: source, BodyKind: database.WorkspaceAgentContextBodyKindMcpServer, Body: mustMarshalContextBody(t, body), Status: status,
	}
}

func newPinServer(t *testing.T, db database.Store) *Server {
	t.Helper()
	return &Server{db: db, logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}).Leveled(slog.LevelDebug)}
}

func TestContextResourcesToPrompt(t *testing.T) {
	t.Parallel()
	ok := database.WorkspaceAgentContextResourceStatusOk

	for _, tc := range []struct {
		name           string
		resources      []database.ChatContextResource
		os, dir        string
		wantContains   []string
		wantNotContain []string
		wantSkills     int
		wantMalformed  int
	}{
		{
			name:      "InstructionFile",
			resources: []database.ChatContextResource{instructionResource(t, "/home/coder/AGENTS.md", "be helpful", ok)},
			os:        "linux", dir: "/home/coder",
			wantContains: []string{"<workspace-context>", "Operating System: linux", "Working Directory: /home/coder", "Source: /home/coder/AGENTS.md", "be helpful", "</workspace-context>"},
		},
		{
			name:      "SkillsBuildMeta",
			resources: []database.ChatContextResource{skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy the app", ok)},
			os:        "linux", dir: "/home/coder", wantSkills: 1,
		},
		{
			name: "SkipsNonOKAndUnknown",
			resources: []database.ChatContextResource{
				instructionResource(t, "/home/coder/AGENTS.md", "be helpful", database.WorkspaceAgentContextResourceStatusInvalid),
				skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy", database.WorkspaceAgentContextResourceStatusOversize),
				{Source: ".mcp.json", BodyKind: database.WorkspaceAgentContextBodyKindMcpConfig, Body: mustMarshalContextBody(t, &agentproto.MCPConfigBody{}), Status: ok},
				mcpServerResource(t, "playwright", &agentproto.MCPServerBody{ServerName: "playwright"}, ok),
			},
			os: "linux", dir: "/home/coder",
		},
		{
			name: "SkipsMalformedInstruction",
			resources: []database.ChatContextResource{
				{Source: "/home/coder/AGENTS.md", BodyKind: database.WorkspaceAgentContextBodyKindInstructionFile, Body: json.RawMessage(`{bad`), Status: ok},
				instructionResource(t, "/home/coder/CLAUDE.md", "good content", ok),
			},
			os: "linux", dir: "/home/coder", wantContains: []string{"Source: /home/coder/CLAUDE.md", "good content"}, wantNotContain: []string{"/home/coder/AGENTS.md"}, wantMalformed: 1,
		},
		{
			name: "SkipsMalformedSkill",
			resources: []database.ChatContextResource{
				{Source: "/broken", BodyKind: database.WorkspaceAgentContextBodyKindSkill, Body: json.RawMessage(`{bad`), Status: ok},
				skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy", ok),
			},
			os: "linux", dir: "/home/coder", wantSkills: 1, wantMalformed: 1,
		},
		{
			name: "SkipsEmptyNameAndWhitespaceAndNil",
			resources: []database.ChatContextResource{
				skillResource(t, "/nameless", "", "no name", ok),
				instructionResource(t, "/ws/AGENTS.md", "  \n\t  ", ok),
			},
			os: "linux", dir: "/home/coder",
		},
		{
			name: "EmptyInput", os: "linux", dir: "/home/coder",
		},
		{
			name:         "OmitsOSDirWhenUnresolved",
			resources:    []database.ChatContextResource{instructionResource(t, "/home/coder/AGENTS.md", "be helpful", ok)},
			wantContains: []string{"<workspace-context>", "Source: /home/coder/AGENTS.md", "be helpful"}, wantNotContain: []string{"Operating System:", "Working Directory:"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			instr, skills, malformed := contextResourcesToPrompt(tc.resources, tc.os, tc.dir)
			require.Equal(t, tc.wantMalformed, malformed)
			require.Len(t, skills, tc.wantSkills)
			if len(tc.wantContains) == 0 {
				require.Empty(t, instr)
			}
			for _, s := range tc.wantContains {
				require.Contains(t, instr, s)
			}
			for _, s := range tc.wantNotContain {
				require.NotContains(t, instr, s)
			}
			if tc.name == "SkillsBuildMeta" {
				require.Equal(t, "deploy", skills[0].Name)
				require.Equal(t, "Deploy the app", skills[0].Description)
				require.Equal(t, "/home/coder/.coder/skills/deploy", skills[0].Dir)
				require.Equal(t, []byte("# deploy"), skills[0].Meta)
			}
		})
	}
}

func TestPinnedWorkspaceContextAndResolve(t *testing.T) {
	t.Parallel()
	ok := database.WorkspaceAgentContextResourceStatusOk

	for _, tc := range []struct {
		name         string
		hasWorkspace bool
		rows         []database.ChatContextResource
		listErr      error
		agent        database.WorkspaceAgent
		wantErr      bool
		wantInstr    string
		wantNotInstr string
		wantSkills   int
	}{
		{name: "NonWorkspaceChat"},
		{name: "ListError", hasWorkspace: true, listErr: xerrors.New("boom"), wantErr: true},
		{name: "NoRows", hasWorkspace: true, rows: []database.ChatContextResource{}},
		{
			name: "RowsWithAgent", hasWorkspace: true,
			rows:      []database.ChatContextResource{instructionResource(t, "/home/coder/AGENTS.md", "be helpful", ok), skillResource(t, "/s/deploy", "deploy", "Deploy", ok)},
			agent:     database.WorkspaceAgent{OperatingSystem: "linux", ExpandedDirectory: "/home/coder"},
			wantInstr: "Operating System: linux", wantSkills: 1,
		},
		{
			name: "RowsUnresolvedAgent", hasWorkspace: true,
			rows:      []database.ChatContextResource{instructionResource(t, "/home/coder/AGENTS.md", "be helpful", ok)},
			wantInstr: "Source: /home/coder/AGENTS.md", wantNotInstr: "Operating System:",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			db := dbmock.NewMockStore(gomock.NewController(t))
			chat := database.Chat{ID: uuid.New()}
			if tc.hasWorkspace {
				chat.WorkspaceID = uuid.NullUUID{UUID: uuid.New(), Valid: true}
				db.EXPECT().ListChatContextResourcesByChatID(gomock.Any(), chat.ID).Return(tc.rows, tc.listErr)
			}
			instr, skills, err := newPinServer(t, db).resolveTurnWorkspaceContext(context.Background(), chat, tc.agent)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, skills, tc.wantSkills)
			if tc.wantInstr != "" {
				require.Contains(t, instr, tc.wantInstr)
			} else {
				require.Empty(t, instr)
			}
			if tc.wantNotInstr != "" {
				require.NotContains(t, instr, tc.wantNotInstr)
			}
		})
	}

	t.Run("HydratedPinFromPostgres", func(t *testing.T) {
		t.Parallel()
		db, _ := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		user, org := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
		tv := dbgen.TemplateVersion(t, db, database.TemplateVersion{OrganizationID: org.ID, CreatedBy: user.ID})
		tmpl := dbgen.Template(t, db, database.Template{OrganizationID: org.ID, ActiveVersionID: tv.ID, CreatedBy: user.ID})
		ws := dbgen.Workspace(t, db, database.WorkspaceTable{OwnerID: user.ID, OrganizationID: org.ID, TemplateID: tmpl.ID})
		pj := dbgen.ProvisionerJob(t, db, nil, database.ProvisionerJob{OrganizationID: org.ID, CompletedAt: sql.NullTime{Valid: true, Time: dbtime.Now()}})
		dbgen.WorkspaceBuild(t, db, database.WorkspaceBuild{WorkspaceID: ws.ID, TemplateVersionID: tv.ID, JobID: pj.ID, Transition: database.WorkspaceTransitionStart})
		res := dbgen.WorkspaceResource(t, db, database.WorkspaceResource{Transition: database.WorkspaceTransitionStart, JobID: pj.ID})
		agent := dbgen.WorkspaceAgent(t, db, database.WorkspaceAgent{ResourceID: res.ID, OperatingSystem: "linux", Directory: "/home/coder/ws"})
		model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})

		hash := []byte{0x01, 0x02, 0x03}
		seedAgentContext(ctx, t, db, agent.ID, "/home/coder/ws/AGENTS.md", hash, database.WorkspaceAgentContextBodyKindInstructionFile, mustMarshalContextBody(t, &agentproto.InstructionFileBody{Content: []byte("follow the rules")}))
		seedAgentContext(ctx, t, db, agent.ID, "/home/coder/ws/.coder/skills/deploy", hash, database.WorkspaceAgentContextBodyKindSkill, mustMarshalContextBody(t, &agentproto.SkillMetaBody{Meta: []byte("# deploy"), Name: "deploy", Description: "Deploy the app"}))

		newChat := func() database.Chat {
			return dbgen.Chat(t, db, database.Chat{
				OwnerID: user.ID, OrganizationID: org.ID, LastModelConfigID: model.ID,
				WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: agent.ID, Valid: true}, Status: database.ChatStatusWaiting,
			})
		}
		chat := newChat()
		_, err := db.HydrateAgentChatsContext(ctx, database.HydrateAgentChatsContextParams{AgentID: agent.ID, AggregateHash: hash})
		require.NoError(t, err)
		srv := newPinServer(t, db)
		instr, skills, err := srv.pinnedWorkspaceContext(ctx, chat, agent)
		require.NoError(t, err)
		require.Contains(t, instr, "Working Directory: /home/coder/ws")
		require.Contains(t, instr, "follow the rules")
		require.Len(t, skills, 1)
		require.Equal(t, "deploy", skills[0].Name)

		unpinned := newChat()
		ei, es, err := srv.pinnedWorkspaceContext(ctx, unpinned, agent)
		require.NoError(t, err)
		require.Empty(t, ei)
		require.Empty(t, es)
	})
}

func TestPinnedContextResourcesAndContextResources(t *testing.T) {
	t.Parallel()
	ok := database.WorkspaceAgentContextResourceStatusOk

	instr := instructionResource(t, "/home/coder/AGENTS.md", "be helpful", ok)
	instr.SizeBytes = 10
	oversize := instructionResource(t, "/a/AGENTS.md", "ignored", database.WorkspaceAgentContextResourceStatusOversize)
	oversize.SizeBytes, oversize.Error = 999, "file size exceeds cap"
	invalidSkill := skillResource(t, "/c/skills/moo", "", "", database.WorkspaceAgentContextResourceStatusInvalid)
	invalidSkill.Error = `front-matter name "x" does not match directory "moo"`

	out := pinnedContextResources([]database.ChatContextResource{
		instr,
		skillResource(t, "/home/coder/.coder/skills/deploy", "deploy", "Deploy the app", ok),
		instructionResource(t, "/b/AGENTS.md", "", ok),
		skillResource(t, "/c/skills/x", "", "no name", ok),
		oversize,
		invalidSkill,
		{Source: "/home/coder/.mcp.json", BodyKind: database.WorkspaceAgentContextBodyKindMcpConfig, Status: ok, SizeBytes: 670},
		{
			Source: "github", BodyKind: database.WorkspaceAgentContextBodyKindMcpServer, Status: ok, SizeBytes: 12,
			Body: mustMarshalContextBody(t, &agentproto.MCPServerBody{
				ServerName: "github",
				Tools:      []*agentproto.MCPTool{{Name: "github__create", Description: "Create"}, {Name: "github__search", Description: "Search"}},
			}),
		},
		{Source: "claude-code", SourcePath: "/home/coder/.coder/acp", BodyKind: database.WorkspaceAgentContextBodyKindAcpHarness, Status: ok, SizeBytes: 120},
		{Source: "broken", BodyKind: database.WorkspaceAgentContextBodyKindAcpHarness, Status: database.WorkspaceAgentContextResourceStatusInvalid, Error: "cannot start harness"},
	})
	require.Equal(t, []codersdk.ChatContextResource{
		{Source: "/home/coder/AGENTS.md", Kind: codersdk.ChatContextResourceKindInstructionFile, SizeBytes: 10, Status: codersdk.ChatContextResourceStatusOK},
		{Source: "/home/coder/.coder/skills/deploy", Kind: codersdk.ChatContextResourceKindSkill, Status: codersdk.ChatContextResourceStatusOK, SkillName: "deploy", SkillDescription: "Deploy the app"},
		{Source: "/a/AGENTS.md", Kind: codersdk.ChatContextResourceKindInstructionFile, SizeBytes: 999, Status: codersdk.ChatContextResourceStatusOversize, Error: "file size exceeds cap"},
		{Source: "/c/skills/moo", Kind: codersdk.ChatContextResourceKindSkill, Status: codersdk.ChatContextResourceStatusInvalid, Error: `front-matter name "x" does not match directory "moo"`},
		{Source: "/home/coder/.mcp.json", Kind: codersdk.ChatContextResourceKindMCPConfig, SizeBytes: 670, Status: codersdk.ChatContextResourceStatusOK},
		{Source: "github", Kind: codersdk.ChatContextResourceKindMCPServer, SizeBytes: 12, Status: codersdk.ChatContextResourceStatusOK, Tools: []codersdk.ChatContextTool{{Name: "create", Description: "Create"}, {Name: "search", Description: "Search"}}},
		{Source: "claude-code", SourcePath: "/home/coder/.coder/acp", Kind: codersdk.ChatContextResourceKindACPHarness, SizeBytes: 120, Status: codersdk.ChatContextResourceStatusOK},
		{Source: "broken", Kind: codersdk.ChatContextResourceKindACPHarness, Status: codersdk.ChatContextResourceStatusInvalid, Error: "cannot start harness"},
	}, out)

	for _, tc := range []struct {
		name        string
		acpEnabled  bool
		listErr     error
		wantSources []string
	}{
		{name: "ACPDisabled", wantSources: []string{"/home/coder/AGENTS.md"}},
		{name: "ACPEnabled", acpEnabled: true, wantSources: []string{"/home/coder/AGENTS.md", "claude-code", "broken"}},
		{name: "ListError", listErr: xerrors.New("boom")},
	} {
		t.Run("ContextResources/"+tc.name, func(t *testing.T) {
			t.Parallel()
			db := dbmock.NewMockStore(gomock.NewController(t))
			chatID := uuid.New()
			rows := []database.ChatContextResource{
				instr,
				{Source: "claude-code", BodyKind: database.WorkspaceAgentContextBodyKindAcpHarness, Status: ok},
				{Source: "broken", BodyKind: database.WorkspaceAgentContextBodyKindAcpHarness, Status: database.WorkspaceAgentContextResourceStatusInvalid, Error: "cannot start"},
			}
			if tc.listErr != nil {
				rows = nil
			}
			db.EXPECT().ListChatContextResourcesByChatID(gomock.Any(), chatID).Return(rows, tc.listErr)
			srv := newPinServer(t, db)
			if tc.acpEnabled {
				srv.experiments = codersdk.Experiments{codersdk.ExperimentChatACPSubagents}
			}
			res, err := srv.ContextResources(context.Background(), database.Chat{ID: chatID})
			if tc.listErr != nil {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			var sources []string
			for _, r := range res {
				sources = append(sources, r.Source)
			}
			require.Equal(t, tc.wantSources, sources)
		})
	}
}

func TestWorkspaceMCPToolInfosAndPinnedTools(t *testing.T) {
	t.Parallel()
	ok := database.WorkspaceAgentContextResourceStatusOk
	mustStruct := func(m map[string]any) *structpb.Struct {
		s, err := structpb.NewStruct(m)
		require.NoError(t, err)
		return s
	}

	schema := mustStruct(map[string]any{"type": "object", "properties": map[string]any{"title": map[string]any{"type": "string"}, "body": map[string]any{"type": "string"}}, "required": []any{"title"}})
	emptyProps := mustStruct(map[string]any{"type": "object", "properties": map[string]any{}})
	infos := workspaceMCPToolInfosFromResources([]database.ChatContextResource{
		{Source: "/.mcp.json", BodyKind: database.WorkspaceAgentContextBodyKindMcpConfig, Body: mustMarshalContextBody(t, &agentproto.MCPConfigBody{}), Status: ok},
		mcpServerResource(t, "github", &agentproto.MCPServerBody{ServerName: "github", Tools: []*agentproto.MCPTool{
			{Name: "create_issue", Description: "Create", InputSchema: schema},
			{Name: "", Description: "nameless"},
			{Name: "empty_props", InputSchema: emptyProps},
		}}, ok),
		mcpServerResource(t, "playwright", &agentproto.MCPServerBody{Tools: []*agentproto.MCPTool{{Name: "navigate"}}}, ok),
		mcpServerResource(t, "broken", &agentproto.MCPServerBody{ServerName: "broken"}, database.WorkspaceAgentContextResourceStatusUnreadable),
	})
	require.Len(t, infos, 3)
	require.Equal(t, "github__create_issue", infos[0].Name)
	require.Equal(t, []string{"title"}, infos[0].Required)
	require.Contains(t, infos[0].Schema, "title")
	require.NotContains(t, infos[0].Schema, "required")
	require.NotNil(t, infos[1].Schema)
	require.Empty(t, infos[1].Schema)
	require.Equal(t, "playwright__navigate", infos[2].Name)
	require.Empty(t, workspaceMCPToolInfosFromResources([]database.ChatContextResource{instructionResource(t, "/AGENTS.md", "hi", ok)}))

	getConn := func(context.Context) (workspacesdk.AgentConn, error) { return nil, xerrors.New("not dialed") }
	for _, tc := range []struct {
		name      string
		rows      []database.ChatContextResource
		listErr   error
		wantNames []string
	}{
		{name: "NoRows", rows: []database.ChatContextResource{}},
		{name: "ListError", listErr: xerrors.New("boom")},
		{name: "AuthoritativeWithoutMCP", rows: []database.ChatContextResource{instructionResource(t, "/AGENTS.md", "hi", ok)}},
		{
			name: "BuildsMCPTools",
			rows: []database.ChatContextResource{
				instructionResource(t, "/AGENTS.md", "hi", ok),
				mcpServerResource(t, "github", &agentproto.MCPServerBody{ServerName: "github", Tools: []*agentproto.MCPTool{{Name: "create_issue"}, {Name: "search"}}}, ok),
			},
			wantNames: []string{"github__create_issue", "github__search"},
		},
	} {
		t.Run("PinnedTools/"+tc.name, func(t *testing.T) {
			t.Parallel()
			db := dbmock.NewMockStore(gomock.NewController(t))
			chatID := uuid.New()
			db.EXPECT().ListChatContextResourcesByChatID(gomock.Any(), chatID).Return(tc.rows, tc.listErr)
			tools, err := newPinServer(t, db).pinnedWorkspaceMCPTools(context.Background(), database.Chat{ID: chatID}, getConn)
			if tc.listErr != nil {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			var names []string
			for _, tl := range tools {
				names = append(names, tl.Info().Name)
			}
			require.Equal(t, tc.wantNames, names)
		})
	}
}
