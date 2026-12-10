package chatd_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/agent"
	"github.com/coder/coder/v2/agent/agentcontextconfig"
	"github.com/coder/coder/v2/agent/agenttest"
	"github.com/coder/coder/v2/coderd/aibridge"
	"github.com/coder/coder/v2/coderd/aibridgedtest"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatadvisor"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/provisioner/echo"
	"github.com/coder/coder/v2/testutil"
)

type realAgentTestEnv struct {
	client    *codersdk.Client
	expClient *codersdk.ExperimentalClient
	db        database.Store
	user      codersdk.CreateFirstUserResponse
	workspace codersdk.Workspace
	agentID   uuid.UUID
}

func newRealAgentTestEnv(t *testing.T, agentOpts ...func(*agent.Options)) realAgentTestEnv {
	t.Helper()
	client, _, api := coderdtest.NewWithAPI(t, &coderdtest.Options{
		DeploymentValues: coderdtest.DeploymentValues(t), IncludeProvisionerDaemon: true,
	})
	aibridgedtest.StartTestAIBridgeDaemon(t.Context(), t, api, nil)
	user := coderdtest.CreateFirstUser(t, client)
	expClient := codersdk.NewExperimentalClient(client)
	agentToken := uuid.NewString()
	version := coderdtest.CreateTemplateVersion(t, client, user.OrganizationID, &echo.Responses{
		Parse: echo.ParseComplete, ProvisionPlan: echo.PlanComplete, ProvisionApply: echo.ApplyComplete,
		ProvisionGraph: echo.ProvisionGraphWithAgent(agentToken),
	})
	coderdtest.AwaitTemplateVersionJobCompleted(t, client, version.ID)
	tpl := coderdtest.CreateTemplate(t, client, user.OrganizationID, version.ID)
	ws := coderdtest.CreateWorkspace(t, client, tpl.ID)
	coderdtest.AwaitWorkspaceBuildJobCompleted(t, client, ws.LatestBuild.ID)
	_ = agenttest.New(t, client.URL, agentToken, agentOpts...)
	resources := coderdtest.NewWorkspaceAgentWaiter(t, client, ws.ID).Wait()
	return realAgentTestEnv{
		client: client, expClient: expClient, db: api.Database, user: user, workspace: ws,
		agentID: resources[0].Agents[0].ID,
	}
}

func TestChatTemplateTools(t *testing.T) {
	t.Parallel()

	t.Run("AgentsAllowedEnforcement", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		var tplAllowed, tplBlocked database.Template
		var calls atomic.Int32
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch calls.Add(1) {
			case 1:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("list_templates", `{}`))
			case 2:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("read_template", fmt.Sprintf(`{"template_id":%q}`, tplBlocked.ID)))
			case 3:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("read_template", fmt.Sprintf(`{"template_id":%q}`, tplAllowed.ID)))
			case 4:
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("create_workspace", fmt.Sprintf(`{"template_id":%q}`, tplBlocked.ID)))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Done.")...)
			}
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		tplAllowed = dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "allowed", AgentsAllowed: true})
		tplBlocked = dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "blocked", AgentsAllowed: false})
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.CreateWorkspace = func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
				t.Error("CreateWorkspace should not be called for blocked template")
				return codersdk.Workspace{}, database.Chat{}, xerrors.New("unexpected")
			}
		})
		chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "test templates")
		got := waitForTerminalChat(ctx, t, db, chat.ID)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))

		byTool := map[string][]string{}
		for _, p := range chatToolParts(ctx, t, db, chat.ID) {
			if p.Type == codersdk.ChatMessagePartTypeToolResult {
				byTool[p.ToolName] = append(byTool[p.ToolName], string(p.Result))
			}
		}
		require.Len(t, byTool["list_templates"], 1)
		require.Contains(t, byTool["list_templates"][0], tplAllowed.ID.String())
		require.NotContains(t, byTool["list_templates"][0], tplBlocked.ID.String())
		require.Len(t, byTool["read_template"], 2)
		require.Contains(t, byTool["read_template"][0], "not available")
		require.Contains(t, byTool["read_template"][1], tplAllowed.ID.String())
		require.Len(t, byTool["create_workspace"], 1)
		require.Contains(t, byTool["create_workspace"][0], "not available")
	})

	t.Run("AsksUserWhenListTemplatesRequiresSelection", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitLong)
		db, ps := dbtestutil.NewDB(t)
		var tplCode, tplDocker database.Template
		var calls atomic.Int32
		var sawRule, sawReq atomic.Bool
		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch calls.Add(1) {
			case 1:
				if strings.Contains(string(req.RawBody), "follow its next_step") {
					sawRule.Store(true)
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("list_templates", `{}`))
			case 2:
				if listTemplatesResultRequiresUserSelection(req.Messages) {
					sawReq.Store(true)
					return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Which template should I use?")...)
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("create_workspace", fmt.Sprintf(`{"template_id":%q}`, tplCode.ID)))
			default:
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Done.")...)
			}
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		tplCode = dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "code-2", DisplayName: "typescript-alpha", Description: "long desc", AgentsAllowed: true})
		tplDocker = dbgen.Template(t, db, database.Template{OrganizationID: org.ID, CreatedBy: user.ID, Name: "docker", DisplayName: "Docker Containers", Description: "Docker workspaces", AgentsAllowed: true})
		srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			cfg.CreateWorkspace = func(context.Context, uuid.UUID, uuid.UUID, codersdk.CreateWorkspaceRequest) (codersdk.Workspace, database.Chat, error) {
				t.Error("create_workspace should not be called")
				return codersdk.Workspace{}, database.Chat{}, xerrors.New("unexpected")
			}
		})
		chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "Create a workspace.")
		got := waitForTerminalChat(ctx, t, db, chat.ID)
		require.Equal(t, database.ChatStatusWaiting, got.Status, "last_error=%q", chatLastErrorMessage(got.LastError))
		require.True(t, sawRule.Load())
		require.True(t, sawReq.Load())

		var res map[string]any
		require.NoError(t, json.Unmarshal(requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), "list_templates").Result, &res))
		require.Equal(t, chattool.NextStepAskUser, res["next_step"])
		require.NotContains(t, res, "recommended_template_id")
		require.Contains(t, res["templates"], any(map[string]any{"id": tplCode.ID.String(), "name": "code-2", "display_name": "typescript-alpha", "description": "long desc"}))
		require.Contains(t, res["templates"], any(map[string]any{"id": tplDocker.ID.String(), "name": "docker", "display_name": "Docker Containers", "description": "Docker workspaces"}))
		require.False(t, toolResultPartExists(chatToolParts(ctx, t, db, chat.ID), "create_workspace"))
		msgs := chatMessages(ctx, t, db, chat.ID)
		requireTextPart(t, msgs[len(msgs)-1], "Which template should I use?")
	})
}

