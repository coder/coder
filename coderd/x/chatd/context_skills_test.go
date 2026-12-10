package chatd_test

import (
	"context"
	"database/sql"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/known/structpb"

	"cdr.dev/slog/v3/sloggers/slogtest"
	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/aibridgedtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/httpmw"
	"github.com/coder/coder/v2/coderd/rbac"
	"github.com/coder/coder/v2/coderd/rbac/policy"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/agentsdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/testutil"
)

type agentContextFixture struct {
	t           *testing.T
	ctx         context.Context
	db          database.Store
	user        codersdk.CreateFirstUserResponse
	expClient   *codersdk.ExperimentalClient
	agentClient *agentsdk.Client
	aAPI        agentproto.DRPCAgentClient210
	workspaceID uuid.UUID
	agentID     uuid.UUID
	model       database.ChatModelConfig
}

func setupAgentContextFixture(t *testing.T, experiments ...string) *agentContextFixture {
	t.Helper()
	ctx := testutil.Context(t, testutil.WaitLong)
	dv := coderdtest.DeploymentValues(t)
	if len(experiments) > 0 {
		dv.Experiments = experiments
	}
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{DeploymentValues: dv, IncludeProvisionerDaemon: true})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	user := coderdtest.CreateFirstUser(t, client)
	expClient := codersdk.NewExperimentalClient(client)

	agentToken := uuid.NewString()
	ver := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
		Parse: echo.ParseComplete, ProvisionPlan: echo.PlanComplete, ProvisionApply: echo.ApplyComplete,
		ProvisionGraph: echo.ProvisionGraphWithAgent(agentToken),
	})
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, ver.ID)
	tmpl := coderdtest.CreateTemplate(t, client, user.OrganizationID, ver.ID)
	ws := coderdtest.CreateWorkspace(t, client, tmpl.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, ws.LatestBuild.ID)
	gotWS, err := client.Workspace(ctx, ws.ID)
	require.NoError(t, err)
	require.Len(t, gotWS.LatestBuild.Resources, 1)
	require.Len(t, gotWS.LatestBuild.Resources[0].Agents, 1)
	agentID := gotWS.LatestBuild.Resources[0].Agents[0].ID

	agentClient := agentsdk.New(client.URL, agentsdk.WithFixedToken(agentToken))
	aAPI, _, err := agentClient.ConnectRPC210(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = aAPI.DRPCConn().Close() })

	return &agentContextFixture{
		t: t, ctx: ctx, db: api.Database, user: user, expClient: expClient, agentClient: agentClient, aAPI: aAPI,
		workspaceID: ws.ID, agentID: agentID, model: dbgen.ChatModelConfig(t, api.Database, database.ChatModelConfig{}),
	}
}

func (f *agentContextFixture) newChat(bound bool) database.Chat {
	f.t.Helper()
	c := database.Chat{
		OrganizationID: f.user.OrganizationID, OwnerID: f.user.UserID,
		LastModelConfigID: f.model.ID, Status: database.ChatStatusWaiting,
	}
	if bound {
		c.WorkspaceID = uuid.NullUUID{UUID: f.workspaceID, Valid: true}
		c.AgentID = uuid.NullUUID{UUID: f.agentID, Valid: true}
	}
	return dbgen.Chat(f.t, f.db, c)
}

func (f *agentContextFixture) pinned(id uuid.UUID) map[string]database.ChatContextResource {
	f.t.Helper()
	//nolint:gocritic // Test reads chat-owned rows as chatd subject.
	rows, err := f.db.ListChatContextResourcesByChatID(dbauthz.AsChatd(f.ctx), id)
	require.NoError(f.t, err)
	out := make(map[string]database.ChatContextResource, len(rows))
	for _, r := range rows {
		out[r.Source] = r
	}
	return out
}

func (f *agentContextFixture) push(req *agentproto.PushContextStateRequest) {
	f.t.Helper()
	resp, err := f.aAPI.PushContextState(f.ctx, req)
	require.NoError(f.t, err)
	require.True(f.t, resp.GetAccepted())
}

func (f *agentContextFixture) requireClean(id uuid.UUID) codersdk.Chat {
	f.t.Helper()
	got, err := f.expClient.GetChat(f.ctx, id)
	require.NoError(f.t, err)
	require.NotNil(f.t, got.Context)
	require.False(f.t, got.Context.Dirty)
	return got
}

func protoInstructionRes(source, content string, hash []byte) *agentproto.ContextResource {
	return &agentproto.ContextResource{
		Source: source, ContentHash: hash, SizeBytes: uint64(len(content)), Status: agentproto.ContextResource_OK,
		Body: &agentproto.ContextResource_InstructionFile{InstructionFile: &agentproto.InstructionFileBody{Content: []byte(content)}},
	}
}

