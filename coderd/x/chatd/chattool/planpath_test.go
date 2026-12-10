package chattool_test

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
)

func TestPlanPathPublicHelpers(t *testing.T) {
	t.Parallel()

	t.Run("ResolveWorkspaceHome", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			resp     workspacesdk.LSResponse
			lsErr    error
			want     string
			errMatch string
		}{
			{"StandardLinuxHome", workspacesdk.LSResponse{AbsolutePathString: "/home/coder"}, nil, "/home/coder", ""},
			{"NonStandardHome", workspacesdk.LSResponse{AbsolutePathString: "/Users/dev"}, nil, "/Users/dev", ""},
			{"LSError", workspacesdk.LSResponse{}, xerrors.New("list failed"), "", "list failed"},
			{"Empty", workspacesdk.LSResponse{AbsolutePathString: ""}, nil, "", "workspace home path is empty"},
			{"Whitespace", workspacesdk.LSResponse{AbsolutePathString: " \t\n "}, nil, "", "workspace home path is empty"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				conn.EXPECT().LS(gomock.Any(), "", workspacesdk.LSRequest{Path: []string{}, Relativity: workspacesdk.LSRelativityHome}).Return(tc.resp, tc.lsErr)
				got, err := chattool.ResolveWorkspaceHome(context.Background(), conn)
				if tc.errMatch != "" {
					require.ErrorContains(t, err, tc.errMatch)
					require.Empty(t, got)
					return
				}
				require.NoError(t, err)
				require.Equal(t, tc.want, got)
			})
		}
	})

	t.Run("PlanPathForChat", func(t *testing.T) {
		t.Parallel()
		id1 := uuid.MustParse("123e4567-e89b-12d3-a456-426614174000")
		id2 := uuid.MustParse("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee")
		id3 := uuid.MustParse("f47ac10b-58cc-4372-a567-0e02b2c3d479")
		require.Equal(t, "/home/coder/.coder/plans/PLAN-123e4567-e89b-12d3-a456-426614174000.md", chattool.PlanPathForChat("/home/coder", id1))
		require.Equal(t, "/Users/dev/.coder/plans/PLAN-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee.md", chattool.PlanPathForChat("/Users/dev", id2))
		got := chattool.PlanPathForChat("/workspace/home", id3)
		require.True(t, strings.HasPrefix(got, "/workspace/home/.coder/plans/PLAN-") && strings.HasSuffix(got, id3.String()+".md"))
	})

	t.Run("LooksLikeHomePlanFile", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			requested, home string
			want            bool
		}{
			{"/home/coder/PLAN.md", "/home/coder", true},
			{"/home/coder/plan.md", "/home/coder", true},
			{"/home/coder/Plan.md", "/home/coder", true},
			{"/home/coder/PLAN.MD", "/home/coder", true},
			{"/Users/dev/plan.md", "/Users/dev", true},
			{"/home/coder/myproject/plan.md", "/home/coder", false},
			{"/home/coder/.coder/plans/PLAN-123e4567-e89b-12d3-a456-426614174000.md", "/home/coder", false},
			{"/home/coder/README.md", "/home/coder", false},
			{"/home/coder/plan.txt", "/home/coder", false},
			{"", "/home/coder", false},
			{"/home/coder/plan.md", "/Users/dev", false},
		} {
			require.Equal(t, tc.want, chattool.LooksLikeHomePlanFile(tc.requested, tc.home), tc.requested)
		}
	})
}
