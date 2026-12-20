package coderd_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/coderdtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbauthz"
	"github.com/coder/coder/v2/coderd/database/dbfake"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
	"github.com/coder/serpent"
)

const workspaceApprovalHookSecret = "test-hook-secret-32-bytes-minimum!!"

func TestWorkspaceContextApprovalDeploymentValidation(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		change    func(*codersdk.DeploymentValues)
		wantError string
	}{
		{name: "Valid"},
		{name: "ExperimentDisabled", change: func(v *codersdk.DeploymentValues) { v.Experiments = nil }, wantError: "requires the agent-lifecycle-hooks experiment"},
		{name: "HooksDisabled", change: func(v *codersdk.DeploymentValues) { v.AI.Chat.HookEnabled = false }, wantError: "requires the agent-lifecycle-hooks experiment"},
		{name: "NoHookEndpoint", change: func(v *codersdk.DeploymentValues) { v.AI.Chat.HookURL = serpent.URL{} }, wantError: "requires the agent-lifecycle-hooks experiment"},
		{name: "GatewayDisabled", change: func(v *codersdk.DeploymentValues) { v.AI.BridgeConfig.Enabled = false }, wantError: "requires --ai-gateway-enabled"},
		{name: "InertWhenOff", change: func(v *codersdk.DeploymentValues) {
			v.AI.Chat.RequireWorkspaceContextApproval = false
			v.AI.Chat.HookEnabled = false
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := workspaceApprovalSkillPath(t)
			values := coderdtest.DeploymentValues(t)
			configureWorkspaceApproval(t, values, "https://hooks.example.invalid/"+filepath.Base(path))
			if tc.change != nil {
				tc.change(values)
			}
			err := values.Validate()
			if tc.wantError == "" {
				require.NoError(t, err)
			} else {
				require.ErrorContains(t, err, tc.wantError)
			}
		})
	}
}