func TestChatImmediatelyProcessesWithoutTicker(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	firstDone, secondDone := make(chan struct{}), make(chan struct{})
	var reqCount atomic.Int32
	url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		switch reqCount.Add(1) {
		case 1:
			close(firstDone)
		case 2:
			close(secondDone)
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("response")...)
	})
	srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.PendingChatAcquireInterval = time.Hour
		cfg.InFlightChatStaleAfter = testutil.WaitSuperLong
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
	})
	user, org, model := seedChatDependencies(t, db)
	setOpenAIProviderBaseURL(ctx, t, db, url)
	chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "first")
	testutil.TryReceive(ctx, t, firstDone)
	require.NoError(t, chatd.WaitUntilIdleForTest(ctx, srv))
	got, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.Equal(t, database.ChatStatusWaiting, got.Status)

	_, err = srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("second")}})
	require.NoError(t, err)
	testutil.TryReceive(ctx, t, secondDone)
	require.NoError(t, chatd.WaitUntilIdleForTest(ctx, srv))
	require.GreaterOrEqual(t, reqCount.Load(), int32(2))
}

// Not parallel: uses t.Setenv for agent context config.
func TestAgentContextFilesAndSkillsLoadedIntoChat(t *testing.T) {
	fakeHome := t.TempDir()
	t.Setenv("HOME", fakeHome)
	t.Setenv("USERPROFILE", fakeHome)
	instDir, skillsDir := filepath.Join(fakeHome, ".coder"), filepath.Join(fakeHome, ".coder", "skills")
	require.NoError(t, os.MkdirAll(filepath.Join(skillsDir, "my-cool-skill"), 0o755))
	t.Setenv(agentcontextconfig.EnvInstructionsDirs, instDir)
	t.Setenv(agentcontextconfig.EnvInstructionsFile, "AGENTS.md")
	t.Setenv(agentcontextconfig.EnvSkillsDirs, skillsDir)
	t.Setenv(agentcontextconfig.EnvSkillMetaFile, "SKILL.md")
	t.Setenv(agentcontextconfig.EnvMCPConfigFiles, filepath.Join(fakeHome, "nonexistent-mcp.json"))
	require.NoError(t, os.WriteFile(filepath.Join(instDir, "AGENTS.md"), []byte("# Project Rules\nAlways write tests."), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(skillsDir, "my-cool-skill", "SKILL.md"), []byte("---\nname: my-cool-skill\ndescription: A test skill\n---\nDo the cool thing.\n"), 0o600))

	ctx := testutil.Context(t, testutil.WaitSuperLong)
	env := newRealAgentTestEnv(t, agenttest.WithContextConfigFromEnv())
	require.Eventually(t, func() bool {
		pushed, err := env.db.ListWorkspaceAgentContextResources(dbauthz.AsSystemRestricted(ctx), env.agentID)
		return err == nil && len(pushed) >= 2
	}, testutil.WaitSuperLong, testutil.IntervalFast)

	var mu sync.Mutex
	var streamed [][]chattest.OpenAIMessage
	url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("context test")
		}
		mu.Lock()
		streamed = append(streamed, slices.Clone(req.Messages))
		mu.Unlock()
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Got it.")...)
	})
	coderdtest.CreateOpenAICompatChatModel(t, env.expClient, url)
	wsID := env.workspace.ID
	chat, err := env.expClient.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: env.user.OrganizationID, WorkspaceID: &wsID,
		Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: "What are the project rules?"}},
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		got, err := env.expClient.GetChat(ctx, chat.ID)
		return err == nil && (got.Status == codersdk.ChatStatusWaiting || got.Status == codersdk.ChatStatusError)
	}, testutil.WaitSuperLong, testutil.IntervalFast)

	mu.Lock()
	require.NotEmpty(t, streamed)
	first := streamed[0]
	mu.Unlock()
	var allSys string
	planCount, standalonePlan := 0, 0
	for _, m := range first {
		if m.Role != "system" {
			continue
		}
		allSys += m.Content + "\n"
		planCount += strings.Count(m.Content, "<plan-file-path>\nYour plan file path for this chat is:")
		trimmed := strings.TrimSpace(m.Content)
		if strings.HasPrefix(trimmed, "<plan-file-path>") && strings.HasSuffix(trimmed, "</plan-file-path>") {
			standalonePlan++
		}
	}
	for _, want := range []string{"<workspace-context>", "Always write tests.", "AGENTS.md", "<available-skills>", "my-cool-skill", "A test skill", "<plan-file-path>", "PLAN-" + chat.ID.String() + ".md", "Do not use " + strings.TrimRight(fakeHome, "/") + "/PLAN.md."} {
		require.Contains(t, allSys, want)
	}
	require.Equal(t, 1, planCount)
	require.Zero(t, standalonePlan)
}

