package chatd

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"cdr.dev/slog/v3/sloggers/slogtest"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbmock"
	"github.com/coder/coder/v2/coderd/database/dbtime"
	"github.com/coder/coder/v2/testutil"
)

// TestPersistBuildAgentBindingRepinsContext covers the agent-rebind re-pin path
// in persistBuildAgentBinding, which the end-to-end context test does not
// reach: the shared repinChatContext helper is proven through the refresh
// endpoint, but the rebind-specific wiring (the AgentID change guard, the
// AsChatd escalation, and the shared binding and re-pin transaction) is
// exercised only here.
func TestPersistBuildAgentBindingRepinsContext(t *testing.T) {
	t.Parallel()

	// RebindsToNewAgent: a chat pinned to agent A is rebound to agent B, so
	// its pinned hash and pinned resources must switch to B's snapshot.
	t.Run("RebindsToNewAgent", func(t *testing.T) {
		t.Parallel()
		fix := newRebindFixture(t)
		chat := fix.newPinnedChat(t)

		wc := newRebindTurnContext(t, fix.db, chat)
		updated, err := wc.persistBuildAgentBinding(fix.ctx, chat, fix.buildID, fix.agentB)
		require.NoError(t, err)
		require.True(t, updated.AgentID.Valid)
		require.Equal(t, fix.agentB, updated.AgentID.UUID, "the binding commits the new agent")

		// The binding row is returned before the re-pin writes, so re-read the
		// chat to observe the new pinned state.
		post, postRes := fix.readChatContext(t, chat.ID)
		require.Equal(t, fix.hashB, post.ContextAggregateHash, "rebind re-pins the new agent's hash")
		require.Len(t, postRes, 1, "rebind swaps the pinned resources to the new agent's set")
		require.Equal(t, fix.srcB, postRes[0].Source)
		require.Equal(t, fix.hashB, postRes[0].ContentHash)
		require.JSONEq(t, string(fix.bodyB), string(postRes[0].Body), "the new agent's resource body is copied verbatim")
	})

	// RepinsStaleContextWhenLifecycleToolClearedAgent: workspace lifecycle
	// tools temporarily clear agent_id while preserving the existing pin. The
	// subsequent bind must replace that stale pin with the new agent's context.
	t.Run("RepinsStaleContextWhenLifecycleToolClearedAgent", func(t *testing.T) {
		t.Parallel()
		fix := newRebindFixture(t)
		chat := fix.newPinnedChat(t)

		unbound, err := fix.db.UpdateChatWorkspaceBinding(fix.ctx, database.UpdateChatWorkspaceBindingParams{
			ID:          chat.ID,
			WorkspaceID: chat.WorkspaceID,
			BuildID:     uuid.NullUUID{UUID: fix.buildID, Valid: true},
			AgentID:     uuid.NullUUID{},
		})
		require.NoError(t, err)
		require.False(t, unbound.AgentID.Valid, "lifecycle tool clears the agent binding")
		require.Equal(t, fix.hashA, unbound.ContextAggregateHash, "lifecycle tool preserves the old pin")

		wc := newRebindTurnContext(t, fix.db, unbound)
		updated, err := wc.persistBuildAgentBinding(fix.ctx, unbound, fix.buildID, fix.agentB)
		require.NoError(t, err)
		require.Equal(t, fix.agentB, updated.AgentID.UUID, "the binding commits the new agent")

		post, postRes := fix.readChatContext(t, chat.ID)
		require.Equal(t, fix.hashB, post.ContextAggregateHash, "rebind replaces the stale pin")
		require.Len(t, postRes, 1)
		require.Equal(t, fix.srcB, postRes[0].Source)
	})

	// SkipsRepinWhenNoPriorAgent: binding a chat that had no agent or pinned
	// context must not re-pin here. The create/push path owns first-time pinning.
	t.Run("SkipsRepinWhenNoPriorAgent", func(t *testing.T) {
		t.Parallel()
		fix := newRebindFixture(t)
		chat := fix.newChat(t, uuid.NullUUID{})
		require.False(t, chat.AgentID.Valid, "chat starts with no bound agent")

		wc := newRebindTurnContext(t, fix.db, chat)
		updated, err := wc.persistBuildAgentBinding(fix.ctx, chat, fix.buildID, fix.agentB)
		require.NoError(t, err)
		require.Equal(t, fix.agentB, updated.AgentID.UUID, "the binding commits the new agent")

		post, postRes := fix.readChatContext(t, chat.ID)
		require.Nil(t, post.ContextAggregateHash, "first-time binding does not re-pin a hash")
		require.Empty(t, postRes, "first-time binding copies no resources via the rebind path")
	})

	// ClearsContextWhenNewAgentHasNoSnapshot: rebinding to an agent that has
	// not pushed a snapshot yet clears the chat's pinned hash and resources
	// (repinChatContext's no-snapshot branch).
	t.Run("ClearsContextWhenNewAgentHasNoSnapshot", func(t *testing.T) {
		t.Parallel()
		fix := newRebindFixture(t)
		chat := fix.newPinnedChat(t)

		wc := newRebindTurnContext(t, fix.db, chat)
		updated, err := wc.persistBuildAgentBinding(fix.ctx, chat, fix.buildID, fix.agentNoSnap)
		require.NoError(t, err)
		require.Equal(t, fix.agentNoSnap, updated.AgentID.UUID)

		post, postRes := fix.readChatContext(t, chat.ID)
		require.Empty(t, post.ContextAggregateHash, "rebinding to an agent with no snapshot clears the pinned hash")
		require.Empty(t, postRes, "rebinding to an agent with no snapshot clears the pinned resources")
	})

	// RepinErrorRollsBackBinding: a re-pin failure fails the binding in the
	// same transaction, so the next turn sees the old agent and retries.
	t.Run("RepinErrorRollsBackBinding", func(t *testing.T) {
		t.Parallel()
		ctx := testutil.Context(t, testutil.WaitShort)
		ctrl := gomock.NewController(t)
		dbm := dbmock.NewMockStore(ctrl)
		txm := dbmock.NewMockStore(ctrl)

		chatID := uuid.New()
		priorAgent := uuid.New()
		newAgent := uuid.New()
		buildID := uuid.New()
		boundChat := database.Chat{
			ID:      chatID,
			BuildID: uuid.NullUUID{UUID: buildID, Valid: true},
			AgentID: uuid.NullUUID{UUID: newAgent, Valid: true},
		}

		repinErr := xerrors.New("boom")
		// Both writes must go through the transaction store, so a failed
		// re-pin rolls back the binding.
		dbm.EXPECT().InTx(gomock.Any(), gomock.Any()).DoAndReturn(
			func(f func(database.Store) error, _ *database.TxOptions) error {
				return f(txm)
			})
		txm.EXPECT().UpdateChatBuildAgentBinding(gomock.Any(), database.UpdateChatBuildAgentBindingParams{
			ID:      chatID,
			BuildID: uuid.NullUUID{UUID: buildID, Valid: true},
			AgentID: uuid.NullUUID{UUID: newAgent, Valid: true},
		}).Return(boundChat, nil)
		txm.EXPECT().GetLatestWorkspaceAgentContextSnapshot(gomock.Any(), newAgent).
			Return(database.WorkspaceAgentContextSnapshot{}, repinErr)

		wc := newRebindTurnContext(t, dbm, database.Chat{ID: chatID})
		wc.loadChatSnapshot = func(context.Context, uuid.UUID) (database.Chat, error) { return database.Chat{}, nil }

		prior := database.Chat{ID: chatID, AgentID: uuid.NullUUID{UUID: priorAgent, Valid: true}}
		_, err := wc.persistBuildAgentBinding(ctx, prior, buildID, newAgent)
		require.ErrorIs(t, err, repinErr)
		require.Equal(t, database.Chat{ID: chatID}, wc.currentChatSnapshot(), "a failed binding leaves the current chat unchanged")
	})
}

