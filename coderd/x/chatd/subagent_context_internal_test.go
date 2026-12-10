package chatd

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
)

// TestSpawnComputerUseAgentInheritsPinnedContext verifies that a spawned
// subagent inherits its parent's pinned workspace context. The child shares the
// parent's workspace agent, so create-time hydration pins it to the same
// snapshot instead of copying any context through chat history. It also asserts
// the child is created in computer_use mode.
func TestSpawnComputerUseAgentInheritsPinnedContext(t *testing.T) {
	t.Parallel()

	env := newInternalTestEnv(t)
	ws, build, agent := seedWorkspaceBinding(t, env.db, env.user.ID)

	const wantSource = "/home/coder/project/AGENTS.md"
	seedAgentContext(env.ctx, t, env.db, agent.ID, wantSource, []byte("instruction:parent"),
		database.WorkspaceAgentContextBodyKindInstructionFile,
		json.RawMessage(`{"instruction_file":{"content":"parent"}}`))

	parentChat := env.createChat("parent-with-context", func(o *CreateOptions) {
		o.WorkspaceID = uuid.NullUUID{UUID: ws.ID, Valid: true}
		o.BuildID = uuid.NullUUID{UUID: build.ID, Valid: true}
		o.AgentID = uuid.NullUUID{UUID: agent.ID, Valid: true}
	})

	parentRes, err := env.db.ListChatContextResourcesByChatID(env.ctx, parentChat.ID)
	require.NoError(t, err)
	require.Len(t, parentRes, 1, "parent is pinned to its agent's snapshot at create")
	require.Equal(t, wantSource, parentRes[0].Source)
	require.NotNil(t, parentChat.ContextAggregateHash)

	insertEnabledAnthropicProvider(t, env.db, parentChat.OwnerID)

	resp := runSpawnAgentTool(env.ctx, t, env.server, parentChat, spawnAgentArgs{
		Type:   subagentTypeComputerUse,
		Prompt: "inspect bindings",
	})
	childID := requireSpawnAgentChildChatID(t, resp)

	childChat := env.getChat(childID)
	require.True(t, childChat.Mode.Valid)
	require.Equal(t, database.ChatModeComputerUse, childChat.Mode.ChatMode)

	// The child shares the parent's workspace agent, so create-time hydration
	// pins it to the same snapshot: it inherits the parent's pinned resources
	// verbatim, with nothing copied through chat history.
	childRes, err := env.db.ListChatContextResourcesByChatID(env.ctx, childID)
	require.NoError(t, err)
	require.Len(t, childRes, len(parentRes), "child inherits the parent's pinned resource set")
	require.Equal(t, parentRes[0].Source, childRes[0].Source)
	require.Equal(t, parentRes[0].ContentHash, childRes[0].ContentHash)
	require.JSONEq(t, string(parentRes[0].Body), string(childRes[0].Body))
	require.Equal(t, parentChat.ContextAggregateHash, childChat.ContextAggregateHash,
		"child pins the same aggregate hash as the parent")
}
