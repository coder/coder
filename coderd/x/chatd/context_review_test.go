package chatd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	agentproto "github.com/coder/coder/v2/agent/proto"
	"github.com/coder/coder/v2/coderd/agentapi"
	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/testutil"
)

func TestChatContextReviewConcurrentPush(t *testing.T) {
	t.Parallel()

	ctx := testutil.Context(t, testutil.WaitLong)
	db, ps := dbtestutil.NewDB(t)
	server := newTestServer(t, db, ps, uuid.New())
	user := dbgen.User(t, db, database.User{})
	workspace, agent := seedWorkspaceWithAgent(t, db, user.ID)
	model := dbgen.ChatModelConfig(t, db, database.ChatModelConfig{OrganizationID: workspace.OrganizationID})
	chat := dbgen.Chat(t, db, database.Chat{
		OrganizationID:    workspace.OrganizationID,
		OwnerID:           user.ID,
		WorkspaceID:       uuid.NullUUID{UUID: workspace.ID, Valid: true},
		AgentID:           uuid.NullUUID{UUID: agent.ID, Valid: true},
		LastModelConfigID: model.ID,
		Status:            database.ChatStatusWaiting,
	})

	reviewed, err := os.ReadFile("testdata/context-review/greeting.md")
	require.NoError(t, err)
	initial, _, found := bytes.Cut(reviewed, []byte("\n\n"))
	require.True(t, found)
	pushed := append(bytes.Clone(reviewed), []byte("\nAn updated greeting.\n")...)
	push := func(version uint64, content []byte) *agentproto.PushContextStateRequest {
		hash := sha256.Sum256(content)
		return &agentproto.PushContextStateRequest{
			Version: version, AggregateHash: hash[:],
			Resources: []*agentproto.ContextResource{{
				Source: "/workspace/AGENTS.md", ContentHash: hash[:], SizeBytes: uint64(len(content)),
				Status: agentproto.ContextResource_OK,
				Body: &agentproto.ContextResource_InstructionFile{
					InstructionFile: &agentproto.InstructionFileBody{Content: content},
				},
			}},
		}
	}
	agentContext := &agentapi.ContextAPI{AgentID: agent.ID, Database: db, DirtyMarker: server}
	for i, content := range [][]byte{initial, reviewed} {
		resp, err := agentContext.PushContextState(ctx, push(uint64(i+1), content))
		require.NoError(t, err)
		require.True(t, resp.GetAccepted())
	}
	chat, err = db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.True(t, chat.ContextDirtySince.Valid)
	review, err := server.ReviewChatContext(ctx, chat)
	require.NoError(t, err)
	require.NotEmpty(t, review.Token)

	started, release := make(chan struct{}, 1), make(chan struct{})
	resumePush := sync.OnceFunc(func() { close(release) })
	defer resumePush()
	// Pause the push after it has read the prior snapshot and before its
	// first write. PostgreSQL and the real push path handle the retry.
	agentContext.Database = snapshotPushBarrier{Store: db, wait: sync.OnceValue(func() error {
		started <- struct{}{}
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	})}
	done := make(chan error, 1)
	go func() {
		_, err := agentContext.PushContextState(ctx, push(3, pushed))
		done <- err
	}()
	testutil.RequireReceive(ctx, t, started)
	require.NoError(t, server.ApplyChatContextReview(ctx, chat, review.Token))
	resumePush()
	require.NoError(t, testutil.RequireReceive(ctx, t, done))

	chat, err = db.GetChatByID(ctx, chat.ID)
	require.NoError(t, err)
	require.True(t, chat.ContextDirtySince.Valid, "the concurrent push must mark the refreshed pin dirty")
	review, err = server.ReviewChatContext(ctx, chat)
	require.NoError(t, err)
	require.Len(t, review.Changes, 1)
	require.Equal(t, reviewed, review.Changes[0].Before.Content)
	require.Equal(t, pushed, review.Changes[0].After.Content)
}

type snapshotPushBarrier struct {
	database.Store
	wait func() error
}

func (s snapshotPushBarrier) InTx(fn func(database.Store) error, opts *database.TxOptions) error {
	return s.Store.InTx(func(tx database.Store) error {
		return fn(snapshotPushBarrier{Store: tx, wait: s.wait})
	}, opts)
}

func (s snapshotPushBarrier) UpsertWorkspaceAgentContextSnapshot(ctx context.Context, arg database.UpsertWorkspaceAgentContextSnapshotParams) (database.WorkspaceAgentContextSnapshot, error) {
	if err := s.wait(); err != nil {
		return database.WorkspaceAgentContextSnapshot{}, err
	}
	return s.Store.UpsertWorkspaceAgentContextSnapshot(ctx, arg)
}