func resourcesBySource(resources []codersdk.ChatContextResource) map[string]codersdk.ChatContextResource {
	out := make(map[string]codersdk.ChatContextResource, len(resources))
	for _, r := range resources {
		out[r.Source] = r
	}
	return out
}

func TestChatContextAgentPush(t *testing.T) {
	t.Parallel()
	const agentsSource = "/home/coder/workspace/AGENTS.md"

	t.Run("DirtyAndRefresh", func(t *testing.T) {
		t.Parallel()
		f := setupAgentContextFixture(t, string(codersdk.ExperimentChatACPSubagents))
		chat, otherChat := f.newChat(true), f.newChat(false)

		for _, id := range []uuid.UUID{chat.ID, otherChat.ID} {
			got, err := f.expClient.GetChat(f.ctx, id)
			require.NoError(t, err)
			require.Nil(t, got.Context)
		}

		skillSource, harnessSource := "/home/coder/workspace/.agents/skills/example/SKILL.md", "codex"
		v1Hash, v2Hash, skillHash, harnessHash := []byte{0x11}, []byte{0x22}, []byte{0x33}, []byte{0x44}
		hashA, hashB := []byte{0x01, 0x02, 0x03}, []byte{0x04, 0x05, 0x06}

		f.push(&agentproto.PushContextStateRequest{
			Version: 1, Initial: true, AggregateHash: hashA,
			Resources: []*agentproto.ContextResource{
				protoInstructionRes(agentsSource, "hello-v1", v1Hash),
				{
					Source: harnessSource, ContentHash: harnessHash, Status: agentproto.ContextResource_OK,
					Body: &agentproto.ContextResource_AcpHarness{AcpHarness: &agentproto.ACPHarnessBody{Slug: harnessSource, DisplayName: "Codex"}},
				},
			},
		})
		got := f.requireClean(chat.ID)
		require.Nil(t, got.Context.DirtySince)
		require.Len(t, got.Context.Resources, 2)
		bySrc := resourcesBySource(got.Context.Resources)
		require.Equal(t, codersdk.ChatContextResourceKindInstructionFile, bySrc[agentsSource].Kind)
		require.Equal(t, codersdk.ChatContextResourceKindACPHarness, bySrc[harnessSource].Kind)

		pinned := f.pinned(chat.ID)
		require.Len(t, pinned, 2)
		require.Equal(t, v1Hash, pinned[agentsSource].ContentHash)
		require.JSONEq(t, `{"slug":"codex","display_name":"Codex"}`, string(pinned[harnessSource].Body))
		require.Empty(t, f.pinned(otherChat.ID))

		const snapErr = "two sources failed to resolve"
		f.push(&agentproto.PushContextStateRequest{
			Version: 2, AggregateHash: hashB, SnapshotError: snapErr,
			Resources: []*agentproto.ContextResource{
				protoInstructionRes(agentsSource, "hello-v2", v2Hash),
				{
					Source: skillSource, ContentHash: skillHash, SizeBytes: 16, Status: agentproto.ContextResource_OK,
					Body: &agentproto.ContextResource_Skill{Skill: &agentproto.SkillMetaBody{Meta: []byte("---\nname: example\n---"), Name: "example", Description: "demo skill"}},
				},
			},
		})
		got, err := f.expClient.GetChat(f.ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, got.Context.Dirty)
		require.NotNil(t, got.Context.DirtySince)
		require.Empty(t, got.Context.Error)
		require.Len(t, got.Context.Resources, 1)
		require.Equal(t, v1Hash, f.pinned(chat.ID)[agentsSource].ContentHash)

		refreshed, err := f.expClient.RefreshChatContext(f.ctx, chat.ID)
		require.NoError(t, err)
		require.False(t, refreshed.Context.Dirty)
		require.Equal(t, snapErr, refreshed.Context.Error)
		rBySrc := resourcesBySource(refreshed.Context.Resources)
		require.Len(t, rBySrc, 2)
		require.Equal(t, "example", rBySrc[skillSource].SkillName)
		require.Equal(t, v2Hash, f.pinned(chat.ID)[agentsSource].ContentHash)
		require.Equal(t, skillHash, f.pinned(chat.ID)[skillSource].ContentHash)

		got = f.requireClean(chat.ID)
		require.Len(t, got.Context.Resources, 2)
		f.push(&agentproto.PushContextStateRequest{Version: 3, AggregateHash: hashB})
		f.requireClean(chat.ID)
	})

	t.Run("LiveSyncMCPAndACP", func(t *testing.T) {
		t.Parallel()
		f := setupAgentContextFixture(t, string(codersdk.ExperimentChatACPSubagents))
		chat, secondChat, otherChat := f.newChat(true), f.newChat(true), f.newChat(false)
		mcpSource, harnessSource, harnessDir := "grafana", "codex", "/home/coder/.coder/acp"
		agentsHash, toolsV1Hash, toolsV2Hash, hash := []byte{0x11}, []byte{0x21}, []byte{0x22}, []byte{0x01, 0x02}
		instr := func() *agentproto.ContextResource { return protoInstructionRes(agentsSource, "hello-v1", agentsHash) }
		mcpRes := func(h []byte, names ...string) *agentproto.ContextResource {
			tools := make([]*agentproto.MCPTool, len(names))
			for i, n := range names {
				tools[i] = &agentproto.MCPTool{Name: mcpSource + "__" + n, Description: n + " tool"}
			}
			return &agentproto.ContextResource{
				Source: mcpSource, ContentHash: h, SizeBytes: 32, Status: agentproto.ContextResource_OK,
				Body: &agentproto.ContextResource_McpServer{McpServer: &agentproto.MCPServerBody{ServerName: mcpSource, Tools: tools}},
			}
		}
		harnessRes := func(h []byte, displayName string) *agentproto.ContextResource {
			return &agentproto.ContextResource{
				Source: harnessSource, SourcePath: new(harnessDir), ContentHash: h, SizeBytes: 32, Status: agentproto.ContextResource_OK,
				Body: &agentproto.ContextResource_AcpHarness{AcpHarness: &agentproto.ACPHarnessBody{Slug: harnessSource, DisplayName: displayName}},
			}
		}

		f.push(&agentproto.PushContextStateRequest{Version: 1, Initial: true, AggregateHash: hash, Resources: []*agentproto.ContextResource{instr()}})
		f.requireClean(chat.ID)
		require.Len(t, f.pinned(chat.ID), 1)

		f.push(&agentproto.PushContextStateRequest{Version: 2, AggregateHash: hash, Resources: []*agentproto.ContextResource{instr(), mcpRes(toolsV1Hash, "query", "search")}})
		got := f.requireClean(chat.ID)
		for _, id := range []uuid.UUID{chat.ID, secondChat.ID} {
			p := f.pinned(id)
			require.Len(t, p, 2)
			require.Equal(t, toolsV1Hash, p[mcpSource].ContentHash)
		}
		require.Empty(t, f.pinned(otherChat.ID))
		m := resourcesBySource(got.Context.Resources)[mcpSource]
		require.Equal(t, codersdk.ChatContextResourceKindMCPServer, m.Kind)
		var toolNames []string
		for _, tl := range m.Tools {
			toolNames = append(toolNames, tl.Name)
		}
		require.ElementsMatch(t, []string{"query", "search"}, toolNames)

		f.push(&agentproto.PushContextStateRequest{Version: 3, AggregateHash: hash, Resources: []*agentproto.ContextResource{instr(), mcpRes(toolsV2Hash, "query", "search", "annotate")}})
		f.requireClean(chat.ID)
		require.Equal(t, toolsV2Hash, f.pinned(chat.ID)[mcpSource].ContentHash)

		f.push(&agentproto.PushContextStateRequest{Version: 4, AggregateHash: hash, Resources: []*agentproto.ContextResource{instr()}})
		f.requireClean(chat.ID)
		for _, id := range []uuid.UUID{chat.ID, secondChat.ID} {
			require.NotContains(t, f.pinned(id), mcpSource)
		}

		hV1, hV2, hFail := harnessRes([]byte{0x31}, "Codex"), harnessRes([]byte{0x32}, "Codex Updated"), harnessRes([]byte{0x32}, "Codex Updated")
		hFail.Status, hFail.Error = agentproto.ContextResource_INVALID, "cannot initialize harness"
		for i, h := range []*agentproto.ContextResource{hV1, hV2, hFail} {
			status, srcPath := database.WorkspaceAgentContextResourceStatusOk, harnessDir
			if h.Status == agentproto.ContextResource_INVALID {
				status, srcPath = database.WorkspaceAgentContextResourceStatusInvalid, ""
			}
			f.push(&agentproto.PushContextStateRequest{Version: uint64(5 + i), AggregateHash: hash, Resources: []*agentproto.ContextResource{instr(), h}})
			got = f.requireClean(chat.ID)
			f.requireClean(secondChat.ID)
			body, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(h.GetAcpHarness())
			require.NoError(t, err)
			for _, id := range []uuid.UUID{chat.ID, secondChat.ID} {
				p := f.pinned(id)[harnessSource]
				require.Equal(t, status, p.Status)
				require.Equal(t, h.Error, p.Error)
				require.JSONEq(t, string(body), string(p.Body))
			}
			require.Contains(t, got.Context.Resources, codersdk.ChatContextResource{
				Source: harnessSource, SourcePath: srcPath, Kind: codersdk.ChatContextResourceKindACPHarness,
				SizeBytes: 32, Status: codersdk.ChatContextResourceStatus(status), Error: h.Error,
			})
		}

		f.push(&agentproto.PushContextStateRequest{Version: 8, AggregateHash: hash, Resources: []*agentproto.ContextResource{instr()}})
		for _, id := range []uuid.UUID{chat.ID, secondChat.ID} {
			f.requireClean(id)
			require.NotContains(t, f.pinned(id), harnessSource)
		}

		f.push(&agentproto.PushContextStateRequest{
			Version: 9, AggregateHash: []byte{0x03, 0x04},
			Resources: []*agentproto.ContextResource{protoInstructionRes(agentsSource, "hello-v2", []byte{0x12}), mcpRes(toolsV1Hash, "query"), hV1},
		})
		got, err := f.expClient.GetChat(f.ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, got.Context.Dirty)
		p := f.pinned(chat.ID)
		require.Equal(t, toolsV1Hash, p[mcpSource].ContentHash)
		require.Equal(t, hV1.ContentHash, p[harnessSource].ContentHash)
		require.Equal(t, agentsHash, p[agentsSource].ContentHash)
	})

	t.Run("RefreshFromAgentToken", func(t *testing.T) {
		t.Parallel()
		f := setupAgentContextFixture(t)
		chat, otherChat := f.newChat(true), f.newChat(false)
		f.push(&agentproto.PushContextStateRequest{
			Version: 1, Initial: true, AggregateHash: []byte{0x01},
			Resources: []*agentproto.ContextResource{protoInstructionRes(agentsSource, "hello-v1", []byte{0x11})},
		})
		ref, err := f.agentClient.RefreshChatContext(f.ctx)
		require.NoError(t, err)
		require.Equal(t, 0, ref.Refreshed)

		f.push(&agentproto.PushContextStateRequest{
			Version: 2, AggregateHash: []byte{0x02},
			Resources: []*agentproto.ContextResource{protoInstructionRes(agentsSource, "hello-v2", []byte{0x22})},
		})
		got, err := f.expClient.GetChat(f.ctx, chat.ID)
		require.NoError(t, err)
		require.True(t, got.Context.Dirty)

		ref, err = f.agentClient.RefreshChatContext(f.ctx)
		require.NoError(t, err)
		require.Equal(t, 1, ref.Refreshed)
		got = f.requireClean(chat.ID)
		require.Len(t, got.Context.Resources, 1)

		other, err := f.expClient.GetChat(f.ctx, otherChat.ID)
		require.NoError(t, err)
		require.Nil(t, other.Context)

		ref, err = f.agentClient.RefreshChatContext(f.ctx)
		require.NoError(t, err)
		require.Equal(t, 0, ref.Refreshed)
	})
}