type rebindFixture struct {
	db          database.Store
	ctx         context.Context
	org         database.Organization
	user        database.User
	model       database.ChatModelConfig
	ws          database.WorkspaceTable
	buildID     uuid.UUID
	agentA      uuid.UUID
	agentB      uuid.UUID
	agentNoSnap uuid.UUID
	hashA       []byte
	hashB       []byte
	srcA        string
	srcB        string
	bodyB       json.RawMessage
}

func (f rebindFixture) newChat(t *testing.T, agentID uuid.NullUUID) database.Chat {
	t.Helper()
	return dbgen.Chat(t, f.db, database.Chat{
		OwnerID:           f.user.ID,
		OrganizationID:    f.org.ID,
		LastModelConfigID: f.model.ID,
		WorkspaceID:       uuid.NullUUID{UUID: f.ws.ID, Valid: true},
		AgentID:           agentID,
		Status:            database.ChatStatusWaiting,
	})
}

// newPinnedChat creates a chat bound to agent A and hydrates it through the
// production hydrate path so it starts with A's hash and A's resources.
func (f rebindFixture) newPinnedChat(t *testing.T) database.Chat {
	t.Helper()
	chat := f.newChat(t, uuid.NullUUID{UUID: f.agentA, Valid: true})
	_, err := f.db.HydrateAgentChatsContext(f.ctx, database.HydrateAgentChatsContextParams{
		AgentID:       f.agentA,
		AggregateHash: f.hashA,
	})
	require.NoError(t, err)
	preRes, err := f.db.ListChatContextResourcesByChatID(f.ctx, chat.ID)
	require.NoError(t, err)
	require.Len(t, preRes, 1, "chat starts pinned to agent A")
	require.Equal(t, f.srcA, preRes[0].Source)
	return chat
}

