package chattool_test

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"charm.land/fantasy"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"golang.org/x/xerrors"

	"github.com/coder/coder/v2/coderd/x/chatd/chattool"
	"github.com/coder/coder/v2/codersdk/workspacesdk"
	"github.com/coder/coder/v2/codersdk/workspacesdk/agentconnmock"
)

type proposePlanResponse struct {
	OK        bool   `json:"ok"`
	Path      string `json:"path"`
	Kind      string `json:"kind"`
	FileID    string `json:"file_id"`
	MediaType string `json:"media_type"`
}

func TestProposePlan(t *testing.T) {
	t.Parallel()
	const maxPlan = int64(32*1024 + 1)

	runPlanPathContractTests(t, planPathToolSpec{
		toolName:            "propose_plan",
		skipPlanTurnGeneric: true,
		skipNonShared:       true,
		makeTool: func(getConn func(context.Context) (workspacesdk.AgentConn, error), resolve func(context.Context) (string, string, error), isPlanTurn bool) fantasy.AgentTool {
			storeFile, _ := fakeStoreFile(t)
			return chattool.ProposePlan(chattool.ProposePlanOptions{GetWorkspaceConn: getConn, ResolvePlanPath: resolve, StoreFile: storeFile, IsPlanTurn: isPlanTurn})
		},
		makeInput: func(path string) string { return `{"path":"` + path + `"}` },
		expectSuccess: func(conn *agentconnmock.MockAgentConn, path string) {
			conn.EXPECT().ReadFile(gomock.Any(), path, int64(0), maxPlan).Return(io.NopCloser(strings.NewReader("# Plan")), "text/markdown", nil)
		},
	})

	t.Run("ValidationAndIOErrors", func(t *testing.T) {
		t.Parallel()
		for _, tc := range []struct {
			name     string
			input    string
			nilConn  bool
			nilStore bool
			connErr  error
			readPath string
			reader   io.Reader
			readErr  error
			storeErr error
			wantErr  string
			exact    bool
		}{
			{name: "EmptyPath", input: `{"path":""}`, wantErr: "path is required (use the chat-specific absolute plan path)", exact: true},
			{name: "WhitespacePath", input: `{"path":"  "}`, wantErr: "path is required (use the chat-specific absolute plan path)", exact: true},
			{name: "NonMdPath", input: `{"path":"/home/coder/plan.txt"}`, wantErr: "path must end with .md", exact: true},
			{name: "OversizedFile", input: `{"path":"/home/coder/PLAN.md"}`, readPath: "/home/coder/PLAN.md", reader: strings.NewReader(strings.Repeat("x", 32*1024+1)), wantErr: "plan file exceeds 32 KiB size limit", exact: true},
			{name: "FileNotFound", input: `{"path":"/home/coder/PLAN.md"}`, readPath: "/home/coder/PLAN.md", readErr: xerrors.New("file not found"), wantErr: "file not found"},
			{name: "ReadFileError", input: `{"path":"/home/coder/PLAN.md"}`, readPath: "/home/coder/PLAN.md", readErr: xerrors.New("read failed"), wantErr: "read failed", exact: true},
			{name: "ReadAllError", input: `{"path":"/home/coder/PLAN.md"}`, readPath: "/home/coder/PLAN.md", reader: iotest.ErrReader(xerrors.New("connection reset")), wantErr: "connection reset"},
			{name: "StoreFileError", input: `{"path":"/home/coder/PLAN.md"}`, readPath: "/home/coder/PLAN.md", reader: strings.NewReader("# Plan"), storeErr: xerrors.New("storage unavailable"), wantErr: "failed to store plan file: storage unavailable", exact: true},
			{name: "WorkspaceConnError", input: `{"path":"/home/coder/PLAN.md"}`, connErr: xerrors.New("connection failed"), wantErr: "connection failed"},
			{name: "NilWorkspaceResolver", input: `{"path":"/home/coder/PLAN.md"}`, nilConn: true, wantErr: "workspace connection resolver is not configured"},
			{name: "NilStoreFile", input: `{"path":"/home/coder/PLAN.md"}`, nilStore: true, wantErr: "file storage is not configured"},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Parallel()
				conn := newMockConn(t)
				if tc.readPath != "" {
					var rc io.ReadCloser
					if tc.reader != nil {
						rc = io.NopCloser(tc.reader)
					}
					conn.EXPECT().ReadFile(gomock.Any(), tc.readPath, int64(0), maxPlan).Return(rc, "text/markdown", tc.readErr)
				}
				opts := chattool.ProposePlanOptions{}
				if !tc.nilConn {
					opts.GetWorkspaceConn = func(context.Context) (workspacesdk.AgentConn, error) {
						if tc.connErr != nil {
							return nil, tc.connErr
						}
						return conn, nil
					}
				}
				if !tc.nilStore {
					sf, _ := fakeStoreFile(t)
					if tc.storeErr != nil {
						sf = func(context.Context, string, string, []byte) (chattool.AttachmentMetadata, error) {
							return chattool.AttachmentMetadata{}, tc.storeErr
						}
					}
					opts.StoreFile = sf
				}
				resp := runTool(t, chattool.ProposePlan(opts), "propose_plan", tc.input)
				assert.True(t, resp.IsError)
				if tc.exact {
					assert.Equal(t, tc.wantErr, resp.Content)
				} else {
					assert.Contains(t, resp.Content, tc.wantErr)
				}
			})
		}
	})

	t.Run("ValidAndExactBoundaryPlans", func(t *testing.T) {
		t.Parallel()
		conn := newMockConn(t)
		conn.EXPECT().ReadFile(gomock.Any(), "/home/coder/PLAN.md", int64(0), maxPlan).Return(io.NopCloser(strings.NewReader(strings.Repeat("x", 32*1024))), "text/markdown", nil)
		sf, _ := fakeStoreFile(t)
		tool := chattool.ProposePlan(chattool.ProposePlanOptions{GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil }, StoreFile: sf})
		assert.False(t, runTool(t, tool, "propose_plan", `{"path":"/home/coder/PLAN.md"}`).IsError)

		conn2 := newMockConn(t)
		conn2.EXPECT().ReadFile(gomock.Any(), "/home/coder/docs/PLAN.md", int64(0), maxPlan).Return(io.NopCloser(strings.NewReader("# Plan\n\nContent")), "text/markdown", nil)
		sf2, stored := fakeStoreFile(t)
		planCalled := false
		tool2 := chattool.ProposePlan(chattool.ProposePlanOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn2, nil },
			ResolvePlanPath: func(context.Context) (string, string, error) {
				planCalled = true
				return "/home/coder/.coder/plans/PLAN-xxx.md", "/home/coder", nil
			},
			StoreFile: sf2,
		})
		resp := runTool(t, tool2, "propose_plan", `{"path":"/home/coder/docs/PLAN.md"}`)
		require.False(t, resp.IsError, resp.Content)
		assert.True(t, planCalled)
		assert.NotContains(t, resp.Content, "content")
		res := decodeJSON[proposePlanResponse](t, resp)
		assert.Equal(t, proposePlanResponse{OK: true, Path: "/home/coder/docs/PLAN.md", Kind: "plan", FileID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", MediaType: "text/markdown"}, res)
		assert.Equal(t, []byte("# Plan\n\nContent"), *stored)

		atts, err := chattool.AttachmentsFromMetadata(resp.Metadata)
		require.NoError(t, err)
		require.Len(t, atts, 1)
		assert.Equal(t, chattool.AttachmentMetadata{FileID: uuid.MustParse(res.FileID), MediaType: res.MediaType, Name: filepath.Base(res.Path)}, atts[0])
	})

	t.Run("PlanTurnBehavior", func(t *testing.T) {
		t.Parallel()
		const chatPlan = "/home/coder/.coder/plans/PLAN-chat.md"
		resolve := func(context.Context) (string, string, error) { return chatPlan, "/home/coder", nil }

		// Defaults empty path to resolved plan path.
		conn := newMockConn(t)
		conn.EXPECT().ReadFile(gomock.Any(), chatPlan, int64(0), maxPlan).Return(io.NopCloser(strings.NewReader("# Plan")), "text/markdown", nil)
		sf, stored := fakeStoreFile(t)
		tool := chattool.ProposePlan(chattool.ProposePlanOptions{GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil }, ResolvePlanPath: resolve, StoreFile: sf, IsPlanTurn: true})
		resp := runTool(t, tool, "propose_plan", `{"path":""}`)
		require.False(t, resp.IsError, resp.Content)
		assert.Equal(t, chatPlan, decodeJSON[proposePlanResponse](t, resp).Path)
		assert.Equal(t, "# Plan", string(*stored))

		// Rejects wrong path.
		resp = runTool(t, tool, "propose_plan", `{"path":"/home/coder/README.md"}`)
		assert.True(t, resp.IsError)
		assert.Equal(t, "during plan turns, propose_plan path must be "+chatPlan, resp.Content)

		// Rejects empty plan without storing.
		conn.EXPECT().ReadFile(gomock.Any(), chatPlan, int64(0), maxPlan).Return(io.NopCloser(strings.NewReader("")), "text/markdown", nil)
		storeCalled := false
		toolEmpty := chattool.ProposePlan(chattool.ProposePlanOptions{
			GetWorkspaceConn: func(context.Context) (workspacesdk.AgentConn, error) { return conn, nil },
			ResolvePlanPath:  resolve,
			IsPlanTurn:       true,
			StoreFile: func(ctx context.Context, n, d string, b []byte) (chattool.AttachmentMetadata, error) {
				storeCalled = true
				return sf(ctx, n, d, b)
			},
		})
		resp = runTool(t, toolEmpty, "propose_plan", `{"path":"`+chatPlan+`"}`)
		assert.True(t, resp.IsError)
		assert.Contains(t, resp.Content, "plan file is empty")
		assert.Contains(t, resp.Content, chatPlan)
		assert.False(t, storeCalled)
	})
}