type agentMCPToolContext struct {
	AgentID         uuid.UUID
	ServerName      string
	ToolName        string
	ToolDescription string
}

func seedAgentMCPToolContext(ctx context.Context, t *testing.T, db database.Store, tool agentMCPToolContext) {
	t.Helper()
	schema, err := structpb.NewStruct(map[string]any{"type": "object", "properties": map[string]any{"input": map[string]any{"type": "string"}}})
	require.NoError(t, err)
	body, err := protojson.Marshal(&agentproto.MCPServerBody{
		ServerName: tool.ServerName,
		Tools:      []*agentproto.MCPTool{{Name: tool.ToolName, Description: tool.ToolDescription, InputSchema: schema}},
	})
	require.NoError(t, err)
	seedAgentContextRow(ctx, t, db, tool.AgentID, tool.ServerName, []byte(tool.ServerName+":"+tool.ToolName), database.WorkspaceAgentContextBodyKindMcpServer, body)
}

func seedAgentInstructionContext(ctx context.Context, t *testing.T, db database.Store, agentID uuid.UUID, source, content string) {
	t.Helper()
	body, err := protojson.Marshal(&agentproto.InstructionFileBody{Content: []byte(content)})
	require.NoError(t, err)
	seedAgentContextRow(ctx, t, db, agentID, source, []byte("instruction:"+source), database.WorkspaceAgentContextBodyKindInstructionFile, body)
}

