package agentselect_test

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"github.com/coder/coder/v2/coderd/database"
	"github.com/coder/coder/v2/coderd/x/chatd/agentselect"
)

func TestFindChatAgentAndIsChatAgent(t *testing.T) {
	t.Parallel()

	root := func(name string, order int32) database.WorkspaceAgent {
		return database.WorkspaceAgent{ID: uuid.New(), Name: name, DisplayOrder: order}
	}
	rootID := func(id, name string, order int32) database.WorkspaceAgent {
		return database.WorkspaceAgent{ID: uuid.MustParse(id), Name: name, DisplayOrder: order}
	}
	child := func(name string, order int32) database.WorkspaceAgent {
		a := root(name, order)
		a.ParentID = uuid.NullUUID{UUID: uuid.New(), Valid: true}
		return a
	}

	for _, tt := range []struct {
		name      string
		agents    []database.WorkspaceAgent
		wantIndex int
		wantErrs  []string
	}{
		{"SingleSuffix", []database.WorkspaceAgent{root("alpha", 0), root("dev-coderd-chat", 2), root("zeta", 1)}, 1, nil},
		{"SuffixCaseInsensitive", []database.WorkspaceAgent{root("alpha", 0), root("Dev-Coderd-Chat", 2), root("zeta", 1)}, 1, nil},
		{"FallbackByOrderThenName", []database.WorkspaceAgent{root("zeta", 2), root("bravo", 1), root("alpha", 1)}, 2, nil},
		{"FallbackCaseInsensitiveName", []database.WorkspaceAgent{root("Bravo", 3), root("alpha", 3), root("charlie", 3)}, 1, nil},
		{"CaseOnlyNameTie", []database.WorkspaceAgent{root("Dev", 0), root("dev", 0)}, 0, nil},
		{"ExactNameTieByID", []database.WorkspaceAgent{rootID("00000000-0000-0000-0000-000000000002", "dev", 0), rootID("00000000-0000-0000-0000-000000000001", "dev", 0)}, 1, nil},
		{"ChildSuffixIgnored", []database.WorkspaceAgent{root("alpha", 1), child("child-coderd-chat", 0), root("bravo", 0)}, 2, nil},
		{"ChildIgnoredWithRootMatch", []database.WorkspaceAgent{root("alpha", 0), child("child-coderd-chat", 1), root("root-coderd-chat", 2)}, 2, nil},
		{"SingleRoot", []database.WorkspaceAgent{root("solo", 5)}, 0, nil},
		{"SuffixWinsAnyOrder", []database.WorkspaceAgent{root("alpha", 0), root("zeta", 1), root("preferred-coderd-chat", 99)}, 2, nil},
		{"MultipleSuffixError", []database.WorkspaceAgent{root("alpha-coderd-chat", 2), root("beta-coderd-chat", 1), root("gamma", 0)}, 0, []string{fmt.Sprintf("multiple agents match the chat suffix %q", agentselect.Suffix), "alpha-coderd-chat", "beta-coderd-chat", "only one agent should use this suffix"}},
		{"Empty", nil, 0, []string{"no eligible workspace agents found"}},
		{"OnlyChildren", []database.WorkspaceAgent{child("alpha", 0), child("beta-coderd-chat", 1)}, 0, []string{"no eligible workspace agents found"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := agentselect.FindChatAgent(tt.agents)
			if len(tt.wantErrs) > 0 {
				for _, s := range tt.wantErrs {
					require.ErrorContains(t, err, s)
				}
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.agents[tt.wantIndex], got)
		})
	}

	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"agent-coderd-chat", true},
		{"agent-CODERD-CHAT", true},
		{"agent-Coderd-Chat", true},
		{"-coderd-chat", true},
		{"my-agent", false},
		{"agent-coderd", false},
	} {
		require.Equal(t, tc.want, agentselect.IsChatAgent(tc.in), tc.in)
	}
}
