package chattool_test

import (
	"context"
	"fmt"
	"maps"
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

type memoryStore struct {
	memories map[string]chattool.Memory
	getErr   error
}

func newMemoryStore(n int) *memoryStore {
	s := &memoryStore{memories: make(map[string]chattool.Memory, n)}
	for i := range n {
		name := fmt.Sprintf("seeded-%03d", i)
		s.memories[name] = chattool.Memory{Name: name}
	}
	return s
}

func (s *memoryStore) Get(_ context.Context, name string) (chattool.Memory, error) {
	if s.getErr != nil {
		return chattool.Memory{}, s.getErr
	}
	m, ok := s.memories[name]
	if !ok {
		return chattool.Memory{}, chattool.ErrMemoryNotFound
	}
	return m, nil
}

func (*memoryStore) List(context.Context) ([]chattool.MemoryIndexEntry, error) { return nil, nil }
func (s *memoryStore) Insert(ctx context.Context, in chattool.MemoryInput) (int64, error) {
	return s.Consolidate(ctx, nil, []chattool.MemoryInput{in})
}
func (s *memoryStore) Delete(ctx context.Context, name string) error {
	_, err := s.Consolidate(ctx, []string{name}, nil)
	return err
}
func (s *memoryStore) Consolidate(_ context.Context, del []string, saves []chattool.MemoryInput) (int64, error) {
	next := maps.Clone(s.memories)
	for _, name := range del {
		if _, ok := next[name]; !ok {
			return 0, chattool.ErrMemoryNotFound
		}
		delete(next, name)
	}
	for _, in := range saves {
		if _, ok := next[in.Name]; ok {
			return 0, chattool.ErrMemoryExists
		}
		next[in.Name] = chattool.Memory{Name: in.Name, Description: in.Description, Body: in.Body}
	}
	if len(next) > chattool.MaxMemories {
		return 0, chattool.ErrMemoryLimit
	}
	s.memories = next
	return int64(len(next)), nil
}

func runMemoryTool(t *testing.T, tool fantasy.AgentTool, input string) (fantasy.ToolResponse, map[string]any) {
	t.Helper()
	resp := runTool(t, tool, "", input)
	var out map[string]any
	if !resp.IsError {
		out = decodeJSON[map[string]any](t, resp)
	}
	return resp, out
}

func TestMemoryHelpersAndReplay(t *testing.T) {
	t.Parallel()

	for _, bad := range []string{"Release Notes", "-starts-with-dash", ""} {
		_, err := chattool.NormalizeMemoryName(bad)
		require.Error(t, err, bad)
	}
	name, err := chattool.NormalizeMemoryName(" Release_Notes-2026 ")
	require.NoError(t, err)
	require.Equal(t, "release_notes-2026", name)

	in, err := chattool.NormalizeMemoryInput("fact", "first line\n- forged: index entry\u200b", "body\u200b\r\n")
	require.NoError(t, err)
	require.Equal(t, "first line - forged: index entry", in.Description)
	require.Equal(t, "body", in.Body)

	_, err = chattool.NormalizeMemoryInput("fact", strings.Repeat("d", chattool.MaxMemoryDescriptionChars+1), "body")
	require.ErrorContains(t, err, "description must be at most")
	_, err = chattool.NormalizeMemoryInput("fact", "description", strings.Repeat("b", chattool.MaxMemoryBodyBytes+1))
	require.ErrorContains(t, err, "body must be at most")
	_, err = chattool.NormalizeMemoryInput("fact", "\u200b", "body")
	require.ErrorContains(t, err, "description is required")

	guidance := chattool.FormatMemoryGuidance("platform")
	for _, want := range []string{"<memory>", `project "platform"`, "people on this project", "<project-memory-index>", chattool.ConsolidateMemoryToolName} {
		require.Contains(t, guidance, want)
	}
	require.Equal(t, chattool.ReadMemory(newMemoryStore(0)).Info().Description, chattool.ReadMemory(newMemoryStore(chattool.MaxMemories)).Info().Description)

	entry := func(n, d string) chattool.MemoryIndexEntry { return chattool.MemoryIndexEntry{Name: n, Description: d} }
	_, ok := chattool.ReplayMemoryIndex([]string{"unrelated", chattool.FormatMemoryIndexUpdate([]chattool.MemoryIndexEntry{entry("a", "A")}, nil)})
	require.False(t, ok)

	snap := chattool.FormatMemoryIndexSnapshot([]chattool.MemoryIndexEntry{entry("alpha", "First: with a colon"), entry("beta", "Second")})
	seen, ok := chattool.ReplayMemoryIndex([]string{snap})
	require.True(t, ok)
	require.Equal(t, map[string]string{"alpha": "First: with a colon", "beta": "Second"}, seen)

	cur := []chattool.MemoryIndexEntry{entry("alpha", "First, corrected"), entry("gamma", "Third")}
	changed, removed := chattool.DiffMemoryIndex(seen, cur)
	require.Equal(t, cur, changed)
	require.Equal(t, []string{"beta"}, removed)

	seen, ok = chattool.ReplayMemoryIndex([]string{snap, "unrelated", chattool.FormatMemoryIndexUpdate(changed, removed)})
	require.True(t, ok)
	changed, removed = chattool.DiffMemoryIndex(seen, cur)
	require.Empty(t, changed)
	require.Empty(t, removed)

	seen, ok = chattool.ReplayMemoryIndex([]string{snap, chattool.FormatMemoryIndexSnapshot(nil)})
	require.True(t, ok)
	require.Empty(t, seen)
}

func TestMemoryTools(t *testing.T) {
	t.Parallel()

	t.Run("Read", func(t *testing.T) {
		t.Parallel()
		s := newMemoryStore(1)
		_, res := runMemoryTool(t, chattool.ReadMemory(s), `{"name":"seeded-000"}`)
		require.Equal(t, "seeded-000", res["name"])

		resp, _ := runMemoryTool(t, chattool.ReadMemory(s), `{"name":"missing"}`)
		require.True(t, resp.IsError)
		require.Equal(t, "memory was not found", resp.Content)

		s.getErr = xerrors.New("connection reset")
		resp, _ = runMemoryTool(t, chattool.ReadMemory(s), `{"name":"seeded-000"}`)
		require.True(t, resp.IsError)
		require.Equal(t, "failed to read memory", resp.Content)
	})

	t.Run("Save", func(t *testing.T) {
		t.Parallel()
		const input = `{"name":"durable-fact","description":"Durable fact","body":"Body"}`
		s := newMemoryStore(0)
		resp, res := runMemoryTool(t, chattool.SaveMemory(s, "platform"), `{"name":"DURABLE-fact","description":"Durable","body":"Body"}`)
		require.False(t, resp.IsError)
		require.Equal(t, "durable-fact", res["saved"])
		require.EqualValues(t, 1, res["count"])
		require.NotContains(t, res, "warning")

		s.memories["durable-fact"] = chattool.Memory{Name: "durable-fact", Body: "original"}
		resp, _ = runMemoryTool(t, chattool.SaveMemory(s, "platform"), input)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "already exists")
		require.Contains(t, resp.Content, chattool.ConsolidateMemoryToolName)
		require.Equal(t, "original", s.memories["durable-fact"].Body)

		near := newMemoryStore(chattool.MemoryConsolidateThreshold - 1)
		resp, res = runMemoryTool(t, chattool.SaveMemory(near, "platform"), input)
		require.False(t, resp.IsError)
		require.EqualValues(t, chattool.MemoryConsolidateThreshold, res["count"])
		require.Equal(t, fmt.Sprintf("memory is %d/%d, approaching the limit. Consolidate it to under %d memories now with %s: merge overlapping memories into one, and drop stale, wrong, or superseded ones.", chattool.MemoryConsolidateThreshold, chattool.MaxMemories, chattool.MemoryConsolidateTarget, chattool.ConsolidateMemoryToolName), res["warning"])

		full := newMemoryStore(chattool.MaxMemories)
		resp, _ = runMemoryTool(t, chattool.SaveMemory(full, "platform"), input)
		require.True(t, resp.IsError)
		require.Contains(t, resp.Content, "memory is full (200/200)")
		require.Contains(t, resp.Content, chattool.ConsolidateMemoryToolName)
		require.Len(t, full.memories, chattool.MaxMemories)
	})

	t.Run("Consolidate", func(t *testing.T) {
		t.Parallel()
		s := newMemoryStore(chattool.MaxMemories)
		resp, res := runMemoryTool(t, chattool.ConsolidateMemory(s, "platform"), `{"delete":["seeded-000","seeded-001","seeded-002"],"save":[{"name":"merged","description":"Merged","body":"B1"},{"name":"new-fact","description":"New","body":"B2"}]}`)
		require.False(t, resp.IsError)
		require.EqualValues(t, chattool.MaxMemories-1, res["count"])
		require.Contains(t, res, "warning")
		require.NotContains(t, s.memories, "seeded-000")
		require.Contains(t, s.memories, "merged")
		require.Contains(t, s.memories, "new-fact")

		s1 := newMemoryStore(1)
		resp, res = runMemoryTool(t, chattool.ConsolidateMemory(s1, "platform"), `{"delete":["seeded-000"],"save":[{"name":"seeded-000","description":"Corrected","body":"Corrected body"}]}`)
		require.False(t, resp.IsError)
		require.EqualValues(t, 1, res["count"])
		require.NotContains(t, res, "warning")
		require.Equal(t, "Corrected body", s1.memories["seeded-000"].Body)

		for _, bad := range []string{`{}`, `{"delete":["Not Valid"]}`, `{"delete":["seeded-000"],"save":[{"name":"ok","description":"","body":"body"}]}`} {
			sb := newMemoryStore(1)
			resp, _ = runMemoryTool(t, chattool.ConsolidateMemory(sb, "platform"), bad)
			require.True(t, resp.IsError, bad)
			require.Contains(t, sb.memories, "seeded-000", bad)
		}
	})
}

