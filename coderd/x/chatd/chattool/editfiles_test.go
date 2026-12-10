package chattool_test

import (
	"context"
	"net/http"
	"testing"

	"charm.land/fantasy"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
)

func TestEditFiles(t *testing.T) {
	t.Parallel()

	editReq := func(path string) workspacesdk.FileEditRequest {
		return workspacesdk.FileEditRequest{
			Files:       []workspacesdk.FileEdits{{Path: path, Edits: []workspacesdk.FileEdit{{OldText: "old", NewText: "new"}}}},
			IncludeDiff: true,
		}
	}

	runPlanPathContractTests(t, planPathToolSpec{
		toolName:       "edit_files",
		hasResolvePath: true,
		wrapBatchErr:   editFilesBatchRejectedMessage,
		makeTool: func(getConn func(context.Context) (workspacesdk.AgentConn, error), resolve func(context.Context) (string, string, error), isPlanTurn bool) fantasy.AgentTool {
			return chattool.EditFiles(chattool.EditFilesOptions{GetWorkspaceConn: getConn, ResolvePlanPath: resolve, IsPlanTurn: isPlanTurn})
		},
		makeInput: func(path string) string {
			return `{"files":[{"path":"` + path + `","edits":[{"old_text":"old","new_text":"new"}]}]}`
		},
		expectSuccess: func(conn *agentconnmock.MockAgentConn, path string) {
			conn.EXPECT().EditFiles(gomock.Any(), editReq(path)).Return(workspacesdk.FileEditResponse{}, nil)
		},
	})

	t.Run("SchemaUsesOldTextNewText", func(t *testing.T) {
		t.Parallel()
		info := chattool.EditFiles(chattool.EditFilesOptions{}).Info()
		items := info.Parameters["files"].(map[string]any)["items"].(map[string]any)
		props := items["properties"].(map[string]any)
		editItems := props["edits"].(map[string]any)["items"].(map[string]any)
		editProps := editItems["properties"].(map[string]any)

		for _, k := range []string{"old_text", "new_text", "replace_all"} {
			assert.Contains(t, editProps, k)
		}
		assert.NotContains(t, editProps, "search")
		assert.NotContains(t, editProps, "replace")
		assert.Contains(t, editProps["old_text"].(map[string]any)["description"], "fuzzy")
		assert.Contains(t, editProps["new_text"].(map[string]any)["description"], "replaces old_text")
		assert.Contains(t, editProps["replace_all"].(map[string]any)["description"], "every match")
		assert.Contains(t, props["path"].(map[string]any)["description"], "absolute path")

		reqFields := editItems["required"].([]string)
		assert.Contains(t, reqFields, "old_text")
		assert.Contains(t, reqFields, "new_text")
		assert.NotContains(t, reqFields, "replace_all")
	})

	t.Run("MalformedEntriesReturnEntryIndexedErrors", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name, input, wantErr string
		}{
			{"MissingPath", `{"files":[{"path":"/home/coder/a.txt","edits":[{"old_text":"old","new_text":"new"}]},{"edits":[{"old_text":"old","new_text":"new"}]}]}`, "files[1].path is required; provide the absolute path of the file to edit; no files in this batch were applied"},
			{"EmptyEdits", `{"files":[{"path":"/home/coder/a.txt","edits":[]}]}`, "files[0].edits must contain at least one edit; no files in this batch were applied"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				tool := chattool.EditFiles(chattool.EditFilesOptions{GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil }})
				resp := runTool(t, tool, "edit_files", tc.input)
				assert.True(t, resp.IsError)
				assert.Equal(t, tc.wantErr, resp.Content)
			})
		}
	})

	t.Run("AgentAPIErrorOmitsTransportNoise", func(t *testing.T) {
		t.Parallel()
		conn := newMockConn(t)
		sdkErr := codersdk.NewTestError(http.StatusBadRequest, "POST", "http://[fd7a::1]:4/api/v0/edit-files")
		sdkErr.Message = `file path must be absolute: "a.txt"`
		sdkErr.Helper = "Use an absolute path."
		sdkErr.Detail = "some detail"
		sdkErr.Validations = []codersdk.ValidationError{{Field: "path", Detail: "must be absolute"}}
		conn.EXPECT().EditFiles(gomock.Any(), gomock.Any()).Return(workspacesdk.FileEditResponse{}, xerrors.Errorf("do request: %w", sdkErr))

		tool := chattool.EditFiles(chattool.EditFilesOptions{GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil }})
		resp := runTool(t, tool, "edit_files", `{"files":[{"path":"a.txt","edits":[{"old_text":"old","new_text":"new"}]}]}`)
		assert.True(t, resp.IsError)
		assert.Equal(t, "file path must be absolute: \"a.txt\": Use an absolute path.: some detail\n- path: must be absolute", resp.Content)
	})

	t.Run("PlanTurnRejectsMixedPaths", func(t *testing.T) {
		t.Parallel()
		const planPath = "/home/coder/.coder/plans/PLAN-test-uuid.md"
		connCalled := false
		tool := chattool.EditFiles(chattool.EditFilesOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { connCalled = true; return newMockConn(t), nil },
			ResolvePlanPath:  func(context.Context) (string, string, error) { return planPath, "/home/coder", nil },
			IsPlanTurn:       true,
		})
		resp := runTool(t, tool, "edit_files", `{"files":[{"path":"`+planPath+`","edits":[{"old_text":"old","new_text":"new"}]},{"path":"/home/coder/README.md","edits":[{"old_text":"old","new_text":"new"}]}]}`)
		assert.True(t, resp.IsError)
		assert.Equal(t, "during plan turns, edit_files is restricted to "+planPath, resp.Content)
		assert.False(t, connCalled)
	})

	t.Run("MultiFileBatchWithHomeRootPlanPath", func(t *testing.T) {
		t.Parallel()
		conn := newMockConn(t)
		resolveCalls := 0
		tool := chattool.EditFiles(chattool.EditFilesOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
			ResolvePlanPath: func(context.Context) (string, string, error) {
				resolveCalls++
				return "/Users/dev/.coder/plans/PLAN-chat.md", "/Users/dev", nil
			},
		})
		resp := runTool(t, tool, "edit_files", `{"files":[{"path":"/Users/dev/subdir/plan.md","edits":[{"old_text":"old","new_text":"new"}]},{"path":"/Users/dev/plan.md","edits":[{"old_text":"old","new_text":"new"}]}]}`)
		assert.True(t, resp.IsError)
		assert.Equal(t, 1, resolveCalls)
		assert.Equal(t, editFilesBatchRejectedMessage(sharedPlanPathResolvedMessage("/Users/dev/plan.md", "/Users/dev/.coder/plans/PLAN-chat.md")), resp.Content)
	})

	t.Run("MapsOldTextNewTextAndCarriesFileResults", func(t *testing.T) {
		t.Parallel()
		conn := newMockConn(t)
		const target = "/home/coder/target.txt"
		wantDiff := "--- " + target + "\n+++ " + target + "\n@@ -1 +1 @@\n-old\n+new\n"
		conn.EXPECT().EditFiles(gomock.Any(), editReq(target)).
			Return(workspacesdk.FileEditResponse{Files: []workspacesdk.FileEditResult{{Path: target, Diff: wantDiff}}}, nil)

		tool := chattool.EditFiles(chattool.EditFilesOptions{GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil }})
		resp := runTool(t, tool, "edit_files", `{"files":[{"path":"`+target+`","edits":[{"old_text":"old","new_text":"new"}]}]}`)
		require.False(t, resp.IsError, resp.Content)
		decoded := decodeJSON[struct {
			OK    bool                          `json:"ok"`
			Files []workspacesdk.FileEditResult `json:"files"`
		}](t, resp)
		assert.True(t, decoded.OK)
		assert.Equal(t, []workspacesdk.FileEditResult{{Path: target, Diff: wantDiff}}, decoded.Files)
	})
}
