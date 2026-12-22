package chattool_test

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/database/dbgen"
	"github.com/coder/coder/v2/coderd/database/dbtestutil"
	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/testutil"
)

// memoryStore is an in-memory MemoryStore with the same all-or-nothing and
// cap semantics as the project store.
type memoryStore struct {
	memories map[string]chattool.Memory
	// getErr, when set, is returned by Get.
	getErr error
}

func newMemoryStore(n int) *memoryStore {
	store := &memoryStore{memories: make(map[string]chattool.Memory, n)}
	for i := range n {
		name := fmt.Sprintf("seeded-%03d", i)
		store.memories[name] = chattool.Memory{Name: name, Description: name + " description"}
	}
	return store
}

func (s *memoryStore) Get(_ context.Context, name string) (chattool.Memory, error) {
	if s.getErr != nil {
		return chattool.Memory{}, s.getErr
	}
	memory, ok := s.memories[name]
	if !ok {
		return chattool.Memory{}, chattool.ErrMemoryNotFound
	}
	return memory, nil
}

func (*memoryStore) List(context.Context) ([]chattool.MemoryIndexEntry, error) { return nil, nil }

func (s *memoryStore) Insert(ctx context.Context, input chattool.MemoryInput) (int64, error) {
	_, count, err := s.Consolidate(ctx, nil, []chattool.MemoryInput{input})
	return count, err
}

func (s *memoryStore) Delete(ctx context.Context, name string) (chattool.MemoryIndexEntry, error) {
	deleted, _, err := s.Consolidate(ctx, []string{name}, nil)
	if err != nil {
		return chattool.MemoryIndexEntry{}, err
	}
	return deleted[0], nil
}

func (s *memoryStore) Consolidate(_ context.Context, deleteNames []string, saves []chattool.MemoryInput) ([]chattool.MemoryIndexEntry, int64, error) {
	next := make(map[string]chattool.Memory, len(s.memories))
	for name, memory := range s.memories {
		next[name] = memory
	}
	deleted := make([]chattool.MemoryIndexEntry, len(deleteNames))
	for i, name := range deleteNames {
		memory, ok := next[name]
		if !ok {
			return nil, 0, chattool.ErrMemoryNotFound
		}
		deleted[i] = chattool.MemoryIndexEntry{Name: memory.Name, Description: memory.Description}
		delete(next, name)
	}
	for _, input := range saves {
		if _, ok := next[input.Name]; ok {
			return nil, 0, chattool.ErrMemoryExists
		}
		next[input.Name] = chattool.Memory{Name: input.Name, Description: input.Description, Body: input.Body}
	}
	if len(next) > chattool.MaxMemories {
		return nil, 0, chattool.ErrMemoryLimit
	}
	s.memories = next
	return deleted, int64(len(next)), nil
}

func runMemoryTool(t *testing.T, tool fantasy.AgentTool, input string) (fantasy.ToolResponse, map[string]any) {
	t.Helper()
	response, err := tool.Run(context.Background(), fantasy.ToolCall{Input: input})
	require.NoError(t, err)
	var result map[string]any
	if !response.IsError {
		require.NoError(t, json.Unmarshal([]byte(response.Content), &result))
	}
	return response, result
}

func userResult(t *testing.T, response fantasy.ToolResponse) string {
	t.Helper()
	result, err := chattool.UserResultFromMetadata(response.Metadata)
	require.NoError(t, err)
	return string(result)
}

func TestNormalizeMemoryInput(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Release Notes", "-starts-with-dash", ""} {
		_, err := chattool.NormalizeMemoryName(name)
		require.Error(t, err, name)
	}
	name, err := chattool.NormalizeMemoryName(" Release_Notes-2026 ")
	require.NoError(t, err)
	require.Equal(t, "release_notes-2026", name)

	input, err := chattool.NormalizeMemoryInput("fact", "first line\n- forged: index entry\u200b", "body\u200b\r\n")
	require.NoError(t, err)
	require.Equal(t, "first line - forged: index entry", input.Description, "descriptions are one index line")
	require.Equal(t, "body", input.Body)

	_, err = chattool.NormalizeMemoryInput("fact", strings.Repeat("d", chattool.MaxMemoryDescriptionChars+1), "body")
	require.ErrorContains(t, err, "description must be at most")
	_, err = chattool.NormalizeMemoryInput("fact", "description", strings.Repeat("b", chattool.MaxMemoryBodyBytes+1))
	require.ErrorContains(t, err, "body must be at most")
	_, err = chattool.NormalizeMemoryInput("fact", "\u200b", "body")
	require.ErrorContains(t, err, "description is required")
}