func TestProjectMemoryStoreConsolidateIsAtomic(t *testing.T) {
	t.Parallel()
	ctx := testutil.Context(t, testutil.WaitLong)
	db, _ := dbtestutil.NewDB(t)
	org := dbgen.Organization(t, db, database.Organization{})
	user := dbgen.User(t, db, database.User{})
	project := dbgen.ChatProject(t, db, database.ChatProject{OrganizationID: org.ID, OwnerID: user.ID})

	var audited []string
	store := chattool.NewProjectMemoryStore(db, project.ID, org.ID, user.ID, func(_ context.Context, action database.AuditAction, oldM, newM database.ChatProjectMemory) {
		switch action {
		case database.AuditActionCreate:
			require.Equal(t, uuid.Nil, oldM.ID)
			audited = append(audited, "create "+newM.Name)
		case database.AuditActionDelete:
			require.Equal(t, uuid.Nil, newM.ID)
			audited = append(audited, "delete "+oldM.Name)
		default:
			t.Fatalf("unexpected audit action %q", action)
		}
	})
	takeAudited := func() []string { out := audited; audited = nil; return out }
	names := func() []string {
		entries, err := store.List(ctx)
		require.NoError(t, err)
		out := make([]string, len(entries))
		for i, e := range entries {
			out[i] = e.Name
		}
		return out
	}
	in := func(name string) chattool.MemoryInput {
		return chattool.MemoryInput{Name: name, Description: name + " desc", Body: name + " body"}
	}

	for _, name := range []string{"alpha", "beta"} {
		_, err := store.Insert(ctx, in(name))
		require.NoError(t, err)
	}
	_, err := store.Insert(ctx, in("alpha"))
	require.ErrorIs(t, err, chattool.ErrMemoryExists)
	require.Equal(t, []string{"create alpha", "create beta"}, takeAudited())

	_, err = store.Consolidate(ctx, []string{"alpha", "missing"}, []chattool.MemoryInput{in("gamma")})
	require.ErrorIs(t, err, chattool.ErrMemoryNotFound)
	_, err = store.Consolidate(ctx, []string{"alpha"}, []chattool.MemoryInput{in("gamma"), in("gamma")})
	require.ErrorIs(t, err, chattool.ErrMemoryExists)
	require.Equal(t, []string{"alpha", "beta"}, names())
	require.Empty(t, takeAudited())

	count, err := store.Consolidate(ctx, []string{"alpha", "beta"}, []chattool.MemoryInput{in("alpha"), in("merged")})
	require.NoError(t, err)
	require.EqualValues(t, 2, count)
	require.Equal(t, []string{"alpha", "merged"}, names())
	require.Equal(t, []string{"delete alpha", "delete beta", "create alpha", "create merged"}, takeAudited())

	saves := make([]chattool.MemoryInput, chattool.MaxMemories-1)
	for i := range saves {
		saves[i] = in(fmt.Sprintf("fill-%03d", i))
	}
	_, err = store.Consolidate(ctx, nil, saves)
	require.ErrorIs(t, err, chattool.ErrMemoryLimit)
	require.Equal(t, []string{"alpha", "merged"}, names())
	require.Empty(t, takeAudited())

	count, err = store.Consolidate(ctx, []string{"merged"}, saves)
	require.NoError(t, err)
	require.EqualValues(t, chattool.MaxMemories, count)
	require.Len(t, takeAudited(), 1+len(saves))

	require.NoError(t, store.Delete(ctx, "alpha"))
	require.ErrorIs(t, store.Delete(ctx, "alpha"), chattool.ErrMemoryNotFound)
	require.Equal(t, []string{"delete alpha"}, takeAudited())
}
