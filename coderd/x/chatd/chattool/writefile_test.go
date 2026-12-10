package chattool_test

import (
	"context"
	"io"
	"strings"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
)

func TestWriteFile(t *testing.T) {
	t.Parallel()
	runPlanPathContractTests(t, planPathToolSpec{
		toolName:       "write_file",
		hasResolvePath: true,
		makeTool: func(getConn func(context.Context) (workspacesdk.AgentConn, error), resolve func(context.Context) (string, string, error), isPlanTurn bool) fantasy.AgentTool {
			return chattool.WriteFile(chattool.WriteFileOptions{GetWorkspaceConn: getConn, ResolvePlanPath: resolve, IsPlanTurn: isPlanTurn})
		},
		makeInput: func(path string) string { return `{"path":"` + path + `","content":"# Plan"}` },
		expectSuccess: func(conn *agentconnmock.MockAgentConn, path string) {
			conn.EXPECT().WriteFile(gomock.Any(), path, gomock.Any()).DoAndReturn(func(_ context.Context, gotPath string, r io.Reader) error {
				data, err := io.ReadAll(r)
				require.NoError(t, err)
				require.Equal(t, path, gotPath)
				require.Equal(t, "# Plan", string(data))
				return nil
			})
		},
		assertSuccess: func(t *testing.T, resp fantasy.ToolResponse) {
			assert.Equal(t, `{"ok":true}`, strings.TrimSpace(resp.Content))
		},
	})
}