func TestInterruptChatCancelsToolCallsOnAgent(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitSuperLong)
	env := newRealAgentTestEnv(t)
	writtenPath := filepath.Join(t.TempDir(), "written.txt")
	writeArgs, err := json.Marshal(map[string]string{"path": writtenPath, "content": "hello"})
	require.NoError(t, err)
	execArgs, err := json.Marshal(map[string]string{"command": "sleep 300", "timeout": "10m"})
	require.NoError(t, err)

	var calls atomic.Int32
	url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		if calls.Add(1) > 1 {
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		}
		chunk := chattest.OpenAIToolCallChunk("write_file", string(writeArgs))
		ec := chattest.OpenAIToolCallChunk("execute", string(execArgs)).Choices[0].ToolCalls[0]
		ec.Index = 1
		chunk.Choices[0].ToolCalls = append(chunk.Choices[0].ToolCalls, ec)
		return chattest.OpenAIStreamingResponse(chunk)
	})
	coderdtest.CreateOpenAICompatChatModel(t, env.expClient, url)
	wsID := env.workspace.ID
	chat, err := env.expClient.CreateChat(ctx, codersdk.CreateChatRequest{
		OrganizationID: env.user.OrganizationID, WorkspaceID: &wsID,
		Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: "Write and run."}},
	})
	require.NoError(t, err)
	testutil.Eventually(ctx, t, func(context.Context) bool { _, err := os.Stat(writtenPath); return err == nil }, testutil.IntervalFast)
	conn := dialAgentForChat(ctx, t, env.client, env.agentID, chat.ID)
	_ = awaitRunningChatProcess(ctx, t, conn)
	_, err = env.expClient.InterruptChat(ctx, chat.ID)
	require.NoError(t, err)
	testutil.Eventually(ctx, t, func(ctx context.Context) bool {
		got, err := env.expClient.GetChat(ctx, chat.ID)
		return err == nil && got.Status == codersdk.ChatStatusWaiting
	}, testutil.IntervalFast)

	msgs, err := env.expClient.GetChatMessages(ctx, chat.ID, nil)
	require.NoError(t, err)
	results := map[string]codersdk.ChatMessagePart{}
	for _, m := range msgs.Messages {
		for _, p := range m.Content {
			if p.Type == codersdk.ChatMessagePartTypeToolResult {
				results[p.ToolName] = p
			}
		}
	}
	require.Len(t, results, 2)
	require.False(t, results["write_file"].IsError)
	require.JSONEq(t, `{"ok":true}`, string(results["write_file"].Result))
	require.False(t, results["execute"].IsError)
	require.JSONEq(t, `{"canceled":true,"error":"tool call was canceled while running","exit_code":-1,"success":false}`, string(results["execute"].Result))
}

