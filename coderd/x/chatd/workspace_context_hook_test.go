package chatd_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/coderd/x/chatd"
	"github.com/coder/coder/v2/coderd/x/chatd/chatprompt"
	"github.com/coder/coder/v2/coderd/x/chatd/chattest"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/x/agenthooks"
	"github.com/coder/coder/v2/testutil"
)

func TestWorkspaceContextHookBeforeGeneration(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name         string
		enforce      bool
		hideGreeting bool
		pending      bool
		empty        bool
		response     string
		wantError    bool
	}{
		{name: "Approved", enforce: true, response: `{"permission":{"decision":"allow"}}`},
		{name: "UnknownFirstPin", enforce: true, response: `{}`, wantError: true},
		{name: "DeniedHiddenGreeting", enforce: true, hideGreeting: true, response: `{"permission":{"decision":"deny"}}`, wantError: true},
		{name: "Pending", enforce: true, pending: true, wantError: true},
		{name: "DeniedEmptyManifest", enforce: true, empty: true, response: `{"permission":{"decision":"deny"}}`, wantError: true},
		{name: "Disabled", response: `{"permission":{"decision":"deny"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx := testutil.Context(t, testutil.WaitLong)
			fixture, err := os.ReadFile("testdata/greeting.md")
			require.NoError(t, err)
			heading, greeting, found := bytes.Cut(fixture, []byte("\n\n"))
			require.True(t, found)
			input := append(bytes.Clone(heading), '\n')
			if tc.hideGreeting {
				for _, c := range strings.TrimSpace(string(greeting)) {
					input = append(input, string(rune(0xe0000)+c)...)
				}
				input = append(input, '\n')
			}
			path := filepath.Join(t.TempDir(), "AGENTS.md")
			require.NoError(t, os.WriteFile(path, input, 0o600))
			input, err = os.ReadFile(path)
			require.NoError(t, err)
			digest := sha256.Sum256(input)

			db, ps := dbtestutil.NewDB(t)
			var modelCalls, modelWithMarkdown, modelBeforeVerdict, hookCalls atomic.Int32
			openAIURL := chattest.NewOpenAI(t, func(req *chattest.OpenAIRequest) chattest.OpenAIResponse {
				if !req.Stream {
					return chattest.OpenAINonStreamingResponse("title")
				}
				modelCalls.Add(1)
				if tc.enforce && hookCalls.Load() == 0 {
					modelBeforeVerdict.Add(1)
				}
				for _, msg := range req.Messages {
					if msg.Role == "system" && strings.Contains(msg.Content, string(heading)) {
						modelWithMarkdown.Add(1)
						break
					}
				}
				return chattest.OpenAIStreamingResponse(chattest.OpenAITextChunks("Recorded.")...)
			})
			user := dbgen.User(t, db, database.User{})
			ws, agent := seedWorkspaceWithAgent(t, db, user.ID)
			dbgen.OrganizationMember(t, db, database.OrganizationMember{UserID: user.ID, OrganizationID: ws.OrganizationID})
			provider := dbgen.ChatProvider(t, db, database.ChatProvider{Provider: "openai-compat", BaseUrl: openAIURL})
			model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{
				AIProviderID: uuid.NullUUID{UUID: provider.ID, Valid: true}, IsDefault: true, OrganizationID: ws.OrganizationID,
			})
			now := dbtime.Now()
			if !tc.pending {
				_, err = db.UpsertWorkspaceAgentContextSnapshot(ctx, database.UpsertWorkspaceAgentContextSnapshotParams{
					WorkspaceAgentID: agent.ID, Version: 1, AggregateHash: digest[:], ReceivedAt: now,
				})
				require.NoError(t, err)
			}
			if !tc.pending && !tc.empty {
				body, err := protojson.Marshal(&agentproto.InstructionFileBody{Content: input})
				require.NoError(t, err)
				reportedHash := sha256.Sum256(fixture)
				_, err = db.UpsertWorkspaceAgentContextResource(ctx, database.UpsertWorkspaceAgentContextResourceParams{
					WorkspaceAgentID: agent.ID, Source: path, BodyKind: database.WorkspaceAgentContextBodyKindInstructionFile,
					Body: body, ContentHash: reportedHash[:], SizeBytes: int64(len(input)), Status: database.WorkspaceAgentContextResourceStatusOk, Now: now,
				})
				require.NoError(t, err)
			}

			consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
				var req agenthooks.Request
				if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				if req.Type != agenthooks.EventPreWorkspaceContext {
					_, _ = w.Write([]byte(`{}`))
					return
				}
				hookCalls.Add(1)
				assert.NotContains(t, string(req.Data), string(heading))
				assert.Equal(t, &ws.ID, req.Meta.WorkspaceID)
				data := decodeHookData[agenthooks.PreWorkspaceContextData](t, req)
				assert.Equal(t, ws.OrganizationID, data.OrganizationID)
				assert.Equal(t, agent.ID, data.AgentID)
				assert.Equal(t, agenthooks.WorkspaceContextGeneration, data.Purpose)
				assert.Equal(t, agenthooks.WorkspaceContextManifestVersion, data.ManifestVersion)
				if tc.empty {
					assert.Equal(t, []agenthooks.WorkspaceContextResource{}, data.Resources)
				} else {
					assert.Equal(t, []agenthooks.WorkspaceContextResource{{
						Kind: "instruction_file", Source: path, Status: "ok",
						SizeBytes: int64(len(input)), ContentSHA256: hex.EncodeToString(digest[:]),
					}}, data.Resources)
				}
				_, _ = w.Write([]byte(tc.response))
			})
			server := newActiveTestServer(t, db, ps, func(cfg *chatd.Config) {
				cfg.AIBridgeTransportFactory = chatAIGatewayTransportFactoryPointer(chattest.NewMockAIBridgeTransport(t, openAIURL))
				cfg.HookDispatcher = newHookDispatcher(t, db, consumer)
				cfg.WorkspaceContextApproval = tc.enforce
			})
			created, err := server.CreateChat(ctx, chatd.CreateOptions{
				OrganizationID: ws.OrganizationID, OwnerID: user.ID, ModelConfigID: model.ID, WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true},
				Title: "Workspace policy", InitialUserContent: []codersdk.ChatMessagePart{codersdk.ChatMessageText("Hello")},
			})
			require.NoError(t, err)
			var settled database.Chat
			require.Eventually(t, func() bool {
				settled, err = db.GetChatByID(ctx, created.ID)
				return err == nil && (settled.Status == database.ChatStatusError || settled.Status == database.ChatStatusWaiting)
			}, testutil.WaitLong, testutil.IntervalFast)
			if tc.wantError {
				require.Zero(t, modelCalls.Load(), "policy must stop generation before a model request")
				require.Equal(t, database.ChatStatusError, settled.Status)
				require.Contains(t, strings.ToLower(chatLastErrorMessage(settled.LastError)), "workspace context approval")
				var storedErr codersdk.ChatError
				require.NoError(t, json.Unmarshal(settled.LastError.RawMessage, &storedErr))
				require.False(t, storedErr.Retryable)
			} else {
				require.Equal(t, database.ChatStatusWaiting, settled.Status, chatLastErrorMessage(settled.LastError))
				require.Equal(t, int32(1), modelWithMarkdown.Load())
			}
			switch {
			case !tc.enforce || tc.pending:
				require.Zero(t, hookCalls.Load())
			case tc.wantError:
				require.Equal(t, int32(1), hookCalls.Load(), "terminal policy errors should not retry")
			default:
				require.Positive(t, hookCalls.Load())
				require.Zero(t, modelBeforeVerdict.Load(), "approved model streaming requires a prior policy decision")
			}
		})
	}
}

func TestWorkspaceContextHookManualSkillRefresh(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	fixture, err := os.ReadFile("testdata/greeting.md")
	require.NoError(t, err)
	heading, greeting, found := bytes.Cut(fixture, []byte("\n\n"))
	require.True(t, found)
	dir := t.TempDir()
	path := filepath.Join(dir, "SKILL.md")
	const skillName, description = "notes", "Workspace notes"
	original := append([]byte("---\nname: notes\ndescription: Workspace notes\ndisable-model-invocation: true\n---\n\n"), heading...)
	original = append(original, '\n')
	revised := append(bytes.Clone(original), '\n')
	for _, char := range strings.TrimSpace(string(greeting)) {
		revised = append(revised, string(rune(0xe0000)+char)...)
	}
	revised = append(revised, '\n')

	db, ps := dbtestutil.NewDB(t)
	user := dbgen.User(t, db, database.User{})
	ws, agent := seedWorkspaceWithAgent(t, db, user.ID)
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{OrganizationID: ws.OrganizationID})
	chat := dbgen.Chat(t, db, database.Chat{
		OwnerID: user.ID, OrganizationID: ws.OrganizationID, LastModelConfigID: model.ID,
		WorkspaceID: uuid.NullUUID{UUID: ws.ID, Valid: true}, AgentID: uuid.NullUUID{UUID: agent.ID, Valid: true},
		Status: database.ChatStatusWaiting,
	})

	push := func(contents []byte, version int64) string {
		t.Helper()
		require.NoError(t, os.WriteFile(path, contents, 0o600))
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		digest := sha256.Sum256(data)
		body, err := protojson.Marshal(&agentproto.SkillMetaBody{Meta: data, Name: skillName, Description: description})
		require.NoError(t, err)
		now := dbtime.Now()
		_, err = db.UpsertWorkspaceAgentContextSnapshot(ctx, database.UpsertWorkspaceAgentContextSnapshotParams{
			WorkspaceAgentID: agent.ID, Version: version, AggregateHash: digest[:], ReceivedAt: now,
		})
		require.NoError(t, err)
		_, err = db.UpsertWorkspaceAgentContextResource(ctx, database.UpsertWorkspaceAgentContextResourceParams{
			WorkspaceAgentID: agent.ID, Source: dir, BodyKind: database.WorkspaceAgentContextBodyKindSkill,
			Body: body, SizeBytes: int64(len(data)), ContentHash: digest[:],
			PluginName: "example-plugin", Status: database.WorkspaceAgentContextResourceStatusOk, Now: now,
		})
		require.NoError(t, err)
		return hex.EncodeToString(digest[:])
	}
	originalHash := push(original, 1)

	allowFirst := make(chan struct{})
	hookRequests := make(chan agenthooks.PreWorkspaceContextData, 3)
	var approvedRevised atomic.Bool
	var policyRequests atomic.Int32
	consumer := newHookConsumer(t, func(w http.ResponseWriter, r *http.Request) {
		var req agenthooks.Request
		if !assert.NoError(t, json.NewDecoder(r.Body).Decode(&req)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.Type != agenthooks.EventPreWorkspaceContext {
			_, _ = w.Write([]byte(`{}`))
			return
		}
		data := decodeHookData[agenthooks.PreWorkspaceContextData](t, req)
		select {
		case hookRequests <- data:
		case <-r.Context().Done():
			return
		}
		decision := agenthooks.PermissionDeny
		if policyRequests.Add(1) == 1 {
			select {
			case <-allowFirst:
				decision = agenthooks.PermissionAllow
			case <-r.Context().Done():
				return
			}
		} else if approvedRevised.Load() {
			decision = agenthooks.PermissionAllow
		}
		assert.NoError(t, json.NewEncoder(w).Encode(agenthooks.Response{
			Permission: &agenthooks.Permission{Decision: decision},
		}))
	})
	server := newTestServer(t, db, ps, uuid.New(), func(cfg *chatd.Config) {
		cfg.HookDispatcher = newHookDispatcher(t, db, consumer)
		cfg.WorkspaceContextApproval = true
	})
	pin, err := server.RefreshChatContext(ctx, chat)
	require.NoError(t, err)
	revisedHash := push(revised, 2)
	digest := sha256.Sum256(revised)
	_, err = db.MarkChatsContextDirtyByAgent(ctx, database.MarkChatsContextDirtyByAgentParams{
		AgentID: agent.ID, AggregateHash: digest[:], DirtySince: sql.NullTime{Time: dbtime.Now(), Valid: true},
	})
	require.NoError(t, err)

	invocation := chatd.SendMessageOptions{
		ChatID: chat.ID, CreatedBy: user.ID,
		Content: []codersdk.ChatMessagePart{codersdk.ChatMessageSkillInvocation(codersdk.ChatSkillSourceWorkspace, skillName)},
	}
	finished := make(chan error, 1)
	go func() {
		_, err := server.SendMessage(ctx, invocation)
		finished <- err
	}()
	wantRecord := agenthooks.WorkspaceContextResource{
		Kind: "skill", Source: dir, Plugin: "example-plugin", Status: "ok",
		SizeBytes: int64(len(original)), ContentSHA256: originalHash,
		SkillNameSHA256:        fmt.Sprintf("%x", sha256.Sum256([]byte(skillName))),
		SkillDescriptionSHA256: fmt.Sprintf("%x", sha256.Sum256([]byte(description))),
	}
	firstDecision := testutil.TryReceive(ctx, t, hookRequests)
	require.Equal(t, agenthooks.WorkspaceContextSkillInvocation, firstDecision.Purpose)
	require.Equal(t, []agenthooks.WorkspaceContextResource{wantRecord}, firstDecision.Resources, "dirty pin retains the approved bytes")
	_, err = server.RefreshChatContext(ctx, pin)
	require.NoError(t, err)
	close(allowFirst)
	wantRecord.ContentSHA256 = revisedHash
	wantRecord.SizeBytes = int64(len(revised))
	secondDecision := testutil.TryReceive(ctx, t, hookRequests)
	require.Equal(t, []agenthooks.WorkspaceContextResource{wantRecord}, secondDecision.Resources)
	require.ErrorAs(t, testutil.TryReceive(ctx, t, finished), new(*chatd.WorkspaceContextApprovalError))
	require.Empty(t, chatMessages(ctx, t, db, chat.ID), "the denied revised pin must not persist a skill body")

	approvedRevised.Store(true)
	result, err := server.SendMessage(ctx, invocation)
	require.NoError(t, err)
	thirdDecision := testutil.TryReceive(ctx, t, hookRequests)
	require.Equal(t, []agenthooks.WorkspaceContextResource{wantRecord}, thirdDecision.Resources)
	parts, err := chatprompt.ParseContent(result.Message)
	require.NoError(t, err)
	require.Len(t, parts, 1)
	require.True(t, strings.Contains(parts[0].SkillBody, string(heading)), "approved invocation stores the skill body")
	require.Equal(t, ws.ID, parts[0].SkillWorkspaceID)
}