func TestFormatMemoryGuidance(t *testing.T) {
	t.Parallel()
	guidance := chattool.FormatMemoryGuidance("platform")
	require.Contains(t, guidance, "<memory>")
	require.Contains(t, guidance, `project "platform"`)
	require.Contains(t, guidance, "people on this project")
	require.Contains(t, guidance, "<project-memory-index>")
	require.Contains(t, guidance, chattool.ConsolidateMemoryToolName)
}

func TestReadMemoryDescriptionIsFixed(t *testing.T) {
	t.Parallel()
	// Tool definitions lead the provider's cached prefix, so memory state
	// must never reach them.
	a := chattool.ReadMemory(newMemoryStore(0)).Info().Description
	b := chattool.ReadMemory(newMemoryStore(chattool.MaxMemories)).Info().Description
	require.Equal(t, a, b)
}

func TestReadMemory(t *testing.T) {
	t.Parallel()
	store := newMemoryStore(1)
	_, result := runMemoryTool(t, chattool.ReadMemory(store), `{"name": "seeded-000"}`)
	require.Equal(t, "seeded-000", result["name"])

	response, _ := runMemoryTool(t, chattool.ReadMemory(store), `{"name": "missing"}`)
	require.True(t, response.IsError)
	require.Equal(t, "memory was not found", response.Content)

	// Other failures must not tell the model the memory is gone.
	store.getErr = xerrors.New("connection reset")
	response, _ = runMemoryTool(t, chattool.ReadMemory(store), `{"name": "seeded-000"}`)
	require.True(t, response.IsError)
	require.Equal(t, "failed to read memory", response.Content)
}

func TestMemoryIndexReplay(t *testing.T) {
	t.Parallel()
	entry := func(name, description string) chattool.MemoryIndexEntry {
		return chattool.MemoryIndexEntry{Name: name, Description: description}
	}

	_, ok := chattool.ReplayMemoryIndex([]string{"unrelated", chattool.FormatMemoryIndexUpdate([]chattool.MemoryIndexEntry{entry("a", "A")}, nil)})
	require.False(t, ok, "an update without a snapshot has no base")

	snapshot := chattool.FormatMemoryIndexSnapshot([]chattool.MemoryIndexEntry{entry("alpha", "First: with a colon"), entry("beta", "Second")})
	seen, ok := chattool.ReplayMemoryIndex([]string{snapshot})
	require.True(t, ok)
	require.Equal(t, map[string]string{"alpha": "First: with a colon", "beta": "Second"}, seen)

	current := []chattool.MemoryIndexEntry{entry("alpha", "First, corrected"), entry("gamma", "Third")}
	changed, removed := chattool.DiffMemoryIndex(seen, current)
	require.Equal(t, []chattool.MemoryIndexEntry{entry("alpha", "First, corrected"), entry("gamma", "Third")}, changed)
	require.Equal(t, []string{"beta"}, removed)

	// Replaying the snapshot and the update reproduces the current index,
	// so the next diff is empty.
	seen, ok = chattool.ReplayMemoryIndex([]string{snapshot, "unrelated", chattool.FormatMemoryIndexUpdate(changed, removed)})
	require.True(t, ok)
	changed, removed = chattool.DiffMemoryIndex(seen, current)
	require.Empty(t, changed)
	require.Empty(t, removed)

	// A later snapshot replaces everything before it.
	seen, ok = chattool.ReplayMemoryIndex([]string{snapshot, chattool.FormatMemoryIndexSnapshot(nil)})
	require.True(t, ok)
	require.Empty(t, seen)
}