func TestEditMessageCancelsToolCallsOnAgent(t *testing.T) {
	t.Skip("flaky until PLAT-717: the agent netstack drops a SYN that reuses a source port it holds in TIME_WAIT")
	t.Parallel()
	env := newRealAgentTestEnv(t)
	type agentProcess struct {
		conn workspacesdk.AgentConn
		id   string
	}
	type modelRequest struct {
		body       string
		process    workspacesdk.ProcessOutputResponse
		processErr error
	}
	type editCase struct {
		name              string
		dynamicTools      []string
		prompt, edited    string
		executeChunk      chattest.OpenAIChunk
		editedTurnRequest chan modelRequest
		deletedProcess    atomic.Pointer[agentProcess]
	}
	cases := []*editCase{{name: "Baseline"}, {name: "DynamicToolNamedExecute", dynamicTools: []string{"execute"}}}
	for _, tc := range cases {
		tc.prompt, tc.edited = "Run for "+tc.name+".", "Say done for "+tc.name+"."
		execArgs, err := json.Marshal(map[string]string{"command": "sleep 300", "timeout": "10m"})
		require.NoError(t, err)
		tc.executeChunk = chattest.OpenAIToolCallChunk("execute", string(execArgs))
		tc.editedTurnRequest = make(chan modelRequest, 1)
	}
	url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		body := string(req.RawBody)
		for _, tc := range cases {
			if strings.Contains(body, tc.edited) {
				got := modelRequest{body: body}
				p := tc.deletedProcess.Load()
				got.process, got.processErr = p.conn.ProcessOutput(req.Context(), p.id, nil)
				select {
				case tc.editedTurnRequest <- got:
				default:
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
			}
			if strings.Contains(body, tc.prompt) {
				return chattest.OpenAIStreamingResponse(tc.executeChunk)
			}
		}
		return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("unexpected")...)
	})
	coderdtest.CreateOpenAICompatChatModel(t, env.expClient, url)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitSuperLong)
			var dyn []codersdk.DynamicTool
			for _, n := range tc.dynamicTools {
				dyn = append(dyn, codersdk.DynamicTool{Name: n, Description: "client " + n, InputSchema: json.RawMessage(`{"type":"object","properties":{}}`)})
			}
			wsID := env.workspace.ID
			chat, err := env.expClient.CreateChat(ctx, codersdk.CreateChatRequest{
				OrganizationID: env.user.OrganizationID, WorkspaceID: &wsID, UnsafeDynamicTools: dyn,
				Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: tc.prompt}},
			})
			require.NoError(t, err)
			conn := dialAgentForChat(ctx, t, env.client, env.agentID, chat.ID)
			proc := awaitRunningChatProcess(ctx, t, conn)
			provCallID := tc.executeChunk.Choices[0].ToolCalls[0].ID
			msgs, err := env.expClient.GetChatMessages(ctx, chat.ID, nil)
			require.NoError(t, err)
			var userMsgID, asstMsgID int64
			for _, m := range msgs.Messages {
				if m.Role == codersdk.ChatMessageRoleUser && userMsgID == 0 {
					userMsgID = m.ID
				}
				for _, p := range m.Content {
					if p.Type == codersdk.ChatMessagePartTypeToolCall && p.ToolCallID == provCallID {
						asstMsgID = m.ID
					}
				}
			}
			require.Equal(t, chattool.ToolCallID(chat.ID, asstMsgID, provCallID).String(), proc.ID)
			tc.deletedProcess.Store(&agentProcess{conn: conn, id: proc.ID})
			_, err = env.expClient.EditChatMessage(ctx, chat.ID, userMsgID, codersdk.EditChatMessageRequest{
				Content: []codersdk.ChatInputPart{{Type: codersdk.ChatInputPartTypeText, Text: tc.edited}},
			})
			require.NoError(t, err)
			edited := testutil.RequireReceive(ctx, t, tc.editedTurnRequest)
			testutil.Eventually(ctx, t, func(ctx context.Context) bool {
				got, err := env.expClient.GetChat(ctx, chat.ID)
				return err == nil && got.Status == codersdk.ChatStatusWaiting
			}, testutil.IntervalFast)
			require.NoError(t, edited.processErr)
			require.False(t, edited.process.Running)
			require.True(t, edited.process.Canceled)
			require.NotContains(t, edited.body, tc.prompt)
			require.NotContains(t, edited.body, provCallID)
		})
	}
}

func TestEditMessageOverrides(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	replica := newTestServer(t, db, ps, uuid.New())
	user, org, modelA := seedChatDependencies(t, db)
	modelB := insertChatModelConfigWithCallConfig(t, db, user.ID, "openai", "gpt-4o-mini-edit-"+uuid.NewString(), codersdk.ChatModelCallConfig{})

	newChat := func(ctx context.Context, t *testing.T, effort *string) (database.Chat, int64) {
		t.Helper()
		c, err := replica.CreateChat(ctx, chatd.CreateOptions{
			OwnerID: user.ID, OrganizationID: org.ID, Title: t.Name(), ModelConfigID: modelA.ID, ReasoningEffort: effort,
			InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("original")},
		})
		require.NoError(t, err)
		msgs := chatMessages(ctx, t, db, c.ID)
		require.Len(t, msgs, 1)
		return c, msgs[0].ID
	}

	for _, tc := range []struct {
		name      string
		modelID   uuid.UUID
		initEff   *string
		editEff   *string
		wantModel uuid.UUID
		wantEff   string
		wantErr   error
	}{
		{name: "ModelOverride", modelID: modelB.ID, wantModel: modelB.ID},
		{name: "PreservesModel", wantModel: modelA.ID},
		{name: "PreservesReasoningEffort", initEff: new("low"), wantModel: modelA.ID, wantEff: "low"},
		{name: "OverridesReasoningEffort", initEff: new("low"), editEff: new("high"), wantModel: modelA.ID, wantEff: "high"},
		{name: "RejectsUnknownModel", modelID: uuid.New(), wantModel: modelA.ID, wantErr: chatd.ErrInvalidModelConfigID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			chat, msgID := newChat(ctx, t, tc.initEff)
			res, err := replica.EditMessage(ctx, chatd.EditMessageOptions{
				ChatID: chat.ID, EditedMessageID: msgID, ModelConfigID: tc.modelID, ReasoningEffort: tc.editEff,
				Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("edited")},
			})
			stored, getErr := db.GetChatByID(ctx, chat.ID)
			require.NoError(t, getErr)
			require.Equal(t, tc.wantModel, stored.LastModelConfigID)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Equal(t, msgID, chatMessages(ctx, t, db, chat.ID)[0].ID)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantModel, res.Message.ModelConfigID.UUID)
			if tc.wantEff != "" {
				require.Equal(t, database.ChatReasoningEffort(tc.wantEff), res.Message.ReasoningEffort.ChatReasoningEffort)
				require.Equal(t, database.ChatReasoningEffort(tc.wantEff), stored.LastReasoningEffort.ChatReasoningEffort)
			}
		})
	}
}