func seedAgentContextRow(ctx context.Context, t *testing.T, db database.Store, agentID uuid.UUID, source string, hash []byte, kind database.WorkspaceAgentContextBodyKind, body []byte) {
	t.Helper()
	now := dbtime.Now()
	_, err := db.UpsertWorkspaceAgentContextSnapshot(ctx, database.UpsertWorkspaceAgentContextSnapshotParams{
		WorkspaceAgentID: agentID, Version: 1, AggregateHash: hash, ReceivedAt: now,
	})
	require.NoError(t, err)
	_, err = db.UpsertWorkspaceAgentContextResource(ctx, database.UpsertWorkspaceAgentContextResourceParams{
		WorkspaceAgentID: agentID, Source: source, BodyKind: kind, Body: body, ContentHash: hash,
		SizeBytes: int64(len(body)), Status: database.WorkspaceAgentContextResourceStatusOk, Now: now,
	})
	require.NoError(t, err)
}

const readSkillsDirective = "read skills: "

type skillRecordedCall struct {
	system      string
	toolResults []string
}

type skillTestHarness struct {
	t      *testing.T
	db     database.Store
	server *chatd.Server
	org    database.Organization
	owner  database.User
	model  database.ChatModelConfig
	mu     sync.Mutex
	calls  []skillRecordedCall
}