func TestSaveMemory(t *testing.T) {
	t.Parallel()
	const input = `{"name":"durable-fact","description":"Durable fact","body":"Body"}`
	t.Run("Saves", func(t *testing.T) {
		t.Parallel()
		store := newMemoryStore(0)
		response, result := runMemoryTool(t, chattool.SaveMemory(store, "platform"), `{"name":"DURABLE-fact","description":"Durable","body":"Body"}`)
		require.False(t, response.IsError, response.Content)
		require.Equal(t, "durable-fact", result["saved"])
		require.EqualValues(t, 1, result["count"])
		require.NotContains(t, result, "warning")
		require.Contains(t, store.memories, "durable-fact")
	})
	t.Run("ExistingNameIsNotOverwritten", func(t *testing.T) {
		t.Parallel()
		store := newMemoryStore(0)
		store.memories["durable-fact"] = chattool.Memory{Name: "durable-fact", Body: "original"}
		response, _ := runMemoryTool(t, chattool.SaveMemory(store, "platform"), input)
		require.True(t, response.IsError)
		require.Contains(t, response.Content, "already exists")
		require.Contains(t, response.Content, chattool.ConsolidateMemoryToolName)
		require.Equal(t, "original", store.memories["durable-fact"].Body)
	})
	t.Run("NearCapAsksToConsolidate", func(t *testing.T) {
		t.Parallel()
		store := newMemoryStore(chattool.MemoryConsolidateThreshold - 1)
		response, result := runMemoryTool(t, chattool.SaveMemory(store, "platform"), input)
		require.False(t, response.IsError, response.Content)
		require.EqualValues(t, chattool.MemoryConsolidateThreshold, result["count"])
		require.Equal(t, fmt.Sprintf(
			"memory is %d/%d, approaching the limit. Consolidate it to under %d memories now with %s: merge overlapping memories into one, and drop stale, wrong, or superseded ones.",
			chattool.MemoryConsolidateThreshold, chattool.MaxMemories, chattool.MemoryConsolidateTarget, chattool.ConsolidateMemoryToolName,
		), result["warning"])
	})
	t.Run("FullPointsAtConsolidate", func(t *testing.T) {
		t.Parallel()
		store := newMemoryStore(chattool.MaxMemories)
		response, _ := runMemoryTool(t, chattool.SaveMemory(store, "platform"), input)
		require.True(t, response.IsError)
		require.Contains(t, response.Content, "memory is full (200/200)")
		require.Contains(t, response.Content, chattool.ConsolidateMemoryToolName)
		require.Len(t, store.memories, chattool.MaxMemories)
	})
}

func TestDeleteMemory(t *testing.T) {
	t.Parallel()
	store := newMemoryStore(1)
	response, result := runMemoryTool(t, chattool.DeleteMemory(store, "platform"), `{"name": "SEEDED-000"}`)
	require.False(t, response.IsError, response.Content)
	require.Equal(t, map[string]any{"deleted": "seeded-000"}, result, "the model does not get the description again")
	require.JSONEq(t, `{"deleted": {"name": "seeded-000", "description": "seeded-000 description"}}`, userResult(t, response))
	require.Empty(t, store.memories)
}

func TestConsolidateMemory(t *testing.T) {
	t.Parallel()
	t.Run("MergesAndMakesRoom", func(t *testing.T) {
		t.Parallel()
		store := newMemoryStore(chattool.MaxMemories)
		response, result := runMemoryTool(t, chattool.ConsolidateMemory(store, "platform"), `{
			"delete": ["seeded-000", "seeded-001", "seeded-002"],
			"save": [
				{"name": "merged", "description": "Merged fact", "body": "Merged body"},
				{"name": "new-fact", "description": "New fact", "body": "New body"}
			]
		}`)
		require.False(t, response.IsError, response.Content)
		require.EqualValues(t, chattool.MaxMemories-1, result["count"])
		require.Equal(t, []any{"seeded-000", "seeded-001", "seeded-002"}, result["deleted"], "the model does not get the descriptions again")
		require.JSONEq(t, `{
			"deleted": [
				{"name": "seeded-000", "description": "seeded-000 description"},
				{"name": "seeded-001", "description": "seeded-001 description"},
				{"name": "seeded-002", "description": "seeded-002 description"}
			],
			"saved": ["merged", "new-fact"]
		}`, userResult(t, response))
		require.Contains(t, result, "warning", "still over the threshold")
		require.NotContains(t, store.memories, "seeded-000")
		require.Contains(t, store.memories, "merged")
		require.Contains(t, store.memories, "new-fact")
	})
	t.Run("ReplacesByName", func(t *testing.T) {
		t.Parallel()
		store := newMemoryStore(1)
		response, result := runMemoryTool(t, chattool.ConsolidateMemory(store, "platform"), `{
			"delete": ["seeded-000"],
			"save": [{"name": "seeded-000", "description": "Corrected", "body": "Corrected body"}]
		}`)
		require.False(t, response.IsError, response.Content)
		require.EqualValues(t, 1, result["count"])
		require.NotContains(t, result, "warning")
		require.Equal(t, "Corrected body", store.memories["seeded-000"].Body)
	})
	t.Run("InvalidInputAppliesNothing", func(t *testing.T) {
		t.Parallel()
		for _, input := range []string{
			`{}`,
			`{"delete": ["Not Valid"]}`,
			`{"delete": ["seeded-000"], "save": [{"name": "ok", "description": "", "body": "body"}]}`,
		} {
			store := newMemoryStore(1)
			response, _ := runMemoryTool(t, chattool.ConsolidateMemory(store, "platform"), input)
			require.True(t, response.IsError, input)
			require.Contains(t, store.memories, "seeded-000", input)
		}
	})
}