func TestQueuedMessageResolutionAndPromotion(t *testing.T) {
	t.Parallel()

	for _, interrupt := range []bool{false, true} {
		name := "Completion/TurnCompletion"
		if interrupt {
			name = "Completion/InterruptionCompletion"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db, ps := dbtestutil.NewDB(t)
			ctx := testutil.Context(t, testutil.WaitSuperLong)
			started, allowFinish := make(chan struct{}), make(chan struct{})
			var reqCount atomic.Int32
			url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				if reqCount.Add(1) == 1 {
					ch := make(chan chattest.OpenAIChunk, 1)
					go func() {
						defer close(ch)
						select {
						case <-started:
						default:
							close(started)
						}
						if interrupt {
							<-req.Context().Done()
							return
						}
						<-allowFinish
						ch <- chattest.OpenAITextChunks("first done")[0]
					}()
					return chattest.OpenAIResponse{StreamingChunks: ch}
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("second done")...)
			})
			srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
			})
			user, org, localDefault := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
			chatModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{AIProviderID: localDefault.AIProviderID, OrganizationID: org.ID})
			foreignModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})
			chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, chatModel.ID, "first")
			testutil.TryReceive(ctx, t, started)
			disableChatModelConfig(t, db, chatModel)
			insertQueuedMessage(ctx, t, db, chat.ID, user.ID, foreignModel.ID, "queued")
			if interrupt {
				cur, err := db.GetChatByID(ctx, chat.ID)
				require.NoError(t, err)
				_, _, err = srv.InterruptChat(ctx, cur)
				require.NoError(t, err)
			} else {
				close(allowFinish)
			}
			waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
			var qMsg database.ChatMessage
			for _, m := range chatMessages(ctx, t, db, chat.ID) {
				if m.Role == database.ChatMessageRoleUser && messageText(t, m) == "queued" {
					qMsg = m
				}
			}
			require.NotZero(t, qMsg.ID)
			require.Equal(t, localDefault.ID, qMsg.ModelConfigID.UUID)
		})
	}

	t.Run("Promotion/ExplicitAndErrorSendAndNoLocalDefaultAndReasoningEffort", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		srv := newTestServer(t, db, ps, uuid.New())
		ctx := testutil.Context(t, testutil.WaitLong)
		user, org, localDefault := seedChatDependencies(t, db)
		foreignModel := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{})

		// ExplicitPromotion
		c1 := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: foreignModel.ID, Status: database.ChatStatusError})
		q1 := insertQueuedMessage(ctx, t, db, c1.ID, user.ID, foreignModel.ID, "queued")
		require.NoError(t, srv.PromoteQueued(ctx, chatd.PromoteQueuedOptions{ChatID: c1.ID, QueuedMessageID: q1.ID}))
		require.Equal(t, localDefault.ID, requireDeliveredQueuedMessage(ctx, t, db, c1.ID, q1.ID).ModelConfigID.UUID)

		// ErrorStateSendPromotion
		c2 := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: foreignModel.ID, Status: database.ChatStatusError})
		insertQueuedMessage(ctx, t, db, c2.ID, user.ID, foreignModel.ID, "queued")
		res2, err := srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: c2.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("new")}, BusyBehavior: chatd.SendMessageBusyBehaviorQueue})
		require.NoError(t, err)
		require.Equal(t, localDefault.ID, res2.InsertedMessages[len(res2.InsertedMessages)-1].ModelConfigID.UUID)

		// NoLocalDefaultKeepsQueuedRow
		u3, o3 := dbgen.User(t, db, database.User{}), dbgen.Organization(t, db, database.Organization{})
		c3 := dbgen.Chat(t, db, database.Chat{OrganizationID: o3.ID, OwnerID: u3.ID, LastModelConfigID: foreignModel.ID, Status: database.ChatStatusError})
		q3 := insertQueuedMessage(ctx, t, db, c3.ID, u3.ID, foreignModel.ID, "queued")
		require.ErrorIs(t, srv.PromoteQueued(ctx, chatd.PromoteQueuedOptions{ChatID: c3.ID, QueuedMessageID: q3.ID}), chatd.ErrNoDefaultChatModelConfig)
		rows, err := db.GetChatQueuedMessages(ctx, c3.ID)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Empty(t, chatMessages(ctx, t, db, c3.ID))

		// PromoteQueuedPreservesReasoningEffort
		c4 := dbgen.Chat(t, db, database.Chat{OrganizationID: org.ID, OwnerID: user.ID, LastModelConfigID: localDefault.ID, Status: database.ChatStatusError})
		content, err := chatprompt.MarshalParts([]codersdk.ChatMessagePart{codersdk.ChatMessageText("queued")})
		require.NoError(t, err)
		q4, err := db.InsertChatQueuedMessageWithCreator(ctx, database.InsertChatQueuedMessageWithCreatorParams{
			ChatID: c4.ID, Content: content.RawMessage, ModelConfigID: uuid.NullUUID{UUID: localDefault.ID, Valid: true},
			ReasoningEffort: database.NullChatReasoningEffort{ChatReasoningEffort: database.ChatReasoningEffortHigh, Valid: true},
			CreatedBy:       user.ID, BusyBehavior: database.ChatBusyBehaviorQueue,
		})
		require.NoError(t, err)
		require.NoError(t, srv.PromoteQueued(ctx, chatd.PromoteQueuedOptions{ChatID: c4.ID, QueuedMessageID: q4.ID}))
		d4 := requireDeliveredQueuedMessage(ctx, t, db, c4.ID, q4.ID)
		require.Equal(t, database.ChatReasoningEffortHigh, d4.ReasoningEffort.ChatReasoningEffort)
		s4, err := db.GetChatByID(ctx, c4.ID)
		require.NoError(t, err)
		require.Equal(t, database.ChatReasoningEffortHigh, s4.LastReasoningEffort.ChatReasoningEffort)
	})
}