func (f rebindFixture) readChatContext(t *testing.T, chatID uuid.UUID) (database.Chat, []database.ChatContextResource) {
	t.Helper()
	chat, err := f.db.GetChatByID(f.ctx, chatID)
	require.NoError(t, err)
	res, err := f.db.ListChatContextResourcesByChatID(f.ctx, chatID)
	require.NoError(t, err)
	return chat, res
}

// newRebindFixture seeds a workspace with agents A and B that each have a
// pushed context snapshot and one resource (so a chat can be pinned to A and
// rebound to B), plus a third agent that never pushes a snapshot (for the
// clear-only re-pin path). The agents share one build/resource because the
// rebind guard keys on the agent, not the build.
func newRebindFixture(t *testing.T) rebindFixture {
	t.Helper()
	env := newInternalTestEnv(t)
	ws, build, agentA := seedWorkspaceBinding(t, env.db, env.user.ID)
	agentB := dbgen.WorkspaceAgent(t, env.db, database.WorkspaceAgent{ResourceID: agentA.ResourceID})
	// A third agent that never pushes a snapshot, for the clear-only re-pin path.
	agentNoSnap := dbgen.WorkspaceAgent(t, env.db, database.WorkspaceAgent{ResourceID: agentA.ResourceID})

	fix := rebindFixture{
		db:          env.db,
		ctx:         env.ctx,
		org:         env.org,
		user:        env.user,
		model:       env.model,
		ws:          ws,
		buildID:     build.ID,
		agentA:      agentA.ID,
		agentB:      agentB.ID,
		agentNoSnap: agentNoSnap.ID,
		hashA:       []byte{0xa1, 0xa2},
		hashB:       []byte{0xb1, 0xb2},
		srcA:        "/home/coder/workspace/AGENTS.md",
		srcB:        "/home/coder/workspace/.agents/skills/example/SKILL.md",
		bodyB:       json.RawMessage(`{"skill":{"name":"example"}}`),
	}

	seedAgentContext(env.ctx, t, env.db, fix.agentA, fix.srcA, fix.hashA,
		database.WorkspaceAgentContextBodyKindInstructionFile, json.RawMessage(`{"instruction_file":{"content":"agent-a"}}`))
	seedAgentContext(env.ctx, t, env.db, fix.agentB, fix.srcB, fix.hashB,
		database.WorkspaceAgentContextBodyKindSkill, fix.bodyB)
	return fix
}

func seedAgentContext(ctx context.Context, t *testing.T, db database.Store, agentID uuid.UUID, source string, hash []byte, kind database.WorkspaceAgentContextBodyKind, body json.RawMessage) {
	t.Helper()
	now := dbtime.Now()
	_, err := db.UpsertWorkspaceAgentContextSnapshot(ctx, database.UpsertWorkspaceAgentContextSnapshotParams{
		WorkspaceAgentID: agentID,
		Version:          1,
		AggregateHash:    hash,
		ReceivedAt:       now,
	})
	require.NoError(t, err)
	_, err = db.UpsertWorkspaceAgentContextResource(ctx, database.UpsertWorkspaceAgentContextResourceParams{
		WorkspaceAgentID: agentID,
		Source:           source,
		BodyKind:         kind,
		Body:             body,
		ContentHash:      hash,
		SizeBytes:        int64(len(body)),
		Status:           database.WorkspaceAgentContextResourceStatusOk,
		Now:              now,
	})
	require.NoError(t, err)
}

func newRebindTurnContext(t *testing.T, db database.Store, chat database.Chat) *turnWorkspaceContext {
	t.Helper()
	server := &Server{db: db, logger: slogtest.Make(t, &slogtest.Options{IgnoreErrors: true})}
	cur := chat
	wc := &turnWorkspaceContext{
		server:           server,
		chatStateMu:      &sync.Mutex{},
		currentChat:      &cur,
		loadChatSnapshot: db.GetChatByID,
	}
	t.Cleanup(wc.close)
	return wc
}
