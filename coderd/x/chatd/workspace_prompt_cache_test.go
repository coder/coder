package chatd_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
	"github.com/coder/coder/v2/provisionersdk/proto"
	"github.com/coder/coder/v2/testutil"
)

// TestWorkspaceStopStartKeepsPromptPrefixStable drives a chat through
// stop_workspace and start_workspace, where the new agent has not pushed a
// context snapshot yet, and checks that the tools and system messages do not
// change.
func TestWorkspaceStopStartKeepsPromptPrefixStable(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)

	var (
		mu       sync.Mutex
		requests []*chattest.OpenAIRequest
	)
	openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
		if !req.Stream {
			return chattest.OpenAINonStreamingResponse("title")
		}
		mu.Lock()
		defer mu.Unlock()
		requests = append(requests, req)
		switch len(requests) {
		case 1:
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("stop_workspace", `{}`))
		case 2:
			return chattest.OpenAIStreamingResponse(chattest.OpenAIToolCallChunk("start_workspace", `{}`))
		default:
			return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("done")...)
		}
	})
	user, org, model := seedChatDependenciesWithProvider(t, db, "openai-compat", openAIURL)

	start := func(ws database.WorkspaceTable, buildNumber int32) dbfake.WorkspaceResponse {
		resp := dbfake.WorkspaceBuild(t, db, ws).
			Seed(database.WorkspaceBuild{BuildNumber: buildNumber}).
			WithAgent(func(agents []*proto.Agent) []*proto.Agent {
				agents[0].OperatingSystem = "linux"
				agents[0].Directory = "/home/coder/project"
				return agents
			}).Do()
		require.NoError(t, db.UpdateWorkspaceAgentLifecycleStateByID(ctx, database.UpdateWorkspaceAgentLifecycleStateByIDParams{
			ID:             resp.Agents[0].ID,
			LifecycleState: database.WorkspaceAgentLifecycleStateReady,
		}))
		return resp
	}
	first := start(database.WorkspaceTable{OwnerID: user.ID, OrganizationID: org.ID}, 1)
	seedAgentInstructionContext(ctx, t, db, first.Agents[0].ID, "/home/coder/project/AGENTS.md", "Always run go test.")

	mockConn := agentconnmock.NewMockAgentConn(gomock.NewController(t))
	mockConn.EXPECT().SetExtraHeaders(gomock.Any()).AnyTimes()

	server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
		cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
		cfg.AgentConn = func(context.Context, uuid.UUID) (workspacesdk.AgentConn, func(), error) {
			return mockConn, func() {}, nil
		}
		cfg.BuildWorkspace = func(_ context.Context, _, _ uuid.UUID, req codersdk.CreateWorkspaceBuildRequest) (codersdk.WorkspaceBuild, error) {
			if req.Transition == codersdk.WorkspaceTransitionStart {
				return codersdk.WorkspaceBuild{ID: start(first.Workspace, 3).Build.ID}, nil
			}
			stopped := dbfake.WorkspaceBuild(t, db, first.Workspace).
				Seed(database.WorkspaceBuild{BuildNumber: 2, Transition: database.WorkspaceTransitionStop}).Do()
			return codersdk.WorkspaceBuild{ID: stopped.Build.ID}, nil
		}
	})

	chat, err := server.CreateChat(ctx, chatd.CreateOptions{
		OrganizationID:     org.ID,
		OwnerID:            user.ID,
		WorkspaceID:        uuid.NullUUID{UUID: first.Workspace.ID, Valid: true},
		BuildID:            uuid.NullUUID{UUID: first.Build.ID, Valid: true},
		AgentID:            uuid.NullUUID{UUID: first.Agents[0].ID, Valid: true},
		Title:              "stop-start-prefix",
		ModelConfigID:      model.ID,
		InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("restart the workspace")},
	})
	require.NoError(t, err)
	waitForChatStatus(ctx, t, db, chat.ID, database.ChatStatusWaiting)

	final, err := db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.NotEqual(t, first.Agents[0].ID, final.AgentID.UUID, "the chat must have moved to the restarted agent")

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, requests, 3, "before the stop, after the stop, after the start")
	system := func(req *chattest.OpenAIRequest) string {
		var text string
		for _, msg := range req.Messages {
			if msg.Role == "system" {
				text += msg.Content + "\n"
			}
		}
		return text
	}
	before := system(requests[0])
	for _, want := range []string{
		"Operating System: linux",
		"Working Directory: /home/coder/project",
		"Always run go test.",
		chattool.PlanFileNameForChat(chat.ID),
	} {
		require.Contains(t, before, want)
	}
	for _, req := range requests[1:] {
		require.Equal(t, requests[0].Tools, req.Tools)
		require.Equal(t, before, system(req))
	}
}