func TestAdvisor(t *testing.T) {
	t.Parallel()

	t.Run("HappyPath_RootChat", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		const advisorReply = "break the problem into smaller pieces first"
		const advisorReasoning = "advisor-only reasoning: compare the refactoring risks"
		advisorDeltas := []string{"break the problem ", "into smaller pieces first"}

		var streamCount atomic.Int32
		var callsMu sync.Mutex
		var advisorSeen atomic.Bool
		var firstMsgs, advisorMsgs, finalMsgs []chattest.OpenAIMessage
		var liveMu sync.Mutex
		var liveDeltas, liveAdvisorReasoning, liveAsstReasoning []string
		liveCaptured := func() bool {
			liveMu.Lock()
			defer liveMu.Unlock()
			return slices.Equal(advisorDeltas, liveDeltas) && slices.Equal([]string{advisorReasoning}, liveAdvisorReasoning)
		}

		url := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse("title")
			}
			switch streamCount.Add(1) {
			case 1:
				require.True(t, slices.ContainsFunc(req.Tools, func(tl chattest.OpenAITool) bool { return tl.Function.Name == chatadvisor.ToolName }))
				callsMu.Lock()
				firstMsgs = slices.Clone(req.Messages)
				callsMu.Unlock()
				ch := chattest.OpenAIToolCallChunk("advisor", `{"question":"how should I approach this refactor?"}`)
				ch.Choices[0].ToolCalls[0].ID = "advisor-happy-path-call"
				return chattest.OpenAIStreamingResponse(ch)
			case 2:
				require.Empty(t, req.Tools)
				callsMu.Lock()
				advisorMsgs = slices.Clone(req.Messages)
				callsMu.Unlock()
				advisorSeen.Store(true)
				ch := make(chan chattest.OpenAIChunk)
				go func() {
					defer close(ch)
					ch <- chattest.OpenAIChunk{Choices: []chattest.OpenAIChunkChoice{{ReasoningDelta: advisorReasoning}}}
					for _, c := range chattest.OpenAITextChunks(advisorDeltas...) {
						ch <- c
					}
					deadline := time.NewTimer(testutil.WaitLong)
					defer deadline.Stop()
					for !liveCaptured() {
						select {
						case <-deadline.C:
							return
						case <-time.After(testutil.IntervalFast):
						}
					}
				}()
				return chattest.OpenAIResponse{StreamingChunks: ch}
			default:
				callsMu.Lock()
				finalMsgs = slices.Clone(req.Messages)
				callsMu.Unlock()
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("acknowledged")...)
			}
		})
		user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", url)
		seedAdvisorConfig(ctx, t, db, codersdk.AdvisorConfig{Enabled: true, MaxUsesPerRun: 3, MaxOutputTokens: 16384})
		srv := newTestServer(t, db, ps, uuid.New(), func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url))
		})
		chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "help me refactor this module")
		_, liveEvents, cancelLive, ok := srv.Subscribe(ctx, chat.ID, nil, 0, 0)
		require.True(t, ok)
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-ctx.Done():
					return
				case ev, ok := <-liveEvents:
					if !ok {
						return
					}
					if ev.Type != codersdk.ChatStreamEventTypeMessagePart || ev.MessagePart == nil {
						continue
					}
					p := ev.MessagePart.Part
					liveMu.Lock()
					if ev.MessagePart.Role == codersdk.ChatMessageRoleAssistant && p.Type == codersdk.ChatMessagePartTypeReasoning {
						liveAsstReasoning = append(liveAsstReasoning, p.Text)
					}
					if ev.MessagePart.Role == codersdk.ChatMessageRoleTool && p.Type == codersdk.ChatMessagePartTypeToolResult && p.ToolName == chatadvisor.ToolName && p.ToolCallID == "advisor-happy-path-call" {
						if p.ResultDelta != "" {
							liveDeltas = append(liveDeltas, p.ResultDelta)
						}
						if p.ReasoningDelta != "" {
							liveAdvisorReasoning = append(liveAdvisorReasoning, p.ReasoningDelta)
						}
					}
					liveMu.Unlock()
				}
			}
		}()
		srv.Start()
		require.Eventually(t, func() bool {
			got, err := db.GetChatByID(ctx, chat.ID)
			return err == nil && (got.Status == database.ChatStatusWaiting || got.Status == database.ChatStatusError) && streamCount.Load() >= 3
		}, testutil.WaitLong, testutil.IntervalFast)

		callsMu.Lock()
		fMsgs, aMsgs, finMsgs := slices.Clone(firstMsgs), slices.Clone(advisorMsgs), slices.Clone(finalMsgs)
		callsMu.Unlock()
		require.True(t, advisorSeen.Load())
		require.True(t, slices.ContainsFunc(fMsgs, func(m chattest.OpenAIMessage) bool {
			return strings.Contains(m.Content, chatadvisor.ParentGuidanceBlock)
		}))
		require.True(t, slices.ContainsFunc(aMsgs, func(m chattest.OpenAIMessage) bool {
			return strings.Contains(m.Content, "how should I approach this refactor?")
		}))
		require.True(t, slices.ContainsFunc(aMsgs, func(m chattest.OpenAIMessage) bool {
			return m.Role == "user" && strings.Contains(m.Content, "help me refactor this module")
		}))
		for _, m := range aMsgs {
			require.NotContains(t, m.Content, chatadvisor.ParentGuidanceBlock)
			require.NotContains(t, m.Content, "did not receive a result")
		}
		require.True(t, slices.ContainsFunc(aMsgs, func(m chattest.OpenAIMessage) bool {
			return strings.Contains(m.Content, "ran the advisor tool") && strings.Contains(m.Content, "Result: pending")
		}))
		require.True(t, slices.ContainsFunc(finMsgs, func(m chattest.OpenAIMessage) bool {
			return m.Role == "tool" && strings.Contains(m.Content, advisorReply)
		}))
		for _, m := range finMsgs {
			require.NotContains(t, m.Content, advisorReasoning)
		}

		require.Eventually(t, liveCaptured, testutil.WaitLong, testutil.IntervalFast)
		cancelLive()
		<-done
		liveMu.Lock()
		require.Equal(t, advisorDeltas, liveDeltas)
		require.Equal(t, []string{advisorReasoning}, liveAdvisorReasoning)
		require.Empty(t, liveAsstReasoning)
		liveMu.Unlock()
		for _, m := range chatMessages(ctx, t, db, chat.ID) {
			require.NotContains(t, string(m.Content.RawMessage), "reasoning_delta")
			require.NotContains(t, string(m.Content.RawMessage), advisorReasoning)
			require.NotContains(t, string(m.Content.RawMessage), "result_delta")
		}
		res := requireToolResultPart(t, chatToolParts(ctx, t, db, chat.ID), chatadvisor.ToolName)
		require.False(t, res.IsError)
		require.Contains(t, string(res.Result), advisorReply)
	})

	t.Run("MaxUsesPerTurn", func(t *testing.T) {
		t.Parallel()
		db, ps := dbtestutil.NewDB(t)
		ctx := testutil.Context(t, testutil.WaitLong)
		advisorCall := func(in int) chattest.AnthropicResponse {
			chunks := chattest.AnthropicToolCallChunks(chatadvisor.ToolName, `{"question":"what next?"}`)
			for i := range chunks {
				if chunks[i].Type == "message_start" {
					chunks[i].Message.Usage = map[string]int{"input_tokens": in}
				}
			}
			return chattest.AnthropicStreamingResponse(chunks...)
		}
		var parentCalls, adviceCalls, compactions atomic.Int32
		url := chattest.NewAnthropic(t, func(req *chattest.AnthropicRequest) chattest.AnthropicResponse {
			if !req.Stream {
				return chattest.AnthropicNonStreamingResponse("title")
			}
			if isCompactionPrompt(t, req) {
				compactions.Add(1)
				return anthropicCompactionResponse(t, req, "advisor quota summary")
			}
			if len(req.Tools) == 0 {
				if parentCalls.Load() == 1 {
					return chattest.AnthropicResponse{Error: &chattest.ErrorResponse{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "rejected"}}
				}
				adviceCalls.Add(1)
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("advice")...)
			}
			switch parentCalls.Add(1) {
			case 1, 3, 5:
				return advisorCall(10)
			case 2:
				return advisorCall(80)
			default:
				return chattest.AnthropicStreamingResponse(chattest.AnthropicTextChunks("done")...)
			}
		})
		user, org, model := seedAnthropicChatDependencies(t, db, url)
		model = updateChatModelCompressionThreshold(t, db, model, 100, 70)
		seedAdvisorConfig(ctx, t, db, codersdk.AdvisorConfig{MaxUsesPerRun: 1, MaxOutputTokens: 1024})
		srv := newTestServer(t, db, ps, uuid.New(), func(cfg *chatd.Config) {
			cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, url, chattest.WithPreservePath()))
		})
		chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, model.ID, "plan")
		srv.Start()
		waitTurn := func(min int32) {
			require.Eventually(t, func() bool {
				c, err := db.GetChatByID(ctx, chat.ID)
				return err == nil && c.Status == database.ChatStatusWaiting && parentCalls.Load() >= min
			}, testutil.WaitLong, testutil.IntervalFast)
		}
		waitTurn(4)
		require.EqualValues(t, 1, compactions.Load())
		require.EqualValues(t, 1, adviceCalls.Load())
		_, err := srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText("continue")}})
		require.NoError(t, err)
		waitTurn(6)
		require.EqualValues(t, 2, adviceCalls.Load())

		msgs := chatMessages(ctx, t, db, chat.ID)
		summaryID := compressedChatSummarizedMessages(t, msgs).results[0].ID
		type outcome struct {
			rt           chatadvisor.ResultType
			afterSummary bool
		}
		var outcomes []outcome
		for _, m := range msgs {
			if m.Role != database.ChatMessageRoleTool || m.Compressed {
				continue
			}
			parts, err := chatprompt.ParseContent(m)
			require.NoError(t, err)
			for _, p := range parts {
				if p.Type == codersdk.ChatMessagePartTypeToolResult && p.ToolName == chatadvisor.ToolName {
					var r chatadvisor.AdvisorResult
					require.NoError(t, json.Unmarshal(p.Result, &r))
					outcomes = append(outcomes, outcome{r.Type, m.ID > summaryID})
				}
			}
		}
		require.Equal(t, []outcome{
			{chatadvisor.ResultTypeError, false},
			{chatadvisor.ResultTypeAdvice, false},
			{chatadvisor.ResultTypeLimitReached, true},
			{chatadvisor.ResultTypeAdvice, true},
		}, outcomes)
	})
}