func newSkillTestHarness(t *testing.T) *skillTestHarness {
	t.Helper()
	db, ps := dbtestutil.NewDB(t)
	h := &skillTestHarness{t: t, db: db}
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		var call skillRecordedCall
		for _, msg := range req.Messages {
			switch msg.Role {
			case "system":
				call.system += msg.Content + "\n"
			case "tool":
				call.toolResults = append(call.toolResults, msg.Content)
			}
		}
		h.mu.Lock()
		h.calls = append(h.calls, call)
		h.mu.Unlock()
		last := req.Messages[len(req.Messages)-1]
		names, ok := strings.CutPrefix(last.Content, readSkillsDirective)
		if last.Role != "user" || !ok {
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("ok")...)
		}
		var chunk chattest.OpenAIChunk
		for i, name := range strings.Split(names, ",") {
			next := chattest.OpenAIToolCallChunk("read_skill", `{"name":"`+name+`"}`)
			if i == 0 {
				chunk = next
				continue
			}
			tc := next.Choices[0].ToolCalls[0]
			tc.Index = i
			chunk.Choices[0].ToolCalls = append(chunk.Choices[0].ToolCalls, tc)
		}
		return chattest.OpenAIStreamingResponse(chunk)
	})
	h.owner, h.org, h.model = seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)
	authzDB := dbauthz.New(db, rbac.NewStrictCachingAuthorizer(prometheus.NewRegistry()), slogtest.Make(t, &slogtest.Options{IgnoreErrors: true}), coderdtest.AccessControlStorePointer())
	h.server = newActiveTestServer(t, authzDB, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
	})
	return h
}

func (h *skillTestHarness) runTurn(userID, chatID uuid.UUID, opts chatd.CreateOptions, text string) (uuid.UUID, []skillRecordedCall) {
	h.t.Helper()
	ctx := testutil.Context(h.t, testutil.WaitLong)
	subject, _, err := httpmw.UserRBACSubject(dbauthz.AsSystemRestricted(ctx), h.db, userID, rbac.ScopeAll)
	require.NoError(h.t, err)
	userCtx := dbauthz.As(ctx, subject)
	h.mu.Lock()
	before := len(h.calls)
	h.mu.Unlock()
	content := []codersdk.ChatMessagePart{codersdk.ChatMessageText(text)}
	if chatID == uuid.Nil {
		opts.OrganizationID, opts.OwnerID, opts.Title, opts.ModelConfigID, opts.InitialUserContent = h.org.ID, userID, "skills", h.model.ID, content
		chat, err := h.server.CreateChat(userCtx, opts)
		require.NoError(h.t, err)
		chatID = chat.ID
	} else {
		_, err := h.server.SendMessage(userCtx, chatd.SendMessageOptions{ChatID: chatID, CreatedBy: userID, Content: content})
		require.NoError(h.t, err)
	}
	waitForChatProcessed(ctx, h.t, h.db, chatID, h.server)
	chat, err := h.db.GetChatByID(ctx, chatID)
	require.NoError(h.t, err)
	require.NotEqual(h.t, database.ChatStatusError, chat.Status, "last_error=%q", chatLastErrorMessage(chat.LastError))
	h.mu.Lock()
	defer h.mu.Unlock()
	return chatID, append([]skillRecordedCall(nil), h.calls[before:]...)
}