// TestProjectMemoryStoreConsolidateIsAtomic runs against Postgres because the
// guarantee under test is the transaction rollback. It also checks that only
// committed changes are audited, one entry per memory created or deleted.
func TestProjectMemoryStoreConsolidateIsAtomic(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	project := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: user.ID})
	var audited []string
	store := chattool.NewProjectMemoryStore(db, project.ID, org.ID, user.ID, func(_ context.Context, action database.AuditAction, oldMemory, newMemory database.ChatProjectMemory) {
		switch action {
		case database.AuditActionCreate:
			require.Equal(t, uuid.Nil, oldMemory.ID)
			audited = append(audited, "create "+newMemory.Name)
		case database.AuditActionDelete:
			require.Equal(t, uuid.Nil, newMemory.ID)
			audited = append(audited, "delete "+oldMemory.Name)
		default:
			t.Fatalf("unexpected audit action %q", action)
		}
	})
	takeAudited := func() []string {
		out := audited
		audited = nil
		return out
	}
	names := func() []string {
		entries, err := store.List(ctx)
		require.NoError(t, err)
		out := make([]string, len(entries))
		for i, entry := range entries {
			out[i] = entry.Name
		}
		return out
	}
	input := func(name string) chattool.MemoryInput {
		return chattool.MemoryInput{Name: name, Description: name + " description", Body: name + " body"}
	}

	for _, name := range []string{"alpha", "beta"} {
		_, err := store.Insert(ctx, input(name))
		require.NoError(t, err)
	}
	_, err := store.Insert(ctx, input("alpha"))
	require.ErrorIs(t, err, chattool.ErrMemoryExists)
	require.Equal(t, []string{"create alpha", "create beta"}, takeAudited())

	// A missing delete rolls back the deletes and saves before it.
	_, _, err = store.Consolidate(ctx, []string{"alpha", "missing"}, []chattool.MemoryInput{input("gamma")})
	require.ErrorIs(t, err, chattool.ErrMemoryNotFound)
	require.Equal(t, []string{"alpha", "beta"}, names())

	// A duplicate save rolls back the deletes before it.
	_, _, err = store.Consolidate(ctx, []string{"alpha"}, []chattool.MemoryInput{input("gamma"), input("gamma")})
	require.ErrorIs(t, err, chattool.ErrMemoryExists)
	require.Equal(t, []string{"alpha", "beta"}, names())
	require.Empty(t, takeAudited(), "rolled-back consolidations are not audited")

	// Deletes run first, so a save may reuse a deleted name.
	deleted, count, err := store.Consolidate(ctx, []string{"alpha", "beta"}, []chattool.MemoryInput{input("alpha"), input("merged")})
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	require.Equal(t, []chattool.MemoryIndexEntry{
		{Name: "alpha", Description: "alpha description"},
		{Name: "beta", Description: "beta description"},
	}, deleted)
	require.Equal(t, []string{"alpha", "merged"}, names())
	require.Equal(t, []string{"delete alpha", "delete beta", "create alpha", "create merged"}, takeAudited())

	// A result over the cap rolls back.
	saves := make([]chattool.MemoryInput, chattool.MaxMemories-1)
	for i := range saves {
		saves[i] = input(fmt.Sprintf("fill-%03d", i))
	}
	_, _, err = store.Consolidate(ctx, nil, saves)
	require.ErrorIs(t, err, chattool.ErrMemoryLimit)
	require.Equal(t, []string{"alpha", "merged"}, names())
	require.Empty(t, takeAudited())
	_, count, err = store.Consolidate(ctx, []string{"merged"}, saves)
	require.NoError(t, err)
	require.EqualValues(t, chattool.MaxMemories, count)
	require.Len(t, takeAudited(), 1+len(saves))

	deletedAlpha, err := store.Delete(ctx, "alpha")
	require.NoError(t, err)
	require.Equal(t, chattool.MemoryIndexEntry{Name: "alpha", Description: "alpha description"}, deletedAlpha)
	_, err = store.Delete(ctx, "alpha")
	require.ErrorIs(t, err, chattool.ErrMemoryNotFound)
	require.Equal(t, []string{"delete alpha"}, takeAudited())
}