func TestProviderSwitchSanitizesAndRestoresPEToolHistory(t *testing.T) {
	t.Parallel()
	db, ps := dbtestutil.NewDB(t)
	ctx := testutil.Context(t, testutil.WaitLong)
	user := dbgen.User(t, db, database.User{})
	org := dbgen.Organization(t, db, database.Organization{})
	dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: org.ID})

	const peID = "pe_switch_test_id"
	chanA, chanB := make(chan string, 4), make(chan string, 4)
	mkSrv := func(ch chan string, reply string) (string, database.ChatProvider, database.ChatModelConfig) {
		u := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
			if !req.Stream {
				return chattest.OpenAINonStreamingResponse(`{"title":"switch"}`)
			}
			ch <- string(req.RawBody)
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks(reply)...)
		})
		cp := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai-compat", BaseUrl: u})
		m := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{Model: "gpt-4o-mini", DisplayName: reply, Enabled: true, AIProviderID: uuid.NullUUID{UUID: cp.ID, Valid: true}, OrganizationID: org.ID})
		return u, cp, m
	}
	uA, cpA, mA := mkSrv(chanA, "answer A")
	uB, cpB, mB := mkSrv(chanB, "answer B")
	srv := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		pA, err := db.GetAIProviderByID(ctx, cpA.ID)
		require.NoError(t, err)
		pB, err := db.GetAIProviderByID(ctx, cpB.ID)
		require.NoError(t, err)
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(providerRoutedTransportFactory{
			routes: map[string]aibridge.TransportFactory{pA.Name: chattest.NewMockAIBridgeTransport(t, uA), pB.Name: chattest.NewMockAIBridgeTransport(t, uB)},
		})
	})
	chat := createChatThroughServer(ctx, t, db, srv, org.ID, user.ID, mA.ID, "hello")
	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	insertChatMessageParts(ctx, t, db, chat.ID, database.ChatMessageRoleAssistant, mA.ID, uuid.Nil, []codersdk.ChatMessagePart{
		{Type: codersdk.ChatMessagePartTypeToolCall, ToolCallID: peID, ToolName: "web_search", Args: json.RawMessage(`{"query":"coder"}`), ProviderExecuted: true},
		{Type: codersdk.ChatMessagePartTypeToolResult, ToolCallID: peID, ToolName: "web_search", Result: json.RawMessage(`"search results"`), ProviderExecuted: true},
		codersdk.ChatMessageText("here is the answer"),
	})
	for _, turn := range []struct {
		m uuid.UUID
		t string
	}{{mB.ID, "continue with B"}, {mA.ID, "back to A"}} {
		_, err := srv.SendMessage(ctx, chatd.SendMessageOptions{ChatID: chat.ID, CreatedBy: user.ID, ModelConfigID: turn.m, Content: []codersdk.ChatMessagePart{codersdk.ChatMessageText(turn.t)}})
		require.NoError(t, err)
		waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)
	}
	require.True(t, slices.ContainsFunc(chatToolParts(ctx, t, db, chat.ID), func(p codersdk.ChatMessagePart) bool { return p.ProviderExecuted && p.ToolCallID == peID }))
	_ = testutil.TryReceive(ctx, t, chanA)
	require.NotContains(t, testutil.TryReceive(ctx, t, chanB), peID)
	require.Contains(t, testutil.TryReceive(ctx, t, chanA), peID)
}