func TestWorkspaceContextApprovalDeploymentAdmitsManualSkill(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	path := workspaceApprovalSkillPath(t)
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	digest := sha256.Sum256(content)

	var verdicts atomic.Int32
	consumer := newHookConsumer(t, workspaceApprovalHookSecret, agenthooks.Hooks{
		PreWorkspaceContext: func(_ context.Context, _ agenthooks.Meta, data agenthooks.PreWorkspaceContextData) (agenthooks.Response, error) {
			assert.Equal(t, agenthooks.WorkspaceContextSkillInvocation, data.Purpose)
			if assert.Len(t, data.Resources, 1) {
				assert.Equal(t, filepath.Dir(path), data.Resources[0].Source)
				assert.Equal(t, fmt.Sprintf("%x", digest), data.Resources[0].ContentSHA256)
			}
			switch verdicts.Add(1) {
			case 1:
				return agenthooks.Response{Permission: &agenthooks.Permission{
					Decision: agenthooks.PermissionDeny, Reason: "private denial text",
				}}, nil
			case 2:
				return agenthooks.Response{}, fmt.Errorf("private outage text")
			default:
				return agenthooks.Response{Permission: &agenthooks.Permission{Decision: agenthooks.PermissionAllow}}, nil
			}
		},
	})
	t.Cleanup(consumer.Close)
	client, db := newChatClientWithDatabase(t, withChatWorkerDisabled, func(opts *coderdtest.Options) {
		configureWorkspaceApproval(t, opts.DeploymentValues, consumer.URL)
		require.NoError(t, opts.DeploymentValues.Validate())
	})
	owner := coderdtest.CreateFirstUser(t, client.Client)
	model := createChatModel(t, client)
	workspace := dbfake.WorkspaceBuild(t, db, database.WorkspaceTable{
		OrganizationID: owner.OrganizationID, OwnerID: owner.UserID,
	}).WithAgent().Do()
	agentID := workspace.Agents[0].ID
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID: owner.OrganizationID, OwnerID: owner.UserID, LastModelConfigID: model.ID,
		WorkspaceID: uuid.NullUUID{UUID: workspace.Workspace.ID, Valid: true},
		AgentID:     uuid.NullUUID{UUID: agentID, Valid: true}, Status: database.ChatStatusWaiting,
	})
	systemCtx := dbauthz.AsSystemRestricted(ctx)
	now := dbtime.Now()
	body, err := protojson.Marshal(&agentproto.SkillMetaBody{Meta: content, Name: "greeting", Description: "A greeting"})
	require.NoError(t, err)
	_, err = db.UpsertWorkspaceAgentContextSnapshot(systemCtx, database.UpsertWorkspaceAgentContextSnapshotParams{
		WorkspaceAgentID: agentID, Version: 1, AggregateHash: digest[:], ReceivedAt: now,
	})
	require.NoError(t, err)
	_, err = db.UpsertWorkspaceAgentContextResource(systemCtx, database.UpsertWorkspaceAgentContextResourceParams{
		WorkspaceAgentID: agentID, BodyKind: database.WorkspaceAgentContextBodyKindSkill, Source: filepath.Dir(path),
		Body: body, ContentHash: digest[:], SizeBytes: int64(len(content)), Status: database.WorkspaceAgentContextResourceStatusOk, Now: now,
	})
	require.NoError(t, err)
	_, err = db.HydrateAgentChatsContext(systemCtx, database.HydrateAgentChatsContextParams{AgentID: agentID, AggregateHash: digest[:]})
	require.NoError(t, err)
	request := codersdk.CreateChatMessageRequest{Content: []codersdk.ChatInputPart{
		{Type: codersdk.ChatInputPartTypeSkillInvocation, SkillSource: codersdk.ChatSkillSourceWorkspace, SkillName: "greeting"},
	}}
	checkBlocked := func(status int, kind codersdk.ChatErrorKind) {
		t.Helper()
		resp, err := client.Request(ctx, http.MethodPost, "/api/v2/chats/"+chat.ID.String()+"/messages", request)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, status, resp.StatusCode)
		var response struct {
			Message string
			Kind    codersdk.ChatErrorKind
		}
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&response))
		require.Equal(t, kind, response.Kind)
		require.Contains(t, response.Message, "Workspace context approval")
		require.NotContains(t, response.Message, "private")
		messages, err := db.GetChatMessagesByChatID(systemCtx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
		require.NoError(t, err)
		require.Empty(t, messages)
	}
	checkBlocked(http.StatusForbidden, codersdk.ChatErrorKindHookDenied)
	checkBlocked(http.StatusBadGateway, codersdk.ChatErrorKindHookDispatchFailed)

	_, err = client.CreateChatMessage(ctx, chat.ID, request)
	require.NoError(t, err)
	require.EqualValues(t, 3, verdicts.Load())
	messages, err := db.GetChatMessagesByChatID(systemCtx, database.GetChatMessagesByChatIDParams{ChatID: chat.ID})
	require.NoError(t, err)
	stored, err := chatprompt.ParseContent(findUserMessage(t, messages))
	require.NoError(t, err)
	require.Equal(t, "Bonjour.", stored[0].SkillBody)
}

func configureWorkspaceApproval(t *testing.T, values *codersdk.DeploymentValues, endpoint string) {
	t.Helper()
	values.Experiments = serpent.StringArray{string(codersdk.ExperimentAgentLifecycleHooks)}
	require.NoError(t, values.AI.Chat.HookURL.Set(endpoint))
	values.AI.Chat.HookSecret = serpent.String(workspaceApprovalHookSecret)
	values.AI.Chat.HookTimeout = serpent.Duration(time.Second)
	values.AI.Chat.HookAllowInsecure = true
	option := values.Options().ByFlag("chat-require-workspace-context-approval")
	require.NotNil(t, option)
	require.NoError(t, option.Value.Set("true"))
}

func workspaceApprovalSkillPath(t *testing.T) string {
	t.Helper()
	fixture, err := os.ReadFile("testdata/workspace-context-approval/greeting.md")
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "SKILL.md")
	require.NoError(t, os.WriteFile(path, fixture, 0o600))
	return path
}