func TestOrganizationAndProjectSkills(t *testing.T) {
	t.Parallel()
	skillMD := func(name, desc, body string) string {
		return "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n" + body + "\n"
	}

	t.Run("OrgSkillsFollowOwnerAccess", func(t *testing.T) {
		t.Parallel()
		h := newSkillTestHarness(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		outsider := dbgen.User(t, h.db, database.User{})
		dbgen.OrganizationMember(t, h.db, database.OrganizationMember{UserID: outsider.ID, OrganizationID: h.org.ID})
		team := dbgen.Group(t, h.db, database.Group{OrganizationID: h.org.ID})
		dbgen.GroupMember(t, h.db, database.GroupMemberTable{UserID: h.owner.ID, GroupID: team.ID})

		everyone := database.ChatACL{h.org.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}
		teamOnly := dbgen.OrganizationSkill(t, h.db, database.Skill{
			OrganizationID: uuid.NullUUID{UUID: h.org.ID, Valid: true}, Name: "team-review", Description: "Team review process",
			Content:  skillMD("team-review", "Team review process", "Team review instructions."),
			GroupACL: database.ChatACL{team.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}, UserACL: database.ChatACL{},
		})
		for _, s := range []struct{ name, desc string }{{"org-wide", "Org-wide process"}, {"org-disabled", "Disabled"}, {"org-manual", "Manual"}} {
			dbgen.OrganizationSkill(t, h.db, database.Skill{
				OrganizationID: uuid.NullUUID{UUID: h.org.ID, Valid: true}, Name: s.name, Description: s.desc, GroupACL: everyone, UserACL: database.ChatACL{},
			})
		}
		_, err := h.db.UpdateOrganizationSkillByOrganizationIDAndName(ctx, database.UpdateOrganizationSkillByOrganizationIDAndNameParams{Enabled: sql.NullBool{Bool: false, Valid: true}, OrganizationID: h.org.ID, Name: "org-disabled"})
		require.NoError(t, err)
		_, err = h.db.UpdateOrganizationSkillByOrganizationIDAndName(ctx, database.UpdateOrganizationSkillByOrganizationIDAndNameParams{ModelInvocable: sql.NullBool{Bool: false, Valid: true}, OrganizationID: h.org.ID, Name: "org-manual"})
		require.NoError(t, err)
		for _, name := range []string{"personal-on", "personal-off", "personal-manual"} {
			_, err := h.db.InsertUserSkill(ctx, database.InsertUserSkillParams{
				ID: uuid.New(), UserID: h.owner.ID, Name: name, Description: "Personal " + name,
				Content: skillMD(name, "Personal "+name, "Personal instructions."), ModelInvocable: sql.NullBool{Bool: name != "personal-manual", Valid: true},
			})
			require.NoError(t, err)
		}
		_, err = h.db.UpdateUserSkillByUserIDAndName(ctx, database.UpdateUserSkillByUserIDAndNameParams{Enabled: sql.NullBool{Bool: false, Valid: true}, UserID: h.owner.ID, Name: "personal-off"})
		require.NoError(t, err)

		memberChatID, calls := h.runTurn(h.owner.ID, uuid.Nil, chatd.CreateOptions{}, readSkillsDirective+"team-review,org-disabled,personal-off,org-manual,personal-manual")
		require.Len(t, calls, 2)
		require.Contains(t, calls[0].system, "- team-review: Team review process\n")
		require.Contains(t, calls[0].system, "- org-wide: Org-wide process\n")
		require.Contains(t, calls[0].system, "- personal-on: Personal personal-on\n")
		for _, hidden := range []string{"org-disabled", "personal-off", "org-manual", "personal-manual"} {
			require.NotContains(t, calls[0].system, hidden)
		}
		require.Contains(t, calls[1].toolResults[0], "Team review instructions.")
		require.Equal(t, []string{`skill "org-disabled" not found`, `skill "personal-off" not found`, `skill "org-manual" not found`, `skill "personal-manual" not found`}, calls[1].toolResults[1:])

		_, calls = h.runTurn(outsider.ID, uuid.Nil, chatd.CreateOptions{}, readSkillsDirective+"org-wide,team-review")
		require.Contains(t, calls[0].system, "- org-wide: Org-wide process\n")
		require.NotContains(t, calls[0].system, "team-review")
		require.Contains(t, calls[1].toolResults[0], "Fixture instructions.")
		require.Equal(t, `skill "team-review" not found`, calls[1].toolResults[1])

		_, err = h.db.UpdateOrganizationSkillACLByID(ctx, database.UpdateOrganizationSkillACLByIDParams{ID: teamOnly.ID, GroupACL: database.ChatACL{}, UserACL: database.ChatACL{}})
		require.NoError(t, err)
		_, calls = h.runTurn(h.owner.ID, memberChatID, chatd.CreateOptions{}, readSkillsDirective+"team-review")
		require.NotContains(t, calls[0].system, "team-review")
		require.Equal(t, `skill "team-review" not found`, calls[1].toolResults[len(calls[1].toolResults)-1])
	})

	t.Run("OrgSkillsFollowMemberPreferences", func(t *testing.T) {
		t.Parallel()
		h := newSkillTestHarness(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		other := dbgen.User(t, h.db, database.User{})
		dbgen.OrganizationMember(t, h.db, database.OrganizationMember{UserID: other.ID, OrganizationID: h.org.ID})
		everyone := database.ChatACL{h.org.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}
		orgSkill := func(name string) database.Skill {
			return dbgen.OrganizationSkill(t, h.db, database.Skill{
				OrganizationID: uuid.NullUUID{UUID: h.org.ID, Valid: true}, Name: name, Description: "Process " + name, GroupACL: everyone, UserACL: database.ChatACL{},
			})
		}
		optedOut := orgSkill("opted-out")
		orgSkill("kept")
		require.NoError(t, h.db.InsertOrganizationMemberDisabledSkill(ctx, database.InsertOrganizationMemberDisabledSkillParams{OrganizationID: h.org.ID, UserID: h.owner.ID, SkillID: optedOut.ID}))

		_, calls := h.runTurn(h.owner.ID, uuid.Nil, chatd.CreateOptions{}, "hello")
		require.Contains(t, calls[0].system, "- opted-out: Process opted-out\n")
		require.Contains(t, calls[0].system, "- kept: Process kept\n")

		_, err := h.db.UpdateOrganizationMembersCanDisableSkills(ctx, database.UpdateOrganizationMembersCanDisableSkillsParams{ID: h.org.ID, MembersCanDisableSkills: true, UpdatedAt: dbtime.Now()})
		require.NoError(t, err)
		_, calls = h.runTurn(h.owner.ID, uuid.Nil, chatd.CreateOptions{}, readSkillsDirective+"opted-out,kept")
		require.NotContains(t, calls[0].system, "opted-out")
		require.Contains(t, calls[0].system, "- kept: Process kept\n")
		require.Equal(t, `skill "opted-out" not found`, calls[1].toolResults[0])
		require.Contains(t, calls[1].toolResults[1], "Fixture instructions.")

		_, calls = h.runTurn(other.ID, uuid.Nil, chatd.CreateOptions{}, readSkillsDirective+"opted-out")
		require.Contains(t, calls[0].system, "- opted-out: Process opted-out\n")

		require.NoError(t, h.db.UpsertOrganizationMemberSkillSettings(ctx, database.UpsertOrganizationMemberSkillSettingsParams{OrganizationID: h.org.ID, UserID: h.owner.ID, AllSkillsDisabled: true}))
		orgSkill("added-later")
		_, calls = h.runTurn(h.owner.ID, uuid.Nil, chatd.CreateOptions{}, "hello")
		for _, name := range []string{"opted-out", "kept", "added-later"} {
			require.NotContains(t, calls[0].system, name)
		}
		_, calls = h.runTurn(other.ID, uuid.Nil, chatd.CreateOptions{}, "hello")
		require.Contains(t, calls[0].system, "- added-later: Process added-later\n")
	})

	t.Run("ProjectSkillsFollowProjectAccess", func(t *testing.T) {
		t.Parallel()
		h := newSkillTestHarness(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		teammate := dbgen.User(t, h.db, database.User{})
		dbgen.OrganizationMember(t, h.db, database.OrganizationMember{UserID: teammate.ID, OrganizationID: h.org.ID, Roles: []string{rbac.RoleOrgAdmin()}})
		project := dbgen.ChatProject(t, h.db, database.ChatProject{OrganizationID: h.org.ID, OwnerID: h.owner.ID})
		require.NoError(t, h.db.UpdateChatProjectACLByID(ctx, database.UpdateChatProjectACLByIDParams{
			ID: project.ID, UserACL: database.ChatACL{teammate.ID.String(): {Permissions: []policy.Action{policy.ActionRead}}}, GroupACL: database.ChatACL{},
		}))
		for _, s := range []struct{ name, desc string }{
			{"project-review", "Project review process"}, {"shared", "Project shared process"},
			{"project-disabled", "Disabled"}, {"project-manual", "Manual"},
		} {
			_, err := h.db.InsertProjectSkill(ctx, database.InsertProjectSkillParams{
				ID: uuid.New(), ProjectID: project.ID, Name: s.name, Description: s.desc,
				Content: skillMD(s.name, s.desc, "Instructions for "+s.name+"."), ModelInvocable: sql.NullBool{Bool: s.name != "project-manual", Valid: true},
			})
			require.NoError(t, err)
		}
		_, err := h.db.UpdateProjectSkillByProjectIDAndName(ctx, database.UpdateProjectSkillByProjectIDAndNameParams{Enabled: sql.NullBool{Bool: false, Valid: true}, ProjectID: project.ID, Name: "project-disabled"})
		require.NoError(t, err)
		insertPersonal := func(userID uuid.UUID, name, desc string) {
			_, err := h.db.InsertUserSkill(testutil.Context(t, testutil.WaitShort), database.InsertUserSkillParams{
				ID: uuid.New(), UserID: userID, Name: name, Description: desc, Content: skillMD(name, desc, "Personal instructions."),
			})
			require.NoError(t, err)
		}
		insertPersonal(h.owner.ID, "shared", "Personal shared process")
		lastResults := func(c skillRecordedCall, n int) []string { return c.toolResults[len(c.toolResults)-n:] }
		inProject := chatd.CreateOptions{ProjectID: uuid.NullUUID{UUID: project.ID, Valid: true}}

		projectChatID, calls := h.runTurn(h.owner.ID, uuid.Nil, inProject, readSkillsDirective+"project-review,project/shared,project-disabled,project-manual")
		require.Contains(t, calls[0].system, "- project-review: Project review process\n")
		require.Contains(t, calls[0].system, "- project/shared: Project shared process\n")
		require.Contains(t, calls[0].system, "- personal/shared: Personal shared process\n")
		require.NotContains(t, calls[0].system, "project-disabled")
		require.NotContains(t, calls[0].system, "project-manual")
		res := lastResults(calls[1], 4)
		require.Contains(t, res[0], "Instructions for project-review.")
		require.Contains(t, res[1], "Instructions for shared.")
		require.Equal(t, []string{`skill "project-disabled" not found`, `skill "project-manual" not found`}, res[2:])

		_, calls = h.runTurn(h.owner.ID, uuid.Nil, chatd.CreateOptions{}, readSkillsDirective+"project-review")
		require.NotContains(t, calls[0].system, "project-review")
		require.Contains(t, calls[0].system, "- shared: Personal shared process\n")
		require.Equal(t, []string{`skill "project-review" not found`}, lastResults(calls[1], 1))

		rootRef := uuid.NullUUID{UUID: projectChatID, Valid: true}
		_, calls = h.runTurn(h.owner.ID, uuid.Nil, chatd.CreateOptions{ParentChatID: rootRef, RootChatID: rootRef}, readSkillsDirective+"project-review")
		require.Contains(t, calls[0].system, "- project-review: Project review process\n")
		require.Contains(t, lastResults(calls[1], 1)[0], "Instructions for project-review.")

		teammateChatID, calls := h.runTurn(teammate.ID, uuid.Nil, inProject, readSkillsDirective+"shared")
		require.Contains(t, calls[0].system, "- shared: Project shared process\n")
		require.Contains(t, lastResults(calls[1], 1)[0], "Instructions for shared.")

		insertPersonal(teammate.ID, "teammate-notes", "Teammate notes")
		require.NoError(t, h.db.UpdateChatProjectACLByID(testutil.Context(t, testutil.WaitShort), database.UpdateChatProjectACLByIDParams{ID: project.ID, UserACL: database.ChatACL{}, GroupACL: database.ChatACL{}}))
		_, calls = h.runTurn(teammate.ID, teammateChatID, chatd.CreateOptions{}, readSkillsDirective+"shared")
		require.NotContains(t, calls[0].system, "Project shared process")
		require.Equal(t, []string{`skill "shared" not found`}, lastResults(calls[1], 1))

		_, err = h.db.DeleteProjectSkillByProjectIDAndName(testutil.Context(t, testutil.WaitShort), database.DeleteProjectSkillByProjectIDAndNameParams{ProjectID: project.ID, Name: "project-review"})
		require.NoError(t, err)
		_, calls = h.runTurn(h.owner.ID, projectChatID, chatd.CreateOptions{}, readSkillsDirective+"project-review")
		require.NotContains(t, calls[0].system, "project-review: Project review process")
		require.Equal(t, []string{`skill "project-review" not found`}, lastResults(calls[1], 1))
	})
}
